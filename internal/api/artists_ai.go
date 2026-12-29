package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/tagger"
)

func (s *Server) handleTestAI(w http.ResponseWriter, r *http.Request) {
	var body model.AppSettings
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		// Fall back to saved settings
		body, _ = s.store.GetSettings()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	reply, err := s.engine.TestAI(ctx, body)
	if err != nil {
		logger.Module("ai").Warn("AI 连接测试失败", "base_url", body.AIBaseURL, "model", body.AIModel, "error", err)
		writeError(w, http.StatusBadRequest, "AI 连接测试失败: "+err.Error())
		return
	}
	logger.Module("ai").Info("AI 连接测试成功", "base_url", body.AIBaseURL, "model", body.AIModel, "reply", reply)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reply": reply})
}

func (s *Server) handleSystemCapabilities(w http.ResponseWriter, r *http.Request) {
	settings, _ := s.store.GetSettings()
	fpPath, fpOK := scraper.DetectFpcalc(settings.FpcalcPath)
	writeJSON(w, http.StatusOK, map[string]any{
		"ai_configured": scraper.IsAIConfigured(settings),
		"ai_model":      settings.AIModel,
		"fpcalc_found":  fpOK,
		"fpcalc_path":   fpPath,
	})
}

func (s *Server) handleTrackAIAnalyze(w http.ResponseWriter, r *http.Request) {
	trackID := r.PathValue("id")
	tr, err := s.store.GetTrack(trackID)
	if err != nil || tr == nil {
		writeError(w, http.StatusNotFound, "track not found")
		return
	}

	settings, _ := s.store.GetSettings()
	if !scraper.IsAIConfigured(settings) {
		writeError(w, http.StatusBadRequest, "请先在右上角「设置」中配置 AI API (支持 DeepSeek / 通义千问 / OpenAI / Ollama)")
		return
	}

	var cands []model.Candidate
	if tr.LatestJob != nil {
		cands = tr.LatestJob.Candidates
	}

	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	analysis, trace := s.engine.AnalyzeTrackAI(ctx, *tr, cands, settings)
	if analysis == nil {
		logger.Module("ai").Warn("AI 单曲研判失败", "file", tr.FileName, "model", settings.AIModel, "detail", trace.Detail)
		writeError(w, http.StatusBadGateway, trace.Detail)
		return
	}
	logger.Module("ai").Info("AI 单曲研判完成", "file", tr.FileName, "model", analysis.Model, "verdict", analysis.Verdict, "confidence", analysis.Confidence, "elapsed_ms", trace.ElapsedMs)

	writeJSON(w, http.StatusOK, map[string]any{
		"analysis": analysis,
		"trace":    trace,
	})
}

func (s *Server) handleGetArtist(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "artist name required")
		return
	}
	profile, err := s.store.GetArtistProfile(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

func (s *Server) handleGetArtistAvatar(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	profile, err := s.store.GetArtistProfile(name)
	if err != nil || profile.AvatarBlob == "" {
		http.NotFound(w, r)
		return
	}
	b, err := tagger.LoadBlob(s.store.BlobsDir(), profile.AvatarBlob)
	if err != nil || len(b) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", detectCoverContentType(b))
	w.Header().Set("Cache-Control", "public, max-age=600")
	_, _ = w.Write(b)
}

func (s *Server) handleScrapeArtistAvatar(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "artist name required")
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	settings, _ := s.store.GetSettings()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	res, err := s.engine.ScrapeArtistAvatar(ctx, name, body.URL, settings)
	if err != nil {
		logger.Module("artist").Warn("歌手头像刮取失败", "artist", name, "error", err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	profile, err := s.saveArtistAvatarBytes(name, res.ImageBytes, res.ImageURL, res.Source, settings)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	logger.Module("artist").Info("歌手头像刮取成功", "artist", name, "source", res.Source, "size", fmt.Sprintf("%dx%d", profile.Width, profile.Height))
	writeJSON(w, http.StatusOK, map[string]any{
		"artist": profile,
		"traces": res.Traces,
	})
}

func (s *Server) handleUploadArtistAvatar(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "artist name required")
		return
	}
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "解析上传图片失败")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "缺少头像图片文件")
		return
	}
	defer file.Close()

	imgBytes, err := io.ReadAll(io.LimitReader(file, 15<<20))
	if err != nil || len(imgBytes) < 32 {
		writeError(w, http.StatusBadRequest, "头像图片内容无效")
		return
	}
	if !strings.HasPrefix(detectCoverContentType(imgBytes), "image/") {
		writeError(w, http.StatusBadRequest, "仅支持 JPG / PNG / WebP / GIF 图片")
		return
	}

	settings, _ := s.store.GetSettings()
	profile, err := s.saveArtistAvatarBytes(name, imgBytes, "", "本地上传", settings)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artist": profile})
}

