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
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func TestEmptyDirsPreviewAndSafeClean(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	musicDir := filepath.Join(tmp, "music")
	outsideDir := filepath.Join(tmp, "outside-empty")
	_ = os.MkdirAll(outsideDir, 0o755)

	// 1. Nested empty dirs: ArtistEmpty/AlbumEmpty
	nestedParent := filepath.Join(musicDir, "ArtistEmpty")
	nestedChild := filepath.Join(nestedParent, "AlbumEmpty")
	_ = os.MkdirAll(nestedChild, 0o755)

	// 2. Junk-only dir: JunkOnly/.DS_Store
	junkDir := filepath.Join(musicDir, "JunkOnly")
	_ = os.MkdirAll(junkDir, 0o755)
	_ = os.WriteFile(filepath.Join(junkDir, ".DS_Store"), []byte("junk"), 0o644)

	// 3. Non-audio leftover dir: LeftoverOnly/folder.jpg + song.lrc
	leftoverDir := filepath.Join(musicDir, "LeftoverOnly")
	_ = os.MkdirAll(leftoverDir, 0o755)
	_ = os.WriteFile(filepath.Join(leftoverDir, "folder.jpg"), []byte("img"), 0o644)
	_ = os.WriteFile(filepath.Join(leftoverDir, "song.lrc"), []byte("[00:01.00]hi"), 0o644)

	// 4. Audio-bearing dir (MUST NEVER BE LISTED OR DELETED)
	audioDir := filepath.Join(musicDir, "HasAudio")
	_ = os.MkdirAll(audioDir, 0o755)
	_ = os.WriteFile(filepath.Join(audioDir, "track.mp3"), []byte("audio"), 0o644)

	// 5. Hidden dir (MUST NEVER BE LISTED OR DELETED)
	hiddenDir := filepath.Join(musicDir, ".tagflow-downloads")
	_ = os.MkdirAll(hiddenDir, 0o755)

	if _, err := st.AddRoot(musicDir, "music"); err != nil {
		t.Fatalf("add root: %v", err)
	}

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 1, 15)
	srv := NewServer(st, eng, jm)
	defer srv.Close()
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Preview default mode (include_non_audio=0): expects nestedParent, nestedChild, junkDir (3 total)
	resp, err := http.Get(ts.URL + "/api/roots/empty-dirs")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/roots/empty-dirs failed: %v %v", resp, err)
	}
	var out1 struct {
		Total int                 `json:"total"`
		Dirs  []EmptyDirCandidate `json:"dirs"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out1)
	resp.Body.Close()
	if out1.Total != 3 {
		t.Fatalf("expected 3 empty dirs in default mode, got %d: %+v", out1.Total, out1.Dirs)
	}

	// Preview include_non_audio=1: also includes leftoverDir (4 total), still excludes HasAudio, .tagflow-downloads, and musicDir root
	resp, err = http.Get(ts.URL + "/api/roots/empty-dirs?include_non_audio=1")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/roots/empty-dirs?include_non_audio=1 failed: %v %v", resp, err)
	}
	var out2 struct {
		Total int                 `json:"total"`
		Dirs  []EmptyDirCandidate `json:"dirs"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out2)
	resp.Body.Close()
	if out2.Total != 4 {
		t.Fatalf("expected 4 empty dirs with include_non_audio=1, got %d: %+v", out2.Total, out2.Dirs)
	}

	// Clean all 4 + deliberately attempt to pass root dir, outsideDir, audioDir, hiddenDir -> all 4 unsafe paths MUST be skipped!
	reqBody := map[string]any{
		"include_non_audio": true,
		"paths": []string{
			nestedParent, // intentionally pass parent before child to verify deepest-first sorting!
			nestedChild,
			junkDir,
			leftoverDir,
			musicDir,
			outsideDir,
			audioDir,
			hiddenDir,
		},
	}
	raw, _ := json.Marshal(reqBody)
	resp, err = http.Post(ts.URL+"/api/roots/empty-dirs/clean", "application/json", bytes.NewReader(raw))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /api/roots/empty-dirs/clean failed: %v %v", resp, err)
	}
	var cleanOut struct {
		RemovedCount int                 `json:"removed_count"`
		Skipped      []map[string]string `json:"skipped"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&cleanOut)
	resp.Body.Close()

	if cleanOut.RemovedCount != 4 || len(cleanOut.Skipped) != 4 {
		t.Fatalf("expected removed=4 skipped=4, got %+v", cleanOut)
	}

	// Verify removed dirs are gone
	for _, gone := range []string{nestedChild, nestedParent, junkDir, leftoverDir} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed", gone)
		}
	}
	// Verify protected dirs still exist
	for _, keep := range []string{musicDir, outsideDir, audioDir, hiddenDir} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected protected dir %s to remain intact: %v", keep, err)
		}
	}
}
