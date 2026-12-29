package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type ArtistAvatarResult struct {
	ImageBytes []byte
	ImageURL   string
	Source     string
	Width      int
	Height     int
	Traces     []model.SourceTrace
}

var reNeteaseArtistURL = regexp.MustCompile(`music\.163\.com/(?:#/)?artist\?[^#\s]*id=(\d+)`)

// ScrapeArtistAvatar fetches a high-resolution artist portrait from:
// 1) Optional direct URL (Netease artist URL or direct image URL)
// 2) Netease Cloud Music artist search (best for Chinese / East Asian artists)
// 3) Deezer public artist API (best for Western / JP / global 1000x1000 portraits, zero auth)
func (e *Engine) ScrapeArtistAvatar(ctx context.Context, artistName, overrideURL string, settings model.AppSettings) (ArtistAvatarResult, error) {
	e.Configure(settings.HTTPProxy)
	e.mu.RLock()
	client := e.httpClient
	e.mu.RUnlock()

	var res ArtistAvatarResult
	overrideURL = strings.TrimSpace(overrideURL)

	// Case 1: Explicit URL override
	if overrideURL != "" {
		if m := reNeteaseArtistURL.FindStringSubmatch(overrideURL); len(m) == 2 {
			picURL, tr := fetchNeteaseArtistByID(ctx, client, m[1])
			res.Traces = append(res.Traces, tr)
			if picURL != "" {
				img, _, dlTr := e.DownloadCover(ctx, picURL, 0)
				res.Traces = append(res.Traces, dlTr)
				if len(img) > 0 {
					res.ImageBytes = img
					res.ImageURL = picURL
					res.Source = "网易云歌手 (URL)"
					return res, nil
				}
			}
			return res, fmt.Errorf("未能从该网易云歌手链接提取到有效头像")
		}
		// Treat as direct image URL
		img, _, dlTr := e.DownloadCover(ctx, overrideURL, 0)
		res.Traces = append(res.Traces, dlTr)
		if len(img) > 0 {
			res.ImageBytes = img
			res.ImageURL = overrideURL
			res.Source = "自定义链接"
			return res, nil
		}
		return res, fmt.Errorf("无法下载该图片链接: %s", dlTr.Detail)
	}

	// Pick primary artist if multi-artist string like "周杰伦 / 费玉清"
	primary := strings.TrimSpace(artistName)
	for _, sep := range []string{" / ", "/", "、", ",", " feat. ", " ft. "} {
		if idx := strings.Index(primary, sep); idx > 0 {
			primary = strings.TrimSpace(primary[:idx])
			break
		}
	}
	if primary == "" {
		return res, fmt.Errorf("歌手名为空")
	}

	// Source 1: Netease Cloud Music artist search (type=100)
	neURL, neTrace := searchNeteaseArtistAvatar(ctx, client, primary)
	res.Traces = append(res.Traces, neTrace)
	if neURL != "" {
		img, _, dlTr := e.DownloadCover(ctx, neURL, 0)
		res.Traces = append(res.Traces, dlTr)
		if len(img) > 0 {
			res.ImageBytes = img
			res.ImageURL = neURL
			res.Source = "网易云音乐"
			return res, nil
		}
	}

	// Source 2: Deezer public artist API (picture_xl 1000x1000)
	dzURL, dzTrace := searchDeezerArtistAvatar(ctx, client, primary)
	res.Traces = append(res.Traces, dzTrace)
	if dzURL != "" {
		img, _, dlTr := e.DownloadCover(ctx, dzURL, 0)
		res.Traces = append(res.Traces, dlTr)
		if len(img) > 0 {
			res.ImageBytes = img
			res.ImageURL = dzURL
			res.Source = "Deezer"
			return res, nil
		}
	}

	return res, fmt.Errorf("网易云音乐与 Deezer 均未找到「%s」的歌手头像，可手动上传或贴链接", primary)
}

