import assert from 'node:assert/strict';
import { test } from 'node:test';

// The db-dev migration dialog talks to the backend over the loopback API. The
// request shapes are what can drift silently: the Go handlers decode a typed
// body, so a renamed field is a feature that stops without any error at build
// time.

const calls: { path: string; body: unknown }[] = [];
let nextResponse: unknown = {};

(globalThis as any).window = {
  __API_PORT__: '1',
  __API_TOKEN__: 't',
};
(globalThis as any).fetch = async (url: string, init: { body?: string }) => {
  calls.push({ path: url, body: init.body ? JSON.parse(init.body) : undefined });
  return {
    ok: true,
    status: 200,
    json: async () => nextResponse,
  };
};

const { MigrateFromTabula, TabulaMigrationStatus } = await import('../src/lib/tabulaMigration.ts');

test('status reads the default profile location without a body field', async () => {
  calls.length = 0;
  nextResponse = { dir: 'C:/Users/me/.tabula', exists: true, connections: 4, canRead: ['a'], leftBehind: null };
  const profile = await TabulaMigrationStatus();
  assert.equal(profile.connections, 4);
  assert.equal(calls.length, 1);
  assert.match(calls[0].path, /\/api\/connections\/tabula-migration\/status$/);
});

test('a preview sends apply=false and keeps the directory the user typed', async () => {
  calls.length = 0;
  nextResponse = { profile: {}, rows: [], skipped: [], notes: [], connections: 0, favorites: 0 };
  await MigrateFromTabula({ dir: ' D:/old-profile ', apply: false });
  assert.equal(calls.length, 1);
  assert.match(calls[0].path, /\/api\/connections\/tabula-migration$/);
  assert.deepEqual(calls[0].body, { dir: ' D:/old-profile ', apply: false });
});

test('apply is sent as true only when the user chose to migrate', async () => {
  calls.length = 0;
  nextResponse = { profile: {}, rows: [{ name: 'shop' }], skipped: [], notes: [], connections: 1, favorites: 2 };
  const report = await MigrateFromTabula({ dir: 'D:/old', apply: true });
  assert.equal((calls[0].body as { apply: boolean }).apply, true);
  assert.equal(report.favorites, 2);
});
