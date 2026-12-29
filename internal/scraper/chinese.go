package scraper

import (
	"strings"
	"sync"

	"github.com/longbridgeapp/opencc"
	"github.com/tagflow/music-tag/internal/model"
)

var (
	t2sOnce sync.Once
	t2sConv *opencc.OpenCC
)

func getT2S() *opencc.OpenCC {
	t2sOnce.Do(func() {
		if c, err := opencc.New("t2s"); err == nil {
			t2sConv = c
		}
	})
	return t2sConv
}

// LooksJapanese reports whether s contains Japanese Hiragana or Katakana characters.
// We avoid applying Chinese Traditional-to-Simplified conversion on Japanese titles/lyrics
// so authentic Japanese kanji (e.g. 米津玄師, 駅) remain untouched.
func LooksJapanese(s string) bool {
	for _, r := range s {
		if (r >= 0x3040 && r <= 0x309F) || (r >= 0x30A0 && r <= 0x30FF) {
			return true
		}
	}
	return false
}

// ToSimplified converts Traditional Chinese text to Mainland Simplified Chinese
// while leaving English, Korean, and Japanese (detected via Kana) intact.
func ToSimplified(s string) string {
	if strings.TrimSpace(s) == "" || LooksJapanese(s) {
		return s
	}
	conv := getT2S()
	if conv == nil {
		return s
	}
	out, err := conv.Convert(s)
	if err != nil {
		return s
	}
	return out
}

// ConvertLyricsToSimplified converts Traditional Chinese lines in LRC lyrics to Simplified Chinese,
// skipping Japanese lines automatically so bilingual JP+CN lyrics keep Japanese lines intact while simplifying Chinese translations.
func ConvertLyricsToSimplified(lrc string) string {
	if strings.TrimSpace(lrc) == "" {
		return lrc
	}
	lines := strings.Split(lrc, "\n")
	for i, line := range lines {
		if !LooksJapanese(line) {
			lines[i] = ToSimplified(line)
		}
	}
	return strings.Join(lines, "\n")
}

// NormalizeCandidateSimplified converts a Candidate's Chinese metadata & lyrics from Traditional to Simplified Chinese
// unless the candidate itself is identified as a Japanese track.
func NormalizeCandidateSimplified(c *model.Candidate) {
	if c == nil {
		return
	}
	combined := c.Tags.Title + " " + c.Tags.Artist + " " + c.Tags.Album
	isJP := LooksJapanese(combined)
	if !isJP {
		c.Tags.Title = ToSimplified(c.Tags.Title)
		c.Tags.Artist = ToSimplified(c.Tags.Artist)
		c.Tags.Album = ToSimplified(c.Tags.Album)
		c.Tags.AlbumArtist = ToSimplified(c.Tags.AlbumArtist)
		c.Tags.Genre = ToSimplified(c.Tags.Genre)
		c.Label = ToSimplified(c.Label)
	}
	if c.Tags.Lyrics != "" {
		c.Tags.Lyrics = ConvertLyricsToSimplified(c.Tags.Lyrics)
	}
}
