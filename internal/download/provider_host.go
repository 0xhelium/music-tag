package download

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/store"
)

const (
	providerReadyTimeout = 15 * time.Second
	providerRPCTimeout   = 10 * time.Minute
	providerTestTimeout  = 90 * time.Second
)

type installedProviderEntry struct {
	Manifest   ProviderManifest
	VersionDir string
	ModTime    time.Time
}

type providerSession struct {
	instanceID string
	pluginID   string
	baseURL    string
	token      string
	client     *http.Client
	cmd        *exec.Cmd
	exited     chan struct{}
}

func (s *providerSession) alive() bool {
	select {
	case <-s.exited:
		return false
	default:
		return true
	}
}

// Host installs provider packages and supervises one long-lived provider process
// per enabled instance. It is the only code that launches uploaded executables.
type Host struct {
	st      *store.Store
	dataDir string

	mu       sync.Mutex
	sessions map[string]*providerSession
	closed   bool

	installMu sync.Mutex
}

func NewProviderHost(st *store.Store) *Host {
	return &Host{
		st:       st,
		dataDir:  st.DataDir(),
		sessions: make(map[string]*providerSession),
	}
}

func (h *Host) providersDir() string {
	return filepath.Join(h.dataDir, "providers")
}

// Platform returns the GOOS/GOARCH key used for provider package selection.
func (h *Host) Platform() string {
	return currentPlatformKey()
}

func (h *Host) installedDir() string {
	return filepath.Join(h.providersDir(), "installed")
}

func (h *Host) pluginsDir() string {
	return filepath.Join(h.dataDir, "providers")
}

func (h *Host) workDir(instanceID string) string {
	return filepath.Join(h.dataDir, "providers", "work", instanceID)
}

func (h *Host) Close() {
	h.mu.Lock()
	h.closed = true
	sessions := make([]*providerSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		sessions = append(sessions, s)
	}
	h.sessions = make(map[string]*providerSession)
	h.mu.Unlock()
	for _, s := range sessions {
		h.stopSession(s)
	}
}

func (h *Host) InvalidateInstance(instanceID string) {
	h.mu.Lock()
	session := h.sessions[instanceID]
	delete(h.sessions, instanceID)
	h.mu.Unlock()
	if session != nil {
		h.stopSession(session)
	}
}

func (h *Host) InvalidatePlugin(pluginID string) {
	h.mu.Lock()
	var sessions []*providerSession
	for id, s := range h.sessions {
		if s.pluginID == pluginID {
			sessions = append(sessions, s)
			delete(h.sessions, id)
		}
	}
	h.mu.Unlock()
	for _, s := range sessions {
		h.stopSession(s)
	}
}

func (h *Host) stopSession(s *providerSession) {
	if s == nil {
		return
	}
	// Best-effort graceful shutdown over the authenticated loopback endpoint.
	reqCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, s.baseURL+"/v1/shutdown", nil)
	if err == nil {
		req.Header.Set("Authorization", "Bearer "+s.token)
		if resp, doErr := s.client.Do(req); doErr == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}
	cancel()
	select {
	case <-s.exited:
		return
	case <-time.After(1500 * time.Millisecond):
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	select {
	case <-s.exited:
	case <-time.After(3 * time.Second):
	}
}

func (h *Host) removeSession(instanceID string, s *providerSession) {
	h.mu.Lock()
	if h.sessions[instanceID] == s {
		delete(h.sessions, instanceID)
	}
	h.mu.Unlock()
}

