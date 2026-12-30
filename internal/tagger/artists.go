package tagger

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// NormalizeArtistSeparator clamps user-supplied separator to supported canonical values.
func NormalizeArtistSeparator(sep string) string {
	switch sep {
	case "/", "; ", " / ":
		return sep
	case ";":
		return "; "
	default:
		return " / "
	}
}

// protectedArtists lists well-known bands/artists whose official names contain "/", "&", ",", or "+".
// Sorted longest-first at init time so longer names match before shorter substrings.
var protectedArtists = []string{
	"Bruce Springsteen & The E Street Band",
	"Edward Sharpe & The Magnetic Zeros",
	"Tom Petty and the Heartbreakers",
	"Crosby, Stills, Nash & Young",
	"Daryl Hall & John Oates",
	"Nick Cave & The Bad Seeds",
	"Bob Marley & The Wailers",
	"Florence and the Machine",
	"KC & The Sunshine Band",
	"Emerson, Lake & Palmer",
	"Crosby, Stills & Nash",
	"Florence + The Machine",
	"The Jesus and Mary Chain",
	"The Mamas & The Papas",
	"Katrina & The Waves",
	"Echo & The Bunnymen",
	"Peter, Paul and Mary",
	"Hootie & The Blowfish",
	"Huey Lewis & The News",
	"Blood, Sweat & Tears",
	"Of Monsters and Men",
	"Angus & Julia Stone",
	"Coheed and Cambria",
	"Belle and Sebastian",
	"Simon & Garfunkel",
	"Earth, Wind & Fire",
	"Tyler, The Creator",
	"Captain & Tennille",
	"Ashford & Simpson",
	"Kool & The Gang",
	"Ike & Tina Turner",
	"Above & Beyond",
	"Mumford & Sons",
	"Guns N' Roses",
	"Chase & Status",
	"Peaches & Herb",
	"Tegan and Sara",
	"Brooks & Dunn",
	"Sonny & Cher",
	"Hall & Oates",
	"S/mileage",
	"AC/DC",
	"20/20",
}

func init() {
	sort.Slice(protectedArtists, func(i, j int) bool {
		return len(protectedArtists[i]) > len(protectedArtists[j])
	})
}

var (
	// Parenthesized feature clauses like "周杰伦 (feat. 费玉清)" or "周杰伦（ft. 派伟俊）"
	reParenFeat = regexp.MustCompile(`(?i)[\(（\[]\s*(?:feat\.?|ft\.?|featuring|with)\s+([^\)）\]]+)\s*[\)）\]]`)
	// Multi-artist separators:
	//   - slash / full-width slash / pipe / full-width pipe / semicolon / full-width semicolon / Chinese enumeration comma / commas
	//   - ampersand (& / ＆)
	//   - feat. / ft. / featuring / with / vs. / × / spaced x
	reArtistSep = regexp.MustCompile(`(?i)(?:\s*[/／|｜;；、,，&＆]\s*|\s+(?:feat\.?|ft\.?|featuring|with|vs\.?|×|x)\s+)`)
	reSpacesRun = regexp.MustCompile(`\s+`)
)

// SplitArtists splits a raw artist string into individual cleaned artist names
// while protecting well-known artist/band names containing "/", "&", ",", or "+".
func SplitArtists(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}

	// Replace protected band/artist names with placeholders before splitting
	placeholders := make(map[string]string)
	lower := strings.ToLower(s)
	for i, name := range protectedArtists {
		ln := strings.ToLower(name)
		for {
			idx := strings.Index(lower, ln)
			if idx < 0 {
				break
			}
			// Ensure we're not matching inside a word for short ASCII names
			if idx > 0 && isASCIIWordByte(lower[idx-1]) {
				break
			}
			end := idx + len(ln)
			if end < len(lower) && isASCIIWordByte(lower[end]) {
				break
			}
			token := fmt.Sprintf("__PROTECTED_ARTIST_%d__", i)
			origSlice := s[idx : idx+len(name)]
			placeholders[token] = origSlice
			s = s[:idx] + token + s[idx+len(name):]
			lower = strings.ToLower(s)
			break
		}
	}

	// Unwrap parenthesized "(feat. X)" into standard separator before splitting
	s = reParenFeat.ReplaceAllString(s, " / $1 ")

	rawParts := reArtistSep.Split(s, -1)
	out := make([]string, 0, len(rawParts))
	seen := make(map[string]bool, len(rawParts))

	for _, p := range rawParts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		// Restore any protected artist tokens
		for tok, orig := range placeholders {
			if strings.Contains(p, tok) {
				p = strings.ReplaceAll(p, tok, orig)
			}
		}
		p = strings.TrimSpace(reSpacesRun.ReplaceAllString(p, " "))
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// NormalizeArtistString unifies multi-artist separators to sep (" / ", "/", or "; ").
// Returns the normalized display string, the individual artist parts, and whether it changed.
func NormalizeArtistString(raw string, sep string) (normalized string, parts []string, changed bool) {
	sep = NormalizeArtistSeparator(sep)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, false
	}
	parts = SplitArtists(trimmed)
	if len(parts) == 0 {
		return trimmed, nil, false
	}
	if len(parts) == 1 {
		norm := parts[0]
		return norm, parts, norm != trimmed
	}
	normalized = strings.Join(parts, sep)
	return normalized, parts, normalized != trimmed
}

// PrimaryArtist returns the first artist from a single or multi-artist string.
func PrimaryArtist(raw string) string {
	parts := SplitArtists(raw)
	if len(parts) == 0 {
		return strings.TrimSpace(raw)
	}
	return parts[0]
}