func searchNeteaseArtistAvatar(ctx context.Context, client *http.Client, artistName string) (string, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "网易云歌手"}
	u := fmt.Sprintf("https://music.163.com/api/search/get/web?csrf_token=&type=100&offset=0&total=true&limit=5&s=%s", url.QueryEscape(artistName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		trace.ErrorCode = "NETWORK_ERROR"
		trace.Detail = err.Error()
		return "", trace
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	req.Header.Set("Referer", "https://music.163.com/")

	resp, err := client.Do(req)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		trace.ErrorCode = code
		trace.Detail = msg
		return "", trace
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(resp.StatusCode, nil)
		trace.ErrorCode = code
		trace.Detail = msg
		return "", trace
	}

	var parsed struct {
		Result struct {
			Artists []struct {
				ID        int64  `json:"id"`
				Name      string `json:"name"`
				PicURL    string `json:"picUrl"`
				Img1v1URL string `json:"img1v1Url"`
			} `json:"artists"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Result.Artists) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "网易云未搜到该歌手"
		return "", trace
	}

	bestIdx := 0
	bestSim := -1.0
	for i, a := range parsed.Result.Artists {
		sim := TextSimilarity(artistName, a.Name)
		if sim > bestSim {
			bestSim = sim
			bestIdx = i
		}
	}
	picked := parsed.Result.Artists[bestIdx]
	pic := picked.PicURL
	if pic == "" || strings.Contains(pic, "5639395138885805.jpg") {
		pic = picked.Img1v1URL
	}
	if pic == "" || strings.Contains(pic, "5639395138885805.jpg") {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "网易云歌手页为默认占位图"
		return "", trace
	}
	pic = strings.Replace(pic, "http://", "https://", 1)
	trace.OK = true
	trace.Detail = fmt.Sprintf("命中歌手「%s」高清头像", picked.Name)
	return pic, trace
}

func fetchNeteaseArtistByID(ctx context.Context, client *http.Client, artistID string) (string, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "网易云歌手详情"}
	u := fmt.Sprintf("https://music.163.com/api/v1/artist/%s", artistID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		trace.ErrorCode = "NETWORK_ERROR"
		trace.Detail = err.Error()
		return "", trace
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	req.Header.Set("Referer", "https://music.163.com/")
	resp, err := client.Do(req)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		trace.ErrorCode = code
		trace.Detail = msg
		return "", trace
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var parsed struct {
		Artist struct {
			Name      string `json:"name"`
			PicURL    string `json:"picUrl"`
			Img1v1URL string `json:"img1v1Url"`
		} `json:"artist"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析网易云歌手详情失败"
		return "", trace
	}
	pic := parsed.Artist.PicURL
	if pic == "" {
		pic = parsed.Artist.Img1v1URL
	}
	if pic == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "该歌手页面无头像"
		return "", trace
	}
	pic = strings.Replace(pic, "http://", "https://", 1)
	trace.OK = true
	trace.Detail = fmt.Sprintf("定向获取歌手「%s」头像成功", parsed.Artist.Name)
	return pic, trace
}

func searchDeezerArtistAvatar(ctx context.Context, client *http.Client, artistName string) (string, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "Deezer 歌手"}
	u := fmt.Sprintf("https://api.deezer.com/search/artist?q=%s&limit=5", url.QueryEscape(artistName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		trace.ErrorCode = "NETWORK_ERROR"
		trace.Detail = err.Error()
		return "", trace
	}
	req.Header.Set("User-Agent", "TagFlow/0.1")

	resp, err := client.Do(req)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		trace.ErrorCode = code
		trace.Detail = msg
		return "", trace
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(resp.StatusCode, nil)
		trace.ErrorCode = code
		trace.Detail = msg
		return "", trace
	}
	var parsed struct {
		Data []struct {
			Name       string `json:"name"`
			PictureXL  string `json:"picture_xl"`
			PictureBig string `json:"picture_big"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Data) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "Deezer 未搜到该歌手"
		return "", trace
	}
	bestIdx := 0
	bestSim := -1.0
	for i, a := range parsed.Data {
		sim := TextSimilarity(artistName, a.Name)
		if sim > bestSim {
			bestSim = sim
			bestIdx = i
		}
	}
	picked := parsed.Data[bestIdx]
	pic := picked.PictureXL
	if pic == "" {
		pic = picked.PictureBig
	}
	if pic == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "Deezer 返回空头像"
		return "", trace
	}
	trace.OK = true
	trace.Detail = fmt.Sprintf("命中歌手「%s」1000×1000 头像", picked.Name)
	return pic, trace
}

// Engine wrappers for AI endpoints
func (e *Engine) AnalyzeTrackAI(ctx context.Context, track model.Track, candidates []model.Candidate, settings model.AppSettings) (*model.AIAnalysis, model.SourceTrace) {
	e.Configure(settings.HTTPProxy)
	e.mu.RLock()
	client := e.httpClient
	e.mu.RUnlock()
	aiClient := NewHTTPClient(settings.HTTPProxy, 30*time.Second)
	if client == nil {
		client = aiClient
	}
	return AnalyzeTrackWithAI(ctx, track, candidates, settings, aiClient)
}

func (e *Engine) TestAI(ctx context.Context, settings model.AppSettings) (string, error) {
	aiClient := NewHTTPClient(settings.HTTPProxy, 15*time.Second)
	return TestAIConnection(ctx, settings, aiClient)
}
