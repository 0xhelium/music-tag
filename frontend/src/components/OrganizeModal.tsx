import { useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  ChevronDown,
  ChevronRight,
  Folder,
  FolderOpen,
  FolderSync,
  FolderTree,
  List,
  Loader2,
  Music,
  X,
} from 'lucide-react';
import { api } from '../api';
import type { OrganizePreviewItem, OrganizePreviewResult, Track } from '../types';

interface TreeFolderNode {
  name: string;
  path: string;
  folders: TreeFolderNode[];
  files: OrganizePreviewItem[];
  totalFiles: number;
}

function buildTargetTree(items: OrganizePreviewItem[]): TreeFolderNode[] {
  type BuildNode = {
    name: string;
    path: string;
    folders: Map<string, BuildNode>;
    files: OrganizePreviewItem[];
  };

  const roots = new Map<string, BuildNode>();

  for (const item of items) {
    const rootName = item.root_name || '曲库根目录';
    let rootNode = roots.get(rootName);
    if (!rootNode) {
      rootNode = { name: rootName, path: rootName, folders: new Map(), files: [] };
      roots.set(rootName, rootNode);
    }

    const parts = item.target_rel_path.split('/').filter(Boolean);
    if (parts.length <= 1) {
      rootNode.files.push(item);
      continue;
    }

    let cur = rootNode;
    let acc = rootName;
    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      acc = `${acc}/${seg}`;
      let child = cur.folders.get(seg);
      if (!child) {
        child = { name: seg, path: acc, folders: new Map(), files: [] };
        cur.folders.set(seg, child);
      }
      cur = child;
    }
    cur.files.push(item);
  }

  const convert = (node: BuildNode): TreeFolderNode => {
    const folders = Array.from(node.folders.values())
      .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
      .map(convert);
    const files = [...node.files].sort((a, b) =>
      a.target_rel_path.localeCompare(b.target_rel_path, 'zh-CN')
    );
    const totalFiles = files.length + folders.reduce((sum, f) => sum + f.totalFiles, 0);
    return { name: node.name, path: node.path, folders, files, totalFiles };
  };

  return Array.from(roots.values())
    .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
    .map(convert);
}

const PRESETS = [
  { label: '歌手 / 专辑 / 曲号 - 歌名', tpl: '{album_artist}/{album}/{track} - {title}' },
  { label: '歌手 / 年份 - 专辑 / 曲号 - 歌名', tpl: '{album_artist}/{year} - {album}/{track} - {title}' },
  { label: '歌手 / 专辑 / 碟号 / 曲号 - 歌名', tpl: '{album_artist}/{album}/{disc}/{track} - {title}' },
  { label: '歌手 / 歌名 (散曲)', tpl: '{artist}/{title}' },
];

