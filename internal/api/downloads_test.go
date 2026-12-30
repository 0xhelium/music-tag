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

type fakeDownloadProvider struct {
	audioBaseURL string
	failResolve  atomic.Bool
}

func (f *fakeDownloadProvider) Descriptor() download.ProviderDescriptor {
	return download.ProviderDescriptor{
		ID:             "fake-music",
		Name:           "测试下载源",
		Version:        "1",
		DefaultQuality: "320",
		Sources:        []download.SourceOption{{Key: "mock", Name: "Mock"}},
		Qualities:      []download.QualityOption{{ID: "320", Label: "320K", BitrateKbps: 320}},
		Capabilities:   []string{"search", "download", "lyrics", "cover"},
	}
}

func (f *fakeDownloadProvider) Search(ctx context.Context, req download.SearchRequest) ([]model.DownloadCandidate, *download.ProviderError) {
	base := model.DownloadCandidate{ProviderID: "fake-music", Source: "mock"}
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

func (f *fakeDownloadProvider) Resolve(ctx context.Context, req download.ResolveRequest) (*download.DownloadPlan, *download.ProviderError) {
	if f.failResolve.Load() {
		return nil, &download.ProviderError{Kind: download.ErrUnsupported, Code: "TEST_FAIL", Message: "模拟上游拒绝"}
	}
	return &download.DownloadPlan{
		Resources: []download.DownloadResource{{URL: f.audioBaseURL + "/audio.wav"}},
		Audio:     download.AudioInfo{BitrateKbps: 320},
	}, nil
}

func (f *fakeDownloadProvider) FetchLyrics(ctx context.Context, source, lyricID string) (*download.Lyrics, *download.ProviderError) {
	return &download.Lyrics{Text: "[00:00.00]测试下载歌词"}, nil
}

func (f *fakeDownloadProvider) FetchArtworkURL(ctx context.Context, source, picID string) (string, *download.ProviderError) {
	return f.audioBaseURL + "/cover.png", nil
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

func newDownloadTestServer(t *testing.T) (*httptest.Server, *store.Store, model.LibraryRoot, *fakeDownloadProvider, *Server) {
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

	wavBytes := makeTestWAVBytes()
	pngBytes := makeTestCoverPNG()
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/audio.wav":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wavBytes)
		case "/cover.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(media.Close)
	provider := &fakeDownloadProvider{audioBaseURL: media.URL}
	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := newServerWithDownloads(st, eng, jm, provider, download.WithMediaClient(http.DefaultClient))
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
		_ = st.Close()
	})
	return ts, st, root, provider, srv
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
		code := doJSONRequest(t, http.MethodGet, baseURL+"/api/download/imports/"+importID, nil, &last)
		if code == http.StatusOK && last.Status == "ready" {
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
		code := doJSONRequest(t, http.MethodGet, baseURL+"/api/download/jobs/"+jobID, nil, &last)
		if code == http.StatusOK && last.Status == "completed" {
			return last
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("download job %s did not complete, last=%+v", jobID, last)
	return last
}

func TestDownloadNameBatchAutoArchiveAndUndo(t *testing.T) {
	ts, st, root, _, _ := newDownloadTestServer(t)

	var imp model.DownloadImport
	code := doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/imports", map[string]any{
		"source": "mock", "text": "晴天", "split_mode": "auto",
	}, &imp)
	if code != http.StatusOK {
		t.Fatalf("create import status=%d body=%+v", code, imp)
	}
	imp = waitDownloadImportReady(t, ts.URL, imp.ID)
	if imp.Status != "ready" || imp.ResolvedCount != 1 || len(imp.Items) != 1 {
		t.Fatalf("unexpected import after resolve: %+v", imp)
	}
	item := imp.Items[0]
	if item.Status != "resolved" || item.SelectedCandidate == nil {
		t.Fatalf("expected resolved candidate, got %+v", item)
	}
	if item.SelectedCandidate.RemoteID != "t1" {
		t.Fatalf("expected top candidate t1, got %+v", item.SelectedCandidate)
	}

	var job model.DownloadJob
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/jobs", map[string]any{
		"import_id":       imp.ID,
		"item_ids":        []string{item.ID},
		"root_id":         root.ID,
		"template":        "{artist}/{album}/{title}",
		"quality":         "320",
		"conflict_policy": "rename",
		"fetch_cover":     true,
		"fetch_lyrics":    true,
		"auto_archive":    true,
	}, &job)
	if code != http.StatusOK {
		t.Fatalf("create job status=%d", code)
	}
	job = waitDownloadJobCompleted(t, ts.URL, job.ID)
	if job.DoneCount != 1 || job.FailedCount != 0 || len(job.Items) != 1 {
		t.Fatalf("unexpected completed job: %+v", job)
	}
	di := job.Items[0]
	if di.Status != "done" || di.LocalTrackID == "" || di.CommitBatchID == "" {
		t.Fatalf("unexpected download item: %+v", di)
	}
	expectedPath := filepath.Join(root.Path, "周杰伦", "叶惠美", "晴天.wav")
	if di.TargetPath != expectedPath {
		t.Fatalf("expected target %q, got %q", expectedPath, di.TargetPath)
	}
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("archived file missing: %v", err)
	}
	meta, err := tagger.ReadMetadata(expectedPath)
	if err != nil {
		t.Fatalf("read archived metadata: %v", err)
	}
	if meta.Tags.Title != "晴天" || meta.Tags.Artist != "周杰伦" || meta.Tags.Album != "叶惠美" {
		t.Fatalf("unexpected tags after commit: %+v", meta.Tags)
	}
	if !strings.Contains(meta.Tags.Lyrics, "测试下载歌词") {
		t.Fatalf("expected embedded lyrics, got %q", meta.Tags.Lyrics)
	}
	if !meta.HasCover {
		t.Fatalf("expected embedded cover after download")
	}

	tr, err := st.GetTrack(di.LocalTrackID)
	if err != nil || tr == nil {
		t.Fatalf("get local track: %v", err)
	}
	if tr.Status != "committed" || tr.FilePath != expectedPath {
		t.Fatalf("unexpected local track after commit: %+v", tr)
	}

	var undoRes map[string]any
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/commits/"+di.CommitBatchID+"/undo", nil, &undoRes)
	if code != http.StatusOK {
		t.Fatalf("undo status=%d body=%v", code, undoRes)
	}
	if _, err := os.Stat(expectedPath); !os.IsNotExist(err) {
		t.Fatalf("archived file should be moved back to inbox after undo, stat err=%v", err)
	}
	trAfter, _ := st.GetTrack(di.LocalTrackID)
	if trAfter == nil || !strings.Contains(filepath.ToSlash(trAfter.FilePath), "/"+download.InboxDirName+"/") {
		t.Fatalf("expected undo to return file to inbox, track=%+v", trAfter)
	}
}

