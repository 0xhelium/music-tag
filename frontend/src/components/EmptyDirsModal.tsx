import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  CheckCircle2,
  FolderX,
  Loader2,
  RefreshCw,
  ShieldCheck,
  Trash2,
  X,
} from 'lucide-react';
import { api } from '../api';
import type { EmptyDirCandidate, LibraryRoot } from '../types';

export function EmptyDirsModal({
  open,
  commitBusy = false,
  onClose,
  onCleaned,
  onNotify,
}: {
  open: boolean;
  commitBusy?: boolean;
  onClose: () => void;
  onCleaned: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const dlgRef = useRef<HTMLDialogElement | null>(null);
  const [roots, setRoots] = useState<LibraryRoot[]>([]);
  const [rootFilter, setRootFilter] = useState('');
  const [includeNonAudio, setIncludeNonAudio] = useState(false);
  const [loading, setLoading] = useState(false);
  const [cleaning, setCleaning] = useState(false);
  const [dirs, setDirs] = useState<EmptyDirCandidate[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());

  useEffect(() => {
    const dlg = dlgRef.current;
    if (!dlg) return;
    if (open && !dlg.open) dlg.showModal();
    else if (!open && dlg.open) dlg.close();
  }, [open]);

  const scan = useCallback(
    async (rid: string, incNonAudio: boolean) => {
      setLoading(true);
      try {
        const res = await api.previewEmptyDirs(rid || undefined, incNonAudio);
        const list = res.dirs || [];
        setDirs(list);
        setSelected(new Set(list.map((d) => d.path)));
      } catch (err: any) {
        onNotify(err.message || '扫描空目录失败', 'error');
      } finally {
        setLoading(false);
      }
    },
    [onNotify]
  );

  useEffect(() => {
    if (!open) return;
    api
      .listRoots()
      .then((res) => setRoots(res.roots || []))
      .catch(() => {});
    scan(rootFilter, includeNonAudio);
  }, [open, rootFilter, includeNonAudio, scan]);

  const allChecked = dirs.length > 0 && dirs.every((d) => selected.has(d.path));

  const selectedPaths = useMemo(
    () => dirs.filter((d) => selected.has(d.path)).map((d) => d.path),
    [dirs, selected]
  );

  const toggleAll = () => {
    if (allChecked) setSelected(new Set());
    else setSelected(new Set(dirs.map((d) => d.path)));
  };

  const toggleOne = (p: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(p)) next.delete(p);
      else next.add(p);
      return next;
    });
  };

  const handleClean = async () => {
    if (selectedPaths.length === 0) return;
    setCleaning(true);
    try {
      const res = await api.cleanEmptyDirs(selectedPaths, includeNonAudio);
      onCleaned();
      if (res.skipped && res.skipped.length > 0) {
        onNotify(
          `已清理 ${res.removed_count} 个空目录，另有 ${res.skipped.length} 个目录因非空或受保护已跳过`,
          res.removed_count > 0 ? 'info' : 'error'
        );
      } else {
        onNotify(`✓ 已成功清理 ${res.removed_count} 个空目录`, 'success');
      }
      await scan(rootFilter, includeNonAudio);
    } catch (err: any) {
      onNotify(err.message || '清理空目录失败', 'error');
    } finally {
      setCleaning(false);
    }
  };

  return (
    <dialog
      ref={dlgRef}
      onClose={(e) => {
        e.currentTarget.returnValue = '';
        onClose();
      }}
      aria-labelledby="empty-dirs-title"
      className="m-auto w-full max-w-[calc(100vw-1rem)] sm:max-w-2xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl overflow-hidden"
    >
      {/* Header */}
      <div className="px-5 py-3.5 border-b border-zinc-800 flex items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="w-8 h-8 rounded-xl bg-amber-500/15 border border-amber-500/30 flex items-center justify-center shrink-0">
            <FolderX className="w-4 h-4 text-amber-400" />
          </div>
          <div className="min-w-0">
            <h1 id="empty-dirs-title" className="text-sm font-semibold truncate">
              扫描与清理空目录
            </h1>
            <p className="text-[11px] text-zinc-400 truncate">
              自底向上递归检测空子目录，清理前再次实时校验，绝不删除曲库根目录或含音频的目录
            </p>
          </div>
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          <button
            type="button"
            disabled={loading}
            onClick={() => scan(rootFilter, includeNonAudio)}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-700 bg-zinc-950/60 hover:bg-zinc-800 text-zinc-300 disabled:opacity-40 cursor-pointer"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
            <span className="hidden sm:inline">重新扫描</span>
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

      {/* Filter & Mode Controls */}
      <div className="px-5 py-3 border-b border-zinc-800/80 bg-zinc-950/50 space-y-2 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 flex-wrap">
            {roots.length > 1 && (
              <select
                value={rootFilter}
                onChange={(e) => setRootFilter(e.target.value)}
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1 text-xs text-zinc-200"
              >
                <option value="">全部曲库目录 ({roots.length})</option>
                {roots.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name}
                  </option>
                ))}
              </select>
            )}
            <label className="inline-flex items-center gap-1.5 text-[11px] text-zinc-200 cursor-pointer">
              <input
                type="checkbox"
                checked={includeNonAudio}
                onChange={(e) => setIncludeNonAudio(e.target.checked)}
                className="accent-amber-500"
              />
              <span>包含无音频且仅残留封面/歌词（.jpg / .png / .lrc / .nfo）的目录</span>
            </label>
          </div>

          <div className="flex items-center gap-2 text-[11px] text-zinc-400 tabular-nums">
            <span>
              发现 <span className="text-amber-300 font-semibold">{dirs.length}</span> 个空目录
            </span>
            {dirs.length > 0 && (
              <button
                type="button"
                onClick={toggleAll}
                className="text-indigo-400 hover:underline cursor-pointer"
              >
                {allChecked ? '取消全选' : '全选'}
              </button>
            )}
          </div>
        </div>
      </div>

      {/* Candidate List */}
      <div className="p-4 max-h-[52vh] overflow-y-auto space-y-1.5 bg-zinc-950/30">
        {loading ? (
          <div className="py-14 flex flex-col items-center justify-center gap-2 text-xs text-zinc-400">
            <Loader2 className="w-6 h-6 animate-spin text-amber-400" />
            <span>正在递归扫描曲库空目录...</span>
          </div>
        ) : dirs.length === 0 ? (
          <div className="py-14 flex flex-col items-center justify-center text-center gap-2">
            <CheckCircle2 className="w-10 h-10 text-emerald-400" />
            <div className="text-sm font-medium text-zinc-200">非常整洁，未发现可清理的空目录！</div>
            {!includeNonAudio && (
              <p className="text-xs text-zinc-500 max-w-md">
                如果整理归档后有只剩 <code className="font-mono">folder.jpg</code> /{' '}
                <code className="font-mono">artist.jpg</code> / <code className="font-mono">.lrc</code>{' '}
                的旧目录，可勾选上方「包含无音频且仅残留封面/歌词」再次扫描。
              </p>
            )}
          </div>
        ) : (
          dirs.map((d) => {
            const checked = selected.has(d.path);
            return (
              <label
                key={d.path}
                className={`flex items-start gap-2.5 px-3 py-2 rounded-xl border transition cursor-pointer ${
                  checked
                    ? 'border-amber-500/40 bg-zinc-900/80'
                    : 'border-zinc-800 bg-zinc-950/40 opacity-60'
                }`}
              >
                <input
                  type="checkbox"
                  checked={checked}
                  onChange={() => toggleOne(d.path)}
                  className="accent-amber-500 mt-0.5 shrink-0"
                />
                <div className="min-w-0 flex-1 space-y-0.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-mono text-zinc-100 break-all">{d.rel_path}</span>
                    <span className="px-1.5 py-0.5 rounded text-[10px] bg-zinc-800 text-zinc-300 shrink-0">
                      {d.reason}
                    </span>
                  </div>
                  {d.leftover_files && d.leftover_files.length > 0 && (
                    <div className="text-[10px] text-amber-300/80 truncate">
                      内含残留文件：{d.leftover_files.join('、')}
                    </div>
                  )}
                </div>
              </label>
            );
          })
        )}
      </div>

      {/* Footer */}
      <div className="px-5 py-3 border-t border-zinc-800 bg-zinc-900 flex flex-wrap items-center justify-between gap-3 text-xs">
        <div className="inline-flex items-center gap-1.5 text-[11px] text-zinc-400">
          <ShieldCheck className="w-3.5 h-3.5 text-emerald-400 shrink-0" />
          <span>严格保护曲库根目录、隐藏目录与任何含音频文件的目录</span>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <button
            type="button"
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer"
          >
            关闭
          </button>
          <button
            type="button"
            disabled={cleaning || commitBusy || selectedPaths.length === 0}
            onClick={handleClean}
            className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-amber-500 hover:bg-amber-400 disabled:opacity-35 text-slate-950 font-medium cursor-pointer"
          >
            {cleaning ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Trash2 className="w-3.5 h-3.5" />}
            {cleaning ? '清理中...' : `清理选中目录 (${selectedPaths.length})`}
          </button>
        </div>
      </div>
    </dialog>
  );
}
