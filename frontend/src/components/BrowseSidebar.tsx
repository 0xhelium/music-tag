import { useMemo, useState } from 'react';
import {
  AlertTriangle,
  Bot,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  ChevronsDownUp,
  ChevronsUpDown,
  Disc3,
  FileWarning,
  Folder,
  FolderOpen,
  FolderTree,
  FolderX,
  Image,
  ImageOff,
  Inbox,
  LayoutGrid,
  Library,
  Mic2,
  Music,
  Search,
  Sparkles,
  XCircle,
} from 'lucide-react';
import { api } from '../api';
import type {
  BrowseDimension,
  DirFacet,
  LibraryFacets,
  LibraryStats,
  SmartView,
} from '../types';

interface FolderTreeNode {
  name: string;
  fullPath: string;
  trackCount: number;
  stagedCount: number;
  children: FolderTreeNode[];
}

function buildFolderTree(dirs: DirFacet[]): FolderTreeNode[] {
  const rootMap = new Map<string, FolderTreeNode>();

  const ensureNode = (
    parentMap: Map<string, FolderTreeNode>,
    name: string,
    fullPath: string
  ): FolderTreeNode => {
    let node = parentMap.get(name);
    if (!node) {
      node = { name, fullPath, trackCount: 0, stagedCount: 0, children: [] };
      parentMap.set(name, node);
    }
    return node;
  };

  // Build map-based tree first, then convert recursively
  type BuildNode = {
    name: string;
    fullPath: string;
    trackCount: number;
    stagedCount: number;
    children: Map<string, BuildNode>;
  };

  const top = new Map<string, BuildNode>();
  for (const d of dirs) {
    const parts = d.path.split('/').filter(Boolean);
    if (parts.length === 0) continue;
    let curMap = top;
    let acc = '';
    for (const seg of parts) {
      acc = acc ? `${acc}/${seg}` : seg;
      let node = curMap.get(seg);
      if (!node) {
        node = {
          name: seg,
          fullPath: acc,
          trackCount: 0,
          stagedCount: 0,
          children: new Map(),
        };
        curMap.set(seg, node);
      }
      node.trackCount += d.track_count;
      node.stagedCount += d.staged_count;
      curMap = node.children;
    }
  }

  const toSortedArray = (m: Map<string, BuildNode>): FolderTreeNode[] =>
    Array.from(m.values())
      .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
      .map((n) => ({
        name: n.name,
        fullPath: n.fullPath,
        trackCount: n.trackCount,
        stagedCount: n.stagedCount,
        children: toSortedArray(n.children),
      }));

  void ensureNode;
  void rootMap;
  return toSortedArray(top);
}

interface Props {
  dimension: BrowseDimension;
  onDimensionChange: (d: BrowseDimension) => void;
  stats: LibraryStats;
  facets: LibraryFacets;
  view: SmartView;
  activeDirPrefix: string;
  activeAlbum: string;
  activeArtist: string;
  onSelectView: (v: SmartView) => void;
  onSelectDirPrefix: (prefix: string) => void;
  onSelectAlbum: (album: string) => void;
  onSelectArtist: (artist: string) => void;
  onBatchScrapeArtists?: () => void;
  onOpenArtistMerge?: () => void;
  onOpenEmptyDirs?: () => void;
  mobileVisible?: boolean;
}

