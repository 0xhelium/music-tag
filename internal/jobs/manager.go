package jobs

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
	"github.com/tagflow/music-tag/internal/tagger"
)

type activeControl struct {
	mu       sync.Mutex
	paused   bool
	pauseCh  chan struct{}
	cancelFn context.CancelFunc
}

func (c *activeControl) Pause() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.paused {
		c.paused = true
		c.pauseCh = make(chan struct{})
	}
}

func (c *activeControl) Resume() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused {
		c.paused = false
		if c.pauseCh != nil {
			close(c.pauseCh)
			c.pauseCh = nil
		}
	}
}

func (c *activeControl) WaitIfPaused(ctx context.Context) error {
	c.mu.Lock()
	ch := c.pauseCh
	c.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ch:
		return nil
	}
}

type Manager struct {
	store        *store.Store
	engine       *scraper.Engine
	maxWorkers   int
	trackTimeout time.Duration

	mu          sync.RWMutex
	controls    map[string]*activeControl
	subscribers map[chan model.SSEEvent]struct{}
}

func NewManager(st *store.Store, eng *scraper.Engine, maxWorkers int, trackTimeoutSec int) *Manager {
	if maxWorkers <= 0 {
		maxWorkers = 3
	}
	if trackTimeoutSec <= 0 {
		trackTimeoutSec = 30
	}
	return &Manager{
		store:        st,
		engine:       eng,
		maxWorkers:   maxWorkers,
		trackTimeout: time.Duration(trackTimeoutSec) * time.Second,
		controls:     make(map[string]*activeControl),
		subscribers:  make(map[chan model.SSEEvent]struct{}),
	}
}

func (m *Manager) Subscribe() (chan model.SSEEvent, func()) {
	ch := make(chan model.SSEEvent, 128)
	m.mu.Lock()
	m.subscribers[ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.subscribers, ch)
		m.mu.Unlock()
	}
}

func (m *Manager) Publish(ev model.SSEEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for ch := range m.subscribers {
		select {
		case ch <- ev:
		default:
			// Drop oldest if client is slow; never block workers
		}
	}
}

func (m *Manager) effectiveWorkers(settings model.AppSettings) int {
	w := settings.ScrapeConcurrency
	if w <= 0 {
		w = m.maxWorkers
	}
	if w < 1 {
		w = 1
	} else if w > 8 {
		w = 8
	}
	return w
}

func (m *Manager) effectiveTrackTimeout(settings model.AppSettings) time.Duration {
	// Allow enough headroom for multi-source polite pacing + exponential backoff retries
	dyn := time.Duration(45+settings.ScrapeMaxRetries*15) * time.Second
	if settings.ScrapeDelayMs > 1000 {
		dyn += time.Duration(settings.ScrapeDelayMs*6) * time.Millisecond
	}
	if dyn < m.trackTimeout {
		dyn = m.trackTimeout
	}
	if dyn > 150*time.Second {
		dyn = 150 * time.Second
	}
	return dyn
}

func (m *Manager) StartScrapeJob(title string, trackIDs []string, preferredSources []string) (model.BatchJob, error) {
	if len(trackIDs) == 0 {
		return model.BatchJob{}, fmt.Errorf("未选中任何音轨")
	}
	if title == "" {
		title = fmt.Sprintf("批量刮削 (%d 首)", len(trackIDs))
	}

	settings, _ := m.store.GetSettings()
	workers := m.effectiveWorkers(settings)

	job, items, err := m.store.CreateBatchJob(title, trackIDs)
	if err != nil {
		return model.BatchJob{}, err
	}
	logger.Module("jobs").Info("启动批量刮削任务",
		"job_id", job.ID,
		"title", job.Title,
		"total", job.Total,
		"workers", workers,
		"delay_ms", settings.ScrapeDelayMs,
		"max_retries", settings.ScrapeMaxRetries,
		"sources", preferredSources,
	)

	ctx, cancel := context.WithCancel(context.Background())
	ctrl := &activeControl{cancelFn: cancel}
	m.mu.Lock()
	m.controls[job.ID] = ctrl
	m.mu.Unlock()

	m.Publish(model.SSEEvent{
		Type:    "job_update",
		JobID:   job.ID,
		Payload: job,
	})
	m.Publish(model.SSEEvent{
		Type:  "log",
		JobID: job.ID,
		Payload: map[string]any{
			"level":   "info",
			"message": fmt.Sprintf("开始批次「%s」，共 %d 首曲目，并发 %d，请求间隔 %dms，限流重试 %d 次", job.Title, job.Total, workers, settings.ScrapeDelayMs, settings.ScrapeMaxRetries),
		},
	})

	go m.runJob(ctx, job.ID, items, preferredSources, ctrl)
	return job, nil
}

