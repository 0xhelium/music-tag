package scanner

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
	"github.com/tagflow/music-tag/internal/tagger"
)

var SupportedExtensions = map[string]bool{
	".flac": true,
	".mp3":  true,
	".m4a":  true,
	".ogg":  true,
	".opus": true,
	".wav":  true,
	".aiff": true,
	".aif":  true,
	".wv":   true,
	".ape":  true,
	".wma":  true,
}

type ScanResult struct {
	RootID   string   `json:"root_id"`
	RootPath string   `json:"root_path"`
	Scanned  int      `json:"scanned"`
	Added    int      `json:"added"`
	AddedIDs []string `json:"added_ids,omitempty"`
	Updated  int      `json:"updated"`
	Skipped  int      `json:"skipped"`
	Removed  int      `json:"removed"`
	Errors   []string `json:"errors,omitempty"`
}

func ScanRoot(ctx context.Context, st *store.Store, root model.LibraryRoot, onProgress func(scanned int, currentFile string)) (ScanResult, error) {
	scanLog := logger.Module("scanner")
	start := time.Now()
	scanLog.Info("开始增量扫描曲库目录", "root", root.Name, "path", root.Path)

	res := ScanResult{
		RootID:   root.ID,
		RootPath: root.Path,
	}
	seen := make(map[string]struct{})

	walkErr := filepath.WalkDir(root.Path, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			res.Errors = append(res.Errors, p+": "+err.Error())
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			// Skip hidden / temp dirs
			if strings.HasPrefix(name, ".") && p != root.Path {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if !SupportedExtensions[ext] {
			return nil
		}
		// Skip our own temp files
		if strings.HasPrefix(d.Name(), ".tagflow-") {
			return nil
		}

		absPath, err := filepath.Abs(p)
		if err != nil {
			absPath = p
		}
		absPath = filepath.Clean(absPath)
		seen[absPath] = struct{}{}
		res.Scanned++

		info, err := d.Info()
		if err != nil {
			res.Errors = append(res.Errors, absPath+": "+err.Error())
			return nil
		}

		if onProgress != nil {
			onProgress(res.Scanned, d.Name())
		}

		// Incremental check: skip if mtime and file_size unchanged
		existing, _ := st.GetTrackByPath(absPath)
		if existing != nil && existing.ModTime == info.ModTime().Unix() && existing.FileSize == info.Size() {
			res.Skipped++
			return nil
		}

		meta, err := tagger.ReadMetadata(absPath)
		if err != nil {
			scanLog.Warn("读取音频元数据失败，已跳过", "file", d.Name(), "path", absPath, "error", err)
			res.Errors = append(res.Errors, d.Name()+": "+err.Error())
			return nil
		}

		tr := trackFromFile(root, absPath, info, meta)
		if existing != nil {
			tr.ID = existing.ID
			tr.Status = existing.Status
			tr.StageText = existing.StageText
			tr.IsInbox = existing.IsInbox
			res.Updated++
		} else {
			res.Added++
		}

		if err := st.UpsertTrack(tr); err != nil {
			res.Errors = append(res.Errors, d.Name()+": save index: "+err.Error())
		} else if existing == nil && tr.ID != "" {
			res.AddedIDs = append(res.AddedIDs, tr.ID)
		}
		return nil
	})

	if walkErr != nil {
		return res, walkErr
	}

	removed, err := st.PruneMissingTracksForRoot(root.ID, seen)
	if err == nil {
		res.Removed = removed
	}

	scanLog.Info("增量扫描完成",
		"root", root.Name,
		"scanned", res.Scanned,
		"added", res.Added,
		"updated", res.Updated,
		"skipped", res.Skipped,
		"removed", res.Removed,
		"errors", len(res.Errors),
		"elapsed_ms", time.Since(start).Milliseconds(),
	)
	return res, nil
}

func trackFromFile(root model.LibraryRoot, absPath string, info os.FileInfo, meta tagger.ReadResult) *model.Track {
	relDir, err := filepath.Rel(root.Path, filepath.Dir(absPath))
	if err != nil || relDir == "." {
		relDir = root.Name
	} else {
		relDir = filepath.ToSlash(filepath.Join(root.Name, relDir))
	}

	title := meta.Tags.Title
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))
	}
	fnMismatch, mismatchDetail := scraper.DetectFilenameTagMismatch(filepath.Base(absPath), meta.Tags.Title, meta.Tags.Artist)

	return &model.Track{
		RootID:           root.ID,
		FilePath:         absPath,
		FileName:         filepath.Base(absPath),
		DirName:          relDir,
		FileSize:         info.Size(),
		ModTime:          info.ModTime().Unix(),
		Format:           meta.Format,
		DurationMs:       meta.DurationMs,
		BitRate:          meta.BitRate,
		SampleRate:       meta.SampleRate,
		BitDepth:         meta.BitDepth,
		Title:            title,
		Artist:           meta.Tags.Artist,
		Album:            meta.Tags.Album,
		AlbumArtist:      meta.Tags.AlbumArtist,
		Year:             meta.Tags.Year,
		TrackNumber:      meta.Tags.TrackNumber,
		DiscNumber:       meta.Tags.DiscNumber,
		Genre:            meta.Tags.Genre,
		HasLyrics:        strings.TrimSpace(meta.Tags.Lyrics) != "",
		Lyrics:           meta.Tags.Lyrics,
		HasCover:         meta.HasCover,
		CoverWidth:       meta.CoverWidth,
		CoverHeight:      meta.CoverHeight,
		CoverBytes:       meta.CoverBytes,
		CoverMime:        meta.CoverMime,
		Status:           "idle",
		StageText:        "未处理",
		IsInbox:          true,
		FilenameMismatch: fnMismatch,
		MismatchDetail:   mismatchDetail,
	}
}

// IndexFile indexes one audio file inside a registered root without rescanning the whole library.
func IndexFile(ctx context.Context, st *store.Store, root model.LibraryRoot, absPath string) (*model.Track, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(absPath)
	if err != nil {
		return nil, err
	}
	absPath = filepath.Clean(absPath)
	ext := strings.ToLower(filepath.Ext(absPath))
	if !SupportedExtensions[ext] {
		return nil, fmt.Errorf("不支持的音频格式 (%s)", ext)
	}
	rel, err := filepath.Rel(root.Path, absPath)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("音频文件不在指定曲库根目录内")
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	meta, err := tagger.ReadMetadata(absPath)
	if err != nil {
		return nil, err
	}
	tr := trackFromFile(root, absPath, info, meta)
	if existing, _ := st.GetTrackByPath(absPath); existing != nil {
		tr.ID = existing.ID
		tr.Status = existing.Status
		tr.StageText = existing.StageText
		tr.IsInbox = existing.IsInbox
	}
	if err := st.UpsertTrack(tr); err != nil {
		return nil, err
	}
	indexed, err := st.GetTrack(tr.ID)
	if err != nil {
		return nil, err
	}
	return indexed, nil
}
