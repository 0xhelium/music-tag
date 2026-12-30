package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/tagflow/music-tag/internal/model"
)

func (s *Store) CreateDownloadImport(providerID, source, kind, rawInput, splitMode string, keywords []string) (model.DownloadImport, error) {
	now := time.Now().UTC()
	imp := model.DownloadImport{
		ID:         uuid.NewString(),
		ProviderID: providerID,
		Source:     source,
		Kind:       kind,
		RawInput:   rawInput,
		SplitMode:  splitMode,
		Status:     "resolving",
		Total:      len(keywords),
		CreatedAt:  now,
		UpdatedAt:  now,
		Items:      make([]model.DownloadImportItem, 0, len(keywords)),
	}

	tx, err := s.db.Begin()
	if err != nil {
		return imp, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`
INSERT INTO download_imports(id, provider_id, source, kind, raw_input, split_mode, status, total, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, 'resolving', ?, ?, ?)`,
		imp.ID, imp.ProviderID, imp.Source, imp.Kind, imp.RawInput, imp.SplitMode, imp.Total, imp.CreatedAt, imp.UpdatedAt); err != nil {
		return imp, err
	}

	for i, kw := range keywords {
		it := model.DownloadImportItem{
			ID:         uuid.NewString(),
			ImportID:   imp.ID,
			Ordinal:    i,
			Keyword:    kw,
			Status:     "pending",
			Candidates: []model.DownloadCandidate{},
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if _, err := tx.Exec(`
INSERT INTO download_import_items(id, import_id, ordinal, keyword, status, candidates_json, created_at, updated_at)
VALUES(?, ?, ?, ?, 'pending', '[]', ?, ?)`,
			it.ID, it.ImportID, it.Ordinal, it.Keyword, it.CreatedAt, it.UpdatedAt); err != nil {
			return imp, err
		}
		imp.Items = append(imp.Items, it)
	}

	if err := tx.Commit(); err != nil {
		return imp, err
	}
	return imp, nil
}

func scanDownloadImportRow(row interface{ Scan(...any) error }) (model.DownloadImport, error) {
	var imp model.DownloadImport
	err := row.Scan(
		&imp.ID, &imp.ProviderID, &imp.Source, &imp.Kind, &imp.RawInput, &imp.SplitMode, &imp.Status,
		&imp.Total, &imp.ResolvedCount, &imp.AmbiguousCount, &imp.NotFoundCount, &imp.FailedCount,
		&imp.ErrorMessage, &imp.CreatedAt, &imp.UpdatedAt,
	)
	return imp, err
}

const downloadImportColumns = `id, provider_id, source, kind, raw_input, split_mode, status,
	total, resolved_count, ambiguous_count, not_found_count, failed_count, error_message, created_at, updated_at`

func (s *Store) GetDownloadImport(id string) (*model.DownloadImport, error) {
	row := s.db.QueryRow(`SELECT `+downloadImportColumns+` FROM download_imports WHERE id = ?`, id)
	imp, err := scanDownloadImportRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items, err := s.ListDownloadImportItems(imp.ID)
	if err != nil {
		return nil, err
	}
	imp.Items = items
	return &imp, nil
}

func (s *Store) ListDownloadImports(limit int) ([]model.DownloadImport, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT `+downloadImportColumns+` FROM download_imports ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.DownloadImport, 0, limit)
	for rows.Next() {
		imp, err := scanDownloadImportRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, imp)
	}
	return out, rows.Err()
}

func scanDownloadImportItemRow(row interface{ Scan(...any) error }) (model.DownloadImportItem, error) {
	var it model.DownloadImportItem
	var candJSON, selectedJSON string
	err := row.Scan(
		&it.ID, &it.ImportID, &it.Ordinal, &it.Keyword, &it.Status,
		&candJSON, &selectedJSON, &it.ErrorCode, &it.ErrorMessage, &it.CreatedAt, &it.UpdatedAt,
	)
	if err != nil {
		return it, err
	}
	it.Candidates = []model.DownloadCandidate{}
	if candJSON != "" {
		_ = json.Unmarshal([]byte(candJSON), &it.Candidates)
	}
	if selectedJSON != "" {
		var cand model.DownloadCandidate
		if json.Unmarshal([]byte(selectedJSON), &cand) == nil {
			it.SelectedCandidate = &cand
		}
	}
	return it, nil
}

