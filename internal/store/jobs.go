package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/tagflow/music-tag/internal/model"
)

func (s *Store) CreateBatchJob(title string, trackIDs []string) (model.BatchJob, []model.JobItem, error) {
	now := time.Now().UTC()
	job := model.BatchJob{
		ID:        uuid.NewString(),
		Title:     title,
		Status:    "running",
		Total:     len(trackIDs),
		CreatedAt: now,
		UpdatedAt: now,
	}

	tx, err := s.db.Begin()
	if err != nil {
		return job, nil, err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
INSERT INTO batch_jobs(id, title, status, total, done_count, staged_count, review_count, failed_count, created_at, updated_at)
VALUES(?, ?, ?, ?, 0, 0, 0, 0, ?, ?)`,
		job.ID, job.Title, job.Status, job.Total, job.CreatedAt, job.UpdatedAt)
	if err != nil {
		return job, nil, err
	}

	items := make([]model.JobItem, 0, len(trackIDs))
	for _, tid := range trackIDs {
		it := model.JobItem{
			ID:         uuid.NewString(),
			JobID:      job.ID,
			TrackID:    tid,
			Status:     "queued",
			Stage:      "排队等待中",
			Traces:     []model.SourceTrace{},
			Candidates: []model.Candidate{},
			UpdatedAt:  now,
		}
		_, err = tx.Exec(`
INSERT INTO job_items(id, job_id, track_id, status, stage, confidence, error_code, error_message, review_reason, raw_log, traces_json, candidates_json, updated_at)
VALUES(?, ?, ?, ?, ?, 0, '', '', '', '', '[]', '[]', ?)`,
			it.ID, it.JobID, it.TrackID, it.Status, it.Stage, it.UpdatedAt)
		if err != nil {
			return job, nil, err
		}
		_, _ = tx.Exec(`UPDATE tracks SET status = 'queued', stage_text = '排队等待中', last_error_code = '', last_error_msg = '', updated_at = ? WHERE id = ?`, now, tid)
		items = append(items, it)
	}

	if err := tx.Commit(); err != nil {
		return job, nil, err
	}
	return job, items, nil
}

// AppendJobItems pushes additional tracks into an already-active batch job queue.
func (s *Store) AppendJobItems(jobID string, trackIDs []string) ([]model.JobItem, model.BatchJob, error) {
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, model.BatchJob{}, err
	}
	defer tx.Rollback()

	items := make([]model.JobItem, 0, len(trackIDs))
	for _, tid := range trackIDs {
		it := model.JobItem{
			ID:         uuid.NewString(),
			JobID:      jobID,
			TrackID:    tid,
			Status:     "queued",
			Stage:      "排队等待中",
			Traces:     []model.SourceTrace{},
			Candidates: []model.Candidate{},
			UpdatedAt:  now,
		}
		_, err = tx.Exec(`
INSERT INTO job_items(id, job_id, track_id, status, stage, confidence, error_code, error_message, review_reason, raw_log, traces_json, candidates_json, updated_at)
VALUES(?, ?, ?, ?, ?, 0, '', '', '', '', '[]', '[]', ?)`,
			it.ID, it.JobID, it.TrackID, it.Status, it.Stage, it.UpdatedAt)
		if err != nil {
			return nil, model.BatchJob{}, err
		}
		_, _ = tx.Exec(`UPDATE tracks SET status = 'queued', stage_text = '排队等待中', last_error_code = '', last_error_msg = '', updated_at = ? WHERE id = ?`, now, tid)
		items = append(items, it)
	}

	var newTotal int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM job_items WHERE job_id = ?`, jobID).Scan(&newTotal); err == nil {
		_, _ = tx.Exec(`UPDATE batch_jobs SET title = ?, total = ?, updated_at = ? WHERE id = ?`,
			fmt.Sprintf("批量刮削 (%d 首)", newTotal), newTotal, now, jobID)
	}

	if err := tx.Commit(); err != nil {
		return nil, model.BatchJob{}, err
	}
	job, err := s.RefreshBatchJobCounts(jobID, "")
	return items, job, err
}

