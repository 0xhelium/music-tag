package download

import (
	"context"
	"fmt"
	"io"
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

type AudioInfo struct {
	BitrateKbps int
	FormatHint  string
	SizeBytes   int64
}

type DownloadPlan struct {
	// StreamToken is an opaque, short-lived handle understood by the provider session.
	// It never contains upstream credentials.
	StreamToken string
	Audio       AudioInfo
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

// Gateway is the core-facing interface implemented by the out-of-process provider host.
// The download engine never sees source-specific HTTP details or credentials.
type Gateway interface {
	Descriptor(instanceID string) (ProviderDescriptor, error)
	Search(ctx context.Context, instanceID string, req SearchRequest) ([]model.DownloadCandidate, *ProviderError)
	Resolve(ctx context.Context, instanceID string, req ResolveRequest) (*DownloadPlan, *ProviderError)
	OpenStream(ctx context.Context, instanceID string, plan *DownloadPlan) (io.ReadCloser, *ProviderError)
	FetchLyrics(ctx context.Context, instanceID, source, lyricID string) (*Lyrics, *ProviderError)
	FetchArtwork(ctx context.Context, instanceID, source, picID string) ([]byte, *ProviderError)
	Test(ctx context.Context, instanceID string) (string, *ProviderError)
}
