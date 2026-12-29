package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type NeteaseSource struct {
	client     *http.Client
	limiter    *RateLimiter
	maxRetries atomic.Int32
}

func NewNeteaseSource(client *http.Client) *NeteaseSource {
	n := &NeteaseSource{
		client:  client,
		limiter: NewRateLimiter(150 * time.Millisecond),
	}
	n.maxRetries.Store(2)
	return n
}

func (n *NeteaseSource) SetPacing(delay time.Duration, maxRetries int) {
	n.limiter.SetInterval(delay)
	n.maxRetries.Store(int32(maxRetries))
}

func (n *NeteaseSource) Name() string        { return "netease" }
func (n *NeteaseSource) DisplayName() string { return "网易云音乐" }

func neteaseBodyRateLimitCheck(_ int, body []byte) (bool, string) {
	var probe struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(body, &probe); err == nil {
		if probe.Code == 406 || probe.Code == 405 || probe.Code == -460 || probe.Code == 503 {
			return true, fmt.Sprintf("网易云风控 code=%d", probe.Code)
		}
	}
	return false, ""
}

func (n *NeteaseSource) doGet(ctx context.Context, rawURL string) (HTTPResult, error) {
	pol := DefaultRetryPolicy()
	pol.MaxRetries = int(n.maxRetries.Load())
	return DoWithRetry(ctx, n.client, n.limiter, n.DisplayName(), pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		req.Header.Set("Referer", "https://music.163.com/")
		req.Header.Set("Accept", "application/json, text/plain, */*")
		return req, nil
	}, neteaseBodyRateLimitCheck)
}

