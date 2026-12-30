package tagger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tagflow/music-tag/internal/model"
	"go.senan.xyz/taglib"
)

type ReadResult struct {
	Format      string
	DurationMs  int64
	BitRate     uint
	SampleRate  uint
	BitDepth    uint
	Tags        model.TagFields
	HasCover    bool
	CoverWidth  int
	CoverHeight int
	CoverBytes  int
	CoverMime   string
}

func ReadMetadata(filePath string) (ReadResult, error) {
	var res ReadResult
	props, err := taglib.ReadProperties(filePath)
	if err != nil {
		return res, fmt.Errorf("read properties: %w", err)
	}
	tags, err := taglib.ReadTags(filePath)
	if err != nil {
		return res, fmt.Errorf("read tags: %w", err)
	}

	res.Format = strings.ToUpper(props.Format)
	if props.InnerCodec != "" && !strings.EqualFold(props.InnerCodec, props.Format) {
		res.Format = strings.ToUpper(props.Format + "/" + props.InnerCodec)
	}
	res.DurationMs = props.Length.Milliseconds()
	res.BitRate = props.BitRate
	res.SampleRate = props.SampleRate
	res.BitDepth = props.BitDepth

	res.Tags = model.TagFields{
		Title:       firstTag(tags, taglib.Title),
		Artist:      joinTag(tags, taglib.Artist),
		Album:       firstTag(tags, taglib.Album),
		AlbumArtist: firstTag(tags, taglib.AlbumArtist),
		Year:        firstTag(tags, taglib.Date),
		TrackNumber: firstTag(tags, taglib.TrackNumber),
		DiscNumber:  firstTag(tags, taglib.DiscNumber),
		Genre:       joinTag(tags, taglib.Genre),
		Lyrics:      firstTag(tags, taglib.Lyrics),
	}

	// Also check sidecar .lrc if embedded lyrics absent
	if res.Tags.Lyrics == "" {
		sidecar := strings.TrimSuffix(filePath, filepath.Ext(filePath)) + ".lrc"
		if b, err := os.ReadFile(sidecar); err == nil && len(bytes.TrimSpace(b)) > 0 {
			res.Tags.Lyrics = string(b)
		}
	}

	if len(props.Images) > 0 {
		res.HasCover = true
		res.CoverMime = props.Images[0].MIMEType
		imgBytes, imgMime, _ := ReadCover(filePath)
		if len(imgBytes) > 0 {
			res.CoverBytes = len(imgBytes)
			if w, h, _, ok := DecodeImageDimensions(imgBytes); ok {
				res.CoverWidth = w
				res.CoverHeight = h
			}
			if res.CoverMime == "" || res.CoverMime == "application/octet-stream" {
				res.CoverMime = imgMime
			}
		}
	}

	return res, nil
}

func ReadCover(filePath string) ([]byte, string, error) {
	imgBytes, err := taglib.ReadImage(filePath)
	if err == nil && len(imgBytes) > 0 {
		return imgBytes, detectImageMime(imgBytes), nil
	}
	// Fallback: inspect other embedded image slots if index 0 is empty
	if props, pErr := taglib.ReadProperties(filePath); pErr == nil && len(props.Images) > 0 {
		for i := range props.Images {
			if b, rErr := taglib.ReadImageOptions(filePath, i); rErr == nil && len(b) > 0 {
				mime := props.Images[i].MIMEType
				if mime == "" || mime == "application/octet-stream" {
					mime = detectImageMime(b)
				}
				return b, mime, nil
			}
		}
	}
	return nil, "", err
}

func detectImageMime(b []byte) string {
	if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		return "image/webp"
	}
	mime := http.DetectContentType(b)
	if mime == "application/octet-stream" && len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF {
		return "image/jpeg"
	}
	return mime
}

// DecodeImageDimensions supports JPEG, PNG, GIF (stdlib) and WebP VP8/VP8L/VP8X headers.
func DecodeImageDimensions(b []byte) (width, height int, format string, ok bool) {
	if cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(b)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		return cfg.Width, cfg.Height, strings.ToUpper(fmtName), true
	}
	// Basic WebP header parser (RIFF....WEBP + VP8X / VP8L / VP8 )
	if len(b) >= 30 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		chunk := string(b[12:16])
		switch chunk {
		case "VP8X":
			w := int(b[24]) | int(b[25])<<8 | int(b[26])<<16 + 1
			h := int(b[27]) | int(b[28])<<8 | int(b[29])<<16 + 1
			return w, h, "WEBP", true
		case "VP8L":
			bits := uint32(b[21]) | uint32(b[22])<<8 | uint32(b[23])<<16 | uint32(b[24])<<24
			w := int(bits&0x3FFF) + 1
			h := int((bits>>14)&0x3FFF) + 1
			return w, h, "WEBP", true
		case "VP8 ":
			if len(b) >= 30 {
				w := int(b[26]) | int(b[27]&0x3F)<<8
				h := int(b[28]) | int(b[29]&0x3F)<<8
				return w, h, "WEBP", true
			}
		}
		return 0, 0, "WEBP", true
	}
	return 0, 0, "", false
}

