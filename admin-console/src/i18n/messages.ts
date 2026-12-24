// admin-console/src/i18n/messages.ts — F17-Δ17 #240:
// Minimal en/vi message catalog skeleton modeled on OpenBot packages/i18n.

export type Locale = 'en' | 'vi';

export const MESSAGES: Record<Locale, Record<string, string>> = {
  en: {
    'nav.approvals': 'Approvals',
    'nav.runs': 'Runs',
    'nav.factories': 'Factories',
    'nav.principals': 'Principals',
    'nav.workspaces': 'Workspaces',
    'nav.nodes': 'Nodes',
    'nav.audit': 'Audit',
    'nav.system': 'System',
    'status.connected': 'Gateway connected',
    'status.disconnected': 'Disconnected',
    'status.no_attention': 'No pending attention',
  },
  vi: {
    'nav.approvals': 'Phê duyệt',
    'nav.runs': 'Lượt chạy',
    'nav.factories': 'Nhà máy',
    'nav.principals': 'Định danh',
    'nav.workspaces': 'Không gian làm việc',
    'nav.nodes': 'Node',
    'nav.audit': 'Nhật ký kiểm toán',
    'nav.system': 'Hệ thống',
    'status.connected': 'Đã kết nối Gateway',
    'status.disconnected': 'Mất kết nối',
    'status.no_attention': 'Không có mục chờ xử lý',
  },
};

export function t(locale: Locale, key: string): string {
  return MESSAGES[locale]?.[key] ?? MESSAGES.en[key] ?? key;
}