func (n *NeteaseSource) Search(ctx context.Context, q Query) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: n.DisplayName()}

	kw := strings.TrimSpace(q.Title)
	if q.Artist != "" {
		kw = strings.TrimSpace(q.Artist + " " + q.Title)
	}
	if kw == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少有效歌名关键词"
		trace.ElapsedMs = time.Since(start).Milliseconds()
		return nil, trace
	}

	u := fmt.Sprintf("https://music.163.com/api/search/get/web?csrf_token=&type=1&offset=0&total=true&limit=8&s=%s", url.QueryEscape(kw))
	httpRes, err := n.doGet(ctx, u)
	body, status := httpRes.Body, httpRes.StatusCode
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || status >= 400 {
		code, msg := ClassifyHTTPError(status, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		trace.RawLog = fmt.Sprintf("GET %s -> status=%d retries=%d err=%v body=%.300s", u, status, httpRes.Retries, err, string(body))
		return nil, trace
	}

	var parsed struct {
		Code   int `json:"code"`
		Result struct {
			Songs []struct {
				ID       int64  `json:"id"`
				Name     string `json:"name"`
				Duration int64  `json:"duration"`
				Artists  []struct {
					Name string `json:"name"`
				} `json:"artists"`
				Album struct {
					ID          int64  `json:"id"`
					Name        string `json:"name"`
					PublishTime int64  `json:"publishTime"`
					PicURL      string `json:"picUrl"`
				} `json:"album"`
			} `json:"songs"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析网易云响应失败"
		trace.RawLog = err.Error()
		return nil, trace
	}
	if parsed.Code == 406 || parsed.Code == 405 || parsed.Code == -460 {
		trace.ErrorCode = "RATE_LIMIT"
		trace.Detail = appendRetryNote(fmt.Sprintf("网易云触发风控 (code=%d)", parsed.Code), httpRes.Retries)
		trace.RawLog = string(body)
		return nil, trace
	}
	if len(parsed.Result.Songs) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = fmt.Sprintf("搜索 \"%s\" 返回 0 条", kw)
		return nil, trace
	}

	// Fetch detail for top 3 songs to get high-res cover picUrl and track numbers
	ids := make([]string, 0, minInt(5, len(parsed.Result.Songs)))
	for i := 0; i < len(parsed.Result.Songs) && i < 5; i++ {
		ids = append(ids, strconv.FormatInt(parsed.Result.Songs[i].ID, 10))
	}
	details := n.fetchSongDetails(ctx, ids)

	cands := make([]model.Candidate, 0, len(parsed.Result.Songs))
	for _, s := range parsed.Result.Songs {
		var artists []string
		for _, a := range s.Artists {
			if a.Name != "" {
				artists = append(artists, a.Name)
			}
		}
		artistStr := strings.Join(artists, " / ")
		year := ""
		if s.Album.PublishTime > 0 {
			year = time.UnixMilli(s.Album.PublishTime).UTC().Format("2006")
		}
		coverURL := s.Album.PicURL
		trackNo := ""
		discNo := ""
		if d, ok := details[s.ID]; ok {
			if d.CoverURL != "" {
				coverURL = d.CoverURL
			}
			if d.Year != "" {
				year = d.Year
			}
			trackNo = d.TrackNo
			discNo = d.DiscNo
		}

		cands = append(cands, model.Candidate{
			ID:         fmt.Sprintf("netease:%d", s.ID),
			Label:      fmt.Sprintf("%s - %s · 《%s》", artistStr, s.Name, s.Album.Name),
			Source:     n.DisplayName(),
			DurationMs: s.Duration,
			CoverURL:   coverURL,
			SourceURL:  fmt.Sprintf("https://music.163.com/#/song?id=%d", s.ID),
			Tags: model.TagFields{
				Title:       s.Name,
				Artist:      artistStr,
				Album:       s.Album.Name,
				AlbumArtist: artistStr,
				Year:        year,
				TrackNumber: trackNo,
				DiscNumber:  discNo,
				CoverURL:    coverURL,
			},
		})
	}

	trace.OK = true
	trace.Detail = appendRetryNote(fmt.Sprintf("搜索 \"%s\" 命中 %d 条候选", kw, len(cands)), httpRes.Retries)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	return cands, trace
}

type neteaseSongDetail struct {
	CoverURL string
	Year     string
	TrackNo  string
	DiscNo   string
}

func (n *NeteaseSource) fetchSongDetails(ctx context.Context, ids []string) map[int64]neteaseSongDetail {
	out := make(map[int64]neteaseSongDetail)
	if len(ids) == 0 {
		return out
	}
	u := fmt.Sprintf("https://music.163.com/api/song/detail/?ids=[%s]", strings.Join(ids, ","))
	httpRes, err := n.doGet(ctx, u)
	if err != nil || httpRes.StatusCode >= 400 {
		return out
	}
	body := httpRes.Body
	var resp struct {
		Songs []struct {
			ID    int64  `json:"id"`
			No    int    `json:"no"`
			Disc  string `json:"disc"`
			Album struct {
				PicURL      string `json:"picUrl"`
				PublishTime int64  `json:"publishTime"`
			} `json:"album"`
		} `json:"songs"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return out
	}
	for _, s := range resp.Songs {
		d := neteaseSongDetail{
			CoverURL: s.Album.PicURL,
			DiscNo:   s.Disc,
		}
		if s.No > 0 {
			d.TrackNo = strconv.Itoa(s.No)
		}
		if s.Album.PublishTime > 0 {
			d.Year = time.UnixMilli(s.Album.PublishTime).UTC().Format("2006")
		}
		out[s.ID] = d
	}
	return out
}

func (n *NeteaseSource) FetchLyrics(ctx context.Context, q Query, chosen *model.Candidate, mergeTrans bool) (string, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "网易云歌词"}

	var songID string
	if chosen != nil && strings.HasPrefix(chosen.ID, "netease:") {
		songID = strings.TrimPrefix(chosen.ID, "netease:")
	} else {
		// Quick search to find song ID for lyrics
		cands, st := n.Search(ctx, q)
		if len(cands) == 0 {
			trace.ErrorCode = st.ErrorCode
			trace.Detail = "未找到对应网易云歌曲以拉取歌词"
			trace.ElapsedMs = time.Since(start).Milliseconds()
			return "", trace
		}
		songID = strings.TrimPrefix(cands[0].ID, "netease:")
	}

	u := fmt.Sprintf("https://music.163.com/api/song/lyric?os=pc&id=%s&lv=-1&kv=-1&tv=-1", url.QueryEscape(songID))
	httpRes, err := n.doGet(ctx, u)
	body, status := httpRes.Body, httpRes.StatusCode
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || status >= 400 {
		code, msg := ClassifyHTTPError(status, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		return "", trace
	}
	var resp struct {
		Lrc struct {
			Lyric string `json:"lyric"`
		} `json:"lrc"`
		Tlyric struct {
			Lyric string `json:"lyric"`
		} `json:"tlyric"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析歌词失败"
		return "", trace
	}
	orig := strings.TrimSpace(resp.Lrc.Lyric)
	trans := strings.TrimSpace(resp.Tlyric.Lyric)
	if orig == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "该曲目暂无歌词"
		return "", trace
	}
	if mergeTrans && trans != "" {
		merged := mergeBilingualLRC(orig, trans)
		trace.OK = true
		trace.Detail = "获取原文+翻译双语 LRC 歌词"
		return merged, trace
	}
	trace.OK = true
	trace.Detail = "获取逐行 LRC 歌词"
	return orig, trace
}

var (
	reNeteaseSongURL  = regexp.MustCompile(`music\.163\.com/(?:#/)?song\?[^#\s]*id=(\d+)`)
	reNeteaseAlbumURL = regexp.MustCompile(`music\.163\.com/(?:#/)?album\?[^#\s]*id=(\d+)`)
)

func (n *NeteaseSource) SupportsURL(rawURL string) bool {
	return reNeteaseSongURL.MatchString(rawURL) || reNeteaseAlbumURL.MatchString(rawURL)
}

func (n *NeteaseSource) FetchByURL(ctx context.Context, rawURL string, track model.Track) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "网易云定向抓取"}

	if m := reNeteaseSongURL.FindStringSubmatch(rawURL); len(m) == 2 {
		songID := m[1]
		u := fmt.Sprintf("https://music.163.com/api/song/detail/?ids=[%s]", songID)
		httpRes, err := n.doGet(ctx, u)
		body, status := httpRes.Body, httpRes.StatusCode
		trace.ElapsedMs = time.Since(start).Milliseconds()
		if err != nil || status >= 400 {
			code, msg := ClassifyHTTPError(status, err)
			trace.ErrorCode = code
			trace.Detail = appendRetryNote(msg, httpRes.Retries)
			return nil, trace
		}
		var resp struct {
			Songs []struct {
				ID       int64  `json:"id"`
				Name     string `json:"name"`
				No       int    `json:"no"`
				Disc     string `json:"disc"`
				Duration int64  `json:"duration"`
				Artists  []struct {
					Name string `json:"name"`
				} `json:"artists"`
				Album struct {
					Name        string `json:"name"`
					PicURL      string `json:"picUrl"`
					PublishTime int64  `json:"publishTime"`
				} `json:"album"`
			} `json:"songs"`
		}
		if err := json.Unmarshal(body, &resp); err != nil || len(resp.Songs) == 0 {
			trace.ErrorCode = "NO_MATCH"
			trace.Detail = "未找到该链接对应的单曲信息"
			return nil, trace
		}
		s := resp.Songs[0]
		var arts []string
		for _, a := range s.Artists {
			arts = append(arts, a.Name)
		}
		artistStr := strings.Join(arts, " / ")
		year := ""
		if s.Album.PublishTime > 0 {
			year = time.UnixMilli(s.Album.PublishTime).UTC().Format("2006")
		}
		cand := model.Candidate{
			ID:         fmt.Sprintf("netease:%d", s.ID),
			Label:      fmt.Sprintf("%s - %s · 《%s》 (定向链接)", artistStr, s.Name, s.Album.Name),
			Source:     "网易云音乐 (URL)",
			Confidence: 99,
			DurationMs: s.Duration,
			CoverURL:   s.Album.PicURL,
			SourceURL:  rawURL,
			Tags: model.TagFields{
				Title:       s.Name,
				Artist:      artistStr,
				Album:       s.Album.Name,
				AlbumArtist: artistStr,
				Year:        year,
				TrackNumber: strconv.Itoa(s.No),
				DiscNumber:  s.Disc,
				CoverURL:    s.Album.PicURL,
			},
		}
		trace.OK = true
		trace.Detail = fmt.Sprintf("定向抓取单曲《%s》成功", s.Name)
		return []model.Candidate{cand}, trace
	}

	if m := reNeteaseAlbumURL.FindStringSubmatch(rawURL); len(m) == 2 {
		albumID := m[1]
		u := fmt.Sprintf("https://music.163.com/api/album/%s", albumID)
		httpRes, err := n.doGet(ctx, u)
		body, status := httpRes.Body, httpRes.StatusCode
		trace.ElapsedMs = time.Since(start).Milliseconds()
		if err != nil || status >= 400 {
			code, msg := ClassifyHTTPError(status, err)
			trace.ErrorCode = code
			trace.Detail = appendRetryNote(msg, httpRes.Retries)
			return nil, trace
		}
		var resp struct {
			Album struct {
				Name        string `json:"name"`
				PicURL      string `json:"picUrl"`
				PublishTime int64  `json:"publishTime"`
				Artist      struct {
					Name string `json:"name"`
				} `json:"artist"`
				Songs []struct {
					ID       int64  `json:"id"`
					Name     string `json:"name"`
					No       int    `json:"no"`
					Disc     string `json:"disc"`
					Duration int64  `json:"duration"`
					Artists  []struct {
						Name string `json:"name"`
					} `json:"artists"`
				} `json:"songs"`
			} `json:"album"`
		}
		if err := json.Unmarshal(body, &resp); err != nil || len(resp.Album.Songs) == 0 {
			trace.ErrorCode = "NO_MATCH"
			trace.Detail = "解析专辑曲目列表失败"
			return nil, trace
		}
		year := ""
		if resp.Album.PublishTime > 0 {
			year = time.UnixMilli(resp.Album.PublishTime).UTC().Format("2006")
		}
		q := ParseQueryFromTrack(track)
		cands := make([]model.Candidate, 0, len(resp.Album.Songs))
		for _, s := range resp.Album.Songs {
			var arts []string
			for _, a := range s.Artists {
				arts = append(arts, a.Name)
			}
			artistStr := strings.Join(arts, " / ")
			albumArtist := resp.Album.Artist.Name
			if albumArtist == "" {
				albumArtist = artistStr
			}
			c := model.Candidate{
				ID:         fmt.Sprintf("netease:%d", s.ID),
				Label:      fmt.Sprintf("#%02d %s - %s · 《%s》", s.No, artistStr, s.Name, resp.Album.Name),
				Source:     "网易云专辑 (URL)",
				DurationMs: s.Duration,
				CoverURL:   resp.Album.PicURL,
				SourceURL:  rawURL,
				Tags: model.TagFields{
					Title:       s.Name,
					Artist:      artistStr,
					Album:       resp.Album.Name,
					AlbumArtist: albumArtist,
					Year:        year,
					TrackNumber: fmt.Sprintf("%d/%d", s.No, len(resp.Album.Songs)),
					DiscNumber:  s.Disc,
					CoverURL:    resp.Album.PicURL,
				},
			}
			c.Confidence = scoreCandidate(q, c)
			cands = append(cands, c)
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].Confidence > cands[j].Confidence })
		trace.OK = true
		trace.Detail = fmt.Sprintf("抓取专辑《%s》共 %d 首，已按曲目自动对齐", resp.Album.Name, len(cands))
		return cands, trace
	}

	trace.ErrorCode = "PARSE_ERROR"
	trace.Detail = "无法识别该网易云链接格式"
	return nil, trace
}

var reLrcLine = regexp.MustCompile(`^(\[\d{2}:\d{2}(?:\.\d{1,3})?\])(.*)$`)

func mergeBilingualLRC(orig, trans string) string {
	transMap := make(map[string]string)
	for _, line := range strings.Split(trans, "\n") {
		line = strings.TrimSpace(line)
		if m := reLrcLine.FindStringSubmatch(line); len(m) == 3 {
			txt := strings.TrimSpace(m[2])
			if txt != "" {
				transMap[m[1]] = txt
			}
		}
	}
	if len(transMap) == 0 {
		return orig
	}
	var out []string
	for _, line := range strings.Split(orig, "\n") {
		trimmed := strings.TrimSpace(line)
		out = append(out, trimmed)
		if m := reLrcLine.FindStringSubmatch(trimmed); len(m) == 3 {
			if t, ok := transMap[m[1]]; ok && strings.TrimSpace(m[2]) != "" {
				out = append(out, m[1]+t)
			}
		}
	}
	return strings.Join(out, "\n")
}
