package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type streamEntry struct {
	RemoteID  string
	QualityID string
	Created   time.Time
}

type providerServer struct {
	upstream *Upstream
	streams  sync.Map
}

func bearerMatches(r *http.Request, token string) bool {
	got := r.Header.Get("Authorization")
	want := "Bearer " + token
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (s *providerServer) newStreamToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (s *providerServer) cleanupStreams() {
	now := time.Now()
	s.streams.Range(func(key, value any) bool {
		if entry, ok := value.(streamEntry); ok && now.Sub(entry.Created) > 30*time.Minute {
			s.streams.Delete(key)
		}
		return true
	})
}

func (s *providerServer) handleSearch(w http.ResponseWriter, r *http.Request) {
	var req SearchRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	cands, perr := s.upstream.Search(r.Context(), req)
	if perr != nil {
		writeProviderError(w, perr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": cands})
}

func (s *providerServer) handleResolve(w http.ResponseWriter, r *http.Request) {
	var req ResolveRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	plan, perr := s.upstream.Resolve(r.Context(), req)
	if perr != nil {
		writeProviderError(w, perr)
		return
	}
	token, err := s.newStreamToken()
	if err != nil {
		writeProviderError(w, newErr("temporary", "STREAM_TOKEN", "无法生成音频流令牌", 0))
		return
	}
	s.cleanupStreams()
	s.streams.Store(token, streamEntry{
		RemoteID:  plan.RemoteID,
		QualityID: plan.QualityID,
		Created:   time.Now(),
	})
	writeJSON(w, http.StatusOK, ResolveResponse{StreamToken: token, Audio: plan.Audio})
}

func (s *providerServer) handleStream(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	value, ok := s.streams.LoadAndDelete(token)
	if !ok {
		writeProviderError(w, newErr("not_found", "STREAM_NOT_FOUND", "音频流令牌不存在或已使用", 0))
		return
	}
	entry := value.(streamEntry)
	resp, perr := s.upstream.OpenMedia(r.Context(), entry.RemoteID, entry.QualityID)
	if perr != nil {
		writeProviderError(w, perr)
		return
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(http.StatusOK)
	buf := make([]byte, 64*1024)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *providerServer) handleLyrics(w http.ResponseWriter, r *http.Request) {
	var req LyricsRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	lyrics, perr := s.upstream.FetchLyrics(r.Context(), req.LyricID)
	if perr != nil {
		writeProviderError(w, perr)
		return
	}
	writeJSON(w, http.StatusOK, lyrics)
}

func (s *providerServer) handleArtwork(w http.ResponseWriter, r *http.Request) {
	var req ArtworkRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	data, contentType, perr := s.upstream.FetchArtwork(r.Context(), req.PicID)
	if perr != nil {
		writeProviderError(w, perr)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *providerServer) handleTest(w http.ResponseWriter, r *http.Request) {
	msg, perr := s.upstream.Test(r.Context())
	if perr != nil {
		writeProviderError(w, perr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
}

func loadConfig() (Config, error) {
	var cfg Config
	raw := strings.TrimSpace(os.Getenv("TAGFLOW_PROVIDER_CONFIG"))
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, fmt.Errorf("TAGFLOW_PROVIDER_CONFIG 不是有效 JSON: %w", err)
		}
	}
	return cfg, nil
}

func main() {
	token := strings.TrimSpace(os.Getenv("TAGFLOW_PROVIDER_TOKEN"))
	if token == "" {
		fmt.Fprintln(os.Stderr, "TAGFLOW_PROVIDER_TOKEN is required")
		os.Exit(2)
	}
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	upstream, err := NewUpstream(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	app := &providerServer{upstream: upstream}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/search", app.handleSearch)
	mux.HandleFunc("POST /v1/resolve", app.handleResolve)
	mux.HandleFunc("GET /v1/streams/{token}", app.handleStream)
	mux.HandleFunc("POST /v1/lyrics", app.handleLyrics)
	mux.HandleFunc("POST /v1/artwork", app.handleArtwork)
	mux.HandleFunc("POST /v1/test", app.handleTest)
	mux.HandleFunc("POST /v1/shutdown", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		go func() {
			time.Sleep(80 * time.Millisecond)
			os.Exit(0)
		}()
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !bearerMatches(r, token) {
			writeJSON(w, http.StatusUnauthorized, ErrorEnvelope{Error: ErrorBody{
				Kind:    "unsupported",
				Code:    "UNAUTHORIZED",
				Message: "缺少或错误的 Provider 会话令牌",
			}})
			return
		}
		mux.ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ready, _ := json.Marshal(map[string]any{"ready": true, "port": port, "protocol": protocolVersion})
	fmt.Println(string(ready))
	if err := http.Serve(ln, handler); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}
