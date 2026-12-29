package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func TestSidebarFilterCountsReflectStagedCoverAndLyrics(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := NewServer(st, eng, jm)
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Seed 4 demo WAV tracks (all initially missing cover & missing lyrics)
	resp, err := http.Post(ts.URL+"/api/demo/seed", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("seed demo failed: %v %v", resp, err)
	}
	resp.Body.Close()

	statsBefore, err := st.GetStats()
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	missingBefore, totalBefore, err := st.ListTracks(store.TrackFilter{View: "missing_cover", Limit: 50})
	if err != nil {
		t.Fatalf("list missing_cover: %v", err)
	}
	if statsBefore.MissingCover != 4 || totalBefore != 4 || len(missingBefore) != 4 {
		t.Fatalf("expected 4 missing_cover initially, got stats=%d total=%d len=%d", statsBefore.MissingCover, totalBefore, len(missingBefore))
	}

	// Stage a cover blob AND lyrics onto track 0 -> missing_cover & missing_lyrics must both drop from 4 to 3!
	t0 := missingBefore[0]
	err = st.UpsertStagedChange(model.StagedChange{
		TrackID:       t0.ID,
		Source:        "测试刮削",
		Confidence:    95,
		Proposed:      model.TagFields{Title: t0.Title, Lyrics: "[00:01.00]测试歌词"},
		CoverTempBlob: "dummy-blob-hash",
	})
	if err != nil {
		t.Fatalf("upsert staged: %v", err)
	}
	_ = st.UpdateTrackStatus(t0.ID, "staged", "已暂存", "", "", 95)

	statsAfter, err := st.GetStats()
	if err != nil {
		t.Fatalf("get stats after: %v", err)
	}
	missingAfter, totalAfter, err := st.ListTracks(store.TrackFilter{View: "missing_cover", Limit: 50})
	if err != nil {
		t.Fatalf("list missing_cover after: %v", err)
	}
	missingLrcAfter, totalLrcAfter, err := st.ListTracks(store.TrackFilter{View: "missing_lyrics", Limit: 50})
	if err != nil {
		t.Fatalf("list missing_lyrics after: %v", err)
	}
	if statsAfter.MissingCover != 3 || totalAfter != 3 || len(missingAfter) != 3 {
		t.Fatalf("expected 3 missing_cover after staging cover, got stats=%d total=%d len=%d", statsAfter.MissingCover, totalAfter, len(missingAfter))
	}
	if statsAfter.MissingLyrics != 3 || totalLrcAfter != 3 || len(missingLrcAfter) != 3 {
		t.Fatalf("expected 3 missing_lyrics after staging lyrics, got stats=%d total=%d len=%d", statsAfter.MissingLyrics, totalLrcAfter, len(missingLrcAfter))
	}

	// Unstage track 0 -> counts must restore to 4
	_ = st.DeleteStagedChange(t0.ID)
	_ = st.UpdateTrackStatus(t0.ID, "idle", "已取消暂存", "", "", 0)
	statsRestored, _ := st.GetStats()
	if statsRestored.MissingCover != 4 || statsRestored.MissingLyrics != 4 {
		t.Fatalf("expected restored counts 4/4, got %d/%d", statsRestored.MissingCover, statsRestored.MissingLyrics)
	}
}