func SaveBlob(blobsDir string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	dst := filepath.Join(blobsDir, hash)
	if _, err := os.Stat(dst); err == nil {
		return hash, nil
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return "", err
	}
	return hash, nil
}

func LoadBlob(blobsDir, hash string) ([]byte, error) {
	if hash == "" {
		return nil, nil
	}
	return os.ReadFile(filepath.Join(blobsDir, filepath.Base(hash)))
}

type WriteRequest struct {
	FilePath          string
	Tags              model.TagFields
	UpdateFields      model.FieldAcceptance
	CoverBytes        []byte
	ClearCover        bool
	LyricsMode        string // embedded | sidecar | both
	ArtistSeparator   string // optional: " / " | "/" | "; "
	WriteMultiArtists bool   // when true, also write multi-valued ARTISTS tag for Navidrome/Jellyfin
	TargetFileName    string // optional new filename (same directory)
	TargetPath        string // optional full target path (supports cross-directory archive/move)
	StopCleanupDir    string // library root dir; if set and moved cross-dir, prune empty old dirs up to this root
}

// NeedsTagOrCoverWrite reports whether WriteRequest modifies audio tags or embedded artwork.
// When false, WriteAtomic can take the zero-copy os.Rename fast path for pure moves/renames.
func NeedsTagOrCoverWrite(req WriteRequest) bool {
	if req.ClearCover {
		return true
	}
	if req.UpdateFields == nil {
		return true
	}
	for k, accepted := range req.UpdateFields {
		if !accepted {
			continue
		}
		if k == "cover" {
			if len(req.CoverBytes) > 0 {
				return true
			}
			continue
		}
		return true
	}
	return false
}

