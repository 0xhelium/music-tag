package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type MiguSource struct {
	client     *http.Client
	limiter    *RateLimiter
	maxRetries atomic.Int32
}

func NewMiguSource(client *http.Client) *MiguSource {
	m := &MiguSource{
		client:  client,
		limiter: NewRateLimiter(450 * time.Millisecond),
	}
	m.maxRetries.Store(3)
	return m
}

func (m *MiguSource) SetPacing(delay time.Duration, maxRetries int) {
	m.limiter.SetInterval(delay)
	m.maxRetries.Store(int32(maxRetries))
}

func (m *MiguSource) Name() string        { return "migu" }
func (m *MiguSource) DisplayName() string { return "咪咕音乐" }

func (m *MiguSource) doGet(ctx context.Context, rawURL string) (HTTPResult, error) {
	pol := DefaultRetryPolicy()
	pol.MaxRetries = int(m.maxRetries.Load())
	return DoWithRetry(ctx, m.client, m.limiter, m.DisplayName(), pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		req.Header.Set("Referer", "https://m.music.migu.cn/")
		return req, nil
	}, nil)
}

func (m *MiguSource) Search(ctx context.Context, q Query) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: m.DisplayName()}

	kw := strings.TrimSpace(q.Title)
	if q.Artist != "" {
		kw = strings.TrimSpace(q.Artist + " " + q.Title)
	}
	if kw == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少有效检索关键词"
		return nil, trace
	}

	params := url.Values{}
	params.Set("text", kw)
	params.Set("pageNo", "1")
	params.Set("pageSize", "8")
	params.Set("searchSwitch", `{"song":1}`)

	u := "https://pd.musicapp.migu.cn/MIGUM3.0/v1.0/content/search_all.do?" + params.Encode()
	httpRes, err := m.doGet(ctx, u)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || httpRes.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		trace.RawLog = string(httpRes.Body)
		return nil, trace
	}

	var parsed struct {
		Code           string `json:"code"`
		SongResultData struct {
			Result []struct {
				ID          string `json:"id"`
				CopyrightID string `json:"copyrightId"`
				Name        string `json:"name"`
				Singers     []struct {
					Name string `json:"name"`
				} `json:"singers"`
				Albums []struct {
					Name string `json:"name"`
				} `json:"albums"`
				ImgItems []struct {
					ImgSizeType string `json:"imgSizeType"`
					Img         string `json:"img"`
				} `json:"imgItems"`
				LyricURL string   `json:"lyricUrl"`
				Tags     []string `json:"tags"`
			} `json:"result"`
		} `json:"songResultData"`
	}
	if err := json.Unmarshal(httpRes.Body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析咪咕音乐响应失败"
		trace.RawLog = err.Error()
		return nil, trace
	}

	items := parsed.SongResultData.Result
	if len(items) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = fmt.Sprintf("搜索 \"%s\" 返回 0 条", kw)
		return nil, trace
	}

	cands := make([]model.Candidate, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.Name) == "" {
			continue
		}
		var arts []string
		for _, s := range it.Singers {
			if strings.TrimSpace(s.Name) != "" {
				arts = append(arts, strings.TrimSpace(s.Name))
			}
		}
		artistStr := strings.Join(arts, " / ")
		album := ""
		if len(it.Albums) > 0 {
			album = strings.TrimSpace(it.Albums[0].Name)
		}
		// Pick largest cover: imgSizeType "01" (large) > "02" (medium) > "03" (small)
		coverURL := ""
		for _, img := range it.ImgItems {
			if img.Img == "" {
				continue
			}
			if img.ImgSizeType == "01" {
				coverURL = img.Img
				break
			}
			if coverURL == "" {
				coverURL = img.Img
			}
		}

		genre := inferMiguGenre(it.Tags)
		// Store lyricUrl cleanly inside ID suffix if available? No — keep ID clean and put lyric URL in MatchNotes? Better: fetch on demand via Search or store in SourceURL / dedicated cache!
		candID := "migu:" + it.CopyrightID
		if it.CopyrightID == "" {
			candID = "migu:" + it.ID
		}
		srcURL := ""
		if it.CopyrightID != "" {
			srcURL = "https://music.migu.cn/v3/music/song/" + it.CopyrightID
		}

		cands = append(cands, model.Candidate{
			ID:        candID,
			Label:     fmt.Sprintf("%s - %s · 《%s》", artistStr, it.Name, album),
			Source:    m.DisplayName(),
			CoverURL:  coverURL,
			SourceURL: srcURL,
			Tags: model.TagFields{
				Title:       strings.TrimSpace(it.Name),
				Artist:      artistStr,
				Album:       album,
				AlbumArtist: artistStr,
				Genre:       genre,
				CoverURL:    coverURL,
				// Keep lyricUrl temporarily in Lyrics only if downloaded; we'll fetch LRC via FetchLyrics
			},
		})
	}

	trace.OK = true
	trace.Detail = appendRetryNote(fmt.Sprintf("搜索 \"%s\" 命中 %d 条候选", kw, len(cands)), httpRes.Retries)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	return cands, trace
}

