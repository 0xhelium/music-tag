package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/download"
	"github.com/tagflow/music-tag/internal/model"
)

type providerInstanceView struct {
	ID              string                         `json:"id"`
	PluginID        string                         `json:"plugin_id"`
	PluginName      string                         `json:"plugin_name"`
	PluginVersion   string                         `json:"plugin_version"`
	PluginInstalled bool                           `json:"plugin_installed"`
	PlatformOK      bool                           `json:"platform_ok"`
	Name            string                         `json:"name"`
	Description     string                         `json:"description"`
	Enabled         bool                           `json:"enabled"`
	Config          map[string]string              `json:"config"`
	SecretsSet      []string                       `json:"secrets_set"`
	ConfigFields    []download.ProviderConfigField `json:"config_fields"`
	Sources         []download.SourceOption        `json:"sources"`
	Qualities       []download.QualityOption       `json:"qualities"`
	DefaultQuality  string                         `json:"default_quality"`
	RateRules       []download.RateRule            `json:"rate_rules"`
	Capabilities    []string                       `json:"capabilities"`
	CreatedAt       time.Time                      `json:"created_at"`
	UpdatedAt       time.Time                      `json:"updated_at"`
}

func (s *Server) installedProviderMap() map[string]download.InstalledProvider {
	out := make(map[string]download.InstalledProvider)
	if s.providerHost == nil {
		return out
	}
	installed, err := s.providerHost.ListInstalledProviders()
	if err != nil {
		return out
	}
	for _, p := range installed {
		out[p.Manifest.ID] = p
	}
	return out
}

func maskProviderConfig(manifest download.ProviderManifest, cfg map[string]string) (map[string]string, []string) {
	masked := make(map[string]string, len(cfg))
	secrets := make([]string, 0)
	secretKeys := make(map[string]bool)
	for _, f := range manifest.ConfigFields {
		if f.Secret {
			secretKeys[f.Key] = true
		}
	}
	for k, v := range cfg {
		if secretKeys[k] {
			if strings.TrimSpace(v) != "" {
				secrets = append(secrets, k)
			}
			continue
		}
		masked[k] = v
	}
	// Secret fields must be absent from API responses, not merely empty strings.
	for _, f := range manifest.ConfigFields {
		if f.Secret {
			delete(masked, f.Key)
		}
	}
	return masked, secrets
}

func (s *Server) providerInstanceView(inst model.ProviderInstance, installed map[string]download.InstalledProvider) providerInstanceView {
	view := providerInstanceView{
		ID:           inst.ID,
		PluginID:     inst.PluginID,
		Name:         inst.Name,
		Enabled:      inst.Enabled,
		Config:       map[string]string{},
		SecretsSet:   []string{},
		ConfigFields: []download.ProviderConfigField{},
		Sources:      []download.SourceOption{},
		Qualities:    []download.QualityOption{},
		RateRules:    []download.RateRule{},
		Capabilities: []string{},
		CreatedAt:    inst.CreatedAt,
		UpdatedAt:    inst.UpdatedAt,
	}
	pkg, ok := installed[inst.PluginID]
	if !ok {
		return view
	}
	view.PluginInstalled = true
	view.PlatformOK = pkg.PlatformSupported
	view.PluginName = pkg.Manifest.Name
	view.PluginVersion = pkg.Manifest.Version
	view.Description = pkg.Manifest.Description
	view.ConfigFields = pkg.Manifest.ConfigFields
	view.Sources = pkg.Manifest.Sources
	view.Qualities = pkg.Manifest.Qualities
	view.DefaultQuality = pkg.Manifest.DefaultQuality
	view.RateRules = pkg.Manifest.RateRules
	view.Capabilities = pkg.Manifest.Capabilities
	view.Config, view.SecretsSet = maskProviderConfig(pkg.Manifest, inst.Config)
	return view
}

