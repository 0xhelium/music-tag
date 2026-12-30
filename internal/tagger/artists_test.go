package tagger

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tagflow/music-tag/internal/model"
	"go.senan.xyz/taglib"
)

func TestSplitAndNormalizeMultiArtists(t *testing.T) {
	cases := []struct {
		raw       string
		sep       string
		wantNorm  string
		wantParts []string
		wantChg   bool
	}{
		{
			raw:       "周杰伦、费玉清",
			sep:       " / ",
			wantNorm:  "周杰伦 / 费玉清",
			wantParts: []string{"周杰伦", "费玉清"},
			wantChg:   true,
		},
		{
			raw:       "周杰伦、费玉清",
			sep:       "/",
			wantNorm:  "周杰伦/费玉清",
			wantParts: []string{"周杰伦", "费玉清"},
			wantChg:   true,
		},
		{
			raw:       "林俊杰 & 蔡卓妍",
			sep:       " / ",
			wantNorm:  "林俊杰 / 蔡卓妍",
			wantParts: []string{"林俊杰", "蔡卓妍"},
			wantChg:   true,
		},
		{
			raw:       "周杰伦 (feat. 派伟俊)",
			sep:       " / ",
			wantNorm:  "周杰伦 / 派伟俊",
			wantParts: []string{"周杰伦", "派伟俊"},
			wantChg:   true,
		},
		{
			raw:       "林俊杰|重庆市青少年宫银杏童声合唱团",
			sep:       " / ",
			wantNorm:  "林俊杰 / 重庆市青少年宫银杏童声合唱团",
			wantParts: []string{"林俊杰", "重庆市青少年宫银杏童声合唱团"},
			wantChg:   true,
		},
		{
			raw:       "陈奕迅,王菲;张学友",
			sep:       " / ",
			wantNorm:  "陈奕迅 / 王菲 / 张学友",
			wantParts: []string{"陈奕迅", "王菲", "张学友"},
			wantChg:   true,
		},
		{
			raw:       "周杰伦 / 费玉清",
			sep:       " / ",
			wantNorm:  "周杰伦 / 费玉清",
			wantParts: []string{"周杰伦", "费玉清"},
			wantChg:   false,
		},
		// Protected band names must NOT be split
		{
			raw:       "AC/DC",
			sep:       " / ",
			wantNorm:  "AC/DC",
			wantParts: []string{"AC/DC"},
			wantChg:   false,
		},
		{
			raw:       "Simon & Garfunkel",
			sep:       " / ",
			wantNorm:  "Simon & Garfunkel",
			wantParts: []string{"Simon & Garfunkel"},
			wantChg:   false,
		},
		{
			raw:       "Earth, Wind & Fire",
			sep:       " / ",
			wantNorm:  "Earth, Wind & Fire",
			wantParts: []string{"Earth, Wind & Fire"},
			wantChg:   false,
		},
		{
			raw:       "Tyler, The Creator",
			sep:       " / ",
			wantNorm:  "Tyler, The Creator",
			wantParts: []string{"Tyler, The Creator"},
			wantChg:   false,
		},
		// Protected band collaborating with another artist
		{
			raw:       "AC/DC & 周杰伦",
			sep:       " / ",
			wantNorm:  "AC/DC / 周杰伦",
			wantParts: []string{"AC/DC", "周杰伦"},
			wantChg:   true,
		},
	}

	for _, tc := range cases {
		gotNorm, gotParts, gotChg := NormalizeArtistString(tc.raw, tc.sep)
		if gotNorm != tc.wantNorm || gotChg != tc.wantChg || !reflect.DeepEqual(gotParts, tc.wantParts) {
			t.Errorf("NormalizeArtistString(%q, %q) = (%q, %v, %v), want (%q, %v, %v)",
				tc.raw, tc.sep, gotNorm, gotParts, gotChg, tc.wantNorm, tc.wantParts, tc.wantChg)
		}
	}
}

func TestWriteAtomicMultiValueArtistsTag(t *testing.T) {
	dir := t.TempDir()
	wavPath := filepath.Join(dir, "collab.wav")
	createTestWAV(t, wavPath)

	_, err := WriteAtomic(WriteRequest{
		FilePath: wavPath,
		Tags: model.TagFields{
			Title:       "千里之外",
			Artist:      "周杰伦 / 费玉清",
			Album:       "依然范特西",
			AlbumArtist: "周杰伦",
		},
		UpdateFields: model.FieldAcceptance{
			"title":        true,
			"artist":       true,
			"album":        true,
			"album_artist": true,
		},
		ArtistSeparator:   " / ",
		WriteMultiArtists: true,
	})
	if err != nil {
		t.Fatalf("WriteAtomic failed: %v", err)
	}

	rawTags, err := taglib.ReadTags(wavPath)
	if err != nil {
		t.Fatalf("ReadTags failed: %v", err)
	}
	wantDisplay := []string{"周杰伦 / 费玉清"}
	if !reflect.DeepEqual(rawTags[taglib.Artist], wantDisplay) {
		t.Fatalf("expected ARTIST=%v, got %v", wantDisplay, rawTags[taglib.Artist])
	}
	wantMulti := []string{"周杰伦", "费玉清"}
	if !reflect.DeepEqual(rawTags[taglib.Artists], wantMulti) {
		t.Fatalf("expected multi-valued ARTISTS=%v, got %v", wantMulti, rawTags[taglib.Artists])
	}
}