// StartAIReviewJob launches a background worker job that uses the configured LLM
// to inspect existing scraped candidates for each review track, automatically select
// the best match, enrich cover/lyrics, and move it into staged changes.
func (m *Manager) StartAIReviewJob(trackIDs []string, minConfidence int) (model.BatchJob, error) {
	if len(trackIDs) == 0 {
		return model.BatchJob{}, fmt.Errorf("没有待审核曲目可供 AI 处理")
	}
	settings, _ := m.store.GetSettings()
	if !scraper.IsAIConfigured(settings) {
		return model.BatchJob{}, fmt.Errorf("请先在右上角「设置」中配置 AI API (支持 DeepSeek / 通义千问 / OpenAI / Ollama)")
	}
	if minConfidence <= 0 || minConfidence > 100 {
		minConfidence = 70
	}

	// Preserve existing scraped candidates & traces BEFORE CreateBatchJob inserts fresh job_items
	prevCandidates := make(map[string][]model.Candidate, len(trackIDs))
	prevTraces := make(map[string][]model.SourceTrace, len(trackIDs))
	for _, tid := range trackIDs {
		if tr, err := m.store.GetTrack(tid); err == nil && tr != nil && tr.LatestJob != nil {
			prevCandidates[tid] = tr.LatestJob.Candidates
			prevTraces[tid] = tr.LatestJob.Traces
		}
	}

	title := fmt.Sprintf("AI 批量审核选源 (%d 首)", len(trackIDs))
	job, items, err := m.store.CreateBatchJob(title, trackIDs)
	if err != nil {
		return model.BatchJob{}, err
	}
	for i := range items {
		items[i].Candidates = prevCandidates[items[i].TrackID]
		items[i].Traces = prevTraces[items[i].TrackID]
		if items[i].Candidates == nil {
			items[i].Candidates = []model.Candidate{}
		}
		if items[i].Traces == nil {
			items[i].Traces = []model.SourceTrace{}
		}
		_ = m.store.UpdateJobItem(items[i])
	}

	workers := m.effectiveWorkers(settings)
	if workers > 4 {
		workers = 4
	}
	logger.Module("jobs").Info("启动 AI 批量审核选源任务",
		"job_id", job.ID,
		"total", job.Total,
		"workers", workers,
		"model", settings.AIModel,
		"min_confidence", minConfidence,
	)

	ctx, cancel := context.WithCancel(context.Background())
	ctrl := &activeControl{cancelFn: cancel}
	m.mu.Lock()
	m.controls[job.ID] = ctrl
	m.mu.Unlock()

	m.Publish(model.SSEEvent{Type: "job_update", JobID: job.ID, Payload: job})
	m.Publish(model.SSEEvent{
		Type:  "log",
		JobID: job.ID,
		Payload: map[string]any{
			"level":   "info",
			"message": fmt.Sprintf("开始 AI 批量审核（%s），共 %d 首待审曲目，并发 %d，自动采纳阈值 %d%%", settings.AIModel, job.Total, workers, minConfidence),
		},
	})

	go m.runAIReviewJob(ctx, job.ID, items, settings, workers, minConfidence, ctrl)
	return job, nil
}

func (m *Manager) PauseJob(jobID string) (model.BatchJob, error) {
	m.mu.RLock()
	ctrl := m.controls[jobID]
	m.mu.RUnlock()
	if ctrl != nil {
		ctrl.Pause()
	}
	j, err := m.store.RefreshBatchJobCounts(jobID, "paused")
	if err == nil {
		m.Publish(model.SSEEvent{Type: "job_update", JobID: jobID, Payload: j})
		m.Publish(model.SSEEvent{Type: "log", JobID: jobID, Payload: map[string]any{"level": "warn", "message": "任务已暂停"}})
	}
	return j, err
}

func (m *Manager) ResumeJob(jobID string) (model.BatchJob, error) {
	m.mu.RLock()
	ctrl := m.controls[jobID]
	m.mu.RUnlock()
	if ctrl != nil {
		ctrl.Resume()
	}
	j, err := m.store.RefreshBatchJobCounts(jobID, "running")
	if err == nil {
		m.Publish(model.SSEEvent{Type: "job_update", JobID: jobID, Payload: j})
		m.Publish(model.SSEEvent{Type: "log", JobID: jobID, Payload: map[string]any{"level": "info", "message": "任务已继续"}})
	}
	return j, err
}

