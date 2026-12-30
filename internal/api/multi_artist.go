package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/tagger"
)

type MultiArtistGroup struct {
	RawArtist     string   `json:"raw_artist"`
	Normalized    string   `json:"normalized"`
	Parts         []string `json:"parts"`
	PrimaryArtist string   `json:"primary_artist"`
	TrackCount    int      `json:"track_count"`
	NeedsSepFix   bool     `json:"needs_sep_fix"`
}

func (s *Server) handleMultiArtistPreview(w http.ResponseWriter, r *http.Request) {
	settings, _ := s.store.GetSettings()
	sep := settings.ArtistSeparator
	if qSep := r.URL.Query().Get("sep"); qSep != "" {
		sep = qSep
	}
	sep = tagger.NormalizeArtistSeparator(sep)

	stats, err := s.store.ListTrackArtistCounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var groups []MultiArtistGroup
	needsFixGroups := 0
	needsFixTracks := 0
	stdGroups := 0
	stdTracks := 0

	for _, st := range stats {
		norm, parts, changed := tagger.NormalizeArtistString(st.Name, sep)
		if len(parts) <= 1 {
			continue
		}
		g := MultiArtistGroup{
			RawArtist:     st.Name,
			Normalized:    norm,
			Parts:         parts,
			PrimaryArtist: parts[0],
			TrackCount:    st.TrackCount,
			NeedsSepFix:   changed,
		}
		if changed {
			needsFixGroups++
			needsFixTracks += st.TrackCount
		} else {
			stdGroups++
			stdTracks += st.TrackCount
		}
		groups = append(groups, g)
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].NeedsSepFix != groups[j].NeedsSepFix {
			return groups[i].NeedsSepFix
		}
		if groups[i].TrackCount != groups[j].TrackCount {
			return groups[i].TrackCount > groups[j].TrackCount
		}
		return groups[i].RawArtist < groups[j].RawArtist
	})

	if groups == nil {
		groups = []MultiArtistGroup{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"separator":               sep,
		"write_multi_artists":     settings.WriteMultiArtists,
		"total_groups":            len(groups),
		"needs_fix_groups":        needsFixGroups,
		"needs_fix_tracks":        needsFixTracks,
		"already_standard_groups": stdGroups,
		"already_standard_tracks": stdTracks,
		"groups":                  groups,
	})
}

func (s *Server) handleMultiArtistStage(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/整理归档，请等待完成后再规范多艺人")
		return
	}

	var body struct {
		Separator              string `json:"separator"`
		SyncPrimaryAlbumArtist bool   `json:"sync_primary_album_artist"`
		Items                  []struct {
			RawArtist  string `json:"raw_artist"`
			Normalized string `json:"normalized"`
		} `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	if len(body.Items) == 0 {
		writeError(w, http.StatusBadRequest, "请先选择至少一组多艺人曲目")
		return
	}

	settings, _ := s.store.GetSettings()
	sep := body.Separator
	if sep == "" {
		sep = settings.ArtistSeparator
	}
	sep = tagger.NormalizeArtistSeparator(sep)

	stagedCount := 0
	groupsApplied := 0
	touchedTracks := make(map[string]bool)

	for _, item := range body.Items {
		rawArtist := strings.TrimSpace(item.RawArtist)
		if rawArtist == "" {
			continue
		}
		norm := strings.TrimSpace(item.Normalized)
		if norm == "" {
			norm, _, _ = tagger.NormalizeArtistString(rawArtist, sep)
		}
		if norm == "" {
			continue
		}
		primary := tagger.PrimaryArtist(norm)

		tracks, err := s.store.ListTracksMatchingArtists([]string{rawArtist}, false)
		if err != nil {
			continue
		}

		groupChanged := 0
		for _, tr := range tracks {
			origArtist := strings.TrimSpace(tr.Artist)
			if origArtist != rawArtist {
				continue
			}

			prop := model.TagFields{
				Title:       tr.Title,
				Artist:      tr.Artist,
				Album:       tr.Album,
				AlbumArtist: tr.AlbumArtist,
				Year:        tr.Year,
				TrackNumber: tr.TrackNumber,
				DiscNumber:  tr.DiscNumber,
				Genre:       tr.Genre,
				Lyrics:      tr.Lyrics,
			}
			acc := model.FieldAcceptance{
				"title": false, "artist": false, "album": false, "album_artist": false,
				"year": false, "track_number": false, "disc_number": false, "genre": false,
				"lyrics": false, "cover": false,
			}
			coverBlob := ""
			targetFileName := ""
			targetRelPath := ""

			if tr.Staged != nil {
				prop = tr.Staged.Proposed
				if tr.Staged.AcceptedFields != nil {
					for k, v := range tr.Staged.AcceptedFields {
						acc[k] = v
					}
				}
				coverBlob = tr.Staged.CoverTempBlob
				targetFileName = tr.Staged.TargetFileName
				targetRelPath = tr.Staged.TargetRelPath
			}

			prop.Artist = norm
			acc["artist"] = true

			origAlbumArtist := strings.TrimSpace(tr.AlbumArtist)
			if body.SyncPrimaryAlbumArtist && primary != "" && (origAlbumArtist == "" || origAlbumArtist == origArtist) {
				prop.AlbumArtist = primary
				acc["album_artist"] = true
			}

			if err := s.store.UpsertStagedChange(model.StagedChange{
				TrackID:        tr.ID,
				Source:         "多艺人规范",
				Confidence:     100,
				Proposed:       prop,
				AcceptedFields: acc,
				CoverTempBlob:  coverBlob,
				TargetFileName: targetFileName,
				TargetRelPath:  targetRelPath,
			}); err != nil {
				continue
			}
			stageText := fmt.Sprintf("已暂存 (多艺人: %s)", norm)
			_ = s.store.UpdateTrackStatus(tr.ID, "staged", stageText, "", "", 100)
			_, _ = s.store.SyncTrackStatusInLatestJob(tr.ID, "staged", stageText)
			if !touchedTracks[tr.ID] {
				touchedTracks[tr.ID] = true
				stagedCount++
			}
			groupChanged++
		}
		if groupChanged > 0 {
			groupsApplied++
		}
	}

	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: latest.ID, Payload: latest})
	}
	s.jobs.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true, "multi_artist_staged": stagedCount}})

	logger.Module("artist").Info("多艺人分隔符规范已批量加入暂存区",
		"separator", sep,
		"groups_applied", groupsApplied,
		"staged_tracks", stagedCount,
	)

	writeJSON(w, http.StatusOK, map[string]any{
		"groups_applied": groupsApplied,
		"staged_count":   stagedCount,
	})
}
