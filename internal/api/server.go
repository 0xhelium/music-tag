package api

import (
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tagflow/music-tag/internal/download"
	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scanner"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
	"github.com/tagflow/music-tag/internal/tagger"
	"github.com/tagflow/music-tag/internal/webui"
)

type Server struct {
	store           *store.Store
	engine          *scraper.Engine
	jobs            *jobs.Manager
	providerHost    *download.Host
	providerGateway download.Gateway
	downloads       *download.Manager
	mux             *http.ServeMux
	authEnabled     bool
	logFile         string
	loginLimit      *loginLimiter
	commitMu        sync.Mutex
	commitState     model.CommitState
	autoScanMu      sync.Mutex
	autoScanWake    chan struct{}
	autoScanCancel  context.CancelFunc
}

var errCommitBusy = errors.New("commit or undo is already running")

func (s *Server) SetLogFile(p string) {
	s.logFile = p
}

func (s *Server) getCommitState() model.CommitState {
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	return s.commitState
}

func (s *Server) tryStartCommit(op string, total int) bool {
	s.commitMu.Lock()
	if s.commitState.Running {
		s.commitMu.Unlock()
		return false
	}
	s.commitState = model.CommitState{
		Running:   true,
		Operation: op,
		Total:     total,
	}
	st := s.commitState
	s.commitMu.Unlock()
	s.jobs.Publish(model.SSEEvent{Type: "commit_state", Payload: st})
	return true
}

func (s *Server) updateCommitProgress(done, succeeded, failed int, currentFile string) {
	s.commitMu.Lock()
	s.commitState.Done = done
	s.commitState.Succeeded = succeeded
	s.commitState.Failed = failed
	s.commitState.CurrentFile = currentFile
	st := s.commitState
	s.commitMu.Unlock()
	s.jobs.Publish(model.SSEEvent{Type: "commit_state", Payload: st})
}

func (s *Server) finishCommit() {
	s.commitMu.Lock()
	s.commitState = model.CommitState{Running: false}
	st := s.commitState
	s.commitMu.Unlock()
	s.jobs.Publish(model.SSEEvent{Type: "commit_state", Payload: st})
}

func NewServer(st *store.Store, eng *scraper.Engine, jm *jobs.Manager) *Server {
	host := download.NewProviderHost(st)
	return newServerWithGateway(st, eng, jm, host, host)
}

func newServerWithGateway(st *store.Store, eng *scraper.Engine, jm *jobs.Manager, gateway download.Gateway, host *download.Host) *Server {
	autoCtx, autoCancel := context.WithCancel(context.Background())
	s := &Server{
		store:           st,
		engine:          eng,
		jobs:            jm,
		providerHost:    host,
		providerGateway: gateway,
		mux:             http.NewServeMux(),
		authEnabled:     true,
		loginLimit:      newLoginLimiter(),
		autoScanWake:    make(chan struct{}, 1),
		autoScanCancel:  autoCancel,
	}
	s.downloads = download.NewManager(st, gateway, jm, func(ctx context.Context, req download.ArchiveRequest) (download.ArchiveResult, error) {
		return s.archiveDownloadFile(ctx, req)
	})
	s.downloads.Start()
	s.startAutoScanLoop(autoCtx)
	s.routes()
	return s
}

// Close stops background download workers and periodic scan loop. Call it on graceful shutdown.
func (s *Server) Close() {
	if s.autoScanCancel != nil {
		s.autoScanCancel()
	}
	if s.downloads != nil {
		s.downloads.Close()
	}
	if s.providerHost != nil {
		s.providerHost.Close()
	}
}

func (s *Server) SetAuthEnabled(enabled bool) {
	s.authEnabled = enabled
}