func (s *Server) handleExportArtistAvatar(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	profile, err := s.store.GetArtistProfile(name)
	if err != nil || profile.AvatarBlob == "" {
		writeError(w, http.StatusBadRequest, "该歌手尚未获取头像，请先刮取或上传头像")
		return
	}

	var body struct {
		TargetDir string `json:"target_dir"`
		Filename  string `json:"filename"` // artist.jpg | folder.jpg | both
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	imgBytes, err := tagger.LoadBlob(s.store.BlobsDir(), profile.AvatarBlob)
	if err != nil || len(imgBytes) == 0 {
		writeError(w, http.StatusInternalServerError, "读取缓存头像失败")
		return
	}

	settings, _ := s.store.GetSettings()
	mode := body.Filename
	if mode == "" {
		mode = settings.ArtistImgFilename
	}
	if mode == "" {
		mode = "artist.jpg"
	}

	exportedPath, err := s.exportArtistImageToDisk(name, body.TargetDir, mode, imgBytes)
	if err != nil {
		logger.Module("artist").Warn("导出歌手头像失败", "artist", name, "error", err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	logger.Module("artist").Info("导出歌手头像成功", "artist", name, "path", exportedPath)

	profile.ExportedPath = exportedPath
	_ = s.store.UpsertArtistProfile(profile)
	updated, _ := s.store.GetArtistProfile(name)
	writeJSON(w, http.StatusOK, map[string]any{
		"artist":        updated,
		"exported_path": exportedPath,
	})
}

func (s *Server) handleBatchScrapeArtists(w http.ResponseWriter, r *http.Request) {
	missing, err := s.store.ListArtistsMissingAvatar(100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(missing) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"queued": 0, "message": "所有歌手均已有头像"})
		return
	}

	settings, _ := s.store.GetSettings()
	go func(names []string) {
		okCnt := 0
		for _, nm := range names {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			res, err := s.engine.ScrapeArtistAvatar(ctx, nm, "", settings)
			cancel()
			if err == nil && len(res.ImageBytes) > 0 {
				if _, sErr := s.saveArtistAvatarBytes(nm, res.ImageBytes, res.ImageURL, res.Source, settings); sErr == nil {
					okCnt++
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
		s.jobs.Publish(model.SSEEvent{
			Type: "scan_update",
			Payload: map[string]any{
				"done":             true,
				"artists_updated":  okCnt,
				"artists_attempted": len(names),
			},
		})
	}(missing)

	writeJSON(w, http.StatusOK, map[string]any{
		"queued":  len(missing),
		"message": fmt.Sprintf("已启动后台批量补全 %d 位歌手头像，完成后界面自动刷新", len(missing)),
	})
}

func (s *Server) saveArtistAvatarBytes(name string, imgBytes []byte, imgURL, source string, settings model.AppSettings) (model.ArtistProfile, error) {
	hash, err := tagger.SaveBlob(s.store.BlobsDir(), imgBytes)
	if err != nil {
		return model.ArtistProfile{}, err
	}
	wPx, hPx, _, _ := tagger.DecodeImageDimensions(imgBytes)
	prof := model.ArtistProfile{
		Name:       name,
		AvatarBlob: hash,
		AvatarURL:  imgURL,
		Source:     source,
		Width:      wPx,
		Height:     hPx,
	}

	if settings.AutoExportArtistImg {
		mode := settings.ArtistImgFilename
		if mode == "" {
			mode = "artist.jpg"
		}
		if expPath, err := s.exportArtistImageToDisk(name, "", mode, imgBytes); err == nil {
			prof.ExportedPath = expPath
		}
	}

	if err := s.store.UpsertArtistProfile(prof); err != nil {
		return model.ArtistProfile{}, err
	}
	s.jobs.Publish(model.SSEEvent{
		Type:    "scan_update",
		Payload: map[string]any{"artist_updated": name},
	})
	return s.store.GetArtistProfile(name)
}

func (s *Server) exportArtistImageToDisk(artistName, explicitDir, filenameMode string, imgBytes []byte) (string, error) {
	targetDir := strings.TrimSpace(explicitDir)
	if targetDir == "" {
		targetDir = s.store.DetectArtistDirectory(artistName)
	}

	// If no dedicated Artist folder exists in the music library, export to data/artists/<artist>.jpg
	if targetDir == "" {
		fallbackDir := filepath.Join(s.store.DataDir(), "artists")
		if err := os.MkdirAll(fallbackDir, 0o755); err != nil {
			return "", err
		}
		safe := sanitizeArtistFileName(artistName)
		dst := filepath.Join(fallbackDir, safe+".jpg")
		if err := os.WriteFile(dst, imgBytes, 0o644); err != nil {
			return "", err
		}
		return dst, nil
	}

	if ok, err := s.store.IsPathInsideAnyRoot(targetDir); !ok || err != nil {
		return "", fmt.Errorf("目标目录超出已配置曲库根目录范围")
	}

	var names []string
	switch filenameMode {
	case "folder.jpg":
		names = []string{"folder.jpg"}
	case "both":
		names = []string{"artist.jpg", "folder.jpg"}
	default:
		names = []string{"artist.jpg"}
	}

	var written []string
	for _, fn := range names {
		dst := filepath.Join(targetDir, fn)
		if err := os.WriteFile(dst, imgBytes, 0o644); err != nil {
			return "", fmt.Errorf("写入 %s 失败: %w", dst, err)
		}
		written = append(written, dst)
	}
	return strings.Join(written, " & "), nil
}

func sanitizeArtistFileName(s string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", "：", "*", "_", "?", "？", "\"", "'", "<", "_", ">", "_", "|", "_")
	out := strings.Trim(strings.TrimSpace(r.Replace(s)), ". ")
	if out == "" {
		return "artist"
	}
	return out
}
