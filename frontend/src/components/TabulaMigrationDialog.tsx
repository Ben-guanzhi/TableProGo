import React, { useCallback, useEffect, useState } from 'react';
import { FiDownload, FiX } from 'react-icons/fi';
import toast from 'react-hot-toast';
import {
  TabulaMigrationStatus,
  MigrateFromTabula,
  type TabulaMigrationReport,
  type TabulaProfile,
} from '../lib/tabulaMigration';

// Migration from db-dev (Tabula), which this app replaces (ADR-001 D4). The
// user's old profile is only read, never changed: preview first, then apply.
export const TabulaMigrationDialog: React.FC<{ onClose: () => void; onImported: () => void }> = ({
  onClose,
  onImported,
}) => {
  const [profile, setProfile] = useState<TabulaProfile | null>(null);
  const [dir, setDir] = useState('');
  const [report, setReport] = useState<TabulaMigrationReport | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    TabulaMigrationStatus()
      .then(p => {
        setProfile(p);
        if (p.dir) setDir(p.dir);
      })
      .catch(e => setError((e as Error).message));
  }, []);

  // Go omits empty slices, so every list arrives as null when there is nothing.
  const canRead = profile?.canRead ?? [];
  const leftBehind = profile?.leftBehind ?? [];
  const rows = report?.rows ?? [];
  const skipped = report?.skipped ?? [];
  const notes = report?.notes ?? [];

  const run = useCallback(
    async (apply: boolean) => {
      setBusy(true);
      try {
        const r = await MigrateFromTabula({ dir, apply });
        setReport(r);
        setProfile(p => (p ? { ...p, connections: r.profile.connections } : p));
        setError('');
        if (apply) {
          toast.success(`已迁移 ${r.connections} 个连接、${r.favorites} 条收藏`);
          onImported();
        }
      } catch (e) {
        setError((e as Error).message);
      } finally {
        setBusy(false);
      }
    },
    [dir, onImported],
  );

  return (
    <div className="fixed inset-0 bg-scrim/50 flex items-center justify-center z-50 p-6" onClick={onClose}>
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="tabula-migration-title"
        className="bg-panel rounded-lg w-full max-w-2xl max-h-[88vh] flex flex-col shadow-xl"
        onClick={e => e.stopPropagation()}
      >
        <div className="flex items-center px-5 py-3 border-b border-line shrink-0">
          <FiDownload size={15} className="mr-2 text-accent" />
          <h2 id="tabula-migration-title" className="text-sm font-semibold">
            从 db-dev 迁移
          </h2>
          <button className="ml-auto p-1 text-secondary hover:text-ink" onClick={onClose} aria-label="关闭迁移">
            <FiX size={16} />
          </button>
        </div>

        <div className="flex-1 overflow-auto p-5 space-y-4 text-2xs">
          <p className="text-muted leading-relaxed">
            db-dev（Tabula）已并入本程序。迁移会读取它的配置目录，把连接和查询收藏追加进来——
            不会改动旧目录，已有的连接也不会被覆盖。
          </p>

          <div>
            <label htmlFor="tabula-dir" className="block text-secondary mb-1">
              db-dev 配置目录
            </label>
            <input
              id="tabula-dir"
              type="text"
              className="w-full bg-canvas border border-line-strong rounded px-2 py-1.5 text-xs text-ink font-mono focus:outline-none focus:border-accent"
              value={dir}
              onChange={e => {
                setDir(e.target.value);
                setReport(null);
              }}
              placeholder="C:\Users\me\.tabula"
            />
          </div>

          {error && (
            <div className="text-danger" role="alert">{error}</div>
          )}

          {profile && !report && (
            <div className="space-y-1">
              {profile.exists ? (
                <>
                  <p className="text-ink">找到 {profile.connections} 个连接。</p>
                  {canRead.map(f => (
                    <p key={f} className="text-muted">· 读取：{f}</p>
                  ))}
                  {leftBehind.length > 0 && (
                    <p className="text-warning break-words">
                      · 不迁移：{leftBehind.join('、')}（本程序没有对应的存放位置）
                    </p>
                  )}
                </>
              ) : (
                <p className="text-warning">该目录不存在或为空。db-dev 的配置目录默认在用户目录下的 .tabula。</p>
              )}
            </div>
          )}

          {report && (
            <div className="space-y-2">
              {rows.length > 0 && (
                <table className="w-full">
                  <thead className="bg-raised text-muted uppercase tracking-wide">
                    <tr>
                      <th className="text-left px-2 py-1 font-medium">连接</th>
                      <th className="text-left px-2 py-1 font-medium">引擎</th>
                      <th className="text-left px-2 py-1 font-medium">主机</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((r, i) => (
                      <tr key={i} className="border-t border-line">
                        <td className="px-2 py-1 text-ink">{r.name}</td>
                        <td className="px-2 py-1 text-secondary">{r.engine}</td>
                        <td className="px-2 py-1 text-secondary font-mono break-all">
                          {r.host || r.database}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
              {skipped.length > 0 && (
                <div className="border border-warning/40 bg-warning/10 rounded p-2 space-y-1">
                  <p className="font-semibold text-warning">跳过 {skipped.length} 条</p>
                  {skipped.map((s, i) => (
                    <p key={i} className="text-warning break-words">{s.where}：{s.reason}</p>
                  ))}
                </div>
              )}
              {notes.map((n, i) => (
                <p key={i} className="text-muted break-words">· {n}</p>
              ))}
            </div>
          )}
        </div>

        <div className="flex justify-end gap-2 px-5 py-3 border-t border-line shrink-0">
          <button className="px-3 py-1.5 rounded text-xs bg-raised hover:bg-emphasis text-ink" onClick={onClose}>
            关闭
          </button>
          <button
            className="px-3 py-1.5 rounded text-xs bg-raised hover:bg-emphasis text-ink disabled:opacity-40"
            onClick={() => void run(false)}
            disabled={busy || !dir}
          >
            预览
          </button>
          <button
            className="px-3 py-1.5 rounded text-xs bg-accent text-on-accent hover:bg-accent-hover disabled:opacity-40"
            onClick={() => void run(true)}
            disabled={busy || !report || rows.length === 0}
          >
            迁移 {rows.length} 个连接
          </button>
        </div>
      </div>
    </div>
  );
};

export default TabulaMigrationDialog;
