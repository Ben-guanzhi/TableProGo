import { post } from '../api.ts';

// API of the server metrics board. Mirrors the Go types in
// TableProGo/servermetrics_api.go and extensions/servermetrics.

export interface ServerMetric {
  group: string;
  name: string;
  value: string;
}

export async function ServerMetrics(connId: string): Promise<ServerMetric[]> {
  return post('/api/server-metrics', { connId });
}

// groupMetrics orders the board by group, keeping the engine's own order
// inside a group.
export const groupMetrics = (metrics: ServerMetric[]): [string, ServerMetric[]][] => {
  const order: string[] = [];
  const byGroup = new Map<string, ServerMetric[]>();
  for (const m of metrics) {
    if (!byGroup.has(m.group)) {
      byGroup.set(m.group, []);
      order.push(m.group);
    }
    byGroup.get(m.group)!.push(m);
  }
  return order.map(g => [g, byGroup.get(g)!]);
};

// looksLikeError tells a value that is an error message from one that is a
// figure. A failed probe shows its reason as the value; the prefixes are the
// ones the drivers and the engines use.
export const looksLikeError = (value: string): boolean =>
  /denied|permission|not exist|does not exist|ORA-\d+|SQLSTATE|\berror\b/i.test(value);
