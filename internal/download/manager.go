package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
	"github.com/tagflow/music-tag/internal/tagger"
)

const (
	DownloadIncomingDirName = ".incoming"
	mediaMaxBytes           = int64(512 << 20)
)

// ErrArchiveConflict tells the download engine that a final library path already
// exists and the configured conflict policy forbids overwriting it.
var ErrArchiveConflict = errors.New("目标位置已存在同名文件")

// ArchiveRequest asks the library layer to place a validated, tagged download
// into a library root. The file is moved; it is never copied over an existing file.
type ArchiveRequest struct {
	DownloadPath   string
	RootID         string
	Template       string
	ConflictPolicy string
	Tags           model.TagFields
}

type ArchiveResult struct {
	TrackID    string
	TargetPath string
	BatchID    string
}

type ArchiveFunc func(ctx context.Context, req ArchiveRequest) (ArchiveResult, error)

type Manager struct {
	st      *store.Store
	gateway Gateway
	events  *jobs.Manager
	archive ArchiveFunc

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	importWake chan struct{}
	jobWake    chan struct{}
	startOnce  sync.Once

	jobCancelMu    sync.Mutex
	jobCancels     map[string]context.CancelFunc
	importCancelMu sync.Mutex
	importCancels  map[string]context.CancelFunc
}

func NewManager(st *store.Store, gateway Gateway, events *jobs.Manager, archive ArchiveFunc) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		st:            st,
		gateway:       gateway,
		events:        events,
		archive:       archive,
		ctx:           ctx,
		cancel:        cancel,
		importWake:    make(chan struct{}, 1),
		jobWake:       make(chan struct{}, 1),
		jobCancels:    make(map[string]context.CancelFunc),
		importCancels: make(map[string]context.CancelFunc),
	}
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

