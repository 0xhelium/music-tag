package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/store"
)

const authCookieName = "tagflow_session"

type ctxKeyUser struct{}

type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{attempts: make(map[string][]time.Time)}
}

func (l *loginLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := time.Now().Add(-5 * time.Minute)
	var recent []time.Time
	for _, t := range l.attempts[ip] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	l.attempts[ip] = recent
	return len(recent) < 10
}

func (l *loginLimiter) recordFailure(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts[ip] = append(l.attempts[ip], time.Now())
}

func (l *loginLimiter) clear(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func currentUser(r *http.Request) *store.User {
	if u, ok := r.Context().Value(ctxKeyUser{}).(*store.User); ok {
		return u
	}
	return nil
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS,
	})
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authEnabled {
			next.ServeHTTP(w, r)
			return
		}
		// Static frontend assets & public auth/health endpoints are open
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/") ||
			p == "/api/health" ||
			p == "/api/auth/status" ||
			p == "/api/auth/setup" ||
			p == "/api/auth/login" {
			next.ServeHTTP(w, r)
			return
		}

		c, err := r.Cookie(authCookieName)
		if err != nil || c.Value == "" {
			writeError(w, http.StatusUnauthorized, "未登录或登录已过期")
			return
		}
		u, err := s.store.ValidateSession(c.Value)
		if err != nil || u == nil {
			clearSessionCookie(w, r)
			writeError(w, http.StatusUnauthorized, "登录会话无效，请重新登录")
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyUser{}, u)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	if !s.authEnabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"auth_enabled":  false,
			"initialized":   true,
			"authenticated": true,
		})
		return
	}

	initialized, err := s.store.HasAnyUser()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var user *store.User
	if c, err := r.Cookie(authCookieName); err == nil && c.Value != "" {
		if u, err := s.store.ValidateSession(c.Value); err == nil && u != nil {
			user = u
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"auth_enabled":  true,
		"initialized":   initialized,
		"authenticated": user != nil,
		"user":          user,
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	if !s.authEnabled {
		writeError(w, http.StatusBadRequest, "当前已禁用登录认证")
		return
	}
	initialized, err := s.store.HasAnyUser()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if initialized {
		writeError(w, http.StatusForbidden, "管理员账号已初始化，请直接登录")
		return
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}

	user, err := s.store.CreateUser(body.Username, body.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	tok, exp, err := s.store.CreateSession(user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	setSessionCookie(w, r, tok, exp)
	logger.Module("auth").Info("首次初始化管理员账号成功", "user", user.Username, "ip", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"user":          user,
		"authenticated": true,
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !s.authEnabled {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
		return
	}
	ip := clientIP(r)
	if !s.loginLimit.allow(ip) {
		logger.Module("auth").Warn("登录触发频控拦截", "ip", ip)
		writeError(w, http.StatusTooManyRequests, "登录尝试过于频繁，请 5 分钟后再试")
		return
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}

	user, err := s.store.AuthenticateUser(body.Username, body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if user == nil {
		s.loginLimit.recordFailure(ip)
		logger.Module("auth").Warn("登录失败：用户名或密码错误", "user", body.Username, "ip", ip)
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}

	s.loginLimit.clear(ip)
	tok, exp, err := s.store.CreateSession(user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	setSessionCookie(w, r, tok, exp)
	logger.Module("auth").Info("用户登录成功", "user", user.Username, "ip", ip)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":          user,
		"authenticated": true,
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(authCookieName); err == nil && c.Value != "" {
		_ = s.store.DeleteSession(c.Value)
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil {
		writeError(w, http.StatusUnauthorized, "未登录")
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	if err := s.store.ChangePassword(user.ID, body.CurrentPassword, body.NewPassword); err != nil {
		logger.Module("auth").Warn("修改密码失败", "user", user.Username, "error", err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	logger.Module("auth").Info("用户已修改密码并刷新会话", "user", user.Username, "ip", clientIP(r))
	// Issue a fresh session for the current browser after revoking all old ones
	tok, exp, err := s.store.CreateSession(user.ID)
	if err == nil {
		setSessionCookie(w, r, tok, exp)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
