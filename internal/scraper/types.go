package scraper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
)

type Query struct {
	TrackID    string
	FileName   string
	DirName    string
	Title      string
	Artist     string
	Album      string
	DurationMs int64
	IsLive     bool
	IsRemix    bool
	IsInst     bool
}

type Source interface {
	Name() string
	DisplayName() string
	Search(ctx context.Context, q Query) ([]model.Candidate, model.SourceTrace)
	SupportsURL(rawURL string) bool
	FetchByURL(ctx context.Context, rawURL string, track model.Track) ([]model.Candidate, model.SourceTrace)
}

type LyricsSource interface {
	FetchLyrics(ctx context.Context, q Query, chosen *model.Candidate, mergeTrans bool) (string, model.SourceTrace)
}

type RateLimiter struct {
	mu       sync.Mutex
	minBase  time.Duration
	interval time.Duration
	last     time.Time
}

func NewRateLimiter(interval time.Duration) *RateLimiter {
	return &RateLimiter{minBase: interval, interval: interval}
}

// SetInterval updates the polite minimum interval while never dropping below the source's safety floor.
func (r *RateLimiter) SetInterval(d time.Duration) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if d < r.minBase {
		d = r.minBase
	}
	r.interval = d
}

// Penalize pushes the shared cooldown window forward when a rate-limit or 5xx response occurs,
// so concurrent workers automatically pause before hitting the same source again.
func (r *RateLimiter) Penalize(backoff time.Duration) {
	if r == nil || backoff <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	target := now.Add(backoff)
	maxCap := now.Add(15 * time.Second)
	if target.After(maxCap) {
		target = maxCap
	}
	if target.After(r.last) {
		r.last = target
	}
}

func (r *RateLimiter) Wait(ctx context.Context) error {
	r.mu.Lock()
	now := time.Now()
	nextSlot := r.last.Add(r.interval)
	if nextSlot.Before(now) {
		nextSlot = now
	}
	wait := nextSlot.Sub(now)
	r.last = nextSlot
	r.mu.Unlock()

	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type RetryPolicy struct {
	MaxRetries  int
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
}

func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxRetries:  2,
		BaseBackoff: 1000 * time.Millisecond,
		MaxBackoff:  10 * time.Second,
	}
}

type HTTPResult struct {
	Body       []byte
	StatusCode int
	Retries    int
	LastReason string
}

func parseRetryAfter(h string, maxCap time.Duration) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil && secs > 0 {
		d := time.Duration(secs) * time.Second
		if d > maxCap {
			return maxCap
		}
		return d
	}
	if t, err := http.ParseTime(h); err == nil {
		d := time.Until(t)
		if d > 0 {
			if d > maxCap {
				return maxCap
			}
			return d
		}
	}
	return 0
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusForbidden ||
		status == 460 ||
		status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

