package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type ITunesSource struct {
	client     *http.Client
	limiter    *RateLimiter
	maxRetries atomic.Int32
}

func NewITunesSource(client *http.Client) *ITunesSource {
	it := &ITunesSource{
		client:  client,
		limiter: NewRateLimiter(500 * time.Millisecond),
	}
	it.maxRetries.Store(3)
	return it
}

func (it *ITunesSource) SetPacing(delay time.Duration, maxRetries int) {
	it.limiter.SetInterval(delay)
	it.maxRetries.Store(int32(maxRetries))
}

func (it *ITunesSource) Name() string        { return "itunes" }
func (it *ITunesSource) DisplayName() string { return "Apple Music" }

func (it *ITunesSource) searchCountry(ctx context.Context, kw, country string) ([]model.Candidate, int, int, error, string) {
	u := fmt.Sprintf("https://itunes.apple.com/search?term=%s&media=music&entity=song&limit=8&country=%s",
		url.QueryEscape(kw), country)
	pol := DefaultRetryPolicy()
	pol.MaxRetries = int(it.maxRetries.Load())
	res, err := DoWithRetry(ctx, it.client, it.limiter, it.DisplayName(), pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "TagFlow/0.1")
		return req, nil
	}, nil)
	if err != nil {
		return nil, res.StatusCode, res.Retries, err, string(res.Body)
	}
	if res.StatusCode >= 400 {
		return nil, res.StatusCode, res.Retries, nil, string(res.Body)
	}
	body := res.Body

	var parsed struct {
		ResultCount int `json:"resultCount"`
		Results     []struct {
			TrackID          int64  `json:"trackId"`
			TrackName        string `json:"trackName"`
			ArtistName       string `json:"artistName"`
			CollectionName   string `json:"collectionName"`
			ReleaseDate      string `json:"releaseDate"`
			TrackNumber      int    `json:"trackNumber"`
			TrackCount       int    `json:"trackCount"`
			DiscNumber       int    `json:"discNumber"`
			DiscCount        int    `json:"discCount"`
			PrimaryGenreName string `json:"primaryGenreName"`
			TrackTimeMillis  int64  `json:"trackTimeMillis"`
			ArtworkUrl100    string `json:"artworkUrl100"`
			TrackViewUrl     string `json:"trackViewUrl"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, res.StatusCode, res.Retries, err, string(body)
	}

	out := make([]model.Candidate, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		year := ""
		if len(r.ReleaseDate) >= 4 {
			year = r.ReleaseDate[:4]
		}
		hiResCover := strings.Replace(r.ArtworkUrl100, "100x100bb", "1200x1200bb", 1)
		trackNo := ""
		if r.TrackNumber > 0 {
			if r.TrackCount > 0 {
				trackNo = fmt.Sprintf("%d/%d", r.TrackNumber, r.TrackCount)
			} else {
				trackNo = fmt.Sprintf("%d", r.TrackNumber)
			}
		}
		discNo := ""
		if r.DiscNumber > 0 {
			if r.DiscCount > 0 {
				discNo = fmt.Sprintf("%d/%d", r.DiscNumber, r.DiscCount)
			} else {
				discNo = fmt.Sprintf("%d", r.DiscNumber)
			}
		}
		out = append(out, model.Candidate{
			ID:         fmt.Sprintf("itunes:%d", r.TrackID),
			Label:      fmt.Sprintf("%s - %s · 《%s》 (%s)", r.ArtistName, r.TrackName, r.CollectionName, year),
			Source:     it.DisplayName(),
			DurationMs: r.TrackTimeMillis,
			CoverURL:   hiResCover,
			SourceURL:  r.TrackViewUrl,
			Tags: model.TagFields{
				Title:       r.TrackName,
				Artist:      r.ArtistName,
				Album:       r.CollectionName,
				AlbumArtist: r.ArtistName,
				Year:        year,
				TrackNumber: trackNo,
				DiscNumber:  discNo,
				Genre:       r.PrimaryGenreName,
				CoverURL:    hiResCover,
			},
		})
	}
	return out, res.StatusCode, res.Retries, nil, ""
}

func (it *ITunesSource) Search(ctx context.Context, q Query) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: it.DisplayName()}

	kw := strings.TrimSpace(q.Title)
	if q.Artist != "" {
		kw = strings.TrimSpace(q.Artist + " " + q.Title)
	}
	if kw == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少检索关键词"
		return nil, trace
	}

	cands, status, retries, err, raw := it.searchCountry(ctx, kw, "CN")
	if err == nil && status < 400 && len(cands) == 0 {
		// Fallback to US store for international/JP tracks not on CN store
		var r2 int
		cands, status, r2, err, raw = it.searchCountry(ctx, kw, "US")
		retries += r2
	}

	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || status >= 400 {
		code, msg := ClassifyHTTPError(status, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, retries)
		trace.RawLog = raw
		return nil, trace
	}
	if len(cands) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = fmt.Sprintf("搜索 \"%s\" 返回 0 条", kw)
		return nil, trace
	}

	trace.OK = true
	trace.Detail = appendRetryNote(fmt.Sprintf("命中 %d 条候选（含 1200×1200 高清封面）", len(cands)), retries)
	return cands, trace
}

var reAppleURL = regexp.MustCompile(`music\.apple\.com/([a-z]{2})/album/[^/]+/(\d+)(?:\?i=(\d+))?`)

func (it *ITunesSource) SupportsURL(rawURL string) bool {
	return reAppleURL.MatchString(rawURL)
}

func (it *ITunesSource) FetchByURL(ctx context.Context, rawURL string, track model.Track) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "Apple Music 定向抓取"}

	m := reAppleURL.FindStringSubmatch(rawURL)
	if len(m) < 3 {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "无法解析 Apple Music 链接"
		return nil, trace
	}
	country := strings.ToUpper(m[1])
	lookupID := m[2]
	if m[3] != "" {
		lookupID = m[3]
	}

	u := fmt.Sprintf("https://itunes.apple.com/lookup?id=%s&entity=song&country=%s", lookupID, country)
	pol := DefaultRetryPolicy()
	pol.MaxRetries = int(it.maxRetries.Load())
	httpRes, err := DoWithRetry(ctx, it.client, it.limiter, "Apple Music 定向抓取", pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "TagFlow/0.1")
		return req, nil
	}, nil)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || httpRes.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		return nil, trace
	}
	body := httpRes.Body

	var parsed struct {
		Results []struct {
			WrapperType      string `json:"wrapperType"`
			TrackID          int64  `json:"trackId"`
			TrackName        string `json:"trackName"`
			ArtistName       string `json:"artistName"`
			CollectionName   string `json:"collectionName"`
			ReleaseDate      string `json:"releaseDate"`
			TrackNumber      int    `json:"trackNumber"`
			TrackCount       int    `json:"trackCount"`
			DiscNumber       int    `json:"discNumber"`
			PrimaryGenreName string `json:"primaryGenreName"`
			TrackTimeMillis  int64  `json:"trackTimeMillis"`
			ArtworkUrl100    string `json:"artworkUrl100"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析 Apple Music 响应失败"
		return nil, trace
	}

	q := ParseQueryFromTrack(track)
	cands := make([]model.Candidate, 0)
	for _, r := range parsed.Results {
		if r.WrapperType != "track" || r.TrackName == "" {
			continue
		}
		year := ""
		if len(r.ReleaseDate) >= 4 {
			year = r.ReleaseDate[:4]
		}
		cover := strings.Replace(r.ArtworkUrl100, "100x100bb", "1200x1200bb", 1)
		c := model.Candidate{
			ID:         fmt.Sprintf("itunes:%d", r.TrackID),
			Label:      fmt.Sprintf("#%02d %s - %s · 《%s》", r.TrackNumber, r.ArtistName, r.TrackName, r.CollectionName),
			Source:     "Apple Music (URL)",
			DurationMs: r.TrackTimeMillis,
			CoverURL:   cover,
			SourceURL:  rawURL,
			Tags: model.TagFields{
				Title:       r.TrackName,
				Artist:      r.ArtistName,
				Album:       r.CollectionName,
				AlbumArtist: r.ArtistName,
				Year:        year,
				TrackNumber: fmt.Sprintf("%d/%d", r.TrackNumber, r.TrackCount),
				DiscNumber:  fmt.Sprintf("%d", r.DiscNumber),
				Genre:       r.PrimaryGenreName,
				CoverURL:    cover,
			},
		}
		if m[3] != "" {
			c.Confidence = 99
		} else {
			c.Confidence = scoreCandidate(q, c)
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "该链接未返回任何曲目"
		return nil, trace
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].Confidence > cands[j].Confidence })
	trace.OK = true
	trace.Detail = fmt.Sprintf("定向抓取 Apple Music 共 %d 首", len(cands))
	return cands, trace
}
