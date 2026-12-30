package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/download"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scanner"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/tagger"
)

func noFieldUpdates() model.FieldAcceptance {
	return model.FieldAcceptance{
		"title": false, "artist": false, "album": false, "album_artist": false,
		"year": false, "track_number": false, "disc_number": false, "genre": false,
		"lyrics": false, "cover": false,
	}
}

func pathInside(baseDir, target string) bool {
	absBase, err1 := filepath.Abs(baseDir)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(absBase), filepath.Clean(absTarget))
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func uniqueArchivePath(target string) string {
	ext := filepath.Ext(target)
	stem := strings.TrimSuffix(target, ext)
	for n := 2; n < 1000; n++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, n, ext)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return target
}

// archiveDownloadFile is the single archive path for automatic, manual and
// retry calls. It holds the same global write lock as manual commits/undo.
func (s *Server) archiveDownloadFile(ctx context.Context, req download.ArchiveRequest) (download.ArchiveResult, error) {
	for {
		if err := ctx.Err(); err != nil {
			return download.ArchiveResult{}, err
		}
		if s.tryStartCommit("archive", 1) {
			break
		}
		if err := func() error {
			t := time.NewTimer(300 * time.Millisecond)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}(); err != nil {
			return download.ArchiveResult{}, err
		}
	}
	defer s.finishCommit()

	tags := req.Tags
	if strings.TrimSpace(tags.Title) == "" || strings.TrimSpace(tags.Artist) == "" {
		return download.ArchiveResult{}, fmt.Errorf("元数据缺少歌名或歌手，无法归档")
	}
	info, err := os.Stat(req.DownloadPath)
	if err != nil || info.IsDir() {
		return download.ArchiveResult{}, fmt.Errorf("下载文件不存在")
	}

	roots, err := s.store.ListRoots()
	if err != nil {
		return download.ArchiveResult{}, err
	}
	var root *model.LibraryRoot
	for i := range roots {
		if roots[i].ID == req.RootID {
			root = &roots[i]
			break
		}
	}
	if root == nil {
		return download.ArchiveResult{}, fmt.Errorf("目标曲库根目录不存在")
	}
	if rootInfo, statErr := os.Stat(root.Path); statErr != nil || !rootInfo.IsDir() {
		return download.ArchiveResult{}, fmt.Errorf("目标曲库根目录不可用")
	}

	targetRel := tagger.FormatOrganizeRelPath(tagger.OrganizeOptions{
		Template:          req.Template,
		PrimaryArtistOnly: false,
	}, tags, filepath.Base(req.DownloadPath))
	targetAbs := filepath.Join(root.Path, filepath.FromSlash(targetRel))
	if !pathInside(root.Path, targetAbs) {
		return download.ArchiveResult{}, fmt.Errorf("归档路径超出目标曲库根目录")
	}
	if _, statErr := os.Stat(targetAbs); statErr == nil {
		if req.ConflictPolicy == "rename" {
			targetAbs = uniqueArchivePath(targetAbs)
		} else {
			return download.ArchiveResult{}, fmt.Errorf("%w: %s", download.ErrArchiveConflict, targetRel)
		}
	}

	settings, _ := s.store.GetSettings()
	batch, err := s.store.CreateCommitBatch("归档下载曲目", 1)
	if err != nil {
		return download.ArchiveResult{}, err
	}
	s.updateCommitProgress(0, 0, 0, filepath.Base(req.DownloadPath))
	finalPath, err := tagger.WriteAtomic(tagger.WriteRequest{
		FilePath:          req.DownloadPath,
		Tags:              tags,
		UpdateFields:      noFieldUpdates(),
		TargetPath:        targetAbs,
		StopCleanupDir:    root.Path,
		LyricsMode:        settings.LyricsMode,
		ArtistSeparator:   settings.ArtistSeparator,
		WriteMultiArtists: settings.WriteMultiArtists,
	})
	if err != nil {
		if strings.Contains(err.Error(), "IO_CONFLICT") {
			return download.ArchiveResult{}, fmt.Errorf("%w: %v", download.ErrArchiveConflict, err)
		}
		return download.ArchiveResult{}, err
	}

	track, err := scanner.IndexFile(ctx, s.store, *root, finalPath)
	if err != nil {
		// Best-effort rollback to the download directory if indexing fails.
		_, _ = tagger.WriteAtomic(tagger.WriteRequest{
			FilePath: finalPath, Tags: tags, UpdateFields: noFieldUpdates(), TargetPath: req.DownloadPath,
		})
		return download.ArchiveResult{}, fmt.Errorf("归档音频入库失败: %w", err)
	}
	track.Status = "committed"
	track.StageText = "已归档下载曲目"
	track.IsInbox = false
	track.FilenameMismatch, track.MismatchDetail = scraper.DetectFilenameTagMismatch(track.FileName, track.Title, track.Artist)
	if err := s.store.UpdateTrackAfterCommit(track); err != nil {
		return download.ArchiveResult{}, err
	}
	if err := s.store.AddUndoEntry(model.UndoEntry{
		BatchID:       batch.ID,
		TrackID:       track.ID,
		OrigPath:      req.DownloadPath,
		NewPath:       finalPath,
		OrigTags:      tags,
		OrigCoverMime: "__MOVE_ONLY__",
		HadCover:      track.HasCover,
	}); err != nil {
		return download.ArchiveResult{}, err
	}
	s.updateCommitProgress(1, 1, 0, filepath.Base(finalPath))
	if strings.TrimSpace(settings.SubsonicURL) != "" {
		go triggerSubsonicScan(settings)
	}
	s.jobs.Publish(model.SSEEvent{
		Type: "commit_update",
		Payload: map[string]any{
			"batch":     batch,
			"succeeded": 1,
			"failures":  []any{},
		},
	})
	if settings.AutoScrapeOnDownload {
		go s.MaybeAutoScrapeAdded("下载归档自动刮削", []string{track.ID}, true)
	}
	return download.ArchiveResult{TrackID: track.ID, TargetPath: finalPath, BatchID: batch.ID}, nil
}