func TestDownloadImportAmbiguousAndRetry(t *testing.T) {
	ts, _, _, _, _ := newDownloadTestServer(t)
	var imp model.DownloadImport
	code := doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/imports", map[string]any{
		"source": "mock", "text": "双生,找不到",
	}, &imp)
	if code != http.StatusOK {
		t.Fatalf("create import status=%d", code)
	}
	imp = waitDownloadImportReady(t, ts.URL, imp.ID)
	if imp.AmbiguousCount != 1 || imp.NotFoundCount != 1 || imp.ResolvedCount != 0 {
		t.Fatalf("expected one ambiguous + one not found, got %+v", imp)
	}
	if len(imp.Items) != 2 || imp.Items[0].Status != "ambiguous" || imp.Items[1].Status != "not_found" {
		t.Fatalf("unexpected import items: %+v", imp.Items)
	}
	if imp.Items[0].SelectedCandidate != nil {
		t.Fatalf("ambiguous item must not auto-select a candidate")
	}

	// 未确认的条目不能进入下载队列
	var errResp map[string]any
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/jobs", map[string]any{
		"import_id": imp.ID, "item_ids": []string{imp.Items[0].ID},
	}, &errResp)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for ambiguous item in job, got %d body=%v", code, errResp)
	}

	var selected model.DownloadImport
	code = doJSONRequest(t, http.MethodPost,
		fmt.Sprintf("%s/api/download/imports/%s/items/%s/select", ts.URL, imp.ID, imp.Items[0].ID),
		map[string]any{"candidate_index": 1}, &selected)
	if code != http.StatusOK || selected.ResolvedCount != 1 || selected.Items[0].SelectedCandidate == nil {
		t.Fatalf("select candidate failed: code=%d import=%+v", code, selected)
	}
	if selected.Items[0].SelectedCandidate.RemoteID != "b1" {
		t.Fatalf("expected candidate b1, got %+v", selected.Items[0].SelectedCandidate)
	}

	code = doJSONRequest(t, http.MethodPost,
		fmt.Sprintf("%s/api/download/imports/%s/items/%s/retry", ts.URL, imp.ID, imp.Items[1].ID),
		map[string]any{"keyword": "晴天"}, &selected)
	if code != http.StatusOK {
		t.Fatalf("retry item status=%d", code)
	}
	imp = waitDownloadImportReady(t, ts.URL, imp.ID)
	if imp.ResolvedCount != 2 || imp.AmbiguousCount != 0 || imp.NotFoundCount != 0 {
		t.Fatalf("expected both items resolved after retry, got %+v", imp)
	}
	if imp.Items[1].Status != "resolved" || imp.Items[1].SelectedCandidate == nil {
		t.Fatalf("retried item should resolve to 晴天: %+v", imp.Items[1])
	}
}

