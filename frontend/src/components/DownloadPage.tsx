import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Clock,
  Download,
  FolderOpen,
  HardDrive,
  Info,
  ListMusic,
  Loader2,
  Music2,
  Pause,
  Play,
  Puzzle,
  RefreshCw,
  RotateCcw,
  Search,
  Sparkles,
  X,
  XCircle,
} from 'lucide-react';
import { api, formatBytes } from '../api';
import { ProviderManager } from './ProviderManager';
import type {
  DownloadCandidate,
  DownloadImport,
  DownloadImportItem,
  DownloadJob,
  DownloadJobItem,
  DownloadProviderDescriptor,
  LibraryRoot,
} from '../types';

const TEMPLATE_PRESETS = [
  { label: '歌手 / 专辑 / 歌名', tpl: '{album_artist}/{album}/{title}' },
  { label: '歌手 / 专辑 / 曲号 - 歌名', tpl: '{album_artist}/{album}/{track} - {title}' },
  { label: '歌手 / 年份 - 专辑 / 曲号 - 歌名', tpl: '{album_artist}/{year} - {album}/{track} - {title}' },
  { label: '歌手 / 歌名', tpl: '{artist}/{title}' },
];

const IMPORT_STATUS_META: Record<string, { label: string; className: string }> = {
  pending: { label: '等待解析', className: 'bg-zinc-800 text-zinc-300 border-zinc-700' },
  resolving: { label: '解析中', className: 'bg-indigo-500/15 text-indigo-300 border-indigo-500/30' },
  resolved: { label: '已确认', className: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30' },
  ambiguous: { label: '待选择', className: 'bg-amber-500/15 text-amber-300 border-amber-500/30' },
  not_found: { label: '未找到', className: 'bg-rose-500/15 text-rose-300 border-rose-500/30' },
  failed: { label: '解析失败', className: 'bg-rose-500/15 text-rose-300 border-rose-500/30' },
};

const JOB_STATUS_META: Record<string, { label: string; className: string }> = {
  queued: { label: '排队中', className: 'bg-zinc-800 text-zinc-300 border-zinc-700' },
  running: { label: '下载中', className: 'bg-indigo-500/15 text-indigo-300 border-indigo-500/30' },
  paused: { label: '已暂停', className: 'bg-amber-500/15 text-amber-300 border-amber-500/30' },
  completed: { label: '已结束', className: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30' },
  cancelled: { label: '已取消', className: 'bg-zinc-800 text-zinc-400 border-zinc-700' },
};

const JOB_ITEM_STATUS_META: Record<string, { label: string; className: string }> = {
  queued: { label: '排队中', className: 'bg-zinc-800 text-zinc-300 border-zinc-700' },
  running: { label: '处理中', className: 'bg-indigo-500/15 text-indigo-300 border-indigo-500/30' },
  done: { label: '已归档', className: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30' },
  needs_review: { label: '待归档', className: 'bg-amber-500/15 text-amber-300 border-amber-500/30' },
  failed: { label: '失败', className: 'bg-rose-500/15 text-rose-300 border-rose-500/30' },
  skipped: { label: '冲突跳过', className: 'bg-amber-500/15 text-amber-300 border-amber-500/30' },
  cancelled: { label: '已取消', className: 'bg-zinc-800 text-zinc-400 border-zinc-700' },
};

const DOWNLOAD_ERROR_LABELS: Record<string, string> = {
  RATE_LIMITED: '上游访问限流',
  UPSTREAM_BUSY: '上游服务器繁忙',
  UPSTREAM_OVERLOADED: '上游过载熔断',
  DOWNLOAD_EXPIRED: '下载链接已失效',
  DOWNLOAD_RATE_LIMITED: '音频服务器限流',
  UNSUPPORTED_FORMAT: '音频格式不支持',
  SIZE_LIMIT: '文件超过体积限制',
  TARGET_CONFLICT: '目标位置已有同名文件',
  METADATA_INCOMPLETE: '元数据不足',
  COMMIT_FAILED: '自动归档失败',
  ARCHIVE_FAILED: '归档失败',
  ROOT_UNAVAILABLE: '目标曲库根目录不可用',
  DOWNLOAD_FAILED: '下载失败',
  IO_ERROR: '磁盘读写错误',
};

function errorLabel(code?: string): string {
  if (!code) return '';
  return DOWNLOAD_ERROR_LABELS[code] || code;
}

function splitPreview(text: string, mode: 'auto' | 'lines'): string[] {
  const normalized = text.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  const parts = mode === 'lines' ? normalized.split('\n') : normalized.split(/[\n,，;；、]/);
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of parts) {
    const name = part.trim().replace(/\s+/g, ' ');
    if (!name) continue;
    const key = name.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(name);
  }
  return out;
}

function formatTime(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false });
}

function candidatesDiffer(a: DownloadCandidate | null | undefined, b: DownloadCandidate): boolean {
  if (!a) return true;
  return a.remote_id !== b.remote_id || a.source !== b.source;
}

