package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	subsonicAPIVersion = "1.16.1"
	subsonicClientName = "TagFlowNavidromeProvider"
	maxArtworkBytes    = 12 << 20
	maxMetaBodyBytes   = 8 << 20
)

type Upstream struct {
	baseURL  string
	username string
	password string
	api      *http.Client
	media    *http.Client

	mu      sync.Mutex
	reqHist []time.Time
}

type UpstreamPlan struct {
	RemoteID  string
	QualityID string
	Audio     AudioInfo
}

func NewUpstream(cfg Config) (*Upstream, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	if base == "" {
		return nil, fmt.Errorf("server_url 不能为空")
	}
	// Strip accidental trailing /rest so users pasting .../rest still work cleanly
	if strings.HasSuffix(strings.ToLower(base), "/rest") {
		base = base[:len(base)-len("/rest")]
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("server_url 必须是有效的 http/https 地址")
	}
	user := strings.TrimSpace(cfg.Username)
	if user == "" {
		return nil, fmt.Errorf("username 不能为空")
	}
	if cfg.Password == "" {
		return nil, fmt.Errorf("password 不能为空")
	}

	makeTransport := func(respTimeout time.Duration) *http.Transport {
		tr := &http.Transport{
			MaxIdleConns:          16,
			MaxIdleConnsPerHost:   6,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: respTimeout,
		}
		if bool(cfg.InsecureSkipVerify) {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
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
		baseURL:  base,
		username: user,
		password: cfg.Password,
		api: &http.Client{
			Transport: makeTransport(18 * time.Second),
			Timeout:   25 * time.Second,
		},
		media: &http.Client{
			Transport: makeTransport(30 * time.Second),
			// No total client timeout on media streaming; request context governs cancellation.
		},
	}, nil
}

// waitSlot enforces a polite in-process sliding window (20 req / 10s) matching manifest rate_rules.
func (u *Upstream) waitSlot(ctx context.Context) error {
	const (
		window = 10 * time.Second
		limit  = 20
	)
	for {
		u.mu.Lock()
		now := time.Now()
		cutoff := now.Add(-window)
		kept := u.reqHist[:0]
		for _, ts := range u.reqHist {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		u.reqHist = kept
		if len(u.reqHist) < limit {
			u.reqHist = append(u.reqHist, now)
			u.mu.Unlock()
			return nil
		}
		wait := u.reqHist[0].Add(window).Sub(now) + 25*time.Millisecond
		u.mu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func randomSalt() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}

// buildSubsonicURL builds an authenticated Subsonic REST endpoint URL using MD5 salted token auth.
// Never log the returned URL because it carries auth parameters.
func (u *Upstream) buildSubsonicURL(endpoint string, extra url.Values) string {
	salt := randomSalt()
	sum := md5.Sum([]byte(u.password + salt))
	token := hex.EncodeToString(sum[:])

	q := url.Values{}
	q.Set("u", u.username)
	q.Set("t", token)
	q.Set("s", salt)
	q.Set("v", subsonicAPIVersion)
	q.Set("c", subsonicClientName)
	q.Set("f", "json")
	for k, vals := range extra {
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	return fmt.Sprintf("%s/rest/%s?%s", u.baseURL, endpoint, q.Encode())
}

type subsonicError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type subsonicArtistRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type subsonicSong struct {
	ID            string              `json:"id"`
	Title         string              `json:"title"`
	Album         string              `json:"album"`
	Artist        string              `json:"artist"`
	DisplayArtist string              `json:"displayArtist"`
	Artists       []subsonicArtistRef `json:"artists"`
	CoverArt      string              `json:"coverArt"`
	Size          int64               `json:"size"`
	BitRate       int                 `json:"bitRate"`
	Suffix        string              `json:"suffix"`
	ContentType   string              `json:"contentType"`
	Duration      int                 `json:"duration"`
}

type subsonicStructuredLine struct {
	Start int64  `json:"start"`
	Value string `json:"value"`
}

type subsonicStructuredLyrics struct {
	DisplayArtist string                   `json:"displayArtist"`
	DisplayTitle  string                   `json:"displayTitle"`
	Lang          string                   `json:"lang"`
	Synced        bool                     `json:"synced"`
	Line          []subsonicStructuredLine `json:"line"`
}

type subsonicEnvelope struct {
	Response struct {
		Status        string         `json:"status"`
		Version       string         `json:"version"`
		Type          string         `json:"type"`
		ServerVersion string         `json:"serverVersion"`
		OpenSubsonic  bool           `json:"openSubsonic"`
		Error         *subsonicError `json:"error"`
		Song          *subsonicSong  `json:"song"`
		SearchResult3 *struct {
			Song []subsonicSong `json:"song"`
		} `json:"searchResult3"`
		LyricsList *struct {
			StructuredLyrics []subsonicStructuredLyrics `json:"structuredLyrics"`
		} `json:"lyricsList"`
		Lyrics *struct {
			Artist string `json:"artist"`
			Title  string `json:"title"`
			Value  string `json:"value"`
		} `json:"lyrics"`
	} `json:"subsonic-response"`
}

func mapSubsonicError(e *subsonicError) *ProviderError {
	if e == nil {
		return newErr("invalid_response", "SUBSONIC_ERROR", "Navidrome 返回了未知错误", 0)
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = fmt.Sprintf("Subsonic 错误码 %d", e.Code)
	}
	switch e.Code {
	case 40, 41, 42, 43, 44:
		return newErr("upstream_rejected", "SUBSONIC_AUTH_FAILED", "Navidrome 认证失败（请检查用户名或密码）: "+msg, 0)
	case 50:
		return newErr("upstream_rejected", "SUBSONIC_FORBIDDEN", "Navidrome 账户无该操作权限: "+msg, 0)
	case 70:
		return newErr("not_found", "SUBSONIC_NOT_FOUND", "Navidrome 未找到对应资源: "+msg, 0)
	default:
		return newErr("invalid_response", fmt.Sprintf("SUBSONIC_%d", e.Code), "Navidrome 返回错误: "+msg, 0)
	}
}

func (u *Upstream) doSubsonicJSON(ctx context.Context, endpoint string, extra url.Values) (*subsonicEnvelope, *ProviderError) {
	const maxAttempts = 2
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := u.waitSlot(ctx); err != nil {
			return nil, newErr("temporary", "CANCELED", "任务已取消", 0)
		}
		reqURL := u.buildSubsonicURL(endpoint, extra)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, newErr("invalid_response", "REQ_BUILD", "构造请求失败", 0)
		}
		req.Header.Set("Accept", "application/json")

		resp, err := u.api.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, newErr("temporary", "CANCELED", "请求超时或已取消", 0)
			}
			if attempt+1 < maxAttempts {
				select {
				case <-ctx.Done():
					return nil, newErr("temporary", "CANCELED", "任务已取消", 0)
				case <-time.After(600 * time.Millisecond):
					continue
				}
			}
			return nil, newErr("temporary", "NETWORK_ERROR", "连接 Navidrome 失败: "+sanitizeErr(err), 0)
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetaBodyBytes))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, newErr("temporary", "READ_ERROR", "读取 Navidrome 响应失败", 0)
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			return nil, newErr("rate_limited", "RATE_LIMITED", "Navidrome 返回 429 请求过于频繁", 5*time.Second)
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, newErr("upstream_rejected", fmt.Sprintf("HTTP_%d", resp.StatusCode), fmt.Sprintf("Navidrome 拒绝访问 (HTTP %d)", resp.StatusCode), 0)
		}
		if resp.StatusCode >= 500 {
			if attempt+1 < maxAttempts {
				select {
				case <-ctx.Done():
					return nil, newErr("temporary", "CANCELED", "任务已取消", 0)
				case <-time.After(800 * time.Millisecond):
					continue
				}
			}
			return nil, newErr("temporary", fmt.Sprintf("HTTP_%d", resp.StatusCode), fmt.Sprintf("Navidrome 服务暂时不可用 (HTTP %d)", resp.StatusCode), 3*time.Second)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, newErr("invalid_response", fmt.Sprintf("HTTP_%d", resp.StatusCode), fmt.Sprintf("Navidrome 返回异常状态码 (HTTP %d)", resp.StatusCode), 0)
		}

		var env subsonicEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, newErr("invalid_response", "JSON_PARSE", "Navidrome 响应不是有效的 Subsonic JSON（请检查服务器地址是否正确）", 0)
		}
		if strings.ToLower(env.Response.Status) != "ok" {
			return nil, mapSubsonicError(env.Response.Error)
		}
		return &env, nil
	}
	return nil, newErr("temporary", "RETRY_EXHAUSTED", "Navidrome 请求重试耗尽", 0)
}

