import React, { useCallback, useEffect, useRef, useState } from 'react';
import { FiBarChart2, FiPlus, FiRefreshCw, FiTrash2, FiX } from 'react-icons/fi';
import toast from 'react-hot-toast';
import { useDialog } from '../dialog';
import {
  barWidth,
  deleteBoard,
  fmt,
  listBoards,
  maxOf,
  newCard,
  runBoard,
  saveBoard,
  type Board,
  type CardResult,
} from '../lib/sqlBoards';

// SQL 看板（P3，db-dev 的 Metrics board 并入）：把常看的几条语句存成卡片，
// 打开看板一次跑完。卡片里的语句都走只读通道，看板改不了数据。
// 由 sql-boards 内置扩展提供数据与执行；扩展禁用后这里是空的。
interface SqlBoardsDialogProps {
  // connId is the connection the board runs with; a card may name its own.
  connId: string;
  connName: string;
  onClose: () => void;
}

const AGGS: { value: '' | 'sum' | 'avg' | 'count' | 'max' | 'min'; label: string }[] = [
  { value: '', label: '逐行' },
  { value: 'sum', label: '求和' },
  { value: 'avg', label: '平均' },
  { value: 'count', label: '计数' },
  { value: 'max', label: '最大' },
  { value: 'min', label: '最小' },
];

const emptyBoard = (connId: string): Board => ({ name: '', cards: [newCard(connId)] });

