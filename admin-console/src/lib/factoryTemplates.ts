import type { FactoryFileInput, ValidateWorkerImportInput } from '~/api/factories';

export type StarterPreset = 'standard' | 'minimal';

export const FACTORY_ALIAS_REGEX = /^[a-z0-9][a-z0-9_-]{1,47}$/;

const STANDARD_FACTORY_YAML = `schemaVersion: "0.2.0"
name: Starter Software Factory
description: Open Factory Spec v0.2.0 starter factory with AEGIS governance.
codeForges:
  - github
repositories:
  - owner: acme
    name: demo-app
integrations:
  - type: slack
workerDefaults:
  model: claude-sonnet-4-6
  runner: linux
scorerDefaults:
  model: claude-sonnet-4-6
x-aegis:
  engine: claude
  profile: readonly
  taskClass: backend
  complexity: medium
  reasoningLevel: medium
  budget:
    maxUsdPerTask: 10.0
    maxRunsPerTask: 50
    maxDepth: 2
  scorerBudget:
    maxUsdPerTask: 2.0
  selfImprovement:
    mode: console_proposal
    failedRunThreshold: 3
    reviewerType: admins
    budgetUSD: 5.0
blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: foreman
      prompt:
        file: stages/spec.md
      to: implement
    implement:
      worker: impl
      prompt:
        file: stages/implement.md
      to: review
    review:
      worker: reviewer
      prompt:
        file: stages/review.md
      to: end
      gates:
        human-signoff:
          prompt: Xác nhận phê duyệt thay đổi trước khi hoàn tất.
          outputs: approved, changes_requested`;

const MINIMAL_FACTORY_YAML = `schemaVersion: "0.2.0"
name: Minimal Software Factory
description: Minimal Open Factory Spec v0.2.0 starter factory.
repositories:
  - owner: acme
    name: demo-app
workerDefaults: {}`;

const FOREMAN_WORKER_MD = `---
workerRole: foreman
description: Điều phối quy trình blueprint, phân công worker và tóm tắt kết quả cho người duyệt.
runner: linux
model: claude-sonnet-4-6
---

Bạn là foreman điều phối Software Factory. Hãy phân tích yêu cầu, chuyển tiếp đúng stage và tóm tắt rõ ràng cho người vận hành.`;

const MINIMAL_FOREMAN_WORKER_MD = `---
workerRole: foreman
description: Điều phối quy trình của nhà máy tối giản.
---

Bạn là foreman điều phối Software Factory. Hãy phân tích yêu cầu và tóm tắt kết quả rõ ràng cho người vận hành.`;

const IMPL_WORKER_MD = `---
workerRole: implement
description: Thực thi thay đổi mã nguồn và chạy kiểm thử.
runner: linux
model: claude-sonnet-4-6
---

Bạn là implementation worker. Thực hiện thay đổi chính xác, chạy kiểm thử và báo cáo kết quả.`;

const REVIEWER_WORKER_MD = `---
workerRole: review
description: Đánh giá thay đổi theo tiêu chí kỹ thuật và báo cáo rủi ro.
runner: linux
model: claude-sonnet-4-6
---

Bạn là review worker. Kiểm tra thay đổi so với đặc tả và ghi nhận các điểm cần lưu ý.`;

const STAGE_SPEC_MD = `# Giai đoạn Đặc tả (Spec)

Phân tích yêu cầu đầu vào, liệt kê tiêu chí nghiệm thu và các tệp liên quan trước khi chuyển sang bước triển khai.`;

const STAGE_IMPLEMENT_MD = `# Giai đoạn Triển khai (Implement)

Thực hiện thay đổi mã nguồn theo đặc tả, chạy kiểm thử liên quan và ghi lại kết quả thực thi.`;

const STAGE_REVIEW_MD = `# Giai đoạn Rà soát (Review)

Kiểm tra tính đúng đắn, độ phủ kiểm thử, rủi ro bảo mật và tóm tắt khuyến nghị cho cổng phê duyệt.`;

const RUNNER_LINUX_YAML = `description: Linux container runner mặc định.
instanceShape:
  vcpus: 2
  memoryGb: 4
platform:
  os: linux
  linux:
    dockerImage: ghcr.io/acme/demo-runner:1.4.0`;

const SCORER_QUALITY_MD = `---
name: Code Quality
description: Đánh giá chất lượng mã nguồn và mức độ kiểm thử.
workers:
  - impl
  - reviewer
labels:
  - value: excellent
    score: 0.95
    description: Chính xác, có kiểm thử đầy đủ.
  - value: acceptable
    score: 0.6
    description: Hoạt động nhưng thiếu kiểm thử/tài liệu.
  - value: poor
    score: 0.1
    description: Lỗi hoặc chưa kiểm thử.
passingScore: 0.6
samplingRate: 50
x-aegis:
  budget:
    maxUsdPerTask: 2.0
  selfImprovement: true
---

## Rubric

Chấm \`excellent\` khi thay đổi đúng yêu cầu và có test; \`acceptable\` khi chạy được nhưng thiếu test; \`poor\` khi lỗi hoặc không an toàn.`;

const BENCHMARK_SUITE_YAML = `name: Regression Suite
description: Bộ kiểm chuẩn hồi quy mẫu cho worker triển khai.
worker: impl
correctnessScorer:
  runner: linux
  model: claude-sonnet-4-6
configurations:
  - name: baseline
    workers:
      - worker: impl
        model: claude-sonnet-4-6
tasks:
  - smoke-check`;

