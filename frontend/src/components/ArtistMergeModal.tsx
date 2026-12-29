import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  Bot,
  Check,
  CheckCircle2,
  Loader2,
  RefreshCw,
  Settings,
  Sparkles,
  Users,
  X,
} from 'lucide-react';
import { api } from '../api';
import type { ArtistDetectResponse, ArtistMergeSuggestion } from '../types';

interface EditableGroup extends ArtistMergeSuggestion {
  enabled: boolean;
  selectedAliases: Set<string>;
}

export function ArtistMergeModal({
  open,
  commitBusy = false,
  onClose,
  onOpenSettings,
  onStaged,
  onNotify,
}: {
  open: boolean;
  commitBusy?: boolean;
  onClose: () => void;
  onOpenSettings: () => void;
  onStaged: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}) {
  const dlgRef = useRef<HTMLDialogElement | null>(null);
  const [loading, setLoading] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [useAI, setUseAI] = useState(true);
  const [meta, setMeta] = useState<Omit<ArtistDetectResponse, 'groups'> | null>(null);
  const [groups, setGroups] = useState<EditableGroup[]>([]);
  const [updateAlbumArtist, setUpdateAlbumArtist] = useState(true);

  useEffect(() => {
    const dlg = dlgRef.current;
    if (!dlg) return;
    if (open && !dlg.open) dlg.showModal();
    else if (!open && dlg.open) dlg.close();
  }, [open]);

  const runDetect = useCallback(
    async (withAI: boolean) => {
      setLoading(true);
      try {
        const res = await api.aiDetectArtists(withAI);
        setMeta({
          total_artists: res.total_artists,
          ai_configured: res.ai_configured,
          ai_used: res.ai_used,
          ai_model: res.ai_model,
          ai_error: res.ai_error,
        });
        setGroups(
          (res.groups || []).map((g) => ({
            ...g,
            enabled: true,
            selectedAliases: new Set(g.aliases.filter((a) => a.name !== g.canonical).map((a) => a.name)),
          }))
        );
      } catch (err: any) {
        onNotify(err.message || '检测重复歌手失败', 'error');
      } finally {
        setLoading(false);
      }
    },
    [onNotify]
  );

  useEffect(() => {
    if (open) {
      runDetect(useAI);
    }
  }, [open, useAI, runDetect]);

  const toggleGroup = (id: string) => {
    setGroups((prev) => prev.map((g) => (g.id === id ? { ...g, enabled: !g.enabled } : g)));
  };

  const setCanonical = (id: string, nextCanon: string) => {
    setGroups((prev) =>
      prev.map((g) => {
        if (g.id !== id) return g;
        // Re-select all aliases except the new canonical name
        const nextSet = new Set(g.aliases.filter((a) => a.name !== nextCanon).map((a) => a.name));
        return { ...g, canonical: nextCanon, selectedAliases: nextSet };
      })
    );
  };

  const toggleAlias = (groupId: string, aliasName: string) => {
    setGroups((prev) =>
      prev.map((g) => {
        if (g.id !== groupId) return g;
        const next = new Set(g.selectedAliases);
        if (next.has(aliasName)) next.delete(aliasName);
        else next.add(aliasName);
        return { ...g, selectedAliases: next };
      })
    );
  };

  const activeMerges = useMemo(() => {
    return groups
      .filter((g) => g.enabled && g.canonical.trim() !== '' && g.selectedAliases.size > 0)
      .map((g) => {
        const aliases = Array.from(g.selectedAliases).filter((a) => a !== g.canonical.trim());
        const affected = g.aliases
          .filter((a) => aliases.includes(a.name))
          .reduce((sum, a) => sum + a.track_count, 0);
        return {
          canonical: g.canonical.trim(),
          aliases,
          affected,
        };
      })
      .filter((m) => m.aliases.length > 0);
  }, [groups]);

  const totalAffectedTracks = useMemo(
    () => activeMerges.reduce((sum, m) => sum + m.affected, 0),
    [activeMerges]
  );

  const handleApply = async () => {
    if (activeMerges.length === 0) return;
    setSubmitting(true);
    try {
      const res = await api.mergeStageArtists(
        activeMerges.map((m) => ({
          canonical: m.canonical,
          aliases: m.aliases,
          update_album_artist: updateAlbumArtist,
        }))
      );
      onStaged();
      onNotify(
        `✓ 已将 ${res.groups_applied} 组歌手合并（共 ${res.staged_count} 首曲目）加入暂存区，确认 Diff 后点击顶部「提交变更」落盘`,
        'success'
      );
      onClose();
    } catch (err: any) {
      onNotify(err.message || '批量加入暂存区失败', 'error');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <dialog
      ref={dlgRef}
      onClose={(e) => {
        e.currentTarget.returnValue = '';
        onClose();
      }}
      aria-labelledby="artist-merge-title"
      className="m-auto w-full max-w-[calc(100vw-1rem)] sm:max-w-3xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl overflow-hidden"
    >
      {/* Header */}
      <div className="px-5 py-3.5 border-b border-zinc-800 flex items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="w-8 h-8 rounded-xl bg-indigo-500/15 border border-indigo-500/30 flex items-center justify-center shrink-0">
            <Users className="w-4 h-4 text-indigo-400" />
          </div>
          <div className="min-w-0">
            <h1 id="artist-merge-title" className="text-sm font-semibold truncate">
              AI 重复歌手检测与名称归一化
            </h1>
            <p className="text-[11px] text-zinc-400 truncate">
              自动识别同一歌手的中英文艺名、简繁、大小写及前缀变体（如 G.E.M.邓紫棋 → 邓紫棋）
            </p>
          </div>
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          <button
            type="button"
            disabled={loading}
            onClick={() => runDetect(useAI)}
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

      {/* Mode + Status Strip */}
      <div className="px-5 py-3 border-b border-zinc-800/80 bg-zinc-950/50 space-y-2 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <button
              type="button"
              onClick={() => setUseAI(true)}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11px] font-medium border transition cursor-pointer ${
                useAI
                  ? 'border-indigo-500 bg-indigo-500/20 text-indigo-200'
                  : 'border-zinc-800 bg-zinc-900 text-zinc-400 hover:text-zinc-200'
              }`}
            >
              <Bot className="w-3.5 h-3.5" /> AI + 本地规则联合检测
            </button>
            <button
              type="button"
              onClick={() => setUseAI(false)}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11px] font-medium border transition cursor-pointer ${
                !useAI
                  ? 'border-indigo-500 bg-indigo-500/20 text-indigo-200'
                  : 'border-zinc-800 bg-zinc-900 text-zinc-400 hover:text-zinc-200'
              }`}
            >
              <Sparkles className="w-3.5 h-3.5" /> 仅本地规则（秒出）
            </button>
          </div>

          {meta && (
            <div className="text-[11px] text-zinc-400 tabular-nums">
              已扫描 <span className="text-zinc-100 font-semibold">{meta.total_artists}</span> 位歌手 · 发现{' '}
              <span className="text-indigo-300 font-semibold">{groups.length}</span> 组可合并
              {meta.ai_used && meta.ai_model && (
                <span className="ml-1.5 px-1.5 py-0.2 rounded bg-indigo-500/15 text-indigo-300 font-mono text-[10px]">
                  {meta.ai_model}
                </span>
              )}
            </div>
          )}
        </div>

        {meta && useAI && !meta.ai_configured && (
          <div className="rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 flex items-center justify-between gap-2 text-[11px] text-amber-200">
            <span>
              当前尚未配置 AI 接口，已先执行本地规则检测（简繁/大小写/艺名前后缀）。配置 AI 后可进一步识别纯中英文艺名（如 Jay Chou ↔ 周杰伦）。
            </span>
            <button
              type="button"
              onClick={() => {
                onClose();
                onOpenSettings();
              }}
              className="inline-flex items-center gap-1 px-2 py-1 rounded-md border border-amber-500/40 bg-zinc-900/70 hover:bg-amber-500/20 text-amber-200 shrink-0 cursor-pointer"
            >
              <Settings className="w-3 h-3" /> 去设置 AI
            </button>
          </div>
        )}

        {meta?.ai_error && (
          <div className="rounded-lg border border-rose-500/35 bg-rose-500/10 px-3 py-2 flex items-center gap-2 text-[11px] text-rose-200">
            <AlertTriangle className="w-3.5 h-3.5 text-rose-400 shrink-0" />
            <span>AI 检测请求异常（已自动回退至本地规则结果）：{meta.ai_error}</span>
          </div>
        )}
      </div>

      {/* Main Groups Area */}
      <div className="p-4 max-h-[55vh] overflow-y-auto space-y-3 bg-zinc-950/30">
        {loading ? (
          <div className="py-16 flex flex-col items-center justify-center gap-2 text-xs text-zinc-400">
            <Loader2 className="w-6 h-6 animate-spin text-indigo-400" />
            <span>{useAI ? '正在结合 AI 分析全曲库歌手别名，请稍候...' : '正在用本地规则扫描曲库歌手...'}</span>
          </div>
        ) : groups.length === 0 ? (
          <div className="py-16 flex flex-col items-center justify-center text-center gap-2">
            <CheckCircle2 className="w-10 h-10 text-emerald-400" />
            <div className="text-sm font-medium text-zinc-200">当前曲库歌手名非常规范，未发现需要合并的重复别名！</div>
            <p className="text-xs text-zinc-500 max-w-sm">
              合作曲目（如「A / B」）会被自动保护，不会误合并进独唱歌手。
            </p>
          </div>
        ) : (
          groups.map((g) => (
            <div
              key={g.id}
              className={`rounded-xl border p-3.5 space-y-3 transition ${
                g.enabled
                  ? 'border-indigo-500/40 bg-zinc-900/80'
                  : 'border-zinc-800 bg-zinc-950/40 opacity-60'
              }`}
            >
              {/* Top Row: Enable Checkbox + Editable Canonical Name + Source/Confidence */}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2.5 flex-1 min-w-0">
                  <input
                    type="checkbox"
                    checked={g.enabled}
                    onChange={() => toggleGroup(g.id)}
                    className="accent-indigo-500 shrink-0"
                  />
                  <span className="text-[11px] text-zinc-400 shrink-0">统一为：</span>
                  <input
                    type="text"
                    value={g.canonical}
                    onChange={(e) => setCanonical(g.id, e.target.value)}
                    disabled={!g.enabled}
                    className="w-44 sm:w-56 rounded-lg border border-emerald-500/40 bg-zinc-950 px-2.5 py-1 text-xs font-semibold text-emerald-300 focus:outline-none focus:border-emerald-400"
                    placeholder="规范歌手名"
                  />
                </div>
                <div className="flex items-center gap-1.5 text-[10px] shrink-0">
                  <span className="px-2 py-0.5 rounded-full bg-indigo-500/15 text-indigo-300 border border-indigo-500/30">
                    {g.source}
                  </span>
                  {g.confidence > 0 && (
                    <span className="px-1.5 py-0.5 rounded bg-zinc-800 text-zinc-300 font-mono tabular-nums">
                      {g.confidence}%
                    </span>
                  )}
                </div>
              </div>

              {g.reason && (
                <div className="text-[11px] text-zinc-400 pl-6">{g.reason}</div>
              )}

              {/* Alias Chips */}
              <div className="pl-6 space-y-1.5">
                <div className="text-[10px] text-zinc-500">
                  勾选需要被替换的别名（点击名称右侧「设为标准」可快速切换目标规范名）：
                </div>
                <div className="flex flex-wrap gap-2">
                  {g.aliases.map((a) => {
                    const isCanon = a.name === g.canonical.trim();
                    const checked = !isCanon && g.selectedAliases.has(a.name);
                    return (
                      <div
                        key={a.name}
                        className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border text-xs transition ${
                          isCanon
                            ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-200'
                            : checked
                              ? 'border-indigo-500/40 bg-indigo-500/10 text-zinc-100'
                              : 'border-zinc-800 bg-zinc-950/60 text-zinc-400'
                        }`}
                      >
                        {!isCanon && (
                          <input
                            type="checkbox"
                            disabled={!g.enabled}
                            checked={checked}
                            onChange={() => toggleAlias(g.id, a.name)}
                            className="accent-indigo-500"
                          />
                        )}
                        <span className={checked ? 'line-through decoration-indigo-400/70' : ''}>
                          {a.name}
                        </span>
                        <span className="text-[10px] text-zinc-500 tabular-nums">({a.track_count}首)</span>
                        {isCanon ? (
                          <span className="text-[10px] text-emerald-400 font-medium">★ 目标名</span>
                        ) : (
                          <>
                            {checked && (
                              <span className="inline-flex items-center gap-0.5 text-[10px] text-emerald-300">
                                <ArrowRight className="w-2.5 h-2.5" /> {g.canonical}
                              </span>
                            )}
                            <button
                              type="button"
                              disabled={!g.enabled}
                              onClick={() => setCanonical(g.id, a.name)}
                              className="text-[10px] text-zinc-500 hover:text-indigo-300 underline ml-0.5 cursor-pointer"
                            >
                              设为标准
                            </button>
                          </>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            </div>
          ))
        )}
      </div>

      {/* Footer */}
      <div className="px-5 py-3 border-t border-zinc-800 bg-zinc-900 flex flex-wrap items-center justify-between gap-3 text-xs">
        <div className="space-y-1">
          <label className="inline-flex items-center gap-1.5 text-[11px] text-zinc-200 cursor-pointer">
            <input
              type="checkbox"
              checked={updateAlbumArtist}
              onChange={(e) => setUpdateAlbumArtist(e.target.checked)}
              className="accent-indigo-500"
            />
            <span>同步规范「专辑艺人 (AlbumArtist)」（推荐，适配 Navidrome 与按歌手整理目录）</span>
          </label>
          <div className="text-[11px] text-zinc-400 tabular-nums">
            已启用 <span className="text-zinc-100 font-semibold">{activeMerges.length}</span> 组 · 预计暂存修改{' '}
            <span className="text-emerald-300 font-semibold">{totalAffectedTracks}</span> 首曲目（不会立即改盘，可随时撤销）
          </div>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <button
            type="button"
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 cursor-pointer"
          >
            取消
          </button>
          <button
            type="button"
            disabled={submitting || commitBusy || activeMerges.length === 0}
            onClick={handleApply}
            className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-35 text-white font-medium cursor-pointer"
          >
            {submitting ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Check className="w-3.5 h-3.5" />}
            {submitting ? '写入暂存中...' : `批量加入暂存区 (${totalAffectedTracks} 首)`}
          </button>
        </div>
      </div>
    </dialog>
  );
}
