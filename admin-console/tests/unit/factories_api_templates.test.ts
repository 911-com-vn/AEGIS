import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, useAuthStore } from '~/api/client';
import {
  createWorkItem,
  fetchArtifactContent,
  fireAutomation,
  formatTenthsUsd,
  getActiveDefinitionId,
  launchBenchmarkRun,
  uploadArtifactMultipart,
  validateFactoryDefinition,
} from '~/api/factories';
import { getImprovement, type ImprovementDetailResponse } from '~/api/improvements';
import {
  buildStarterFiles,
  DEFAULT_WORKER_IMPORT_SPEC,
  FACTORY_ALIAS_REGEX,
  slugifyFactoryAlias,
  STARTER_MINIMAL_FILES,
  STARTER_STANDARD_FILES,
} from '~/lib/factoryTemplates';

describe('factories API helpers', () => {
  it('normalizes active definition id across list/detail DTO shapes', () => {
    expect(getActiveDefinitionId({ active: { id: 'fdef_1', definition_id: 'fdef_2' } })).toBe('fdef_1');
    expect(getActiveDefinitionId({ active: { definition_id: 'fdef_2' } })).toBe('fdef_2');
    expect(getActiveDefinitionId({ active: null })).toBeNull();
    expect(getActiveDefinitionId({})).toBeNull();
    expect(getActiveDefinitionId(null)).toBeNull();
  });

  it('formats tenths of cents as USD', () => {
    expect(formatTenthsUsd(1000)).toBe('$1.00');
    expect(formatTenthsUsd(1250)).toBe('$1.25');
    expect(formatTenthsUsd(5)).toBe('$0.005');
    expect(formatTenthsUsd(0)).toBe('$0.00');
    expect(formatTenthsUsd(-2500)).toBe('-$2.50');
    expect(formatTenthsUsd(null)).toBe('—');
    expect(formatTenthsUsd(undefined)).toBe('—');
  });
});

describe('factoryTemplates', () => {
  it('slugifyFactoryAlias handles Vietnamese diacritics, punctuation, empty, and long strings', () => {
    const cases = [
      'Nhà máy phần mềm Demo',
      'My Factory!! #1',
      'A',
      '___',
      '',
      'Very Long Factory Name That Definitely Exceeds Forty Eight Characters Limit In Regex',
    ];
    for (const input of cases) {
      const alias = slugifyFactoryAlias(input);
      expect(alias).toMatch(FACTORY_ALIAS_REGEX);
    }
    expect(slugifyFactoryAlias('Nhà máy phần mềm Demo')).toBe('nha-may-phan-mem-demo');
    expect(slugifyFactoryAlias('Định tuyến A1')).toBe('dinh-tuyen-a1');
  });

  it('provides valid STARTER_STANDARD_FILES and STARTER_MINIMAL_FILES', () => {
    const expectedPaths = [
      'factory.yaml',
      'workers/foreman/worker.md',
      'workers/impl/worker.md',
      'workers/reviewer/worker.md',
      'stages/spec.md',
      'stages/implement.md',
      'stages/review.md',
      'runners/linux.yaml',
      'scorers/quality/scorer.md',
      'benchmarks/regression/suite.yaml',
      'benchmarks/regression/tasks/smoke-check.yaml',
      'automations/nightly/automation.md',
      'self-improvement/agent.md',
    ];
    expect(STARTER_STANDARD_FILES.map((f) => f.path)).toEqual(expectedPaths);

    const factoryYaml = STARTER_STANDARD_FILES.find((f) => f.path === 'factory.yaml')?.content ?? '';
    expect(factoryYaml).toContain('schemaVersion: "0.2.0"');
    expect(factoryYaml).not.toMatch(/^\s*alias:/m);
    expect(factoryYaml).not.toMatch(/^\s*extends:/m);

    const foremanMd = STARTER_STANDARD_FILES.find((f) => f.path === 'workers/foreman/worker.md')?.content ?? '';
    expect(foremanMd).toContain('workerRole: foreman');

    const automationMd =
      STARTER_STANDARD_FILES.find((f) => f.path === 'automations/nightly/automation.md')?.content ?? '';
    expect(automationMd).toMatch(/^---\r?\n[\s\S]+\r?\n---\r?\n\r?\n\S+/);
    expect(automationMd).toContain('provider: schedule');
    expect(automationMd).toContain('cron: "0 3 * * *"');

    expect(STARTER_MINIMAL_FILES.map((f) => f.path)).toEqual([
      'factory.yaml',
      'workers/foreman/worker.md',
    ]);
    expect(STARTER_MINIMAL_FILES[0].content).toContain('schemaVersion: "0.2.0"');
    expect(STARTER_MINIMAL_FILES[1].content).toContain('workerRole: foreman');
  });

  it('buildStarterFiles customizes factory name and repository owner/name', () => {
    const files = buildStarterFiles('standard', 'Nhà máy: Alpha', 'my-org', 'my-repo');
    const factoryYaml = files.find((f) => f.path === 'factory.yaml')?.content ?? '';
    expect(factoryYaml).toContain('name: "Nhà máy: Alpha"');
    expect(factoryYaml).toContain('owner: my-org');
    expect(factoryYaml).toContain('name: my-repo');

    const taskYaml =
      files.find((f) => f.path === 'benchmarks/regression/tasks/smoke-check.yaml')?.content ?? '';
    expect(taskYaml).toContain('github.com:my-org/my-repo@1111111111111111111111111111111111111111');

    expect(DEFAULT_WORKER_IMPORT_SPEC.source_path).toBe('workers/impl/worker.md');
    expect(DEFAULT_WORKER_IMPORT_SPEC.fields).toContain('workerRole');
  });

  it('sanitizes repoOwner and repoName identically in factory.yaml and smoke-check.yaml', () => {
    const files = buildStarterFiles('standard', 'Line1\nLine2', 'owner: bad', 'repo\nbad');
    const factoryYaml = files.find((f) => f.path === 'factory.yaml')?.content ?? '';
    const taskYaml =
      files.find((f) => f.path === 'benchmarks/regression/tasks/smoke-check.yaml')?.content ?? '';

    expect(factoryYaml).toContain('name: Line1 Line2');
    const ownerMatch = /^\s*-\s*owner:\s*(.+)$/m.exec(factoryYaml);
    const repoMatch = /^ {4}name:\s*(.+)$/m.exec(factoryYaml);
    expect(ownerMatch?.[1]).toBe('owner-bad');
    expect(repoMatch?.[1]).toBe('repo-bad');
    expect(ownerMatch?.[1]).toMatch(/^[A-Za-z0-9_.-]+$/);
    expect(repoMatch?.[1]).toMatch(/^[A-Za-z0-9_.-]+$/);

    const refMatch = /github\.com:([^/]+)\/([^@]+)@([0-9a-fA-F]{40})/.exec(taskYaml);
    expect(refMatch?.[1]).toBe(ownerMatch?.[1]);
    expect(refMatch?.[2]).toBe(repoMatch?.[1]);
    expect(refMatch?.[0]).toMatch(
      /^[^\s/:@]+:[^\s/:@]+(\/[^\s/:@]+)+@[0-9a-fA-F]{40}$/,
    );
  });
});

