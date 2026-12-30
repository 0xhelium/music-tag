package main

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
)

const defaultAPIBaseURL = "https://music-api.gdstudio.xyz/api.php"

type ProviderError struct {
	Kind       string
	Code       string
	Message    string
	RetryAfter time.Duration
	HTTPStatus int
}

func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func newErr(kind, code, message string, retry time.Duration) *ProviderError {
	return &ProviderError{Kind: kind, Code: code, Message: message, RetryAfter: retry}
}

func canceledErr() *ProviderError {
	return newErr("temporary", "CANCELED", "任务已取消", 0)
}

type Upstream struct {
	baseURL string
	api     *http.Client
	media   *http.Client
	limiter *RateLimiter
}

type UpstreamPlan struct {
	URL   string
	Audio AudioInfo
}

func NewUpstream(cfg Config) (*Upstream, error) {
	return newUpstreamWithRules(cfg, DefaultRateRules())
}

func newUpstreamWithRules(cfg Config, rules []RateRule) (*Upstream, error) {
	base := strings.TrimSpace(cfg.APIBaseURL)
	if base == "" {
		base = defaultAPIBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("api_base_url 必须是有效的 http/https 地址")
	}
	newTransport := func() *http.Transport {
		tr := &http.Transport{
			Proxy:                 nil,
			MaxIdleConns:          16,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   8 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
		}
		if proxy := strings.TrimSpace(cfg.HTTPProxy); proxy != "" {
			if pu, perr := url.Parse(proxy); perr == nil && (pu.Scheme == "http" || pu.Scheme == "https") && pu.Host != "" {
				tr.Proxy = http.ProxyURL(pu)
			}
		} else {
			tr.Proxy = http.ProxyFromEnvironment
		}
		return tr
	}
	return &Upstream{
		baseURL: base,
		api:     &http.Client{Transport: newTransport(), Timeout: 20 * time.Second},
		media:   &http.Client{Transport: newTransport()},
		limiter: NewRateLimiter(rules),
	}, nil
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

func (u *Upstream) doJSONOnce(ctx context.Context, params url.Values, out any) *ProviderError {
	fullURL := u.baseURL + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return newErr("invalid_response", "REQUEST_BUILD", err.Error(), 0)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "TagFlow-Provider-GDStudio/1.0")
	resp, err := u.api.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return canceledErr()
		}
		return newErr("temporary", "NETWORK_ERROR", "请求音乐接口失败: "+err.Error(), 0)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return newErr("temporary", "READ_ERROR", "读取音乐接口响应失败: "+err.Error(), 0)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retry := parseRetryAfter(resp.Header.Get("Retry-After"))
		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			if retry <= 0 {
				retry = 15 * time.Second
			}
			e := newErr("rate_limited", "RATE_LIMITED", "音乐接口访问频率超限", retry)
			e.HTTPStatus = resp.StatusCode
			return e
		case 521:
			if retry <= 0 {
				retry = 30 * time.Second
			}
			e := newErr("circuit_open", "UPSTREAM_OVERLOADED", "音乐接口过载熔断", retry)
			e.HTTPStatus = resp.StatusCode
			return e
		case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
			e := newErr("temporary", "UPSTREAM_BUSY", "音乐接口服务器繁忙", retry)
			e.HTTPStatus = resp.StatusCode
			return e
		case http.StatusNotFound:
			e := newErr("not_found", "NOT_FOUND", "音乐接口未找到对应资源", 0)
			e.HTTPStatus = resp.StatusCode
			return e
		default:
			e := newErr("upstream_rejected", "HTTP_"+strconv.Itoa(resp.StatusCode), "音乐接口返回异常状态: "+strconv.Itoa(resp.StatusCode), 0)
			e.HTTPStatus = resp.StatusCode
			return e
		}
	}
	if err := json.Unmarshal(body, out); err != nil {
		preview := strings.TrimSpace(string(body))
		if len(preview) > 200 {
			preview = preview[:200]
		}
		return newErr("invalid_response", "PARSE_ERROR", "音乐接口返回格式无法解析: "+preview, 0)
	}
	return nil
}

