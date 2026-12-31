import { useEffect, useRef, useState } from 'react';
import { ChevronDown, ChevronRight, Copy, ExternalLink, FolderPlus, FolderX, History, KeyRound, LogOut, Monitor, Moon, Music, RefreshCw, Sparkles, Sun, Terminal, Trash2, Undo2, Upload, X } from 'lucide-react';
import { api, formatBytes } from '../api';
import type { ThemeMode } from '../theme';
import type { AppSettings, BlobCacheStats, CommitBatch, LibraryRoot, SystemCapabilities, Track } from '../types';

function useModalDialog(open: boolean, onClose: () => void) {
  const ref = useRef<HTMLDialogElement | null>(null);

  useEffect(() => {
    const dlg = ref.current;
    if (!dlg) return;
    if (open && !dlg.open) {
      dlg.showModal();
    } else if (!open && dlg.open) {
      dlg.close();
    }
  }, [open]);

  useEffect(() => {
    const dlg = ref.current;
    if (!dlg) return;
    const handleClose = () => {
      dlg.returnValue = '';
      onClose();
    };
    dlg.addEventListener('close', handleClose);
    return () => dlg.removeEventListener('close', handleClose);
  }, [onClose]);

  return ref;
}

export function LibraryModal({
  open,
  onClose,
  onChanged,
  onOpenEmptyDirs,
  onNotify,
}: {
  open: boolean;
  onClose: () => void;
  onChanged: () => void;
  onOpenEmptyDirs?: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const ref = useModalDialog(open, onClose);
  const [roots, setRoots] = useState<LibraryRoot[]>([]);
  const [dirPath, setDirPath] = useState('');
  const [dirName, setDirName] = useState('');
  const [busy, setBusy] = useState(false);

  const load = async () => {
    try {
      const r = await api.listRoots();
      setRoots(r.roots || []);
    } catch {
      // ignore
    }
  };

  useEffect(() => {
    if (open) load();
  }, [open]);

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!dirPath.trim()) return;
    setBusy(true);
    try {
      const res = await api.addRoot(dirPath.trim(), dirName.trim());
      setDirPath('');
      setDirName('');
      await load();
      onChanged();
      onNotify(`已扫描目录，新增 ${res.scan?.added ?? 0} 首、更新 ${res.scan?.updated ?? 0} 首`, 'success');
    } catch (err: any) {
      onNotify(err.message || '添加目录失败', 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleSeedDemo = async () => {
    setBusy(true);
    try {
      const res = await api.seedDemo();
      await load();
      onChanged();
      onNotify(`已生成并导入 ${res.scan?.scanned ?? 4} 首示例音频，可以直接勾选体验刮削与回滚`, 'success');
      onClose();
    } catch (err: any) {
      onNotify(err.message || '生成示例曲库失败', 'error');
    } finally {
      setBusy(false);
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="lib-modal-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between">
        <h1 id="lib-modal-title" className="text-sm font-semibold">
          曲库目录管理
        </h1>
        <form method="dialog">
          <button
            type="submit"
            aria-label="关闭"
            className="p-1 rounded-lg text-zinc-400 hover:text-zinc-100 hover:bg-zinc-800 cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <div className="p-5 space-y-5">
        <form onSubmit={handleAdd} className="space-y-2.5">
          <div className="text-xs text-zinc-400">
            输入本机或 NAS 容器挂载的音乐目录路径（如 <code className="text-zinc-200">D:\Music</code> 或{' '}
            <code className="text-zinc-200">/music</code>）
          </div>
          <div className="flex gap-2">
            <input
              type="text"
              autoFocus
              value={dirPath}
              onChange={(e) => setDirPath(e.target.value)}
              placeholder="例如 D:\Music\Inbox 或 /music"
              className="flex-1 rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500"
            />
            <input
              type="text"
              value={dirName}
              onChange={(e) => setDirName(e.target.value)}
              placeholder="别名 (可选)"
              className="w-32 rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500"
            />
            <button
              type="submit"
              disabled={busy || !dirPath.trim()}
              className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white cursor-pointer"
            >
              <FolderPlus className="w-3.5 h-3.5" /> 添加并扫描
            </button>
          </div>
        </form>

        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <div className="text-xs font-medium text-zinc-300">已挂载目录 ({roots.length})</div>
            {onOpenEmptyDirs && roots.length > 0 && (
              <button
                type="button"
                onClick={() => {
                  onClose();
                  onOpenEmptyDirs();
                }}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-amber-500/35 bg-amber-500/10 hover:bg-amber-500/20 text-[11px] text-amber-300 cursor-pointer"
              >
                <FolderX className="w-3.5 h-3.5" /> 清理空目录
              </button>
            )}
          </div>
          {roots.length === 0 ? (
            <div className="rounded-xl border border-dashed border-zinc-700 p-5 text-center space-y-3">
              <p className="text-xs text-zinc-400">尚未添加音乐目录。想先体验完整刮削/Diff/回滚链路？</p>
              <button
                type="button"
                disabled={busy}
                onClick={handleSeedDemo}
                className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg text-xs font-medium bg-indigo-500/20 border border-indigo-500/40 text-indigo-200 hover:bg-indigo-500/30 cursor-pointer"
              >
                <Sparkles className="w-3.5 h-3.5" /> 一键生成 4 首示例音频体验全流程
              </button>
            </div>
          ) : (
            <div className="divide-y divide-zinc-800 rounded-xl border border-zinc-800 overflow-hidden">
              {roots.map((r) => (
                <div key={r.id} className="px-3.5 py-2.5 flex items-center justify-between gap-2 bg-zinc-950/50">
                  <div className="min-w-0">
                    <div className="text-xs font-medium text-zinc-100 truncate">{r.name}</div>
                    <div className="text-[11px] font-mono text-zinc-500 truncate">{r.path}</div>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    <button
                      type="button"
                      disabled={busy}
                      onClick={async () => {
                        setBusy(true);
                        try {
                          await api.scanRoots(r.id);
                          onChanged();
                          onNotify(`已完成目录「${r.name}」增量扫描`, 'success');
                        } finally {
                          setBusy(false);
                        }
                      }}
                      className="p-1.5 rounded-lg border border-zinc-800 hover:bg-zinc-800 text-zinc-300 cursor-pointer"
                      title="增量重新扫描"
                    >
                      <RefreshCw className="w-3.5 h-3.5" />
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      onClick={async () => {
                        setBusy(true);
                        try {
                          await api.deleteRoot(r.id);
                          await load();
                          onChanged();
                          onNotify(`已移除目录索引「${r.name}」（不会删除磁盘音频文件）`);
                        } finally {
                          setBusy(false);
                        }
                      }}
                      className="p-1.5 rounded-lg border border-zinc-800 hover:bg-rose-500/20 text-zinc-400 hover:text-rose-300 cursor-pointer"
                      title="仅移除索引（不删文件）"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </dialog>
  );
}

export function BatchEditModal({
  open,
  onClose,
  selectedTracks,
  onDone,
  onNotify,
}: {
  open: boolean;
  onClose: () => void;
  selectedTracks: Track[];
  onDone: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const ref = useModalDialog(open, onClose);
  const [album, setAlbum] = useState('');
  const [albumArtist, setAlbumArtist] = useState('');
  const [artist, setArtist] = useState('');
  const [year, setYear] = useState('');
  const [genre, setGenre] = useState('');
  const [renameTpl, setRenameTpl] = useState('');
  const [busy, setBusy] = useState(false);

  // Reset form inputs every time the modal opens so previous batch edits never leak onto new tracks
  useEffect(() => {
    if (open) {
      setAlbum('');
      setAlbumArtist('');
      setArtist('');
      setYear('');
      setGenre('');
      setRenameTpl('');
    }
  }, [open]);

  const previewName = (t: Track) => {
    if (!renameTpl.trim()) return t.file_name;
    const extIdx = t.file_name.lastIndexOf('.');
    const ext = extIdx >= 0 ? t.file_name.slice(extIdx) : '';
    const title = t.staged?.proposed.title || t.title || 'Unknown';
    const art = artist.trim() || t.staged?.proposed.artist || t.artist || 'Unknown Artist';
    const alb = album.trim() || t.staged?.proposed.album || t.album || 'Unknown Album';
    const yr = year.trim() || t.staged?.proposed.year || t.year || '0000';
    let trk = (t.staged?.proposed.track_number || t.track_number || '00').split('/')[0];
    if (trk.length === 1) trk = '0' + trk;
    return (
      renameTpl
        .replaceAll('{title}', title)
        .replaceAll('{artist}', art)
        .replaceAll('{album}', alb)
        .replaceAll('{year}', yr)
        .replaceAll('{track}', trk)
        .replace(/[/\\:*?"<>|]/g, '_') + ext
    );
  };

  const handleApply = async (e: React.FormEvent) => {
    e.preventDefault();
    const applyFields: string[] = [];
    if (artist.trim()) applyFields.push('artist');
    if (album.trim()) applyFields.push('album');
    if (albumArtist.trim()) applyFields.push('album_artist');
    if (year.trim()) applyFields.push('year');
    if (genre.trim()) applyFields.push('genre');
    if (applyFields.length === 0 && !renameTpl.trim()) {
      onNotify('请至少填写一个要批量修改的字段或重命名模板', 'error');
      return;
    }
    setBusy(true);
    try {
      const res = await api.batchStage({
        track_ids: selectedTracks.map((t) => t.id),
        fields: { artist, album, album_artist: albumArtist, year, genre },
        apply_fields: applyFields,
        rename_template: renameTpl.trim(),
      });
      onDone();
      onNotify(`已将 ${res.staged_count} 首曲目的批量修改加入暂存区，请确认 Diff 后提交`, 'success');
      onClose();
    } catch (err: any) {
      onNotify(err.message || '批量暂存失败', 'error');
    } finally {
      setBusy(false);
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="batch-modal-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between">
        <h1 id="batch-modal-title" className="text-sm font-semibold">
          批量编辑与规则重命名（已选 {selectedTracks.length} 首）
        </h1>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <form onSubmit={handleApply} className="p-5 space-y-4 text-xs">
        <p className="text-zinc-400">留空的字段不会覆盖原标签；所有修改先进入暂存区，支持实时预览后再原子落盘。</p>
        <div className="grid grid-cols-2 gap-3">
          <label className="space-y-1">
            <span className="text-zinc-400">统一艺人</span>
            <input value={artist} onChange={(e) => setArtist(e.target.value)} placeholder="留空不改" className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100" />
          </label>
          <label className="space-y-1">
            <span className="text-zinc-400">统一专辑名</span>
            <input value={album} onChange={(e) => setAlbum(e.target.value)} placeholder="留空不改" className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100" />
          </label>
          <label className="space-y-1">
            <span className="text-zinc-400">专辑艺人 (合辑填 Various Artists)</span>
            <input value={albumArtist} onChange={(e) => setAlbumArtist(e.target.value)} placeholder="留空不改" className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100" />
          </label>
          <div className="grid grid-cols-2 gap-2">
            <label className="space-y-1">
              <span className="text-zinc-400">年份</span>
              <input value={year} onChange={(e) => setYear(e.target.value)} placeholder="YYYY" className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100" />
            </label>
            <label className="space-y-1">
              <span className="text-zinc-400">流派</span>
              <input value={genre} onChange={(e) => setGenre(e.target.value)} placeholder="Pop" className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100" />
            </label>
          </div>
        </div>

        <div className="space-y-1.5 pt-2 border-t border-zinc-800">
          <div className="flex items-center justify-between">
            <span className="text-zinc-300 font-medium">重命名模板 (可选)</span>
            <div className="flex gap-1.5">
              {['{track} - {title}', '{artist} - {title}', '{track}_{artist}_{title}'].map((tpl) => (
                <button
                  key={tpl}
                  type="button"
                  onClick={() => setRenameTpl(tpl)}
                  className="px-2 py-0.5 rounded bg-zinc-800 hover:bg-zinc-700 text-[11px] font-mono text-indigo-300 cursor-pointer"
                >
                  {tpl}
                </button>
              ))}
            </div>
          </div>
          <input
            value={renameTpl}
            onChange={(e) => setRenameTpl(e.target.value)}
            placeholder="可用变量: {track} {title} {artist} {album} {year}"
            className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 font-mono text-zinc-100"
          />

          {renameTpl.trim() && (
            <div className="rounded-lg border border-zinc-800 bg-zinc-950/70 p-2.5 space-y-1 max-h-32 overflow-y-auto font-mono text-[11px]">
              <div className="text-zinc-500 mb-1">实时重命名样例预览（前 5 首）：</div>
              {selectedTracks.slice(0, 5).map((t) => (
                <div key={t.id} className="flex items-center gap-2 truncate">
                  <span className="text-zinc-500 truncate max-w-[42%]">{t.file_name}</span>
                  <span className="text-indigo-400 shrink-0">→</span>
                  <span className="text-emerald-300 truncate">{previewName(t)}</span>
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="flex justify-end gap-2 pt-2">
          <button type="button" onClick={onClose} className="px-3.5 py-2 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer">
            取消
          </button>
          <button
            type="submit"
            disabled={busy}
            className="px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white font-medium cursor-pointer disabled:opacity-50"
          >
            {busy ? '暂存中...' : '加入暂存区 (ChangeSet)'}
          </button>
        </div>
      </form>
    </dialog>
  );
}

export function UndoHistoryModal({
  open,
  onClose,
  batches: initialBatches,
  onUndone,
  onNotify,
}: {
  open: boolean;
  onClose: () => void;
  batches: CommitBatch[];
  onUndone: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const ref = useModalDialog(open, onClose);
  const [batches, setBatches] = useState<CommitBatch[]>(initialBatches);
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [confirmId, setConfirmId] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);

  useEffect(() => {
    if (!open) {
      setConfirmId(null);
      return;
    }
    api
      .listCommits()
      .then((res) => {
        const list = res.batches || [];
        setBatches(list);
        const firstUndoable = list.find((b) => !b.undone);
        setExpandedId(firstUndoable?.id || list[0]?.id || null);
      })
      .catch(() => setBatches(initialBatches));
  }, [open, initialBatches]);

  const baseName = (p: string) => {
    const parts = p.replaceAll('\\', '/').split('/');
    return parts[parts.length - 1] || p;
  };

  const handleUndo = async (id: string) => {
    setBusyId(id);
    try {
      const res = await api.undoCommit(id);
      setConfirmId(null);
      const latest = await api.listCommits().catch(() => null);
      if (latest?.batches) setBatches(latest.batches);
      onUndone();
      onNotify(`已成功回滚 ${res.restored} 首音频（原标签、原封面、原文件名已还原）`, 'success');
    } catch (err: any) {
      onNotify(err.message || '撤销失败', 'error');
    } finally {
      setBusyId(null);
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="undo-modal-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-2xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between">
        <div className="flex items-center gap-2">
          <History className="w-4 h-4 text-indigo-400" />
          <h1 id="undo-modal-title" className="text-sm font-semibold">
            提交历史与回滚 (Undo Log)
          </h1>
        </div>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <div className="p-5 space-y-2.5 max-h-[70vh] overflow-y-auto">
        {batches.length === 0 ? (
          <p className="text-xs text-zinc-500 text-center py-6">暂无磁盘提交记录。</p>
        ) : (
          batches.map((b) => {
            const expanded = expandedId === b.id;
            const entries = b.entries || [];
            return (
              <div
                key={b.id}
                className="rounded-xl border border-zinc-800 bg-zinc-950/60 overflow-hidden"
              >
                <div className="px-3.5 py-3 flex items-center justify-between gap-3">
                  <button
                    type="button"
                    onClick={() => setExpandedId(expanded ? null : b.id)}
                    className="flex items-start gap-2 min-w-0 text-left flex-1 cursor-pointer"
                  >
                    {expanded ? (
                      <ChevronDown className="w-4 h-4 text-zinc-400 shrink-0 mt-0.5" />
                    ) : (
                      <ChevronRight className="w-4 h-4 text-zinc-400 shrink-0 mt-0.5" />
                    )}
                    <div className="min-w-0">
                      <div className="text-xs font-medium text-zinc-100 flex items-center gap-2 flex-wrap">
                        <span>{b.summary}</span>
                        {b.undone && (
                          <span className="px-1.5 py-0.5 rounded bg-zinc-800 text-zinc-400 text-[10px]">已撤销</span>
                        )}
                      </div>
                      <div className="text-[11px] text-zinc-500 mt-0.5 tabular-nums">
                        {new Date(b.created_at).toLocaleString()} · 共 {b.track_count} 首（点击查看明细）
                      </div>
                    </div>
                  </button>

                  {!b.undone && (
                    <div className="flex items-center gap-1.5 shrink-0">
                      {confirmId === b.id ? (
                        <>
                          <button
                            type="button"
                            onClick={() => setConfirmId(null)}
                            className="px-2.5 py-1.5 rounded-lg text-xs border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer"
                          >
                            取消
                          </button>
                          <button
                            type="button"
                            disabled={busyId === b.id}
                            onClick={() => handleUndo(b.id)}
                            className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg text-xs font-medium bg-amber-500 hover:bg-amber-400 text-slate-950 cursor-pointer disabled:opacity-40"
                          >
                            <Undo2 className="w-3.5 h-3.5" />
                            {busyId === b.id ? '回滚中...' : `确认回滚 (${b.track_count} 首)`}
                          </button>
                        </>
                      ) : (
                        <button
                          type="button"
                          onClick={() => {
                            setExpandedId(b.id);
                            setConfirmId(b.id);
                          }}
                          className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg text-xs font-medium border border-amber-500/40 bg-amber-500/15 hover:bg-amber-500/25 text-amber-200 cursor-pointer"
                        >
                          <Undo2 className="w-3.5 h-3.5" /> 撤销此批次
                        </button>
                      )}
                    </div>
                  )}
                </div>

                {expanded && entries.length > 0 && (
                  <div className="border-t border-zinc-800/80 bg-zinc-900/40 px-3.5 py-2.5 space-y-1.5">
                    <div className="text-[11px] text-zinc-400">
                      {b.undone ? '该批次已还原的曲目快照：' : '撤销后将把以下曲目还原为修改前的标签与文件名：'}
                    </div>
                    <div className="max-h-48 overflow-y-auto divide-y divide-zinc-800/70 rounded-lg border border-zinc-800/80 bg-zinc-950/60">
                      {entries.map((e) => {
                        const origName = baseName(e.orig_path);
                        const newName = baseName(e.new_path);
                        const renamed = origName !== newName;
                        return (
                          <div key={e.id} className="px-2.5 py-2 text-[11px] space-y-0.5">
                            <div className="flex items-center justify-between gap-2">
                              <span className="font-mono text-zinc-200 truncate">
                                {renamed ? `${newName} → 还原为 ${origName}` : origName}
                              </span>
                              <span className="text-[10px] text-zinc-500 shrink-0">
                                {e.had_cover ? '含原封面' : '无原封面'}
                              </span>
                            </div>
                            <div className="text-zinc-400 truncate">
                              还原标签：{e.orig_tags.artist || '未知艺人'} - {e.orig_tags.title || '无标题'}
                              {e.orig_tags.album ? ` · 《${e.orig_tags.album}》` : ''}
                              {e.orig_tags.year ? ` (${e.orig_tags.year})` : ''}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>
    </dialog>
  );
}

const SOURCE_LABELS: Record<string, { label: string; region: 'cn' | 'global' }> = {
  netease: { label: '网易云音乐 (华语主力 + 原文/翻译双语歌词)', region: 'cn' },
  kugou: { label: '酷狗音乐 (华语全曲库 + 1080px 封面 + 官方 LRC)', region: 'cn' },
  migu: { label: '咪咕音乐 (周杰伦/华语版权补充 + 直链 LRC)', region: 'cn' },
  qqmusic: { label: 'QQ音乐 (华语补充)', region: 'cn' },
  itunes: { label: 'Apple Music / iTunes (全球 + 1200px 高清封面)', region: 'global' },
  deezer: { label: 'Deezer (欧美/日韩/国际 + 1000px 封面)', region: 'global' },
  musicbrainz: { label: 'MusicBrainz (原版专辑/最早发行年份权威)', region: 'global' },
  lrclib: { label: 'LRCLIB (开源同步歌词兜底)', region: 'global' },
};

export function SettingsModal({
  open,
  onClose,
  themeMode,
  systemScheme,
  onThemeChange,
  onNotify,
}: {
  open: boolean;
  onClose: () => void;
  themeMode: ThemeMode;
  systemScheme: 'light' | 'dark';
  onThemeChange: (m: ThemeMode) => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const ref = useModalDialog(open, onClose);
  const [cfg, setCfg] = useState<AppSettings | null>(null);
  const [caps, setCaps] = useState<SystemCapabilities | null>(null);
  const [blobStats, setBlobStats] = useState<BlobCacheStats | null>(null);
  const [includeUndoGC, setIncludeUndoGC] = useState(false);
  const [gcBusy, setGcBusy] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testingAI, setTestingAI] = useState(false);
  const [aiTestStatus, setAiTestStatus] = useState<{ ok: boolean; msg: string } | null>(null);

  useEffect(() => {
    if (open) {
      setAiTestStatus(null);
      setIncludeUndoGC(false);
      api.getSettings().then(setCfg).catch(() => {});
      api.systemCapabilities().then(setCaps).catch(() => {});
      api.getBlobStats().then(setBlobStats).catch(() => {});
    }
  }, [open]);

  const toggleSource = (name: string) => {
    if (!cfg) return;
    const exists = cfg.sources_order.includes(name);
    const next = exists
      ? cfg.sources_order.filter((s) => s !== name)
      : [...cfg.sources_order, name];
    setCfg({ ...cfg, sources_order: next });
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!cfg) return;
    setSaving(true);
    try {
      await api.saveSettings(cfg);
      onNotify('设置已保存并生效', 'success');
      onClose();
    } catch (err: any) {
      onNotify(err.message || '保存设置失败', 'error');
    } finally {
      setSaving(false);
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="settings-modal-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between">
        <h1 id="settings-modal-title" className="text-sm font-semibold">
          刮削与曲库偏好设置
        </h1>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      {cfg && (
        <form onSubmit={handleSave} className="p-5 space-y-4 text-xs max-h-[75vh] overflow-y-auto">
          {/* Appearance / Theme Mode (3-state selector in Settings per Modern Web Guidance) */}
          <div className="space-y-2 pb-3 border-b border-zinc-800">
            <div className="font-medium text-zinc-200">外观主题</div>
            <div className="grid grid-cols-3 gap-2">
              {(
                [
                  {
                    id: 'system' as ThemeMode,
                    label: `跟随系统 (${systemScheme === 'dark' ? '深色' : '浅色'})`,
                    icon: Monitor,
                  },
                  { id: 'light' as ThemeMode, label: '浅色模式', icon: Sun },
                  { id: 'dark' as ThemeMode, label: '深色模式', icon: Moon },
                ] as const
              ).map((opt) => {
                const Icon = opt.icon;
                const active = themeMode === opt.id;
                return (
                  <button
                    key={opt.id}
                    type="button"
                    onClick={() => onThemeChange(opt.id)}
                    className={`flex items-center justify-center gap-1.5 py-2 px-2.5 rounded-lg border text-xs font-medium transition cursor-pointer ${
                      active
                        ? 'border-indigo-500 bg-indigo-500/15 text-indigo-300'
                        : 'border-zinc-800 bg-zinc-950/60 text-zinc-400 hover:text-zinc-200 hover:bg-zinc-800/60'
                    }`}
                  >
                    <Icon className="w-3.5 h-3.5 shrink-0" />
                    <span className="truncate">{opt.label}</span>
                  </button>
                );
              })}
            </div>
          </div>

          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="font-medium text-zinc-200">启用的多源融合数据源</div>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() =>
                    setCfg({
                      ...cfg,
                      sources_order: ['netease', 'kugou', 'migu', 'itunes'],
                      scrape_concurrency: 4,
                      scrape_delay_ms: 250,
                      scrape_max_retries: 2,
                    })
                  }
                  className="px-2 py-0.5 rounded bg-emerald-500/15 hover:bg-emerald-500/25 text-emerald-300 text-[11px] font-medium cursor-pointer"
                  title="仅启用国内快源 + Apple 高清封面，并将并发调整为 4、间隔 250ms"
                >
                  极速华语 (推荐)
                </button>
                <button
                  type="button"
                  onClick={() =>
                    setCfg({
                      ...cfg,
                      sources_order: Object.keys(SOURCE_LABELS),
                      scrape_concurrency: 3,
                      scrape_delay_ms: 350,
                      scrape_max_retries: 2,
                    })
                  }
                  className="text-[11px] text-indigo-400 hover:underline cursor-pointer"
                >
                  全源均衡 ({Object.keys(SOURCE_LABELS).length} 源)
                </button>
              </div>
            </div>
            <div className="space-y-1.5">
              {Object.entries(SOURCE_LABELS).map(([k, meta]) => (
                <label key={k} className="flex items-center justify-between gap-2 p-2 rounded-lg bg-zinc-950/60 border border-zinc-800 cursor-pointer">
                  <span className="flex items-center gap-2 min-w-0">
                    <input
                      type="checkbox"
                      checked={cfg.sources_order.includes(k)}
                      onChange={() => toggleSource(k)}
                      className="accent-indigo-500 shrink-0"
                    />
                    <span className="text-zinc-200 truncate">{meta.label}</span>
                  </span>
                  <span
                    className={`px-1.5 py-0.5 rounded text-[10px] shrink-0 ${
                      meta.region === 'cn'
                        ? 'bg-emerald-500/10 text-emerald-300 border border-emerald-500/20'
                        : 'bg-amber-500/10 text-amber-300 border border-amber-500/20'
                    }`}
                  >
                    {meta.region === 'cn' ? '国内快源' : '海外源'}
                  </span>
                </label>
              ))}
            </div>
            <label className="flex items-center gap-2 pt-1 cursor-pointer">
              <input
                type="checkbox"
                checked={cfg.auto_simplified ?? true}
                onChange={(e) => setCfg({ ...cfg, auto_simplified: e.target.checked })}
                className="accent-indigo-500"
              />
              <span className="text-zinc-200">自动将刮削结果中的繁体中文转为简体中文（自动跳过日文曲目）</span>
            </label>
          </div>

          <div className="p-3 rounded-xl border border-zinc-800 bg-zinc-950/50 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium text-zinc-200">多艺术家规范与多值标签</span>
              <span className="text-[10px] text-zinc-500">自动保护 AC/DC、Simon &amp; Garfunkel 等乐队名</span>
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 items-center">
              <label className="space-y-1">
                <span className="text-zinc-400">多艺术家统一分隔符</span>
                <select
                  value={cfg.artist_separator ?? ' / '}
                  onChange={(e) =>
                    setCfg({
                      ...cfg,
                      artist_separator: e.target.value as ' / ' | '/' | '; ',
                    })
                  }
                  className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
                >
                  <option value=" / ">斜杠加空格 &quot; / &quot;（推荐，如 周杰伦 / 费玉清）</option>
                  <option value="/">紧凑斜杠 &quot;/&quot;（如 周杰伦/费玉清）</option>
                  <option value="; ">分号加空格 &quot;; &quot;（如 周杰伦; 费玉清）</option>
                </select>
              </label>
              <label className="flex items-start gap-2 pt-3 sm:pt-4 cursor-pointer">
                <input
                  type="checkbox"
                  checked={cfg.write_multi_artists ?? true}
                  onChange={(e) => setCfg({ ...cfg, write_multi_artists: e.target.checked })}
                  className="accent-indigo-500 mt-0.5 shrink-0"
                />
                <span className="text-zinc-200 leading-snug">
                  同时写入标准多值 <code className="font-mono text-indigo-300">ARTISTS</code> 标签
                  <span className="block text-[10px] text-zinc-500">
                    Navidrome / Jellyfin 原生将合唱曲关联到每位参与歌手
                  </span>
                </span>
              </label>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <label className="space-y-1">
              <span className="text-zinc-400">自动暂存置信度阈值 (%)</span>
              <input
                type="number"
                min={50}
                max={99}
                value={cfg.auto_stage_thresh}
                onChange={(e) => setCfg({ ...cfg, auto_stage_thresh: Number(e.target.value) })}
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
            </label>
            <label className="space-y-1">
              <span className="text-zinc-400">封面最低分辨率警示 (px)</span>
              <input
                type="number"
                min={0}
                max={3000}
                value={cfg.min_cover_size}
                onChange={(e) => setCfg({ ...cfg, min_cover_size: Number(e.target.value) })}
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
            </label>
          </div>

          <div className="p-3 rounded-xl border border-zinc-800 bg-zinc-950/50 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium text-zinc-200">并发控制与防限流重试</span>
              <span className="text-[10px] text-zinc-500">遇到 429/风控/5xx 自动指数退避并降速重试</span>
            </div>
            <div className="grid grid-cols-3 gap-2.5">
              <label className="space-y-1">
                <span className="text-zinc-400">刮削并发数 (1~8)</span>
                <input
                  type="number"
                  min={1}
                  max={8}
                  value={cfg.scrape_concurrency ?? 2}
                  onChange={(e) => setCfg({ ...cfg, scrape_concurrency: Math.max(1, Math.min(8, Number(e.target.value) || 1)) })}
                  className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100 tabular-nums"
                />
              </label>
              <label className="space-y-1">
                <span className="text-zinc-400">请求间隔 (ms)</span>
                <input
                  type="number"
                  min={0}
                  max={10000}
                  step={100}
                  value={cfg.scrape_delay_ms ?? 600}
                  onChange={(e) => setCfg({ ...cfg, scrape_delay_ms: Math.max(0, Math.min(10000, Number(e.target.value) || 0)) })}
                  className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100 tabular-nums"
                />
              </label>
              <label className="space-y-1">
                <span className="text-zinc-400">限流重试次数 (0~6)</span>
                <input
                  type="number"
                  min={0}
                  max={6}
                  value={cfg.scrape_max_retries ?? 3}
                  onChange={(e) => setCfg({ ...cfg, scrape_max_retries: Math.max(0, Math.min(6, Number(e.target.value) || 0)) })}
                  className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100 tabular-nums"
                />
              </label>
            </div>
            <p className="text-[11px] text-zinc-500 leading-relaxed">
              引擎已启用<span className="text-zinc-300">多源分批并发 + 封面内存缓存 + 慢源自动熔断</span>（单源连续超时 3 次将自动冷却 2 分钟跳过）。推荐并发 <span className="text-zinc-300">3~5</span>、间隔 <span className="text-zinc-300">200~400ms</span>；若直连海外源较慢，可点上方「极速华语」预设。
            </p>
          </div>

          <div className="p-3 rounded-xl border border-zinc-800 bg-zinc-950/50 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium text-zinc-200">新入库自动刮削与定时扫描</span>
              <span className="text-[10px] text-zinc-500">仅自动写入暂存区 / 待审核，绝不未经确认直接改盘</span>
            </div>
            <div className="space-y-2">
              <label className="flex items-start gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={cfg.auto_scrape_on_import ?? false}
                  onChange={(e) => setCfg({ ...cfg, auto_scrape_on_import: e.target.checked })}
                  className="accent-indigo-500 mt-0.5 shrink-0"
                />
                <span className="text-zinc-200 leading-snug">
                  扫描目录 / 网页上传发现新歌时自动刮削
                  <span className="block text-[10px] text-zinc-500">
                    仅针对本次新增入库的曲目自动加入后台刮削队列，不会重复刮削老曲目
                  </span>
                </span>
              </label>

              <label className="flex items-start gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={cfg.auto_scrape_on_download ?? false}
                  onChange={(e) => setCfg({ ...cfg, auto_scrape_on_download: e.target.checked })}
                  className="accent-indigo-500 mt-0.5 shrink-0"
                />
                <span className="text-zinc-200 leading-snug">
                  下载页归档完成后自动多源补全刮削
                  <span className="block text-[10px] text-zinc-500">
                    下载归档入库后自动补充年份、音轨号、流派、高清封面及歌词并放入暂存区
                  </span>
                </span>
              </label>

              <label className="block space-y-1 pt-1">
                <span className="text-zinc-400">定时后台增量扫描曲库目录</span>
                <select
                  value={cfg.auto_scan_interval_min ?? 0}
                  onChange={(e) => setCfg({ ...cfg, auto_scan_interval_min: Number(e.target.value) || 0 })}
                  className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
                >
                  <option value={0}>关闭（仅手动点击扫描或启动时扫描）</option>
                  <option value={5}>每 5 分钟自动增量扫描</option>
                  <option value={15}>每 15 分钟自动增量扫描</option>
                  <option value={30}>每 30 分钟自动增量扫描</option>
                  <option value={60}>每 1 小时自动增量扫描</option>
                  <option value={120}>每 2 小时自动增量扫描</option>
                </select>
                <span className="block text-[10px] text-zinc-500">
                  增量扫描会自动跳过未变动文件；配合上方「发现新歌时自动刮削」，往音乐目录拷贝新歌即可自动入库并刮好等待提交。
                </span>
              </label>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3 items-center">
            <label className="space-y-1">
              <span className="text-zinc-400">歌词写入模式</span>
              <select
                value={cfg.lyrics_mode}
                onChange={(e) => setCfg({ ...cfg, lyrics_mode: e.target.value as any })}
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              >
                <option value="embedded">仅内嵌至音频标签</option>
                <option value="sidecar">仅写入同名 .lrc 文件</option>
                <option value="both">内嵌 + 外置 .lrc 双写</option>
              </select>
            </label>
            <label className="flex items-center gap-2 pt-4 cursor-pointer">
              <input
                type="checkbox"
                checked={cfg.write_lrc_trans}
                onChange={(e) => setCfg({ ...cfg, write_lrc_trans: e.target.checked })}
                className="accent-indigo-500"
              />
              <span className="text-zinc-200">网易云合并原文 + 中文翻译歌词</span>
            </label>
          </div>

          <label className="block space-y-1">
            <span className="text-zinc-400">HTTP 代理 (可选，如 http://127.0.0.1:7890)</span>
            <input
              type="text"
              value={cfg.http_proxy}
              onChange={(e) => setCfg({ ...cfg, http_proxy: e.target.value })}
              placeholder="留空则直连 / 读取环境变量"
              className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
            />
          </label>

          <label className="block space-y-1">
            <span className="text-zinc-400">下载工作目录（独立于曲库根目录）</span>
            <input
              type="text"
              value={cfg.download_dir || ''}
              onChange={(e) => setCfg({ ...cfg, download_dir: e.target.value })}
              placeholder="留空使用 <数据目录>/downloads"
              className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100 font-mono"
            />
            <span className="block text-[10px] text-zinc-500 leading-relaxed">
              下载中、标签写入和待归档文件只写入此目录。它不能与任何曲库根目录重叠；Docker 可将新卷挂载到 <code className="text-zinc-300">/downloads</code> 并填写该路径。
            </span>
          </label>

          <div className="pt-2 border-t border-zinc-800 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <div className="font-medium text-zinc-200">AI 研判助手（OpenAI 兼容接口）</div>
              <div className="flex flex-wrap gap-1">
                {[
                  { label: 'DeepSeek', url: 'https://api.deepseek.com/v1', model: 'deepseek-chat' },
                  { label: '通义千问', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-plus' },
                  { label: 'Ollama', url: 'http://127.0.0.1:11434/v1', model: 'qwen2.5:7b' },
                ].map((p) => (
                  <button
                    key={p.label}
                    type="button"
                    onClick={() => setCfg({ ...cfg, ai_base_url: p.url, ai_model: p.model })}
                    className="px-1.5 py-0.5 rounded bg-zinc-800 hover:bg-zinc-700 text-[10px] text-indigo-300 cursor-pointer"
                  >
                    {p.label}
                  </button>
                ))}
              </div>
            </div>
            <div className="grid grid-cols-2 gap-2">
              <input
                type="url"
                value={cfg.ai_base_url || ''}
                onChange={(e) => {
                  setCfg({ ...cfg, ai_base_url: e.target.value });
                  setAiTestStatus(null);
                }}
                placeholder="Base URL，如 https://api.deepseek.com/v1"
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
              <input
                type="text"
                value={cfg.ai_model || ''}
                onChange={(e) => {
                  setCfg({ ...cfg, ai_model: e.target.value });
                  setAiTestStatus(null);
                }}
                placeholder="模型名，如 deepseek-chat / qwen-plus"
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
            </div>
            <div className="flex gap-2">
              <input
                type="password"
                value={cfg.ai_api_key || ''}
                onChange={(e) => {
                  setCfg({ ...cfg, ai_api_key: e.target.value });
                  setAiTestStatus(null);
                }}
                placeholder="API Key（本地 Ollama 可留空）"
                className="flex-1 rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
              <button
                type="button"
                disabled={testingAI || !cfg.ai_base_url || !cfg.ai_model}
                onClick={async () => {
                  setTestingAI(true);
                  setAiTestStatus(null);
                  try {
                    const r = await api.testAI(cfg);
                    const msg = `连接成功！模型回复：${r.reply || 'OK'}`;
                    setAiTestStatus({ ok: true, msg });
                    onNotify(`AI ${msg}`, 'success');
                  } catch (err: any) {
                    const msg = err.message || 'AI 连接失败，请检查 Base URL、模型名、API Key 或网络代理';
                    setAiTestStatus({ ok: false, msg });
                    onNotify(msg, 'error');
                  } finally {
                    setTestingAI(false);
                  }
                }}
                className="px-3 py-1.5 rounded-lg border border-indigo-500/40 bg-indigo-500/15 hover:bg-indigo-500/25 disabled:opacity-40 text-indigo-300 cursor-pointer shrink-0"
              >
                {testingAI ? '测试中...' : '测试连接'}
              </button>
            </div>
            {aiTestStatus && (
              <div
                role="status"
                className={`rounded-lg border px-2.5 py-2 text-[11px] leading-relaxed break-all ${
                  aiTestStatus.ok
                    ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-300'
                    : 'border-rose-500/40 bg-rose-500/10 text-rose-300'
                }`}
              >
                {aiTestStatus.ok ? '✓ ' : '✕ '}
                {aiTestStatus.msg}
              </div>
            )}
            <label className="flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={Boolean(cfg.ai_auto_assist)}
                onChange={(e) => setCfg({ ...cfg, ai_auto_assist: e.target.checked })}
                className="accent-indigo-500"
              />
              <span className="text-zinc-300">刮削遇到「文件名/标签冲突」或「无匹配」时自动调用 AI 清洗纠偏</span>
            </label>
          </div>

          <div className="pt-2 border-t border-zinc-800 space-y-2">
            <div className="flex items-center justify-between gap-2 flex-wrap">
              <div className="font-medium text-zinc-200">声学指纹识别（Chromaprint / AcoustID，可选）</div>
              <div className="flex items-center gap-2">
                <a
                  href="https://acoustid.org/new-application"
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-0.5 text-[11px] text-indigo-400 hover:underline"
                >
                  申请免费 Key <ExternalLink className="w-3 h-3" />
                </a>
                <a
                  href="https://acoustid.org/chromaprint"
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-0.5 text-[11px] text-indigo-400 hover:underline"
                >
                  下载 fpcalc <ExternalLink className="w-3 h-3" />
                </a>
                <span className={`text-[10px] px-1.5 py-0.5 rounded ${caps?.fpcalc_found ? 'bg-emerald-500/15 text-emerald-300' : 'bg-zinc-800 text-zinc-400'}`}>
                  {caps?.fpcalc_found ? '已检测到 fpcalc' : '未检测到 fpcalc'}
                </span>
              </div>
            </div>
            <div className="grid grid-cols-2 gap-2">
              <input
                type="password"
                value={cfg.acoustid_key || ''}
                onChange={(e) => setCfg({ ...cfg, acoustid_key: e.target.value })}
                placeholder="AcoustID API Key（免费申请）"
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
              <input
                type="text"
                value={cfg.fpcalc_path || ''}
                onChange={(e) => setCfg({ ...cfg, fpcalc_path: e.target.value })}
                placeholder="fpcalc 路径（留空自动从 PATH 查找）"
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
            </div>
          </div>

          <div className="pt-2 border-t border-zinc-800 space-y-2">
            <div className="font-medium text-zinc-200">歌手头像导出（适配 Navidrome / Jellyfin）</div>
            <div className="grid grid-cols-2 gap-3 items-center">
              <label className="flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={Boolean(cfg.auto_export_artist_img)}
                  onChange={(e) => setCfg({ ...cfg, auto_export_artist_img: e.target.checked })}
                  className="accent-indigo-500"
                />
                <span className="text-zinc-300">获取歌手头像后自动写入歌手目录</span>
              </label>
              <select
                value={cfg.artist_img_filename || 'artist.jpg'}
                onChange={(e) => setCfg({ ...cfg, artist_img_filename: e.target.value as any })}
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              >
                <option value="artist.jpg">artist.jpg（Navidrome / Emby 推荐）</option>
                <option value="folder.jpg">folder.jpg（Jellyfin / 通用）</option>
                <option value="both">同时写入 artist.jpg + folder.jpg</option>
              </select>
            </div>
          </div>

          <div className="pt-2 border-t border-zinc-800 space-y-2">
            <div className="font-medium text-zinc-200">Navidrome / Subsonic 联动刷新 (可选)</div>
            <div className="grid grid-cols-3 gap-2">
              <input
                type="url"
                value={cfg.subsonic_url}
                onChange={(e) => setCfg({ ...cfg, subsonic_url: e.target.value })}
                placeholder="http://nas:4533"
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
              <input
                type="text"
                value={cfg.subsonic_user}
                onChange={(e) => setCfg({ ...cfg, subsonic_user: e.target.value })}
                placeholder="用户名"
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
              <input
                type="password"
                value={cfg.subsonic_password}
                onChange={(e) => setCfg({ ...cfg, subsonic_password: e.target.value })}
                placeholder="密码"
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
            </div>
          </div>

          <div className="p-3 rounded-xl border border-zinc-800 bg-zinc-950/50 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium text-zinc-200">图片缓存清理（data/blobs）</span>
              <span className="text-[10px] text-zinc-500">自动保护歌手头像与当前暂存封面</span>
            </div>
            {blobStats ? (
              <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 text-[11px] tabular-nums">
                <div className="rounded-lg border border-zinc-800 bg-zinc-900/60 px-2.5 py-1.5">
                  <div className="text-[10px] text-zinc-500">总占用</div>
                  <div className="text-zinc-200 font-medium">
                    {blobStats.total_files} 个 · {formatBytes(blobStats.total_bytes) || '0 B'}
                  </div>
                </div>
                <div className="rounded-lg border border-zinc-800 bg-zinc-900/60 px-2.5 py-1.5">
                  <div className="text-[10px] text-zinc-500">头像 / 暂存（保护）</div>
                  <div className="text-emerald-300 font-medium">
                    {blobStats.avatar_files + blobStats.staged_files} 个 ·{' '}
                    {formatBytes(blobStats.avatar_bytes + blobStats.staged_bytes) || '0 B'}
                  </div>
                </div>
                <div className="rounded-lg border border-zinc-800 bg-zinc-900/60 px-2.5 py-1.5">
                  <div className="text-[10px] text-zinc-500">历史回滚快照</div>
                  <div className="text-zinc-300 font-medium">
                    {blobStats.undo_files} 个 · {formatBytes(blobStats.undo_bytes) || '0 B'}
                  </div>
                </div>
                <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-2.5 py-1.5">
                  <div className="text-[10px] text-amber-300/80">可清理孤立缓存</div>
                  <div className="text-amber-300 font-semibold">
                    {blobStats.orphan_files} 个 · {formatBytes(blobStats.orphan_bytes) || '0 B'}
                  </div>
                </div>
              </div>
            ) : (
              <div className="text-[11px] text-zinc-500">正在统计缓存占用...</div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
              <label className="inline-flex items-center gap-1.5 text-[11px] text-zinc-300 cursor-pointer">
                <input
                  type="checkbox"
                  checked={includeUndoGC}
                  onChange={(e) => setIncludeUndoGC(e.target.checked)}
                  className="accent-amber-500"
                />
                <span>同时释放历史回滚原封面快照（不影响头像与当前暂存）</span>
              </label>
              <button
                type="button"
                disabled={
                  gcBusy ||
                  !blobStats ||
                  blobStats.orphan_files + (includeUndoGC ? blobStats.undo_files : 0) === 0
                }
                onClick={async () => {
                  setGcBusy(true);
                  try {
                    const res = await api.gcBlobs(includeUndoGC);
                    setBlobStats(res.stats);
                    setIncludeUndoGC(false);
                    onNotify(
                      `✓ 已清理 ${res.removed_files} 个无用图片缓存，释放空间 ${formatBytes(res.freed_bytes) || '0 B'}`,
                      'success'
                    );
                  } catch (err: any) {
                    onNotify(err.message || '清理图片缓存失败', 'error');
                  } finally {
                    setGcBusy(false);
                  }
                }}
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-amber-500/40 bg-amber-500/15 hover:bg-amber-500/25 disabled:opacity-35 text-[11px] font-medium text-amber-200 cursor-pointer"
              >
                <Trash2 className="w-3.5 h-3.5" />
                {gcBusy
                  ? '清理中...'
                  : `清理无用缓存 (${
                      blobStats ? blobStats.orphan_files + (includeUndoGC ? blobStats.undo_files : 0) : 0
                    })`}
              </button>
            </div>
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <button type="button" onClick={onClose} className="px-3.5 py-2 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer">
              取消
            </button>
            <button
              type="submit"
              disabled={saving}
              className="px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white font-medium cursor-pointer"
            >
              {saving ? '保存中...' : '保存设置'}
            </button>
          </div>
        </form>
      )}
    </dialog>
  );
}

export function AccountModal({
  open,
  onClose,
  username,
  onLogout,
  onNotify,
}: {
  open: boolean;
  onClose: () => void;
  username: string;
  onLogout: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const ref = useModalDialog(open, onClose);
  const [currentPwd, setCurrentPwd] = useState('');
  const [newPwd, setNewPwd] = useState('');
  const [confirmPwd, setConfirmPwd] = useState('');
  const [busy, setBusy] = useState(false);

  const handleChangePassword = async (e: React.FormEvent) => {
    e.preventDefault();
    if (newPwd.length < 6) {
      onNotify('新密码长度至少为 6 位', 'error');
      return;
    }
    if (newPwd !== confirmPwd) {
      onNotify('两次输入的新密码不一致', 'error');
      return;
    }
    setBusy(true);
    try {
      await api.changePassword(currentPwd, newPwd);
      setCurrentPwd('');
      setNewPwd('');
      setConfirmPwd('');
      onNotify('密码已修改，其他设备会话已自动注销', 'success');
      onClose();
    } catch (err: any) {
      onNotify(err.message || '修改密码失败', 'error');
    } finally {
      setBusy(false);
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="account-modal-title"
      className="m-auto w-full max-w-md rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between">
        <div className="flex items-center gap-2">
          <KeyRound className="w-4 h-4 text-indigo-400" />
          <h1 id="account-modal-title" className="text-sm font-semibold">
            账号与安全 ({username})
          </h1>
        </div>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <form onSubmit={handleChangePassword} className="p-5 space-y-3.5 text-xs">
        <div className="font-medium text-zinc-200">修改登录密码</div>
        <label className="block space-y-1">
          <span className="text-zinc-400">当前密码</span>
          <input
            type="password"
            required
            autoComplete="current-password"
            value={currentPwd}
            onChange={(e) => setCurrentPwd(e.target.value)}
            className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-zinc-100 focus:outline-none focus:border-indigo-500"
          />
        </label>
        <label className="block space-y-1">
          <span className="text-zinc-400">新密码（至少 6 位）</span>
          <input
            type="password"
            required
            autoComplete="new-password"
            value={newPwd}
            onChange={(e) => setNewPwd(e.target.value)}
            className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-zinc-100 focus:outline-none focus:border-indigo-500"
          />
        </label>
        <label className="block space-y-1">
          <span className="text-zinc-400">确认新密码</span>
          <input
            type="password"
            required
            autoComplete="new-password"
            value={confirmPwd}
            onChange={(e) => setConfirmPwd(e.target.value)}
            className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-zinc-100 focus:outline-none focus:border-indigo-500"
          />
        </label>

        <div className="flex items-center justify-between pt-3 border-t border-zinc-800">
          <button
            type="button"
            onClick={() => {
              onClose();
              onLogout();
            }}
            className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-rose-500/40 bg-rose-500/10 hover:bg-rose-500/20 text-rose-200 cursor-pointer"
          >
            <LogOut className="w-3.5 h-3.5" /> 退出登录
          </button>
          <button
            type="submit"
            disabled={busy}
            className="px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white font-medium cursor-pointer disabled:opacity-50"
          >
            {busy ? '更新中...' : '更新密码'}
          </button>
        </div>
      </form>
    </dialog>
  );
}

export function UploadModal({
  open,
  onClose,
  onUploaded,
  onNotify,
}: {
  open: boolean;
  onClose: () => void;
  onUploaded: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const ref = useModalDialog(open, onClose);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [roots, setRoots] = useState<LibraryRoot[]>([]);
  const [rootId, setRootId] = useState('');
  const [existingDirs, setExistingDirs] = useState<string[]>([]);
  const [dirSearch, setDirSearch] = useState('');
  const [subdir, setSubdir] = useState('');
  const [overwrite, setOverwrite] = useState(false);
  const [files, setFiles] = useState<File[]>([]);
  const [dragging, setDragging] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [progress, setProgress] = useState(0);

  useEffect(() => {
    if (open) {
      api
        .listRoots()
        .then((r) => {
          const list = r.roots || [];
          setRoots(list);
          if (list.length > 0 && !list.some((x) => x.id === rootId)) {
            setRootId(list[0].id);
          }
        })
        .catch(() => {});
    }
  }, [open, rootId]);

  useEffect(() => {
    if (!open || !rootId) {
      setExistingDirs([]);
      return;
    }
    api
      .listRootDirs(rootId)
      .then((r) => setExistingDirs(r.dirs || []))
      .catch(() => setExistingDirs([]));
  }, [open, rootId]);

  const filteredDirs = dirSearch.trim()
    ? existingDirs.filter((d) => d.toLowerCase().includes(dirSearch.trim().toLowerCase()))
    : existingDirs;

  const selectedRootObj = roots.find((r) => r.id === rootId);

  const addFiles = (incoming: FileList | File[]) => {
    const arr = Array.from(incoming);
    if (arr.length === 0) return;
    setFiles((prev) => {
      const seen = new Set(prev.map((f) => `${f.name}-${f.size}`));
      const merged = [...prev];
      for (const f of arr) {
        const key = `${f.name}-${f.size}`;
        if (!seen.has(key)) {
          seen.add(key);
          merged.push(f);
        }
      }
      return merged;
    });
  };

  const totalBytes = files.reduce((acc, f) => acc + f.size, 0);

  const handleUpload = async (e: React.FormEvent) => {
    e.preventDefault();
    if (files.length === 0) return;
    setUploading(true);
    setProgress(0);
    try {
      const res = await api.uploadAudio(files, {
        root_id: rootId,
        subdir: subdir.trim(),
        overwrite,
        onProgress: setProgress,
      });
      setFiles([]);
      onUploaded();
      const skipMsg = res.skipped?.length ? `，跳过 ${res.skipped.length} 个不支持文件` : '';
      onNotify(`已上传 ${res.uploaded.length} 首音频并完成自动入库扫描${skipMsg}`, 'success');
      onClose();
    } catch (err: any) {
      onNotify(err.message || '上传失败', 'error');
    } finally {
      setUploading(false);
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="upload-modal-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between">
        <div className="flex items-center gap-2">
          <Upload className="w-4 h-4 text-indigo-400" />
          <h1 id="upload-modal-title" className="text-sm font-semibold">
            上传音乐到曲库
          </h1>
        </div>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <form onSubmit={handleUpload} className="p-5 space-y-4 text-xs">
        <div className="space-y-3">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <label className="space-y-1">
              <span className="text-zinc-400">目标曲库根目录</span>
              <select
                value={rootId}
                onChange={(e) => {
                  setRootId(e.target.value);
                  setSubdir('');
                  setDirSearch('');
                }}
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              >
                {roots.length === 0 ? (
                  <option value="">自动创建默认上传目录 (data/uploads)</option>
                ) : (
                  roots.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.name} ({r.path})
                    </option>
                  ))
                )}
              </select>
            </label>

            <label className="space-y-1">
              <span className="text-zinc-400">选择已有子目录（共 {existingDirs.length} 个）</span>
              <select
                value={existingDirs.includes(subdir) ? subdir : '__CUSTOM__'}
                onChange={(e) => {
                  const v = e.target.value;
                  if (v !== '__CUSTOM__') setSubdir(v);
                }}
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              >
                <option value="">/（直接传至根目录）</option>
                {filteredDirs.map((d) => (
                  <option key={d} value={d}>
                    {d}
                  </option>
                ))}
                {subdir && !existingDirs.includes(subdir) && (
                  <option value="__CUSTOM__">新建目录：{subdir}</option>
                )}
              </select>
            </label>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <label className="space-y-1">
              <span className="text-zinc-400">子目录路径（可手改或新建，如 周杰伦/新专辑）</span>
              <input
                type="text"
                value={subdir}
                onChange={(e) => setSubdir(e.target.value)}
                placeholder="留空传至根目录，或输入新建子目录名"
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
              />
            </label>
            {existingDirs.length > 8 ? (
              <label className="space-y-1">
                <span className="text-zinc-400">快速筛选已有目录</span>
                <input
                  type="search"
                  value={dirSearch}
                  onChange={(e) => setDirSearch(e.target.value)}
                  placeholder="输入关键词过滤上方已有目录..."
                  className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-zinc-100"
                />
              </label>
            ) : (
              <div className="space-y-1">
                <span className="text-zinc-400 block">快捷选择</span>
                <div className="flex flex-wrap gap-1.5 pt-0.5">
                  <button
                    type="button"
                    onClick={() => setSubdir('')}
                    className={`px-2 py-1 rounded border text-[11px] cursor-pointer ${
                      subdir === ''
                        ? 'border-indigo-500 bg-indigo-500/15 text-indigo-300'
                        : 'border-zinc-700 bg-zinc-950 text-zinc-400 hover:text-zinc-100'
                    }`}
                  >
                    根目录
                  </button>
                  <button
                    type="button"
                    onClick={() => setSubdir('Inbox')}
                    className={`px-2 py-1 rounded border text-[11px] cursor-pointer ${
                      subdir === 'Inbox'
                        ? 'border-indigo-500 bg-indigo-500/15 text-indigo-300'
                        : 'border-zinc-700 bg-zinc-950 text-zinc-400 hover:text-zinc-100'
                    }`}
                  >
                    Inbox
                  </button>
                </div>
              </div>
            )}
          </div>

          <div className="rounded-lg border border-zinc-800 bg-zinc-950/60 px-3 py-1.5 text-[11px] text-zinc-400 truncate">
            最终保存位置：
            <span className="font-mono text-indigo-300 ml-1">
              {selectedRootObj ? selectedRootObj.name : 'data/uploads'}
              {subdir.trim() ? `/${subdir.trim()}` : '（根目录）'}
            </span>
          </div>
        </div>

        {/* Drag & Drop Zone */}
        <div
          onDragOver={(e) => {
            e.preventDefault();
            setDragging(true);
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={(e) => {
            e.preventDefault();
            setDragging(false);
            if (e.dataTransfer.files) addFiles(e.dataTransfer.files);
          }}
          onClick={() => fileInputRef.current?.click()}
          className={`rounded-xl border-2 border-dashed p-6 text-center transition cursor-pointer space-y-2 ${
            dragging
              ? 'border-indigo-500 bg-indigo-500/10'
              : 'border-zinc-700 hover:border-indigo-500/60 bg-zinc-950/50'
          }`}
        >
          <input
            ref={fileInputRef}
            type="file"
            multiple
            accept=".flac,.mp3,.m4a,.ogg,.opus,.wav,.aiff,.aif,.wv,.ape,.wma"
            onChange={(e) => {
              if (e.target.files) addFiles(e.target.files);
              e.target.value = '';
            }}
            className="hidden"
          />
          <Upload className="w-6 h-6 mx-auto text-indigo-400" />
          <div className="text-zinc-200 font-medium">拖拽音频文件到这里，或点击选择文件</div>
          <div className="text-[11px] text-zinc-500">
            支持 FLAC / MP3 / M4A / OGG / OPUS / WAV / AIFF / APE / WV / WMA，上传后自动扫描入库
          </div>
        </div>

        {files.length > 0 && (
          <div className="space-y-2">
            <div className="flex items-center justify-between text-zinc-400">
              <span>
                待上传 {files.length} 个文件（共 {formatBytes(totalBytes)}）
              </span>
              <button
                type="button"
                onClick={() => setFiles([])}
                className="text-rose-400 hover:underline cursor-pointer"
              >
                清空列表
              </button>
            </div>
            <div className="max-h-36 overflow-y-auto divide-y divide-zinc-800 rounded-lg border border-zinc-800 bg-zinc-950/60">
              {files.map((f, idx) => (
                <div key={`${f.name}-${idx}`} className="px-3 py-1.5 flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <Music className="w-3.5 h-3.5 text-zinc-500 shrink-0" />
                    <span className="truncate text-zinc-200">{f.name}</span>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    <span className="text-[11px] text-zinc-500 tabular-nums">{formatBytes(f.size)}</span>
                    <button
                      type="button"
                      onClick={() => setFiles((prev) => prev.filter((_, i) => i !== idx))}
                      className="text-zinc-500 hover:text-rose-300 cursor-pointer"
                    >
                      <X className="w-3.5 h-3.5" />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}

        {uploading && (
          <div className="space-y-1">
            <div className="flex justify-between text-[11px] text-indigo-300 tabular-nums">
              <span>{progress < 100 ? '正在上传到服务器...' : '上传完成，正在扫描音频标签入库...'}</span>
              <span>{progress}%</span>
            </div>
            <div className="w-full h-1.5 rounded-full bg-zinc-800 overflow-hidden">
              <div className="h-full bg-indigo-500 transition-all" style={{ width: `${progress}%` }} />
            </div>
          </div>
        )}

        <div className="flex items-center justify-between pt-2 border-t border-zinc-800">
          <label className="inline-flex items-center gap-1.5 text-zinc-400 cursor-pointer">
            <input
              type="checkbox"
              checked={overwrite}
              onChange={(e) => setOverwrite(e.target.checked)}
              className="accent-indigo-500"
            />
            <span>同名文件覆盖（默认自动重命名防覆盖）</span>
          </label>
          <div className="flex items-center gap-2">
            <button type="button" onClick={onClose} className="px-3.5 py-2 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer">
              取消
            </button>
            <button
              type="submit"
              disabled={uploading || files.length === 0}
              className="px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white font-medium cursor-pointer"
            >
              {uploading ? '上传中...' : `开始上传 (${files.length})`}
            </button>
          </div>
        </div>
      </form>
    </dialog>
  );
}

export function LogViewerModal({
  open,
  onClose,
  onNotify,
}: {
  open: boolean;
  onClose: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const ref = useModalDialog(open, onClose);
  const [entries, setEntries] = useState<
    { time: string; level: string; module?: string; message: string; attrs?: Record<string, any> }[]
  >([]);
  const [logFile, setLogFile] = useState('');
  const [level, setLevel] = useState<'ALL' | 'INFO' | 'WARN' | 'ERROR'>('ALL');
  const [query, setQuery] = useState('');
  const [loading, setLoading] = useState(false);

  const load = async (lvl = level, q = query) => {
    setLoading(true);
    try {
      const res = await api.getSystemLogs({ level: lvl, q, limit: 300 });
      setEntries(res.entries || []);
      setLogFile(res.log_file || '');
    } catch (err: any) {
      onNotify(err.message || '读取系统日志失败', 'error');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!open) return;
    load(level, query);
    const timer = setInterval(() => load(level, query), 4000);
    return () => clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, level, query]);

  const copyAll = async () => {
    const text = entries
      .map((e) => {
        const attrs = e.attrs
          ? ' ' +
            Object.entries(e.attrs)
              .map(([k, v]) => `${k}=${typeof v === 'object' ? JSON.stringify(v) : v}`)
              .join(' ')
          : '';
        return `${e.time} [${e.level}]${e.module ? ` (${e.module})` : ''} ${e.message}${attrs}`;
      })
      .join('\n');
    try {
      await navigator.clipboard.writeText(text);
      onNotify(`已复制 ${entries.length} 条日志到剪贴板`, 'success');
    } catch {
      onNotify('复制失败，请手动选中复制', 'error');
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="log-viewer-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-4xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-4 sm:px-5 py-3.5 border-b border-zinc-800 flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <Terminal className="w-4 h-4 text-indigo-400 shrink-0" />
          <div className="min-w-0">
            <h1 id="log-viewer-title" className="text-sm font-semibold">
              系统运行日志（实时刷新）
            </h1>
            {logFile && <p className="text-[10px] font-mono text-zinc-500 truncate">日志文件：{logFile}</p>}
          </div>
        </div>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <div className="p-4 space-y-3 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1">
            {(['ALL', 'INFO', 'WARN', 'ERROR'] as const).map((lvl) => (
              <button
                key={lvl}
                type="button"
                onClick={() => setLevel(lvl)}
                className={`px-2.5 py-1 rounded-md text-[11px] font-medium cursor-pointer ${
                  level === lvl
                    ? 'bg-indigo-600 text-white'
                    : 'bg-zinc-950 border border-zinc-800 text-zinc-400 hover:text-zinc-100'
                }`}
              >
                {lvl === 'ALL' ? '全部' : lvl}
              </button>
            ))}
          </div>

          <div className="flex items-center gap-2 flex-1 sm:flex-initial">
            <input
              type="search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="过滤模块、文件名或关键词..."
              className="flex-1 sm:w-56 rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500"
            />
            <button
              type="button"
              onClick={() => load()}
              className="p-1.5 rounded-lg border border-zinc-700 bg-zinc-950 hover:bg-zinc-800 text-zinc-300 cursor-pointer"
              title="立即刷新"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
            </button>
            <button
              type="button"
              onClick={copyAll}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-zinc-700 bg-zinc-950 hover:bg-zinc-800 text-zinc-300 cursor-pointer shrink-0"
            >
              <Copy className="w-3.5 h-3.5" /> 复制
            </button>
          </div>
        </div>

        <div className="rounded-xl border border-zinc-800 bg-zinc-950/90 max-h-[60vh] overflow-y-auto divide-y divide-zinc-800/60 font-mono text-[11px]">
          {entries.length === 0 ? (
            <div className="py-10 text-center text-zinc-500">暂无匹配的日志记录</div>
          ) : (
            entries.map((e, i) => (
              <div key={`${e.time}-${i}`} className="px-3 py-1.5 flex items-start gap-2 leading-relaxed">
                <span className="text-zinc-500 shrink-0 tabular-nums">{e.time.slice(11)}</span>
                <span
                  className={`px-1 rounded text-[10px] font-semibold shrink-0 ${
                    e.level === 'ERROR'
                      ? 'bg-rose-500/20 text-rose-300'
                      : e.level === 'WARN'
                        ? 'bg-amber-500/20 text-amber-300'
                        : 'bg-indigo-500/15 text-indigo-300'
                  }`}
                >
                  {e.level}
                </span>
                {e.module && <span className="text-zinc-400 shrink-0">[{e.module}]</span>}
                <div className="min-w-0 flex-1 break-all">
                  <span className="text-zinc-100">{e.message}</span>
                  {e.attrs && (
                    <span className="text-zinc-500 ml-2">
                      {Object.entries(e.attrs)
                        .map(([k, v]) => `${k}=${typeof v === 'object' ? JSON.stringify(v) : v}`)
                        .join(' · ')}
                    </span>
                  )}
                </div>
              </div>
            ))
          )}
        </div>
      </div>
    </dialog>
  );
}

const SCRAPE_FIELD_ITEMS: { key: string; label: string; group: 'meta' | 'media' }[] = [
  { key: 'title', label: '歌名', group: 'meta' },
  { key: 'artist', label: '艺人', group: 'meta' },
  { key: 'album', label: '专辑', group: 'meta' },
  { key: 'album_artist', label: '专辑艺人', group: 'meta' },
  { key: 'year', label: '年份', group: 'meta' },
  { key: 'track_number', label: '音轨号', group: 'meta' },
  { key: 'disc_number', label: '碟片号', group: 'meta' },
  { key: 'genre', label: '流派', group: 'meta' },
  { key: 'cover', label: '高清封面', group: 'media' },
  { key: 'lyrics', label: '同步 LRC 歌词', group: 'media' },
];

const ALL_SCRAPE_FIELDS = SCRAPE_FIELD_ITEMS.map((i) => i.key);
const META_ONLY_FIELDS = SCRAPE_FIELD_ITEMS.filter((i) => i.group === 'meta').map((i) => i.key);

export function ScrapeConfirmModal({
  open,
  onClose,
  selectedCount,
  isQueueActive,
  onConfirm,
}: {
  open: boolean;
  onClose: () => void;
  selectedCount: number;
  isQueueActive: boolean;
  onConfirm: (fields: string[]) => Promise<void> | void;
}) {
  const ref = useModalDialog(open, onClose);
  const [checked, setChecked] = useState<Set<string>>(() => new Set(ALL_SCRAPE_FIELDS));
  const [submitting, setSubmitting] = useState(false);

  // Always default to all items checked when opened
  useEffect(() => {
    if (open) {
      setChecked(new Set(ALL_SCRAPE_FIELDS));
      setSubmitting(false);
    }
  }, [open]);

  const toggle = (key: string) => {
    setChecked((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const applyPreset = (keys: string[]) => {
    setChecked(new Set(keys));
  };

  const allChecked = checked.size === ALL_SCRAPE_FIELDS.length;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (checked.size === 0) return;
    setSubmitting(true);
    try {
      // Pass empty array for full scrape (keeps default behavior) or explicit list for selective scrape
      const fields = allChecked ? [] : ALL_SCRAPE_FIELDS.filter((k) => checked.has(k));
      await onConfirm(fields);
      onClose();
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="scrape-confirm-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-lg rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between">
        <div>
          <h1 id="scrape-confirm-title" className="text-sm font-semibold">
            确认批量刮削 ({selectedCount} 首曲目)
          </h1>
          <p className="text-[11px] text-zinc-400 mt-0.5">
            选择需要刮削并写入暂存区的项目，未勾选字段将保持原值不变
          </p>
        </div>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <form onSubmit={handleSubmit} className="p-5 space-y-4 text-xs">
        {isQueueActive && (
          <div className="rounded-lg border border-indigo-500/40 bg-indigo-500/10 px-3 py-2 text-[11px] text-indigo-200 leading-relaxed">
            当前已有刮削任务正在执行中，确认后将自动去重并追加到现有队列末尾，无需等待当前批次结束。
          </div>
        )}

        {/* Quick Presets */}
        <div className="space-y-1.5">
          <div className="text-[11px] text-zinc-400">快捷选择</div>
          <div className="flex flex-wrap gap-1.5">
            {[
              { label: '全部项目', keys: ALL_SCRAPE_FIELDS },
              { label: '仅补封面', keys: ['cover'] },
              { label: '仅补歌词', keys: ['lyrics'] },
              { label: '封面 + 歌词', keys: ['cover', 'lyrics'] },
              { label: '仅基础标签', keys: META_ONLY_FIELDS },
            ].map((preset) => {
              const isMatch =
                preset.keys.length === checked.size && preset.keys.every((k) => checked.has(k));
              return (
                <button
                  key={preset.label}
                  type="button"
                  onClick={() => applyPreset(preset.keys)}
                  className={`px-2.5 py-1 rounded-lg border text-[11px] font-medium transition cursor-pointer ${
                    isMatch
                      ? 'border-indigo-500 bg-indigo-500/20 text-indigo-200'
                      : 'border-zinc-800 bg-zinc-950/60 text-zinc-300 hover:bg-zinc-800'
                  }`}
                >
                  {preset.label}
                </button>
              );
            })}
          </div>
        </div>

        {/* Field Checkboxes */}
        <div className="space-y-2">
          <div className="flex items-center justify-between text-[11px]">
            <span className="text-zinc-400">刮削项目明细（已选 {checked.size}/{ALL_SCRAPE_FIELDS.length}）</span>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => applyPreset(ALL_SCRAPE_FIELDS)}
                className="text-indigo-400 hover:underline cursor-pointer"
              >
                全选
              </button>
              <button
                type="button"
                onClick={() => setChecked(new Set())}
                className="text-zinc-400 hover:text-zinc-200 hover:underline cursor-pointer"
              >
                清空
              </button>
            </div>
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-3 gap-2">
            {SCRAPE_FIELD_ITEMS.map((item) => {
              const isOn = checked.has(item.key);
              return (
                <label
                  key={item.key}
                  className={`flex items-center gap-2 px-2.5 py-2 rounded-lg border cursor-pointer transition ${
                    isOn
                      ? 'border-indigo-500/50 bg-indigo-500/10 text-zinc-100'
                      : 'border-zinc-800 bg-zinc-950/50 text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  <input
                    type="checkbox"
                    checked={isOn}
                    onChange={() => toggle(item.key)}
                    className="accent-indigo-500"
                  />
                  <span className="truncate">{item.label}</span>
                </label>
              );
            })}
          </div>
        </div>

        <div className="flex items-center justify-end gap-2 pt-2 border-t border-zinc-800">
          <button
            type="button"
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer"
          >
            取消
          </button>
          <button
            type="submit"
            disabled={submitting || checked.size === 0 || selectedCount === 0}
            className="px-4 py-1.5 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white font-medium cursor-pointer"
          >
            {submitting
              ? '提交中...'
              : isQueueActive
                ? `追加到队列 (${selectedCount} 首)`
                : `开始刮削 (${selectedCount} 首)`}
          </button>
        </div>
      </form>
    </dialog>
  );
}

export function DeleteTracksModal({
  tracks,
  onClose,
  onDeleted,
  onNotify,
}: {
  tracks: Track[] | null;
  onClose: () => void;
  onDeleted: (deletedIds: string[]) => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const open = Boolean(tracks && tracks.length > 0);
  const ref = useModalDialog(open, onClose);
  const [deleteFile, setDeleteFile] = useState(true);
  const [deleteSidecar, setDeleteSidecar] = useState(true);
  const [cleanupEmptyDirs, setCleanupEmptyDirs] = useState(true);
  const [deleting, setDeleting] = useState(false);

  useEffect(() => {
    if (open) {
      setDeleteFile(true);
      setDeleteSidecar(true);
      setCleanupEmptyDirs(true);
      setDeleting(false);
    }
  }, [open]);

  const list = tracks || [];
  const totalBytes = list.reduce((sum, t) => sum + (t.file_size || 0), 0);

  const handleConfirm = async (e: React.FormEvent) => {
    e.preventDefault();
    if (list.length === 0) return;
    setDeleting(true);
    try {
      const ids = list.map((t) => t.id);
      const res = await api.deleteTracks({
        track_ids: ids,
        delete_file: deleteFile,
        delete_sidecar_lrc: deleteSidecar,
        cleanup_empty_dirs: cleanupEmptyDirs,
      });
      if (res.failures && res.failures.length > 0) {
        onNotify(
          `已删除 ${res.deleted_count} 首，另有 ${res.failures.length} 首失败：${res.failures[0].file} (${res.failures[0].error})`,
          'error'
        );
      } else if (deleteFile) {
        onNotify(
          `✓ 已彻底删除 ${res.deleted_files} 个音频文件${res.removed_dirs > 0 ? `并清理 ${res.removed_dirs} 个空目录` : ''}`,
          'success'
        );
      } else {
        onNotify(`已从曲库索引移除 ${res.deleted_count} 首曲目（磁盘原文件已保留）`, 'info');
      }
      const failedSet = new Set((res.failures || []).map((f) => f.track_id));
      onDeleted(ids.filter((id) => !failedSet.has(id)));
      onClose();
    } catch (err: any) {
      onNotify(err.message || '删除曲目失败', 'error');
    } finally {
      setDeleting(false);
    }
  };

  return (
    <dialog
      ref={ref}
      aria-labelledby="delete-tracks-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-lg rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between">
        <div className="flex items-center gap-2">
          <Trash2 className="w-4 h-4 text-rose-400" />
          <h1 id="delete-tracks-title" className="text-sm font-semibold">
            确认删除 ({list.length} 首曲目)
          </h1>
        </div>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <form onSubmit={handleConfirm} className="p-5 space-y-4 text-xs">
        {/* Delete Mode Selection */}
        <div className="space-y-2">
          <label
            className={`flex items-start gap-2.5 p-3 rounded-xl border cursor-pointer transition ${
              deleteFile
                ? 'border-rose-500/60 bg-rose-500/10'
                : 'border-zinc-800 bg-zinc-950/50 hover:border-zinc-700'
            }`}
          >
            <input
              type="radio"
              name="delete-mode"
              checked={deleteFile}
              onChange={() => setDeleteFile(true)}
              className="mt-0.5 accent-rose-500"
            />
            <div className="space-y-1">
              <div className="font-medium text-rose-200">彻底删除磁盘文件（不可撤销）</div>
              <p className="text-[11px] text-zinc-400 leading-relaxed">
                将永久删除 NAS/磁盘上的音频文件并同步移除索引，无法通过「提交历史」恢复。
              </p>
            </div>
          </label>

          <label
            className={`flex items-start gap-2.5 p-3 rounded-xl border cursor-pointer transition ${
              !deleteFile
                ? 'border-indigo-500/60 bg-indigo-500/10'
                : 'border-zinc-800 bg-zinc-950/50 hover:border-zinc-700'
            }`}
          >
            <input
              type="radio"
              name="delete-mode"
              checked={!deleteFile}
              onChange={() => setDeleteFile(false)}
              className="mt-0.5 accent-indigo-500"
            />
            <div className="space-y-1">
              <div className="font-medium text-zinc-200">仅从曲库索引移除（保留磁盘原文件）</div>
              <p className="text-[11px] text-zinc-400 leading-relaxed">
                不会改动磁盘上的任何文件；下次重新扫描该目录时会再次入库。
              </p>
            </div>
          </label>
        </div>

        {deleteFile && (
          <div className="flex flex-wrap gap-4 px-1 text-[11px] text-zinc-300">
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={deleteSidecar}
                onChange={(e) => setDeleteSidecar(e.target.checked)}
                className="accent-rose-500"
              />
              <span>同时删除同名 .lrc 外置歌词</span>
            </label>
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={cleanupEmptyDirs}
                onChange={(e) => setCleanupEmptyDirs(e.target.checked)}
                className="accent-rose-500"
              />
              <span>自动清理删空的上级目录</span>
            </label>
          </div>
        )}

        {/* File Preview List */}
        <div className="space-y-1.5">
          <div className="flex items-center justify-between text-[11px] text-zinc-400">
            <span>将处理以下曲目：</span>
            {totalBytes > 0 && (
              <span className="tabular-nums">共 {(totalBytes / (1024 * 1024)).toFixed(1)} MB</span>
            )}
          </div>
          <div className="max-h-44 overflow-y-auto rounded-xl border border-zinc-800 bg-zinc-950/70 divide-y divide-zinc-800/60">
            {list.slice(0, 50).map((t) => (
              <div key={t.id} className="px-3 py-1.5 flex items-center justify-between gap-2 text-[11px]">
                <div className="min-w-0">
                  <div className="text-zinc-200 truncate">{t.file_name}</div>
                  <div className="text-[10px] text-zinc-500 truncate">{t.dir_name}</div>
                </div>
                <span className="text-[10px] text-zinc-500 tabular-nums shrink-0">
                  {t.format || 'AUDIO'}
                </span>
              </div>
            ))}
            {list.length > 50 && (
              <div className="px-3 py-2 text-center text-[11px] text-zinc-500">
                ... 另有 {list.length - 50} 首曲目
              </div>
            )}
          </div>
        </div>

        <div className="flex items-center justify-end gap-2 pt-2 border-t border-zinc-800">
          <button
            type="button"
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer"
          >
            取消
          </button>
          <button
            type="submit"
            disabled={deleting || list.length === 0}
            className={`px-4 py-1.5 rounded-lg text-white font-medium disabled:opacity-40 cursor-pointer ${
              deleteFile ? 'bg-rose-600 hover:bg-rose-500' : 'bg-indigo-600 hover:bg-indigo-500'
            }`}
          >
            {deleting
              ? '删除中...'
              : deleteFile
                ? `确认彻底删除 (${list.length} 首)`
                : `确认移出索引 (${list.length} 首)`}
          </button>
        </div>
      </form>
    </dialog>
  );
}
