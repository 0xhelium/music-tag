package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func TestArtistMergeDetectRulesAIAndStage(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	musicDir := filepath.Join(tmp, "music")
	root, err := st.AddRoot(musicDir, "music")
	if err != nil {
		t.Fatalf("add root: %v", err)
	}

	tracks := []*model.Track{
		{RootID: root.ID, FilePath: filepath.Join(musicDir, "1.mp3"), FileName: "1.mp3", DirName: "music", Format: "MP3", Title: "泡沫", Artist: "邓紫棋", Album: "Xposed", AlbumArtist: "邓紫棋"},
		{RootID: root.ID, FilePath: filepath.Join(musicDir, "2.mp3"), FileName: "2.mp3", DirName: "music", Format: "MP3", Title: "光年之外", Artist: "G.E.M.邓紫棋", Album: "摩天动物园", AlbumArtist: "G.E.M.邓紫棋"},
		{RootID: root.ID, FilePath: filepath.Join(musicDir, "3.mp3"), FileName: "3.mp3", DirName: "music", Format: "MP3", Title: "喜欢你", Artist: "鄧紫棋", Album: "喜欢你", AlbumArtist: ""},
		{RootID: root.ID, FilePath: filepath.Join(musicDir, "4.mp3"), FileName: "4.mp3", DirName: "music", Format: "MP3", Title: "句号", Artist: "G.E.M.", Album: "摩天动物园", AlbumArtist: "G.E.M."},
		{RootID: root.ID, FilePath: filepath.Join(musicDir, "5.mp3"), FileName: "5.mp3", DirName: "music", Format: "MP3", Title: "晴天", Artist: "周杰伦", Album: "叶惠美", AlbumArtist: "周杰伦"},
		{RootID: root.ID, FilePath: filepath.Join(musicDir, "6.mp3"), FileName: "6.mp3", DirName: "music", Format: "MP3", Title: "七里香", Artist: "Jay Chou", Album: "七里香", AlbumArtist: "Jay Chou"},
		{RootID: root.ID, FilePath: filepath.Join(musicDir, "7.mp3"), FileName: "7.mp3", DirName: "music", Format: "MP3", Title: "千里之外", Artist: "周杰伦 / 费玉清", Album: "依然范特西", AlbumArtist: "周杰伦"},
	}
	for _, tr := range tracks {
		if err := st.UpsertTrack(tr); err != nil {
			t.Fatalf("upsert track %s: %v", tr.FileName, err)
		}
	}

	// Pre-stage a title edit on track 2 ("G.E.M.邓紫棋") to verify merge-stage preserves existing staged edits.
	if err := st.UpsertStagedChange(model.StagedChange{
		TrackID:    tracks[1].ID,
		Source:     "手动编辑",
		Confidence: 100,
		Proposed: model.TagFields{
			Title:       "光年之外 (修复标题)",
			Artist:      "G.E.M.邓紫棋",
			Album:       "摩天动物园",
			AlbumArtist: "G.E.M.邓紫棋",
		},
		AcceptedFields: model.FieldAcceptance{
			"title": true,
		},
	}); err != nil {
		t.Fatalf("upsert pre-staged change: %v", err)
	}

	// Mock OpenAI chat completions endpoint
	mockAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{"groups":[` +
							`{"canonical":"邓紫棋","aliases":["邓紫棋","G.E.M.","G.E.M.邓紫棋"],"reason":"同一歌手的中英文艺名","confidence":98},` +
							`{"canonical":"周杰伦","aliases":["周杰伦","Jay Chou"],"reason":"中英文艺名","confidence":99}` +
							`]}`,
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer mockAI.Close()

	settings, _ := st.GetSettings()
	settings.AIBaseURL = mockAI.URL
	settings.AIAPIKey = "test-key"
	settings.AIModel = "mock-gpt"
	if err := st.SaveSettings(settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := NewServer(st, eng, jm)
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Rules-only detection (use_ai: false)
	resp, err := http.Post(ts.URL+"/api/artists/ai-detect", "application/json", bytes.NewBufferString(`{"use_ai":false}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /api/artists/ai-detect (rules only) failed: %v %v", resp, err)
	}
	var rulesOut struct {
		AIUsed bool                    `json:"ai_used"`
		Groups []ArtistMergeSuggestion `json:"groups"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&rulesOut)
	resp.Body.Close()

	if rulesOut.AIUsed {
		t.Fatalf("expected ai_used=false when use_ai=false")
	}
	if len(rulesOut.Groups) != 1 {
		t.Fatalf("expected 1 rule group (邓紫棋/G.E.M.邓紫棋/鄧紫棋), got %d: %+v", len(rulesOut.Groups), rulesOut.Groups)
	}
	if rulesOut.Groups[0].Canonical != "邓紫棋" || len(rulesOut.Groups[0].Aliases) != 3 {
		t.Fatalf("unexpected rule group: %+v", rulesOut.Groups[0])
	}

	// 2. AI + Rules unified detection (use_ai: true)
	resp, err = http.Post(ts.URL+"/api/artists/ai-detect", "application/json", bytes.NewBufferString(`{"use_ai":true}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /api/artists/ai-detect (AI+rules) failed: %v %v", resp, err)
	}
	var aiOut struct {
		AIUsed bool                    `json:"ai_used"`
		Groups []ArtistMergeSuggestion `json:"groups"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&aiOut)
	resp.Body.Close()

	if !aiOut.AIUsed {
		t.Fatalf("expected ai_used=true")
	}
	if len(aiOut.Groups) != 2 {
		t.Fatalf("expected 2 merged groups (邓紫棋 & 周杰伦), got %d: %+v", len(aiOut.Groups), aiOut.Groups)
	}

	byCanon := make(map[string]ArtistMergeSuggestion)
	for _, g := range aiOut.Groups {
		byCanon[g.Canonical] = g
	}
	gemGroup, ok := byCanon["邓紫棋"]
	if !ok {
		t.Fatalf("missing 邓紫棋 group: %+v", aiOut.Groups)
	}
	if gemGroup.Source != "AI + 规则" || len(gemGroup.Aliases) != 4 {
		t.Fatalf("expected Union-Find to collapse 4 GEM aliases with source 'AI + 规则', got %+v", gemGroup)
	}
	jayGroup, ok := byCanon["周杰伦"]
	if !ok {
		t.Fatalf("missing 周杰伦 group: %+v", aiOut.Groups)
	}
	if jayGroup.Source != "AI 识别" || len(jayGroup.Aliases) != 2 {
		t.Fatalf("expected 2 Jay aliases (excluding collab 周杰伦 / 费玉清), got %+v", jayGroup)
	}
	for _, a := range jayGroup.Aliases {
		if a.Name == "周杰伦 / 费玉清" {
			t.Fatalf("collaboration artist must not be merged into solo artist")
		}
	}

	// 3. Batch merge-stage into staging area
	stageReq := map[string]any{
		"merges": []map[string]any{
			{
				"canonical":           "邓紫棋",
				"aliases":             []string{"G.E.M.邓紫棋", "鄧紫棋", "G.E.M."},
				"update_album_artist": true,
			},
		},
	}
	raw, _ := json.Marshal(stageReq)
	resp, err = http.Post(ts.URL+"/api/artists/merge-stage", "application/json", bytes.NewReader(raw))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /api/artists/merge-stage failed: %v %v", resp, err)
	}
	var stageOut struct {
		GroupsApplied int `json:"groups_applied"`
		StagedCount   int `json:"staged_count"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&stageOut)
	resp.Body.Close()

	if stageOut.GroupsApplied != 1 || stageOut.StagedCount != 3 {
		t.Fatalf("expected groups_applied=1 staged_count=3, got %+v", stageOut)
	}

	// Verify track 2 preserved its pre-staged title while updating artist & album_artist
	t2, err := st.GetTrack(tracks[1].ID)
	if err != nil || t2 == nil || t2.Staged == nil {
		t.Fatalf("expected track 2 to be staged: %v", err)
	}
	if t2.Status != "staged" || t2.Staged.Proposed.Artist != "邓紫棋" || t2.Staged.Proposed.AlbumArtist != "邓紫棋" {
		t.Fatalf("unexpected track 2 staged artist fields: status=%s proposed=%+v", t2.Status, t2.Staged.Proposed)
	}
	if t2.Staged.Proposed.Title != "光年之外 (修复标题)" || !t2.Staged.AcceptedFields["title"] {
		t.Fatalf("existing staged title edit was lost: proposed=%+v accepted=%+v", t2.Staged.Proposed, t2.Staged.AcceptedFields)
	}

	// Verify track 3 (empty AlbumArtist) also got AlbumArtist synced to 邓紫棋
	t3, _ := st.GetTrack(tracks[2].ID)
	if t3 == nil || t3.Staged == nil || t3.Staged.Proposed.Artist != "邓紫棋" || t3.Staged.Proposed.AlbumArtist != "邓紫棋" {
		t.Fatalf("expected track 3 artist & album_artist normalized to 邓紫棋, got %+v", t3)
	}

	// Verify collaboration track 7 was untouched
	t7, _ := st.GetTrack(tracks[6].ID)
	if t7 == nil || t7.Staged != nil || t7.Status == "staged" {
		t.Fatalf("collaboration track 7 should not have been touched: %+v", t7)
	}
}

