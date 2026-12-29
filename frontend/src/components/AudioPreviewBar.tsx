import { useEffect, useRef, useState } from 'react';
import { Pause, Play, Volume2 } from 'lucide-react';
import { formatDuration } from '../api';

interface Props {
  trackId: string;
  durationMs: number;
  toggleSignal: number;
}

const BARS = [28, 52, 76, 40, 88, 64, 96, 48, 72, 84, 36, 68, 92, 54, 62, 78, 44, 86, 58, 46, 70, 82, 38, 60];

export function AudioPreviewBar({ trackId, durationMs, toggleSignal }: Props) {
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const [playing, setPlaying] = useState(false);
  const [currentMs, setCurrentMs] = useState(0);
  const [totalMs, setTotalMs] = useState(durationMs || 0);

  useEffect(() => {
    setPlaying(false);
    setCurrentMs(0);
    setTotalMs(durationMs || 0);
    if (audioRef.current) {
      audioRef.current.pause();
      audioRef.current.currentTime = 0;
    }
  }, [trackId, durationMs]);

  useEffect(() => {
    if (toggleSignal === 0) return;
    togglePlay();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [toggleSignal]);

  const togglePlay = () => {
    const el = audioRef.current;
    if (!el) return;
    if (el.paused) {
      el.play().then(() => setPlaying(true)).catch(() => setPlaying(false));
    } else {
      el.pause();
      setPlaying(false);
    }
  };

  const progress = totalMs > 0 ? Math.min(1, currentMs / totalMs) : 0;

  return (
    <div className="rounded-lg border border-zinc-800 bg-zinc-950/70 px-3 py-2 flex items-center gap-3">
      <audio
        ref={audioRef}
        src={`/api/tracks/${encodeURIComponent(trackId)}/audio`}
        preload="none"
        onTimeUpdate={(e) => {
          const el = e.currentTarget;
          setCurrentMs(el.currentTime * 1000);
          if (el.duration && isFinite(el.duration)) {
            setTotalMs(el.duration * 1000);
          }
        }}
        onEnded={() => setPlaying(false)}
      />

      <button
        type="button"
        onClick={togglePlay}
        className="w-7 h-7 rounded-full bg-indigo-500 hover:bg-indigo-400 text-white flex items-center justify-center shrink-0 transition cursor-pointer"
        title="试听核对 (Space)"
        aria-label={playing ? '暂停试听' : '播放试听'}
      >
        {playing ? <Pause className="w-3.5 h-3.5" /> : <Play className="w-3.5 h-3.5 ml-0.5" />}
      </button>

      <div
        className="flex-1 flex items-end gap-[3px] h-7 cursor-pointer"
        onClick={(e) => {
          const el = audioRef.current;
          if (!el || !totalMs) return;
          const rect = e.currentTarget.getBoundingClientRect();
          const ratio = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width));
          el.currentTime = (totalMs / 1000) * ratio;
          setCurrentMs(totalMs * ratio);
        }}
        title="点击波形任意位置跳转试听"
      >
        {BARS.map((h, i) => {
          const filled = i / BARS.length <= progress;
          return (
            <span
              key={i}
              className={`flex-1 rounded-full transition-colors ${
                filled ? 'bg-indigo-400' : 'bg-zinc-700/80'
              }`}
              style={{ height: `${Math.max(20, h)}%` }}
            />
          );
        })}
      </div>

      <div className="flex items-center gap-1.5 text-[11px] text-zinc-400 tabular-nums shrink-0">
        <Volume2 className="w-3.5 h-3.5 text-zinc-500" />
        <span>
          {formatDuration(currentMs)} / {formatDuration(totalMs)}
        </span>
      </div>
    </div>
  );
}