// sanitizeErr strips query parameters (which carry Subsonic auth tokens) from standard Go net/url errors.
func sanitizeErr(err error) string {
	if err == nil {
		return ""
	}
	if uerr, ok := err.(*url.Error); ok {
		return uerr.Op + ": " + uerr.Err.Error()
	}
	s := err.Error()
	if idx := strings.Index(s, "?"); idx > 0 {
		return s[:idx] + "?<redacted>"
	}
	return s
}

func (u *Upstream) Test(ctx context.Context) (string, *ProviderError) {
	env, perr := u.doSubsonicJSON(ctx, "ping.view", nil)
	if perr != nil {
		return "", perr
	}
	srvType := strings.TrimSpace(env.Response.Type)
	if srvType == "" {
		srvType = "Subsonic"
	}
	ver := strings.TrimSpace(env.Response.ServerVersion)
	if ver == "" {
		ver = strings.TrimSpace(env.Response.Version)
	}
	if ver != "" {
		return fmt.Sprintf("连接成功（%s %s，Subsonic API %s）", srvType, ver, env.Response.Version), nil
	}
	return fmt.Sprintf("连接成功（%s）", srvType), nil
}

func extractSongArtists(s subsonicSong) []string {
	if len(s.Artists) > 0 {
		out := make([]string, 0, len(s.Artists))
		seen := make(map[string]bool)
		for _, a := range s.Artists {
			name := strings.TrimSpace(a.Name)
			if name == "" {
				continue
			}
			k := strings.ToLower(name)
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, name)
		}
		if len(out) > 0 {
			return out
		}
	}
	raw := strings.TrimSpace(s.Artist)
	if raw == "" {
		raw = strings.TrimSpace(s.DisplayArtist)
	}
	if raw == "" {
		return nil
	}
	return []string{raw}
}

