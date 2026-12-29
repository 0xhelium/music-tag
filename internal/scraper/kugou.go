package scraper

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type KugouSource struct {
	client     *http.Client
	limiter    *RateLimiter
	maxRetries atomic.Int32
}

func NewKugouSource(client *http.Client) *KugouSource {
	k := &KugouSource{
		client:  client,
		limiter: NewRateLimiter(150 * time.Millisecond),
	}
	k.maxRetries.Store(2)
	return k
}

func (k *KugouSource) SetPacing(delay time.Duration, maxRetries int) {
	k.limiter.SetInterval(delay)
	k.maxRetries.Store(int32(maxRetries))
}

func (k *KugouSource) Name() string        { return "kugou" }
func (k *KugouSource) DisplayName() string { return "酷狗音乐" }

func (k *KugouSource) doGet(ctx context.Context, rawURL string) (HTTPResult, error) {
	pol := DefaultRetryPolicy()
	pol.MaxRetries = int(k.maxRetries.Load())
	return DoWithRetry(ctx, k.client, k.limiter, k.DisplayName(), pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		req.Header.Set("Referer", "https://www.kugou.com/")
		return req, nil
	}, nil)
}

type kugouSongItem struct {
	Hash       string `json:"hash"`
	SongName   string `json:"songname"`
	SingerName string `json:"singername"`
	AlbumName  string `json:"album_name"`
	AlbumID    string `json:"album_id"`
	Duration   int64  `json:"duration"` // seconds
	TransParam struct {
		UnionCover string `json:"union_cover"`
		Language   string `json:"language"`
	} `json:"trans_param"`
	Group []kugouSongItem `json:"group"`
}

func (k *KugouSource) Search(ctx context.Context, q Query) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: k.DisplayName()}

	kw := strings.TrimSpace(q.Title)
	if q.Artist != "" {
		kw = strings.TrimSpace(q.Artist + " " + q.Title)
	}
	if kw == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少有效检索关键词"
		return nil, trace
	}

	u := fmt.Sprintf("http://mobilecdn.kugou.com/api/v3/search/song?format=json&keyword=%s&page=1&pagesize=8&showtype=1", url.QueryEscape(kw))
	httpRes, err := k.doGet(ctx, u)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || httpRes.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		trace.RawLog = string(httpRes.Body)
		return nil, trace
	}

	var parsed struct {
		Status int `json:"status"`
		Data   struct {
			Info []kugouSongItem `json:"info"`
		} `json:"data"`
	}
	if err := json.Unmarshal(httpRes.Body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析酷狗音乐响应失败"
		trace.RawLog = err.Error()
		return nil, trace
	}
	if len(parsed.Data.Info) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = fmt.Sprintf("搜索 \"%s\" 返回 0 条", kw)
		return nil, trace
	}

	// Flatten top-level items + first 2 grouped album variants (often contains the original studio album!)
	flat := make([]kugouSongItem, 0, len(parsed.Data.Info)*2)
	for _, it := range parsed.Data.Info {
		flat = append(flat, it)
		for gi, g := range it.Group {
			if gi >= 2 {
				break
			}
			flat = append(flat, g)
		}
		if len(flat) >= 12 {
			break
		}
	}

	// Fetch release year & hi-res cover for top 3 distinct albums
	albumMeta := make(map[string]kugouAlbumInfo)
	fetched := 0
	for _, it := range flat {
		aid := strings.TrimSpace(it.AlbumID)
		if aid == "" || aid == "0" {
			continue
		}
		if _, ok := albumMeta[aid]; ok {
			continue
		}
		if info, ok := k.fetchAlbumInfo(ctx, aid); ok {
			albumMeta[aid] = info
		}
		fetched++
		if fetched >= 3 {
			break
		}
	}

	cands := make([]model.Candidate, 0, len(flat))
	for _, it := range flat {
		if strings.TrimSpace(it.SongName) == "" {
			continue
		}
		artistStr := normalizeMultiArtist(it.SingerName)
		coverURL := formatKugouCover(it.TransParam.UnionCover)
		year := ""
		if am, ok := albumMeta[strings.TrimSpace(it.AlbumID)]; ok {
			if am.Year != "" {
				year = am.Year
			}
			if am.CoverURL != "" {
				coverURL = am.CoverURL
			}
		}
		genre := ""
		switch strings.TrimSpace(it.TransParam.Language) {
		case "国语", "华语":
			genre = "华语流行"
		case "粤语":
			genre = "粤语流行"
		case "英语", "欧美":
			genre = "Pop"
		case "日语":
			genre = "J-Pop"
		case "韩语":
			genre = "K-Pop"
		}

		cands = append(cands, model.Candidate{
			ID:         "kugou:" + it.Hash,
			Label:      fmt.Sprintf("%s - %s · 《%s》", artistStr, it.SongName, it.AlbumName),
			Source:     k.DisplayName(),
			DurationMs: it.Duration * 1000,
			CoverURL:   coverURL,
			Tags: model.TagFields{
				Title:       it.SongName,
				Artist:      artistStr,
				Album:       it.AlbumName,
				AlbumArtist: artistStr,
				Year:        year,
				Genre:       genre,
				CoverURL:    coverURL,
			},
		})
	}

	trace.OK = true
	trace.Detail = appendRetryNote(fmt.Sprintf("搜索 \"%s\" 命中 %d 条候选", kw, len(cands)), httpRes.Retries)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	return cands, trace
}

