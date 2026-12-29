package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type MusicBrainzSource struct {
	client     *http.Client
	limiter    *RateLimiter
	maxRetries atomic.Int32
}

func NewMusicBrainzSource(client *http.Client) *MusicBrainzSource {
	// MusicBrainz enforces <= 1 req/sec per User-Agent
	m := &MusicBrainzSource{
		client:  client,
		limiter: NewRateLimiter(1150 * time.Millisecond),
	}
	m.maxRetries.Store(3)
	return m
}

func (m *MusicBrainzSource) SetPacing(delay time.Duration, maxRetries int) {
	m.limiter.SetInterval(delay)
	m.maxRetries.Store(int32(maxRetries))
}

func (m *MusicBrainzSource) Name() string        { return "musicbrainz" }
func (m *MusicBrainzSource) DisplayName() string { return "MusicBrainz" }

func (m *MusicBrainzSource) doGet(ctx context.Context, rawURL string) (HTTPResult, error) {
	pol := DefaultRetryPolicy()
	pol.MaxRetries = int(m.maxRetries.Load())
	return DoWithRetry(ctx, m.client, m.limiter, m.DisplayName(), pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "TagFlow/0.1.0 (https://github.com/0xhelium/music-tag)")
		req.Header.Set("Accept", "application/json")
		return req, nil
	}, nil)
}

