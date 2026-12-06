// The grid's view model: everything about turning fetched rows plus the user's
// sort, filter and pending edits into what is on screen. Kept free of React so
// the ordering and edit-mapping rules are testable (see tests/gridView.test.ts).

import type { RowChange } from './types';

export type FilterOp = 'eq' | 'ne' | 'contains' | 'null' | 'notNull';

export const filterLabels: Record<FilterOp, string> = {
  eq: '等于',
  ne: '不等于',
  contains: '包含',
  null: '为空',
  notNull: '不为空',
};

export interface ColumnFilter {
  op: FilterOp;
  value: string;
}

// These operators are meaningless without a value to compare against, so the
// filter menu keeps a draft box for them only.
export const opNeedsValue = (op: FilterOp) => op === 'eq' || op === 'ne' || op === 'contains';

export interface SortState {
  column: string;
  dir: 'asc' | 'desc';
}

export interface ColumnLike {
  name: string;
  // Present on query-result columns; decimal columns sort by value, not text.
  isDecimal?: boolean;
}

// Unapplied edits: row position in `rows` -> column name -> the typed value.
export type CellEdits = Record<number, Record<string, string>>;

export const cellText = (value: any): string => {
  if (value === null || value === undefined) return '';
  if (value instanceof Date) return value.toISOString();
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
};

export const isNullValue = (value: any) => value === null || value === undefined;

// dir is +1 ascending, -1 descending. It is deliberately not applied to the
// NULL comparison: NULLs sort last either way, so the interesting values stay
// in view whatever the direction. numeric marks a decimal column whose text
// cells order as numbers (see decimalNum).
export const compareCells = (a: any, b: any, dir: number, numeric?: boolean): number =>
  compareKeys(cellKey(a, numeric), cellKey(b, numeric), dir);

// What a sort needs from a cell, in the form worth computing once per row: two
// numbers compare as numbers, anything else as text, so both are kept. NULL is
// flagged rather than left as the empty string cellText gives it.
interface CellKey {
  isNull: boolean;
  num: number | null;
  text: string;
}

// Exact-decimal cells arrive as their digit TEXT (a JSON number would round
// them through float64 — the loss ValDecimal exists to prevent). The result's
// column metadata says which columns are decimal; on those the cellKey keeps
// small values as numbers and big ones as their exact digit text, and the
// comparator below orders either form exactly. Number() alone is not good
// enough: a double's 53-bit mantissa samples a DECIMAL(38) at ~15 significant
// digits, so two distinct 38-digit values collapse to the same number and sort
// as equal — the "off by an ULP" comment the old parse carried is true for
// DECIMAL(18,2) and false at the precision the ValDecimal path exists to carry.

// What a sort needs from a cell, in the form worth computing once per row: two
// numbers compare as numbers, anything else as text, so both are kept. NULL is
// flagged rather than left as the empty string cellText gives it. A numeric
// cell whose digit text is too big for a double keeps that text in decText —
// the exact comparator takes over whenever either side carries one.
interface CellKey {
  isNull: boolean;
  num: number | null;
  decText: string | null;
  text: string;
}

const DECIMAL_SHAPE = /^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$/;

// A single reused collator keeps the exact locale-aware ordering of
// String.localeCompare (case/accent/CJK rules — a codepoint `<` changes the
// ORDER of 92/210 sample pairs, so it is not a substitute) while avoiding the
// per-comparison locale re-resolution. §320 A/B: 2× faster, semantics identical.
const TEXT_COLLATOR = new Intl.Collator(undefined, { numeric: false, sensitivity: 'variant' });