func (u *Upstream) Search(ctx context.Context, req SearchRequest) ([]Candidate, *ProviderError) {
	kw := strings.TrimSpace(req.Keyword)
	if kw == "" {
		return []Candidate{}, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 10
	} else if limit > 50 {
		limit = 50
	}
	page := req.Page
	if page <= 0 {
		page = 1
	}
	offset := (page - 1) * limit

	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "navidrome"
	}

	params := url.Values{}
	params.Set("query", kw)
	params.Set("songCount", strconv.Itoa(limit))
	params.Set("songOffset", strconv.Itoa(offset))
	params.Set("artistCount", "0")
	params.Set("albumCount", "0")

	env, perr := u.doSubsonicJSON(ctx, "search3.view", params)
	if perr != nil {
		return nil, perr
	}
	if env.Response.SearchResult3 == nil || len(env.Response.SearchResult3.Song) == 0 {
		return []Candidate{}, nil
	}

	out := make([]Candidate, 0, len(env.Response.SearchResult3.Song))
	for _, song := range env.Response.SearchResult3.Song {
		id := strings.TrimSpace(song.ID)
		title := strings.TrimSpace(song.Title)
		if id == "" || title == "" {
			continue
		}
		picID := strings.TrimSpace(song.CoverArt)
		if picID == "" {
			picID = id
		}
		out = append(out, Candidate{
			Source:   source,
			RemoteID: id,
			Title:    title,
			Artists:  extractSongArtists(song),
			Album:    strings.TrimSpace(song.Album),
			PicID:    picID,
			LyricID:  id,
		})
	}
	return out, nil
}

func normalizeQualityID(q string) string {
	switch strings.TrimSpace(strings.ToLower(q)) {
	case "", "raw":
		return "raw"
	case "320", "192", "128":
		return strings.TrimSpace(strings.ToLower(q))
	default:
		return "raw"
	}
}

func (u *Upstream) Resolve(ctx context.Context, req ResolveRequest) (UpstreamPlan, *ProviderError) {
	remoteID := strings.TrimSpace(req.RemoteID)
	if remoteID == "" {
		return UpstreamPlan{}, newErr("invalid_response", "MISSING_ID", "缺少曲目 ID", 0)
	}
	quality := normalizeQualityID(req.QualityID)

	params := url.Values{}
	params.Set("id", remoteID)
	env, perr := u.doSubsonicJSON(ctx, "getSong.view", params)
	if perr != nil {
		return UpstreamPlan{}, perr
	}
	if env.Response.Song == nil {
		return UpstreamPlan{}, newErr("not_found", "SONG_NOT_FOUND", "Navidrome 未找到该曲目", 0)
	}
	song := env.Response.Song

	audio := AudioInfo{
		BitrateKbps: song.BitRate,
		FormatHint:  strings.ToLower(strings.TrimSpace(song.Suffix)),
		SizeBytes:   song.Size,
	}
	if quality != "raw" {
		br, _ := strconv.Atoi(quality)
		audio.BitrateKbps = br
		audio.FormatHint = "mp3"
		audio.SizeBytes = 0 // Exact transcoded byte size is not known upfront
	}

	return UpstreamPlan{
		RemoteID:  remoteID,
		QualityID: quality,
		Audio:     audio,
	}, nil
}