export function BrowseSidebar({
  dimension,
  onDimensionChange,
  stats,
  facets,
  view,
  activeDirPrefix,
  activeAlbum,
  activeArtist,
  onSelectView,
  onSelectDirPrefix,
  onSelectAlbum,
  onSelectArtist,
  onBatchScrapeArtists,
  onOpenArtistMerge,
  onOpenEmptyDirs,
  mobileVisible = false,
}: Props) {
  const [filterText, setFilterText] = useState('');
  const [collapsedDirs, setCollapsedDirs] = useState<Set<string>>(new Set());

  const folderTree = useMemo(() => buildFolderTree(facets.dirs || []), [facets.dirs]);

  const allParentPaths = useMemo(() => {
    const out: string[] = [];
    const walk = (nodes: FolderTreeNode[]) => {
      for (const n of nodes) {
        if (n.children.length > 0) {
          out.push(n.fullPath);
          walk(n.children);
        }
      }
    };
    walk(folderTree);
    return out;
  }, [folderTree]);

  const allCollapsed = allParentPaths.length > 0 && allParentPaths.every((p) => collapsedDirs.has(p));

  const filteredAlbums = useMemo(() => {
    const q = filterText.trim().toLowerCase();
    const list = facets.albums || [];
    if (!q) return list;
    return list.filter(
      (a) =>
        (a.album || '未分类专辑').toLowerCase().includes(q) ||
        a.album_artist.toLowerCase().includes(q)
    );
  }, [facets.albums, filterText]);

  const filteredArtists = useMemo(() => {
    const q = filterText.trim().toLowerCase();
    const list = facets.artists || [];
    if (!q) return list;
    return list.filter((a) => (a.artist || '未知艺人').toLowerCase().includes(q));
  }, [facets.artists, filterText]);

  const toggleCollapse = (path: string) => {
    setCollapsedDirs((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  };

  const dimTabs: { id: BrowseDimension; label: string; icon: any }[] = [
    { id: 'views', label: '视图', icon: LayoutGrid },
    { id: 'tree', label: '目录树', icon: FolderTree },
    { id: 'albums', label: '专辑', icon: Disc3 },
    { id: 'artists', label: '歌手', icon: Mic2 },
  ];

  const navItems: { id: SmartView; label: string; count: number; icon: any; tone?: string }[] = [
    { id: 'all', label: '全部曲目', count: stats.total, icon: Library },
    { id: 'inbox', label: '收件箱 (新入库)', count: stats.inbox, icon: Inbox },
    { id: 'staged', label: '已暂存待提交', count: stats.staged, icon: CheckCircle2, tone: 'text-emerald-400' },
    { id: 'review', label: '需人工审核', count: stats.review, icon: AlertTriangle, tone: 'text-amber-400' },
    { id: 'failed', label: '失败待修复', count: stats.failed, icon: XCircle, tone: 'text-rose-400' },
    { id: 'mismatch', label: '文件名/标签冲突', count: stats.mismatch, icon: FileWarning, tone: 'text-amber-400' },
    { id: 'missing_cover', label: '缺封面', count: stats.missing_cover, icon: ImageOff },
    { id: 'low_res_cover', label: '低画质封面', count: stats.low_res_cover, icon: Image, tone: 'text-amber-400' },
    { id: 'missing_lyrics', label: '缺歌词', count: stats.missing_lyrics, icon: Music },
  ];

  const renderTreeNodes = (nodes: FolderTreeNode[], depth = 0) => {
    const q = filterText.trim().toLowerCase();
    return nodes.map((node) => {
      const hasChildren = node.children.length > 0;
      const isExpanded = !collapsedDirs.has(node.fullPath) || Boolean(q);
      const active = activeDirPrefix === node.fullPath;

      // Filter matching if search active
      if (q) {
        const selfMatch = node.fullPath.toLowerCase().includes(q);
        const childMatches = hasMatchingDescendant(node, q);
        if (!selfMatch && !childMatches) return null;
      }

      return (
        <div key={node.fullPath}>
          <div
            style={{ paddingLeft: `${depth * 12 + 6}px` }}
            className={`group flex items-center gap-1 pr-2 py-1.5 rounded-lg text-xs transition cursor-pointer ${
              active
                ? 'bg-indigo-500/15 text-indigo-200 font-medium'
                : 'text-zinc-400 hover:text-zinc-100 hover:bg-zinc-900'
            }`}
            onClick={() => onSelectDirPrefix(active ? '' : node.fullPath)}
            title={node.fullPath}
          >
            {hasChildren ? (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  toggleCollapse(node.fullPath);
                }}
                className="p-0.5 rounded hover:bg-zinc-800 text-zinc-500 shrink-0 cursor-pointer"
                aria-label={isExpanded ? '折叠目录' : '展开目录'}
              >
                {isExpanded ? <ChevronDown className="w-3 h-3" /> : <ChevronRight className="w-3 h-3" />}
              </button>
            ) : (
              <span className="w-4 shrink-0" />
            )}
            {active || (hasChildren && isExpanded) ? (
              <FolderOpen className="w-3.5 h-3.5 shrink-0 text-indigo-400" />
            ) : (
              <Folder className="w-3.5 h-3.5 shrink-0 text-zinc-500" />
            )}
            <span className="truncate flex-1">{node.name}</span>
            {node.stagedCount > 0 && (
              <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 shrink-0" title={`含 ${node.stagedCount} 首已暂存`} />
            )}
            <span className="text-[10px] tabular-nums text-zinc-500 shrink-0">{node.trackCount}</span>
          </div>
          {hasChildren && isExpanded && renderTreeNodes(node.children, depth + 1)}
        </div>
      );
    });
  };

  return (
    <aside
      className={`${
        mobileVisible ? 'flex flex-1' : 'hidden'
      } md:flex md:col-span-3 lg:col-span-2 flex-col border-r border-zinc-800/80 bg-zinc-950/60 min-h-0 overflow-hidden`}
    >
      {/* 4-Dimension Switcher */}
      <div className="shrink-0 p-2 border-b border-zinc-800/80 bg-zinc-900/50">
        <div
          role="tablist"
          aria-label="曲库浏览维度"
          className="grid grid-cols-4 gap-1 p-1 rounded-lg bg-zinc-950/80 border border-zinc-800/80"
        >
          {dimTabs.map((d) => {
            const Icon = d.icon;
            const active = dimension === d.id;
            return (
              <button
                key={d.id}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => {
                  onDimensionChange(d.id);
                  setFilterText('');
                }}
                className={`flex flex-col items-center justify-center gap-0.5 py-1.5 px-1 rounded-md text-[10px] font-medium transition cursor-pointer ${
                  active
                    ? 'bg-indigo-600 text-white shadow-sm'
                    : 'text-zinc-400 hover:text-zinc-100 hover:bg-zinc-900'
                }`}
                title={`按${d.label}浏览`}
              >
                <Icon className="w-3.5 h-3.5" />
                <span className="truncate">{d.label}</span>
              </button>
            );
          })}
        </div>

        {dimension !== 'views' && (
          <div className="relative mt-2">
            <Search className="w-3 h-3 text-zinc-500 absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="search"
              value={filterText}
              onChange={(e) => setFilterText(e.target.value)}
              placeholder={
                dimension === 'tree'
                  ? '过滤目录...'
                  : dimension === 'albums'
                    ? '过滤专辑 / 艺人...'
                    : '过滤歌手...'
              }
              className="w-full rounded-md border border-zinc-800 bg-zinc-950 pl-7 pr-2 py-1 text-[11px] text-zinc-100 placeholder:text-zinc-500 focus:outline-none focus:border-indigo-500"
            />
          </div>
        )}
      </div>

      {/* Dimension Content */}
      <div className="flex-1 overflow-y-auto p-2 space-y-1">
        {dimension === 'views' && (
          <>
            <div className="px-2 pb-1 text-[10px] font-semibold uppercase tracking-wider text-zinc-500">
              智能视图
            </div>
            {navItems.map((item) => {
              const Icon = item.icon;
              const active = view === item.id && !activeDirPrefix && !activeAlbum && !activeArtist;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => onSelectView(item.id)}
                  className={`w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg text-xs transition cursor-pointer ${
                    active
                      ? 'bg-indigo-500/15 text-indigo-200 font-medium'
                      : 'text-zinc-400 hover:text-zinc-100 hover:bg-zinc-900'
                  }`}
                >
                  <span className="flex items-center gap-2 min-w-0 truncate">
                    <Icon className={`w-3.5 h-3.5 shrink-0 ${item.tone || ''}`} />
                    <span className="truncate">{item.label}</span>
                  </span>
                  <span className="text-[11px] tabular-nums text-zinc-500">{item.count}</span>
                </button>
              );
            })}
          </>
        )}

        {dimension === 'tree' && (
          <>
            <div className="px-2 pb-1 flex items-center justify-between gap-1 text-[10px] font-semibold uppercase tracking-wider text-zinc-500">
              <span>目录树 ({facets.dirs?.length || 0})</span>
              <div className="flex items-center gap-1 normal-case font-normal">
                {allParentPaths.length > 0 && (
                  <>
                    <button
                      type="button"
                      onClick={() => setCollapsedDirs(new Set())}
                      disabled={collapsedDirs.size === 0}
                      className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded hover:bg-zinc-800 text-zinc-400 hover:text-zinc-100 disabled:opacity-35 cursor-pointer"
                      title="全部展开目录树"
                    >
                      <ChevronsUpDown className="w-3 h-3" /> 展开
                    </button>
                    <button
                      type="button"
                      onClick={() => setCollapsedDirs(new Set(allParentPaths))}
                      disabled={allCollapsed}
                      className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded hover:bg-zinc-800 text-zinc-400 hover:text-zinc-100 disabled:opacity-35 cursor-pointer"
                      title="全部折叠目录树"
                    >
                      <ChevronsDownUp className="w-3 h-3" /> 折叠
                    </button>
                  </>
                )}
                {onOpenEmptyDirs && (
                  <button
                    type="button"
                    onClick={onOpenEmptyDirs}
                    className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded bg-amber-500/15 hover:bg-amber-500/25 text-amber-300 cursor-pointer"
                    title="扫描并安全清理曲库中的空子目录"
                  >
                    <FolderX className="w-2.5 h-2.5" /> 清理空目录
                  </button>
                )}
                {activeDirPrefix && (
                  <button
                    type="button"
                    onClick={() => onSelectDirPrefix('')}
                    className="text-indigo-400 hover:underline px-1 cursor-pointer"
                  >
                    全部
                  </button>
                )}
              </div>
            </div>
            {folderTree.length === 0 ? (
              <div className="px-2 py-4 text-center text-[11px] text-zinc-500">暂无目录</div>
            ) : (
              renderTreeNodes(folderTree)
            )}
          </>
        )}

        {dimension === 'albums' && (
          <>
            <div className="px-2 pb-1 flex items-center justify-between text-[10px] font-semibold uppercase tracking-wider text-zinc-500">
              <span>专辑 ({filteredAlbums.length})</span>
              {activeAlbum && (
                <button
                  type="button"
                  onClick={() => onSelectAlbum('')}
                  className="text-indigo-400 hover:underline normal-case font-normal cursor-pointer"
                >
                  全部
                </button>
              )}
            </div>
            {filteredAlbums.length === 0 ? (
              <div className="px-2 py-4 text-center text-[11px] text-zinc-500">无匹配专辑</div>
            ) : (
              filteredAlbums.map((alb) => {
                const key = alb.album || '__EMPTY__';
                const active = activeAlbum === key;
                return (
                  <button
                    key={key}
                    type="button"
                    onClick={() => onSelectAlbum(active ? '' : key)}
                    className={`w-full flex items-center gap-2 px-2 py-1.5 rounded-lg text-left transition cursor-pointer ${
                      active
                        ? 'bg-indigo-500/15 text-indigo-200'
                        : 'text-zinc-300 hover:bg-zinc-900'
                    }`}
                  >
                    <div className="w-8 h-8 rounded bg-zinc-900 border border-zinc-800 overflow-hidden shrink-0 flex items-center justify-center">
                      {alb.has_cover && alb.sample_track_id ? (
                        <img
                          src={`/api/tracks/${encodeURIComponent(alb.sample_track_id)}/cover`}
                          alt=""
                          loading="lazy"
                          className="w-full h-full object-cover"
                        />
                      ) : (
                        <Disc3 className="w-4 h-4 text-zinc-600" />
                      )}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="text-xs font-medium truncate">
                        {alb.album || '未分类专辑'}
                      </div>
                      <div className="text-[10px] text-zinc-500 truncate">
                        {alb.album_artist || '未知艺人'}
                        {alb.year ? ` · ${alb.year}` : ''}
                      </div>
                    </div>
                    <div className="flex flex-col items-end shrink-0 gap-0.5">
                      <span className="text-[10px] tabular-nums text-zinc-500">{alb.track_count}</span>
                      {alb.staged_count > 0 && (
                        <span className="w-1.5 h-1.5 rounded-full bg-emerald-400" title={`已暂存 ${alb.staged_count} 首`} />
                      )}
                    </div>
                  </button>
                );
              })
            )}
          </>
        )}

        {dimension === 'artists' && (
          <>
            <div className="px-2 pb-1 flex items-center justify-between gap-1 text-[10px] font-semibold uppercase tracking-wider text-zinc-500">
              <span>歌手 ({filteredArtists.length})</span>
              <div className="flex items-center gap-1 normal-case font-normal">
                {onOpenArtistMerge && (
                  <button
                    type="button"
                    onClick={onOpenArtistMerge}
                    className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded bg-violet-500/15 hover:bg-violet-500/25 text-violet-300 cursor-pointer"
                    title="AI 与规则智能检测同人不同名歌手（如 邓紫棋 / G.E.M.邓紫棋），一键批量规范合并"
                  >
                    <Bot className="w-2.5 h-2.5" /> AI去重
                  </button>
                )}
                {onBatchScrapeArtists && filteredArtists.some((a) => a.artist && !a.has_avatar) && (
                  <button
                    type="button"
                    onClick={onBatchScrapeArtists}
                    className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded bg-indigo-500/15 hover:bg-indigo-500/25 text-indigo-300 cursor-pointer"
                    title="后台批量为缺失头像的歌手刮取高清头像"
                  >
                    <Sparkles className="w-2.5 h-2.5" /> 补头像
                  </button>
                )}
                {activeArtist && (
                  <button
                    type="button"
                    onClick={() => onSelectArtist('')}
                    className="text-indigo-400 hover:underline px-1 cursor-pointer"
                  >
                    全部
                  </button>
                )}
              </div>
            </div>
            {filteredArtists.length === 0 ? (
              <div className="px-2 py-4 text-center text-[11px] text-zinc-500">无匹配歌手</div>
            ) : (
              filteredArtists.map((art) => {
                const key = art.artist || '__EMPTY__';
                const active = activeArtist === key;
                return (
                  <button
                    key={key}
                    type="button"
                    onClick={() => onSelectArtist(active ? '' : key)}
                    className={`w-full flex items-center gap-2 px-2 py-1.5 rounded-lg text-left transition cursor-pointer ${
                      active
                        ? 'bg-indigo-500/15 text-indigo-200 font-medium'
                        : 'text-zinc-300 hover:bg-zinc-900'
                    }`}
                  >
                    <div className="w-7 h-7 rounded-full bg-zinc-900 border border-zinc-800 overflow-hidden shrink-0 flex items-center justify-center">
                      {art.has_avatar && art.artist ? (
                        <img
                          src={api.artistAvatarUrl(art.artist, art.avatar_blob)}
                          alt=""
                          loading="lazy"
                          className="w-full h-full object-cover"
                        />
                      ) : (
                        <Mic2 className="w-3.5 h-3.5 text-zinc-600" />
                      )}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="text-xs truncate">{art.artist || '未知艺人'}</div>
                      <div className="text-[10px] text-zinc-500">
                        {art.album_count > 0 ? `${art.album_count} 张专辑` : '无专辑信息'}
                      </div>
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0">
                      {art.staged_count > 0 && (
                        <span className="w-1.5 h-1.5 rounded-full bg-emerald-400" title={`已暂存 ${art.staged_count} 首`} />
                      )}
                      <span className="text-[11px] tabular-nums text-zinc-500">{art.track_count}</span>
                    </div>
                  </button>
                );
              })
            )}
          </>
        )}
      </div>
    </aside>
  );
}

function hasMatchingDescendant(node: FolderTreeNode, q: string): boolean {
  for (const c of node.children) {
    if (c.fullPath.toLowerCase().includes(q) || hasMatchingDescendant(c, q)) return true;
  }
  return false;
}
