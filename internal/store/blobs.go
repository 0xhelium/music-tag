package store

import "strings"

type BlobReferences struct {
	Staged     map[string]bool
	Avatars    map[string]bool
	ActiveUndo map[string]bool
}

// ListBlobReferences returns all blob hashes currently referenced by staged changes,
// cached artist avatars, and active (not yet undone) commit undo logs.
func (s *Store) ListBlobReferences() (BlobReferences, error) {
	refs := BlobReferences{
		Staged:     make(map[string]bool),
		Avatars:    make(map[string]bool),
		ActiveUndo: make(map[string]bool),
	}

	collect := func(query string, dst map[string]bool) error {
		rows, err := s.db.Query(query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err == nil {
				h = strings.TrimSpace(h)
				if h != "" {
					dst[h] = true
				}
			}
		}
		return rows.Err()
	}

	if err := collect(`SELECT DISTINCT cover_temp_blob FROM staged_changes WHERE TRIM(cover_temp_blob) != ''`, refs.Staged); err != nil {
		return refs, err
	}
	if err := collect(`SELECT DISTINCT avatar_blob FROM artists WHERE TRIM(avatar_blob) != ''`, refs.Avatars); err != nil {
		return refs, err
	}
	if err := collect(`
SELECT DISTINCT u.orig_cover_blob
FROM undo_logs u
JOIN commit_batches b ON b.id = u.batch_id
WHERE b.undone = 0 AND TRIM(u.orig_cover_blob) != ''`, refs.ActiveUndo); err != nil {
		return refs, err
	}
	return refs, nil
}

// ClearUndoCoverBlobs clears stored cover blob references from undo_logs when the user
// explicitly chooses to reclaim historical undo cover snapshots.
func (s *Store) ClearUndoCoverBlobs() error {
	_, err := s.db.Exec(`UPDATE undo_logs SET orig_cover_blob = '', had_cover = 0 WHERE orig_cover_blob != ''`)
	return err
}
