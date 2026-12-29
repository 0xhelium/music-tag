package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/tagger"
)

func (s *Server) handleDeleteTracks(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/整理归档，请等待完成后再删除曲目")
		return
	}

	var body struct {
		TrackIDs         []string `json:"track_ids"`
		DeleteFile       bool     `json:"delete_file"`
		DeleteSidecarLRC bool     `json:"delete_sidecar_lrc"`
		CleanupEmptyDirs bool     `json:"cleanup_empty_dirs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	if len(body.TrackIDs) == 0 {
		writeError(w, http.StatusBadRequest, "请先选择至少一首曲目")
		return
	}

	roots, _ := s.store.ListRoots()
	rootMap := make(map[string]model.LibraryRoot, len(roots))
	for _, rt := range roots {
		rootMap[rt.ID] = rt
	}

	delLog := logger.Module("delete")
	deletedCount := 0
	deletedFiles := 0
	removedDirs := 0
	failures := make([]map[string]string, 0)
	seen := make(map[string]struct{}, len(body.TrackIDs))

	for _, id := range body.TrackIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		tr, err := s.store.GetTrack(id)
		if err != nil || tr == nil {
			continue
		}

		if body.DeleteFile {
			if ok, pathErr := s.store.IsPathInsideAnyRoot(tr.FilePath); !ok || pathErr != nil {
				failures = append(failures, map[string]string{
					"track_id": tr.ID,
					"file":     tr.FileName,
					"error":    "文件路径超出受管曲库目录范围",
				})
				continue
			}

			if err := os.Remove(tr.FilePath); err != nil && !os.IsNotExist(err) {
				delLog.Warn("删除音频文件失败", "file", tr.FilePath, "error", err)
				failures = append(failures, map[string]string{
					"track_id": tr.ID,
					"file":     tr.FileName,
					"error":    err.Error(),
				})
				continue
			}
			deletedFiles++

			if body.DeleteSidecarLRC {
				stem := strings.TrimSuffix(tr.FilePath, filepath.Ext(tr.FilePath))
				for _, lrcExt := range []string{".lrc", ".LRC"} {
					lrcPath := stem + lrcExt
					if ok, _ := s.store.IsPathInsideAnyRoot(lrcPath); ok {
						_ = os.Remove(lrcPath)
					}
				}
			}

			if body.CleanupEmptyDirs {
				if rt, ok := rootMap[tr.RootID]; ok {
					removedDirs += tagger.CleanupEmptyDirs(filepath.Dir(tr.FilePath), rt.Path)
				}
			}
		}

		if err := s.store.DeleteTrack(tr.ID); err != nil {
			delLog.Error("移除曲库索引失败", "track_id", tr.ID, "file", tr.FileName, "error", err)
			failures = append(failures, map[string]string{
				"track_id": tr.ID,
				"file":     tr.FileName,
				"error":    err.Error(),
			})
			continue
		}
		deletedCount++
	}

	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		if refreshed, rErr := s.store.RefreshBatchJobCounts(latest.ID, ""); rErr == nil {
			s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: refreshed.ID, Payload: refreshed})
		}
	}
	s.jobs.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true, "deleted": deletedCount}})

	delLog.Info("曲目删除操作完成",
		"delete_file", body.DeleteFile,
		"deleted_count", deletedCount,
		"deleted_files", deletedFiles,
		"removed_dirs", removedDirs,
		"failed", len(failures),
	)

	// Optional Subsonic / Navidrome scan refresh when disk files were removed
	if deletedFiles > 0 {
		if settings, err := s.store.GetSettings(); err == nil && strings.TrimSpace(settings.SubsonicURL) != "" {
			go triggerSubsonicScan(settings)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"deleted_count": deletedCount,
		"deleted_files": deletedFiles,
		"removed_dirs":  removedDirs,
		"failures":      failures,
	})
}
