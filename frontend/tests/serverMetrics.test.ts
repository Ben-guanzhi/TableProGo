import assert from 'node:assert/strict';
import { test } from 'node:test';

// The metrics panel's two pure pieces and its request shape: how the board is
// grouped, how a value that is really an error is told apart from a figure,
// and that the board asks for one connection by id.

const calls: { path: string; body: unknown }[] = [];
(globalThis as any).window = { __API_PORT__: '1', __API_TOKEN__: 't' };
(globalThis as any).fetch = async (url: string, init: { body?: string }) => {
  calls.push({ path: url, body: init.body ? JSON.parse(init.body) : undefined });
  return {
    ok: true,
    status: 200,
    json: async () => [{ group: '会话', name: '当前连接数', value: '3' }],
  };
};

const { ServerMetrics, groupMetrics, looksLikeError } = await import('../src/lib/serverMetrics.ts');

test('the board asks for one connection by id', async () => {
  calls.length = 0;
  const board = await ServerMetrics('c9');
  assert.equal(board[0].value, '3');
  assert.match(calls[0].path, /\/api\/server-metrics$/);
  assert.deepEqual(calls[0].body, { connId: 'c9' });
});

test('metrics are grouped in first-seen order and keep their order inside a group', () => {
  const grouped = groupMetrics([
    { group: '会话', name: 'a', value: '1' },
    { group: '版本', name: 'v', value: '16' },
    { group: '会话', name: 'b', value: '2' },
  ]);
  assert.deepEqual(grouped.map(g => g[0]), ['会话', '版本']);
  assert.deepEqual(grouped[0][1].map(m => m.name), ['a', 'b']);
  assert.deepEqual(groupMetrics([]), []);
});

test('a value that is an error message is recognised whatever the engine', () => {
  const errors = [
    "SELECT command denied to user 'ro'@'%' for table 'PROCESSLIST'",
    'ORA-00942: table or view does not exist',
    'permission denied for relation pg_stat_database',
    'Error Code: 229',
  ];
  for (const err of errors) assert.equal(looksLikeError(err), true, err);
  const figures = [
    '8.4.13',
    '98.73',
    'PostgreSQL 16.15 on x86_64-pc-linux-musl, compiled by gcc (Alpine 15.2.0) 15.2.0, 64-bit',
    'Microsoft SQL Server 2022 (RTM-CU27-GDR) (KB5126934) - 16.0.',
    '0',
    'SQLite 文件级锁, 单写多读',
  ];
  for (const figure of figures) assert.equal(looksLikeError(figure), false, figure);
});