func (m *Manager) CancelJob(jobID string) (model.BatchJob, error) {
	m.mu.RLock()
	ctrl := m.controls[jobID]
	m.mu.RUnlock()
	if ctrl != nil {
		ctrl.Resume()
		ctrl.cancelFn()
	}
	j, err := m.store.RefreshBatchJobCounts(jobID, "cancelled")
	if err == nil {
		m.Publish(model.SSEEvent{Type: "job_update", JobID: jobID, Payload: j})
		m.Publish(model.SSEEvent{Type: "log", JobID: jobID, Payload: map[string]any{"level": "warn", "message": "任务已取消"}})
	}
	return j, err
}

func (m *Manager) RetryFailed(jobID string, preferredSources []string) (model.BatchJob, error) {
	items, err := m.store.ListJobItems(jobID)
	if err != nil {
		return model.BatchJob{}, err
	}
	var failedIDs []string
	for _, it := range items {
		if it.Status == "failed" {
			failedIDs = append(failedIDs, it.TrackID)
		}
	}
	if len(failedIDs) == 0 {
		return model.BatchJob{}, fmt.Errorf("该批次没有失败项可重试")
	}
	return m.StartScrapeJob(fmt.Sprintf("重试失败项 (%d 首)", len(failedIDs)), failedIDs, preferredSources)
}

func (m *Manager) runJob(ctx context.Context, jobID string, items []model.JobItem, preferredSources []string, ctrl *activeControl) {
	defer func() {
		m.mu.Lock()
		delete(m.controls, jobID)
		m.mu.Unlock()
	}()

	settings, _ := m.store.GetSettings()
	queue := make(chan model.JobItem, len(items))
	for _, it := range items {
		queue <- it
	}
	close(queue)

	var wg sync.WaitGroup
	workers := m.effectiveWorkers(settings)
	if len(items) < workers {
		workers = len(items)
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range queue {
				if err := ctrl.WaitIfPaused(ctx); err != nil {
					return
				}
				if ctx.Err() != nil {
					return
				}
				m.processItem(ctx, jobID, it, settings, preferredSources)
			}
		}()
	}

	wg.Wait()

	override := ""
	if ctx.Err() != nil {
		override = "cancelled"
	} else {
		override = "completed"
	}
	if j, err := m.store.RefreshBatchJobCounts(jobID, override); err == nil {
		logger.Module("jobs").Info("批量刮削任务结束",
			"job_id", j.ID,
			"status", j.Status,
			"total", j.Total,
			"staged", j.StagedCount,
			"review", j.ReviewCount,
			"failed", j.FailedCount,
		)
		m.Publish(model.SSEEvent{Type: "job_update", JobID: jobID, Payload: j})
		m.Publish(model.SSEEvent{
			Type:  "log",
			JobID: jobID,
			Payload: map[string]any{
				"level":   "info",
				"message": fmt.Sprintf("批次结束：暂存 %d · 待审 %d · 失败 %d", j.StagedCount, j.ReviewCount, j.FailedCount),
			},
		})
	}
}