export const SqlBoardsDialog: React.FC<SqlBoardsDialogProps> = ({ connId, connName, onClose }) => {
  const panelRef = useRef<HTMLDivElement>(null);
  useDialog(panelRef, onClose);
  const [boards, setBoards] = useState<Board[]>([]);
  const [board, setBoard] = useState<Board | null>(null);
  const [results, setResults] = useState<CardResult[]>([]);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      setBoards(await listBoards());
      setError('');
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  const run = async (b: Board) => {
    if (!b.id) {
      toast.error('先保存看板再运行');
      return;
    }
    setBusy(true);
    try {
      setResults(await runBoard(b.id, connId));
      setError('');
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const save = async (): Promise<Board | null> => {
    const b = board ?? emptyBoard(connId);
    if (!b.name.trim()) {
      toast.error('看板需要一个名称');
      return null;
    }
    setBusy(true);
    try {
      const saved = await saveBoard(b);
      setBoard(saved);
      await load();
      return saved;
    } catch (e) {
      setError((e as Error).message);
      return null;
    } finally {
      setBusy(false);
    }
  };

  const remove = async (id?: string) => {
    if (!id) return;
    if (!window.confirm('删除这个看板？卡片不会一并删除任何数据，只是不再保存这些语句。')) return;
    await deleteBoard(id);
    if (board?.id === id) {
      setBoard(null);
      setResults([]);
    }
    await load();
  };

  const setCard = (index: number, patch: Partial<Board['cards'][number]>) => {
    setBoard(b =>
      b ? { ...b, cards: b.cards.map((c, i) => (i === index ? { ...c, ...patch } : c)) } : b,
    );
  };

  const inputClass =
    'w-full bg-canvas border border-line-strong rounded px-2 py-1 text-xs text-ink focus:outline-none focus:border-accent';

  return (
    <div className="fixed inset-0 bg-scrim/50 flex items-center justify-center z-50 p-6" onClick={onClose}>
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="sql-boards-title"
        className="bg-panel border border-line rounded-lg shadow-xl w-full max-w-4xl max-h-[88vh] flex flex-col"
        onClick={e => e.stopPropagation()}
      >
        <div className="flex items-center px-5 py-3 border-b border-line shrink-0">
          <FiBarChart2 size={15} className="mr-2 text-accent" />
          <h2 id="sql-boards-title" className="text-sm font-semibold">SQL 看板</h2>
          <span className="ml-2 text-xs text-secondary truncate">{connName}</span>
          <button className="ml-auto p-1 text-secondary hover:text-ink" onClick={onClose} aria-label="关闭看板">
            <FiX size={16} />
          </button>
        </div>

        <div className="flex-1 overflow-auto flex min-h-0">
          <aside className="w-48 shrink-0 border-r border-line p-3 space-y-1" aria-label="看板列表">
            <button
              className="w-full flex items-center gap-1 px-2 py-1 rounded text-xs text-accent hover:bg-raised"
              onClick={() => { setBoard(emptyBoard(connId)); setResults([]); }}
            >
              <FiPlus size={12} /> 新建看板
            </button>
            {boards.map(b => (
              <div key={b.id} className={`group flex items-center rounded ${board?.id === b.id ? 'bg-raised' : 'hover:bg-raised'}`}>
                <button
                  className="flex-1 text-left px-2 py-1 text-xs text-ink truncate"
                  onClick={() => { setBoard(b); setResults([]); }}
                >
                  {b.name}
                </button>
                <button
                  className="p-1 text-secondary hover:text-danger opacity-0 group-hover:opacity-100"
                  onClick={() => void remove(b.id)}
                  aria-label={`删除看板 ${b.name}`}
                >
                  <FiTrash2 size={11} />
                </button>
              </div>
            ))}
          </aside>

          <main className="flex-1 p-4 space-y-3 text-xs min-w-0">
            {error && <div className="text-danger" role="alert">{error}</div>}
            {!board && <p className="text-secondary">从左侧选一个看板，或者新建一个。</p>}
            {board && (
              <>
                <div className="flex items-center gap-2">
                  <input
                    className={`${inputClass} max-w-xs`}
                    value={board.name}
                    onChange={e => setBoard({ ...board, name: e.target.value })}
                    placeholder="看板名称"
                    aria-label="看板名称"
                  />
                  <button className="px-3 py-1.5 rounded bg-raised hover:bg-emphasis text-ink" onClick={() => void save()} disabled={busy}>
                    保存
                  </button>
                  <button
                    className="flex items-center gap-1 px-3 py-1.5 rounded bg-accent text-on-accent hover:bg-accent-hover disabled:opacity-40"
                    onClick={async () => { const saved = await save(); if (saved) await run(saved); }}
                    disabled={busy}
                  >
                    <FiRefreshCw size={11} /> 保存并运行
                  </button>
                </div>

                {board.cards.map((card, i) => (
                  <fieldset key={card.id ?? `new-${i}`} className="border border-line rounded p-2 space-y-1.5">
                    <legend className="px-1 text-secondary">卡片 {i + 1}</legend>
                    <div className="flex gap-2">
                      <input
                        className={inputClass}
                        value={card.title}
                        onChange={e => setCard(i, { title: e.target.value })}
                        placeholder="卡片标题"
                        aria-label={`卡片 ${i + 1} 标题`}
                      />
                      <select
                        className={`${inputClass} w-28`}
                        value={card.agg ?? ''}
                        onChange={e => setCard(i, { agg: e.target.value as Board['cards'][number]['agg'] })}
                        aria-label={`卡片 ${i + 1} 汇总方式`}
                      >
                        {AGGS.map(a => <option key={a.value} value={a.value}>{a.label}</option>)}
                      </select>
                      <button
                        className="p-1 text-secondary hover:text-danger"
                        onClick={() => setBoard({ ...board, cards: board.cards.filter((_, j) => j !== i) })}
                        aria-label={`删除卡片 ${i + 1}`}
                      >
                        <FiTrash2 size={12} />
                      </button>
                    </div>
                    <textarea
                      className={`${inputClass} font-mono`}
                      rows={2}
                      value={card.sql}
                      onChange={e => setCard(i, { sql: e.target.value })}
                      placeholder="SELECT status, COUNT(*) FROM orders GROUP BY status"
                      aria-label={`卡片 ${i + 1} 语句`}
                    />
                  </fieldset>
                ))}
                <button className="px-2 py-1 rounded text-accent hover:bg-raised" onClick={() => setBoard({ ...board, cards: [...board.cards, newCard(connId)] })}>
                  + 添加卡片
                </button>

                {results.length > 0 && (
                  <section aria-label="运行结果" className="space-y-2 border-t border-line pt-3">
                    {results.map(r => (
                      <div key={r.cardId} className="border border-line rounded p-2">
                        <div className="font-medium text-ink mb-1">
                          {r.title || '（未命名卡片）'}
                          {r.ok && <span className="ml-2 text-secondary font-normal">{r.points.length} 个值</span>}
                        </div>
                        {!r.ok ? (
                          <div className="text-danger break-words">{r.error}</div>
                        ) : r.points.length === 0 ? (
                          <div className="text-secondary">没有数值。</div>
                        ) : (
                          <table className="w-full">
                            <tbody>
                              {r.points.slice(0, 50).map((p, j) => {
                                const width = barWidth(p.value, maxOf(r.points));
                                return (
                                  <tr key={j} className="border-t border-line-soft">
                                    <td className="py-0.5 pr-2 text-secondary whitespace-nowrap">{p.label}</td>
                                    <td className="py-0.5 w-1/2">
                                      <div className="h-2 bg-raised rounded overflow-hidden">
                                        <div className="h-full bg-accent" style={{ width: `${width}%` }} />
                                      </div>
                                    </td>
                                    <td className="py-0.5 pl-2 text-right font-mono text-ink">{fmt(p.value)}</td>
                                  </tr>
                                );
                              })}
                            </tbody>
                          </table>
                        )}
                      </div>
                    ))}
                  </section>
                )}
              </>
            )}
          </main>
        </div>
      </div>
    </div>
  );
};

export default SqlBoardsDialog;