func (m *MusicBrainzSource) Search(ctx context.Context, q Query) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: m.DisplayName()}

	if strings.TrimSpace(q.Title) == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少有效歌名"
		return nil, trace
	}

	var parts []string
	parts = append(parts, fmt.Sprintf(`recording:"%s"`, escapeMB(q.Title)))
	if q.Artist != "" {
		parts = append(parts, fmt.Sprintf(`artist:"%s"`, escapeMB(q.Artist)))
	}
	mbQuery := strings.Join(parts, " AND ")

	u := fmt.Sprintf("https://musicbrainz.org/ws/2/recording/?query=%s&fmt=json&limit=6", url.QueryEscape(mbQuery))
	httpRes, err := m.doGet(ctx, u)
	body, status := httpRes.Body, httpRes.StatusCode
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || status >= 400 {
		code, msg := ClassifyHTTPError(status, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		trace.RawLog = fmt.Sprintf("status=%d retries=%d err=%v", status, httpRes.Retries, err)
		return nil, trace
	}

	var parsed struct {
		Recordings []struct {
			ID           string `json:"id"`
			Title        string `json:"title"`
			Length       int64  `json:"length"`
			ArtistCredit []struct {
				Name   string `json:"name"`
				Artist struct {
					Name string `json:"name"`
				} `json:"artist"`
			} `json:"artist-credit"`
			Releases []struct {
				ID           string `json:"id"`
				Title        string `json:"title"`
				Date         string `json:"date"`
				Status       string `json:"status"`
				ReleaseGroup struct {
					PrimaryType    string   `json:"primary-type"`
					SecondaryTypes []string `json:"secondary-types"`
				} `json:"release-group"`
				Media []struct {
					Position   int `json:"position"`
					TrackCount int `json:"track-count"`
					Track      []struct {
						Number string `json:"number"`
					} `json:"track"`
				} `json:"media"`
			} `json:"releases"`
		} `json:"recordings"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析 MusicBrainz 响应失败"
		trace.RawLog = err.Error()
		return nil, trace
	}

	if len(parsed.Recordings) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "MusicBrainz 返回 0 条"
		return nil, trace
	}

	cands := make([]model.Candidate, 0, len(parsed.Recordings))
	for _, rec := range parsed.Recordings {
		var arts []string
		for _, ac := range rec.ArtistCredit {
			name := ac.Name
			if name == "" {
				name = ac.Artist.Name
			}
			if name != "" {
				arts = append(arts, name)
			}
		}
		artistStr := strings.Join(arts, " / ")

		// Prefer earliest original Official Album release over Compilations or newer remasters/reissues
		bestIdx := -1
		bestScore := -1000
		bestYear := 9999
		curYear := time.Now().Year()
		for i, rel := range rec.Releases {
			sc := 0
			if strings.EqualFold(rel.Status, "Official") {
				sc += 20
			}
			if strings.EqualFold(rel.ReleaseGroup.PrimaryType, "Album") {
				sc += 15
			}
			isComp := false
			for _, st := range rel.ReleaseGroup.SecondaryTypes {
				if strings.EqualFold(st, "Compilation") || strings.EqualFold(st, "Remix") || strings.EqualFold(st, "Live") {
					isComp = true
				}
			}
			if isComp {
				sc -= 25
			}
			relYear := 9999
			if len(rel.Date) >= 4 {
				if y, err := strconv.Atoi(rel.Date[:4]); err == nil && y >= 1900 && y <= curYear+1 {
					relYear = y
					sc += 5
					if y > curYear {
						sc -= 10
					}
				}
			}
			if sc > bestScore || (sc == bestScore && relYear < bestYear) {
				bestScore = sc
				bestYear = relYear
				bestIdx = i
			}
		}

		album := ""
		year := ""
		trackNo := ""
		discNo := ""
		coverURL := ""
		if bestIdx >= 0 {
			rel := rec.Releases[bestIdx]
			album = rel.Title
			if len(rel.Date) >= 4 {
				year = rel.Date[:4]
			}
			if len(rel.Media) > 0 {
				med := rel.Media[0]
				if med.Position > 0 {
					discNo = fmt.Sprintf("%d", med.Position)
				}
				if len(med.Track) > 0 && med.Track[0].Number != "" {
					if med.TrackCount > 0 {
						trackNo = fmt.Sprintf("%s/%d", med.Track[0].Number, med.TrackCount)
					} else {
						trackNo = med.Track[0].Number
					}
				}
			}
			if rel.ID != "" {
				coverURL = fmt.Sprintf("https://coverartarchive.org/release/%s/front-1200", rel.ID)
			}
		}

		cands = append(cands, model.Candidate{
			ID:         "mb:" + rec.ID,
			Label:      fmt.Sprintf("%s - %s · 《%s》 (%s)", artistStr, rec.Title, album, year),
			Source:     m.DisplayName(),
			DurationMs: rec.Length,
			CoverURL:   coverURL,
			SourceURL:  fmt.Sprintf("https://musicbrainz.org/recording/%s", rec.ID),
			Tags: model.TagFields{
				Title:       rec.Title,
				Artist:      artistStr,
				Album:       album,
				AlbumArtist: artistStr,
				Year:        year,
				TrackNumber: trackNo,
				DiscNumber:  discNo,
				CoverURL:    coverURL,
			},
		})
	}

	trace.OK = true
	trace.Detail = appendRetryNote(fmt.Sprintf("命中 %d 条发行版记录", len(cands)), httpRes.Retries)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	return cands, trace
}

var (
	reMBReleaseURL   = regexp.MustCompile(`musicbrainz\.org/release/([0-9a-fA-F\-]{36})`)
	reMBRecordingURL = regexp.MustCompile(`musicbrainz\.org/recording/([0-9a-fA-F\-]{36})`)
)

func (m *MusicBrainzSource) SupportsURL(rawURL string) bool {
	return reMBReleaseURL.MatchString(rawURL) || reMBRecordingURL.MatchString(rawURL)
}

func (m *MusicBrainzSource) FetchByURL(ctx context.Context, rawURL string, track model.Track) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "MusicBrainz 定向抓取"}

	if match := reMBReleaseURL.FindStringSubmatch(rawURL); len(match) == 2 {
		relID := match[1]
		u := fmt.Sprintf("https://musicbrainz.org/ws/2/release/%s?inc=recordings+artists&fmt=json", relID)
		httpRes, err := m.doGet(ctx, u)
		body, status := httpRes.Body, httpRes.StatusCode
		trace.ElapsedMs = time.Since(start).Milliseconds()
		if err != nil || status >= 400 {
			code, msg := ClassifyHTTPError(status, err)
			trace.ErrorCode = code
			trace.Detail = appendRetryNote(msg, httpRes.Retries)
			return nil, trace
		}
		var rel struct {
			ID           string `json:"id"`
			Title        string `json:"title"`
			Date         string `json:"date"`
			ArtistCredit []struct {
				Name string `json:"name"`
			} `json:"artist-credit"`
			Media []struct {
				Position int `json:"position"`
				Tracks   []struct {
					Number string `json:"number"`
					Title  string `json:"title"`
					Length int64  `json:"length"`
				} `json:"tracks"`
			} `json:"media"`
		}
		if err := json.Unmarshal(body, &rel); err != nil {
			trace.ErrorCode = "PARSE_ERROR"
			trace.Detail = "解析 MusicBrainz 专辑失败"
			return nil, trace
		}
		var arts []string
		for _, ac := range rel.ArtistCredit {
			arts = append(arts, ac.Name)
		}
		albumArtist := strings.Join(arts, " / ")
		year := ""
		if len(rel.Date) >= 4 {
			year = rel.Date[:4]
		}
		coverURL := fmt.Sprintf("https://coverartarchive.org/release/%s/front-1200", rel.ID)
		q := ParseQueryFromTrack(track)

		var cands []model.Candidate
		for _, med := range rel.Media {
			for _, tr := range med.Tracks {
				c := model.Candidate{
					ID:         fmt.Sprintf("mb:%s:%s", rel.ID, tr.Number),
					Label:      fmt.Sprintf("#%s %s - %s · 《%s》", tr.Number, albumArtist, tr.Title, rel.Title),
					Source:     "MusicBrainz (URL)",
					DurationMs: tr.Length,
					CoverURL:   coverURL,
					SourceURL:  rawURL,
					Tags: model.TagFields{
						Title:       tr.Title,
						Artist:      albumArtist,
						Album:       rel.Title,
						AlbumArtist: albumArtist,
						Year:        year,
						TrackNumber: fmt.Sprintf("%s/%d", tr.Number, len(med.Tracks)),
						DiscNumber:  fmt.Sprintf("%d", med.Position),
						CoverURL:    coverURL,
					},
				}
				c.Confidence = scoreCandidate(q, c)
				cands = append(cands, c)
			}
		}
		if len(cands) == 0 {
			trace.ErrorCode = "NO_MATCH"
			trace.Detail = "该发行版不包含曲目"
			return nil, trace
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].Confidence > cands[j].Confidence })
		trace.OK = true
		trace.Detail = fmt.Sprintf("定向抓取发行版《%s》共 %d 首", rel.Title, len(cands))
		return cands, trace
	}

	trace.ErrorCode = "PARSE_ERROR"
	trace.Detail = "暂仅支持 MusicBrainz release 链接"
	return nil, trace
}

func escapeMB(s string) string {
	return strings.ReplaceAll(s, `"`, `\"`)
}