type kugouAlbumInfo struct {
	Year     string
	CoverURL string
}

func (k *KugouSource) fetchAlbumInfo(ctx context.Context, albumID string) (kugouAlbumInfo, bool) {
	u := fmt.Sprintf("http://mobilecdn.kugou.com/api/v3/album/info?albumid=%s", url.QueryEscape(albumID))
	httpRes, err := k.doGet(ctx, u)
	if err != nil || httpRes.StatusCode >= 400 {
		return kugouAlbumInfo{}, false
	}
	var parsed struct {
		Data struct {
			PublishTime string `json:"publishtime"`
			ImgURL      string `json:"imgurl"`
		} `json:"data"`
	}
	if err := json.Unmarshal(httpRes.Body, &parsed); err != nil {
		return kugouAlbumInfo{}, false
	}
	out := kugouAlbumInfo{
		CoverURL: formatKugouCover(parsed.Data.ImgURL),
	}
	if len(parsed.Data.PublishTime) >= 4 {
		out.Year = parsed.Data.PublishTime[:4]
	}
	return out, out.Year != "" || out.CoverURL != ""
}

func (k *KugouSource) FetchLyrics(ctx context.Context, q Query, chosen *model.Candidate, _ bool) (string, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "酷狗歌词"}

	title := q.Title
	artist := q.Artist
	durMs := q.DurationMs
	hash := ""
	if chosen != nil {
		if chosen.Tags.Title != "" {
			title = chosen.Tags.Title
		}
		if chosen.Tags.Artist != "" {
			artist = chosen.Tags.Artist
		}
		if chosen.DurationMs > 0 {
			durMs = chosen.DurationMs
		}
		if strings.HasPrefix(chosen.ID, "kugou:") {
			hash = strings.TrimPrefix(chosen.ID, "kugou:")
		}
	}
	kw := strings.TrimSpace(title)
	if artist != "" {
		kw = strings.TrimSpace(artist + " - " + title)
	}
	if kw == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少有效歌名关键词"
		return "", trace
	}

	params := url.Values{}
	params.Set("ver", "1")
	params.Set("man", "yes")
	params.Set("client", "mobi")
	params.Set("keyword", kw)
	if durMs > 0 {
		params.Set("duration", fmt.Sprintf("%d", durMs))
	}
	if hash != "" {
		params.Set("hash", hash)
	}

	searchURL := "http://krcs.kugou.com/search?" + params.Encode()
	httpRes, err := k.doGet(ctx, searchURL)
	if err != nil || httpRes.StatusCode >= 400 {
		trace.ElapsedMs = time.Since(start).Milliseconds()
		code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		return "", trace
	}

	var searchResp struct {
		Candidates []struct {
			ID        string `json:"id"`
			AccessKey string `json:"accesskey"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(httpRes.Body, &searchResp); err != nil || len(searchResp.Candidates) == 0 {
		trace.ElapsedMs = time.Since(start).Milliseconds()
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "酷狗未匹配到同步歌词"
		return "", trace
	}

	best := searchResp.Candidates[0]
	dlURL := fmt.Sprintf("http://lyrics.kugou.com/download?ver=1&client=pc&id=%s&accesskey=%s&fmt=lrc&charset=utf8",
		url.QueryEscape(best.ID), url.QueryEscape(best.AccessKey))
	dlRes, err := k.doGet(ctx, dlURL)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || dlRes.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(dlRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, dlRes.Retries)
		return "", trace
	}

	var dlResp struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(dlRes.Body, &dlResp); err != nil || dlResp.Content == "" {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析酷狗歌词内容失败"
		return "", trace
	}
	rawLrc, err := base64.StdEncoding.DecodeString(dlResp.Content)
	if err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解码酷狗 Base64 歌词失败"
		return "", trace
	}
	lrc := strings.TrimSpace(strings.TrimPrefix(string(rawLrc), "\ufeff"))
	if lrc == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "酷狗歌词正文为空"
		return "", trace
	}
	trace.OK = true
	trace.Detail = "获取酷狗同步 LRC 歌词"
	return lrc, trace
}

func (k *KugouSource) SupportsURL(_ string) bool { return false }
func (k *KugouSource) FetchByURL(_ context.Context, _ string, _ model.Track) ([]model.Candidate, model.SourceTrace) {
	return nil, model.SourceTrace{Source: k.DisplayName(), ErrorCode: "UNSUPPORTED_URL", Detail: "酷狗暂不支持直链抓取"}
}

func formatKugouCover(tpl string) string {
	tpl = strings.TrimSpace(tpl)
	if tpl == "" {
		return ""
	}
	return strings.ReplaceAll(tpl, "{size}", "1080")
}

func normalizeMultiArtist(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "、", " / ")
	return s
}
