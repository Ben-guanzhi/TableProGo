import React, { useCallback, useEffect, useRef, useState } from 'react';
import { FiActivity, FiRefreshCw, FiX } from 'react-icons/fi';
import { useDialog } from '../dialog';
import { ServerMetrics, groupMetrics, looksLikeError, type ServerMetric } from '../lib/serverMetrics';

// 服务器指标面板（P3，db-dev 的 Metrics board 并入）：当前连接的服务端运行数字，
// 由 servermetrics 内置扩展用只读语句采集。按分组列出，可手动刷新。
//
// 一个失败的探针把原因作为值显示（权限不足本身就是一条信息），所以面板
// 把看起来像错误信息的值用警示色渲染，而不是把它当成一个普通数字。
const ServerMetricsDialog: React.FC<{ connId: string; connName: string; onClose: () => void }> = ({
  connId,
  connName,
  onClose,
}) => {
  const panelRef = useRef<HTMLDivElement>(null);
  useDialog(panelRef, onClose);
  const [groups, setGroups] = useState<[string, ServerMetric[]][]>([]);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);

  const refresh = useCallback(async () => {
    setLoading(true);
    try {
      setGroups(groupMetrics(await ServerMetrics(connId)));
      setError('');
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, [connId]);

  useEffect(() => { void refresh(); }, [refresh]);

  return (
    <div className="fixed inset-0 bg-scrim/50 flex items-center justify-center z-50 p-6" onClick={onClose}>
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="server-metrics-title"
        className="bg-panel border border-line rounded-lg shadow-xl w-full max-w-2xl max-h-[85vh] flex flex-col"
        onClick={e => e.stopPropagation()}
      >
        <div className="flex items-center px-5 py-3 border-b border-line shrink-0">
          <FiActivity size={15} className="mr-2 text-accent" />
          <h2 id="server-metrics-title" className="text-sm font-semibold">服务器指标</h2>
          <span className="ml-2 text-xs text-secondary truncate">{connName}</span>
          <button
            className="ml-auto p-1 text-secondary hover:text-ink disabled:opacity-40"
            onClick={() => void refresh()}
            disabled={loading}
            aria-label="刷新指标"
          >
            <FiRefreshCw size={14} />
          </button>
          <button className="p-1 text-secondary hover:text-ink" onClick={onClose} aria-label="关闭指标">
            <FiX size={16} />
          </button>
        </div>

        <div className="flex-1 overflow-auto p-5 space-y-4 text-sm">
          {error && <div className="text-danger" role="alert">{error}</div>}
          {!error && loading && groups.length === 0 && <div className="text-secondary">加载中…</div>}
          {!error && !loading && groups.length === 0 && <div className="text-secondary">没有可用的指标。</div>}

          {groups.map(([group, metrics]) => (
            <section key={group} aria-label={group}>
              <h3 className="text-xs font-semibold text-muted uppercase tracking-wide mb-1">{group}</h3>
              <table className="w-full">
                <tbody>
                  {metrics.map((m, i) => (
                    <tr key={i} className="border-t border-line-soft">
                      <td className="py-1 pr-3 text-secondary whitespace-nowrap">{m.name}</td>
                      <td className={`py-1 font-mono text-xs break-all ${looksLikeError(m.value) ? 'text-warning' : 'text-ink'}`}>
                        {m.value}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </section>
          ))}
        </div>
      </div>
    </div>
  );
};

export default ServerMetricsDialog;