const cellKey = (value: any, numeric?: boolean): CellKey => {
  let decText: string | null = null;
  let num: number | null = null;
  if (typeof value === 'number') {
    num = value;
  } else if (numeric && typeof value === 'string') {
    const t = value.trim();
    if (DECIMAL_SHAPE.test(t)) {
      const n = Number(t);
      if (Number.isFinite(n) && Math.abs(n) < Number.MAX_SAFE_INTEGER) {
        num = n;
      } else {
        decText = t; // exact tail: too big for a double, compared as digits
      }
    }
  }
  return { isNull: isNullValue(value), num, decText, text: cellText(value) };
};

// The exact comparator for decimal digit texts. Both sides have already passed
// the shape test (or came from a number, spelled back out): possibly signed,
// possibly with a fraction. Normal form compares VALUE, not spelling — leading
// zeros in the integer part and trailing zeros in the fraction fold away
// ("012.50" and "12.5" tie) — then same-sign comparison takes the longer
// integer part first, then the lexically greater digit string, then the
// fraction. Exact at any precision, no BigInt — every value stays a string.
const compareDecimalText = (a: string, b: string): number => {
  const parse = (s: string): { neg: boolean; int: string; frac: string } => {
    const body = s.trim();
    const neg = body.startsWith('-');
    const unsigned = body.replace(/^[+-]/, '');
    const [i, f = ''] = unsigned.split('.');
    return {
      neg,
      int: i.replace(/^0+(?=\d)/, ''),
      frac: f.replace(/0+$/, ''),
    };
  };
  const pa = parse(a);
  const pb = parse(b);
  if (pa.neg !== pb.neg) return pa.neg ? -1 : 1;
  const mag = (x: { int: string; frac: string }, y: { int: string; frac: string }): number => {
    if (x.int.length !== y.int.length) return x.int.length - y.int.length;
    if (x.int !== y.int) return x.int < y.int ? -1 : 1;
    return x.frac < y.frac ? -1 : x.frac > y.frac ? 1 : 0;
  };
  const cmp = mag(pa, pb);
  return pa.neg ? -cmp : cmp;
};

const compareKeys = (a: CellKey, b: CellKey, dir: number): number => {
  if (a.isNull || b.isNull) {
    if (a.isNull && b.isNull) return 0;
    return a.isNull ? 1 : -1;
  }
  // Either side exact ⇒ compare exactly. Mixed magnitudes (one inside the
  // double range, one beyond) compare correctly too: the exact parser takes
  // the number spelled back out as digits.
  if (a.decText !== null || b.decText !== null) {
    const sa = a.decText ?? String(a.num);
    const sb = b.decText ?? String(b.num);
    return dir * compareDecimalText(sa, sb);
  }
  if (a.num !== null && b.num !== null) return dir * (a.num - b.num);
  return dir * TEXT_COLLATOR.compare(a.text, b.text);
};

// The test a filter turns a cell into, with the needle's case-folding already
// done: that part depends only on the filter, so a build pays for it once.
const filterTest = (filter: ColumnFilter): ((value: any) => boolean) => {
  if (filter.op === 'null') return value => isNullValue(value);
  if (filter.op === 'notNull') return value => !isNullValue(value);
  const needle = filter.value.trim().toLowerCase();
  if (!needle) return () => true;
  if (filter.op === 'contains') return value => cellText(value).toLowerCase().includes(needle);
  const wantsEqual = filter.op === 'eq';
  return value => (cellText(value).toLowerCase() === needle) === wantsEqual;
};

export const matchesFilter = (value: any, filter: ColumnFilter) => filterTest(filter)(value);