func TestDownloadAutoArchiveOffLeavesStagedInInbox(t *testing.T) {
	ts, st, root, _, _ := newDownloadTestServer(t)
	var imp model.DownloadImport
	code := doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/imports", map[string]any{
		"source": "mock", "text": "晴天",
	}, &imp)
	if code != http.StatusOK {
		t.Fatalf("create import status=%d", code)
	}
	imp = waitDownloadImportReady(t, ts.URL, imp.ID)
	var job model.DownloadJob
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/jobs", map[string]any{
		"import_id": imp.ID, "root_id": root.ID, "template": "{artist}/{album}/{title}",
		"quality": "320", "conflict_policy": "rename", "fetch_cover": false, "fetch_lyrics": false, "auto_archive": false,
	}, &job)
	if code != http.StatusOK {
		t.Fatalf("create job status=%d", code)
	}
	job = waitDownloadJobCompleted(t, ts.URL, job.ID)
	if job.ReviewCount != 1 || job.DoneCount != 0 {
		t.Fatalf("expected one staged review item, got %+v", job)
	}
	di := job.Items[0]
	if di.Status != "needs_review" || di.LocalTrackID == "" {
		t.Fatalf("unexpected item state: %+v", di)
	}
	if _, err := os.Stat(di.TargetPath); err != nil {
		t.Fatalf("staged inbox file missing: %v", err)
	}
	if !strings.Contains(filepath.ToSlash(di.TargetPath), "/"+download.InboxDirName+"/") {
		t.Fatalf("file should remain in inbox, got %s", di.TargetPath)
	}
	if _, err := os.Stat(filepath.Join(root.Path, "周杰伦", "叶惠美", "晴天.wav")); !os.IsNotExist(err) {
		t.Fatalf("auto archive off must not write final target")
	}
	staged, err := st.GetStagedChange(di.LocalTrackID)
	if err != nil || staged == nil || staged.Proposed.Title != "晴天" || staged.TargetRelPath != "周杰伦/叶惠美/晴天.wav" {
		t.Fatalf("expected staged target path, got %+v err=%v", staged, err)
	}
}

