package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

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

	_ = s.db.QueryRow(`
SELECT COUNT(*), COUNT(DISTINCT CASE WHEN TRIM(album) != '' THEN album END)
FROM tracks WHERE artist = ? OR album_artist = ?`, name, name).Scan(&out.TrackCount, &out.AlbumCount)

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
	rows, err := s.db.Query(`
SELECT t.artist
FROM tracks t
LEFT JOIN artists a ON a.name = t.artist
WHERE TRIM(t.artist) != ''
  AND (a.avatar_blob IS NULL OR a.avatar_blob = '')
GROUP BY t.artist
ORDER BY COUNT(*) DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil && strings.TrimSpace(name) != "" {
			out = append(out, name)
		}
	}
	return out, rows.Err()
}
