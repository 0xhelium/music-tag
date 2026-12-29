import { useState } from 'react';
import { KeyRound, Lock, ShieldCheck, User } from 'lucide-react';
import { api } from '../api';
import type { AuthStatus } from '../types';

interface Props {
  status: AuthStatus;
  onSuccess: () => void;
}

export function AuthGate({ status, onSuccess }: Props) {
  const isSetup = !status.initialized;
  const [username, setUsername] = useState(isSetup ? 'admin' : '');
  const [password, setPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    if (isSetup) {
      if (password.length < 6) {
        setError('密码长度至少为 6 位');
        return;
      }
      if (password !== confirmPassword) {
        setError('两次输入的密码不一致');
        return;
      }
    }
    setBusy(true);
    try {
      if (isSetup) {
        await api.authSetup(username.trim(), password);
      } else {
        await api.authLogin(username.trim(), password);
      }
      onSuccess();
    } catch (err: any) {
      setError(err.message || (isSetup ? '初始化账号失败' : '登录失败'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="min-h-screen bg-zinc-950 text-zinc-100 flex items-center justify-center p-4">
      <div className="w-full max-w-sm rounded-2xl border border-zinc-800 bg-zinc-900/90 p-6 shadow-2xl space-y-5">
        <div className="flex items-center gap-3">
          <div className="w-10 h-10 rounded-xl bg-indigo-600 text-white font-bold text-sm flex items-center justify-center shadow">
            TF
          </div>
          <div>
            <h1 className="text-base font-semibold tracking-tight text-zinc-100">
              {isSetup ? '初始化 TagFlow 管理员' : '登录 TagFlow 工作台'}
            </h1>
            <p className="text-xs text-zinc-400">
              {isSetup ? '首次启动，请创建用于保护曲库写盘权限的账号' : '请输入管理员账号密码以管理曲库'}
            </p>
          </div>
        </div>

        {error && (
          <div
            role="alert"
            className="rounded-lg border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs text-rose-200"
          >
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-3.5 text-xs">
          <label className="block space-y-1.5">
            <span className="text-zinc-300 font-medium">用户名</span>
            <div className="relative">
              <User className="w-3.5 h-3.5 text-zinc-500 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="text"
                required
                autoFocus={!isSetup}
                autoComplete="username"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                placeholder="admin"
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 pl-9 pr-3 py-2 text-zinc-100 placeholder:text-zinc-600 focus:outline-none focus:border-indigo-500"
              />
            </div>
          </label>

          <label className="block space-y-1.5">
            <span className="text-zinc-300 font-medium">密码</span>
            <div className="relative">
              <Lock className="w-3.5 h-3.5 text-zinc-500 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="password"
                required
                autoFocus={isSetup}
                autoComplete={isSetup ? 'new-password' : 'current-password'}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={isSetup ? '至少 6 位密码' : '输入密码'}
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 pl-9 pr-3 py-2 text-zinc-100 placeholder:text-zinc-600 focus:outline-none focus:border-indigo-500"
              />
            </div>
          </label>

          {isSetup && (
            <label className="block space-y-1.5">
              <span className="text-zinc-300 font-medium">确认密码</span>
              <div className="relative">
                <KeyRound className="w-3.5 h-3.5 text-zinc-500 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
                <input
                  type="password"
                  required
                  autoComplete="new-password"
                  value={confirmPassword}
                  onChange={(e) => setConfirmPassword(e.target.value)}
                  placeholder="再次输入密码"
                  className="w-full rounded-lg border border-zinc-700 bg-zinc-950 pl-9 pr-3 py-2 text-zinc-100 placeholder:text-zinc-600 focus:outline-none focus:border-indigo-500"
                />
              </div>
            </label>
          )}

          <button
            type="submit"
            disabled={busy}
            className="w-full py-2.5 rounded-lg text-xs font-medium bg-indigo-600 hover:bg-indigo-500 disabled:opacity-50 text-white transition cursor-pointer flex items-center justify-center gap-1.5"
          >
            <ShieldCheck className="w-4 h-4" />
            {busy ? '处理中...' : isSetup ? '创建账号并进入工作台' : '登录'}
          </button>
        </form>

        <div className="pt-2 border-t border-zinc-800 text-[11px] text-zinc-500 leading-relaxed">
          {isSetup
            ? '提示：NAS Docker 部署也可通过环境变量 TAGFLOW_AUTH_USER / TAGFLOW_AUTH_PASS 预置管理员账号。'
            : '会话采用 HttpOnly Cookie 安全存储；本机纯单人使用启动时可加 -no-auth 跳过登录。'}
        </div>
      </div>
    </div>
  );
}