// CancelJob interrupts an in-flight provider call or media download.
func (m *Manager) CancelJob(jobID string) {
	m.jobCancelMu.Lock()
	cancel := m.jobCancels[jobID]
	m.jobCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CancelImport interrupts an in-flight import search call.
func (m *Manager) CancelImport(importID string) {
	m.importCancelMu.Lock()
	cancel := m.importCancels[importID]
	m.importCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Manager) setImportCancel(importID string, cancel context.CancelFunc) {
	m.importCancelMu.Lock()
	m.importCancels[importID] = cancel
	m.importCancelMu.Unlock()
}

func (m *Manager) clearImportCancel(importID string) {
	m.importCancelMu.Lock()
	delete(m.importCancels, importID)
	m.importCancelMu.Unlock()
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
	impCtx, impCancel := context.WithCancel(m.ctx)
	m.setImportCancel(imp.ID, impCancel)
	defer func() {
		m.clearImportCancel(imp.ID)
		impCancel()
	}()

	for i := range imp.Items {
		if impCtx.Err() != nil {
			return
		}
		// Re-check persisted status in case the import was canceled before this item started
		if latest, lErr := m.st.GetDownloadImport(imp.ID); lErr == nil && (latest == nil || latest.Status != "resolving") {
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
		searchCtx, searchCancel := context.WithTimeout(impCtx, 45*time.Second)
		cands, perr := m.gateway.Search(searchCtx, imp.ProviderID, SearchRequest{Source: imp.Source, Keyword: keyword, Limit: 10, Page: 1})
		searchCancel()
		if m.ctx.Err() != nil {
			// Server shutting down: return item to pending so restart recovers it
			it.Status = "pending"
			_ = m.st.UpdateDownloadImportItem(*it)
			return
		}
		if impCtx.Err() != nil {
			// Explicitly canceled by user: handler already updated DB status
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
		for i := range ranked {
			ranked[i].ProviderID = imp.ProviderID
		}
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
	if impCtx.Err() == nil && m.ctx.Err() == nil {
		if latest, lErr := m.st.GetDownloadImport(imp.ID); lErr == nil && latest != nil && latest.Status == "resolving" {
			_, _ = m.st.RefreshDownloadImportCounts(imp.ID)
			_ = m.st.SetDownloadImportStatus(imp.ID, "ready", "")
			m.publishImport(imp.ID)
			log.Info("歌名批量解析完成", "import_id", imp.ID, "total", imp.Total)
		}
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

func (m *Manager) processJob(job *model.DownloadJob) {
	log := logger.Module("download")
	jobCtx, jobCancel := context.WithCancel(m.ctx)
	m.setJobCancel(job.ID, jobCancel)
	defer func() {
		jobCancel()
		m.clearJobCancel(job.ID)
	}()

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
			// Pause takes effect after the current track finishes.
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
		m.processDownloadItem(jobCtx, current, next)
		m.publishJob(job.ID)
		if jobCtx.Err() != nil {
			break
		}
	}

	final, err := m.st.GetDownloadJob(job.ID)
	if err == nil && final != nil {
		switch {
		case final.Status == "cancelled":
		case m.ctx.Err() != nil && final.Status != "paused":
			_ = m.st.SetDownloadJobStatus(job.ID, "queued")
		case final.Status != "paused":
			_ = m.st.SetDownloadJobStatus(job.ID, "completed")
		}
	}
	m.publishJob(job.ID)
	log.Info("下载任务处理结束", "job_id", job.ID)
}

func (m *Manager) saveItem(it *model.DownloadItem) {
	if err := m.st.UpdateDownloadItem(it); err != nil {
		logger.Module("download").Warn("保存下载条目状态失败", "item_id", it.ID, "error", err)
	}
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

func (m *Manager) failDownloadItem(it *model.DownloadItem, code, message string) {
	it.Status = "failed"
	it.Stage = "下载失败"
	it.ErrorCode = strings.TrimSpace(code)
	if it.ErrorCode == "" {
		it.ErrorCode = "DOWNLOAD_FAILED"
	}
	it.ErrorMessage = message
}

func (m *Manager) processDownloadItem(ctx context.Context, job *model.DownloadJob, it *model.DownloadItem) {
	log := logger.Module("download")
	it.Status = "running"
	it.Stage = "准备下载"
	it.Progress = 1
	it.ErrorCode = ""
	it.ErrorMessage = ""
	it.Warning = ""
	it.BytesDownloaded = 0
	it.BytesTotal = 0

	reusable := false
	if p := strings.TrimSpace(it.DownloadPath); p != "" {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			reusable = true
		}
	}
	if !reusable {
		it.DownloadPath = ""
		it.LocalTrackID = ""
		it.TargetPath = ""
		it.CommitBatchID = ""
	}
	m.saveItem(it)
	m.publishJob(job.ID)
	if ctx.Err() != nil {
		m.finalizeInterruptedItem(job.ID, it.ID)
		return
	}

	settings, _ := m.st.GetSettings()
	downloadDir, derr := ResolveDownloadDir(m.st)
	if derr != nil {
		m.failDownloadItem(it, "DOWNLOAD_DIR_INVALID", derr.Error())
		m.saveItem(it)
		return
	}
	if !reusable {
		if err := m.downloadToDirectory(ctx, job, it, settings, downloadDir); err != nil {
			if ctx.Err() != nil {
				m.finalizeInterruptedItem(job.ID, it.ID)
				return
			}
			var pe *ProviderError
			switch {
			case errors.As(err, &pe):
				m.failDownloadItem(it, pe.Code, pe.Message)
			default:
				m.failDownloadItem(it, "DOWNLOAD_FAILED", err.Error())
			}
			m.saveItem(it)
			return
		}
		it.Progress = 86
		it.Stage = "已写入下载目录"
		m.saveItem(it)
	}

	meta, err := tagger.ReadMetadata(it.DownloadPath)
	if err != nil {
		m.failDownloadItem(it, "DOWNLOAD_FILE_INVALID", "下载目录中的文件无法读取: "+err.Error())
		m.saveItem(it)
		return
	}
	tags := meta.Tags
	incomplete := strings.TrimSpace(tags.Title) == "" || strings.TrimSpace(tags.Artist) == ""
	it.TargetPath = it.DownloadPath

	if job.AutoArchive && !incomplete {
		it.Stage = "自动归档"
		it.Progress = 90
		m.saveItem(it)
		res, aerr := m.archive(ctx, ArchiveRequest{
			DownloadPath:   it.DownloadPath,
			RootID:         job.RootID,
			Template:       job.Template,
			ConflictPolicy: job.ConflictPolicy,
			Tags:           tags,
		})
		if aerr != nil {
			if ctx.Err() != nil {
				m.finalizeInterruptedItem(job.ID, it.ID)
				return
			}
			if errors.Is(aerr, ErrArchiveConflict) {
				it.Status = "skipped"
				it.Stage = "目标同名冲突，文件保留在下载目录"
				it.ErrorCode = "TARGET_CONFLICT"
				it.ErrorMessage = aerr.Error()
				it.Progress = 100
				it.TargetPath = it.DownloadPath
				m.saveItem(it)
				return
			}
			m.failDownloadItem(it, "ARCHIVE_FAILED", "自动归档失败: "+aerr.Error())
			it.TargetPath = it.DownloadPath
			m.saveItem(it)
			return
		}
		it.Status = "done"
		it.Stage = "已自动归档"
		it.Progress = 100
		it.LocalTrackID = res.TrackID
		it.TargetPath = res.TargetPath
		it.DownloadPath = ""
		it.CommitBatchID = res.BatchID
		it.ErrorCode = ""
		it.ErrorMessage = ""
		m.saveItem(it)
		log.Info("下载并自动归档完成", "job_id", job.ID, "item_id", it.ID, "track_id", res.TrackID, "path", res.TargetPath)
		return
	}

	it.Progress = 100
	it.ErrorCode = ""
	it.ErrorMessage = ""
	it.TargetPath = it.DownloadPath
	if incomplete {
		it.Status = "needs_review"
		it.Stage = "已下载到下载目录，元数据不足，等待人工处理"
		it.ErrorCode = "METADATA_INCOMPLETE"
		it.ErrorMessage = "元数据缺少歌名或歌手，无法自动计算归档路径"
	} else if job.AutoArchive {
		it.Status = "needs_review"
		it.Stage = "已下载到下载目录，等待人工归档"
	} else {
		it.Status = "needs_review"
		it.Stage = "已下载到下载目录，等待手动归档"
	}
	m.saveItem(it)
}

// downloadToDirectory obtains the media stream from the provider host, validates
// and tags it, then atomically places it in the configured download directory.
func (m *Manager) downloadToDirectory(ctx context.Context, job *model.DownloadJob, it *model.DownloadItem, settings model.AppSettings, downloadDir string) error {
	if err := os.MkdirAll(filepath.Join(downloadDir, DownloadIncomingDirName), 0o755); err != nil {
		return fmt.Errorf("创建下载临时目录失败: %w", err)
	}
	partPath := filepath.Join(downloadDir, DownloadIncomingDirName, it.ID+".part")
	_ = os.Remove(partPath)
	defer func() { _ = os.Remove(partPath) }()

	it.Stage = "获取音频链接"
	it.Progress = 2
	m.saveItem(it)

	var plan *DownloadPlan
	verifiedPath := ""
	for attempt := 0; attempt < 2 && verifiedPath == ""; attempt++ {
		p, perr := m.gateway.Resolve(ctx, it.ProviderID, ResolveRequest{Source: it.Source, RemoteID: it.RemoteID, QualityID: it.Quality})
		if perr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return perr
		}
		plan = p
		it.ActualBitrate = p.Audio.BitrateKbps
		if p.Audio.SizeBytes > 0 {
			it.BytesTotal = p.Audio.SizeBytes
		}
		it.Stage = "下载音频"
		it.Progress = 4
		m.saveItem(it)

		body, perr := m.gateway.OpenStream(ctx, it.ProviderID, p)
		if perr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt == 0 {
				it.Stage = "刷新音频流后重试"
				m.saveItem(it)
				continue
			}
			return perr
		}
		var lastPersist time.Time
		onProgress := func(downloaded, total int64) {
			it.BytesDownloaded = downloaded
			if total > 0 {
				it.BytesTotal = total
				pct := 4 + int(float64(downloaded)/float64(total)*76)
				if pct > 80 {
					pct = 80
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
		sizeHint := p.Audio.SizeBytes
		if sizeHint <= 0 {
			sizeHint = it.BytesTotal
		}
		_, copyErr := writeStreamToFile(ctx, body, partPath, mediaMaxBytes, sizeHint, onProgress)
		_ = body.Close()
		if copyErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt == 0 {
				it.Stage = "音频流中断，重新获取"
				m.saveItem(it)
				continue
			}
			return copyErr
		}
		verifiedPath = partPath
	}
	if plan == nil || verifiedPath == "" {
		return fmt.Errorf("音频下载失败")
	}

	it.Progress = 82
	it.Stage = "校验音频"
	m.saveItem(it)

	ext, err := detectAudioExtension(verifiedPath)
	if err != nil {
		return &ProviderError{Kind: ErrUnsupported, Code: "UNSUPPORTED_FORMAT", Message: err.Error()}
	}
	typedPath := verifiedPath + ext
	if err := os.Rename(verifiedPath, typedPath); err != nil {
		return fmt.Errorf("整理下载临时文件失败: %w", err)
	}
	verifiedPath = typedPath
	defer func() { _ = os.Remove(typedPath) }()

	meta, err := tagger.ReadMetadata(typedPath)
	if err != nil {
		return &ProviderError{Kind: ErrUnsupported, Code: "UNSUPPORTED_FORMAT", Message: "音频格式无法被 TagLib 识别或文件损坏: " + err.Error()}
	}
	if meta.DurationMs <= 0 {
		return &ProviderError{Kind: ErrUnsupported, Code: "UNSUPPORTED_FORMAT", Message: "音频文件时长无效，疑似不完整或不是有效音频"}
	}

	warnings := make([]string, 0, 2)
	lyricsText := ""
	if job.FetchLyrics {
		it.Stage = "获取歌词"
		m.saveItem(it)
		lyricID := strings.TrimSpace(it.LyricID)
		if lyricID == "" {
			lyricID = it.RemoteID
		}
		lyrics, lerr := m.gateway.FetchLyrics(ctx, it.ProviderID, it.Source, lyricID)
		if ctx.Err() != nil {
			return ctx.Err()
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

	var coverBytes []byte
	if job.FetchCover && strings.TrimSpace(it.PicID) != "" {
		it.Stage = "获取专辑封面"
		m.saveItem(it)
		data, cerr := m.gateway.FetchArtwork(ctx, it.ProviderID, it.Source, it.PicID)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cerr != nil {
			warnings = append(warnings, "封面获取失败: "+cerr.Message)
		} else if _, _, _, ok := tagger.DecodeImageDimensions(data); !ok {
			warnings = append(warnings, "封面图片格式无法识别，已跳过")
		} else {
			coverBytes = data
		}
	}

	artistSep := settings.ArtistSeparator
	switch artistSep {
	case " / ", "/", "; ":
	default:
		artistSep = " / "
	}
	proposed := model.TagFields{
		Title:  strings.TrimSpace(it.Title),
		Artist: strings.TrimSpace(strings.Join(it.Artists, artistSep)),
		Album:  strings.TrimSpace(it.Album),
		Lyrics: lyricsText,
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
		"cover":        len(coverBytes) > 0,
	}

	nameBase := tagger.FormatOrganizeRelPath(tagger.OrganizeOptions{
		Template:          "{artist} - {title}",
		PrimaryArtistOnly: false,
	}, proposed, filepath.Base(typedPath))
	nameBase = filepath.Base(nameBase)
	if nameBase == "" || nameBase == "." || nameBase == ".." {
		nameBase = it.ID + ext
	}
	finalDownloadPath, err := uniqueDownloadPath(downloadDir, nameBase)
	if err != nil {
		return fmt.Errorf("分配下载文件名失败: %w", err)
	}
	it.Stage = "写入音频标签"
	it.Progress = 84
	m.saveItem(it)
	if _, err := tagger.WriteAtomic(tagger.WriteRequest{
		FilePath:          typedPath,
		Tags:              proposed,
		UpdateFields:      accepted,
		CoverBytes:        coverBytes,
		LyricsMode:        settings.LyricsMode,
		ArtistSeparator:   settings.ArtistSeparator,
		WriteMultiArtists: settings.WriteMultiArtists,
		TargetPath:        finalDownloadPath,
	}); err != nil {
		_ = os.Remove(finalDownloadPath)
		return fmt.Errorf("写入下载文件标签失败: %w", err)
	}
	it.DownloadPath = finalDownloadPath
	it.TargetPath = finalDownloadPath
	it.Warning = strings.Join(warnings, "；")
	it.BytesDownloaded = fileSize(finalDownloadPath)
	it.BytesTotal = it.BytesDownloaded
	return nil
}

// ArchiveItem manually archives a downloaded item from a completed job.
func (m *Manager) ArchiveItem(ctx context.Context, jobID, itemID, conflictOverride string) (model.DownloadJob, error) {
	job, err := m.st.GetDownloadJob(jobID)
	if err != nil {
		return model.DownloadJob{}, err
	}
	if job == nil {
		return model.DownloadJob{}, fmt.Errorf("下载任务不存在")
	}
	if job.Status != "completed" {
		return *job, fmt.Errorf("只能对已结束的任务手动归档")
	}
	var it *model.DownloadItem
	for i := range job.Items {
		if job.Items[i].ID == itemID {
			it = &job.Items[i]
			break
		}
	}
	if it == nil {
		return *job, fmt.Errorf("下载条目不存在")
	}
	if strings.TrimSpace(it.DownloadPath) == "" {
		return *job, fmt.Errorf("该条目没有待归档的下载文件")
	}
	if info, statErr := os.Stat(it.DownloadPath); statErr != nil || info.IsDir() {
		return *job, fmt.Errorf("下载目录中的文件已不存在")
	}
	meta, err := tagger.ReadMetadata(it.DownloadPath)
	if err != nil {
		return *job, fmt.Errorf("读取下载文件失败: %w", err)
	}
	if strings.TrimSpace(meta.Tags.Title) == "" || strings.TrimSpace(meta.Tags.Artist) == "" {
		return *job, fmt.Errorf("元数据缺少歌名或歌手，无法计算归档路径")
	}
	policy := job.ConflictPolicy
	if conflictOverride == "skip" || conflictOverride == "rename" {
		policy = conflictOverride
	}
	it.Stage = "手动归档"
	it.Progress = 90
	it.ErrorCode = ""
	it.ErrorMessage = ""
	m.saveItem(it)
	res, aerr := m.archive(ctx, ArchiveRequest{
		DownloadPath:   it.DownloadPath,
		RootID:         job.RootID,
		Template:       job.Template,
		ConflictPolicy: policy,
		Tags:           meta.Tags,
	})
	if aerr != nil {
		if ctx.Err() != nil {
			return *job, ctx.Err()
		}
		if errors.Is(aerr, ErrArchiveConflict) {
			it.ErrorCode = "TARGET_CONFLICT"
			it.ErrorMessage = aerr.Error()
			it.Stage = "目标同名冲突，文件保留在下载目录"
		} else {
			it.ErrorCode = "ARCHIVE_FAILED"
			it.ErrorMessage = aerr.Error()
			it.Stage = "手动归档失败，文件保留在下载目录"
		}
		m.saveItem(it)
		m.publishJob(job.ID)
		return *job, aerr
	}
	it.Status = "done"
	it.Stage = "已手动归档"
	it.Progress = 100
	it.LocalTrackID = res.TrackID
	it.TargetPath = res.TargetPath
	it.DownloadPath = ""
	it.CommitBatchID = res.BatchID
	it.ErrorCode = ""
	it.ErrorMessage = ""
	m.saveItem(it)
	m.publishJob(job.ID)
	updated, err := m.st.GetDownloadJob(job.ID)
	if err != nil {
		return model.DownloadJob{}, err
	}
	if updated == nil {
		return model.DownloadJob{}, fmt.Errorf("下载任务不存在")
	}
	return *updated, nil
}

func pathInsideOrEqual(parent, child string) bool {
	absParent, err1 := filepath.Abs(parent)
	absChild, err2 := filepath.Abs(child)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(absParent), filepath.Clean(absChild))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// NormalizeDownloadDir resolves an empty/relative setting and enforces that the
// download workspace never overlaps a library root.
func NormalizeDownloadDir(st *store.Store, configured string) (string, error) {
	dir := strings.TrimSpace(configured)
	if dir == "" {
		dir = filepath.Join(st.DataDir(), "downloads")
	} else if !filepath.IsAbs(dir) {
		dir = filepath.Join(st.DataDir(), dir)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	roots, err := st.ListRoots()
	if err != nil {
		return "", err
	}
	for _, r := range roots {
		if pathInsideOrEqual(r.Path, abs) || pathInsideOrEqual(abs, r.Path) {
			return "", fmt.Errorf("下载目录不能与曲库根目录重叠：%s 与 %s", abs, r.Path)
		}
	}
	return abs, nil
}

// ResolveDownloadDir returns the effective download workspace for new downloads.
func ResolveDownloadDir(st *store.Store) (string, error) {
	settings, _ := st.GetSettings()
	return NormalizeDownloadDir(st, settings.DownloadDir)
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

func uniqueDownloadPath(dir, baseName string) (string, error) {
	ext := filepath.Ext(baseName)
	stem := strings.TrimSuffix(baseName, ext)
	for n := 1; n < 1000; n++ {
		name := baseName
		if n > 1 {
			name = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		cand := filepath.Join(dir, name)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("无法分配唯一下载文件名")
}

func fileSize(path string) int64 {
	if info, err := os.Stat(path); err == nil {
		return info.Size()
	}
	return 0
}

func findRootByID(st *store.Store, rootID string) (*model.LibraryRoot, error) {
	roots, err := st.ListRoots()
	if err != nil {
		return nil, err
	}
	for i := range roots {
		if roots[i].ID == rootID {
			return &roots[i], nil
		}
	}
	return nil, fmt.Errorf("目标曲库根目录不存在")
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

func writeStreamToFile(ctx context.Context, r io.Reader, destPath string, maxBytes, totalHint int64, onProgress func(downloaded, total int64)) (int64, error) {
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, fmt.Errorf("创建下载临时文件失败: %w", err)
	}
	defer out.Close()
	buf := make([]byte, 64*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			if written+int64(n) > maxBytes {
				return written, fmt.Errorf("音频文件超过允许的最大体积")
			}
			if _, werr := out.Write(buf[:n]); werr != nil {
				return written, fmt.Errorf("写入下载临时文件失败: %w", werr)
			}
			written += int64(n)
			if onProgress != nil {
				onProgress(written, totalHint)
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return written, fmt.Errorf("下载中断: %w", rerr)
		}
	}
	if written == 0 {
		return 0, fmt.Errorf("音频服务器返回空内容")
	}
	if err := out.Sync(); err != nil {
		return written, fmt.Errorf("同步下载文件失败: %w", err)
	}
	return written, nil
}

func cleanImportKeyword(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	lastSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteRune(' ')
			}
			lastSpace = true
			continue
		}
		lastSpace = false
		b.WriteRune(r)
	}
	return b.String()
}
