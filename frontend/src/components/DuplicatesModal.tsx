import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  CopyCheck,
  Disc3,
  Loader2,
  Play,
  RefreshCw,
  Search,
  Sparkles,
  Square,
  Trash2,
  X,
} from 'lucide-react';
import { api, formatBytes, formatDuration } from '../api';
import type { DuplicateGroup, DuplicateSummary, Track } from '../types';

type TypeFilter = 'all' | 'exact' | 'metadata' | 'filename';

const EMPTY_SUMMARY: DuplicateSummary = {
  group_count: 0,
  total_tracks: 0,
  redundant_count: 0,
  reclaimable_bytes: 0,
  exact_groups: 0,
  metadata_groups: 0,
  filename_groups: 0,
};

export function DuplicatesModal({
  open,
  commitBusy = false,
  onClose,
  onDeleted,
  onNotify,
}: {
  open: boolean;
  commitBusy?: boolean;
  onClose: () => void;
  onDeleted: (deletedIds: string[]) => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const dlgRef = useRef<HTMLDialogElement | null>(null);
  const audioRef = useRef<HTMLAudioElement | null>(null);

  const [loading, setLoading] = useState(false);
  const [groups, setGroups] = useState<DuplicateGroup[]>([]);
  const [summary, setSummary] = useState<DuplicateSummary>(EMPTY_SUMMARY);
  const [typeFilter, setTypeFilter] = useState<TypeFilter>('all');
  const [query, setQuery] = useState('');
  const [ignoreDuration, setIgnoreDuration] = useState(false);

  const [selectedToDelete, setSelectedToDelete] = useState<Set<string>>(new Set());
  const [deleteFile, setDeleteFile] = useState(true);
  const [deleteSidecar, setDeleteSidecar] = useState(true);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [playingId, setPlayingId] = useState<string | null>(null);

  const stopPreview = useCallback(() => {
    if (audioRef.current) {
      audioRef.current.pause();
      audioRef.current.removeAttribute('src');
    }
    setPlayingId(null);
  }, []);

  useEffect(() => {
    const dlg = dlgRef.current;
    if (!dlg) return;
    if (open && !dlg.open) {
      dlg.showModal();
    } else if (!open && dlg.open) {
      stopPreview();
      dlg.close();
    }
  }, [open, stopPreview]);

  const scan = useCallback(
    async (ignoreDur: boolean) => {
      setLoading(true);
      setConfirmDelete(false);
      stopPreview();
      try {
        const res = await api.detectDuplicates(ignoreDur);
        setGroups(res.groups || []);
        setSummary(res.summary || EMPTY_SUMMARY);
        setSelectedToDelete(new Set());
      } catch (err: any) {
        onNotify(err.message || '检测重复文件失败', 'error');
      } finally {
        setLoading(false);
      }
    },
    [onNotify, stopPreview]
  );

  useEffect(() => {
    if (open) {
      scan(ignoreDuration);
    }
  }, [open, ignoreDuration, scan]);

  useEffect(() => {
    return () => stopPreview();
  }, [stopPreview]);

  const filteredGroups = useMemo(() => {
    const q = query.trim().toLowerCase();
    return groups.filter((g) => {
      if (typeFilter !== 'all' && g.match_type !== typeFilter) return false;
      if (!q) return true;
      if (g.title.toLowerCase().includes(q)) return true;
      return g.tracks.some(
        (t) =>
          t.file_name.toLowerCase().includes(q) ||
          t.dir_name.toLowerCase().includes(q) ||
          t.artist.toLowerCase().includes(q) ||
          t.album.toLowerCase().includes(q)
      );
    });
  }, [groups, typeFilter, query]);

  const trackById = useMemo(() => {
    const map = new Map<string, Track>();
    for (const g of groups) {
      for (const t of g.tracks) {
        map.set(t.id, t);
      }
    }
    return map;
  }, [groups]);

  const selectedBytes = useMemo(() => {
    let sum = 0;
    selectedToDelete.forEach((id) => {
      const t = trackById.get(id);
      if (t) sum += t.file_size || 0;
    });
    return sum;
  }, [selectedToDelete, trackById]);

  const allSelectedGroupsCount = useMemo(() => {
    let cnt = 0;
    for (const g of groups) {
      if (g.tracks.length > 0 && g.tracks.every((t) => selectedToDelete.has(t.id))) {
        cnt++;
      }
    }
    return cnt;
  }, [groups, selectedToDelete]);

  const toggleTrack = (id: string) => {
    setConfirmDelete(false);
    setSelectedToDelete((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const selectRedundantInGroups = (targetGroups: DuplicateGroup[]) => {
    setConfirmDelete(false);
    setSelectedToDelete((prev) => {
      const next = new Set(prev);
      for (const g of targetGroups) {
        for (const t of g.tracks) {
          if (t.id === g.recommended_keep_id) {
            next.delete(t.id);
          } else {
            next.add(t.id);
          }
        }
      }
      return next;
    });
  };

  const clearGroupSelection = (g: DuplicateGroup) => {
    setConfirmDelete(false);
    setSelectedToDelete((prev) => {
      const next = new Set(prev);
      for (const t of g.tracks) next.delete(t.id);
      return next;
    });
  };

  const togglePreview = (trackId: string) => {
    const audio = audioRef.current;
    if (!audio) return;
    if (playingId === trackId) {
      stopPreview();
      return;
    }
    audio.src = `/api/tracks/${encodeURIComponent(trackId)}/audio`;
    audio.play().catch(() => {});
    setPlayingId(trackId);
  };

  const handleBatchDelete = async () => {
    if (selectedToDelete.size === 0) return;
    setDeleting(true);
    stopPreview();
    try {
      const ids = Array.from(selectedToDelete);
      const res = await api.deleteTracks({
        track_ids: ids,
        delete_file: deleteFile,
        delete_sidecar_lrc: deleteSidecar,
        cleanup_empty_dirs: deleteSidecar,
      });
      if (res.failures && res.failures.length > 0) {
        onNotify(
          `已清理 ${res.deleted_count} 首重复曲目，另有 ${res.failures.length} 首失败：${res.failures[0].file}`,
          'error'
        );
      } else if (deleteFile) {
        onNotify(
          `✓ 已彻底删除 ${res.deleted_files} 个重复音频文件（释放 ${formatBytes(selectedBytes) || '0 B'}${
            res.removed_dirs > 0 ? `，清理 ${res.removed_dirs} 个空目录` : ''
          }）`,
          'success'
        );
      } else {
        onNotify(`已从曲库索引移除 ${res.deleted_count} 首重复曲目（磁盘原文件已保留）`, 'info');
      }
      const failedSet = new Set((res.failures || []).map((f) => f.track_id));
      onDeleted(ids.filter((id) => !failedSet.has(id)));
      setConfirmDelete(false);
      await scan(ignoreDuration);
    } catch (err: any) {
      onNotify(err.message || '批量删除重复文件失败', 'error');
    } finally {
      setDeleting(false);
    }
  };

  const matchBadgeStyle = (type: DuplicateGroup['match_type']) => {
    switch (type) {
      case 'exact':
        return 'bg-rose-500/15 text-rose-300 border-rose-500/35';
      case 'metadata':
        return 'bg-amber-500/15 text-amber-300 border-amber-500/35';
      default:
        return 'bg-indigo-500/15 text-indigo-300 border-indigo-500/35';
    }
  };

  return (
    <dialog
      ref={dlgRef}
      onClose={(e) => {
        e.currentTarget.returnValue = '';
        stopPreview();
        onClose();
      }}
      aria-labelledby="duplicates-modal-title"
      className="m-auto w-full max-w-[calc(100vw-1rem)] sm:max-w-4xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl overflow-hidden"
    >
      <audio
        ref={audioRef}
        onEnded={() => setPlayingId(null)}
        onError={() => setPlayingId(null)}
        className="hidden"
      />

      {/* Modal Header */}
      <div className="px-5 py-3.5 border-b border-zinc-800 flex items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="w-8 h-8 rounded-xl bg-indigo-500/15 border border-indigo-500/30 flex items-center justify-center shrink-0">
            <CopyCheck className="w-4 h-4 text-indigo-400" />
          </div>
          <div className="min-w-0">
            <h1 id="duplicates-modal-title" className="text-sm font-semibold truncate">
              重复文件检测与清理工作台
            </h1>
            <p className="text-[11px] text-zinc-400 truncate">
              自动按内容哈希、同歌同艺人、相似文件名分组，并优先推荐保留无损/高码率/含封面版本
            </p>
          </div>
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          <button
            type="button"
            disabled={loading}
            onClick={() => scan(ignoreDuration)}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-700 bg-zinc-950/60 hover:bg-zinc-800 text-zinc-300 disabled:opacity-40 cursor-pointer"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
            <span className="hidden sm:inline">重新检测</span>
          </button>
          <form method="dialog">
            <button
              type="submit"
              aria-label="关闭"
              className="p-1.5 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer"
            >
              <X className="w-4 h-4" />
            </button>
          </form>
        </div>
      </div>

      {/* Summary + Filter + One-Click Smart Select Bar */}
      <div className="px-5 py-3 border-b border-zinc-800/90 bg-zinc-950/50 space-y-2.5 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          {/* Category Filter Pills */}
          <div className="flex flex-wrap items-center gap-1.5">
            {(
              [
                { id: 'all' as TypeFilter, label: '全部重复', count: summary.group_count },
                { id: 'exact' as TypeFilter, label: '内容完全相同', count: summary.exact_groups },
                { id: 'metadata' as TypeFilter, label: '同歌不同音质', count: summary.metadata_groups },
                { id: 'filename' as TypeFilter, label: '相似文件名', count: summary.filename_groups },
              ] as const
            ).map((tab) => {
              const active = typeFilter === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  onClick={() => setTypeFilter(tab.id)}
                  className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11px] font-medium border transition cursor-pointer ${
                    active
                      ? 'border-indigo-500 bg-indigo-500/20 text-indigo-200'
                      : 'border-zinc-800 bg-zinc-900/70 text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  <span>{tab.label}</span>
                  <span className="tabular-nums text-[10px] px-1.5 rounded-full bg-zinc-800 text-zinc-300">
                    {tab.count}
                  </span>
                </button>
              );
            })}
          </div>

          {/* Search + Ignore Duration Toggle */}
          <div className="flex items-center gap-2 flex-1 sm:flex-initial justify-end">
            <label className="inline-flex items-center gap-1.5 text-[11px] text-zinc-400 cursor-pointer shrink-0">
              <input
                type="checkbox"
                checked={ignoreDuration}
                onChange={(e) => setIgnoreDuration(e.target.checked)}
                className="accent-indigo-500"
              />
              <span>忽略时长差异</span>
            </label>
            <div className="relative w-44 sm:w-52">
              <Search className="w-3.5 h-3.5 text-zinc-500 absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="筛选歌名/歌手/目录..."
                className="w-full rounded-lg border border-zinc-800 bg-zinc-900 pl-7 pr-2.5 py-1 text-[11px] text-zinc-100 placeholder:text-zinc-500 focus:outline-none focus:border-indigo-500"
              />
            </div>
          </div>
        </div>

        {/* One-Click Smart Selection Helpers */}
        {summary.group_count > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-zinc-800/70">
            <div className="text-[11px] text-zinc-400">
              共发现 <span className="text-zinc-100 font-semibold tabular-nums">{summary.group_count}</span> 组重复 · 多余{' '}
              <span className="text-amber-300 font-semibold tabular-nums">{summary.redundant_count}</span> 首 · 预计可释放{' '}
              <span className="text-emerald-300 font-semibold tabular-nums">
                {formatBytes(summary.reclaimable_bytes) || '0 B'}
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() => selectRedundantInGroups(filteredGroups)}
                disabled={filteredGroups.length === 0}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-[11px] font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white cursor-pointer"
                title="自动保留每组推荐的最佳音质副本，仅勾选其余冗余副本待删除"
              >
                <Sparkles className="w-3 h-3" /> 一键勾选全部冗余（保留最佳）
              </button>
              {summary.exact_groups > 0 && (
                <button
                  type="button"
                  onClick={() => selectRedundantInGroups(groups.filter((g) => g.match_type === 'exact'))}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-[11px] font-medium border border-rose-500/35 bg-rose-500/10 hover:bg-rose-500/20 text-rose-300 cursor-pointer"
                  title="仅勾选二进制内容 100% 完全相同的多余副本"
                >
                  仅选完全相同冗余 ({summary.exact_groups} 组)
                </button>
              )}
              {selectedToDelete.size > 0 && (
                <button
                  type="button"
                  onClick={() => {
                    setConfirmDelete(false);
                    setSelectedToDelete(new Set());
                  }}
                  className="px-2 py-1 rounded-lg text-[11px] border border-zinc-700 text-zinc-400 hover:text-zinc-100 hover:bg-zinc-800 cursor-pointer"
                >
                  清空勾选
                </button>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Main Groups List */}
      <div className="p-4 max-h-[55vh] overflow-y-auto space-y-3 bg-zinc-950/30">
        {loading ? (
          <div className="py-16 flex flex-col items-center justify-center gap-2 text-xs text-zinc-400">
            <Loader2 className="w-6 h-6 animate-spin text-indigo-400" />
            <span>正在扫描曲库并比对内容哈希与元数据...</span>
          </div>
        ) : filteredGroups.length === 0 ? (
          <div className="py-16 flex flex-col items-center justify-center text-center gap-2">
            <CheckCircle2 className="w-10 h-10 text-emerald-400" />
            <div className="text-sm font-medium text-zinc-200">
              {summary.group_count === 0 ? '太棒了，当前曲库未发现重复文件！' : '当前筛选条件下没有匹配的重复分组'}
            </div>
            <p className="text-xs text-zinc-500 max-w-sm">
              {summary.group_count === 0
                ? '如果怀疑存在不同时长（例如录音室版 vs 现场版）的同名曲目，可勾选上方「忽略时长差异」再次扫描。'
                : '可以切换上方分类标签或清空搜索关键词查看全部结果。'}
            </p>
          </div>
        ) : (
          filteredGroups.map((g) => {
            const allCheckedInGroup = g.tracks.length > 0 && g.tracks.every((t) => selectedToDelete.has(t.id));
            const checkedInGroup = g.tracks.filter((t) => selectedToDelete.has(t.id)).length;
            return (
              <div
                key={g.id}
                className={`rounded-xl border overflow-hidden transition ${
                  allCheckedInGroup
                    ? 'border-amber-500/60 bg-amber-500/5'
                    : 'border-zinc-800 bg-zinc-900/70'
                }`}
              >
                {/* Group Header */}
                <div className="px-3.5 py-2.5 border-b border-zinc-800/80 bg-zinc-950/50 flex flex-wrap items-center justify-between gap-2 text-xs">
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`px-2 py-0.5 rounded-full text-[10px] font-medium border shrink-0 ${matchBadgeStyle(
                        g.match_type
                      )}`}
                    >
                      {g.match_label}
                    </span>
                    <span className="font-semibold text-zinc-100 truncate">{g.title}</span>
                    <span className="text-[11px] text-zinc-500 tabular-nums shrink-0">
                      {g.tracks.length} 个副本 · 可释放 {formatBytes(g.reclaimable_bytes) || '0 B'}
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0 text-[11px]">
                    <button
                      type="button"
                      onClick={() => selectRedundantInGroups([g])}
                      className="px-2 py-0.5 rounded-md border border-zinc-700 bg-zinc-900 hover:bg-indigo-500/15 hover:text-indigo-300 hover:border-indigo-500/40 text-zinc-300 cursor-pointer"
                    >
                      只选冗余
                    </button>
                    {checkedInGroup > 0 && (
                      <button
                        type="button"
                        onClick={() => clearGroupSelection(g)}
                        className="px-2 py-0.5 rounded-md border border-zinc-800 text-zinc-400 hover:text-zinc-200 cursor-pointer"
                      >
                        取消本组
                      </button>
                    )}
                  </div>
                </div>

                {allCheckedInGroup && (
                  <div className="px-3.5 py-1.5 bg-amber-500/15 border-b border-amber-500/30 flex items-center gap-1.5 text-[11px] text-amber-200">
                    <AlertTriangle className="w-3.5 h-3.5 text-amber-400 shrink-0" />
                    <span>注意：该组所有 {g.tracks.length} 个副本均已勾选删除，执行后将不保留任何文件！</span>
                  </div>
                )}

                {/* Track Rows inside Group */}
                <div className="divide-y divide-zinc-800/60">
                  {g.tracks.map((t) => {
                    const isKeep = t.id === g.recommended_keep_id;
                    const isChecked = selectedToDelete.has(t.id);
                    const isPlaying = playingId === t.id;
                    return (
                      <div
                        key={t.id}
                        onClick={() => toggleTrack(t.id)}
                        className={`px-3.5 py-2.5 flex items-center gap-3 cursor-pointer transition ${
                          isChecked
                            ? 'bg-rose-500/10 hover:bg-rose-500/15'
                            : isKeep
                              ? 'bg-emerald-500/5 hover:bg-emerald-500/10'
                              : 'hover:bg-zinc-800/40'
                        }`}
                      >
                        <input
                          type="checkbox"
                          checked={isChecked}
                          onClick={(e) => e.stopPropagation()}
                          onChange={() => toggleTrack(t.id)}
                          aria-label={`勾选删除 ${t.file_name}`}
                          className="accent-rose-500 shrink-0"
                        />

                        {/* Cover Thumbnail + Inline Play Button */}
                        <div className="relative w-9 h-9 rounded-md bg-zinc-950 border border-zinc-800 overflow-hidden shrink-0 flex items-center justify-center">
                          {t.has_cover ? (
                            <img
                              src={`/api/tracks/${encodeURIComponent(t.id)}/cover?v=${t.mod_time}`}
                              alt=""
                              loading="lazy"
                              className="w-full h-full object-cover"
                            />
                          ) : (
                            <Disc3 className="w-4 h-4 text-zinc-700" />
                          )}
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              togglePreview(t.id);
                            }}
                            title={isPlaying ? '停止试听' : '点击试听对比音质'}
                            className={`absolute inset-0 flex items-center justify-center transition cursor-pointer ${
                              isPlaying ? 'bg-indigo-600/80 opacity-100' : 'bg-black/50 opacity-0 hover:opacity-100'
                            }`}
                          >
                            {isPlaying ? (
                              <Square className="w-3.5 h-3.5 text-white fill-current" />
                            ) : (
                              <Play className="w-3.5 h-3.5 text-white fill-current" />
                            )}
                          </button>
                        </div>

                        {/* File & Metadata Comparison */}
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-1.5 text-xs">
                            <span
                              className={`font-medium truncate max-w-full ${
                                isChecked ? 'line-through text-rose-300' : 'text-zinc-100'
                              }`}
                            >
                              {t.file_name}
                            </span>
                            {isKeep && (
                              <span
                                className="inline-flex items-center gap-1 px-1.5 py-0.2 rounded-md text-[10px] font-medium bg-emerald-500/15 text-emerald-300 border border-emerald-500/35 shrink-0"
                                title={g.keep_reason}
                              >
                                ★ 推荐保留 · {g.keep_reason}
                              </span>
                            )}
                            {isChecked && (
                              <span className="px-1.5 py-0.2 rounded-md text-[10px] font-medium bg-rose-500/20 text-rose-300 shrink-0">
                                待删除
                              </span>
                            )}
                          </div>

                          <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-zinc-400">
                            <span className="font-mono text-[10px] px-1.5 py-0.2 rounded bg-zinc-800 text-zinc-200 uppercase">
                              {t.format || 'AUDIO'}
                            </span>
                            {t.bitrate > 0 && <span className="tabular-nums">{t.bitrate} kbps</span>}
                            <span className="tabular-nums">{formatDuration(t.duration_ms)}</span>
                            <span className="tabular-nums text-zinc-300">{formatBytes(t.file_size)}</span>
                            <span>
                              {t.has_cover
                                ? `封面 ${t.cover_width || '?'}×${t.cover_height || '?'}`
                                : '无封面'}
                            </span>
                            <span>{t.has_lyrics ? '有歌词' : '无歌词'}</span>
                            {t.album && <span className="truncate max-w-48">《{t.album}》</span>}
                          </div>

                          <div className="text-[10px] font-mono text-zinc-500 truncate" title={t.file_path}>
                            目录：{t.dir_name}
                          </div>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            );
          })
        )}
      </div>

      {/* Bottom Sticky Batch Delete Action Bar */}
      <div className="px-5 py-3 border-t border-zinc-800 bg-zinc-900 flex flex-wrap items-center justify-between gap-3 text-xs">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-3 text-[11px]">
            <label className="inline-flex items-center gap-1.5 text-zinc-200 cursor-pointer">
              <input
                type="checkbox"
                checked={deleteFile}
                onChange={(e) => {
                  setDeleteFile(e.target.checked);
                  setConfirmDelete(false);
                }}
                className="accent-rose-500"
              />
              <span>彻底删除磁盘文件</span>
            </label>
            {deleteFile && (
              <label className="inline-flex items-center gap-1.5 text-zinc-400 cursor-pointer">
                <input
                  type="checkbox"
                  checked={deleteSidecar}
                  onChange={(e) => setDeleteSidecar(e.target.checked)}
                  className="accent-rose-500"
                />
                <span>同步删 .lrc 并清理空目录</span>
              </label>
            )}
          </div>
          <div className="text-[11px] text-zinc-400 tabular-nums">
            {selectedToDelete.size > 0 ? (
              <>
                已勾选待删 <span className="text-rose-300 font-semibold">{selectedToDelete.size}</span> 首 · 预计释放{' '}
                <span className="text-emerald-300 font-semibold">{formatBytes(selectedBytes) || '0 B'}</span>
                {allSelectedGroupsCount > 0 && (
                  <span className="text-amber-300 ml-2">（⚠ {allSelectedGroupsCount} 组未保留任何副本）</span>
                )}
              </>
            ) : (
              '点击「一键勾选全部冗余」或手动勾选要删除的副本'
            )}
          </div>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          {confirmDelete ? (
            <>
              <button
                type="button"
                disabled={deleting}
                onClick={() => setConfirmDelete(false)}
                className="px-3 py-1.5 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={deleting || commitBusy}
                onClick={handleBatchDelete}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-rose-600 hover:bg-rose-500 disabled:opacity-40 text-white font-semibold cursor-pointer"
              >
                {deleting ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Trash2 className="w-3.5 h-3.5" />}
                {deleting
                  ? '正在删除...'
                  : deleteFile
                    ? `确认彻底删除 ${selectedToDelete.size} 首`
                    : `确认移出索引 ${selectedToDelete.size} 首`}
              </button>
            </>
          ) : (
            <button
              type="button"
              disabled={selectedToDelete.size === 0 || deleting || commitBusy}
              onClick={() => setConfirmDelete(true)}
              className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-rose-600 hover:bg-rose-500 disabled:opacity-35 text-white font-medium cursor-pointer"
            >
              <Trash2 className="w-3.5 h-3.5" />
              批量删除勾选 ({selectedToDelete.size})
            </button>
          )}
        </div>
      </div>
    </dialog>
  );
}