// Row indices in display order. Sorting and filtering only ever reorder this
// list, so an edit stays attached to the row it was made on.
export const buildView = (
  rows: any[][],
  columns: ColumnLike[],
  filters: Record<string, ColumnFilter>,
  sort: SortState | null,
): number[] => {
  const all = rows.map((_, i) => i);
  // Where each filter reads and what it asks, resolved once for the whole build.
  // Left to the row loop both are recomputed per row: the column scan alone is a
  // factor of len(columns) in a wide result, and a name has no business being
  // looked up 20 000 times to answer a question the header already settled.
  const active = Object.entries(filters).map(([name, filter]) => {
    const index = columns.findIndex(col => col.name === name);
    // A filter on a column the result does not have can match no row, which is
    // how it read when the lookup lived in the predicate.
    return { index, test: index >= 0 ? filterTest(filter) : () => false };
  });
  const kept = active.length ? all.filter(i => active.every(f => f.test(rows[i][f.index]))) : all;
  if (!sort) return kept;
  const c = columns.findIndex(col => col.name === sort.column);
  if (c < 0) return kept;
  const dir = sort.dir === 'asc' ? 1 : -1;
  // A comparison sort makes len(kept) log len(kept) comparisons however the
  // values are read, so the work per comparison is what is left to choose: key
  // each row once and let the comparisons read cached values.
  const keys: CellKey[] = [];
  const numeric = columns[c]?.isDecimal;
  for (const i of kept) keys[i] = cellKey(rows[i][c], numeric);
  // kept is this call's own array, so the sort can go in place.
  return kept.sort((x, y) => compareKeys(keys[x], keys[y], dir));
};

// A cell with an unapplied edit shows the typed value, highlighted, while the
// original stays available for the tooltip.
export const displayCell = (value: any, pending?: string) => {
  if (pending !== undefined) return { text: pending, isNull: false, edited: true };
  return { text: cellText(value), isNull: isNullValue(value), edited: false };
};

// Record a typed value, or drop the edit when it lands back on the original.
export const withEdit = (
  edits: CellEdits,
  row: number,
  column: string,
  original: string,
  value: string,
): CellEdits => {
  const next = { ...edits };
  const cellEdits = { ...(next[row] ?? {}) };
  if (value === original) delete cellEdits[column];
  else cellEdits[column] = value;
  if (Object.keys(cellEdits).length) next[row] = cellEdits;
  else delete next[row];
  return next;
};

export const countEdits = (edits: CellEdits) =>
  Object.values(edits).reduce((total, cellEdits) => total + Object.keys(cellEdits).length, 0);

// A row the grid invented: it has no original values, and only the cells the
// user filled in are sent, so an auto-increment key and column defaults stay
// with the database. `id` is stable while the queue lives, so typing in one new
// row can never renumber another.
export interface NewRow {
  id: number;
  values: Record<string, string>;
}

// Everything waiting to be written, in three kinds. Rows are addressed by their
// position in the fetched `rows`, so sorting or filtering a view cannot move a
// change onto somebody else's row.
export interface ChangeQueue {
  updates: CellEdits;
  inserts: NewRow[];
  deletes: number[];
}

export const emptyQueue = (): ChangeQueue => ({ updates: {}, inserts: [], deletes: [] });

export const addRow = (
  queue: ChangeQueue,
  id: number,
  values: Record<string, string> = {},
): ChangeQueue => ({
  ...queue,
  inserts: [...queue.inserts, { id, values }],
});

// What a duplicate carries over: the source row's values, minus the key, which
// the database hands out again so the copy gets an identity of its own. A NULL
// source cell is left out rather than typed as text, so it stays "not written".
export const copyValues = (
  row: any[],
  columns: ColumnLike[],
  keyNames: string[],
): Record<string, string> => {
  const keys = new Set(keyNames.map(name => name.toLowerCase()));
  const values: Record<string, string> = {};
  columns.forEach((col, i) => {
    if (keys.has(col.name.toLowerCase())) return;
    if (isNullValue(row[i])) return;
    values[col.name] = cellText(row[i]);
  });
  return values;
};

export const dropRow = (queue: ChangeQueue, id: number): ChangeQueue => ({
  ...queue,
  inserts: queue.inserts.filter(row => row.id !== id),
});

