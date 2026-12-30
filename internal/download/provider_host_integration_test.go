package download

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/store"
)

func tinyWAV() []byte {
	const sampleRate = 8000
	const numSamples = sampleRate / 4
	dataSize := numSamples * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	pcm := make([]byte, dataSize)
	for i := 0; i < numSamples; i++ {
		v := int16(math.Sin(2*math.Pi*440*float64(i)/sampleRate) * 3000)
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(v))
	}
	buf.Write(pcm)
	return buf.Bytes()
}

func buildGDStudioTestPackage(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain unavailable for provider build integration test")
	}
	root := filepath.Join("..", "..", "providers", "gdstudio")
	providerDir, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	binName := "provider-under-test"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	cmd := exec.Command("go", "build", "-trimpath", "-o", binPath, ".")
	cmd.Dir = providerDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build gdstudio provider: %v\n%s", err, out)
	}
	binBytes, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	manifest := ProviderManifest{
		ManifestVersion: 1,
		ID:              "gdstudio-test",
		Name:            "GD Studio 测试源",
		Version:         "1.0.0",
		Protocol:        ProviderProtocolV1,
		Capabilities:    []string{"search", "download", "lyrics", "artwork", "test"},
		Sources:         []SourceOption{{Key: "netease", Name: "网易云音乐"}},
		Qualities:       []QualityOption{{ID: "320", Label: "320K", BitrateKbps: 320}},
		DefaultQuality:  "320",
		ConfigFields: []ProviderConfigField{{
			Key: "api_base_url", Label: "接口地址", Type: "url", Required: true, EnvAllowed: true,
			Default: defaultGDStudioTestAPI,
		}},
		Executables: map[string]ProviderExecutable{
			currentPlatformKey(): {Path: "bin/" + binName, SHA256: sha256HexForTest(binBytes)},
		},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mf, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	mb, _ := json.Marshal(manifest)
	_, _ = mf.Write(mb)
	bf, err := zw.Create("bin/" + binName)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = bf.Write(binBytes)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "gdstudio-provider-test.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return zipPath
}

func sha256HexForTest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

const defaultGDStudioTestAPI = "https://music-api.gdstudio.xyz/api.php"

func TestProviderHostInstallsAndStreamsRealGdstudioProvider(t *testing.T) {
	zipPath := buildGDStudioTestPackage(t)
	wavBytes := tinyWAV()
	imgBytes := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4}
	var apiBase string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/audio.wav":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wavBytes)
			return
		case "/cover.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imgBytes)
			return
		}
		q := r.URL.Query()
		switch q.Get("types") {
		case "search":
			_, _ = w.Write([]byte(`[{"id":"287749","name":"天黑黑","artist":["孙燕姿"],"album":"同名专辑","pic_id":"p1","lyric_id":"l1","source":"netease"}]`))
		case "url":
			_, _ = w.Write([]byte(`{"url":"` + apiBase + `/audio.wav","br":"320","size":2048}`))
		case "pic":
			_, _ = w.Write([]byte(`{"url":"` + apiBase + `/cover.png"}`))
		case "lyric":
			_, _ = w.Write([]byte(`{"lyric":"[00:00.00]测试歌词","tlyric":""}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	apiBase = upstream.URL

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	host := NewProviderHost(st)
	defer host.Close()
	installed, err := host.InstallPackage(zipPath)
	if err != nil {
		t.Fatalf("install package: %v", err)
	}
	if installed.Manifest.ID != "gdstudio-test" || !installed.PlatformSupported {
		t.Fatalf("unexpected installed metadata: %+v", installed)
	}
	listed, err := host.ListInstalledProviders()
	if err != nil || len(listed) != 1 || listed[0].Manifest.ID != "gdstudio-test" {
		t.Fatalf("unexpected installed list: %+v err=%v", listed, err)
	}
	inst, err := st.CreateProviderInstance(model.ProviderInstance{
		PluginID: "gdstudio-test", Name: "本地测试源", Enabled: true,
		Config: map[string]string{"api_base_url": upstream.URL},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	desc, err := host.Descriptor(inst.ID)
	if err != nil || desc.ID != inst.ID || len(desc.Sources) != 1 || desc.Sources[0].Key != "netease" {
		t.Fatalf("unexpected descriptor from host: %+v err=%v", desc, err)
	}
	cands, perr := host.Search(ctx, inst.ID, SearchRequest{Source: "netease", Keyword: "天黑黑", Limit: 3})
	if perr != nil || len(cands) != 1 || cands[0].RemoteID != "287749" || cands[0].ProviderID != inst.ID {
		t.Fatalf("unexpected provider search: %+v err=%v", cands, perr)
	}
	plan, perr := host.Resolve(ctx, inst.ID, ResolveRequest{Source: "netease", RemoteID: "287749", QualityID: "320"})
	if perr != nil || plan == nil || plan.StreamToken == "" || plan.Audio.BitrateKbps != 320 {
		t.Fatalf("unexpected resolve via provider: %+v err=%v", plan, perr)
	}
	stream, perr := host.OpenStream(ctx, inst.ID, plan)
	if perr != nil {
		t.Fatalf("open stream: %v", perr)
	}
	streamed, readErr := io.ReadAll(stream)
	_ = stream.Close()
	if readErr != nil || !bytes.Equal(streamed, wavBytes) {
		t.Fatalf("streamed bytes differ from upstream audio: len=%d err=%v", len(streamed), readErr)
	}
	lyrics, perr := host.FetchLyrics(ctx, inst.ID, "netease", "l1")
	if perr != nil || lyrics == nil || !strings.Contains(lyrics.Text, "测试歌词") {
		t.Fatalf("unexpected lyrics from host: %+v err=%v", lyrics, perr)
	}
	art, perr := host.FetchArtwork(ctx, inst.ID, "netease", "p1")
	if perr != nil || !bytes.Equal(art, imgBytes) {
		t.Fatalf("unexpected artwork from host: len=%d err=%v", len(art), perr)
	}
	msg, perr := host.Test(ctx, inst.ID)
	if perr != nil || !strings.Contains(msg, "连接成功") {
		t.Fatalf("provider connection test failed: msg=%q err=%v", msg, perr)
	}
}