// WriteAtomic writes tags and optional cover to a temp copy in the destination directory,
// verifies the written file is still readable by TagLib, then atomically replaces/moves the target file.
// For pure move/rename requests with no tag or cover changes, it uses a zero-copy os.Rename fast path.
func WriteAtomic(req WriteRequest) (finalPath string, err error) {
	origPath := filepath.Clean(req.FilePath)
	origDir := filepath.Dir(origPath)
	ext := filepath.Ext(origPath)

	info, err := os.Stat(origPath)
	if err != nil {
		return origPath, classifyIOError(err)
	}

	targetPath := origPath
	if strings.TrimSpace(req.TargetPath) != "" {
		targetPath = filepath.Clean(req.TargetPath)
		if !strings.HasSuffix(strings.ToLower(targetPath), strings.ToLower(ext)) {
			targetPath += ext
		}
	} else if req.TargetFileName != "" {
		safeName := sanitizeFileName(req.TargetFileName)
		if safeName != "" {
			if !strings.HasSuffix(strings.ToLower(safeName), strings.ToLower(ext)) {
				safeName += ext
			}
			targetPath = filepath.Join(origDir, safeName)
		}
	}

	targetDir := filepath.Dir(targetPath)
	if targetPath != origPath {
		// Prevent overwriting an unrelated existing file (allow case-only rename on Windows/macOS)
		if !isSamePathCaseAware(targetPath, origPath) {
			if _, statErr := os.Stat(targetPath); statErr == nil {
				return origPath, fmt.Errorf("IO_CONFLICT: 目标路径已存在同名文件 (%s)", filepath.Base(targetPath))
			}
		}
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return origPath, classifyIOError(err)
		}
	}

	// Zero-copy fast path for pure directory organize / rename (no tags or cover modified)
	if !NeedsTagOrCoverWrite(req) {
		if targetPath == origPath {
			return origPath, nil
		}
		if err := fastMoveFile(origPath, targetPath); err != nil {
			return origPath, classifyIOError(err)
		}
		// Move sidecar .lrc if present alongside original audio
		origLrc := strings.TrimSuffix(origPath, ext) + ".lrc"
		newLrc := strings.TrimSuffix(targetPath, ext) + ".lrc"
		if _, lrcErr := os.Stat(origLrc); lrcErr == nil && origLrc != newLrc {
			_ = fastMoveFile(origLrc, newLrc)
		}
		if req.StopCleanupDir != "" && origDir != targetDir {
			CleanupEmptyDirs(origDir, req.StopCleanupDir)
		}
		return targetPath, nil
	}

	// Create temp file in targetDir so final rename is always same-filesystem (avoids Docker/NAS EXDEV)
	tmpFile, err := os.CreateTemp(targetDir, ".tagflow-tmp-*"+ext)
	if err != nil {
		return origPath, classifyIOError(err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	src, err := os.Open(origPath)
	if err != nil {
		_ = tmpFile.Close()
		return origPath, classifyIOError(err)
	}
	if _, err := io.Copy(tmpFile, src); err != nil {
		_ = src.Close()
		_ = tmpFile.Close()
		return origPath, classifyIOError(err)
	}
	_ = src.Close()
	if err := tmpFile.Close(); err != nil {
		return origPath, classifyIOError(err)
	}

	// Preserve file permissions where supported
	_ = os.Chmod(tmpPath, info.Mode())

	// Build tag map merging existing tags with accepted updates
	existingTags, err := taglib.ReadTags(tmpPath)
	if err != nil {
		existingTags = map[string][]string{}
	}

	setOrKeep := func(fieldKey, tagKey, val string) {
		if req.UpdateFields != nil {
			if ok, exists := req.UpdateFields[fieldKey]; exists && !ok {
				return
			}
		}
		v := strings.TrimSpace(val)
		if v == "" {
			delete(existingTags, tagKey)
		} else {
			existingTags[tagKey] = []string{v}
		}
	}

	setOrKeep("title", taglib.Title, req.Tags.Title)
	setOrKeep("artist", taglib.Artist, req.Tags.Artist)
	// Write standard multi-valued ARTISTS tag alongside display ARTIST when enabled (for Navidrome/Jellyfin)
	artistAccepted := req.UpdateFields == nil || req.UpdateFields["artist"]
	if artistAccepted && req.WriteMultiArtists {
		parts := SplitArtists(req.Tags.Artist)
		if len(parts) > 1 {
			existingTags[taglib.Artists] = parts
		} else {
			delete(existingTags, taglib.Artists)
		}
	}
	setOrKeep("album", taglib.Album, req.Tags.Album)
	setOrKeep("album_artist", taglib.AlbumArtist, req.Tags.AlbumArtist)
	setOrKeep("year", taglib.Date, req.Tags.Year)
	setOrKeep("track_number", taglib.TrackNumber, req.Tags.TrackNumber)
	setOrKeep("disc_number", taglib.DiscNumber, req.Tags.DiscNumber)
	setOrKeep("genre", taglib.Genre, req.Tags.Genre)

	lyricsAccepted := req.UpdateFields == nil || req.UpdateFields["lyrics"]
	lyricsMode := req.LyricsMode
	if lyricsMode == "" {
		lyricsMode = "embedded"
	}
	if lyricsAccepted && (lyricsMode == "embedded" || lyricsMode == "both") {
		setOrKeep("lyrics", taglib.Lyrics, req.Tags.Lyrics)
	}

	if err := taglib.WriteTags(tmpPath, existingTags, taglib.Clear); err != nil {
		return origPath, fmt.Errorf("write tags: %w", err)
	}

	coverAccepted := req.UpdateFields == nil || req.UpdateFields["cover"]
	if coverAccepted {
		if req.ClearCover {
			if err := taglib.WriteImage(tmpPath, nil); err != nil {
				return origPath, fmt.Errorf("clear cover: %w", err)
			}
		} else if len(req.CoverBytes) > 0 {
			if err := taglib.WriteImage(tmpPath, req.CoverBytes); err != nil {
				return origPath, fmt.Errorf("write cover: %w", err)
			}
		}
	}

	// Verify written file header/properties integrity before replacing original
	if _, err := taglib.ReadProperties(tmpPath); err != nil {
		return origPath, fmt.Errorf("verify written audio integrity failed: %w", err)
	}

	// Replace or move atomically
	if targetPath == origPath || isSamePathCaseAware(targetPath, origPath) {
		if err := replaceFile(tmpPath, targetPath); err != nil {
			return origPath, classifyIOError(err)
		}
		cleanupTmp = false
		if targetPath != origPath {
			// Case-only rename on case-sensitive FS
			if _, statErr := os.Stat(origPath); statErr == nil && !sameFileInfo(origPath, targetPath) {
				_ = os.Remove(origPath)
			}
		}
	} else {
		if err := os.Rename(tmpPath, targetPath); err != nil {
			return origPath, classifyIOError(err)
		}
		cleanupTmp = false
		_ = os.Remove(origPath)

		// Move existing sidecar .lrc if present alongside original audio
		origLrc := strings.TrimSuffix(origPath, ext) + ".lrc"
		newLrc := strings.TrimSuffix(targetPath, ext) + ".lrc"
		if _, lrcErr := os.Stat(origLrc); lrcErr == nil && origLrc != newLrc {
			_ = os.Rename(origLrc, newLrc)
		}

		// Clean up empty leftover source directories up to library root
		if req.StopCleanupDir != "" && origDir != targetDir {
			CleanupEmptyDirs(origDir, req.StopCleanupDir)
		}
	}

	// Sidecar .lrc if configured
	if lyricsAccepted && strings.TrimSpace(req.Tags.Lyrics) != "" && (lyricsMode == "sidecar" || lyricsMode == "both") {
		lrcPath := strings.TrimSuffix(targetPath, filepath.Ext(targetPath)) + ".lrc"
		_ = os.WriteFile(lrcPath, []byte(req.Tags.Lyrics), 0o644)
	}

	return targetPath, nil
}

func sameFileInfo(a, b string) bool {
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return os.SameFile(ia, ib)
}

// fastMoveFile performs a zero-copy os.Rename on the same filesystem (including two-step
// case-only renames on case-insensitive FS) and automatically falls back to copy+replace+remove
// only when crossing filesystems/mount points (e.g. Docker/NAS EXDEV).
func fastMoveFile(srcPath, dstPath string) error {
	if srcPath == dstPath {
		return nil
	}
	// Handle case-only rename safely on Windows/macOS via a temp sibling name (still zero-copy)
	if isSamePathCaseAware(srcPath, dstPath) {
		tmpName := srcPath + ".tagflow-case-tmp"
		if err := os.Rename(srcPath, tmpName); err != nil {
			return err
		}
		if err := os.Rename(tmpName, dstPath); err != nil {
			_ = os.Rename(tmpName, srcPath)
			return err
		}
		return nil
	}
	if err := os.Rename(srcPath, dstPath); err == nil {
		return nil
	}
	// Cross-device fallback: copy to temp in target dir -> atomic rename -> remove source
	info, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(dstPath), ".tagflow-move-*"+filepath.Ext(dstPath))
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	src, err := os.Open(srcPath)
	if err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	_, copyErr := io.Copy(tmpFile, src)
	_ = src.Close()
	closeErr := tmpFile.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	_ = os.Chmod(tmpPath, info.Mode())
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Remove(srcPath)
	return nil
}

