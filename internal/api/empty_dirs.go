package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scanner"
)

type EmptyDirCandidate struct {
	RootID        string   `json:"root_id"`
	RootName      string   `json:"root_name"`
	Path          string   `json:"path"`
	RelPath       string   `json:"rel_path"`
	Depth         int      `json:"depth"`
	Reason        string   `json:"reason"`
	LeftoverFiles []string `json:"leftover_files,omitempty"`
}

var osJunkFiles = map[string]bool{
	".ds_store":   true,
	"thumbs.db":   true,
	"desktop.ini": true,
}

var nonAudioLeftoverExts = map[string]bool{
	".lrc":  true,
	".txt":  true,
	".nfo":  true,
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".webp": true,
	".bmp":  true,
	".gif":  true,
	".cue":  true,
	".log":  true,
	".m3u":  true,
	".m3u8": true,
	".sfv":  true,
}

func isIgnoredSystemDirName(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	low := strings.ToLower(name)
	return low == "@eadir" || low == "#recycle" || low == "$recycle.bin" || low == "system volume information"
}

func classifyRemovableFile(name string, includeNonAudio bool) (removable bool, isNonAudioLeftover bool) {
	low := strings.ToLower(strings.TrimSpace(name))
	if osJunkFiles[low] {
		return true, false
	}
	ext := strings.ToLower(filepath.Ext(low))
	if scanner.SupportedExtensions[ext] {
		return false, false
	}
	if includeNonAudio && nonAudioLeftoverExts[ext] {
		return true, true
	}
	return false, false
}

// scanRootEmptyDirs performs a bottom-up traversal of root.Path and collects all removable empty
// subdirectories (strictly excluding root.Path itself and hidden/system dirs).
func scanRootEmptyDirs(root model.LibraryRoot, includeNonAudio bool) ([]EmptyDirCandidate, error) {
	absRoot, err := filepath.Abs(root.Path)
	if err != nil {
		return nil, err
	}
	absRoot = filepath.Clean(absRoot)

	var found []EmptyDirCandidate

	var walk func(dir string, depth int) (isRemovable bool)
	walk = func(dir string, depth int) bool {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}

		allSubdirsRemovable := true
		allFilesRemovable := true
		hasSubdirs := false
		hasJunk := false
		hasNonAudio := false
		var leftovers []string

		for _, e := range entries {
			name := e.Name()
			full := filepath.Join(dir, name)
			if e.Type()&os.ModeSymlink != 0 {
				// Never treat symlinks as empty or follow them
				allFilesRemovable = false
				continue
			}
			if e.IsDir() {
				if isIgnoredSystemDirName(name) {
					allSubdirsRemovable = false
					continue
				}
				hasSubdirs = true
				if !walk(full, depth+1) {
					allSubdirsRemovable = false
				}
				continue
			}
			rem, isLeftover := classifyRemovableFile(name, includeNonAudio)
			if !rem {
				allFilesRemovable = false
				continue
			}
			if isLeftover {
				hasNonAudio = true
			} else {
				hasJunk = true
			}
			leftovers = append(leftovers, name)
		}

		if depth == 0 {
			// Strictly never mark library root itself as removable
			return false
		}

		if !allSubdirsRemovable || !allFilesRemovable {
			return false
		}

		rel, err := filepath.Rel(absRoot, dir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return false
		}
		displayRel := filepath.ToSlash(filepath.Join(root.Name, rel))

		reason := "完全空目录"
		switch {
		case hasNonAudio:
			reason = "无音频（仅剩封面/歌词等残留）"
		case hasJunk && !hasSubdirs:
			reason = "仅含系统垃圾文件"
		case hasSubdirs && !hasJunk:
			reason = "仅含空子目录"
		case hasSubdirs && hasJunk:
			reason = "仅含空子目录与系统垃圾"
		}

		found = append(found, EmptyDirCandidate{
			RootID:        root.ID,
			RootName:      root.Name,
			Path:          dir,
			RelPath:       displayRel,
			Depth:         depth,
			Reason:        reason,
			LeftoverFiles: leftovers,
		})
		return true
	}

	walk(absRoot, 0)
	return found, nil
}

