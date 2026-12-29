package api

import (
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
)

func TestDetectDuplicatesExactMetadataAndQualityRanking(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	musicDir := filepath.Join(tmp, "music")
	_ = os.MkdirAll(filepath.Join(musicDir, "A"), 0o755)
	_ = os.MkdirAll(filepath.Join(musicDir, "B"), 0o755)
	root, err := st.AddRoot(musicDir, "music")
	if err != nil {
		t.Fatalf("add root: %v", err)
	}

	// Exact binary duplicate pair
	exactPayload := []byte("identical-audio-binary-content-1234567890")
	pExact1 := filepath.Join(musicDir, "A", "晴天.mp3")
	pExact2 := filepath.Join(musicDir, "B", "晴天 (1).mp3")
	_ = os.WriteFile(pExact1, exactPayload, 0o644)
	_ = os.WriteFile(pExact2, exactPayload, 0o644)

	_ = st.UpsertTrack(&model.Track{
		RootID: root.ID, FilePath: pExact1, FileName: "晴天.mp3", DirName: "music/A",
		FileSize: int64(len(exactPayload)), Format: "MP3", BitRate: 320, DurationMs: 269000,
		Title: "晴天", Artist: "周杰伦", HasCover: true, CoverWidth: 1000, CoverHeight: 1000,
	})
	_ = st.UpsertTrack(&model.Track{
		RootID: root.ID, FilePath: pExact2, FileName: "晴天 (1).mp3", DirName: "music/B",
		FileSize: int64(len(exactPayload)), Format: "MP3", BitRate: 320, DurationMs: 269000,
		Title: "晴天", Artist: "周杰伦", HasCover: false,
	})

	// Metadata duplicate pair across Traditional vs Simplified Chinese and FLAC vs MP3
	pMetaFLAC := filepath.Join(musicDir, "A", "一路向北.flac")
	pMetaMP3 := filepath.Join(musicDir, "B", "一路向北.mp3")
	_ = os.WriteFile(pMetaFLAC, []byte("flac-larger-payload-content-00000000000000000000"), 0o644)
	_ = os.WriteFile(pMetaMP3, []byte("mp3-smaller"), 0o644)

	tFlac := &model.Track{
		RootID: root.ID, FilePath: pMetaFLAC, FileName: "一路向北.flac", DirName: "music/A",
		FileSize: 35 * 1024 * 1024, Format: "FLAC", BitRate: 1012, DurationMs: 295000,
		Title: "一路向北", Artist: "周杰伦", Album: "十一月的萧邦", HasCover: true, CoverWidth: 1200, CoverHeight: 1200, HasLyrics: true,
	}
	tMp3 := &model.Track{
		RootID: root.ID, FilePath: pMetaMP3, FileName: "一路向北.mp3", DirName: "music/B",
		FileSize: 8 * 1024 * 1024, Format: "MP3", BitRate: 192, DurationMs: 294000,
		Title: "一路向北", Artist: "周杰倫", Album: "11月的蕭邦",
	}
	_ = st.UpsertTrack(tFlac)
	_ = st.UpsertTrack(tMp3)

	// Different-duration Live track with same title/artist -> should NOT group unless ignore_duration=1
	pLive := filepath.Join(musicDir, "B", "一路向北_live.mp3")
	_ = os.WriteFile(pLive, []byte("live-payload"), 0o644)
	_ = st.UpsertTrack(&model.Track{
		RootID: root.ID, FilePath: pLive, FileName: "一路向北_live.mp3", DirName: "music/B",
		FileSize: 9 * 1024 * 1024, Format: "MP3", BitRate: 320, DurationMs: 325000,
		Title: "一路向北", Artist: "周杰伦",
	})

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := NewServer(st, eng, jm)
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Default scan (respects duration +-6s)
	resp, err := http.Get(ts.URL + "/api/duplicates")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/duplicates failed: %v %v", resp, err)
	}
	var out struct {
		Groups  []DuplicateGroup `json:"groups"`
		Summary DuplicateSummary `json:"summary"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()

	if out.Summary.ExactGroups != 1 || out.Summary.MetadataGroups != 1 || out.Summary.GroupCount != 2 {
		t.Fatalf("expected 1 exact + 1 metadata group, got summary=%+v", out.Summary)
	}
	for _, g := range out.Groups {
		if g.MatchType == "metadata" {
			if len(g.Tracks) != 2 {
				t.Fatalf("expected 2 studio copies in metadata group (excluding +30s live), got %d", len(g.Tracks))
			}
			if g.RecommendedKeepID != tFlac.ID {
				t.Fatalf("expected FLAC copy %s to be recommended keep, got %s", tFlac.ID, g.RecommendedKeepID)
			}
		}
	}

	// 2. Scan with ignore_duration=1 -> Live track joins metadata group (3 copies)
	resp, err = http.Get(ts.URL + "/api/duplicates?ignore_duration=1")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/duplicates?ignore_duration=1 failed: %v %v", resp, err)
	}
	var out2 struct {
		Groups  []DuplicateGroup `json:"groups"`
		Summary DuplicateSummary `json:"summary"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out2)
	resp.Body.Close()
	for _, g := range out2.Groups {
		if g.MatchType == "metadata" && len(g.Tracks) != 3 {
			t.Fatalf("expected 3 tracks with ignore_duration=1, got %d", len(g.Tracks))
		}
	}
}
