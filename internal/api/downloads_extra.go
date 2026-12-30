package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/tagger"
)

type DownloadLibraryMatch struct {
	TrackID  string `json:"track_id"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Album    string `json:"album"`
	Format   string `json:"format"`
	BitRate  uint   `json:"bit_rate"`
	FileName string `json:"file_name"`
}

func normLibKey(s string) string {
	return scraper.NormalizeForMatch(scraper.ToSimplified(strings.TrimSpace(s)))
}

func normalizedArtistSet(artists []string) map[string]bool {
	out := make(map[string]bool)
	for _, raw := range artists {
		for _, p := range tagger.SplitArtists(raw) {
			if k := normLibKey(p); k != "" {
				out[k] = true
			}
		}
		if k := normLibKey(raw); k != "" {
			out[k] = true
		}
	}
	return out
}

func artistSetsOverlap(a, b map[string]bool) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

func matchQualityRank(tr model.Track) int {
	r := int(tr.BitRate)
	fmtUp := strings.ToUpper(tr.Format)
	if strings.Contains(fmtUp, "FLAC") || strings.Contains(fmtUp, "WAV") || strings.Contains(fmtUp, "ALAC") || strings.Contains(fmtUp, "APE") {
		r += 5000
	}
	return r
}

// handleDownloadImportLibraryMatches checks every candidate-bearing item in a download import
// against the local library index so the UI can flag tracks already present in the library.
func (s *Server) handleDownloadImportLibraryMatches(w http.ResponseWriter, r *http.Request) {
	imp, err := s.store.GetDownloadImport(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if imp == nil {
		writeError(w, http.StatusNotFound, "名称解析批次不存在")
		return
	}

	tracks, err := s.store.ListAllTrackMatchSummaries()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	type indexedTrack struct {
		track   model.Track
		artists map[string]bool
	}
	byTitle := make(map[string][]indexedTrack, len(tracks))
	for _, tr := range tracks {
		tk := normLibKey(tr.Title)
		if tk == "" {
			continue
		}
		byTitle[tk] = append(byTitle[tk], indexedTrack{
			track:   tr,
			artists: normalizedArtistSet([]string{tr.Artist}),
		})
	}

	matches := make(map[string]DownloadLibraryMatch)
	for _, item := range imp.Items {
		cand := item.SelectedCandidate
		if cand == nil && len(item.Candidates) > 0 {
			c := item.Candidates[0]
			cand = &c
		}
		if cand == nil {
			continue
		}
		tk := normLibKey(cand.Title)
		if tk == "" {
			continue
		}
		bucket := byTitle[tk]
		if len(bucket) == 0 {
			continue
		}
		candArtists := normalizedArtistSet(cand.Artists)
		var best *model.Track
		for i := range bucket {
			it := &bucket[i]
			if len(candArtists) > 0 && len(it.artists) > 0 && !artistSetsOverlap(candArtists, it.artists) {
				continue
			}
			if best == nil || matchQualityRank(it.track) > matchQualityRank(*best) {
				trCopy := it.track
				best = &trCopy
			}
		}
		if best != nil {
			matches[item.ID] = DownloadLibraryMatch{
				TrackID:  best.ID,
				Title:    best.Title,
				Artist:   best.Artist,
				Album:    best.Album,
				Format:   best.Format,
				BitRate:  best.BitRate,
				FileName: best.FileName,
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"import_id": imp.ID,
		"matches":   matches,
	})
}

// handleSelectAllFirstCandidates selects candidate[0] for all ambiguous items in a completed import batch.
func (s *Server) handleSelectAllFirstCandidates(w http.ResponseWriter, r *http.Request) {
	imp, err := s.store.GetDownloadImport(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if imp == nil {
		writeError(w, http.StatusNotFound, "名称解析批次不存在")
		return
	}
	if imp.Status == "resolving" {
		writeError(w, http.StatusConflict, "该批次仍在解析中，请等待完成后操作")
		return
	}

	selectedCount := 0
	for i := range imp.Items {
		it := &imp.Items[i]
		if it.Status != "ambiguous" || len(it.Candidates) == 0 {
			continue
		}
		first := it.Candidates[0]
		it.SelectedCandidate = &first
		it.Status = "resolved"
		it.ErrorCode = ""
		it.ErrorMessage = ""
		if err := s.store.UpdateDownloadImportItem(*it); err == nil {
			selectedCount++
		}
	}

	refreshed, err := s.store.RefreshDownloadImportCounts(imp.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.publishDownloadImport(&refreshed)
	writeJSON(w, http.StatusOK, map[string]any{
		"selected_count": selectedCount,
		"import":         refreshed,
	})
}

// handleCancelDownloadImport aborts an in-flight name resolution batch, marks remaining pending/resolving
// items as canceled, preserves already-resolved items, and unblocks new parse batches immediately.
func (s *Server) handleCancelDownloadImport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	imp, err := s.store.GetDownloadImport(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if imp == nil {
		writeError(w, http.StatusNotFound, "名称解析批次不存在")
		return
	}
	if imp.Status != "resolving" {
		writeJSON(w, http.StatusOK, imp)
		return
	}

	if err := s.store.SetDownloadImportStatus(imp.ID, "ready", "已手动取消剩余解析"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.CancelPendingDownloadImportItems(imp.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.downloads.CancelImport(imp.ID)
	s.downloads.WakeImports()

	refreshed, err := s.store.RefreshDownloadImportCounts(imp.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.publishDownloadImport(&refreshed)
	writeJSON(w, http.StatusOK, refreshed)
}

// handleArchiveAllDownloadItems archives all pending/skipped/failed items that already have
// a downloaded audio file in the isolated download workspace.
func (s *Server) handleArchiveAllDownloadItems(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	job, err := s.store.GetDownloadJob(jobID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "下载任务不存在")
		return
	}
	if job.Status != "completed" {
		writeError(w, http.StatusConflict, "请等待下载任务结束后再批量归档")
		return
	}

	var body struct {
		ConflictPolicy string `json:"conflict_policy"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	policyOverride := strings.TrimSpace(body.ConflictPolicy)

	archived := 0
	failed := 0
	for _, it := range job.Items {
		if strings.TrimSpace(it.DownloadPath) == "" {
			continue
		}
		if it.Status != "needs_review" && it.Status != "skipped" && it.Status != "failed" {
			continue
		}
		pol := policyOverride
		if pol == "" && it.ErrorCode == "TARGET_CONFLICT" {
			pol = "rename"
		}
		if _, aErr := s.downloads.ArchiveItem(r.Context(), jobID, it.ID, pol); aErr != nil {
			failed++
		} else {
			archived++
		}
	}

	updated, err := s.store.GetDownloadJob(jobID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"archived_count": archived,
		"failed_count":   failed,
		"job":            updated,
	})
}
