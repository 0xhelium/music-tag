package store

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/tagflow/music-tag/internal/model"
)

func (s *Store) UpsertStagedChange(sc model.StagedChange) error {
	if sc.AcceptedFields == nil {
		sc.AcceptedFields = model.FieldAcceptance{
			"title":        true,
			"artist":       true,
			"album":        true,
			"album_artist": true,
			"year":         true,
			"track_number": true,
			"disc_number":  true,
			"genre":        true,
			"lyrics":       true,
			"cover":        true,
		}
	}
	sc.UpdatedAt = time.Now().UTC()
	propJSON, err := json.Marshal(sc.Proposed)
	if err != nil {
		return err
	}
	accJSON, err := json.Marshal(sc.AcceptedFields)
	if err != nil {
		return err
	}

	_, err = s.db.Exec(`
INSERT INTO staged_changes(track_id, source, confidence, proposed_json, accepted_json, cover_temp_blob, target_file_name, target_rel_path, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(track_id) DO UPDATE SET
	source = excluded.source,
	confidence = excluded.confidence,
	proposed_json = excluded.proposed_json,
	accepted_json = excluded.accepted_json,
	cover_temp_blob = excluded.cover_temp_blob,
	target_file_name = excluded.target_file_name,
	target_rel_path = excluded.target_rel_path,
	updated_at = excluded.updated_at`,
		sc.TrackID, sc.Source, sc.Confidence, string(propJSON), string(accJSON), sc.CoverTempBlob, sc.TargetFileName, sc.TargetRelPath, sc.UpdatedAt)
	return err
}

func (s *Store) GetStagedChange(trackID string) (*model.StagedChange, error) {
	var sc model.StagedChange
	var propJSON, accJSON string
	err := s.db.QueryRow(`
SELECT track_id, source, confidence, proposed_json, accepted_json, cover_temp_blob, target_file_name, target_rel_path, updated_at
FROM staged_changes WHERE track_id = ?`, trackID).
		Scan(&sc.TrackID, &sc.Source, &sc.Confidence, &propJSON, &accJSON, &sc.CoverTempBlob, &sc.TargetFileName, &sc.TargetRelPath, &sc.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(propJSON), &sc.Proposed)
	_ = json.Unmarshal([]byte(accJSON), &sc.AcceptedFields)
	return &sc, nil
}

func (s *Store) GetStagedChangesMap(trackIDs []string) (map[string]*model.StagedChange, error) {
	out := make(map[string]*model.StagedChange)
	if len(trackIDs) == 0 {
		return out, nil
	}
	q := `SELECT track_id, source, confidence, proposed_json, accepted_json, cover_temp_blob, target_file_name, target_rel_path, updated_at
FROM staged_changes WHERE track_id IN (` + makeInPlaceholders(len(trackIDs)) + `)`
	rows, err := s.db.Query(q, stringsToAny(trackIDs)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var sc model.StagedChange
		var propJSON, accJSON string
		if err := rows.Scan(&sc.TrackID, &sc.Source, &sc.Confidence, &propJSON, &accJSON, &sc.CoverTempBlob, &sc.TargetFileName, &sc.TargetRelPath, &sc.UpdatedAt); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(propJSON), &sc.Proposed)
		_ = json.Unmarshal([]byte(accJSON), &sc.AcceptedFields)
		c := sc
		out[c.TrackID] = &c
	}
	return out, nil
}

func (s *Store) ListAllStagedChanges() ([]model.StagedChange, error) {
	rows, err := s.db.Query(`
SELECT track_id, source, confidence, proposed_json, accepted_json, cover_temp_blob, target_file_name, target_rel_path, updated_at
FROM staged_changes ORDER BY updated_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.StagedChange, 0)
	for rows.Next() {
		var sc model.StagedChange
		var propJSON, accJSON string
		if err := rows.Scan(&sc.TrackID, &sc.Source, &sc.Confidence, &propJSON, &accJSON, &sc.CoverTempBlob, &sc.TargetFileName, &sc.TargetRelPath, &sc.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(propJSON), &sc.Proposed)
		_ = json.Unmarshal([]byte(accJSON), &sc.AcceptedFields)
		out = append(out, sc)
	}
	return out, rows.Err()
}

func (s *Store) DeleteStagedChange(trackID string) error {
	_, err := s.db.Exec(`DELETE FROM staged_changes WHERE track_id = ?`, trackID)
	return err
}

func (s *Store) CreateCommitBatch(summary string, trackCount int) (model.CommitBatch, error) {
	b := model.CommitBatch{
		ID:         uuid.NewString(),
		Summary:    summary,
		TrackCount: trackCount,
		Undone:     false,
		CreatedAt:  time.Now().UTC(),
	}
	_, err := s.db.Exec(`INSERT INTO commit_batches(id, summary, track_count, undone, created_at) VALUES(?, ?, ?, 0, ?)`,
		b.ID, b.Summary, b.TrackCount, b.CreatedAt)
	return b, err
}

func (s *Store) AddUndoEntry(u model.UndoEntry) error {
	if u.ID == "" {
		u.ID = uuid.NewString()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	origJSON, err := json.Marshal(u.OrigTags)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO undo_logs(id, batch_id, track_id, orig_path, new_path, orig_tags_json, orig_cover_blob, orig_cover_mime, had_cover, created_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.BatchID, u.TrackID, u.OrigPath, u.NewPath, string(origJSON), u.OrigCoverBlob, u.OrigCoverMime, boolToInt(u.HadCover), u.CreatedAt)
	return err
}

func (s *Store) ListCommitBatches(limit int) ([]model.CommitBatch, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id, summary, track_count, undone, created_at FROM commit_batches ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.CommitBatch, 0)
	for rows.Next() {
		var b model.CommitBatch
		var undone int
		if err := rows.Scan(&b.ID, &b.Summary, &b.TrackCount, &undone, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.Undone = undone == 1
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) GetUndoEntriesForBatch(batchID string) ([]model.UndoEntry, error) {
	rows, err := s.db.Query(`
SELECT id, batch_id, track_id, orig_path, new_path, orig_tags_json, orig_cover_blob, orig_cover_mime, had_cover, created_at
FROM undo_logs WHERE batch_id = ? ORDER BY created_at DESC`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.UndoEntry, 0)
	for rows.Next() {
		var u model.UndoEntry
		var origJSON string
		var hadCover int
		if err := rows.Scan(&u.ID, &u.BatchID, &u.TrackID, &u.OrigPath, &u.NewPath, &origJSON, &u.OrigCoverBlob, &u.OrigCoverMime, &hadCover, &u.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(origJSON), &u.OrigTags)
		u.HadCover = hadCover == 1
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) MarkCommitBatchUndone(batchID string) error {
	_, err := s.db.Exec(`UPDATE commit_batches SET undone = 1 WHERE id = ?`, batchID)
	return err
}
