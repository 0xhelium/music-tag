package download

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	providerPackageMaxFiles        = 2000
	providerPackageMaxUncompressed = int64(768 << 20)
	providerManifestMaxBytes       = int64(1 << 20)
)

func cleanZipEntryName(name string) (string, bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "/") {
		return "", false
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, ":") {
		return "", false
	}
	return clean, true
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Windows may hold executable handles briefly after a process exits (indexers,
// antivirus, or process teardown), so uninstall retries instead of failing the
// request on the first sharing violation.
func removeAllWithRetry(path string) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = os.RemoveAll(path); err == nil {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return err
}

// InstallPackage validates and installs a provider package for the current
// server platform. Only one version of a given plugin ID is retained.
func (h *Host) InstallPackage(zipPath string) (InstalledProvider, error) {
	h.installMu.Lock()
	defer h.installMu.Unlock()

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return InstalledProvider{}, fmt.Errorf("Provider 包不是有效的 ZIP: %w", err)
	}
	defer zr.Close()

	if len(zr.File) == 0 || len(zr.File) > providerPackageMaxFiles {
		return InstalledProvider{}, fmt.Errorf("Provider 包文件数量不合法")
	}
	files := make(map[string]*zip.File, len(zr.File))
	var total int64
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return InstalledProvider{}, fmt.Errorf("Provider 包不允许包含符号链接")
		}
		if f.FileInfo().IsDir() {
			continue
		}
		clean, ok := cleanZipEntryName(f.Name)
		if !ok {
			return InstalledProvider{}, fmt.Errorf("Provider 包包含不安全路径: %s", f.Name)
		}
		name := path.Base(clean)
		if strings.HasPrefix(name, ".") {
			return InstalledProvider{}, fmt.Errorf("Provider 包不允许包含隐藏文件: %s", f.Name)
		}
		total += int64(f.UncompressedSize64)
		if total > providerPackageMaxUncompressed {
			return InstalledProvider{}, fmt.Errorf("Provider 包解压后体积过大")
		}
		if _, dup := files[clean]; dup {
			return InstalledProvider{}, fmt.Errorf("Provider 包包含重复文件: %s", clean)
		}
		files[clean] = f
	}
	manifestFile, ok := files["manifest.json"]
	if !ok {
		return InstalledProvider{}, fmt.Errorf("Provider 包根目录缺少 manifest.json")
	}
	mrc, err := manifestFile.Open()
	if err != nil {
		return InstalledProvider{}, err
	}
	mb, err := io.ReadAll(io.LimitReader(mrc, providerManifestMaxBytes+1))
	_ = mrc.Close()
	if err != nil {
		return InstalledProvider{}, err
	}
	if int64(len(mb)) > providerManifestMaxBytes {
		return InstalledProvider{}, fmt.Errorf("Provider 清单过大")
	}
	manifest, err := manifestFromJSON(mb)
	if err != nil {
		return InstalledProvider{}, err
	}
	if !manifest.supportsCurrentPlatform() {
		return InstalledProvider{}, fmt.Errorf("Provider 包不支持当前服务器平台 %s", currentPlatformKey())
	}

	// Validate declared executable paths against files in the archive before extraction.
	execHashes := make(map[string]string)
	for platform, exe := range manifest.Executables {
		cleanExe, ok := cleanZipEntryName(exe.Path)
		if !ok {
			return InstalledProvider{}, fmt.Errorf("平台 %s 的可执行文件路径不合法", platform)
		}
		if _, exists := files[cleanExe]; !exists {
			return InstalledProvider{}, fmt.Errorf("平台 %s 的可执行文件不存在于 Provider 包中", platform)
		}
		execHashes[cleanExe] = strings.ToLower(exe.SHA256)
	}

	tmpBase := filepath.Join(h.providersDir(), "tmp")
	if err := os.MkdirAll(tmpBase, 0o755); err != nil {
		return InstalledProvider{}, err
	}
	extractDir := filepath.Join(tmpBase, "install-"+uuid.NewString())
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return InstalledProvider{}, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(extractDir)
		}
	}()

	var written int64
	for clean, f := range files {
		rc, err := f.Open()
		if err != nil {
			return InstalledProvider{}, err
		}
		dest := filepath.Join(extractDir, filepath.FromSlash(clean))
		if !pathInsideRoot(extractDir, dest) {
			_ = rc.Close()
			return InstalledProvider{}, fmt.Errorf("Provider 包路径越界: %s", clean)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			_ = rc.Close()
			return InstalledProvider{}, err
		}
		mode := os.FileMode(0o644)
		if _, isExe := execHashes[clean]; isExe {
			mode = 0o755
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return InstalledProvider{}, err
		}
		remaining := providerPackageMaxUncompressed - written
		n, copyErr := io.Copy(out, io.LimitReader(rc, remaining+1))
		closeErr := out.Close()
		_ = rc.Close()
		written += n
		if copyErr != nil || closeErr != nil {
			return InstalledProvider{}, fmt.Errorf("解压 Provider 包失败: %v", copyErr)
		}
		if written > providerPackageMaxUncompressed {
			return InstalledProvider{}, fmt.Errorf("Provider 包解压后体积过大")
		}
	}

	for rel, want := range execHashes {
		got, err := sha256File(filepath.Join(extractDir, filepath.FromSlash(rel)))
		if err != nil {
			return InstalledProvider{}, err
		}
		if !strings.EqualFold(got, want) {
			return InstalledProvider{}, fmt.Errorf("可执行文件校验失败: %s", rel)
		}
	}

	// Replace the installed plugin only after the new package is fully validated.
	h.InvalidatePlugin(manifest.ID)
	pluginDir := filepath.Join(h.installedDir(), manifest.ID)
	if err := os.MkdirAll(h.installedDir(), 0o755); err != nil {
		return InstalledProvider{}, err
	}
	backupDir := ""
	if _, err := os.Stat(pluginDir); err == nil {
		backupDir = pluginDir + ".bak-" + uuid.NewString()
		if err := os.Rename(pluginDir, backupDir); err != nil {
			return InstalledProvider{}, err
		}
	}
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, pluginDir)
		}
		return InstalledProvider{}, err
	}
	targetVersionDir := filepath.Join(pluginDir, manifest.Version)
	if err := os.Rename(extractDir, targetVersionDir); err != nil {
		_ = os.RemoveAll(pluginDir)
		if backupDir != "" {
			_ = os.Rename(backupDir, pluginDir)
		}
		return InstalledProvider{}, err
	}
	cleanup = false
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	info, err := os.Stat(targetVersionDir)
	if err != nil {
		return InstalledProvider{}, err
	}
	return InstalledProvider{
		Manifest:          manifest,
		InstalledAt:       info.ModTime(),
		PlatformSupported: true,
		CurrentPlatform:   currentPlatformKey(),
	}, nil
}

// UninstallPlugin removes an installed package after all its instances are deleted.
func (h *Host) UninstallPlugin(pluginID string) error {
	if !providerIDRe.MatchString(pluginID) {
		return fmt.Errorf("Provider ID 不合法")
	}
	h.installMu.Lock()
	defer h.installMu.Unlock()
	n, err := h.st.CountProviderInstancesByPlugin(pluginID)
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("仍有 %d 个 Provider 实例使用该包，请先删除实例", n)
	}
	h.InvalidatePlugin(pluginID)
	target := filepath.Join(h.installedDir(), pluginID)
	if _, err := os.Stat(target); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("Provider 包未安装")
		}
		return err
	}
	return removeAllWithRetry(target)
}