func (s *Server) Handler() http.Handler {
	return requestLogMiddleware(corsMiddleware(s.authMiddleware(s.mux)))
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	s.mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("POST /api/auth/change-password", s.handleChangePassword)
	s.mux.HandleFunc("GET /api/events", s.handleSSE)

	// Library roots & scanning
	s.mux.HandleFunc("GET /api/roots", s.handleListRoots)
	s.mux.HandleFunc("GET /api/roots/{id}/dirs", s.handleListRootDirs)
	s.mux.HandleFunc("POST /api/roots", s.handleAddRoot)
	s.mux.HandleFunc("DELETE /api/roots/{id}", s.handleDeleteRoot)
	s.mux.HandleFunc("POST /api/roots/scan", s.handleScanRoots)
	s.mux.HandleFunc("GET /api/roots/empty-dirs", s.handlePreviewEmptyDirs)
	s.mux.HandleFunc("POST /api/roots/empty-dirs/clean", s.handleCleanEmptyDirs)

	// Tracks, media & staging
	s.mux.HandleFunc("GET /api/facets", s.handleGetFacets)
	s.mux.HandleFunc("GET /api/cover-proxy", s.handleCoverProxy)
	s.mux.HandleFunc("POST /api/upload", s.handleUploadAudio)
	s.mux.HandleFunc("GET /api/tracks", s.handleListTracks)
	s.mux.HandleFunc("GET /api/tracks/{id}", s.handleGetTrack)
	s.mux.HandleFunc("GET /api/tracks/{id}/cover", s.handleTrackCover)
	s.mux.HandleFunc("POST /api/tracks/{id}/cover", s.handleUploadTrackCover)
	s.mux.HandleFunc("GET /api/tracks/{id}/audio", s.handleTrackAudio)
	s.mux.HandleFunc("PUT /api/tracks/{id}/stage", s.handleStageTrack)
	s.mux.HandleFunc("DELETE /api/tracks/{id}/stage", s.handleUnstageTrack)
	s.mux.HandleFunc("POST /api/tracks/batch-unstage", s.handleBatchUnstage)
	s.mux.HandleFunc("POST /api/tracks/{id}/fetch-url", s.handleFetchURL)
	s.mux.HandleFunc("POST /api/tracks/batch-stage", s.handleBatchStage)
	s.mux.HandleFunc("POST /api/tracks/inbox-dismiss", s.handleDismissInbox)
	s.mux.HandleFunc("POST /api/tracks/delete", s.handleDeleteTracks)
	s.mux.HandleFunc("GET /api/duplicates", s.handleDetectDuplicates)
	s.mux.HandleFunc("POST /api/organize/preview", s.handleOrganizePreview)
	s.mux.HandleFunc("POST /api/organize/stage", s.handleOrganizeStage)

	// Music download (name-list batch import -> queue -> inbox -> auto archive)
	s.mux.HandleFunc("GET /api/download/providers", s.handleDownloadProviders)
	s.mux.HandleFunc("GET /api/download/provider-types", s.handleListProviderTypes)
	s.mux.HandleFunc("POST /api/download/provider-types/upload", s.handleUploadProviderPackage)
	s.mux.HandleFunc("DELETE /api/download/provider-types/{pluginId}", s.handleUninstallProviderPackage)
	s.mux.HandleFunc("GET /api/download/provider-instances", s.handleListProviderInstances)
	s.mux.HandleFunc("POST /api/download/provider-instances", s.handleCreateProviderInstance)
	s.mux.HandleFunc("PUT /api/download/provider-instances/{id}", s.handleUpdateProviderInstance)
	s.mux.HandleFunc("DELETE /api/download/provider-instances/{id}", s.handleDeleteProviderInstance)
	s.mux.HandleFunc("POST /api/download/provider-instances/{id}/test", s.handleTestProviderInstance)
	s.mux.HandleFunc("POST /api/download/imports", s.handleCreateDownloadImport)
	s.mux.HandleFunc("GET /api/download/imports", s.handleListDownloadImports)
	s.mux.HandleFunc("GET /api/download/imports/{id}", s.handleGetDownloadImport)
	s.mux.HandleFunc("GET /api/download/imports/{id}/library-matches", s.handleDownloadImportLibraryMatches)
	s.mux.HandleFunc("POST /api/download/imports/{id}/select-all-first", s.handleSelectAllFirstCandidates)
	s.mux.HandleFunc("POST /api/download/imports/{id}/cancel", s.handleCancelDownloadImport)
	s.mux.HandleFunc("POST /api/download/imports/{id}/items/{itemId}/select", s.handleSelectDownloadCandidate)
	s.mux.HandleFunc("POST /api/download/imports/{id}/items/{itemId}/retry", s.handleRetryDownloadImportItem)
	s.mux.HandleFunc("POST /api/download/jobs", s.handleCreateDownloadJob)
	s.mux.HandleFunc("GET /api/download/jobs", s.handleListDownloadJobs)
	s.mux.HandleFunc("GET /api/download/jobs/{id}", s.handleGetDownloadJob)
	s.mux.HandleFunc("POST /api/download/jobs/{id}/pause", s.handlePauseDownloadJob)
	s.mux.HandleFunc("POST /api/download/jobs/{id}/resume", s.handleResumeDownloadJob)
	s.mux.HandleFunc("POST /api/download/jobs/{id}/cancel", s.handleCancelDownloadJob)
	s.mux.HandleFunc("POST /api/download/jobs/{id}/retry-failed", s.handleRetryFailedDownloadItems)
	s.mux.HandleFunc("POST /api/download/jobs/{id}/archive-all", s.handleArchiveAllDownloadItems)
	s.mux.HandleFunc("POST /api/download/jobs/{id}/items/{itemId}/archive", s.handleArchiveDownloadItem)

	// Jobs & Batch Review
	s.mux.HandleFunc("POST /api/jobs/scrape", s.handleStartScrape)
	s.mux.HandleFunc("POST /api/jobs/ai-review", s.handleStartAIReview)
	s.mux.HandleFunc("POST /api/review/batch-accept", s.handleReviewBatchAccept)
	s.mux.HandleFunc("POST /api/review/batch-dismiss", s.handleReviewBatchDismiss)
	s.mux.HandleFunc("GET /api/jobs/latest", s.handleLatestJob)
	s.mux.HandleFunc("POST /api/jobs/{id}/pause", s.handlePauseJob)
	s.mux.HandleFunc("POST /api/jobs/{id}/resume", s.handleResumeJob)
	s.mux.HandleFunc("POST /api/jobs/{id}/cancel", s.handleCancelJob)
	s.mux.HandleFunc("POST /api/jobs/{id}/retry-failed", s.handleRetryFailed)

	// Commit & Undo
	s.mux.HandleFunc("POST /api/commit", s.handleCommit)
	s.mux.HandleFunc("GET /api/commits", s.handleListCommits)
	s.mux.HandleFunc("POST /api/commits/{id}/undo", s.handleUndoCommit)

	// Settings, AI, Artists & Demo helper
	s.mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	s.mux.HandleFunc("PUT /api/settings", s.handleSaveSettings)
	s.mux.HandleFunc("GET /api/system/capabilities", s.handleSystemCapabilities)
	s.mux.HandleFunc("GET /api/system/blobs", s.handleGetBlobStats)
	s.mux.HandleFunc("POST /api/system/blobs/gc", s.handleGCBlobs)
	s.mux.HandleFunc("GET /api/logs", s.handleGetLogs)
	s.mux.HandleFunc("POST /api/ai/test", s.handleTestAI)
	s.mux.HandleFunc("POST /api/tracks/{id}/ai-analyze", s.handleTrackAIAnalyze)
	s.mux.HandleFunc("GET /api/artist", s.handleGetArtist)
	s.mux.HandleFunc("GET /api/artist/avatar", s.handleGetArtistAvatar)
	s.mux.HandleFunc("POST /api/artist/scrape", s.handleScrapeArtistAvatar)
	s.mux.HandleFunc("POST /api/artist/avatar", s.handleUploadArtistAvatar)
	s.mux.HandleFunc("POST /api/artist/export", s.handleExportArtistAvatar)
	s.mux.HandleFunc("POST /api/artists/batch-scrape", s.handleBatchScrapeArtists)
	s.mux.HandleFunc("POST /api/artists/ai-detect", s.handleAIDetectArtists)
	s.mux.HandleFunc("POST /api/artists/merge-stage", s.handleMergeStageArtists)
	s.mux.HandleFunc("GET /api/artists/multi-preview", s.handleMultiArtistPreview)
	s.mux.HandleFunc("POST /api/artists/multi-stage", s.handleMultiArtistStage)
	s.mux.HandleFunc("POST /api/demo/seed", s.handleSeedDemo)

	// Embedded WebUI static SPA
	distFS, err := webui.DistFS()
	if err == nil {
		fileServer := http.FileServer(http.FS(distFS))
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, http.StatusNotFound, "API endpoint not found")
				return
			}
			clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(r.URL.Path)), "/")
			if clean == "" || clean == "." {
				clean = "index.html"
			}
			if _, err := fs.Stat(distFS, clean); err != nil {
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/"
				fileServer.ServeHTTP(w, r2)
				return
			}
			fileServer.ServeHTTP(w, r)
		})
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "tagflow",
		"time":    time.Now().UTC(),
	})
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := s.jobs.Subscribe()
	defer unsub()

	// Send initial ping + latest job state immediately
	fmt.Fprintf(w, "event: ping\ndata: {\"ok\":true}\n\n")
	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		b, _ := json.Marshal(model.SSEEvent{
			Type:      "job_update",
			JobID:     latest.ID,
			Timestamp: time.Now().UTC(),
			Payload:   latest,
		})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	if cs := s.getCommitState(); cs.Running {
		b, _ := json.Marshal(model.SSEEvent{
			Type:      "commit_state",
			Timestamp: time.Now().UTC(),
			Payload:   cs,
		})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	flusher.Flush()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case ev := <-ch:
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}
}

func (s *Server) handleListRoots(w http.ResponseWriter, r *http.Request) {
	roots, err := s.store.ListRoots()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"roots": roots})
}

func (s *Server) handleListRootDirs(w http.ResponseWriter, r *http.Request) {
	rootID := r.PathValue("id")
	roots, err := s.store.ListRoots()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var target *model.LibraryRoot
	for i := range roots {
		if roots[i].ID == rootID {
			target = &roots[i]
			break
		}
	}
	if target == nil {
		writeError(w, http.StatusNotFound, "未找到该曲库根目录")
		return
	}

	dirs := make([]string, 0, 32)
	const maxDirs = 500
	const maxDepth = 5
	_ = filepath.WalkDir(target.Path, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || !d.IsDir() {
			return nil
		}
		if p == target.Path {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(target.Path, p)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		depth := strings.Count(slashRel, "/") + 1
		if depth > maxDepth {
			return filepath.SkipDir
		}
		dirs = append(dirs, slashRel)
		if len(dirs) >= maxDirs {
			return filepath.SkipAll
		}
		return nil
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"root": target,
		"dirs": dirs,
	})
}

func (s *Server) handleAddRoot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	p := strings.TrimSpace(body.Path)
	if p == "" {
		writeError(w, http.StatusBadRequest, "目录路径不能为空")
		return
	}
	info, err := os.Stat(p)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("目录不存在或无法访问: %s", p))
		return
	}

	root, err := s.store.AddRoot(p, body.Name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	res, scanErr := scanner.ScanRoot(r.Context(), s.store, root, func(scanned int, file string) {
		if scanned%20 == 0 {
			s.jobs.Publish(model.SSEEvent{
				Type: "scan_update",
				Payload: map[string]any{
					"root_id": root.ID,
					"scanned": scanned,
					"file":    file,
				},
			})
		}
	})
	if scanErr != nil {
		writeError(w, http.StatusInternalServerError, scanErr.Error())
		return
	}
	s.jobs.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true, "result": res}})
	if len(res.AddedIDs) > 0 {
		s.MaybeAutoScrapeAdded("新目录入库自动刮削", res.AddedIDs, false)
	}
	writeJSON(w, http.StatusOK, map[string]any{"root": root, "scan": res})
}

