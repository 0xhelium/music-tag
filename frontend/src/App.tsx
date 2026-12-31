import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import {
  AlertTriangle,
  ArrowLeft,
  Bot,
  Check,
  CheckCheck,
  CheckCircle2,
  CopyCheck,
  Disc3,
  Download,
  Edit3,
  FolderOpen,
  FolderSync,
  FolderTree,
  History,
  ListMusic,
  Loader2,
  Menu,
  Moon,
  Play,
  RefreshCw,
  Search,
  Settings,
  SlidersHorizontal,
  Sparkles,
  Sun,
  Terminal,
  Trash2,
  Upload,
  User,
  X,
  XCircle,
} from 'lucide-react';
import { api, formatDuration } from './api';
import { ArtistHeaderCard } from './components/ArtistHeaderCard';
import { ArtistMergeModal } from './components/ArtistMergeModal';
import { AuthGate } from './components/AuthGate';
import { BrowseSidebar } from './components/BrowseSidebar';
import { DuplicatesModal } from './components/DuplicatesModal';
import { DownloadPage } from './components/DownloadPage';
import { EmptyDirsModal } from './components/EmptyDirsModal';
import { LiveTaskBar } from './components/LiveTaskBar';
import { AccountModal, BatchEditModal, DeleteTracksModal, LibraryModal, LogViewerModal, ScrapeConfirmModal, SettingsModal, UndoHistoryModal, UploadModal } from './components/Modals';
import { OrganizeModal } from './components/OrganizeModal';
import { TrackInspector } from './components/TrackInspector';
import { useTheme } from './theme';
import type {
  AuthStatus,
  BatchJob,
  BrowseDimension,
  CommitBatch,
  CommitState,
  JobItem,
  LibraryFacets,
  LibraryStats,
  LogLine,
  SmartView,
  Track,
} from './types';

const EMPTY_FACETS: LibraryFacets = { dirs: [], albums: [], artists: [] };

const EMPTY_STATS: LibraryStats = {
  total: 0,
  inbox: 0,
  staged: 0,
  review: 0,
  failed: 0,
  mismatch: 0,
  missing_cover: 0,
  missing_lyrics: 0,
  low_res_cover: 0,
};