// scanInstalled finds installed manifests. If multiple versions of one plugin are
// present (for example after a manual copy), the most recently modified version wins.
func (h *Host) scanInstalled() ([]installedProviderEntry, error) {
	plugins, err := os.ReadDir(h.installedDir())
	if err != nil {
		if os.IsNotExist(err) {
			return []installedProviderEntry{}, nil
		}
		return nil, err
	}
	best := make(map[string]installedProviderEntry)
	for _, p := range plugins {
		if !p.IsDir() {
			continue
		}
		versions, err := os.ReadDir(filepath.Join(h.installedDir(), p.Name()))
		if err != nil {
			continue
		}
		for _, v := range versions {
			if !v.IsDir() {
				continue
			}
			vdir := filepath.Join(h.installedDir(), p.Name(), v.Name())
			manifestBytes, err := os.ReadFile(filepath.Join(vdir, "manifest.json"))
			if err != nil {
				continue
			}
			manifest, err := manifestFromJSON(manifestBytes)
			if err != nil || manifest.ID != p.Name() || manifest.Version != v.Name() {
				continue
			}
			info, err := v.Info()
			if err != nil {
				continue
			}
			entry := installedProviderEntry{Manifest: manifest, VersionDir: vdir, ModTime: info.ModTime()}
			if old, ok := best[manifest.ID]; !ok || info.ModTime().After(old.ModTime) {
				best[manifest.ID] = entry
			}
		}
	}
	out := make([]installedProviderEntry, 0, len(best))
	for _, e := range best {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.ID < out[j].Manifest.ID })
	return out, nil
}

func (h *Host) installedPlugin(pluginID string) (*installedProviderEntry, error) {
	entries, err := h.scanInstalled()
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if entries[i].Manifest.ID == pluginID {
			return &entries[i], nil
		}
	}
	return nil, fmt.Errorf("未安装 Provider 包: %s", pluginID)
}

func (h *Host) executableFor(entry installedProviderEntry) (string, ProviderExecutable, error) {
	exe, ok := entry.Manifest.Executables[currentPlatformKey()]
	if !ok {
		return "", ProviderExecutable{}, fmt.Errorf("Provider %s 不支持当前平台 %s", entry.Manifest.ID, currentPlatformKey())
	}
	clean := filepath.Clean(filepath.FromSlash(exe.Path))
	path := filepath.Join(entry.VersionDir, clean)
	if !pathInsideRoot(entry.VersionDir, path) {
		return "", ProviderExecutable{}, fmt.Errorf("Provider 可执行文件路径不合法")
	}
	return path, exe, nil
}

// ListInstalledProviders returns installed packages without launching them.
func (h *Host) ListInstalledProviders() ([]InstalledProvider, error) {
	entries, err := h.scanInstalled()
	if err != nil {
		return nil, err
	}
	out := make([]InstalledProvider, 0, len(entries))
	for _, e := range entries {
		out = append(out, InstalledProvider{
			Manifest:          e.Manifest,
			InstalledAt:       e.ModTime,
			PlatformSupported: e.Manifest.supportsCurrentPlatform(),
			CurrentPlatform:   currentPlatformKey(),
		})
	}
	return out, nil
}

