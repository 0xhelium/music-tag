package download

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
)

var downloadVersionMarker = regexp.MustCompile(`(?i)(live|现场|演唱会|concert|unplugged|不插电|remix|dj版|\bdj\b|伴奏|instrumental|karaoke|off\s*vocal|翻唱|cover|demo|acoustic|纯音乐)`)

// SplitKeywords splits pasted input into song names.
// mode "lines" keeps commas inside a title; "auto" also splits commas/semicolons.
func SplitKeywords(text, mode string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var parts []string
	if mode == "lines" {
		parts = strings.Split(text, "\n")
	} else {
		parts = strings.FieldsFunc(text, func(r rune) bool {
			return r == '\n' || r == ',' || r == '，' || r == ';' || r == '；' || r == '、'
		})
	}
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		name := strings.TrimSpace(strings.Join(strings.Fields(p), " "))
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, name)
	}
	return out
}

func primaryArtistKey(artists []string) string {
	if len(artists) == 0 {
		return ""
	}
	return scraper.NormalizeForMatch(scraper.ToSimplified(artists[0]))
}

func normalizeTitleForMatch(s string) string {
	// Search titles often carry a version suffix; exact-title detection should
	// still compare the full title, while the version marker is scored separately.
	return scraper.NormalizeForMatch(scraper.ToSimplified(s))
}

type scoredCandidate struct {
	cand       model.DownloadCandidate
	score      int
	titleScore float64
	suspicious bool
	order      int
}

// RankCandidates scores provider search hits against the pasted song name.
// Auto-selection is deliberately conservative: only a unique primary artist
// among strong, non-version-suffixed hits is auto-selected.
func RankCandidates(keyword string, candidates []model.DownloadCandidate) ([]model.DownloadCandidate, int, string) {
	kw := strings.TrimSpace(keyword)
	kwNorm := scraper.NormalizeForMatch(scraper.ToSimplified(kw))
	kwHasVersion := downloadVersionMarker.MatchString(kw)
	scored := make([]scoredCandidate, 0, len(candidates))

	for i, c := range candidates {
		titleNorm := normalizeTitleForMatch(c.Title)
		titleScore := scraper.TextSimilarity(scraper.ToSimplified(kw), scraper.ToSimplified(c.Title))
		if kwNorm != "" && titleNorm != "" && kwNorm != titleNorm && strings.Contains(kwNorm, titleNorm) {
			extra := strings.Replace(kwNorm, titleNorm, "", 1)
			var artistParts strings.Builder
			for _, a := range c.Artists {
				artistParts.WriteString(scraper.NormalizeForMatch(scraper.ToSimplified(a)))
			}
			artistParts.WriteString(scraper.NormalizeForMatch(scraper.ToSimplified(c.Album)))
			// A typed "title + artist" refinement should count as an exact title hit
			// only when the extra words really occur in artist/album metadata.
			if extra != "" && strings.Contains(artistParts.String(), extra) {
				titleScore = 1.0
			}
		}

		suspicious := !kwHasVersion && downloadVersionMarker.MatchString(c.Title+" "+c.Album)
		score := int(math.Round(titleScore * 100))
		if suspicious {
			score -= 25
		}
		if score < 0 {
			score = 0
		}
		note := ""
		if suspicious {
			note = "可能是 Live / Remix / 翻唱或伴奏版本"
		} else if titleScore >= 0.9 {
			note = "歌名高度匹配"
		} else if titleScore >= 0.55 {
			note = "歌名部分匹配"
		} else {
			note = "歌名匹配度较低"
		}
		c.Score = score
		c.Note = note
		scored = append(scored, scoredCandidate{
			cand:       c,
			score:      score,
			titleScore: titleScore,
			suspicious: suspicious,
			order:      i,
		})
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].order < scored[j].order
	})

	out := make([]model.DownloadCandidate, 0, len(scored))
	for _, s := range scored {
		out = append(out, s.cand)
	}
	if len(scored) == 0 {
		return out, -1, "not_found"
	}

	strongIdxs := make([]int, 0)
	for i, s := range scored {
		if !s.suspicious && s.titleScore >= 0.9 && s.score >= 75 {
			strongIdxs = append(strongIdxs, i)
		}
	}
	if len(strongIdxs) > 0 {
		artists := make(map[string]struct{})
		for _, idx := range strongIdxs {
			artists[primaryArtistKey(scored[idx].cand.Artists)] = struct{}{}
		}
		if len(artists) == 1 {
			return out, strongIdxs[0], "resolved"
		}
		return out, -1, "ambiguous"
	}
	if scored[0].score >= 45 {
		return out, -1, "ambiguous"
	}
	return out, -1, "not_found"
}

// cleanImportKeyword performs a final whitespace cleanup without altering the user's wording.
func cleanImportKeyword(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	lastSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteRune(' ')
			}
			lastSpace = true
			continue
		}
		lastSpace = false
		b.WriteRune(r)
	}
	return b.String()
}
