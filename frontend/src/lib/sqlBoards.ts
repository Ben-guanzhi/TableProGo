import { post } from '../api.ts';

// API of the SQL boards (db-dev's metrics boards). Mirrors the Go types in
// TableProGo/extensions/sqlboards.

export interface BoardCard {
  id?: string;
  title: string;
  connId?: string;
  sql: string;
  type?: 'bar' | 'line' | 'pie' | 'table';
  labelCol?: string;
  valueCol?: string;
  agg?: '' | 'sum' | 'avg' | 'count' | 'max' | 'min';
}

export interface Board {
  id?: string;
  name: string;
  cards: BoardCard[];
}

export interface Point {
  label: string;
  value: number;
}

export interface CardResult {
  cardId: string;
  title: string;
  ok: boolean;
  error: string;
  points: Point[];
}

const ENTRY = 'sql-boards';

const run = (action: string, args: Record<string, unknown>) =>
  post('/api/extensions/run', { entrypoint: ENTRY, action, args });

const parse = (row: unknown): Board => {
  const text = Array.isArray(row) ? String(row[0]) : String(row);
  return JSON.parse(text) as Board;
};

export const listBoards = async (): Promise<Board[]> =>
  ((await run('list', {})) as unknown[]).map(parse);

export const saveBoard = async (board: Board): Promise<Board> =>
  parse((await run('save', { board })) as unknown[]);

export const deleteBoard = async (id: string): Promise<unknown> => run('delete', { id });

export const runBoard = async (id: string, connId: string): Promise<CardResult[]> =>
  (await run('run', { id, connId })) as unknown as CardResult[];

// barWidth is how wide a bar is drawn for one point, as a percentage of the
// largest in its card. The largest is 100%; a negative or missing maximum
// collapses every bar, so nothing is drawn from meaningless numbers.
export const barWidth = (value: number, max: number): number =>
  max > 0 && value > 0 ? Math.max(2, Math.round((value / max) * 100)) : 0;

export const maxOf = (points: Point[]): number =>
  points.reduce((m, p) => (Number.isFinite(p.value) && p.value > m ? p.value : m), 0);

export const newCard = (connId: string): BoardCard => ({
  title: '',
  connId: connId || undefined,
  sql: '',
  type: 'bar',
  agg: '',
});

// fmt renders a figure the way a person reads it: integers plain, fractions
// to two places, never an exponent.
export const fmt = (value: number): string => {
  if (!Number.isFinite(value)) return String(value);
  if (Number.isInteger(value)) return String(value);
  return String(Math.round(value * 100) / 100);
};