func (s *Server) handleDeleteRoot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteRoot(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleScanRoots(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RootID string `json:"root_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	roots, err := s.store.ListRoots()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var results []scanner.ScanResult
	var allAddedIDs []string
	for _, root := range roots {
		if body.RootID != "" && root.ID != body.RootID {
			continue
		}
		res, err := scanner.ScanRoot(r.Context(), s.store, root, nil)
		if err != nil {
			res.Errors = append(res.Errors, err.Error())
		}
		if len(res.AddedIDs) > 0 {
			allAddedIDs = append(allAddedIDs, res.AddedIDs...)
		}
		results = append(results, res)
	}
	s.jobs.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true, "results": results}})
	if len(allAddedIDs) > 0 {
		s.MaybeAutoScrapeAdded("增量扫描自动刮削", allAddedIDs, false)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleGetFacets(w http.ResponseWriter, r *http.Request) {
	facets, err := s.store.GetFacets()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, facets)
}

func (s *Server) handleListTracks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	tracks, total, err := s.store.ListTracks(store.TrackFilter{
		View:      q.Get("view"),
		RootID:    q.Get("root_id"),
		Dir:       q.Get("dir"),
		DirPrefix: q.Get("dir_prefix"),
		Album:     q.Get("album"),
		Artist:    q.Get("artist"),
		Query:     q.Get("q"),
		Limit:     limit,
		Offset:    offset,
		Slim:      true,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Fast path for infinite-scroll subsequent pages: skip heavy facets/commits recalculation
	if offset > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"tracks": tracks,
			"total":  total,
		})
		return
	}

	stats, _ := s.store.GetStats()
	dirs, _ := s.store.ListDirectories()
	facets, _ := s.store.GetFacets()
	latestJob, _ := s.store.GetLatestBatchJob()
	commits, _ := s.store.ListCommitBatches(10)

	writeJSON(w, http.StatusOK, map[string]any{
		"tracks":         tracks,
		"total":          total,
		"stats":          stats,
		"directories":    dirs,
		"facets":         facets,
		"active_job":     latestJob,
		"commit_state":   s.getCommitState(),
		"commit_batches": commits,
	})
}

func (s *Server) handleGetTrack(w http.ResponseWriter, r *http.Request) {
	tr, err := s.store.GetTrack(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tr == nil {
		writeError(w, http.StatusNotFound, "track not found")
		return
	}
	writeJSON(w, http.StatusOK, tr)
}

func (s *Server) handleTrackCover(w http.ResponseWriter, r *http.Request) {
	tr, err := s.store.GetTrack(r.PathValue("id"))
	if err != nil || tr == nil {
		http.NotFound(w, r)
		return
	}

	if r.URL.Query().Get("staged") == "1" {
		if tr.Staged == nil {
			http.NotFound(w, r)
			return
		}
		if tr.Staged.CoverTempBlob != "" {
			if b, err := tagger.LoadBlob(s.store.BlobsDir(), tr.Staged.CoverTempBlob); err == nil && len(b) > 0 {
				w.Header().Set("Content-Type", detectCoverContentType(b))
				w.Header().Set("Cache-Control", "public, max-age=300")
				_, _ = w.Write(b)
				return
			}
		}
		// Fallback: lazy-download staged cover_url if blob wasn't persisted yet
		if strings.TrimSpace(tr.Staged.Proposed.CoverURL) != "" {
			settings, _ := s.store.GetSettings()
			s.engine.Configure(settings.HTTPProxy)
			if imgBytes, info, _ := s.engine.DownloadCover(r.Context(), tr.Staged.Proposed.CoverURL, settings.MinCoverSize); len(imgBytes) > 0 {
				if h, err := tagger.SaveBlob(s.store.BlobsDir(), imgBytes); err == nil {
					tr.Staged.CoverTempBlob = h
					tr.Staged.Proposed.CoverInfo = info
					_ = s.store.UpsertStagedChange(*tr.Staged)
				}
				w.Header().Set("Content-Type", detectCoverContentType(imgBytes))
				w.Header().Set("Cache-Control", "no-cache")
				_, _ = w.Write(imgBytes)
				return
			}
		}
		http.NotFound(w, r)
		return
	}

	img, mime, err := tagger.ReadCover(tr.FilePath)
	if err != nil || len(img) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(img)
}

func (s *Server) handleCoverProxy(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		writeError(w, http.StatusBadRequest, "invalid cover url")
		return
	}
	host := strings.ToLower(parsed.Hostname())
	allowedHosts := []string{
		"music.126.net",
		"mzstatic.com",
		"gtimg.cn",
		"kugou.com",
		"migu.cn",
		"dzcdn.net",
		"deezer.com",
		"coverartarchive.org",
		"archive.org",
		"discogs.com",
		"scdn.co",
	}
	allowed := false
	for _, suf := range allowedHosts {
		if host == suf || strings.HasSuffix(host, "."+suf) {
			allowed = true
			break
		}
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "unsupported cover host")
		return
	}

	settings, _ := s.store.GetSettings()
	s.engine.Configure(settings.HTTPProxy)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	imgBytes, _, tr := s.engine.DownloadCover(ctx, rawURL, 0)
	if len(imgBytes) == 0 {
		writeError(w, http.StatusBadGateway, tr.Detail)
		return
	}
	w.Header().Set("Content-Type", detectCoverContentType(imgBytes))
	w.Header().Set("Cache-Control", "public, max-age=1800")
	_, _ = w.Write(imgBytes)
}

func (s *Server) handleUploadTrackCover(w http.ResponseWriter, r *http.Request) {
	trackID := r.PathValue("id")
	tr, err := s.store.GetTrack(trackID)
	if err != nil || tr == nil {
		writeError(w, http.StatusNotFound, "track not found")
		return
	}
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "解析封面上传失败")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "缺少封面图片文件")
		return
	}
	defer file.Close()

	imgBytes, err := io.ReadAll(io.LimitReader(file, 15<<20))
	if err != nil || len(imgBytes) < 32 {
		writeError(w, http.StatusBadRequest, "封面图片内容无效")
		return
	}
	ct := detectCoverContentType(imgBytes)
	if !strings.HasPrefix(ct, "image/") {
		writeError(w, http.StatusBadRequest, "仅支持 JPG / PNG / WebP / GIF 封面图片")
		return
	}

	hash, err := tagger.SaveBlob(s.store.BlobsDir(), imgBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	info := fmt.Sprintf("%.0f KB", float64(len(imgBytes))/1024.0)
	if wPx, hPx, fmtName, ok := tagger.DecodeImageDimensions(imgBytes); ok && wPx > 0 {
		info = fmt.Sprintf("%d×%d %s (%.0f KB)", wPx, hPx, fmtName, float64(len(imgBytes))/1024.0)
	}

	var sc model.StagedChange
	if tr.Staged != nil {
		sc = *tr.Staged
	} else {
		sc = model.StagedChange{
			TrackID:    trackID,
			Source:     "本地上传封面",
			Confidence: 100,
			Proposed: model.TagFields{
				Title:       tr.Title,
				Artist:      tr.Artist,
				Album:       tr.Album,
				AlbumArtist: tr.AlbumArtist,
				Year:        tr.Year,
				TrackNumber: tr.TrackNumber,
				DiscNumber:  tr.DiscNumber,
				Genre:       tr.Genre,
				Lyrics:      tr.Lyrics,
			},
		}
	}
	sc.CoverTempBlob = hash
	sc.Proposed.CoverInfo = info
	if sc.AcceptedFields == nil {
		sc.AcceptedFields = model.FieldAcceptance{
			"title": true, "artist": true, "album": true, "album_artist": true,
			"year": true, "track_number": true, "disc_number": true, "genre": true,
			"lyrics": true, "cover": true,
		}
	} else {
		sc.AcceptedFields["cover"] = true
	}

	if err := s.store.UpsertStagedChange(sc); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.UpdateTrackStatus(trackID, "staged", "已暂存 (新封面)", "", "", sc.Confidence)
	if job, err := s.store.SyncTrackStatusInLatestJob(trackID, "staged", "已暂存 (新封面)"); err == nil && job != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: job.ID, Payload: job})
	}
	updated, _ := s.store.GetTrack(trackID)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleUploadAudio(w http.ResponseWriter, r *http.Request) {
	// Allow up to 512MB streaming multipart upload (32MB in-memory buffer, rest spilled to temp)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "解析上传文件失败: "+err.Error())
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	roots, err := s.store.ListRoots()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	rootID := strings.TrimSpace(r.FormValue("root_id"))
	var targetRoot *model.LibraryRoot
	if rootID != "" {
		for i := range roots {
			if roots[i].ID == rootID {
				targetRoot = &roots[i]
				break
			}
		}
	} else if len(roots) > 0 {
		targetRoot = &roots[0]
	}

	// If no library root configured yet, create default uploads folder inside dataDir
	if targetRoot == nil {
		uploadRootDir := filepath.Join(s.store.DataDir(), "uploads")
		if err := os.MkdirAll(uploadRootDir, 0o755); err != nil {
			writeError(w, http.StatusInternalServerError, "无法创建默认上传目录: "+err.Error())
			return
		}
		rt, err := s.store.AddRoot(uploadRootDir, "上传曲库 (Uploads)")
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		targetRoot = &rt
	}

	// Clean optional relative subdir and enforce staying strictly inside targetRoot
	subdir := strings.TrimSpace(r.FormValue("subdir"))
	targetDir := targetRoot.Path
	if subdir != "" {
		subdir = strings.ReplaceAll(subdir, "\\", "/")
		parts := strings.Split(subdir, "/")
		var safeParts []string
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" || p == "." || p == ".." {
				continue
			}
			safeParts = append(safeParts, p)
		}
		if len(safeParts) > 0 {
			targetDir = filepath.Join(append([]string{targetRoot.Path}, safeParts...)...)
		}
	}
	absTargetDir, err := filepath.Abs(targetDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的目标目录")
		return
	}
	relCheck, relErr := filepath.Rel(targetRoot.Path, absTargetDir)
	if relErr != nil || strings.HasPrefix(relCheck, "..") {
		writeError(w, http.StatusForbidden, "目标子目录超出曲库根目录范围")
		return
	}
	if err := os.MkdirAll(absTargetDir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "创建目标目录失败: "+err.Error())
		return
	}

	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		writeError(w, http.StatusBadRequest, "未选择任何音频文件")
		return
	}

	overwrite := r.FormValue("overwrite") == "1"
	uploaded := make([]string, 0, len(files))
	skipped := make([]map[string]string, 0)

	for _, fh := range files {
		baseName := filepath.Base(strings.ReplaceAll(fh.Filename, "\\", "/"))
		ext := strings.ToLower(filepath.Ext(baseName))
		if !scanner.SupportedExtensions[ext] {
			skipped = append(skipped, map[string]string{"file": baseName, "reason": "不支持的音频格式 (" + ext + ")"})
			continue
		}

		dstPath := filepath.Join(absTargetDir, baseName)
		if !overwrite {
			if _, statErr := os.Stat(dstPath); statErr == nil {
				stem := strings.TrimSuffix(baseName, filepath.Ext(baseName))
				for idx := 1; idx < 1000; idx++ {
					cand := filepath.Join(absTargetDir, fmt.Sprintf("%s (%d)%s", stem, idx, filepath.Ext(baseName)))
					if _, e := os.Stat(cand); os.IsNotExist(e) {
						dstPath = cand
						break
					}
				}
			}
		}

		src, err := fh.Open()
		if err != nil {
			skipped = append(skipped, map[string]string{"file": baseName, "reason": err.Error()})
			continue
		}
		tmpPath := dstPath + ".tagflow-uploading"
		out, err := os.Create(tmpPath)
		if err != nil {
			src.Close()
			skipped = append(skipped, map[string]string{"file": baseName, "reason": err.Error()})
			continue
		}
		_, copyErr := io.Copy(out, src)
		src.Close()
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tmpPath)
			skipped = append(skipped, map[string]string{"file": baseName, "reason": "写入磁盘失败"})
			continue
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			_ = os.Remove(dstPath)
			if err2 := os.Rename(tmpPath, dstPath); err2 != nil {
				_ = os.Remove(tmpPath)
				skipped = append(skipped, map[string]string{"file": baseName, "reason": err2.Error()})
				continue
			}
		}
		uploaded = append(uploaded, filepath.Base(dstPath))
	}

	var scanRes scanner.ScanResult
	if len(uploaded) > 0 {
		scanRes, _ = scanner.ScanRoot(r.Context(), s.store, *targetRoot, nil)
		s.jobs.Publish(model.SSEEvent{
			Type:    "scan_update",
			Payload: map[string]any{"done": true, "uploaded": len(uploaded), "result": scanRes},
		})
		if len(scanRes.AddedIDs) > 0 {
			s.MaybeAutoScrapeAdded("上传新歌自动刮削", scanRes.AddedIDs, false)
		}
	}

	logger.Module("upload").Info("音频上传处理完成",
		"root", targetRoot.Name,
		"dir", absTargetDir,
		"uploaded", len(uploaded),
		"skipped", len(skipped),
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"root":     targetRoot,
		"dir":      absTargetDir,
		"uploaded": uploaded,
		"skipped":  skipped,
		"scan":     scanRes,
	})
}

func detectCoverContentType(b []byte) string {
	if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		return "image/webp"
	}
	return http.DetectContentType(b)
}

func (s *Server) handleTrackAudio(w http.ResponseWriter, r *http.Request) {
	tr, err := s.store.GetTrack(r.PathValue("id"))
	if err != nil || tr == nil {
		http.NotFound(w, r)
		return
	}
	if ok, err := s.store.IsPathInsideAnyRoot(tr.FilePath); !ok || err != nil {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}
	f, err := os.Open(tr.FilePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, tr.FileName, info.ModTime(), f)
}

func (s *Server) handleStageTrack(w http.ResponseWriter, r *http.Request) {
	trackID := r.PathValue("id")
	tr, err := s.store.GetTrack(trackID)
	if err != nil || tr == nil {
		writeError(w, http.StatusNotFound, "track not found")
		return
	}

	var body struct {
		Source         string                `json:"source"`
		Confidence     int                   `json:"confidence"`
		Proposed       model.TagFields       `json:"proposed"`
		AcceptedFields model.FieldAcceptance `json:"accepted_fields"`
		CoverURL       string                `json:"cover_url"`
		TargetFileName string                `json:"target_file_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}

	coverBlob := ""
	if tr.Staged != nil {
		coverBlob = tr.Staged.CoverTempBlob
	}
	coverURL := strings.TrimSpace(body.CoverURL)
	if coverURL == "" {
		coverURL = strings.TrimSpace(body.Proposed.CoverURL)
	}
	if coverURL != "" && (tr.Staged == nil || tr.Staged.Proposed.CoverURL != coverURL || coverBlob == "") {
		settings, _ := s.store.GetSettings()
		s.engine.Configure(settings.HTTPProxy)
		imgBytes, info, _ := s.engine.DownloadCover(r.Context(), coverURL, settings.MinCoverSize)
		if len(imgBytes) > 0 {
			if h, err := tagger.SaveBlob(s.store.BlobsDir(), imgBytes); err == nil {
				coverBlob = h
				body.Proposed.CoverInfo = info
			}
		}
	}

	src := body.Source
	if src == "" {
		src = "手动编辑"
	}
	conf := body.Confidence
	if conf == 0 {
		conf = 100
	}

	sc := model.StagedChange{
		TrackID:        trackID,
		Source:         src,
		Confidence:     conf,
		Proposed:       body.Proposed,
		AcceptedFields: body.AcceptedFields,
		CoverTempBlob:  coverBlob,
		TargetFileName: body.TargetFileName,
	}
	if err := s.store.UpsertStagedChange(sc); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	stageText := fmt.Sprintf("已暂存 (%s)", src)
	_ = s.store.UpdateTrackStatus(trackID, "staged", stageText, "", "", conf)
	if job, err := s.store.SyncTrackStatusInLatestJob(trackID, "staged", stageText); err == nil && job != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: job.ID, Payload: job})
	}

	updated, _ := s.store.GetTrack(trackID)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleUnstageTrack(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/整理归档，请等待完成后再修改暂存区")
		return
	}
	trackID := r.PathValue("id")
	if err := s.store.DeleteStagedChange(trackID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.UpdateTrackStatus(trackID, "idle", "已取消暂存", "", "", 0)
	if job, err := s.store.SyncTrackStatusInLatestJob(trackID, "idle", "已取消暂存"); err == nil && job != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: job.ID, Payload: job})
	}
	updated, _ := s.store.GetTrack(trackID)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleBatchUnstage(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/整理归档，请等待完成后再修改暂存区")
		return
	}
	var body struct {
		TrackIDs []string `json:"track_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	allStaged, err := s.store.ListAllStagedChanges()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	filterSet := make(map[string]bool)
	for _, id := range body.TrackIDs {
		filterSet[id] = true
	}

	unstaged := 0
	for _, sc := range allStaged {
		if len(filterSet) > 0 && !filterSet[sc.TrackID] {
			continue
		}
		if err := s.store.DeleteStagedChange(sc.TrackID); err == nil {
			_ = s.store.UpdateTrackStatus(sc.TrackID, "idle", "已取消暂存", "", "", 0)
			_, _ = s.store.SyncTrackStatusInLatestJob(sc.TrackID, "idle", "已取消暂存")
			unstaged++
		}
	}
	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: latest.ID, Payload: latest})
	}
	writeJSON(w, http.StatusOK, map[string]any{"unstaged_count": unstaged})
}

func (s *Server) handleBatchStage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TrackIDs       []string        `json:"track_ids"`
		Fields         model.TagFields `json:"fields"`
		ApplyFields    []string        `json:"apply_fields"` // e.g. ["album", "album_artist", "year", "genre"]
		RenameTemplate string          `json:"rename_template"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if len(body.TrackIDs) == 0 {
		writeError(w, http.StatusBadRequest, "请先勾选曲目")
		return
	}

	applySet := make(map[string]bool)
	for _, f := range body.ApplyFields {
		applySet[f] = true
	}

	count := 0
	for _, id := range body.TrackIDs {
		tr, err := s.store.GetTrack(id)
		if err != nil || tr == nil {
			continue
		}
		prop := model.TagFields{
			Title:       tr.Title,
			Artist:      tr.Artist,
			Album:       tr.Album,
			AlbumArtist: tr.AlbumArtist,
			Year:        tr.Year,
			TrackNumber: tr.TrackNumber,
			DiscNumber:  tr.DiscNumber,
			Genre:       tr.Genre,
			Lyrics:      tr.Lyrics,
		}
		acc := model.FieldAcceptance{
			"title": false, "artist": false, "album": false, "album_artist": false,
			"year": false, "track_number": false, "disc_number": false, "genre": false,
			"lyrics": false, "cover": false,
		}
		coverBlob := ""
		if tr.Staged != nil {
			prop = tr.Staged.Proposed
			if tr.Staged.AcceptedFields != nil {
				acc = tr.Staged.AcceptedFields
			}
			coverBlob = tr.Staged.CoverTempBlob
		}
		if applySet["artist"] {
			prop.Artist = body.Fields.Artist
			acc["artist"] = true
		}
		if applySet["album"] {
			prop.Album = body.Fields.Album
			acc["album"] = true
		}
		if applySet["album_artist"] {
			prop.AlbumArtist = body.Fields.AlbumArtist
			acc["album_artist"] = true
		}
		if applySet["year"] {
			prop.Year = body.Fields.Year
			acc["year"] = true
		}
		if applySet["genre"] {
			prop.Genre = body.Fields.Genre
			acc["genre"] = true
		}
		targetName := ""
		if tr.Staged != nil {
			targetName = tr.Staged.TargetFileName
		}
		if strings.TrimSpace(body.RenameTemplate) != "" {
			targetName = tagger.FormatRenamePreview(body.RenameTemplate, prop, tr.FileName)
		}

		_ = s.store.UpsertStagedChange(model.StagedChange{
			TrackID:        tr.ID,
			Source:         "批量编辑",
			Confidence:     100,
			Proposed:       prop,
			AcceptedFields: acc,
			CoverTempBlob:  coverBlob,
			TargetFileName: targetName,
		})
		_ = s.store.UpdateTrackStatus(tr.ID, "staged", "已暂存 (批量编辑)", "", "", 100)
		_, _ = s.store.SyncTrackStatusInLatestJob(tr.ID, "staged", "已暂存 (批量编辑)")
		count++
	}
	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: latest.ID, Payload: latest})
	}
	writeJSON(w, http.StatusOK, map[string]any{"staged_count": count})
}

