package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tagflow/music-tag/internal/download"
	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
	"github.com/tagflow/music-tag/internal/tagger"
)

type fakeDownloadGateway struct {
	wavBytes    []byte
	pngBytes    []byte
	failResolve atomic.Bool
}

func (f *fakeDownloadGateway) Descriptor(instanceID string) (download.ProviderDescriptor, error) {
	return download.ProviderDescriptor{
		ID:             instanceID,
		Name:           "测试下载源",
		Version:        "test-1",
		DefaultQuality: "320",
		Sources:        []download.SourceOption{{Key: "mock", Name: "Mock"}},
		Qualities:      []download.QualityOption{{ID: "320", Label: "320K", BitrateKbps: 320}},
		Capabilities:   []string{"search", "download", "lyrics", "artwork", "test"},
	}, nil
}

func (f *fakeDownloadGateway) Search(ctx context.Context, instanceID string, req download.SearchRequest) ([]model.DownloadCandidate, *download.ProviderError) {
	base := model.DownloadCandidate{ProviderID: instanceID, Source: "mock"}
	switch strings.TrimSpace(req.Keyword) {
	case "晴天":
		c := base
		c.RemoteID, c.Title, c.Artists, c.Album = "t1", "晴天", []string{"周杰伦"}, "叶惠美"
		c.PicID, c.LyricID = "p1", "l1"
		return []model.DownloadCandidate{c}, nil
	case "双生":
		a := base
		a.RemoteID, a.Title, a.Artists, a.Album = "a1", "双生", []string{"甲歌手"}, "甲专辑"
		b := base
		b.RemoteID, b.Title, b.Artists, b.Album = "b1", "双生", []string{"乙歌手"}, "乙专辑"
		return []model.DownloadCandidate{a, b}, nil
	default:
		return []model.DownloadCandidate{}, nil
	}
}

func (f *fakeDownloadGateway) Resolve(ctx context.Context, instanceID string, req download.ResolveRequest) (*download.DownloadPlan, *download.ProviderError) {
	if f.failResolve.Load() {
		return nil, &download.ProviderError{Kind: download.ErrUnsupported, Code: "TEST_FAIL", Message: "模拟上游拒绝"}
	}
	return &download.DownloadPlan{
		StreamToken: "test-stream",
		Audio:       download.AudioInfo{BitrateKbps: 320},
	}, nil
}

func (f *fakeDownloadGateway) OpenStream(ctx context.Context, instanceID string, plan *download.DownloadPlan) (io.ReadCloser, *download.ProviderError) {
	return io.NopCloser(bytes.NewReader(f.wavBytes)), nil
}

func (f *fakeDownloadGateway) FetchLyrics(ctx context.Context, instanceID, source, lyricID string) (*download.Lyrics, *download.ProviderError) {
	return &download.Lyrics{Text: "[00:00.00]测试下载歌词"}, nil
}

func (f *fakeDownloadGateway) FetchArtwork(ctx context.Context, instanceID, source, picID string) ([]byte, *download.ProviderError) {
	return f.pngBytes, nil
}

func (f *fakeDownloadGateway) Test(ctx context.Context, instanceID string) (string, *download.ProviderError) {
	return "模拟下载源连接正常", nil
}

func makeTestWAVBytes() []byte {
	const sampleRate = 8000
	const numSamples = sampleRate
	dataSize := numSamples * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	pcm := make([]byte, dataSize)
	for i := 0; i < numSamples; i++ {
		v := int16(math.Sin(2*math.Pi*440*float64(i)/sampleRate) * 4000)
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(v))
	}
	buf.Write(pcm)
	return buf.Bytes()
}

func makeTestCoverPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{R: 79, G: 70, B: 229, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

type downloadTestEnv struct {
	ts          *httptest.Server
	st          *store.Store
	root        model.LibraryRoot
	downloadDir string
	gateway     *fakeDownloadGateway
	instance    model.ProviderInstance
	srv         *Server
}

func newDownloadTestServer(t *testing.T) downloadTestEnv {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	musicDir := t.TempDir()
	root, err := st.AddRoot(musicDir, "测试曲库")
	if err != nil {
		t.Fatalf("add root: %v", err)
	}
	downloadDir := t.TempDir()
	settings, _ := st.GetSettings()
	settings.DownloadDir = downloadDir
	if err := st.SaveSettings(settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	inst, err := st.CreateProviderInstance(model.ProviderInstance{
		PluginID: "fake-music", Name: "测试下载源", Enabled: true, Config: map[string]string{},
	})
	if err != nil {
		t.Fatalf("create provider instance: %v", err)
	}
	provider := &fakeDownloadGateway{wavBytes: makeTestWAVBytes(), pngBytes: makeTestCoverPNG()}
	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := newServerWithGateway(st, eng, jm, provider, nil)
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
		_ = st.Close()
	})
	return downloadTestEnv{ts: ts, st: st, root: root, downloadDir: downloadDir, gateway: provider, instance: inst, srv: srv}
}

func doJSONRequest(t *testing.T, method, url string, body any, out any) int {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("decode %s %s (%d): %v body=%s", method, url, resp.StatusCode, err, string(data))
		}
	}
	return resp.StatusCode
}