describe('factories API fetch contracts', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    useAuthStore.setState({ token: 'tok_test_123', email: 'op@aegis.local' });
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    useAuthStore.setState({ token: null, email: null });
    vi.restoreAllMocks();
  });

  it('uploadArtifactMultipart sends FormData via raw fetch without setting Content-Type', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          artifact: {
            id: 'art_1',
            workspace_id: 'ws_default',
            factory_id: 'fac_1',
            kind: 'report',
            title: 'Test Report',
            created_by: 'op@aegis.local',
            created_at: '2026-12-25T00:00:00Z',
          },
        }),
        { status: 201, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    globalThis.fetch = fetchMock as typeof fetch;

    const fd = new FormData();
    fd.set('kind', 'report');
    fd.set('work_item_id', 'wi_1');
    fd.set('title', 'Test Report');
    fd.set('file', new Blob(['hello'], { type: 'text/plain' }), 'report.txt');

    const res = await uploadArtifactMultipart('fac_1', fd, 'idem-art-1');
    expect(res.artifact.id).toBe('art_1');

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/factories/fac_1/artifacts');
    expect(init.method).toBe('POST');
    expect(init.body).toBe(fd);

    const headers = init.headers as Headers;
    expect(headers.get('Authorization')).toBe('Bearer tok_test_123');
    expect(headers.get('Idempotency-Key')).toBe('idem-art-1');
    expect(headers.has('Content-Type')).toBe(false);
  });

  it('uploadArtifactMultipart throws ApiError on failure status', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ error: 'artifact.too_large' }), {
        status: 413,
        statusText: 'Payload Too Large',
      }),
    ) as typeof fetch;

    const fd = new FormData();
    await expect(uploadArtifactMultipart('fac_1', fd)).rejects.toBeInstanceOf(ApiError);
  });

  it('fetchArtifactContent handles text and binary streams without calling resp.json()', async () => {
    const textResp = new Response('# Plan Title\n\nBody', {
      status: 200,
      headers: {
        'Content-Type': 'text/markdown; charset=utf-8',
        'Content-Disposition': 'attachment; filename="plan.md"',
      },
    });
    textResp.json = vi.fn(() => Promise.reject(new Error('should not call json()')));
    globalThis.fetch = vi.fn().mockResolvedValue(textResp) as typeof fetch;

    const md = await fetchArtifactContent('art_text');
    expect(md.contentType).toContain('text/markdown');
    expect(md.filename).toBe('plan.md');
    expect(md.text).toBe('# Plan Title\n\nBody');
    expect(md.blob).toBeInstanceOf(Blob);
    expect(textResp.json).not.toHaveBeenCalled();

    const pngBytes = new Uint8Array([137, 80, 78, 71]);
    const binResp = new Response(pngBytes, {
      status: 200,
      headers: {
        'Content-Type': 'image/png',
        'Content-Disposition': "inline; filename*=UTF-8''shot%201.png",
      },
    });
    binResp.json = vi.fn(() => Promise.reject(new Error('should not call json()')));
    globalThis.fetch = vi.fn().mockResolvedValue(binResp) as typeof fetch;

    const img = await fetchArtifactContent('art_img');
    expect(img.contentType).toBe('image/png');
    expect(img.filename).toBe('shot 1.png');
    expect(img.text).toBeUndefined();
    expect(img.blob.size).toBe(4);
    expect(binResp.json).not.toHaveBeenCalled();
  });

  it('validateFactoryDefinition sends PascalCase options.MaxErrors and accepts column diagnostics', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          ok: false,
          diagnostics: [
            {
              severity: 'error',
              code: 'E0301_SCHEMA_UNKNOWN_FIELD',
              path: 'factory.yaml',
              line: 3,
              column: 7,
              message: 'unknown field',
            },
          ],
          truncated: false,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    globalThis.fetch = fetchMock as typeof fetch;

    const report = await validateFactoryDefinition('fac_1', {
      source: 'files',
      files: STARTER_MINIMAL_FILES,
      options: { MaxErrors: 100 },
    });

    expect(report.diagnostics[0].column).toBe(7);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/factories/fac_1/definitions/validate');
    expect(JSON.parse(String(init.body))).toEqual({
      source: 'files',
      files: STARTER_MINIMAL_FILES,
      options: { MaxErrors: 100 },
    });
  });

  it('forwards Idempotency-Key on createWorkItem, launchBenchmarkRun, and fireAutomation', async () => {
    const fetchMock = vi.fn().mockImplementation(() =>
      Promise.resolve(
        new Response(JSON.stringify({ id: 'ok' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      ),
    );
    globalThis.fetch = fetchMock as typeof fetch;

    await createWorkItem('fac_1', { title: 'T', body: 'B', budget_usd: 1 }, 'idem-wi-1');
    await launchBenchmarkRun('fac_1', 'regression', { budget_usd: 2 }, 'idem-bm-1');
    await fireAutomation('fac_1', 'auto_1', { delivery_key: 'dk_1', mode: 'test' }, 'idem-fire-1');

    expect(fetchMock).toHaveBeenCalledTimes(3);
    expect((fetchMock.mock.calls[0][1].headers as Headers).get('Idempotency-Key')).toBe('idem-wi-1');
    expect((fetchMock.mock.calls[1][1].headers as Headers).get('Idempotency-Key')).toBe('idem-bm-1');
    expect((fetchMock.mock.calls[2][1].headers as Headers).get('Idempotency-Key')).toBe('idem-fire-1');
  });

  it('types getImprovement response with nested proposal and top-level diff_patch', async () => {
    const payload: ImprovementDetailResponse = {
      proposal: {
        id: 'imp_1',
        worker_slug: 'impl',
        status: 'proposed',
        failure_count: 3,
        created_at: '2026-12-25T00:00:00Z',
      },
      regressions: [
        {
          scorer_result_id: 'sr_1',
          scorer_slug: 'quality',
          score: 0.1,
          passed: false,
          status: 'succeeded',
          is_current: true,
          created_at: '2026-12-25T00:00:00Z',
        },
      ],
      regression_section: '## Regressions',
      approval_id: 'apr_1',
      diff_patch: '--- a/workers/impl/worker.md\n+++ b/workers/impl/worker.md',
    };

    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response(JSON.stringify(payload), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    ) as typeof fetch;

    const detail = await getImprovement('imp_1');
    expect(detail.proposal.id).toBe('imp_1');
    expect(detail.regressions?.[0].scorer_result_id).toBe('sr_1');
    expect(detail.regression_section).toBe('## Regressions');
    expect(detail.approval_id).toBe('apr_1');
    expect(detail.diff_patch).toContain('workers/impl/worker.md');
  });
});