// handleDismissInbox marks selected tracks (or all idle inbox tracks when track_ids is empty)
// as processed (is_inbox=0) without modifying audio files on disk.
func (s *Server) handleDismissInbox(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TrackIDs []string `json:"track_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	n, err := s.store.MarkTracksInbox(body.TrackIDs, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.jobs.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true, "inbox_dismissed": n}})
	logger.Module("inbox").Info("已将曲目移出收件箱", "count", n, "all", len(body.TrackIDs) == 0)
	writeJSON(w, http.StatusOK, map[string]any{"updated_count": n})
}

func (s *Server) handleFetchURL(w http.ResponseWriter, r *http.Request) {
	trackID := r.PathValue("id")
	tr, err := s.store.GetTrack(trackID)
	if err != nil || tr == nil {
		writeError(w, http.StatusNotFound, "track not found")
		return
	}

	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.URL) == "" {
		writeError(w, http.StatusBadRequest, "请输入有效的音乐平台链接")
		return
	}

	settings, _ := s.store.GetSettings()
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	outcome := s.engine.FetchByURL(ctx, body.URL, *tr, settings)

	coverBlob := ""
	if len(outcome.CoverBytes) > 0 {
		if h, err := tagger.SaveBlob(s.store.BlobsDir(), outcome.CoverBytes); err == nil {
			coverBlob = h
		}
	}

	if outcome.Status == "staged" && outcome.Best != nil {
		_ = s.store.UpsertStagedChange(model.StagedChange{
			TrackID:       tr.ID,
			Source:        outcome.Best.Source,
			Confidence:    outcome.Confidence,
			Proposed:      outcome.Best.Tags,
			CoverTempBlob: coverBlob,
		})
		_ = s.store.UpdateTrackStatus(tr.ID, "staged", fmt.Sprintf("定向抓取已暂存 (%d%%)", outcome.Confidence), "", "", outcome.Confidence)
	} else if outcome.Status == "review" {
		_ = s.store.UpdateTrackStatus(tr.ID, "review", "定向抓取待选曲目", outcome.ErrorCode, outcome.ReviewReason, outcome.Confidence)
	} else {
		_ = s.store.UpdateTrackStatus(tr.ID, "failed", "定向抓取失败", outcome.ErrorCode, outcome.ErrorMessage, 0)
	}

	// Update existing item in latest batch job if present; otherwise create a standalone job record
	var updatedJob *model.BatchJob
	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		if existingItem, err := s.store.GetJobItemByJobAndTrack(latest.ID, tr.ID); err == nil && existingItem != nil {
			existingItem.Status = outcome.Status
			existingItem.Stage = "URL 定向抓取"
			existingItem.Confidence = outcome.Confidence
			existingItem.ErrorCode = outcome.ErrorCode
			existingItem.ErrorMessage = outcome.ErrorMessage
			existingItem.ReviewReason = outcome.ReviewReason
			existingItem.RawLog = outcome.RawLog
			existingItem.Traces = outcome.Traces
			existingItem.Candidates = outcome.Candidates
			_ = s.store.UpdateJobItem(*existingItem)
			if refreshed, rErr := s.store.RefreshBatchJobCounts(latest.ID, ""); rErr == nil {
				updatedJob = &refreshed
			}
		}
	}
	if updatedJob == nil {
		job, items, err := s.store.CreateBatchJob("定向链接抓取", []string{tr.ID})
		if err == nil && len(items) == 1 {
			it := items[0]
			it.Status = outcome.Status
			it.Stage = "URL 定向抓取"
			it.Confidence = outcome.Confidence
			it.ErrorCode = outcome.ErrorCode
			it.ErrorMessage = outcome.ErrorMessage
			it.ReviewReason = outcome.ReviewReason
			it.RawLog = outcome.RawLog
			it.Traces = outcome.Traces
			it.Candidates = outcome.Candidates
			_ = s.store.UpdateJobItem(it)
			if refreshed, rErr := s.store.RefreshBatchJobCounts(job.ID, "completed"); rErr == nil {
				updatedJob = &refreshed
			}
		}
	}
	if updatedJob != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: updatedJob.ID, Payload: updatedJob})
	}

	updated, _ := s.store.GetTrack(tr.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"track":   updated,
		"outcome": outcome,
	})
}

func (s *Server) handleStartScrape(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TrackIDs []string `json:"track_ids"`
		Sources  []string `json:"sources"`
		Fields   []string `json:"fields"`
		Title    string   `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	job, err := s.jobs.StartScrapeJob(body.Title, body.TrackIDs, body.Sources, body.Fields...)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleLatestJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.store.GetLatestBatchJob()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": j})
}

