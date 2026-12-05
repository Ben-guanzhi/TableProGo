import React, { useCallback, useEffect, useState } from 'react';
import { FiPower, FiRefreshCw, FiTrash2 } from 'react-icons/fi';
import toast from 'react-hot-toast';
import {
  actionError,
  allowedActions,
  disableExtension,
  enableExtension,
  ListBuiltinExtensions,
  entrypointText,
  permissionText,
  stateLabel,
  uninstallExtension,
  type BuiltinExtension,
} from '../lib/builtinExtensions';

// 内置扩展管理（ADR-001 / P2 T2.7）。每一行只渲染当前状态允许的操作，
// 权限按 manifest 原样列出：默认拒绝，没列出来的能力这个扩展就没有。
export const BuiltinExtensionsSection: React.FC = () => {
  const [rows, setRows] = useState<BuiltinExtension[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');

  const load = useCallback(async () => {
    try {
      setRows(await ListBuiltinExtensions());
      setLoaded(true);
      setError('');
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  const run = async (id: string, action: 'enable' | 'disable' | 'uninstall') => {
    if (action === 'uninstall' && !window.confirm('卸载后需要重新安装才能恢复，确定卸载吗？')) return;
    setBusy(id);
    try {
      if (action === 'enable') await enableExtension(id);
      else if (action === 'disable') await disableExtension(id);
      else await uninstallExtension(id);
      await load();
    } catch (e) {
      toast.error(actionError(action, e));
    } finally {
      setBusy('');
    }
  };

  return (
    <section aria-label="内置扩展" className="border border-line rounded overflow-hidden">
      <div className="flex items-center gap-2 px-2 py-1.5 bg-raised text-2xs text-muted">
        <span className="flex-1">内置扩展：随应用打包的功能，可禁用也可卸载。禁用后对应功能不可用，其余功能不受影响。</span>
        <button className="flex items-center gap-1 px-2 py-0.5 rounded border border-line text-secondary hover:text-ink"
          onClick={() => void load()} aria-label="刷新内置扩展">
          <FiRefreshCw size={10} /> 刷新
        </button>
      </div>

      {error && <div className="px-2 py-2 text-2xs text-danger" role="alert">{error}</div>}
      {loaded && rows.length === 0 && (
        <div className="px-2 py-3 text-2xs text-muted">没有已注册的扩展。</div>
      )}

      <table className="w-full text-2xs">
        <thead className="bg-raised text-muted uppercase tracking-wide">
          <tr>
            <th className="text-left px-2 py-1.5 font-medium">扩展</th>
            <th className="text-left px-2 py-1.5 font-medium">状态</th>
            <th className="text-left px-2 py-1.5 font-medium">提供功能</th>
            <th className="text-left px-2 py-1.5 font-medium">权限</th>
            <th className="text-right px-2 py-1.5 font-medium">操作</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(r => {
            const actions = allowedActions(r.state);
            return (
              <tr key={r.id} className="border-t border-line">
                <td className="px-2 py-1.5">
                  <div className="text-ink">{r.name || r.id}</div>
                  <div className="text-muted font-mono">{r.id} · {r.version}</div>
                </td>
                <td className="px-2 py-1.5">{stateLabel(r.state)}</td>
                <td className="px-2 py-1.5">
                  {r.entrypoints.map(entrypointText).join('、')}
                  {r.unsatisfied.length > 0 && (
                    <div className="text-warning">缺少可选依赖：{r.unsatisfied.join('、')}</div>
                  )}
                </td>
                <td className="px-2 py-1.5 text-muted">
                  {r.permissions.length === 0 ? '无' : r.permissions.map(permissionText).join('、')}
                </td>
                <td className="px-2 py-1.5 text-right whitespace-nowrap">
                  {actions.includes('disable') && (
                    <button className="flex items-center gap-1 px-2 py-0.5 rounded border border-line text-secondary hover:text-ink disabled:opacity-40 inline-flex"
                      onClick={() => void run(r.id, 'disable')} disabled={busy === r.id}>
                      <FiPower size={10} /> 禁用
                    </button>
                  )}
                  {actions.includes('enable') && (
                    <button className="px-2 py-0.5 rounded bg-accent text-on-accent hover:bg-accent-hover disabled:opacity-40"
                      onClick={() => void run(r.id, 'enable')} disabled={busy === r.id}>
                      启用
                    </button>
                  )}
                  {actions.includes('uninstall') && (
                    <button className="ml-1 inline-flex items-center gap-1 px-2 py-0.5 rounded border border-line text-danger hover:text-ink disabled:opacity-40"
                      onClick={() => void run(r.id, 'uninstall')} disabled={busy === r.id}
                      aria-label={`卸载 ${r.name || r.id}`}>
                      <FiTrash2 size={10} /> 卸载
                    </button>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </section>
  );
};

export default BuiltinExtensionsSection;
