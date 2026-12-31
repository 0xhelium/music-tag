export interface LibraryRoot {
  id: string;
  path: string;
  name: string;
  created_at: string;
}

export interface TagFields {
  title: string;
  artist: string;
  album: string;
  album_artist: string;
  year: string;
  track_number: string;
  disc_number: string;
  genre: string;
  lyrics: string;
  cover_url?: string;
  cover_info?: string;
}

export type FieldAcceptance = Record<string, boolean>;

export interface StagedChange {
  track_id: string;
  source: string;
  confidence: number;
  proposed: TagFields;
  accepted_fields: FieldAcceptance;
  cover_temp_blob?: string;
  target_file_name?: string;
  target_rel_path?: string;
  has_proposed_lyrics?: boolean;
  updated_at: string;
}

export interface OrganizePreviewItem {
  track_id: string;
  root_id: string;
  root_name: string;
  orig_rel_path: string;
  target_rel_path: string;
  status: 'move' | 'unchanged' | 'conflict_skip' | 'conflict_rename';
  conflict_msg?: string;
}

export interface OrganizePreviewResult {
  items: OrganizePreviewItem[];
  move_count: number;
  unchanged_count: number;
  conflict_count: number;
}

export interface DuplicateGroup {
  id: string;
  match_type: 'exact' | 'metadata' | 'filename';
  match_label: string;
  title: string;
  recommended_keep_id: string;
  keep_reason: string;
  reclaimable_bytes: number;
  tracks: Track[];
}

export interface DuplicateSummary {
  group_count: number;
  total_tracks: number;
  redundant_count: number;
  reclaimable_bytes: number;
  exact_groups: number;
  metadata_groups: number;
  filename_groups: number;
}

export interface DuplicatesResponse {
  groups: DuplicateGroup[];
  summary: DuplicateSummary;
}

export interface SourceTrace {
  source: string;
  ok: boolean;
  warn?: boolean;
  elapsed_ms: number;
  error_code?: string;
  detail: string;
  raw_log?: string;
}

export interface Candidate {
  id: string;
  label: string;
  source: string;
  confidence: number;
  duration_ms?: number;
  tags: TagFields;
  cover_url?: string;
  source_url?: string;
  match_notes?: string;
}

export interface JobItem {
  id: string;
  job_id: string;
  track_id: string;
  status: 'queued' | 'running' | 'staged' | 'review' | 'failed';
  stage: string;
  confidence: number;
  error_code?: string;
  error_message?: string;
  review_reason?: string;
  raw_log?: string;
  traces: SourceTrace[];
  candidates: Candidate[];
  updated_at: string;
}

export interface Track {
  id: string;
  root_id: string;
  file_path: string;
  file_name: string;
  dir_name: string;
  file_size: number;
  mod_time: number;
  format: string;
  duration_ms: number;
  bitrate: number;
  sample_rate: number;
  bit_depth: number;
  title: string;
  artist: string;
  album: string;
  album_artist: string;
  year: string;
  track_number: string;
  disc_number: string;
  genre: string;
  has_lyrics: boolean;
  lyrics?: string;
  has_cover: boolean;
  cover_width: number;
  cover_height: number;
  cover_bytes: number;
  cover_mime: string;
  status: 'idle' | 'queued' | 'running' | 'staged' | 'review' | 'failed' | 'committed';
  stage_text: string;
  last_error_code?: string;
  last_error_msg?: string;
  confidence: number;
  is_inbox: boolean;
  filename_mismatch?: boolean;
  mismatch_detail?: string;
  created_at: string;
  updated_at: string;
  staged?: StagedChange | null;
  latest_job?: JobItem | null;
}

export interface BatchJob {
  id: string;
  title: string;
  status: 'running' | 'paused' | 'completed' | 'cancelled';
  total: number;
  done_count: number;
  staged_count: number;
  review_count: number;
  failed_count: number;
  appended?: boolean;
  added_count?: number;
  created_at: string;
  updated_at: string;
}

export interface UndoEntry {
  id: string;
  batch_id: string;
  track_id: string;
  orig_path: string;
  new_path: string;
  orig_tags: TagFields;
  had_cover: boolean;
  created_at: string;
}

export interface CommitBatch {
  id: string;
  summary: string;
  track_count: number;
  undone: boolean;
  created_at: string;
  entries?: UndoEntry[];
}

export interface LibraryStats {
  total: number;
  inbox: number;
  staged: number;
  review: number;
  failed: number;
  mismatch: number;
  missing_cover: number;
  missing_lyrics: number;
  low_res_cover: number;
}

