import { test } from 'node:test';
import assert from 'node:assert/strict';
import { describeLink, findConnection, findTable, isDeepLink, normalizeDeepLink } from '../src/lib/deepLink.ts';

// 链接的语法在宿主（tabscheme 扩展）里，这里只验证界面这一半：认出链接、
// 找到它指的连接和表、并给出一句给用户的话。

test('isDeepLink accepts the two actions the host can send', () => {
  assert.equal(isDeepLink({ action: 'open', conn: 'c1', limit: 200 }), true);
  assert.equal(isDeepLink({ action: 'query', conn: 'c1', sql: 'SELECT 1', limit: 200 }), true);
  // 导入动作被宿主拒绝，界面也不接受。
  assert.equal(isDeepLink({ action: 'import', conn: 'c1', limit: 200 }), false);
  assert.equal(isDeepLink(null), false);
  assert.equal(isDeepLink({ action: 'open' }), false);
  assert.equal(isDeepLink('tabula://open?conn=c1'), false);
});

test('normalize reads an event payload or a JSON string', () => {
  const link = { action: 'open', conn: 'c1', table: 'orders', limit: 200 };
  assert.deepEqual(normalizeDeepLink(link), link);
  assert.deepEqual(normalizeDeepLink(JSON.stringify(link)), link);
  assert.equal(normalizeDeepLink('not json'), null);
  assert.equal(normalizeDeepLink(42), null);
});

test('a link names a saved connection and, optionally, a table', () => {
  const conns = [
    { id: 'c1', name: 'prod', type: 'postgresql' },
    { id: 'c2', name: 'local', type: 'sqlite' },
  ] as any[];
  assert.equal(findConnection(conns, 'c2')?.name, 'local');
  assert.equal(findConnection(conns, 'nope'), undefined);

  const tables = [
    { name: 'Orders', schema: 'public', type: 'table' },
    { name: 'users', schema: 'public', type: 'table' },
  ] as any[];
  assert.equal(findTable(tables, 'orders')?.name, 'Orders');
  assert.equal(findTable(tables, 'USERS')?.name, 'users');
  assert.equal(findTable(tables, 'missing'), undefined);
});

test('describeLink says what the window did', () => {
  assert.equal(describeLink({ action: 'open', conn: 'c1', limit: 200 }), '已打开连接');
  assert.equal(describeLink({ action: 'open', conn: 'c1', table: 'orders', limit: 200 }), '已打开 orders');
  assert.equal(describeLink({ action: 'query', conn: 'c1', sql: 'SELECT 1', limit: 200 }), '已填入查询');
});
