package download

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

const defaultGDStudioBaseURL = "https://music-api.gdstudio.xyz/api.php"

// GDStudioProvider adapts the gdstudio API family. The concrete music sources
// (netease/joox/bilibili) are internal options exposed through its descriptor.
type GDStudioProvider struct {
	baseURL string
	client  *http.Client
}

func NewGDStudioProvider(client *http.Client) *GDStudioProvider {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &GDStudioProvider{baseURL: defaultGDStudioBaseURL, client: client}
}

func (p *GDStudioProvider) Descriptor() ProviderDescriptor {
	return ProviderDescriptor{
		ID:             "gdstudio",
		Name:           "GD Studio 音乐源",
		Version:        "1",
		DefaultQuality: "320",
		Sources: []SourceOption{
			{Key: "netease", Name: "网易云音乐"},
			{Key: "joox", Name: "JOOX"},
			{Key: "bilibili", Name: "哔哩哔哩"},
		},
		Qualities: []QualityOption{
			{ID: "128", Label: "标准 128K", BitrateKbps: 128},
			{ID: "192", Label: "较高 192K", BitrateKbps: 192},
			{ID: "320", Label: "高品质 320K", BitrateKbps: 320},
			{ID: "740", Label: "无损 16bit", BitrateKbps: 740, Lossless: true},
			{ID: "999", Label: "无损 24bit", BitrateKbps: 999, Lossless: true},
		},
		RateRules: []RateRule{
			{WindowSeconds: 10, Limit: 5},
			{WindowSeconds: 60, Limit: 10},
		},
		Capabilities: []string{"search", "download", "lyrics", "cover"},
	}
}

type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	s = strings.Trim(s, `"`)
	if s == "" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	*f = flexInt(v)
	return nil
}

type flexibleStrings []string

func (f *flexibleStrings) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*f = nil
		return nil
	}
	if trimmed[0] == '[' {
		var arr []string
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return err
		}
		*f = arr
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*f = []string{s}
		return nil
	}
	return fmt.Errorf("expected string or string array")
}

func (p *GDStudioProvider) doJSON(ctx context.Context, params url.Values, out any) *ProviderError {
	u := p.baseURL + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return newProviderError(ErrInvalidResponse, "REQUEST_BUILD", err.Error(), 0)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "TagFlow/0.1 (music downloader)")

	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return newProviderError(ErrTemporary, "CANCELED", ctx.Err().Error(), 0)
		}
		return newProviderError(ErrTemporary, "NETWORK_ERROR", "请求音乐接口失败: "+err.Error(), 0)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return newProviderError(ErrTemporary, "READ_ERROR", "读取音乐接口响应失败: "+err.Error(), 0)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			if retryAfter <= 0 {
				retryAfter = 15 * time.Second
			}
			e := newProviderError(ErrRateLimited, "RATE_LIMITED", "音乐接口访问频率超限", retryAfter)
			e.HTTPStatus = resp.StatusCode
			return e
		case 521:
			if retryAfter <= 0 {
				retryAfter = 30 * time.Second
			}
			e := newProviderError(ErrCircuitOpen, "UPSTREAM_OVERLOADED", "音乐接口过载熔断", retryAfter)
			e.HTTPStatus = resp.StatusCode
			return e
		case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
			e := newProviderError(ErrTemporary, "UPSTREAM_BUSY", "音乐接口服务器繁忙", retryAfter)
			e.HTTPStatus = resp.StatusCode
			return e
		case http.StatusNotFound:
			e := newProviderError(ErrNotFound, "NOT_FOUND", "音乐接口未找到对应资源", 0)
			e.HTTPStatus = resp.StatusCode
			return e
		default:
			e := newProviderError(ErrUpstreamReject, "HTTP_"+strconv.Itoa(resp.StatusCode), "音乐接口返回异常状态: "+strconv.Itoa(resp.StatusCode), 0)
			e.HTTPStatus = resp.StatusCode
			return e
		}
	}
	if err := json.Unmarshal(body, out); err != nil {
		preview := strings.TrimSpace(string(body))
		if len(preview) > 200 {
			preview = preview[:200]
		}
		return newProviderError(ErrInvalidResponse, "PARSE_ERROR", "音乐接口返回格式无法解析: "+preview, 0)
	}
	return nil
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

type gdSearchItem struct {
	ID      json.RawMessage `json:"id"`
	Name    string          `json:"name"`
	Artist  flexibleStrings `json:"artist"`
	Album   string          `json:"album"`
	PicID   json.RawMessage `json:"pic_id"`
	LyricID json.RawMessage `json:"lyric_id"`
	Source  string          `json:"source"`
}

func rawIDString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return strings.Trim(s, `"`)
}