const downloadImportItemColumns = `id, import_id, ordinal, keyword, status, candidates_json,
	selected_candidate_json, error_code, error_message, created_at, updated_at`

func (s *Store) ListDownloadImportItems(importID string) ([]model.DownloadImportItem, error) {
	rows, err := s.db.Query(`SELECT `+downloadImportItemColumns+` FROM download_import_items WHERE import_id = ? ORDER BY ordinal ASC`, importID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.DownloadImportItem, 0)
	for rows.Next() {
		it, err := scanDownloadImportItemRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) GetDownloadImportItem(id string) (*model.DownloadImportItem, error) {
	row := s.db.QueryRow(`SELECT `+downloadImportItemColumns+` FROM download_import_items WHERE id = ?`, id)
	it, err := scanDownloadImportItemRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (s *Store) UpdateDownloadImportItem(it model.DownloadImportItem) error {
	cands, err := json.Marshal(it.Candidates)
	if err != nil {
		return err
	}
	selected := ""
	if it.SelectedCandidate != nil {
		b, err := json.Marshal(it.SelectedCandidate)
		if err != nil {
			return err
		}
		selected = string(b)
	}
	_, err = s.db.Exec(`
UPDATE download_import_items
SET keyword = ?, status = ?, candidates_json = ?, selected_candidate_json = ?, error_code = ?, error_message = ?, updated_at = ?
WHERE id = ?`,
		it.Keyword, it.Status, string(cands), selected, it.ErrorCode, it.ErrorMessage, time.Now().UTC(), it.ID)
	return err
}

func (s *Store) SetDownloadImportStatus(id, status, errMessage string) error {
	_, err := s.db.Exec(`UPDATE download_imports SET status = ?, error_message = ?, updated_at = ? WHERE id = ?`,
		status, errMessage, time.Now().UTC(), id)
	return err
}

// CancelPendingDownloadImportItems marks remaining pending/resolving items in an import as canceled
// while preserving items that were already resolved or marked ambiguous.
func (s *Store) CancelPendingDownloadImportItems(importID string) error {
	_, err := s.db.Exec(`
UPDATE download_import_items
SET status = 'failed', error_code = 'CANCELED', error_message = '已手动取消解析', updated_at = ?
WHERE import_id = ? AND status IN ('pending', 'resolving')`, time.Now().UTC(), importID)
	return err
}

// RefreshDownloadImportCounts recalculates summary counters from item states.
func (s *Store) RefreshDownloadImportCounts(id string) (model.DownloadImport, error) {
	_, err := s.db.Exec(`
UPDATE download_imports SET
	resolved_count = (SELECT COUNT(*) FROM download_import_items WHERE import_id = download_imports.id AND status = 'resolved'),
	ambiguous_count = (SELECT COUNT(*) FROM download_import_items WHERE import_id = download_imports.id AND status = 'ambiguous'),
	not_found_count = (SELECT COUNT(*) FROM download_import_items WHERE import_id = download_imports.id AND status = 'not_found'),
	failed_count = (SELECT COUNT(*) FROM download_import_items WHERE import_id = download_imports.id AND status = 'failed'),
	updated_at = ?
WHERE id = ?`, time.Now().UTC(), id)
	if err != nil {
		return model.DownloadImport{}, err
	}
	imp, err := s.GetDownloadImport(id)
	if err != nil || imp == nil {
		if err == nil {
			err = fmt.Errorf("download import not found")
		}
		return model.DownloadImport{}, err
	}
	return *imp, nil
}

func (s *Store) FindResolvingDownloadImport() (*model.DownloadImport, error) {
	row := s.db.QueryRow(`SELECT ` + downloadImportColumns + ` FROM download_imports WHERE status = 'resolving' ORDER BY created_at ASC LIMIT 1`)
	imp, err := scanDownloadImportRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items, err := s.ListDownloadImportItems(imp.ID)
	if err != nil {
		return nil, err
	}
	imp.Items = items
	return &imp, nil
}

func scanDownloadJobRow(row interface{ Scan(...any) error }) (model.DownloadJob, error) {
	var j model.DownloadJob
	var fetchCover, fetchLyrics, autoArchive int
	err := row.Scan(
		&j.ID, &j.ImportID, &j.Title, &j.Status, &j.RootID, &j.Template, &j.Quality, &j.ConflictPolicy,
		&fetchCover, &fetchLyrics, &autoArchive,
		&j.Total, &j.DoneCount, &j.FailedCount, &j.SkippedCount, &j.ReviewCount, &j.CreatedAt, &j.UpdatedAt,
	)
	j.FetchCover = fetchCover == 1
	j.FetchLyrics = fetchLyrics == 1
	j.AutoArchive = autoArchive == 1
	return j, err
}

const downloadJobColumns = `id, import_id, title, status, root_id, template, quality, conflict_policy,
	fetch_cover, fetch_lyrics, auto_archive, total, done_count, failed_count, skipped_count, review_count, created_at, updated_at`

func (s *Store) CreateDownloadJob(job model.DownloadJob, items []model.DownloadItem) (model.DownloadJob, error) {
	now := time.Now().UTC()
	if job.ID == "" {
		job.ID = uuid.NewString()
	}
	job.CreatedAt = now
	job.UpdatedAt = now
	if job.Status == "" {
		job.Status = "queued"
	}
	if job.ConflictPolicy != "skip" {
		job.ConflictPolicy = "rename"
	}
	job.Total = len(items)

	tx, err := s.db.Begin()
	if err != nil {
		return job, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`
INSERT INTO download_jobs(id, import_id, title, status, root_id, template, quality, conflict_policy,
	fetch_cover, fetch_lyrics, auto_archive, total, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.ID, job.ImportID, job.Title, job.Status, job.RootID, job.Template, job.Quality, job.ConflictPolicy,
		boolToInt(job.FetchCover), boolToInt(job.FetchLyrics), boolToInt(job.AutoArchive), job.Total, job.CreatedAt, job.UpdatedAt); err != nil {
		return job, err
	}
	job.Items = make([]model.DownloadItem, 0, len(items))
	for i := range items {
		it := items[i]
		if it.ID == "" {
			it.ID = uuid.NewString()
		}
		it.JobID = job.ID
		it.Ordinal = i
		it.CreatedAt = now
		it.UpdatedAt = now
		if it.Status == "" {
			it.Status = "queued"
		}
		if it.Stage == "" {
			it.Stage = "排队等待中"
		}
		artistsJSON, _ := json.Marshal(it.Artists)
		if _, err := tx.Exec(`
INSERT INTO download_items(id, job_id, import_item_id, ordinal, provider_id, source, remote_id, title, artists_json, album,
	pic_id, lyric_id, quality, status, stage, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			it.ID, it.JobID, it.ImportItemID, it.Ordinal, it.ProviderID, it.Source, it.RemoteID, it.Title, string(artistsJSON), it.Album,
			it.PicID, it.LyricID, it.Quality, it.Status, it.Stage, it.CreatedAt, it.UpdatedAt); err != nil {
			return job, err
		}
		job.Items = append(job.Items, it)
	}
	if err := tx.Commit(); err != nil {
		return job, err
	}
	return job, nil
}

func (s *Store) GetDownloadJob(id string) (*model.DownloadJob, error) {
	row := s.db.QueryRow(`SELECT `+downloadJobColumns+` FROM download_jobs WHERE id = ?`, id)
	job, err := scanDownloadJobRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items, err := s.ListDownloadJobItems(job.ID)
	if err != nil {
		return nil, err
	}
	job.Items = items
	return &job, nil
}

func (s *Store) ListDownloadJobs(limit int) ([]model.DownloadJob, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT `+downloadJobColumns+` FROM download_jobs ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.DownloadJob, 0, limit)
	for rows.Next() {
		job, err := scanDownloadJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

func scanDownloadItemRow(row interface{ Scan(...any) error }) (model.DownloadItem, error) {
	var it model.DownloadItem
	var artistsJSON string
	err := row.Scan(
		&it.ID, &it.JobID, &it.ImportItemID, &it.Ordinal, &it.ProviderID, &it.Source, &it.RemoteID,
		&it.Title, &artistsJSON, &it.Album, &it.PicID, &it.LyricID, &it.Quality, &it.ActualBitrate,
		&it.Status, &it.Stage, &it.Progress, &it.BytesDownloaded, &it.BytesTotal,
		&it.LocalTrackID, &it.DownloadPath, &it.TargetPath, &it.CommitBatchID, &it.ErrorCode, &it.ErrorMessage, &it.Warning,
		&it.CreatedAt, &it.UpdatedAt,
	)
	if err != nil {
		return it, err
	}
	it.Artists = []string{}
	if artistsJSON != "" {
		_ = json.Unmarshal([]byte(artistsJSON), &it.Artists)
	}
	return it, nil
}

const downloadItemColumns = `id, job_id, import_item_id, ordinal, provider_id, source, remote_id, title, artists_json,
	album, pic_id, lyric_id, quality, actual_bitrate, status, stage, progress, bytes_downloaded, bytes_total,
	local_track_id, download_path, target_path, commit_batch_id, error_code, error_message, warning, created_at, updated_at`

func (s *Store) ListDownloadJobItems(jobID string) ([]model.DownloadItem, error) {
	rows, err := s.db.Query(`SELECT `+downloadItemColumns+` FROM download_items WHERE job_id = ? ORDER BY ordinal ASC`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.DownloadItem, 0)
	for rows.Next() {
		it, err := scanDownloadItemRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) UpdateDownloadItem(it *model.DownloadItem) error {
	it.UpdatedAt = time.Now().UTC()
	artistsJSON, _ := json.Marshal(it.Artists)
	_, err := s.db.Exec(`
UPDATE download_items SET
	title = ?, artists_json = ?, album = ?, pic_id = ?, lyric_id = ?, quality = ?, actual_bitrate = ?,
	status = ?, stage = ?, progress = ?, bytes_downloaded = ?, bytes_total = ?,
	local_track_id = ?, download_path = ?, target_path = ?, commit_batch_id = ?, error_code = ?, error_message = ?, warning = ?, updated_at = ?
WHERE id = ?`,
		it.Title, string(artistsJSON), it.Album, it.PicID, it.LyricID, it.Quality, it.ActualBitrate,
		it.Status, it.Stage, it.Progress, it.BytesDownloaded, it.BytesTotal,
		it.LocalTrackID, it.DownloadPath, it.TargetPath, it.CommitBatchID, it.ErrorCode, it.ErrorMessage, it.Warning, it.UpdatedAt, it.ID)
	return err
}

// RevertArchivedDownloadItem moves one download record back to pending after its
// library archive was undone. It returns the affected job ID, if any.
func (s *Store) RevertArchivedDownloadItem(batchID, trackID, origPath string) (string, error) {
	var itemID, jobID string
	err := s.db.QueryRow(`SELECT id, job_id FROM download_items WHERE commit_batch_id = ? AND local_track_id = ? LIMIT 1`,
		batchID, trackID).Scan(&itemID, &jobID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	_, err = s.db.Exec(`
UPDATE download_items SET
	status = 'needs_review', stage = '已撤销归档，文件回到下载目录', progress = 100,
	local_track_id = '', download_path = ?, target_path = ?, commit_batch_id = '',
	error_code = '', error_message = '', updated_at = ?
WHERE id = ?`, origPath, origPath, time.Now().UTC(), itemID)
	if err != nil {
		return "", err
	}
	return jobID, nil
}

func (s *Store) SetDownloadJobStatus(jobID, status string) error {
	_, err := s.db.Exec(`UPDATE download_jobs SET status = ?, updated_at = ? WHERE id = ?`, status, time.Now().UTC(), jobID)
	return err
}

// RefreshDownloadJobCounts recalculates summary counters from item states.
func (s *Store) RefreshDownloadJobCounts(jobID string) (model.DownloadJob, error) {
	_, err := s.db.Exec(`
UPDATE download_jobs SET
	done_count = (SELECT COUNT(*) FROM download_items WHERE job_id = download_jobs.id AND status = 'done'),
	failed_count = (SELECT COUNT(*) FROM download_items WHERE job_id = download_jobs.id AND status = 'failed'),
	skipped_count = (SELECT COUNT(*) FROM download_items WHERE job_id = download_jobs.id AND status = 'skipped'),
	review_count = (SELECT COUNT(*) FROM download_items WHERE job_id = download_jobs.id AND status = 'needs_review'),
	updated_at = ?
WHERE id = ?`, time.Now().UTC(), jobID)
	if err != nil {
		return model.DownloadJob{}, err
	}
	job, err := s.GetDownloadJob(jobID)
	if err != nil || job == nil {
		if err == nil {
			err = fmt.Errorf("download job not found")
		}
		return model.DownloadJob{}, err
	}
	return *job, nil
}

func (s *Store) FindNextDownloadJob() (*model.DownloadJob, error) {
	row := s.db.QueryRow(`SELECT ` + downloadJobColumns + ` FROM download_jobs WHERE status IN ('queued', 'running') ORDER BY created_at ASC LIMIT 1`)
	job, err := scanDownloadJobRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items, err := s.ListDownloadJobItems(job.ID)
	if err != nil {
		return nil, err
	}
	job.Items = items
	return &job, nil
}

func (s *Store) CancelQueuedDownloadItems(jobID string) error {
	_, err := s.db.Exec(`UPDATE download_items SET status = 'cancelled', stage = '已取消', updated_at = ? WHERE job_id = ? AND status = 'queued'`,
		time.Now().UTC(), jobID)
	return err
}

func (s *Store) RetryFailedDownloadItems(jobID string) (int, error) {
	res, err := s.db.Exec(`UPDATE download_items SET status = 'queued', stage = '排队等待中', progress = 0, error_code = '', error_message = '', updated_at = ?
WHERE job_id = ? AND status = 'failed'`, time.Now().UTC(), jobID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) ActiveDownloadItemExists(providerID, source, remoteID, importItemID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`
SELECT COUNT(*) FROM download_items di
JOIN download_jobs dj ON dj.id = di.job_id
WHERE dj.status IN ('queued', 'running', 'paused')
  AND ((di.import_item_id != '' AND di.import_item_id = ?)
    OR (di.provider_id = ? AND di.source = ? AND di.remote_id = ?))`,
		importItemID, providerID, source, remoteID).Scan(&n)
	return n > 0, err
}

// LatestCommitBatchForTrack returns the newest commit batch that touched a track.
func (s *Store) LatestCommitBatchForTrack(trackID string) (string, error) {
	var batchID string
	err := s.db.QueryRow(`SELECT batch_id FROM undo_logs WHERE track_id = ? ORDER BY created_at DESC LIMIT 1`, trackID).Scan(&batchID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return batchID, err
}

// RecoverDownloadState makes interrupted background work runnable again after a restart.
func (s *Store) RecoverDownloadState() error {
	now := time.Now().UTC()
	if _, err := s.db.Exec(`UPDATE download_jobs SET status = 'queued', updated_at = ? WHERE status = 'running'`, now); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE download_items SET status = 'queued', stage = '排队等待中', progress = 0, updated_at = ? WHERE status = 'running'`, now); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE download_import_items SET status = 'pending', updated_at = ? WHERE status = 'resolving'`, now); err != nil {
		return err
	}
	return nil
}
