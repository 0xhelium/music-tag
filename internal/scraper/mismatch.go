package scraper

import (
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tagflow/music-tag/internal/model"
)

var reGenericStem = regexp.MustCompile(`(?i)^(track|audio|disc|cd|song|music|untitled|新建|音轨)?[\s\-_]*\d{1,3}$`)

// DetectFilenameTagMismatch checks whether a track's filename and embedded metadata
// contradict each other (e.g., wrong filename or mislabeled tags).
func DetectFilenameTagMismatch(fileName, embeddedTitle, embeddedArtist string) (bool, string) {
	rawStem := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	cleanStem := CleanDirtyText(reLeadingTrack.ReplaceAllString(rawStem, ""))
	if cleanStem == "" || reGenericStem.MatchString(cleanStem) {
		return false, ""
	}

	tagTitle := CleanDirtyText(embeddedTitle)
	tagArtist := CleanDirtyText(embeddedArtist)
	if isUnknownArtist(tagArtist) {
		tagArtist = ""
	}
	if tagTitle == "" || looksLikeRawFilename(embeddedTitle, rawStem) {
		return false, ""
	}

	fileArtist, fileTitle := splitArtistTitle(cleanStem)
	if fileTitle == "" {
		fileTitle = cleanStem
	}

	// Compare both combined ("artist title") and title-only
	simTitle := TextSimilarity(fileTitle, tagTitle)
	simFull := TextSimilarity(cleanStem, strings.TrimSpace(tagArtist+" "+tagTitle))
	simRev := TextSimilarity(cleanStem, strings.TrimSpace(tagTitle+" "+tagArtist))
	bestTitleSim := math.Max(simTitle, math.Max(simFull, simRev))

	// Case 1: Title itself disagrees strongly (< 45%)
	if bestTitleSim < 0.45 {
		fileLabel := cleanStem
		if fileArtist != "" {
			fileLabel = fileArtist + " - " + fileTitle
		}
		tagLabel := tagTitle
		if tagArtist != "" {
			tagLabel = tagArtist + " - " + tagTitle
		}
		pct := int(math.Round(bestTitleSim * 100))
		return true, fmt.Sprintf("文件名「%s」与内嵌标签「%s」不一致（相似度 %d%%），可能文件名写错或标签有误", fileLabel, tagLabel, pct)
	}

	// Case 2: Both have artists, title matches, but artist contradicts strongly
	if fileArtist != "" && tagArtist != "" && !isUnknownArtist(fileArtist) {
		simArtist := TextSimilarity(fileArtist, tagArtist)
		if simArtist < 0.35 && TextSimilarity(fileArtist, tagTitle) < 0.5 {
			pct := int(math.Round(simArtist * 100))
			return true, fmt.Sprintf("文件名艺人「%s」与内嵌艺人「%s」不一致（相似度 %d%%）", fileArtist, tagArtist, pct)
		}
	}

	return false, ""
}

// BuildFilenameCueQuery builds a search query strictly from the filename (ignoring embedded tags).
func BuildFilenameCueQuery(t model.Track) Query {
	rawStem := strings.TrimSuffix(t.FileName, filepath.Ext(t.FileName))
	cleanStem := CleanDirtyText(reLeadingTrack.ReplaceAllString(rawStem, ""))
	art, tit := splitArtistTitle(cleanStem)
	if tit == "" {
		tit = cleanStem
	}
	return Query{
		TrackID:    t.ID,
		FileName:   t.FileName,
		DirName:    t.DirName,
		Title:      tit,
		Artist:     art,
		DurationMs: t.DurationMs,
		IsLive:     reLiveHint.MatchString(rawStem),
		IsRemix:    reRemixHint.MatchString(rawStem),
		IsInst:     reInstHint.MatchString(rawStem),
	}
}
