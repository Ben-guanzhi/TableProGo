// 内置扩展（ADR-001 / P2）：随 TableProGo 一起打包的功能单元。默认启用、可禁用、可卸载。
//
// 这一层只有两件事：和后端的四个接口说话，以及把"当前状态下允许做什么"定下来。
// 后端的状态机是唯一事实来源——这里不允许的动作，按钮不渲染；这里允许而后端拒绝的，
// 把后端的理由原样给用户，不自己编一个。

export type ExtensionState = 'installed' | 'enabled' | 'disabled';

export type ExtensionAction = 'enable' | 'disable' | 'uninstall';

export interface BuiltinExtension {
  id: string;
  name: string;
  version: string;
  state: ExtensionState;
  runtime: string;
  entrypoints: string[];
  permissions: string[];
  /** 声明了但未安装的软依赖：依赖它的入口点会被降级。 */
  unsatisfied: string[];
  /** 正在使用该扩展的调用数；大于 0 时卸载会被拒绝。 */
  references: number;
}

/** 状态机 absent → installed → enabled ⇄ disabled 允许的迁移，与 host-sdk/extension 一致。 */
const ACTIONS: Record<ExtensionState, ExtensionAction[]> = {
  installed: ['enable', 'uninstall'],
  enabled: ['disable', 'uninstall'],
  disabled: ['enable', 'uninstall'],
};

/** 某个状态下可以做的操作。未知状态什么都不允许：宁可少一个按钮，也不发一个注定被拒的请求。 */
export function allowedActions(state: string): ExtensionAction[] {
  return ACTIONS[state as ExtensionState] ?? [];
}

export const STATE_LABEL: Record<ExtensionState, string> = {
  installed: '已安装（未启用）',
  enabled: '已启用',
  disabled: '已禁用',
};

export function stateLabel(state: string): string {
  return STATE_LABEL[state as ExtensionState] ?? state;
}

/** 后端把未声明的权限一律写成 "net:db" 这样的能力名；这里只负责显示，不做取舍。 */
export function permissionText(permission: string): string {
  const KNOWN: Record<string, string> = {
    'net:db': '连接数据库',
    'net:mcp': '访问 MCP 服务',
    'net:general': '访问网络',
    'fs:read-config': '读取配置',
    'fs:write-data': '写入数据',
    'process:spawn': '启动进程',
    'env:read': '读取环境变量',
    'ui:clipboard': '访问剪贴板',
    'ui:notify': '发送通知',
  };
  return KNOWN[permission] ?? permission;
}

export function entrypointText(id: string): string {
  const KNOWN: Record<string, string> = {
    'sql-format': 'SQL 格式化',
    'ddl-template': '新建表模板',
    'trigger-reader': '触发器读取',
    exporter: '导出',
    explain: '执行计划',
    'schema-compare': '结构对比',
  };
  return KNOWN[id] ?? id;
}

/** 把后端的拒绝理由翻成用户能据以行动的一句话。 */
export function actionError(action: ExtensionAction, err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  if (raw.includes('in-flight') || raw.includes('active connections')) {
    return action === 'uninstall'
      ? '有正在进行的操作或打开的连接，暂时无法卸载。请先关闭相关标签页再试。'
      : raw;
  }
  if (raw.includes('invalid lifecycle transition')) {
    return '扩展的状态已经变化，请刷新后重试。';
  }
  if (raw.includes('not found')) {
    return '这个扩展已经不存在了，请刷新列表。';
  }
  return raw;
}

/** 走 api.ts 的 get：带认证头与同源凭据，和其它接口一致。 */
export async function ListBuiltinExtensions(): Promise<BuiltinExtension[]> {
  const api = await import("../api.ts");
  return api.ListBuiltinExtensions() as Promise<BuiltinExtension[]>;
}

async function act(path: string, id: string): Promise<unknown> {
  const api = await import("../api.ts");
  return api.post(path, { id });
}

export const enableExtension = (id: string) => act("/api/extensions/enable", id);
export const disableExtension = (id: string) => act("/api/extensions/disable", id);
export const uninstallExtension = (id: string) => act("/api/extensions/uninstall", id);
