package scraper

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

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
	interval time.Duration
	last     time.Time
}

func NewRateLimiter(interval time.Duration) *RateLimiter {
	return &RateLimiter{interval: interval}
}

func (r *RateLimiter) Wait(ctx context.Context) error {
	r.mu.Lock()
	now := time.Now()
	wait := r.interval - now.Sub(r.last)
	if wait > 0 {
		r.last = now.Add(wait)
	} else {
		r.last = now
	}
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

func NewHTTPClient(proxyURL string, timeout time.Duration) *http.Client {
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 6 * time.Second}).DialContext,
		TLSHandshakeTimeout:   6 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConnsPerHost:   10,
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
