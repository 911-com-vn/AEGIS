import type { Locale } from '~/i18n/messages';

export interface FlagCatalogEntry {
  flag: string;
  group: 'admin' | 'approval' | 'profile' | 'tools' | 'git' | 'delegation' | 'limits';
  label: Record<Locale, string>;
  highRisk?: boolean;
}

export const FLAG_CATALOG: FlagCatalogEntry[] = [
  {
    flag: 'agent.admin.console',
    group: 'admin',
    highRisk: true,
    label: {
      en: 'Admin Console access (all workspaces)',
      vi: 'Quyền truy cập Admin Console (mọi workspace)',
    },
  },
  {
    flag: 'agent.approve.write.shared',
    group: 'approval',
    highRisk: true,
    label: {
      en: 'Approve write.shared / egress actions',
      vi: 'Duyệt thao tác write.shared / egress',
    },
  },
  {
    flag: 'agent.approve.destructive',
    group: 'approval',
    highRisk: true,
    label: {
      en: 'Approve destructive actions',
      vi: 'Duyệt thao tác destructive',
    },
  },
  {
    flag: 'agent.profile.business_ops',
    group: 'profile',
    label: { en: 'Business Ops profile', vi: 'Dùng phân hệ Business Ops' },
  },
  {
    flag: 'agent.profile.software_engineering',
    group: 'profile',
    label: { en: 'SDLC Factory profile', vi: 'Dùng phân hệ SDLC Factory' },
  },
  {
    flag: 'agent.tools.db_query_readonly',
    group: 'tools',
    label: { en: 'Read-only DB query tool', vi: 'Truy vấn DB chỉ đọc' },
  },
  {
    flag: 'agent.tools.run_python_sandbox',
    group: 'tools',
    label: { en: 'Python sandbox tool', vi: 'Chạy Python trong sandbox' },
  },
  {
    flag: 'agent.tools.code_write',
    group: 'tools',
    label: { en: 'Write code in worktree', vi: 'Ghi code trong worktree' },
  },
  {
    flag: 'agent.git.worktree_create',
    group: 'git',
    label: { en: 'Create git worktree', vi: 'Tạo git worktree' },
  },
  {
    flag: 'agent.git.pr_create_draft',
    group: 'git',
    label: { en: 'Create draft pull requests', vi: 'Tạo draft PR' },
  },
  {
    flag: 'agent.git.pr_merge_production',
    group: 'git',
    highRisk: true,
    label: { en: 'Merge production PR', vi: 'Merge PR production' },
  },
  {
    flag: 'agent.delegate.create_token',
    group: 'delegation',
    highRisk: true,
    label: { en: 'Issue capability tokens', vi: 'Cấp capability token' },
  },
  {
    flag: 'agent.concurrency.max_active_tasks',
    group: 'limits',
    label: { en: 'Concurrency limit flag', vi: 'Giới hạn số task đồng thời' },
  },
  {
    flag: 'agent.budget.max_usd_per_task',
    group: 'limits',
    label: { en: 'Per-task USD budget limit flag', vi: 'Trần chi phí USD mỗi task' },
  },
];

const FLAG_MAP = new Map(FLAG_CATALOG.map((e) => [e.flag, e]));

export function describeFlag(flag: string, locale: Locale): string | null {
  return FLAG_MAP.get(flag)?.label[locale] ?? null;
}

export function isHighRiskFlag(flag: string): boolean {
  return Boolean(FLAG_MAP.get(flag)?.highRisk);
}

/**
 * Warns when an admin enters the legacy underscore flag name from spec §4.1
 * (`agent.approve.write_shared`) instead of the canonical runtime flag
 * (`agent.approve.write.shared`).
 */
export function getFlagWarning(rawFlag: string, locale: Locale): string | null {
  const flag = rawFlag.trim();
  if (flag === 'agent.approve.write_shared') {
    return locale === 'vi'
      ? 'Tên chuẩn trong runtime là "agent.approve.write.shared" (dấu chấm, không phải dấu gạch dưới).'
      : 'Canonical runtime flag is "agent.approve.write.shared" (dot, not underscore).';
  }
  return null;
}