func (s *Server) handlePreviewEmptyDirs(w http.ResponseWriter, r *http.Request) {
	rootID := strings.TrimSpace(r.URL.Query().Get("root_id"))
	inc := r.URL.Query().Get("include_non_audio")
	includeNonAudio := inc == "1" || strings.EqualFold(inc, "true")

	roots, err := s.store.ListRoots()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	all := make([]EmptyDirCandidate, 0)
	for _, root := range roots {
		if rootID != "" && root.ID != rootID {
			continue
		}
		info, statErr := os.Stat(root.Path)
		if statErr != nil || !info.IsDir() {
			continue
		}
		items, scanErr := scanRootEmptyDirs(root, includeNonAudio)
		if scanErr != nil {
			continue
		}
		all = append(all, items...)
	}

	sort.Slice(all, func(i, j int) bool {
		return all[i].RelPath < all[j].RelPath
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"include_non_audio": includeNonAudio,
		"total":             len(all),
		"dirs":              all,
	})
}

func (s *Server) handleCleanEmptyDirs(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/整理归档，请等待完成后再清理空目录")
		return
	}

	var body struct {
		Paths           []string `json:"paths"`
		IncludeNonAudio bool     `json:"include_non_audio"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	if len(body.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "请先选择至少一个需要清理的空目录")
		return
	}

	roots, err := s.store.ListRoots()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	absRoots := make([]string, 0, len(roots))
	for _, root := range roots {
		if abs, aErr := filepath.Abs(root.Path); aErr == nil {
			absRoots = append(absRoots, filepath.Clean(abs))
		}
	}

	// Deduplicate and sort deepest-first so nested child directories are deleted before parents
	seen := make(map[string]bool)
	uniquePaths := make([]string, 0, len(body.Paths))
	for _, p := range body.Paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		abs, aErr := filepath.Abs(p)
		if aErr != nil {
			continue
		}
		abs = filepath.Clean(abs)
		if seen[abs] {
			continue
		}
		seen[abs] = true
		uniquePaths = append(uniquePaths, abs)
	}
	sort.Slice(uniquePaths, func(i, j int) bool {
		di := strings.Count(filepath.ToSlash(uniquePaths[i]), "/")
		dj := strings.Count(filepath.ToSlash(uniquePaths[j]), "/")
		if di != dj {
			return di > dj
		}
		return len(uniquePaths[i]) > len(uniquePaths[j])
	})

	removed := make([]string, 0)
	skipped := make([]map[string]string, 0)

	for _, dir := range uniquePaths {
		// Verify directory is strictly inside a registered library root (never root itself or outside)
		insideAny := false
		for _, rootPath := range absRoots {
			if pathInside(rootPath, dir) {
				insideAny = true
				break
			}
		}
		if !insideAny {
			skipped = append(skipped, map[string]string{"path": dir, "reason": "目录不在已登记曲库范围内或为曲库根目录，已拒绝删除"})
			continue
		}
		if isIgnoredSystemDirName(filepath.Base(dir)) {
			skipped = append(skipped, map[string]string{"path": dir, "reason": "隐藏/系统目录已保护跳过"})
			continue
		}

		entries, rErr := os.ReadDir(dir)
		if rErr != nil {
			if os.IsNotExist(rErr) {
				continue
			}
			skipped = append(skipped, map[string]string{"path": dir, "reason": rErr.Error()})
			continue
		}

		// Re-verify live contents before removing anything
		safeToDelete := true
		var filesToRemove []string
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				safeToDelete = false
				break
			}
			rem, _ := classifyRemovableFile(e.Name(), body.IncludeNonAudio)
			if !rem {
				safeToDelete = false
				break
			}
			filesToRemove = append(filesToRemove, filepath.Join(dir, e.Name()))
		}
		if !safeToDelete {
			skipped = append(skipped, map[string]string{"path": dir, "reason": "目录非空或包含受保护文件，已安全跳过"})
			continue
		}

		for _, f := range filesToRemove {
			_ = os.Remove(f)
		}
		if err := os.Remove(dir); err != nil {
			skipped = append(skipped, map[string]string{"path": dir, "reason": err.Error()})
			continue
		}
		removed = append(removed, dir)
	}

	if len(removed) > 0 {
		s.jobs.Publish(model.SSEEvent{
			Type:    "scan_update",
			Payload: map[string]any{"done": true, "empty_dirs_removed": len(removed)},
		})
	}

	logger.Module("cleanup").Info("空目录清理完成",
		"removed", len(removed),
		"skipped", len(skipped),
		"include_non_audio", body.IncludeNonAudio,
	)

	writeJSON(w, http.StatusOK, map[string]any{
		"removed_count": len(removed),
		"removed_paths": removed,
		"skipped":       skipped,
	})
}