func (h *Host) Descriptor(instanceID string) (ProviderDescriptor, error) {
	inst, err := h.st.GetProviderInstance(instanceID)
	if err != nil {
		return ProviderDescriptor{}, err
	}
	if inst == nil {
		return ProviderDescriptor{}, fmt.Errorf("Provider 实例不存在")
	}
	entry, err := h.installedPlugin(inst.PluginID)
	if err != nil {
		return ProviderDescriptor{}, err
	}
	return entry.Manifest.descriptorFor(*inst), nil
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

type providerReadyLine struct {
	Ready    bool   `json:"ready"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

func (h *Host) startSession(ctx context.Context, inst model.ProviderInstance) (*providerSession, *ProviderError) {
	entry, err := h.installedPlugin(inst.PluginID)
	if err != nil {
		return nil, newProviderError(ErrUnsupported, "PROVIDER_NOT_INSTALLED", err.Error(), 0)
	}
	exePath, exeSpec, err := h.executableFor(*entry)
	if err != nil {
		return nil, newProviderError(ErrUnsupported, "PLATFORM_UNSUPPORTED", err.Error(), 0)
	}
	if err := os.MkdirAll(h.workDir(inst.ID), 0o755); err != nil {
		return nil, newProviderError(ErrTemporary, "PROVIDER_WORKDIR", "无法创建 Provider 工作目录: "+err.Error(), 0)
	}
	token, err := randomToken()
	if err != nil {
		return nil, newProviderError(ErrTemporary, "PROVIDER_TOKEN", "无法生成 Provider 会话令牌", 0)
	}
	resolvedConfig := make(map[string]string, len(inst.Config))
	for k, v := range inst.Config {
		resolvedConfig[k] = v
	}
	for _, f := range entry.Manifest.ConfigFields {
		if !f.EnvAllowed {
			continue
		}
		if strings.HasPrefix(resolvedConfig[f.Key], "env:") {
			envName := strings.TrimPrefix(resolvedConfig[f.Key], "env:")
			val, ok := os.LookupEnv(envName)
			if !ok {
				return nil, newProviderError(ErrInvalidResponse, "PROVIDER_CONFIG", "Provider 配置引用的环境变量不存在: "+envName, 0)
			}
			resolvedConfig[f.Key] = val
		}
	}
	cfgJSON, err := json.Marshal(resolvedConfig)
	if err != nil {
		return nil, newProviderError(ErrInvalidResponse, "PROVIDER_CONFIG", "Provider 配置无法编码", 0)
	}

	cmd := exec.Command(exePath, exeSpec.Args...)
	cmd.Dir = h.workDir(inst.ID)
	cmd.Env = append(os.Environ(),
		"TAGFLOW_PROVIDER_TOKEN="+token,
		"TAGFLOW_PROVIDER_CONFIG="+string(cfgJSON),
		"TAGFLOW_PROVIDER_WORKDIR="+h.workDir(inst.ID),
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, newProviderError(ErrTemporary, "PROVIDER_START", "无法接管 Provider 输出: "+err.Error(), 0)
	}
	if err := cmd.Start(); err != nil {
		return nil, newProviderError(ErrTemporary, "PROVIDER_START", "Provider 启动失败: "+err.Error(), 0)
	}

	sess := &providerSession{
		instanceID: inst.ID,
		pluginID:   inst.PluginID,
		token:      token,
		cmd:        cmd,
		exited:     make(chan struct{}),
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:               nil,
				MaxIdleConns:        8,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     60 * time.Second,
			},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return fmt.Errorf("Provider 响应不允许重定向")
			},
		},
	}

	readyCh := make(chan string, 1)
	failedCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 4096), 1<<20)
		if scanner.Scan() {
			readyCh <- scanner.Text()
		} else {
			if err := scanner.Err(); err != nil {
				failedCh <- err
			} else {
				failedCh <- io.EOF
			}
		}
		// Drain protocol stdout so the child can never block on a full pipe.
		for scanner.Scan() {
		}
		_ = cmd.Wait()
		close(sess.exited)
		h.removeSession(inst.ID, sess)
	}()

	var readyLine string
	select {
	case readyLine = <-readyCh:
	case err := <-failedCh:
		return nil, newProviderError(ErrTemporary, "PROVIDER_EXITED", "Provider 在就绪前退出: "+err.Error(), 0)
	case <-time.After(providerReadyTimeout):
		_ = cmd.Process.Kill()
		return nil, newProviderError(ErrTemporary, "PROVIDER_START_TIMEOUT", "Provider 启动超时", 0)
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return nil, canceledProviderError()
	}
	var ready providerReadyLine
	if err := json.Unmarshal([]byte(strings.TrimSpace(readyLine)), &ready); err != nil || !ready.Ready || ready.Port <= 0 {
		_ = cmd.Process.Kill()
		return nil, newProviderError(ErrInvalidResponse, "PROVIDER_BAD_READY", "Provider 未返回有效的就绪信息", 0)
	}
	if ready.Protocol != ProviderProtocolV1 {
		_ = cmd.Process.Kill()
		return nil, newProviderError(ErrUnsupported, "PROVIDER_PROTOCOL", "Provider 协议版本不匹配: "+ready.Protocol, 0)
	}
	sess.baseURL = fmt.Sprintf("http://127.0.0.1:%d", ready.Port)
	return sess, nil
}

func (h *Host) sessionFor(ctx context.Context, instanceID string) (*providerSession, *ProviderError) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, newProviderError(ErrTemporary, "HOST_CLOSED", "Provider 宿主正在关闭", 0)
	}
	if s := h.sessions[instanceID]; s != nil && s.alive() {
		h.mu.Unlock()
		return s, nil
	}
	h.mu.Unlock()

	inst, err := h.st.GetProviderInstance(instanceID)
	if err != nil {
		return nil, newProviderError(ErrTemporary, "PROVIDER_LOAD", "读取 Provider 实例失败: "+err.Error(), 0)
	}
	if inst == nil {
		return nil, newProviderError(ErrUnsupported, "PROVIDER_NOT_FOUND", "Provider 实例不存在", 0)
	}
	if !inst.Enabled {
		return nil, newProviderError(ErrUnsupported, "PROVIDER_DISABLED", "Provider 实例已停用", 0)
	}

	// Serialize process startup so concurrent calls share one session and one limiter.
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, newProviderError(ErrTemporary, "HOST_CLOSED", "Provider 宿主正在关闭", 0)
	}
	if s := h.sessions[instanceID]; s != nil && s.alive() {
		return s, nil
	}
	sess, perr := h.startSession(ctx, *inst)
	if perr != nil {
		return nil, perr
	}
	h.sessions[instanceID] = sess
	return sess, nil
}

func (h *Host) dropSession(instanceID string, s *providerSession) {
	h.mu.Lock()
	if h.sessions[instanceID] == s {
		delete(h.sessions, instanceID)
	}
	h.mu.Unlock()
	if s != nil && s.cmd != nil && s.cmd.Process != nil && s.alive() {
		_ = s.cmd.Process.Kill()
	}
}

func providerErrorFromHTTP(status int, body []byte) *ProviderError {
	var env struct {
		Error struct {
			Kind         string `json:"kind"`
			Code         string `json:"code"`
			Message      string `json:"message"`
			RetryAfterMS int64  `json:"retry_after_ms"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) == nil && (env.Error.Code != "" || env.Error.Message != "") {
		kind := env.Error.Kind
		switch kind {
		case ErrRateLimited, ErrTemporary, ErrCircuitOpen, ErrNotFound, ErrUnsupported, ErrInvalidResponse, ErrUpstreamReject:
		default:
			kind = ErrUpstreamReject
		}
		return &ProviderError{
			Kind:       kind,
			Code:       env.Error.Code,
			Message:    env.Error.Message,
			RetryAfter: time.Duration(env.Error.RetryAfterMS) * time.Millisecond,
			HTTPStatus: status,
		}
	}
	msg := strings.TrimSpace(string(body))
	if len(msg) > 300 {
		msg = msg[:300]
	}
	if msg == "" {
		msg = fmt.Sprintf("Provider 返回 HTTP %d", status)
	}
	return &ProviderError{Kind: ErrUpstreamReject, Code: fmt.Sprintf("PROVIDER_HTTP_%d", status), Message: msg, HTTPStatus: status}
}

