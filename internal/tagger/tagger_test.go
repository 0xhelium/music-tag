package tagger

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/tagflow/music-tag/internal/model"
)

func createTestWAV(t *testing.T, p string) {
	t.Helper()
	const sampleRate = 22050
	numSamples := sampleRate
	dataSize := numSamples * 2
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	_, _ = f.Write([]byte("RIFF"))
	_ = binary.Write(f, binary.LittleEndian, uint32(36+dataSize))
	_, _ = f.Write([]byte("WAVE"))
	_, _ = f.Write([]byte("fmt "))
	_ = binary.Write(f, binary.LittleEndian, uint32(16))
	_ = binary.Write(f, binary.LittleEndian, uint16(1))
	_ = binary.Write(f, binary.LittleEndian, uint16(1))
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(f, binary.LittleEndian, uint16(2))
	_ = binary.Write(f, binary.LittleEndian, uint16(16))
	_, _ = f.Write([]byte("data"))
	_ = binary.Write(f, binary.LittleEndian, uint32(dataSize))

	buf := make([]byte, dataSize)
	for i := 0; i < numSamples; i++ {
		v := int16(math.Sin(2*math.Pi*440*float64(i)/sampleRate) * 6000)
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(v))
	}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
}

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 79, G: 70, B: 229, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWriteAtomicAndReadMetadata(t *testing.T) {
	dir := t.TempDir()
	wavPath := filepath.Join(dir, "01_周杰伦_晴天(无损).wav")
	createTestWAV(t, wavPath)

	coverBytes := makeTestPNG(t)

	newPath, err := WriteAtomic(WriteRequest{
		FilePath: wavPath,
		Tags: model.TagFields{
			Title:       "晴天",
			Artist:      "周杰伦",
			Album:       "叶惠美",
			AlbumArtist: "周杰伦",
			Year:        "2003",
			TrackNumber: "3/11",
			Lyrics:      "[00:00.00]故事的小黄花",
		},
		CoverBytes:     coverBytes,
		LyricsMode:     "embedded",
		TargetFileName: "03 - 晴天",
	})
	if err != nil {
		t.Fatalf("WriteAtomic failed: %v", err)
	}
	if filepath.Base(newPath) != "03 - 晴天.wav" {
		t.Fatalf("expected renamed file '03 - 晴天.wav', got %q", filepath.Base(newPath))
	}

	meta, err := ReadMetadata(newPath)
	if err != nil {
		t.Fatalf("ReadMetadata failed: %v", err)
	}
	if meta.Tags.Title != "晴天" || meta.Tags.Artist != "周杰伦" || meta.Tags.Album != "叶惠美" {
		t.Fatalf("unexpected tags read back: %+v", meta.Tags)
	}
	if meta.Tags.Year != "2003" {
		t.Fatalf("expected year 2003, got %q", meta.Tags.Year)
	}
	if !meta.HasCover || meta.CoverWidth != 16 || meta.CoverHeight != 16 {
		t.Fatalf("expected embedded 16x16 cover, got has=%v %dx%d", meta.HasCover, meta.CoverWidth, meta.CoverHeight)
	}
	if meta.DurationMs < 900 || meta.DurationMs > 1100 {
		t.Fatalf("expected ~1000ms duration, got %dms", meta.DurationMs)
	}
}

func TestFormatOrganizeRelPath(t *testing.T) {
	rel := FormatOrganizeRelPath(OrganizeOptions{
		Template:          "{album_artist}/{year} - {album}/{track} - {title}",
		PrimaryArtistOnly: true,
	}, model.TagFields{
		Title:       "晴天",
		Artist:      "周杰伦 / 合唱",
		Album:       "叶惠美",
		Year:        "2003-07-31",
		TrackNumber: "3/11",
	}, "raw.flac")
	want := "周杰伦/2003 - 叶惠美/03 - 晴天.flac"
	if rel != want {
		t.Fatalf("got %q, want %q", rel, want)
	}

	// Trailing dot artist (G.E.M.) + missing year should still produce valid Windows path
	rel2 := FormatOrganizeRelPath(OrganizeOptions{
		Template:          "{album_artist}/{year} - {album}/{track} - {title}",
		PrimaryArtistOnly: true,
	}, model.TagFields{
		Title:  "泡沫",
		Artist: "G.E.M.",
		Album:  "Xposed",
	}, "song.mp3")
	want2 := "G.E.M/Xposed/泡沫.mp3"
	if rel2 != want2 {
		t.Fatalf("got %q, want %q", rel2, want2)
	}
}

func TestPureMoveZeroCopyFastPath(t *testing.T) {
	root := t.TempDir()
	srcDir := filepath.Join(root, "Inbox")
	_ = os.MkdirAll(srcDir, 0o755)
	srcPath := filepath.Join(srcDir, "raw.wav")
	createTestWAV(t, srcPath)

	origInfo, err := os.Stat(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	origMod := origInfo.ModTime()

	dstPath := filepath.Join(root, "周杰伦", "叶惠美", "03 - 晴天.wav")
	finalPath, err := WriteAtomic(WriteRequest{
		FilePath: srcPath,
		UpdateFields: model.FieldAcceptance{
			"title": false, "artist": false, "album": false, "album_artist": false,
			"year": false, "track_number": false, "disc_number": false, "genre": false,
			"lyrics": false, "cover": false,
		},
		TargetPath:     dstPath,
		StopCleanupDir: root,
	})
	if err != nil {
		t.Fatalf("pure move failed: %v", err)
	}
	if finalPath != dstPath {
		t.Fatalf("expected %q, got %q", dstPath, finalPath)
	}
	newInfo, err := os.Stat(dstPath)
	if err != nil {
		t.Fatalf("moved file missing: %v", err)
	}
	// Zero-copy os.Rename preserves exact original ModTime and Size
	if !newInfo.ModTime().Equal(origMod) || newInfo.Size() != origInfo.Size() {
		t.Fatalf("expected zero-copy rename preserving modtime/size, got mod=%v want=%v", newInfo.ModTime(), origMod)
	}
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		t.Fatalf("expected empty Inbox dir to be cleaned up, err=%v", err)
	}
}