func (m *MiguSource) FetchLyrics(ctx context.Context, q Query, chosen *model.Candidate, _ bool) (string, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "咪咕歌词"}

	title := q.Title
	artist := q.Artist
	if chosen != nil {
		if chosen.Tags.Title != "" {
			title = chosen.Tags.Title
		}
		if chosen.Tags.Artist != "" {
			artist = chosen.Tags.Artist
		}
	}
	kw := strings.TrimSpace(title)
	if artist != "" {
		kw = strings.TrimSpace(artist + " " + title)
	}
	if kw == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少有效关键词"
		return "", trace
	}

	params := url.Values{}
	params.Set("text", kw)
	params.Set("pageNo", "1")
	params.Set("pageSize", "3")
	params.Set("searchSwitch", `{"song":1}`)
	u := "https://pd.musicapp.migu.cn/MIGUM3.0/v1.0/content/search_all.do?" + params.Encode()

	httpRes, err := m.doGet(ctx, u)
	if err != nil || httpRes.StatusCode >= 400 {
		trace.ElapsedMs = time.Since(start).Milliseconds()
		code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		return "", trace
	}
	var parsed struct {
		SongResultData struct {
			Result []struct {
				LyricURL string `json:"lyricUrl"`
			} `json:"result"`
		} `json:"songResultData"`
	}
	if err := json.Unmarshal(httpRes.Body, &parsed); err != nil {
		trace.ElapsedMs = time.Since(start).Milliseconds()
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析咪咕歌词列表失败"
		return "", trace
	}
	lrcURL := ""
	for _, r := range parsed.SongResultData.Result {
		if strings.HasPrefix(strings.TrimSpace(r.LyricURL), "http") {
			lrcURL = strings.TrimSpace(r.LyricURL)
			break
		}
	}
	if lrcURL == "" {
		trace.ElapsedMs = time.Since(start).Milliseconds()
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "咪咕未提供该曲目歌词"
		return "", trace
	}

	dlRes, err := m.doGet(ctx, lrcURL)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || dlRes.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(dlRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, dlRes.Retries)
		return "", trace
	}
	lrc := strings.TrimSpace(strings.TrimPrefix(string(dlRes.Body), "\ufeff"))
	if lrc == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "咪咕歌词正文为空"
		return "", trace
	}
	trace.OK = true
	trace.Detail = "获取咪咕同步 LRC 歌词"
	return lrc, trace
}

func (m *MiguSource) SupportsURL(_ string) bool { return false }
func (m *MiguSource) FetchByURL(_ context.Context, _ string, _ model.Track) ([]model.Candidate, model.SourceTrace) {
	return nil, model.SourceTrace{Source: m.DisplayName(), ErrorCode: "UNSUPPORTED_URL", Detail: "咪咕暂不支持直链抓取"}
}

func inferMiguGenre(tags []string) string {
	hasMandarin := false
	hasCantonese := false
	hasPop := false
	for _, t := range tags {
		switch strings.TrimSpace(t) {
		case "国语", "华语":
			hasMandarin = true
		case "粤语":
			hasCantonese = true
		case "流行":
			hasPop = true
		case "摇滚":
			return "摇滚"
		case "民谣":
			return "民谣"
		case "说唱", "嘻哈":
			return "说唱"
		case "纯音乐", "轻音乐":
			return "纯音乐"
		case "古风", "国风":
			return "古风"
		case "电子":
			return "电子"
		}
	}
	if hasCantonese {
		return "粤语流行"
	}
	if hasMandarin && hasPop {
		return "华语流行"
	}
	if hasPop {
		return "流行"
	}
	return ""
}