func (h *Host) doRequest(ctx context.Context, s *providerSession, method, path string, body []byte) (*http.Response, *ProviderError) {
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, newProviderError(ErrInvalidResponse, "PROVIDER_REQUEST", err.Error(), 0)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, canceledProviderError()
		}
		h.dropSession(s.instanceID, s)
		return nil, newProviderError(ErrTemporary, "PROVIDER_UNAVAILABLE", "无法连接 Provider 进程: "+err.Error(), 0)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		return nil, providerErrorFromHTTP(resp.StatusCode, data)
	}
	return resp, nil
}

func (h *Host) callJSON(ctx context.Context, instanceID, method, path string, in any, out any, timeout time.Duration) *ProviderError {
	sess, perr := h.sessionFor(ctx, instanceID)
	if perr != nil {
		return perr
	}
	callCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return newProviderError(ErrInvalidResponse, "PROVIDER_REQUEST", err.Error(), 0)
		}
		body = b
	}
	resp, perr := h.doRequest(callCtx, sess, method, path, body)
	if perr != nil {
		return perr
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out); err != nil {
		return newProviderError(ErrInvalidResponse, "PROVIDER_PARSE", "Provider 响应无法解析: "+err.Error(), 0)
	}
	return nil
}

func (h *Host) Search(ctx context.Context, instanceID string, req SearchRequest) ([]model.DownloadCandidate, *ProviderError) {
	desc, err := h.Descriptor(instanceID)
	if err != nil {
		return nil, newProviderError(ErrUnsupported, "PROVIDER_NOT_FOUND", err.Error(), 0)
	}
	if !hasCapability(desc.Capabilities, "search") {
		return nil, newProviderError(ErrUnsupported, "CAPABILITY_UNSUPPORTED", "该 Provider 不支持搜索", 0)
	}
	limit := req.Limit
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	var out struct {
		Candidates []model.DownloadCandidate `json:"candidates"`
	}
	perr := h.callJSON(ctx, instanceID, http.MethodPost, "/v1/search", map[string]any{
		"source": req.Source, "keyword": req.Keyword, "limit": limit, "page": req.Page,
	}, &out, providerRPCTimeout)
	if perr != nil {
		return nil, perr
	}
	result := make([]model.DownloadCandidate, 0, len(out.Candidates))
	for _, c := range out.Candidates {
		c.ProviderID = instanceID
		if c.Source == "" {
			c.Source = req.Source
		}
		if strings.TrimSpace(c.RemoteID) == "" || strings.TrimSpace(c.Title) == "" {
			continue
		}
		if c.Artists == nil {
			c.Artists = []string{}
		}
		result = append(result, c)
	}
	return result, nil
}

