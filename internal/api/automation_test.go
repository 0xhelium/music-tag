package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func writeTinyWAV(t *testing.T, p string) {
	t.Helper()
	const sampleRate = 8000
	numSamples := sampleRate / 4
	dataSize := numSamples * 2
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, _ = f.Write([]byte("RIFF"))
	_ = binary.Write(f, binary.LittleEndian, uint32(36+dataSize))
	_, _ = f.Write([]byte("WAVE"))
	_, _ = f.Write([]byte("fmt "))
	_ = binary.Write(f, binary.LittleEndian, uint32(16))
	_ = binary.Write(f, binary.LittleEndian, uint16(1))
	_ = binary.Write(f, binary.LittleEndian, uint16(1))
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(f, binary.LittleEndian, uint16(2))
	_ = binary.Write(f, binary.LittleEndian, uint16(16))
	_, _ = f.Write([]byte("data"))
	_ = binary.Write(f, binary.LittleEndian, uint32(dataSize))
	buf := make([]byte, dataSize)
	for i := 0; i < numSamples; i++ {
		v := int16(math.Sin(2*math.Pi*440*float64(i)/sampleRate) * 4000)
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(v))
	}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
}

func TestAutoScrapeAndScheduledScanSwitches(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	musicDir := filepath.Join(tmp, "music")
	if err := os.MkdirAll(musicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddRoot(musicDir, "music"); err != nil {
		t.Fatal(err)
	}

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 1, 15)
	srv := NewServer(st, eng, jm)
	defer srv.Close()
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Default settings: all 3 switches OFF -> dropping a new file and scanning must NOT trigger scraping
	writeTinyWAV(t, filepath.Join(musicDir, "周杰伦 - 晴天.wav"))
	_, added1 := srv.RunScheduledScanOnce(context.Background())
	if len(added1) != 1 {
		t.Fatalf("expected 1 added track, got %d", len(added1))
	}
	if job, _ := st.GetLatestBatchJob(); job != nil {
		t.Fatalf("expected no scrape job when auto_scrape_on_import is false, got %+v", job)
	}

	// 2. Save settings enabling A, B, and C via HTTP API
	cfg := model.DefaultSettings()
	cfg.AutoScrapeOnImport = true
	cfg.AutoScrapeOnDownload = true
	cfg.AutoScanIntervalMin = 15
	raw, _ := json.Marshal(cfg)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/settings", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("PUT /api/settings failed: %v %v", resp, err)
	}
	resp.Body.Close()

	saved, err := st.GetSettings()
	if err != nil || !saved.AutoScrapeOnImport || !saved.AutoScrapeOnDownload || saved.AutoScanIntervalMin != 15 {
		t.Fatalf("unexpected persisted automation settings: %+v err=%v", saved, err)
	}

	// 3. Re-scan with NO new files -> should not enqueue any scrape job
	_, addedNone := srv.RunScheduledScanOnce(context.Background())
	if len(addedNone) != 0 {
		t.Fatalf("expected 0 new tracks on unchanged re-scan, got %d", len(addedNone))
	}
	if job, _ := st.GetLatestBatchJob(); job != nil {
		t.Fatalf("expected no scrape job when no new tracks added, got %+v", job)
	}

	// 4. Drop a second file -> scheduled scan detects AddedIDs and auto-enqueues scrape job!
	writeTinyWAV(t, filepath.Join(musicDir, "林俊杰 - 江南.wav"))
	_, added2 := srv.RunScheduledScanOnce(context.Background())
	if len(added2) != 1 {
		t.Fatalf("expected 1 newly added track, got %d", len(added2))
	}
	job, err := st.GetLatestBatchJob()
	if err != nil || job == nil || job.Total != 1 {
		t.Fatalf("expected auto-scrape batch job with total=1, got job=%+v err=%v", job, err)
	}
	// Cancel background scrape cleanly before test exits
	_, _ = jm.CancelJob(job.ID)

	// 5. Verify download switch independently: turn off AutoScrapeOnDownload -> returns false
	saved.AutoScrapeOnDownload = false
	_ = st.SaveSettings(saved)
	if srv.MaybeAutoScrapeAdded("下载归档自动刮削", added1, true) {
		t.Fatalf("expected MaybeAutoScrapeAdded(fromDownload=true) to return false when disabled")
	}
}

func TestInboxSemanticsAndDismissEndpoint(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	musicDir := filepath.Join(tmp, "music")
	_ = os.MkdirAll(musicDir, 0o755)
	root, _ := st.AddRoot(musicDir, "music")

	t1 := &model.Track{RootID: root.ID, FilePath: filepath.Join(musicDir, "1.mp3"), FileName: "1.mp3", DirName: "music", Format: "MP3", Title: "歌1", Artist: "歌手A", Status: "idle", IsInbox: true}
	t2 := &model.Track{RootID: root.ID, FilePath: filepath.Join(musicDir, "2.mp3"), FileName: "2.mp3", DirName: "music", Format: "MP3", Title: "歌2", Artist: "歌手A", Status: "staged", IsInbox: true}
	t3 := &model.Track{RootID: root.ID, FilePath: filepath.Join(musicDir, "3.mp3"), FileName: "3.mp3", DirName: "music", Format: "MP3", Title: "歌3", Artist: "歌手A", Status: "idle", IsInbox: true}
	for _, tr := range []*model.Track{t1, t2, t3} {
		_ = st.UpsertTrack(tr)
	}

	// Only idle inbox tracks (t1, t3) count as Inbox; staged track t2 is NOT double-counted
	stats, _ := st.GetStats()
	if stats.Inbox != 2 || stats.Staged != 1 {
		t.Fatalf("expected inbox=2 (excluding staged) staged=1, got %+v", stats)
	}

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 1, 15)
	srv := NewServer(st, eng, jm)
	defer srv.Close()
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Dismiss single track t1
	raw1, _ := json.Marshal(map[string]any{"track_ids": []string{t1.ID}})
	resp, err := http.Post(ts.URL+"/api/tracks/inbox-dismiss", "application/json", bytes.NewReader(raw1))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("dismiss single inbox failed: %v %v", resp, err)
	}
	resp.Body.Close()
	stats, _ = st.GetStats()
	if stats.Inbox != 1 {
		t.Fatalf("expected inbox=1 after dismissing t1, got %d", stats.Inbox)
	}

	// Dismiss all remaining idle inbox tracks
	resp, err = http.Post(ts.URL+"/api/tracks/inbox-dismiss", "application/json", bytes.NewBufferString(`{}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("dismiss all inbox failed: %v %v", resp, err)
	}
	resp.Body.Close()
	stats, _ = st.GetStats()
	if stats.Inbox != 0 {
		t.Fatalf("expected inbox=0 after dismissing all, got %d", stats.Inbox)
	}
}
