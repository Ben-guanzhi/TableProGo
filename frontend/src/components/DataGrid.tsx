import React, { useEffect, useMemo, useReducer, useRef, useState } from 'react';
import toast from 'react-hot-toast';
import { FiArrowDown, FiArrowUp, FiChevronDown, FiExternalLink, FiFilter, FiMaximize2, FiX } from 'react-icons/fi';
import {
  ApplyChanges,
  BuildChanges,
  ExportInsertStatements,
  ExportWorkbook,
  GetColumns,
  GetForeignKeyValues,
  GetTableForeignKeys,
} from '../api';
import { cellMagic } from '../cellMagic';
import { copyText } from '../clipboard';
import { openExternal } from '../externalLink';
import { scrollBehavior } from '../motion';
import { ChangeSet, QueryResult, TableRef } from '../types';
import { computeVisibleRange, ROW_HEIGHT, OVERSCAN, VisibleRange } from '../datagrid/virtual';
import {
  buildView,
  cellText,
  isNullValue,
  ColumnFilter,
  copyValues,
  cycleActive,
  displayCell,
  filterLabels,
  FilterOp,
  opNeedsValue,
  foreignKeyFor,
  NewRow,
  queueCounts,
  toCSV,
  toJSON,
  toHTML,
  toMarkdown,
  toRowChanges,
} from '../gridView';
import { download, downloadBlob } from '../datagrid/download';
import { isNumericType } from '../sqlFilters';
import { columnReducer, emptyColumnState } from '../datagrid/columnState';
import { editReducer, emptyEditState, primarySelected } from '../datagrid/editorState';
import { fkReducer, emptyFKState, highlightedIndex, pickerList } from '../datagrid/fkState';
import {
  MANUAL_MAX_WIDTH,
  MANUAL_MIN_WIDTH,
  ROW_NUMBER_WIDTH,
  useColumnWidths,
} from '../datagrid/geometry';
import { optionId, PICKER_HEIGHT } from '../datagrid/picker';
import { rowStatus, statusesOf } from '../datagrid/rowStatus';
import ErrorBanner from './ErrorBanner';
import FKPickerPanel from './FKPickerPanel';
import FilterMenu, { MenuItem } from './FilterMenu';
import ReviewDialog from './ReviewDialog';
import DataGridToolbar from './DataGridToolbar';
import SaveToTableDialog from './SaveToTableDialog';

interface DataGridProps {
  result: QueryResult;
  // Column comments keyed by lower-cased column name.
  comments?: Record<string, string>;
  showComments?: boolean;
  onDismissError?: () => void;
  // File name stem used by the CSV/JSON export.
  exportName?: string;
  // Optional import trigger shown beside the export menu (table tabs only).
  onImport?: () => void;
  // The table these rows came from. Without it the grid stays read-only,
  // because there is no row to write back to.
  editSource?: TableRef | null;
  // Called after an applied change, so the owner can reload what it shows.
  onApplied?: () => void;
  // How many edits are waiting for the database. The owner needs it to warn
  // before a tab holding them goes away.
  onPendingChange?: (total: number) => void;
  // Rows that live outside a SQL table (a Redis value) still want a per-cell
  // action. When set, double-clicking a cell reports the row's original index
  // and the column name instead of opening the SQL editor.
  onCellDoubleClick?: (rowIndex: number, column: string) => void;
}

// The open candidate list: which cell it belongs to and where to draw it. The
// values themselves come from the per-column cache, so this stays about position.
interface FKPicker {
  rowKey: string;
  column: string;
  left: number;
  top: number;
  width: number;
  error: string;
}

// Sorting and filtering work on the rows already on screen; the grid never
// re-queries, so what is ordered here is exactly what was read (see gridView.ts).

// One row of the grid body: a fetched row addressed by its position in `rows`,
// or a queued new row that has no position yet.
interface BodyRow {
  key: string;
  index: number;
  fresh: NewRow | null;
}

// The shapes the export menu offers. The two SQL ones are the same script taken
// two different ways out; only the backend can render it, because only it knows
// what each column holds.
type ExportFormat = 'csv' | 'json' | 'markdown' | 'html' | 'xlsx' | 'sql' | 'table';

// P1-8: past this many characters a tooltip is not a viewer — the cell shows a
// preview and the full value opens in a dialog. The preview length keeps one
// long cell from dominating the row while still showing what it starts with.
const LARGE_VALUE_THRESHOLD = 4096;
const LARGE_VALUE_PREVIEW = 160;

