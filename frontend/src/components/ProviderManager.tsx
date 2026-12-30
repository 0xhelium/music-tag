import { useEffect, useRef, useState } from 'react';
import { AlertTriangle, Check, Loader2, Plus, Puzzle, RefreshCw, Trash2, Upload, X } from 'lucide-react';
import { api } from '../api';
import type {
  DownloadProviderConfigField,
  DownloadProviderInstance,
  DownloadProviderManifest,
  InstalledDownloadProvider,
} from '../types';

interface ProviderFormState {
  mode: 'create' | 'edit';
  pluginId: string;
  instanceId?: string;
  name: string;
  enabled: boolean;
  config: Record<string, string>;
  secretsSet: string[];
}

function initialConfigFor(manifest: DownloadProviderManifest, existing?: DownloadProviderInstance): Record<string, string> {
  const cfg: Record<string, string> = {};
  for (const f of manifest.config_fields || []) {
    if (f.type === 'boolean') {
      cfg[f.key] = existing?.config[f.key] ?? f.default ?? 'false';
    } else if (f.secret) {
      cfg[f.key] = '';
    } else {
      cfg[f.key] = existing?.config[f.key] ?? f.default ?? '';
    }
  }
  return cfg;
}

function fieldPlaceholder(f: DownloadProviderConfigField, isSecretSet: boolean): string {
  if (f.secret && isSecretSet) return '已设置，留空保持不变';
  const base = f.placeholder || '';
  if (f.env_allowed) {
    return base ? `${base}（也可填 env:环境变量名）` : '可直接填写，或填 env:环境变量名';
  }
  return base;
}