func replaceFile(tmpPath, dstPath string) error {
	// Try direct rename first (atomic on POSIX)
	if err := os.Rename(tmpPath, dstPath); err == nil {
		return nil
	}
	// Windows fallback: swap via backup file so original is never lost
	bakPath := dstPath + ".tagflow-bak"
	_ = os.Remove(bakPath)
	if err := os.Rename(dstPath, bakPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Rename(bakPath, dstPath)
		return err
	}
	_ = os.Remove(bakPath)
	return nil
}

func classifyIOError(err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("IO_PERMISSION: 文件或目录无写权限，请检查只读属性或 Docker PUID/PGID (%w)", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("IO_NOT_FOUND: 音频文件不存在或已被外部移动 (%w)", err)
	}
	return fmt.Errorf("IO_ERROR: %w", err)
}

func sanitizeFileName(name string) string {
	name = strings.TrimSpace(name)
	replacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "：", "*", "_",
		"?", "？", "\"", "'", "<", "《", ">", "》", "|", "_",
	)
	name = replacer.Replace(name)
	name = strings.Trim(name, ". ")
	return name
}

func firstTag(m map[string][]string, key string) string {
	if vals, ok := m[key]; ok && len(vals) > 0 {
		return strings.TrimSpace(vals[0])
	}
	return ""
}

func joinTag(m map[string][]string, key string) string {
	if vals, ok := m[key]; ok && len(vals) > 0 {
		var clean []string
		for _, v := range vals {
			v = strings.TrimSpace(v)
			if v != "" {
				clean = append(clean, v)
			}
		}
		return strings.Join(clean, " / ")
	}
	return ""
}

func FormatRenamePreview(template string, tags model.TagFields, origFileName string) string {
	ext := filepath.Ext(origFileName)
	if strings.TrimSpace(template) == "" {
		return origFileName
	}
	trackNum := strings.TrimSpace(tags.TrackNumber)
	if idx := strings.Index(trackNum, "/"); idx > 0 {
		trackNum = trackNum[:idx]
	}
	if len(trackNum) == 1 {
		trackNum = "0" + trackNum
	}
	r := strings.NewReplacer(
		"{title}", nonEmpty(tags.Title, "Unknown"),
		"{artist}", nonEmpty(tags.Artist, "Unknown Artist"),
		"{album}", nonEmpty(tags.Album, "Unknown Album"),
		"{year}", nonEmpty(tags.Year, "0000"),
		"{track}", nonEmpty(trackNum, "00"),
	)
	out := sanitizeFileName(r.Replace(template))
	if out == "" {
		return origFileName
	}
	return out + ext
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return fallback
}
