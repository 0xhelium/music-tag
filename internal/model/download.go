package model

import "time"

// DownloadCandidate is the provider-neutral representation of a searchable track.
// Provider-specific fields must stay inside the provider adapter.
type DownloadCandidate struct {
	ProviderID string   `json:"provider_id"`
	Source     string   `json:"source"`
	RemoteID   string   `json:"remote_id"`
	Title      string   `json:"title"`
	Artists    []string `json:"artists"`
	Album      string   `json:"album"`
	PicID      string   `json:"pic_id,omitempty"`
	LyricID    string   `json:"lyric_id,omitempty"`
	Score      int      `json:"score,omitempty"`
	Note       string   `json:"note,omitempty"`
}

type DownloadImport struct {
	ID             string               `json:"id"`
	ProviderID     string               `json:"provider_id"`
	Source         string               `json:"source"`
	Kind           string               `json:"kind"` // names
	RawInput       string               `json:"raw_input,omitempty"`
	SplitMode      string               `json:"split_mode"`
	Status         string               `json:"status"` // resolving | ready | failed
	Total          int                  `json:"total"`
	ResolvedCount  int                  `json:"resolved_count"`
	AmbiguousCount int                  `json:"ambiguous_count"`
	NotFoundCount  int                  `json:"not_found_count"`
	FailedCount    int                  `json:"failed_count"`
	ErrorMessage   string               `json:"error_message,omitempty"`
	Items          []DownloadImportItem `json:"items,omitempty"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
}

type DownloadImportItem struct {
	ID                string              `json:"id"`
	ImportID          string              `json:"import_id"`
	Ordinal           int                 `json:"ordinal"`
	Keyword           string              `json:"keyword"`
	Status            string              `json:"status"` // pending | resolving | resolved | ambiguous | not_found | failed
	Candidates        []DownloadCandidate `json:"candidates"`
	SelectedCandidate *DownloadCandidate  `json:"selected_candidate,omitempty"`
	ErrorCode         string              `json:"error_code,omitempty"`
	ErrorMessage      string              `json:"error_message,omitempty"`
	CreatedAt         time.Time           `json:"created_at"`
	UpdatedAt         time.Time           `json:"updated_at"`
}

type DownloadJob struct {
	ID             string         `json:"id"`
	ImportID       string         `json:"import_id,omitempty"`
	Title          string         `json:"title"`
	Status         string         `json:"status"` // queued | running | paused | completed | cancelled
	RootID         string         `json:"root_id"`
	Template       string         `json:"template"`
	Quality        string         `json:"quality"`
	ConflictPolicy string         `json:"conflict_policy"` // skip | rename
	FetchCover     bool           `json:"fetch_cover"`
	FetchLyrics    bool           `json:"fetch_lyrics"`
	AutoArchive    bool           `json:"auto_archive"`
	Total          int            `json:"total"`
	DoneCount      int            `json:"done_count"`
	FailedCount    int            `json:"failed_count"`
	SkippedCount   int            `json:"skipped_count"`
	ReviewCount    int            `json:"review_count"`
	Items          []DownloadItem `json:"items,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

type DownloadItem struct {
	ID              string    `json:"id"`
	JobID           string    `json:"job_id"`
	ImportItemID    string    `json:"import_item_id,omitempty"`
	ProviderID      string    `json:"provider_id"`
	Source          string    `json:"source"`
	RemoteID        string    `json:"remote_id"`
	Title           string    `json:"title"`
	Artists         []string  `json:"artists"`
	Album           string    `json:"album"`
	PicID           string    `json:"pic_id,omitempty"`
	LyricID         string    `json:"lyric_id,omitempty"`
	Quality         string    `json:"quality"`
	ActualBitrate   int       `json:"actual_bitrate,omitempty"`
	Status          string    `json:"status"` // queued | running | done | needs_review | failed | skipped | cancelled
	Stage           string    `json:"stage"`
	Progress        int       `json:"progress"`
	BytesDownloaded int64     `json:"bytes_downloaded"`
	BytesTotal      int64     `json:"bytes_total"`
	LocalTrackID    string    `json:"local_track_id,omitempty"`
	DownloadPath    string    `json:"download_path,omitempty"`
	TargetPath      string    `json:"target_path,omitempty"`
	CommitBatchID   string    `json:"commit_batch_id,omitempty"`
	ErrorCode       string    `json:"error_code,omitempty"`
	ErrorMessage    string    `json:"error_message,omitempty"`
	Warning         string    `json:"warning,omitempty"`
	Ordinal         int       `json:"ordinal"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}
