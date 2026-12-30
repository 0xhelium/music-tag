package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/tagflow/music-tag/internal/api"
	"github.com/tagflow/music-tag/internal/config"
	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scanner"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func main() {
	cfg := config.Default()

	var (
		addr        = flag.String("addr", cfg.ListenAddr, "HTTP listen address (e.g. :8787 or 127.0.0.1:8787)")
		dataDir     = flag.String("data", cfg.DataDir, "Data directory for SQLite index and undo blobs")
		musicDir    = flag.String("music", "", "Optional music directory to auto-register and scan on startup")
		downloadDir = flag.String("downloads", cfg.DownloadDir, "Download workspace directory (outside library roots)")
		openBrowser = flag.Bool("open", cfg.OpenBrowser, "Automatically open browser on startup")
		noAuth      = flag.Bool("no-auth", cfg.DisableAuth, "Disable web login authentication (for trusted localhost use only)")
		logLevel    = flag.String("log-level", cfg.LogLevel, "Log level: debug | info | warn | error")
		workers     = flag.Int("workers", cfg.MaxWorkers, "Concurrent scrape workers")
	)
	flag.Parse()

	logFile, closeLog := logger.Init(*dataDir, *logLevel)
	defer closeLog()
	appLog := logger.Module("app")

	st, err := store.Open(*dataDir)
	if err != nil {
		appLog.Error("打开 SQLite 数据库失败", "data_dir", *dataDir, "error", err)
		log.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	if !*noAuth && cfg.AuthUser != "" && cfg.AuthPass != "" {
		if err := st.EnsureEnvAdmin(cfg.AuthUser, cfg.AuthPass); err != nil {
			appLog.Warn("环境变量初始化管理员账号失败", "error", err)
		} else {
			appLog.Info("已检查/初始化环境变量管理员账号", "user", cfg.AuthUser)
		}
	}

	settings, _ := st.GetSettings()
	if strings.TrimSpace(settings.DownloadDir) == "" && strings.TrimSpace(*downloadDir) != "" {
		// Environment/CLI supplies the initial download workspace; it can still be
		// changed later in Settings.
		settings.DownloadDir = strings.TrimSpace(*downloadDir)
		_ = st.SaveSettings(settings)
	}
	eng := scraper.NewEngine(settings.HTTPProxy)
	jm := jobs.NewManager(st, eng, *workers, cfg.TrackTimeout)

	// Backfill filename/tag mismatch flags for existing indexed tracks in background
	go func() {
		if basics, err := st.ListAllTrackBasics(); err == nil {
			for _, t := range basics {
				mm, detail := scraper.DetectFilenameTagMismatch(t.FileName, t.Title, t.Artist)
				_ = st.UpdateTrackMismatch(t.ID, mm, detail)
			}
		}
	}()

	srv := api.NewServer(st, eng, jm)
	defer srv.Close()
	srv.SetAuthEnabled(!*noAuth)
	srv.SetLogFile(logFile)

	// Auto-register CLI/env music directories
	startupDirs := append([]string(nil), cfg.MusicDirs...)
	if strings.TrimSpace(*musicDir) != "" {
		startupDirs = append(startupDirs, strings.TrimSpace(*musicDir))
	}
	for _, dir := range startupDirs {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			root, err := st.AddRoot(dir, "")
			if err == nil {
				go func(rPath string, rt model.LibraryRoot) {
					res, err := scanner.ScanRoot(context.Background(), st, rt, nil)
					if err != nil {
						log.Printf("startup scan %s error: %v", rPath, err)
					} else {
						log.Printf("startup scan %s done: scanned=%d added=%d updated=%d skipped=%d", rPath, res.Scanned, res.Added, res.Updated, res.Skipped)
						if len(res.AddedIDs) > 0 {
							srv.MaybeAutoScrapeAdded("启动扫描自动刮削", res.AddedIDs, false)
						}
					}
				}(root.Path, root)
			}
		}
	}
	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		displayURL := buildDisplayURL(*addr)
		appLog.Info("TagFlow 曲库清洗工作台已启动",
			"url", displayURL,
			"data_dir", *dataDir,
			"log_file", logFile,
			"log_level", *logLevel,
			"auth_enabled", !*noAuth,
			"workers", *workers,
		)
		if *openBrowser {
			time.Sleep(450 * time.Millisecond)
			openSystemBrowser(displayURL)
		}
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			appLog.Error("HTTP 服务异常退出", "error", err)
			log.Fatalf("server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh

	appLog.Info("收到退出信号，正在优雅关闭 TagFlow", "signal", sig.String())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

func buildDisplayURL(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "http://127.0.0.1" + addr
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "http://127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
		return "http://" + addr
	}
	return addr
}

func openSystemBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		fmt.Printf("请手动在浏览器打开: %s\n", url)
	}
}
