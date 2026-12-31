package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/store"
)

type BlobCacheStats struct {
	TotalFiles  int   `json:"total_files"`
	TotalBytes  int64 `json:"total_bytes"`
	StagedFiles int   `json:"staged_files"`
	StagedBytes int64 `json:"staged_bytes"`
	AvatarFiles int   `json:"avatar_files"`
	AvatarBytes int64 `json:"avatar_bytes"`
	UndoFiles   int   `json:"undo_files"`
	UndoBytes   int64 `json:"undo_bytes"`
	OrphanFiles int   `json:"orphan_files"`
	OrphanBytes int64 `json:"orphan_bytes"`
}

func (s *Server) inspectBlobCache() (BlobCacheStats, store.BlobReferences, []os.DirEntry, error) {
	refs, err := s.store.ListBlobReferences()
	if err != nil {
		return BlobCacheStats{}, refs, nil, err
	}
	entries, err := os.ReadDir(s.store.BlobsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return BlobCacheStats{}, refs, nil, nil
		}
		return BlobCacheStats{}, refs, nil, err
	}

	var st BlobCacheStats
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		sz := info.Size()
		name := e.Name()
		st.TotalFiles++
		st.TotalBytes += sz

		switch {
		case refs.Staged[name]:
			st.StagedFiles++
			st.StagedBytes += sz
		case refs.Avatars[name]:
			st.AvatarFiles++
			st.AvatarBytes += sz
		case refs.ActiveUndo[name]:
			st.UndoFiles++
			st.UndoBytes += sz
		default:
			st.OrphanFiles++
			st.OrphanBytes += sz
		}
	}
	return st, refs, entries, nil
}

func (s *Server) handleGetBlobStats(w http.ResponseWriter, r *http.Request) {
	st, _, _, err := s.inspectBlobCache()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleGCBlobs(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/回滚，请等待完成后再清理缓存")
		return
	}

	var body struct {
		IncludeUndoSnapshots bool `json:"include_undo_snapshots"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	_, refs, entries, err := s.inspectBlobCache()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	blobsDir := s.store.BlobsDir()
	removedFiles := 0
	var freedBytes int64

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// Never delete blobs referenced by staged changes or cached artist avatars
		if refs.Staged[name] || refs.Avatars[name] {
			continue
		}
		if refs.ActiveUndo[name] && !body.IncludeUndoSnapshots {
			continue
		}
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		if rmErr := os.Remove(filepath.Join(blobsDir, name)); rmErr == nil {
			removedFiles++
			freedBytes += info.Size()
		}
	}

	if body.IncludeUndoSnapshots {
		_ = s.store.ClearUndoCoverBlobs()
	}

	afterStats, _, _, _ := s.inspectBlobCache()
	logger.Module("cleanup").Info("图片缓存清理完成",
		"removed_files", removedFiles,
		"freed_bytes", freedBytes,
		"include_undo", body.IncludeUndoSnapshots,
		"remaining_files", afterStats.TotalFiles,
	)

	writeJSON(w, http.StatusOK, map[string]any{
		"removed_files": removedFiles,
		"freed_bytes":   freedBytes,
		"stats":         afterStats,
	})
}
