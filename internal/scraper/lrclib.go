package scraper

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type LRCLIBSource struct {
	client     *http.Client
	limiter    *RateLimiter
	maxRetries atomic.Int32
}

func NewLRCLIBSource(client *http.Client) *LRCLIBSource {
	l := &LRCLIBSource{
		client:  client,
		limiter: NewRateLimiter(350 * time.Millisecond),
	}
	l.maxRetries.Store(3)
	return l
}

func (l *LRCLIBSource) SetPacing(delay time.Duration, maxRetries int) {
	l.limiter.SetInterval(delay)
	l.maxRetries.Store(int32(maxRetries))
}

func (l *LRCLIBSource) Name() string        { return "lrclib" }
func (l *LRCLIBSource) DisplayName() string { return "LRCLIB 歌词" }

func (l *LRCLIBSource) FetchLyrics(ctx context.Context, q Query, chosen *model.Candidate, _ bool) (string, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: l.DisplayName()}

	title := q.Title
	artist := q.Artist
	album := q.Album
	if chosen != nil {
		if chosen.Tags.Title != "" {
			title = chosen.Tags.Title
		}
		if chosen.Tags.Artist != "" {
			artist = chosen.Tags.Artist
		}
		if chosen.Tags.Album != "" {
			album = chosen.Tags.Album
		}
	}
	if strings.TrimSpace(title) == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少歌名，跳过歌词查询"
		return "", trace
	}

	params := url.Values{}
	params.Set("track_name", title)
	if artist != "" {
		params.Set("artist_name", artist)
	}
	if album != "" {
		params.Set("album_name", album)
	}

	u := "https://lrclib.net/api/search?" + params.Encode()
	pol := DefaultRetryPolicy()
	pol.MaxRetries = int(l.maxRetries.Load())
	httpRes, err := DoWithRetry(ctx, l.client, l.limiter, l.DisplayName(), pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "TagFlow/0.1.0 (https://github.com/0xhelium/music-tag)")
		return req, nil
	}, nil)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || httpRes.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		return "", trace
	}
	body := httpRes.Body

	var items []struct {
		TrackName    string  `json:"trackName"`
		ArtistName   string  `json:"artistName"`
		Duration     float64 `json:"duration"`
		SyncedLyrics string  `json:"syncedLyrics"`
		PlainLyrics  string  `json:"plainLyrics"`
	}
	if err := json.Unmarshal(body, &items); err != nil || len(items) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "LRCLIB 未匹配到歌词"
		return "", trace
	}

	// Prefer synced lyrics closest to track duration
	bestIdx := 0
	bestScore := -1.0
	for i, it := range items {
		sc := TextSimilarity(title, it.TrackName)*0.6 + TextSimilarity(artist, it.ArtistName)*0.3
		if it.SyncedLyrics != "" {
			sc += 0.2
		}
		if q.DurationMs > 0 && it.Duration > 0 {
			diff := absInt64(q.DurationMs - int64(it.Duration*1000))
			if diff <= 3000 {
				sc += 0.15
			} else if diff > 15000 {
				sc -= 0.2
			}
		}
		if sc > bestScore {
			bestScore = sc
			bestIdx = i
		}
	}

	picked := items[bestIdx]
	if strings.TrimSpace(picked.SyncedLyrics) != "" {
		trace.OK = true
		trace.Detail = "命中同步时间轴 LRC 歌词"
		return strings.TrimSpace(picked.SyncedLyrics), trace
	}
	if strings.TrimSpace(picked.PlainLyrics) != "" {
		trace.OK = true
		trace.Detail = "命中纯文本歌词"
		return strings.TrimSpace(picked.PlainLyrics), trace
	}
	trace.ErrorCode = "NO_MATCH"
	trace.Detail = "命中条目无有效歌词正文"
	return "", trace
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