func validateProviderConfigValue(f download.ProviderConfigField, value string) error {
	if value == "" {
		return nil
	}
	if f.EnvAllowed && strings.HasPrefix(value, "env:") {
		name := strings.TrimPrefix(value, "env:")
		if name == "" {
			return fmt.Errorf("配置项 %s 的环境变量名不能为空", f.Label)
		}
		for i, r := range name {
			if !(r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (i > 0 && r >= '0' && r <= '9')) {
				return fmt.Errorf("配置项 %s 的环境变量名不合法", f.Label)
			}
		}
		return nil
	}
	switch f.Type {
	case "url":
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("配置项 %s 需要有效的 http/https 地址", f.Label)
		}
	case "number":
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return fmt.Errorf("配置项 %s 需要数字", f.Label)
		}
	case "boolean":
		if value != "true" && value != "false" {
			return fmt.Errorf("配置项 %s 需要 true 或 false", f.Label)
		}
	case "select":
		ok := false
		for _, opt := range f.Options {
			if opt.Value == value {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("配置项 %s 的值不在允许选项中", f.Label)
		}
	}
	return nil
}

// mergeProviderConfig validates incoming fields and keeps existing secret values
// when the UI submits an empty secret input.
func mergeProviderConfig(manifest download.ProviderManifest, incoming, existing map[string]string) (map[string]string, error) {
	fields := make(map[string]download.ProviderConfigField, len(manifest.ConfigFields))
	for _, f := range manifest.ConfigFields {
		fields[f.Key] = f
	}
	for k := range incoming {
		if _, ok := fields[k]; !ok {
			return nil, fmt.Errorf("未知配置项: %s", k)
		}
	}
	out := make(map[string]string)
	for _, f := range manifest.ConfigFields {
		raw, provided := incoming[f.Key]
		val := raw
		if f.Type != "password" {
			val = strings.TrimSpace(val)
		}
		if f.Secret {
			if val == "" {
				if existing[f.Key] != "" {
					out[f.Key] = existing[f.Key]
					continue
				}
				if f.Default != "" {
					val = f.Default
				}
			}
		} else if !provided || val == "" {
			if f.Default != "" {
				val = f.Default
			}
		}
		if f.Type == "boolean" && val == "" {
			val = "false"
		}
		if f.Required && strings.TrimSpace(val) == "" {
			return nil, fmt.Errorf("配置项「%s」为必填项", f.Label)
		}
		if err := validateProviderConfigValue(f, val); err != nil {
			return nil, err
		}
		if val != "" {
			out[f.Key] = val
		}
	}
	return out, nil
}

func (s *Server) handleListProviderTypes(w http.ResponseWriter, r *http.Request) {
	if s.providerHost == nil {
		writeError(w, http.StatusServiceUnavailable, "Provider 宿主不可用")
		return
	}
	list, err := s.providerHost.ListInstalledProviders()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": list, "platform": s.providerHost.Platform()})
}