export function ProviderManager({
  open,
  onClose,
  onChanged,
}: {
  open: boolean;
  onClose: () => void;
  onChanged: () => void;
}) {
  const ref = useRef<HTMLDialogElement | null>(null);
  const fileRef = useRef<HTMLInputElement | null>(null);
  const [packages, setPackages] = useState<InstalledDownloadProvider[]>([]);
  const [instances, setInstances] = useState<DownloadProviderInstance[]>([]);
  const [platform, setPlatform] = useState('');
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);
  const [uploading, setUploading] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [form, setForm] = useState<ProviderFormState | null>(null);
  const [formBusy, setFormBusy] = useState(false);

  useEffect(() => {
    const dlg = ref.current;
    if (!dlg) return;
    if (open && !dlg.open) dlg.showModal();
    else if (!open && dlg.open) dlg.close();
  }, [open]);

  useEffect(() => {
    const dlg = ref.current;
    if (!dlg) return;
    const onDialogClose = () => onClose();
    dlg.addEventListener('close', onDialogClose);
    return () => dlg.removeEventListener('close', onDialogClose);
  }, [onClose]);

  const load = async () => {
    setLoading(true);
    try {
      const [pkgRes, instRes] = await Promise.all([api.listDownloadProviderTypes(), api.listDownloadProviderInstances()]);
      setPackages(pkgRes.providers || []);
      setPlatform(pkgRes.platform || '');
      setInstances(instRes.instances || []);
    } catch (err: any) {
      setError(err.message || '加载下载源失败');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!open) return;
    setError('');
    setNotice('');
    setForm(null);
    load();
  }, [open]);

  const supportedPackages = packages.filter((p) => p.platform_supported);

  const openCreateForm = (pluginId?: string) => {
    const pkg = supportedPackages.find((p) => p.manifest.id === pluginId) || supportedPackages[0];
    if (!pkg) {
      setError('还没有适用于当前平台的 Provider 包，请先上传 ZIP 包');
      return;
    }
    setForm({
      mode: 'create',
      pluginId: pkg.manifest.id,
      name: pkg.manifest.name,
      enabled: true,
      config: initialConfigFor(pkg.manifest),
      secretsSet: [],
    });
    setError('');
    setNotice('');
  };

  const changeFormPlugin = (pluginId: string) => {
    const pkg = supportedPackages.find((p) => p.manifest.id === pluginId);
    if (!pkg) return;
    setForm((prev) =>
      prev
        ? {
            ...prev,
            pluginId,
            name: pkg.manifest.name,
            config: initialConfigFor(pkg.manifest),
            secretsSet: [],
          }
        : prev
    );
  };

  const openEditForm = (inst: DownloadProviderInstance) => {
    const pkg = packages.find((p) => p.manifest.id === inst.plugin_id);
    const manifest = pkg?.manifest;
    setForm({
      mode: 'edit',
      pluginId: inst.plugin_id,
      instanceId: inst.id,
      name: inst.name,
      enabled: inst.enabled,
      config: manifest ? initialConfigFor(manifest, inst) : { ...inst.config },
      secretsSet: inst.secrets_set || [],
    });
    setError('');
    setNotice('');
  };

  const setConfigValue = (key: string, value: string) => {
    setForm((prev) => (prev ? { ...prev, config: { ...prev.config, [key]: value } } : prev));
  };

  const handleSaveForm = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!form) return;
    if (form.mode === 'create' && !form.pluginId) {
      setError('请选择一个 Provider 包');
      return;
    }
    const pkg = packages.find((p) => p.manifest.id === form.pluginId);
    if (!pkg) {
      setError('Provider 包已不存在');
      return;
    }
    setFormBusy(true);
    setError('');
    try {
      if (form.mode === 'create') {
        await api.createDownloadProviderInstance({
          plugin_id: form.pluginId,
          name: form.name.trim(),
          config: form.config,
          enabled: form.enabled,
        });
        setNotice('Provider 实例已创建，请测试连接后使用');
      } else if (form.instanceId) {
        await api.updateDownloadProviderInstance(form.instanceId, {
          name: form.name.trim(),
          config: form.config,
          enabled: form.enabled,
        });
        setNotice('Provider 实例已保存');
      }
      setForm(null);
      await load();
      onChanged();
    } catch (err: any) {
      setError(err.message || '保存 Provider 实例失败');
    } finally {
      setFormBusy(false);
    }
  };

  const handleUploadFile = async (file: File | undefined) => {
    if (!file) return;
    if (!file.name.toLowerCase().endsWith('.zip')) {
      setError('Provider 包必须是 ZIP 文件');
      return;
    }
    setUploading(true);
    setError('');
    setNotice('');
    try {
      const installed = await api.uploadDownloadProviderPackage(file);
      setNotice(`已安装 ${installed.manifest.name} ${installed.manifest.version}`);
      await load();
      onChanged();
    } catch (err: any) {
      setError(err.message || '上传 Provider 包失败');
    } finally {
      setUploading(false);
      if (fileRef.current) fileRef.current.value = '';
    }
  };

  const handleUninstall = async (pkg: InstalledDownloadProvider) => {
    if (!window.confirm(`卸载 Provider 包「${pkg.manifest.name}」？只有不再被任何实例使用时才能卸载。`)) return;
    setBusy(`uninstall:${pkg.manifest.id}`);
    setError('');
    try {
      await api.uninstallDownloadProviderPackage(pkg.manifest.id);
      setNotice(`已卸载 ${pkg.manifest.name}`);
      await load();
      onChanged();
    } catch (err: any) {
      setError(err.message || '卸载 Provider 包失败');
    } finally {
      setBusy(null);
    }
  };

  const handleToggleInstance = async (inst: DownloadProviderInstance) => {
    setBusy(`toggle:${inst.id}`);
    setError('');
    try {
      await api.updateDownloadProviderInstance(inst.id, { enabled: !inst.enabled });
      setNotice(inst.enabled ? '已停用该实例；新任务不会再使用它' : '已启用该实例');
      await load();
      onChanged();
    } catch (err: any) {
      setError(err.message || '更新 Provider 实例失败');
    } finally {
      setBusy(null);
    }
  };

  const handleTestInstance = async (inst: DownloadProviderInstance) => {
    setBusy(`test:${inst.id}`);
    setError('');
    setNotice('');
    try {
      const res = await api.testDownloadProviderInstance(inst.id);
      setNotice(`${inst.name}：${res.message}`);
    } catch (err: any) {
      setError(`${inst.name} 测试失败：${err.message || '未知错误'}`);
    } finally {
      setBusy(null);
    }
  };

  const handleDeleteInstance = async (inst: DownloadProviderInstance) => {
    if (!window.confirm(`删除 Provider 实例「${inst.name}」？历史任务仍会保留，但新任务不能再使用它。`)) return;
    setBusy(`delete:${inst.id}`);
    setError('');
    try {
      await api.deleteDownloadProviderInstance(inst.id);
      setNotice('Provider 实例已删除');
      await load();
      onChanged();
    } catch (err: any) {
      setError(err.message || '删除 Provider 实例失败');
    } finally {
      setBusy(null);
    }
  };

  const manifestForForm = form ? packages.find((p) => p.manifest.id === form.pluginId)?.manifest || null : null;

  return (
    <dialog
      ref={ref}
      aria-labelledby="provider-manager-title"
      className="m-auto w-full max-w-[calc(100vw-1.5rem)] sm:max-w-3xl rounded-2xl border border-zinc-800 bg-zinc-900 text-zinc-100 p-0 shadow-2xl"
    >
      <div className="px-5 py-4 border-b border-zinc-800 flex items-center justify-between gap-3">
        <div>
          <h2 id="provider-manager-title" className="text-sm font-semibold flex items-center gap-2">
            <Puzzle className="w-4 h-4 text-indigo-400" /> 下载源管理
          </h2>
          <p className="text-[11px] text-zinc-400 mt-1">当前宿主平台：{platform || '加载中...'}。不预装任何 Provider；先安装包，再创建并启用实例。</p>
        </div>
        <form method="dialog">
          <button type="submit" aria-label="关闭" className="p-1 rounded-lg text-zinc-400 hover:text-zinc-100 hover:bg-zinc-800 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </form>
      </div>

      <div className="p-5 space-y-4 max-h-[78vh] overflow-y-auto">
        {error && (
          <div role="alert" className="flex items-start gap-2 rounded-xl border border-rose-500/40 bg-rose-500/10 px-3 py-2.5 text-[11px] text-rose-200">
            <AlertTriangle className="w-3.5 h-3.5 mt-0.5 shrink-0" />
            <span className="flex-1 break-words">{error}</span>
            <button type="button" onClick={() => setError('')} className="cursor-pointer"><X className="w-3 h-3" /></button>
          </div>
        )}
        {notice && (
          <div className="rounded-xl border border-emerald-500/35 bg-emerald-500/10 px-3 py-2.5 text-[11px] text-emerald-200 break-words">{notice}</div>
        )}

        <section className="rounded-xl border border-amber-500/35 bg-amber-500/10 p-3.5 space-y-2">
          <div className="text-xs font-medium text-amber-200 flex items-center gap-1.5">
            <AlertTriangle className="w-3.5 h-3.5" /> 上传并安装 Provider 包将在服务器上执行其中的程序
          </div>
          <p className="text-[11px] text-amber-100/80 leading-relaxed">
            Provider 以 TagFlow 服务进程的账号权限运行，仅应安装你信任的包。请确认包来源可靠；不要上传来源不明的可执行文件。
          </p>
          <div className="flex flex-wrap items-center gap-2 pt-1">
            <input
              ref={fileRef}
              type="file"
              accept=".zip,application/zip"
              className="hidden"
              onChange={(e) => handleUploadFile(e.target.files?.[0])}
            />
            <button
              type="button"
              disabled={uploading}
              onClick={() => fileRef.current?.click()}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-amber-500/45 bg-amber-500/15 hover:bg-amber-500/25 disabled:opacity-40 text-[11px] text-amber-100 cursor-pointer"
            >
              {uploading ? <Loader2 className="w-3 h-3 animate-spin" /> : <Upload className="w-3 h-3" />}
              {uploading ? '安装中...' : '上传 Provider 包（ZIP）'}
            </button>
            <button type="button" onClick={load} disabled={loading} className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-zinc-700 bg-zinc-800/70 hover:bg-zinc-700 disabled:opacity-40 text-[11px] text-zinc-300 cursor-pointer">
              <RefreshCw className={`w-3 h-3 ${loading ? 'animate-spin' : ''}`} /> 刷新
            </button>
          </div>
        </section>

        <section className="space-y-2">
          <div className="text-xs font-medium text-zinc-200">已安装的 Provider 包（{packages.length}）</div>
          {packages.length === 0 ? (
            <div className="rounded-xl border border-dashed border-zinc-700 p-5 text-center text-[11px] text-zinc-500">
              还没有安装任何 Provider 包。上传官方或第三方 ZIP 包后，这里会显示其能力和支持平台。
            </div>
          ) : (
            <div className="space-y-2">
              {packages.map((pkg) => {
                const instCount = instances.filter((i) => i.plugin_id === pkg.manifest.id).length;
                return (
                <div key={pkg.manifest.id} className="rounded-xl border border-zinc-800 bg-zinc-950/50 p-3 flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-medium text-zinc-100">{pkg.manifest.name} <span className="text-zinc-500 font-normal">v{pkg.manifest.version}</span></div>
                    <div className="text-[11px] text-zinc-500 mt-0.5">ID: <span className="font-mono">{pkg.manifest.id}</span> · 平台支持：{pkg.platform_supported ? '当前服务器可用' : '不支持当前服务器'}</div>
                    <div className="text-[11px] text-zinc-400 mt-1">{pkg.manifest.description || '无描述'}</div>
                    <div className="flex flex-wrap gap-1.5 mt-2 text-[10px]">
                      {pkg.manifest.sources.map((s) => (
                        <span key={s.key} className="px-1.5 py-0.5 rounded bg-zinc-800 text-zinc-300">{s.name}</span>
                      ))}
                      {pkg.manifest.capabilities.map((c) => (
                        <span key={c} className="px-1.5 py-0.5 rounded bg-indigo-500/10 text-indigo-300 border border-indigo-500/20">{c}</span>
                      ))}
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    {instCount > 0 ? (
                      <span
                        className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-emerald-500/35 bg-emerald-500/10 text-[11px] text-emerald-300 font-medium"
                        title="已添加实例（如需添加多个实例，请点击下方「Provider 实例」右侧的「+ 添加实例」）"
                      >
                        <Check className="w-3 h-3" /> {instCount > 1 ? `已添加 (${instCount})` : '已添加'}
                      </span>
                    ) : (
                      <button
                        type="button"
                        disabled={!pkg.platform_supported}
                        onClick={() => openCreateForm(pkg.manifest.id)}
                        className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-indigo-500/40 bg-indigo-500/15 hover:bg-indigo-500/25 disabled:opacity-40 text-[11px] text-indigo-200 cursor-pointer"
                      >
                        <Plus className="w-3 h-3" /> 添加实例
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={busy !== null}
                      onClick={() => handleUninstall(pkg)}
                      className="p-1.5 rounded-lg border border-zinc-700 hover:border-rose-500/40 hover:bg-rose-500/15 text-zinc-400 hover:text-rose-300 disabled:opacity-40 cursor-pointer"
                      title="卸载 Provider 包"
                    >
                      {busy === `uninstall:${pkg.manifest.id}` ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Trash2 className="w-3.5 h-3.5" />}
                    </button>
                  </div>
                </div>
                );
              })}
            </div>
          )}
        </section>

        <section className="space-y-2">
          <div className="flex items-center justify-between">
            <div className="text-xs font-medium text-zinc-200">Provider 实例（{instances.length}）</div>
            <button
              type="button"
              disabled={supportedPackages.length === 0}
              onClick={() => openCreateForm()}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-zinc-700 bg-zinc-800/70 hover:bg-zinc-700 disabled:opacity-40 text-[11px] text-zinc-200 cursor-pointer"
            >
              <Plus className="w-3 h-3" /> 添加实例
            </button>
          </div>
          {instances.length === 0 ? (
            <div className="rounded-xl border border-dashed border-zinc-700 p-5 text-center text-[11px] text-zinc-500">
              还没有配置实例。安装 Provider 包后，用它创建一个连接并启用，下载页面才能选择它。
            </div>
          ) : (
            <div className="space-y-2">
              {instances.map((inst) => (
                <div key={inst.id} className="rounded-xl border border-zinc-800 bg-zinc-950/50 p-3 space-y-2">
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="text-xs font-medium text-zinc-100">{inst.name}</div>
                      <div className="text-[10px] text-zinc-500 mt-0.5">
                        {inst.plugin_name || inst.plugin_id} {inst.plugin_version ? `v${inst.plugin_version}` : ''} · {inst.enabled ? '已启用' : '已停用'}
                        {!inst.plugin_installed ? ' · 插件包已卸载' : ''}
                      </div>
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <button type="button" disabled={busy !== null || !inst.enabled || !inst.plugin_installed} onClick={() => handleTestInstance(inst)} className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border border-zinc-700 hover:bg-zinc-800 disabled:opacity-40 text-[10px] text-zinc-300 cursor-pointer">
                        {busy === `test:${inst.id}` ? <Loader2 className="w-3 h-3 animate-spin" /> : null} 测试连接
                      </button>
                      <button type="button" disabled={busy !== null} onClick={() => handleToggleInstance(inst)} className="px-2 py-1 rounded-lg border border-zinc-700 hover:bg-zinc-800 disabled:opacity-40 text-[10px] text-zinc-300 cursor-pointer">
                        {inst.enabled ? '停用' : '启用'}
                      </button>
                      <button type="button" disabled={busy !== null} onClick={() => openEditForm(inst)} className="px-2 py-1 rounded-lg border border-zinc-700 hover:bg-zinc-800 disabled:opacity-40 text-[10px] text-zinc-300 cursor-pointer">
                        配置
                      </button>
                      <button type="button" disabled={busy !== null} onClick={() => handleDeleteInstance(inst)} className="p-1 rounded-lg border border-zinc-700 hover:border-rose-500/40 hover:bg-rose-500/15 text-zinc-400 hover:text-rose-300 disabled:opacity-40 cursor-pointer" title="删除实例">
                        {busy === `delete:${inst.id}` ? <Loader2 className="w-3 h-3 animate-spin" /> : <Trash2 className="w-3 h-3" />}
                      </button>
                    </div>
                  </div>
                  <div className="flex flex-wrap gap-1.5 text-[10px]">
                    {inst.sources.map((s) => <span key={s.key} className="px-1.5 py-0.5 rounded bg-zinc-800 text-zinc-300">{s.name}</span>)}
                    {inst.capabilities.map((c) => <span key={c} className="px-1.5 py-0.5 rounded bg-zinc-900 border border-zinc-800 text-zinc-400">{c}</span>)}
                  </div>
                </div>
              ))}
            </div>
          )}
        </section>
      </div>

      {form && manifestForForm && (
        <div className="fixed inset-0 z-50 bg-zinc-950/90 backdrop-blur-sm flex items-start justify-center p-4 overflow-y-auto">
          <form onSubmit={handleSaveForm} className="w-full max-w-xl rounded-2xl border border-zinc-700 bg-zinc-900 p-5 space-y-4 my-6 shadow-2xl">
            <div className="flex items-center justify-between gap-2">
              <h3 className="text-sm font-semibold">{form.mode === 'create' ? '添加 Provider 实例' : '配置 Provider 实例'}</h3>
              <button type="button" onClick={() => setForm(null)} className="p-1 rounded-lg text-zinc-400 hover:text-zinc-100 hover:bg-zinc-800 cursor-pointer"><X className="w-4 h-4" /></button>
            </div>
            {form.mode === 'create' && (
              <label className="block space-y-1 text-[11px] text-zinc-400">
                <span>Provider 包</span>
                <select value={form.pluginId} onChange={(e) => changeFormPlugin(e.target.value)} className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100">
                  {supportedPackages.map((p) => <option key={p.manifest.id} value={p.manifest.id}>{p.manifest.name} v{p.manifest.version}</option>)}
                </select>
              </label>
            )}
            <label className="block space-y-1 text-[11px] text-zinc-400">
              <span>实例名称</span>
              <input
                type="text"
                value={form.name}
                onChange={(e) => setForm({ ...form, name: e.target.value })}
                placeholder={manifestForForm.name}
                className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100"
              />
            </label>
            {(manifestForForm.config_fields || []).length > 0 ? (
              <div className="space-y-3">
                {(manifestForForm.config_fields || []).map((f) => {
                  const value = form.config[f.key] ?? '';
                  const isSecretSet = Boolean(f.secret && form.secretsSet.includes(f.key));
                  if (f.type === 'boolean') {
                    return (
                      <label key={f.key} className="flex items-start gap-2 text-[11px] text-zinc-300 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={value === 'true'}
                          onChange={(e) => setConfigValue(f.key, e.target.checked ? 'true' : 'false')}
                          className="mt-0.5 accent-indigo-500"
                        />
                        <span>
                          {f.label}
                          {f.required ? <span className="text-rose-400"> *</span> : null}
                          {f.help ? <span className="block text-[10px] text-zinc-500 mt-0.5">{f.help}</span> : null}
                        </span>
                      </label>
                    );
                  }
                  return (
                    <label key={f.key} className="block space-y-1 text-[11px] text-zinc-400">
                      <span>
                        {f.label}
                        {f.required ? <span className="text-rose-400"> *</span> : null}
                        {f.secret ? <span className="text-zinc-500">（不会回显）</span> : null}
                      </span>
                      {f.type === 'select' ? (
                        <select
                          value={value}
                          onChange={(e) => setConfigValue(f.key, e.target.value)}
                          className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100"
                        >
                          {(f.options || []).map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}
                        </select>
                      ) : (
                        <input
                          type={f.type === 'password' ? 'password' : f.type === 'number' ? 'number' : f.type === 'url' ? 'url' : 'text'}
                          value={value}
                          onChange={(e) => setConfigValue(f.key, e.target.value)}
                          placeholder={fieldPlaceholder(f, isSecretSet)}
                          className="w-full rounded-lg border border-zinc-700 bg-zinc-950 px-3 py-2 text-xs text-zinc-100 placeholder:text-zinc-600"
                        />
                      )}
                      {f.help ? <span className="block text-[10px] text-zinc-500 leading-relaxed">{f.help}</span> : null}
                    </label>
                  );
                })}
              </div>
            ) : (
              <p className="text-[11px] text-zinc-500">该 Provider 不需要额外配置。</p>
            )}
            <label className="flex items-center gap-2 text-[11px] text-zinc-300 cursor-pointer">
              <input type="checkbox" checked={form.enabled} onChange={(e) => setForm({ ...form, enabled: e.target.checked })} className="accent-indigo-500" />
              保存后启用该实例（启用后下载页才会显示）
            </label>
            <div className="flex justify-end gap-2 pt-1">
              <button type="button" onClick={() => setForm(null)} className="px-3 py-1.5 rounded-lg border border-zinc-700 text-zinc-300 hover:bg-zinc-800 text-[11px] cursor-pointer">取消</button>
              <button type="submit" disabled={formBusy || !form.name.trim()} className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white text-[11px] cursor-pointer">
                {formBusy ? <Loader2 className="w-3 h-3 animate-spin" /> : null} 保存
              </button>
            </div>
          </form>
        </div>
      )}
    </dialog>
  );
}
