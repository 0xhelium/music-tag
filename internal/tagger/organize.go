package tagger

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tagflow/music-tag/internal/model"
)

var (
	reEmptyParens   = regexp.MustCompile(`\(\s*\)|\[\s*\]|（\s*）`)
	reLeadingDash   = regexp.MustCompile(`^[\s\-_]+`)
	reTrailingDash  = regexp.MustCompile(`[\s\-_]+$`)
	reMultiSpaces   = regexp.MustCompile(`\s{2,}`)
	winReservedName = map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}
)

type OrganizeOptions struct {
	Template          string // e.g. "{album_artist}/{album}/{track} - {title}"
	PrimaryArtistOnly bool   // if true, split "A / B" -> "A" for folder names
}

// FormatOrganizeRelPath renders a safe relative path (slash-separated, including original extension)
// from a template and track tags. Each path segment is sanitized independently for Windows & Linux/NAS.
func FormatOrganizeRelPath(opts OrganizeOptions, tags model.TagFields, origFileName string) string {
	ext := filepath.Ext(origFileName)
	tpl := strings.TrimSpace(strings.ReplaceAll(opts.Template, "\\", "/"))
	if tpl == "" {
		return origFileName
	}

	albumArtist := strings.TrimSpace(tags.AlbumArtist)
	artist := strings.TrimSpace(tags.Artist)
	if albumArtist == "" {
		albumArtist = artist
	}
	if opts.PrimaryArtistOnly {
		albumArtist = extractPrimaryArtist(albumArtist)
		artist = extractPrimaryArtist(artist)
	}
	albumArtist = nonEmpty(albumArtist, "未知艺人")
	artist = nonEmpty(artist, "未知艺人")
	album := nonEmpty(tags.Album, "未分类专辑")
	title := nonEmpty(tags.Title, strings.TrimSuffix(origFileName, ext))

	year := strings.TrimSpace(tags.Year)
	if len(year) >= 4 {
		year = year[:4]
	}

	trackNum := strings.TrimSpace(tags.TrackNumber)
	if idx := strings.Index(trackNum, "/"); idx > 0 {
		trackNum = strings.TrimSpace(trackNum[:idx])
	}
	if len(trackNum) == 1 {
		trackNum = "0" + trackNum
	}

	discNum := strings.TrimSpace(tags.DiscNumber)
	if idx := strings.Index(discNum, "/"); idx > 0 {
		discNum = strings.TrimSpace(discNum[:idx])
	}
	discLabel := ""
	if discNum != "" && discNum != "1" && discNum != "01" {
		discLabel = "CD" + discNum
	}

	rawSegments := strings.Split(tpl, "/")
	cleanSegments := make([]string, 0, len(rawSegments))

	for i, seg := range rawSegments {
		isLast := i == len(rawSegments)-1
		s := seg
		// If year is empty, strip common wrappers around {year} like "({year})" or "{year} - "
		if year == "" {
			s = strings.ReplaceAll(s, "{year} - ", "")
			s = strings.ReplaceAll(s, " - {year}", "")
			s = strings.ReplaceAll(s, "({year})", "")
			s = strings.ReplaceAll(s, "[{year}]", "")
			s = strings.ReplaceAll(s, "{year}", "")
		}
		if trackNum == "" {
			s = strings.ReplaceAll(s, "{track} - ", "")
			s = strings.ReplaceAll(s, "{track}_", "")
			s = strings.ReplaceAll(s, "{track}. ", "")
			s = strings.ReplaceAll(s, "{track}", "")
		}
		if discLabel == "" {
			s = strings.ReplaceAll(s, "{disc}", "")
		}

		replacer := strings.NewReplacer(
			"{album_artist}", albumArtist,
			"{artist}", artist,
			"{album}", album,
			"{year}", year,
			"{track}", trackNum,
			"{disc}", discLabel,
			"{title}", title,
		)
		s = replacer.Replace(s)
		s = reEmptyParens.ReplaceAllString(s, "")
		s = reMultiSpaces.ReplaceAllString(s, " ")
		s = reLeadingDash.ReplaceAllString(s, "")
		s = reTrailingDash.ReplaceAllString(s, "")
		s = sanitizePathSegment(s)

		if s == "" {
			if isLast {
				s = sanitizePathSegment(strings.TrimSuffix(origFileName, ext))
				if s == "" {
					s = "track"
				}
			} else {
				// Skip empty intermediate directory segments (e.g., optional {disc})
				continue
			}
		}
		cleanSegments = append(cleanSegments, s)
	}

	if len(cleanSegments) == 0 {
		return origFileName
	}
	lastIdx := len(cleanSegments) - 1
	if !strings.HasSuffix(strings.ToLower(cleanSegments[lastIdx]), strings.ToLower(ext)) {
		cleanSegments[lastIdx] += ext
	}
	return strings.Join(cleanSegments, "/")
}

func extractPrimaryArtist(s string) string {
	s = strings.TrimSpace(s)
	for _, sep := range []string{" / ", "/", "、", ",", ";", " feat. ", " ft. "} {
		if idx := strings.Index(s, sep); idx > 0 {
			return strings.TrimSpace(s[:idx])
		}
	}
	return s
}

func sanitizePathSegment(seg string) string {
	seg = sanitizeFileName(seg)
	// Truncate overly long segments safely by rune count
	runes := []rune(seg)
	if len(runes) > 120 {
		seg = strings.TrimSpace(string(runes[:120]))
	}
	seg = strings.Trim(seg, ". ")
	if seg == "" || seg == "." || seg == ".." {
		return ""
	}
	if winReservedName[strings.ToUpper(seg)] {
		seg = "_" + seg
	}
	return seg
}

// CleanupEmptyDirs removes empty directories walking upward from startDir,
// stopping strictly before stopRootDir.
func CleanupEmptyDirs(startDir, stopRootDir string) int {
	absStart, err1 := filepath.Abs(startDir)
	absRoot, err2 := filepath.Abs(stopRootDir)
	if err1 != nil || err2 != nil {
		return 0
	}
	absStart = filepath.Clean(absStart)
	absRoot = filepath.Clean(absRoot)

	removed := 0
	cur := absStart
	for {
		if cur == absRoot || cur == filepath.Dir(cur) {
			break
		}
		rel, err := filepath.Rel(absRoot, cur)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			break
		}
		entries, err := os.ReadDir(cur)
		if err != nil {
			break
		}
		// Allow removing directories that only contain OS junk (.DS_Store / Thumbs.db)
		allJunk := true
		for _, e := range entries {
			low := strings.ToLower(e.Name())
			if low != ".ds_store" && low != "thumbs.db" && low != "desktop.ini" {
				allJunk = false
				break
			}
		}
		if !allJunk {
			break
		}
		for _, e := range entries {
			_ = os.Remove(filepath.Join(cur, e.Name()))
		}
		if err := os.Remove(cur); err != nil {
			break
		}
		removed++
		cur = filepath.Dir(cur)
	}
	return removed
}

func isSamePathCaseAware(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	return strings.EqualFold(ca, cb)
}
