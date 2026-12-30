package store

import (
	"database/sql"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/tagger"
)

func artistMatchesTarget(raw, target string) bool {
	raw = strings.TrimSpace(raw)
	target = strings.TrimSpace(target)
	if raw == "" || target == "" {
		return false
	}
	if strings.EqualFold(raw, target) {
		return true
	}
	for _, p := range tagger.SplitArtists(raw) {
		if strings.EqualFold(p, target) {
			return true
		}
	}
	return false
}

// findTrackIDsByArtist returns IDs of tracks whose artist or album_artist matches target
// either directly or as one of the individual artists inside a multi-artist tag.
func (s *Store) findTrackIDsByArtist(target string) ([]string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, nil
	}
	like := "%" + strings.ToLower(target) + "%"
	rows, err := s.db.Query(`
SELECT id, artist, album_artist
FROM tracks
WHERE LOWER(artist) LIKE ? OR LOWER(album_artist) LIKE ?`, like, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id, artist, albumArtist string
		if err := rows.Scan(&id, &artist, &albumArtist); err != nil {
			continue
		}
		if artistMatchesTarget(artist, target) || artistMatchesTarget(albumArtist, target) {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func (s *Store) UpsertArtistProfile(p model.ArtistProfile) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return nil
	}
	p.UpdatedAt = time.Now().UTC()
	_, err := s.db.Exec(`
INSERT INTO artists(name, avatar_blob, avatar_url, source, width, height, exported_path, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(name) DO UPDATE SET
	avatar_blob = CASE WHEN excluded.avatar_blob != '' THEN excluded.avatar_blob ELSE artists.avatar_blob END,
	avatar_url = CASE WHEN excluded.avatar_url != '' THEN excluded.avatar_url ELSE artists.avatar_url END,
	source = CASE WHEN excluded.source != '' THEN excluded.source ELSE artists.source END,
	width = CASE WHEN excluded.width > 0 THEN excluded.width ELSE artists.width END,
	height = CASE WHEN excluded.height > 0 THEN excluded.height ELSE artists.height END,
	exported_path = CASE WHEN excluded.exported_path != '' THEN excluded.exported_path ELSE artists.exported_path END,
	updated_at = excluded.updated_at`,
		p.Name, p.AvatarBlob, p.AvatarURL, p.Source, p.Width, p.Height, p.ExportedPath, p.UpdatedAt)
	return err
}

func (s *Store) GetArtistProfile(name string) (model.ArtistProfile, error) {
	name = strings.TrimSpace(name)
	out := model.ArtistProfile{Name: name}

	err := s.db.QueryRow(`
SELECT avatar_blob, avatar_url, source, width, height, exported_path, updated_at
FROM artists WHERE name = ?`, name).Scan(
		&out.AvatarBlob, &out.AvatarURL, &out.Source, &out.Width, &out.Height, &out.ExportedPath, &out.UpdatedAt,
	)
	if err != nil && err != sql.ErrNoRows {
		return out, err
	}

	// Count tracks & distinct albums across solo and multi-artist collaborations
	like := "%" + strings.ToLower(name) + "%"
	rows, qErr := s.db.Query(`
SELECT artist, album_artist, album
FROM tracks
WHERE LOWER(artist) LIKE ? OR LOWER(album_artist) LIKE ?`, like, like)
	if qErr == nil {
		albums := make(map[string]struct{})
		for rows.Next() {
			var artist, albumArtist, album string
			if err := rows.Scan(&artist, &albumArtist, &album); err != nil {
				continue
			}
			if !artistMatchesTarget(artist, name) && !artistMatchesTarget(albumArtist, name) {
				continue
			}
			out.TrackCount++
			if alb := strings.TrimSpace(album); alb != "" {
				albums[alb] = struct{}{}
			}
		}
		rows.Close()
		out.AlbumCount = len(albums)
	}

	out.DetectedDir = s.DetectArtistDirectory(name)
	return out, nil
}

// DetectArtistDirectory inspects paths of tracks by this artist and returns the artist folder
// if the library uses a standard Artist/Album or Artist/Song directory layout inside a LibraryRoot.
func (s *Store) DetectArtistDirectory(artistName string) string {
	artistName = strings.TrimSpace(artistName)
	if artistName == "" {
		return ""
	}
	roots, err := s.ListRoots()
	if err != nil || len(roots) == 0 {
		return ""
	}
	rootMap := make(map[string]string, len(roots))
	for _, r := range roots {
		rootMap[r.ID] = r.Path
	}

	rows, err := s.db.Query(`SELECT root_id, file_path FROM tracks WHERE artist = ? OR album_artist = ? LIMIT 50`, artistName, artistName)
	if err != nil {
		return ""
	}
	defer rows.Close()

	normTarget := strings.ToLower(artistName)
	counts := make(map[string]int)
	for rows.Next() {
		var rootID, fp string
		if err := rows.Scan(&rootID, &fp); err != nil {
			continue
		}
		rootPath, ok := rootMap[rootID]
		if !ok {
			continue
		}
		rel, err := filepath.Rel(rootPath, filepath.Dir(fp))
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		acc := rootPath
		for _, seg := range parts {
			acc = filepath.Join(acc, seg)
			if strings.ToLower(strings.TrimSpace(seg)) == normTarget {
				counts[acc]++
				break
			}
		}
	}

	bestDir := ""
	bestCnt := 0
	for dir, cnt := range counts {
		if cnt > bestCnt {
			bestCnt = cnt
			bestDir = dir
		}
	}
	return bestDir
}

