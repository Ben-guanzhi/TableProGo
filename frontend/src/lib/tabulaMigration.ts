import { post } from '../api.ts';

// API for migrating from db-dev (Tabula). Mirrors the Go types in
// TableProGo/tabula_import.go and internal/connimport/tabula.go.

export interface TabulaProfile {
  dir: string;
  exists: boolean;
  connections: number;
  canRead: string[] | null;
  leftBehind: string[] | null;
}

export interface TabulaRow {
  name: string;
  engine: string;
  host: string;
  port: number;
  database: string;
  user: string;
  ssl?: string;
  source: string;
}

export interface TabulaSkip {
  where: string;
  reason: string;
}

export interface TabulaMigrationReport {
  profile: TabulaProfile;
  rows: TabulaRow[] | null;
  skipped: TabulaSkip[] | null;
  notes: string[] | null;
  connections: number;
  favorites: number;
}

export async function TabulaMigrationStatus(): Promise<TabulaProfile> {
  return post('/api/connections/tabula-migration/status');
}

export async function MigrateFromTabula(req: { dir: string; apply: boolean }): Promise<TabulaMigrationReport> {
  return post('/api/connections/tabula-migration', req);
}