func (s *Server) handleUploadProviderPackage(w http.ResponseWriter, r *http.Request) {
	if s.providerHost == nil {
		writeError(w, http.StatusServiceUnavailable, "Provider 宿主不可用")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "解析 Provider 包上传失败: "+err.Error())
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, header, err := r.FormFile("package")
	if err != nil {
		writeError(w, http.StatusBadRequest, "请选择 Provider 包（ZIP）")
		return
	}
	defer file.Close()
	if !strings.HasSuffix(strings.ToLower(header.Filename), ".zip") {
		writeError(w, http.StatusBadRequest, "Provider 包必须是 ZIP 文件")
		return
	}
	tmpDir := filepath.Join(s.store.DataDir(), "providers", "upload")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmp, err := os.CreateTemp(tmpDir, "provider-*.zip")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := io.Copy(tmp, file); err != nil {
		_ = tmp.Close()
		writeError(w, http.StatusBadRequest, "保存 Provider 包失败: "+err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	installed, err := s.providerHost.InstallPackage(tmpPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, installed)
}

func (s *Server) handleUninstallProviderPackage(w http.ResponseWriter, r *http.Request) {
	if s.providerHost == nil {
		writeError(w, http.StatusServiceUnavailable, "Provider 宿主不可用")
		return
	}
	pluginID := r.PathValue("pluginId")
	if err := s.providerHost.UninstallPlugin(pluginID); err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "实例") {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListProviderInstances(w http.ResponseWriter, r *http.Request) {
	instances, err := s.store.ListProviderInstances()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	installed := s.installedProviderMap()
	views := make([]providerInstanceView, 0, len(instances))
	for _, inst := range instances {
		views = append(views, s.providerInstanceView(inst, installed))
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": views})
}

func (s *Server) handleCreateProviderInstance(w http.ResponseWriter, r *http.Request) {
	if s.providerHost == nil {
		writeError(w, http.StatusServiceUnavailable, "Provider 宿主不可用")
		return
	}
	var body struct {
		PluginID string            `json:"plugin_id"`
		Name     string            `json:"name"`
		Config   map[string]string `json:"config"`
		Enabled  *bool             `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	installed := s.installedProviderMap()
	pkg, ok := installed[strings.TrimSpace(body.PluginID)]
	if !ok {
		writeError(w, http.StatusBadRequest, "指定的 Provider 包尚未安装")
		return
	}
	if !pkg.PlatformSupported {
		writeError(w, http.StatusBadRequest, "Provider 包不支持当前服务器平台")
		return
	}
	cfg, err := mergeProviderConfig(pkg.Manifest, body.Config, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = pkg.Manifest.Name
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	inst, err := s.store.CreateProviderInstance(model.ProviderInstance{
		PluginID: pkg.Manifest.ID, Name: name, Config: cfg, Enabled: enabled,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view := s.providerInstanceView(inst, installed)
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleUpdateProviderInstance(w http.ResponseWriter, r *http.Request) {
	if s.providerHost == nil {
		writeError(w, http.StatusServiceUnavailable, "Provider 宿主不可用")
		return
	}
	id := r.PathValue("id")
	existing, err := s.store.GetProviderInstance(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing == nil {
		writeError(w, http.StatusNotFound, "Provider 实例不存在")
		return
	}
	var body struct {
		Name    *string           `json:"name"`
		Config  map[string]string `json:"config"`
		Enabled *bool             `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	installed := s.installedProviderMap()
	pkg, ok := installed[existing.PluginID]
	if !ok {
		writeError(w, http.StatusBadRequest, "对应的 Provider 包尚未安装")
		return
	}
	cfg := existing.Config
	if body.Config != nil {
		merged, err := mergeProviderConfig(pkg.Manifest, body.Config, existing.Config)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		cfg = merged
	}
	updated := *existing
	updated.Config = cfg
	if body.Name != nil && strings.TrimSpace(*body.Name) != "" {
		updated.Name = strings.TrimSpace(*body.Name)
	}
	if body.Enabled != nil {
		updated.Enabled = *body.Enabled
	}
	if err := s.store.UpdateProviderInstance(updated); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.providerHost.InvalidateInstance(updated.ID)
	view := s.providerInstanceView(updated, installed)
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleDeleteProviderInstance(w http.ResponseWriter, r *http.Request) {
	if s.providerHost == nil {
		writeError(w, http.StatusServiceUnavailable, "Provider 宿主不可用")
		return
	}
	id := r.PathValue("id")
	existing, err := s.store.GetProviderInstance(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing == nil {
		writeError(w, http.StatusNotFound, "Provider 实例不存在")
		return
	}
	active, err := s.store.ProviderHasActiveWork(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if active {
		writeError(w, http.StatusConflict, "该 Provider 仍有解析中或未完成的下载任务，请先等待或取消后再删除")
		return
	}
	s.providerHost.InvalidateInstance(id)
	if err := s.store.DeleteProviderInstance(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTestProviderInstance(w http.ResponseWriter, r *http.Request) {
	if s.providerHost == nil {
		writeError(w, http.StatusServiceUnavailable, "Provider 宿主不可用")
		return
	}
	id := r.PathValue("id")
	existing, err := s.store.GetProviderInstance(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing == nil {
		writeError(w, http.StatusNotFound, "Provider 实例不存在")
		return
	}
	if !existing.Enabled {
		writeError(w, http.StatusBadRequest, "请先启用该 Provider 实例再测试连接")
		return
	}
	msg, perr := s.providerHost.Test(r.Context(), id)
	if perr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": perr.Message, "code": perr.Code})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
}

func (s *Server) enabledProviderDescriptors() ([]download.ProviderDescriptor, error) {
	instances, err := s.store.ListProviderInstances()
	if err != nil {
		return nil, err
	}
	out := make([]download.ProviderDescriptor, 0, len(instances))
	for _, inst := range instances {
		if !inst.Enabled {
			continue
		}
		desc, err := s.providerGateway.Descriptor(inst.ID)
		if err != nil {
			continue
		}
		out = append(out, desc)
	}
	return out, nil
}
