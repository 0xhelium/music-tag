import { useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  Bot,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Disc3,
  ExternalLink,
  FileWarning,
  ImagePlus,
  Link2,
  Loader2,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Trash2,
  Undo2,
  X,
  XCircle,
  ZoomIn,
} from 'lucide-react';
import { api, errorCodeLabel, formatBytes, formatDuration } from '../api';
import type { AIAnalysis, Candidate, FieldAcceptance, TagFields, Track } from '../types';
import { AudioPreviewBar } from './AudioPreviewBar';

interface Props {
  track: Track | null;
  detailLoading?: boolean;
  playToggleSignal: number;
  commitBusy?: boolean;
  onTrackUpdated: (t: Track) => void;
  onScrapeSingle: (trackId: string, sources?: string[]) => void;
  onCommitSingle: (trackId: string) => void;
  onDeleteSingle: (track: Track) => void;
  onNotify: (msg: string, level?: 'info' | 'error' | 'success') => void;
}

const FIELD_META: { key: keyof TagFields; label: string; placeholder?: string }[] = [
  { key: 'title', label: '歌名', placeholder: '歌曲标题' },
  { key: 'artist', label: '艺人', placeholder: '歌手名（多艺人用 / 分隔）' },
  { key: 'album', label: '专辑', placeholder: '所属专辑' },
  { key: 'album_artist', label: '专辑艺人', placeholder: '合辑填 Various Artists' },
  { key: 'year', label: '年份', placeholder: 'YYYY' },
  { key: 'track_number', label: '音轨号', placeholder: '如 3/11' },
  { key: 'disc_number', label: '碟片号', placeholder: '如 1' },
  { key: 'genre', label: '流派', placeholder: '如 华语流行 / Pop' },
];