export interface AppSettings {
  sources_order: string[];
  auto_stage_thresh: number;
  min_cover_size: number;
  scrape_concurrency: number;
  scrape_delay_ms: number;
  scrape_max_retries: number;
  auto_simplified: boolean;
  auto_scrape_on_import?: boolean;
  auto_scrape_on_download?: boolean;
  auto_scan_interval_min?: number;
  artist_separator?: ' / ' | '/' | '; ';
  write_multi_artists?: boolean;
  lyrics_mode: 'embedded' | 'sidecar' | 'both';
  write_lrc_trans: boolean;
  rename_template: string;
  subsonic_url: string;
  subsonic_user: string;
  subsonic_password: string;
  http_proxy: string;
  download_dir: string;
  ai_base_url: string;
  ai_api_key: string;
  ai_model: string;
  ai_auto_assist: boolean;
  acoustid_key: string;
  fpcalc_path: string;
  auto_export_artist_img: boolean;
  artist_img_filename: 'artist.jpg' | 'folder.jpg' | 'both';
}

export interface LogLine {
  id: string;
  time: string;
  level: 'info' | 'success' | 'warn' | 'error';
  message: string;
}

export interface DirFacet {
  path: string;
  track_count: number;
  staged_count: number;
}

export interface AlbumFacet {
  album: string;
  album_artist: string;
  year: string;
  track_count: number;
  staged_count: number;
  sample_track_id: string;
  has_cover: boolean;
}

export interface ArtistFacet {
  artist: string;
  track_count: number;
  album_count: number;
  staged_count: number;
  has_avatar?: boolean;
  avatar_blob?: string;
  avatar_source?: string;
  exported_path?: string;
}

export interface ArtistProfile {
  name: string;
  avatar_blob: string;
  avatar_url: string;
  source: string;
  width: number;
  height: number;
  exported_path: string;
  detected_dir?: string;
  track_count: number;
  album_count: number;
  updated_at: string;
}

export interface ArtistAliasEntry {
  name: string;
  track_count: number;
}

export interface ArtistMergeSuggestion {
  id: string;
  canonical: string;
  aliases: ArtistAliasEntry[];
  total_tracks: number;
  change_tracks: number;
  reason: string;
  source: string;
  confidence: number;
}

export interface ArtistDetectResponse {
  total_artists: number;
  ai_configured: boolean;
  ai_used: boolean;
  ai_model?: string;
  ai_error?: string;
  groups: ArtistMergeSuggestion[];
}

export interface MultiArtistGroup {
  raw_artist: string;
  normalized: string;
  parts: string[];
  primary_artist: string;
  track_count: number;
  needs_sep_fix: boolean;
}

export interface MultiArtistPreviewResponse {
  separator: ' / ' | '/' | '; ';
  write_multi_artists: boolean;
  total_groups: number;
  needs_fix_groups: number;
  needs_fix_tracks: number;
  already_standard_groups: number;
  already_standard_tracks: number;
  groups: MultiArtistGroup[];
}

export interface EmptyDirCandidate {
  root_id: string;
  root_name: string;
  path: string;
  rel_path: string;
  depth: number;
  reason: string;
  leftover_files?: string[];
}

export interface EmptyDirsPreviewResponse {
  include_non_audio: boolean;
  total: number;
  dirs: EmptyDirCandidate[];
}

export interface BlobCacheStats {
  total_files: number;
  total_bytes: number;
  staged_files: number;
  staged_bytes: number;
  avatar_files: number;
  avatar_bytes: number;
  undo_files: number;
  undo_bytes: number;
  orphan_files: number;
  orphan_bytes: number;
}

export interface AIAnalysis {
  verdict: 'filename_wrong' | 'tags_wrong' | 'both_dirty' | 'consistent';
  reason: string;
  suggested_title: string;
  suggested_artist: string;
  suggested_album: string;
  suggested_genre: string;
  suggested_file_name: string;
  recommended_candidate_idx: number;
  confidence: number;
  model: string;
}

export interface SystemCapabilities {
  ai_configured: boolean;
  ai_model: string;
  fpcalc_found: boolean;
  fpcalc_path: string;
}

export interface LibraryFacets {
  dirs: DirFacet[];
  albums: AlbumFacet[];
  artists: ArtistFacet[];
}

export interface CommitState {
  running: boolean;
  operation?: 'commit' | 'undo';
  total: number;
  done: number;
  succeeded: number;
  failed: number;
  current_file?: string;
}

export interface TracksResponse {
  tracks: Track[];
  total: number;
  stats: LibraryStats;
  directories: string[];
  facets?: LibraryFacets;
  active_job: BatchJob | null;
  commit_state?: CommitState;
  commit_batches: CommitBatch[];
}

export type BrowseDimension = 'views' | 'tree' | 'albums' | 'artists';

export type SmartView =
  | 'all'
  | 'inbox'
  | 'staged'
  | 'review'
  | 'failed'
  | 'mismatch'
  | 'missing_cover'
  | 'low_res_cover'
  | 'missing_lyrics';

export interface AuthUser {
  id: string;
  username: string;
  created_at: string;
}

export interface AuthStatus {
  auth_enabled: boolean;
  initialized: boolean;
  authenticated: boolean;
  user?: AuthUser | null;
}

