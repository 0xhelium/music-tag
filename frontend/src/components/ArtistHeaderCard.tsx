import { useEffect, useRef, useState } from 'react';
import { FolderOutput, ImagePlus, Link2, Loader2, Mic2, Sparkles, X, ZoomIn } from 'lucide-react';
import { api } from '../api';
import type { ArtistProfile } from '../types';

interface Props {
  artistName: string;
  onUpdated: () => void;
  onNotify: (m: string, lvl?: 'info' | 'success' | 'error') => void;
}

export function ArtistHeaderCard({ artistName, onUpdated, onNotify }: Props) {
  const [profile, setProfile] = useState<ArtistProfile | null>(null);
  const [busy, setBusy] = useState(false);
  const [showUrl, setShowUrl] = useState(false);
  const [urlInput, setUrlInput] = useState('');
  const [zoomOpen, setZoomOpen] = useState(false);
  const fileRef = useRef<HTMLInputElement | null>(null);
  const zoomRef = useRef<HTMLDialogElement | null>(null);

  useEffect(() => {
    setProfile(null);
    setShowUrl(false);
    setUrlInput('');
    api.getArtist(artistName).then(setProfile).catch(() => {});
  }, [artistName]);

  useEffect(() => {
    const dlg = zoomRef.current;
    if (!dlg) return;
    if (zoomOpen && !dlg.open) dlg.showModal();
    else if (!zoomOpen && dlg.open) dlg.close();
  }, [zoomOpen]);

  const handleScrape = async (customUrl?: string) => {
    setBusy(true);
    try {
      const res = await api.scrapeArtistAvatar(artistName, customUrl);
      setProfile(res.artist);
      setUrlInput('');
      setShowUrl(false);
      onUpdated();
      onNotify(`已获取「${artistName}」歌手头像（来源：${res.artist.source}）`, 'success');
    } catch (err: any) {
      onNotify(err.message || '刮取歌手头像失败', 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setBusy(true);
    try {
      const res = await api.uploadArtistAvatar(artistName, file);
      setProfile(res.artist);
      onUpdated();
      onNotify(`已上传「${artistName}」自定义歌手头像`, 'success');
    } catch (err: any) {
      onNotify(err.message || '上传失败', 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleExport = async () => {
    setBusy(true);
    try {
      const res = await api.exportArtistAvatar(artistName);
      setProfile(res.artist);
      onUpdated();
      onNotify(`已导出歌手封面至：${res.exported_path}`, 'success');
    } catch (err: any) {
      onNotify(err.message || '导出歌手封面失败', 'error');
    } finally {
      setBusy(false);
    }
  };

  const avatarSrc = profile?.avatar_blob ? api.artistAvatarUrl(artistName, profile.avatar_blob) : '';

  return (
    <div className="shrink-0 px-3.5 py-2.5 border-b border-zinc-800/80 bg-zinc-900/50 space-y-2">
      <div className="flex items-center justify-between gap-3">
        <div className="flex items-center gap-3 min-w-0">
          <button
            type="button"
            disabled={!avatarSrc}
            onClick={() => avatarSrc && setZoomOpen(true)}
            className="w-12 h-12 rounded-full bg-zinc-900 border border-zinc-700 overflow-hidden shrink-0 flex items-center justify-center relative group disabled:cursor-default cursor-pointer"
            title={avatarSrc ? '点击放大预览歌手头像' : '暂无歌手头像'}
          >
            {avatarSrc ? (
              <>
                <img src={avatarSrc} alt={artistName} className="w-full h-full object-cover" />
                <span className="absolute inset-0 bg-black/45 opacity-0 group-hover:opacity-100 flex items-center justify-center transition">
                  <ZoomIn className="w-4 h-4 text-white" />
                </span>
              </>
            ) : (
              <Mic2 className="w-5 h-5 text-zinc-500" />
            )}
          </button>

          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className="text-sm font-semibold text-zinc-100 truncate">{artistName}</span>
              {profile?.source && (
                <span className="px-1.5 py-0.5 rounded bg-zinc-800 text-[10px] text-zinc-400 shrink-0">
                  {profile.source}
                  {profile.width ? ` · ${profile.width}×${profile.height}` : ''}
                </span>
              )}
            </div>
            <div className="text-[11px] text-zinc-400 truncate mt-0.5">
              {profile ? `${profile.track_count} 首歌曲 · ${profile.album_count} 张专辑` : '加载歌手信息...'}
              {profile?.detected_dir
                ? ` · 检测到歌手目录: ${profile.detected_dir}`
                : ' · 未检测到独立歌手目录（导出将存至 data/artists）'}
            </div>
            {profile?.exported_path && (
              <div className="text-[10px] text-emerald-400 truncate">已导出: {profile.exported_path}</div>
            )}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-1.5 shrink-0">
          <button
            type="button"
            disabled={busy}
            onClick={() => handleScrape()}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white cursor-pointer"
          >
            {busy ? <Loader2 className="w-3 h-3 animate-spin" /> : <Sparkles className="w-3 h-3" />}
            刮取头像
          </button>

          <input
            ref={fileRef}
            type="file"
            accept="image/jpeg,image/png,image/webp,image/gif"
            onChange={handleUpload}
            className="hidden"
          />
          <button
            type="button"
            disabled={busy}
            onClick={() => fileRef.current?.click()}
            className="inline-flex items-center gap-1 px-2 py-1.5 rounded-lg text-xs border border-zinc-700 bg-zinc-900 hover:bg-zinc-800 text-zinc-200 cursor-pointer"
          >
            <ImagePlus className="w-3.5 h-3.5 text-indigo-400" /> 上传
          </button>

          <button
            type="button"
            disabled={busy}
            onClick={() => setShowUrl((v) => !v)}
            className="inline-flex items-center gap-1 px-2 py-1.5 rounded-lg text-xs border border-zinc-700 bg-zinc-900 hover:bg-zinc-800 text-zinc-200 cursor-pointer"
            title="粘贴网易云歌手链接或图片直链"
          >
            <Link2 className="w-3.5 h-3.5" />
          </button>

          {profile?.avatar_blob && (
            <button
              type="button"
              disabled={busy}
              onClick={handleExport}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-emerald-500/40 bg-emerald-500/15 hover:bg-emerald-500/25 text-emerald-300 cursor-pointer"
              title="将歌手头像写入歌手目录 artist.jpg（供 Navidrome / Jellyfin 自动识别）"
            >
              <FolderOutput className="w-3.5 h-3.5" /> 导出 artist.jpg
            </button>
          )}
        </div>
      </div>

      {showUrl && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (urlInput.trim()) handleScrape(urlInput.trim());
          }}
          className="flex gap-2 pt-1"
        >
          <input
            type="url"
            value={urlInput}
            onChange={(e) => setUrlInput(e.target.value)}
            placeholder="贴入网易云歌手链接 (music.163.com/#/artist?id=...) 或头像图片 URL"
            className="flex-1 rounded-lg border border-zinc-700 bg-zinc-950 px-2.5 py-1 text-xs text-zinc-100 focus:outline-none focus:border-indigo-500"
          />
          <button
            type="submit"
            disabled={busy || !urlInput.trim()}
            className="px-3 py-1 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white cursor-pointer"
          >
            拉取
          </button>
        </form>
      )}

      <dialog
        ref={zoomRef}
        onClose={(e) => {
          e.currentTarget.returnValue = '';
          setZoomOpen(false);
        }}
        aria-labelledby="artist-avatar-title"
        className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-lg rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
      >
        {avatarSrc && (
          <div>
            <div className="px-4 py-3 border-b border-zinc-800 flex items-center justify-between">
              <h1 id="artist-avatar-title" className="text-xs font-semibold">
                歌手头像 · {artistName}
              </h1>
              <form method="dialog">
                <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:bg-zinc-800 cursor-pointer">
                  <X className="w-4 h-4" />
                </button>
              </form>
            </div>
            <div className="p-4 bg-zinc-950/70 flex items-center justify-center">
              <img src={avatarSrc} alt={artistName} className="max-h-[65vh] rounded-xl object-contain" />
            </div>
          </div>
        )}
      </dialog>
    </div>
  );
}
