package scraper

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

func TestSourceBreakerTripsAndRecovers(t *testing.T) {
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	b := newSourceBreaker(3, 2*time.Minute)
	b.nowFunc = func() time.Time { return now }

	// Non-infra errors should not trip breaker
	for i := 0; i < 5; i++ {
		b.RecordFailure("musicbrainz", "MusicBrainz", "NO_MATCH")
	}
	if ok, _, _ := b.Allow("musicbrainz"); !ok {
		t.Fatalf("expected NO_MATCH not to trip breaker")
	}

	// 2 timeouts -> still allowed
	b.RecordFailure("musicbrainz", "MusicBrainz", "TIMEOUT")
	b.RecordFailure("musicbrainz", "MusicBrainz", "TIMEOUT")
	if ok, _, _ := b.Allow("musicbrainz"); !ok {
		t.Fatalf("expected breaker to stay closed before threshold")
	}

	// 3rd timeout -> tripped for 2 minutes
	b.RecordFailure("musicbrainz", "MusicBrainz", "TIMEOUT")
	ok, rem, lastErr := b.Allow("musicbrainz")
	if ok || rem != 2*time.Minute || lastErr != "TIMEOUT" {
		t.Fatalf("expected breaker open for 2m with TIMEOUT, got ok=%v rem=%v lastErr=%s", ok, rem, lastErr)
	}

	// Advance past cooldown -> half-open probe allowed
	now = now.Add(2*time.Minute + time.Second)
	if ok, _, _ := b.Allow("musicbrainz"); !ok {
		t.Fatalf("expected half-open probe allowed after cooldown")
	}
	b.RecordSuccess("musicbrainz")
	b.RecordFailure("musicbrainz", "MusicBrainz", "TIMEOUT")
	if ok, _, _ := b.Allow("musicbrainz"); !ok {
		t.Fatalf("expected counter reset after RecordSuccess")
	}
}

func makeTestPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestDownloadCoverCacheAndSingleflight(t *testing.T) {
	pngBytes := makeTestPNG(120, 120)
	if len(pngBytes) < 1024 {
		// Pad via larger image so DownloadCover passes >=1024 byte sanity check
		pngBytes = makeTestPNG(400, 400)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(60 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	eng := NewEngine("")
	coverURL := srv.URL + "/album-cover.png"

	// 5 concurrent downloads for the exact same album cover URL -> singleflight deduplicates to 1 HTTP GET
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, info, tr := eng.DownloadCover(context.Background(), coverURL, 300)
			if !tr.OK || len(data) != len(pngBytes) || info == "" {
				t.Errorf("unexpected concurrent DownloadCover result: ok=%v len=%d info=%q detail=%q", tr.OK, len(data), info, tr.Detail)
			}
		}()
	}
	wg.Wait()

	// Subsequent call hits memory cache immediately
	data, info, tr := eng.DownloadCover(context.Background(), coverURL, 300)
	if !tr.OK || len(data) != len(pngBytes) || info == "" {
		t.Fatalf("unexpected cached DownloadCover result: ok=%v len=%d detail=%q", tr.OK, len(data), tr.Detail)
	}

	if got := hits.Load(); got != 1 {
		t.Fatalf("expected exactly 1 HTTP request across 5 concurrent + 1 cached call, got %d", got)
	}
}

type mockPerfSource struct {
	name    string
	display string
	delay   time.Duration
	cands   []model.Candidate
	called  atomic.Int32
}

func (m *mockPerfSource) Name() string        { return m.name }
func (m *mockPerfSource) DisplayName() string { return m.display }
func (m *mockPerfSource) SupportsURL(string) bool { return false }
func (m *mockPerfSource) FetchByURL(context.Context, string, model.Track) ([]model.Candidate, model.SourceTrace) {
	return nil, model.SourceTrace{}
}
func (m *mockPerfSource) Search(ctx context.Context, q Query) ([]model.Candidate, model.SourceTrace) {
	m.called.Add(1)
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return nil, model.SourceTrace{Source: m.display, ErrorCode: "TIMEOUT"}
		}
	}
	return append([]model.Candidate(nil), m.cands...), model.SourceTrace{Source: m.display, OK: len(m.cands) > 0}
}

func TestParallelTierEarlyStopSkipsSlowTier2(t *testing.T) {
	eng := NewEngine("")
	s1 := &mockPerfSource{
		name:    "mock1",
		display: "Mock1",
		delay:   80 * time.Millisecond,
		cands: []model.Candidate{{
			ID:         "m1",
			Source:     "网易云音乐",
			DurationMs: 269000,
			CoverURL:   "https://example.com/cover.jpg",
			Tags:       model.TagFields{Title: "晴天", Artist: "周杰伦", Album: "叶惠美", Year: "2003"},
		}},
	}
	s2 := &mockPerfSource{name: "mock2", display: "Mock2", delay: 80 * time.Millisecond}
	s3 := &mockPerfSource{name: "mock3", display: "Mock3", delay: 80 * time.Millisecond}
	s4 := &mockPerfSource{name: "mock4", display: "SlowTier2", delay: 500 * time.Millisecond}

	eng.mu.Lock()
	eng.sources = map[string]Source{
		"mock1": s1,
		"mock2": s2,
		"mock3": s3,
		"mock4": s4,
	}
	eng.mu.Unlock()

	settings := model.DefaultSettings()
	settings.SourcesOrder = []string{"mock1", "mock2", "mock3", "mock4"}

	track := model.Track{
		ID:         "tr-1",
		FileName:   "晴天.mp3",
		Title:      "晴天",
		Artist:     "周杰伦",
		Album:      "叶惠美",
		DurationMs: 269000,
	}

	start := time.Now()
	// Request only metadata fields (exclude lyrics/cover network downloads) to isolate tier search speed
	out := eng.ScrapeTrack(context.Background(), track, settings, settings.SourcesOrder, []string{"title", "artist", "album", "year"}, nil)
	elapsed := time.Since(start)

	if out.Status != "staged" {
		t.Fatalf("expected staged outcome, got %s (%s)", out.Status, out.ErrorMessage)
	}
	if s4.called.Load() != 0 {
		t.Fatalf("expected Tier 2 slow source to be skipped after Tier 1 strong match, got %d calls", s4.called.Load())
	}
	// If Tier 1 (3 x 80ms) ran sequentially it would take >= 240ms; parallel should finish well under 200ms
	if elapsed >= 220*time.Millisecond {
		t.Fatalf("expected parallel Tier 1 to complete in ~80ms, took %v", elapsed)
	}
}