export function OrganizeModal({
  open,
  onClose,
  selectedTracks,
  onStaged,
  onNotify,
}: {
  open: boolean;
  onClose: () => void;
  selectedTracks: Track[];
  onStaged: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const ref = useRef<HTMLDialogElement | null>(null);
  const [template, setTemplate] = useState('{album_artist}/{album}/{track} - {title}');
  const [primaryArtistOnly, setPrimaryArtistOnly] = useState(true);
  const [conflictPolicy, setConflictPolicy] = useState<'skip' | 'rename'>('skip');
  const [previewMode, setPreviewMode] = useState<'tree' | 'list'>('tree');
  const [onlyChanges, setOnlyChanges] = useState(false);
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());

  const [loading, setLoading] = useState(false);
  const [staging, setStaging] = useState(false);
  const [preview, setPreview] = useState<OrganizePreviewResult | null>(null);
  const [error, setError] = useState('');

  useEffect(() => {
    const dlg = ref.current;
    if (!dlg) return;
    if (open && !dlg.open) dlg.showModal();
    else if (!open && dlg.open) dlg.close();
  }, [open]);

  const trackIdsKey = useMemo(() => selectedTracks.map((t) => t.id).join(','), [selectedTracks]);

  // Live Dry-Run preview whenever template / options / selection changes
  useEffect(() => {
    if (!open || selectedTracks.length === 0 || !template.trim()) {
      setPreview(null);
      return;
    }
    let cancelled = false;
    const timer = setTimeout(async () => {
      setLoading(true);
      setError('');
      try {
        const res = await api.organizePreview({
          track_ids: selectedTracks.map((t) => t.id),
          template: template.trim(),
          primary_artist_only: primaryArtistOnly,
          conflict_policy: conflictPolicy,
        });
        if (!cancelled) {
          setPreview(res);
          setCollapsed(new Set());
        }
      } catch (err: any) {
        if (!cancelled) setError(err.message || '计算迁移预览失败');
      } finally {
        if (!cancelled) setLoading(false);
      }
    }, 200);

    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [open, trackIdsKey, template, primaryArtistOnly, conflictPolicy, selectedTracks]);

  const visibleItems = useMemo(() => {
    const items = preview?.items || [];
    if (!onlyChanges) return items;
    return items.filter((i) => i.status !== 'unchanged');
  }, [preview, onlyChanges]);

  const targetTree = useMemo(() => buildTargetTree(visibleItems), [visibleItems]);

  const toggleFolder = (p: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(p)) next.delete(p);
      else next.add(p);
      return next;
    });
  };

  const handleStageOrganize = async () => {
    if (!preview || preview.move_count === 0) return;
    setStaging(true);
    try {
      const res = await api.organizeStage({
        track_ids: selectedTracks.map((t) => t.id),
        template: template.trim(),
        primary_artist_only: primaryArtistOnly,
        conflict_policy: conflictPolicy,
      });
      onStaged();
      onNotify(
        `已将 ${res.staged_count} 首曲目的目录归档方案加入暂存区（未改盘，请点顶部「提交变更」落盘）`,
        'success'
      );
      onClose();
    } catch (err: any) {
      onNotify(err.message || '暂存归档方案失败', 'error');
    } finally {
      setStaging(false);
    }
  };

  const renderTree = (nodes: TreeFolderNode[], depth = 0) =>
    nodes.map((node) => {
      const isCollapsed = collapsed.has(node.path);
      return (
        <div key={node.path}>
          <button
            type="button"
            onClick={() => toggleFolder(node.path)}
            style={{ paddingLeft: `${depth * 14 + 8}px` }}
            className="w-full flex items-center gap-1.5 pr-3 py-1 text-left text-xs hover:bg-zinc-900/80 text-zinc-200 cursor-pointer"
          >
            {isCollapsed ? (
              <ChevronRight className="w-3.5 h-3.5 text-zinc-500 shrink-0" />
            ) : (
              <ChevronDown className="w-3.5 h-3.5 text-zinc-500 shrink-0" />
            )}
            {isCollapsed ? (
              <Folder className="w-3.5 h-3.5 text-indigo-400 shrink-0" />
            ) : (
              <FolderOpen className="w-3.5 h-3.5 text-indigo-400 shrink-0" />
            )}
            <span className="font-medium truncate">{node.name}</span>
            <span className="ml-auto text-[10px] tabular-nums text-zinc-500 shrink-0">
              {node.totalFiles} 首
            </span>
          </button>

          {!isCollapsed && (
            <div>
              {renderTree(node.folders, depth + 1)}
              {node.files.map((f) => {
                const fileName = f.target_rel_path.split('/').pop() || f.target_rel_path;
                return (
                  <div
                    key={f.track_id}
                    style={{ paddingLeft: `${(depth + 1) * 14 + 22}px` }}
                    className="flex items-center justify-between gap-2 pr-3 py-1 text-[11px] hover:bg-zinc-900/50"
                    title={`原路径: ${f.orig_rel_path}${f.conflict_msg ? `\n${f.conflict_msg}` : ''}`}
                  >
                    <div className="flex items-center gap-1.5 min-w-0">
                      <Music className="w-3 h-3 text-zinc-500 shrink-0" />
                      <span
                        className={`truncate font-mono ${
                          f.status === 'move'
                            ? 'text-emerald-300'
                            : f.status === 'conflict_rename'
                              ? 'text-amber-300'
                              : f.status === 'conflict_skip'
                                ? 'text-rose-300 line-through'
                                : 'text-zinc-400'
                        }`}
                      >
                        {fileName}
                      </span>
                    </div>
                    <StatusTag item={f} />
                  </div>
                );
              })}
            </div>
          )}
        </div>
      );
    });

  return (
    <dialog
      ref={ref}
      onClose={(e) => {
        e.currentTarget.returnValue = '';
        onClose();
      }}
      aria-labelledby="organize-modal-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-3xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-4 sm:px-5 py-3.5 border-b border-zinc-800 flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <FolderSync className="w-4 h-4 text-indigo-400 shrink-0" />
          <h1 id="organize-modal-title" className="text-sm font-semibold truncate">
            按歌手 / 专辑整理归档目录（已选 {selectedTracks.length} 首）
          </h1>
        </div>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <div className="p-4 sm:p-5 space-y-4 text-xs max-h-[82vh] overflow-y-auto">
        {/* Template & Presets */}
        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-1.5">
            <span className="font-medium text-zinc-200">目标目录模板（相对于所属曲库根目录）</span>
            <div className="flex flex-wrap gap-1">
              {PRESETS.map((p) => (
                <button
                  key={p.tpl}
                  type="button"
                  onClick={() => setTemplate(p.tpl)}
                  className={`px-2 py-0.5 rounded border text-[10px] cursor-pointer transition ${
                    template === p.tpl
                      ? 'border-indigo-500 bg-indigo-500/20 text-indigo-200'
                      : 'border-zinc-700 bg-zinc-950 text-zinc-400 hover:text-zinc-100'
                  }`}
                >
                  {p.label}
                </button>
              ))}
            </div>
          </div>

          <input
            type="text"
            value={template}
            onChange={(e) => setTemplate(e.target.value)}
            placeholder="{album_artist}/{album}/{track} - {title}"
            className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 font-mono text-xs text-zinc-100 focus:outline-none focus:border-indigo-500"
          />

          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <label className="inline-flex items-center gap-1.5 text-zinc-300 cursor-pointer">
              <input
                type="checkbox"
                checked={primaryArtistOnly}
                onChange={(e) => setPrimaryArtistOnly(e.target.checked)}
                className="accent-indigo-500"
              />
              <span>多艺人目录仅取主艺人（如「周杰伦 / 费玉清」→「周杰伦」）</span>
            </label>

            <div className="flex items-center gap-2">
              <span className="text-zinc-400">同名冲突：</span>
              <select
                value={conflictPolicy}
                onChange={(e) => setConflictPolicy(e.target.value as 'skip' | 'rename')}
                className="rounded-lg border border-zinc-700 bg-zinc-950 px-2 py-1 text-xs text-zinc-100"
              >
                <option value="skip">跳过（不覆盖，推荐）</option>
                <option value="rename">自动追加编号 (2)</option>
              </select>
            </div>
          </div>
        </div>

        {/* Live Preview Header & Mode Switcher */}
        <div className="rounded-xl border border-zinc-800 bg-zinc-950/60 overflow-hidden">
          <div className="px-3 py-2 border-b border-zinc-800 bg-zinc-900/60 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() => setPreviewMode('tree')}
                className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11px] font-medium cursor-pointer transition ${
                  previewMode === 'tree'
                    ? 'bg-indigo-600 text-white'
                    : 'text-zinc-400 hover:text-zinc-100 hover:bg-zinc-800'
                }`}
              >
                <FolderTree className="w-3.5 h-3.5" /> 迁移后目录树预览
              </button>
              <button
                type="button"
                onClick={() => setPreviewMode('list')}
                className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11px] font-medium cursor-pointer transition ${
                  previewMode === 'list'
                    ? 'bg-indigo-600 text-white'
                    : 'text-zinc-400 hover:text-zinc-100 hover:bg-zinc-800'
                }`}
              >
                <List className="w-3.5 h-3.5" /> 逐首路径对照 (Diff)
              </button>
            </div>

            <div className="flex flex-wrap items-center gap-3 text-[11px] tabular-nums">
              {preview && (
                <>
                  <span className="text-emerald-400">
                    将迁移 <strong>{preview.move_count}</strong>
                  </span>
                  <span className="text-zinc-400">
                    未变 <strong>{preview.unchanged_count}</strong>
                  </span>
                  {preview.conflict_count > 0 && (
                    <span className="text-amber-400 inline-flex items-center gap-0.5">
                      <AlertTriangle className="w-3 h-3" /> 冲突 <strong>{preview.conflict_count}</strong>
                    </span>
                  )}
                </>
              )}
              <label className="inline-flex items-center gap-1 text-zinc-400 cursor-pointer">
                <input
                  type="checkbox"
                  checked={onlyChanges}
                  onChange={(e) => setOnlyChanges(e.target.checked)}
                  className="accent-indigo-500"
                />
                <span>仅看变更</span>
              </label>
            </div>
          </div>

          <div className="max-h-72 overflow-y-auto py-1.5">
            {loading ? (
              <div className="py-10 flex items-center justify-center gap-2 text-zinc-400">
                <Loader2 className="w-4 h-4 animate-spin text-indigo-400" /> 正在计算迁移目标树与冲突检查...
              </div>
            ) : error ? (
              <div className="p-4 text-rose-300 text-center">{error}</div>
            ) : visibleItems.length === 0 ? (
              <div className="py-10 text-center text-zinc-500">
                {preview ? '所选曲目均已在目标目录位置，无需迁移。' : '请输入模板以预览迁移效果。'}
              </div>
            ) : previewMode === 'tree' ? (
              <div>{renderTree(targetTree)}</div>
            ) : (
              <div className="divide-y divide-zinc-800/70">
                {visibleItems.map((it) => (
                  <div key={it.track_id} className="px-3 py-2 space-y-1 text-[11px]">
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono text-zinc-400 truncate" title={it.orig_rel_path}>
                        {it.orig_rel_path}
                      </span>
                      <StatusTag item={it} />
                    </div>
                    <div className="flex items-center gap-1.5 font-mono">
                      <ArrowRight className="w-3 h-3 text-indigo-400 shrink-0" />
                      <span
                        className={`truncate ${
                          it.status === 'move'
                            ? 'text-emerald-300'
                            : it.status === 'conflict_rename'
                              ? 'text-amber-300'
                              : it.status === 'conflict_skip'
                                ? 'text-rose-300 line-through'
                                : 'text-zinc-500'
                        }`}
                        title={it.target_rel_path}
                      >
                        {it.target_rel_path}
                      </span>
                    </div>
                    {it.conflict_msg && (
                      <div className="text-[10px] text-amber-300/90">{it.conflict_msg}</div>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 pt-1 text-[11px] text-zinc-500">
          <span>说明：先写入暂存区不改盘；提交时原子移动、同步迁移同名 .lrc 歌词并清理旧空目录，且支持在「提交历史」一键迁回。</span>
          <div className="flex items-center gap-2 ml-auto">
            <button
              type="button"
              onClick={onClose}
              className="px-3.5 py-2 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer"
            >
              取消
            </button>
            <button
              type="button"
              disabled={staging || loading || !preview || preview.move_count === 0}
              onClick={handleStageOrganize}
              className="px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white font-medium cursor-pointer"
            >
              {staging ? '暂存中...' : `加入暂存区 (${preview?.move_count || 0} 首)`}
            </button>
          </div>
        </div>
      </div>
    </dialog>
  );
}

function StatusTag({ item }: { item: OrganizePreviewItem }) {
  switch (item.status) {
    case 'move':
      return (
        <span className="px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-300 text-[10px] shrink-0">
          将迁移
        </span>
      );
    case 'conflict_rename':
      return (
        <span className="px-1.5 py-0.5 rounded bg-amber-500/15 text-amber-300 text-[10px] shrink-0">
          冲突·自动编号
        </span>
      );
    case 'conflict_skip':
      return (
        <span className="px-1.5 py-0.5 rounded bg-rose-500/15 text-rose-300 text-[10px] shrink-0">
          冲突·跳过
        </span>
      );
    default:
      return (
        <span className="px-1.5 py-0.5 rounded bg-zinc-800 text-zinc-400 text-[10px] shrink-0">
          位置不变
        </span>
      );
  }
}
