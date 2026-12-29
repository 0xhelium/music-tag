package jobs

import (
	"testing"

	"github.com/tagflow/music-tag/internal/model"
)

func TestBuildStagedFromScrapeSelectiveFields(t *testing.T) {
	orig := model.Track{
		ID:          "t1",
		Title:       "原歌名",
		Artist:      "原艺人",
		Album:       "原专辑",
		AlbumArtist: "原艺人",
		Year:        "2003",
		Genre:       "华语流行",
		Lyrics:      "",
	}
	cand := model.Candidate{
		Source: "网易云音乐",
		Tags: model.TagFields{
			Title:       "新歌名",
			Artist:      "新艺人",
			Album:       "新专辑",
			AlbumArtist: "新艺人",
			Year:        "2026",
			Genre:       "Pop",
			Lyrics:      "[00:01.00]新歌词",
			CoverURL:    "https://example.com/c.jpg",
			CoverInfo:   "1200x1200 JPEG",
		},
	}

	// Only scrape cover & lyrics -> metadata fields MUST stay original and unaccepted!
	sc := buildStagedFromScrape(orig, cand, 92, "blob-123", []string{"cover", "lyrics"})
	if sc.Proposed.Title != "原歌名" || sc.Proposed.Artist != "原艺人" || sc.Proposed.Year != "2003" || sc.Proposed.Genre != "华语流行" {
		t.Fatalf("unselected fields should remain original, got %+v", sc.Proposed)
	}
	if sc.Proposed.Lyrics != "[00:01.00]新歌词" || sc.CoverTempBlob != "blob-123" {
		t.Fatalf("selected cover/lyrics should be applied, got lyrics=%q blob=%q", sc.Proposed.Lyrics, sc.CoverTempBlob)
	}
	if sc.AcceptedFields["title"] || sc.AcceptedFields["artist"] || !sc.AcceptedFields["cover"] || !sc.AcceptedFields["lyrics"] {
		t.Fatalf("unexpected accepted fields: %+v", sc.AcceptedFields)
	}

	// Only scrape lyrics without cover -> cover blob must NOT be attached
	scLrc := buildStagedFromScrape(orig, cand, 95, "blob-123", []string{"lyrics"})
	if scLrc.CoverTempBlob != "" || scLrc.AcceptedFields["cover"] {
		t.Fatalf("cover should not be staged when only lyrics selected, got blob=%q acc=%v", scLrc.CoverTempBlob, scLrc.AcceptedFields["cover"])
	}
}
