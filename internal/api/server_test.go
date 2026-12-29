package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func TestFullEndToEndLifecycleWithAuth(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := NewServer(st, eng, jm)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Embedded WebUI serves index.html without auth
	resp, err := client.Get(ts.URL + "/")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET / failed: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// 2. Protected API returns 401 before login
	resp, err = client.Get(ts.URL + "/api/tracks")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/tracks before login, got %v err=%v", resp, err)
	}
	resp.Body.Close()

	// 3. Initial admin setup creates account & sets HttpOnly session cookie
	resp, err = client.Post(ts.URL+"/api/auth/setup", "application/json", strings.NewReader(`{"username":"admin","password":"secret123"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("auth setup failed: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Duplicate setup must be rejected with 403
	resp, err = client.Post(ts.URL+"/api/auth/setup", "application/json", strings.NewReader(`{"username":"evil","password":"password123"}`))
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on duplicate setup, got %v", resp)
	}
	resp.Body.Close()

	// 4. Seed demo audio library & scan (authenticated)
	resp, err = client.Post(ts.URL+"/api/demo/seed", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("seed demo failed: %v", err)
	}
	resp.Body.Close()

	// 5. Query tracks with Chinese search
	resp, err = client.Get(ts.URL + "/api/tracks?q=%E5%91%A8%E6%9D%B0%E4%BC%A6")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("list tracks failed: %v", err)
	}
	var listRes struct {
		Tracks []model.Track `json:"tracks"`
		Total  int           `json:"total"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listRes); err != nil {
		t.Fatalf("decode tracks: %v", err)
	}
	resp.Body.Close()
	if len(listRes.Tracks) != 1 {
		t.Fatalf("expected 1 track matching 周杰伦, got %d", len(listRes.Tracks))
	}
	tr := listRes.Tracks[0]
	origPath := tr.FilePath
	origTitle := tr.Title

	// Simulate a completed scrape batch job where this track landed in 'review'
	simJob, simItems, err := st.CreateBatchJob("批量刮削 (1 首)", []string{tr.ID})
	if err != nil || len(simItems) != 1 {
		t.Fatalf("create simulated batch job: %v", err)
	}
	simItems[0].Status = "review"
	simItems[0].Stage = "待人工审核"
	_ = st.UpdateJobItem(simItems[0])
	_ = st.UpdateTrackStatus(tr.ID, "review", "待人工审核", "AMBIGUOUS", "需确认版本", 70)
	_, _ = st.RefreshBatchJobCounts(simJob.ID, "completed")

	// 6. Stage change (tags + target rename) — must sync latest batch job review_count 1->0, staged_count 0->1
	stageBody, _ := json.Marshal(map[string]any{
		"source":     "测试融合源",
		"confidence": 98,
		"proposed": model.TagFields{
			Title:       "晴天",
			Artist:      "周杰伦",
			Album:       "叶惠美",
			AlbumArtist: "周杰伦",
			Year:        "2003",
			TrackNumber: "3/11",
			Lyrics:      "[00:00.00]故事的小黄花",
		},
		"target_file_name": "03 - 晴天",
	})
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/tracks/"+tr.ID+"/stage", bytes.NewReader(stageBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stage failed: %v", err)
	}
	resp.Body.Close()

	// Verify active_job counts match library stats after resolving review -> staged
	resp, err = client.Get(ts.URL + "/api/tracks")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("list tracks after stage failed: %v", err)
	}
	var syncedRes struct {
		Stats     model.LibraryStats `json:"stats"`
		ActiveJob *model.BatchJob    `json:"active_job"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&syncedRes)
	resp.Body.Close()
	if syncedRes.Stats.Review != 0 || syncedRes.Stats.Staged != 1 {
		t.Fatalf("expected stats review=0 staged=1, got %+v", syncedRes.Stats)
	}
	if syncedRes.ActiveJob == nil || syncedRes.ActiveJob.ReviewCount != 0 || syncedRes.ActiveJob.StagedCount != 1 {
		t.Fatalf("expected active_job review=0 staged=1, got %+v", syncedRes.ActiveJob)
	}

	// Verify facets endpoint & batch-unstage then re-stage cleanly
	resp, err = client.Get(ts.URL + "/api/facets")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/facets failed: %v", err)
	}
	var facets model.LibraryFacets
	_ = json.NewDecoder(resp.Body).Decode(&facets)
	resp.Body.Close()
	if len(facets.Dirs) == 0 || len(facets.Albums) == 0 || len(facets.Artists) == 0 {
		t.Fatalf("expected non-empty facets, got %+v", facets)
	}

	// Test batch-unstage cancels pending staged track and syncs counts back to 0
	resp, err = client.Post(ts.URL+"/api/tracks/batch-unstage", "application/json", strings.NewReader(`{}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("batch-unstage failed: %v", err)
	}
	resp.Body.Close()

	resp, err = client.Get(ts.URL + "/api/tracks")
	_ = json.NewDecoder(resp.Body).Decode(&syncedRes)
	resp.Body.Close()
	if syncedRes.Stats.Staged != 0 || (syncedRes.ActiveJob != nil && syncedRes.ActiveJob.StagedCount != 0) {
		t.Fatalf("expected staged=0 after batch-unstage, got stats=%+v job=%+v", syncedRes.Stats, syncedRes.ActiveJob)
	}

	// Re-stage before commit step
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/api/tracks/"+tr.ID+"/stage", bytes.NewReader(stageBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("re-stage failed: %v", err)
	}
	resp.Body.Close()

	// Test custom cover upload & staged cover preview endpoint
	var coverBuf bytes.Buffer
	mw := multipart.NewWriter(&coverBuf)
	fw, _ := mw.CreateFormFile("file", "custom.png")
	img := image.NewRGBA(image.Rect(0, 0, 12, 12))
	img.Set(0, 0, color.RGBA{R: 100, G: 120, B: 240, A: 255})
	_ = png.Encode(fw, img)
	mw.Close()
	resp, err = client.Post(ts.URL+"/api/tracks/"+tr.ID+"/cover", mw.FormDataContentType(), &coverBuf)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("upload custom cover failed: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = client.Get(ts.URL + "/api/tracks/" + tr.ID + "/cover?staged=1")
	if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") {
		t.Fatalf("GET staged cover preview failed: status=%v ct=%q err=%v", resp, resp.Header.Get("Content-Type"), err)
	}
	resp.Body.Close()

	// Test audio upload endpoint (uploading a real WAV file into subdir 'UploadsTest')
	var upBuf bytes.Buffer
	umw := multipart.NewWriter(&upBuf)
	_ = umw.WriteField("subdir", "UploadsTest")
	ufw, _ := umw.CreateFormFile("files", "周杰伦 - 稻香.wav")
	wavBytes, _ := os.ReadFile(origPath)
	_, _ = ufw.Write(wavBytes)
	umw.Close()
	resp, err = client.Post(ts.URL+"/api/upload", umw.FormDataContentType(), &upBuf)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("upload audio failed: status=%v err=%v", resp, err)
	}
	var upRes struct {
		Uploaded []string `json:"uploaded"`
		Dir      string   `json:"dir"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&upRes)
	resp.Body.Close()
	if len(upRes.Uploaded) != 1 || upRes.Uploaded[0] != "周杰伦 - 稻香.wav" {
		t.Fatalf("unexpected upload response: %+v", upRes)
	}
	if _, err := os.Stat(filepath.Join(upRes.Dir, "周杰伦 - 稻香.wav")); err != nil {
		t.Fatalf("uploaded file not found on disk: %v", err)
	}

	// Verify GET /api/roots/{id}/dirs lists the newly created existing subdirectory 'UploadsTest'
	rootsList, _ := st.ListRoots()
	if len(rootsList) == 0 {
		t.Fatal("expected at least 1 root")
	}
	resp, err = client.Get(ts.URL + "/api/roots/" + rootsList[0].ID + "/dirs")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET root dirs failed: status=%v err=%v", resp, err)
	}
	var dirsRes struct {
		Dirs []string `json:"dirs"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&dirsRes)
	resp.Body.Close()
	foundUploadsTest := false
	for _, d := range dirsRes.Dirs {
		if d == "UploadsTest" {
			foundUploadsTest = true
			break
		}
	}
	if !foundUploadsTest {
		t.Fatalf("expected 'UploadsTest' in root dirs, got %v", dirsRes.Dirs)
	}

	// Test artist avatar upload, serving, and export to disk
	var artBuf bytes.Buffer
	amw := multipart.NewWriter(&artBuf)
	afw, _ := amw.CreateFormFile("file", "jay.png")
	_ = png.Encode(afw, img)
	amw.Close()
	resp, err = client.Post(ts.URL+"/api/artist/avatar?name=%E5%91%A8%E6%9D%B0%E4%BC%A6", amw.FormDataContentType(), &artBuf)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("upload artist avatar failed: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = client.Get(ts.URL + "/api/artist/avatar?name=%E5%91%A8%E6%9D%B0%E4%BC%A6")
	if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") {
		t.Fatalf("GET artist avatar failed: status=%v ct=%q err=%v", resp, resp.Header.Get("Content-Type"), err)
	}
	resp.Body.Close()

	resp, err = client.Post(ts.URL+"/api/artist/export?name=%E5%91%A8%E6%9D%B0%E4%BC%A6", "application/json", strings.NewReader(`{}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("export artist avatar failed: status=%v err=%v", resp, err)
	}
	var expRes struct {
		ExportedPath string `json:"exported_path"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&expRes)
	resp.Body.Close()
	if expRes.ExportedPath == "" {
		t.Fatalf("expected non-empty exported_path")
	}
	if _, err := os.Stat(expRes.ExportedPath); err != nil {
		t.Fatalf("exported artist image missing on disk: %v", err)
	}

	// 7. Commit atomically to disk
	resp, err = client.Post(ts.URL+"/api/commit", "application/json", strings.NewReader(`{}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("commit failed: %v", err)
	}
	var commitRes struct {
		Batch     model.CommitBatch `json:"batch"`
		Succeeded int               `json:"succeeded"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&commitRes)
	resp.Body.Close()
	if commitRes.Succeeded != 1 {
		t.Fatalf("expected 1 committed track, got %d", commitRes.Succeeded)
	}

	afterCommit, _ := st.GetTrack(tr.ID)
	if afterCommit.Title != "晴天" || afterCommit.Album != "叶惠美" || afterCommit.FileName != "03 - 晴天.wav" {
		t.Fatalf("unexpected committed track state: %+v", afterCommit)
	}
	if _, err := os.Stat(afterCommit.FilePath); err != nil {
		t.Fatalf("committed file missing on disk: %v", err)
	}

	// 8. Undo commit batch & verify original tags + original filename restored
	resp, err = client.Post(ts.URL+"/api/commits/"+commitRes.Batch.ID+"/undo", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("undo failed: %v", err)
	}
	var undoRes struct {
		Restored int `json:"restored"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&undoRes)
	resp.Body.Close()
	if undoRes.Restored != 1 {
		t.Fatalf("expected 1 restored track, got %d", undoRes.Restored)
	}

	afterUndo, _ := st.GetTrack(tr.ID)
	if afterUndo.FilePath != origPath || afterUndo.Title != origTitle {
		t.Fatalf("undo did not restore original state: got path=%q title=%q, want path=%q title=%q",
			afterUndo.FilePath, afterUndo.Title, origPath, origTitle)
	}
	if _, err := os.Stat(origPath); err != nil {
		t.Fatalf("restored original file missing on disk: %v", err)
	}

	// 8b. Test cross-directory Organize Preview -> Stage -> Commit -> Rollback
	// First stage clean tags, then organize into "{album_artist}/{year} - {album}/{track} - {title}"
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/api/tracks/"+tr.ID+"/stage", bytes.NewReader(stageBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stage before organize failed: %v", err)
	}
	resp.Body.Close()

	orgReqBody, _ := json.Marshal(map[string]any{
		"track_ids":           []string{tr.ID},
		"template":            "{album_artist}/{year} - {album}/{track} - {title}",
		"primary_artist_only": true,
		"conflict_policy":     "skip",
	})
	resp, err = client.Post(ts.URL+"/api/organize/preview", "application/json", bytes.NewReader(orgReqBody))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("organize preview failed: %v", err)
	}
	var orgPrev model.OrganizePreviewResult
	_ = json.NewDecoder(resp.Body).Decode(&orgPrev)
	resp.Body.Close()
	if orgPrev.MoveCount != 1 || len(orgPrev.Items) != 1 || orgPrev.Items[0].TargetRelPath != "周杰伦/2003 - 叶惠美/03 - 晴天.wav" {
		t.Fatalf("unexpected organize preview: %+v", orgPrev)
	}

	resp, err = client.Post(ts.URL+"/api/organize/stage", "application/json", bytes.NewReader(orgReqBody))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("organize stage failed: %v", err)
	}
	resp.Body.Close()

	resp, err = client.Post(ts.URL+"/api/commit", "application/json", strings.NewReader(`{}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("organize commit failed: %v", err)
	}
	var orgCommitRes struct {
		Batch     model.CommitBatch `json:"batch"`
		Succeeded int               `json:"succeeded"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&orgCommitRes)
	resp.Body.Close()
	if orgCommitRes.Succeeded != 1 {
		t.Fatalf("expected 1 organized commit, got %d", orgCommitRes.Succeeded)
	}

	afterOrg, _ := st.GetTrack(tr.ID)
	if !strings.HasSuffix(filepath.ToSlash(afterOrg.FilePath), "/周杰伦/2003 - 叶惠美/03 - 晴天.wav") {
		t.Fatalf("expected organized path, got %q", afterOrg.FilePath)
	}
	if !strings.HasSuffix(afterOrg.DirName, "/周杰伦/2003 - 叶惠美") {
		t.Fatalf("expected updated dir_name, got %q", afterOrg.DirName)
	}
	if _, err := os.Stat(afterOrg.FilePath); err != nil {
		t.Fatalf("organized file missing on disk: %v", err)
	}

	// Undo cross-directory move and verify file returns to origPath & empty archived dir cleaned up
	resp, err = client.Post(ts.URL+"/api/commits/"+orgCommitRes.Batch.ID+"/undo", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("undo organize failed: %v", err)
	}
	resp.Body.Close()
	afterOrgUndo, _ := st.GetTrack(tr.ID)
	if afterOrgUndo.FilePath != origPath {
		t.Fatalf("expected undo organize to restore %q, got %q", origPath, afterOrgUndo.FilePath)
	}
	if _, err := os.Stat(filepath.Dir(afterOrg.FilePath)); !os.IsNotExist(err) {
		t.Fatalf("expected empty archived dir to be cleaned up after undo, got err=%v", err)
	}

	// 9. Change password, logout, verify 401, then login with new password
	resp, err = client.Post(ts.URL+"/api/auth/change-password", "application/json", strings.NewReader(`{"current_password":"secret123","new_password":"newpass456"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("change password failed: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = client.Post(ts.URL+"/api/auth/logout", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("logout failed: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = client.Get(ts.URL + "/api/tracks")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %v", resp)
	}
	resp.Body.Close()

	// Old password must fail
	resp, err = client.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"secret123"}`))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with old password, got %v", resp)
	}
	resp.Body.Close()

	// New password must succeed
	resp, err = client.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"newpass456"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("login with new password failed: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = client.Get(ts.URL + "/api/tracks")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("expected 200 on /api/tracks after re-login, got %v", resp)
	}
	resp.Body.Close()
}
