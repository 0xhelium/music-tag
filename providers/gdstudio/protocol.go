package main

import (
	"encoding/json"
	"net/http"
)

const protocolVersion = "tagflow-provider-v1"

type Config struct {
	APIBaseURL string `json:"api_base_url"`
	HTTPProxy  string `json:"http_proxy"`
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
	default:
		status = http.StatusBadGateway
	}
	writeJSON(w, status, ErrorEnvelope{Error: ErrorBody{
		Kind: e.Kind, Code: e.Code, Message: e.Message, RetryAfterMS: e.RetryAfter.Milliseconds(),
	}})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(out); err != nil {
		writeProviderError(w, &ProviderError{Kind: "invalid_response", Code: "BAD_REQUEST", Message: "请求 JSON 无法解析", HTTPStatus: http.StatusBadRequest})
		return false
	}
	return true
}