const DataGrid: React.FC<DataGridProps> = ({
  result,
  comments,
  showComments,
  onDismissError,
  exportName,
  onImport,
  editSource,
  onApplied,
  onPendingChange,
  onCellDoubleClick,
}) => {
  // Three clusters, one reducer each, so the transition table of every cluster is
  // readable on its own. The clusters barely touch: only the FK picker reaches
  // into the editor, by committing the cell it opened.
  const [editor, dispatchEditor] = useReducer(editReducer, undefined, emptyEditState);
  const [gridCols, dispatchColumns] = useReducer(columnReducer, undefined, emptyColumnState);
  const [fk, dispatchFk] = useReducer(fkReducer, undefined, emptyFKState);

  const { queue, selected, cursor, editing, draft, review, applying, applyError, statements, planError } = editor;
  // The row row-actions work on: the cursor's row, else the first selected one.
  // Selection itself is a set now (P1-6), so anything that used to read a single
  // index goes through this.
  const primaryRow = primarySelected(editor);
  const { overrides, locate, activeMatch, sort, filters, menu, filterDraft, exportMenu, aiHighlight } = gridCols;
  const { picker, query: fkQuery, activeOption, lists: fkLists, foreignKeys } = fk;

  // The table's own key columns, read from the catalog: a duplicate leaves them
  // out, so the copy gets an identity instead of colliding with its source. Left
  // as its own state because it is fetched per source and read only by a copy.
  const [keyNames, setKeyNames] = useState<string[]>([]);

  // Ids for queued new rows, so typing in one cannot renumber another. A ref, not
  // state: it never re-renders and never needs to.
  const rowSeq = useRef(1);
  // P1-8: a cell too large for a tooltip opens in its own read-only viewer.
  const [largeValue, setLargeValue] = useState<{ title: string; text: string } | null>(null);
  const scrollerRef = useRef<HTMLDivElement>(null);

  const autoWidths = useColumnWidths(result);
  const columns = result.columns ?? [];
  const rows = result.rows ?? [];
  const widths = columns.map((col, i) => overrides[col.name] ?? autoWidths[i]);

  // Row indices in display order. Changes stay keyed by the position in `rows`,
  // so reordering or filtering can never move a pending change onto another row.
  const view = useMemo(() => buildView(rows, columns, filters, sort), [rows, columns, filters, sort]);

  const counts = useMemo(() => queueCounts(queue), [queue]);

  // W3-b: derived once per queue change, read by every rendered row. Deriving
  // per row would rebuild the map O(rows) times per frame.
  const statuses = useMemo(() => statusesOf(queue), [queue]);

  // The queue lives in this component and dies with it, so the owner is told
  // what is waiting; that is the only way it can warn before a tab closes.
  useEffect(() => {
    onPendingChange?.(counts.total);
    return () => onPendingChange?.(0);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [counts.total]);

  // The body is the fetched rows in view order, then the queued new rows at the
  // bottom - a new row is not part of `rows`, so it is keyed by its own id.
  const body: BodyRow[] = useMemo(
    () => [
      ...view.map(index => ({ key: `u${index}`, index, fresh: null })),
      ...queue.inserts.map(fresh => ({ key: `n${fresh.id}`, index: -1, fresh })),
    ],
    [view, queue.inserts],
  );

  const targetName = editSource
    ? [editSource.database, editSource.schema, editSource.table].filter(Boolean).join('.')
    : '';

  // ── Virtual window (K-4) ────────────────────────────────────────────────
  // Only rows in [win.i0, win.i1] enter the DOM; everything above and below is
  // padded by spacer rows so the scrollbar stays honest. A constant row height
  // is the price: cells truncate (they already do — `truncate whitespace-pre`),
  // so no cell can grow a row. Window position is component state updated on
  // scroll/resize; re-render cost is O(window), independent of result size.
  const [win, setWin] = useState<VisibleRange>({ i0: 0, i1: -1, topPad: 0, bottomPad: 0 });
  // Latest-value refs so the scroll handler reads totals without re-binding.
  const headerHRef = useRef(0);
  const bodyTotalRef = useRef(0);
  bodyTotalRef.current = view.length + queue.inserts.length;
  const [headerH, setHeaderH] = useState(0);
  headerHRef.current = headerH;
  useEffect(() => {
    const scroller = scrollerRef.current;
    if (!scroller) return;
    const update = () => {
      setWin(computeVisibleRange(scroller.scrollTop, scroller.clientHeight, headerHRef.current, bodyTotalRef.current));
    };
    // The sticky thead's height offsets the scrollable region; track it too.
    const head = scroller.querySelector('thead');
    const headObs = new ResizeObserver(() => {
      setHeaderH(head ? head.getBoundingClientRect().height : 0);
      update();
    });
    if (head) headObs.observe(head);
    const ro = new ResizeObserver(update);
    ro.observe(scroller);
    scroller.addEventListener('scroll', update, { passive: true });
    update();
    return () => {
      headObs.disconnect();
      ro.disconnect();
      scroller.removeEventListener('scroll', update);
    };
    // Recompute when the row supply changes: a new result can leave the old
    // window outside the new range.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, queue.inserts.length]);

  // Which columns count as the key is the table's business, not the result's, so
  // it is read from the catalog once per source instead of guessed from names.
  const sourceKey = editSource
    ? `${editSource.connId}|${editSource.database}|${editSource.schema}|${editSource.table}`
    : '';
  useEffect(() => {
    if (!editSource) {
      dispatchFk({ type: 'constraintsSet', foreignKeys: [] });
      return;
    }
    let current = true;
    GetColumns(editSource.connId, editSource.database, editSource.schema, editSource.table).then(
      list => {
        if (current) setKeyNames(list.filter(c => c.isPrimaryKey).map(c => c.name));
      },
      () => {
        if (current) setKeyNames([]);
      },
    );
    // A source of its own is a catalog of its own: values cached for the previous
    // table would be another table's keys.
    dispatchFk({ type: 'fkReset' });
    GetTableForeignKeys(editSource).then(
      list => {
        if (current) dispatchFk({ type: 'constraintsSet', foreignKeys: list });
      },
      () => {
        if (current) dispatchFk({ type: 'constraintsSet', foreignKeys: [] });
      },
    );
    return () => {
      current = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sourceKey]);

  // Which result columns hold a single-column reference. Composite ones are left
  // out by foreignKeyFor, so their cells stay plain text boxes.
  const referencedColumns = useMemo(() => {
    const found: Record<string, boolean> = {};
    for (const col of columns) {
      if (foreignKeyFor(foreignKeys, col.name)) found[col.name.toLowerCase()] = true;
    }
    return found;
  }, [columns, foreignKeys]);

  // A new result - a reloaded card or a fresh query - has nothing in common with
  // the rows that were queued, so pending changes cannot carry over. The
  // selection is a position too, so it goes: without dropping it, 复制行/删除行
  // would act on whichever row moved into that slot.
  useEffect(() => {
    dispatchEditor({ type: 'editReset' });
    dispatchColumns({ type: 'columnReset' });
    dispatchFk({ type: 'fkReset' });
    // Sorting and filtering are views over the columns, not the rows, so a
    // reload keeps them; a name that no longer exists simply matches nothing.
  }, [result]);

  // The menu is anchored to the header cell, so it has to go away as soon as
  // the click or scroll that would detach it happens.
  useEffect(() => {
    if (!menu) return;
    const close = () => dispatchColumns({ type: 'menuClose' });
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') close();
    };
    window.addEventListener('pointerdown', close);
    window.addEventListener('blur', close);
    window.addEventListener('resize', close);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('pointerdown', close);
      window.removeEventListener('blur', close);
      window.removeEventListener('resize', close);
      window.removeEventListener('keydown', onKey);
    };
  }, [menu]);

  // SQLucid (Q-01): the AI panel broadcasts the columns a hovered explanation
  // step references; the grid highlights those headers. The event carries the
  // lowercase column names; a name that matches no column here simply no-ops.
  useEffect(() => {
    const onAI = (e: Event) => {
      const detail = (e as CustomEvent<{ columns?: string[] }>).detail;
      const columns = Array.isArray(detail?.columns) ? detail.columns : [];
      dispatchColumns({ type: 'aiHighlight', columns });
    };
    window.addEventListener('tabula:ai-highlight', onAI);
    return () => window.removeEventListener('tabula:ai-highlight', onAI);
  }, []);

  // Same for the export menu: Escape and a click anywhere else close it, while
  // Tab walks straight into the items because they sit next to the button.
  useEffect(() => {
    if (!exportMenu) return;
    const close = () => dispatchColumns({ type: 'exportMenuClose' });
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') close();
    };
    window.addEventListener('pointerdown', close);
    window.addEventListener('blur', close);
    window.addEventListener('resize', close);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('pointerdown', close);
      window.removeEventListener('blur', close);
      window.removeEventListener('resize', close);
      window.removeEventListener('keydown', onKey);
    };
  }, [exportMenu]);

  // S-02 single-undo-gesture: Ctrl+Z belongs to whatever has the focus. The
  // Monaco editor consumes it while the caret is in the editor (its own keymap
  // runs before this window handler); reaching here means the grid has the
  // focus, so the gesture undoes the last pending cell change. Redo is a
  // deliberate omission: the undo stack holds pre-change queues, not inverse
  // operations, so a redo would need a second stack -- tracked in the
  // interaction contract as the next step.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const mod = e.ctrlKey || e.metaKey;
      if (!mod || e.key.toLowerCase() !== 'z') return;
      if (editor.undoStack.length === 0) return;
      e.preventDefault();
      dispatchEditor({ type: 'undo' });
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [editor.undoStack.length]);

  const changeSet = (): ChangeSet | null => {
    if (!editSource) return null;
    return {
      connId: editSource.connId,
      database: editSource.database,
      schema: editSource.schema,
      table: editSource.table,
      columns: columns.map(c => c.name),
      changes: toRowChanges(queue, rows),
    };
  };

  // The preview is rebuilt from the payload the apply would send, so the text on
  // screen is the text that will run - the server never takes SQL from here.
  useEffect(() => {
    if (!editSource || counts.total === 0) {
      dispatchEditor({ type: 'preview', statements: [], error: '' });
      return;
    }
    const set = changeSet();
    if (!set) return;
    let current = true;
    BuildChanges(set).then(
      list => {
        if (!current) return;
        dispatchEditor({ type: 'preview', statements: list, error: '' });
      },
      error => {
        if (!current) return;
        dispatchEditor({ type: 'preview', statements: [], error: (error as Error).message });
      },
    );
    return () => {
      current = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [queue, editSource, counts.total, result]);

  const commitEdit = (target: BodyRow, column: string, value: string) => {
    dispatchFk({ type: 'pickerClose' });
    if (target.fresh) {
      dispatchEditor({ type: 'editCommitFresh', id: target.fresh.id, column, value });
      return;
    }
    // The edit is taken against the original cell text, not the display text: a
    // value that reads the same but means something else must not be dropped.
    const index = columns.findIndex(c => c.name === column);
    dispatchEditor({
      type: 'editCommitFetched',
      index: target.index,
      column,
      value,
      original: index >= 0 ? cellText(rows[target.index]?.[index]) : '',
    });
  };

  const startEdit = (target: BodyRow, column: string, current: string) => {
    if (!editSource) return;
    dispatchEditor({ type: 'editBegin', key: target.key, column, value: current });
  };

  // Read the referenced table once per column and keep the answer, so reopening a
  // cell costs nothing. A failure lands on the cell, not the grid: the editor is
  // still usable as a plain text box.
  const readCandidates = (rowKey: string, column: string) => {
    if (!editSource || fkLists[column.toLowerCase()]) return;
    const cacheKey = column.toLowerCase();
    GetForeignKeyValues(editSource, column).then(
      list => dispatchFk({ type: 'listSet', key: cacheKey, value: list }),
      error => dispatchFk({ type: 'pickerError', rowKey, column, error: (error as Error).message }),
    );
  };

  // The arrow is the whole affordance: it opens the editor with the list next to
  // it, and the cell stays a text box, so a value outside the list can be typed.
  const togglePicker = (
    target: BodyRow,
    column: string,
    value: string,
    anchor: HTMLElement,
  ) => {
    if (!editSource) return;
    if (picker && picker.rowKey === target.key && picker.column === column) {
      dispatchFk({ type: 'pickerClose' });
      return;
    }
    // The arrow takes the click without moving focus, so an editor left open in
    // another cell has to be committed here - otherwise what was typed in it is
    // dropped when it is replaced.
    const movesCell = !editing || editing.key !== target.key || editing.column !== column;
    if (editing && movesCell) {
      const previous = body.find(row => row.key === editing.key);
      if (previous) commitEdit(previous, editing.column, draft);
    }
    if (movesCell) startEdit(target, column, value);
    const cell = (anchor.closest('td') ?? anchor) as HTMLElement;
    const rect = cell.getBoundingClientRect();
    const width = Math.max(rect.width, 180);
    dispatchFk({
      type: 'pickerOpen',
      picker: {
        rowKey: target.key,
        column,
        left: Math.max(4, Math.min(rect.left, window.innerWidth - width - 4)),
        top:
          window.innerHeight - rect.bottom - 8 < PICKER_HEIGHT
            ? Math.max(4, rect.top - PICKER_HEIGHT - 2)
            : rect.bottom + 2,
        width,
        error: '',
      },
    });
    readCandidates(target.key, column);
  };

  // The list as it stands for what has been typed. One definition feeds the panel
  // and the cell's arrow keys, so the highlight can never disagree with the rows
  // on screen.
  const pickerState = () => {
    const read = picker ? fkLists[picker.column.toLowerCase()] : undefined;
    const list = pickerList(fk);
    // A list opened on a cell that already holds a key starts on that row, so the
    // arrow keys go to a neighbour instead of jumping back onto the same value.
    const own = list.findIndex(candidate => candidate.value === draft);
    return {
      read,
      list,
      active: list.length ? (activeOption < 0 ? Math.max(own, 0) : highlightedIndex(activeOption, list.length)) : -1,
      loading: !!picker && !read && !picker.error,
    };
  };
  const pickerNow = picker ? pickerState() : null;

  // The list is anchored to the cell, so scrolling would leave it hanging over
  // other rows; it closes instead, the same way the header menu does.
  useEffect(() => {
    if (!picker) return;
    const scroller = scrollerRef.current;
    const close = () => dispatchFk({ type: 'pickerClose' });
    scroller?.addEventListener('scroll', close, { passive: true });
    return () => scroller?.removeEventListener('scroll', close);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [picker]);

  // Arrow keys move the highlight past the edges of the visible part of the list.
  useEffect(() => {
    if (!picker) return;
    const active = pickerState().active;
    if (active >= 0) {
      document.getElementById(optionId(active))?.scrollIntoView({ block: 'nearest' });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [picker, activeOption, fkQuery]);

  // Queued rows sit below the fetched ones, so the grid has to grow before the
  // newest is in view. Arithmetic scroll (K-4): the tail row may not be in the
  // DOM yet, so scroll to the computed body bottom rather than an element.
  const revealTail = () => {
    requestAnimationFrame(() => {
      const scroller = scrollerRef.current;
      if (!scroller) return;
      // Body height = fetched rows + queued inserts; landing one row short of
      // the very bottom keeps the last row fully visible above any padding.
      const bodyBottom = (view.length + queue.inserts.length) * ROW_HEIGHT;
      scroller.scrollTo({ top: Math.max(0, bodyBottom), behavior: scrollBehavior() });
    });
  };

  // A queued row is blank on purpose: the columns left empty are the ones the
  // database fills in itself.
  const appendRow = () => {
    const id = rowSeq.current++;
    dispatchEditor({ type: 'rowAppend', id, column: columns[0]?.name ?? '' });
    revealTail();
  };

  // Copying a row is an insert seeded with its values, minus the key, so the
  // duplicate gets an identity of its own instead of colliding with the source.
  // What is on screen is what gets copied, an unapplied cell edit included.
  const duplicateRow = () => {
    if (primaryRow === null) return;
    const id = rowSeq.current++;
    const shown = columns.map((col, i) => queue.updates[primaryRow]?.[col.name] ?? rows[primaryRow]?.[i] ?? null);
    dispatchEditor({ type: 'rowDuplicate', id, values: copyValues(shown, columns, keyNames) });
    revealTail();
  };

  // The delete mark is a toggle, so the same button undoes itself.
  const toggleSelectedDelete = () => {
    if (primaryRow === null) return;
    dispatchEditor({ type: 'deleteToggle', index: primaryRow });
  };

  const applyNow = async () => {
    const set = changeSet();
    if (!set) return;
    dispatchEditor({ type: 'applyStart' });
    try {
      await ApplyChanges(set);
      dispatchEditor({ type: 'applyResult', ok: true, error: '' });
      onApplied?.();
    } catch (error) {
      dispatchEditor({ type: 'applyResult', ok: false, error: (error as Error).message });
    }
  };

  const matches = useMemo(() => {
    const needle = locate.trim().toLowerCase();
    if (!needle) return [];
    return columns
      .map((_, i) => i)
      .filter(i => {
        const col = columns[i];
        return (
          col.name.toLowerCase().includes(needle) ||
          (comments?.[col.name.toLowerCase()] ?? '').toLowerCase().includes(needle)
        );
      });
  }, [locate, columns, comments]);

  const activeColumn = matches.length ? matches[Math.min(activeMatch, matches.length - 1)] : -1;

  // Typing a column name walks the grid to it instead of dragging the user
  // through a horizontal scroll.
  useEffect(() => {
    const scroller = scrollerRef.current;
    if (!scroller || activeColumn < 0) return;
    const start = ROW_NUMBER_WIDTH + widths.slice(0, activeColumn).reduce((sum, w) => sum + w, 0);
    const end = start + widths[activeColumn];
    if (start < scroller.scrollLeft || end > scroller.scrollLeft + scroller.clientWidth) {
      scroller.scrollTo({ left: Math.max(0, start - 12), behavior: scrollBehavior() });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeColumn]);

  if (result.error) {
    return <ErrorBanner message={result.error} onDismiss={onDismissError} />;
  }

  const setWidth = (index: number, name: string, next: number) =>
    dispatchColumns({
      type: 'widthSet',
      name,
      width: Math.min(MANUAL_MAX_WIDTH, Math.max(MANUAL_MIN_WIDTH, next)),
    });

  const resetWidth = (name: string) => dispatchColumns({ type: 'widthReset', name });

  const startColumnResize = (e: React.PointerEvent, index: number, name: string) => {
    e.preventDefault();
    e.stopPropagation();
    const startX = e.clientX;
    const startWidth = widths[index];
    const move = (event: PointerEvent) => {
      const next = Math.min(
        MANUAL_MAX_WIDTH,
        Math.max(MANUAL_MIN_WIDTH, startWidth + event.clientX - startX),
      );
      dispatchColumns({ type: 'widthSet', name, width: next });
    };
    const up = () => {
      window.removeEventListener('pointermove', move);
      window.removeEventListener('pointerup', up);
    };
    window.addEventListener('pointermove', move);
    window.addEventListener('pointerup', up);
  };

  // Save-to-table: the grid's loaded rows go into a target table (the
  // "export to table" path). The rows that ride along are the visible ones —
  // sorted and filtered, exactly like the CSV export — and each cell keeps a
  // NULL flag, because an empty string and a NULL are different values.
  const [showSaveToTable, setShowSaveToTable] = useState(false);
  const saveToTablePayload = () => {
    const visible = view.map(i => rows[i]);
    return {
      columns: columns.map(c => ({ name: c.name, type: c.type })),
      rows: visible.map(row =>
        columns.map((_, ci) => {
          const v = row[ci];
          return isNullValue(v) ? { v: '', n: true } : { v: cellText(v) };
        }),
      ),
    };
  };

  const saveToTableDialog = showSaveToTable && editSource ? (
    <SaveToTableDialog
      connId={editSource.connId}
      database={editSource.database}
      columns={saveToTablePayload().columns}
      rows={saveToTablePayload().rows}
      defaultTable={exportName || 'exported_result'}
      onClose={() => setShowSaveToTable(false)}
    />
  ) : null;

  const exportAs = async (format: ExportFormat) => {
    dispatchColumns({ type: 'exportMenuClose' });
    const stem = (exportName || 'result').replace(/[\\/:*?"<>|]+/g, '_');
    // What is on screen is what gets exported, sorting and filter included.
    const visible = view.map(i => rows[i]);
    if (format === 'csv') {
      download(`${stem}.csv`, 'text/csv;charset=utf-8', toCSV(columns, visible));
      return;
    }
    if (format === 'json') {
      download(`${stem}.json`, 'application/json', toJSON(columns, visible));
      return;
    }
    if (format === 'markdown') {
      download(`${stem}.md`, 'text/markdown;charset=utf-8', toMarkdown(columns, visible));
      return;
    }
    if (format === 'html') {
      download(`${stem}.html`, 'text/html;charset=utf-8', toHTML(columns, visible));
      return;
    }
    if (format === 'xlsx') {
      try {
        // The column types came from the database, which is what lets the file
        // hold real numbers and dates instead of text like CSV does.
        const workbook = await ExportWorkbook(columns, visible);
        downloadBlob(`${stem}.xlsx`, workbook);
      } catch (error) {
        toast.error((error as Error).message, { duration: 8000 });
      }
      return;
    }
    if (format === 'table') {
      setShowSaveToTable(true);
      return;
    }
    if (!editSource) return;
    try {
      const script = await ExportInsertStatements(
        editSource,
        columns.map(c => c.name),
        visible,
      );
      download(`${stem}.sql`, 'application/sql;charset=utf-8', script);
    } catch (error) {
      toast.error((error as Error).message, { duration: 8000 });
    }
  };

  // The same script, straight to the clipboard - which is how an INSERT usually
  // gets into another window without a file in between.
  const copyInserts = async () => {
    dispatchColumns({ type: 'exportMenuClose' });
    if (!editSource) return;
    try {
      const script = await ExportInsertStatements(
        editSource,
        columns.map(c => c.name),
        view.map(i => rows[i]),
      );
      if (await copyText(script)) toast.success('INSERT 语句已复制到剪贴板');
      else toast.error('复制失败，请改用导出 SQL 文件');
    } catch (error) {
      toast.error((error as Error).message, { duration: 8000 });
    }
  };

  // Keyboard (P1-5): arrows move the focused cell, Tab/Shift+Tab move across
  // (wrapping at the row's ends), Enter/Shift+Enter move down/up, Home/End jump
  // to the row's first/last column, F2 opens the editor, Escape closes it.
  // Ctrl/Cmd+C copies every selected row as TSV (P1-6), Ctrl/Cmd+Z undoes the
  // last queued gesture.
  const onGridKeyDown = (e: React.KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'c') {
      if (editing) return; // the open cell editor has its own copy
      if (selected.length === 0) return;
      e.preventDefault();
      const lines = selected
        .filter(index => view.includes(index))
        .map(index =>
          columns
            .map((col, i) => {
              // What the user sees: a pending edit overrides the stored cell,
              // the same ordering duplicateRow uses. Copying raw rows while
              // unapplied edits sat on screen sent data nobody could see.
              const pending = queue.updates[index]?.[col.name];
              return cellText(pending ?? rows[index]?.[i]) ?? '';
            })
            .join('\t'),
        );
      if (lines.length === 0) return;
      void copyText(lines.join('\n')).then(ok =>
        ok
          ? toast.success(
              lines.length === 1 ? '已复制该行（Tab 分隔）' : `已复制 ${lines.length} 行（Tab 分隔）`,
            )
          : toast.error('复制失败'),
      );
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'z') {
      if (editing) return; // the open cell editor has its own history
      e.preventDefault();
      dispatchEditor({ type: 'undo' });
      return;
    }
    if (editing || fk.picker || menu) return; // an open editor or menu owns the keys
    if (view.length === 0 || columns.length === 0) return;

    // Work in view coordinates: the cursor stores a row index (which is stable
    // across sorting), so its position has to be looked up each time.
    const rowPos = Math.max(0, view.indexOf(cursor?.row ?? view[0]));
    const column = cursor?.column ?? 0;
    const go = (nextPos: number, nextColumn: number, extend: boolean) => {
      const clampedPos = Math.max(0, Math.min(nextPos, view.length - 1));
      const clampedColumn = Math.max(0, Math.min(nextColumn, columns.length - 1));
      if (view[clampedPos] === cursor?.row && clampedColumn === column && !extend) return;
      dispatchEditor({ type: 'cursorMove', row: view[clampedPos], column: clampedColumn, extend });
      // Keep the focused row in sight by arithmetic (K-4): the row may not be
      // rendered at all outside the window, so scrollIntoView cannot find it.
      // The thead is sticky over the content, so it does not consume the
      // viewport — body coordinates start at scrollTop 0.
      const scroller = scrollerRef.current;
      if (scroller) {
        const top = clampedPos * ROW_HEIGHT;
        const bottom = top + ROW_HEIGHT;
        if (top < scroller.scrollTop || bottom > scroller.scrollTop + scroller.clientHeight) {
          // Land the row just inside the edge it crossed, with a small margin.
          const target =
            top < scroller.scrollTop
              ? Math.max(0, top - ROW_HEIGHT)
              : bottom - scroller.clientHeight + ROW_HEIGHT;
          scroller.scrollTo({ top: target, behavior: scrollBehavior() });
        }
      }
    };

    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault();
        go(rowPos + 1, column, e.shiftKey);
        return;
      case 'ArrowUp':
        e.preventDefault();
        go(rowPos - 1, column, e.shiftKey);
        return;
      case 'ArrowRight':
        e.preventDefault();
        go(rowPos, column + 1, e.shiftKey);
        return;
      case 'ArrowLeft':
        e.preventDefault();
        go(rowPos, column - 1, e.shiftKey);
        return;
      case 'Home':
        e.preventDefault();
        go(rowPos, 0, e.shiftKey);
        return;
      case 'End':
        e.preventDefault();
        go(rowPos, columns.length - 1, e.shiftKey);
        return;
      case 'Tab': {
        e.preventDefault();
        let nextColumn = column + (e.shiftKey ? -1 : 1);
        let nextPos = rowPos;
        if (nextColumn >= columns.length) {
          nextColumn = 0;
          nextPos = rowPos + 1;
        } else if (nextColumn < 0) {
          nextColumn = columns.length - 1;
          nextPos = rowPos - 1;
        }
        go(nextPos, nextColumn, false);
        return;
      }
      case 'Enter': {
        e.preventDefault();
        go(rowPos + (e.shiftKey ? -1 : 1), column, false);
        return;
      }
      case 'F2': {
        e.preventDefault();
        const row = body[rowPos];
        if (!row) return;
        const pending = row.fresh ? undefined : queue.updates[row.index]?.[columns[column].name];
        const startValue = cellText(rows[row.index]?.[column]) ?? '';
        startEdit(row, columns[column].name, pending ?? startValue);
        return;
      }
      default:
        return;
    }
  };

  const openMenu = (e: React.MouseEvent, column: string) => {
    e.preventDefault();
    dispatchColumns({ type: 'menuOpen', x: e.clientX, y: e.clientY, column });
  };

  const setColumnFilter = (column: string, filter: ColumnFilter | null) => {
    dispatchColumns({ type: 'filterSet', column, filter });
  };

  const pickFilter = (column: string, op: FilterOp) => {
    dispatchColumns({ type: 'menuPickOp', op });
  };

  const applyFilterDraft = (column: string, op: FilterOp) => {
    setColumnFilter(column, { op, value: filterDraft });
    dispatchColumns({ type: 'menuClose' });
  };

  const toggleSort = (column: string, dir: 'asc' | 'desc') => {
    dispatchColumns({ type: 'sortToggle', column, dir });
    dispatchColumns({ type: 'menuClose' });
  };

  const clearViews = () => dispatchColumns({ type: 'viewsClear' });

  const filterCount = Object.keys(filters).length;
  const isFiltered = filterCount > 0 || !!sort;

  // The queue holds three kinds of change, and they read differently in a
  // summary, so spell out only the parts that are actually waiting.
  const pendingLabel = [
    counts.updates ? `${counts.updates} 处改动` : '',
    counts.inserts ? `${counts.inserts} 行新增` : '',
    counts.deletes ? `${counts.deletes} 行删除` : '',
  ]
    .filter(Boolean)
    .join(' · ');

  return (
    <div className="flex-1 flex flex-col min-h-0 overflow-hidden bg-canvas">
      <DataGridToolbar
        locate={locate}
        onLocateChange={value => dispatchColumns({ type: 'locateType', value })}
        onLocateClear={() => dispatchColumns({ type: 'locateClear' })}
        onLocateNext={total => dispatchColumns({ type: 'locateNext', total })}
        matchCount={matches.length}
        activeMatch={activeMatch}
        sortLabel={sort ? `${sort.column} ${sort.dir === 'asc' ? '升序' : '降序'}` : ''}
        filterCount={filterCount}
        isFiltered={isFiltered}
        onClearViews={clearViews}
        editable={!!editSource}
        onAppendRow={appendRow}
        onDuplicateRow={duplicateRow}
        onToggleDelete={toggleSelectedDelete}
        selected={selected.length > 0}
        deleteQueued={primaryRow !== null && queue.deletes.includes(primaryRow)}
        onImport={onImport}
        exportMenu={exportMenu}
        onExportToggle={rect => {
          if (exportMenu) dispatchColumns({ type: 'exportMenuClose' });
          else dispatchColumns({ type: 'exportMenuOpen', left: rect.left, top: rect.bottom + 2 });
        }}
        onExportClose={() => dispatchColumns({ type: 'exportMenuClose' })}
        canExportSQL={!!editSource}
        onExport={exportAs}
        onCopyInserts={copyInserts}
      />
      <div
        ref={scrollerRef}
        className="flex-1 min-h-0 overflow-auto focus:outline-none"
        tabIndex={0}
        onKeyDown={onGridKeyDown}
      >
        <table className="border-separate border-spacing-0 text-[0.8125rem]">
          <thead>
            <tr>
              <th
                className="sticky top-0 left-0 z-30 bg-panel border-b border-r border-line px-2 py-1 text-right text-2xs font-normal text-muted select-none"
                style={{ width: ROW_NUMBER_WIDTH, minWidth: ROW_NUMBER_WIDTH }}
              >
                #
              </th>
              {columns.map((col, i) => {
                const comment = showComments ? comments?.[col.name.toLowerCase()] : undefined;
                const aiHit = aiHighlight.includes(col.name.toLowerCase());
                const highlight =
                  i === activeColumn ? 'bg-accent/40' : aiHit ? 'bg-success/30 border-success/60' : matches.includes(i) ? 'bg-accent/15' : 'bg-panel';
                const sorted = sort?.column === col.name ? sort.dir : null;
                const filtered = filters[col.name];
                const hint = [
                  `${col.name} · ${col.type}`,
                  comment,
                  sorted ? `${sorted === 'asc' ? '升序' : '降序'}排序中` : '',
                  filtered
                    ? `筛选：${col.name} ${filterLabels[filtered.op]}${
                        opNeedsValue(filtered.op) ? ` ${filtered.value}` : ''
                      }`
                    : '',
                  '右键打开排序/筛选菜单',
                ]
                  .filter(Boolean)
                  .join('\n');
                return (
                  <th
                    key={i}
                    title={hint}
                    aria-sort={sorted ? (sorted === 'asc' ? 'ascending' : 'descending') : 'none'}
                    onContextMenu={e => openMenu(e, col.name)}
                    className={`sticky top-0 z-20 border-b border-r border-line px-2.5 py-1 text-left font-normal align-top ${highlight}`}
                    style={{ width: widths[i], minWidth: widths[i], maxWidth: widths[i] }}
                  >
                    <div className="flex items-center gap-1.5 truncate">
                      <span className="text-ink font-medium min-w-[2ch] truncate">{col.name}</span>
                      {sorted &&
                        (sorted === 'asc' ? (
                          <FiArrowUp size={11} aria-hidden className="shrink-0 text-accent" />
                        ) : (
                          <FiArrowDown size={11} aria-hidden className="shrink-0 text-accent" />
                        ))}
                      {filtered && <FiFilter size={10} aria-hidden className="shrink-0 text-warning" />}
                      <span className="text-2xs text-muted min-w-0 truncate">{col.type}</span>
                    </div>
                    {comment && (
                      <div className="text-2xs leading-tight text-muted truncate whitespace-pre">
                        {comment}
                      </div>
                    )}
                    <div
                      role="separator"
                      aria-orientation="vertical"
                      aria-label={`${col.name} 列宽`}
                      aria-valuenow={widths[i]}
                      aria-valuemin={MANUAL_MIN_WIDTH}
                      aria-valuemax={MANUAL_MAX_WIDTH}
                      tabIndex={0}
                      onKeyDown={e => {
                        // Keyboard sizing: the pointer handle is only 6px wide,
                        // so arrow keys are the reliable way to reach a width.
                        const step = e.shiftKey ? 32 : 8;
                        if (e.key === 'ArrowLeft') setWidth(i, col.name, widths[i] - step);
                        else if (e.key === 'ArrowRight') setWidth(i, col.name, widths[i] + step);
                        else if (e.key === 'Backspace' || e.key === 'Delete') resetWidth(col.name);
                        else return;
                        e.preventDefault();
                        e.stopPropagation();
                      }}
                      onPointerDown={e => startColumnResize(e, i, col.name)}
                      onDoubleClick={() => resetWidth(col.name)}
                      className="absolute top-0 right-0 h-full w-1.5 cursor-col-resize hover:bg-accent/70 focus-visible:bg-accent/70"
                      title="拖动调整列宽，双击恢复自动宽度；聚焦后方向键微调"
                    />
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {/* Virtual window (K-4): rows outside [win.i0, win.i1] are padded
                by spacer rows whose heights sum to the unrendered rows, so the
                scrollbar stays honest. The window covers fetched rows first;
                queued inserts below are windowed separately (they are few, but
                the arithmetic is uniform). */}
            {win.i0 > 0 && (
              <tr aria-hidden className="vspacer">
                <td colSpan={columns.length + 1} style={{ height: win.topPad, padding: 0, border: 0, lineHeight: 0 }} />
              </tr>
            )}
            {body.slice(win.i0, win.i1 + 1).map((target, pos) => {
              const { index, fresh } = target;
              const row = fresh ? [] : rows[index] ?? [];
              const deleting = !fresh && queue.deletes.includes(index);
              const isSelected = !fresh && selected.includes(index);
              // Zebra striping needs the ABSOLUTE position in the body, not the
              // position inside the window: within-window striping would flicker
              // as the window moves.
              const absPos = win.i0 + pos;
              // W3-b: the four staged states, from the same module that feeds
              // the toolbar legend — a row can never be painted one colour and
              // committed as another kind of change.
              const status = fresh ? 'insert' : rowStatus(statuses, index);
              const rowBg = status !== 'clean' && !fresh
                ? status === 'delete' ? 'bg-danger/15' : 'bg-warning/15'
                : status !== 'clean'
                  ? 'bg-success/10'
                  : isSelected
                    ? 'bg-accent/25'
                    : absPos % 2
                      ? 'bg-row-alt'
                      : 'bg-canvas';
              return (
                <tr
                  key={target.key}
                  data-row-index={index}
                  className={`${rowBg} hover:bg-raised/40 cursor-default ${
                    deleting ? 'line-through opacity-70' : ''
                  }`}
                  onClick={e => {
                    // Row-number / empty-space click: select the row, first
                    // column. Cell clicks refine the column below.
                    if (fresh) return;
                    dispatchEditor({
                      type: 'cursorSet',
                      row: index,
                      column: 0,
                      extend: e.shiftKey,
                      toggle: e.ctrlKey || e.metaKey,
                    });
                  }}
                >
                  <td
                    className={`${rowBg} sticky left-0 z-10 border-b border-r border-line-soft px-2 py-0.5 text-right text-2xs ${
                      deleting ? 'text-danger' : 'text-muted'
                    } tabular-nums select-none`}
                    style={{ width: ROW_NUMBER_WIDTH, minWidth: ROW_NUMBER_WIDTH }}
                  >
                    {fresh ? (
                      <span className="flex items-center justify-end gap-1 leading-none">
                        <span className="text-2xs font-normal text-success">新增</span>
                        <button
                          className="flex items-center justify-center w-5 h-5 text-danger hover:text-ink"
                          title="撤销这条新增，不写回数据库"
                          aria-label="撤销这条新增"
                          onClick={e => {
                            e.stopPropagation();
                            dispatchEditor({ type: 'rowDrop', id: fresh.id });
                          }}
                        >
                          <FiX size={11} />
                        </button>
                      </span>
                    ) : deleting ? (
                      <span className="flex items-center justify-end gap-1 leading-none">
                        <span className="text-2xs font-normal text-danger">删除</span>
                        {absPos + 1}
                      </span>
                    ) : (
                      absPos + 1
                    )}
                  </td>
                  {columns.map((col, c) => {
                    const value = fresh ? fresh.values[col.name] ?? null : row[c];
                    const text = cellText(value);
                    const isNull = value === null || value === undefined;
                    const startValue = isNull ? '' : text;
                    const pending = fresh ? undefined : queue.updates[index]?.[col.name];
                    // A cell with an unapplied edit shows the new value, highlighted;
                    // the original stays in the tooltip so nothing is hidden.
                    const { text: shown, isNull: shownNull } = displayCell(value, pending);
                    // P2-8 display magics: only for stored text — a pending edit
                    // or an open editor shows exactly what the user typed, and
                    // copy/edit always work on the raw cell text, never a magic.
                    const magic = pending === undefined ? cellMagic(col.name, text, value) : null;
                    // A queued row sends only the columns it holds, so an empty cell
                    // there means "say nothing" - not NULL.
                    const omitted = fresh && isNull;
                    const isEditing = editing?.key === target.key && editing?.column === col.name;
                    const editable = !!editSource && !deleting;
                    // A cell that holds a reference gets an arrow next to its value:
                    // the text box stays, so a value outside the list can be typed.
                    const hasFk = editable && referencedColumns[col.name.toLowerCase()] === true;
                    // A whole-cell URL gets an open-in-browser arrow, but only
                    // when the reference arrow has no claim on the slot.
                    const linkable = !!magic && magic.kind === 'link' && !hasFk;
                    // P1-8: past the threshold a tooltip is not a viewer. The
                    // cell shows a preview and offers the full value in a dialog.
                    const isLarge = !omitted && !shownNull && shown.length > LARGE_VALUE_THRESHOLD;
                    const listIsHere =
                      !!pickerNow && picker!.rowKey === target.key && picker!.column === col.name;
                    return (
                      <td
                        key={c}
                        className={`group/cell relative border-b border-r border-line-soft px-2.5 py-0.5 text-ink ${
                          pending !== undefined ? 'bg-warning/20' : ''
                        }`}
                        style={{ width: widths[c], minWidth: widths[c], maxWidth: widths[c] }}
                        onClick={e => {
                          // A queued row is still being filled in, so one click
                          // is enough to start typing in it. Otherwise the click
                          // focuses this cell (P1-5): Shift spans rows from the
                          // anchor, Ctrl/Cmd toggles one row.
                          if (fresh && editable) {
                            startEdit(target, col.name, startValue);
                            return;
                          }
                          if (fresh) return;
                          dispatchEditor({
                            type: 'cursorSet',
                            row: index,
                            column: c,
                            extend: e.shiftKey,
                            toggle: e.ctrlKey || e.metaKey,
                          });
                        }}
                        onDoubleClick={() => {
                          if (!fresh && onCellDoubleClick) {
                            onCellDoubleClick(index, col.name);
                            return;
                          }
                          if (!fresh && editable) startEdit(target, col.name, pending ?? startValue);
                        }}
                        title={
                          fresh
                            ? pending === undefined && isNull
                              ? `新增行 · ${col.name} · 留空则用数据库默认值`
                              : `改动未应用 · ${col.name}`
                            : deleting
                              ? '已标记删除 · 用工具条的“撤销删除”恢复'
                              : pending !== undefined
                                ? `改动未应用 · 原值：${isNull ? 'NULL' : text || '（空）'}`
                                : editSource
                                  ? `双击编辑${hasFk ? ' · 右侧箭头列出引用表的值' : ''} · ${text || '（空）'}`
                                  : magic?.kind === 'json'
                                    ? magic.pretty
                                    : text
                        }
                      >
                        {pending !== undefined && (
                          // Shape as well as colour: an unapplied edit has to
                          // read as edited without relying on the tint.
                          <span aria-hidden className="absolute right-0 top-0 text-[7px] leading-none text-warning">
                            ▲
                          </span>
                        )}
                        {isEditing ? (
                          <input
                            autoFocus
                            aria-label={`编辑 ${col.name} 列的值`}
                            aria-expanded={hasFk ? listIsHere : undefined}
                            aria-activedescendant={
                              listIsHere && pickerNow!.active >= 0
                                ? optionId(pickerNow!.active)
                                : undefined
                            }
                            value={draft}
                            onChange={e => {
                              dispatchEditor({ type: 'editDraft', value: e.target.value });
                              // Typing narrows the list and puts the highlight back
                              // on its top row.
                              dispatchFk({ type: 'queryType', value: e.target.value });
                            }}
                            onBlur={() => commitEdit(target, col.name, draft)}
                            onKeyDown={e => {
                              if (listIsHere) {
                                const open = pickerState();
                                if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
                                  e.preventDefault();
                                  e.stopPropagation();
                                  if (open.list.length) {
                                    dispatchFk({
                                      type: 'activeMove',
                                      active: cycleActive(
                                        open.active,
                                        e.key === 'ArrowDown' ? 1 : -1,
                                        open.list.length,
                                      ),
                                    });
                                  }
                                  return;
                                }
                                if (e.key === 'Enter' && open.active >= 0) {
                                  // Enter takes the highlighted key rather than the
                                  // text typed, which is the point of the list.
                                  e.preventDefault();
                                  commitEdit(target, col.name, open.list[open.active].value);
                                  return;
                                }
                                if (e.key === 'Escape') {
                                  // The list closes first; a second Escape cancels
                                  // the edit itself.
                                  e.preventDefault();
                                  e.stopPropagation();
                                  dispatchFk({ type: 'pickerClose' });
                                  return;
                                }
                              }
                              if (e.key === 'Enter') {
                                e.preventDefault();
                                commitEdit(target, col.name, draft);
                              }
                              if (e.key === 'Escape') {
                                // Cancel this edit only: a value already pending
                                // stays pending rather than being wiped to the original.
                                e.preventDefault();
                                dispatchEditor({ type: 'editClose' });
                                dispatchFk({ type: 'pickerClose' });
                              }
                            }}
                            className={`w-full bg-canvas border border-accent rounded py-0 px-1 text-[0.8125rem] text-ink focus:outline-none ${
                              hasFk ? 'pr-5' : ''
                            }`}
                          />
                        ) : (
                          <div
                            className={`truncate whitespace-pre grid-cell-value ${
                              shownNull && !omitted ? 'italic text-muted' : ''
                            } ${typeof value === 'number' || magic?.kind === 'number' || isNumericType(col.type) ? 'tabular-nums text-right' : ''} ${
                              hasFk || linkable || isLarge ? 'pr-4' : ''
                            }`}
                          >
                            {omitted
                              ? ''
                              : shownNull
                                ? 'NULL'
                                : magic && (magic.kind === 'number' || magic.kind === 'date')
                                  ? magic.display
                                  : isLarge
                                    ? `${shown.slice(0, LARGE_VALUE_PREVIEW)}…`
                                    : shown}
                          </div>
                        )}
                        {isLarge && (
                          <button
                            aria-label={`查看 ${col.name} 的完整值（${shown.length} 字符）`}
                            title={`查看完整值（${shown.length.toLocaleString()} 字符）`}
                            className="absolute right-1 top-1/2 -translate-y-1/2 flex items-center justify-center w-5 h-5 rounded text-muted hover:text-ink hover:bg-raised focus-visible:text-ink focus-visible:bg-raised opacity-0 group-hover/cell:opacity-100 focus-visible:opacity-100"
                            onMouseDown={e => e.preventDefault()}
                            onClick={e => {
                              e.stopPropagation();
                              setLargeValue({
                                title: `${col.name} · ${shown.length.toLocaleString()} 字符`,
                                text: shown,
                              });
                            }}
                          >
                            <FiMaximize2 size={11} aria-hidden />
                          </button>
                        )}
                        {linkable && (
                          <button
                            aria-label={`在浏览器中打开 ${text}`}
                            title="在浏览器中打开"
                            className={`absolute right-1 top-1/2 -translate-y-1/2 flex items-center justify-center w-5 h-5 rounded text-muted hover:text-ink hover:bg-raised focus-visible:text-ink focus-visible:bg-raised opacity-0 group-hover/cell:opacity-100 focus-visible:opacity-100`}
                            onMouseDown={e => e.preventDefault()}
                            onClick={e => {
                              e.stopPropagation();
                              void openExternal(magic.url);
                            }}
                          >
                            <FiExternalLink size={11} aria-hidden />
                          </button>
                        )}
                        {hasFk && (
                          <button
                            aria-label={`选择 ${col.name} 的引用值`}
                            aria-expanded={listIsHere}
                            title={isEditing ? '显示或隐藏候选值' : '打开编辑器并列出引用表的值'}
                            className={`absolute right-1 top-1/2 -translate-y-1/2 flex items-center justify-center w-5 h-5 rounded text-muted hover:text-ink hover:bg-raised focus-visible:text-ink focus-visible:bg-raised ${
                              listIsHere
                                ? 'opacity-100'
                                : 'opacity-0 group-hover/cell:opacity-100 focus-visible:opacity-100'
                            }`}
                            onMouseDown={e => e.preventDefault()}
                            onClick={e => {
                              e.stopPropagation();
                              togglePicker(
                                target,
                                col.name,
                                isEditing ? draft : pending ?? startValue,
                                e.currentTarget,
                              );
                            }}
                          >
                            <FiChevronDown size={11} aria-hidden />
                          </button>
                        )}
                      </td>
                    );
                  })}
                </tr>
              );
            })}
            {win.i1 >= 0 && win.i1 < bodyTotalRef.current - 1 && (
              <tr aria-hidden className="vspacer">
                <td colSpan={columns.length + 1} style={{ height: win.bottomPad, padding: 0, border: 0, lineHeight: 0 }} />
              </tr>
            )}
          </tbody>
        </table>

        {body.length === 0 && rows.length === 0 && (
          <div className="flex items-center justify-center h-24 text-muted text-sm">
            没有返回数据
          </div>
        )}
        {body.length === 0 && rows.length > 0 && view.length === 0 && (
          <div className="flex items-center justify-center h-24 text-muted text-sm">
            筛选后没有匹配的行
          </div>
        )}
      </div>

      {picker && pickerNow && (
        <FKPickerPanel
          left={picker.left}
          top={picker.top}
          width={picker.width}
          column={picker.column}
          error={picker.error}
          pickerState={pickerNow}
          onPick={(value) => {
            const row = body.find(target => target.key === picker.rowKey);
            row && commitEdit(row, picker.column, value);
          }}
        />
      )}

      {menu && (
        <FilterMenu
          x={menu.x}
          y={menu.y}
          column={menu.column}
          op={menu.op}
          filter={filters[menu.column]}
          sorted={sort?.column === menu.column ? sort.dir : null}
          filterDraft={filterDraft}
          onFilterDraftChange={(value) => dispatchColumns({ type: 'draftType', value })}
          onApplyFilter={(op) => applyFilterDraft(menu.column, op)}
          onSort={(dir) => toggleSort(menu.column, dir)}
          onClearSort={() => {
            dispatchColumns({ type: 'sortClear' });
            dispatchColumns({ type: 'menuClose' });
          }}
          onPickFilter={(op) => pickFilter(menu.column, op)}
          onClearFilter={() => {
            setColumnFilter(menu.column, null);
            dispatchColumns({ type: 'menuClose' });
          }}
          onClose={() => dispatchColumns({ type: 'menuClose' })}
        />
      )}

      {counts.total > 0 && (
        <div className="flex items-center gap-2 px-3 py-1 bg-warning/12 border-t border-warning/45 text-2xs shrink-0">
          <span className="text-ink whitespace-nowrap">{pendingLabel}未应用</span>
          {planError ? (
            <span className="text-danger truncate" title={planError}>
              {planError}
            </span>
          ) : (
            <span className="text-muted">{statements.length} 条语句待执行</span>
          )}
          <div className="ml-auto flex items-center gap-1">
            <button
              className="px-2 py-0.5 rounded text-2xs text-secondary hover:text-ink hover:bg-raised disabled:opacity-40 disabled:hover:bg-transparent"
              onClick={() => dispatchEditor({ type: 'undo' })}
              disabled={editor.undoStack.length === 0}
              title="撤销最近一次改动（Ctrl+Z）"
            >
              撤销
            </button>
            <button
              className="px-2 py-0.5 rounded text-2xs text-secondary hover:text-ink hover:bg-raised"
              onClick={() => dispatchEditor({ type: 'queueClear' })}
              title="丢弃全部改动，不写回数据库"
            >
              放弃
            </button>
            <button
              className="px-2 py-0.5 rounded text-2xs bg-accent hover:bg-accent-hover text-on-accent disabled:opacity-50 disabled:cursor-not-allowed"
              onClick={() => dispatchEditor({ type: 'reviewOpen' })}
              disabled={!!planError || statements.length === 0}
              title="先看清要执行的语句，再确认应用"
            >
              应用更改
            </button>
          </div>
        </div>
      )}

      {review && (
        <ReviewDialog
          targetName={targetName}
          pendingLabel={pendingLabel}
          statements={statements}
          counts={counts}
          applying={applying}
          applyError={applyError}
          onApply={applyNow}
          onClose={() => dispatchEditor({ type: 'reviewClose' })}
        />
      )}

      <div className="flex items-center gap-3 px-3 py-1 bg-panel border-t border-line text-2xs text-muted shrink-0">
        <span>
          {isFiltered ? `显示 ${view.length} / ${result.rowCount} 行` : `${result.rowCount} 行`}
          {result.truncated && (
            <span className="text-warning" title="结果达到行数上限，后面还有数据。调高设置里的行数上限可看到更多">
              {' '}· 已截断（还有更多行）
            </span>
          )}
          {counts.inserts > 0 && <span className="text-success"> + {counts.inserts} 新增</span>}
          {counts.deletes > 0 && <span className="text-danger"> − {counts.deletes} 删除</span>}
        </span>
        {result.affectedRows > 0 && <span>影响 {result.affectedRows} 行</span>}
        <span>{result.executionTime.toFixed(3)}s</span>
        {body.length > 0 &&
          (editSource ? (
            <span title={`改动会写回 ${targetName}`}>
              可编辑 · 双击改单元格，工具条可新增 / 复制 / 删除行
            </span>
          ) : onCellDoubleClick ? (
            <span title="改动立即写回 Redis，没有审查队列">可编辑 · 双击改值，改动立即生效</span>
          ) : (
            <span title="只有 select * 取自单个表的结果能改回数据库">只读</span>
          ))}
        {primaryRow !== null && view.includes(primaryRow) && (
          <span className="ml-auto truncate">
            {selected.length > 1 && `已选 ${selected.length} 行 · `}第 {view.indexOf(primaryRow) + 1} 行 ·{' '}
            {columns.map((c, i) => `${c.name}=${cellText(rows[primaryRow][i]) || 'NULL'}`).join('  ')}
          </span>
        )}
      </div>

      {largeValue && (
        <div
          className="fixed inset-0 z-[70] bg-scrim/50 flex items-center justify-center px-6"
          onClick={() => setLargeValue(null)}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label={largeValue.title}
            className="w-full max-w-2xl max-h-[80vh] bg-panel border border-line-strong rounded-lg shadow-xl flex flex-col"
            onClick={e => e.stopPropagation()}
          >
            <div className="flex items-center justify-between px-4 py-2 border-b border-line">
              <h2 className="text-sm font-semibold truncate">{largeValue.title}</h2>
              <div className="flex items-center gap-2">
                <button
                  className="px-2 py-0.5 rounded text-2xs border border-line text-secondary hover:text-ink hover:bg-raised"
                  onClick={() => {
                    void copyText(largeValue.text).then(ok =>
                      ok ? toast.success('已复制完整值') : toast.error('复制失败'),
                    );
                  }}
                >
                  复制
                </button>
                <button
                  className="text-secondary hover:text-ink"
                  aria-label="关闭"
                  onClick={() => setLargeValue(null)}
                >
                  <FiX size={16} />
                </button>
              </div>
            </div>
            <textarea
              readOnly
              aria-label="完整值"
              value={largeValue.text}
              className="flex-1 min-h-[40vh] m-3 bg-canvas border border-line rounded p-2 font-mono text-xs text-ink focus:outline-none"
            />
            <div className="px-4 pb-3 text-2xs text-muted">
              {largeValue.text.length.toLocaleString()} 个字符 · 只读，改动请在网格里编辑
            </div>
          </div>
        </div>
      )}
      {saveToTableDialog}
    </div>
  );
};

export default DataGrid;