func TestMultiArtistPreviewAndStage(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	musicDir := filepath.Join(tmp, "music")
	root, err := st.AddRoot(musicDir, "music")
	if err != nil {
		t.Fatalf("add root: %v", err)
	}

	t1 := &model.Track{RootID: root.ID, FilePath: filepath.Join(musicDir, "1.mp3"), FileName: "1.mp3", DirName: "music", Format: "MP3", Title: "千里之外", Artist: "周杰伦、费玉清", Album: "依然范特西", AlbumArtist: "周杰伦、费玉清"}
	t2 := &model.Track{RootID: root.ID, FilePath: filepath.Join(musicDir, "2.mp3"), FileName: "2.mp3", DirName: "music", Format: "MP3", Title: "小酒窝", Artist: "林俊杰 & 蔡卓妍", Album: "JJ陆", AlbumArtist: "Various Artists"}
	t3 := &model.Track{RootID: root.ID, FilePath: filepath.Join(musicDir, "3.mp3"), FileName: "3.mp3", DirName: "music", Format: "MP3", Title: "珊瑚海", Artist: "周杰伦 / 梁心颐", Album: "十一月的萧邦", AlbumArtist: "周杰伦"}
	t4 := &model.Track{RootID: root.ID, FilePath: filepath.Join(musicDir, "4.mp3"), FileName: "4.mp3", DirName: "music", Format: "MP3", Title: "Back in Black", Artist: "AC/DC", Album: "Back in Black", AlbumArtist: "AC/DC"}
	for _, tr := range []*model.Track{t1, t2, t3, t4} {
		if err := st.UpsertTrack(tr); err != nil {
			t.Fatalf("upsert: %v", err)
		}
	}

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := NewServer(st, eng, jm)
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Preview multi-artist tracks with default " / "
	resp, err := http.Get(ts.URL + "/api/artists/multi-preview")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/artists/multi-preview failed: %v %v", resp, err)
	}
	var prev struct {
		Separator             string             `json:"separator"`
		NeedsFixGroups        int                `json:"needs_fix_groups"`
		AlreadyStandardGroups int                `json:"already_standard_groups"`
		Groups                []MultiArtistGroup `json:"groups"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&prev)
	resp.Body.Close()

	if prev.Separator != " / " || prev.NeedsFixGroups != 2 || prev.AlreadyStandardGroups != 1 || len(prev.Groups) != 3 {
		t.Fatalf("unexpected multi-artist preview (AC/DC must be excluded): %+v", prev)
	}

	// 2. Stage the 2 inconsistent groups with sync_primary_album_artist=true
	reqBody := map[string]any{
		"separator":                 " / ",
		"sync_primary_album_artist": true,
		"items": []map[string]string{
			{"raw_artist": "周杰伦、费玉清", "normalized": "周杰伦 / 费玉清"},
			{"raw_artist": "林俊杰 & 蔡卓妍", "normalized": "林俊杰 / 蔡卓妍"},
		},
	}
	raw, _ := json.Marshal(reqBody)
	resp, err = http.Post(ts.URL+"/api/artists/multi-stage", "application/json", bytes.NewReader(raw))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /api/artists/multi-stage failed: %v %v", resp, err)
	}
	var stageOut struct {
		GroupsApplied int `json:"groups_applied"`
		StagedCount   int `json:"staged_count"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&stageOut)
	resp.Body.Close()

	if stageOut.GroupsApplied != 2 || stageOut.StagedCount != 2 {
		t.Fatalf("expected 2 groups / 2 staged, got %+v", stageOut)
	}

	// Track 1: AlbumArtist matched raw multi-artist -> synced to primary "周杰伦"
	got1, _ := st.GetTrack(t1.ID)
	if got1 == nil || got1.Staged == nil || got1.Staged.Proposed.Artist != "周杰伦 / 费玉清" || got1.Staged.Proposed.AlbumArtist != "周杰伦" {
		t.Fatalf("expected track 1 artist normalized and album_artist synced to 周杰伦, got %+v", got1)
	}
	// Track 2: AlbumArtist was "Various Artists" -> preserved!
	got2, _ := st.GetTrack(t2.ID)
	if got2 == nil || got2.Staged == nil || got2.Staged.Proposed.Artist != "林俊杰 / 蔡卓妍" || got2.Staged.Proposed.AlbumArtist != "Various Artists" {
		t.Fatalf("expected track 2 artist normalized while preserving Various Artists, got %+v", got2)
	}

	// 3. Verify GET /api/facets splits multi-artists into solo entries (and keeps AC/DC intact)
	fResp, err := http.Get(ts.URL + "/api/facets")
	if err != nil || fResp.StatusCode != 200 {
		t.Fatalf("GET /api/facets failed: %v %v", fResp, err)
	}
	var facets model.LibraryFacets
	_ = json.NewDecoder(fResp.Body).Decode(&facets)
	fResp.Body.Close()

	artistCounts := make(map[string]int)
	for _, a := range facets.Artists {
		artistCounts[a.Artist] = a.TrackCount
	}
	if artistCounts["周杰伦"] != 2 || artistCounts["费玉清"] != 1 || artistCounts["林俊杰"] != 1 || artistCounts["蔡卓妍"] != 1 || artistCounts["AC/DC"] != 1 {
		t.Fatalf("expected split solo artist facets, got %+v", artistCounts)
	}
	if _, hasCombo := artistCounts["周杰伦 / 梁心颐"]; hasCombo {
		t.Fatalf("combo artist should not appear as a separate entry in sidebar facets: %+v", artistCounts)
	}

	// 4. Verify GET /api/tracks?artist=周杰伦 matches both multi-artist collaborations
	trResp, err := http.Get(ts.URL + "/api/tracks?artist=%E5%91%A8%E6%9D%B0%E4%BC%A6")
	if err != nil || trResp.StatusCode != 200 {
		t.Fatalf("GET /api/tracks?artist=周杰伦 failed: %v %v", trResp, err)
	}
	var listOut struct {
		Total  int           `json:"total"`
		Tracks []model.Track `json:"tracks"`
	}
	_ = json.NewDecoder(trResp.Body).Decode(&listOut)
	trResp.Body.Close()
	if listOut.Total != 2 || len(listOut.Tracks) != 2 {
		t.Fatalf("expected 2 tracks matching solo artist 周杰伦 across collaborations, got total=%d", listOut.Total)
	}
}
