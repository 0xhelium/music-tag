package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

type DuplicateGroup struct {
	ID                string        `json:"id"`
	MatchType         string        `json:"match_type"` // exact | metadata | filename
	MatchLabel        string        `json:"match_label"`
	Title             string        `json:"title"`
	RecommendedKeepID string        `json:"recommended_keep_id"`
	KeepReason        string        `json:"keep_reason"`
	ReclaimableBytes  int64         `json:"reclaimable_bytes"`
	Tracks            []model.Track `json:"tracks"`
}

type DuplicateSummary struct {
	GroupCount       int   `json:"group_count"`
	TotalTracks      int   `json:"total_tracks"`
	RedundantCount   int   `json:"redundant_count"`
	ReclaimableBytes int64 `json:"reclaimable_bytes"`
	ExactGroups      int   `json:"exact_groups"`
	MetadataGroups   int   `json:"metadata_groups"`
	FilenameGroups   int   `json:"filename_groups"`
}

var (
	reCopySuffix   = regexp.MustCompile(`(?i)[\s\-_]*(\(\d+\)|\[\d+\]|copy|副本|\-副本)$`)
	reLeadTrackNum = regexp.MustCompile(`^\s*\d{1,3}[\.\-_\s]+`)
)

func (s *Server) handleDetectDuplicates(w http.ResponseWriter, r *http.Request) {
	ignoreDuration := r.URL.Query().Get("ignore_duration") == "1"

	// Load all tracks across the library (up to 20,000)
	allTracks, err := s.listAllTracksForDedup()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	groups := detectDuplicateGroups(allTracks, ignoreDuration)

	var summary DuplicateSummary
	summary.GroupCount = len(groups)
	for _, g := range groups {
		summary.TotalTracks += len(g.Tracks)
		if len(g.Tracks) > 1 {
			summary.RedundantCount += len(g.Tracks) - 1
		}
		summary.ReclaimableBytes += g.ReclaimableBytes
		switch g.MatchType {
		case "exact":
			summary.ExactGroups++
		case "metadata":
			summary.MetadataGroups++
		case "filename":
			summary.FilenameGroups++
		}
	}

	logger.Module("duplicates").Info("完成曲库重复文件检测",
		"scanned_tracks", len(allTracks),
		"groups", summary.GroupCount,
		"redundant", summary.RedundantCount,
		"reclaimable_bytes", summary.ReclaimableBytes,
	)

	writeJSON(w, http.StatusOK, map[string]any{
		"groups":  groups,
		"summary": summary,
	})
}

func (s *Server) listAllTracksForDedup() ([]model.Track, error) {
	const pageSize = 2000
	var out []model.Track
	for offset := 0; offset < 20000; offset += pageSize {
		page, total, err := s.store.ListTracks(store.TrackFilter{Limit: pageSize, Offset: offset, Slim: true})
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(out) >= total || len(page) < pageSize {
			break
		}
	}
	return out, nil
}

