import type {
  AIAnalysis,
  AppSettings,
  ArtistDetectResponse,
  BlobCacheStats,
  EmptyDirsPreviewResponse,
  MultiArtistPreviewResponse,
  ArtistProfile,
  AuthStatus,
  AuthUser,
  BatchJob,
  CommitBatch,
  DownloadImport,
  DownloadJob,
  DownloadLibraryMatch,
  DownloadProviderInstance,
  DownloadProviderDescriptor,
  DuplicatesResponse,
  FieldAcceptance,
  InstalledDownloadProvider,
  LibraryRoot,
  OrganizePreviewResult,
  SystemCapabilities,
  TagFields,
  Track,
  TracksResponse,
} from './types';

async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  });
  const text = await res.text();
  let data: any = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    data = { error: text };
  }
  if (!res.ok) {
    if (res.status === 401 && !url.startsWith('/api/auth/')) {
      window.dispatchEvent(new CustomEvent('tagflow:unauthorized'));
    }
    throw new Error(data.error || `请求失败 (${res.status})`);
  }
  return data as T;
}

export const api = {
  authStatus: () => request<AuthStatus>('/api/auth/status'),
  authSetup: (username: string, password: string) =>
    request<{ user: AuthUser; authenticated: boolean }>('/api/auth/setup', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),
  authLogin: (username: string, password: string) =>
    request<{ user: AuthUser; authenticated: boolean }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),
  authLogout: () => request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),
  changePassword: (current_password: string, new_password: string) =>
    request<{ ok: boolean }>('/api/auth/change-password', {
      method: 'POST',
      body: JSON.stringify({ current_password, new_password }),
    }),
  listRoots: () => request<{ roots: LibraryRoot[] }>('/api/roots'),
  listRootDirs: (id: string) => request<{ dirs: string[] }>(`/api/roots/${encodeURIComponent(id)}/dirs`),
  addRoot: (path: string, name?: string) =>
    request<{ root: LibraryRoot; scan: any }>('/api/roots', {
      method: 'POST',
      body: JSON.stringify({ path, name }),
    }),
  deleteRoot: (id: string) =>
    request<{ ok: boolean }>(`/api/roots/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  scanRoots: (root_id?: string) =>
    request<{ results: any[] }>('/api/roots/scan', {
      method: 'POST',
      body: JSON.stringify({ root_id: root_id || '' }),
    }),
  previewEmptyDirs: (rootId?: string, includeNonAudio = false) => {
    const sp = new URLSearchParams();
    if (rootId) sp.set('root_id', rootId);
    if (includeNonAudio) sp.set('include_non_audio', '1');
    const qs = sp.toString();
    return request<EmptyDirsPreviewResponse>(`/api/roots/empty-dirs${qs ? `?${qs}` : ''}`);
  },
  cleanEmptyDirs: (paths: string[], includeNonAudio = false) =>
    request<{
      removed_count: number;
      removed_paths: string[];
      skipped: { path: string; reason: string }[];
    }>('/api/roots/empty-dirs/clean', {
      method: 'POST',
      body: JSON.stringify({ paths, include_non_audio: includeNonAudio }),
    }),
  seedDemo: () => request<{ root: LibraryRoot; scan: any }>('/api/demo/seed', { method: 'POST' }),

  listTracks: (params: {
    view?: string;
    dir?: string;
    dir_prefix?: string;
    album?: string;
    artist?: string;
    q?: string;
    limit?: number;
    offset?: number;
  }) => {
    const sp = new URLSearchParams();
    if (params.view && params.view !== 'all') sp.set('view', params.view);
    if (params.dir) sp.set('dir', params.dir);
    if (params.dir_prefix) sp.set('dir_prefix', params.dir_prefix);
    if (params.album) sp.set('album', params.album);
    if (params.artist) sp.set('artist', params.artist);
    if (params.q) sp.set('q', params.q);
    if (params.limit) sp.set('limit', String(params.limit));
    if (params.offset && params.offset > 0) sp.set('offset', String(params.offset));
    return request<TracksResponse>(`/api/tracks?${sp.toString()}`);
  },
  getTrack: (id: string) => request<Track>(`/api/tracks/${encodeURIComponent(id)}`),
  stageTrack: (
    id: string,
    payload: {
      source?: string;
      confidence?: number;
      proposed: TagFields;
      accepted_fields?: FieldAcceptance;
      cover_url?: string;
      target_file_name?: string;
    }
  ) =>
    request<Track>(`/api/tracks/${encodeURIComponent(id)}/stage`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  unstageTrack: (id: string) =>
    request<Track>(`/api/tracks/${encodeURIComponent(id)}/stage`, { method: 'DELETE' }),
  batchUnstage: (track_ids?: string[]) =>
    request<{ unstaged_count: number }>('/api/tracks/batch-unstage', {
      method: 'POST',
      body: JSON.stringify({ track_ids: track_ids || [] }),
    }),
  fetchTrackURL: (id: string, url: string) =>
    request<{ track: Track; outcome: any }>(`/api/tracks/${encodeURIComponent(id)}/fetch-url`, {
      method: 'POST',
      body: JSON.stringify({ url }),
    }),
  batchStage: (payload: {
    track_ids: string[];
    fields: Partial<TagFields>;
    apply_fields: string[];
    rename_template?: string;
  }) =>
    request<{ staged_count: number }>('/api/tracks/batch-stage', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  dismissInbox: (track_ids?: string[]) =>
    request<{ updated_count: number }>('/api/tracks/inbox-dismiss', {
      method: 'POST',
      body: JSON.stringify({ track_ids: track_ids || [] }),
    }),
  deleteTracks: (payload: {
    track_ids: string[];
    delete_file: boolean;
    delete_sidecar_lrc: boolean;
    cleanup_empty_dirs: boolean;
  }) =>
    request<{
      deleted_count: number;
      deleted_files: number;
      removed_dirs: number;
      failures: { track_id: string; file: string; error: string }[];
    }>('/api/tracks/delete', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  detectDuplicates: (ignoreDuration = false) =>
    request<DuplicatesResponse>(`/api/duplicates${ignoreDuration ? '?ignore_duration=1' : ''}`),
  organizePreview: (payload: {
    track_ids: string[];
    template: string;
    primary_artist_only: boolean;
    conflict_policy: 'skip' | 'rename';
  }) =>
    request<OrganizePreviewResult>('/api/organize/preview', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  organizeStage: (payload: {
    track_ids: string[];
    template: string;
    primary_artist_only: boolean;
    conflict_policy: 'skip' | 'rename';
  }) =>
    request<{ staged_count: number; skipped_count: number; unchanged_count: number }>('/api/organize/stage', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  startScrape: (track_ids: string[], sources?: string[], title?: string, fields?: string[]) =>
    request<BatchJob>('/api/jobs/scrape', {
      method: 'POST',
      body: JSON.stringify({ track_ids, sources, title, fields }),
    }),
  startAIReview: (track_ids?: string[], min_confidence?: number) =>
    request<BatchJob>('/api/jobs/ai-review', {
      method: 'POST',
      body: JSON.stringify({ track_ids: track_ids || [], min_confidence: min_confidence || 70 }),
    }),
  reviewBatchAccept: (track_ids?: string[], min_confidence?: number) =>
    request<{ accepted_count: number; skipped_count: number }>('/api/review/batch-accept', {
      method: 'POST',
      body: JSON.stringify({ track_ids: track_ids || [], min_confidence: min_confidence || 0 }),
    }),
  reviewBatchDismiss: (track_ids?: string[]) =>
    request<{ dismissed_count: number }>('/api/review/batch-dismiss', {
      method: 'POST',
      body: JSON.stringify({ track_ids: track_ids || [] }),
    }),
  pauseJob: (id: string) => request<BatchJob>(`/api/jobs/${id}/pause`, { method: 'POST' }),
  resumeJob: (id: string) => request<BatchJob>(`/api/jobs/${id}/resume`, { method: 'POST' }),
  cancelJob: (id: string) => request<BatchJob>(`/api/jobs/${id}/cancel`, { method: 'POST' }),
  retryFailed: (id: string, sources?: string[]) =>
    request<BatchJob>(`/api/jobs/${id}/retry-failed`, {
      method: 'POST',
      body: JSON.stringify({ sources }),
    }),

  commit: (track_ids?: string[]) =>
    request<{ batch: CommitBatch; succeeded: number; failures: any[] }>('/api/commit', {
      method: 'POST',
      body: JSON.stringify({ track_ids: track_ids || [] }),
    }),
  listCommits: () => request<{ batches: CommitBatch[] }>('/api/commits'),
  undoCommit: (id: string) =>
    request<{ restored: number; failures: string[] }>(`/api/commits/${id}/undo`, {
      method: 'POST',
    }),

  getSettings: () => request<AppSettings>('/api/settings'),
  saveSettings: (cfg: AppSettings) =>
    request<AppSettings>('/api/settings', {
      method: 'PUT',
      body: JSON.stringify(cfg),
    }),
  getSystemLogs: (params?: { level?: string; q?: string; limit?: number }) => {
    const sp = new URLSearchParams();
    if (params?.level && params.level !== 'ALL') sp.set('level', params.level);
    if (params?.q) sp.set('q', params.q);
    if (params?.limit) sp.set('limit', String(params.limit));
    return request<{
      entries: { time: string; level: string; module?: string; message: string; attrs?: Record<string, any> }[];
      log_file: string;
    }>(`/api/logs?${sp.toString()}`);
  },
  systemCapabilities: () => request<SystemCapabilities>('/api/system/capabilities'),
  getBlobStats: () => request<BlobCacheStats>('/api/system/blobs'),
  gcBlobs: (include_undo_snapshots = false) =>
    request<{ removed_files: number; freed_bytes: number; stats: BlobCacheStats }>('/api/system/blobs/gc', {
      method: 'POST',
      body: JSON.stringify({ include_undo_snapshots }),
    }),
  testAI: (cfg: AppSettings) =>
    request<{ ok: boolean; reply: string }>('/api/ai/test', {
      method: 'POST',
      body: JSON.stringify(cfg),
    }),
  analyzeTrackAI: (trackId: string) =>
    request<{ analysis: AIAnalysis; trace: any }>(`/api/tracks/${encodeURIComponent(trackId)}/ai-analyze`, {
      method: 'POST',
    }),

  getArtist: (name: string) => request<ArtistProfile>(`/api/artist?name=${encodeURIComponent(name)}`),
  artistAvatarUrl: (name: string, blob?: string) =>
    `/api/artist/avatar?name=${encodeURIComponent(name)}${blob ? `&v=${encodeURIComponent(blob)}` : ''}`,
  scrapeArtistAvatar: (name: string, url?: string) =>
    request<{ artist: ArtistProfile; traces: any[] }>(`/api/artist/scrape?name=${encodeURIComponent(name)}`, {
      method: 'POST',
      body: JSON.stringify({ url: url || '' }),
    }),
  uploadArtistAvatar: async (name: string, file: File): Promise<{ artist: ArtistProfile }> => {
    const fd = new FormData();
    fd.append('file', file);
    const res = await fetch(`/api/artist/avatar?name=${encodeURIComponent(name)}`, {
      method: 'POST',
      credentials: 'include',
      body: fd,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `上传歌手头像失败 (${res.status})`);
    return data;
  },
  exportArtistAvatar: (name: string, targetDir?: string, filename?: string) =>
    request<{ artist: ArtistProfile; exported_path: string }>(
      `/api/artist/export?name=${encodeURIComponent(name)}`,
      {
        method: 'POST',
        body: JSON.stringify({ target_dir: targetDir || '', filename: filename || '' }),
      }
    ),
  batchScrapeArtists: () =>
    request<{ queued: number; message: string }>('/api/artists/batch-scrape', { method: 'POST' }),
  aiDetectArtists: (useAI = true) =>
    request<ArtistDetectResponse>('/api/artists/ai-detect', {
      method: 'POST',
      body: JSON.stringify({ use_ai: useAI }),
    }),
  mergeStageArtists: (
    merges: { canonical: string; aliases: string[]; update_album_artist: boolean }[]
  ) =>
    request<{ groups_applied: number; staged_count: number }>('/api/artists/merge-stage', {
      method: 'POST',
      body: JSON.stringify({ merges }),
    }),
  multiArtistPreview: (sep?: string) =>
    request<MultiArtistPreviewResponse>(
      `/api/artists/multi-preview${sep ? `?sep=${encodeURIComponent(sep)}` : ''}`
    ),
  multiArtistStage: (payload: {
    separator: string;
    sync_primary_album_artist: boolean;
    items: { raw_artist: string; normalized: string }[];
  }) =>
    request<{ groups_applied: number; staged_count: number }>('/api/artists/multi-stage', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  coverProxyUrl: (rawUrl: string) => `/api/cover-proxy?url=${encodeURIComponent(rawUrl)}`,

  uploadTrackCover: async (trackId: string, file: File): Promise<Track> => {
    const fd = new FormData();
    fd.append('file', file);
    const res = await fetch(`/api/tracks/${encodeURIComponent(trackId)}/cover`, {
      method: 'POST',
      credentials: 'include',
      body: fd,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.error || `上传封面失败 (${res.status})`);
    }
    return data as Track;
  },

  downloadProviders: () =>
    request<{ providers: DownloadProviderDescriptor[]; download_dir?: string }>('/api/download/providers'),
  listDownloadProviderTypes: () =>
    request<{ providers: InstalledDownloadProvider[]; platform: string }>('/api/download/provider-types'),
  uploadDownloadProviderPackage: async (file: File): Promise<InstalledDownloadProvider> => {
    const fd = new FormData();
    fd.append('package', file, file.name);
    const res = await fetch('/api/download/provider-types/upload', {
      method: 'POST',
      credentials: 'include',
      body: fd,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      if (res.status === 401) window.dispatchEvent(new CustomEvent('tagflow:unauthorized'));
      throw new Error(data.error || `上传 Provider 包失败 (${res.status})`);
    }
    return data as InstalledDownloadProvider;
  },
  uninstallDownloadProviderPackage: (pluginId: string) =>
    request<{ ok: boolean }>(`/api/download/provider-types/${encodeURIComponent(pluginId)}`, { method: 'DELETE' }),
  listDownloadProviderInstances: () =>
    request<{ instances: DownloadProviderInstance[] }>('/api/download/provider-instances'),
  createDownloadProviderInstance: (payload: {
    plugin_id: string;
    name?: string;
    config: Record<string, string>;
    enabled?: boolean;
  }) =>
    request<DownloadProviderInstance>('/api/download/provider-instances', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateDownloadProviderInstance: (
    id: string,
    payload: { name?: string; config?: Record<string, string>; enabled?: boolean }
  ) =>
    request<DownloadProviderInstance>(`/api/download/provider-instances/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteDownloadProviderInstance: (id: string) =>
    request<{ ok: boolean }>(`/api/download/provider-instances/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testDownloadProviderInstance: (id: string) =>
    request<{ ok: boolean; message: string }>(`/api/download/provider-instances/${encodeURIComponent(id)}/test`, {
      method: 'POST',
    }),
  archiveDownloadJobItem: (jobId: string, itemId: string, conflictPolicy?: 'skip' | 'rename') =>
    request<DownloadJob>(
      `/api/download/jobs/${encodeURIComponent(jobId)}/items/${encodeURIComponent(itemId)}/archive`,
      { method: 'POST', body: JSON.stringify(conflictPolicy ? { conflict_policy: conflictPolicy } : {}) }
    ),
  createDownloadImport: (payload: { source: string; text: string; split_mode?: 'auto' | 'lines'; provider_id?: string }) =>
    request<DownloadImport>('/api/download/imports', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  listDownloadImports: (limit = 20) =>
    request<{ imports: DownloadImport[] }>(`/api/download/imports?limit=${limit}`),
  getDownloadImport: (id: string) =>
    request<DownloadImport>(`/api/download/imports/${encodeURIComponent(id)}`),
  downloadImportLibraryMatches: (id: string) =>
    request<{ import_id: string; matches: Record<string, DownloadLibraryMatch> }>(
      `/api/download/imports/${encodeURIComponent(id)}/library-matches`
    ),
  selectAllFirstDownloadCandidates: (id: string) =>
    request<{ selected_count: number; import: DownloadImport }>(
      `/api/download/imports/${encodeURIComponent(id)}/select-all-first`,
      { method: 'POST' }
    ),
  cancelDownloadImport: (id: string) =>
    request<DownloadImport>(`/api/download/imports/${encodeURIComponent(id)}/cancel`, {
      method: 'POST',
    }),
  selectDownloadCandidate: (importId: string, itemId: string, candidateIndex: number) =>
    request<DownloadImport>(
      `/api/download/imports/${encodeURIComponent(importId)}/items/${encodeURIComponent(itemId)}/select`,
      { method: 'POST', body: JSON.stringify({ candidate_index: candidateIndex }) }
    ),
  retryDownloadImportItem: (importId: string, itemId: string, keyword?: string) =>
    request<DownloadImport>(
      `/api/download/imports/${encodeURIComponent(importId)}/items/${encodeURIComponent(itemId)}/retry`,
      { method: 'POST', body: JSON.stringify(keyword ? { keyword } : {}) }
    ),
  createDownloadJob: (payload: {
    import_id: string;
    item_ids: string[];
    root_id: string;
    template: string;
    quality: string;
    conflict_policy: 'skip' | 'rename';
    fetch_cover: boolean;
    fetch_lyrics: boolean;
    auto_archive: boolean;
  }) =>
    request<DownloadJob>('/api/download/jobs', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  listDownloadJobs: (limit = 20) =>
    request<{ jobs: DownloadJob[] }>(`/api/download/jobs?limit=${limit}`),
  getDownloadJob: (id: string) =>
    request<DownloadJob>(`/api/download/jobs/${encodeURIComponent(id)}`),
  pauseDownloadJob: (id: string) =>
    request<DownloadJob>(`/api/download/jobs/${encodeURIComponent(id)}/pause`, { method: 'POST' }),
  resumeDownloadJob: (id: string) =>
    request<DownloadJob>(`/api/download/jobs/${encodeURIComponent(id)}/resume`, { method: 'POST' }),
  cancelDownloadJob: (id: string) =>
    request<DownloadJob>(`/api/download/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' }),
  retryFailedDownloadItems: (id: string) =>
    request<DownloadJob>(`/api/download/jobs/${encodeURIComponent(id)}/retry-failed`, { method: 'POST' }),
  archiveAllDownloadJobItems: (id: string, conflictPolicy?: 'skip' | 'rename') =>
    request<{ archived_count: number; failed_count: number; job: DownloadJob }>(
      `/api/download/jobs/${encodeURIComponent(id)}/archive-all`,
      { method: 'POST', body: JSON.stringify(conflictPolicy ? { conflict_policy: conflictPolicy } : {}) }
    ),

  uploadAudio: (
    files: File[],
    opts: { root_id?: string; subdir?: string; overwrite?: boolean; onProgress?: (pct: number) => void }
  ): Promise<{ uploaded: string[]; skipped: { file: string; reason: string }[]; scan: any }> =>
    new Promise((resolve, reject) => {
      const fd = new FormData();
      if (opts.root_id) fd.append('root_id', opts.root_id);
      if (opts.subdir) fd.append('subdir', opts.subdir);
      if (opts.overwrite) fd.append('overwrite', '1');
      for (const f of files) {
        fd.append('files', f, f.name);
      }

      const xhr = new XMLHttpRequest();
      xhr.open('POST', '/api/upload', true);
      xhr.withCredentials = true;
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable && opts.onProgress) {
          opts.onProgress(Math.round((ev.loaded / ev.total) * 100));
        }
      };
      xhr.onload = () => {
        let data: any = {};
        try {
          data = xhr.responseText ? JSON.parse(xhr.responseText) : {};
        } catch {
          data = { error: xhr.responseText };
        }
        if (xhr.status >= 200 && xhr.status < 300) {
          resolve(data);
        } else {
          if (xhr.status === 401) {
            window.dispatchEvent(new CustomEvent('tagflow:unauthorized'));
          }
          reject(new Error(data.error || `上传失败 (${xhr.status})`));
        }
      };
      xhr.onerror = () => reject(new Error('网络错误，上传中断'));
      xhr.send(fd);
    }),
};

export function formatDuration(ms?: number): string {
  if (!ms || ms <= 0) return '--:--';
  const sec = Math.round(ms / 1000);
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
}

export function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return '';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function errorCodeLabel(code?: string): string {
  switch (code) {
    case 'RATE_LIMIT':
      return '数据源限流 / 风控';
    case 'TIMEOUT':
      return '请求超时（已熔断）';
    case 'NO_MATCH':
      return '无可靠匹配';
    case 'AMBIGUOUS':
      return '多版本冲突（待确认）';
    case 'NETWORK_ERROR':
      return '网络连接异常';
    case 'IO_PERMISSION':
      return '文件/目录无写权限';
    case 'IO_ERROR':
      return '磁盘读写异常';
    case 'UNSUPPORTED_URL':
      return '暂不支持的平台链接';
    default:
      return code || '处理失败';
  }
}