func (u *Upstream) doJSON(ctx context.Context, params url.Values, out any) *ProviderError {
	return retryCall(ctx, u.limiter, func(ctx context.Context) *ProviderError {
		return u.doJSONOnce(ctx, params, out)
	})
}

func retryCall(ctx context.Context, limiter *RateLimiter, fn func(context.Context) *ProviderError) *ProviderError {
	for attempt := 0; ; attempt++ {
		if err := limiter.Wait(ctx); err != nil {
			return canceledErr()
		}
		perr := fn(ctx)
		if perr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return canceledErr()
		}
		maxRetries := 3
		delay := 2 * time.Second * time.Duration(1<<min(attempt, 4))
		switch perr.Kind {
		case "rate_limited":
			maxRetries = 6
			delay = perr.RetryAfter
			if delay <= 0 {
				delay = 15 * time.Second
			}
			if delay > 5*time.Minute {
				delay = 5 * time.Minute
			}
		case "circuit_open":
			maxRetries = 2
			delay = perr.RetryAfter
			if delay <= 0 {
				delay = 30 * time.Second
			}
			if delay > 5*time.Minute {
				delay = 5 * time.Minute
			}
		case "temporary":
			if delay > 30*time.Second {
				delay = 30 * time.Second
			}
		default:
			return perr
		}
		if attempt >= maxRetries {
			return perr
		}
		limiter.Pause(delay)
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return canceledErr()
		case <-t.C:
		}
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

type gdSearchItem struct {
	ID      json.RawMessage `json:"id"`
	Name    string          `json:"name"`
	Artist  flexibleStrings `json:"artist"`
	Album   string          `json:"album"`
	PicID   json.RawMessage `json:"pic_id"`
	LyricID json.RawMessage `json:"lyric_id"`
	Source  string          `json:"source"`
}