func (p *GDStudioProvider) Search(ctx context.Context, req SearchRequest) ([]model.DownloadCandidate, *ProviderError) {
	limit := req.Limit
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	page := req.Page
	if page <= 0 {
		page = 1
	}
	params := url.Values{}
	params.Set("types", "search")
	params.Set("source", req.Source)
	params.Set("name", req.Keyword)
	params.Set("count", strconv.Itoa(limit))
	params.Set("pages", strconv.Itoa(page))

	var raw json.RawMessage
	if e := p.doJSON(ctx, params, &raw); e != nil {
		return nil, e
	}
	var items []gdSearchItem
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		// Tolerate a few common wrapper envelopes without making them part of the core contract.
		var wrapped struct {
			Data   json.RawMessage `json:"data"`
			Result json.RawMessage `json:"result"`
			Songs  json.RawMessage `json:"songs"`
			Error  string          `json:"error"`
			Msg    string          `json:"msg"`
		}
		if json.Unmarshal(raw, &wrapped) == nil {
			switch {
			case len(wrapped.Data) > 0:
				_ = json.Unmarshal(wrapped.Data, &items)
			case len(wrapped.Result) > 0:
				_ = json.Unmarshal(wrapped.Result, &items)
			case len(wrapped.Songs) > 0:
				_ = json.Unmarshal(wrapped.Songs, &items)
			}
			if len(items) == 0 && (wrapped.Error != "" || wrapped.Msg != "") {
				msg := wrapped.Error
				if msg == "" {
					msg = wrapped.Msg
				}
				return nil, newProviderError(ErrInvalidResponse, "UPSTREAM_MESSAGE", msg, 0)
			}
		}
	} else if err := json.Unmarshal(raw, &items); err != nil {
		return nil, newProviderError(ErrInvalidResponse, "PARSE_ERROR", "搜索响应解析失败: "+err.Error(), 0)
	}

	out := make([]model.DownloadCandidate, 0, len(items))
	for _, it := range items {
		source := it.Source
		if source == "" {
			source = req.Source
		}
		artists := append([]string(nil), it.Artist...)
		c := model.DownloadCandidate{
			ProviderID: p.Descriptor().ID,
			Source:     source,
			RemoteID:   rawIDString(it.ID),
			Title:      strings.TrimSpace(it.Name),
			Artists:    artists,
			Album:      strings.TrimSpace(it.Album),
			PicID:      rawIDString(it.PicID),
			LyricID:    rawIDString(it.LyricID),
		}
		if c.RemoteID == "" || c.Title == "" {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

type gdURLResponse struct {
	URL  string  `json:"url"`
	Br   flexInt `json:"br"`
	Size flexInt `json:"size"`
}

func (p *GDStudioProvider) Resolve(ctx context.Context, req ResolveRequest) (*DownloadPlan, *ProviderError) {
	params := url.Values{}
	params.Set("types", "url")
	params.Set("source", req.Source)
	params.Set("id", req.RemoteID)
	params.Set("br", req.QualityID)
	var res gdURLResponse
	if e := p.doJSON(ctx, params, &res); e != nil {
		return nil, e
	}
	if strings.TrimSpace(res.URL) == "" {
		return nil, newProviderError(ErrNotFound, "EMPTY_URL", "音乐接口未返回可下载链接（可能暂无版权或该音质不可用）", 0)
	}
	return &DownloadPlan{
		Resources: []DownloadResource{{URL: strings.TrimSpace(res.URL)}},
		Audio: AudioInfo{
			BitrateKbps: int(res.Br),
			SizeBytes:   int64(res.Size) * 1024,
		},
	}, nil
}

type gdLyricsResponse struct {
	Lyric  string `json:"lyric"`
	Tlyric string `json:"tlyric"`
	Error  string `json:"error"`
	Msg    string `json:"msg"`
}

func (p *GDStudioProvider) FetchLyrics(ctx context.Context, source, lyricID string) (*Lyrics, *ProviderError) {
	params := url.Values{}
	params.Set("types", "lyric")
	params.Set("source", source)
	params.Set("id", lyricID)
	var res gdLyricsResponse
	if e := p.doJSON(ctx, params, &res); e != nil {
		return nil, e
	}
	if res.Error != "" {
		return nil, newProviderError(ErrNotFound, "LYRIC_UNAVAILABLE", res.Error, 0)
	}
	return &Lyrics{Text: res.Lyric, Translation: res.Tlyric}, nil
}

type gdPicResponse struct {
	URL   string `json:"url"`
	Error string `json:"error"`
	Msg   string `json:"msg"`
}

func (p *GDStudioProvider) FetchArtworkURL(ctx context.Context, source, picID string) (string, *ProviderError) {
	params := url.Values{}
	params.Set("types", "pic")
	params.Set("source", source)
	params.Set("id", picID)
	params.Set("size", "500")
	var res gdPicResponse
	if e := p.doJSON(ctx, params, &res); e != nil {
		return "", e
	}
	if strings.TrimSpace(res.URL) == "" {
		return "", newProviderError(ErrNotFound, "ARTWORK_UNAVAILABLE", "该曲目暂无专辑封面", 0)
	}
	return strings.TrimSpace(res.URL), nil
}