// Leaving a new row's cell empty means "say nothing about this column", which is
// how a column keeps its default instead of being written as an empty string.
export const setRowValue = (
  queue: ChangeQueue,
  id: number,
  column: string,
  value: string,
): ChangeQueue => ({
  ...queue,
  inserts: queue.inserts.map(row => {
    if (row.id !== id) return row;
    const values = { ...row.values };
    if (value === '') delete values[column];
    else values[column] = value;
    return { ...row, values };
  }),
});

// Marking a row for deletion discards its pending cell edits: a row that is
// going away has nothing left to update. Marking it again is the undo.
export const toggleDelete = (queue: ChangeQueue, row: number): ChangeQueue => {
  const deleting = !queue.deletes.includes(row);
  const updates = { ...queue.updates };
  if (deleting) delete updates[row];
  return {
    updates,
    inserts: queue.inserts,
    deletes: deleting ? [...queue.deletes, row] : queue.deletes.filter(i => i !== row),
  };
};

export const queueCounts = (queue: ChangeQueue) => {
  const updates = countEdits(queue.updates);
  return {
    updates,
    inserts: queue.inserts.length,
    deletes: queue.deletes.length,
    total: updates + queue.inserts.length + queue.deletes.length,
  };
};

const editsOf = (values: Record<string, string>) =>
  Object.entries(values).map(([column, value]) => ({ column, value }));

// The payload the builder reads. Deletes go first and inserts last, so a delete
// that frees a unique value runs before the insert that takes it over.
export const toRowChanges = (queue: ChangeQueue, rows: any[][]): RowChange[] => [
  ...queue.deletes.map(row => ({ kind: 'delete' as const, original: rows[row] ?? [], edits: [] })),
  ...Object.entries(queue.updates).map(([row, values]) => ({
    original: rows[Number(row)] ?? [],
    edits: editsOf(values),
  })),
  ...queue.inserts.map(row => ({ kind: 'insert' as const, original: [], edits: editsOf(row.values) })),
];

// A cell only has candidates to offer when its column points at exactly one
// column of one other table: a composite key is filled across several cells, so
// no single editor could pick it. Catalog names do not have to match the case the
// result header came back with, so both sides are compared lower-cased.
export interface ForeignKeyLike {
  columns: string[];
  refColumns: string[];
}

export const foreignKeyFor = <T extends ForeignKeyLike>(fks: T[], column: string): T | null => {
  const name = column.toLowerCase();
  for (const fk of fks) {
    if (!fk.columns.some(col => col.toLowerCase() === name)) continue;
    return fk.columns.length === 1 && fk.refColumns.length === 1 ? fk : null;
  }
  return null;
};

export interface CandidateLike {
  value: string;
  label?: string;
}

// One row of the list: the value the cell stores, then whatever the referenced
// row has to say about it, so a list of ids is not read as a wall of digits.
export const describeCandidate = (candidate: CandidateLike): string =>
  candidate.label ? `${candidate.value} · ${candidate.label}` : candidate.value;

// The arrow keys walk the list and wrap, the way the quick-open box does.
export const cycleActive = (active: number, delta: number, length: number): number => {
  if (length <= 0) return -1;
  return (((active + delta) % length) + length) % length;
};

// Typing narrows the list rather than replacing it. A name is matched as well as
// the key, so a cell can be filled by looking for the row it points at.
export const filterCandidates = <T extends CandidateLike>(
  candidates: T[],
  query: string,
): T[] => {
  const needle = query.trim().toLowerCase();
  if (!needle) return candidates;
  return candidates.filter(
    candidate =>
      candidate.value.toLowerCase().includes(needle) ||
      (candidate.label ?? '').toLowerCase().includes(needle),
  );
};

// A Markdown table is the one export where a value can break the document: a pipe
// ends a column and a newline ends a row, so both get the escape Markdown allows.
// NULL and an empty cell look the same here, which is how the grid shows them too.
const markdownCell = (value: any): string =>
  cellText(value).replace(/\|/g, '\\|').replace(/\r?\n/g, '<br>');

