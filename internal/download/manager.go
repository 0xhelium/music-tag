package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scanner"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
	"github.com/tagflow/music-tag/internal/tagger"
)

const InboxDirName = "TagFlow下载收件箱"

// CommitFunc stages a downloaded track in the library and commits it atomically.
// It returns the commit batch ID recorded in undo history.
type CommitFunc func(ctx context.Context, trackID string) (string, error)

type ManagerOption func(*Manager)

func WithMediaClient(client *http.Client) ManagerOption {
	return func(m *Manager) {
		if client != nil {
			m.media = client
			// A caller-supplied client is trusted code-level configuration (embedders/tests).
			// It also makes loopback media servers testable without weakening HTTP defaults.
			m.allowLocalMedia = true
		}
	}
}

func WithRetryDelays(base, circuit time.Duration) ManagerOption {
	return func(m *Manager) {
		if base > 0 {
			m.retryBase = base
		}
		if circuit > 0 {
			m.circuitDelay = circuit
		}
	}
}

type Manager struct {
	st              *store.Store
	provider        Provider
	events          *jobs.Manager
	limiter         *RateLimiter
	media           *http.Client
	commit          CommitFunc
	allowLocalMedia bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	importWake chan struct{}
	jobWake    chan struct{}
	startOnce  sync.Once

	retryBase    time.Duration
	circuitDelay time.Duration

	jobCancelMu sync.Mutex
	jobCancels  map[string]context.CancelFunc
}