func (s *Server) handlePauseJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobs.PauseJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleResumeJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobs.ResumeJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobs.CancelJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleRetryFailed(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sources []string `json:"sources"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	j, err := s.jobs.RetryFailed(r.PathValue("id"), body.Sources)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleCommit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TrackIDs []string `json:"track_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	allStaged, err := s.store.ListAllStagedChanges()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	filterSet := make(map[string]bool)
	for _, id := range body.TrackIDs {
		filterSet[id] = true
	}

	var toCommit []model.StagedChange
	for _, sc := range allStaged {
		if len(filterSet) == 0 || filterSet[sc.TrackID] {
			toCommit = append(toCommit, sc)
		}
	}
	if len(toCommit) == 0 {
		writeError(w, http.StatusBadRequest, "没有可提交的已暂存变更")
		return
	}
	batch, succeeded, failures, err := s.commitStagedChanges(toCommit, fmt.Sprintf("提交 %d 首标签变更", len(toCommit)))
	if err != nil {
		if errors.Is(err, errCommitBusy) {
			writeError(w, http.StatusConflict, "已有落盘/归档迁移任务正在后台执行，请勿重复提交")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"batch":     batch,
		"succeeded": succeeded,
		"failures":  failures,
	})
}

// commitStagedChanges is the single atomic commit implementation shared by HTTP
// commits and automatic download archival. It holds the same global write lock.
func (s *Server) commitStagedChanges(toCommit []model.StagedChange, summary string) (model.CommitBatch, int, []map[string]string, error) {
	if len(toCommit) == 0 {
		return model.CommitBatch{}, 0, nil, fmt.Errorf("没有可提交的已暂存变更")
	}
	if !s.tryStartCommit("commit", len(toCommit)) {
		return model.CommitBatch{}, 0, nil, errCommitBusy
	}
	defer s.finishCommit()

	settings, _ := s.store.GetSettings()
	roots, _ := s.store.ListRoots()
	rootMap := make(map[string]model.LibraryRoot, len(roots))
	for _, rt := range roots {
		rootMap[rt.ID] = rt
	}
	batch, err := s.store.CreateCommitBatch(summary, len(toCommit))
	if err != nil {
		return model.CommitBatch{}, 0, nil, err
	}

	commitStart := time.Now()
	commitLog := logger.Module("commit")
	commitLog.Info("开始执行原子落盘/归档提交", "batch_id", batch.ID, "total", len(toCommit))

	succeeded := 0
	pureMoveCnt := 0
	var failures []map[string]string

	for idx, sc := range toCommit {
		tr, err := s.store.GetTrack(sc.TrackID)
		if err != nil || tr == nil {
			s.updateCommitProgress(idx+1, succeeded, len(failures), "")
			continue
		}
		s.updateCommitProgress(idx, succeeded, len(failures), tr.FileName)
		if ok, pathErr := s.store.IsPathInsideAnyRoot(tr.FilePath); !ok || pathErr != nil {
			failures = append(failures, map[string]string{"track_id": tr.ID, "file": tr.FileName, "error": "路径超出受管曲库目录"})
			continue
		}

		var newCoverBytes []byte
		if sc.CoverTempBlob != "" && (sc.AcceptedFields == nil || sc.AcceptedFields["cover"]) {
			newCoverBytes, _ = tagger.LoadBlob(s.store.BlobsDir(), sc.CoverTempBlob)
		}

		targetAbsPath := ""
		stopCleanupDir := ""
		rootObj, hasRoot := rootMap[tr.RootID]
		if hasRoot {
			stopCleanupDir = rootObj.Path
		}
		if strings.TrimSpace(sc.TargetRelPath) != "" && hasRoot {
			cand := filepath.Clean(filepath.Join(rootObj.Path, filepath.FromSlash(sc.TargetRelPath)))
			if ok, pathErr := s.store.IsPathInsideAnyRoot(cand); ok && pathErr == nil {
				targetAbsPath = cand
			}
		}

		writeReq := tagger.WriteRequest{
			FilePath:          tr.FilePath,
			Tags:              sc.Proposed,
			UpdateFields:      sc.AcceptedFields,
			CoverBytes:        newCoverBytes,
			LyricsMode:        settings.LyricsMode,
			ArtistSeparator:   settings.ArtistSeparator,
			WriteMultiArtists: settings.WriteMultiArtists,
			TargetFileName:    sc.TargetFileName,
			TargetPath:        targetAbsPath,
			StopCleanupDir:    stopCleanupDir,
		}
		pureMove := !tagger.NeedsTagOrCoverWrite(writeReq)

		// Snapshot original cover + tags to Undo Log BEFORE modifying file (skip heavy cover read for pure moves)
		var origCoverBytes []byte
		origCoverMime := "__MOVE_ONLY__"
		origCoverBlob := ""
		if !pureMove {
			origCoverBytes, origCoverMime, _ = tagger.ReadCover(tr.FilePath)
			if len(origCoverBytes) > 0 {
				origCoverBlob, _ = tagger.SaveBlob(s.store.BlobsDir(), origCoverBytes)
			}
		}
		origTags := model.TagFields{
			Title:       tr.Title,
			Artist:      tr.Artist,
			Album:       tr.Album,
			AlbumArtist: tr.AlbumArtist,
			Year:        tr.Year,
			TrackNumber: tr.TrackNumber,
			DiscNumber:  tr.DiscNumber,
			Genre:       tr.Genre,
			Lyrics:      tr.Lyrics,
		}

		newPath, writeErr := tagger.WriteAtomic(writeReq)
		if writeErr != nil {
			commitLog.Error("单曲落盘写入失败", "file", tr.FileName, "target", targetAbsPath, "pure_move", pureMove, "error", writeErr)
			_ = s.store.UpdateTrackStatus(tr.ID, "failed", "落盘写入失败", "IO_ERROR", writeErr.Error(), tr.Confidence)
			failures = append(failures, map[string]string{"track_id": tr.ID, "file": tr.FileName, "error": writeErr.Error()})
			continue
		}
		if pureMove {
			pureMoveCnt++
		}

		_ = s.store.AddUndoEntry(model.UndoEntry{
			BatchID:       batch.ID,
			TrackID:       tr.ID,
			OrigPath:      tr.FilePath,
			NewPath:       newPath,
			OrigTags:      origTags,
			OrigCoverBlob: origCoverBlob,
			OrigCoverMime: origCoverMime,
			HadCover:      len(origCoverBytes) > 0 || (pureMove && tr.HasCover),
		})

		// Re-read committed file to guarantee SQLite index matches disk 100% (skip TagLib re-read on pure moves)
		if info, statErr := os.Stat(newPath); statErr == nil {
			tr.FilePath = newPath
			tr.FileName = filepath.Base(newPath)
			tr.FileSize = info.Size()
			tr.ModTime = info.ModTime().Unix()
			if hasRoot {
				if relDir, rErr := filepath.Rel(rootObj.Path, filepath.Dir(newPath)); rErr == nil {
					if relDir == "." {
						tr.DirName = rootObj.Name
					} else {
						tr.DirName = filepath.ToSlash(filepath.Join(rootObj.Name, relDir))
					}
				}
			}
		}
		if !pureMove {
			if meta, readErr := tagger.ReadMetadata(newPath); readErr == nil {
				tr.Title = meta.Tags.Title
				tr.Artist = meta.Tags.Artist
				tr.Album = meta.Tags.Album
				tr.AlbumArtist = meta.Tags.AlbumArtist
				tr.Year = meta.Tags.Year
				tr.TrackNumber = meta.Tags.TrackNumber
				tr.DiscNumber = meta.Tags.DiscNumber
				tr.Genre = meta.Tags.Genre
				tr.HasLyrics = strings.TrimSpace(meta.Tags.Lyrics) != ""
				tr.Lyrics = meta.Tags.Lyrics
				tr.HasCover = meta.HasCover
				tr.CoverWidth = meta.CoverWidth
				tr.CoverHeight = meta.CoverHeight
				tr.CoverBytes = meta.CoverBytes
				tr.CoverMime = meta.CoverMime
			}
		}
		tr.Status = "committed"
		tr.StageText = "已写入磁盘"
		tr.IsInbox = false
		tr.FilenameMismatch, tr.MismatchDetail = scraper.DetectFilenameTagMismatch(tr.FileName, tr.Title, tr.Artist)

		_ = s.store.UpdateTrackAfterCommit(tr)
		_ = s.store.DeleteStagedChange(tr.ID)
		_, _ = s.store.SyncTrackStatusInLatestJob(tr.ID, "committed", "已写入磁盘")
		succeeded++
		s.updateCommitProgress(idx+1, succeeded, len(failures), tr.FileName)
	}

	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: latest.ID, Payload: latest})
	}

	commitLog.Info("批次落盘/归档提交完成",
		"batch_id", batch.ID,
		"succeeded", succeeded,
		"pure_moves", pureMoveCnt,
		"failed", len(failures),
		"elapsed_ms", time.Since(commitStart).Milliseconds(),
	)

	// Optional Subsonic / Navidrome scan trigger
	if succeeded > 0 && strings.TrimSpace(settings.SubsonicURL) != "" {
		go triggerSubsonicScan(settings)
	}

	s.jobs.Publish(model.SSEEvent{
		Type: "commit_update",
		Payload: map[string]any{
			"batch":     batch,
			"succeeded": succeeded,
			"failures":  failures,
		},
	})
	return batch, succeeded, failures, nil
}