func (u *Upstream) openSubsonicStream(ctx context.Context, endpoint string, params url.Values) (*http.Response, *ProviderError) {
	if err := u.waitSlot(ctx); err != nil {
		return nil, newErr("temporary", "CANCELED", "任务已取消", 0)
	}
	reqURL := u.buildSubsonicURL(endpoint, params)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, newErr("invalid_response", "REQ_BUILD", "构造下载请求失败", 0)
	}

	resp, err := u.media.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, newErr("temporary", "CANCELED", "下载超时或已取消", 0)
		}
		return nil, newErr("temporary", "STREAM_OPEN", "打开 Navidrome 音频流失败: "+sanitizeErr(err), 0)
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		_ = resp.Body.Close()
		return nil, newErr("rate_limited", "RATE_LIMITED", "Navidrome 下载限流 (HTTP 429)", 5*time.Second)
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, newErr("not_found", "STREAM_NOT_FOUND", "Navidrome 曲目音频不存在 (HTTP 404)", 0)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_ = resp.Body.Close()
		return nil, newErr("upstream_rejected", fmt.Sprintf("HTTP_%d", resp.StatusCode), fmt.Sprintf("Navidrome 拒绝下载 (HTTP %d)", resp.StatusCode), 0)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, newErr("temporary", fmt.Sprintf("HTTP_%d", resp.StatusCode), fmt.Sprintf("Navidrome 音频流响应异常 (HTTP %d)", resp.StatusCode), 2*time.Second)
	}

	// Subsonic returns HTTP 200 with application/json or XML when an API-level error occurs!
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") || strings.Contains(ct, "text/xml") || strings.Contains(ct, "application/xml") || strings.Contains(ct, "text/html") {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		var env subsonicEnvelope
		if err := json.Unmarshal(body, &env); err == nil && env.Response.Error != nil {
			return nil, mapSubsonicError(env.Response.Error)
		}
		return nil, newErr("invalid_response", "NON_AUDIO_RESPONSE", "Navidrome 返回了非音频内容 ("+ct+")", 0)
	}

	return resp, nil
}

// OpenMedia opens the audio byte stream from Navidrome.
// For "raw", it tries download.view first and falls back to stream.view?format=raw if the user lacks the download role.
func (u *Upstream) OpenMedia(ctx context.Context, remoteID, qualityID string) (*http.Response, *ProviderError) {
	quality := normalizeQualityID(qualityID)
	if quality == "raw" {
		params := url.Values{}
		params.Set("id", remoteID)
		resp, perr := u.openSubsonicStream(ctx, "download.view", params)
		if perr == nil {
			return resp, nil
		}
		// Fallback to stream.view?format=raw when download role is disabled on the Navidrome account
		if perr.Kind == "upstream_rejected" || perr.Code == "SUBSONIC_FORBIDDEN" {
			streamParams := url.Values{}
			streamParams.Set("id", remoteID)
			streamParams.Set("format", "raw")
			return u.openSubsonicStream(ctx, "stream.view", streamParams)
		}
		return nil, perr
	}

	params := url.Values{}
	params.Set("id", remoteID)
	params.Set("format", "mp3")
	params.Set("maxBitRate", quality)
	return u.openSubsonicStream(ctx, "stream.view", params)
}