export interface DownloadRateRule {
  window_seconds: number;
  limit: number;
}

export interface DownloadSourceOption {
  key: string;
  name: string;
}

export interface DownloadQualityOption {
  id: string;
  label: string;
  bitrate_kbps: number;
  lossless?: boolean;
}

export interface DownloadProviderDescriptor {
  id: string;
  name: string;
  version: string;
  default_quality: string;
  sources: DownloadSourceOption[];
  qualities: DownloadQualityOption[];
  rate_rules: DownloadRateRule[];
  capabilities: string[];
}

export interface DownloadCandidate {
  provider_id?: string;
  source: string;
  remote_id: string;
  title: string;
  artists: string[];
  album: string;
  pic_id?: string;
  lyric_id?: string;
  score?: number;
  note?: string;
}

export interface DownloadLibraryMatch {
  track_id: string;
  title: string;
  artist: string;
  album: string;
  format: string;
  bit_rate: number;
  file_name: string;
}

export interface DownloadImportItem {
  id: string;
  import_id: string;
  ordinal: number;
  keyword: string;
  status: 'pending' | 'resolving' | 'resolved' | 'ambiguous' | 'not_found' | 'failed';
  candidates: DownloadCandidate[];
  selected_candidate?: DownloadCandidate | null;
  error_code?: string;
  error_message?: string;
  created_at: string;
  updated_at: string;
}

export interface DownloadImport {
  id: string;
  provider_id: string;
  source: string;
  kind: string;
  raw_input?: string;
  split_mode: 'auto' | 'lines';
  status: 'resolving' | 'ready' | 'failed';
  total: number;
  resolved_count: number;
  ambiguous_count: number;
  not_found_count: number;
  failed_count: number;
  error_message?: string;
  items?: DownloadImportItem[];
  created_at: string;
  updated_at: string;
}

export interface DownloadJobItem {
  id: string;
  job_id: string;
  import_item_id?: string;
  provider_id: string;
  source: string;
  remote_id: string;
  title: string;
  artists: string[];
  album: string;
  pic_id?: string;
  lyric_id?: string;
  quality: string;
  actual_bitrate?: number;
  status: 'queued' | 'running' | 'done' | 'needs_review' | 'failed' | 'skipped' | 'cancelled';
  stage: string;
  progress: number;
  bytes_downloaded: number;
  bytes_total: number;
  local_track_id?: string;
  download_path?: string;
  target_path?: string;
  commit_batch_id?: string;
  error_code?: string;
  error_message?: string;
  warning?: string;
  ordinal: number;
  created_at: string;
  updated_at: string;
}

export interface DownloadJob {
  id: string;
  import_id?: string;
  title: string;
  status: 'queued' | 'running' | 'paused' | 'completed' | 'cancelled';
  root_id: string;
  template: string;
  quality: string;
  conflict_policy: 'skip' | 'rename';
  fetch_cover: boolean;
  fetch_lyrics: boolean;
  auto_archive: boolean;
  total: number;
  done_count: number;
  failed_count: number;
  skipped_count: number;
  review_count: number;
  items?: DownloadJobItem[];
  created_at: string;
  updated_at: string;
}

export interface DownloadProviderConfigOption {
  value: string;
  label: string;
}

export interface DownloadProviderConfigField {
  key: string;
  label: string;
  type: 'text' | 'url' | 'password' | 'number' | 'boolean' | 'select';
  required?: boolean;
  secret?: boolean;
  env_allowed?: boolean;
  default?: string;
  placeholder?: string;
  help?: string;
  options?: DownloadProviderConfigOption[];
}

export interface DownloadProviderExecutable {
  path: string;
  sha256: string;
  args?: string[];
}

export interface DownloadProviderManifest {
  manifest_version: number;
  id: string;
  name: string;
  version: string;
  protocol: string;
  description?: string;
  capabilities: string[];
  sources: DownloadSourceOption[];
  qualities: DownloadQualityOption[];
  default_quality: string;
  rate_rules?: DownloadRateRule[];
  config_fields?: DownloadProviderConfigField[];
  executables: Record<string, DownloadProviderExecutable>;
}

export interface InstalledDownloadProvider {
  manifest: DownloadProviderManifest;
  installed_at: string;
  platform_supported: boolean;
  current_platform: string;
}

export interface DownloadProviderInstance {
  id: string;
  plugin_id: string;
  plugin_name: string;
  plugin_version: string;
  plugin_installed: boolean;
  platform_ok: boolean;
  name: string;
  description?: string;
  enabled: boolean;
  config: Record<string, string>;
  secrets_set: string[];
  config_fields: DownloadProviderConfigField[];
  sources: DownloadSourceOption[];
  qualities: DownloadQualityOption[];
  default_quality: string;
  rate_rules: DownloadRateRule[];
  capabilities: string[];
  created_at: string;
  updated_at: string;
}
