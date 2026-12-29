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

type DeezerSource struct {
	client     *http.Client
	limiter    *RateLimiter
	maxRetries atomic.Int32
}

func NewDeezerSource(client *http.Client) *DeezerSource {
	d := &DeezerSource{
		client:  client,
		limiter: NewRateLimiter(150 * time.Millisecond),
	}
	d.maxRetries.Store(2)
	return d
}

func (d *DeezerSource) SetPacing(delay time.Duration, maxRetries int) {
	d.limiter.SetInterval(delay)
	d.maxRetries.Store(int32(maxRetries))
}

func (d *DeezerSource) Name() string        { return "deezer" }
func (d *DeezerSource) DisplayName() string { return "Deezer" }

func (d *DeezerSource) doGet(ctx context.Context, rawURL string) (HTTPResult, error) {
	pol := DefaultRetryPolicy()
	pol.MaxRetries = int(d.maxRetries.Load())
	return DoWithRetry(ctx, d.client, d.limiter, d.DisplayName(), pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "TagFlow/0.1.0")
		req.Header.Set("Accept", "application/json")
		return req, nil
	}, func(_ int, body []byte) (bool, string) {
		// Deezer quota limit returns HTTP 200 with {"error":{"code":4,"message":"Quota limit exceeded"}}
		var probe struct {
			Error *struct {
				Code int `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &probe); err == nil && probe.Error != nil && probe.Error.Code == 4 {
			return true, "Deezer Quota Limit (code=4)"
		}
		return false, ""
	})
}

func (d *DeezerSource) Search(ctx context.Context, q Query) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: d.DisplayName()}

	kw := strings.TrimSpace(q.Title)
	if q.Artist != "" {
		kw = strings.TrimSpace(q.Artist + " " + q.Title)
	}
	if kw == "" {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "缺少有效检索关键词"
		return nil, trace
	}

	u := fmt.Sprintf("https://api.deezer.com/search?q=%s&limit=8", url.QueryEscape(kw))
	httpRes, err := d.doGet(ctx, u)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil || httpRes.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(msg, httpRes.Retries)
		trace.RawLog = string(httpRes.Body)
		return nil, trace
	}

	var parsed struct {
		Data []struct {
			ID       int64  `json:"id"`
			Title    string `json:"title"`
			Duration int64  `json:"duration"` // seconds
			Link     string `json:"link"`
			Artist   struct {
				Name string `json:"name"`
			} `json:"artist"`
			Album struct {
				ID       int64  `json:"id"`
				Title    string `json:"title"`
				CoverXL  string `json:"cover_xl"`
				CoverBig string `json:"cover_big"`
			} `json:"album"`
		} `json:"data"`
	}
	if err := json.Unmarshal(httpRes.Body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析 Deezer 响应失败"
		trace.RawLog = err.Error()
		return nil, trace
	}
	if len(parsed.Data) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = fmt.Sprintf("搜索 \"%s\" 返回 0 条", kw)
		return nil, trace
	}

	// Fetch album details for top 2 unique albums to get release year & genre
	albumInfo := make(map[int64]deezerAlbumMeta)
	fetched := 0
	for _, it := range parsed.Data {
		if it.Album.ID == 0 {
			continue
		}
		if _, ok := albumInfo[it.Album.ID]; ok {
			continue
		}
		if meta, ok := d.fetchAlbumMeta(ctx, it.Album.ID); ok {
			albumInfo[it.Album.ID] = meta
		}
		fetched++
		if fetched >= 2 {
			break
		}
	}

	cands := make([]model.Candidate, 0, len(parsed.Data))
	for _, it := range parsed.Data {
		cover := it.Album.CoverXL
		if cover == "" {
			cover = it.Album.CoverBig
		}
		year := ""
		genre := ""
		trackNo := ""
		if meta, ok := albumInfo[it.Album.ID]; ok {
			year = meta.Year
			genre = meta.Genre
			if pos, okPos := meta.TrackPos[it.ID]; okPos {
				if meta.TotalTracks > 0 {
					trackNo = fmt.Sprintf("%d/%d", pos, meta.TotalTracks)
				} else {
					trackNo = strconv.Itoa(pos)
				}
			}
		}

		cands = append(cands, model.Candidate{
			ID:         fmt.Sprintf("deezer:%d", it.ID),
			Label:      fmt.Sprintf("%s - %s · 《%s》", it.Artist.Name, it.Title, it.Album.Title),
			Source:     d.DisplayName(),
			DurationMs: it.Duration * 1000,
			CoverURL:   cover,
			SourceURL:  it.Link,
			Tags: model.TagFields{
				Title:       it.Title,
				Artist:      it.Artist.Name,
				Album:       it.Album.Title,
				AlbumArtist: it.Artist.Name,
				Year:        year,
				TrackNumber: trackNo,
				Genre:       genre,
				CoverURL:    cover,
			},
		})
	}

	trace.OK = true
	trace.Detail = appendRetryNote(fmt.Sprintf("命中 %d 条候选（含 1000×1000 高清封面）", len(cands)), httpRes.Retries)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	return cands, trace
}

type deezerAlbumMeta struct {
	Year        string
	Genre       string
	TotalTracks int
	TrackPos    map[int64]int
}

func (d *DeezerSource) fetchAlbumMeta(ctx context.Context, albumID int64) (deezerAlbumMeta, bool) {
	u := fmt.Sprintf("https://api.deezer.com/album/%d", albumID)
	httpRes, err := d.doGet(ctx, u)
	if err != nil || httpRes.StatusCode >= 400 {
		return deezerAlbumMeta{}, false
	}
	var alb struct {
		ReleaseDate string `json:"release_date"`
		NbTracks    int    `json:"nb_tracks"`
		Genres      struct {
			Data []struct {
				Name string `json:"name"`
			} `json:"data"`
		} `json:"genres"`
		Tracks struct {
			Data []struct {
				ID int64 `json:"id"`
			} `json:"data"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal(httpRes.Body, &alb); err != nil {
		return deezerAlbumMeta{}, false
	}
	meta := deezerAlbumMeta{
		TotalTracks: alb.NbTracks,
		TrackPos:    make(map[int64]int, len(alb.Tracks.Data)),
	}
	if len(alb.ReleaseDate) >= 4 {
		meta.Year = alb.ReleaseDate[:4]
	}
	if len(alb.Genres.Data) > 0 {
		meta.Genre = alb.Genres.Data[0].Name
	}
	for i, tr := range alb.Tracks.Data {
		meta.TrackPos[tr.ID] = i + 1
	}
	return meta, true
}

var (
	reDeezerTrackURL = regexp.MustCompile(`deezer\.com/(?:[a-z]{2}/)?track/(\d+)`)
	reDeezerAlbumURL = regexp.MustCompile(`deezer\.com/(?:[a-z]{2}/)?album/(\d+)`)
)

func (d *DeezerSource) SupportsURL(rawURL string) bool {
	return reDeezerTrackURL.MatchString(rawURL) || reDeezerAlbumURL.MatchString(rawURL)
}

func (d *DeezerSource) FetchByURL(ctx context.Context, rawURL string, track model.Track) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "Deezer 定向抓取"}

	if m := reDeezerTrackURL.FindStringSubmatch(rawURL); len(m) == 2 {
		u := "https://api.deezer.com/track/" + m[1]
		httpRes, err := d.doGet(ctx, u)
		trace.ElapsedMs = time.Since(start).Milliseconds()
		if err != nil || httpRes.StatusCode >= 400 {
			code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
			trace.ErrorCode = code
			trace.Detail = appendRetryNote(msg, httpRes.Retries)
			return nil, trace
		}
		var tr struct {
			ID            int64  `json:"id"`
			Title         string `json:"title"`
			Duration      int64  `json:"duration"`
			TrackPosition int    `json:"track_position"`
			DiskNumber    int    `json:"disk_number"`
			ReleaseDate   string `json:"release_date"`
			Artist        struct {
				Name string `json:"name"`
			} `json:"artist"`
			Album struct {
				Title    string `json:"title"`
				CoverXL  string `json:"cover_xl"`
				CoverBig string `json:"cover_big"`
			} `json:"album"`
		}
		if err := json.Unmarshal(httpRes.Body, &tr); err != nil || tr.Title == "" {
			trace.ErrorCode = "NO_MATCH"
			trace.Detail = "未获取到该 Deezer 单曲信息"
			return nil, trace
		}
		cover := tr.Album.CoverXL
		if cover == "" {
			cover = tr.Album.CoverBig
		}
		year := ""
		if len(tr.ReleaseDate) >= 4 {
			year = tr.ReleaseDate[:4]
		}
		cand := model.Candidate{
			ID:         fmt.Sprintf("deezer:%d", tr.ID),
			Label:      fmt.Sprintf("%s - %s · 《%s》 (定向链接)", tr.Artist.Name, tr.Title, tr.Album.Title),
			Source:     "Deezer (URL)",
			Confidence: 99,
			DurationMs: tr.Duration * 1000,
			CoverURL:   cover,
			SourceURL:  rawURL,
			Tags: model.TagFields{
				Title:       tr.Title,
				Artist:      tr.Artist.Name,
				Album:       tr.Album.Title,
				AlbumArtist: tr.Artist.Name,
				Year:        year,
				TrackNumber: strconv.Itoa(tr.TrackPosition),
				DiscNumber:  strconv.Itoa(tr.DiskNumber),
				CoverURL:    cover,
			},
		}
		trace.OK = true
		trace.Detail = fmt.Sprintf("定向抓取 Deezer 单曲《%s》成功", tr.Title)
		return []model.Candidate{cand}, trace
	}

	if m := reDeezerAlbumURL.FindStringSubmatch(rawURL); len(m) == 2 {
		u := "https://api.deezer.com/album/" + m[1]
		httpRes, err := d.doGet(ctx, u)
		trace.ElapsedMs = time.Since(start).Milliseconds()
		if err != nil || httpRes.StatusCode >= 400 {
			code, msg := ClassifyHTTPError(httpRes.StatusCode, err)
			trace.ErrorCode = code
			trace.Detail = appendRetryNote(msg, httpRes.Retries)
			return nil, trace
		}
		var alb struct {
			Title       string `json:"title"`
			ReleaseDate string `json:"release_date"`
			CoverXL     string `json:"cover_xl"`
			CoverBig    string `json:"cover_big"`
			NbTracks    int    `json:"nb_tracks"`
			Artist      struct {
				Name string `json:"name"`
			} `json:"artist"`
			Tracks struct {
				Data []struct {
					ID       int64  `json:"id"`
					Title    string `json:"title"`
					Duration int64  `json:"duration"`
					Artist   struct {
						Name string `json:"name"`
					} `json:"artist"`
				} `json:"data"`
			} `json:"tracks"`
		}
		if err := json.Unmarshal(httpRes.Body, &alb); err != nil || len(alb.Tracks.Data) == 0 {
			trace.ErrorCode = "NO_MATCH"
			trace.Detail = "解析 Deezer 专辑失败"
			return nil, trace
		}
		cover := alb.CoverXL
		if cover == "" {
			cover = alb.CoverBig
		}
		year := ""
		if len(alb.ReleaseDate) >= 4 {
			year = alb.ReleaseDate[:4]
		}
		q := ParseQueryFromTrack(track)
		cands := make([]model.Candidate, 0, len(alb.Tracks.Data))
		for i, s := range alb.Tracks.Data {
			art := s.Artist.Name
			if art == "" {
				art = alb.Artist.Name
			}
			c := model.Candidate{
				ID:         fmt.Sprintf("deezer:%d", s.ID),
				Label:      fmt.Sprintf("#%02d %s - %s · 《%s》", i+1, art, s.Title, alb.Title),
				Source:     "Deezer 专辑 (URL)",
				DurationMs: s.Duration * 1000,
				CoverURL:   cover,
				SourceURL:  rawURL,
				Tags: model.TagFields{
					Title:       s.Title,
					Artist:      art,
					Album:       alb.Title,
					AlbumArtist: alb.Artist.Name,
					Year:        year,
					TrackNumber: fmt.Sprintf("%d/%d", i+1, alb.NbTracks),
					CoverURL:    cover,
				},
			}
			c.Confidence = scoreCandidate(q, c)
			cands = append(cands, c)
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].Confidence > cands[j].Confidence })
		trace.OK = true
		trace.Detail = fmt.Sprintf("定向抓取 Deezer 专辑《%s》共 %d 首", alb.Title, len(cands))
		return cands, trace
	}

	trace.ErrorCode = "PARSE_ERROR"
	trace.Detail = "无法识别该 Deezer 链接格式"
	return nil, trace
}