func waitDownloadImportReady(t *testing.T, baseURL, importID string) model.DownloadImport {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	var last model.DownloadImport
	for time.Now().Before(deadline) {
		var current model.DownloadImport
		code := doJSONRequest(t, http.MethodGet, baseURL+"/api/download/imports/"+importID, nil, &current)
		if code == http.StatusOK {
			last = current
		}
		if code == http.StatusOK && current.Status == "ready" {
			return last
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("download import %s did not become ready, last=%+v", importID, last)
	return last
}

func waitDownloadJobCompleted(t *testing.T, baseURL, jobID string) model.DownloadJob {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	var last model.DownloadJob
	for time.Now().Before(deadline) {
		var current model.DownloadJob
		code := doJSONRequest(t, http.MethodGet, baseURL+"/api/download/jobs/"+jobID, nil, &current)
		if code == http.StatusOK {
			last = current
		}
		if code == http.StatusOK && current.Status == "completed" {
			return last
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("download job %s did not complete, last=%+v", jobID, last)
	return last
}

func (env downloadTestEnv) createImport(t *testing.T, text string) model.DownloadImport {
	t.Helper()
	var imp model.DownloadImport
	code := doJSONRequest(t, http.MethodPost, env.ts.URL+"/api/download/imports", map[string]any{
		"provider_id": env.instance.ID, "source": "mock", "text": text,
	}, &imp)
	if code != http.StatusOK {
		t.Fatalf("create import status=%d", code)
	}
	return waitDownloadImportReady(t, env.ts.URL, imp.ID)
}

func (env downloadTestEnv) createJob(t *testing.T, imp model.DownloadImport, overrides map[string]any) model.DownloadJob {
	t.Helper()
	body := map[string]any{
		"import_id": imp.ID, "root_id": env.root.ID, "template": "{artist}/{album}/{title}",
		"quality": "320", "conflict_policy": "rename", "fetch_cover": false, "fetch_lyrics": false, "auto_archive": true,
	}
	for k, v := range overrides {
		body[k] = v
	}
	var job model.DownloadJob
	code := doJSONRequest(t, http.MethodPost, env.ts.URL+"/api/download/jobs", body, &job)
	if code != http.StatusOK {
		t.Fatalf("create job status=%d body=%+v", code, job)
	}
	return waitDownloadJobCompleted(t, env.ts.URL, job.ID)
}

func TestDownloadNameBatchAutoArchiveAndUndo(t *testing.T) {
	env := newDownloadTestServer(t)
	imp := env.createImport(t, "晴天")
	if imp.Status != "ready" || imp.ResolvedCount != 1 || len(imp.Items) != 1 {
		t.Fatalf("unexpected import after resolve: %+v", imp)
	}
	item := imp.Items[0]
	if item.Status != "resolved" || item.SelectedCandidate == nil || item.SelectedCandidate.RemoteID != "t1" {
		t.Fatalf("expected resolved candidate t1, got %+v", item)
	}
	job := env.createJob(t, imp, map[string]any{"fetch_cover": true, "fetch_lyrics": true})
	if job.Status != "completed" || job.DoneCount != 1 || job.FailedCount != 0 || len(job.Items) != 1 {
		t.Fatalf("unexpected completed job: %+v", job)
	}
	di := job.Items[0]
	if di.Status != "done" || di.LocalTrackID == "" || di.CommitBatchID == "" || di.DownloadPath != "" {
		t.Fatalf("unexpected download item: %+v", di)
	}
	downloadFilePath := filepath.Join(env.downloadDir, "周杰伦 - 晴天.wav")
	expectedPath := filepath.Join(env.root.Path, "周杰伦", "叶惠美", "晴天.wav")
	if di.TargetPath != expectedPath {
		t.Fatalf("expected target %q, got %q", expectedPath, di.TargetPath)
	}
	if _, err := os.Stat(downloadFilePath); !os.IsNotExist(err) {
		t.Fatalf("download workspace file should be moved to library after auto archive")
	}
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("archived file missing: %v", err)
	}
	meta, err := tagger.ReadMetadata(expectedPath)
	if err != nil {
		t.Fatalf("read archived metadata: %v", err)
	}
	if meta.Tags.Title != "晴天" || meta.Tags.Artist != "周杰伦" || meta.Tags.Album != "叶惠美" {
		t.Fatalf("unexpected tags after archive: %+v", meta.Tags)
	}
	if !strings.Contains(meta.Tags.Lyrics, "测试下载歌词") {
		t.Fatalf("expected embedded lyrics, got %q", meta.Tags.Lyrics)
	}
	if !meta.HasCover {
		t.Fatalf("expected embedded cover after download")
	}

	var undoRes map[string]any
	code := doJSONRequest(t, http.MethodPost, env.ts.URL+"/api/commits/"+di.CommitBatchID+"/undo", nil, &undoRes)
	if code != http.StatusOK {
		t.Fatalf("undo status=%d body=%v", code, undoRes)
	}
	if _, err := os.Stat(expectedPath); !os.IsNotExist(err) {
		t.Fatalf("archived file should be moved back to download workspace after undo")
	}
	if _, err := os.Stat(downloadFilePath); err != nil {
		t.Fatalf("undo should restore file into download workspace: %v", err)
	}
	if tr, _ := env.st.GetTrack(di.LocalTrackID); tr != nil {
		t.Fatalf("undo should remove external download from library index, got %+v", tr)
	}
	var after model.DownloadJob
	doJSONRequest(t, http.MethodGet, env.ts.URL+"/api/download/jobs/"+job.ID, nil, &after)
	diAfter := after.Items[0]
	if diAfter.Status != "needs_review" || diAfter.DownloadPath != downloadFilePath || diAfter.LocalTrackID != "" || diAfter.CommitBatchID != "" {
		t.Fatalf("download item should be pending again after undo: %+v", diAfter)
	}
}

func TestDownloadImportAmbiguousAndRetry(t *testing.T) {
	env := newDownloadTestServer(t)
	imp := env.createImport(t, "双生,找不到")
	if imp.AmbiguousCount != 1 || imp.NotFoundCount != 1 || imp.ResolvedCount != 0 {
		t.Fatalf("expected one ambiguous + one not found, got %+v", imp)
	}
	if len(imp.Items) != 2 || imp.Items[0].Status != "ambiguous" || imp.Items[1].Status != "not_found" {
		t.Fatalf("unexpected import items: %+v", imp.Items)
	}
	if imp.Items[0].SelectedCandidate != nil {
		t.Fatalf("ambiguous item must not auto-select a candidate")
	}

	var errResp map[string]any
	code := doJSONRequest(t, http.MethodPost, env.ts.URL+"/api/download/jobs", map[string]any{
		"import_id": imp.ID, "item_ids": []string{imp.Items[0].ID},
	}, &errResp)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for ambiguous item in job, got %d body=%v", code, errResp)
	}

	var selected model.DownloadImport
	code = doJSONRequest(t, http.MethodPost,
		fmt.Sprintf("%s/api/download/imports/%s/items/%s/select", env.ts.URL, imp.ID, imp.Items[0].ID),
		map[string]any{"candidate_index": 1}, &selected)
	if code != http.StatusOK || selected.ResolvedCount != 1 || selected.Items[0].SelectedCandidate == nil {
		t.Fatalf("select candidate failed: code=%d import=%+v", code, selected)
	}
	if selected.Items[0].SelectedCandidate.RemoteID != "b1" {
		t.Fatalf("expected candidate b1, got %+v", selected.Items[0].SelectedCandidate)
	}

	code = doJSONRequest(t, http.MethodPost,
		fmt.Sprintf("%s/api/download/imports/%s/items/%s/retry", env.ts.URL, imp.ID, imp.Items[1].ID),
		map[string]any{"keyword": "晴天"}, &selected)
	if code != http.StatusOK {
		t.Fatalf("retry item status=%d", code)
	}
	imp = waitDownloadImportReady(t, env.ts.URL, imp.ID)
	if imp.ResolvedCount != 2 || imp.AmbiguousCount != 0 || imp.NotFoundCount != 0 {
		t.Fatalf("expected both items resolved after retry, got %+v", imp)
	}
	if imp.Items[1].Status != "resolved" || imp.Items[1].SelectedCandidate == nil {
		t.Fatalf("retried item should resolve to 晴天: %+v", imp.Items[1])
	}
}

func TestDownloadAutoArchiveOffThenManualArchive(t *testing.T) {
	env := newDownloadTestServer(t)
	imp := env.createImport(t, "晴天")
	job := env.createJob(t, imp, map[string]any{"auto_archive": false, "fetch_cover": true, "fetch_lyrics": true})
	if job.ReviewCount != 1 || job.DoneCount != 0 {
		t.Fatalf("expected one pending download item, got %+v", job)
	}
	di := job.Items[0]
	downloadFilePath := filepath.Join(env.downloadDir, "周杰伦 - 晴天.wav")
	if di.Status != "needs_review" || di.DownloadPath != downloadFilePath || di.TargetPath != downloadFilePath || di.LocalTrackID != "" {
		t.Fatalf("unexpected pending download item: %+v", di)
	}
	if _, err := os.Stat(downloadFilePath); err != nil {
		t.Fatalf("pending file should remain in download workspace: %v", err)
	}
	meta, err := tagger.ReadMetadata(downloadFilePath)
	if err != nil || meta.Tags.Title != "晴天" || meta.Tags.Artist != "周杰伦" || !meta.HasCover || !strings.Contains(meta.Tags.Lyrics, "测试下载歌词") {
		t.Fatalf("download workspace file should already be tagged: %+v err=%v", meta, err)
	}
	if _, err := os.Stat(filepath.Join(env.root.Path, "周杰伦", "叶惠美", "晴天.wav")); !os.IsNotExist(err) {
		t.Fatalf("auto archive off must not write into library root")
	}

	var archived model.DownloadJob
	code := doJSONRequest(t, http.MethodPost,
		fmt.Sprintf("%s/api/download/jobs/%s/items/%s/archive", env.ts.URL, job.ID, di.ID),
		map[string]any{}, &archived)
	if code != http.StatusOK || archived.DoneCount != 1 || archived.ReviewCount != 0 {
		t.Fatalf("manual archive failed: code=%d job=%+v", code, archived)
	}
	finalPath := filepath.Join(env.root.Path, "周杰伦", "叶惠美", "晴天.wav")
	if _, err := os.Stat(finalPath); err != nil {
		t.Fatalf("manually archived file missing: %v", err)
	}
	if _, err := os.Stat(downloadFilePath); !os.IsNotExist(err) {
		t.Fatalf("download workspace file should be moved after manual archive")
	}
	if archived.Items[0].Status != "done" || archived.Items[0].TargetPath != finalPath || archived.Items[0].CommitBatchID == "" {
		t.Fatalf("unexpected archived item: %+v", archived.Items[0])
	}
}

func TestDownloadConflictPoliciesNeverOverwrite(t *testing.T) {
	env := newDownloadTestServer(t)
	existingDir := filepath.Join(env.root.Path, "周杰伦", "叶惠美")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	existingPath := filepath.Join(existingDir, "晴天.wav")
	sentinel := []byte("PRE-EXISTING-MUSIC-MUST-NOT-BE-OVERWRITTEN")
	if err := os.WriteFile(existingPath, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	imp := env.createImport(t, "晴天")

	skipJob := env.createJob(t, imp, map[string]any{"conflict_policy": "skip"})
	if skipJob.SkippedCount != 1 || skipJob.DoneCount != 0 || skipJob.Items[0].Status != "skipped" ||
		skipJob.Items[0].ErrorCode != "TARGET_CONFLICT" {
		t.Fatalf("expected conflict skip, got %+v", skipJob)
	}
	after, err := os.ReadFile(existingPath)
	if err != nil || !bytes.Equal(after, sentinel) {
		t.Fatalf("skip policy must not overwrite existing file: err=%v", err)
	}
	skipDownloadPath := skipJob.Items[0].DownloadPath
	if skipDownloadPath == "" || !strings.HasPrefix(filepath.Clean(skipDownloadPath), filepath.Clean(env.downloadDir)) {
		t.Fatalf("skipped item should remain in download workspace, got %q", skipDownloadPath)
	}
	if _, err := os.Stat(skipDownloadPath); err != nil {
		t.Fatalf("skipped item's file should remain in download workspace")
	}

	renameJob := env.createJob(t, imp, map[string]any{"conflict_policy": "rename"})
	if renameJob.DoneCount != 1 || renameJob.Items[0].Status != "done" {
		t.Fatalf("expected rename conflict to finish, got %+v", renameJob)
	}
	renamedPath := filepath.Join(existingDir, "晴天 (2).wav")
	if renameJob.Items[0].TargetPath != renamedPath {
		t.Fatalf("expected auto-numbered target %q, got %q", renamedPath, renameJob.Items[0].TargetPath)
	}
	if _, err := os.Stat(renamedPath); err != nil {
		t.Fatalf("renamed conflict target missing: %v", err)
	}
	after, err = os.ReadFile(existingPath)
	if err != nil || !bytes.Equal(after, sentinel) {
		t.Fatalf("rename policy must not overwrite existing file: err=%v", err)
	}
}

func TestDownloadRetryFailedItems(t *testing.T) {
	env := newDownloadTestServer(t)
	imp := env.createImport(t, "晴天")
	env.gateway.failResolve.Store(true)
	job := env.createJob(t, imp, nil)
	if job.FailedCount != 1 || job.Items[0].Status != "failed" || job.Items[0].ErrorCode != "TEST_FAIL" {
		t.Fatalf("expected one failed item, got %+v", job)
	}
	if _, err := os.Stat(filepath.Join(env.root.Path, "周杰伦", "叶惠美", "晴天.wav")); !os.IsNotExist(err) {
		t.Fatalf("failed item must not create a final archive file")
	}
	if entries, _ := os.ReadDir(filepath.Join(env.downloadDir, download.DownloadIncomingDirName)); len(entries) != 0 {
		t.Fatalf("failed item must not leave temporary download files: %v", entries)
	}

	env.gateway.failResolve.Store(false)
	var retried model.DownloadJob
	code := doJSONRequest(t, http.MethodPost, env.ts.URL+"/api/download/jobs/"+job.ID+"/retry-failed", nil, &retried)
	if code != http.StatusOK {
		t.Fatalf("retry failed items status=%d", code)
	}
	job = waitDownloadJobCompleted(t, env.ts.URL, job.ID)
	if job.FailedCount != 0 || job.DoneCount != 1 || job.Items[0].Status != "done" {
		t.Fatalf("expected retried item to finish, got %+v", job)
	}
	if _, err := os.Stat(filepath.Join(env.root.Path, "周杰伦", "叶惠美", "晴天.wav")); err != nil {
		t.Fatalf("retried item should be archived: %v", err)
	}
}

func TestDownloadWorkspaceMustNotOverlapLibraryRoot(t *testing.T) {
	env := newDownloadTestServer(t)
	settings, _ := env.st.GetSettings()
	settings.DownloadDir = filepath.Join(env.root.Path, "downloads")
	if err := env.st.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	imp := env.createImport(t, "晴天")
	var errResp map[string]any
	code := doJSONRequest(t, http.MethodPost, env.ts.URL+"/api/download/jobs", map[string]any{
		"import_id": imp.ID, "root_id": env.root.ID, "template": "{artist}/{album}/{title}",
		"quality": "320", "conflict_policy": "rename", "auto_archive": true,
	}, &errResp)
	if code != http.StatusBadRequest {
		t.Fatalf("expected download workspace inside a library root to be rejected, got %d body=%v", code, errResp)
	}
	if entries, _ := os.ReadDir(filepath.Join(env.root.Path, "downloads")); len(entries) != 0 {
		t.Fatalf("overlapping download workspace must not be used")
	}
}