func (m *Manager) processItem(ctx context.Context, jobID string, it model.JobItem, settings model.AppSettings, preferredSources []string) {
	tr, err := m.store.GetTrack(it.TrackID)
	if err != nil || tr == nil {
		it.Status = "failed"
		it.Stage = "曲目记录不存在"
		it.ErrorCode = "NOT_FOUND"
		it.ErrorMessage = "数据库中未找到该曲目"
		_ = m.store.UpdateJobItem(it)
		return
	}

	it.Status = "running"
	it.Stage = "准备开始刮削"
	_ = m.store.UpdateJobItem(it)
	_ = m.store.UpdateTrackStatus(tr.ID, "running", it.Stage, "", "", 0)
	m.Publish(model.SSEEvent{
		Type:    "item_update",
		JobID:   jobID,
		TrackID: tr.ID,
		Payload: it,
	})

	trackStart := time.Now()
	trackCtx, cancel := context.WithTimeout(ctx, m.effectiveTrackTimeout(settings))
	defer cancel()

	outcome := m.engine.ScrapeTrack(trackCtx, *tr, settings, preferredSources, func(stage string, traces []model.SourceTrace) {
		it.Stage = stage
		it.Traces = traces
		_ = m.store.UpdateJobItem(it)
		_ = m.store.UpdateTrackStatus(tr.ID, "running", stage, "", "", 0)
		m.Publish(model.SSEEvent{
			Type:    "item_update",
			JobID:   jobID,
			TrackID: tr.ID,
			Payload: it,
		})
	})

	// Save cover blob if downloaded
	coverBlob := ""
	if len(outcome.CoverBytes) > 0 {
		if h, err := tagger.SaveBlob(m.store.BlobsDir(), outcome.CoverBytes); err == nil {
			coverBlob = h
		}
	}

	it.Status = outcome.Status
	it.Confidence = outcome.Confidence
	it.ErrorCode = outcome.ErrorCode
	it.ErrorMessage = outcome.ErrorMessage
	it.ReviewReason = outcome.ReviewReason
	it.RawLog = outcome.RawLog
	it.Traces = outcome.Traces
	it.Candidates = outcome.Candidates

	jobLog := logger.Module("scraper")
	elapsedMs := time.Since(trackStart).Milliseconds()
	switch outcome.Status {
	case "staged":
		it.Stage = fmt.Sprintf("已暂存 (%d%%)", outcome.Confidence)
		if outcome.Best != nil {
			_ = m.store.UpsertStagedChange(model.StagedChange{
				TrackID:       tr.ID,
				Source:        outcome.Best.Source,
				Confidence:    outcome.Confidence,
				Proposed:      outcome.Best.Tags,
				CoverTempBlob: coverBlob,
			})
		}
		_ = m.store.UpdateTrackStatus(tr.ID, "staged", it.Stage, "", "", outcome.Confidence)
		jobLog.Info("单曲刮削已暂存", "file", tr.FileName, "confidence", outcome.Confidence, "source", outcome.Best.Source, "elapsed_ms", elapsedMs)
		m.Publish(model.SSEEvent{
			Type:    "log",
			JobID:   jobID,
			TrackID: tr.ID,
			Payload: map[string]any{
				"level":   "success",
				"message": fmt.Sprintf("✓ %s → 已暂存 (%d%% · %s)", tr.FileName, outcome.Confidence, outcome.Best.Source),
			},
		})
	case "review":
		it.Stage = fmt.Sprintf("待人工审核 (%d%%)", outcome.Confidence)
		_ = m.store.UpdateTrackStatus(tr.ID, "review", it.Stage, outcome.ErrorCode, outcome.ReviewReason, outcome.Confidence)
		jobLog.Warn("单曲刮削转入待审", "file", tr.FileName, "confidence", outcome.Confidence, "reason", outcome.ReviewReason, "elapsed_ms", elapsedMs)
		m.Publish(model.SSEEvent{
			Type:    "log",
			JobID:   jobID,
			TrackID: tr.ID,
			Payload: map[string]any{
				"level":   "warn",
				"message": fmt.Sprintf("⚠ %s → 需人工确认：%s", tr.FileName, outcome.ReviewReason),
			},
		})
	default:
		it.Stage = "失败: " + outcome.ErrorCode
		_ = m.store.UpdateTrackStatus(tr.ID, "failed", it.Stage, outcome.ErrorCode, outcome.ErrorMessage, outcome.Confidence)
		jobLog.Warn("单曲刮削失败", "file", tr.FileName, "error_code", outcome.ErrorCode, "error", outcome.ErrorMessage, "elapsed_ms", elapsedMs)
		m.Publish(model.SSEEvent{
			Type:    "log",
			JobID:   jobID,
			TrackID: tr.ID,
			Payload: map[string]any{
				"level":   "error",
				"message": fmt.Sprintf("✕ %s → [%s] %s", tr.FileName, outcome.ErrorCode, outcome.ErrorMessage),
			},
		})
	}

	_ = m.store.UpdateJobItem(it)
	m.Publish(model.SSEEvent{
		Type:    "item_update",
		JobID:   jobID,
		TrackID: tr.ID,
		Payload: it,
	})

	if j, err := m.store.RefreshBatchJobCounts(jobID, ""); err == nil {
		m.Publish(model.SSEEvent{
			Type:    "job_update",
			JobID:   jobID,
			Payload: j,
		})
	}
}