export function App() {
  const theme = useTheme();
  const [page, setPage] = useState<'library' | 'download'>(() =>
    window.location.pathname.startsWith('/download') ? 'download' : 'library'
  );
  const navigate = useCallback((target: 'library' | 'download') => {
    const path = target === 'download' ? '/download' : '/';
    if (window.location.pathname !== path) {
      window.history.pushState({}, '', path);
    }
    setPage(target);
  }, []);
  useEffect(() => {
    const onPopState = () => {
      setPage(window.location.pathname.startsWith('/download') ? 'download' : 'library');
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);
  const [auth, setAuth] = useState<AuthStatus | null>(null);
  const [tracks, setTracks] = useState<Track[]>([]);
  const [totalTracks, setTotalTracks] = useState(0);
  const [loadingMore, setLoadingMore] = useState(false);
  const [stats, setStats] = useState<LibraryStats>(EMPTY_STATS);
  const [facets, setFacets] = useState<LibraryFacets>(EMPTY_FACETS);
  const [activeJob, setActiveJob] = useState<BatchJob | null>(null);
  const [dismissedJobId, setDismissedJobId] = useState<string | null>(null);
  const [commitBatches, setCommitBatches] = useState<CommitBatch[]>([]);

  const [dimension, setDimension] = useState<BrowseDimension>('views');
  const [view, setView] = useState<SmartView>('all');
  const [activeDirPrefix, setActiveDirPrefix] = useState('');
  const [activeAlbum, setActiveAlbum] = useState('');
  const [activeArtist, setActiveArtist] = useState('');
  const [searchText, setSearchText] = useState('');
  const [debouncedSearch, setDebouncedSearch] = useState('');

  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [activeTrackId, setActiveTrackId] = useState<string | null>(null);
  const [activeTrackDetail, setActiveTrackDetail] = useState<Track | null>(null);
  const [activeTrackLoading, setActiveTrackLoading] = useState(false);
  const [currentStageHint, setCurrentStageHint] = useState('');
  const [logs, setLogs] = useState<LogLine[]>([]);
  const [toast, setToast] = useState<{ msg: string; level: 'info' | 'success' | 'error' } | null>(null);

  const [showLibrary, setShowLibrary] = useState(false);
  const [showUpload, setShowUpload] = useState(false);
  const [showScrapeConfirm, setShowScrapeConfirm] = useState(false);
  const [showBatchEdit, setShowBatchEdit] = useState(false);
  const [showOrganize, setShowOrganize] = useState(false);
  const [showDuplicates, setShowDuplicates] = useState(false);
  const [showArtistMerge, setShowArtistMerge] = useState(false);
  const [showEmptyDirs, setShowEmptyDirs] = useState(false);
  const [deleteTargets, setDeleteTargets] = useState<Track[] | null>(null);
  const [showSettings, setShowSettings] = useState(false);
  const [showUndo, setShowUndo] = useState(false);
  const [showLogs, setShowLogs] = useState(false);
  const [showAccount, setShowAccount] = useState(false);
  const [showMobileActions, setShowMobileActions] = useState(false);
  const [mobilePane, setMobilePane] = useState<'browse' | 'list' | 'detail'>('list');

  const [loading, setLoading] = useState(true);
  const [committing, setCommitting] = useState(false);
  const [reviewBusy, setReviewBusy] = useState(false);
  const [reviewMinConf, setReviewMinConf] = useState(0);
  const [inboxBusy, setInboxBusy] = useState(false);
  const [commitState, setCommitState] = useState<CommitState | null>(null);
  const [playToggleSignal, setPlayToggleSignal] = useState(0);

  const isCommitBusy = committing || Boolean(commitState?.running);

  const listParentRef = useRef<HTMLDivElement | null>(null);
  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const toastRef = useRef<HTMLDivElement | null>(null);
  const mobileMenuRef = useRef<HTMLDialogElement | null>(null);
  const fetchSeqRef = useRef(0);
  const loadedCountRef = useRef(250);
  const loadingMoreRef = useRef(false);

  useEffect(() => {
    const dlg = mobileMenuRef.current;
    if (!dlg) return;
    if (showMobileActions && !dlg.open) dlg.showModal();
    else if (!showMobileActions && dlg.open) dlg.close();
  }, [showMobileActions]);

  const notify = useCallback((msg: string, level: 'info' | 'success' | 'error' = 'info') => {
    setToast({ msg, level });
  }, []);

  useEffect(() => {
    const el = toastRef.current as (HTMLDivElement & { showPopover?: () => void; hidePopover?: () => void }) | null;
    if (!toast) {
      if (el?.hidePopover) {
        try {
          el.hidePopover();
        } catch {
          // ignore if not open
        }
      }
      return;
    }
    // Promote toast into Top Layer so it renders ABOVE open native <dialog> modals
    if (el?.showPopover) {
      try {
        if (el.matches(':popover-open')) el.hidePopover?.();
        el.showPopover();
      } catch {
        // fallback to fixed positioning
      }
    }
    const t = setTimeout(() => setToast(null), 4000);
    return () => clearTimeout(t);
  }, [toast]);

  // Debounce search input
  useEffect(() => {
    const t = setTimeout(() => setDebouncedSearch(searchText), 180);
    return () => clearTimeout(t);
  }, [searchText]);

  const refreshAuth = useCallback(async () => {
    try {
      const st = await api.authStatus();
      setAuth(st);
    } catch {
      setAuth({ auth_enabled: true, initialized: true, authenticated: false });
    }
  }, []);

  useEffect(() => {
    refreshAuth();
    const onUnauthorized = () => {
      setAuth((prev) => (prev ? { ...prev, authenticated: false, user: null } : { auth_enabled: true, initialized: true, authenticated: false }));
    };
    window.addEventListener('tagflow:unauthorized', onUnauthorized);
    return () => window.removeEventListener('tagflow:unauthorized', onUnauthorized);
  }, [refreshAuth]);

  const isAuthed = Boolean(auth && (!auth.auth_enabled || auth.authenticated));

  const PAGE_SIZE = 250;

  const fetchTracks = useCallback(async (resetLimit = false) => {
    if (!isAuthed) return;
    const seq = ++fetchSeqRef.current;
    const reqLimit = resetLimit ? PAGE_SIZE : Math.min(2500, Math.max(PAGE_SIZE, loadedCountRef.current));
    try {
      const res = await api.listTracks({
        view,
        dir_prefix: activeDirPrefix,
        album: activeAlbum,
        artist: activeArtist,
        q: debouncedSearch,
        limit: reqLimit,
        offset: 0,
      });
      if (seq !== fetchSeqRef.current) return;
      const nextTracks = res.tracks || [];
      loadedCountRef.current = Math.max(PAGE_SIZE, nextTracks.length);
      const visibleIdSet = new Set(nextTracks.map((t) => t.id));
      setTracks(nextTracks);
      setTotalTracks(res.total ?? nextTracks.length);
      setSelectedIds((prev) => {
        if (prev.size === 0) return prev;
        let changed = false;
        const next = new Set<string>();
        prev.forEach((id) => {
          if (visibleIdSet.has(id)) next.add(id);
          else changed = true;
        });
        return changed ? next : prev;
      });
      if (res.stats) setStats(res.stats);
      if (res.facets) setFacets(res.facets);
      if (res.active_job) setActiveJob(res.active_job);
      if (res.commit_state) setCommitState(res.commit_state);
      if (res.commit_batches) setCommitBatches(res.commit_batches);
      setActiveTrackId((prev) => {
        if (prev && nextTracks.some((t) => t.id === prev)) return prev;
        return nextTracks[0]?.id ?? null;
      });
    } catch (err: any) {
      if (seq === fetchSeqRef.current) {
        notify(err.message || '加载曲库失败', 'error');
      }
    } finally {
      if (seq === fetchSeqRef.current) {
        setLoading(false);
      }
    }
  }, [isAuthed, view, activeDirPrefix, activeAlbum, activeArtist, debouncedSearch, notify]);

  const hasMoreTracks = tracks.length < totalTracks;

  const loadMoreTracks = useCallback(async () => {
    if (!isAuthed || loadingMoreRef.current || !hasMoreTracks) return;
    loadingMoreRef.current = true;
    setLoadingMore(true);
    const seq = fetchSeqRef.current;
    const offset = tracks.length;
    try {
      const res = await api.listTracks({
        view,
        dir_prefix: activeDirPrefix,
        album: activeAlbum,
        artist: activeArtist,
        q: debouncedSearch,
        limit: PAGE_SIZE,
        offset,
      });
      if (seq !== fetchSeqRef.current) return;
      const more = res.tracks || [];
      setTotalTracks(res.total ?? offset + more.length);
      if (more.length > 0) {
        setTracks((prev) => {
          const seen = new Set(prev.map((t) => t.id));
          const merged = [...prev];
          for (const t of more) {
            if (!seen.has(t.id)) merged.push(t);
          }
          loadedCountRef.current = Math.max(PAGE_SIZE, merged.length);
          return merged;
        });
      }
    } catch (err: any) {
      notify(err.message || '加载更多曲目失败', 'error');
    } finally {
      loadingMoreRef.current = false;
      setLoadingMore(false);
    }
  }, [isAuthed, hasMoreTracks, tracks.length, view, activeDirPrefix, activeAlbum, activeArtist, debouncedSearch, notify]);

  // Clear selection & reset scroll pagination whenever user switches filter criteria
  useEffect(() => {
    setSelectedIds(new Set());
    loadedCountRef.current = PAGE_SIZE;
    if (listParentRef.current) {
      listParentRef.current.scrollTop = 0;
    }
  }, [view, activeDirPrefix, activeAlbum, activeArtist, debouncedSearch]);

  useEffect(() => {
    if (isAuthed) {
      fetchTracks(true);
    }
  }, [isAuthed, fetchTracks]);

  // SSE live updates — never forces leaving the main workbench!
  useEffect(() => {
    if (!isAuthed) return;
    let refreshTimer: number | null = null;
    const scheduleRefresh = () => {
      if (refreshTimer !== null) return;
      refreshTimer = window.setTimeout(() => {
        refreshTimer = null;
        fetchTracks();
      }, 500);
    };

    const es = new EventSource('/api/events');
    es.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data);
        if (msg.type === 'job_update' && msg.payload) {
          const j = msg.payload as BatchJob;
          setActiveJob(j);
          if (j.status === 'completed' || j.status === 'cancelled') {
            fetchTracks();
          }
        } else if (msg.type === 'item_update' && msg.payload) {
          const item = msg.payload as JobItem;
          setCurrentStageHint(item.stage);
          // Optimistically update in-row status & traces right away
          setTracks((prev) =>
            prev.map((t) =>
              t.id === item.track_id
                ? {
                    ...t,
                    status: item.status,
                    stage_text: item.stage,
                    confidence: item.confidence,
                    last_error_code: item.error_code,
                    last_error_msg: item.error_message || item.review_reason,
                    latest_job: item,
                  }
                : t
            )
          );
          // If finished staging/review/failed, fetch full track and debounce-refresh sidebar stats & active filter view
          if (item.status === 'staged' || item.status === 'review' || item.status === 'failed') {
            api
              .getTrack(item.track_id)
              .then((full) => {
                setTracks((prev) => prev.map((t) => (t.id === full.id ? full : t)));
                setActiveTrackDetail((prev) => (prev && prev.id === full.id ? full : prev));
              })
              .catch(() => {});
            scheduleRefresh();
          }
        } else if (msg.type === 'log' && msg.payload) {
          const ts = new Date(msg.timestamp || Date.now()).toLocaleTimeString('zh-CN', { hour12: false });
          setLogs((prev) => [
            {
              id: `${Date.now()}-${Math.random()}`,
              time: ts,
              level: msg.payload.level || 'info',
              message: msg.payload.message || '',
            },
            ...prev.slice(0, 120),
          ]);
        } else if (msg.type === 'commit_state' && msg.payload) {
          const cs = msg.payload as CommitState;
          setCommitState(cs);
          if (!cs.running) {
            fetchTracks();
          }
        } else if (msg.type === 'scan_update' || msg.type === 'commit_update') {
          fetchTracks();
        }
      } catch {
        // ignore malformed ping
      }
    };
    return () => {
      if (refreshTimer !== null) window.clearTimeout(refreshTimer);
      es.close();
    };
  }, [isAuthed, fetchTracks]);

  const activeTrackSummary = useMemo(
    () => tracks.find((t) => t.id === activeTrackId) || null,
    [tracks, activeTrackId]
  );

  // Lazy-load full track detail (including heavy LRC lyrics & raw scrape log) when active track changes
  useEffect(() => {
    if (!isAuthed || !activeTrackId) {
      setActiveTrackDetail(null);
      setActiveTrackLoading(false);
      return;
    }
    let cancelled = false;
    setActiveTrackLoading(true);
    api
      .getTrack(activeTrackId)
      .then((full) => {
        if (!cancelled) {
          setActiveTrackDetail(full);
        }
      })
      .catch(() => {})
      .finally(() => {
        if (!cancelled) setActiveTrackLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [isAuthed, activeTrackId, activeTrackSummary?.updated_at, activeTrackSummary?.staged?.updated_at]);

  const activeTrack =
    activeTrackDetail && activeTrackDetail.id === activeTrackId
      ? activeTrackDetail
      : activeTrackSummary;

  // Keyboard shortcuts: J/K or ArrowDown/ArrowUp navigate tracks, Space toggles preview, / focuses search
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (page !== 'library') return;
      const target = e.target as HTMLElement | null;
      const inInput =
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.tagName === 'SELECT' ||
          target.isContentEditable);
      if (inInput) return;

      if (e.key === '/') {
        e.preventDefault();
        searchInputRef.current?.focus();
        return;
      }
      if (tracks.length === 0) return;

      if (e.key === 'j' || e.key === 'J' || e.key === 'ArrowDown') {
        e.preventDefault();
        const idx = tracks.findIndex((t) => t.id === activeTrackId);
        const next = tracks[Math.min(tracks.length - 1, Math.max(0, idx + 1))];
        if (next) setActiveTrackId(next.id);
      } else if (e.key === 'k' || e.key === 'K' || e.key === 'ArrowUp') {
        e.preventDefault();
        const idx = tracks.findIndex((t) => t.id === activeTrackId);
        const prev = tracks[Math.max(0, idx - 1)];
        if (prev) setActiveTrackId(prev.id);
      } else if (e.key === ' ') {
        e.preventDefault();
        setPlayToggleSignal((n) => n + 1);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [tracks, activeTrackId, page]);

  const rowVirtualizer = useVirtualizer({
    count: tracks.length,
    getScrollElement: () => listParentRef.current,
    estimateSize: () => 56,
    overscan: 12,
  });

  const virtualItems = rowVirtualizer.getVirtualItems();

  // Trigger next page load when scrolled within 30 rows of the bottom
  useEffect(() => {
    if (!hasMoreTracks || loadingMore || loading || virtualItems.length === 0) return;
    const last = virtualItems[virtualItems.length - 1];
    if (last && last.index >= tracks.length - 30) {
      loadMoreTracks();
    }
  }, [virtualItems, tracks.length, hasMoreTracks, loadingMore, loading, loadMoreTracks]);

  const allSelected = tracks.length > 0 && tracks.every((t) => selectedIds.has(t.id));
  const selectedTracks = useMemo(() => tracks.filter((t) => selectedIds.has(t.id)), [tracks, selectedIds]);
  const selectedCount = selectedTracks.length;
  const selectedStagedIds = useMemo(
    () => selectedTracks.filter((t) => t.status === 'staged' || Boolean(t.staged)).map((t) => t.id),
    [selectedTracks]
  );
  const selectedReviewIds = useMemo(
    () => selectedTracks.filter((t) => t.status === 'review').map((t) => t.id),
    [selectedTracks]
  );

  const toggleSelectAll = () => {
    if (allSelected) {
      setSelectedIds(new Set());
    } else {
      setSelectedIds(new Set(tracks.map((t) => t.id)));
    }
  };

  const toggleSelectOne = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const handleStartScrape = async (ids?: string[], sources?: string[], fields?: string[]) => {
    const targetIds = ids && ids.length > 0 ? ids : selectedTracks.map((t) => t.id);
    if (targetIds.length === 0) {
      notify('请先勾选至少一首曲目', 'error');
      return;
    }
    try {
      const job = await api.startScrape(targetIds, sources, undefined, fields);
      setDismissedJobId(null);
      setActiveJob(job);
      if (job.appended) {
        if ((job.added_count ?? 0) === 0) {
          notify('选中的曲目已在当前刮削队列中', 'info');
        } else {
          notify(`已将 ${job.added_count} 首曲目追加到当前刮削队列（队列共 ${job.total} 首）`, 'info');
        }
      } else {
        notify(`已启动刮削任务（共 ${job.total} 首），进度将原地实时刷新`, 'info');
      }
    } catch (err: any) {
      notify(err.message || '启动刮削失败', 'error');
    }
  };

  const handleUnstageAction = async () => {
    const ids = selectedStagedIds.length > 0 ? selectedStagedIds : undefined;
    try {
      const res = await api.batchUnstage(ids);
      await fetchTracks();
      notify(`已取消 ${res.unstaged_count} 首曲目的待提交暂存`, 'info');
    } catch (err: any) {
      notify(err.message || '取消暂存失败', 'error');
    }
  };

  const handleBatchAcceptReview = async () => {
    const ids = selectedReviewIds.length > 0 ? selectedReviewIds : undefined;
    setReviewBusy(true);
    try {
      const res = await api.reviewBatchAccept(ids, reviewMinConf);
      await fetchTracks();
      if (res.accepted_count === 0) {
        notify(`没有符合条件的待审曲目被采纳（已跳过 ${res.skipped_count} 首）`, 'info');
      } else {
        notify(
          `✓ 已批量采用首选并暂存 ${res.accepted_count} 首${res.skipped_count > 0 ? `（跳过 ${res.skipped_count} 首）` : ''}`,
          'success'
        );
      }
    } catch (err: any) {
      notify(err.message || '批量采用待审失败', 'error');
    } finally {
      setReviewBusy(false);
    }
  };

  const handleBatchDismissReview = async () => {
    const ids = selectedReviewIds.length > 0 ? selectedReviewIds : undefined;
    setReviewBusy(true);
    try {
      const res = await api.reviewBatchDismiss(ids);
      await fetchTracks();
      notify(`已将 ${res.dismissed_count} 首待审曲目移出待审队列（未改动原文件）`, 'info');
    } catch (err: any) {
      notify(err.message || '移出待审失败', 'error');
    } finally {
      setReviewBusy(false);
    }
  };

  const handleDismissInbox = async (allInbox: boolean) => {
    const ids = allInbox ? undefined : selectedTracks.map((t) => t.id);
    if (!allInbox && (!ids || ids.length === 0)) return;
    setInboxBusy(true);
    try {
      const res = await api.dismissInbox(ids);
      setSelectedIds(new Set());
      await fetchTracks();
      notify(`已将 ${res.updated_count} 首曲目标记为已处理并移出收件箱（未改动硬盘文件）`, 'success');
    } catch (err: any) {
      notify(err.message || '移出收件箱失败', 'error');
    } finally {
      setInboxBusy(false);
    }
  };

  const handleStartAIReview = async () => {
    const ids = selectedReviewIds.length > 0 ? selectedReviewIds : undefined;
    setReviewBusy(true);
    try {
      const job = await api.startAIReview(ids, Math.max(reviewMinConf, 70));
      setDismissedJobId(null);
      setActiveJob(job);
      notify(`已启动 AI 批量审核选源（共 ${job.total} 首），符合把握度的将自动加入暂存区`, 'info');
    } catch (err: any) {
      const msg = err.message || '启动 AI 批量审核失败';
      notify(msg, 'error');
      if (msg.includes('配置 AI')) {
        setShowSettings(true);
      }
    } finally {
      setReviewBusy(false);
    }
  };

  const handleCommit = async (ids?: string[]) => {
    setCommitting(true);
    try {
      const res = await api.commit(ids);
      await fetchTracks();
      if (res.failures && res.failures.length > 0) {
        notify(`已落盘 ${res.succeeded} 首，另有 ${res.failures.length} 首写入失败`, 'error');
      } else {
        notify(`✓ 已原子写入 ${res.succeeded} 首音频（已记录 Undo 快照，随时可一键撤销）`, 'success');
      }
    } catch (err: any) {
      notify(err.message || '提交失败', 'error');
    } finally {
      setCommitting(false);
    }
  };

  const undoableCount = commitBatches.filter((b) => !b.undone).length;

  const filterTabs: { id: SmartView; label: string; count: number }[] = [
    { id: 'all', label: '全部', count: stats.total },
    { id: 'inbox', label: 'Inbox', count: stats.inbox },
    { id: 'staged', label: '已暂存', count: stats.staged },
    { id: 'review', label: '待审核', count: stats.review },
    { id: 'failed', label: '失败待修', count: stats.failed },
    { id: 'mismatch', label: '名标冲突', count: stats.mismatch },
  ];

  const handleLogout = async () => {
    try {
      await api.authLogout();
    } finally {
      setTracks([]);
      setSelectedIds(new Set());
      setActiveTrackId(null);
      setAuth((prev) => (prev ? { ...prev, authenticated: false, user: null } : null));
    }
  };

  if (!auth) {
    return (
      <div className="min-h-screen bg-zinc-950 text-zinc-400 flex items-center justify-center gap-2 text-xs">
        <Loader2 className="w-4 h-4 animate-spin text-indigo-400" /> 正在检查会话状态...
      </div>
    );
  }

  if (auth.auth_enabled && !auth.authenticated) {
    return (
      <AuthGate
        status={auth}
        onSuccess={() => {
          setLoading(true);
          refreshAuth();
        }}
      />
    );
  }

  if (page === 'download') {
    return (
      <DownloadPage
        onBack={() => {
          if (window.location.pathname !== '/') {
            window.history.replaceState({}, '', '/');
          }
          setPage('library');
        }}
      />
    );
  }

  return (
    <div className="h-screen flex flex-col bg-zinc-950 text-zinc-100 overflow-hidden">
      {/* Top Workbench Header */}
      <header className="shrink-0 border-b border-zinc-800/90 bg-zinc-900/75 px-3 sm:px-4 py-2 sm:py-2.5 space-y-2">
        <div className="flex items-center justify-between gap-2 sm:gap-3">
          {/* Brand + Search */}
          <div className="flex items-center gap-2 sm:gap-3 min-w-0 flex-1">
            <div className="flex items-center gap-2 shrink-0">
              <div className="w-7 h-7 rounded-lg bg-indigo-600 text-white font-bold text-xs flex items-center justify-center shadow-sm">
                TF
              </div>
              <div className="leading-tight hidden sm:block">
                <div className="text-sm font-semibold tracking-tight">TagFlow</div>
                <div className="text-[10px] text-zinc-400">曲库清洗工作台</div>
              </div>
            </div>

            <div className="relative flex-1 max-w-md min-w-0">
              <Search className="w-3.5 h-3.5 text-zinc-500 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                ref={searchInputRef}
                type="search"
                value={searchText}
                onChange={(e) => setSearchText(e.target.value)}
                placeholder="检索歌名/艺人/专辑 (按 / 聚焦)"
                className="w-full rounded-lg border border-zinc-800 bg-zinc-950/90 pl-8 pr-3 py-1.5 text-xs text-zinc-100 placeholder:text-zinc-500 focus:outline-none focus:border-indigo-500"
              />
            </div>
          </div>

          {/* Mobile Compact Action Trigger (prevents button clipping on narrow screens) */}
          <div className="flex md:hidden items-center gap-1.5 shrink-0">
            {stats.staged > 0 && (
              <button
                type="button"
                onClick={() => handleCommit()}
                disabled={isCommitBusy}
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-emerald-600 hover:bg-emerald-500 disabled:opacity-40 text-white cursor-pointer"
              >
                {isCommitBusy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Check className="w-3.5 h-3.5" />}
                {isCommitBusy && commitState?.total ? `${commitState.done}/${commitState.total}` : stats.staged}
              </button>
            )}
            <button
              type="button"
              onClick={() => setShowMobileActions(true)}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-zinc-700 bg-zinc-800/80 text-zinc-100 cursor-pointer"
              aria-label="打开全部操作菜单"
            >
              <Menu className="w-4 h-4" />
              <span>操作</span>
            </button>
          </div>

          {/* Desktop Primary Actions */}
          <div className="hidden md:flex flex-wrap items-center gap-1.5 xl:gap-2 shrink-0">
            <button
              type="button"
              onClick={() => setShowScrapeConfirm(true)}
              disabled={selectedCount === 0}
              className="inline-flex items-center gap-1.5 px-2.5 xl:px-3 py-1.5 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white transition cursor-pointer"
            >
              <Play className="w-3 h-3 fill-current" /> 批量刮削 ({selectedCount})
            </button>

            <button
              type="button"
              onClick={() => setShowBatchEdit(true)}
              disabled={selectedCount === 0}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-zinc-700 bg-zinc-800/80 hover:bg-zinc-700 disabled:opacity-40 text-zinc-200 transition cursor-pointer"
            >
              <Edit3 className="w-3 h-3" /> 批量编辑
            </button>

            <button
              type="button"
              onClick={() => setShowOrganize(true)}
              disabled={selectedCount === 0 || isCommitBusy}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-indigo-500/40 bg-indigo-500/15 hover:bg-indigo-500/25 disabled:opacity-40 text-indigo-300 transition cursor-pointer"
              title="按歌手/专辑整理归档目录（含迁移后目录树预览）"
            >
              <FolderSync className="w-3.5 h-3.5" /> 整理归档
            </button>

            <button
              type="button"
              onClick={() => setDeleteTargets(selectedTracks)}
              disabled={selectedCount === 0 || isCommitBusy}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-rose-500/35 bg-rose-500/10 hover:bg-rose-500/20 disabled:opacity-35 text-rose-300 transition cursor-pointer"
              title="批量删除选中曲目（支持彻底删除磁盘文件或仅移除索引）"
            >
              <Trash2 className="w-3.5 h-3.5" /> 删除 ({selectedCount})
            </button>

            <button
              type="button"
              onClick={() => handleCommit()}
              disabled={stats.staged === 0 || isCommitBusy}
              className="inline-flex items-center gap-1.5 px-2.5 xl:px-3 py-1.5 rounded-lg text-xs font-medium bg-emerald-600 hover:bg-emerald-500 disabled:opacity-35 text-white transition cursor-pointer"
            >
              {isCommitBusy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Check className="w-3.5 h-3.5" />}
              {isCommitBusy
                ? commitState?.total
                  ? `执行中 (${commitState.done}/${commitState.total})`
                  : '执行中...'
                : `提交变更 (${stats.staged})`}
            </button>

            {stats.staged > 0 && (
              <button
                type="button"
                disabled={isCommitBusy}
                onClick={handleUnstageAction}
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-zinc-700 bg-zinc-900 hover:bg-rose-500/15 hover:text-rose-300 hover:border-rose-500/40 disabled:opacity-35 text-zinc-300 transition cursor-pointer"
                title={selectedStagedIds.length > 0 ? '取消选中曲目的待提交暂存' : '清空全部待提交暂存变更'}
              >
                <X className="w-3.5 h-3.5" />
                {selectedStagedIds.length > 0 ? `取消暂存 (${selectedStagedIds.length})` : `清空暂存 (${stats.staged})`}
              </button>
            )}

            <div className="h-4 w-px bg-zinc-800 mx-0.5" />

            <button
              type="button"
              onClick={() => setShowDuplicates(true)}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-800 hover:bg-zinc-800 text-zinc-300 cursor-pointer"
              title="检测曲库重复文件（内容哈希 / 同歌不同音质 / 相似文件名）并支持批量清理"
            >
              <CopyCheck className="w-3.5 h-3.5 text-amber-400" /> 查重
            </button>

            <button
              type="button"
              onClick={() => setShowUpload(true)}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-800 hover:bg-zinc-800 text-zinc-300 cursor-pointer"
              title="上传本地音频文件到曲库"
            >
              <Upload className="w-3.5 h-3.5 text-indigo-400" /> 上传
            </button>

            <button
              type="button"
              onClick={() => navigate('download')}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-800 hover:bg-zinc-800 text-zinc-300 cursor-pointer"
              title="批量下载音乐并按规则自动归档"
            >
              <Download className="w-3.5 h-3.5 text-emerald-400" /> 下载
            </button>

            <button
              type="button"
              onClick={() => setShowLibrary(true)}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-800 hover:bg-zinc-800 text-zinc-300 cursor-pointer"
            >
              <FolderOpen className="w-3.5 h-3.5 text-indigo-400" /> 目录
            </button>

            <button
              type="button"
              onClick={async () => {
                await api.scanRoots();
                await fetchTracks();
                notify('增量扫描完成', 'success');
              }}
              className="p-1.5 rounded-lg border border-zinc-800 hover:bg-zinc-800 text-zinc-400 hover:text-zinc-100 cursor-pointer"
              title="增量重新扫描所有目录"
            >
              <RefreshCw className="w-3.5 h-3.5" />
            </button>

            <button
              type="button"
              onClick={() => setShowUndo(true)}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-800 hover:bg-zinc-800 text-zinc-300 cursor-pointer"
              title="查看历史提交明细并选择批次撤销"
            >
              <History className="w-3.5 h-3.5 text-amber-400" />
              <span className="hidden xl:inline">提交历史</span>
              {undoableCount > 0 && (
                <span className="px-1.5 py-0.2 rounded-full bg-zinc-800 text-[10px] tabular-nums text-zinc-300">
                  {undoableCount}
                </span>
              )}
            </button>

            <button
              type="button"
              onClick={() => setShowLogs(true)}
              className="p-1.5 rounded-lg border border-zinc-800 hover:bg-zinc-800 text-zinc-400 hover:text-zinc-100 cursor-pointer"
              title="查看系统运行日志"
              aria-label="查看系统运行日志"
            >
              <Terminal className="w-3.5 h-3.5" />
            </button>

            <button
              type="button"
              onClick={theme.quickToggle}
              className="p-1.5 rounded-lg border border-zinc-800 hover:bg-zinc-800 text-zinc-400 hover:text-zinc-100 cursor-pointer"
              title={`切换浅色/深色主题（当前：${theme.resolved === 'dark' ? '深色' : '浅色'}，可在设置中固定或跟随系统）`}
              aria-label={theme.resolved === 'dark' ? '切换为浅色模式' : '切换为深色模式'}
            >
              {theme.resolved === 'dark' ? <Sun className="w-3.5 h-3.5" /> : <Moon className="w-3.5 h-3.5" />}
            </button>

            <button
              type="button"
              onClick={() => setShowSettings(true)}
              className="p-1.5 rounded-lg border border-zinc-800 hover:bg-zinc-800 text-zinc-400 hover:text-zinc-100 cursor-pointer"
              title="刮削与偏好设置"
            >
              <Settings className="w-3.5 h-3.5" />
            </button>

            {auth.auth_enabled && auth.user && (
              <button
                type="button"
                onClick={() => setShowAccount(true)}
                className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-800 hover:bg-zinc-800 text-zinc-300 cursor-pointer"
                title="账号安全与退出登录"
              >
                <User className="w-3.5 h-3.5 text-indigo-400" />
                <span className="max-w-20 truncate">{auth.user.username}</span>
              </button>
            )}
          </div>
        </div>

        {/* Mobile Quick Selection Action Strip (only when tracks are selected on mobile) */}
        {selectedCount > 0 && (
          <div className="flex md:hidden items-center gap-1.5 overflow-x-auto whitespace-nowrap pb-0.5">
            <button
              type="button"
              onClick={() => setShowScrapeConfirm(true)}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-xs font-medium bg-indigo-600 text-white shrink-0 cursor-pointer"
            >
              <Play className="w-3 h-3 fill-current" /> 刮削 ({selectedCount})
            </button>
            <button
              type="button"
              onClick={() => setShowOrganize(true)}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-xs font-medium border border-indigo-500/40 bg-indigo-500/15 text-indigo-300 shrink-0 cursor-pointer"
            >
              <FolderSync className="w-3 h-3" /> 整理归档
            </button>
            <button
              type="button"
              onClick={() => setShowBatchEdit(true)}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-xs border border-zinc-700 bg-zinc-800 text-zinc-200 shrink-0 cursor-pointer"
            >
              <Edit3 className="w-3 h-3" /> 批量编辑
            </button>
            <button
              type="button"
              disabled={isCommitBusy}
              onClick={() => setDeleteTargets(selectedTracks)}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-xs border border-rose-500/40 bg-rose-500/15 text-rose-300 shrink-0 cursor-pointer"
            >
              <Trash2 className="w-3 h-3" /> 删除 ({selectedCount})
            </button>
            {selectedStagedIds.length > 0 && (
              <button
                type="button"
                onClick={handleUnstageAction}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-xs border border-rose-500/40 bg-rose-500/10 text-rose-300 shrink-0 cursor-pointer"
              >
                <X className="w-3 h-3" /> 取消暂存 ({selectedStagedIds.length})
              </button>
            )}
          </div>
        )}

        {/* Live Server-Side Commit / Organize / Undo Progress Capsule (survives browser refresh!) */}
        {commitState?.running && (
          <div className="rounded-xl border border-emerald-500/40 bg-emerald-500/10 px-3.5 py-2 space-y-1.5 text-xs">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <Loader2 className="w-3.5 h-3.5 animate-spin text-emerald-400 shrink-0" />
                <span className="font-medium text-emerald-200 shrink-0">
                  {commitState.operation === 'undo' ? '正在回滚撤销历史批次' : '正在原子落盘 / 整理归档'}
                </span>
                <span className="tabular-nums text-emerald-300 shrink-0">
                  {commitState.done}/{commitState.total} (
                  {commitState.total > 0 ? Math.round((commitState.done / commitState.total) * 100) : 0}%)
                </span>
                {commitState.current_file && (
                  <span className="text-zinc-400 truncate max-w-md hidden sm:inline">
                    · {commitState.current_file}
                  </span>
                )}
              </div>
              <div className="text-[11px] text-emerald-300/90 tabular-nums shrink-0">
                成功 {commitState.succeeded}
                {commitState.failed > 0 ? ` · 失败 ${commitState.failed}` : ''}（刷新页面不会中断）
              </div>
            </div>
            <div className="w-full h-1.5 rounded-full bg-zinc-800 overflow-hidden">
              <div
                className="h-full bg-emerald-500 transition-all duration-200"
                style={{
                  width: `${commitState.total > 0 ? Math.min(100, Math.round((commitState.done / commitState.total) * 100)) : 0}%`,
                }}
              />
            </div>
          </div>
        )}

        {/* Persistent Live Task Capsule */}
        <LiveTaskBar
          job={activeJob && activeJob.id !== dismissedJobId ? activeJob : null}
          currentStageHint={currentStageHint}
          logs={logs}
          onPause={(id) => api.pauseJob(id).then(setActiveJob)}
          onResume={(id) => api.resumeJob(id).then(setActiveJob)}
          onCancel={(id) => api.cancelJob(id).then(setActiveJob)}
          onRetryFailed={(id) =>
            api
              .retryFailed(id)
              .then((j) => {
                setDismissedJobId(null);
                setActiveJob(j);
                notify(`已重新排队 ${j.total} 首失败项`, 'info');
              })
              .catch((e) => notify(e.message, 'error'))
          }
          onSelectView={(v) => {
            setDimension('views');
            setView(v);
            setActiveDirPrefix('');
            setActiveAlbum('');
            setActiveArtist('');
          }}
          onDismiss={() => activeJob && setDismissedJobId(activeJob.id)}
        />
      </header>

      {/* Mobile 3-Pane Switcher (< md only) */}
      <div className="flex md:hidden shrink-0 border-b border-zinc-800 bg-zinc-900/60 px-2 py-1.5 gap-1 text-xs">
        <button
          type="button"
          onClick={() => setMobilePane('browse')}
          className={`flex-1 inline-flex items-center justify-center gap-1 py-1.5 rounded-lg font-medium cursor-pointer ${
            mobilePane === 'browse' ? 'bg-indigo-600 text-white' : 'text-zinc-400 hover:text-zinc-100'
          }`}
        >
          <FolderTree className="w-3.5 h-3.5" /> 浏览维度
        </button>
        <button
          type="button"
          onClick={() => setMobilePane('list')}
          className={`flex-1 inline-flex items-center justify-center gap-1 py-1.5 rounded-lg font-medium cursor-pointer ${
            mobilePane === 'list' ? 'bg-indigo-600 text-white' : 'text-zinc-400 hover:text-zinc-100'
          }`}
        >
          <ListMusic className="w-3.5 h-3.5" /> 曲目 ({tracks.length})
        </button>
        <button
          type="button"
          onClick={() => setMobilePane('detail')}
          className={`flex-1 inline-flex items-center justify-center gap-1 py-1.5 rounded-lg font-medium cursor-pointer ${
            mobilePane === 'detail' ? 'bg-indigo-600 text-white' : 'text-zinc-400 hover:text-zinc-100'
          }`}
        >
          <SlidersHorizontal className="w-3.5 h-3.5" /> 详情/Diff
        </button>
      </div>

      {/* Main 3-Column High-Density Workbench */}
      <div className="flex-1 min-h-0 flex flex-col md:grid md:grid-cols-12">
        {/* Left Sidebar: 4 Browse Dimensions (Views / Folder Tree / Albums / Artists) */}
        <BrowseSidebar
          mobileVisible={mobilePane === 'browse'}
          dimension={dimension}
          onDimensionChange={setDimension}
          stats={stats}
          facets={facets}
          view={view}
          activeDirPrefix={activeDirPrefix}
          activeAlbum={activeAlbum}
          activeArtist={activeArtist}
          onSelectView={(v) => {
            setView(v);
            setActiveDirPrefix('');
            setActiveAlbum('');
            setActiveArtist('');
            setMobilePane('list');
          }}
          onSelectDirPrefix={(prefix) => {
            setActiveDirPrefix(prefix);
            setActiveAlbum('');
            setActiveArtist('');
            setView('all');
            setMobilePane('list');
          }}
          onSelectAlbum={(alb) => {
            setActiveAlbum(alb);
            setActiveDirPrefix('');
            setActiveArtist('');
            setView('all');
            setMobilePane('list');
          }}
          onSelectArtist={(art) => {
            setActiveArtist(art);
            setActiveDirPrefix('');
            setActiveAlbum('');
            setView('all');
            setMobilePane('list');
          }}
          onBatchScrapeArtists={async () => {
            try {
              const res = await api.batchScrapeArtists();
              notify(res.message, 'info');
            } catch (err: any) {
              notify(err.message || '启动批量补头像失败', 'error');
            }
          }}
          onOpenArtistMerge={() => setShowArtistMerge(true)}
          onOpenEmptyDirs={() => setShowEmptyDirs(true)}
        />

        {/* Center Column: Filter Tabs + Virtualized Track Table */}
        <section
          className={`${
            mobilePane === 'list' ? 'flex flex-1' : 'hidden'
          } md:flex md:col-span-5 lg:col-span-6 flex-col border-r border-zinc-800/80 min-h-0`}
        >
          {/* Actionable Status Tabs (Single-row accessible tabs) */}
          <div className="shrink-0 px-3 pt-2 border-b border-zinc-800/90 flex items-center justify-between gap-2 bg-zinc-900/35">
            <div role="tablist" aria-label="状态筛选" className="flex items-center gap-1 overflow-x-auto whitespace-nowrap">
              {filterTabs.map((tab) => {
                const selected = view === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    onClick={() => setView(tab.id)}
                    className={`tf-tab px-2.5 pb-2 pt-1 text-xs transition cursor-pointer flex items-center gap-1.5 shrink-0 ${
                      selected ? 'text-indigo-300 font-medium' : 'text-zinc-400 hover:text-zinc-200'
                    }`}
                  >
                    <span>{tab.label}</span>
                    <span className="tabular-nums text-[10px] px-1.5 py-0.2 rounded-full bg-zinc-800 text-zinc-400">
                      {tab.count}
                    </span>
                  </button>
                );
              })}
            </div>
            <div className="hidden xl:flex items-center gap-1.5 pb-1.5 text-[11px] text-zinc-500 shrink-0">
              <kbd className="px-1 py-0.5 rounded border border-zinc-800 bg-zinc-900 font-mono text-[10px]">J</kbd>/
              <kbd className="px-1 py-0.5 rounded border border-zinc-800 bg-zinc-900 font-mono text-[10px]">K</kbd> 切歌 ·
              <kbd className="px-1 py-0.5 rounded border border-zinc-800 bg-zinc-900 font-mono text-[10px]">Space</kbd> 试听
            </div>
          </div>

          {/* Active Dimension Filter Banner (when browsing by Folder / Album / Artist) */}
          {(activeDirPrefix || activeAlbum || activeArtist) && (
            <div className="shrink-0 px-3 py-1.5 border-b border-zinc-800/70 bg-indigo-500/10 flex items-center justify-between gap-2 text-xs">
              <div className="flex items-center gap-1.5 min-w-0 text-indigo-200">
                <span className="shrink-0 font-medium">
                  {activeDirPrefix ? '目录:' : activeAlbum ? '专辑:' : '歌手:'}
                </span>
                <span className="truncate">
                  {activeDirPrefix ||
                    (activeAlbum === '__EMPTY__' ? '未分类专辑' : activeAlbum) ||
                    (activeArtist === '__EMPTY__' ? '未知艺人' : activeArtist)}
                </span>
              </div>
              <button
                type="button"
                onClick={() => {
                  setActiveDirPrefix('');
                  setActiveAlbum('');
                  setActiveArtist('');
                }}
                className="inline-flex items-center gap-0.5 text-[11px] text-indigo-300 hover:text-indigo-100 shrink-0 cursor-pointer"
              >
                <X className="w-3 h-3" /> 清除筛选
              </button>
            </div>
          )}

          {/* Artist Portrait & Management Banner when browsing a specific artist */}
          {activeArtist && activeArtist !== '__EMPTY__' && (
            <ArtistHeaderCard
              artistName={activeArtist}
              onUpdated={fetchTracks}
              onNotify={notify}
            />
          )}

          {/* Contextual Inbox Mark-Processed Action Bar */}
          {view === 'inbox' && stats.inbox > 0 && (
            <div className="shrink-0 px-3 py-2 border-b border-indigo-500/30 bg-indigo-500/10 flex flex-wrap items-center justify-between gap-2 text-xs">
              <div className="flex items-center gap-1.5 text-indigo-200 min-w-0">
                <CheckCheck className="w-3.5 h-3.5 text-indigo-400 shrink-0" />
                <span className="font-medium shrink-0">收件箱 (新入库)</span>
                <span className="text-[11px] text-indigo-300/85 tabular-nums truncate">
                  {selectedCount > 0
                    ? `已选 ${selectedCount} 首`
                    : `共 ${stats.inbox} 首未处理 · 无需修改的歌可直接移出（不改盘）`}
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {selectedCount > 0 && (
                  <button
                    type="button"
                    disabled={inboxBusy}
                    onClick={() => handleDismissInbox(false)}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md border border-indigo-500/40 bg-indigo-500/20 hover:bg-indigo-500/30 disabled:opacity-40 text-[11px] font-medium text-indigo-100 cursor-pointer"
                  >
                    {inboxBusy ? <Loader2 className="w-3 h-3 animate-spin" /> : <Check className="w-3 h-3" />}
                    移出收件箱 ({selectedCount})
                  </button>
                )}
                <button
                  type="button"
                  disabled={inboxBusy}
                  onClick={() => handleDismissInbox(true)}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md border border-zinc-700 bg-zinc-900/70 hover:bg-zinc-800 disabled:opacity-40 text-[11px] text-zinc-200 cursor-pointer"
                  title="将当前收件箱中全部未处理曲目标记为已处理，仅更新状态，不会修改硬盘文件"
                >
                  全部标为已处理 ({stats.inbox})
                </button>
              </div>
            </div>
          )}

          {/* Contextual Batch Review & AI Auto-Select Action Bar */}
          {((view === 'review' && stats.review > 0) || selectedReviewIds.length > 0) && (
            <div className="shrink-0 px-3 py-2 border-b border-amber-500/30 bg-amber-500/10 flex flex-wrap items-center justify-between gap-2 text-xs">
              <div className="flex items-center gap-1.5 text-amber-200 min-w-0">
                <AlertTriangle className="w-3.5 h-3.5 text-amber-400 shrink-0" />
                <span className="font-medium shrink-0">待审批量处理</span>
                <span className="text-[11px] text-amber-300/90 tabular-nums">
                  ({selectedReviewIds.length > 0 ? `已选 ${selectedReviewIds.length} 首` : `全部 ${stats.review} 首`})
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <select
                  aria-label="批量采纳最低置信度"
                  value={reviewMinConf}
                  onChange={(e) => setReviewMinConf(Number(e.target.value))}
                  className="rounded-md border border-amber-500/30 bg-zinc-950/80 px-2 py-1 text-[11px] text-zinc-200"
                  title="仅对置信度达到该阈值的候选生效"
                >
                  <option value={0}>不限置信度</option>
                  <option value={70}>置信度 ≥ 70%</option>
                  <option value={75}>置信度 ≥ 75%</option>
                  <option value={80}>置信度 ≥ 80%</option>
                </select>
                <button
                  type="button"
                  disabled={reviewBusy || isCommitBusy}
                  onClick={handleBatchAcceptReview}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11px] font-medium bg-emerald-600 hover:bg-emerald-500 disabled:opacity-40 text-white cursor-pointer"
                  title="直接采纳每首待审曲目的第 1 条最佳候选并加入暂存区"
                >
                  <CheckCheck className="w-3.5 h-3.5" />
                  {reviewBusy ? '处理中...' : '批量采用首选'}
                </button>
                <button
                  type="button"
                  disabled={reviewBusy || isCommitBusy}
                  onClick={handleStartAIReview}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11px] font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white cursor-pointer"
                  title="让 AI 逐首比对文件名、时长与多源候选，自动选出最可靠版本并暂存"
                >
                  <Bot className="w-3.5 h-3.5" />
                  AI 批量选源
                </button>
                <button
                  type="button"
                  disabled={reviewBusy || isCommitBusy}
                  onClick={handleBatchDismissReview}
                  className="inline-flex items-center gap-1 px-2 py-1 rounded-md text-[11px] border border-zinc-700 bg-zinc-900/80 hover:bg-zinc-800 disabled:opacity-40 text-zinc-300 cursor-pointer"
                  title="将待审曲目重置为未处理（不改动音频文件）"
                >
                  忽略移出
                </button>
              </div>
            </div>
          )}

          {/* Table Subheader */}
          <div className="shrink-0 px-3 py-2 border-b border-zinc-800/70 bg-zinc-950/80 flex items-center gap-3 text-[11px] text-zinc-400">
            <label className="flex items-center gap-2 cursor-pointer shrink-0">
              <input
                type="checkbox"
                checked={allSelected}
                onChange={toggleSelectAll}
                className="accent-indigo-500"
              />
              <span>
                全选 ({tracks.length}
                {hasMoreTracks ? ` / 共 ${totalTracks}` : ''})
              </span>
            </label>
            <span className="flex-1 truncate">曲目 / 原地 Diff 预览</span>
            <span className="w-14 text-right shrink-0">时长</span>
            <span className="w-32 text-right shrink-0">实时状态</span>
          </div>

          {/* Virtualized Rows */}
          {loading ? (
            <div className="flex-1 flex items-center justify-center text-xs text-zinc-500 gap-2">
              <Loader2 className="w-4 h-4 animate-spin" /> 正在加载曲库索引...
            </div>
          ) : tracks.length === 0 ? (
            <div className="flex-1 flex flex-col items-center justify-center p-8 text-center space-y-3">
              <Disc3 className="w-10 h-10 text-zinc-700" />
              <div className="space-y-1">
                <p className="text-sm font-medium text-zinc-300">
                  {stats.total === 0 ? '曲库为空，先添加一个音乐目录吧' : '当前筛选条件下没有匹配的曲目'}
                </p>
                <p className="text-xs text-zinc-500">
                  {stats.total === 0
                    ? '支持本机目录、NAS 挂载路径，也可以一键生成示例音频立刻体验完整链路。'
                    : '你可以切换上方筛选 Tab 或清空搜索框。'}
                </p>
              </div>
              {stats.total === 0 && (
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setShowLibrary(true)}
                    className="px-3.5 py-2 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 text-white cursor-pointer"
                  >
                    + 添加曲库目录
                  </button>
                  <button
                    type="button"
                    onClick={async () => {
                      try {
                        await api.seedDemo();
                        await fetchTracks();
                        notify('已生成 4 首示例音频！勾选后点击「批量刮削选中」即可体验', 'success');
                      } catch (e: any) {
                        notify(e.message, 'error');
                      }
                    }}
                    className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg text-xs font-medium border border-indigo-500/40 bg-indigo-500/15 hover:bg-indigo-500/25 text-indigo-200 cursor-pointer"
                  >
                    <Sparkles className="w-3.5 h-3.5" /> 加载示例音频体验
                  </button>
                </div>
              )}
            </div>
          ) : (
            <div ref={listParentRef} className="flex-1 overflow-y-auto">
              <div style={{ height: `${rowVirtualizer.getTotalSize()}px`, position: 'relative', width: '100%' }}>
                {virtualItems.map((vRow) => {
                  const t = tracks[vRow.index];
                  const isActive = t.id === activeTrackId;
                  const isSelected = selectedIds.has(t.id);
                  const stagedTitleChanged = t.staged && t.staged.proposed.title && t.staged.proposed.title !== t.title;
                  const stagedAlbumChanged = t.staged && t.staged.proposed.album && t.staged.proposed.album !== t.album;

                  return (
                    <div
                      key={t.id}
                      onClick={() => {
                        setActiveTrackId(t.id);
                        if (window.innerWidth < 768) setMobilePane('detail');
                      }}
                      style={{
                        position: 'absolute',
                        top: 0,
                        left: 0,
                        width: '100%',
                        height: `${vRow.size}px`,
                        transform: `translateY(${vRow.start}px)`,
                      }}
                      className={`px-3 flex items-center gap-3 border-b border-zinc-800/60 cursor-pointer transition ${
                        isActive ? 'bg-indigo-500/12' : 'hover:bg-zinc-900/70'
                      }`}
                    >
                      <input
                        type="checkbox"
                        checked={isSelected}
                        onClick={(e) => e.stopPropagation()}
                        onChange={() => toggleSelectOne(t.id)}
                        className="accent-indigo-500 shrink-0"
                      />

                      {/* Mini cover */}
                      <div className="w-9 h-9 rounded-md bg-zinc-900 border border-zinc-800 overflow-hidden shrink-0 flex items-center justify-center">
                        {t.staged?.cover_temp_blob ? (
                          <img
                            src={`/api/tracks/${encodeURIComponent(t.id)}/cover?staged=1&blob=${encodeURIComponent(t.staged.cover_temp_blob)}`}
                            alt=""
                            loading="lazy"
                            className="w-full h-full object-cover"
                          />
                        ) : t.has_cover ? (
                          <img
                            src={`/api/tracks/${encodeURIComponent(t.id)}/cover?v=${t.mod_time}`}
                            alt=""
                            loading="lazy"
                            className="w-full h-full object-cover"
                          />
                        ) : (
                          <Disc3 className="w-4 h-4 text-zinc-700" />
                        )}
                      </div>

                      {/* Title / Artist / Inline Diff */}
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5 text-xs">
                          <span className={`font-medium truncate ${stagedTitleChanged ? 'text-emerald-300' : 'text-zinc-100'}`}>
                            {stagedTitleChanged ? t.staged!.proposed.title : t.title || t.file_name}
                          </span>
                          {stagedTitleChanged && (
                            <span className="text-[10px] text-zinc-500 line-through truncate hidden sm:inline">
                              {t.title}
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-1.5 text-[11px] text-zinc-400 truncate mt-0.5">
                          <span className="truncate">
                            {t.staged?.proposed.artist || t.artist || '未知艺人'}
                          </span>
                          <span>·</span>
                          <span className={`truncate ${stagedAlbumChanged ? 'text-emerald-300/90' : ''}`}>
                            {t.staged?.proposed.album || t.album || '无专辑'}
                          </span>
                          {t.filename_mismatch && (
                            <span
                              className="px-1 rounded bg-amber-500/15 text-amber-300 border border-amber-500/30 text-[9px] shrink-0"
                              title={t.mismatch_detail || '文件名与内嵌标签不一致'}
                            >
                              名/标冲突
                            </span>
                          )}
                          {!t.has_lyrics && !t.staged?.has_proposed_lyrics && !t.staged?.proposed.lyrics && (
                            <span className="px-1 rounded bg-zinc-800 text-zinc-500 text-[9px] shrink-0">无词</span>
                          )}
                        </div>
                      </div>

                      <div className="w-12 text-right text-[11px] text-zinc-500 tabular-nums shrink-0">
                        {formatDuration(t.duration_ms)}
                      </div>

                      {/* In-row Live Status Pill */}
                      <div className="w-32 flex items-center justify-end gap-1 shrink-0">
                        <StatusPill track={t} />
                        {(t.status === 'staged' || Boolean(t.staged)) && (
                          <button
                            type="button"
                            disabled={isCommitBusy}
                            onClick={async (e) => {
                              e.stopPropagation();
                              try {
                                await api.unstageTrack(t.id);
                                await fetchTracks();
                                notify(`已取消「${t.title || t.file_name}」的暂存变更`);
                              } catch (err: any) {
                                notify(err.message || '取消暂存失败', 'error');
                              }
                            }}
                            className="p-0.5 rounded hover:bg-rose-500/20 text-zinc-400 hover:text-rose-300 cursor-pointer"
                            title="取消该曲目暂存"
                            aria-label="取消该曲目暂存"
                          >
                            <X className="w-3 h-3" />
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
              {(hasMoreTracks || loadingMore || tracks.length > PAGE_SIZE) && (
                <div className="px-3 py-3 text-center text-[11px] text-zinc-500 border-t border-zinc-800/50 flex items-center justify-center gap-2">
                  {loadingMore ? (
                    <>
                      <Loader2 className="w-3.5 h-3.5 animate-spin text-indigo-400" />
                      <span>正在加载下一页曲目...</span>
                    </>
                  ) : hasMoreTracks ? (
                    <>
                      <span className="tabular-nums">
                        已加载 {tracks.length} / 共 {totalTracks} 首（向下滚动自动加载）
                      </span>
                      <button
                        type="button"
                        onClick={loadMoreTracks}
                        className="px-2 py-0.5 rounded-md border border-zinc-700 bg-zinc-900 hover:bg-zinc-800 text-indigo-300 cursor-pointer"
                      >
                        立即加载更多
                      </button>
                    </>
                  ) : (
                    <span className="tabular-nums">已加载全部 {totalTracks} 首曲目</span>
                  )}
                </div>
              )}
            </div>
          )}
        </section>

        {/* Right Column: Inspector / Error Triage / Diff */}
        <aside
          className={`${
            mobilePane === 'detail' ? 'flex flex-1 flex-col' : 'hidden'
          } md:block md:col-span-4 lg:col-span-4 bg-zinc-950/40 min-h-0 overflow-hidden`}
        >
          <div className="flex md:hidden items-center justify-between px-3 py-2 border-b border-zinc-800 bg-zinc-900/60 text-xs shrink-0">
            <button
              type="button"
              onClick={() => setMobilePane('list')}
              className="inline-flex items-center gap-1 text-indigo-300 font-medium cursor-pointer"
            >
              <ArrowLeft className="w-3.5 h-3.5" /> 返回曲目列表
            </button>
            <span className="text-zinc-500 truncate max-w-[55%]">{activeTrack?.file_name || ''}</span>
          </div>
          <div className="flex-1 min-h-0 h-full overflow-hidden">
            <TrackInspector
              track={activeTrack}
              detailLoading={activeTrackLoading}
              playToggleSignal={playToggleSignal}
              commitBusy={isCommitBusy}
              onTrackUpdated={(updated) => {
                setActiveTrackDetail(updated);
                setTracks((prev) => prev.map((t) => (t.id === updated.id ? updated : t)));
                fetchTracks();
              }}
              onScrapeSingle={(id, sources) => handleStartScrape([id], sources)}
              onCommitSingle={(id) => handleCommit([id])}
              onDeleteSingle={(tr) => setDeleteTargets([tr])}
              onNotify={notify}
            />
          </div>
        </aside>
      </div>

      {/* Native <dialog> Modals */}
      <LibraryModal
        open={showLibrary}
        onClose={() => setShowLibrary(false)}
        onChanged={fetchTracks}
        onOpenEmptyDirs={() => setShowEmptyDirs(true)}
        onNotify={notify}
      />
      <EmptyDirsModal
        open={showEmptyDirs}
        commitBusy={isCommitBusy}
        onClose={() => setShowEmptyDirs(false)}
        onCleaned={fetchTracks}
        onNotify={notify}
      />
      <UploadModal
        open={showUpload}
        onClose={() => setShowUpload(false)}
        onUploaded={fetchTracks}
        onNotify={notify}
      />
      <ScrapeConfirmModal
        open={showScrapeConfirm}
        onClose={() => setShowScrapeConfirm(false)}
        selectedCount={selectedCount}
        isQueueActive={Boolean(activeJob && (activeJob.status === 'running' || activeJob.status === 'paused'))}
        onConfirm={(fields) => handleStartScrape(undefined, undefined, fields)}
      />
      <BatchEditModal
        open={showBatchEdit}
        onClose={() => setShowBatchEdit(false)}
        selectedTracks={selectedTracks}
        onDone={fetchTracks}
        onNotify={notify}
      />
      <OrganizeModal
        open={showOrganize}
        onClose={() => setShowOrganize(false)}
        selectedTracks={selectedTracks}
        onStaged={fetchTracks}
        onNotify={notify}
      />
      <DuplicatesModal
        open={showDuplicates}
        commitBusy={isCommitBusy}
        onClose={() => setShowDuplicates(false)}
        onDeleted={(deletedIds) => {
          setSelectedIds((prev) => {
            const next = new Set(prev);
            for (const id of deletedIds) next.delete(id);
            return next;
          });
          fetchTracks();
        }}
        onNotify={notify}
      />
      <ArtistMergeModal
        open={showArtistMerge}
        commitBusy={isCommitBusy}
        onClose={() => setShowArtistMerge(false)}
        onOpenSettings={() => setShowSettings(true)}
        onStaged={fetchTracks}
        onNotify={notify}
      />
      <DeleteTracksModal
        tracks={deleteTargets}
        onClose={() => setDeleteTargets(null)}
        onDeleted={(deletedIds) => {
          setSelectedIds((prev) => {
            const next = new Set(prev);
            for (const id of deletedIds) next.delete(id);
            return next;
          });
          fetchTracks();
        }}
        onNotify={notify}
      />
      <UndoHistoryModal
        open={showUndo}
        onClose={() => setShowUndo(false)}
        batches={commitBatches}
        onUndone={fetchTracks}
        onNotify={notify}
      />
      <LogViewerModal open={showLogs} onClose={() => setShowLogs(false)} onNotify={notify} />
      <SettingsModal
        open={showSettings}
        onClose={() => setShowSettings(false)}
        themeMode={theme.mode}
        systemScheme={theme.systemScheme}
        onThemeChange={theme.setMode}
        onNotify={notify}
      />
      {auth.auth_enabled && auth.user && (
        <AccountModal
          open={showAccount}
          onClose={() => setShowAccount(false)}
          username={auth.user.username}
          onLogout={handleLogout}
          onNotify={notify}
        />
      )}

      {/* Mobile Full Action Sheet (<dialog>) so all operations are cleanly reachable on phones */}
      <dialog
        ref={mobileMenuRef}
        onClose={(e) => {
          e.currentTarget.returnValue = '';
          setShowMobileActions(false);
        }}
        aria-labelledby="mobile-menu-title"
        className="m-auto w-full max-w-[calc(100vw-1.5rem)] rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
      >
        <div className="px-4 py-3 border-b border-zinc-800 flex items-center justify-between">
          <h1 id="mobile-menu-title" className="text-sm font-semibold">
            全部操作
          </h1>
          <form method="dialog">
            <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
              <X className="w-4 h-4" />
            </button>
          </form>
        </div>
        <div className="p-4 grid grid-cols-2 gap-2 text-xs">
          <button
            type="button"
            disabled={selectedCount === 0}
            onClick={() => {
              setShowMobileActions(false);
              setShowScrapeConfirm(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl bg-indigo-600 disabled:opacity-40 text-white font-medium cursor-pointer"
          >
            <Play className="w-3.5 h-3.5 fill-current" /> 批量刮削 ({selectedCount})
          </button>
          <button
            type="button"
            disabled={stats.staged === 0 || isCommitBusy}
            onClick={() => {
              setShowMobileActions(false);
              handleCommit();
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl bg-emerald-600 disabled:opacity-40 text-white font-medium cursor-pointer"
          >
            <Check className="w-3.5 h-3.5" /> {isCommitBusy ? '执行中...' : `提交变更 (${stats.staged})`}
          </button>
          <button
            type="button"
            disabled={selectedCount === 0 || isCommitBusy}
            onClick={() => {
              setShowMobileActions(false);
              setShowOrganize(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-indigo-500/40 bg-indigo-500/15 disabled:opacity-40 text-indigo-300 font-medium cursor-pointer"
          >
            <FolderSync className="w-3.5 h-3.5" /> 整理归档
          </button>
          <button
            type="button"
            disabled={selectedCount === 0}
            onClick={() => {
              setShowMobileActions(false);
              setShowBatchEdit(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-700 bg-zinc-950/60 disabled:opacity-40 text-zinc-200 cursor-pointer"
          >
            <Edit3 className="w-3.5 h-3.5" /> 批量编辑
          </button>
          <button
            type="button"
            disabled={selectedCount === 0 || isCommitBusy}
            onClick={() => {
              setShowMobileActions(false);
              setDeleteTargets(selectedTracks);
            }}
            className="col-span-2 flex items-center justify-center gap-2 p-2.5 rounded-xl border border-rose-500/40 bg-rose-500/15 disabled:opacity-40 text-rose-300 font-medium cursor-pointer"
          >
            <Trash2 className="w-3.5 h-3.5" /> 批量删除选中 ({selectedCount})
          </button>
          {stats.staged > 0 && (
            <button
              type="button"
              onClick={() => {
                setShowMobileActions(false);
                handleUnstageAction();
              }}
              className="col-span-2 flex items-center justify-center gap-2 p-2.5 rounded-xl border border-rose-500/40 bg-rose-500/10 text-rose-300 cursor-pointer"
            >
              <X className="w-3.5 h-3.5" />
              {selectedStagedIds.length > 0 ? `取消选中暂存 (${selectedStagedIds.length})` : `清空全部暂存 (${stats.staged})`}
            </button>
          )}
          <button
            type="button"
            onClick={() => {
              setShowMobileActions(false);
              setShowDuplicates(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <CopyCheck className="w-3.5 h-3.5 text-amber-400" /> 重复检测
          </button>
          <button
            type="button"
            onClick={() => {
              setShowMobileActions(false);
              setShowArtistMerge(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <Bot className="w-3.5 h-3.5 text-indigo-400" /> AI 合并歌手
          </button>
          <button
            type="button"
            onClick={() => {
              setShowMobileActions(false);
              setShowUpload(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <Upload className="w-3.5 h-3.5 text-indigo-400" /> 上传音乐
          </button>
          <button
            type="button"
            onClick={() => {
              setShowMobileActions(false);
              navigate('download');
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <Download className="w-3.5 h-3.5 text-emerald-400" /> 音乐下载
          </button>
          <button
            type="button"
            onClick={() => {
              setShowMobileActions(false);
              setShowLibrary(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <FolderOpen className="w-3.5 h-3.5 text-indigo-400" /> 曲库目录
          </button>
          <button
            type="button"
            onClick={async () => {
              setShowMobileActions(false);
              await api.scanRoots();
              await fetchTracks();
              notify('增量扫描完成', 'success');
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <RefreshCw className="w-3.5 h-3.5 text-zinc-400" /> 增量扫描
          </button>
          <button
            type="button"
            onClick={() => {
              setShowMobileActions(false);
              setShowUndo(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <History className="w-3.5 h-3.5 text-amber-400" /> 提交历史 ({undoableCount})
          </button>
          <button
            type="button"
            onClick={() => {
              theme.quickToggle();
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            {theme.resolved === 'dark' ? <Sun className="w-3.5 h-3.5 text-amber-400" /> : <Moon className="w-3.5 h-3.5 text-indigo-400" />}
            切换{theme.resolved === 'dark' ? '浅色' : '深色'}
          </button>
          <button
            type="button"
            onClick={() => {
              setShowMobileActions(false);
              setShowLogs(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <Terminal className="w-3.5 h-3.5 text-indigo-400" /> 系统日志
          </button>
          <button
            type="button"
            onClick={() => {
              setShowMobileActions(false);
              setShowSettings(true);
            }}
            className="flex items-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
          >
            <Settings className="w-3.5 h-3.5 text-zinc-400" /> 偏好设置
          </button>
          {auth.auth_enabled && auth.user && (
            <button
              type="button"
              onClick={() => {
                setShowMobileActions(false);
                setShowAccount(true);
              }}
              className="col-span-2 flex items-center justify-center gap-2 p-2.5 rounded-xl border border-zinc-800 bg-zinc-950/60 text-zinc-200 cursor-pointer"
            >
              <User className="w-3.5 h-3.5 text-indigo-400" /> 账号与安全 ({auth.user.username})
            </button>
          )}
        </div>
      </dialog>

      {/* Top-Layer Toast Notification (renders above native <dialog> modals) */}
      <div
        ref={toastRef}
        {...({ popover: 'manual' } as any)}
        role="status"
        style={{ inset: 'auto 1rem 1rem auto', margin: 0 }}
        className={`fixed bottom-4 right-4 z-50 max-w-md rounded-xl border px-3.5 py-2.5 text-xs font-medium shadow-2xl ${
          !toast
            ? 'hidden'
            : toast.level === 'error'
              ? 'bg-rose-950/95 border-rose-500/50 text-rose-100'
              : toast.level === 'success'
                ? 'bg-emerald-950/95 border-emerald-500/50 text-emerald-100'
                : 'bg-zinc-900/95 border-zinc-700 text-zinc-100'
        }`}
      >
        {toast?.msg}
      </div>
    </div>
  );
}

function StatusPill({ track }: { track: Track }) {
  switch (track.status) {
    case 'queued':
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-medium bg-zinc-800 text-zinc-300 truncate max-w-full">
          排队中
        </span>
      );
    case 'running':
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-medium bg-indigo-500/20 text-indigo-200 border border-indigo-500/30 truncate max-w-full">
          <Loader2 className="w-2.5 h-2.5 animate-spin shrink-0" />
          <span className="truncate">{track.stage_text || '刮削中'}</span>
        </span>
      );
    case 'staged':
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-medium bg-emerald-500/15 text-emerald-300 border border-emerald-500/30 truncate max-w-full">
          <CheckCircle2 className="w-2.5 h-2.5 shrink-0" />
          <span className="truncate">已暂存 {track.confidence ? `${track.confidence}%` : ''}</span>
        </span>
      );
    case 'review':
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-medium bg-amber-500/15 text-amber-300 border border-amber-500/30 truncate max-w-full">
          <AlertTriangle className="w-2.5 h-2.5 shrink-0" />
          <span className="truncate">待审核 {track.confidence ? `${track.confidence}%` : ''}</span>
        </span>
      );
    case 'failed':
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-medium bg-rose-500/15 text-rose-300 border border-rose-500/30 truncate max-w-full">
          <XCircle className="w-2.5 h-2.5 shrink-0" />
          <span className="truncate">{track.last_error_code || '失败'}</span>
        </span>
      );
    case 'committed':
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-medium bg-zinc-800/80 text-emerald-400 truncate max-w-full">
          ✓ 已落盘
        </span>
      );
    default:
      return (
        <span className="inline-flex items-center px-2 py-0.5 rounded-full text-[10px] text-zinc-500">
          未处理
        </span>
      );
  }
}

export default App;