func detectDuplicateGroups(tracks []model.Track, ignoreDuration bool) []DuplicateGroup {
	grouped := make(map[string]bool, len(tracks))
	var groups []DuplicateGroup
	groupIdx := 0

	// 1. Exact binary duplicates: first bucket by FileSize > 0, then compute SHA-256 only for size collisions
	bySize := make(map[int64][]model.Track)
	for _, t := range tracks {
		if t.FileSize > 0 {
			bySize[t.FileSize] = append(bySize[t.FileSize], t)
		}
	}
	for _, bucket := range bySize {
		if len(bucket) < 2 {
			continue
		}
		byHash := make(map[string][]model.Track)
		for _, t := range bucket {
			h, err := hashFileSHA256(t.FilePath)
			if err != nil || h == "" {
				continue
			}
			byHash[h] = append(byHash[h], t)
		}
		for _, same := range byHash {
			if len(same) < 2 {
				continue
			}
			groupIdx++
			groups = append(groups, buildDuplicateGroup(fmt.Sprintf("exact-%d", groupIdx), "exact", "内容完全相同", same))
			for _, t := range same {
				grouped[t.ID] = true
			}
		}
	}

	// 2. Metadata duplicates: same normalized Simplified Chinese (title + artist), duration within +-6s (unless ignored)
	byMeta := make(map[string][]model.Track)
	for _, t := range tracks {
		if grouped[t.ID] {
			continue
		}
		title := normDupText(t.Title)
		artist := normDupText(t.Artist)
		if title == "" {
			// Fall back to parsed query from filename
			q := scraper.ParseQueryFromTrack(t)
			title = normDupText(q.Title)
			if artist == "" {
				artist = normDupText(q.Artist)
			}
		}
		if title == "" || artist == "" {
			continue
		}
		key := artist + "|" + title
		byMeta[key] = append(byMeta[key], t)
	}

	for _, bucket := range byMeta {
		if len(bucket) < 2 {
			continue
		}
		subClusters := splitByDuration(bucket, ignoreDuration, 6000)
		for _, cl := range subClusters {
			if len(cl) < 2 {
				continue
			}
			groupIdx++
			groups = append(groups, buildDuplicateGroup(fmt.Sprintf("meta-%d", groupIdx), "metadata", "同歌名同艺人（不同音质/版本）", cl))
			for _, t := range cl {
				grouped[t.ID] = true
			}
		}
	}

	// 3. Similar cleaned filename duplicates across directories (e.g. copy (1) / untagged duplicates)
	byFile := make(map[string][]model.Track)
	for _, t := range tracks {
		if grouped[t.ID] {
			continue
		}
		stem := cleanDupFileStem(t.FileName)
		if len([]rune(stem)) < 2 {
			continue
		}
		byFile[stem] = append(byFile[stem], t)
	}
	for _, bucket := range byFile {
		if len(bucket) < 2 {
			continue
		}
		subClusters := splitByDuration(bucket, ignoreDuration, 8000)
		for _, cl := range subClusters {
			if len(cl) < 2 {
				continue
			}
			groupIdx++
			groups = append(groups, buildDuplicateGroup(fmt.Sprintf("file-%d", groupIdx), "filename", "相似文件名", cl))
			for _, t := range cl {
				grouped[t.ID] = true
			}
		}
	}

	// Sort groups: exact first, then metadata, then filename; within same type, larger reclaimable bytes first
	typeRank := map[string]int{"exact": 0, "metadata": 1, "filename": 2}
	sort.Slice(groups, func(i, j int) bool {
		if typeRank[groups[i].MatchType] != typeRank[groups[j].MatchType] {
			return typeRank[groups[i].MatchType] < typeRank[groups[j].MatchType]
		}
		if groups[i].ReclaimableBytes != groups[j].ReclaimableBytes {
			return groups[i].ReclaimableBytes > groups[j].ReclaimableBytes
		}
		return groups[i].Title < groups[j].Title
	})

	return groups
}

func buildDuplicateGroup(id, matchType, matchLabel string, items []model.Track) DuplicateGroup {
	scored := make([]struct {
		track  model.Track
		score  int
		reason string
	}, len(items))
	for i, t := range items {
		sc, rsn := scoreTrackQuality(t)
		scored[i] = struct {
			track  model.Track
			score  int
			reason string
		}{track: t, score: sc, reason: rsn}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if scored[i].track.FileSize != scored[j].track.FileSize {
			return scored[i].track.FileSize > scored[j].track.FileSize
		}
		return scored[i].track.FilePath < scored[j].track.FilePath
	})

	ordered := make([]model.Track, len(scored))
	var reclaimable int64
	for i, s := range scored {
		ordered[i] = s.track
		if i > 0 {
			reclaimable += s.track.FileSize
		}
	}

	best := scored[0].track
	title := strings.TrimSpace(best.Artist + " - " + best.Title)
	if best.Artist == "" || best.Title == "" {
		title = best.FileName
	}

	return DuplicateGroup{
		ID:                id,
		MatchType:         matchType,
		MatchLabel:        matchLabel,
		Title:             title,
		RecommendedKeepID: best.ID,
		KeepReason:        scored[0].reason,
		ReclaimableBytes:  reclaimable,
		Tracks:            ordered,
	}
}