func (h *Host) Resolve(ctx context.Context, instanceID string, req ResolveRequest) (*DownloadPlan, *ProviderError) {
	desc, err := h.Descriptor(instanceID)
	if err != nil {
		return nil, newProviderError(ErrUnsupported, "PROVIDER_NOT_FOUND", err.Error(), 0)
	}
	if !hasCapability(desc.Capabilities, "download") {
		return nil, newProviderError(ErrUnsupported, "CAPABILITY_UNSUPPORTED", "该 Provider 不支持下载", 0)
	}
	var out struct {
		StreamToken string `json:"stream_token"`
		Audio       struct {
			BitrateKbps int    `json:"bitrate_kbps"`
			FormatHint  string `json:"format_hint"`
			SizeBytes   int64  `json:"size_bytes"`
		} `json:"audio"`
	}
	perr := h.callJSON(ctx, instanceID, http.MethodPost, "/v1/resolve", map[string]any{
		"source": req.Source, "remote_id": req.RemoteID, "quality_id": req.QualityID,
	}, &out, providerRPCTimeout)
	if perr != nil {
		return nil, perr
	}
	if strings.TrimSpace(out.StreamToken) == "" {
		return nil, newProviderError(ErrInvalidResponse, "PROVIDER_NO_STREAM", "Provider 未返回音频流句柄", 0)
	}
	return &DownloadPlan{
		StreamToken: out.StreamToken,
		Audio: AudioInfo{
			BitrateKbps: out.Audio.BitrateKbps,
			FormatHint:  out.Audio.FormatHint,
			SizeBytes:   out.Audio.SizeBytes,
		},
	}, nil
}

