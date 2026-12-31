package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/tagger"
)

func (s *Store) ListRoots() ([]model.LibraryRoot, error) {
	rows, err := s.db.Query(`SELECT id, path, name, created_at FROM library_roots ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]model.LibraryRoot, 0)
	for rows.Next() {
		var r model.LibraryRoot
		if err := rows.Scan(&r.ID, &r.Path, &r.Name, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) AddRoot(dirPath, name string) (model.LibraryRoot, error) {
	cleanPath, err := filepath.Abs(dirPath)
	if err != nil {
		return model.LibraryRoot{}, err
	}
	cleanPath = filepath.Clean(cleanPath)
	if name == "" {
		name = filepath.Base(cleanPath)
	}

	// Return existing if already registered
	var existing model.LibraryRoot
	err = s.db.QueryRow(`SELECT id, path, name, created_at FROM library_roots WHERE path = ?`, cleanPath).
		Scan(&existing.ID, &existing.Path, &existing.Name, &existing.CreatedAt)
	if err == nil {
		return existing, nil
	}
	if err != sql.ErrNoRows {
		return model.LibraryRoot{}, err
	}

	root := model.LibraryRoot{
		ID:        uuid.NewString(),
		Path:      cleanPath,
		Name:      name,
		CreatedAt: time.Now().UTC(),
	}
	_, err = s.db.Exec(`INSERT INTO library_roots(id, path, name, created_at) VALUES(?, ?, ?, ?)`,
		root.ID, root.Path, root.Name, root.CreatedAt)
	return root, err
}

func (s *Store) DeleteRoot(rootID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM tracks_fts WHERE track_id IN (SELECT id FROM tracks WHERE root_id = ?)`, rootID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tracks WHERE root_id = ?`, rootID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM library_roots WHERE id = ?`, rootID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetTrackByPath(filePath string) (*model.Track, error) {
	row := s.db.QueryRow(trackSelectColumns+` WHERE file_path = ?`, filePath)
	t, err := scanTrackRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return t, err
}

func (s *Store) GetTrack(id string) (*model.Track, error) {
	row := s.db.QueryRow(trackSelectColumns+` WHERE id = ?`, id)
	t, err := scanTrackRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if st, err := s.GetStagedChange(id); err == nil && st != nil {
		st.HasProposedLyrics = strings.TrimSpace(st.Proposed.Lyrics) != ""
		t.Staged = st
	}
	if ji, err := s.GetLatestJobItemForTrack(id); err == nil {
		t.LatestJob = ji
	}
	return t, nil
}

func (s *Store) UpsertTrack(t *model.Track) error {
	now := time.Now().UTC()
	if t.ID == "" {
		t.ID = uuid.NewString()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	if t.Status == "" {
		t.Status = "idle"
	}
	if t.StageText == "" {
		t.StageText = "未处理"
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
INSERT INTO tracks (
	id, root_id, file_path, file_name, dir_name, file_size, mod_time,
	format, duration_ms, bitrate, sample_rate, bit_depth,
	title, artist, album, album_artist, year, track_number, disc_number, genre,
	has_lyrics, lyrics, has_cover, cover_width, cover_height, cover_bytes, cover_mime,
	status, stage_text, last_error_code, last_error_msg, confidence, is_inbox,
	filename_mismatch, mismatch_detail,
	created_at, updated_at
) VALUES (
	?, ?, ?, ?, ?, ?, ?,
	?, ?, ?, ?, ?,
	?, ?, ?, ?, ?, ?, ?, ?,
	?, ?, ?, ?, ?, ?, ?,
	?, ?, ?, ?, ?, ?,
	?, ?,
	?, ?
)
ON CONFLICT(file_path) DO UPDATE SET
	file_name = excluded.file_name,
	dir_name = excluded.dir_name,
	file_size = excluded.file_size,
	mod_time = excluded.mod_time,
	format = excluded.format,
	duration_ms = excluded.duration_ms,
	bitrate = excluded.bitrate,
	sample_rate = excluded.sample_rate,
	bit_depth = excluded.bit_depth,
	title = excluded.title,
	artist = excluded.artist,
	album = excluded.album,
	album_artist = excluded.album_artist,
	year = excluded.year,
	track_number = excluded.track_number,
	disc_number = excluded.disc_number,
	genre = excluded.genre,
	has_lyrics = excluded.has_lyrics,
	lyrics = excluded.lyrics,
	has_cover = excluded.has_cover,
	cover_width = excluded.cover_width,
	cover_height = excluded.cover_height,
	cover_bytes = excluded.cover_bytes,
	cover_mime = excluded.cover_mime,
	filename_mismatch = excluded.filename_mismatch,
	mismatch_detail = excluded.mismatch_detail,
	updated_at = excluded.updated_at
`,
		t.ID, t.RootID, t.FilePath, t.FileName, t.DirName, t.FileSize, t.ModTime,
		t.Format, t.DurationMs, t.BitRate, t.SampleRate, t.BitDepth,
		t.Title, t.Artist, t.Album, t.AlbumArtist, t.Year, t.TrackNumber, t.DiscNumber, t.Genre,
		boolToInt(t.HasLyrics), t.Lyrics, boolToInt(t.HasCover), t.CoverWidth, t.CoverHeight, t.CoverBytes, t.CoverMime,
		t.Status, t.StageText, t.LastErrorCode, t.LastErrorMsg, t.Confidence, boolToInt(t.IsInbox),
		boolToInt(t.FilenameMismatch), t.MismatchDetail,
		t.CreatedAt, t.UpdatedAt,
	)
	if err != nil {
		return err
	}

	// Look up actual ID in case of file_path conflict
	var actualID string
	if err := tx.QueryRow(`SELECT id FROM tracks WHERE file_path = ?`, t.FilePath).Scan(&actualID); err != nil {
		return err
	}
	t.ID = actualID

	if _, err := tx.Exec(`DELETE FROM tracks_fts WHERE track_id = ?`, actualID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO tracks_fts(track_id, file_name, title, artist, album, album_artist, genre) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		actualID, t.FileName, t.Title, t.Artist, t.Album, t.AlbumArtist, t.Genre); err != nil {
		return err
	}

	return tx.Commit()
}

func (s *Store) UpdateTrackStatus(trackID, status, stageText, errCode, errMsg string, confidence int) error {
	_, err := s.db.Exec(`
UPDATE tracks
SET status = ?, stage_text = ?, last_error_code = ?, last_error_msg = ?, confidence = ?, updated_at = ?
WHERE id = ?`,
		status, stageText, errCode, errMsg, confidence, time.Now().UTC(), trackID)
	return err
}

func (s *Store) UpdateTrackAfterCommit(t *model.Track) error {
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
UPDATE tracks SET
	file_path = ?, file_name = ?, dir_name = ?, file_size = ?, mod_time = ?,
	title = ?, artist = ?, album = ?, album_artist = ?, year = ?,
	track_number = ?, disc_number = ?, genre = ?,
	has_lyrics = ?, lyrics = ?,
	has_cover = ?, cover_width = ?, cover_height = ?, cover_bytes = ?, cover_mime = ?,
	status = ?, stage_text = ?, last_error_code = '', last_error_msg = '', is_inbox = ?,
	filename_mismatch = ?, mismatch_detail = ?, updated_at = ?
WHERE id = ?`,
		t.FilePath, t.FileName, t.DirName, t.FileSize, t.ModTime,
		t.Title, t.Artist, t.Album, t.AlbumArtist, t.Year,
		t.TrackNumber, t.DiscNumber, t.Genre,
		boolToInt(t.HasLyrics), t.Lyrics,
		boolToInt(t.HasCover), t.CoverWidth, t.CoverHeight, t.CoverBytes, t.CoverMime,
		t.Status, t.StageText, boolToInt(t.IsInbox),
		boolToInt(t.FilenameMismatch), t.MismatchDetail, now,
		t.ID,
	)
	if err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM tracks_fts WHERE track_id = ?`, t.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO tracks_fts(track_id, file_name, title, artist, album, album_artist, genre) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.FileName, t.Title, t.Artist, t.Album, t.AlbumArtist, t.Genre); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteTrack(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM tracks_fts WHERE track_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tracks WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) PruneMissingTracksForRoot(rootID string, seenPaths map[string]struct{}) (int, error) {
	rows, err := s.db.Query(`SELECT id, file_path FROM tracks WHERE root_id = ?`, rootID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var toDelete []string
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err != nil {
			return 0, err
		}
		if _, ok := seenPaths[p]; !ok {
			toDelete = append(toDelete, id)
		}
	}
	if len(toDelete) == 0 {
		return 0, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, id := range toDelete {
		_, _ = tx.Exec(`DELETE FROM tracks_fts WHERE track_id = ?`, id)
		_, _ = tx.Exec(`DELETE FROM tracks WHERE id = ?`, id)
	}
	return len(toDelete), tx.Commit()
}

type TrackFilter struct {
	View      string // all | inbox | staged | review | failed | missing_cover | missing_lyrics | low_res_cover
	RootID    string
	Dir       string
	DirPrefix string
	Album     string // exact album name, or "__EMPTY__" for untagged album
	Artist    string // exact artist name, or "__EMPTY__" for untagged artist
	Query     string
	Limit     int
	Offset    int
	Slim      bool // omit large lyrics & raw_log blobs for fast paginated list responses
}

func (s *Store) ListTracks(f TrackFilter) ([]model.Track, int, error) {
	var where []string
	var args []any

	if f.RootID != "" {
		where = append(where, "root_id = ?")
		args = append(args, f.RootID)
	}
	if f.Dir != "" {
		where = append(where, "dir_name = ?")
		args = append(args, f.Dir)
	}
	if f.DirPrefix != "" {
		where = append(where, "(dir_name = ? OR dir_name LIKE ?)")
		args = append(args, f.DirPrefix, f.DirPrefix+"/%")
	}
	if f.Album != "" {
		if f.Album == "__EMPTY__" {
			where = append(where, "TRIM(album) = ''")
		} else {
			where = append(where, "album = ?")
			args = append(args, f.Album)
		}
	}
	if f.Artist != "" {
		if f.Artist == "__EMPTY__" {
			where = append(where, "TRIM(artist) = ''")
		} else {
			matchIDs, mErr := s.findTrackIDsByArtist(f.Artist)
			if mErr != nil {
				return nil, 0, mErr
			}
			if len(matchIDs) == 0 {
				return make([]model.Track, 0), 0, nil
			}
			ph := make([]string, len(matchIDs))
			for i, id := range matchIDs {
				ph[i] = "?"
				args = append(args, id)
			}
			where = append(where, "id IN ("+strings.Join(ph, ",")+")")
		}
	}

	switch f.View {
	case "inbox":
		where = append(where, "is_inbox = 1 AND status = 'idle'")
	case "staged":
		where = append(where, "status = 'staged'")
	case "review":
		where = append(where, "status = 'review'")
	case "failed":
		where = append(where, "status = 'failed'")
	case "mismatch":
		where = append(where, "filename_mismatch = 1")
	case "missing_cover":
		where = append(where, missingCoverSQL)
	case "low_res_cover":
		minPx := s.lowResCoverThreshold()
		where = append(where, lowResCoverSQL)
		args = append(args, minPx, minPx)
	case "missing_lyrics":
		where = append(where, missingLyricsSQL)
	}

	// Structured query tokens like artist:周杰伦 missing:lyrics + free text
	if q := strings.TrimSpace(f.Query); q != "" {
		tokens := strings.Fields(q)
		for _, tok := range tokens {
			low := strings.ToLower(tok)
			switch {
			case strings.HasPrefix(low, "artist:"):
				v := "%" + tok[len("artist:"):] + "%"
				where = append(where, "(artist LIKE ? OR album_artist LIKE ?)")
				args = append(args, v, v)
			case strings.HasPrefix(low, "album:"):
				v := "%" + tok[len("album:"):] + "%"
				where = append(where, "album LIKE ?")
				args = append(args, v)
			case strings.HasPrefix(low, "title:"):
				v := "%" + tok[len("title:"):] + "%"
				where = append(where, "title LIKE ?")
				args = append(args, v)
			case low == "missing:lyrics":
				where = append(where, missingLyricsSQL)
			case low == "missing:cover":
				where = append(where, missingCoverSQL)
			case strings.HasPrefix(low, "status:"):
				where = append(where, "status = ?")
				args = append(args, tok[len("status:"):])
			default:
				like := "%" + tok + "%"
				where = append(where, "(title LIKE ? OR artist LIKE ? OR album LIKE ? OR file_name LIKE ? OR dir_name LIKE ?)")
				args = append(args, like, like, like, like, like)
			}
		}
	}

	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tracks`+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	selectCols := trackSelectColumns
	if f.Slim {
		selectCols = trackSelectColumnsSlim
	}
	query := selectCols + clause + ` ORDER BY dir_name ASC, CAST(track_number AS INTEGER) ASC, file_name ASC LIMIT ? OFFSET ?`
	qArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.Query(query, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	tracks := make([]model.Track, 0)
	ids := make([]string, 0)
	for rows.Next() {
		t, err := scanTrackRow(rows)
		if err != nil {
			return nil, 0, err
		}
		tracks = append(tracks, *t)
		ids = append(ids, t.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	if len(ids) > 0 {
		stagedMap, _ := s.GetStagedChangesMap(ids)
		jobMap, _ := s.GetLatestJobItemsMap(ids)
		for i := range tracks {
			if st, ok := stagedMap[tracks[i].ID]; ok {
				st.HasProposedLyrics = strings.TrimSpace(st.Proposed.Lyrics) != ""
				if f.Slim {
					st.Proposed.Lyrics = ""
				}
				tracks[i].Staged = st
			}
			if ji, ok := jobMap[tracks[i].ID]; ok {
				if f.Slim {
					ji.RawLog = ""
					for ci := range ji.Candidates {
						ji.Candidates[ci].Tags.Lyrics = ""
					}
				}
				tracks[i].LatestJob = ji
			}
		}
	}

	return tracks, total, nil
}

// Shared SQL predicates so sidebar counts (GetStats) and track list (ListTracks) always match 100%,
// and tracks whose cover/lyrics are already resolved in staged_changes are no longer counted as missing/low-res.
const (
	hasStagedCoverSQL  = `EXISTS (SELECT 1 FROM staged_changes sc WHERE sc.track_id = tracks.id AND sc.cover_temp_blob != '')`
	hasStagedLyricsSQL = `EXISTS (SELECT 1 FROM staged_changes sc WHERE sc.track_id = tracks.id AND TRIM(COALESCE(json_extract(sc.proposed_json, '$.lyrics'), '')) != '')`

	missingCoverSQL  = `(has_cover = 0 AND NOT ` + hasStagedCoverSQL + `)`
	lowResCoverSQL   = `(has_cover = 1 AND ((cover_width > 0 AND cover_width < ?) OR (cover_height > 0 AND cover_height < ?)) AND NOT ` + hasStagedCoverSQL + `)`
	missingLyricsSQL = `(has_lyrics = 0 AND NOT ` + hasStagedLyricsSQL + `)`
)

func (s *Store) lowResCoverThreshold() int {
	if cfg, err := s.GetSettings(); err == nil && cfg.MinCoverSize > 0 {
		return cfg.MinCoverSize
	}
	return 600
}

func (s *Store) GetStats() (model.LibraryStats, error) {
	var st model.LibraryStats
	minPx := s.lowResCoverThreshold()
	err := s.db.QueryRow(`
SELECT
	COUNT(*),
	COALESCE(SUM(CASE WHEN is_inbox = 1 AND status = 'idle' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN status = 'staged' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN status = 'review' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN filename_mismatch = 1 THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN `+missingCoverSQL+` THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN `+missingLyricsSQL+` THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN `+lowResCoverSQL+` THEN 1 ELSE 0 END), 0)
FROM tracks`, minPx, minPx).Scan(
		&st.Total, &st.Inbox, &st.Staged, &st.Review, &st.Failed, &st.Mismatch,
		&st.MissingCover, &st.MissingLyrics, &st.LowResCover,
	)
	return st, err
}

func (s *Store) ListDirectories() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT dir_name FROM tracks ORDER BY dir_name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetFacets() (model.LibraryFacets, error) {
	res := model.LibraryFacets{
		Dirs:    make([]model.DirFacet, 0),
		Albums:  make([]model.AlbumFacet, 0),
		Artists: make([]model.ArtistFacet, 0),
	}

	// 1. Directory facets
	dirRows, err := s.db.Query(`
SELECT dir_name, COUNT(*), COALESCE(SUM(CASE WHEN status = 'staged' THEN 1 ELSE 0 END), 0)
FROM tracks
GROUP BY dir_name
ORDER BY dir_name ASC`)
	if err != nil {
		return res, err
	}
	for dirRows.Next() {
		var d model.DirFacet
		if err := dirRows.Scan(&d.Path, &d.TrackCount, &d.StagedCount); err == nil {
			res.Dirs = append(res.Dirs, d)
		}
	}
	dirRows.Close()

	// 2. Album facets
	albRows, err := s.db.Query(`
SELECT
	album,
	COALESCE(MAX(CASE WHEN album_artist != '' THEN album_artist ELSE artist END), ''),
	COALESCE(MAX(year), ''),
	COUNT(*),
	COALESCE(SUM(CASE WHEN status = 'staged' THEN 1 ELSE 0 END), 0),
	COALESCE(MAX(CASE WHEN has_cover = 1 THEN id ELSE '' END), ''),
	MIN(id),
	MAX(has_cover)
FROM tracks
GROUP BY album
ORDER BY CASE WHEN TRIM(album) = '' THEN 1 ELSE 0 END, album COLLATE NOCASE ASC`)
	if err != nil {
		return res, err
	}
	for albRows.Next() {
		var a model.AlbumFacet
		var coverTrackID, fallbackID string
		var hasCover int
		if err := albRows.Scan(&a.Album, &a.AlbumArtist, &a.Year, &a.TrackCount, &a.StagedCount, &coverTrackID, &fallbackID, &hasCover); err == nil {
			a.HasCover = hasCover == 1
			if coverTrackID != "" {
				a.SampleTrackID = coverTrackID
			} else {
				a.SampleTrackID = fallbackID
			}
			res.Albums = append(res.Albums, a)
		}
	}
	albRows.Close()

	// 3. Artist facets: split multi-artist strings into individual solo artists (Navidrome-style)
	// and join with cached artist avatars.
	type avatarInfo struct {
		blob     string
		source   string
		exported string
	}
	avatarMap := make(map[string]avatarInfo)
	if avRows, avErr := s.db.Query(`SELECT name, COALESCE(avatar_blob, ''), COALESCE(source, ''), COALESCE(exported_path, '') FROM artists`); avErr == nil {
		for avRows.Next() {
			var n string
			var info avatarInfo
			if err := avRows.Scan(&n, &info.blob, &info.source, &info.exported); err == nil && strings.TrimSpace(n) != "" {
				avatarMap[strings.ToLower(strings.TrimSpace(n))] = info
			}
		}
		avRows.Close()
	}

	artRows, err := s.db.Query(`SELECT artist, album, status FROM tracks`)
	if err != nil {
		return res, err
	}
	type artistAgg struct {
		name        string
		trackCount  int
		stagedCount int
		albums      map[string]struct{}
	}
	aggMap := make(map[string]*artistAgg)
	for artRows.Next() {
		var rawArtist, album, status string
		if err := artRows.Scan(&rawArtist, &album, &status); err != nil {
			continue
		}
		parts := tagger.SplitArtists(rawArtist)
		if len(parts) == 0 {
			parts = []string{""}
		}
		alb := strings.TrimSpace(album)
		isStaged := status == "staged"
		for _, p := range parts {
			key := strings.ToLower(p)
			agg, ok := aggMap[key]
			if !ok {
				agg = &artistAgg{name: p, albums: make(map[string]struct{})}
				aggMap[key] = agg
			}
			agg.trackCount++
			if isStaged {
				agg.stagedCount++
			}
			if alb != "" {
				agg.albums[alb] = struct{}{}
			}
		}
	}
	artRows.Close()

	for key, agg := range aggMap {
		av := avatarMap[key]
		res.Artists = append(res.Artists, model.ArtistFacet{
			Artist:       agg.name,
			TrackCount:   agg.trackCount,
			AlbumCount:   len(agg.albums),
			StagedCount:  agg.stagedCount,
			HasAvatar:    av.blob != "",
			AvatarBlob:   av.blob,
			AvatarSource: av.source,
			ExportedPath: av.exported,
		})
	}
	sort.Slice(res.Artists, func(i, j int) bool {
		if (res.Artists[i].Artist == "") != (res.Artists[j].Artist == "") {
			return res.Artists[i].Artist != ""
		}
		if res.Artists[i].TrackCount != res.Artists[j].TrackCount {
			return res.Artists[i].TrackCount > res.Artists[j].TrackCount
		}
		return strings.ToLower(res.Artists[i].Artist) < strings.ToLower(res.Artists[j].Artist)
	})

	return res, nil
}

func (s *Store) GetSiblingTracks(dirName string) ([]model.Track, error) {
	rows, err := s.db.Query(trackSelectColumns+` WHERE dir_name = ? ORDER BY CAST(track_number AS INTEGER) ASC, file_name ASC`, dirName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Track, 0)
	for rows.Next() {
		t, err := scanTrackRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

const trackSelectColumns = `
SELECT
	id, root_id, file_path, file_name, dir_name, file_size, mod_time,
	format, duration_ms, bitrate, sample_rate, bit_depth,
	title, artist, album, album_artist, year, track_number, disc_number, genre,
	has_lyrics, lyrics, has_cover, cover_width, cover_height, cover_bytes, cover_mime,
	status, stage_text, last_error_code, last_error_msg, confidence, is_inbox,
	filename_mismatch, mismatch_detail,
	created_at, updated_at
FROM tracks`

// trackSelectColumnsSlim skips reading the potentially huge lyrics TEXT column for paginated list queries.
const trackSelectColumnsSlim = `
SELECT
	id, root_id, file_path, file_name, dir_name, file_size, mod_time,
	format, duration_ms, bitrate, sample_rate, bit_depth,
	title, artist, album, album_artist, year, track_number, disc_number, genre,
	has_lyrics, '', has_cover, cover_width, cover_height, cover_bytes, cover_mime,
	status, stage_text, last_error_code, last_error_msg, confidence, is_inbox,
	filename_mismatch, mismatch_detail,
	created_at, updated_at
FROM tracks`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTrackRow(r rowScanner) (*model.Track, error) {
	var t model.Track
	var hasLyrics, hasCover, isInbox, fnMismatch int
	err := r.Scan(
		&t.ID, &t.RootID, &t.FilePath, &t.FileName, &t.DirName, &t.FileSize, &t.ModTime,
		&t.Format, &t.DurationMs, &t.BitRate, &t.SampleRate, &t.BitDepth,
		&t.Title, &t.Artist, &t.Album, &t.AlbumArtist, &t.Year, &t.TrackNumber, &t.DiscNumber, &t.Genre,
		&hasLyrics, &t.Lyrics, &hasCover, &t.CoverWidth, &t.CoverHeight, &t.CoverBytes, &t.CoverMime,
		&t.Status, &t.StageText, &t.LastErrorCode, &t.LastErrorMsg, &t.Confidence, &isInbox,
		&fnMismatch, &t.MismatchDetail,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	t.HasLyrics = hasLyrics == 1
	t.HasCover = hasCover == 1
	t.IsInbox = isInbox == 1
	t.FilenameMismatch = fnMismatch == 1
	return &t, nil
}

func (s *Store) UpdateTrackMismatch(trackID string, mismatch bool, detail string) error {
	_, err := s.db.Exec(`UPDATE tracks SET filename_mismatch = ?, mismatch_detail = ? WHERE id = ?`,
		boolToInt(mismatch), detail, trackID)
	return err
}

func (s *Store) ListAllTrackBasics() ([]model.Track, error) {
	rows, err := s.db.Query(`SELECT id, file_name, title, artist FROM tracks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Track, 0)
	for rows.Next() {
		var t model.Track
		if err := rows.Scan(&t.ID, &t.FileName, &t.Title, &t.Artist); err == nil {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

// ListAllTrackMatchSummaries loads lightweight track metadata used for fast library duplicate matching.
func (s *Store) ListAllTrackMatchSummaries() ([]model.Track, error) {
	rows, err := s.db.Query(`SELECT id, file_name, title, artist, album, format, bitrate FROM tracks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Track, 0)
	for rows.Next() {
		var t model.Track
		if err := rows.Scan(&t.ID, &t.FileName, &t.Title, &t.Artist, &t.Album, &t.Format, &t.BitRate); err == nil {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

// MarkTracksInbox marks specific tracks (or all idle inbox tracks when trackIDs is empty and isInbox is false)
// as processed/unprocessed without touching files on disk.
func (s *Store) MarkTracksInbox(trackIDs []string, isInbox bool) (int, error) {
	now := time.Now().UTC()
	val := boolToInt(isInbox)
	if len(trackIDs) == 0 {
		if isInbox {
			return 0, nil
		}
		res, err := s.db.Exec(`UPDATE tracks SET is_inbox = 0, updated_at = ? WHERE is_inbox = 1 AND status = 'idle'`, now)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		return int(n), nil
	}
	ph := make([]string, len(trackIDs))
	args := make([]any, 0, len(trackIDs)+2)
	args = append(args, val, now)
	for i, id := range trackIDs {
		ph[i] = "?"
		args = append(args, id)
	}
	res, err := s.db.Exec(`UPDATE tracks SET is_inbox = ?, updated_at = ? WHERE id IN (`+strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func makeInPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

func stringsToAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func (s *Store) IsPathInsideAnyRoot(p string) (bool, error) {
	roots, err := s.ListRoots()
	if err != nil {
		return false, err
	}
	absTarget, err := filepath.Abs(p)
	if err != nil {
		return false, err
	}
	absTarget = filepath.Clean(absTarget)
	for _, r := range roots {
		rel, err := filepath.Rel(r.Path, absTarget)
		if err == nil && !strings.HasPrefix(rel, "..") && rel != ".." {
			return true, nil
		}
	}
	return false, fmt.Errorf("path %s is outside configured library roots", absTarget)
}