func TestPaginatedSlimTracksOmitLyricsWhileGetTrackReturnsFull(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := NewServer(st, eng, jm)
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/api/demo/seed", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("seed demo: %v %v", resp, err)
	}
	resp.Body.Close()

	all, _, _ := st.ListTracks(store.TrackFilter{Limit: 10})
	if len(all) < 4 {
		t.Fatalf("expected 4 tracks, got %d", len(all))
	}
	// Attach staged lyrics to first track
	_ = st.UpsertStagedChange(model.StagedChange{
		TrackID:    all[0].ID,
		Source:     "网易云音乐",
		Confidence: 95,
		Proposed:   model.TagFields{Title: all[0].Title, Lyrics: "[00:01.00]很长的LRC歌词内容"},
	})
	_ = st.UpdateTrackStatus(all[0].ID, "staged", "已暂存", "", "", 95)

	// Page 1 (limit=2, offset=0) should strip heavy lyrics text while preserving has_proposed_lyrics=true
	resp, err = http.Get(ts.URL + "/api/tracks?limit=2&offset=0")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET page 1 failed: %v %v", resp, err)
	}
	var page1 struct {
		Tracks []model.Track `json:"tracks"`
		Total  int           `json:"total"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&page1)
	resp.Body.Close()
	if page1.Total != 4 || len(page1.Tracks) != 2 {
		t.Fatalf("expected total=4 len=2 on page1, got total=%d len=%d", page1.Total, len(page1.Tracks))
	}
	for _, tr := range page1.Tracks {
		if tr.Lyrics != "" {
			t.Fatalf("expected slim list to omit track.lyrics, got %q", tr.Lyrics)
		}
		if tr.ID == all[0].ID {
			if tr.Staged == nil || !tr.Staged.HasProposedLyrics || tr.Staged.Proposed.Lyrics != "" {
				t.Fatalf("expected has_proposed_lyrics=true with empty proposed.lyrics in slim list, got %+v", tr.Staged)
			}
		}
	}

	// Page 2 (limit=2, offset=2) returns remaining 2 tracks cleanly
	resp, err = http.Get(ts.URL + "/api/tracks?limit=2&offset=2")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET page 2 failed: %v %v", resp, err)
	}
	var page2 struct {
		Tracks []model.Track `json:"tracks"`
		Total  int           `json:"total"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&page2)
	resp.Body.Close()
	if page2.Total != 4 || len(page2.Tracks) != 2 {
		t.Fatalf("expected total=4 len=2 on page2, got total=%d len=%d", page2.Total, len(page2.Tracks))
	}

	// Single track detail endpoint MUST still return full lyrics!
	resp, err = http.Get(ts.URL + "/api/tracks/" + all[0].ID)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/tracks/{id} failed: %v %v", resp, err)
	}
	var full model.Track
	_ = json.NewDecoder(resp.Body).Decode(&full)
	resp.Body.Close()
	if full.Staged == nil || full.Staged.Proposed.Lyrics != "[00:01.00]很长的LRC歌词内容" {
		t.Fatalf("expected full lyrics on GET /api/tracks/{id}, got %+v", full.Staged)
	}
}

func TestScrapeQueuePushesIntoActiveRunningJob(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 1, 5)
	srv := NewServer(st, eng, jm)
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/api/demo/seed", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("seed demo: %v %v", resp, err)
	}
	resp.Body.Close()

	tracks, _, err := st.ListTracks(store.TrackFilter{Limit: 10})
	if err != nil || len(tracks) < 3 {
		t.Fatalf("expected >=3 tracks, got %d", len(tracks))
	}

	// Start scrape job #1 with track[0], then immediately pause it so we can reliably push track[1], track[2], and duplicate track[0]!
	resp, err = http.Post(ts.URL+"/api/jobs/scrape", "application/json", strings.NewReader(`{"track_ids":["`+tracks[0].ID+`"]}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("start scrape #1 failed: %v %v", resp, err)
	}
	var job1 model.BatchJob
	_ = json.NewDecoder(resp.Body).Decode(&job1)
	resp.Body.Close()

	resp, err = http.Post(ts.URL+"/api/jobs/"+job1.ID+"/pause", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("pause job failed: %v %v", resp, err)
	}
	resp.Body.Close()

	// Push tracks[1], tracks[2], and duplicate tracks[1] into the active job
	pushBody := `{"track_ids":["` + tracks[1].ID + `","` + tracks[2].ID + `","` + tracks[1].ID + `"]}`
	resp, err = http.Post(ts.URL+"/api/jobs/scrape", "application/json", strings.NewReader(pushBody))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("push into scrape queue failed: %v %v", resp, err)
	}
	var job2 model.BatchJob
	_ = json.NewDecoder(resp.Body).Decode(&job2)
	resp.Body.Close()

	if job2.ID != job1.ID {
		t.Fatalf("expected second scrape call to append into active job %s, got new job %s", job1.ID, job2.ID)
	}
	if !job2.Appended || job2.AddedCount != 2 || job2.Total != 3 {
		t.Fatalf("expected appended=true added_count=2 total=3, got %+v", job2)
	}

	// Pushing already-queued track[1] again should dedup with added_count=0
	resp, err = http.Post(ts.URL+"/api/jobs/scrape", "application/json", strings.NewReader(`{"track_ids":["`+tracks[1].ID+`"]}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("dedup push failed: %v %v", resp, err)
	}
	var job3 model.BatchJob
	_ = json.NewDecoder(resp.Body).Decode(&job3)
	resp.Body.Close()
	if job3.ID != job1.ID || !job3.Appended || job3.AddedCount != 0 || job3.Total != 3 {
		t.Fatalf("expected dedup push appended=true added_count=0 total=3, got %+v", job3)
	}

	// Cancel cleanly so background goroutines terminate immediately
	resp, err = http.Post(ts.URL+"/api/jobs/"+job1.ID+"/cancel", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("cancel job failed: %v %v", resp, err)
	}
	resp.Body.Close()
	time.Sleep(50 * time.Millisecond)
}
