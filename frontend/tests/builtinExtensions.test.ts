import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  actionError,
  allowedActions,
  entrypointText,
  permissionText,
  stateLabel,
} from '../src/lib/builtinExtensions.ts';

// 按钮集合必须和后端状态机的迁移表一致（host-sdk/extension/state.go）：
// 这里多一个，用户就会点到一个必被拒绝的操作；少一个，功能就关不掉。
test('每个状态只渲染状态机允许的操作', () => {
  assert.deepEqual(allowedActions('installed'), ['enable', 'uninstall']);
  assert.deepEqual(allowedActions('enabled'), ['disable', 'uninstall']);
  assert.deepEqual(allowedActions('disabled'), ['enable', 'uninstall']);
});

test('未知状态什么都不允许', () => {
  for (const unknown of ['', 'absent', 'bogus', undefined, null]) {
    assert.deepEqual(allowedActions(unknown as string), [], `${String(unknown)} 不该有任何操作`);
  }
});

test('状态有中文标签，未知状态原样显示', () => {
  assert.equal(stateLabel('enabled'), '已启用');
  assert.equal(stateLabel('disabled'), '已禁用');
  assert.equal(stateLabel('installed'), '已安装（未启用）');
  assert.equal(stateLabel('weird'), 'weird');
});

// 词表与 workspace-spec 的 manifest 权限枚举一一对应：schema 加了权限而这里没有，
// 用户看到的就是原始代码而不是说明——下面的断言会把这种漂移抓出来。
test('权限词表的每一项都有说明', () => {
  const vocabulary = [
    'net:db', 'net:mcp', 'net:general', 'fs:read-config', 'fs:write-data',
    'process:spawn', 'env:read', 'ui:clipboard', 'ui:notify',
  ];
  for (const p of vocabulary) {
    assert.notEqual(permissionText(p), p, `${p} 缺少说明`);
  }
  assert.equal(permissionText('not:a:permission'), 'not:a:permission');
});

test('六个内置入口点都有说明', () => {
  for (const id of ['sql-format', 'ddl-template', 'trigger-reader', 'exporter', 'explain', 'schema-compare']) {
    assert.notEqual(entrypointText(id), id, `${id} 缺少说明`);
  }
});

test('后端的拒绝理由被翻成可以据以行动的话', () => {
  assert.match(
    actionError('uninstall', new Error('extension: component is still referenced: x has 2 in-flight call(s)')),
    /关闭相关标签页/,
  );
  assert.match(actionError('disable', new Error('extension: invalid lifecycle transition: disable x from installed')), /刷新/);
  assert.match(actionError('enable', new Error('extension: component not found')), /刷新列表/);
  assert.equal(actionError('enable', new Error('disk full')), 'disk full');
  assert.equal(actionError('enable', 'plain string'), 'plain string');
});