func (s *Server) handleListCommits(w http.ResponseWriter, r *http.Request) {
	batches, err := s.store.ListCommitBatches(20)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range batches {
		if entries, eErr := s.store.GetUndoEntriesForBatch(batches[i].ID); eErr == nil {
			batches[i].Entries = entries
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"batches": batches})
}

func (s *Server) handleUndoCommit(w http.ResponseWriter, r *http.Request) {
	batchID := r.PathValue("id")
	entries, err := s.store.GetUndoEntriesForBatch(batchID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(entries) == 0 {
		writeError(w, http.StatusNotFound, "未找到该批次的撤销快照")
		return
	}
	if !s.tryStartCommit("undo", len(entries)) {
		writeError(w, http.StatusConflict, "当前正在执行落盘/回滚操作，请等待完成")
		return
	}
	defer s.finishCommit()

	undoStart := time.Now()
	undoLog := logger.Module("undo")
	undoLog.Info("开始回滚历史提交批次", "batch_id", batchID, "total", len(entries))

	roots, _ := s.store.ListRoots()
	rootMap := make(map[string]model.LibraryRoot, len(roots))
	for _, rt := range roots {
		rootMap[rt.ID] = rt
	}

	restored := 0
	var failures []string
	for idx, u := range entries {
		s.updateCommitProgress(idx, restored, len(failures), filepath.Base(u.NewPath))
		insideOrig, _ := s.store.IsPathInsideAnyRoot(u.OrigPath)
		externalOrig := !insideOrig
		var origCover []byte
		if u.HadCover && u.OrigCoverBlob != "" {
			origCover, _ = tagger.LoadBlob(s.store.BlobsDir(), u.OrigCoverBlob)
		}

		targetPath := ""
		stopCleanupDir := ""
		if u.OrigPath != u.NewPath {
			targetPath = u.OrigPath
		}
		if trObj, _ := s.store.GetTrack(u.TrackID); trObj != nil {
			if rt, ok := rootMap[trObj.RootID]; ok {
				stopCleanupDir = rt.Path
			}
		}

		moveOnlyUndo := u.OrigCoverMime == "__MOVE_ONLY__"
		undoReq := tagger.WriteRequest{
			FilePath:       u.NewPath,
			Tags:           u.OrigTags,
			CoverBytes:     origCover,
			ClearCover:     !moveOnlyUndo && !u.HadCover,
			LyricsMode:     "embedded",
			TargetPath:     targetPath,
			StopCleanupDir: stopCleanupDir,
		}
		if moveOnlyUndo {
			undoReq.UpdateFields = model.FieldAcceptance{
				"title": false, "artist": false, "album": false, "album_artist": false,
				"year": false, "track_number": false, "disc_number": false, "genre": false,
				"lyrics": false, "cover": false,
			}
		}
		finalPath, err := tagger.WriteAtomic(undoReq)
		if err != nil {
			undoLog.Error("单曲回滚失败", "file", u.NewPath, "orig_path", u.OrigPath, "error", err)
			failures = append(failures, filepath.Base(u.NewPath)+": "+err.Error())
			continue
		}
		if externalOrig {
			// A downloaded file was archived from the external download directory.
			// Undo moves it back out of the library and removes its library index;
			// it must not leave a track row pointing outside managed roots.
			_ = s.store.DeleteStagedChange(u.TrackID)
			_ = s.store.DeleteTrack(u.TrackID)
			if jobID, rerr := s.store.RevertArchivedDownloadItem(batchID, u.TrackID, u.OrigPath); rerr == nil && jobID != "" {
				if job, jerr := s.store.RefreshDownloadJobCounts(jobID); jerr == nil {
					s.jobs.Publish(model.SSEEvent{Type: "download_job_update", Payload: job})
				}
			}
			restored++
			s.updateCommitProgress(idx+1, restored, len(failures), filepath.Base(u.OrigPath))
			continue
		}

		if tr, err := s.store.GetTrack(u.TrackID); err == nil && tr != nil {
			if info, err := os.Stat(finalPath); err == nil {
				tr.FilePath = finalPath
				tr.FileName = filepath.Base(finalPath)
				tr.FileSize = info.Size()
				tr.ModTime = info.ModTime().Unix()
				if rt, ok := rootMap[tr.RootID]; ok {
					if relDir, rErr := filepath.Rel(rt.Path, filepath.Dir(finalPath)); rErr == nil {
						if relDir == "." {
							tr.DirName = rt.Name
						} else {
							tr.DirName = filepath.ToSlash(filepath.Join(rt.Name, relDir))
						}
					}
				}
			}
			if !moveOnlyUndo {
				if meta, err := tagger.ReadMetadata(finalPath); err == nil {
					tr.Title = meta.Tags.Title
					tr.Artist = meta.Tags.Artist
					tr.Album = meta.Tags.Album
					tr.AlbumArtist = meta.Tags.AlbumArtist
					tr.Year = meta.Tags.Year
					tr.TrackNumber = meta.Tags.TrackNumber
					tr.DiscNumber = meta.Tags.DiscNumber
					tr.Genre = meta.Tags.Genre
					tr.HasLyrics = strings.TrimSpace(meta.Tags.Lyrics) != ""
					tr.Lyrics = meta.Tags.Lyrics
					tr.HasCover = meta.HasCover
					tr.CoverWidth = meta.CoverWidth
					tr.CoverHeight = meta.CoverHeight
					tr.CoverBytes = meta.CoverBytes
					tr.CoverMime = meta.CoverMime
				}
			}
			tr.Status = "idle"
			tr.StageText = "已撤销回滚"
			tr.IsInbox = true
			tr.FilenameMismatch, tr.MismatchDetail = scraper.DetectFilenameTagMismatch(tr.FileName, tr.Title, tr.Artist)
			_ = s.store.UpdateTrackAfterCommit(tr)
		}
		restored++
		s.updateCommitProgress(idx+1, restored, len(failures), filepath.Base(u.OrigPath))
	}

	_ = s.store.MarkCommitBatchUndone(batchID)
	undoLog.Info("历史批次回滚完成", "batch_id", batchID, "restored", restored, "failed", len(failures), "elapsed_ms", time.Since(undoStart).Milliseconds())
	s.jobs.Publish(model.SSEEvent{
		Type:    "commit_update",
		Payload: map[string]any{"undone_batch_id": batchID, "restored": restored},
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"restored": restored,
		"failures": failures,
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var cfg model.AppSettings
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if cfg.ScrapeConcurrency < 1 {
		cfg.ScrapeConcurrency = 1
	} else if cfg.ScrapeConcurrency > 8 {
		cfg.ScrapeConcurrency = 8
	}
	if cfg.ScrapeDelayMs < 0 {
		cfg.ScrapeDelayMs = 0
	} else if cfg.ScrapeDelayMs > 10000 {
		cfg.ScrapeDelayMs = 10000
	}
	if cfg.ScrapeMaxRetries < 0 {
		cfg.ScrapeMaxRetries = 0
	} else if cfg.ScrapeMaxRetries > 6 {
		cfg.ScrapeMaxRetries = 6
	}
	cfg.ArtistSeparator = tagger.NormalizeArtistSeparator(cfg.ArtistSeparator)
	if cfg.AutoScanIntervalMin < 0 {
		cfg.AutoScanIntervalMin = 0
	} else if cfg.AutoScanIntervalMin > 1440 {
		cfg.AutoScanIntervalMin = 1440
	}
	if strings.TrimSpace(cfg.DownloadDir) != "" {
		normDir, dirErr := download.NormalizeDownloadDir(s.store, cfg.DownloadDir)
		if dirErr != nil {
			writeError(w, http.StatusBadRequest, dirErr.Error())
			return
		}
		cfg.DownloadDir = normDir
	}
	if err := s.store.SaveSettings(cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.engine.ApplySettings(cfg)
	s.notifyAutoScanWake()
	logger.Module("settings").Info("已保存刮削与系统设置",
		"concurrency", cfg.ScrapeConcurrency,
		"delay_ms", cfg.ScrapeDelayMs,
		"max_retries", cfg.ScrapeMaxRetries,
		"auto_stage_thresh", cfg.AutoStageThresh,
		"auto_scrape_import", cfg.AutoScrapeOnImport,
		"auto_scrape_download", cfg.AutoScrapeOnDownload,
		"auto_scan_interval_min", cfg.AutoScanIntervalMin,
	)
	writeJSON(w, http.StatusOK, cfg)
}

// handleSeedDemo creates 4 real playable WAV audio files with realistic dirty names
// in dataDir/demo-music so users can immediately test the entire end-to-end flow!
func (s *Server) handleSeedDemo(w http.ResponseWriter, r *http.Request) {
	demoDir := filepath.Join(s.store.DataDir(), "demo-music")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	samples := []struct {
		file  string
		freq  float64
		title string
		art   string
		alb   string
	}{
		{"01_周杰伦_晴天(无损320k).wav", 440.0, "01_周杰伦_晴天(无损320k)", "未知艺人", ""},
		{"陈奕迅 - 富士山下 (Live 2010).wav", 523.25, "富士山下 (Live 2010)", "陈奕迅", "现场合集"},
		{"YOASOBI - アイドル.wav", 587.33, "アイドル", "YOASOBI", ""},
		{"夏夜海风_同人吉他独奏_demo_v2.wav", 329.63, "夏夜海风_demo_v2", "", ""},
	}

	for _, sm := range samples {
		p := filepath.Join(demoDir, sm.file)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			if err := writeSineWAV(p, sm.freq, 2); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			_, _ = tagger.WriteAtomic(tagger.WriteRequest{
				FilePath: p,
				Tags: model.TagFields{
					Title:  sm.title,
					Artist: sm.art,
					Album:  sm.alb,
				},
			})
		}
	}

	root, err := s.store.AddRoot(demoDir, "示例曲库 (Demo)")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	res, err := scanner.ScanRoot(r.Context(), s.store, root, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"root": root, "scan": res})
}

func writeSineWAV(path string, freq float64, seconds int) error {
	const sampleRate = 22050
	numSamples := sampleRate * seconds
	dataSize := numSamples * 2 // 16-bit mono

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	// RIFF/WAVE header
	_, _ = f.Write([]byte("RIFF"))
	_ = binary.Write(f, binary.LittleEndian, uint32(36+dataSize))
	_, _ = f.Write([]byte("WAVE"))
	_, _ = f.Write([]byte("fmt "))
	_ = binary.Write(f, binary.LittleEndian, uint32(16))
	_ = binary.Write(f, binary.LittleEndian, uint16(1))          // PCM
	_ = binary.Write(f, binary.LittleEndian, uint16(1))          // Mono
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate)) // SampleRate
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(f, binary.LittleEndian, uint16(2))
	_ = binary.Write(f, binary.LittleEndian, uint16(16))
	_, _ = f.Write([]byte("data"))
	_ = binary.Write(f, binary.LittleEndian, uint32(dataSize))

	buf := make([]byte, dataSize)
	for i := 0; i < numSamples; i++ {
		t := float64(i) / float64(sampleRate)
		env := 1.0
		if i < 1000 {
			env = float64(i) / 1000.0
		} else if i > numSamples-2000 {
			env = float64(numSamples-i) / 2000.0
		}
		v := int16(math.Sin(2*math.Pi*freq*t) * 8000 * env)
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(v))
	}
	_, err = f.Write(buf)
	return err
}

