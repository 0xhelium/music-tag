package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func TestBatchDeleteTracksIndexOnlyAndDiskFiles(t *testing.T) {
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

	// Seed 4 demo WAV files
	resp, err := http.Post(ts.URL+"/api/demo/seed", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("seed demo: %v %v", resp, err)
	}
	resp.Body.Close()

	tracks, _, err := st.ListTracks(store.TrackFilter{Limit: 10})
	if err != nil || len(tracks) < 3 {
		t.Fatalf("expected >=3 tracks, got %d", len(tracks))
	}
	t0, t1, t2 := tracks[0], tracks[1], tracks[2]

	// Create a companion .lrc file next to t1 to verify sidecar LRC deletion
	lrcPath := strings.TrimSuffix(t1.FilePath, filepath.Ext(t1.FilePath)) + ".lrc"
	if err := os.WriteFile(lrcPath, []byte("[00:01.00]test"), 0o644); err != nil {
		t.Fatalf("write lrc: %v", err)
	}

	// 1. Index-only delete for t0: DB row removed, disk file preserved
	resp, err = http.Post(ts.URL+"/api/tracks/delete", "application/json",
		strings.NewReader(`{"track_ids":["`+t0.ID+`"],"delete_file":false,"delete_sidecar_lrc":false,"cleanup_empty_dirs":false}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("index-only delete failed: %v %v", resp, err)
	}
	var res1 struct {
		DeletedCount int `json:"deleted_count"`
		DeletedFiles int `json:"deleted_files"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res1)
	resp.Body.Close()
	if res1.DeletedCount != 1 || res1.DeletedFiles != 0 {
		t.Fatalf("unexpected index-only delete result: %+v", res1)
	}
	if _, err := os.Stat(t0.FilePath); err != nil {
		t.Fatalf("expected disk file preserved for index-only delete: %v", err)
	}
	if tr, _ := st.GetTrack(t0.ID); tr != nil {
		t.Fatalf("expected t0 removed from DB")
	}

	// 2. Batch disk delete for t1 & t2 with sidecar LRC cleanup
	resp, err = http.Post(ts.URL+"/api/tracks/delete", "application/json",
		strings.NewReader(`{"track_ids":["`+t1.ID+`","`+t2.ID+`"],"delete_file":true,"delete_sidecar_lrc":true,"cleanup_empty_dirs":true}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("batch disk delete failed: %v %v", resp, err)
	}
	var res2 struct {
		DeletedCount int                 `json:"deleted_count"`
		DeletedFiles int                 `json:"deleted_files"`
		Failures     []map[string]string `json:"failures"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res2)
	resp.Body.Close()
	if res2.DeletedCount != 2 || res2.DeletedFiles != 2 || len(res2.Failures) != 0 {
		t.Fatalf("unexpected batch disk delete result: %+v", res2)
	}
	if _, err := os.Stat(t1.FilePath); !os.IsNotExist(err) {
		t.Fatalf("expected t1 audio file deleted from disk")
	}
	if _, err := os.Stat(lrcPath); !os.IsNotExist(err) {
		t.Fatalf("expected t1 sidecar .lrc deleted from disk")
	}
	if _, err := os.Stat(t2.FilePath); !os.IsNotExist(err) {
		t.Fatalf("expected t2 audio file deleted from disk")
	}
	if tr, _ := st.GetTrack(t1.ID); tr != nil {
		t.Fatalf("expected t1 removed from DB")
	}
	if tr, _ := st.GetTrack(t2.ID); tr != nil {
		t.Fatalf("expected t2 removed from DB")
	}
}