func (s *Store) UpdateJobItem(it model.JobItem) error {
	it.UpdatedAt = time.Now().UTC()
	tracesJSON, _ := json.Marshal(it.Traces)
	candsJSON, _ := json.Marshal(it.Candidates)
	_, err := s.db.Exec(`
UPDATE job_items SET
	status = ?, stage = ?, confidence = ?, error_code = ?, error_message = ?,
	review_reason = ?, raw_log = ?, traces_json = ?, candidates_json = ?, updated_at = ?
WHERE id = ?`,
		it.Status, it.Stage, it.Confidence, it.ErrorCode, it.ErrorMessage,
		it.ReviewReason, it.RawLog, string(tracesJSON), string(candsJSON), it.UpdatedAt, it.ID)
	return err
}

func (s *Store) RefreshBatchJobCounts(jobID string, statusOverride string) (model.BatchJob, error) {
	var done, staged, review, failed, total int
	err := s.db.QueryRow(`
SELECT
	COUNT(*),
	COALESCE(SUM(CASE WHEN status IN ('staged', 'review', 'failed', 'committed', 'idle') THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN status = 'staged' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN status = 'review' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0)
FROM job_items WHERE job_id = ?`, jobID).Scan(&total, &done, &staged, &review, &failed)
	if err != nil {
		return model.BatchJob{}, err
	}

	var curStatus string
	if err := s.db.QueryRow(`SELECT status FROM batch_jobs WHERE id = ?`, jobID).Scan(&curStatus); err != nil {
		return model.BatchJob{}, err
	}
	newStatus := curStatus
	if statusOverride != "" {
		newStatus = statusOverride
	} else if done >= total && total > 0 && curStatus != "cancelled" {
		newStatus = "completed"
	}

	now := time.Now().UTC()
	_, err = s.db.Exec(`
UPDATE batch_jobs SET status = ?, total = ?, done_count = ?, staged_count = ?, review_count = ?, failed_count = ?, updated_at = ?
WHERE id = ?`,
		newStatus, total, done, staged, review, failed, now, jobID)
	if err != nil {
		return model.BatchJob{}, err
	}
	return s.GetBatchJob(jobID)
}

func (s *Store) GetBatchJob(jobID string) (model.BatchJob, error) {
	var j model.BatchJob
	err := s.db.QueryRow(`
SELECT id, title, status, total, done_count, staged_count, review_count, failed_count, created_at, updated_at
FROM batch_jobs WHERE id = ?`, jobID).Scan(
		&j.ID, &j.Title, &j.Status, &j.Total, &j.DoneCount, &j.StagedCount, &j.ReviewCount, &j.FailedCount, &j.CreatedAt, &j.UpdatedAt,
	)
	return j, err
}

