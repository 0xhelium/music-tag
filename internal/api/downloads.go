package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/tagflow/music-tag/internal/download"
	"github.com/tagflow/music-tag/internal/model"
)

var (
	downloadTemplateVarRe = regexp.MustCompile(`\{([^{}]*)\}`)
	downloadAllowedVars   = map[string]bool{
		"album_artist": true,
		"artist":       true,
		"album":        true,
		"year":         true,
		"track":        true,
		"disc":         true,
		"title":        true,
	}
)

func validateDownloadTemplate(tpl string) error {
	tpl = strings.TrimSpace(strings.ReplaceAll(tpl, "\\", "/"))
	if tpl == "" {
		return fmt.Errorf("归档模板不能为空")
	}
	if len([]rune(tpl)) > 300 {
		return fmt.Errorf("归档模板过长")
	}
	if strings.HasPrefix(tpl, "/") {
		return fmt.Errorf("归档模板必须是曲库根目录下的相对路径")
	}
	for _, seg := range strings.Split(tpl, "/") {
		if strings.TrimSpace(seg) == ".." {
			return fmt.Errorf("归档模板不能包含上级目录")
		}
	}
	for _, m := range downloadTemplateVarRe.FindAllStringSubmatch(tpl, -1) {
		if !downloadAllowedVars[m[1]] {
			return fmt.Errorf("归档模板包含不支持的变量 {%s}", m[1])
		}
	}
	remainder := downloadTemplateVarRe.ReplaceAllString(tpl, "")
	if strings.ContainsAny(remainder, "{}") {
		return fmt.Errorf("归档模板中的花括号不匹配")
	}
	return nil
}

func (s *Server) publishDownloadImport(imp *model.DownloadImport) {
	if imp == nil {
		return
	}
	s.jobs.Publish(model.SSEEvent{Type: "download_import_update", Payload: imp})
}

func (s *Server) publishDownloadJob(job *model.DownloadJob) {
	if job == nil {
		return
	}
	s.jobs.Publish(model.SSEEvent{Type: "download_job_update", Payload: job})
}

func (s *Server) handleDownloadProviders(w http.ResponseWriter, r *http.Request) {
	descs, err := s.enabledProviderDescriptors()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	dir, _ := download.ResolveDownloadDir(s.store)
	writeJSON(w, http.StatusOK, map[string]any{"providers": descs, "download_dir": dir})
}