// DoWithRetry executes an HTTP request with shared rate limiting, exponential backoff + jitter,
// Retry-After header support, and optional body-level rate-limit inspection (e.g. Netease code 405/406/-460).
func DoWithRetry(
	ctx context.Context,
	client *http.Client,
	limiter *RateLimiter,
	sourceName string,
	policy RetryPolicy,
	buildReq func() (*http.Request, error),
	bodyCheck func(status int, body []byte) (retry bool, reason string),
) (HTTPResult, error) {
	maxRetries := policy.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	baseBackoff := policy.BaseBackoff
	if baseBackoff <= 0 {
		baseBackoff = 1500 * time.Millisecond
	}
	maxBackoff := policy.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = 12 * time.Second
	}

	var lastRes HTTPResult
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if limiter != nil {
			if err := limiter.Wait(ctx); err != nil {
				return lastRes, err
			}
		}

		req, err := buildReq()
		if err != nil {
			return lastRes, err
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			lastRes.Retries = attempt
			lastRes.LastReason = err.Error()
			// Do not retry if caller context itself expired/cancelled
			if ctx.Err() != nil || attempt == maxRetries {
				return lastRes, err
			}
			wait := computeBackoff(baseBackoff, maxBackoff, attempt, 0)
			limiter.Penalize(wait)
			logger.Module("scraper").Warn("音源请求网络波动，退避重试",
				"source", sourceName,
				"attempt", attempt+1,
				"max_retries", maxRetries,
				"wait_ms", wait.Milliseconds(),
				"error", err.Error(),
			)
			if err := sleepWithContext(ctx, wait); err != nil {
				return lastRes, err
			}
			continue
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), maxBackoff)
		_ = resp.Body.Close()

		lastErr = readErr
		lastRes = HTTPResult{
			Body:       body,
			StatusCode: resp.StatusCode,
			Retries:    attempt,
		}

		shouldRetry := false
		reason := ""
		if readErr != nil {
			shouldRetry = true
			reason = readErr.Error()
		} else if isRetryableStatus(resp.StatusCode) {
			shouldRetry = true
			reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
		} else if bodyCheck != nil {
			shouldRetry, reason = bodyCheck(resp.StatusCode, body)
		}

		if !shouldRetry {
			return lastRes, nil
		}

		lastRes.LastReason = reason
		if attempt == maxRetries {
			return lastRes, readErr
		}

		wait := computeBackoff(baseBackoff, maxBackoff, attempt, retryAfter)
		limiter.Penalize(wait)
		logger.Module("scraper").Warn("音源触发限流或上游波动，退避重试",
			"source", sourceName,
			"attempt", attempt+1,
			"max_retries", maxRetries,
			"reason", reason,
			"wait_ms", wait.Milliseconds(),
		)
		if err := sleepWithContext(ctx, wait); err != nil {
			return lastRes, err
		}
	}

	return lastRes, lastErr
}

func computeBackoff(base, maxCap time.Duration, attempt int, retryAfter time.Duration) time.Duration {
	wait := base << attempt
	if wait > maxCap || wait <= 0 {
		wait = maxCap
	}
	if retryAfter > wait {
		wait = retryAfter
	}
	jitter := time.Duration(rand.Intn(450)) * time.Millisecond
	wait += jitter
	if wait > maxCap+500*time.Millisecond {
		wait = maxCap
	}
	return wait
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func appendRetryNote(detail string, retries int) string {
	if retries <= 0 {
		return detail
	}
	return fmt.Sprintf("%s（限流/波动退避重试 %d 次）", detail, retries)
}

func NewHTTPClient(proxyURL string, timeout time.Duration) *http.Client {
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   4 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   24,
		IdleConnTimeout:       60 * time.Second,
	}
	if strings.TrimSpace(proxyURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(proxyURL)); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	} else {
		tr.Proxy = http.ProxyFromEnvironment
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

func ClassifyHTTPError(statusCode int, err error) (code string, msg string) {
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "TIMEOUT", "请求超时，已触发单源熔断"
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "TIMEOUT", "网络超时，已触发单源熔断"
		}
		return "NETWORK_ERROR", "网络请求失败: " + err.Error()
	}
	if statusCode == http.StatusTooManyRequests || statusCode == 403 || statusCode == 460 {
		return "RATE_LIMIT", "HTTP 限流/风控，建议切换备用源或配置代理重试"
	}
	if statusCode >= 500 {
		return "UPSTREAM_5XX", "上游音源服务暂时不可用"
	}
	if statusCode >= 400 {
		return "HTTP_ERROR", "上游返回异常状态码"
	}
	return "", ""
}

var (
	reLeadingTrack = regexp.MustCompile(`^\s*\d{1,3}[\.\-_\s]+`)
	reDirtyTags    = regexp.MustCompile(`(?i)[\(\[（【][^)\]）】]*(无损|hi-?res|flac|320k|128k|hq|sq|mp3|ape|wav|24bit|16bit|master|dsd|mqa|母带|高品质|超品质|完整版|正式版|官方版|v\d+)[^)\]）】]*[\)\]）】]`)
	reTrailingBit  = regexp.MustCompile(`(?i)[\s\-_]+(320k|128k|flac|hi-?res|hq|sq|无损|v\d+)$`)
	reLiveHint     = regexp.MustCompile(`(?i)(live|现场|演唱会|concert|unplugged|巡回)`)
	reRemixHint    = regexp.MustCompile(`(?i)(remix|dj版|dj\b|mix|bootleg|edit)`)
	reInstHint     = regexp.MustCompile(`(?i)(instrumental|伴奏|纯音乐|karaoke|off vocal)`)
	reSpaces       = regexp.MustCompile(`\s+`)
)