func triggerSubsonicScan(cfg model.AppSettings) {
	base := strings.TrimRight(cfg.SubsonicURL, "/")
	if base == "" || cfg.SubsonicUser == "" {
		return
	}
	salt := fmt.Sprintf("tf%d", time.Now().Unix())
	sum := md5.Sum([]byte(cfg.SubsonicPassword + salt))
	token := hex.EncodeToString(sum[:])

	params := url.Values{}
	params.Set("u", cfg.SubsonicUser)
	params.Set("t", token)
	params.Set("s", salt)
	params.Set("v", "1.16.1")
	params.Set("c", "TagFlow")
	params.Set("f", "json")

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(base + "/rest/startScan?" + params.Encode())
	if err != nil {
		logger.Module("subsonic").Warn("触发 Navidrome/Subsonic 扫描失败", "url", base, "error", err)
		return
	}
	resp.Body.Close()
	logger.Module("subsonic").Info("已触发 Navidrome/Subsonic 曲库扫描", "url", base, "status", resp.StatusCode)
}

func (s *Server) handleGetLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 300
	}
	entries := logger.Recent(q.Get("level"), q.Get("q"), limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":  entries,
		"log_file": s.logFile,
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func requestLogMiddleware(next http.Handler) http.Handler {
	httpLog := logger.Module("http")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		// Skip logging SSE long-lived connections & static asset/media fetches unless error
		if !strings.HasPrefix(p, "/api/") || p == "/api/events" || p == "/api/logs" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		elapsed := time.Since(start).Milliseconds()

		isMedia := strings.HasSuffix(p, "/cover") || strings.HasSuffix(p, "/audio") || strings.HasSuffix(p, "/avatar") || p == "/api/cover-proxy"
		switch {
		case rec.status >= 500:
			httpLog.Error("API 请求服务器错误", "method", r.Method, "path", p, "status", rec.status, "ms", elapsed, "ip", clientIP(r))
		case rec.status >= 400 && !(isMedia && rec.status == 404):
			httpLog.Warn("API 请求异常", "method", r.Method, "path", p, "status", rec.status, "ms", elapsed, "ip", clientIP(r))
		case elapsed >= 1000 && !isMedia:
			httpLog.Warn("API 慢请求", "method", r.Method, "path", p, "status", rec.status, "ms", elapsed, "ip", clientIP(r))
		case r.Method != http.MethodGet && r.Method != http.MethodOptions:
			httpLog.Info("API 写操作", "method", r.Method, "path", p, "status", rec.status, "ms", elapsed, "ip", clientIP(r))
		default:
			httpLog.Debug("API 请求", "method", r.Method, "path", p, "status", rec.status, "ms", elapsed)
		}
	})
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
