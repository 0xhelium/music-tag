package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scanner"
)

func dedupStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// MaybeAutoScrapeAdded enqueues newly imported or archived-download tracks into the background
// scrape queue when the corresponding automation setting is enabled.
// Results always land in staging/review (never directly mutating audio files on disk).
func (s *Server) MaybeAutoScrapeAdded(trigger string, trackIDs []string, fromDownload bool) bool {
	ids := dedupStrings(trackIDs)
	if len(ids) == 0 {
		return false
	}
	settings, err := s.store.GetSettings()
	if err != nil {
		return false
	}
	if fromDownload {
		if !settings.AutoScrapeOnDownload {
			return false
		}
	} else {
		if !settings.AutoScrapeOnImport {
			return false
		}
	}

	title := fmt.Sprintf("%s (%d 首)", trigger, len(ids))
	job, err := s.jobs.StartScrapeJob(title, ids, settings.SourcesOrder)
	if err != nil {
		logger.Module("automation").Warn("自动刮削入队失败", "trigger", trigger, "count", len(ids), "error", err)
		return false
	}
	logger.Module("automation").Info("新入库曲目已自动加入刮削队列",
		"trigger", trigger,
		"tracks", len(ids),
		"job_id", job.ID,
		"appended", job.Appended,
	)
	return true
}

func (s *Server) notifyAutoScanWake() {
	if s.autoScanWake == nil {
		return
	}
	select {
	case s.autoScanWake <- struct{}{}:
	default:
	}
}

// RunScheduledScanOnce performs one incremental scan across all registered roots.
// It skips cleanly if another scan or commit/organize is currently active.
func (s *Server) RunScheduledScanOnce(ctx context.Context) ([]scanner.ScanResult, []string) {
	if s.getCommitState().Running {
		return nil, nil
	}
	if !s.autoScanMu.TryLock() {
		return nil, nil
	}
	defer s.autoScanMu.Unlock()

	roots, err := s.store.ListRoots()
	if err != nil || len(roots) == 0 {
		return nil, nil
	}

	var results []scanner.ScanResult
	var addedIDs []string
	changed := false

	for _, root := range roots {
		if ctx.Err() != nil {
			break
		}
		res, scanErr := scanner.ScanRoot(ctx, s.store, root, nil)
		if scanErr != nil {
			res.Errors = append(res.Errors, scanErr.Error())
		}
		if res.Added > 0 || res.Updated > 0 || res.Removed > 0 {
			changed = true
		}
		if len(res.AddedIDs) > 0 {
			addedIDs = append(addedIDs, res.AddedIDs...)
		}
		results = append(results, res)
	}

	if changed {
		s.jobs.Publish(model.SSEEvent{
			Type:    "scan_update",
			Payload: map[string]any{"done": true, "scheduled": true, "results": results},
		})
	}
	if len(addedIDs) > 0 {
		s.MaybeAutoScrapeAdded("定时扫描自动刮削", addedIDs, false)
	}
	return results, addedIDs
}

func (s *Server) startAutoScanLoop(ctx context.Context) {
	go func() {
		var timer *time.Timer
		var timerCh <-chan time.Time

		resetTimer := func() {
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer = nil
				timerCh = nil
			}
			settings, err := s.store.GetSettings()
			if err != nil || settings.AutoScanIntervalMin <= 0 {
				return
			}
			interval := time.Duration(settings.AutoScanIntervalMin) * time.Minute
			timer = time.NewTimer(interval)
			timerCh = timer.C
		}

		resetTimer()
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()

		for {
			select {
			case <-ctx.Done():
				return
			case <-s.autoScanWake:
				resetTimer()
			case <-timerCh:
				s.RunScheduledScanOnce(ctx)
				resetTimer()
			}
		}
	}()
}