func (s *Server) handleCreateDownloadImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProviderID string `json:"provider_id"`
		Source     string `json:"source"`
		Text       string `json:"text"`
		SplitMode  string `json:"split_mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	providerID := strings.TrimSpace(body.ProviderID)
	if providerID == "" {
		instances, instErr := s.store.ListProviderInstances()
		if instErr != nil {
			writeError(w, http.StatusInternalServerError, instErr.Error())
			return
		}
		enabled := make([]string, 0, len(instances))
		for _, inst := range instances {
			if inst.Enabled {
				enabled = append(enabled, inst.ID)
			}
		}
		if len(enabled) == 1 {
			providerID = enabled[0]
		} else if len(enabled) > 1 {
			writeError(w, http.StatusBadRequest, "请指定要使用的下载源")
			return
		}
	}
	inst, err := s.store.GetProviderInstance(providerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if inst == nil || !inst.Enabled {
		writeError(w, http.StatusBadRequest, "指定的下载源不可用")
		return
	}
	desc, err := s.providerGateway.Descriptor(inst.ID)
	if err != nil || desc.ID != inst.ID {
		writeError(w, http.StatusBadRequest, "指定的下载源不可用")
		return
	}
	if len(body.Text) > 100000 {
		writeError(w, http.StatusBadRequest, "歌名列表过长，请分批解析")
		return
	}
	mode := strings.TrimSpace(body.SplitMode)
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "lines" {
		writeError(w, http.StatusBadRequest, "无效的分隔方式")
		return
	}
	names := download.SplitKeywords(body.Text, mode)
	if len(names) == 0 {
		writeError(w, http.StatusBadRequest, "请至少输入一个歌名")
		return
	}
	if len(names) > 100 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("一次最多解析 100 个歌名（当前 %d 个），请分批提交", len(names)))
		return
	}
	sourceKey := strings.TrimSpace(body.Source)
	if sourceKey == "" {
		sourceKey = desc.Sources[0].Key
	}
	validSource := false
	for _, src := range desc.Sources {
		if src.Key == sourceKey {
			validSource = true
			break
		}
	}
	if !validSource {
		writeError(w, http.StatusBadRequest, "无效的音乐源")
		return
	}

	imp, err := s.store.CreateDownloadImport(inst.ID, sourceKey, "names", body.Text, mode, names)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.downloads.WakeImports()
	s.publishDownloadImport(&imp)
	writeJSON(w, http.StatusOK, imp)
}

func (s *Server) handleListDownloadImports(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	imports, err := s.store.ListDownloadImports(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"imports": imports})
}

func (s *Server) handleGetDownloadImport(w http.ResponseWriter, r *http.Request) {
	imp, err := s.store.GetDownloadImport(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if imp == nil {
		writeError(w, http.StatusNotFound, "名称解析批次不存在")
		return
	}
	writeJSON(w, http.StatusOK, imp)
}

func (s *Server) findDownloadImportAndItem(r *http.Request) (*model.DownloadImport, *model.DownloadImportItem, error) {
	imp, err := s.store.GetDownloadImport(r.PathValue("id"))
	if err != nil {
		return nil, nil, err
	}
	if imp == nil {
		return nil, nil, fmt.Errorf("名称解析批次不存在")
	}
	itemID := r.PathValue("itemId")
	for i := range imp.Items {
		if imp.Items[i].ID == itemID {
			return imp, &imp.Items[i], nil
		}
	}
	return imp, nil, fmt.Errorf("名称解析条目不存在")
}

func (s *Server) handleSelectDownloadCandidate(w http.ResponseWriter, r *http.Request) {
	imp, item, err := s.findDownloadImportAndItem(r)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if imp.Status == "resolving" || item.Status == "resolving" {
		writeError(w, http.StatusConflict, "该批次仍在解析中，请等待解析完成后再选择")
		return
	}
	var body struct {
		CandidateIndex *int `json:"candidate_index"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.CandidateIndex == nil {
		writeError(w, http.StatusBadRequest, "无效的候选项")
		return
	}
	idx := *body.CandidateIndex
	if idx < 0 || idx >= len(item.Candidates) {
		writeError(w, http.StatusBadRequest, "候选项索引超出范围")
		return
	}
	selected := item.Candidates[idx]
	item.SelectedCandidate = &selected
	item.Status = "resolved"
	item.ErrorCode = ""
	item.ErrorMessage = ""
	if err := s.store.UpdateDownloadImportItem(*item); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	refreshed, err := s.store.RefreshDownloadImportCounts(imp.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.publishDownloadImport(&refreshed)
	writeJSON(w, http.StatusOK, refreshed)
}