func (u *Upstream) Search(ctx context.Context, req SearchRequest) ([]Candidate, *ProviderError) {
	source := strings.TrimSpace(req.Source)
	switch source {
	case "netease", "joox", "bilibili":
	default:
		return nil, newErr("unsupported", "UNSUPPORTED_SOURCE", "不支持的音源: "+source, 0)
	}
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
	params.Set("source", source)
	params.Set("name", strings.TrimSpace(req.Keyword))
	params.Set("count", strconv.Itoa(limit))
	params.Set("pages", strconv.Itoa(page))
	var raw json.RawMessage
	if e := u.doJSON(ctx, params, &raw); e != nil {
		return nil, e
	}
	var items []gdSearchItem
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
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
				return nil, newErr("invalid_response", "UPSTREAM_MESSAGE", msg, 0)
			}
		}
	} else if err := json.Unmarshal(raw, &items); err != nil {
		return nil, newErr("invalid_response", "PARSE_ERROR", "搜索响应解析失败: "+err.Error(), 0)
	}
	out := make([]Candidate, 0, len(items))
	for _, it := range items {
		src := it.Source
		if src == "" {
			src = source
		}
		c := Candidate{
			Source: src, RemoteID: rawIDString(it.ID), Title: strings.TrimSpace(it.Name),
			Artists: append([]string(nil), it.Artist...), Album: strings.TrimSpace(it.Album),
			PicID: rawIDString(it.PicID), LyricID: rawIDString(it.LyricID),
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

func (u *Upstream) Resolve(ctx context.Context, req ResolveRequest) (*UpstreamPlan, *ProviderError) {
	params := url.Values{}
	params.Set("types", "url")
	params.Set("source", req.Source)
	params.Set("id", req.RemoteID)
	params.Set("br", req.QualityID)
	var res gdURLResponse
	if e := u.doJSON(ctx, params, &res); e != nil {
		return nil, e
	}
	if strings.TrimSpace(res.URL) == "" {
		return nil, newErr("not_found", "EMPTY_URL", "音乐接口未返回可下载链接（可能暂无版权或该音质不可用）", 0)
	}
	return &UpstreamPlan{
		URL:   strings.TrimSpace(res.URL),
		Audio: AudioInfo{BitrateKbps: int(res.Br), SizeBytes: int64(res.Size) * 1024},
	}, nil
}

type gdLyricsResponse struct {
	Lyric  string `json:"lyric"`
	Tlyric string `json:"tlyric"`
	Error  string `json:"error"`
	Msg    string `json:"msg"`
}

func (u *Upstream) FetchLyrics(ctx context.Context, source, lyricID string) (*LyricsResponse, *ProviderError) {
	params := url.Values{}
	params.Set("types", "lyric")
	params.Set("source", source)
	params.Set("id", lyricID)
	var res gdLyricsResponse
	if e := u.doJSON(ctx, params, &res); e != nil {
		return nil, e
	}
	if res.Error != "" {
		return nil, newErr("not_found", "LYRIC_UNAVAILABLE", res.Error, 0)
	}
	return &LyricsResponse{Text: res.Lyric, Translation: res.Tlyric}, nil
}

type gdPicResponse struct {
	URL string `json:"url"`
}

func (u *Upstream) FetchArtwork(ctx context.Context, source, picID string) ([]byte, *ProviderError) {
	params := url.Values{}
	params.Set("types", "pic")
	params.Set("source", source)
	params.Set("id", picID)
	params.Set("size", "500")
	var res gdPicResponse
	if e := u.doJSON(ctx, params, &res); e != nil {
		return nil, e
	}
	if strings.TrimSpace(res.URL) == "" {
		return nil, newErr("not_found", "ARTWORK_UNAVAILABLE", "该曲目暂无专辑封面", 0)
	}
	imgURL := strings.TrimSpace(res.URL)
	var lastErr *ProviderError
	for attempt := 0; attempt < 2; attempt++ {
		resp, err := u.OpenMedia(ctx, imgURL)
		if err != nil {
			lastErr = err
		} else {
			data, rerr := io.ReadAll(io.LimitReader(resp.Body, 12<<20+1))
			_ = resp.Body.Close()
			if rerr != nil {
				lastErr = newErr("temporary", "ARTWORK_READ", "读取封面失败: "+rerr.Error(), 0)
			} else if len(data) > 12<<20 {
				return nil, newErr("unsupported", "ARTWORK_SIZE_LIMIT", "封面图片超过体积限制", 0)
			} else if len(data) == 0 {
				lastErr = newErr("invalid_response", "ARTWORK_EMPTY", "封面图片为空", 0)
			} else {
				return data, nil
			}
		}
		if ctx.Err() != nil {
			return nil, canceledErr()
		}
		if attempt == 0 {
			select {
			case <-ctx.Done():
				return nil, canceledErr()
			case <-time.After(800 * time.Millisecond):
			}
		}
	}
	return nil, lastErr
}

func (u *Upstream) OpenMedia(ctx context.Context, rawURL string) (*http.Response, *ProviderError) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, newErr("unsupported", "UNSAFE_URL", "音频或封面地址无效", 0)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, newErr("invalid_response", "BAD_MEDIA_URL", err.Error(), 0)
	}
	req.Header.Set("User-Agent", "TagFlow-Provider-GDStudio/1.0")
	resp, err := u.media.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, canceledErr()
		}
		return nil, newErr("temporary", "MEDIA_NETWORK", "请求媒体资源失败: "+err.Error(), 0)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
			return nil, newErr("not_found", "DOWNLOAD_EXPIRED", fmt.Sprintf("音频下载链接已失效 (HTTP %d)", resp.StatusCode), 0)
		case http.StatusTooManyRequests:
			return nil, newErr("rate_limited", "DOWNLOAD_RATE_LIMITED", "音频服务器限流 (HTTP 429)", 10*time.Second)
		default:
			return nil, newErr("temporary", fmt.Sprintf("DOWNLOAD_HTTP_%d", resp.StatusCode), fmt.Sprintf("媒体资源请求失败 (HTTP %d)", resp.StatusCode), 0)
		}
	}
	return resp, nil
}

// Test performs one lightweight upstream search to verify endpoint and source.
func (u *Upstream) Test(ctx context.Context) (string, *ProviderError) {
	_, perr := u.Search(ctx, SearchRequest{Source: "netease", Keyword: "test", Limit: 1, Page: 1})
	if perr != nil {
		return "", perr
	}
	return "连接成功：音乐接口与网易云音源可以访问（本次测试消耗了一次搜索请求）", nil
}
