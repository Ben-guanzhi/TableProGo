import assert from 'node:assert/strict';
import { test } from 'node:test';

const calls: { path: string; body: any }[] = [];
(globalThis as any).window = { __API_PORT__: '1', __API_TOKEN__: 't' };
(globalThis as any).fetch = async (url: string, init: { body?: string }) => {
  calls.push({ path: url, body: init.body ? JSON.parse(init.body) : undefined });
  return { ok: true, status: 200, json: async () => next };
};
let next: unknown = [];

const api = await import('../src/lib/sqlBoards.ts');

test('every call reaches the same entrypoint with its action and arguments', async () => {
  next = [JSON.stringify({ id: 'b1', name: 'daily', cards: [] })];
  const boards = await api.listBoards();
  assert.deepEqual(boards[0].name, 'daily');
  assert.deepEqual(calls[0].body, { entrypoint: 'sql-boards', action: 'list', args: {} });

  next = [{ cardId: 'c', title: 't', ok: true, error: '', points: [] }];
  await api.runBoard('b1', 'conn-1');
  assert.deepEqual(calls[1].body, { entrypoint: 'sql-boards', action: 'run', args: { id: 'b1', connId: 'conn-1' } });

  await api.deleteBoard('b1');
  assert.deepEqual(calls[2].body.args, { id: 'b1' });
});

test('a board round-trips as JSON inside the grid cell', async () => {
  calls.length = 0;
  next = [JSON.stringify({ id: 'x', name: 'n', cards: [{ id: 'k', title: 'c', sql: 'SELECT 1' }] })];
  const board = await api.saveBoard({ name: 'n', cards: [{ title: 'c', sql: 'SELECT 1' }] });
  assert.equal(board.id, 'x');
  assert.deepEqual(calls[0].body.args.board, { name: 'n', cards: [{ title: 'c', sql: 'SELECT 1' }] });
});

test('bars are relative to the largest figure of their card', () => {
  assert.equal(api.barWidth(50, 200), 25);
  assert.equal(api.barWidth(200, 200), 100);
  assert.equal(api.barWidth(1, 200), 2); // a sliver, never nothing
  assert.equal(api.barWidth(5, 0), 0);
  assert.equal(api.barWidth(-3, 10), 0);
  assert.equal(api.maxOf([{ label: 'a', value: 3 }, { label: 'b', value: 9 }, { label: 'c', value: NaN }]), 9);
  assert.equal(api.maxOf([]), 0);
});

test('figures are written the way a person reads them', () => {
  assert.equal(api.fmt(42), '42');
  assert.equal(api.fmt(98.734999), '98.73');
  assert.equal(api.fmt(1e21), '1e+21'); // beyond precision: shown as is, not rounded to a lie
});

test('a new card starts empty, on the connection the board runs with', () => {
  const card = api.newCard('conn-1');
  assert.equal(card.connId, 'conn-1');
  assert.equal(card.sql, '');
  assert.equal(api.newCard('').connId, undefined);
});