func formatStructuredLyrics(sl subsonicStructuredLyrics) string {
	if len(sl.Line) == 0 {
		return ""
	}
	lines := make([]string, 0, len(sl.Line))
	for _, ln := range sl.Line {
		val := strings.TrimSpace(ln.Value)
		if sl.Synced {
			ms := ln.Start
			if ms < 0 {
				ms = 0
			}
			mins := ms / 60000
			secs := (ms % 60000) / 1000
			centis := (ms % 1000) / 10
			lines = append(lines, fmt.Sprintf("[%02d:%02d.%02d]%s", mins, secs, centis, val))
		} else if val != "" {
			lines = append(lines, val)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func (u *Upstream) FetchLyrics(ctx context.Context, lyricID string) (LyricsResponse, *ProviderError) {
	id := strings.TrimSpace(lyricID)
	if id == "" {
		return LyricsResponse{}, newErr("not_found", "LYRICS_NOT_FOUND", "缺少歌词 ID", 0)
	}

	// 1. OpenSubsonic getLyricsBySongId.view (supported natively by Navidrome)
	params := url.Values{}
	params.Set("id", id)
	if env, perr := u.doSubsonicJSON(ctx, "getLyricsBySongId.view", params); perr == nil &&
		env.Response.LyricsList != nil && len(env.Response.LyricsList.StructuredLyrics) > 0 {
		var text, trans string
		for _, sl := range env.Response.LyricsList.StructuredLyrics {
			formatted := formatStructuredLyrics(sl)
			if formatted == "" {
				continue
			}
			if text == "" {
				text = formatted
			} else if trans == "" {
				trans = formatted
				break
			}
		}
		if text != "" {
			return LyricsResponse{Text: text, Translation: trans}, nil
		}
	}

	// 2. Fallback to legacy getLyrics.view?artist=...&title=... via getSong.view
	songEnv, perr := u.doSubsonicJSON(ctx, "getSong.view", params)
	if perr == nil && songEnv.Response.Song != nil {
		lp := url.Values{}
		if a := strings.TrimSpace(songEnv.Response.Song.Artist); a != "" {
			lp.Set("artist", a)
		}
		if t := strings.TrimSpace(songEnv.Response.Song.Title); t != "" {
			lp.Set("title", t)
		}
		if lEnv, lErr := u.doSubsonicJSON(ctx, "getLyrics.view", lp); lErr == nil &&
			lEnv.Response.Lyrics != nil && strings.TrimSpace(lEnv.Response.Lyrics.Value) != "" {
			return LyricsResponse{Text: strings.TrimSpace(lEnv.Response.Lyrics.Value)}, nil
		}
	}

	return LyricsResponse{}, newErr("not_found", "LYRICS_NOT_FOUND", "Navidrome 未找到该曲目歌词", 0)
}

func (u *Upstream) FetchArtwork(ctx context.Context, picID string) ([]byte, string, *ProviderError) {
	id := strings.TrimSpace(picID)
	if id == "" {
		return nil, "", newErr("not_found", "ARTWORK_NOT_FOUND", "缺少封面 ID", 0)
	}
	if err := u.waitSlot(ctx); err != nil {
		return nil, "", newErr("temporary", "CANCELED", "任务已取消", 0)
	}

	params := url.Values{}
	params.Set("id", id)
	reqURL := u.buildSubsonicURL("getCoverArt.view", params)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, "", newErr("invalid_response", "REQ_BUILD", "构造封面请求失败", 0)
	}

	resp, err := u.api.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", newErr("temporary", "CANCELED", "获取封面超时或已取消", 0)
		}
		return nil, "", newErr("temporary", "ARTWORK_FETCH", "获取 Navidrome 封面失败: "+sanitizeErr(err), 0)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, "", newErr("not_found", "ARTWORK_NOT_FOUND", "Navidrome 未找到该曲目封面", 0)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", newErr("temporary", fmt.Sprintf("HTTP_%d", resp.StatusCode), fmt.Sprintf("获取封面异常 (HTTP %d)", resp.StatusCode), 0)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArtworkBytes+1))
	if err != nil {
		return nil, "", newErr("temporary", "ARTWORK_READ", "读取封面失败", 0)
	}
	if len(data) == 0 {
		return nil, "", newErr("not_found", "ARTWORK_EMPTY", "Navidrome 返回空封面", 0)
	}
	if len(data) > maxArtworkBytes {
		return nil, "", newErr("invalid_response", "ARTWORK_TOO_LARGE", "封面体积超过 12 MiB 限制", 0)
	}

	// Guard against Subsonic JSON/XML error payloads inside HTTP 200
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") || strings.Contains(ct, "xml") || bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		var env subsonicEnvelope
		if err := json.Unmarshal(data, &env); err == nil && env.Response.Error != nil {
			return nil, "", mapSubsonicError(env.Response.Error)
		}
		return nil, "", newErr("not_found", "ARTWORK_NOT_FOUND", "Navidrome 未返回有效图片", 0)
	}

	detected := http.DetectContentType(data)
	isWebP := len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
	if !strings.HasPrefix(detected, "image/") && !isWebP {
		return nil, "", newErr("invalid_response", "ARTWORK_INVALID", "封面内容不是受支持的图片格式", 0)
	}
	if isWebP {
		detected = "image/webp"
	}
	return data, detected, nil
}