func (s *Store) ListArtistsMissingAvatar(limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	// Load existing artists that already have avatars
	hasAvatar := make(map[string]bool)
	if aRows, err := s.db.Query(`SELECT name FROM artists WHERE avatar_blob IS NOT NULL AND avatar_blob != ''`); err == nil {
		for aRows.Next() {
			var n string
			if err := aRows.Scan(&n); err == nil && strings.TrimSpace(n) != "" {
				hasAvatar[strings.ToLower(strings.TrimSpace(n))] = true
			}
		}
		aRows.Close()
	}

	// Aggregate individual split artists by track count so batch scraping only targets solo artists
	rows, err := s.db.Query(`SELECT TRIM(artist) FROM tracks WHERE TRIM(artist) != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type stat struct {
		name  string
		count int
	}
	counts := make(map[string]*stat)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil || raw == "" {
			continue
		}
		for _, p := range tagger.SplitArtists(raw) {
			key := strings.ToLower(p)
			if hasAvatar[key] {
				continue
			}
			if st, ok := counts[key]; ok {
				st.count++
			} else {
				counts[key] = &stat{name: p, count: 1}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	list := make([]*stat, 0, len(counts))
	for _, st := range counts {
		list = append(list, st)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return strings.ToLower(list[i].name) < strings.ToLower(list[j].name)
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]string, 0, len(list))
	for _, st := range list {
		out = append(out, st.name)
	}
	return out, nil
}

type ArtistNameStat struct {
	Name       string `json:"name"`
	TrackCount int    `json:"track_count"`
}

// ListAllArtistNamesWithCounts returns every distinct non-empty artist / album_artist name
// along with the number of distinct tracks referencing it.
func (s *Store) ListAllArtistNamesWithCounts() ([]ArtistNameStat, error) {
	rows, err := s.db.Query(`
SELECT name, COUNT(DISTINCT track_id) AS cnt FROM (
	SELECT id AS track_id, TRIM(artist) AS name FROM tracks WHERE TRIM(artist) != ''
	UNION ALL
	SELECT id AS track_id, TRIM(album_artist) AS name FROM tracks WHERE TRIM(album_artist) != ''
)
GROUP BY name
ORDER BY cnt DESC, name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ArtistNameStat, 0)
	for rows.Next() {
		var it ArtistNameStat
		if err := rows.Scan(&it.Name, &it.TrackCount); err == nil && it.Name != "" {
			out = append(out, it)
		}
	}
	return out, rows.Err()
}

// ListTrackArtistCounts returns distinct non-empty tracks.artist strings with their track counts.
func (s *Store) ListTrackArtistCounts() ([]ArtistNameStat, error) {
	rows, err := s.db.Query(`
SELECT TRIM(artist) AS name, COUNT(*) AS cnt
FROM tracks
WHERE TRIM(artist) != ''
GROUP BY TRIM(artist)
ORDER BY cnt DESC, name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ArtistNameStat, 0)
	for rows.Next() {
		var it ArtistNameStat
		if err := rows.Scan(&it.Name, &it.TrackCount); err == nil && it.Name != "" {
			out = append(out, it)
		}
	}
	return out, rows.Err()
}

// ListTracksMatchingArtists loads tracks whose artist (or album_artist when includeAlbumArtist is true)
// matches any of the exact names in the slice, including their existing StagedChange if any.
func (s *Store) ListTracksMatchingArtists(names []string, includeAlbumArtist bool) ([]model.Track, error) {
	if len(names) == 0 {
		return nil, nil
	}
	ph := makeInPlaceholders(len(names))
	args := stringsToAny(names)
	cond := `TRIM(artist) IN (` + ph + `)`
	if includeAlbumArtist {
		cond = `(TRIM(artist) IN (` + ph + `) OR TRIM(album_artist) IN (` + ph + `))`
		args = append(args, stringsToAny(names)...)
	}
	rows, err := s.db.Query(trackSelectColumns+` WHERE `+cond, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tracks := make([]model.Track, 0)
	ids := make([]string, 0)
	for rows.Next() {
		t, err := scanTrackRow(rows)
		if err != nil {
			return nil, err
		}
		tracks = append(tracks, *t)
		ids = append(ids, t.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) > 0 {
		stagedMap, _ := s.GetStagedChangesMap(ids)
		for i := range tracks {
			if st, ok := stagedMap[tracks[i].ID]; ok {
				tracks[i].Staged = st
			}
		}
	}
	return tracks, nil
}