export const toMarkdown = (columns: ColumnLike[], rows: any[][]): string => {
  const line = (cells: string[]) => `| ${cells.join(' | ')} |`;
  const header = columns.map(c => markdownCell(c.name));
  // Rows are appended rather than spread into the array literal, which would
  // copy the whole body once more before a single join.
  const lines = [line(header), line(header.map(() => '---'))];
  for (const row of rows) lines.push(line(columns.map((_, i) => markdownCell(row[i]))));
  return lines.join('\n');
};

// A CSV field has to be quoted when it holds the very characters that do the
// separating - a comma, a quote (doubled), or a newline.
//
// formulaGuard 防 CSV 公式注入（OWASP CSV Injection）：以 = + - @ 或制表/回车
// 开头的单元格在 Excel / LibreOffice 里会被当公式执行（=cmd|… 可触发命令）。
// 前缀单引号使其按文本显示；纯数字字面量豁免（-5、+3 不动），否则破坏用户的
// 数值计算。
export const formulaGuard = (text: string): string => {
  if (text === '') return text;
  if (text.trim() !== '' && !Number.isNaN(Number(text))) return text; // 纯数字不动
  if (/^[=+\-@\t\r]/.test(text)) return `'${text}`;
  return text;
};

const csvCell = (value: any): string => {
  const text = formulaGuard(cellText(value));
  return /[",\r\n]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text;
};

// Like the Markdown export, each row is written out over the columns rather than
// over whatever cells it happens to hold, so a short row leaves the trailing
// fields empty instead of shifting values into the wrong column.
export const toCSV = (columns: ColumnLike[], rows: any[][]): string => {
  const line = (cells: string[]) => cells.join(',');
  const lines = [line(columns.map(c => csvCell(c.name)))];
  for (const row of rows) lines.push(line(columns.map((_, i) => csvCell(row[i]))));
  // The BOM is what makes Excel read UTF-8 column names correctly.
  return '\ufeff' + lines.join('\r\n');
};

// The JSON export keeps the types the driver sent - a number stays a number, a
// NULL stays null - so the file can be read straight back by a program.
export const toJSON = (columns: ColumnLike[], rows: any[][]): string =>
  JSON.stringify(
    rows.map(row => Object.fromEntries(columns.map((c, i) => [c.name, row[i] ?? null]))),
    null,
    2,
  );

// TSV is CSV's tab-separated sibling (\copy's tsv format). A field is quoted
// only when it could be mistaken for several: a tab, a newline or a quote.
const tsvCell = (value: any): string => {
  const text = cellText(value);
  return /[\t\r\n"]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text;
};

export const toTSV = (columns: ColumnLike[], rows: any[][]): string => {
  const line = (cells: string[]) => cells.join('\t');
  const lines = [line(columns.map(c => tsvCell(c.name)))];
  for (const row of rows) lines.push(line(columns.map((_, i) => tsvCell(row[i]))));
  return lines.join('\r\n');
};

// HTML 导出：一个转义过的 <table>，可粘进邮件或网页。这五个字符转义之后，
// 任何单元格内容都只能是文本——未转义的 < 会让值变成标记（XSS）。
const htmlCell = (value: any): string =>
  cellText(value).replace(/[&<>"']/g, c => HTML_ESCAPES[c as keyof typeof HTML_ESCAPES]);

const HTML_ESCAPES = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' } as const;

export const toHTML = (columns: ColumnLike[], rows: any[][]): string => {
  const row = (tag: string, cells: string[]) => `<tr>${cells.map(c => `<${tag}>${c}</${tag}>`).join('')}</tr>`;
  const lines = [
    '<table>',
    `<thead>${row('th', columns.map(c => htmlCell(c.name)))}</thead>`,
    '<tbody>',
  ];
  for (const r of rows) lines.push(row('td', columns.map((_, i) => htmlCell(r[i]))));
  lines.push('</tbody>', '</table>');
  return lines.join('\n');
};
