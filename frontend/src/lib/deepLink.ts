// tabula:// 深链的前端一半（P3，db-dev 的 applyDeepLink 并入）。
//
// 宿主把解析好的链接交给窗口：桌面端是 Wails 事件 tabula-url，冷启动时先入队，
// 页面挂载后从 /api/deeplink/pending 取走。链接的语法只在 tabscheme 扩展里，
// 这里只做“动作 → 界面操作”的翻译。
import type { Connection, TableInfo } from '../types';

// DeepLink 与 Go 侧的 deepLink 结构一致（deeplink.go）。
export interface DeepLink {
  action: string;
  conn: string;
  database?: string;
  table?: string;
  sql?: string;
  limit: number;
}

// 宿主事件名。冷启动队列用的是同一个动作集合。
export const DEEP_LINK_EVENT = 'tabula-url';

// isDeepLink 辨认一条宿主发来的数据：事件和队列都可能带上别的形状。
export function isDeepLink(v: unknown): v is DeepLink {
  if (!v || typeof v !== 'object') return false;
  const l = v as DeepLink;
  return typeof l.action === 'string' && typeof l.conn === 'string' &&
    (l.action === 'open' || l.action === 'query');
}

// findConnection 按 id 找已保存的连接。宿主只给 id，界面要知道它的名字和类型。
export function findConnection(connections: Connection[], id: string): Connection | undefined {
  return connections.find(c => c.id === id);
}

// findTable 在目录里按名字找一张表，大小写不敏感——链接的作者不一定记得
// 数据库里的确切大小写，而目录里的名字是权威的。
export function findTable(tables: TableInfo[], name: string): TableInfo | undefined {
  const want = name.toLowerCase();
  return tables.find(t => t.name.toLowerCase() === want);
}

// describeLink 是给用户的说法：一个链接来了，界面做了什么。
export function describeLink(link: DeepLink): string {
  if (link.action === 'open') {
    return link.table ? `已打开 ${link.table}` : '已打开连接';
  }
  return '已填入查询';
}

// normalize 把宿主发来的数据（事件对象或 JSON 字符串）变成链接；不是链接就
// 返回 null，由调用方忽略。
export function normalizeDeepLink(data: unknown): DeepLink | null {
  if (typeof data === 'string') {
    try {
      return normalizeDeepLink(JSON.parse(data));
    } catch {
      return null;
    }
  }
  return isDeepLink(data) ? data : null;
}