export function TrackInspector({
  track,
  detailLoading = false,
  playToggleSignal,
  commitBusy = false,
  onTrackUpdated,
  onScrapeSingle,
  onCommitSingle,
  onDeleteSingle,
  onNotify,
}: Props) {
  const [draft, setDraft] = useState<TagFields>({
    title: '',
    artist: '',
    album: '',
    album_artist: '',
    year: '',
    track_number: '',
    disc_number: '',
    genre: '',
    lyrics: '',
  });
  const [accepted, setAccepted] = useState<FieldAcceptance>({});
  const [targetFileName, setTargetFileName] = useState('');
  const [selectedCandIdx, setSelectedCandIdx] = useState(0);
  const [urlInput, setUrlInput] = useState('');
  const [fetchingURL, setFetchingURL] = useState(false);
  const [savingStage, setSavingStage] = useState(false);
  const [showRawLog, setShowRawLog] = useState(false);
  const [showLyrics, setShowLyrics] = useState(false);
  const [showTraces, setShowTraces] = useState(true);
  const [coverBust, setCoverBust] = useState(0);
  const [stagedCoverBroken, setStagedCoverBroken] = useState(false);
  const [uploadingCover, setUploadingCover] = useState(false);
  const [aiBusy, setAiBusy] = useState(false);
  const [aiResult, setAiResult] = useState<AIAnalysis | null>(null);
  const [lightbox, setLightbox] = useState<{ title: string; url: string; subtitle?: string } | null>(null);
  const lightboxRef = useRef<HTMLDialogElement | null>(null);
  const coverInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    const dlg = lightboxRef.current;
    if (!dlg) return;
    if (lightbox && !dlg.open) {
      dlg.showModal();
    } else if (!lightbox && dlg.open) {
      dlg.close();
    }
  }, [lightbox]);

  // Sync draft strictly keyed by track.id + staged.updated_at to eliminate any stale cross-track bleed
  useEffect(() => {
    if (!track) return;
    const base: TagFields = {
      title: track.staged ? track.staged.proposed.title : track.title,
      artist: track.staged ? track.staged.proposed.artist : track.artist,
      album: track.staged ? track.staged.proposed.album : track.album,
      album_artist: track.staged ? track.staged.proposed.album_artist : track.album_artist,
      year: track.staged ? track.staged.proposed.year : track.year,
      track_number: track.staged ? track.staged.proposed.track_number : track.track_number,
      disc_number: track.staged ? track.staged.proposed.disc_number : track.disc_number,
      genre: track.staged ? track.staged.proposed.genre : track.genre,
      lyrics: track.staged ? track.staged.proposed.lyrics : track.lyrics || '',
      cover_url: track.staged?.proposed.cover_url || '',
      cover_info: track.staged?.proposed.cover_info || '',
    };
    setDraft(base);
    setAccepted(
      track.staged?.accepted_fields || {
        title: true,
        artist: true,
        album: true,
        album_artist: true,
        year: true,
        track_number: true,
        disc_number: true,
        genre: true,
        lyrics: true,
        cover: true,
      }
    );
    setTargetFileName(track.staged?.target_file_name || '');
    setSelectedCandIdx(0);
    setShowRawLog(false);
    setAiResult(null);
    setStagedCoverBroken(false);
    setCoverBust((v) => v + 1);
  }, [track?.id, track?.staged?.updated_at, track?.updated_at, track?.lyrics, track?.staged?.proposed.lyrics]);

  if (!track) {
    return (
      <div className="h-full flex flex-col items-center justify-center text-center p-8 text-zinc-500 space-y-2">
        <Disc3 className="w-10 h-10 text-zinc-700" />
        <p className="text-sm font-medium text-zinc-300">未选中任何曲目</p>
        <p className="text-xs max-w-xs">点击左侧列表中的任意歌曲，即可原地查看标签 Diff、封面对比、失败排障轨迹或贴链接定向抓取。</p>
      </div>
    );
  }

  const origFields: Record<string, string> = {
    title: track.title,
    artist: track.artist,
    album: track.album,
    album_artist: track.album_artist,
    year: track.year,
    track_number: track.track_number,
    disc_number: track.disc_number,
    genre: track.genre,
    lyrics: track.lyrics || '',
  };

  const candidates = track.latest_job?.candidates || [];
  const traces = track.latest_job?.traces || [];

  const currentCoverSrc = track.has_cover
    ? `/api/tracks/${encodeURIComponent(track.id)}/cover?v=${track.mod_time}-${coverBust}`
    : '';
  const selectedCandCoverURL =
    track.status === 'review' && candidates[selectedCandIdx]?.cover_url
      ? candidates[selectedCandIdx].cover_url!
      : '';
  const stagedCoverSrc = track.staged?.cover_temp_blob
    ? `/api/tracks/${encodeURIComponent(track.id)}/cover?staged=1&blob=${encodeURIComponent(track.staged.cover_temp_blob)}`
    : track.staged?.proposed.cover_url
      ? api.coverProxyUrl(track.staged.proposed.cover_url)
      : selectedCandCoverURL
        ? api.coverProxyUrl(selectedCandCoverURL)
        : '';

  const handleAIAnalyze = async () => {
    if (!track) return;
    setAiBusy(true);
    setAiResult(null);
    try {
      const res = await api.analyzeTrackAI(track.id);
      setAiResult(res.analysis);
      onNotify(`AI 研判完成（模型：${res.analysis.model}）`, 'success');
    } catch (err: any) {
      onNotify(err.message || 'AI 诊断失败', 'error');
    } finally {
      setAiBusy(false);
    }
  };

  const handleApplyAI = async () => {
    if (!track || !aiResult) return;
    // If AI picked a concrete scraped candidate, inherit its rich metadata (album/year/cover/lyrics) and overlay AI refinements
    const pickedCand =
      aiResult.recommended_candidate_idx >= 0 && aiResult.recommended_candidate_idx < candidates.length
        ? candidates[aiResult.recommended_candidate_idx]
        : null;

    const candAlbumArtist =
      pickedCand?.tags.album_artist && pickedCand.tags.album_artist !== pickedCand.tags.artist
        ? pickedCand.tags.album_artist
        : '';

    const proposed: TagFields = {
      title: aiResult.suggested_title || pickedCand?.tags.title || draft.title,
      artist: aiResult.suggested_artist || pickedCand?.tags.artist || draft.artist,
      album: aiResult.suggested_album || pickedCand?.tags.album || draft.album,
      album_artist: candAlbumArtist || aiResult.suggested_artist || pickedCand?.tags.album_artist || draft.album_artist,
      year: pickedCand?.tags.year || draft.year,
      track_number: pickedCand?.tags.track_number || draft.track_number,
      disc_number: pickedCand?.tags.disc_number || draft.disc_number,
      genre: aiResult.suggested_genre || pickedCand?.tags.genre || draft.genre,
      lyrics: pickedCand?.tags.lyrics || draft.lyrics,
      cover_url: pickedCand?.cover_url || draft.cover_url || '',
    };

    const nextTargetFile =
      aiResult.verdict === 'filename_wrong' && aiResult.suggested_file_name
        ? aiResult.suggested_file_name
        : targetFileName;

    setSavingStage(true);
    try {
      const updated = await api.stageTrack(track.id, {
        source: `AI 研判 (${aiResult.model})`,
        confidence: aiResult.confidence || 90,
        proposed,
        cover_url: proposed.cover_url,
        target_file_name: nextTargetFile,
      });
      onTrackUpdated(updated);
      onNotify('已采纳 AI 建议并加入暂存区（可确认 Diff 后落盘）', 'success');
    } catch (err: any) {
      onNotify(err.message || '采纳 AI 建议失败', 'error');
    } finally {
      setSavingStage(false);
    }
  };

  const handleCoverUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setUploadingCover(true);
    try {
      const updated = await api.uploadTrackCover(track.id, file);
      onTrackUpdated(updated);
      setCoverBust((v) => v + 1);
      onNotify('已上传自定义封面至暂存区，点击「落盘」或「提交变更」写入音频', 'success');
    } catch (err: any) {
      onNotify(err.message || '上传封面失败', 'error');
    } finally {
      setUploadingCover(false);
    }
  };

  const handleApplyCandidate = async (cand: Candidate) => {
    setSavingStage(true);
    try {
      const updated = await api.stageTrack(track.id, {
        source: cand.source,
        confidence: cand.confidence,
        proposed: {
          ...cand.tags,
          cover_url: cand.cover_url || cand.tags.cover_url || '',
        },
        cover_url: cand.cover_url || cand.tags.cover_url || '',
        target_file_name: targetFileName,
      });
      onTrackUpdated(updated);
      onNotify(`已采用候选「${cand.tags.title}」并加入暂存区`, 'success');
    } catch (e: any) {
      onNotify(e.message || '加入暂存失败', 'error');
    } finally {
      setSavingStage(false);
    }
  };

  const handleSaveStage = async () => {
    if (detailLoading) {
      onNotify('正在加载完整曲目详情（含歌词），请稍候再保存', 'info');
      return;
    }
    setSavingStage(true);
    try {
      const updated = await api.stageTrack(track.id, {
        source: track.staged?.source || '手动编辑',
        confidence: track.staged?.confidence || 100,
        proposed: draft,
        accepted_fields: accepted,
        cover_url: draft.cover_url,
        target_file_name: targetFileName.trim(),
      });
      onTrackUpdated(updated);
      onNotify('已保存到暂存区（未修改磁盘，点顶部「提交变更」后落盘）', 'success');
    } catch (e: any) {
      onNotify(e.message || '暂存失败', 'error');
    } finally {
      setSavingStage(false);
    }
  };

  const handleUnstage = async () => {
    try {
      const updated = await api.unstageTrack(track.id);
      onTrackUpdated(updated);
      onNotify('已撤销该曲目的暂存变更');
    } catch (e: any) {
      onNotify(e.message || '撤销暂存失败', 'error');
    }
  };

  const handleFetchURL = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!urlInput.trim()) return;
    setFetchingURL(true);
    try {
      const res = await api.fetchTrackURL(track.id, urlInput.trim());
      onTrackUpdated(res.track);
      setUrlInput('');
      if (res.outcome?.status === 'staged') {
        onNotify('定向抓取成功，已自动加入暂存区', 'success');
      } else if (res.outcome?.status === 'review') {
        onNotify('已抓取专辑曲目列表，请在下方选择对应曲目', 'info');
      } else {
        onNotify(res.outcome?.error_message || '定向抓取未命中', 'error');
      }
    } catch (err: any) {
      onNotify(err.message || '定向抓取失败', 'error');
    } finally {
      setFetchingURL(false);
    }
  };

  const toggleField = (k: string) => {
    setAccepted((prev) => ({ ...prev, [k]: !(prev[k] ?? true) }));
  };

  return (
    <div className="h-full overflow-y-auto p-4 space-y-4">
      {/* Track Title & Action Bar */}
      <div className="space-y-2">
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0">
            <h2 className="text-sm font-semibold text-zinc-100 truncate" title={track.file_name}>
              {track.file_name}
            </h2>
            <p className="text-[11px] text-zinc-400 truncate mt-0.5" title={track.file_path}>
              {track.dir_name} · {track.format || 'AUDIO'}
              {track.bitrate ? ` · ${track.bitrate} kbps` : ''}
              {track.sample_rate ? ` · ${(track.sample_rate / 1000).toFixed(1)}kHz` : ''} ·{' '}
              {formatDuration(track.duration_ms)} · {formatBytes(track.file_size)}
            </p>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            <button
              type="button"
              onClick={() => onScrapeSingle(track.id)}
              disabled={track.status === 'running' || track.status === 'queued'}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white transition cursor-pointer"
            >
              <Sparkles className="w-3.5 h-3.5" /> 刮削
            </button>
            <button
              type="button"
              onClick={handleAIAnalyze}
              disabled={aiBusy}
              className="inline-flex items-center gap-1 px-2 py-1.5 rounded-lg text-xs font-medium border border-indigo-500/40 bg-indigo-500/15 hover:bg-indigo-500/25 disabled:opacity-40 text-indigo-300 transition cursor-pointer"
              title="使用 AI 研判文件名与内嵌标签冲突、脏名清洗及候选仲裁"
            >
              {aiBusy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Bot className="w-3.5 h-3.5" />}
              AI 诊断
            </button>
            {track.staged && (
              <>
                <button
                  type="button"
                  disabled={commitBusy}
                  onClick={handleUnstage}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-zinc-700 bg-zinc-900 hover:bg-rose-500/15 hover:text-rose-300 hover:border-rose-500/40 disabled:opacity-40 text-zinc-300 transition cursor-pointer"
                  title="取消本首曲目的暂存变更"
                >
                  <Undo2 className="w-3.5 h-3.5" /> 取消暂存
                </button>
                <button
                  type="button"
                  disabled={commitBusy}
                  onClick={() => onCommitSingle(track.id)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-emerald-600 hover:bg-emerald-500 disabled:opacity-40 text-white transition cursor-pointer"
                  title="仅将本首曲目的暂存变更原子写入磁盘"
                >
                  <Check className="w-3.5 h-3.5" /> 落盘
                </button>
              </>
            )}
            <button
              type="button"
              disabled={commitBusy}
              onClick={() => onDeleteSingle(track)}
              className="p-1.5 rounded-lg border border-zinc-800 hover:border-rose-500/40 hover:bg-rose-500/15 text-zinc-400 hover:text-rose-300 disabled:opacity-40 transition cursor-pointer"
              title="删除此曲目"
              aria-label="删除此曲目"
            >
              <Trash2 className="w-3.5 h-3.5" />
            </button>
          </div>
        </div>

        {/* 30s Audio Verification Preview Bar */}
        <AudioPreviewBar
          trackId={track.id}
          durationMs={track.duration_ms}
          toggleSignal={playToggleSignal}
        />
      </div>

      {/* Filename vs Metadata Mismatch Warning */}
      {track.filename_mismatch && (
        <div className="rounded-xl border border-amber-500/40 bg-amber-500/10 p-3 flex items-start justify-between gap-2 text-xs">
          <div className="flex items-start gap-2 min-w-0">
            <FileWarning className="w-4 h-4 text-amber-400 shrink-0 mt-0.5" />
            <div className="min-w-0">
              <div className="font-semibold text-amber-200">检测到文件名与内嵌标签不一致</div>
              <p className="text-[11px] text-amber-200/85 mt-0.5 leading-relaxed">
                {track.mismatch_detail || '文件名和音频标签存在较大差异，建议试听核对、运行双线索刮削或点击「AI 诊断」仲裁。'}
              </p>
            </div>
          </div>
          <button
            type="button"
            disabled={aiBusy}
            onClick={handleAIAnalyze}
            className="px-2 py-1 rounded-md border border-amber-500/40 bg-zinc-900/70 hover:bg-amber-500/20 text-amber-200 text-[11px] shrink-0 cursor-pointer"
          >
            AI 仲裁
          </button>
        </div>
      )}

      {/* AI Diagnosis Result Card */}
      {aiResult && (
        <div className="rounded-xl border border-indigo-500/40 bg-indigo-500/10 p-3.5 space-y-2.5 text-xs">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 font-semibold text-indigo-200">
              <Bot className="w-4 h-4 text-indigo-400" />
              <span>AI 研判结论：</span>
              <span className="px-1.5 py-0.5 rounded bg-indigo-500/20 text-indigo-200 text-[10px]">
                {aiResult.verdict === 'filename_wrong'
                  ? '文件名疑似写错'
                  : aiResult.verdict === 'tags_wrong'
                    ? '内嵌标签疑似有误'
                    : aiResult.verdict === 'both_dirty'
                      ? '文件名与标签均需清洗'
                      : '基本一致'}
              </span>
            </div>
            <span className="text-[10px] font-mono text-indigo-300 tabular-nums">
              {aiResult.confidence}% · {aiResult.model}
            </span>
          </div>
          <p className="text-[11px] text-zinc-200 leading-relaxed">{aiResult.reason}</p>
          <div className="grid grid-cols-2 gap-1.5 text-[11px] p-2 rounded-lg bg-zinc-950/60 border border-zinc-800">
            {aiResult.suggested_title && (
              <div className="truncate">
                <span className="text-zinc-500">建议歌名：</span>
                <span className="text-emerald-300">{aiResult.suggested_title}</span>
              </div>
            )}
            {aiResult.suggested_artist && (
              <div className="truncate">
                <span className="text-zinc-500">建议艺人：</span>
                <span className="text-emerald-300">{aiResult.suggested_artist}</span>
              </div>
            )}
            {aiResult.suggested_album && (
              <div className="truncate">
                <span className="text-zinc-500">建议专辑：</span>
                <span className="text-emerald-300">{aiResult.suggested_album}</span>
              </div>
            )}
            {aiResult.suggested_genre && (
              <div className="truncate">
                <span className="text-zinc-500">建议流派：</span>
                <span className="text-emerald-300">{aiResult.suggested_genre}</span>
              </div>
            )}
            {aiResult.verdict === 'filename_wrong' && aiResult.suggested_file_name && (
              <div className="col-span-2 truncate">
                <span className="text-zinc-500">建议纠偏文件名：</span>
                <span className="text-indigo-300 font-mono">{aiResult.suggested_file_name}</span>
              </div>
            )}
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              disabled={savingStage}
              onClick={handleApplyAI}
              className="flex-1 py-1.5 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 text-white cursor-pointer disabled:opacity-50"
            >
              ✓ 采纳 AI 建议加入暂存区
            </button>
            <button
              type="button"
              onClick={() => setAiResult(null)}
              className="px-2.5 py-1.5 rounded-lg text-xs border border-zinc-700 text-zinc-400 hover:text-zinc-100 cursor-pointer"
            >
              关闭
            </button>
          </div>
        </div>
      )}

      {/* Live Running Banner */}
      {(track.status === 'running' || track.status === 'queued') && (
        <div className="rounded-xl border border-indigo-500/30 bg-indigo-500/10 p-3 flex items-center gap-2.5 text-xs text-indigo-200">
          <Loader2 className="w-4 h-4 animate-spin shrink-0 text-indigo-400" />
          <div className="min-w-0">
            <div className="font-medium">{track.stage_text || '正在处理中...'}</div>
            <div className="text-[11px] text-indigo-300/80">状态由后端持久化并通过 SSE 实时同步</div>
          </div>
        </div>
      )}

      {/* Structured Failure Triage Card */}
      {track.status === 'failed' && (
        <div className="rounded-xl border border-rose-500/40 bg-rose-500/10 p-3.5 space-y-3">
          <div className="flex items-start justify-between gap-2">
            <div className="flex items-start gap-2">
              <FileWarning className="w-4 h-4 text-rose-400 shrink-0 mt-0.5" />
              <div>
                <div className="flex items-center gap-2 flex-wrap">
                  <span className="text-xs font-semibold text-rose-200">
                    {errorCodeLabel(track.latest_job?.error_code || track.last_error_code)}
                  </span>
                  <span className="px-1.5 py-0.5 rounded bg-rose-500/20 text-rose-300 font-mono text-[10px]">
                    {track.latest_job?.error_code || track.last_error_code || 'FAILED'}
                  </span>
                </div>
                <p className="text-xs text-rose-200/85 mt-1 leading-relaxed">
                  {track.latest_job?.error_message || track.last_error_msg || '刮削未能完成，请查看下方音源轨迹或粘贴专辑链接定向抓取。'}
                </p>
              </div>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => onScrapeSingle(track.id, ['kugou', 'migu', 'qqmusic', 'itunes', 'deezer', 'musicbrainz'])}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-zinc-900 border border-rose-500/40 hover:bg-zinc-800 text-rose-100 cursor-pointer"
            >
              <RefreshCw className="w-3 h-3" /> 切换备用源重试 (酷狗/咪咕/QQ/Apple/Deezer)
            </button>
            <button
              type="button"
              onClick={() => onScrapeSingle(track.id)}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-zinc-900 border border-zinc-700 hover:bg-zinc-800 text-zinc-200 cursor-pointer"
            >
              <RotateCcw className="w-3 h-3" /> 默认源重试
            </button>
          </div>

          {track.latest_job?.raw_log && (
            <div className="pt-1 border-t border-rose-500/20">
              <button
                type="button"
                onClick={() => setShowRawLog((v) => !v)}
                className="inline-flex items-center gap-1 text-[11px] text-rose-300/80 hover:text-rose-200 cursor-pointer"
              >
                {showRawLog ? <ChevronDown className="w-3 h-3" /> : <ChevronRight className="w-3 h-3" />}
                展开底层技术日志
              </button>
              {showRawLog && (
                <pre className="mt-2 p-2.5 rounded-lg bg-zinc-950/90 text-[10px] font-mono text-zinc-400 overflow-x-auto whitespace-pre-wrap max-h-36">
                  {track.latest_job.raw_log}
                </pre>
              )}
            </div>
          )}
        </div>
      )}

      {/* Ambiguous / Needs Review Multi-Candidate Picker */}
      {(track.status === 'review' || (track.status === 'failed' && candidates.length > 0)) && candidates.length > 0 && (
        <div className="rounded-xl border border-amber-500/40 bg-amber-500/10 p-3.5 space-y-3">
          <div className="flex items-start gap-2">
            <AlertTriangle className="w-4 h-4 text-amber-400 shrink-0 mt-0.5" />
            <div className="text-xs">
              <div className="font-semibold text-amber-200">需要人工确认版本</div>
              <p className="text-amber-100/85 mt-0.5 leading-relaxed">
                {track.latest_job?.review_reason || '检测到多个可能版本或置信度不足，请选择正确的发行版：'}
              </p>
            </div>
          </div>

          <div className="space-y-1.5">
            {candidates.map((cand, idx) => {
              const active = idx === selectedCandIdx;
              return (
                <label
                  key={cand.id + idx}
                  className={`flex items-start gap-2.5 p-2.5 rounded-lg border cursor-pointer transition ${
                    active
                      ? 'border-amber-400/70 bg-amber-500/15'
                      : 'border-zinc-800 bg-zinc-950/50 hover:border-zinc-700'
                  }`}
                >
                  <input
                    type="radio"
                    name={`cand-${track.id}`}
                    checked={active}
                    onChange={() => setSelectedCandIdx(idx)}
                    className="mt-1 accent-amber-400"
                  />
                  {cand.cover_url && (
                    <button
                      type="button"
                      onClick={(e) => {
                        e.preventDefault();
                        e.stopPropagation();
                        setLightbox({
                          title: `候选封面 · ${cand.tags.album || cand.tags.title}`,
                          url: api.coverProxyUrl(cand.cover_url!),
                          subtitle: `${cand.source} · 置信度 ${cand.confidence}%`,
                        });
                      }}
                      className="w-10 h-10 rounded-md overflow-hidden border border-zinc-800 bg-zinc-900 shrink-0 relative group cursor-pointer"
                      title="点击放大预览候选封面"
                    >
                      <img
                        src={api.coverProxyUrl(cand.cover_url)}
                        alt=""
                        loading="lazy"
                        className="w-full h-full object-cover"
                      />
                      <span className="absolute inset-0 bg-black/45 opacity-0 group-hover:opacity-100 flex items-center justify-center transition">
                        <ZoomIn className="w-3.5 h-3.5 text-white" />
                      </span>
                    </button>
                  )}
                  <div className="min-w-0 flex-1 text-xs">
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-medium text-zinc-100 truncate">{cand.tags.title}</span>
                      <span className="px-1.5 py-0.5 rounded bg-zinc-800 text-amber-300 font-mono text-[10px] shrink-0 tabular-nums">
                        {cand.confidence}%
                      </span>
                    </div>
                    <div className="text-[11px] text-zinc-400 truncate mt-0.5">
                      {cand.tags.artist} · 《{cand.tags.album || '未知专辑'}》
                      {cand.tags.year ? ` (${cand.tags.year})` : ''}
                    </div>
                    <div className="flex items-center gap-2 text-[10px] text-zinc-500 mt-1">
                      <span className="text-indigo-300">{cand.source}</span>
                      {cand.match_notes && <span>· {cand.match_notes}</span>}
                      {cand.source_url && (
                        <a
                          href={cand.source_url}
                          target="_blank"
                          rel="noreferrer"
                          onClick={(e) => e.stopPropagation()}
                          className="inline-flex items-center gap-0.5 text-zinc-400 hover:text-zinc-200 ml-auto"
                        >
                          来源 <ExternalLink className="w-2.5 h-2.5" />
                        </a>
                      )}
                    </div>
                  </div>
                </label>
              );
            })}
          </div>

          <button
            type="button"
            disabled={savingStage}
            onClick={() => handleApplyCandidate(candidates[selectedCandIdx])}
            className="w-full py-2 rounded-lg text-xs font-semibold bg-amber-500 hover:bg-amber-400 text-slate-950 transition cursor-pointer disabled:opacity-50"
          >
            {savingStage ? '正在拉取封面并暂存...' : '✓ 采用选中候选并加入暂存区'}
          </button>
        </div>
      )}

      {/* URL Escape Hatch (Always accessible for precision scraping) */}
      <form
        onSubmit={handleFetchURL}
        className="rounded-xl border border-zinc-800 bg-zinc-900/60 p-3 space-y-2"
      >
        <div className="flex items-center gap-1.5 text-xs font-medium text-zinc-200">
          <Link2 className="w-3.5 h-3.5 text-indigo-400" />
          <span>逃生舱 · 粘贴链接定向抓取</span>
        </div>
        <div className="flex gap-2">
          <input
            type="url"
            value={urlInput}
            onChange={(e) => setUrlInput(e.target.value)}
            placeholder="贴入网易云 / QQ音乐 / Apple Music / Deezer / MusicBrainz 专辑或单曲链接..."
            className="flex-1 min-w-0 rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-xs text-zinc-100 placeholder:text-zinc-500 focus:outline-none focus:border-indigo-500"
          />
          <button
            type="submit"
            disabled={fetchingURL || !urlInput.trim()}
            className="px-3 py-1.5 rounded-lg text-xs font-medium bg-zinc-800 hover:bg-indigo-600 disabled:opacity-40 text-zinc-100 border border-zinc-700 transition shrink-0 cursor-pointer"
          >
            {fetchingURL ? '抓取中...' : '定向抓取'}
          </button>
        </div>
      </form>

      {/* Cover Art Comparison + Click-to-Zoom Lightbox + Local Cover Upload */}
      <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-3 space-y-2">
        <div className="flex items-center justify-between gap-2 text-xs">
          <span className="font-medium text-zinc-200">封面画质对比（点击缩略图放大）</span>
          <div className="flex items-center gap-2.5">
            <input
              ref={coverInputRef}
              type="file"
              accept="image/jpeg,image/png,image/webp,image/gif"
              onChange={handleCoverUpload}
              className="hidden"
            />
            <button
              type="button"
              disabled={uploadingCover}
              onClick={() => coverInputRef.current?.click()}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-zinc-700 bg-zinc-900 hover:bg-zinc-800 text-[11px] text-zinc-300 cursor-pointer disabled:opacity-40"
            >
              <ImagePlus className="w-3 h-3 text-indigo-400" />
              {uploadingCover ? '上传中...' : '上传封面'}
            </button>
            {track.staged?.cover_temp_blob && (
              <label className="inline-flex items-center gap-1.5 text-[11px] text-emerald-300 cursor-pointer">
                <input
                  type="checkbox"
                  checked={accepted.cover ?? true}
                  onChange={() => toggleField('cover')}
                  className="accent-emerald-500"
                />
                采纳新封面
              </label>
            )}
          </div>
        </div>
        <div className="grid grid-cols-2 gap-3">
          <div className="flex items-center gap-2.5 p-2 rounded-lg bg-zinc-950/60 border border-zinc-800/80">
            <button
              type="button"
              disabled={!currentCoverSrc}
              onClick={() =>
                currentCoverSrc &&
                setLightbox({
                  title: `当前封面 · ${track.title || track.file_name}`,
                  url: currentCoverSrc,
                  subtitle: `${track.cover_width || '?'}×${track.cover_height || '?'} · ${formatBytes(track.cover_bytes)}`,
                })
              }
              className="w-14 h-14 rounded-md bg-zinc-900 border border-zinc-800 overflow-hidden shrink-0 flex items-center justify-center relative group disabled:cursor-default cursor-pointer"
              title={currentCoverSrc ? '点击放大预览当前封面' : '无内嵌封面'}
            >
              {currentCoverSrc ? (
                <>
                  <img
                    src={currentCoverSrc}
                    alt="当前封面"
                    className="w-full h-full object-cover"
                  />
                  <span className="absolute inset-0 bg-black/45 opacity-0 group-hover:opacity-100 flex items-center justify-center transition">
                    <ZoomIn className="w-4 h-4 text-white" />
                  </span>
                </>
              ) : (
                <Disc3 className="w-5 h-5 text-zinc-600" />
              )}
            </button>
            <div className="min-w-0 text-[11px]">
              <div className="text-zinc-400">当前封面</div>
              <div className={`font-medium truncate ${!track.has_cover || track.cover_width < 600 ? 'text-amber-400' : 'text-zinc-200'}`}>
                {track.has_cover
                  ? `${track.cover_width || '?'}×${track.cover_height || '?'}`
                  : '无内嵌封面'}
              </div>
              {track.cover_bytes > 0 && <div className="text-zinc-500">{formatBytes(track.cover_bytes)}</div>}
            </div>
          </div>

          <div className="flex items-center gap-2.5 p-2 rounded-lg bg-zinc-950/60 border border-zinc-800/80">
            <button
              type="button"
              disabled={!stagedCoverSrc || stagedCoverBroken}
              onClick={() =>
                stagedCoverSrc &&
                !stagedCoverBroken &&
                setLightbox({
                  title: `${track.staged ? '暂存新封面' : '候选封面预览'} · ${draft.album || draft.title || track.file_name}`,
                  url: stagedCoverSrc,
                  subtitle: track.staged?.proposed.cover_info || track.staged?.source || candidates[selectedCandIdx]?.source,
                })
              }
              className="w-14 h-14 rounded-md bg-zinc-900 border border-zinc-800 overflow-hidden shrink-0 flex items-center justify-center relative group disabled:cursor-default cursor-pointer"
              title={stagedCoverSrc && !stagedCoverBroken ? '点击放大预览新封面' : '无新封面'}
            >
              {stagedCoverSrc && !stagedCoverBroken ? (
                <>
                  <img
                    src={stagedCoverSrc}
                    alt="暂存新封面"
                    onError={() => setStagedCoverBroken(true)}
                    className="w-full h-full object-cover"
                  />
                  <span className="absolute inset-0 bg-black/45 opacity-0 group-hover:opacity-100 flex items-center justify-center transition">
                    <ZoomIn className="w-4 h-4 text-white" />
                  </span>
                </>
              ) : (
                <span className="text-[10px] text-zinc-600">无变更</span>
              )}
            </button>
            <div className="min-w-0 text-[11px]">
              <div className="text-zinc-400">{track.staged ? '暂存新封面' : selectedCandCoverURL ? '候选封面预览' : '暂存新封面'}</div>
              <div className="font-medium text-emerald-300 truncate">
                {track.staged?.cover_temp_blob
                  ? track.staged.proposed.cover_info || '已就绪'
                  : selectedCandCoverURL
                    ? '点击缩略图放大'
                    : '保持原封面'}
              </div>
              {(track.staged?.source || candidates[selectedCandIdx]?.source) && (
                <div className="text-zinc-500 truncate">
                  {track.staged?.source || candidates[selectedCandIdx]?.source}
                </div>
              )}
            </div>
          </div>
        </div>
      </div>

      {/* Field-Level Diff & Manual Editor */}
      <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-3 space-y-3">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <span className="text-xs font-semibold text-zinc-100">标签 Diff 与字段级审核</span>
            {track.staged && (
              <span className="px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-300 text-[10px] font-medium">
                已暂存 · {track.staged.source}
              </span>
            )}
          </div>
          {track.staged && (
            <button
              type="button"
              onClick={handleUnstage}
              className="inline-flex items-center gap-1 text-[11px] text-zinc-400 hover:text-rose-300 cursor-pointer"
            >
              <Undo2 className="w-3 h-3" /> 丢弃暂存
            </button>
          )}
        </div>

        <div className="space-y-2">
          {FIELD_META.map(({ key, label, placeholder }) => {
            const origVal = origFields[key] || '';
            const curVal = draft[key] || '';
            const changed = curVal.trim() !== origVal.trim();
            const isAccepted = accepted[key] ?? true;

            return (
              <div key={key} className="grid grid-cols-12 gap-2 items-start text-xs">
                <label className="col-span-3 flex items-center gap-1.5 pt-1.5 text-zinc-400 cursor-pointer select-none">
                  <input
                    type="checkbox"
                    checked={isAccepted}
                    onChange={() => toggleField(key)}
                    className="accent-indigo-500"
                    title="勾选表示提交时写入此字段"
                  />
                  <span>{label}</span>
                </label>
                <div className="col-span-9 space-y-1">
                  {changed && origVal && (
                    <div className="text-[11px] text-rose-300/75 line-through truncate px-1">
                      原值: {origVal}
                    </div>
                  )}
                  <input
                    type="text"
                    value={curVal}
                    placeholder={placeholder}
                    onChange={(e) => {
                      const val = e.target.value;
                      setDraft((prev) => ({ ...prev, [key]: val }));
                      setAccepted((prev) => ({ ...prev, [key]: true }));
                    }}
                    className={`w-full rounded-lg border px-2.5 py-1.5 text-xs focus:outline-none transition ${
                      changed && isAccepted
                        ? 'border-emerald-500/50 bg-emerald-500/10 text-emerald-100 focus:border-emerald-400'
                        : !isAccepted
                          ? 'border-zinc-800 bg-zinc-950/40 text-zinc-500'
                          : 'border-zinc-800 bg-zinc-950 text-zinc-100 focus:border-indigo-500'
                    }`}
                  />
                </div>
              </div>
            );
          })}

          {/* Optional target rename filename / planned archive path */}
          {track.staged?.target_rel_path && (
            <div className="rounded-lg border border-indigo-500/40 bg-indigo-500/10 px-2.5 py-2 text-[11px] space-y-0.5">
              <div className="text-indigo-300 font-medium">拟迁移归档目标路径（提交后原子移动）</div>
              <div className="font-mono text-emerald-300 break-all">{track.staged.target_rel_path}</div>
            </div>
          )}
          <div className="grid grid-cols-12 gap-2 items-start text-xs pt-1 border-t border-zinc-800/70">
            <span className="col-span-3 pt-1.5 text-zinc-400">重命名目标</span>
            <div className="col-span-9 space-y-1">
              <input
                type="text"
                value={targetFileName}
                placeholder={`留空保持原文件名 (${track.file_name})`}
                onChange={(e) => setTargetFileName(e.target.value)}
                className={`w-full rounded-lg border px-2.5 py-1.5 text-xs focus:outline-none ${
                  targetFileName.trim() && targetFileName.trim() !== track.file_name
                    ? 'border-indigo-500/50 bg-indigo-500/10 text-indigo-100'
                    : 'border-zinc-800 bg-zinc-950 text-zinc-100 focus:border-indigo-500'
                }`}
              />
            </div>
          </div>

          {/* Lyrics Editor / Diff Preview */}
          <div className="pt-1 border-t border-zinc-800/70 space-y-1.5">
            <div className="flex items-center justify-between text-xs">
              <label className="inline-flex items-center gap-1.5 text-zinc-400 cursor-pointer">
                <input
                  type="checkbox"
                  checked={accepted.lyrics ?? true}
                  onChange={() => toggleField('lyrics')}
                  className="accent-indigo-500"
                />
                <span>歌词 ({draft.lyrics ? `${draft.lyrics.split('\n').length} 行` : '无'})</span>
              </label>
              <button
                type="button"
                onClick={() => setShowLyrics((v) => !v)}
                className="text-[11px] text-indigo-400 hover:text-indigo-300 cursor-pointer"
              >
                {showLyrics ? '收起歌词' : '展开预览 / 编辑'}
              </button>
            </div>
            {showLyrics && (
              <textarea
                rows={7}
                value={draft.lyrics}
                onChange={(e) => {
                  setDraft((prev) => ({ ...prev, lyrics: e.target.value }));
                  setAccepted((prev) => ({ ...prev, lyrics: true }));
                }}
                placeholder="[00:00.00] 粘贴或编辑 LRC 歌词..."
                className="w-full rounded-lg border border-zinc-800 bg-zinc-950 p-2.5 font-mono text-[11px] text-zinc-200 focus:outline-none focus:border-indigo-500"
              />
            )}
          </div>
        </div>

        <button
          type="button"
          disabled={savingStage}
          onClick={handleSaveStage}
          className="w-full py-2 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 text-white transition cursor-pointer disabled:opacity-50"
        >
          {savingStage ? '保存中...' : track.staged ? '更新暂存变更 (不立即改盘)' : '加入暂存区 (ChangeSet)'}
        </button>
      </div>

      {/* Source Trace Timeline */}
      {traces.length > 0 && (
        <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-3 space-y-2">
          <button
            type="button"
            onClick={() => setShowTraces((v) => !v)}
            className="w-full flex items-center justify-between text-xs font-medium text-zinc-200 cursor-pointer"
          >
            <span>音源查询轨迹 (Source Trace · {traces.length})</span>
            {showTraces ? <ChevronDown className="w-3.5 h-3.5 text-zinc-400" /> : <ChevronRight className="w-3.5 h-3.5 text-zinc-400" />}
          </button>
          {showTraces && (
            <div className="space-y-1.5 pt-1">
              {traces.map((tr, i) => (
                <div
                  key={i}
                  className="flex items-start gap-2 text-[11px] p-2 rounded-lg bg-zinc-950/60 border border-zinc-800/70"
                >
                  {tr.ok && !tr.warn ? (
                    <CheckCircle2 className="w-3.5 h-3.5 text-emerald-400 shrink-0 mt-0.5" />
                  ) : tr.warn ? (
                    <AlertTriangle className="w-3.5 h-3.5 text-amber-400 shrink-0 mt-0.5" />
                  ) : (
                    <XCircle className="w-3.5 h-3.5 text-rose-400 shrink-0 mt-0.5" />
                  )}
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-medium text-zinc-200">{tr.source}</span>
                      <span className="text-[10px] font-mono text-zinc-500 tabular-nums">
                        {tr.elapsed_ms}ms
                      </span>
                    </div>
                    <p className="text-zinc-400 mt-0.5 leading-snug">{tr.detail}</p>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
      {/* Native <dialog> Full-Resolution Cover Lightbox */}
      <dialog
        ref={lightboxRef}
        onClose={(e) => {
          e.currentTarget.returnValue = '';
          setLightbox(null);
        }}
        aria-labelledby="cover-lightbox-title"
        className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-2xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
      >
        {lightbox && (
          <div className="flex flex-col">
            <div className="px-4 py-3 border-b border-zinc-800 flex items-center justify-between gap-2">
              <div className="min-w-0">
                <h1 id="cover-lightbox-title" className="text-xs font-semibold truncate">
                  {lightbox.title}
                </h1>
                {lightbox.subtitle && (
                  <p className="text-[11px] text-zinc-400 truncate mt-0.5">{lightbox.subtitle}</p>
                )}
              </div>
              <form method="dialog">
                <button
                  type="submit"
                  aria-label="关闭预览"
                  className="p-1.5 rounded-lg text-zinc-400 hover:text-zinc-100 hover:bg-zinc-800 cursor-pointer"
                >
                  <X className="w-4 h-4" />
                </button>
              </form>
            </div>
            <div className="p-4 bg-zinc-950/70 flex items-center justify-center">
              <img
                src={lightbox.url}
                alt={lightbox.title}
                className="max-h-[70vh] max-w-full rounded-lg object-contain shadow-lg border border-zinc-800"
              />
            </div>
          </div>
        )}
      </dialog>
    </div>
  );
}