func (m *Manager) runAIReviewJob(
	ctx context.Context,
	jobID string,
	items []model.JobItem,
	settings model.AppSettings,
	workers int,
	minConfidence int,
	ctrl *activeControl,
) {
	defer func() {
		m.mu.Lock()
		delete(m.controls, jobID)
		m.mu.Unlock()
	}()

	queue := make(chan model.JobItem, len(items))
	for _, it := range items {
		queue <- it
	}
	close(queue)

	if len(items) < workers {
		workers = len(items)
	}
	if workers < 1 {
		workers = 1
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range queue {
				if err := ctrl.WaitIfPaused(ctx); err != nil {
					return
				}
				if ctx.Err() != nil {
					return
				}
				m.processAIReviewItem(ctx, jobID, it, settings, minConfidence)
			}
		}()
	}
	wg.Wait()

	override := "completed"
	if ctx.Err() != nil {
		override = "cancelled"
	}
	if j, err := m.store.RefreshBatchJobCounts(jobID, override); err == nil {
		logger.Module("jobs").Info("AI 批量审核选源任务结束",
			"job_id", j.ID,
			"status", j.Status,
			"total", j.Total,
			"staged", j.StagedCount,
			"review", j.ReviewCount,
			"failed", j.FailedCount,
		)
		m.Publish(model.SSEEvent{Type: "job_update", JobID: jobID, Payload: j})
		m.Publish(model.SSEEvent{
			Type:  "log",
			JobID: jobID,
			Payload: map[string]any{
				"level":   "info",
				"message": fmt.Sprintf("AI 批量审核结束：AI 自动采纳暂存 %d · 仍需人工确认 %d · 失败 %d", j.StagedCount, j.ReviewCount, j.FailedCount),
			},
		})
	}
}

