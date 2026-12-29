import { useState } from 'react';
import { Pause, Play, RotateCcw, Terminal, X } from 'lucide-react';
import type { BatchJob, LogLine, SmartView } from '../types';

interface Props {
  job: BatchJob | null;
  currentStageHint: string;
  logs: LogLine[];
  onPause: (id: string) => void;
  onResume: (id: string) => void;
  onCancel: (id: string) => void;
  onRetryFailed: (id: string) => void;
  onSelectView?: (v: SmartView) => void;
  onDismiss?: () => void;
}

export function LiveTaskBar({
  job,
  currentStageHint,
  logs,
  onPause,
  onResume,
  onCancel,
  onRetryFailed,
  onSelectView,
  onDismiss,
}: Props) {
  const [showLogs, setShowLogs] = useState(false);

  if (!job) return null;

  const pct = job.total > 0 ? Math.min(100, Math.round((job.done_count / job.total) * 100)) : 0;
  const isRunning = job.status === 'running';
  const isPaused = job.status === 'paused';
  const isFinished = job.status === 'completed' || job.status === 'cancelled';

  return (
    <div className="rounded-xl border border-zinc-800 bg-zinc-900/90 px-3.5 py-2.5 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex items-center gap-2 min-w-0">
          <span
            className={`w-2 h-2 rounded-full shrink-0 ${
              isRunning
                ? 'bg-indigo-400 animate-pulse-soft'
                : isPaused
                  ? 'bg-amber-400'
                  : job.failed_count > 0
                    ? 'bg-amber-400'
                    : 'bg-emerald-400'
            }`}
          />
          <span className="font-medium text-zinc-100 truncate">{job.title}</span>
          <span className="tabular-nums text-zinc-400 shrink-0">
            {job.done_count}/{job.total} ({pct}%)
          </span>
          {currentStageHint && isRunning && (
            <span className="text-zinc-400 truncate max-w-md hidden md:inline">
              · {currentStageHint}
            </span>
          )}
          {isPaused && <span className="text-amber-400 font-medium">· 已暂停</span>}
          {job.status === 'completed' && <span className="text-emerald-400 font-medium">· 已完成</span>}
          {job.status === 'cancelled' && <span className="text-zinc-500 font-medium">· 已取消</span>}
        </div>

        <div className="flex items-center gap-2.5 tabular-nums shrink-0">
          <button
            type="button"
            onClick={() => onSelectView?.('staged')}
            className="text-emerald-400 hover:underline cursor-pointer"
            title="筛选已暂存曲目"
          >
            暂存 <strong>{job.staged_count}</strong>
          </button>
          <button
            type="button"
            onClick={() => onSelectView?.('review')}
            className="text-amber-400 hover:underline cursor-pointer"
            title="筛选需人工审核曲目"
          >
            待审 <strong>{job.review_count}</strong>
          </button>
          <button
            type="button"
            onClick={() => onSelectView?.('failed')}
            className="text-rose-400 hover:underline cursor-pointer"
            title="筛选失败待修复曲目"
          >
            失败 <strong>{job.failed_count}</strong>
          </button>

          <div className="flex items-center gap-1.5 pl-1 border-l border-zinc-800">
            {isRunning && (
              <button
                type="button"
                onClick={() => onPause(job.id)}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-md border border-zinc-700 bg-zinc-800/80 hover:bg-zinc-700 text-zinc-200 cursor-pointer"
              >
                <Pause className="w-3 h-3" /> 暂停
              </button>
            )}
            {isPaused && (
              <button
                type="button"
                onClick={() => onResume(job.id)}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-md border border-indigo-500/40 bg-indigo-500/20 hover:bg-indigo-500/30 text-indigo-200 cursor-pointer"
              >
                <Play className="w-3 h-3" /> 继续
              </button>
            )}
            {(isRunning || isPaused) && (
              <button
                type="button"
                onClick={() => onCancel(job.id)}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-md border border-zinc-700 hover:bg-rose-500/20 hover:text-rose-300 text-zinc-400 cursor-pointer"
                title="取消任务"
              >
                <X className="w-3 h-3" />
              </button>
            )}
            {isFinished && job.failed_count > 0 && (
              <button
                type="button"
                onClick={() => onRetryFailed(job.id)}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-md border border-rose-500/40 bg-rose-500/15 hover:bg-rose-500/25 text-rose-200 cursor-pointer"
              >
                <RotateCcw className="w-3 h-3" /> 仅重试失败项 ({job.failed_count})
              </button>
            )}
            <button
              type="button"
              onClick={() => setShowLogs((v) => !v)}
              className={`inline-flex items-center gap-1 px-2 py-1 rounded-md border cursor-pointer ${
                showLogs
                  ? 'border-indigo-500/50 bg-indigo-500/20 text-indigo-200'
                  : 'border-zinc-700 bg-zinc-800/80 hover:bg-zinc-700 text-zinc-300'
              }`}
            >
              <Terminal className="w-3 h-3" /> 实时流
            </button>
            {isFinished && onDismiss && (
              <button
                type="button"
                onClick={onDismiss}
                className="p-1 rounded-md border border-zinc-800 hover:bg-zinc-800 text-zinc-500 hover:text-zinc-200 cursor-pointer"
                title="收起已完成任务条"
                aria-label="收起已完成任务条"
              >
                <X className="w-3 h-3" />
              </button>
            )}
          </div>
        </div>
      </div>

      <div className="w-full h-1.5 rounded-full bg-zinc-800 overflow-hidden">
        <div
          className={`h-full transition-all duration-300 ${
            isPaused ? 'bg-amber-400' : isFinished && job.failed_count > 0 ? 'bg-amber-400' : 'bg-indigo-500'
          }`}
          style={{ width: `${pct}%` }}
        />
      </div>

      {showLogs && (
        <div className="pt-2 border-t border-zinc-800/80 max-h-40 overflow-y-auto font-mono text-[11px] space-y-1">
          {logs.length === 0 ? (
            <div className="text-zinc-500">暂无实时事件日志</div>
          ) : (
            logs.map((l) => (
              <div key={l.id} className="flex items-start gap-2 leading-relaxed">
                <span className="text-zinc-500 shrink-0 tabular-nums">{l.time}</span>
                <span
                  className={
                    l.level === 'error'
                      ? 'text-rose-400'
                      : l.level === 'warn'
                        ? 'text-amber-300'
                        : l.level === 'success'
                          ? 'text-emerald-400'
                          : 'text-zinc-300'
                  }
                >
                  {l.message}
                </span>
              </div>
            ))
          )}
        </div>
      )}
    </div>
  );
}
