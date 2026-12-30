package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const protocolVersion = "tagflow-provider-v1"

// flexBool unmarshals both JSON booleans (true/false) and string booleans ("true"/"false"/"1"/"0"),
// matching TagFlow's map[string]string TAGFLOW_PROVIDER_CONFIG serialization.
type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*b = false
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(strings.ToLower(s))
		*b = flexBool(s == "true" || s == "1" || s == "yes" || s == "on")
		return nil
	}
	if v, err := strconv.ParseBool(string(trimmed)); err == nil {
		*b = flexBool(v)
		return nil
	}
	*b = false
	return nil
}

type Config struct {
	ServerURL          string   `json:"server_url"`
	Username           string   `json:"username"`
	Password           string   `json:"password"`
	HTTPProxy          string   `json:"http_proxy"`
	InsecureSkipVerify flexBool `json:"insecure_skip_verify"`
}

type Candidate struct {
	ProviderID string   `json:"provider_id,omitempty"`
	Source     string   `json:"source"`
	RemoteID   string   `json:"remote_id"`
	Title      string   `json:"title"`
	Artists    []string `json:"artists"`
	Album      string   `json:"album"`
	PicID      string   `json:"pic_id,omitempty"`
	LyricID    string   `json:"lyric_id,omitempty"`
}

type SearchRequest struct {
	Source  string `json:"source"`
	Keyword string `json:"keyword"`
	Limit   int    `json:"limit"`
	Page    int    `json:"page"`
}

type ResolveRequest struct {
	Source    string `json:"source"`
	RemoteID  string `json:"remote_id"`
	QualityID string `json:"quality_id"`
}

type AudioInfo struct {
	BitrateKbps int    `json:"bitrate_kbps"`
	FormatHint  string `json:"format_hint"`
	SizeBytes   int64  `json:"size_bytes"`
}

type ResolveResponse struct {
	StreamToken string    `json:"stream_token"`
	Audio       AudioInfo `json:"audio"`
}

type LyricsRequest struct {
	Source  string `json:"source"`
	LyricID string `json:"lyric_id"`
}

type LyricsResponse struct {
	Text        string `json:"text"`
	Translation string `json:"translation"`
}

type ArtworkRequest struct {
	Source string `json:"source"`
	PicID  string `json:"pic_id"`
}

type ErrorBody struct {
	Kind         string `json:"kind"`
	Code         string `json:"code"`
	Message      string `json:"message"`
	RetryAfterMS int64  `json:"retry_after_ms,omitempty"`
}

type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

type ProviderError struct {
	Kind       string
	Code       string
	Message    string
	RetryAfter time.Duration
	HTTPStatus int
}

func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func newErr(kind, code, message string, retry time.Duration) *ProviderError {
	return &ProviderError{Kind: kind, Code: code, Message: message, RetryAfter: retry}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeProviderError(w http.ResponseWriter, e *ProviderError) {
	if e == nil {
		e = &ProviderError{Kind: "invalid_response", Code: "PROVIDER_ERROR", Message: "Provider 内部错误"}
	}
	status := e.HTTPStatus
	switch {
	case status >= 400 && status < 600:
	case e.Kind == "rate_limited":
		status = http.StatusTooManyRequests
	case e.Kind == "circuit_open":
		status = 521
	case e.Kind == "not_found":
		status = http.StatusNotFound
	case e.Kind == "unsupported":
		status = http.StatusNotImplemented
	case e.Kind == "upstream_rejected":
		status = http.StatusForbidden
	default:
		status = http.StatusBadGateway
	}
	writeJSON(w, status, ErrorEnvelope{Error: ErrorBody{
		Kind:         e.Kind,
		Code:         e.Code,
		Message:      e.Message,
		RetryAfterMS: e.RetryAfter.Milliseconds(),
	}})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(out); err != nil {
		writeProviderError(w, &ProviderError{
			Kind:       "invalid_response",
			Code:       "BAD_REQUEST",
			Message:    "请求 JSON 无法解析",
			HTTPStatus: http.StatusBadRequest,
		})
		return false
	}
	return true
}
