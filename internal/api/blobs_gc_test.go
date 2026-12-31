package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
	"github.com/tagflow/music-tag/internal/tagger"
)

func TestBlobStatsAndSafeGC(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	musicDir := filepath.Join(tmp, "music")
	_ = os.MkdirAll(musicDir, 0o755)
	root, _ := st.AddRoot(musicDir, "music")
	tr := &model.Track{RootID: root.ID, FilePath: filepath.Join(musicDir, "1.mp3"), FileName: "1.mp3", DirName: "music", Format: "MP3", Title: "晴天", Artist: "周杰伦"}
	_ = st.UpsertTrack(tr)

	// 1. Staged cover blob (MUST be protected)
	stagedHash, _ := tagger.SaveBlob(st.BlobsDir(), []byte("staged-cover-image-bytes-111111"))
	_ = st.UpsertStagedChange(model.StagedChange{
		TrackID:       tr.ID,
		Source:        "网易云",
		Confidence:    95,
		Proposed:      model.TagFields{Title: "晴天"},
		CoverTempBlob: stagedHash,
	})

	// 2. Artist avatar blob (MUST be protected)
	avatarHash, _ := tagger.SaveBlob(st.BlobsDir(), []byte("artist-avatar-image-bytes-22222222"))
	_ = st.UpsertArtistProfile(model.ArtistProfile{Name: "周杰伦", AvatarBlob: avatarHash, Source: "Apple"})

	// 3. Active undo snapshot blob (protected by default, reclaimable when include_undo_snapshots=true)
	undoHash, _ := tagger.SaveBlob(st.BlobsDir(), []byte("active-undo-cover-bytes-33333333333"))
	activeBatch, _ := st.CreateCommitBatch("提交1", 1)
	_ = st.AddUndoEntry(model.UndoEntry{BatchID: activeBatch.ID, TrackID: tr.ID, OrigPath: tr.FilePath, NewPath: tr.FilePath, OrigCoverBlob: undoHash, HadCover: true})

	// 4. Undone batch blob + unreferenced orphan blob (both should be classified as orphan & reclaimed immediately!)
	undoneHash, _ := tagger.SaveBlob(st.BlobsDir(), []byte("undone-batch-cover-bytes-444444444"))
	undoneBatch, _ := st.CreateCommitBatch("已撤销批次", 1)
	_ = st.AddUndoEntry(model.UndoEntry{BatchID: undoneBatch.ID, TrackID: tr.ID, OrigPath: tr.FilePath, NewPath: tr.FilePath, OrigCoverBlob: undoneHash, HadCover: true})
	_ = st.MarkCommitBatchUndone(undoneBatch.ID)

	orphanHash, _ := tagger.SaveBlob(st.BlobsDir(), []byte("orphan-discarded-cover-555555555555"))

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 1, 15)
	srv := NewServer(st, eng, jm)
	defer srv.Close()
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Check GET /api/system/blobs
	resp, err := http.Get(ts.URL + "/api/system/blobs")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/system/blobs failed: %v %v", resp, err)
	}
	var stOut BlobCacheStats
	_ = json.NewDecoder(resp.Body).Decode(&stOut)
	resp.Body.Close()

	if stOut.TotalFiles != 5 || stOut.StagedFiles != 1 || stOut.AvatarFiles != 1 || stOut.UndoFiles != 1 || stOut.OrphanFiles != 2 {
		t.Fatalf("unexpected blob stats: %+v", stOut)
	}

	// Safe GC (include_undo_snapshots=false): removes only the 2 orphan blobs (undoneHash + orphanHash)
	resp, err = http.Post(ts.URL+"/api/system/blobs/gc", "application/json", bytes.NewBufferString(`{"include_undo_snapshots":false}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /api/system/blobs/gc failed: %v %v", resp, err)
	}
	var gc1 struct {
		RemovedFiles int            `json:"removed_files"`
		FreedBytes   int64          `json:"freed_bytes"`
		Stats        BlobCacheStats `json:"stats"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&gc1)
	resp.Body.Close()

	if gc1.RemovedFiles != 2 || gc1.Stats.TotalFiles != 3 || gc1.Stats.OrphanFiles != 0 {
		t.Fatalf("expected 2 orphans removed, 3 protected remaining, got %+v", gc1)
	}
	for _, gone := range []string{orphanHash, undoneHash} {
		if _, err := os.Stat(filepath.Join(st.BlobsDir(), gone)); !os.IsNotExist(err) {
			t.Fatalf("orphan blob %s should have been deleted", gone)
		}
	}
	for _, keep := range []string{stagedHash, avatarHash, undoHash} {
		if _, err := os.Stat(filepath.Join(st.BlobsDir(), keep)); err != nil {
			t.Fatalf("protected blob %s should exist: %v", keep, err)
		}
	}

	// Deep GC (include_undo_snapshots=true): removes active undo snapshot too, still protects staged + avatar!
	resp, err = http.Post(ts.URL+"/api/system/blobs/gc", "application/json", bytes.NewBufferString(`{"include_undo_snapshots":true}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /api/system/blobs/gc (with undo) failed: %v %v", resp, err)
	}
	var gc2 struct {
		RemovedFiles int            `json:"removed_files"`
		Stats        BlobCacheStats `json:"stats"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&gc2)
	resp.Body.Close()

	if gc2.RemovedFiles != 1 || gc2.Stats.TotalFiles != 2 || gc2.Stats.UndoFiles != 0 {
		t.Fatalf("expected 1 undo blob removed, 2 (staged+avatar) remaining, got %+v", gc2)
	}
	for _, keep := range []string{stagedHash, avatarHash} {
		if _, err := os.Stat(filepath.Join(st.BlobsDir(), keep)); err != nil {
			t.Fatalf("staged/avatar blob %s must never be deleted: %v", keep, err)
		}
	}
}