func NewManager(st *store.Store, provider Provider, events *jobs.Manager, commit CommitFunc, opts ...ManagerOption) *Manager {
	settings, _ := st.GetSettings()
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		st:           st,
		provider:     provider,
		events:       events,
		limiter:      NewRateLimiter(provider.Descriptor().RateRules),
		media:        NewMediaHTTPClient(settings.HTTPProxy),
		commit:       commit,
		ctx:          ctx,
		cancel:       cancel,
		importWake:   make(chan struct{}, 1),
		jobWake:      make(chan struct{}, 1),
		retryBase:    2 * time.Second,
		circuitDelay: 30 * time.Second,
		jobCancels:   make(map[string]context.CancelFunc),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

func (m *Manager) Start() {
	m.startOnce.Do(func() {
		_ = m.st.RecoverDownloadState()
		m.wg.Add(2)
		go m.importLoop()
		go m.jobLoop()
	})
}

func (m *Manager) Close() {
	m.cancel()
	m.wg.Wait()
}

func (m *Manager) WakeImports() {
	select {
	case m.importWake <- struct{}{}:
	default:
	}
}

func (m *Manager) WakeJobs() {
	select {
	case m.jobWake <- struct{}{}:
	default:
	}
}

// Descriptor exposes provider capabilities and display metadata to the API/UI.
func (m *Manager) Descriptor() ProviderDescriptor {
	return m.provider.Descriptor()
}

// CancelJob interrupts an in-flight provider call or media download.
// Queued items are marked cancelled by the API/store before this is called.
func (m *Manager) CancelJob(jobID string) {
	m.jobCancelMu.Lock()
	cancel := m.jobCancels[jobID]
	m.jobCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Manager) setJobCancel(jobID string, cancel context.CancelFunc) {
	m.jobCancelMu.Lock()
	m.jobCancels[jobID] = cancel
	m.jobCancelMu.Unlock()
}

func (m *Manager) clearJobCancel(jobID string) {
	m.jobCancelMu.Lock()
	delete(m.jobCancels, jobID)
	m.jobCancelMu.Unlock()
}

func (m *Manager) publishImport(importID string) {
	if m.events == nil {
		return
	}
	imp, err := m.st.GetDownloadImport(importID)
	if err == nil && imp != nil {
		m.events.Publish(model.SSEEvent{Type: "download_import_update", Payload: imp})
	}
}

func (m *Manager) publishJob(jobID string) {
	job, err := m.st.RefreshDownloadJobCounts(jobID)
	if err != nil {
		return
	}
	if m.events != nil {
		m.events.Publish(model.SSEEvent{Type: "download_job_update", Payload: job})
	}
}

func (m *Manager) waitWake(ch <-chan struct{}) {
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	select {
	case <-m.ctx.Done():
	case <-ch:
	case <-t.C:
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func canceledProviderError() *ProviderError {
	return newProviderError(ErrTemporary, "CANCELED", "任务已取消或服务正在停止", 0)
}

func retryWaitLabel(e *ProviderError) string {
	if e == nil {
		return "上游繁忙"
	}
	switch e.Kind {
	case ErrRateLimited:
		return "上游限流"
	case ErrCircuitOpen:
		return "上游过载熔断"
	default:
		return "上游繁忙"
	}
}

func capDuration(d, max time.Duration) time.Duration {
	if d > max {
		return max
	}
	return d
}

// limitedCall applies the provider's shared rate limiter and retries only
// transient/provider-rate errors with bounded backoff.
func limitedCall[T any](
	ctx context.Context,
	m *Manager,
	onWait func(*ProviderError, time.Duration),
	fn func(context.Context) (T, *ProviderError),
) (T, *ProviderError) {
	var zero T
	for attempt := 0; ; attempt++ {
		if err := m.limiter.Wait(ctx); err != nil {
			return zero, canceledProviderError()
		}
		v, perr := fn(ctx)
		if perr == nil {
			return v, nil
		}
		if ctx.Err() != nil {
			return zero, canceledProviderError()
		}
		if !perr.retryable() {
			return zero, perr
		}
		maxRetries := 3
		delay := m.retryBase * time.Duration(1<<attempt)
		switch perr.Kind {
		case ErrRateLimited:
			maxRetries = 6
			delay = perr.RetryAfter
			if delay <= 0 {
				delay = 15 * time.Second
			}
			delay = capDuration(delay, 5*time.Minute)
		case ErrCircuitOpen:
			maxRetries = 2
			delay = m.circuitDelay
			if perr.RetryAfter > 0 {
				delay = perr.RetryAfter
			}
			delay = capDuration(delay, 5*time.Minute)
		default:
			delay = capDuration(delay, 30*time.Second)
		}
		if attempt >= maxRetries {
			return zero, perr
		}
		if onWait != nil {
			onWait(perr, delay)
		}
		m.limiter.Pause(delay)
		if err := sleepCtx(ctx, delay); err != nil {
			return zero, canceledProviderError()
		}
	}
}

func (m *Manager) importLoop() {
	defer m.wg.Done()
	log := logger.Module("download")
	for {
		select {
		case <-m.ctx.Done():
			return
		default:
		}
		imp, err := m.st.FindResolvingDownloadImport()
		if err != nil {
			log.Warn("查询待解析歌名批次失败", "error", err)
			m.waitWake(m.importWake)
			continue
		}
		if imp == nil {
			m.waitWake(m.importWake)
			continue
		}
		m.resolveImport(imp)
	}
}

func (m *Manager) resolveImport(imp *model.DownloadImport) {
	log := logger.Module("download")
	for i := range imp.Items {
		if m.ctx.Err() != nil {
			return
		}
		it := &imp.Items[i]
		if it.Status != "pending" && it.Status != "resolving" {
			continue
		}
		it.Status = "resolving"
		it.ErrorCode = ""
		it.ErrorMessage = ""
		_ = m.st.UpdateDownloadImportItem(*it)
		m.publishImport(imp.ID)

		keyword := cleanImportKeyword(it.Keyword)
		cands, perr := limitedCall(m.ctx, m, nil, func(ctx context.Context) ([]model.DownloadCandidate, *ProviderError) {
			return m.provider.Search(ctx, SearchRequest{Source: imp.Source, Keyword: keyword, Limit: 10, Page: 1})
		})
		if m.ctx.Err() != nil {
			it.Status = "pending"
			_ = m.st.UpdateDownloadImportItem(*it)
			return
		}
		if perr != nil {
			it.Status = "failed"
			it.ErrorCode = perr.Code
			it.ErrorMessage = perr.Message
			_ = m.st.UpdateDownloadImportItem(*it)
			_, _ = m.st.RefreshDownloadImportCounts(imp.ID)
			m.publishImport(imp.ID)
			continue
		}

		ranked, selectedIdx, status := RankCandidates(keyword, cands)
		it.Candidates = ranked
		it.Status = status
		it.ErrorCode = ""
		it.ErrorMessage = ""
		if status == "resolved" && selectedIdx >= 0 && selectedIdx < len(ranked) {
			selected := ranked[selectedIdx]
			it.SelectedCandidate = &selected
		} else {
			it.SelectedCandidate = nil
		}
		_ = m.st.UpdateDownloadImportItem(*it)
		_, _ = m.st.RefreshDownloadImportCounts(imp.ID)
		m.publishImport(imp.ID)
	}
	if m.ctx.Err() == nil {
		_, _ = m.st.RefreshDownloadImportCounts(imp.ID)
		_ = m.st.SetDownloadImportStatus(imp.ID, "ready", "")
		m.publishImport(imp.ID)
		log.Info("歌名批量解析完成", "import_id", imp.ID, "total", imp.Total)
	}
}

func (m *Manager) jobLoop() {
	defer m.wg.Done()
	log := logger.Module("download")
	for {
		select {
		case <-m.ctx.Done():
			return
		default:
		}
		job, err := m.st.FindNextDownloadJob()
		if err != nil {
			log.Warn("查询待执行下载任务失败", "error", err)
			m.waitWake(m.jobWake)
			continue
		}
		if job == nil {
			m.waitWake(m.jobWake)
			continue
		}
		if job.Status == "queued" {
			_ = m.st.SetDownloadJobStatus(job.ID, "running")
			m.publishJob(job.ID)
		}
		m.processJob(job)
	}
}

func (m *Manager) findRoot(rootID string) (*model.LibraryRoot, error) {
	roots, err := m.st.ListRoots()
	if err != nil {
		return nil, err
	}
	for i := range roots {
		if roots[i].ID == rootID {
			info, statErr := os.Stat(roots[i].Path)
			if statErr != nil {
				return nil, statErr
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("目标根目录不是文件夹: %s", roots[i].Path)
			}
			return &roots[i], nil
		}
	}
	return nil, fmt.Errorf("目标曲库根目录不存在")
}

func (m *Manager) processJob(job *model.DownloadJob) {
	log := logger.Module("download")
	jobCtx, jobCancel := context.WithCancel(m.ctx)
	m.setJobCancel(job.ID, jobCancel)
	defer func() {
		jobCancel()
		m.clearJobCancel(job.ID)
	}()

	root, rootErr := m.findRoot(job.RootID)
	for {
		if jobCtx.Err() != nil {
			break
		}
		current, err := m.st.GetDownloadJob(job.ID)
		if err != nil || current == nil {
			break
		}
		if current.Status == "cancelled" {
			break
		}
		if current.Status == "paused" {
			// Pause takes effect after the current track commits. Resume sets running.
			if err := sleepCtx(m.ctx, 500*time.Millisecond); err != nil {
				break
			}
			continue
		}
		if current.Status == "queued" {
			_ = m.st.SetDownloadJobStatus(job.ID, "running")
		}
		var next *model.DownloadItem
		for i := range current.Items {
			if current.Items[i].Status == "queued" || current.Items[i].Status == "running" {
				next = &current.Items[i]
				break
			}
		}
		if next == nil {
			break
		}
		if root == nil {
			m.failQueuedJobItems(job.ID, rootErr)
			break
		}
		m.processDownloadItem(jobCtx, current, root, next)
		m.publishJob(job.ID)
		if jobCtx.Err() != nil {
			break
		}
	}

	final, err := m.st.GetDownloadJob(job.ID)
	if err == nil && final != nil {
		switch {
		case final.Status == "cancelled":
			// API already marked queued items cancelled.
		case m.ctx.Err() != nil && final.Status != "paused":
			_ = m.st.SetDownloadJobStatus(job.ID, "queued")
		case final.Status != "paused":
			_ = m.st.SetDownloadJobStatus(job.ID, "completed")
		}
	}
	m.publishJob(job.ID)
	log.Info("下载任务处理结束", "job_id", job.ID)
}

func (m *Manager) failQueuedJobItems(jobID string, cause error) {
	job, err := m.st.GetDownloadJob(jobID)
	if err != nil || job == nil {
		return
	}
	msg := "目标曲库根目录不可用"
	if cause != nil {
		msg += ": " + cause.Error()
	}
	for i := range job.Items {
		it := &job.Items[i]
		if it.Status != "queued" && it.Status != "running" {
			continue
		}
		it.Status = "failed"
		it.Stage = "目标根目录不可用"
		it.ErrorCode = "ROOT_UNAVAILABLE"
		it.ErrorMessage = msg
		it.Progress = 0
		if err := m.st.UpdateDownloadItem(it); err != nil {
			return
		}
	}
}

func (m *Manager) saveItem(it *model.DownloadItem) {
	if err := m.st.UpdateDownloadItem(it); err != nil {
		logger.Module("download").Warn("保存下载条目状态失败", "item_id", it.ID, "error", err)
	}
}

func (m *Manager) jobCancelled(jobID string) bool {
	job, err := m.st.GetDownloadJob(jobID)
	return err == nil && job != nil && job.Status == "cancelled"
}

func (m *Manager) finalizeInterruptedItem(jobID, itemID string) {
	job, err := m.st.GetDownloadJob(jobID)
	if err != nil || job == nil {
		return
	}
	for i := range job.Items {
		it := &job.Items[i]
		if it.ID != itemID {
			continue
		}
		if job.Status == "cancelled" {
			it.Status = "cancelled"
			it.Stage = "已取消"
		} else {
			it.Status = "queued"
			it.Stage = "服务中断，等待恢复"
			it.Progress = 0
		}
		m.saveItem(it)
		return
	}
}

func transitionStage(it *model.DownloadItem, status, stage string, progress int) {
	it.Status = status
	it.Stage = stage
	it.Progress = progress
}

func (m *Manager) failDownloadItem(it *model.DownloadItem, code, message string) {
	it.Status = "failed"
	it.Stage = "下载失败"
	it.ErrorCode = strings.TrimSpace(code)
	if it.ErrorCode == "" {
		it.ErrorCode = "DOWNLOAD_FAILED"
	}
	if len(it.ErrorMessage) == 0 || message != "" {
		it.ErrorMessage = message
	}
	if it.Progress < 0 || it.Progress > 100 {
		it.Progress = 0
	}
}

// cleanupPreviousAttempt removes an uncommitted inbox artifact left by a failed or
// interrupted attempt for this same item. Committed/final-path files are never touched.
func (m *Manager) cleanupPreviousAttempt(root *model.LibraryRoot, it *model.DownloadItem) {
	if strings.TrimSpace(it.LocalTrackID) == "" {
		return
	}
	tr, err := m.st.GetTrack(it.LocalTrackID)
	if err == nil && tr != nil && tr.RootID == root.ID && tr.IsInbox &&
		pathInsideRoot(filepath.Join(root.Path, InboxDirName), tr.FilePath) {
		_ = m.st.DeleteStagedChange(tr.ID)
		_ = m.st.DeleteTrack(tr.ID)
		_ = os.Remove(tr.FilePath)
	}
	it.LocalTrackID = ""
	it.TargetPath = ""
	it.CommitBatchID = ""
}

func (m *Manager) processDownloadItem(ctx context.Context, job *model.DownloadJob, root *model.LibraryRoot, it *model.DownloadItem) {
	log := logger.Module("download")
	m.cleanupPreviousAttempt(root, it)
	it.Status = "running"
	it.Stage = "获取音频链接"
	it.Progress = 1
	it.ErrorCode = ""
	it.ErrorMessage = ""
	it.Warning = ""
	it.BytesDownloaded = 0
	it.BytesTotal = 0
	it.TargetPath = ""
	it.CommitBatchID = ""
	m.saveItem(it)
	m.publishJob(job.ID)

	if ctx.Err() != nil {
		m.finalizeInterruptedItem(job.ID, it.ID)
		return
	}

	cleanupTemp := func() {
		matches, _ := filepath.Glob(filepath.Join(root.Path, ".tagflow-downloads", it.ID+".download*"))
		for _, p := range matches {
			_ = os.Remove(p)
		}
	}
	defer cleanupTemp()

	onWait := func(perr *ProviderError, d time.Duration) {
		it.Stage = fmt.Sprintf("%s，等待 %s 后重试", retryWaitLabel(perr), d.Round(time.Second))
		m.saveItem(it)
	}
	it.Stage = "获取音频链接"
	m.saveItem(it)
	resolve := func() (*DownloadPlan, *ProviderError) {
		return limitedCall(ctx, m, onWait, func(c context.Context) (*DownloadPlan, *ProviderError) {
			return m.provider.Resolve(c, ResolveRequest{Source: it.Source, RemoteID: it.RemoteID, QualityID: it.Quality})
		})
	}
	plan, perr := resolve()
	if ctx.Err() != nil {
		m.finalizeInterruptedItem(job.ID, it.ID)
		return
	}
	if perr != nil {
		m.failDownloadItem(it, perr.Code, perr.Message)
		m.saveItem(it)
		return
	}
	if plan == nil || len(plan.Resources) == 0 {
		m.failDownloadItem(it, "EMPTY_PLAN", "音乐接口未返回可用的下载资源")
		m.saveItem(it)
		return
	}
	it.ActualBitrate = plan.Audio.BitrateKbps
	if plan.Audio.SizeBytes > 0 {
		it.BytesTotal = plan.Audio.SizeBytes
	}

	tempDir := filepath.Join(root.Path, ".tagflow-downloads")
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		m.failDownloadItem(it, "IO_ERROR", "创建下载临时目录失败: "+err.Error())
		m.saveItem(it)
		return
	}
	cleanupTemp()
	partPath := filepath.Join(tempDir, it.ID+".download")
	transitionStage(it, "running", "下载音频", 3)
	m.saveItem(it)

	var lastPersist time.Time
	onProgress := func(downloaded, total int64) {
		it.BytesDownloaded = downloaded
		if total > 0 {
			it.BytesTotal = total
			pct := 3 + int(float64(downloaded)/float64(total)*57)
			if pct > 60 {
				pct = 60
			}
			if pct > it.Progress {
				it.Progress = pct
			}
		}
		if time.Since(lastPersist) >= 750*time.Millisecond {
			lastPersist = time.Now()
			m.saveItem(it)
		}
	}

	var fetchRes *mediaFetchResult
	currentPlan := plan
	for attempt := 0; attempt < 2; attempt++ {
		res, ferr := fetchMediaResource(ctx, m.media, currentPlan.Resources[0], partPath, mediaMaxBytes, onProgress, m.allowLocalMedia)
		if ctx.Err() != nil {
			m.finalizeInterruptedItem(job.ID, it.ID)
			return
		}
		if ferr == nil {
			fetchRes = res
			break
		}
		if ferr.Code == "DOWNLOAD_EXPIRED" && attempt == 0 {
			transitionStage(it, "running", "刷新下载链接", 2)
			m.saveItem(it)
			refreshed, rerr := resolve()
			if ctx.Err() != nil {
				m.finalizeInterruptedItem(job.ID, it.ID)
				return
			}
			if rerr != nil || refreshed == nil || len(refreshed.Resources) == 0 {
				if rerr != nil {
					m.failDownloadItem(it, rerr.Code, rerr.Message)
				} else {
					m.failDownloadItem(it, "EMPTY_PLAN", "刷新下载链接失败")
				}
				m.saveItem(it)
				return
			}
			currentPlan = refreshed
			it.ActualBitrate = refreshed.Audio.BitrateKbps
			continue
		}
		m.failDownloadItem(it, ferr.Code, ferr.Message)
		m.saveItem(it)
		return
	}
	if fetchRes == nil {
		m.failDownloadItem(it, "DOWNLOAD_FAILED", "音频下载失败")
		m.saveItem(it)
		return
	}
	it.BytesDownloaded = fetchRes.Bytes
	if it.BytesTotal <= 0 {
		it.BytesTotal = fetchRes.Bytes
	}
	it.Progress = 62
	it.Stage = "校验音频"
	m.saveItem(it)

	ext, err := detectAudioExtension(partPath)
	if err != nil {
		m.failDownloadItem(it, "UNSUPPORTED_FORMAT", err.Error())
		m.saveItem(it)
		return
	}
	verifiedPath := partPath + ext
	if err := os.Rename(partPath, verifiedPath); err != nil {
		m.failDownloadItem(it, "IO_ERROR", "整理临时下载文件失败: "+err.Error())
		m.saveItem(it)
		return
	}
	meta, err := tagger.ReadMetadata(verifiedPath)
	if err != nil {
		m.failDownloadItem(it, "UNSUPPORTED_FORMAT", "音频格式无法被 TagLib 识别或文件损坏: "+err.Error())
		m.saveItem(it)
		return
	}
	if meta.DurationMs <= 0 {
		m.failDownloadItem(it, "UNSUPPORTED_FORMAT", "音频文件时长无效，疑似不完整或不是有效音频")
		m.saveItem(it)
		return
	}

	inboxDir := filepath.Join(root.Path, InboxDirName)
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		m.failDownloadItem(it, "IO_ERROR", "创建下载收件箱失败: "+err.Error())
		m.saveItem(it)
		return
	}
	inboxPath, err := uniqueInboxPath(inboxDir, it.ID, ext)
	if err != nil {
		m.failDownloadItem(it, "IO_ERROR", "准备收件箱文件失败: "+err.Error())
		m.saveItem(it)
		return
	}
	if err := os.Rename(verifiedPath, inboxPath); err != nil {
		m.failDownloadItem(it, "IO_ERROR", "移入下载收件箱失败: "+err.Error())
		m.saveItem(it)
		return
	}

	if ctx.Err() != nil {
		m.finalizeInterruptedItem(job.ID, it.ID)
		return
	}
	it.Stage = "写入曲库索引"
	it.Progress = 68
	m.saveItem(it)
	tr, err := scanner.IndexFile(ctx, m.st, *root, inboxPath)
	if ctx.Err() != nil {
		m.finalizeInterruptedItem(job.ID, it.ID)
		return
	}
	if err != nil {
		_ = os.Remove(inboxPath)
		m.failDownloadItem(it, "INDEX_FAILED", "收件箱音频入库失败: "+err.Error())
		m.saveItem(it)
		return
	}
	it.LocalTrackID = tr.ID
	it.TargetPath = inboxPath
	m.saveItem(it)
	if m.events != nil {
		m.events.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true, "downloaded": 1, "track_id": tr.ID}})
	}

	// If cancelled/shutdown after this point, remove the not-yet-staged inbox file.
	discardUnstaged := func() {
		_ = m.st.DeleteStagedChange(tr.ID)
		_ = m.st.DeleteTrack(tr.ID)
		_ = os.Remove(inboxPath)
	}

	settings, _ := m.st.GetSettings()
	warnings := make([]string, 0, 2)
	lyricsText := ""
	if job.FetchLyrics {
		lyricID := strings.TrimSpace(it.LyricID)
		if lyricID == "" {
			lyricID = it.RemoteID
		}
		it.Stage = "获取歌词"
		m.saveItem(it)
		lyrics, lerr := limitedCall(ctx, m, onWait, func(c context.Context) (*Lyrics, *ProviderError) {
			return m.provider.FetchLyrics(c, it.Source, lyricID)
		})
		if ctx.Err() != nil {
			discardUnstaged()
			m.finalizeInterruptedItem(job.ID, it.ID)
			return
		}
		if lerr != nil {
			warnings = append(warnings, "歌词获取失败: "+lerr.Message)
		} else if lyrics != nil {
			lyricsText = strings.TrimSpace(lyrics.Text)
			if settings.WriteLrcTrans {
				lyricsText = mergeDownloadLyrics(lyricsText, lyrics.Translation)
			}
			if settings.AutoSimplified && lyricsText != "" {
				lyricsText = scraper.ConvertLyricsToSimplified(lyricsText)
			}
		}
	}

	coverBlob := ""
	if job.FetchCover && strings.TrimSpace(it.PicID) != "" {
		it.Stage = "获取专辑封面"
		m.saveItem(it)
		coverURL, cerr := limitedCall(ctx, m, onWait, func(c context.Context) (string, *ProviderError) {
			return m.provider.FetchArtworkURL(c, it.Source, it.PicID)
		})
		if ctx.Err() != nil {
			discardUnstaged()
			m.finalizeInterruptedItem(job.ID, it.ID)
			return
		}
		if cerr != nil {
			warnings = append(warnings, "封面获取失败: "+cerr.Message)
		} else {
			imgBytes, ierr := fetchArtworkBytes(ctx, m.media, coverURL, 12<<20, m.allowLocalMedia)
			if ctx.Err() != nil {
				discardUnstaged()
				m.finalizeInterruptedItem(job.ID, it.ID)
				return
			}
			if ierr != nil {
				warnings = append(warnings, "封面下载失败: "+ierr.Message)
			} else if _, _, _, ok := tagger.DecodeImageDimensions(imgBytes); !ok {
				warnings = append(warnings, "封面图片格式无法识别，已跳过")
			} else if blob, serr := tagger.SaveBlob(m.st.BlobsDir(), imgBytes); serr != nil {
				warnings = append(warnings, "封面缓存失败: "+serr.Error())
			} else {
				coverBlob = blob
			}
		}
	}

	artistSep := settings.ArtistSeparator
	if artistSep != "" {
		switch artistSep {
		case " / ", "/", "; ":
		default:
			artistSep = " / "
		}
	} else {
		artistSep = " / "
	}
	proposed := model.TagFields{
		Title:       strings.TrimSpace(it.Title),
		Artist:      strings.TrimSpace(strings.Join(it.Artists, artistSep)),
		Album:       strings.TrimSpace(it.Album),
		AlbumArtist: "",
		Lyrics:      lyricsText,
	}
	if len(it.Artists) > 0 {
		proposed.AlbumArtist = strings.TrimSpace(it.Artists[0])
	}
	accepted := model.FieldAcceptance{
		"title":        true,
		"artist":       true,
		"album":        true,
		"album_artist": true,
		"lyrics":       strings.TrimSpace(lyricsText) != "",
		"cover":        coverBlob != "",
	}

	targetRel := ""
	conflictSkipped := false
	missingMetadata := false
	if proposed.Title == "" || proposed.Artist == "" {
		missingMetadata = true
		warnings = append(warnings, "元数据缺少歌名或歌手，无法计算归档路径，已保留在收件箱待人工处理")
	} else {
		targetRel = tagger.FormatOrganizeRelPath(tagger.OrganizeOptions{
			Template:          job.Template,
			PrimaryArtistOnly: false,
		}, proposed, filepath.Base(inboxPath))
		candidateAbs := filepath.Join(root.Path, filepath.FromSlash(targetRel))
		if !pathInsideRoot(root.Path, candidateAbs) {
			missingMetadata = true
			warnings = append(warnings, "计算出的归档路径超出所选曲库根目录，已保留在收件箱")
			targetRel = ""
		} else if samePath(candidateAbs, inboxPath) {
			targetRel = ""
		} else if pathExists(candidateAbs) {
			if job.ConflictPolicy == "rename" {
				candidateAbs = uniqueTargetPath(candidateAbs)
				rel, rerr := filepath.Rel(root.Path, candidateAbs)
				if rerr != nil {
					// Defensive: uniqueTargetPath always stays in the same directory.
					missingMetadata = true
					targetRel = ""
				} else {
					targetRel = filepath.ToSlash(rel)
				}
			} else {
				targetRel = ""
				if job.AutoArchive {
					conflictSkipped = true
					warnings = append(warnings, "目标位置已存在同名文件，已跳过自动归档，文件保留在收件箱")
				} else {
					warnings = append(warnings, "目标位置已存在同名文件，未设置自动归档目标，文件保留在收件箱")
				}
			}
		}
	}

	it.Warning = strings.Join(warnings, "；")
	sourceLabel := "音乐下载 · " + it.Source
	staged := model.StagedChange{
		TrackID:        tr.ID,
		Source:         sourceLabel,
		Confidence:     100,
		Proposed:       proposed,
		AcceptedFields: accepted,
		CoverTempBlob:  coverBlob,
		TargetRelPath:  targetRel,
	}
	it.Stage = "写入暂存区"
	it.Progress = 82
	if err := m.st.UpsertStagedChange(staged); err != nil {
		discardUnstaged()
		m.failDownloadItem(it, "STAGE_FAILED", "写入暂存区失败: "+err.Error())
		m.saveItem(it)
		return
	}
	_ = m.st.UpdateTrackStatus(tr.ID, "staged", "下载完成，待归档", "", "", 100)
	m.saveItem(it)

	if job.AutoArchive && targetRel != "" && !conflictSkipped && !missingMetadata {
		it.Stage = "自动归档"
		it.Progress = 88
		m.saveItem(it)
		batchID, cerr := m.commit(ctx, tr.ID)
		if cerr != nil {
			if errors.Is(cerr, context.Canceled) || errors.Is(cerr, context.DeadlineExceeded) || ctx.Err() != nil {
				// Keep the staged inbox copy for manual review; cancellation must not lose data.
				m.finalizeInterruptedItem(job.ID, it.ID)
				return
			}
			m.failDownloadItem(it, "COMMIT_FAILED", "自动归档失败: "+cerr.Error())
			m.saveItem(it)
			return
		}
		if current, e := m.st.GetTrack(tr.ID); e == nil && current != nil {
			it.TargetPath = current.FilePath
		}
		it.CommitBatchID = batchID
		it.Status = "done"
		it.Stage = "已自动归档"
		it.Progress = 100
		it.ErrorCode = ""
		it.ErrorMessage = ""
		m.saveItem(it)
		log.Info("下载并自动归档完成", "job_id", job.ID, "item_id", it.ID, "track_id", tr.ID, "path", it.TargetPath)
		return
	}

	it.Progress = 100
	switch {
	case conflictSkipped:
		it.Status = "skipped"
		it.Stage = "冲突，保留在收件箱"
		it.ErrorCode = "TARGET_CONFLICT"
		it.ErrorMessage = "目标位置已存在同名文件"
	case missingMetadata:
		it.Status = "needs_review"
		it.Stage = "已暂存到收件箱，等待人工处理"
		it.ErrorCode = "METADATA_INCOMPLETE"
		it.ErrorMessage = "元数据不足，无法自动归档"
	default:
		it.Status = "needs_review"
		it.Stage = "已暂存到收件箱，等待人工提交"
		it.ErrorCode = ""
		it.ErrorMessage = ""
	}
	m.saveItem(it)
}