func (s *Store) GetLatestBatchJob() (*model.BatchJob, error) {
	var j model.BatchJob
	err := s.db.QueryRow(`
SELECT id, title, status, total, done_count, staged_count, review_count, failed_count, created_at, updated_at
FROM batch_jobs ORDER BY created_at DESC LIMIT 1`).Scan(
		&j.ID, &j.Title, &j.Status, &j.Total, &j.DoneCount, &j.StagedCount, &j.ReviewCount, &j.FailedCount, &j.CreatedAt, &j.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Reconcile finished job items with live track status so top task bar counts always match sidebar/tabs
	if j.Status == "completed" || j.Status == "cancelled" {
		_, _ = s.db.Exec(`
UPDATE job_items
SET status = (SELECT t.status FROM tracks t WHERE t.id = job_items.track_id)
WHERE job_id = ?
  AND status NOT IN ('queued', 'running')
  AND EXISTS (SELECT 1 FROM tracks t WHERE t.id = job_items.track_id AND t.status != job_items.status)`, j.ID)
		if refreshed, rErr := s.RefreshBatchJobCounts(j.ID, j.Status); rErr == nil {
			return &refreshed, nil
		}
	}
	return &j, nil
}

// SyncTrackStatusInLatestJob keeps the latest batch job's item status & summary counts in sync
// whenever a user manually stages, unstages, commits, or resolves a track.
func (s *Store) SyncTrackStatusInLatestJob(trackID, newStatus, stageText string) (*model.BatchJob, error) {
	latest, err := s.GetLatestBatchJob()
	if err != nil || latest == nil {
		return nil, err
	}
	res, err := s.db.Exec(`
UPDATE job_items
SET status = ?, stage = ?, updated_at = ?
WHERE job_id = ? AND track_id = ?`,
		newStatus, stageText, time.Now().UTC(), latest.ID, trackID)
	if err != nil {
		return nil, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return nil, nil
	}
	refreshed, err := s.RefreshBatchJobCounts(latest.ID, "")
	if err != nil {
		return nil, err
	}
	return &refreshed, nil
}

func (s *Store) GetJobItemByJobAndTrack(jobID, trackID string) (*model.JobItem, error) {
	row := s.db.QueryRow(`
SELECT id, job_id, track_id, status, stage, confidence, error_code, error_message, review_reason, raw_log, traces_json, candidates_json, updated_at
FROM job_items WHERE job_id = ? AND track_id = ? LIMIT 1`, jobID, trackID)
	it, err := scanJobItem(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return it, err
}

func (s *Store) ListJobItems(jobID string) ([]model.JobItem, error) {
	rows, err := s.db.Query(`
SELECT id, job_id, track_id, status, stage, confidence, error_code, error_message, review_reason, raw_log, traces_json, candidates_json, updated_at
FROM job_items WHERE job_id = ? ORDER BY rowid ASC`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.JobItem, 0)
	for rows.Next() {
		it, err := scanJobItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

func (s *Store) GetLatestJobItemForTrack(trackID string) (*model.JobItem, error) {
	row := s.db.QueryRow(`
SELECT id, job_id, track_id, status, stage, confidence, error_code, error_message, review_reason, raw_log, traces_json, candidates_json, updated_at
FROM job_items WHERE track_id = ? ORDER BY updated_at DESC, rowid DESC LIMIT 1`, trackID)
	it, err := scanJobItem(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return it, err
}

func (s *Store) GetLatestJobItemsMap(trackIDs []string) (map[string]*model.JobItem, error) {
	out := make(map[string]*model.JobItem)
	if len(trackIDs) == 0 {
		return out, nil
	}
	q := `
SELECT j1.id, j1.job_id, j1.track_id, j1.status, j1.stage, j1.confidence, j1.error_code, j1.error_message, j1.review_reason, j1.raw_log, j1.traces_json, j1.candidates_json, j1.updated_at
FROM job_items j1
INNER JOIN (
	SELECT track_id, MAX(rowid) AS max_rid FROM job_items WHERE track_id IN (` + makeInPlaceholders(len(trackIDs)) + `) GROUP BY track_id
) j2 ON j1.rowid = j2.max_rid`
	rows, err := s.db.Query(q, stringsToAny(trackIDs)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		it, err := scanJobItem(rows)
		if err != nil {
			continue
		}
		out[it.TrackID] = it
	}
	return out, nil
}

func scanJobItem(r rowScanner) (*model.JobItem, error) {
	var it model.JobItem
	var tracesJSON, candsJSON string
	err := r.Scan(
		&it.ID, &it.JobID, &it.TrackID, &it.Status, &it.Stage, &it.Confidence,
		&it.ErrorCode, &it.ErrorMessage, &it.ReviewReason, &it.RawLog,
		&tracesJSON, &candsJSON, &it.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tracesJSON), &it.Traces)
	_ = json.Unmarshal([]byte(candsJSON), &it.Candidates)
	if it.Traces == nil {
		it.Traces = []model.SourceTrace{}
	}
	if it.Candidates == nil {
		it.Candidates = []model.Candidate{}
	}
	return &it, nil
}
