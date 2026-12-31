package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/store"
	"github.com/tagflow/music-tag/internal/tagger"
)

func (s *Server) resolveReviewTrackIDs(requested []string) ([]string, error) {
	if len(requested) > 0 {
		out := make([]string, 0, len(requested))
		for _, id := range requested {
			tr, err := s.store.GetTrack(id)
			if err == nil && tr != nil && tr.Status == "review" {
				out = append(out, tr.ID)
			}
		}
		return out, nil
	}
	tracks, _, err := s.store.ListTracks(store.TrackFilter{View: "review", Limit: 5000})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(tracks))
	for _, t := range tracks {
		out = append(out, t.ID)
	}
	return out, nil
}

// handleReviewBatchAccept adopts candidate #1 for selected (or all) review tracks
// whose top candidate confidence meets min_confidence and moves them into staged changes.
func (s *Server) handleReviewBatchAccept(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/整理归档，请等待完成后再操作")
		return
	}
	var body struct {
		TrackIDs      []string `json:"track_ids"`
		MinConfidence int      `json:"min_confidence"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	targetIDs, err := s.resolveReviewTrackIDs(body.TrackIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(targetIDs) == 0 {
		writeError(w, http.StatusBadRequest, "没有符合条件的待审核曲目")
		return
	}

	settings, _ := s.store.GetSettings()
	s.engine.ApplySettings(settings)

	accepted := 0
	skipped := 0
	for _, id := range targetIDs {
		tr, err := s.store.GetTrack(id)
		if err != nil || tr == nil || tr.LatestJob == nil || len(tr.LatestJob.Candidates) == 0 {
			skipped++
			continue
		}
		best := tr.LatestJob.Candidates[0]
		if body.MinConfidence > 0 && best.Confidence < body.MinConfidence {
			skipped++
			continue
		}

		coverBlob := ""
		if tr.Staged != nil {
			coverBlob = tr.Staged.CoverTempBlob
		}
		coverURL := strings.TrimSpace(best.CoverURL)
		if coverURL == "" {
			coverURL = strings.TrimSpace(best.Tags.CoverURL)
		}
		if coverURL != "" && coverBlob == "" {
			cCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			imgBytes, info, _ := s.engine.DownloadCover(cCtx, coverURL, settings.MinCoverSize)
			cancel()
			if len(imgBytes) > 0 {
				if h, bErr := tagger.SaveBlob(s.store.BlobsDir(), imgBytes); bErr == nil {
					coverBlob = h
					best.Tags.CoverInfo = info
				}
			}
		}

		src := best.Source
		if src == "" {
			src = "批量采用首选"
		} else {
			src = src + " (批量采用)"
		}
		sc := model.StagedChange{
			TrackID:       tr.ID,
			Source:        src,
			Confidence:    best.Confidence,
			Proposed:      best.Tags,
			CoverTempBlob: coverBlob,
		}
		if err := s.store.UpsertStagedChange(sc); err != nil {
			skipped++
			continue
		}
		stageText := fmt.Sprintf("已批量采用暂存 (%d%%)", best.Confidence)
		_ = s.store.UpdateTrackStatus(tr.ID, "staged", stageText, "", "", best.Confidence)
		_, _ = s.store.SyncTrackStatusInLatestJob(tr.ID, "staged", stageText)
		accepted++
	}

	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: latest.ID, Payload: latest})
	}
	s.jobs.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true}})
	logger.Module("review").Info("待审曲目批量采用首选完成", "accepted", accepted, "skipped", skipped, "min_confidence", body.MinConfidence)

	writeJSON(w, http.StatusOK, map[string]any{
		"accepted_count": accepted,
		"skipped_count":  skipped,
	})
}

// handleReviewBatchDismiss clears review status back to idle without modifying files on disk.
func (s *Server) handleReviewBatchDismiss(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/整理归档，请等待完成后再操作")
		return
	}
	var body struct {
		TrackIDs []string `json:"track_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	targetIDs, err := s.resolveReviewTrackIDs(body.TrackIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(targetIDs) == 0 {
		writeError(w, http.StatusBadRequest, "没有可移出的待审核曲目")
		return
	}

	dismissed := 0
	for _, id := range targetIDs {
		_ = s.store.UpdateTrackStatus(id, "idle", "已忽略待审", "", "", 0)
		_, _ = s.store.SyncTrackStatusInLatestJob(id, "idle", "已忽略待审")
		dismissed++
	}
	_, _ = s.store.MarkTracksInbox(targetIDs, false)

	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: latest.ID, Payload: latest})
	}
	s.jobs.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true}})
	logger.Module("review").Info("批量移出待审队列", "dismissed", dismissed)

	writeJSON(w, http.StatusOK, map[string]any{
		"dismissed_count": dismissed,
	})
}

// handleStartAIReview launches a background AI batch job that evaluates candidates
// for each review track and automatically stages high-confidence AI selections.
func (s *Server) handleStartAIReview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TrackIDs      []string `json:"track_ids"`
		MinConfidence int      `json:"min_confidence"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	targetIDs, err := s.resolveReviewTrackIDs(body.TrackIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(targetIDs) == 0 {
		writeError(w, http.StatusBadRequest, "当前没有待审核曲目可供 AI 处理")
		return
	}
	minConf := body.MinConfidence
	if minConf <= 0 {
		minConf = 70
	}

	job, err := s.jobs.StartAIReviewJob(targetIDs, minConf)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}