func pathInsideRoot(rootPath, target string) bool {
	absRoot, err1 := filepath.Abs(rootPath)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(absRoot), filepath.Clean(absTarget))
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func samePath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	return ca == cb || strings.EqualFold(ca, cb)
}

func uniqueTargetPath(target string) string {
	ext := filepath.Ext(target)
	stem := strings.TrimSuffix(target, ext)
	for n := 2; n < 1000; n++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, n, ext)
		if !pathExists(cand) {
			return cand
		}
	}
	return target
}

func uniqueInboxPath(inboxDir, base, ext string) (string, error) {
	name := "download-" + base
	for n := 1; n < 1000; n++ {
		candName := name + ext
		if n > 1 {
			candName = fmt.Sprintf("%s (%d)%s", name, n, ext)
		}
		cand := filepath.Join(inboxDir, candName)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand, nil
		} else if err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("无法在收件箱中分配唯一文件名")
}

func fetchArtworkBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64, allowPrivate bool) ([]byte, *ProviderError) {
	if _, err := validateMediaURL(rawURL, allowPrivate); err != nil {
		return nil, newProviderError(ErrUnsupported, "UNSAFE_URL", "封面地址不安全或不受支持: "+err.Error(), 0)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, newProviderError(ErrUnsupported, "BAD_ARTWORK_URL", err.Error(), 0)
	}
	req.Header.Set("User-Agent", "TagFlow/0.1 (music downloader)")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, canceledProviderError()
		}
		return nil, newProviderError(ErrTemporary, "ARTWORK_NETWORK", "封面下载失败: "+err.Error(), 0)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newProviderError(ErrTemporary, "ARTWORK_HTTP", fmt.Sprintf("封面下载失败 (HTTP %d)", resp.StatusCode), 0)
	}
	if resp.ContentLength > maxBytes {
		return nil, newProviderError(ErrUnsupported, "ARTWORK_SIZE_LIMIT", "封面图片超过体积限制", 0)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, newProviderError(ErrTemporary, "ARTWORK_READ", "读取封面失败: "+err.Error(), 0)
	}
	if int64(len(data)) > maxBytes {
		return nil, newProviderError(ErrUnsupported, "ARTWORK_SIZE_LIMIT", "封面图片超过体积限制", 0)
	}
	if len(data) == 0 {
		return nil, newProviderError(ErrInvalidResponse, "ARTWORK_EMPTY", "封面图片为空", 0)
	}
	return data, nil
}

var reDownloadLrcLine = regexp.MustCompile(`^(\[\d{2}:\d{2}(?:\.\d{1,3})?\])(.*)$`)

func mergeDownloadLyrics(orig, trans string) string {
	orig = strings.TrimSpace(orig)
	trans = strings.TrimSpace(trans)
	if orig == "" || trans == "" {
		return orig
	}
	transMap := make(map[string]string)
	for _, line := range strings.Split(trans, "\n") {
		line = strings.TrimSpace(line)
		if m := reDownloadLrcLine.FindStringSubmatch(line); len(m) == 3 {
			if txt := strings.TrimSpace(m[2]); txt != "" {
				transMap[m[1]] = txt
			}
		}
	}
	if len(transMap) == 0 {
		return orig
	}
	var out []string
	for _, line := range strings.Split(orig, "\n") {
		trimmed := strings.TrimSpace(line)
		out = append(out, trimmed)
		if m := reDownloadLrcLine.FindStringSubmatch(trimmed); len(m) == 3 {
			if t, ok := transMap[m[1]]; ok && strings.TrimSpace(m[2]) != "" {
				out = append(out, m[1]+t)
			}
		}
	}
	return strings.Join(out, "\n")
}
