package api

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tagflow/music-tag/internal/download"
	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func buildProviderZipForAPITest(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain unavailable for provider API integration test")
	}
	providerDir, err := filepath.Abs(filepath.Join("..", "..", "providers", "gdstudio"))
	if err != nil {
		t.Fatal(err)
	}
	binName := "provider-api-test"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	cmd := exec.Command("go", "build", "-trimpath", "-o", binPath, ".")
	cmd.Dir = providerDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build provider: %v\n%s", err, out)
	}
	binBytes, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(binBytes)
	manifest := download.ProviderManifest{
		ManifestVersion: 1,
		ID:              "gdstudio-api-test",
		Name:            "GD Studio API 测试源",
		Version:         "1.0.0",
		Protocol:        download.ProviderProtocolV1,
		Capabilities:    []string{"search", "download", "lyrics", "artwork", "test"},
		Sources:         []download.SourceOption{{Key: "netease", Name: "网易云音乐"}},
		Qualities:       []download.QualityOption{{ID: "320", Label: "320K", BitrateKbps: 320}},
		DefaultQuality:  "320",
		ConfigFields: []download.ProviderConfigField{{
			Key: "api_base_url", Label: "接口地址", Type: "url", Required: true, EnvAllowed: true,
			Default: "https://music-api.gdstudio.xyz/api.php",
		}},
		Executables: map[string]download.ProviderExecutable{
			runtime.GOOS + "/" + runtime.GOARCH: {Path: "bin/" + binName, SHA256: hex.EncodeToString(sum[:])},
		},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mf, _ := zw.Create("manifest.json")
	mb, _ := json.Marshal(manifest)
	_, _ = mf.Write(mb)
	bf, _ := zw.Create("bin/" + binName)
	_, _ = bf.Write(binBytes)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "provider.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return zipPath
}

func uploadProviderZip(t *testing.T, baseURL, zipPath string) (int, download.InstalledProvider, string) {
	t.Helper()
	file, err := os.Open(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("package", filepath.Base(zipPath))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(fw, file)
	_ = mw.Close()
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/download/provider-types/upload", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var installed download.InstalledProvider
	_ = json.Unmarshal(data, &installed)
	return resp.StatusCode, installed, string(data)
}

func TestProviderManagementAPIWithRealPackage(t *testing.T) {
	zipPath := buildProviderZipForAPITest(t)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := NewServer(st, eng, jm)
	srv.SetAuthEnabled(false)
	t.Cleanup(func() {
		srv.Close()
		_ = st.Close()
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("types") == "search" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	// Fresh install has no providers.
	var providerList struct {
		Providers []download.ProviderDescriptor `json:"providers"`
	}
	doJSONRequest(t, http.MethodGet, ts.URL+"/api/download/providers", nil, &providerList)
	if len(providerList.Providers) != 0 {
		t.Fatalf("fresh install must not include any provider, got %+v", providerList.Providers)
	}

	code, installed, body := uploadProviderZip(t, ts.URL, zipPath)
	if code != http.StatusOK || installed.Manifest.ID != "gdstudio-api-test" || !installed.PlatformSupported {
		t.Fatalf("upload provider package failed: code=%d body=%s", code, body)
	}
	var typesRes struct {
		Providers []download.InstalledProvider `json:"providers"`
	}
	doJSONRequest(t, http.MethodGet, ts.URL+"/api/download/provider-types", nil, &typesRes)
	if len(typesRes.Providers) != 1 {
		t.Fatalf("expected one installed provider package, got %+v", typesRes.Providers)
	}

	var invalid map[string]any
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/provider-instances", map[string]any{
		"plugin_id": "gdstudio-api-test",
		"name":      "bad",
		"config":    map[string]string{"api_base_url": "not-a-url"},
		"enabled":   true,
	}, &invalid)
	if code != http.StatusBadRequest {
		t.Fatalf("expected invalid config to be rejected, got %d body=%v", code, invalid)
	}

	var inst providerInstanceView
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/provider-instances", map[string]any{
		"plugin_id": "gdstudio-api-test",
		"name":      "本地测试源",
		"config":    map[string]string{"api_base_url": upstream.URL},
		"enabled":   true,
	}, &inst)
	if code != http.StatusOK || inst.ID == "" || !inst.Enabled || inst.PluginVersion != "1.0.0" {
		t.Fatalf("create provider instance failed: code=%d inst=%+v", code, inst)
	}
	doJSONRequest(t, http.MethodGet, ts.URL+"/api/download/providers", nil, &providerList)
	if len(providerList.Providers) != 1 || providerList.Providers[0].ID != inst.ID {
		t.Fatalf("enabled provider instance missing from download page list: %+v", providerList.Providers)
	}
	var testRes map[string]any
	code = doJSONRequest(t, http.MethodPost, ts.URL+"/api/download/provider-instances/"+inst.ID+"/test", map[string]any{}, &testRes)
	if code != http.StatusOK || testRes["ok"] != true {
		t.Fatalf("provider connection test failed: code=%d body=%v", code, testRes)
	}

	// Disabled instances disappear from download choices.
	code = doJSONRequest(t, http.MethodPut, ts.URL+"/api/download/provider-instances/"+inst.ID, map[string]any{"enabled": false}, &inst)
	if code != http.StatusOK || inst.Enabled {
		t.Fatalf("disable instance failed: code=%d inst=%+v", code, inst)
	}
	providerList.Providers = nil
	doJSONRequest(t, http.MethodGet, ts.URL+"/api/download/providers", nil, &providerList)
	if len(providerList.Providers) != 0 {
		t.Fatalf("disabled instance must not be listed for downloads: %+v", providerList.Providers)
	}

	// Uninstall is rejected while an instance exists, then succeeds after deletion.
	var errResp map[string]any
	code = doJSONRequest(t, http.MethodDelete, ts.URL+"/api/download/provider-types/gdstudio-api-test", nil, &errResp)
	if code != http.StatusConflict {
		t.Fatalf("expected uninstall to be rejected while instance exists, got %d body=%v", code, errResp)
	}
	code = doJSONRequest(t, http.MethodDelete, ts.URL+"/api/download/provider-instances/"+inst.ID, nil, &errResp)
	if code != http.StatusOK {
		t.Fatalf("delete provider instance status=%d body=%v", code, errResp)
	}
	code = doJSONRequest(t, http.MethodDelete, ts.URL+"/api/download/provider-types/gdstudio-api-test", nil, &errResp)
	if code != http.StatusOK {
		t.Fatalf("uninstall provider package status=%d body=%v", code, errResp)
	}
}