func (s *Server) handleRetryDownloadImportItem(w http.ResponseWriter, r *http.Request) {
	imp, item, err := s.findDownloadImportAndItem(r)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if imp.Status == "resolving" || item.Status == "resolving" {
		writeError(w, http.StatusConflict, "该批次仍在解析中")
		return
	}
	var body struct {
		Keyword string `json:"keyword"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	keyword := strings.TrimSpace(body.Keyword)
	if keyword != "" {
		if len([]rune(keyword)) > 200 {
			writeError(w, http.StatusBadRequest, "搜索关键字过长")
			return
		}
		item.Keyword = keyword
	}
	item.Candidates = []model.DownloadCandidate{}
	item.SelectedCandidate = nil
	item.Status = "pending"
	item.ErrorCode = ""
	item.ErrorMessage = ""
	if err := s.store.UpdateDownloadImportItem(*item); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.SetDownloadImportStatus(imp.ID, "resolving", ""); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	refreshed, err := s.store.RefreshDownloadImportCounts(imp.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.downloads.WakeImports()
	s.publishDownloadImport(&refreshed)
	writeJSON(w, http.StatusOK, refreshed)
}

func (s *Server) handleCreateDownloadJob(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ImportID       string   `json:"import_id"`
		ItemIDs        []string `json:"item_ids"`
		ProviderID     string   `json:"provider_id"`
		RootID         string   `json:"root_id"`
		Template       string   `json:"template"`
		Quality        string   `json:"quality"`
		ConflictPolicy string   `json:"conflict_policy"`
		FetchCover     *bool    `json:"fetch_cover"`
		FetchLyrics    *bool    `json:"fetch_lyrics"`
		AutoArchive    *bool    `json:"auto_archive"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}

	imp, err := s.store.GetDownloadImport(strings.TrimSpace(body.ImportID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if imp == nil {
		writeError(w, http.StatusBadRequest, "名称解析批次不存在")
		return
	}
	if imp.Status == "resolving" {
		writeError(w, http.StatusConflict, "歌名列表仍在解析中，请稍后再开始下载")
		return
	}
	providerID := imp.ProviderID
	if body.ProviderID != "" && strings.TrimSpace(body.ProviderID) != providerID {
		writeError(w, http.StatusBadRequest, "下载源不可用")
		return
	}
	inst, instErr := s.store.GetProviderInstance(providerID)
	if instErr != nil {
		writeError(w, http.StatusInternalServerError, instErr.Error())
		return
	}
	if inst == nil || !inst.Enabled {
		writeError(w, http.StatusBadRequest, "该解析批次使用的下载源实例已停用或被删除")
		return
	}
	desc, descErr := s.providerGateway.Descriptor(providerID)
	if descErr != nil || desc.ID != providerID {
		writeError(w, http.StatusBadRequest, "该解析批次使用的下载源已不可用")
		return
	}
	quality := strings.TrimSpace(body.Quality)
	if quality == "" {
		quality = desc.DefaultQuality
	}
	qualityOK := false
	for _, q := range desc.Qualities {
		if q.ID == quality {
			qualityOK = true
			break
		}
	}
	if !qualityOK {
		writeError(w, http.StatusBadRequest, "无效的音质选项")
		return
	}
	policy := strings.TrimSpace(body.ConflictPolicy)
	if policy == "" {
		policy = "rename"
	}
	if policy != "skip" && policy != "rename" {
		writeError(w, http.StatusBadRequest, "无效的冲突处理策略")
		return
	}
	template := strings.TrimSpace(body.Template)
	if err := validateDownloadTemplate(template); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	roots, err := s.store.ListRoots()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var targetRoot *model.LibraryRoot
	for i := range roots {
		if roots[i].ID == body.RootID {
			targetRoot = &roots[i]
			break
		}
	}
	if targetRoot == nil {
		writeError(w, http.StatusBadRequest, "请选择有效的目标曲库根目录")
		return
	}
	if info, statErr := os.Stat(targetRoot.Path); statErr != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "目标曲库根目录不存在或无法访问")
		return
	}
	if _, dirErr := download.ResolveDownloadDir(s.store); dirErr != nil {
		writeError(w, http.StatusBadRequest, dirErr.Error())
		return
	}

	itemIDs := body.ItemIDs
	if len(itemIDs) == 0 {
		for _, it := range imp.Items {
			if it.SelectedCandidate != nil {
				itemIDs = append(itemIDs, it.ID)
			}
		}
	}
	if len(itemIDs) == 0 {
		writeError(w, http.StatusBadRequest, "没有已确认的曲目可以下载")
		return
	}
	itemByID := make(map[string]*model.DownloadImportItem, len(imp.Items))
	for i := range imp.Items {
		itemByID[imp.Items[i].ID] = &imp.Items[i]
	}
	seen := make(map[string]bool)
	items := make([]model.DownloadItem, 0, len(itemIDs))
	for _, id := range itemIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		srcItem := itemByID[id]
		if srcItem == nil {
			writeError(w, http.StatusBadRequest, "选中的条目不属于该名称解析批次")
			return
		}
		if srcItem.SelectedCandidate == nil {
			writeError(w, http.StatusBadRequest, "选中的条目中仍有未确认曲目，请先选定候选或取消勾选")
			return
		}
		c := *srcItem.SelectedCandidate
		sourceKey := strings.TrimSpace(c.Source)
		if sourceKey == "" {
			sourceKey = imp.Source
		}
		providerID := strings.TrimSpace(c.ProviderID)
		if providerID == "" {
			providerID = imp.ProviderID
		}
		if providerID != desc.ID {
			writeError(w, http.StatusBadRequest, "候选项的下载源不可用")
			return
		}
		active, dbErr := s.store.ActiveDownloadItemExists(providerID, sourceKey, c.RemoteID, srcItem.ID)
		if dbErr != nil {
			writeError(w, http.StatusInternalServerError, dbErr.Error())
			return
		}
		if active {
			writeError(w, http.StatusConflict, "选中的曲目中有正在下载或排队的任务，请等待其完成后再提交")
			return
		}
		items = append(items, model.DownloadItem{
			ImportItemID: srcItem.ID,
			ProviderID:   providerID,
			Source:       sourceKey,
			RemoteID:     c.RemoteID,
			Title:        c.Title,
			Artists:      append([]string(nil), c.Artists...),
			Album:        c.Album,
			PicID:        c.PicID,
			LyricID:      c.LyricID,
			Quality:      quality,
			Status:       "queued",
			Stage:        "排队等待中",
		})
	}
	if len(items) == 0 {
		writeError(w, http.StatusBadRequest, "没有已确认的曲目可以下载")
		return
	}

	fetchCover, fetchLyrics, autoArchive := true, true, true
	if body.FetchCover != nil {
		fetchCover = *body.FetchCover
	}
	if body.FetchLyrics != nil {
		fetchLyrics = *body.FetchLyrics
	}
	if body.AutoArchive != nil {
		autoArchive = *body.AutoArchive
	}
	job := model.DownloadJob{
		ImportID:       imp.ID,
		Title:          fmt.Sprintf("歌名批量下载 · %d 首", len(items)),
		Status:         "queued",
		RootID:         targetRoot.ID,
		Template:       strings.ReplaceAll(template, "\\", "/"),
		Quality:        quality,
		ConflictPolicy: policy,
		FetchCover:     fetchCover,
		FetchLyrics:    fetchLyrics,
		AutoArchive:    autoArchive,
	}
	created, err := s.store.CreateDownloadJob(job, items)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.downloads.WakeJobs()
	s.publishDownloadJob(&created)
	writeJSON(w, http.StatusOK, created)
}

