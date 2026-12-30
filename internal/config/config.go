package config

import (
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	ListenAddr   string
	DataDir      string
	MusicDirs    []string
	DownloadDir  string
	OpenBrowser  bool
	DisableAuth  bool
	AuthUser     string
	AuthPass     string
	LogLevel     string
	MaxWorkers   int
	TrackTimeout int // seconds
}

func Default() Config {
	dataDir := os.Getenv("TAGFLOW_DATA_DIR")
	if dataDir == "" {
		if exe, err := os.Executable(); err == nil {
			exeDir := filepath.Dir(exe)
			// If running via `go run` from temp dir, default to ./.tagflow-data
			if strings.Contains(strings.ToLower(exeDir), "go-build") || strings.Contains(strings.ToLower(exeDir), "temp") {
				dataDir = ".tagflow-data"
			} else {
				dataDir = filepath.Join(exeDir, "data")
			}
		} else {
			dataDir = ".tagflow-data"
		}
	}

	addr := os.Getenv("TAGFLOW_ADDR")
	if addr == "" {
		addr = ":8787"
	}

	var dirs []string
	if envDirs := os.Getenv("TAGFLOW_MUSIC_DIRS"); envDirs != "" {
		for _, p := range strings.Split(envDirs, string(os.PathListSeparator)) {
			p = strings.TrimSpace(p)
			if p != "" {
				dirs = append(dirs, p)
			}
		}
	}

	logLevel := os.Getenv("TAGFLOW_LOG_LEVEL")
	if logLevel == "" {
		logLevel = "info"
	}

	return Config{
		ListenAddr:   addr,
		DataDir:      dataDir,
		MusicDirs:    dirs,
		DownloadDir:  os.Getenv("TAGFLOW_DOWNLOAD_DIR"),
		OpenBrowser:  os.Getenv("TAGFLOW_OPEN_BROWSER") == "1",
		DisableAuth:  os.Getenv("TAGFLOW_DISABLE_AUTH") == "1",
		AuthUser:     os.Getenv("TAGFLOW_AUTH_USER"),
		AuthPass:     os.Getenv("TAGFLOW_AUTH_PASS"),
		LogLevel:     logLevel,
		MaxWorkers:   3,
		TrackTimeout: 30,
	}
}