const BENCHMARK_TASK_YAML = `title: Kiểm tra khởi động nhanh
prompt: Xác minh cấu trúc dự án và chạy bộ kiểm thử smoke test.
successCriteria: Toàn bộ kiểm thử smoke test đạt yêu cầu mà không có lỗi hồi quy.
tags:
  - smoke
startingRepoRefs:
  - github.com:acme/demo-app@1111111111111111111111111111111111111111`;

const AUTOMATION_NIGHTLY_MD = `---
displayName: Phân loại hằng đêm
enabled: true
worker: foreman
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: nightly
      cron: "0 3 * * *"
---

Phân loại các pull request mới mở và tóm tắt danh sách công việc cần người vận hành xem xét.`;

const SELF_IMPROVEMENT_AGENT_MD = `---
x-aegis:
  engine: claude
  model: claude-sonnet-4-6
  profile: readonly
  budget:
    maxUsdPerTask: 5.0
---

## Self improvement agent

Tổng hợp các lượt chạy thất bại lặp lại và đề xuất bản vá cải tiến nhỏ, dễ kiểm duyệt cho định nghĩa nhà máy.`;

export const STARTER_STANDARD_FILES: FactoryFileInput[] = [
  { path: 'factory.yaml', content: STANDARD_FACTORY_YAML },
  { path: 'workers/foreman/worker.md', content: FOREMAN_WORKER_MD },
  { path: 'workers/impl/worker.md', content: IMPL_WORKER_MD },
  { path: 'workers/reviewer/worker.md', content: REVIEWER_WORKER_MD },
  { path: 'stages/spec.md', content: STAGE_SPEC_MD },
  { path: 'stages/implement.md', content: STAGE_IMPLEMENT_MD },
  { path: 'stages/review.md', content: STAGE_REVIEW_MD },
  { path: 'runners/linux.yaml', content: RUNNER_LINUX_YAML },
  { path: 'scorers/quality/scorer.md', content: SCORER_QUALITY_MD },
  { path: 'benchmarks/regression/suite.yaml', content: BENCHMARK_SUITE_YAML },
  { path: 'benchmarks/regression/tasks/smoke-check.yaml', content: BENCHMARK_TASK_YAML },
  { path: 'automations/nightly/automation.md', content: AUTOMATION_NIGHTLY_MD },
  { path: 'self-improvement/agent.md', content: SELF_IMPROVEMENT_AGENT_MD },
];

export const STARTER_MINIMAL_FILES: FactoryFileInput[] = [
  { path: 'factory.yaml', content: MINIMAL_FACTORY_YAML },
  { path: 'workers/foreman/worker.md', content: MINIMAL_FOREMAN_WORKER_MD },
];

export const DEFAULT_WORKER_IMPORT_SPEC: ValidateWorkerImportInput = {
  source_path: 'workers/impl/worker.md',
  fields: ['name', 'workerRole', 'engine', 'model', 'profile'],
};

function formatYamlScalar(raw: string | undefined, fallback: string): string {
  const cleaned = (raw ?? '').replace(/[\r\n]+/g, ' ').trim() || fallback;
  if (/^[A-Za-z0-9][A-Za-z0-9 ._-]*$/.test(cleaned)) {
    return cleaned;
  }
  return JSON.stringify(cleaned);
}

export function slugifyFactoryAlias(name: string): string {
  const ascii = name
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .replace(/[đĐ]/g, 'd')
    .toLowerCase();

  let slug = ascii
    .replace(/[^a-z0-9_-]+/g, '-')
    .replace(/^[-_]+|[-_]+$/g, '')
    .replace(/-{2,}/g, '-');

  if (!slug || !/^[a-z0-9]/.test(slug)) {
    slug = `factory-${slug}`.replace(/[-_]+$/g, '');
  }

  if (slug.length > 48) {
    slug = slug.slice(0, 48).replace(/[-_]+$/g, '');
  }

  if (slug.length < 2) {
    slug = `${slug || 'f'}-factory`.slice(0, 48);
  }

  return slug;
}

function sanitizeRepoSegment(raw: string | undefined, fallback: string): string {
  const cleaned = (raw ?? '')
    .trim()
    .replace(/[^A-Za-z0-9_.-]+/g, '-')
    .replace(/^-+|-+$/g, '');
  return cleaned || fallback;
}

export function buildStarterFiles(
  preset: StarterPreset,
  factoryName: string,
  repoOwner = 'acme',
  repoName = 'demo-app',
): FactoryFileInput[] {
  const base = preset === 'minimal' ? STARTER_MINIMAL_FILES : STARTER_STANDARD_FILES;
  const safeName = formatYamlScalar(
    factoryName,
    preset === 'minimal' ? 'Minimal Software Factory' : 'Starter Software Factory',
  );
  const owner = sanitizeRepoSegment(repoOwner, 'acme');
  const repo = sanitizeRepoSegment(repoName, 'demo-app');

  return base.map((file) => {
    if (file.path === 'factory.yaml') {
      const updated = file.content
        .replace(/^name:\s.*$/m, `name: ${safeName}`)
        .replace(/^(\s*-\s*owner:\s*)acme$/m, `$1${owner}`)
        .replace(/^(\s*name:\s*)demo-app$/m, `$1${repo}`);
      return { path: file.path, content: updated };
    }
    if (file.path === 'benchmarks/regression/tasks/smoke-check.yaml') {
      const updated = file.content.replace(
        'github.com:acme/demo-app@',
        `github.com:${owner}/${repo}@`,
      );
      return { path: file.path, content: updated };
    }
    return { path: file.path, content: file.content };
  });
}