func (s *Server) handleListDownloadJobs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	jobs, err := s.store.ListDownloadJobs(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (s *Server) handleGetDownloadJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.GetDownloadJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "下载任务不存在")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handlePauseDownloadJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.GetDownloadJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "下载任务不存在")
		return
	}
	switch job.Status {
	case "completed", "cancelled":
		writeError(w, http.StatusConflict, "任务已结束，无法暂停")
		return
	case "paused":
		writeJSON(w, http.StatusOK, job)
		return
	}
	if err := s.store.SetDownloadJobStatus(job.ID, "paused"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	updated, _ := s.store.GetDownloadJob(job.ID)
	s.publishDownloadJob(updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleResumeDownloadJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.GetDownloadJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "下载任务不存在")
		return
	}
	switch job.Status {
	case "completed", "cancelled":
		writeError(w, http.StatusConflict, "任务已结束，无法继续")
		return
	case "queued", "running":
		writeJSON(w, http.StatusOK, job)
		return
	}
	if err := s.store.SetDownloadJobStatus(job.ID, "running"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.downloads.WakeJobs()
	updated, _ := s.store.GetDownloadJob(job.ID)
	s.publishDownloadJob(updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleCancelDownloadJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.GetDownloadJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "下载任务不存在")
		return
	}
	if job.Status == "completed" || job.Status == "cancelled" {
		writeError(w, http.StatusConflict, "任务已经结束")
		return
	}
	if err := s.store.SetDownloadJobStatus(job.ID, "cancelled"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.CancelQueuedDownloadItems(job.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.downloads.CancelJob(job.ID)
	s.downloads.WakeJobs()
	updated, _ := s.store.RefreshDownloadJobCounts(job.ID)
	s.publishDownloadJob(&updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleRetryFailedDownloadItems(w http.ResponseWriter, r *http.Request) {
	job, err := s.store.GetDownloadJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "下载任务不存在")
		return
	}
	if job.Status != "completed" {
		writeError(w, http.StatusConflict, "只能对已结束的任务重试失败项")
		return
	}
	n, err := s.store.RetryFailedDownloadItems(job.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n == 0 {
		writeError(w, http.StatusBadRequest, "没有需要重试的失败项")
		return
	}
	if err := s.store.SetDownloadJobStatus(job.ID, "queued"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.downloads.WakeJobs()
	updated, _ := s.store.RefreshDownloadJobCounts(job.ID)
	s.publishDownloadJob(&updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleArchiveDownloadItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ConflictPolicy string `json:"conflict_policy"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	job, err := s.downloads.ArchiveItem(r.Context(), r.PathValue("id"), r.PathValue("itemId"), strings.TrimSpace(body.ConflictPolicy))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, download.ErrArchiveConflict) {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}
