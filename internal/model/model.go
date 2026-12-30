package model

import "time"

type LibraryRoot struct {
	ID        string    `json:"id"`
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type TagFields struct {
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	AlbumArtist string `json:"album_artist"`
	Year        string `json:"year"`
	TrackNumber string `json:"track_number"`
	DiscNumber  string `json:"disc_number"`
	Genre       string `json:"genre"`
	Lyrics      string `json:"lyrics"`
	CoverURL    string `json:"cover_url,omitempty"`
	CoverInfo   string `json:"cover_info,omitempty"`
}

type Track struct {
	ID            string    `json:"id"`
	RootID        string    `json:"root_id"`
	FilePath      string    `json:"file_path"`
	FileName      string    `json:"file_name"`
	DirName       string    `json:"dir_name"`
	FileSize      int64     `json:"file_size"`
	ModTime       int64     `json:"mod_time"`
	Format        string    `json:"format"`
	DurationMs    int64     `json:"duration_ms"`
	BitRate       uint      `json:"bitrate"`
	SampleRate    uint      `json:"sample_rate"`
	BitDepth      uint      `json:"bit_depth"`
	Title         string    `json:"title"`
	Artist        string    `json:"artist"`
	Album         string    `json:"album"`
	AlbumArtist   string    `json:"album_artist"`
	Year          string    `json:"year"`
	TrackNumber   string    `json:"track_number"`
	DiscNumber    string    `json:"disc_number"`
	Genre         string    `json:"genre"`
	HasLyrics     bool      `json:"has_lyrics"`
	Lyrics        string    `json:"lyrics,omitempty"`
	HasCover      bool      `json:"has_cover"`
	CoverWidth    int       `json:"cover_width"`
	CoverHeight   int       `json:"cover_height"`
	CoverBytes    int       `json:"cover_bytes"`
	CoverMime     string    `json:"cover_mime"`
	Status        string    `json:"status"` // idle | queued | running | staged | review | failed | committed
	StageText     string    `json:"stage_text"`
	LastErrorCode string    `json:"last_error_code,omitempty"`
	LastErrorMsg  string    `json:"last_error_msg,omitempty"`
	Confidence       int       `json:"confidence"`
	IsInbox          bool      `json:"is_inbox"`
	FilenameMismatch bool      `json:"filename_mismatch"`
	MismatchDetail   string    `json:"mismatch_detail,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`

	// Joined/transient fields for API responses
	Staged      *StagedChange `json:"staged,omitempty"`
	LatestJob   *JobItem      `json:"latest_job,omitempty"`
}

type FieldAcceptance map[string]bool

type StagedChange struct {
	TrackID           string          `json:"track_id"`
	Source            string          `json:"source"`
	Confidence        int             `json:"confidence"`
	Proposed          TagFields       `json:"proposed"`
	AcceptedFields    FieldAcceptance `json:"accepted_fields"`
	CoverTempBlob     string          `json:"cover_temp_blob,omitempty"`
	TargetFileName    string          `json:"target_file_name,omitempty"`
	TargetRelPath     string          `json:"target_rel_path,omitempty"`
	HasProposedLyrics bool            `json:"has_proposed_lyrics,omitempty"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

type OrganizePreviewItem struct {
	TrackID       string `json:"track_id"`
	RootID        string `json:"root_id"`
	RootName      string `json:"root_name"`
	OrigRelPath   string `json:"orig_rel_path"`
	TargetRelPath string `json:"target_rel_path"`
	Status        string `json:"status"` // move | unchanged | conflict_skip | conflict_rename
	ConflictMsg   string `json:"conflict_msg,omitempty"`
}

type OrganizePreviewResult struct {
	Items          []OrganizePreviewItem `json:"items"`
	MoveCount      int                   `json:"move_count"`
	UnchangedCount int                   `json:"unchanged_count"`
	ConflictCount  int                   `json:"conflict_count"`
}

type SourceTrace struct {
	Source    string `json:"source"`
	OK        bool   `json:"ok"`
	Warn      bool   `json:"warn,omitempty"`
	ElapsedMs int64  `json:"elapsed_ms"`
	ErrorCode string `json:"error_code,omitempty"`
	Detail    string `json:"detail"`
	RawLog    string `json:"raw_log,omitempty"`
}

type Candidate struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Source     string    `json:"source"`
	Confidence int       `json:"confidence"`
	DurationMs int64     `json:"duration_ms,omitempty"`
	Tags       TagFields `json:"tags"`
	CoverURL   string    `json:"cover_url,omitempty"`
	SourceURL  string    `json:"source_url,omitempty"`
	MatchNotes string    `json:"match_notes,omitempty"`
}

type BatchJob struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Status      string    `json:"status"` // running | paused | completed | cancelled
	Total       int       `json:"total"`
	DoneCount   int       `json:"done_count"`
	StagedCount int       `json:"staged_count"`
	ReviewCount int       `json:"review_count"`
	FailedCount int       `json:"failed_count"`
	Appended    bool      `json:"appended,omitempty"`
	AddedCount  int       `json:"added_count,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type JobItem struct {
	ID           string        `json:"id"`
	JobID        string        `json:"job_id"`
	TrackID      string        `json:"track_id"`
	Status       string        `json:"status"` // queued | running | staged | review | failed
	Stage        string        `json:"stage"`
	Confidence   int           `json:"confidence"`
	ErrorCode    string        `json:"error_code,omitempty"`
	ErrorMessage string        `json:"error_message,omitempty"`
	ReviewReason string        `json:"review_reason,omitempty"`
	RawLog       string        `json:"raw_log,omitempty"`
	Traces       []SourceTrace `json:"traces"`
	Candidates   []Candidate   `json:"candidates"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

type CommitBatch struct {
	ID         string      `json:"id"`
	Summary    string      `json:"summary"`
	TrackCount int         `json:"track_count"`
	Undone     bool        `json:"undone"`
	CreatedAt  time.Time   `json:"created_at"`
	Entries    []UndoEntry `json:"entries,omitempty"`
}

type UndoEntry struct {
	ID            string    `json:"id"`
	BatchID       string    `json:"batch_id"`
	TrackID       string    `json:"track_id"`
	OrigPath      string    `json:"orig_path"`
	NewPath       string    `json:"new_path"`
	OrigTags      TagFields `json:"orig_tags"`
	OrigCoverBlob string    `json:"orig_cover_blob"`
	OrigCoverMime string    `json:"orig_cover_mime"`
	HadCover      bool      `json:"had_cover"`
	CreatedAt     time.Time `json:"created_at"`
}

type LibraryStats struct {
	Total         int `json:"total"`
	Inbox         int `json:"inbox"`
	Staged        int `json:"staged"`
	Review        int `json:"review"`
	Failed        int `json:"failed"`
	Mismatch      int `json:"mismatch"`
	MissingCover  int `json:"missing_cover"`
	MissingLyrics int `json:"missing_lyrics"`
	LowResCover   int `json:"low_res_cover"`
}

type DirFacet struct {
	Path        string `json:"path"`
	TrackCount  int    `json:"track_count"`
	StagedCount int    `json:"staged_count"`
}

type AlbumFacet struct {
	Album         string `json:"album"`
	AlbumArtist   string `json:"album_artist"`
	Year          string `json:"year"`
	TrackCount    int    `json:"track_count"`
	StagedCount   int    `json:"staged_count"`
	SampleTrackID string `json:"sample_track_id"`
	HasCover      bool   `json:"has_cover"`
}

type ArtistFacet struct {
	Artist       string `json:"artist"`
	TrackCount   int    `json:"track_count"`
	AlbumCount   int    `json:"album_count"`
	StagedCount  int    `json:"staged_count"`
	HasAvatar    bool   `json:"has_avatar"`
	AvatarBlob   string `json:"avatar_blob,omitempty"`
	AvatarSource string `json:"avatar_source,omitempty"`
	ExportedPath string `json:"exported_path,omitempty"`
}

type ArtistProfile struct {
	Name         string    `json:"name"`
	AvatarBlob   string    `json:"avatar_blob"`
	AvatarURL    string    `json:"avatar_url"`
	Source       string    `json:"source"`
	Width        int       `json:"width"`
	Height       int       `json:"height"`
	ExportedPath string    `json:"exported_path"`
	DetectedDir  string    `json:"detected_dir,omitempty"`
	TrackCount   int       `json:"track_count"`
	AlbumCount   int       `json:"album_count"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type AIAnalysis struct {
	Verdict                 string `json:"verdict"` // filename_wrong | tags_wrong | both_dirty | consistent
	Reason                  string `json:"reason"`
	SuggestedTitle          string `json:"suggested_title"`
	SuggestedArtist         string `json:"suggested_artist"`
	SuggestedAlbum          string `json:"suggested_album"`
	SuggestedGenre          string `json:"suggested_genre"`
	SuggestedFileName       string `json:"suggested_file_name"`
	RecommendedCandidateIdx int    `json:"recommended_candidate_idx"`
	Confidence              int    `json:"confidence"`
	Model                   string `json:"model"`
}

type LibraryFacets struct {
	Dirs    []DirFacet    `json:"dirs"`
	Albums  []AlbumFacet  `json:"albums"`
	Artists []ArtistFacet `json:"artists"`
}

type SSEEvent struct {
	Type      string    `json:"type"` // job_update | item_update | log | scan_update | commit_update | commit_state
	JobID     string    `json:"job_id,omitempty"`
	TrackID   string    `json:"track_id,omitempty"`
	Timestamp time.Time `json:"timestamp"`
	Payload   any       `json:"payload"`
}

type CommitState struct {
	Running     bool   `json:"running"`
	Operation   string `json:"operation,omitempty"` // commit | undo
	Total       int    `json:"total"`
	Done        int    `json:"done"`
	Succeeded   int    `json:"succeeded"`
	Failed      int    `json:"failed"`
	CurrentFile string `json:"current_file,omitempty"`
}

type AppSettings struct {
	SourcesOrder        []string `json:"sources_order"`      // e.g. ["netease", "itunes", "musicbrainz", "qqmusic", "lrclib"]
	AutoStageThresh     int      `json:"auto_stage_thresh"`  // default 85
	MinCoverSize        int      `json:"min_cover_size"`     // default 600
	ScrapeConcurrency   int      `json:"scrape_concurrency"` // default 2 (1..8)
	ScrapeDelayMs       int      `json:"scrape_delay_ms"`    // default 600ms per-source pacing
	ScrapeMaxRetries    int      `json:"scrape_max_retries"` // default 3 (0..6) on rate-limit/5xx
	AutoSimplified       bool     `json:"auto_simplified"`       // convert Traditional Chinese to Simplified Chinese
	AutoScrapeOnImport   bool     `json:"auto_scrape_on_import"` // auto-queue newly scanned/uploaded tracks for scraping
	AutoScrapeOnDownload bool     `json:"auto_scrape_on_download"` // auto-queue archived download tracks for multi-source metadata enrichment
	AutoScanIntervalMin  int      `json:"auto_scan_interval_min"` // periodic incremental scan interval in minutes (0 = disabled)
	ArtistSeparator      string   `json:"artist_separator"`      // unified multi-artist display separator: " / " | "/" | "; "
	WriteMultiArtists   bool     `json:"write_multi_artists"` // also write standard multi-valued ARTISTS tag (for Navidrome/Jellyfin)
	LyricsMode          string   `json:"lyrics_mode"`        // embedded | sidecar | both
	WriteLrcTrans       bool     `json:"write_lrc_trans"`    // merge translated lyrics
	RenameTemplate      string   `json:"rename_template"`    // e.g. "{artist} - {title}"
	SubsonicURL         string   `json:"subsonic_url"`       // optional Navidrome webhook
	SubsonicUser        string   `json:"subsonic_user"`
	SubsonicPassword    string   `json:"subsonic_password"`
	HTTPProxy           string   `json:"http_proxy"`
	DownloadDir         string   `json:"download_dir"`
	AIBaseURL           string   `json:"ai_base_url"`
	AIAPIKey            string   `json:"ai_api_key"`
	AIModel             string   `json:"ai_model"`
	AIAutoAssist        bool     `json:"ai_auto_assist"`
	AcoustIDKey         string   `json:"acoustid_key"`
	FpcalcPath          string   `json:"fpcalc_path"`
	AutoExportArtistImg bool     `json:"auto_export_artist_img"`
	ArtistImgFilename   string   `json:"artist_img_filename"` // artist.jpg | folder.jpg | both
}

func DefaultSettings() AppSettings {
	return AppSettings{
		SourcesOrder:      []string{"netease", "kugou", "migu", "qqmusic", "itunes", "deezer", "musicbrainz", "lrclib"},
		AutoStageThresh:   85,
		MinCoverSize:      600,
		ScrapeConcurrency: 4,
		ScrapeDelayMs:     300,
		ScrapeMaxRetries:  2,
		AutoSimplified:       true,
		AutoScrapeOnImport:   false,
		AutoScrapeOnDownload: false,
		AutoScanIntervalMin:  0,
		ArtistSeparator:      " / ",
		WriteMultiArtists: true,
		LyricsMode:        "embedded",
		WriteLrcTrans:     true,
		RenameTemplate:    "{track} - {title}",
		ArtistImgFilename: "artist.jpg",
	}
}
