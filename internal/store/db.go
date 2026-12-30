package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tagflow/music-tag/internal/model"
	_ "modernc.org/sqlite"
)

type Store struct {
	db      *sql.DB
	dataDir string
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "blobs"), 0o755); err != nil {
		return nil, fmt.Errorf("create blobs dir: %w", err)
	}

	dbPath := filepath.Join(dataDir, "tagflow.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite WAL works best with 1 writer / small pool to avoid SQLITE_BUSY under pure Go driver
	db.SetMaxOpenConns(1)

	s := &Store{db: db, dataDir: dataDir}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate db: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) DataDir() string {
	return s.dataDir
}

func (s *Store) BlobsDir() string {
	return filepath.Join(s.dataDir, "blobs")
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS library_roots (
	id TEXT PRIMARY KEY,
	path TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS tracks (
	id TEXT PRIMARY KEY,
	root_id TEXT NOT NULL,
	file_path TEXT NOT NULL UNIQUE,
	file_name TEXT NOT NULL,
	dir_name TEXT NOT NULL,
	file_size INTEGER NOT NULL,
	mod_time INTEGER NOT NULL,
	format TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	bitrate INTEGER NOT NULL DEFAULT 0,
	sample_rate INTEGER NOT NULL DEFAULT 0,
	bit_depth INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL DEFAULT '',
	artist TEXT NOT NULL DEFAULT '',
	album TEXT NOT NULL DEFAULT '',
	album_artist TEXT NOT NULL DEFAULT '',
	year TEXT NOT NULL DEFAULT '',
	track_number TEXT NOT NULL DEFAULT '',
	disc_number TEXT NOT NULL DEFAULT '',
	genre TEXT NOT NULL DEFAULT '',
	has_lyrics INTEGER NOT NULL DEFAULT 0,
	lyrics TEXT NOT NULL DEFAULT '',
	has_cover INTEGER NOT NULL DEFAULT 0,
	cover_width INTEGER NOT NULL DEFAULT 0,
	cover_height INTEGER NOT NULL DEFAULT 0,
	cover_bytes INTEGER NOT NULL DEFAULT 0,
	cover_mime TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'idle',
	stage_text TEXT NOT NULL DEFAULT '未处理',
	last_error_code TEXT NOT NULL DEFAULT '',
	last_error_msg TEXT NOT NULL DEFAULT '',
	confidence INTEGER NOT NULL DEFAULT 0,
	is_inbox INTEGER NOT NULL DEFAULT 1,
	filename_mismatch INTEGER NOT NULL DEFAULT 0,
	mismatch_detail TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tracks_root ON tracks(root_id);
CREATE INDEX IF NOT EXISTS idx_tracks_status ON tracks(status);
CREATE INDEX IF NOT EXISTS idx_tracks_dir ON tracks(dir_name);

CREATE VIRTUAL TABLE IF NOT EXISTS tracks_fts USING fts5(
	track_id UNINDEXED,
	file_name,
	title,
	artist,
	album,
	album_artist,
	genre,
	tokenize='unicode61'
);

CREATE TABLE IF NOT EXISTS staged_changes (
	track_id TEXT PRIMARY KEY REFERENCES tracks(id) ON DELETE CASCADE,
	source TEXT NOT NULL DEFAULT '',
	confidence INTEGER NOT NULL DEFAULT 0,
	proposed_json TEXT NOT NULL,
	accepted_json TEXT NOT NULL,
	cover_temp_blob TEXT NOT NULL DEFAULT '',
	target_file_name TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS batch_jobs (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	status TEXT NOT NULL,
	total INTEGER NOT NULL DEFAULT 0,
	done_count INTEGER NOT NULL DEFAULT 0,
	staged_count INTEGER NOT NULL DEFAULT 0,
	review_count INTEGER NOT NULL DEFAULT 0,
	failed_count INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS job_items (
	id TEXT PRIMARY KEY,
	job_id TEXT NOT NULL REFERENCES batch_jobs(id) ON DELETE CASCADE,
	track_id TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
	status TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT '',
	confidence INTEGER NOT NULL DEFAULT 0,
	error_code TEXT NOT NULL DEFAULT '',
	error_message TEXT NOT NULL DEFAULT '',
	review_reason TEXT NOT NULL DEFAULT '',
	raw_log TEXT NOT NULL DEFAULT '',
	traces_json TEXT NOT NULL DEFAULT '[]',
	candidates_json TEXT NOT NULL DEFAULT '[]',
	updated_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_job_items_job ON job_items(job_id);
CREATE INDEX IF NOT EXISTS idx_job_items_track ON job_items(track_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS commit_batches (
	id TEXT PRIMARY KEY,
	summary TEXT NOT NULL,
	track_count INTEGER NOT NULL DEFAULT 0,
	undone INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS undo_logs (
	id TEXT PRIMARY KEY,
	batch_id TEXT NOT NULL REFERENCES commit_batches(id) ON DELETE CASCADE,
	track_id TEXT NOT NULL,
	orig_path TEXT NOT NULL,
	new_path TEXT NOT NULL,
	orig_tags_json TEXT NOT NULL,
	orig_cover_blob TEXT NOT NULL DEFAULT '',
	orig_cover_mime TEXT NOT NULL DEFAULT '',
	had_cover INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_undo_batch ON undo_logs(batch_id);

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value_json TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at DATETIME NOT NULL,
	created_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);

CREATE TABLE IF NOT EXISTS artists (
	name TEXT PRIMARY KEY,
	avatar_blob TEXT NOT NULL DEFAULT '',
	avatar_url TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT '',
	width INTEGER NOT NULL DEFAULT 0,
	height INTEGER NOT NULL DEFAULT 0,
	exported_path TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS download_imports (
	id TEXT PRIMARY KEY,
	provider_id TEXT NOT NULL,
	source TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'names',
	raw_input TEXT NOT NULL DEFAULT '',
	split_mode TEXT NOT NULL DEFAULT 'auto',
	status TEXT NOT NULL DEFAULT 'resolving',
	total INTEGER NOT NULL DEFAULT 0,
	resolved_count INTEGER NOT NULL DEFAULT 0,
	ambiguous_count INTEGER NOT NULL DEFAULT 0,
	not_found_count INTEGER NOT NULL DEFAULT 0,
	failed_count INTEGER NOT NULL DEFAULT 0,
	error_message TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS download_import_items (
	id TEXT PRIMARY KEY,
	import_id TEXT NOT NULL REFERENCES download_imports(id) ON DELETE CASCADE,
	ordinal INTEGER NOT NULL,
	keyword TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	candidates_json TEXT NOT NULL DEFAULT '[]',
	selected_candidate_json TEXT NOT NULL DEFAULT '',
	error_code TEXT NOT NULL DEFAULT '',
	error_message TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_download_import_items_import ON download_import_items(import_id, ordinal);

CREATE TABLE IF NOT EXISTS download_jobs (
	id TEXT PRIMARY KEY,
	import_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'queued',
	root_id TEXT NOT NULL,
	template TEXT NOT NULL DEFAULT '',
	quality TEXT NOT NULL DEFAULT '',
	conflict_policy TEXT NOT NULL DEFAULT 'rename',
	fetch_cover INTEGER NOT NULL DEFAULT 1,
	fetch_lyrics INTEGER NOT NULL DEFAULT 1,
	auto_archive INTEGER NOT NULL DEFAULT 1,
	total INTEGER NOT NULL DEFAULT 0,
	done_count INTEGER NOT NULL DEFAULT 0,
	failed_count INTEGER NOT NULL DEFAULT 0,
	skipped_count INTEGER NOT NULL DEFAULT 0,
	review_count INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS download_items (
	id TEXT PRIMARY KEY,
	job_id TEXT NOT NULL REFERENCES download_jobs(id) ON DELETE CASCADE,
	import_item_id TEXT NOT NULL DEFAULT '',
	ordinal INTEGER NOT NULL DEFAULT 0,
	provider_id TEXT NOT NULL,
	source TEXT NOT NULL,
	remote_id TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	artists_json TEXT NOT NULL DEFAULT '[]',
	album TEXT NOT NULL DEFAULT '',
	pic_id TEXT NOT NULL DEFAULT '',
	lyric_id TEXT NOT NULL DEFAULT '',
	quality TEXT NOT NULL DEFAULT '',
	actual_bitrate INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'queued',
	stage TEXT NOT NULL DEFAULT '排队等待中',
	progress INTEGER NOT NULL DEFAULT 0,
	bytes_downloaded INTEGER NOT NULL DEFAULT 0,
	bytes_total INTEGER NOT NULL DEFAULT 0,
	local_track_id TEXT NOT NULL DEFAULT '',
	download_path TEXT NOT NULL DEFAULT '',
	target_path TEXT NOT NULL DEFAULT '',
	commit_batch_id TEXT NOT NULL DEFAULT '',
	error_code TEXT NOT NULL DEFAULT '',
	error_message TEXT NOT NULL DEFAULT '',
	warning TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_download_items_job ON download_items(job_id, ordinal);
CREATE INDEX IF NOT EXISTS idx_download_items_import_item ON download_items(import_item_id);

CREATE TABLE IF NOT EXISTS provider_instances (
	id TEXT PRIMARY KEY,
	plugin_id TEXT NOT NULL,
	name TEXT NOT NULL,
	config_json TEXT NOT NULL DEFAULT '{}',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_provider_instances_plugin ON provider_instances(plugin_id);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Safe additive column migrations for existing databases
	_, _ = s.db.Exec(`ALTER TABLE tracks ADD COLUMN filename_mismatch INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE tracks ADD COLUMN mismatch_detail TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE staged_changes ADD COLUMN target_rel_path TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE download_items ADD COLUMN download_path TEXT NOT NULL DEFAULT ''`)
	return nil
}

func (s *Store) GetSettings() (model.AppSettings, error) {
	def := model.DefaultSettings()
	var raw string
	err := s.db.QueryRow(`SELECT value_json FROM app_settings WHERE key = 'main'`).Scan(&raw)
	if err == sql.ErrNoRows {
		return def, nil
	}
	if err != nil {
		return def, err
	}
	if err := json.Unmarshal([]byte(raw), &def); err != nil {
		return model.DefaultSettings(), nil
	}
	if len(def.SourcesOrder) == 0 {
		def.SourcesOrder = model.DefaultSettings().SourcesOrder
	}
	if def.AutoStageThresh <= 0 {
		def.AutoStageThresh = 85
	}
	if def.ScrapeConcurrency <= 0 {
		def.ScrapeConcurrency = 2
	} else if def.ScrapeConcurrency > 8 {
		def.ScrapeConcurrency = 8
	}
	if def.ScrapeDelayMs < 0 {
		def.ScrapeDelayMs = 0
	} else if def.ScrapeDelayMs > 10000 {
		def.ScrapeDelayMs = 10000
	}
	if def.ScrapeMaxRetries < 0 {
		def.ScrapeMaxRetries = 0
	} else if def.ScrapeMaxRetries > 6 {
		def.ScrapeMaxRetries = 6
	}
	if def.ArtistSeparator != " / " && def.ArtistSeparator != "/" && def.ArtistSeparator != "; " {
		def.ArtistSeparator = " / "
	}
	if def.AutoScanIntervalMin < 0 {
		def.AutoScanIntervalMin = 0
	} else if def.AutoScanIntervalMin > 1440 {
		def.AutoScanIntervalMin = 1440
	}
	return def, nil
}

func (s *Store) SaveSettings(cfg model.AppSettings) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO app_settings(key, value_json) VALUES('main', ?) ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json`, string(b))
	return err
}
