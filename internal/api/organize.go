package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/tagger"
)

type organizeReq struct {
	TrackIDs          []string `json:"track_ids"`
	Template          string   `json:"template"`
	PrimaryArtistOnly bool     `json:"primary_artist_only"`
	ConflictPolicy    string   `json:"conflict_policy"` // skip | rename
}

func (s *Server) computeOrganizePreview(req organizeReq) (model.OrganizePreviewResult, error) {
	res := model.OrganizePreviewResult{
		Items: make([]model.OrganizePreviewItem, 0, len(req.TrackIDs)),
	}
	if strings.TrimSpace(req.Template) == "" {
		return res, fmt.Errorf("归档模板不能为空")
	}
	policy := req.ConflictPolicy
	if policy != "rename" {
		policy = "skip"
	}

	roots, err := s.store.ListRoots()
	if err != nil {
		return res, err
	}
	rootMap := make(map[string]model.LibraryRoot, len(roots))
	for _, r := range roots {
		rootMap[r.ID] = r
	}

	// Track occupied target paths (lowercased for cross-platform case-insensitive safety)
	claimedTargets := make(map[string]string)

	for _, id := range req.TrackIDs {
		tr, err := s.store.GetTrack(id)
		if err != nil || tr == nil {
			continue
		}
		root, ok := rootMap[tr.RootID]
		if !ok {
			continue
		}

		// Use staged proposed tags if track already has staged metadata, else current tags
		effectiveTags := model.TagFields{
			Title:       tr.Title,
			Artist:      tr.Artist,
			Album:       tr.Album,
			AlbumArtist: tr.AlbumArtist,
			Year:        tr.Year,
			TrackNumber: tr.TrackNumber,
			DiscNumber:  tr.DiscNumber,
			Genre:       tr.Genre,
		}
		if tr.Staged != nil {
			acc := tr.Staged.AcceptedFields
			pick := func(k, proposed, orig string) string {
				if (acc == nil || acc[k]) && strings.TrimSpace(proposed) != "" {
					return proposed
				}
				return orig
			}
			effectiveTags.Title = pick("title", tr.Staged.Proposed.Title, effectiveTags.Title)
			effectiveTags.Artist = pick("artist", tr.Staged.Proposed.Artist, effectiveTags.Artist)
			effectiveTags.Album = pick("album", tr.Staged.Proposed.Album, effectiveTags.Album)
			effectiveTags.AlbumArtist = pick("album_artist", tr.Staged.Proposed.AlbumArtist, effectiveTags.AlbumArtist)
			effectiveTags.Year = pick("year", tr.Staged.Proposed.Year, effectiveTags.Year)
			effectiveTags.TrackNumber = pick("track_number", tr.Staged.Proposed.TrackNumber, effectiveTags.TrackNumber)
			effectiveTags.DiscNumber = pick("disc_number", tr.Staged.Proposed.DiscNumber, effectiveTags.DiscNumber)
		}

		origRel, err := filepath.Rel(root.Path, tr.FilePath)
		if err != nil {
			origRel = tr.FileName
		}
		origRel = filepath.ToSlash(origRel)

		targetRel := tagger.FormatOrganizeRelPath(tagger.OrganizeOptions{
			Template:          req.Template,
			PrimaryArtistOnly: req.PrimaryArtistOnly,
		}, effectiveTags, tr.FileName)

		item := model.OrganizePreviewItem{
			TrackID:       tr.ID,
			RootID:        root.ID,
			RootName:      root.Name,
			OrigRelPath:   origRel,
			TargetRelPath: targetRel,
		}

		if strings.EqualFold(origRel, targetRel) && origRel == targetRel {
			item.Status = "unchanged"
			res.UnchangedCount++
			claimedTargets[strings.ToLower(filepath.Join(root.Path, filepath.FromSlash(targetRel)))] = tr.ID
			res.Items = append(res.Items, item)
			continue
		}

		absTarget := filepath.Join(root.Path, filepath.FromSlash(targetRel))
		targetKey := strings.ToLower(filepath.Clean(absTarget))
		origKey := strings.ToLower(filepath.Clean(tr.FilePath))

		// Detect batch-level or disk-level conflict (ignoring case-only rename of self)
		hasConflict := false
		conflictReason := ""
		if otherID, taken := claimedTargets[targetKey]; taken && otherID != tr.ID {
			hasConflict = true
			conflictReason = "批次内有另一首曲目生成了相同目标路径"
		} else if targetKey != origKey {
			if _, statErr := os.Stat(absTarget); statErr == nil {
				hasConflict = true
				conflictReason = "磁盘目标位置已存在同名文件"
			}
		}

		if hasConflict {
			if policy == "rename" {
				ext := filepath.Ext(targetRel)
				stem := strings.TrimSuffix(targetRel, ext)
				resolved := ""
				for n := 2; n < 500; n++ {
					candRel := fmt.Sprintf("%s (%d)%s", stem, n, ext)
					candAbs := filepath.Join(root.Path, filepath.FromSlash(candRel))
					candKey := strings.ToLower(filepath.Clean(candAbs))
					if _, taken := claimedTargets[candKey]; taken {
						continue
					}
					if _, statErr := os.Stat(candAbs); os.IsNotExist(statErr) {
						resolved = candRel
						targetKey = candKey
						break
					}
				}
				if resolved != "" {
					item.TargetRelPath = resolved
					item.Status = "conflict_rename"
					item.ConflictMsg = conflictReason + "，已自动编号避免覆盖"
					res.ConflictCount++
					res.MoveCount++
					claimedTargets[targetKey] = tr.ID
				} else {
					item.Status = "conflict_skip"
					item.ConflictMsg = conflictReason + "，无法分配新编号，已跳过"
					res.ConflictCount++
				}
			} else {
				item.Status = "conflict_skip"
				item.ConflictMsg = conflictReason + "（当前策略：跳过防覆盖）"
				res.ConflictCount++
			}
		} else {
			item.Status = "move"
			res.MoveCount++
			claimedTargets[targetKey] = tr.ID
		}

		res.Items = append(res.Items, item)
	}

	return res, nil
}

