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

func TestDownloadImportLibraryMatchesAndSelectAllFirst(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	musicDir := filepath.Join(tmp, "music")
	_ = os.MkdirAll(musicDir, 0o755)
	root, err := st.AddRoot(musicDir, "music")
	if err != nil {
		t.Fatalf("add root: %v", err)
	}

	// Local library has MP3 + FLAC copies of 周杰伦 - 晴天 (should pick FLAC as highest quality match)
	_ = st.UpsertTrack(&model.Track{
		RootID: root.ID, FilePath: filepath.Join(musicDir, "晴天.mp3"), FileName: "晴天.mp3", DirName: "music",
		Format: "MP3", BitRate: 192, Title: "晴天", Artist: "周杰伦", Album: "叶惠美",
	})
	_ = st.UpsertTrack(&model.Track{
		RootID: root.ID, FilePath: filepath.Join(musicDir, "晴天.flac"), FileName: "晴天.flac", DirName: "music",
		Format: "FLAC", BitRate: 980, Title: "晴天", Artist: "周杰伦", Album: "叶惠美",
	})

	// Create a completed import batch with 3 items:
	// 1. resolved matching local library (Traditional Chinese artist 周杰倫 -> still matches 周杰伦!)
	// 2. ambiguous with 2 candidates (not in library) -> select-all-first picks candidate[0]
	// 3. not_found -> stays not_found
	imp, err := st.CreateDownloadImport("prov-1", "netease", "names", "晴天\n江南\n不存在的歌", "lines", []string{"晴天", "江南", "不存在的歌"})
	if err != nil {
		t.Fatalf("create import: %v", err)
	}
	_ = st.SetDownloadImportStatus(imp.ID, "ready", "")

	c1 := model.DownloadCandidate{Source: "netease", RemoteID: "1", Title: "晴天", Artists: []string{"周杰倫"}, Album: "叶惠美"}
	imp.Items[0].Status = "resolved"
	imp.Items[0].Candidates = []model.DownloadCandidate{c1}
	imp.Items[0].SelectedCandidate = &c1
	_ = st.UpdateDownloadImportItem(imp.Items[0])

	c2a := model.DownloadCandidate{Source: "netease", RemoteID: "2a", Title: "江南", Artists: []string{"林俊杰"}, Album: "第二天堂"}
	c2b := model.DownloadCandidate{Source: "netease", RemoteID: "2b", Title: "江南 (Live)", Artists: []string{"林俊杰"}, Album: "演唱会"}
	imp.Items[1].Status = "ambiguous"
	imp.Items[1].Candidates = []model.DownloadCandidate{c2a, c2b}
	_ = st.UpdateDownloadImportItem(imp.Items[1])

	imp.Items[2].Status = "not_found"
	_ = st.UpdateDownloadImportItem(imp.Items[2])
	_, _ = st.RefreshDownloadImportCounts(imp.ID)

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 1, 15)
	srv := NewServer(st, eng, jm)
	defer srv.Close()
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Check /library-matches
	resp, err := http.Get(ts.URL + "/api/download/imports/" + imp.ID + "/library-matches")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /library-matches failed: %v %v", resp, err)
	}
	var matchOut struct {
		Matches map[string]DownloadLibraryMatch `json:"matches"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&matchOut)
	resp.Body.Close()

	m, ok := matchOut.Matches[imp.Items[0].ID]
	if !ok || m.Format != "FLAC" || m.BitRate != 980 {
		t.Fatalf("expected FLAC 980K library match for item 0, got %+v", matchOut.Matches)
	}
	if _, hasItem1 := matchOut.Matches[imp.Items[1].ID]; hasItem1 {
		t.Fatalf("did not expect library match for 江南")
	}

	// 2. Check POST /select-all-first
	resp, err = http.Post(ts.URL+"/api/download/imports/"+imp.ID+"/select-all-first", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /select-all-first failed: %v %v", resp, err)
	}
	var selOut struct {
		SelectedCount int                  `json:"selected_count"`
		Import        model.DownloadImport `json:"import"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&selOut)
	resp.Body.Close()

	if selOut.SelectedCount != 1 || selOut.Import.ResolvedCount != 2 || selOut.Import.AmbiguousCount != 0 {
		t.Fatalf("expected selected_count=1 resolved=2 ambiguous=0, got %+v", selOut)
	}

	// 3. Check POST /cancel on a resolving import preserves resolved items and cancels remaining pending/resolving items
	imp2, err := st.CreateDownloadImport("prov-1", "bilibili", "names", "水星记\n我们俩\n保留", "lines", []string{"水星记", "我们俩", "保留"})
	if err != nil {
		t.Fatalf("create import 2: %v", err)
	}
	cDone := model.DownloadCandidate{Source: "bilibili", RemoteID: "b1", Title: "水星记", Artists: []string{"郭顶"}}
	imp2.Items[0].Status = "resolved"
	imp2.Items[0].Candidates = []model.DownloadCandidate{cDone}
	imp2.Items[0].SelectedCandidate = &cDone
	_ = st.UpdateDownloadImportItem(imp2.Items[0])
	imp2.Items[1].Status = "resolving"
	_ = st.UpdateDownloadImportItem(imp2.Items[1])
	// item 2 stays "pending"

	resp, err = http.Post(ts.URL+"/api/download/imports/"+imp2.ID+"/cancel", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /cancel failed: %v %v", resp, err)
	}
	var canceledImp model.DownloadImport
	_ = json.NewDecoder(resp.Body).Decode(&canceledImp)
	resp.Body.Close()

	if canceledImp.Status != "ready" || canceledImp.ResolvedCount != 1 || canceledImp.FailedCount != 2 {
		t.Fatalf("expected canceled import status=ready resolved=1 failed=2, got %+v", canceledImp)
	}
}