func (m *Manager) processAIReviewItem(
	ctx context.Context,
	jobID string,
	it model.JobItem,
	settings model.AppSettings,
	minConfidence int,
) {
	tr, err := m.store.GetTrack(it.TrackID)
	if err != nil || tr == nil {
		it.Status = "failed"
		it.Stage = "曲目记录不存在"
		it.ErrorCode = "NOT_FOUND"
		it.ErrorMessage = "数据库中未找到该曲目"
		_ = m.store.UpdateJobItem(it)
		return
	}

	it.Status = "running"
	it.Stage = "AI 研判候选中..."
	_ = m.store.UpdateJobItem(it)
	_ = m.store.UpdateTrackStatus(tr.ID, "running", it.Stage, "", "", 0)
	m.Publish(model.SSEEvent{Type: "item_update", JobID: jobID, TrackID: tr.ID, Payload: it})

	aiLog := logger.Module("ai")
	if len(it.Candidates) == 0 {
		it.Status = "review"
		it.Stage = "无候选可供 AI 选择"
		it.ErrorCode = "AMBIGUOUS"
		it.ReviewReason = "该曲目暂无多源刮削候选，请先重新刮削或粘贴平台链接定向抓取。"
		_ = m.store.UpdateJobItem(it)
		_ = m.store.UpdateTrackStatus(tr.ID, "review", it.Stage, it.ErrorCode, it.ReviewReason, 0)
		m.Publish(model.SSEEvent{Type: "item_update", JobID: jobID, TrackID: tr.ID, Payload: it})
		if j, err := m.store.RefreshBatchJobCounts(jobID, ""); err == nil {
			m.Publish(model.SSEEvent{Type: "job_update", JobID: jobID, Payload: j})
		}
		return
	}

	aiCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	analysis, trace := m.engine.AnalyzeTrackAI(aiCtx, *tr, it.Candidates, settings)
	cancel()
	it.Traces = append(it.Traces, trace)

	if analysis == nil {
		// Keep in review with candidates preserved rather than losing them
		it.Status = "review"
		it.Stage = "AI 研判失败，保留待审"
		it.ErrorCode = trace.ErrorCode
		it.ReviewReason = "AI 研判请求失败：" + trace.Detail + "（已保留原有候选供人工选择）"
		_ = m.store.UpdateJobItem(it)
		_ = m.store.UpdateTrackStatus(tr.ID, "review", it.Stage, it.ErrorCode, it.ReviewReason, it.Confidence)
		aiLog.Warn("AI 批量审核单曲失败", "file", tr.FileName, "detail", trace.Detail)
		m.Publish(model.SSEEvent{
			Type:    "log",
			JobID:   jobID,
			TrackID: tr.ID,
			Payload: map[string]any{"level": "error", "message": fmt.Sprintf("✕ [AI审核] %s → %s", tr.FileName, trace.Detail)},
		})
	} else if analysis.RecommendedCandidateIdx >= 0 && analysis.RecommendedCandidateIdx < len(it.Candidates) && analysis.Confidence >= minConfidence {
		chosen := it.Candidates[analysis.RecommendedCandidateIdx]
		if strings.TrimSpace(chosen.Tags.Lyrics) == "" {
			lCtx, lCancel := context.WithTimeout(ctx, 14*time.Second)
			lrc, lTraces := m.engine.FetchLyricsForCandidate(lCtx, *tr, &chosen, settings)
			lCancel()
			it.Traces = append(it.Traces, lTraces...)
			if lrc != "" {
				chosen.Tags.Lyrics = lrc
			}
		}

		coverBlob := ""
		coverURL := strings.TrimSpace(chosen.CoverURL)
		if coverURL == "" {
			coverURL = strings.TrimSpace(chosen.Tags.CoverURL)
		}
		if coverURL != "" {
			cCtx, cCancel := context.WithTimeout(ctx, 12*time.Second)
			imgBytes, info, cTrace := m.engine.DownloadCover(cCtx, coverURL, settings.MinCoverSize)
			cCancel()
			it.Traces = append(it.Traces, cTrace)
			if len(imgBytes) > 0 {
				if h, bErr := tagger.SaveBlob(m.store.BlobsDir(), imgBytes); bErr == nil {
					coverBlob = h
					chosen.Tags.CoverInfo = info
				}
			}
		}

		srcLabel := fmt.Sprintf("AI优选 · %s", chosen.Source)
		_ = m.store.UpsertStagedChange(model.StagedChange{
			TrackID:       tr.ID,
			Source:        srcLabel,
			Confidence:    analysis.Confidence,
			Proposed:      chosen.Tags,
			CoverTempBlob: coverBlob,
		})
		it.Status = "staged"
		it.Confidence = analysis.Confidence
		it.Stage = fmt.Sprintf("AI已选定 (%d%%)", analysis.Confidence)
		it.ErrorCode = ""
		it.ErrorMessage = ""
		it.ReviewReason = analysis.Reason
		_ = m.store.UpdateJobItem(it)
		_ = m.store.UpdateTrackStatus(tr.ID, "staged", it.Stage, "", "", analysis.Confidence)
		aiLog.Info("AI 批量审核自动采纳",
			"file", tr.FileName,
			"picked_idx", analysis.RecommendedCandidateIdx,
			"picked_title", chosen.Tags.Title,
			"confidence", analysis.Confidence,
			"reason", analysis.Reason,
		)
		m.Publish(model.SSEEvent{
			Type:    "log",
			JobID:   jobID,
			TrackID: tr.ID,
			Payload: map[string]any{
				"level":   "success",
				"message": fmt.Sprintf("✓ [AI优选] %s → #%d %s - %s (%d%% · %s)", tr.FileName, analysis.RecommendedCandidateIdx+1, chosen.Tags.Artist, chosen.Tags.Title, analysis.Confidence, analysis.Reason),
			},
		})
	} else {
		it.Status = "review"
		it.Confidence = analysis.Confidence
		it.Stage = fmt.Sprintf("AI建议人工确认 (%d%%)", analysis.Confidence)
		it.ErrorCode = "AMBIGUOUS"
		if analysis.RecommendedCandidateIdx < 0 {
			it.ReviewReason = fmt.Sprintf("AI 认为现有候选均不够稳妥 (%d%%)：%s", analysis.Confidence, analysis.Reason)
		} else {
			it.ReviewReason = fmt.Sprintf("AI 推荐 #%d 但把握度 %d%% 低于阈值 (%d%%)：%s", analysis.RecommendedCandidateIdx+1, analysis.Confidence, minConfidence, analysis.Reason)
		}
		_ = m.store.UpdateJobItem(it)
		_ = m.store.UpdateTrackStatus(tr.ID, "review", it.Stage, it.ErrorCode, it.ReviewReason, analysis.Confidence)
		aiLog.Info("AI 批量审核保留人工确认", "file", tr.FileName, "confidence", analysis.Confidence, "reason", analysis.Reason)
		m.Publish(model.SSEEvent{
			Type:    "log",
			JobID:   jobID,
			TrackID: tr.ID,
			Payload: map[string]any{
				"level":   "warn",
				"message": fmt.Sprintf("⚠ [AI保留] %s → %s", tr.FileName, it.ReviewReason),
			},
		})
	}

	m.Publish(model.SSEEvent{Type: "item_update", JobID: jobID, TrackID: tr.ID, Payload: it})
	if j, err := m.store.RefreshBatchJobCounts(jobID, ""); err == nil {
		m.Publish(model.SSEEvent{Type: "job_update", JobID: jobID, Payload: j})
	}
}