func (s *Server) handleOrganizePreview(w http.ResponseWriter, r *http.Request) {
	var req organizeReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if len(req.TrackIDs) == 0 {
		writeError(w, http.StatusBadRequest, "请先勾选需要整理的曲目")
		return
	}
	preview, err := s.computeOrganizePreview(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleOrganizeStage(w http.ResponseWriter, r *http.Request) {
	var req organizeReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if len(req.TrackIDs) == 0 {
		writeError(w, http.StatusBadRequest, "请先勾选需要整理的曲目")
		return
	}
	preview, err := s.computeOrganizePreview(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	staged := 0
	for _, it := range preview.Items {
		if it.Status != "move" && it.Status != "conflict_rename" {
			continue
		}
		tr, err := s.store.GetTrack(it.TrackID)
		if err != nil || tr == nil {
			continue
		}
		var sc model.StagedChange
		if tr.Staged != nil {
			sc = *tr.Staged
			if sc.Source != "" && !strings.Contains(sc.Source, "归档") {
				sc.Source += " + 归档"
			}
		} else {
			sc = model.StagedChange{
				TrackID:    tr.ID,
				Source:     "目录归档",
				Confidence: 100,
				Proposed: model.TagFields{
					Title:       tr.Title,
					Artist:      tr.Artist,
					Album:       tr.Album,
					AlbumArtist: tr.AlbumArtist,
					Year:        tr.Year,
					TrackNumber: tr.TrackNumber,
					DiscNumber:  tr.DiscNumber,
					Genre:       tr.Genre,
					Lyrics:      tr.Lyrics,
				},
				AcceptedFields: model.FieldAcceptance{
					"title": false, "artist": false, "album": false, "album_artist": false,
					"year": false, "track_number": false, "disc_number": false, "genre": false,
					"lyrics": false, "cover": false,
				},
			}
		}
		sc.TargetRelPath = it.TargetRelPath
		sc.TargetFileName = ""
		if err := s.store.UpsertStagedChange(sc); err == nil {
			_ = s.store.UpdateTrackStatus(tr.ID, "staged", "已暂存 (待迁移归档)", "", "", sc.Confidence)
			_, _ = s.store.SyncTrackStatusInLatestJob(tr.ID, "staged", "已暂存 (待迁移归档)")
			staged++
		}
	}

	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: latest.ID, Payload: latest})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"staged_count":   staged,
		"skipped_count":  preview.ConflictCount,
		"unchanged_count": preview.UnchangedCount,
	})
}