func TestDownloadConflictPoliciesNeverOverwrite(t *testing.T) {
	ts, _, root, _, _ := newDownloadTestServer(t)
	existingDir := filepath.Join(root.Path, "周杰伦", "叶惠美")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	existingPath := filepath.Join(existingDir, "晴天.wav")
	sentinel := []byte("PRE-EXISTING-MUSIC-MUST-NOT-BE-OVERWRITTEN")
	if err := os.WriteFile(existingPath, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}

	var imp model.DownloadImport
	code := doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/imports", map[string]any{
		"source": "mock", "text": "晴天",
	}, &imp)
	if code != http.StatusOK {
		t.Fatalf("create import status=%d", code)
	}
	imp = waitDownloadImportReady(t, ts.URL, imp.ID)

	startJob := func(policy string) model.DownloadJob {
		t.Helper()
		var job model.DownloadJob
		code := doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/jobs", map[string]any{
			"import_id": imp.ID, "root_id": root.ID, "template": "{artist}/{album}/{title}",
			"quality": "320", "conflict_policy": policy, "fetch_cover": false, "fetch_lyrics": false, "auto_archive": true,
		}, &job)
		if code != http.StatusOK {
			t.Fatalf("create job policy=%s status=%d", policy, code)
		}
		return waitDownloadJobCompleted(t, ts.URL, job.ID)
	}

	skipJob := startJob("skip")
	if skipJob.SkippedCount != 1 || skipJob.DoneCount != 0 || skipJob.Items[0].Status != "skipped" ||
		skipJob.Items[0].ErrorCode != "TARGET_CONFLICT" {
		t.Fatalf("expected conflict skip, got %+v", skipJob)
	}
	after, err := os.ReadFile(existingPath)
	if err != nil || !bytes.Equal(after, sentinel) {
		t.Fatalf("skip policy must not overwrite existing file: err=%v", err)
	}
	skipInboxPath := skipJob.Items[0].TargetPath
	if !strings.Contains(filepath.ToSlash(skipInboxPath), "/"+download.InboxDirName+"/") || filepath.Clean(skipInboxPath) == filepath.Clean(existingPath) {
		t.Fatalf("skipped item should remain in inbox, got %q", skipInboxPath)
	}

	renameJob := startJob("rename")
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
	ts, _, root, provider, _ := newDownloadTestServer(t)
	var imp model.DownloadImport
	code := doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/imports", map[string]any{
		"source": "mock", "text": "晴天",
	}, &imp)
	if code != http.StatusOK {
		t.Fatalf("create import status=%d", code)
	}
	imp = waitDownloadImportReady(t, ts.URL, imp.ID)
	provider.failResolve.Store(true)
	var job model.DownloadJob
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/jobs", map[string]any{
		"import_id": imp.ID, "root_id": root.ID, "template": "{artist}/{album}/{title}",
		"quality": "320", "conflict_policy": "rename", "fetch_cover": false, "fetch_lyrics": false, "auto_archive": true,
	}, &job)
	if code != http.StatusOK {
		t.Fatalf("create job status=%d", code)
	}
	job = waitDownloadJobCompleted(t, ts.URL, job.ID)
	if job.FailedCount != 1 || job.Items[0].Status != "failed" || job.Items[0].ErrorCode != "TEST_FAIL" {
		t.Fatalf("expected one failed item, got %+v", job)
	}
	if _, err := os.Stat(filepath.Join(root.Path, "周杰伦", "叶惠美", "晴天.wav")); !os.IsNotExist(err) {
		t.Fatalf("failed item must not create a final archive file")
	}

	provider.failResolve.Store(false)
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/jobs/"+job.ID+"/retry-failed", nil, &job)
	if code != http.StatusOK {
		t.Fatalf("retry failed items status=%d", code)
	}
	job = waitDownloadJobCompleted(t, ts.URL, job.ID)
	if job.FailedCount != 0 || job.DoneCount != 1 || job.Items[0].Status != "done" {
		t.Fatalf("expected retried item to finish, got %+v", job)
	}
	if _, err := os.Stat(filepath.Join(root.Path, "周杰伦", "叶惠美", "晴天.wav")); err != nil {
		t.Fatalf("retried item should be archived: %v", err)
	}
}
