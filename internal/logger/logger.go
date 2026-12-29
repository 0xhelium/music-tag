package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Entry struct {
	Time    string         `json:"time"`
	Level   string         `json:"level"`
	Module  string         `json:"module,omitempty"`
	Message string         `json:"message"`
	Attrs   map[string]any `json:"attrs,omitempty"`
}

type RingBuffer struct {
	mu      sync.RWMutex
	entries []Entry
	max     int
}

func NewRingBuffer(max int) *RingBuffer {
	if max <= 0 {
		max = 500
	}
	return &RingBuffer{
		entries: make([]Entry, 0, max),
		max:     max,
	}
}

func (r *RingBuffer) Add(e Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.entries) >= r.max {
		copy(r.entries, r.entries[1:])
		r.entries[len(r.entries)-1] = e
	} else {
		r.entries = append(r.entries, e)
	}
}

func (r *RingBuffer) List(levelFilter, query string, limit int) []Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if limit <= 0 || limit > r.max {
		limit = 200
	}
	lvl := strings.ToUpper(strings.TrimSpace(levelFilter))
	q := strings.ToLower(strings.TrimSpace(query))

	out := make([]Entry, 0, min(limit, len(r.entries)))
	// Newest first for convenient troubleshooting in UI
	for i := len(r.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := r.entries[i]
		if lvl != "" && lvl != "ALL" && e.Level != lvl {
			continue
		}
		if q != "" {
			hay := strings.ToLower(e.Module + " " + e.Message + " " + fmt.Sprint(e.Attrs))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

type rotatingFileWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	file     *os.File
	size     int64
}

func newRotatingFileWriter(path string, maxBytes int64) (*rotatingFileWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	var sz int64
	if info, err := f.Stat(); err == nil {
		sz = info.Size()
	}
	return &rotatingFileWriter{path: path, maxBytes: maxBytes, file: f, size: sz}, nil
}

func (w *rotatingFileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.size+int64(len(p)) > w.maxBytes {
		_ = w.file.Close()
		bak := w.path + ".1"
		_ = os.Remove(bak)
		_ = os.Rename(w.path, bak)
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return 0, err
		}
		w.file = f
		w.size = 0
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *rotatingFileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		return w.file.Close()
	}
	return nil
}

type teeHandler struct {
	base   slog.Handler
	ring   *RingBuffer
	attrs  []slog.Attr
	module string
}

func (h *teeHandler) Enabled(ctx context.Context, lvl slog.Level) bool {
	return h.base.Enabled(ctx, lvl)
}

func (h *teeHandler) Handle(ctx context.Context, r slog.Record) error {
	if h.ring != nil {
		attrMap := make(map[string]any)
		mod := h.module
		for _, a := range h.attrs {
			if a.Key == "module" {
				mod = a.Value.String()
			} else {
				attrMap[a.Key] = a.Value.Any()
			}
		}
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "module" {
				mod = a.Value.String()
			} else {
				attrMap[a.Key] = a.Value.Any()
			}
			return true
		})
		if len(attrMap) == 0 {
			attrMap = nil
		}
		h.ring.Add(Entry{
			Time:    r.Time.Format("2006-01-02 15:04:05"),
			Level:   r.Level.String(),
			Module:  mod,
			Message: r.Message,
			Attrs:   attrMap,
		})
	}
	return h.base.Handle(ctx, r)
}

func (h *teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	mod := h.module
	merged := append(append([]slog.Attr(nil), h.attrs...), attrs...)
	for _, a := range attrs {
		if a.Key == "module" {
			mod = a.Value.String()
		}
	}
	return &teeHandler{
		base:   h.base.WithAttrs(attrs),
		ring:   h.ring,
		attrs:  merged,
		module: mod,
	}
}

func (h *teeHandler) WithGroup(name string) slog.Handler {
	return &teeHandler{
		base:   h.base.WithGroup(name),
		ring:   h.ring,
		attrs:  h.attrs,
		module: h.module,
	}
}

var (
	globalRing = NewRingBuffer(600)
	globalFile *rotatingFileWriter
)

func ParseLevel(levelStr string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// Init configures the global slog logger to write human-readable structured logs to stdout,
// an optional rotating log file under dataDir/logs/tagflow.log, and an in-memory ring buffer.
func Init(dataDir, levelStr string) (logFilePath string, closeFn func()) {
	lvl := ParseLevel(levelStr)
	writers := []io.Writer{os.Stdout}

	var fileCloser io.Closer
	if strings.TrimSpace(dataDir) != "" {
		logFilePath = filepath.Join(dataDir, "logs", "tagflow.log")
		if fw, err := newRotatingFileWriter(logFilePath, 10<<20); err == nil {
			globalFile = fw
			fileCloser = fw
			writers = append(writers, fw)
		}
	}

	out := io.MultiWriter(writers...)
	textHandler := slog.NewTextHandler(out, &slog.HandlerOptions{
		Level: lvl,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				if t, ok := a.Value.Any().(time.Time); ok {
					a.Value = slog.StringValue(t.Format("2006-01-02 15:04:05.000"))
				}
			}
			return a
		},
	})

	h := &teeHandler{base: textHandler, ring: globalRing}
	slog.SetDefault(slog.New(h))

	return logFilePath, func() {
		if fileCloser != nil {
			_ = fileCloser.Close()
		}
	}
}

func Recent(levelFilter, query string, limit int) []Entry {
	return globalRing.List(levelFilter, query, limit)
}

func Module(name string) *slog.Logger {
	return slog.Default().With("module", name)
}