func ParseQueryFromTrack(t model.Track) Query {
	q := Query{
		TrackID:    t.ID,
		FileName:   t.FileName,
		DirName:    t.DirName,
		Title:      CleanDirtyText(t.Title),
		Artist:     CleanDirtyText(t.Artist),
		Album:      CleanDirtyText(t.Album),
		DurationMs: t.DurationMs,
	}

	rawStem := strings.TrimSuffix(t.FileName, filepath.Ext(t.FileName))
	combinedHint := rawStem + " " + t.Title + " " + t.Album
	q.IsLive = reLiveHint.MatchString(combinedHint)
	q.IsRemix = reRemixHint.MatchString(combinedHint)
	q.IsInst = reInstHint.MatchString(combinedHint)

	// Detect if existing title is basically dirty filename or empty, or artist is missing
	cleanStem := CleanDirtyText(reLeadingTrack.ReplaceAllString(rawStem, ""))
	artistEmpty := q.Artist == "" || isUnknownArtist(q.Artist)

	if q.Title == "" || artistEmpty || looksLikeRawFilename(q.Title, rawStem) {
		parsedArtist, parsedTitle := splitArtistTitle(cleanStem)
		if parsedTitle != "" {
			if q.Title == "" || looksLikeRawFilename(q.Title, rawStem) {
				q.Title = parsedTitle
			}
			if artistEmpty && parsedArtist != "" {
				q.Artist = parsedArtist
			}
		} else if q.Title == "" {
			q.Title = cleanStem
		}
	}

	if isUnknownArtist(q.Artist) {
		q.Artist = ""
	}
	return q
}

func CleanDirtyText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = reDirtyTags.ReplaceAllString(s, " ")
	s = reTrailingBit.ReplaceAllString(s, "")
	s = reSpaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func splitArtistTitle(s string) (artist, title string) {
	// Prefer "Artist - Title"
	for _, sep := range []string{" - ", " – ", " — ", "-", "_"} {
		parts := strings.Split(s, sep)
		if len(parts) == 2 {
			a := strings.TrimSpace(parts[0])
			t := strings.TrimSpace(parts[1])
			if a != "" && t != "" {
				return a, t
			}
		}
	}
	return "", strings.TrimSpace(s)
}

func isUnknownArtist(s string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	return l == "" || l == "unknown" || l == "unknown artist" || l == "未知艺人" || l == "未知歌手" || l == "群星"
}

func looksLikeRawFilename(title, stem string) bool {
	if title == stem {
		return true
	}
	return strings.Contains(title, "_") && !strings.Contains(title, " ")
}

// NormalizeForMatch strips punctuation/case/extra spaces for fuzzy comparison.
func NormalizeForMatch(s string) string {
	s = strings.ToLower(CleanDirtyText(s))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// TextSimilarity computes a 0..1 similarity score friendly to both Chinese and English strings.
func TextSimilarity(a, b string) float64 {
	na := NormalizeForMatch(a)
	nb := NormalizeForMatch(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1.0
	}
	if strings.Contains(na, nb) || strings.Contains(nb, na) {
		shorter := float64(minInt(len([]rune(na)), len([]rune(nb))))
		longer := float64(maxInt(len([]rune(na)), len([]rune(nb))))
		return 0.72 + 0.25*(shorter/longer)
	}
	// Character / rune bigram Dice coefficient (works great for CJK + Latin)
	ra := []rune(na)
	rb := []rune(nb)
	if len(ra) < 2 || len(rb) < 2 {
		// Single-rune overlap
		setA := map[rune]bool{}
		for _, r := range ra {
			setA[r] = true
		}
		hits := 0
		for _, r := range rb {
			if setA[r] {
				hits++
			}
		}
		return float64(2*hits) / float64(len(ra)+len(rb))
	}
	bgA := make(map[string]int, len(ra))
	for i := 0; i < len(ra)-1; i++ {
		bgA[string(ra[i:i+2])]++
	}
	inter := 0
	for i := 0; i < len(rb)-1; i++ {
		k := string(rb[i : i+2])
		if bgA[k] > 0 {
			inter++
			bgA[k]--
		}
	}
	return float64(2*inter) / float64((len(ra)-1)+(len(rb)-1))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