export function DownloadPage({ onBack }: { onBack: () => void }) {
  const [providers, setProviders] = useState<DownloadProviderDescriptor[]>([]);
  const [downloadDir, setDownloadDir] = useState('');
  const [selectedProviderId, setSelectedProviderId] = useState('');
  const [showProviderManager, setShowProviderManager] = useState(false);
  const [roots, setRoots] = useState<LibraryRoot[]>([]);
  const [loading, setLoading] = useState(true);

  const [source, setSource] = useState('');
  const [quality, setQuality] = useState('');
  const [rootId, setRootId] = useState(() => {
    try {
      return localStorage.getItem('tagflow-download-root') || '';
    } catch {
      return '';
    }
  });
  const [template, setTemplate] = useState('{album_artist}/{album}/{title}');
  const [conflictPolicy, setConflictPolicy] = useState<'skip' | 'rename'>('rename');
  const [fetchCover, setFetchCover] = useState(true);
  const [fetchLyrics, setFetchLyrics] = useState(true);
  const [autoArchive, setAutoArchive] = useState(true);

  const [splitMode, setSplitMode] = useState<'auto' | 'lines'>('auto');
  const [text, setText] = useState('');
  const [parsing, setParsing] = useState(false);
  const [starting, setStarting] = useState(false);

  const [activeImport, setActiveImport] = useState<DownloadImport | null>(null);
  const [importHistory, setImportHistory] = useState<DownloadImport[]>([]);
  const [selectedItems, setSelectedItems] = useState<Set<string>>(new Set());
  const [showCandidates, setShowCandidates] = useState<Record<string, boolean>>({});
  const [editKeywords, setEditKeywords] = useState<Record<string, string>>({});
  const [busyItem, setBusyItem] = useState<string | null>(null);

  const [jobs, setJobs] = useState<DownloadJob[]>([]);
  const [activeJob, setActiveJob] = useState<DownloadJob | null>(null);
  const [jobBusy, setJobBusy] = useState<string | null>(null);

  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const autoSelectedRef = useRef<Set<string>>(new Set());

  const provider = providers.find((p) => p.id === selectedProviderId) || providers[0] || null;
  const sourceOptions = provider?.sources || [];
  const qualityOptions = provider?.qualities || [];
  const importProvider = activeImport ? providers.find((p) => p.id === activeImport.provider_id) || null : null;
  const currentSourceName =
    (importProvider?.sources || sourceOptions).find((s) => s.key === (activeImport?.source || source))?.name ||
    activeImport?.source ||
    source;
  const previewNames = useMemo(() => splitPreview(text, splitMode), [text, splitMode]);
  const importItems = activeImport?.items || [];
  const readySelected = importItems.filter((it) => Boolean(it.selected_candidate) && selectedItems.has(it.id));
  const importResolving = activeImport?.status === 'resolving';
  const jobLive = Boolean(activeJob && ['queued', 'running', 'paused'].includes(activeJob.status));
  const jobNeedsPolling = Boolean(
    activeJob &&
      (['queued', 'running', 'paused'].includes(activeJob.status) ||
        (activeJob.status === 'cancelled' &&
          (activeJob.items || []).some((it) => it.status === 'running' || it.status === 'queued')))
  );

  const applyImport = useCallback((imp: DownloadImport, resetAuto = false) => {
    const items = imp.items || [];
    if (resetAuto) {
      const auto = new Set<string>();
      const selected = new Set<string>();
      for (const it of items) {
        if (it.selected_candidate) {
          auto.add(it.id);
          selected.add(it.id);
        }
      }
      autoSelectedRef.current = auto;
      setSelectedItems(selected);
    } else {
      const auto = autoSelectedRef.current;
      const addIds = new Set<string>();
      for (const it of items) {
        if (it.selected_candidate) {
          if (!auto.has(it.id)) {
            auto.add(it.id);
            addIds.add(it.id);
          }
        } else {
          auto.delete(it.id);
        }
      }
      setSelectedItems((prev) => {
        const next = new Set(prev);
        for (const it of items) {
          if (!it.selected_candidate) next.delete(it.id);
          else if (addIds.has(it.id)) next.add(it.id);
        }
        return next;
      });
    }
    setActiveImport(imp);
  }, []);

  const refreshJobs = useCallback(async () => {
    const res = await api.listDownloadJobs(10);
    setJobs(res.jobs || []);
  }, []);

  const refreshProviders = useCallback(async () => {
    const res = await api.downloadProviders();
    setProviders(res.providers || []);
    setDownloadDir(res.download_dir || '');
  }, []);

  useEffect(() => {
    if (providers.length === 0) {
      setSelectedProviderId('');
      return;
    }
    if (!providers.some((p) => p.id === selectedProviderId)) {
      const p = providers[0];
      setSelectedProviderId(p.id);
    }
  }, [providers, selectedProviderId]);

  useEffect(() => {
    if (!provider) return;
    if (!provider.sources.some((s) => s.key === source)) {
      setSource(provider.sources[0]?.key || '');
    }
    if (!provider.qualities.some((q) => q.id === quality)) {
      setQuality(provider.default_quality || provider.qualities[0]?.id || '');
    }
  }, [provider, source, quality]);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const [providerRes, rootsRes, importsRes, jobsRes] = await Promise.all([
          api.downloadProviders(),
          api.listRoots(),
          api.listDownloadImports(12),
          api.listDownloadJobs(12),
        ]);
        if (cancelled) return;
        const ps = providerRes.providers || [];
        setProviders(ps);
        setDownloadDir(providerRes.download_dir || '');
        const rs = rootsRes.roots || [];
        setRoots(rs);
        setRootId((prev) => {
          if (rs.some((r) => r.id === prev)) return prev;
          try {
            const stored = localStorage.getItem('tagflow-download-root') || '';
            if (rs.some((r) => r.id === stored)) return stored;
          } catch {
            // ignore storage failures
          }
          return rs[0]?.id || '';
        });
        setImportHistory(importsRes.imports || []);
        setJobs(jobsRes.jobs || []);
        if (importsRes.imports?.[0]) {
          try {
            const imp = await api.getDownloadImport(importsRes.imports[0].id);
            if (!cancelled) {
              applyImport(imp, true);
              setShowCandidates({});
              setEditKeywords({});
            }
          } catch {
            // a summary-only history list is still usable
          }
        }
        if (jobsRes.jobs?.[0]) {
          try {
            const job = await api.getDownloadJob(jobsRes.jobs[0].id);
            if (!cancelled) setActiveJob(job);
          } catch {
            // ignore detail load failure; list remains
          }
        }
      } catch (err: any) {
        if (!cancelled) setError(err.message || '加载下载页失败');
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [applyImport]);

  useEffect(() => {
    if (rootId) {
      try {
        localStorage.setItem('tagflow-download-root', rootId);
      } catch {
        // ignore storage failures
      }
    }
  }, [rootId]);

  // Poll the active import while its background name resolution is running.
  useEffect(() => {
    if (!activeImport || activeImport.status !== 'resolving') return;
    const importId = activeImport.id;
    let cancelled = false;
    const timer = window.setInterval(async () => {
      try {
        const imp = await api.getDownloadImport(importId);
        if (cancelled) return;
        applyImport(imp, false);
        setImportHistory((prev) => [imp, ...prev.filter((x) => x.id !== imp.id)].slice(0, 12));
      } catch (err: any) {
        if (!cancelled) setError(err.message || '刷新解析进度失败');
      }
    }, 1000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [activeImport?.id, activeImport?.status, applyImport]);

  // Poll the active download job for live progress.
  useEffect(() => {
    if (!activeJob || !jobNeedsPolling) return;
    const jobId = activeJob.id;
    let cancelled = false;
    const timer = window.setInterval(async () => {
      try {
        const job = await api.getDownloadJob(jobId);
        if (cancelled) return;
        setActiveJob(job);
        setJobs((prev) => {
          const exists = prev.some((j) => j.id === job.id);
          const next = exists ? prev.map((j) => (j.id === job.id ? job : j)) : [job, ...prev];
          return next.slice(0, 12);
        });
      } catch (err: any) {
        if (!cancelled) setError(err.message || '刷新下载进度失败');
      }
    }, 1000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [activeJob?.id, activeJob?.status, jobNeedsPolling]);

  const handleProviderChange = (id: string) => {
    const p = providers.find((item) => item.id === id);
    setSelectedProviderId(id);
    if (p) {
      setSource(p.sources[0]?.key || '');
      setQuality(p.default_quality || p.qualities[0]?.id || '');
    }
  };

  const handleParse = async () => {
    if (!provider) {
      setError('还没有可用的下载源');
      return;
    }
    if (previewNames.length === 0) {
      setError('请先输入至少一个歌名');
      return;
    }
    if (previewNames.length > 100) {
      setError(`一次最多解析 100 个歌名（当前 ${previewNames.length} 个），请分批输入`);
      return;
    }
    setParsing(true);
    setError('');
    setNotice('');
    try {
      const imp = await api.createDownloadImport({
        provider_id: provider.id,
        source,
        text,
        split_mode: splitMode,
      });
      autoSelectedRef.current = new Set();
      setSelectedItems(new Set());
      setShowCandidates({});
      setEditKeywords({});
      setActiveImport(imp);
      setImportHistory((prev) => [imp, ...prev.filter((x) => x.id !== imp.id)].slice(0, 12));
      setNotice(`已提交 ${imp.total} 个歌名，正在后台逐首搜索；进度会自动刷新`);
    } catch (err: any) {
      setError(err.message || '创建解析任务失败');
    } finally {
      setParsing(false);
    }
  };

  const handleLoadHistoryImport = async (id: string) => {
    if (!id || id === activeImport?.id) return;
    try {
      setError('');
      const imp = await api.getDownloadImport(id);
      applyImport(imp, true);
      setShowCandidates({});
      setEditKeywords({});
      setNotice('');
    } catch (err: any) {
      setError(err.message || '加载解析批次失败');
    }
  };

  const handleLoadJob = async (id: string) => {
    if (!id || id === activeJob?.id) return;
    try {
      setError('');
      const job = await api.getDownloadJob(id);
      setActiveJob(job);
    } catch (err: any) {
      setError(err.message || '加载下载任务失败');
    }
  };

  const toggleItem = (item: DownloadImportItem) => {
    if (!item.selected_candidate) return;
    setSelectedItems((prev) => {
      const next = new Set(prev);
      if (next.has(item.id)) next.delete(item.id);
      else next.add(item.id);
      return next;
    });
  };

  const handleSelectCandidate = async (item: DownloadImportItem, index: number) => {
    if (!activeImport || busyItem) return;
    setBusyItem(item.id);
    setError('');
    try {
      const updated = await api.selectDownloadCandidate(activeImport.id, item.id, index);
      applyImport(updated, false);
      setShowCandidates((prev) => ({ ...prev, [item.id]: false }));
    } catch (err: any) {
      setError(err.message || '选择候选曲目失败');
    } finally {
      setBusyItem(null);
    }
  };

  const handleRetryItem = async (item: DownloadImportItem) => {
    if (!activeImport || busyItem) return;
    const keyword = (editKeywords[item.id] ?? item.keyword).trim();
    if (!keyword) {
      setError('搜索关键字不能为空');
      return;
    }
    setBusyItem(item.id);
    setError('');
    try {
      const updated = await api.retryDownloadImportItem(activeImport.id, item.id, keyword);
      setEditKeywords((prev) => {
        const next = { ...prev };
        delete next[item.id];
        return next;
      });
      applyImport(updated, false);
    } catch (err: any) {
      setError(err.message || '重新搜索失败');
    } finally {
      setBusyItem(null);
    }
  };

  const handleStartDownload = async () => {
    if (!activeImport) return;
    if (!rootId) {
      setError('请选择目标曲库根目录；如果还没有根目录，请先返回曲库添加目录');
      return;
    }
    if (readySelected.length === 0) {
      setError('请至少选择一个已确认曲目');
      return;
    }
    if (!template.trim()) {
      setError('归档模板不能为空');
      return;
    }
    setStarting(true);
    setError('');
    setNotice('');
    try {
      const job = await api.createDownloadJob({
        import_id: activeImport.id,
        item_ids: readySelected.map((it) => it.id),
        root_id: rootId,
        template: template.trim(),
        quality,
        conflict_policy: conflictPolicy,
        fetch_cover: fetchCover,
        fetch_lyrics: fetchLyrics,
        auto_archive: autoArchive,
      });
      setActiveJob(job);
      setJobs((prev) => [job, ...prev.filter((j) => j.id !== job.id)].slice(0, 12));
      setNotice(`已创建下载任务（${job.total} 首），将按上游限流依次处理`);
    } catch (err: any) {
      setError(err.message || '创建下载任务失败');
    } finally {
      setStarting(false);
    }
  };

  const handleJobAction = async (action: 'pause' | 'resume' | 'cancel' | 'retry') => {
    if (!activeJob || jobBusy) return;
    if (action === 'cancel') {
      const ok = window.confirm('取消后未开始的曲目将不再下载，已下载的文件会保留在下载目录或曲库中。确定取消？');
      if (!ok) return;
    }
    setJobBusy(action);
    setError('');
    setNotice('');
    try {
      let job: DownloadJob;
      if (action === 'pause') job = await api.pauseDownloadJob(activeJob.id);
      else if (action === 'resume') job = await api.resumeDownloadJob(activeJob.id);
      else if (action === 'cancel') job = await api.cancelDownloadJob(activeJob.id);
      else job = await api.retryFailedDownloadItems(activeJob.id);
      setActiveJob(job);
      setJobs((prev) => prev.map((j) => (j.id === job.id ? job : j)));
      if (action === 'pause') setNotice('暂停将在当前曲目处理完成后生效');
      if (action === 'retry') setNotice('已重新排队失败项');
    } catch (err: any) {
      setError(err.message || '更新下载任务失败');
    } finally {
      setJobBusy(null);
    }
  };

  const handleArchiveJobItem = async (jobId: string, item: DownloadJobItem) => {
    if (jobBusy) return;
    setJobBusy(`archive:${item.id}`);
    setError('');
    setNotice('');
    try {
      const job = await api.archiveDownloadJobItem(
        jobId,
        item.id,
        item.error_code === 'TARGET_CONFLICT' ? 'rename' : undefined
      );
      setActiveJob(job);
      setJobs((prev) => prev.map((j) => (j.id === job.id ? job : j)));
      setNotice(item.error_code === 'TARGET_CONFLICT' ? '已自动编号并归档到曲库' : '已归档到曲库');
    } catch (err: any) {
      setError(err.message || '归档到曲库失败');
      try {
        setActiveJob(await api.getDownloadJob(jobId));
      } catch {
        // keep the old detail if refresh fails
      }
    } finally {
      setJobBusy(null);
    }
  };

  if (loading) {
    return (
      <div className="min-h-screen bg-zinc-950 text-zinc-400 flex items-center justify-center gap-2 text-xs">
        <Loader2 className="w-4 h-4 animate-spin text-indigo-400" /> 正在加载下载工作台...
      </div>
    );
  }

  const jobProcessed = activeJob
    ? activeJob.done_count + activeJob.failed_count + activeJob.skipped_count + activeJob.review_count
    : 0;
  const jobPercent = activeJob && activeJob.total > 0 ? Math.min(100, Math.round((jobProcessed / activeJob.total) * 100)) : 0;

  const renderImportItem = (item: DownloadImportItem) => {
    const meta = IMPORT_STATUS_META[item.status] || IMPORT_STATUS_META.pending;
    const selected = item.selected_candidate || null;
    const expanded = showCandidates[item.id] ?? item.status === 'ambiguous';
    const keywordValue = editKeywords[item.id] ?? item.keyword;
    const canRetry = item.status === 'not_found' || item.status === 'failed';
    const checked = Boolean(selected) && selectedItems.has(item.id);
    return (
      <div key={item.id} className="rounded-xl border border-zinc-800 bg-zinc-950/50 p-3 space-y-2">
        <div className="flex items-start gap-2.5">
          <input
            type="checkbox"
            aria-label={`选择 ${item.keyword}`}
            checked={checked}
            disabled={!selected || importResolving}
            onChange={() => toggleItem(item)}
            className="mt-1 w-3.5 h-3.5 accent-indigo-500 disabled:opacity-30 cursor-pointer disabled:cursor-not-allowed"
          />
          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[11px] text-zinc-500 tabular-nums w-5">{item.ordinal + 1}.</span>
              <span className="text-xs font-medium text-zinc-100 break-all">{item.keyword}</span>
              <span className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full border text-[10px] ${meta.className}`}>
                {item.status === 'resolving' && <Loader2 className="w-2.5 h-2.5 animate-spin" />}
                {meta.label}
              </span>
            </div>
            {selected ? (
              <div className="pl-7 space-y-1">
                <div className="text-xs text-zinc-200">
                  {selected.title}
                  <span className="text-zinc-500"> · {selected.artists?.join(' / ') || '未知歌手'}</span>
                  {selected.album ? <span className="text-zinc-500"> · 《{selected.album}》</span> : null}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {selected.note ? (
                    <span className={`text-[10px] ${(selected.score || 0) >= 90 ? 'text-emerald-400' : 'text-amber-400'}`}>
                      {selected.note}{selected.score ? ` (${selected.score})` : ''}
                    </span>
                  ) : null}
                  {item.candidates.length > 1 && item.status === 'resolved' && (
                    <button
                      type="button"
                      onClick={() => setShowCandidates((prev) => ({ ...prev, [item.id]: !expanded }))}
                      className="inline-flex items-center gap-1 text-[10px] text-indigo-300 hover:text-indigo-200 cursor-pointer"
                    >
                      {expanded ? <ChevronUp className="w-3 h-3" /> : <ChevronDown className="w-3 h-3" />}
                      更换候选（{item.candidates.length}）
                    </button>
                  )}
                </div>
              </div>
            ) : null}
            {item.status === 'ambiguous' && !selected ? (
              <div className="pl-7 text-[11px] text-amber-300/90">
                发现多个可能版本，系统没有自动选择，请在下方确认正确曲目。
              </div>
            ) : null}
            {item.status === 'not_found' && (
              <div className="pl-7 text-[11px] text-zinc-400">没有找到足够可信的曲目，可以补充歌手等关键字后重新搜索。</div>
            )}
            {item.status === 'failed' && (
              <div className="pl-7 text-[11px] text-rose-300">
                {errorLabel(item.error_code)}：{item.error_message || '搜索失败'}
              </div>
            )}
            {(expanded || item.status === 'ambiguous') && item.candidates.length > 0 && (
              <div className="pl-7 pt-1 space-y-1.5">
                {item.candidates.map((cand, idx) => {
                  const isSelected = selected ? !candidatesDiffer(selected, cand) : false;
                  return (
                    <button
                      type="button"
                      key={`${cand.source}-${cand.remote_id}-${idx}`}
                      disabled={busyItem === item.id || importResolving}
                      onClick={() => handleSelectCandidate(item, idx)}
                      className={`w-full text-left rounded-lg border px-2.5 py-2 transition cursor-pointer disabled:opacity-50 ${
                        isSelected
                          ? 'border-indigo-500/60 bg-indigo-500/15'
                          : 'border-zinc-800 bg-zinc-900/70 hover:border-zinc-600 hover:bg-zinc-800/60'
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <div className="text-[11px] font-medium text-zinc-100 break-all">
                            {cand.title}
                            <span className="font-normal text-zinc-400"> · {cand.artists?.join(' / ') || '未知歌手'}</span>
                          </div>
                          <div className="text-[10px] text-zinc-500 truncate">
                            {cand.album || '未知专辑'}
                          </div>
                        </div>
                        <span className="text-[10px] text-zinc-400 tabular-nums shrink-0">
                          {cand.score != null ? `${cand.score} 分` : ''}
                        </span>
                      </div>
                      {cand.note ? <div className="text-[10px] text-zinc-500 mt-0.5">{cand.note}</div> : null}
                    </button>
                  );
                })}
              </div>
            )}
            {canRetry && (
              <div className="pl-7 flex flex-wrap items-center gap-1.5 pt-1">
                <input
                  type="text"
                  value={keywordValue}
                  onChange={(e) => setEditKeywords((prev) => ({ ...prev, [item.id]: e.target.value }))}
                  placeholder="歌名 歌手"
                  className="min-w-0 flex-1 max-w-xs rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-[11px] text-zinc-100 placeholder:text-zinc-600 focus:outline-none focus:border-indigo-500"
                />
                <button
                  type="button"
                  disabled={busyItem === item.id || importResolving}
                  onClick={() => handleRetryItem(item)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-zinc-700 bg-zinc-800/80 hover:bg-zinc-700 disabled:opacity-40 text-[11px] text-zinc-200 cursor-pointer"
                >
                  {busyItem === item.id ? <Loader2 className="w-3 h-3 animate-spin" /> : <RefreshCw className="w-3 h-3" />}
                  重新搜索
                </button>
              </div>
            )}
          </div>
        </div>
      </div>
    );
  };

  const renderJobItem = (item: DownloadJobItem) => {
    const meta = JOB_ITEM_STATUS_META[item.status] || JOB_ITEM_STATUS_META.queued;
    const isRunning = item.status === 'running';
    const canArchive =
      Boolean(item.download_path) &&
      ['needs_review', 'failed', 'skipped'].includes(item.status) &&
      activeJob?.status === 'completed';
    return (
      <div key={item.id} className="rounded-xl border border-zinc-800 bg-zinc-950/50 p-3 space-y-2">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="text-xs font-medium text-zinc-100 break-all">
              {item.ordinal + 1}. {item.title}
              <span className="font-normal text-zinc-500"> · {item.artists?.join(' / ') || '未知歌手'}</span>
            </div>
            <div className="text-[11px] text-zinc-500 break-all">
              {item.album || '未知专辑'} · 请求音质 {item.quality}
              {item.actual_bitrate ? ` · 实际 ${item.actual_bitrate}K` : ''}
            </div>
          </div>
          <div className="flex flex-col items-end gap-1.5 shrink-0">
            <span className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full border text-[10px] ${meta.className}`}>
              {isRunning && <Loader2 className="w-2.5 h-2.5 animate-spin" />}
              {meta.label}
            </span>
            {canArchive && activeJob && (
              <button
                type="button"
                disabled={jobBusy !== null}
                onClick={() => handleArchiveJobItem(activeJob.id, item)}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border border-emerald-500/40 bg-emerald-500/15 hover:bg-emerald-500/25 disabled:opacity-40 text-[10px] text-emerald-200 cursor-pointer"
              >
                {jobBusy === `archive:${item.id}` ? <Loader2 className="w-3 h-3 animate-spin" /> : <FolderOpen className="w-3 h-3" />}
                {item.error_code === 'TARGET_CONFLICT' ? '自动编号并归档' : '归档到曲库'}
              </button>
            )}
          </div>
        </div>
        <div className="space-y-1">
          <div className="flex items-center justify-between text-[11px] text-zinc-400">
            <span>{item.stage || meta.label}</span>
            <span className="tabular-nums">
              {isRunning ? `${item.progress || 0}%` : ''}
              {isRunning && item.bytes_downloaded > 0
                ? ` · ${formatBytes(item.bytes_downloaded)}${item.bytes_total > 0 ? ` / ${formatBytes(item.bytes_total)}` : ''}`
                : ''}
            </span>
          </div>
          {isRunning && (
            <div className="w-full h-1.5 rounded-full bg-zinc-800 overflow-hidden">
              <div className="h-full bg-indigo-500 transition-all duration-300" style={{ width: `${Math.max(2, item.progress || 0)}%` }} />
            </div>
          )}
        </div>
        {item.status === 'failed' && (
          <div className="text-[11px] text-rose-300 break-words">
            {errorLabel(item.error_code)}：{item.error_message || '处理失败'}
          </div>
        )}
        {item.warning && (
          <div className="flex items-start gap-1 text-[11px] text-amber-300/90 break-words">
            <AlertTriangle className="w-3 h-3 mt-0.5 shrink-0" /> {item.warning}
          </div>
        )}
        {item.target_path && (
          <div className="text-[10px] font-mono text-zinc-500 break-all">
            {item.status === 'done' ? '归档路径：' : '当前位置：'}
            {item.target_path}
          </div>
        )}
        {item.status === 'skipped' && (
          <div className="text-[11px] text-amber-300/90">
            文件已完整保存在下载目录，没有写入曲库。可点击「自动编号并归档」避免覆盖已有同名文件，或回到曲库调整后重新下载。
          </div>
        )}
        {item.status === 'needs_review' && (
          <div className="text-[11px] text-zinc-400">
            文件已下载并写入标签，仍保留在下载目录。可直接点击「归档到曲库」按模板移入所选曲库根目录；元数据不足的条目需要重新匹配。
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="min-h-screen bg-zinc-950 text-zinc-100">
      <header className="sticky top-0 z-20 border-b border-zinc-800 bg-zinc-900/90 backdrop-blur">
        <div className="mx-auto max-w-7xl px-4 sm:px-6 py-3 flex items-center justify-between gap-3">
          <div className="flex items-center gap-3 min-w-0">
            <button
              type="button"
              onClick={onBack}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-zinc-700 bg-zinc-800/70 hover:bg-zinc-700 text-xs text-zinc-200 shrink-0 cursor-pointer"
            >
              <ArrowLeft className="w-3.5 h-3.5" /> 返回曲库
            </button>
            <div className="w-8 h-8 rounded-xl bg-indigo-600 text-white flex items-center justify-center shrink-0 shadow">
              <Download className="w-4 h-4" />
            </div>
            <div className="leading-tight min-w-0">
              <h1 className="text-sm font-semibold tracking-tight">音乐下载</h1>
              <p className="text-[11px] text-zinc-400 truncate">歌名列表 · 批量解析 · 下载目录隔离 · 自动归档</p>
            </div>
          </div>
          <div className="flex items-center gap-2 text-[11px] text-zinc-400 shrink-0">
            <div className="hidden lg:flex items-center gap-2">
              <span className="px-2 py-1 rounded-full border border-zinc-800 bg-zinc-950/60">
                <FolderOpen className="w-3 h-3 inline mr-1" /> 曲库目录 {roots.length}
              </span>
              {provider ? (
                <span className="px-2 py-1 rounded-full border border-zinc-800 bg-zinc-950/60">
                  <Sparkles className="w-3 h-3 inline mr-1 text-indigo-400" /> {provider.name}
                </span>
              ) : null}
            </div>
            <button
              type="button"
              onClick={() => setShowProviderManager(true)}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-indigo-500/40 bg-indigo-500/10 hover:bg-indigo-500/20 text-xs text-indigo-200 cursor-pointer"
              title="上传 Provider 包、管理下载源实例"
            >
              <Puzzle className="w-3.5 h-3.5" /> 下载源管理
            </button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-7xl px-4 sm:px-6 py-5 space-y-5">
        {error && (
          <div role="alert" className="flex items-start gap-2 rounded-xl border border-rose-500/40 bg-rose-500/10 px-4 py-3 text-xs text-rose-200">
            <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5" />
            <span className="flex-1 break-words">{error}</span>
            <button type="button" onClick={() => setError('')} aria-label="关闭错误提示" className="text-rose-300/80 hover:text-rose-100 cursor-pointer">
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        )}
        {notice && (
          <div className="flex items-start gap-2 rounded-xl border border-indigo-500/35 bg-indigo-500/10 px-4 py-3 text-xs text-indigo-200">
            <Info className="w-4 h-4 shrink-0 mt-0.5" />
            <span className="flex-1 break-words">{notice}</span>
            <button type="button" onClick={() => setNotice('')} aria-label="关闭提示" className="text-indigo-300/80 hover:text-indigo-100 cursor-pointer">
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        )}

        {!provider ? (
          <div className="rounded-2xl border border-dashed border-zinc-700 p-10 text-center space-y-3">
            <Puzzle className="w-8 h-8 mx-auto text-zinc-600" />
            <div className="text-sm font-medium text-zinc-200">还没有可用的下载源</div>
            <p className="text-xs text-zinc-400 max-w-xl mx-auto leading-relaxed">
              当前版本不预装任何 Provider。请先点击右上角「下载源管理」，上传 Provider 包（ZIP），再创建、配置并启用一个实例。
            </p>
            <button
              type="button"
              onClick={() => setShowProviderManager(true)}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white text-xs cursor-pointer"
            >
              <Puzzle className="w-3.5 h-3.5" /> 打开下载源管理
            </button>
          </div>
        ) : (
          <>
            <section className="rounded-2xl border border-zinc-800 bg-zinc-900/80 p-4 sm:p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h2 className="text-sm font-semibold flex items-center gap-2">
                    <span className="w-5 h-5 rounded-md bg-indigo-600 text-white text-[11px] flex items-center justify-center">1</span>
                    粘贴歌名列表
                  </h2>
                  <p className="text-[11px] text-zinc-400 mt-1">
                    系统会逐首搜索并给出候选；高置信度且无版本冲突的曲目会自动选中，其他曲目由你确认。
                  </p>
                </div>
                <div className="flex items-center gap-1.5 text-[11px] text-zinc-500">
                  <Clock className="w-3.5 h-3.5" /> 上游限流：{provider.rate_rules.map((r) => `${r.window_seconds} 秒 ${r.limit} 次`).join('，') || '由下载源控制'}
                </div>
              </div>

              <textarea
                value={text}
                onChange={(e) => setText(e.target.value)}
                rows={4}
                placeholder={'天黑黑,我不难过,世界末日\n也可以一行一个歌名；歌名含逗号时请使用“仅按换行”'}
                className="w-full rounded-xl border border-zinc-700 bg-zinc-950 px-3 py-2.5 text-xs leading-relaxed text-zinc-100 placeholder:text-zinc-600 focus:outline-none focus:border-indigo-500 resize-y"
              />

              <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-[11px]">
                <span className="text-zinc-400">分隔方式</span>
                <label className="inline-flex items-center gap-1.5 text-zinc-300 cursor-pointer">
                  <input type="radio" checked={splitMode === 'auto'} onChange={() => setSplitMode('auto')} className="accent-indigo-500" />
                  智能分隔（逗号 / 分号 / 换行）
                </label>
                <label className="inline-flex items-center gap-1.5 text-zinc-300 cursor-pointer">
                  <input type="radio" checked={splitMode === 'lines'} onChange={() => setSplitMode('lines')} className="accent-indigo-500" />
                  仅按换行（歌名可含逗号）
                </label>
              </div>

              {previewNames.length > 0 && (
                <div className="rounded-xl border border-zinc-800 bg-zinc-950/60 p-3 space-y-2">
                  <div className="flex items-center justify-between text-[11px] text-zinc-400">
                    <span>拆分预览 <strong className="text-zinc-200">{previewNames.length}</strong> 首（已去空项和重复项）</span>
                    <span>一次最多 100 首</span>
                  </div>
                  <div className="flex flex-wrap gap-1.5 max-h-24 overflow-y-auto">
                    {previewNames.map((name, i) => (
                      <span key={`${name}-${i}`} className="px-2 py-0.5 rounded-full border border-zinc-700 bg-zinc-900 text-[11px] text-zinc-300">
                        {name}
                      </span>
                    ))}
                  </div>
                </div>
              )}

              <div className="flex flex-wrap items-end gap-3">
                <label className="space-y-1.5 text-[11px] text-zinc-400">
                  <span>下载源</span>
                  <select
                    value={provider.id}
                    onChange={(e) => handleProviderChange(e.target.value)}
                    className="block rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500 min-w-36 max-w-56"
                  >
                    {providers.map((p) => (
                      <option key={p.id} value={p.id}>{p.name}</option>
                    ))}
                  </select>
                </label>
                <label className="space-y-1.5 text-[11px] text-zinc-400">
                  <span>音乐源</span>
                  <select
                    value={source}
                    onChange={(e) => setSource(e.target.value)}
                    className="block rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500 min-w-36"
                  >
                    {sourceOptions.map((s) => (
                      <option key={s.key} value={s.key}>{s.name}</option>
                    ))}
                  </select>
                </label>
                <button
                  type="button"
                  onClick={handleParse}
                  disabled={parsing || previewNames.length === 0 || activeImport?.status === 'resolving'}
                  className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white cursor-pointer"
                >
                  {parsing ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Search className="w-3.5 h-3.5" />}
                  解析歌名{previewNames.length > 0 ? `（${previewNames.length}）` : ''}
                </button>
                {importHistory.length > 0 && (
                  <label className="space-y-1.5 text-[11px] text-zinc-400 ml-auto">
                    <span>最近解析</span>
                    <select
                      value={activeImport?.id || ''}
                      onChange={(e) => handleLoadHistoryImport(e.target.value)}
                      disabled={importResolving}
                      className="block rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500 max-w-64"
                    >
                      <option value="">选择历史批次</option>
                      {importHistory.map((h) => (
                        <option key={h.id} value={h.id}>
                          {formatTime(h.created_at)} · {h.total} 首 · {providers.find((p) => p.id === h.provider_id)?.name || h.provider_id.slice(0, 8)} / {h.source}
                        </option>
                      ))}
                    </select>
                  </label>
                )}
              </div>
              <p className="text-[10px] text-zinc-500 flex items-start gap-1.5">
                <Info className="w-3 h-3 mt-0.5 shrink-0" />
                解析会逐首调用上游搜索接口，并与其他下载请求共享限额，批量较大时需要排队。解析只创建候选，不会自动下载未确认的曲目。
              </p>
            </section>

            {activeImport && (
              <section className="rounded-2xl border border-zinc-800 bg-zinc-900/80 p-4 sm:p-5 space-y-4">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div>
                    <h2 className="text-sm font-semibold flex items-center gap-2">
                      <span className="w-5 h-5 rounded-md bg-indigo-600 text-white text-[11px] flex items-center justify-center">2</span>
                      确认解析结果
                    </h2>
                    <p className="text-[11px] text-zinc-400 mt-1">
                      来源：{currentSourceName} · 批次 {activeImport.id.slice(0, 8)} · 原始输入 {activeImport.total} 首
                    </p>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 text-[10px]">
                    {activeImport.status === 'resolving' && (
                      <span className="inline-flex items-center gap-1 px-2 py-1 rounded-full bg-indigo-500/15 text-indigo-300 border border-indigo-500/30">
                        <Loader2 className="w-3 h-3 animate-spin" /> 正在解析，当前已完成 {activeImport.resolved_count + activeImport.ambiguous_count + activeImport.not_found_count + activeImport.failed_count}/{activeImport.total}
                      </span>
                    )}
                    <span className="px-2 py-1 rounded-full bg-emerald-500/10 text-emerald-300 border border-emerald-500/25">已确认 {activeImport.resolved_count}</span>
                    <span className="px-2 py-1 rounded-full bg-amber-500/10 text-amber-300 border border-amber-500/25">待选择 {activeImport.ambiguous_count}</span>
                    <span className="px-2 py-1 rounded-full bg-rose-500/10 text-rose-300 border border-rose-500/25">未找到 {activeImport.not_found_count}</span>
                    {activeImport.failed_count > 0 && (
                      <span className="px-2 py-1 rounded-full bg-rose-500/10 text-rose-300 border border-rose-500/25">失败 {activeImport.failed_count}</span>
                    )}
                  </div>
                </div>

                <div className="space-y-2 max-h-[560px] overflow-y-auto pr-1">
                  {importItems.map(renderImportItem)}
                </div>

                {importItems.length === 0 && (
                  <div className="rounded-xl border border-dashed border-zinc-700 p-6 text-center text-xs text-zinc-500">暂无解析条目</div>
                )}

                <div className="border-t border-zinc-800 pt-4 space-y-4">
                  <div className="flex items-center justify-between gap-2">
                    <h3 className="text-xs font-semibold text-zinc-200">下载与归档设置</h3>
                    <span className="text-[11px] text-zinc-500">已勾选 {readySelected.length} 首</span>
                  </div>
                  <div className="rounded-xl border border-zinc-800 bg-zinc-950/50 px-3 py-2.5 text-[11px] text-zinc-400 space-y-1">
                    <div className="flex items-start gap-1.5">
                      <HardDrive className="w-3.5 h-3.5 mt-0.5 text-indigo-400 shrink-0" />
                      <span className="break-all">
                        下载工作目录：
                        <code className="text-zinc-200">{downloadDir || '在曲库设置中配置（默认位于数据目录 downloads 子目录）'}</code>
                      </span>
                    </div>
                    <div className="text-[10px] text-zinc-500 pl-5">
                      该目录必须独立于所有曲库根目录；下载中、标签写入和待归档文件都不会进入音乐目录，可在曲库「设置」中修改。
                    </div>
                  </div>

                  {roots.length === 0 && (
                    <div className="rounded-xl border border-amber-500/35 bg-amber-500/10 px-3 py-2.5 text-[11px] text-amber-200">
                      还没有曲库根目录。请先返回曲库，在「目录」中添加并扫描音乐根目录，再回来下载。
                    </div>
                  )}

                  <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
                    <label className="space-y-1.5 text-[11px] text-zinc-400">
                      <span>目标曲库根目录</span>
                      <select
                        value={rootId}
                        onChange={(e) => setRootId(e.target.value)}
                        className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500"
                      >
                        {roots.length === 0 && <option value="">请先添加曲库根目录</option>}
                        {roots.map((r) => (
                          <option key={r.id} value={r.id}>{r.name} · {r.path}</option>
                        ))}
                      </select>
                    </label>
                    <label className="space-y-1.5 text-[11px] text-zinc-400">
                      <span>请求音质</span>
                      <select
                        value={quality}
                        onChange={(e) => setQuality(e.target.value)}
                        className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500"
                      >
                        {qualityOptions.map((q) => (
                          <option key={q.id} value={q.id}>{q.label}</option>
                        ))}
                      </select>
                    </label>
                    <label className="space-y-1.5 text-[11px] text-zinc-400">
                      <span>同名冲突处理</span>
                      <select
                        value={conflictPolicy}
                        onChange={(e) => setConflictPolicy(e.target.value as 'skip' | 'rename')}
                        className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500"
                      >
                        <option value="rename">自动编号（不覆盖）</option>
                        <option value="skip">跳过并留在下载目录</option>
                      </select>
                    </label>
                    <label className="space-y-1.5 text-[11px] text-zinc-400">
                      <span>归档模板（相对于根目录）</span>
                      <input
                        type="text"
                        value={template}
                        onChange={(e) => setTemplate(e.target.value)}
                        className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-xs text-zinc-100 font-mono focus:outline-none focus:border-indigo-500"
                        placeholder="{album_artist}/{album}/{title}"
                      />
                    </label>
                  </div>

                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="text-[10px] text-zinc-500 mr-1">模板预设</span>
                    {TEMPLATE_PRESETS.map((p) => (
                      <button
                        type="button"
                        key={p.tpl}
                        onClick={() => setTemplate(p.tpl)}
                        className={`px-2 py-1 rounded-lg border text-[10px] cursor-pointer transition ${
                          template === p.tpl
                            ? 'border-indigo-500/50 bg-indigo-500/15 text-indigo-200'
                            : 'border-zinc-800 bg-zinc-950/60 text-zinc-400 hover:border-zinc-600 hover:text-zinc-200'
                        }`}
                      >
                        {p.label}
                      </button>
                    ))}
                  </div>

                  <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-[11px] text-zinc-300">
                    <label className="inline-flex items-center gap-1.5 cursor-pointer">
                      <input type="checkbox" checked={fetchLyrics} onChange={(e) => setFetchLyrics(e.target.checked)} className="accent-indigo-500" />
                      获取并写入歌词
                    </label>
                    <label className="inline-flex items-center gap-1.5 cursor-pointer">
                      <input type="checkbox" checked={fetchCover} onChange={(e) => setFetchCover(e.target.checked)} className="accent-indigo-500" />
                      获取并嵌入封面
                    </label>
                    <label className="inline-flex items-center gap-1.5 cursor-pointer">
                      <input type="checkbox" checked={autoArchive} onChange={(e) => setAutoArchive(e.target.checked)} className="accent-indigo-500" />
                      下载后自动归档
                    </label>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-zinc-800 bg-zinc-950/50 px-3 py-3">
                    <p className="text-[11px] text-zinc-400 leading-relaxed max-w-3xl">
                      文件先校验并写入独立下载工作目录；只有开启自动归档且元数据完整时，才会按模板移入所选曲库根目录。
                      {autoArchive
                        ? ' 若归档因冲突或元数据不足失败，文件会保留在下载目录，可在下方任务条目中手动归档。'
                        : ' 当前已关闭自动归档：下载完成后只保留在下载目录，任务条目中会出现「归档到曲库」按钮。'}
                      同名文件不会被覆盖。
                    </p>
                    <button
                      type="button"
                      onClick={handleStartDownload}
                      disabled={starting || importResolving || readySelected.length === 0 || !rootId || !template.trim()}
                      className="inline-flex items-center gap-1.5 px-4 py-2.5 rounded-lg text-xs font-medium bg-emerald-600 hover:bg-emerald-500 disabled:opacity-40 text-white cursor-pointer shrink-0"
                    >
                      {starting ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Download className="w-3.5 h-3.5" />}
                      开始下载（{readySelected.length}）
                    </button>
                  </div>
                  <p className="text-[10px] text-zinc-500">
                    提示：年份、音轨号、碟号可能未由搜索接口提供；模板缺少这些值时，对应片段会自动省略。自动归档要求至少有歌名和歌手。
                  </p>
                </div>
              </section>
            )}

          </>
        )}

            <section className="rounded-2xl border border-zinc-800 bg-zinc-900/80 p-4 sm:p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h2 className="text-sm font-semibold flex items-center gap-2">
                    <span className="w-5 h-5 rounded-md bg-indigo-600 text-white text-[11px] flex items-center justify-center">3</span>
                    下载任务
                  </h2>
                  <p className="text-[11px] text-zinc-400 mt-1">下载受上游限流控制，任务会自动排队；刷新或离开页面后后台仍会继续处理。</p>
                </div>
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await refreshJobs();
                      if (activeJob) setActiveJob(await api.getDownloadJob(activeJob.id));
                    } catch (err: any) {
                      setError(err.message || '刷新任务列表失败');
                    }
                  }}
                  className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-zinc-700 bg-zinc-800/70 hover:bg-zinc-700 text-[11px] text-zinc-200 cursor-pointer"
                >
                  <RefreshCw className="w-3 h-3" /> 刷新
                </button>
              </div>

              <div className="grid gap-4 lg:grid-cols-[250px_minmax(0,1fr)]">
                <div className="space-y-1.5 max-h-96 lg:max-h-[600px] overflow-y-auto pr-1">
                  {jobs.length === 0 && (
                    <div className="rounded-xl border border-dashed border-zinc-700 p-5 text-center text-[11px] text-zinc-500">
                      还没有下载任务
                    </div>
                  )}
                  {jobs.map((j) => {
                    const meta = JOB_STATUS_META[j.status] || JOB_STATUS_META.queued;
                    const selected = j.id === activeJob?.id;
                    return (
                      <button
                        type="button"
                        key={j.id}
                        onClick={() => handleLoadJob(j.id)}
                        className={`w-full text-left rounded-xl border px-3 py-2.5 transition cursor-pointer ${
                          selected
                            ? 'border-indigo-500/60 bg-indigo-500/10'
                            : 'border-zinc-800 bg-zinc-950/50 hover:border-zinc-600 hover:bg-zinc-800/40'
                        }`}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-[11px] font-medium text-zinc-100 truncate">{j.title}</span>
                          <span className={`text-[9px] px-1.5 py-0.5 rounded-full border shrink-0 ${meta.className}`}>{meta.label}</span>
                        </div>
                        <div className="text-[10px] text-zinc-500 mt-1 truncate">
                          {formatTime(j.created_at)} · 已归档 {j.done_count} / {j.total}
                        </div>
                      </button>
                    );
                  })}
                </div>

                <div className="min-w-0 space-y-3">
                  {!activeJob ? (
                    <div className="rounded-xl border border-dashed border-zinc-700 p-8 text-center text-xs text-zinc-500">
                      <ListMusic className="w-6 h-6 mx-auto mb-2 text-zinc-600" />
                      选择左侧任务查看下载明细
                    </div>
                  ) : (
                    <>
                      <div className="rounded-xl border border-zinc-800 bg-zinc-950/50 p-4 space-y-3">
                        <div className="flex flex-wrap items-start justify-between gap-2">
                          <div className="min-w-0">
                            <div className="text-xs font-semibold text-zinc-100">{activeJob.title}</div>
                            <div className="text-[10px] text-zinc-500 mt-0.5 font-mono break-all">
                              {activeJob.id} · {qualityOptions.find((q) => q.id === activeJob.quality)?.label || activeJob.quality}
                            </div>
                          </div>
                          <div className="flex flex-wrap items-center gap-1.5">
                            {(activeJob.status === 'queued' || activeJob.status === 'running') && (
                              <button
                                type="button"
                                disabled={jobBusy !== null}
                                onClick={() => handleJobAction('pause')}
                                title="当前曲目处理完成后暂停"
                                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-zinc-700 bg-zinc-800/80 hover:bg-zinc-700 disabled:opacity-40 text-[11px] text-zinc-200 cursor-pointer"
                              >
                                <Pause className="w-3 h-3" /> 暂停
                              </button>
                            )}
                            {activeJob.status === 'paused' && (
                              <button
                                type="button"
                                disabled={jobBusy !== null}
                                onClick={() => handleJobAction('resume')}
                                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-indigo-500/40 bg-indigo-500/15 hover:bg-indigo-500/25 disabled:opacity-40 text-[11px] text-indigo-200 cursor-pointer"
                              >
                                <Play className="w-3 h-3" /> 继续
                              </button>
                            )}
                            {['queued', 'running', 'paused'].includes(activeJob.status) && (
                              <button
                                type="button"
                                disabled={jobBusy !== null}
                                onClick={() => handleJobAction('cancel')}
                                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-zinc-700 hover:border-rose-500/40 hover:bg-rose-500/15 disabled:opacity-40 text-[11px] text-zinc-400 hover:text-rose-300 cursor-pointer"
                              >
                                <X className="w-3 h-3" /> 取消
                              </button>
                            )}
                            {activeJob.status === 'completed' && activeJob.failed_count > 0 && (
                              <button
                                type="button"
                                disabled={jobBusy !== null}
                                onClick={() => handleJobAction('retry')}
                                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-rose-500/40 bg-rose-500/15 hover:bg-rose-500/25 disabled:opacity-40 text-[11px] text-rose-200 cursor-pointer"
                              >
                                <RotateCcw className="w-3 h-3" /> 重试失败项（{activeJob.failed_count}）
                              </button>
                            )}
                          </div>
                        </div>
                        <div className="space-y-1.5">
                          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px]">
                            <span className="text-zinc-300">进度 <strong className="tabular-nums">{jobProcessed}/{activeJob.total}</strong>（{jobPercent}%）</span>
                            <span className="text-emerald-400">已归档 <strong>{activeJob.done_count}</strong></span>
                            <span className="text-amber-400">待人工处理 <strong>{activeJob.review_count}</strong></span>
                            <span className="text-amber-400">冲突跳过 <strong>{activeJob.skipped_count}</strong></span>
                            <span className="text-rose-400">失败 <strong>{activeJob.failed_count}</strong></span>
                            {activeJob.status === 'paused' && <span className="text-amber-300">已暂停</span>}
                          </div>
                          <div className="w-full h-2 rounded-full bg-zinc-800 overflow-hidden">
                            <div
                              className={`h-full transition-all duration-300 ${
                                activeJob.failed_count > 0 && !jobLive ? 'bg-amber-400' : activeJob.status === 'paused' ? 'bg-amber-400' : 'bg-indigo-500'
                              }`}
                              style={{ width: `${jobPercent}%` }}
                            />
                          </div>
                          <div className="text-[10px] text-zinc-500 break-all">
                            模板：<span className="font-mono">{activeJob.template}</span> · 冲突策略：{activeJob.conflict_policy === 'rename' ? '自动编号' : '跳过并留在下载目录'} · 自动归档：{activeJob.auto_archive ? '开启' : '关闭'} · 歌词：{activeJob.fetch_lyrics ? '获取' : '不获取'} · 封面：{activeJob.fetch_cover ? '获取' : '不获取'}
                          </div>
                        </div>
                        {activeJob.review_count > 0 && (
                          <div className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-[11px] text-amber-200">
                            <AlertTriangle className="w-3.5 h-3.5 mt-0.5 shrink-0" />
                            <span>
                              有 {activeJob.review_count} 首曲目已完成下载但保留在下载目录。请在下方任务条目中点击「归档到曲库」，或检查元数据后重新匹配。
                            </span>
                          </div>
                        )}
                      </div>

                      <div className="space-y-2">
                        {(activeJob.items || []).map(renderJobItem)}
                        {(activeJob.items || []).length === 0 && (
                          <div className="rounded-xl border border-dashed border-zinc-700 p-6 text-center text-[11px] text-zinc-500">任务没有条目</div>
                        )}
                      </div>
                    </>
                  )}
                </div>
              </div>
            </section>

        <p className="text-[10px] text-zinc-600 text-center pb-4 leading-relaxed">
          下载内容仅供个人合法使用，请遵守音乐源服务条款与著作权规定；不提供绕过付费、登录或 DRM 的能力。
        </p>
      </main>
      <ProviderManager
        open={showProviderManager}
        onClose={() => setShowProviderManager(false)}
        onChanged={() => {
          refreshProviders().catch((err: any) => setError(err.message || '刷新下载源失败'));
        }}
      />
    </div>
  );
}