func (h *Host) OpenStream(ctx context.Context, instanceID string, plan *DownloadPlan) (io.ReadCloser, *ProviderError) {
	if plan == nil || plan.StreamToken == "" {
		return nil, newProviderError(ErrInvalidResponse, "PROVIDER_NO_STREAM", "缺少音频流句柄", 0)
	}
	sess, perr := h.sessionFor(ctx, instanceID)
	if perr != nil {
		return nil, perr
	}
	resp, perr := h.doRequest(ctx, sess, http.MethodGet, "/v1/streams/"+url.PathEscape(plan.StreamToken), nil)
	if perr != nil {
		return nil, perr
	}
	return resp.Body, nil
}

func (h *Host) FetchLyrics(ctx context.Context, instanceID, source, lyricID string) (*Lyrics, *ProviderError) {
	desc, err := h.Descriptor(instanceID)
	if err != nil {
		return nil, newProviderError(ErrUnsupported, "PROVIDER_NOT_FOUND", err.Error(), 0)
	}
	if !hasCapability(desc.Capabilities, "lyrics") {
		return nil, newProviderError(ErrUnsupported, "CAPABILITY_UNSUPPORTED", "该 Provider 不支持歌词", 0)
	}
	var out Lyrics
	perr := h.callJSON(ctx, instanceID, http.MethodPost, "/v1/lyrics", map[string]any{
		"source": source, "lyric_id": lyricID,
	}, &out, providerRPCTimeout)
	if perr != nil {
		return nil, perr
	}
	return &out, nil
}

func (h *Host) FetchArtwork(ctx context.Context, instanceID, source, picID string) ([]byte, *ProviderError) {
	desc, err := h.Descriptor(instanceID)
	if err != nil {
		return nil, newProviderError(ErrUnsupported, "PROVIDER_NOT_FOUND", err.Error(), 0)
	}
	if !hasCapability(desc.Capabilities, "artwork") {
		return nil, newProviderError(ErrUnsupported, "CAPABILITY_UNSUPPORTED", "该 Provider 不支持封面", 0)
	}
	sess, perr := h.sessionFor(ctx, instanceID)
	if perr != nil {
		return nil, perr
	}
	body, _ := json.Marshal(map[string]string{"source": source, "pic_id": picID})
	callCtx, cancel := context.WithTimeout(ctx, providerRPCTimeout)
	defer cancel()
	resp, perr := h.doRequest(callCtx, sess, http.MethodPost, "/v1/artwork", body)
	if perr != nil {
		return nil, perr
	}
	defer resp.Body.Close()
	const maxArtwork = 12 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArtwork+1))
	if err != nil {
		return nil, newProviderError(ErrTemporary, "ARTWORK_READ", "读取 Provider 封面失败: "+err.Error(), 0)
	}
	if len(data) > maxArtwork {
		return nil, newProviderError(ErrUnsupported, "ARTWORK_SIZE_LIMIT", "封面图片超过体积限制", 0)
	}
	if len(data) == 0 {
		return nil, newProviderError(ErrNotFound, "ARTWORK_EMPTY", "Provider 未返回封面图片", 0)
	}
	return data, nil
}

func (h *Host) Test(ctx context.Context, instanceID string) (string, *ProviderError) {
	desc, err := h.Descriptor(instanceID)
	if err != nil {
		return "", newProviderError(ErrUnsupported, "PROVIDER_NOT_FOUND", err.Error(), 0)
	}
	if !hasCapability(desc.Capabilities, "test") {
		return "该 Provider 未声明独立的连接测试能力", nil
	}
	var out struct {
		Message string `json:"message"`
	}
	perr := h.callJSON(ctx, instanceID, http.MethodPost, "/v1/test", map[string]any{}, &out, providerTestTimeout)
	if perr != nil {
		return "", perr
	}
	if strings.TrimSpace(out.Message) == "" {
		out.Message = "连接测试通过"
	}
	return out.Message, nil
}

func hasCapability(caps []string, want string) bool {
	for _, c := range caps {
		if c == want {
			return true
		}
	}
	return false
}