func scoreTrackQuality(t model.Track) (int, string) {
	score := 0
	var reasons []string

	fmtUp := strings.ToUpper(strings.TrimSpace(t.Format))
	if fmtUp == "" {
		fmtUp = strings.ToUpper(strings.TrimPrefix(filepath.Ext(t.FileName), "."))
	}

	switch fmtUp {
	case "FLAC", "WAV", "AIFF", "APE", "WV", "ALAC":
		score += 500
		reasons = append(reasons, "无损 "+fmtUp)
	case "M4A", "MP4", "OPUS", "OGG":
		score += 240
		reasons = append(reasons, fmtUp)
	case "MP3":
		score += 200
		reasons = append(reasons, "MP3")
	default:
		score += 150
		if fmtUp != "" {
			reasons = append(reasons, fmtUp)
		}
	}

	if t.BitRate > 0 {
		br := int(t.BitRate)
		if br > 1500 {
			br = 1500
		}
		score += br / 5
		if t.BitRate >= 300 {
			reasons = append(reasons, fmt.Sprintf("%d kbps", t.BitRate))
		}
	}
	if t.BitDepth >= 24 {
		score += 30
		reasons = append(reasons, fmt.Sprintf("%dbit", t.BitDepth))
	}
	if t.SampleRate >= 48000 {
		score += 15
	}

	// File size bonus (up to +50 for higher quality within same format)
	mb := int(t.FileSize / (1024 * 1024))
	if mb > 50 {
		mb = 50
	}
	score += mb

	// Metadata completeness
	if t.HasCover {
		if t.CoverWidth >= 600 || t.CoverHeight >= 600 {
			score += 45
			reasons = append(reasons, fmt.Sprintf("%d×%d 封面", t.CoverWidth, t.CoverHeight))
		} else {
			score += 15
		}
	}
	if t.HasLyrics {
		score += 20
		reasons = append(reasons, "含歌词")
	}
	if strings.TrimSpace(t.Album) != "" {
		score += 15
	}
	if strings.TrimSpace(t.Year) != "" {
		score += 10
	}
	if !t.FilenameMismatch {
		score += 15
	}
	if !t.IsInbox {
		score += 10
	}

	// Penalize obvious copy suffixes like "song (1).mp3"
	stem := strings.TrimSuffix(t.FileName, filepath.Ext(t.FileName))
	if reCopySuffix.MatchString(stem) {
		score -= 25
	}

	if len(reasons) == 0 {
		reasons = append(reasons, "综合质量最佳")
	}
	if len(reasons) > 3 {
		reasons = reasons[:3]
	}
	return score, strings.Join(reasons, " · ")
}

func splitByDuration(items []model.Track, ignoreDuration bool, toleranceMs int64) [][]model.Track {
	if ignoreDuration || len(items) < 2 {
		return [][]model.Track{items}
	}
	// Sort by duration so clustering is deterministic
	cp := append([]model.Track(nil), items...)
	sort.Slice(cp, func(i, j int) bool { return cp[i].DurationMs < cp[j].DurationMs })

	var clusters [][]model.Track
	for _, t := range cp {
		placed := false
		for ci := range clusters {
			ref := clusters[ci][0]
			if ref.DurationMs == 0 || t.DurationMs == 0 || int64(math.Abs(float64(ref.DurationMs-t.DurationMs))) <= toleranceMs {
				clusters[ci] = append(clusters[ci], t)
				placed = true
				break
			}
		}
		if !placed {
			clusters = append(clusters, []model.Track{t})
		}
	}
	return clusters
}

func normDupText(s string) string {
	s = scraper.ToSimplified(strings.TrimSpace(s))
	return scraper.NormalizeForMatch(s)
}

func cleanDupFileStem(fileName string) string {
	stem := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	stem = reLeadTrackNum.ReplaceAllString(stem, "")
	stem = reCopySuffix.ReplaceAllString(stem, "")
	return normDupText(stem)
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
