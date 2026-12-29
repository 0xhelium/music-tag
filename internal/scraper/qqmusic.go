package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type QQMusicSource struct {
	client  *http.Client
	limiter *RateLimiter
}

func NewQQMusicSource(client *http.Client) *QQMusicSource {
	return &QQMusicSource{
		client:  client,
		limiter: NewRateLimiter(400 * time.Millisecond),
	}
}

func (q *QQMusicSource) Name() string        { return "qqmusic" }
func (q *QQMusicSource) DisplayName() string { return "QQ音乐" }

func (q *QQMusicSource) Search(ctx context.Context, query Query) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: q.DisplayName()}

	kw := strings.TrimSpace(query.Title)
	if query.Artist != "" {
		kw = strings.TrimSpace(query.Artist + " " + query.Title)
	}
	if kw == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少检索关键词"
		return nil, trace
	}
	if err := q.limiter.Wait(ctx); err != nil {
		trace.ErrorCode = "TIMEOUT"
		trace.Detail = "等待限流时取消"
		return nil, trace
	}

	payload := map[string]any{
		"comm": map[string]any{
			"ct": "19",
			"cv": "1859",
			"uin": "0",
		},
		"req": map[string]any{
			"method": "DoSearchForQQMusicDesktop",
			"module": "music.search.SearchCgiService",
			"param": map[string]any{
				"grp":           1,
				"num_per_page":  8,
				"page_num":      1,
				"query":         kw,
				"search_type":   0,
			},
		},
	}
	rawBody, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://u.y.qq.com/cgi-bin/musicu.fcg", bytes.NewReader(rawBody))
	if err != nil {
		trace.ErrorCode = "NETWORK_ERROR"
		trace.Detail = err.Error()
		return nil, trace
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	req.Header.Set("Referer", "https://y.qq.com/")

	resp, err := q.client.Do(req)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		trace.ErrorCode = code
		trace.Detail = msg
		trace.RawLog = err.Error()
		return nil, trace
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(resp.StatusCode, nil)
		trace.ErrorCode = code
		trace.Detail = msg
		trace.RawLog = string(body)
		return nil, trace
	}

	var parsed struct {
		Req struct {
			Code int `json:"code"`
			Data struct {
				Body struct {
					Song struct {
						List []struct {
							MID         string `json:"mid"`
							Title       string `json:"title"`
							Interval    int64  `json:"interval"` // seconds
							TimePublic  string `json:"time_public"`
							IndexAlbum  int    `json:"index_album"`
							IndexCD     int    `json:"index_cd"`
							Singer      []struct {
								Name string `json:"name"`
							} `json:"singer"`
							Album struct {
								MID  string `json:"mid"`
								Name string `json:"name"`
							} `json:"album"`
						} `json:"list"`
					} `json:"song"`
				} `json:"body"`
			} `json:"data"`
		} `json:"req"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析 QQ 音乐响应失败"
		trace.RawLog = err.Error()
		return nil, trace
	}

	list := parsed.Req.Data.Body.Song.List
	if len(list) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = fmt.Sprintf("搜索 \"%s\" 返回 0 条", kw)
		return nil, trace
	}

	cands := make([]model.Candidate, 0, len(list))
	for _, item := range list {
		var singers []string
		for _, s := range item.Singer {
			if s.Name != "" {
				singers = append(singers, s.Name)
			}
		}
		artistStr := strings.Join(singers, " / ")
		year := ""
		if len(item.TimePublic) >= 4 {
			year = item.TimePublic[:4]
		}
		coverURL := ""
		if item.Album.MID != "" {
			coverURL = fmt.Sprintf("https://y.gtimg.cn/music/photo_new/T002R800x800M000%s.jpg", item.Album.MID)
		}
		trackNo := ""
		if item.IndexAlbum > 0 {
			trackNo = strconv.Itoa(item.IndexAlbum)
		}
		discNo := ""
		if item.IndexCD > 0 {
			discNo = strconv.Itoa(item.IndexCD)
		}
		cands = append(cands, model.Candidate{
			ID:         "qqmusic:" + item.MID,
			Label:      fmt.Sprintf("%s - %s · 《%s》", artistStr, item.Title, item.Album.Name),
			Source:     q.DisplayName(),
			DurationMs: item.Interval * 1000,
			CoverURL:   coverURL,
			SourceURL:  fmt.Sprintf("https://y.qq.com/n/ryqq/songDetail/%s", item.MID),
			Tags: model.TagFields{
				Title:       item.Title,
				Artist:      artistStr,
				Album:       item.Album.Name,
				AlbumArtist: artistStr,
				Year:        year,
				TrackNumber: trackNo,
				DiscNumber:  discNo,
				CoverURL:    coverURL,
			},
		})
	}

	trace.OK = true
	trace.Detail = fmt.Sprintf("搜索 \"%s\" 命中 %d 条候选", kw, len(cands))
	trace.ElapsedMs = time.Since(start).Milliseconds()
	return cands, trace
}

var reQQSongURL = regexp.MustCompile(`y\.qq\.com/n/ryqq/songDetail/([A-Za-z0-9]+)`)

func (q *QQMusicSource) SupportsURL(rawURL string) bool {
	return reQQSongURL.MatchString(rawURL)
}

func (q *QQMusicSource) FetchByURL(ctx context.Context, rawURL string, track model.Track) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "QQ音乐定向抓取"}

	m := reQQSongURL.FindStringSubmatch(rawURL)
	if len(m) != 2 {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "无法解析 QQ 音乐链接"
		return nil, trace
	}
	mid := m[1]
	payload := map[string]any{
		"comm": map[string]any{"ct": 24, "cv": 0},
		"songinfo": map[string]any{
			"method": "get_song_detail_yqq",
			"module": "music.pf_song_detail_svr",
			"param":  map[string]any{"song_mid": mid},
		},
	}
	rawBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://u.y.qq.com/cgi-bin/musicu.fcg", bytes.NewReader(rawBody))
	if err != nil {
		trace.ErrorCode = "NETWORK_ERROR"
		trace.Detail = err.Error()
		return nil, trace
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://y.qq.com/")

	resp, err := q.client.Do(req)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		trace.ErrorCode = code
		trace.Detail = msg
		return nil, trace
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))

	var parsed struct {
		Songinfo struct {
			Data struct {
				TrackInfo struct {
					MID        string `json:"mid"`
					Name       string `json:"name"`
					Interval   int64  `json:"interval"`
					TimePublic string `json:"time_public"`
					IndexAlbum int    `json:"index_album"`
					Singer     []struct {
						Name string `json:"name"`
					} `json:"singer"`
					Album struct {
						MID  string `json:"mid"`
						Name string `json:"name"`
					} `json:"album"`
				} `json:"track_info"`
			} `json:"data"`
		} `json:"songinfo"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.Songinfo.Data.TrackInfo.Name == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "未获取到该 QQ 音乐单曲详情"
		trace.RawLog = string(body)
		return nil, trace
	}
	ti := parsed.Songinfo.Data.TrackInfo
	var singers []string
	for _, s := range ti.Singer {
		singers = append(singers, s.Name)
	}
	artistStr := strings.Join(singers, " / ")
	year := ""
	if len(ti.TimePublic) >= 4 {
		year = ti.TimePublic[:4]
	}
	coverURL := ""
	if ti.Album.MID != "" {
		coverURL = fmt.Sprintf("https://y.gtimg.cn/music/photo_new/T002R800x800M000%s.jpg", ti.Album.MID)
	}
	cand := model.Candidate{
		ID:         "qqmusic:" + ti.MID,
		Label:      fmt.Sprintf("%s - %s · 《%s》 (定向链接)", artistStr, ti.Name, ti.Album.Name),
		Source:     "QQ音乐 (URL)",
		Confidence: 99,
		DurationMs: ti.Interval * 1000,
		CoverURL:   coverURL,
		SourceURL:  rawURL,
		Tags: model.TagFields{
			Title:       ti.Name,
			Artist:      artistStr,
			Album:       ti.Album.Name,
			AlbumArtist: artistStr,
			Year:        year,
			TrackNumber: strconv.Itoa(ti.IndexAlbum),
			CoverURL:    coverURL,
		},
	}
	trace.OK = true
	trace.Detail = fmt.Sprintf("定向抓取《%s》成功", ti.Name)
	return []model.Candidate{cand}, trace
}
