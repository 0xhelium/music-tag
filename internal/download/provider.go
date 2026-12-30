package download

import (
	"context"
	"fmt"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type RateRule struct {
	WindowSeconds int `json:"window_seconds"`
	Limit         int `json:"limit"`
}

type SourceOption struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

type QualityOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	BitrateKbps int    `json:"bitrate_kbps"`
	Lossless    bool   `json:"lossless,omitempty"`
}

type ProviderDescriptor struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Version        string          `json:"version"`
	DefaultQuality string          `json:"default_quality"`
	Sources        []SourceOption  `json:"sources"`
	Qualities      []QualityOption `json:"qualities"`
	RateRules      []RateRule      `json:"rate_rules"`
	Capabilities   []string        `json:"capabilities"`
}

type SearchRequest struct {
	Source  string
	Keyword string
	Limit   int
	Page    int
}

type ResolveRequest struct {
	Source    string
	RemoteID  string
	QualityID string
}

type DownloadResource struct {
	URL     string
	Headers map[string]string
}

type AudioInfo struct {
	BitrateKbps int
	FormatHint  string
	SizeBytes   int64
}

type DownloadPlan struct {
	Resources []DownloadResource
	Audio     AudioInfo
}

type Lyrics struct {
	Text        string
	Translation string
}

const (
	ErrRateLimited     = "rate_limited"
	ErrTemporary       = "temporary"
	ErrCircuitOpen     = "circuit_open"
	ErrNotFound        = "not_found"
	ErrUnsupported     = "unsupported"
	ErrInvalidResponse = "invalid_response"
	ErrUpstreamReject  = "upstream_rejected"
)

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
	if e.Code != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Message
}

func newProviderError(kind, code, message string, retryAfter time.Duration) *ProviderError {
	return &ProviderError{Kind: kind, Code: code, Message: message, RetryAfter: retryAfter}
}

func (e *ProviderError) retryable() bool {
	if e == nil {
		return false
	}
	switch e.Kind {
	case ErrRateLimited, ErrTemporary, ErrCircuitOpen:
		return true
	default:
		return false
	}
}

// Provider is the only boundary that knows an upstream music API.
// Implementations translate source-specific protocols into the shared models above.
type Provider interface {
	Descriptor() ProviderDescriptor
	Search(ctx context.Context, req SearchRequest) ([]model.DownloadCandidate, *ProviderError)
	Resolve(ctx context.Context, req ResolveRequest) (*DownloadPlan, *ProviderError)
	FetchLyrics(ctx context.Context, source, lyricID string) (*Lyrics, *ProviderError)
	FetchArtworkURL(ctx context.Context, source, picID string) (string, *ProviderError)
}
