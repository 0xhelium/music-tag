package scraper

import (
	"testing"

	"github.com/tagflow/music-tag/internal/model"
)

func TestTraditionalToSimplifiedChineseConversion(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"周杰倫", "周杰伦"},
		{"11月的蕭邦", "11月的萧邦"},
		{"孫燕姿", "孙燕姿"},
		{"風箏 (先聽版)", "风筝 (先听版)"},
		{"葉惠美", "叶惠美"},
		{"華語流行", "华语流行"},
	}
	for _, tc := range cases {
		if got := ToSimplified(tc.in); got != tc.want {
			t.Fatalf("ToSimplified(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Japanese text containing Kana must NOT be converted by Chinese t2s
	jp := "米津玄師 - アイドル"
	if got := ToSimplified(jp); got != jp {
		t.Fatalf("expected Japanese text %q untouched, got %q", jp, got)
	}

	// Bilingual JP + Traditional CN lyrics: keep JP line untouched, simplify CN translation line
	lrc := "[00:01.00]君の知らない物語\n[00:01.00]你所不知道的物語與回憶"
	gotLrc := ConvertLyricsToSimplified(lrc)
	wantLrc := "[00:01.00]君の知らない物語\n[00:01.00]你所不知道的物语与回忆"
	if gotLrc != wantLrc {
		t.Fatalf("ConvertLyricsToSimplified mismatch:\ngot:  %q\nwant: %q", gotLrc, wantLrc)
	}
}

func TestNormalizeCandidateSimplifiedAndDeezerURL(t *testing.T) {
	cand := model.Candidate{
		Label: "周杰倫 - 一路向北 · 《11月的蕭邦》",
		Tags: model.TagFields{
			Title:       "一路向北",
			Artist:      "周杰倫",
			Album:       "11月的蕭邦",
			AlbumArtist: "周杰倫",
			Genre:       "華語流行",
		},
	}
	NormalizeCandidateSimplified(&cand)
	if cand.Tags.Artist != "周杰伦" || cand.Tags.Album != "11月的萧邦" || cand.Tags.AlbumArtist != "周杰伦" {
		t.Fatalf("unexpected normalized candidate: %+v", cand.Tags)
	}

	dz := NewDeezerSource(nil)
	if !dz.SupportsURL("https://www.deezer.com/us/track/2602472082") {
		t.Fatal("deezer should support track URL")
	}
	if !dz.SupportsURL("https://www.deezer.com/album/529057942") {
		t.Fatal("deezer should support album URL")
	}
}
