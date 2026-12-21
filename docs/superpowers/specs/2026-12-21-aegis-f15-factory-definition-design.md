# F15 — Factory Definition as Code

> **Ngày:** 2026-12-21 · **Trạng thái:** Draft for review · **Phase:** F15 (nền của F16–F20)
> **Contract anchor:** `docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md` — D1–D7, §3.1–§3.13 là normative.
> **Direction:** `docs/architecture/aegis-software-factory-direction.md` · **Style:** `2026-09-15-aegis-f13-automations-design.md`.
> **Chuẩn ngoài:** Open Factory Spec v0.2.0 (`SPEC.md` + `schemas/*.schema.json`, MIT). Pin đúng bản v0.2.0 trong repo khi implement.

## 1. Mục tiêu

Biến factory thành **artifact version-control được**: một cây `factory.yaml` + resource files đúng Open Factory Spec v0.2.0, validate bằng một engine duy nhất cho CLI, API, MCP và PR check. Definition lưu **cả hai** (D3): managed (DB snapshot) và git-backed (repo + ref/commit). Snapshot là `fdef_` **bất biến** + `sha256`; work item (F16) pin snapshot nên đổi definition chỉ ảnh hưởng work item mới.

F15 **không** chạy blueprint/worker/scorer — chỉ chốt format, validate, snapshot, API/MCP/CLI đọc-ghi definition. F16–F20 tiêu thụ snapshot qua `internal/factory/definition.Store`.

## 2. Quyết định thiết kế (F15)

| ID | Quyết định | Lý do |
|---|---|---|
| D-F15-1 | Core schema = **nguyên văn** JSON Schema 2020-12 của Open Factory Spec v0.2.0 (embed); `schemaVersion` phải đúng `"0.2.0"`. Không đổi tên/kiểu/default, không thêm required. | D1 |
| D-F15-2 | Mọi thứ AEGIS thêm chỉ nằm trong namespace `x-aegis` (top-level `factory.yaml`, `workerDefaults`, frontmatter worker/scorer) + 2 resource extension `routers/`, `self-improvement/`. `x-*` lạ của runtime khác được giữ nguyên, không validate. | D1 |
| D-F15-3 | **Một** loader/validator `internal/factory/definition` dùng chung cho CLI, API, MCP, PR check; không có validator thứ hai. | R5-family: một nguồn sự thật |
| D-F15-4 | Snapshot = raw canonical tree (`files JSONB`) + `summary JSONB` dẫn xuất; id `fdef_<ULID>`; append-only (trigger chặn UPDATE/DELETE). | D3 |
| D-F15-5 | Active pointer = `factories.definition_id`. Apply tạo snapshot **mới**; rollback cũng tạo snapshot mới (cùng files/sha, `origin=rollback`, `parent_definition_id`). | D3, audit tuyến tính |
| D-F15-6 | Apply/rollback/sync cần **human principal** (`auth.KindHuman`) + workspace access; MCP chỉ có list/validate (**không có tool apply**). | D5, D7 |
| D-F15-7 | `imports/` + `extends`: v1 parse + shape-validate; **không resolve** shared component → apply reject `E0410_IMPORT_UNRESOLVED` (không silent omit). | SPEC §4.1: optional capability, MUST error |
| D-F15-8 | Git v1 = **GitHub** repo + ref/commit; commit phải reachable từ `git_ref`; PR check = `aegis factory validate` trong workflow (+ API validate); GitHub App Check Runs để F19. | phạm vi |
| D-F15-9 | `validate` read-only (không ghi DB; HTTP 200 + report). `apply` invalid → 422 + report, không ghi gì. Cùng payload + cùng active sha → 200 no-op. | an toàn, idempotent |
| D-F15-10 | `x-aegis.budget` / `x-aegis.scorerBudget` chỉ validate shape + bounds; enforcement thuộc F16/F18 + `internal/budget` (§10.5). F15 không materialize effective worker config — F17 tự resolve inheritance từ snapshot. | D4, D7 |

> **Bổ sung so với anchor §3.2 (cần lead xác nhận):** `x-aegis.alias`, `x-aegis.selfImprovement`, `x-aegis.scorerBudget`; resource extension `routers/<slug>.yaml`, `self-improvement/agent.md`. Lý do: v0.2.0 **không** có `alias`/`selfImprovement`/local router (đó là field của Warp runtime `v1alpha1`). Đặt dưới `x-aegis` để giữ D1; không đổi tên các khoá đã chốt.

## 3. Phạm vi

**In:** format + validate cho toàn bộ cây §3.1 anchor (`factory.yaml`, `worker.md`, `stages/*.md`, `automations/`, `runners/`, `webhooks/`, `skills/` shape, `scorers/`, `benchmarks/`, `routers/`, `self-improvement/agent.md`, `imports/` shape); `internal/factory/definition`; migration `0016_factories.sql`; 7 route §3.7; 2 MCP tool; CLI; git sync + PR check contract; audit event appends; đề xuất R16–R18.
**Out (defer):** blueprint runtime/foreman/work item/gates (F16); worker config dispatch + router resolution (F17); scorer/benchmark execution (F18); integrations/webhook event trigger (F19); self-improvement loop + metrics + artifacts (F20); **shared-component resolution** (`imports/`, `extends`) — F15b; GitLab/Azure/Bitbucket + GitHub App/Check Runs; console UI; xoá/archive factory; retention/GC lịch sử definitions; migrate definition Warp `v1alpha1`; lưu secret value (chỉ tên).

## 4. Format — Open Factory Spec v0.2.0

### 4.1. `factory.yaml` — top-level (đủ field; `additionalProperties:false` + `patternProperties "^x-"`)

| Field | Kiểu | Bắt buộc | Ràng buộc chính |
|---|---|---|---|
| `schemaVersion` | string | ✔ | đúng `"0.2.0"`; `0.1`/`v1alpha1` → `E0302_SCHEMA_VERSION` |
| `name` | non-empty string | ✔ | tên hiển thị |
| `description` | string | | |
| `codeForges` | string[] unique | | `github`, `gitlab`, …; >1 entry ⇒ mọi repository phải có `codeForge` |
| `repositories` | array<{owner, name, codeForge?, deferred?}> | ✔ | owner/name non-empty; `deferred` default false |
| `secrets` | string[] unique | | **chỉ tên** secret; không bao giờ chứa giá trị |
| `mcpServers` | map<name, entry> | | entry: `command`+`args`/`env` (stdio) **hoặc** `url`+`headers` (http) |
| `hooks` | array<hookSource> | | `{format, path, repository?, strict?}`; append sau hooks của worker |
| `networkPolicy` | object \| null | | `{allowedHosts?, deniedHosts?}`; `{}` = deny-all egress |
| `cloudProviders` | object | | `gcp`, `aws`, … theo schema |
| `integrations` | array<{type}> | | provider id (slack, linear, …) |
| `extends` | string \| string[] | | `<alias>/<name>` shared settings block — v1 **validate shape, chưa resolve** |
| `workerDefaults` | object | | `{model?, harness?, runner?, secrets?, mcpServers?, hooks?, x-aegis?}`; `model` XOR `harness` |
| `agentDefaults` | object | | deprecated alias của `workerDefaults`; không thể khai báo cùng `workerDefaults` |
| `scorerDefaults` | object | | `{model?, harness?, runner?, secrets?, mcpServers?}`; scorer **không** kế thừa `workerDefaults` |
| `blueprint` | object | | `{extends?, params?, staffing?, workers?, gateOverrides?, worker?, start?, stages?}` (§4.4) |
| `x-aegis` | object | | extension AEGIS (§6); không có vẫn hợp lệ |
| `x-*` khác | any | | foreign extension: chấp nhận, giữ nguyên, không validate |
| còn lại | | | `E0301_SCHEMA_UNKNOWN_FIELD` |

**Ánh xạ tên hay bị nhầm:** `alias` → `x-aegis.alias` (bổ sung); `selfImprovement` → `x-aegis.selfImprovement` (bổ sung); `workers`, `routers`, `runners`, `skills`, `automations`, `scorers`, `benchmarks`, `webhooks`, `imports`, `stages` **không phải** field `factory.yaml` — là thư mục (§4.3). Ít nhất một trong `extends` / `workerDefaults` / `agentDefaults` phải có (SPEC §5.1).

### 4.2. Frontmatter & field per resource (mức F15 validate)

- `workers/<name>/worker.md` — YAML frontmatter bắt buộc + body = system prompt. Fields: `extends?`, `params?`, `description?`, `workerRole?` (`foreman|triage|spec|implement|review|verify|custom|null`), `spawnableBy?`, `model?`, `harness?` (`type`,`model`,`reasoningLevel?`,`auth?`), `runner?`, `secrets?`, `mcpServers?`, `requiredRepos?`, `hooks?`, `networkPolicy?`, `x-aegis?` (§6). Omitted `workerRole` ⇒ `custom`; sau resolve phải có **đúng 1** foreman; `spawnableBy` **cấm** khi có `blueprint`.
- `stages/<name>.md` — không phải resource độc lập; chỉ hợp lệ khi `blueprint.stages.<name>.prompt: {file: stages/<name>.md}`; file phải tồn tại, bên trong Factory root, non-empty. File không được tham chiếu → `W0302_STAGE_PROMPT_UNUSED`.
- `automations/<name>/automation.md` — frontmatter: `extends?`, `displayName?`, `enabled?`, `worker?` **hoặc** `stage?` (loại trừ nhau; mặc định foreman), `model?`, `harness?`, `runner?`, `secrets?`, `mcpServers?`, `requiredRepos?`, `triggers[]` (`>=1`); body = run prompt. `triggers[].filter` AND; `provider: schedule` + `event: cron_fired` ⇒ `schedule.cron` (UTC); non-schedule không được có `schedule`.
- `runners/<name>.yaml` — `extends?`, `description?`, `setupCommands?`, `instanceShape?`, `capabilities?`, `platform{os, linux?, mac?, windows?}`. `platform.os` default `linux`; Linux phải có `platform.linux.dockerImage`, không được `platform.mac`; macOS/Windows cấm `platform.linux` (tương ứng). F15 validate shape; runner label/setup/networkPolicy thực thi thuộc F17/F19 + node-daemon.
- `webhooks/<name>.yaml` — `secretName` (bắt buộc), `authMode?` (`token` default | `url-token` | `signature`), `signatureScheme?` (bắt buộc ⇔ signature), `deliveryIdHeader?` (không được là header credential như `Authorization`/`Cookie`), `enabled?`. Secret value do runtime giữ — không có trong file.
- `scorers/<slug>/scorer.md` — frontmatter: `name` (bắt buộc, unique trong Factory), `description?`, `extends?`, `workers?` \| `stages?` \| `scopeMode: task` (**đúng một** target), `output?` (`classification`), `labels[]` (≥2, `value` unique, phải có label `score >= passingScore` **và** `score < passingScore`), `passingScore` [0,1], `samplingRate` [0,100] default 100, `model?`, `runner?`, `secrets?`, `mcpServers?`, `x-aegis?`. Body = rubric, **non-empty** (trừ khi `extends`) — thiếu → `E0532_SCORER_RUBRIC_MISSING`. **D4 (F18):** judge budget resolve theo `scorer.x-aegis.budget` → `factory.x-aegis.scorerBudget` → `factory.x-aegis.evaluation.scorerBudgetUsd` → env `AEGIS_SCORER_BUDGET_USD`; F15 chỉ validate shape (sai → `E0516_SCORER_BUDGET_INVALID`), thiếu hết → warning `W0305_SCORER_BUDGET_DEFAULTED` (F18 chặn lúc chạy nếu vẫn không resolve).
- `benchmarks/<suite>/suite.yaml` — `name` (bắt buộc, unique), `description?`, **đúng một** trong `worker` / `stage` / `scopeMode: task`; `correctnessScorer?{runner?, model?}`, `configurations[]` (tên unique; mỗi variant chỉ định worker/model/harness; optional `x-aegis: {runner?, branch?}` — F18), `tasks[]` (slug). `benchmarks/<suite>/tasks/<task>.yaml`: `title`, `prompt`, `successCriteria` (bắt buộc), `tags?`, `startingRepoRefs?` — refs phải pin **đúng 40-hex commit SHA**. `tasks[]` ↔ file trong `tasks/` phải khớp 1:1. **F15 chỉ validate**; chạy thuộc F18.
- `routers/<slug>.yaml` — **AEGIS extension** (chỉ nạp khi có `x-aegis` ở top-level): file chỉ gồm một key `x-aegis` chứa `{name?, type: prompt|complexity, default, routing?, engine?, rules?, reasoningLevel?}`; `type: prompt` → `routing: [{description, model}]`; `type: complexity` → `routing: {easy?, medium?, hard?}`; `rules[]` (AEGIS) = `{when?: {taskClass?, stage?, model?, workerRole?} (string | string[]), engine?, model (bắt buộc), reasoningLevel?}`. Tham chiếu bằng `model: router:<slug>` hoặc `x-aegis.model: router:<slug>` — resolve thuộc F17. Shared `router:<alias>/<name>` (v0.2.0) ⇒ v1 `E0410_IMPORT_UNRESOLVED`.
- `self-improvement/agent.md` — **AEGIS extension** (gate như routers): frontmatter tuỳ chọn chỉ được chứa `x-aegis` (`engine/model/profile/budget/runnerLabels`), body = guidance; cấu hình loop nằm ở `x-aegis.selfImprovement` (D5). F15 validate shape; F20 chạy.
- `skills/**/SKILL.md`, `workers/<name>/skills/**`, `skills/<name>/shared.yaml` — F15 chỉ kiểm tra path/UTF-8/size + thư mục hợp lệ; nội dung skill thuộc F17/knowledge plane.
- `imports/<alias>.yaml` — schema `import.schema.json`: `source` (shorthand `[<host>:]<owner>/<repo>[@<ref>]` hoặc mapping), `path?`, `bundles?`, selector `{include, exclude?}` cho `blueprints|workers|settings|runners|automations|scorers|routers|skills`; alias = stem, space-free, không `warp`/`team`. v1 **không resolve**; có selector/`extends` ⇒ apply `E0410_IMPORT_UNRESOLVED`.

### 4.3. Cây thư mục & quy ước path (anchor §3.1)

```text
factory.yaml                        # duy nhất, ở root
imports/<alias>.yaml                # .yaml | .yml
stages/<name>.md
workers/<name>/worker.md            # hoặc agents/<name>/agent.md (legacy) — một gốc, không trộn
workers/<name>/skills/**
skills/**/SKILL.md                  # + skills/<name>/shared.yaml nếu có
automations/<name>/automation.md
runners/<name>.yaml
webhooks/<name>.yaml
scorers/<slug>/scorer.md
benchmarks/<suite>/suite.yaml       # + benchmarks/<suite>/tasks/<task>.yaml
routers/<slug>.yaml                 # AEGIS ext (x-aegis)
self-improvement/agent.md           # AEGIS ext (x-aegis)
```

Identity theo path (worker, automation, runner, webhook, import alias, router slug); scorer/benchmark suite theo `name` field + slug path; benchmark task theo slug. Path luôn tương đối, `/`, không `..`, không absolute; **không follow symlink**. `workers/` + `agents/` cùng tồn tại → `E0105_TREE_MIXED_ROOTS` (nhận `agents/` như alias legacy, normalize về workers; Warp `v1alpha1` không được nhận — `E0302`).

### 4.4. Blueprint — luật F15 validate (SPEC §5.3)

Root scope: `worker` phải resolve ra foreman. Stage = **leaf** (`prompt` inline hoặc `{file}`), **inline nested scope** (`start` + `stages`), hoặc **imported scope** (`extends` + `to`) — import ⇒ `E0410`. Stage name **global-unique** toàn blueprint, không `/`, không `start`/`end`/`foreman`. `start.to` chỉ trỏ sibling cùng scope (không `end`); `to` trỏ sibling hoặc `end`, list điều kiện xét theo thứ tự; `end` phải reachable từ `start` ở mọi scope. Containment acyclic (worker không chứa scope do chính nó staff); foreman **không** được staffed trong nested scope; `gates.<name>` `{when?, prompt, outputs}`. Nested scope **được hỗ trợ validate** (F16 chạy), không flatten. Stage có thể mang `x-aegis: {taskClass?, complexity?}` (input routing của F17) — F15 validate shape (E03xx). Gate `gates.<gate>.x-aegis: {onApprove?, onChangesRequested?}` (F16) — shape string, F16 validate target lúc compile.

## 5. Loader & validator — `internal/factory/definition`

```go
package definition // types.go, loader.go, schema.go, validate.go, refs.go, hash.go, errors.go, xaegis.go, store.go, schemas/*.json (embed)

type File struct { Path, SHA256, MediaType, Content string }
type Tree struct { Files []File; Factory FactoryFile; Workers map[string]Worker; Scorers map[string]Scorer; /* ... */ }
type Diagnostic struct { Severity string // "error" | "warning"
    Code, Path string; Line, Column int; Pointer, Message string }
type Options struct { WorkspaceID string; MaxErrors, MaxFileBytes, MaxTreeBytes int } // default 100, 1 MiB, 8 MiB
type Result struct { OK bool; SHA256 string; SchemaVersion, ValidatorVersion string;
    Summary Summary; Diagnostics []Diagnostic; Truncated bool }

func Load(fsys fs.FS) (*Tree, []Diagnostic)                  // tree → struct, dùng chung os.DirFS / fstest.MapFS
func Validate(fsys fs.FS, opts Options) (*Result, []Diagnostic)
func Parse(files []File) (*Tree, []Diagnostic)               // snapshot files → Tree (F16 dùng lại)
func Hash(files []File) string                               // canonical sha256

type Snapshot struct { ID, FactoryID, WorkspaceID string; Seq int64; SHA256, SchemaVersion, Origin string;
    GitCommit, GitRef, ParentID, AppliedBy string; AppliedAt time.Time; Files []File; Summary Summary }
type Store interface { // Postgres impl trong cùng package; F16 tiêu thụ qua interface hẹp
    Snapshot(ctx context.Context, fdefID string) (Snapshot, error)
    ActiveDefinition(ctx context.Context, factoryID string) (Snapshot, error) }
```

**Decode:** `gopkg.in/yaml.v3` → `yaml.Node` (giữ line/col); **reject duplicate mapping keys** (walk node trước khi decode — SPEC §3); decode struct; split frontmatter `---` … `---` (file phải bắt đầu bằng `---`, có closing; body raw; CRLF/CR→LF). **Schema:** JSON Schema 2020-12 (dependency sẵn có `github.com/kaptinlin/jsonschema`; nếu thiếu 2020-12 thì thêm validator) trên schema embed; map `instanceLocation` → node yaml để có `path:line:col`; lỗi không map được → line 1 + `pointer`. **Unknown-field:** `additionalProperties:false` → `E0301_SCHEMA_UNKNOWN_FIELD`; `^x-` luôn lọt; trong `x-aegis` áp schema riêng (unknown → `E0303_XAEGIS_UNKNOWN_KEY`). **Giới hạn:** path an toàn, không symlink, UTF-8, 1 MiB/file, 8 MiB/tree, depth ≤ 20, alias/anchor YAML ≤ 64; vượt → `E0104`/`E0107`.

**Pipeline (dừng theo stage cho từng file; gom tối đa `MaxErrors`, sort theo path→line→col→code):**

| Bước | Kiểm tra | Code |
|---|---|---|
| L0 tree | đúng 1 `factory.yaml` tại root, path an toàn, size/UTF-8, một gốc workers/agents | `E01xx` |
| L1 syntax | YAML 1.2, duplicate key, frontmatter fence/body, CRLF normalize | `E02xx` |
| L2 schema | JSON Schema v0.2.0 cho factory/worker/automation/scorer/runner/webhook/benchmark-suite/benchmark-task/import + schema x-aegis | `E03xx` |
| L3 tham chiếu | worker/runner/stage/prompt file/repo/requiredRepos/spawnableBy/scorer target/benchmark task/config/router/import | `E04xx` |
| L4 semantic | foreman count, reachability, containment, stage name, target count, labels, 40-hex, model XOR harness, codeForge, budget, x-aegis | `E05xx` |

**Canonical `sha256`:** SHA-256 của manifest `path\0<sha256(content-LF)>\n` cho từng file, sort theo path (byte order); LF normalize trước; **không** phụ thuộc thứ tự đọc/đường dẫn tuyệt đối/mtime. `ValidatorVersion = "f15.1"` lưu cùng snapshot để biết validator đã dùng. `Summary` = chỉ mục dẫn xuất tất định: `{name, schemaVersion, workers:[{name, role, runner, engine, profile, model, skills[]}], blueprint:{worker, start, stages[]} | null, scorers, automations, runners, benchmarkSuites, webhooks, routers}` — `Files` là source of truth; F16 đọc Files hoặc Summary, không có `compiled_blueprint` riêng; Summary là **declared values**, không phải effective config sau inheritance (F17 tự resolve).

**Diagnostic shape (dùng chung):** `{"severity":"error","code":"E0403_REF_STAGE_MISSING","path":"factory.yaml","line":41,"column":14,"pointer":"/blueprint/stages/triage/to/0/stage","message":"stage `spec` không tồn tại trong blueprint"}`. CLI in `path:line:col: severity CODE: message`; API trả nguyên mảng. Bảng mã: `E0101_FACTORY_YAML_MISSING`, `E0102_TREE_PATH_UNSAFE`, `E0103_TREE_SYMLINK`, `E0104_TREE_TOO_LARGE`, `E0105_TREE_MIXED_ROOTS`, `E0106_FRONTMATTER_MISSING`, `E0107_FILE_NOT_UTF8`, `E0201_YAML_SYNTAX`, `E0202_YAML_DUPLICATE_KEY`, `E0203_FRONTMATTER_UNCLOSED`, `E0301_SCHEMA_UNKNOWN_FIELD`, `E0302_SCHEMA_VERSION`, `E0303_XAEGIS_UNKNOWN_KEY`, `E0304_EXTENSION_SHAPE`, `E0401_REF_WORKER_MISSING`, `E0402_REF_RUNNER_MISSING`, `E0403_REF_STAGE_MISSING`, `E0404_STAGE_PROMPT_FILE`, `E0405_REF_REPO_NOT_DECLARED`, `E0406_REF_SCORER_TARGET`, `E0407_BENCHMARK_TASK_SET`, `E0408_SPAWNABLEBY_UNKNOWN`, `E0409_REF_ROUTER_MISSING`, `E0410_IMPORT_UNRESOLVED`, `E0501_FOREMAN_COUNT`, `E0502_STAGE_NAME_DUPLICATE`, `E0503_STAGE_EDGE_INVALID`, `E0504_STAGE_END_UNREACHABLE`, `E0505_SCOPE_CONTAINMENT_CYCLE`, `E0506_FOREMAN_IN_NESTED_SCOPE`, `E0507_FOREMAN_NOT_ROOT`, `E0508_SPAWNABLEBY_WITH_BLUEPRINT`, `E0509_MODEL_HARNESS_XOR`, `E0510_CODEFORGE_AMBIGUOUS`, `E0511_SCORER_TARGET_COUNT`, `E0512_SCORER_LABELS`, `E0513_BENCHMARK_TARGET_COUNT`, `E0514_BENCHMARK_REPO_SHA`, `E0515_AUTOMATION_TARGET`, `E0516_SCORER_BUDGET_INVALID`, `E0517_BUDGET_BOUNDS`, `E0518_XAEGIS_WORKSPACE_MISMATCH`, `E0519_HARNESS_CONFLICT`, `E0520_ENGINE_OR_PROFILE_UNKNOWN`, `E0521_SELFIMPROVEMENT_MODE`, `E0522_ALIAS_INVALID`, `E0523_STAGE_PROMPT_MISSING`, `E0524_ROUTER_TARGET`, `E0525_SKILL_INVALID`, `E0526_ROUTER_RULE_INVALID`, `E0527_HARNESS_UNSUPPORTED`, `E0528_HOOKS_UNSUPPORTED`, `E0529_AUTH_SECRET_NOT_FORWARDABLE`, `E0530_BENCHMARK_CONFIG_INVALID`, `E0531_BENCHMARK_BRANCH_OVERRIDES`, `E0532_SCORER_RUBRIC_MISSING`; warnings `W0301_UNKNOWN_PATH`, `W0302_STAGE_PROMPT_UNUSED`, `W0303_EXTENSION_GATED`, `W0304_SECRET_LIKE_CONTENT` (best-effort scan prompt/body cho token pattern — không bảo đảm), `W0305_SCORER_BUDGET_DEFAULTED`.

## 6. Extension `x-aegis` (F15 sở hữu khung; ngữ nghĩa runtime theo phase)

| Key | Nơi hợp lệ | Kiểu / ràng buộc | Ngữ nghĩa · phase |
|---|---|---|---|
| `workspaceId` | factory | string 1..128 | workspace sở hữu (managed). Nếu có phải `== factories.workspace_id`, sai → `E0518`. F15 |
| `alias` ➕ | factory | `^[a-z0-9][a-z0-9_-]{1,47}$` | handle @-mention; workspace-unique (case-insens), **immutable**. F15 |
| `budget` | factory, workerDefaults, worker, scorer | `{maxUsdPerTask?: number 0..100000, maxRunsPerTask?: int 1..1000, maxDepth?: int 0..3}` | override §10.5; `maxUsdPerTask` × 1000 → `limit_cents` (tenths-of-cents). F15 shape; F16/F17/F18 enforce |
| `scorerBudget` ➕ | factory | cùng shape `Budget` | default budget cho judge/scorer khi scorer không có `x-aegis.budget`. F15 shape; F18 |
| `selfImprovement` ➕ | factory | `{mode: definition_pr\|console_proposal, failedRunThreshold?: 1..50, reviewerType?: admins\|team\|custom\|none, reviewerEmails?: string[], budgetUSD?: number 0..1000}` | D5: mode bắt buộc; `reviewerEmails` bắt buộc ⇔ `custom`. F15 shape; F20 chạy. Không tự áp dụng. |
| `engine` | factory, workerDefaults, worker, scorer | enum `claude\|codex\|agy\|qodercli\|acp\|deepseek\|mock` | engine id (engine matrix). F17 |
| `profile` | factory, workerDefaults, worker, scorer | enum `readonly` (v1); thêm profile = sửa schema + `tool_policy.mjs` | tool profile; restricted phải fail-closed (R11). F17 |
| `model` | workerDefaults, worker, scorer | string 1..128 | model id khi engine nhận. F17 |
| `runnerLabels` | worker | string[] ≤8, `^[a-z0-9][a-z0-9_.-]{0,63}$` | label runner yêu cầu khi dispatch. F17/F19 |
| `taskClass` | factory, workerDefaults, worker, blueprint stage | slug `^[a-z0-9][a-z0-9_-]{0,31}$` | phân lớp task cho router (F17) |
| `complexity` | factory, workerDefaults, worker, blueprint stage | enum `easy\|medium\|hard` | độ phức tạp cho router (F17) |
| `reasoningLevel` | factory, workerDefaults, worker, scorer, router file | enum `low\|medium\|high` | reasoning effort (F17) |

**Khoá `x-aegis` liên phase — F15 giữ registry + validate shape; ngữ nghĩa/compile-level thuộc phase ghi cuối:**

| Vị trí | Key | Shape (F15 validate) | Phase |
|---|---|---|---|
| factory | `judgeDefaults` | object `{provider?, model?, route?}` | F18 |
| factory | `evaluation` | object `{scorerBudgetUsd?, benchmarkBudgetUsd?, maxParallel?}` | F18 |
| factory | `metrics` | object `{platformHourlyRateUSD?, agentLogins?}` | F20 |
| scorer frontmatter | `judge` | object `{provider, model, route}` | F18 |
| scorer frontmatter | `selfImprovement` | boolean | F20 |
| benchmark configuration | `runner`, `branch` | string (`branch` loại trừ model/harness override) | F18 |
| blueprint gate (`gates.<gate>`) | `onApprove`, `onChangesRequested` | string (sibling stage hoặc `end`) | F16 |
| `self-improvement/agent.md` frontmatter | `engine`, `model`, `runnerLabels` | như worker | F20 |

Registry là **nguồn duy nhất**: phase thêm key phải cập nhật `xaegis.go` + bảng này; key lạ trong `x-aegis` vẫn `E0303`. F15 chỉ validate shape (object/string/bool); ngữ nghĩa (vd target gate, judge route) do phase sở hữu validate lúc compile/run.

**Luật:** (a) `x-aegis` optional — không có vẫn validate + chạy default an toàn (engine mặc định deployment, không budget override, không self-improvement, extension dirs bị bỏ qua + `W0303_EXTENSION_GATED`). (b) `x-aegis.engine/profile/model` chỉ hợp lệ khi **cùng object** worker/scorer **không** khai báo core `model`/`harness`; cả hai → `E0519_HARNESS_CONFLICT`. Inheritance cross-level (factory → workerDefaults → worker) do F17 resolve; F15 chỉ validate từng khai báo. (b2) `blueprint.stages.<name>.x-aegis: {taskClass?, complexity?}` hợp lệ (core cho `^x-`); `routers/<slug>.yaml` dùng `x-aegis` schema riêng (`name?, type, default, routing?, engine?, rules?, reasoningLevel?`) — `E0524_ROUTER_TARGET`/`E0525_SKILL_INVALID` do F17 dùng lại. (c) `x-aegis` không cấp quyền: không bypass gate/approval/budget/capability; quyền apply đến từ auth (D7). (d) Key lạ trong `x-aegis` → `E0303`; `x-aegis-*`/`x-*` khác là foreign, giữ nguyên. (e) Chỉ 2 thư mục extension `routers/`, `self-improvement/`; chúng chỉ được nạp khi `factory.yaml` có khối `x-aegis`.

## 7. Lưu trữ (D3) — migration `0016_factories.sql`

Hai bảng: `factories` (metadata + active pointer, mutable) và `factory_definitions` (snapshot bất biến, append-only). SQL sketch:

```sql
-- F15: factories + factory_definitions. Up-only, 1 transaction; không sửa file đã ship (R7).
CREATE TABLE IF NOT EXISTS factories (
    id               TEXT PRIMARY KEY CHECK (id ~ '^fac_[0-9A-HJKMNP-TV-Z]{26}$'),
    workspace_id     TEXT NOT NULL,
    name             TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    alias            TEXT NOT NULL CHECK (alias ~ '^[a-z0-9][a-z0-9_-]{1,47}$'),
    description      TEXT,
    source           TEXT NOT NULL CHECK (source IN ('managed','git')),
    sync_mode        TEXT NOT NULL DEFAULT 'manual' CHECK (sync_mode IN ('manual','on_merge')),
    git_repo         TEXT CHECK (git_repo IS NULL OR git_repo ~ '^github\.com:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'),
    git_ref          TEXT NOT NULL DEFAULT 'main',
    git_path         TEXT NOT NULL DEFAULT '',
    definition_id    TEXT,                       -- active pointer; FK thêm sau (vòng lặp)
    last_sync_at     TIMESTAMPTZ, last_sync_commit CHAR(40), last_sync_error TEXT,
    created_by       TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT factories_git_chk  CHECK ((source = 'git') = (git_repo IS NOT NULL)),
    CONSTRAINT factories_sync_chk CHECK (source = 'git' OR sync_mode = 'manual')
);
CREATE UNIQUE INDEX IF NOT EXISTS factories_workspace_alias_uidx ON factories (workspace_id, alias);
CREATE INDEX IF NOT EXISTS factories_workspace_created_idx ON factories (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS factory_definitions (
    id                   TEXT PRIMARY KEY CHECK (id ~ '^fdef_[0-9A-HJKMNP-TV-Z]{26}$'),
    factory_id           TEXT NOT NULL REFERENCES factories(id) ON DELETE RESTRICT,
    workspace_id         TEXT NOT NULL,
    seq                  BIGINT NOT NULL CHECK (seq > 0),
    sha256               CHAR(64) NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    schema_version       TEXT NOT NULL,
    validator_version    TEXT NOT NULL,
    origin               TEXT NOT NULL CHECK (origin IN ('managed','git','rollback')),
    git_commit           CHAR(40) CHECK (git_commit IS NULL OR git_commit ~ '^[0-9a-f]{40}$'),
    git_ref              TEXT,
    parent_definition_id TEXT REFERENCES factory_definitions(id),
    files                JSONB NOT NULL CHECK (jsonb_typeof(files) = 'array'),   -- [{path,sha256,content,media_type}]
    summary              JSONB NOT NULL CHECK (jsonb_typeof(summary) = 'object'),
    applied_by           TEXT NOT NULL,
    applied_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    message              TEXT,
    CONSTRAINT factory_definitions_seq_uidx UNIQUE (factory_id, seq),
    CONSTRAINT factory_definitions_origin_chk CHECK ((origin = 'git') = (git_commit IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS factory_definitions_factory_seq_idx ON factory_definitions (factory_id, seq DESC);
CREATE INDEX IF NOT EXISTS factory_definitions_workspace_sha_idx ON factory_definitions (workspace_id, sha256);
ALTER TABLE factories ADD CONSTRAINT factories_definition_fk FOREIGN KEY (definition_id)
    REFERENCES factory_definitions(id) DEFERRABLE INITIALLY DEFERRED;   -- active pointer, set trong cùng tx

-- Snapshot bất biến: chặn UPDATE/DELETE (cùng pattern audit_ledger 0005).
CREATE OR REPLACE FUNCTION factory_definitions_block_mutation() RETURNS TRIGGER AS $$
BEGIN RAISE EXCEPTION 'factory_definitions is immutable; create a new snapshot'; END; $$ LANGUAGE plpgsql;
CREATE TRIGGER factory_definitions_no_update BEFORE UPDATE ON factory_definitions FOR EACH ROW EXECUTE FUNCTION factory_definitions_block_mutation();
CREATE TRIGGER factory_definitions_no_delete BEFORE DELETE ON factory_definitions FOR EACH ROW EXECUTE FUNCTION factory_definitions_block_mutation();
```

Ghi chú: `alias` lowercase → unique index là case-insensitive; `workspace_id` snapshot phải = factory (store kiểm tra; không cross-table CHECK). `seq` cấp trong transaction có `SELECT … FROM factories WHERE id=$1 FOR UPDATE` → `COALESCE(MAX(seq),0)+1`; unique `(factory_id, seq)` là chốt cuối. Active pointer chỉ ở `factories.definition_id` (một nguồn). Không có bảng candidate: validate không ghi gì; snapshots chỉ là những gì đã apply. Append-only áp cho cả rollback (tạo row mới, cùng `files`/`sha256`, `origin=rollback`, `parent_definition_id=<target>`, `seq+1`). **Bàn giao F16:** `internal/factory/definition.Store` cung cấp `Snapshot(ctx, fdefID)` và `ActiveDefinition(ctx, factoryID)`; `work_items.definition_snapshot_id = fdef_…` (FK cứng tuỳ F16; nếu có, trỏ `factory_definitions(id)` — row không bao giờ xoá/sửa). Rollback không làm hỏng work item đang pin vì row cũ còn nguyên.

Store API (Postgres, cùng package): `CreateFactory`, `GetFactory`, `ListFactories(workspaceIDs, cursor, limit)`, `ListDefinitions(factoryID, cursor, limit, includeFiles)`, `CreateDefinition(tx, snapshot)`, `SetActiveDefinition(tx, factoryID, fdefID, expectedActiveID)`, `UpdateSyncState`. Route wiring: `router.RegisterFactoryRoutes(app, idp, ledger, store, gitClient)` — nhóm mới `app.Group("/api/v1", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger))` **trước khi** đăng ký route (bài học P0-C1 trong `internal/router/http_router.go`), gọi từ `cmd/gateway/main.go` cạnh `RegisterAutomationRoutes`; route auth không nằm trong nhóm admin.

## 8. API — F15 (anchor §3.7, dưới `/api/v1`, sau auth group R1)

Chung: mọi route cần bearer hợp lệ; **workspace access** = `principal.HasWorkspaceAccess(factory.workspace_id)`, sai → **404** (`factory_not_found`, không lộ tồn tại). Mutation (`POST /factories`, `apply`, `sync`) yêu cầu `principal.Kind == auth.KindHuman`; agent bearer → **403** `agent_cannot_apply`. Mọi route đã ở `audit.RecordMiddlewareFor`; business event append thêm §8.1. Request quá giới hạn → 413. JSON body sai → 400 `bad_request`.

| Method & path | Request | Response |
|---|---|---|
| `GET /api/v1/factories` | query `workspace_id?`, `limit?` (≤100, default 20), `cursor?` | `200 {items:[FactorySummary], next_cursor?}` — chỉ factory thuộc workspace principal được xem |
| `POST /api/v1/factories` | `{workspace_id, name, alias, description?, source: managed\|git, sync_mode?, git?: {repo, ref?, path?}, definition?: {files:[{path, content}]}}` | `201 {factory}`; nếu kèm `definition` → validate+apply atomic (invalid → 422, không tạo factory); `git` bắt buộc khi `source=git` (chỉ `github.com:owner/repo`); alias trùng → 409 `factory_alias_exists` |
| `GET /api/v1/factories/{id}` | — | `200 {factory, active: SnapshotDTO \| null, last_sync…}` |
| `GET /api/v1/factories/{id}/definitions` | query `limit?`, `cursor?` (seq), `include=files\|summary`; `definition_id=fdef_…` để đọc 1 snapshot | `200 {items:[SnapshotDTO], next_cursor?}`; history giảm dần theo `seq`; `files` chỉ trả khi `include=files` |
| `POST /api/v1/factories/{id}/definitions/validate` | `{source:"files", files:[{path, content}]}` **hoặc** `{source:"git", commit?\|ref?}` (git: fetch + validate) | **200** `{ok, sha256?, schema_version, validator_version, summary?, diagnostics:[], truncated}` — read-only, không ghi DB, không cần human (agent OK) |
| `POST /api/v1/factories/{id}/definitions/apply` | `{source:"managed", files:[…], message?, expected_active_id?}` \| `{source:"git", commit:"40hex", message?, expected_active_id?}` \| `{source:"rollback", rollback_to:"fdef_…", message?}` | `201 {definition_id, seq, sha256, applied:true, active:true, warnings:[…]}`; invalid → 422 `{error:"definition_invalid", validation}`; `expected_active_id` lệch → 409 `active_definition_changed`; đã active cùng sha → 200 `{applied:false, definition_id, sha256}`; `source` không khớp `factory.source` → 422 `source_mismatch`; `rollback_to` khác factory → 404 `definition_not_found` |
| `POST /api/v1/factories/{id}/definitions/sync` | `{ref?}` (default `factory.git_ref`) | `200 {changed:false, commit}` \| `200 {changed:true, applied:true, definition_id, seq, sha256, commit}` (khi `sync_mode=on_merge`) \| `200 {changed:true, applied:false, commit, sha256, validation:{ok:true,…}}` (manual: candidate **không** ghi DB) \| `422 {error:"definition_invalid", validation}` (active giữ nguyên) \| `502 git_upstream_error`; managed → 409 `not_git_backed`; commit không reachable từ `git_ref` → 422 `git_commit_unreachable` |

`FactorySummary`: `{id, workspace_id, name, alias, description?, source, sync_mode, git:{repo, ref, path}|null, active:{definition_id, seq, sha256, schema_version, origin, git_commit?, applied_at, applied_by}|null, created_by, created_at, updated_at}`. `SnapshotDTO`: `{id, factory_id, seq, sha256, schema_version, validator_version, origin, git_commit?, git_ref?, parent_definition_id?, applied_by, applied_at, message?, active:bool, summary?}` (+`files` khi `include=files`). `ValidationReport`: `{ok, sha256?, schema_version, validator_version, summary?, diagnostics:[{severity, code, path, line, column, pointer, message}], truncated}`. **Quy ước:** route `validate` luôn 200 với report (kể cả `ok:false`); `apply`/`sync` invalid trả 422 kèm report. Diagnostics sort tất định; `truncated:true` khi chạm `MaxErrors`.

**Git-backed flow:** `git_repo` + `git_ref` + `git_path` (subdir) cố định lúc tạo; `ref→commit` resolve server-side (GitHub API, token ở env deployment `AEGIS_FACTORY_GITHUB_TOKEN`, **không** nằm trong definition/DB); commit phải reachable từ `git_ref` (compare API) mới chấp nhận — chặn SHA lạ; fetch tree tại **commit** (không phải ref) để apply pin đúng bytes. Timeout 10s; lỗi upstream → 502, active pointer không đổi. `sync` so commit với `active.git_commit`; cập nhật `last_sync_at/commit/error`; lỗi validate → `last_sync_error` + audit, active giữ nguyên. **PR check v1:** workflow trong definition repo chạy `aegis factory validate <path> --github-annotations` (exit 1 ⇒ check fail); tuỳ chọn gọi `POST …/definitions/validate` với `{source:"git", commit}`. GitHub App Check Run tự động = F19. **Rollback:** `apply {source:"rollback", rollback_to}` → snapshot mới (origin rollback) → active pointer đổi; work item cũ vẫn pin snapshot cũ (nội dung giống hệt).

### 8.1. Audit & idempotency

- Ledger append (cùng `audit.Ledger.Append`, hash-chain R3): `factory.created`; `factory.definition.applied` (Outcome `ok`, `TaskID: "fac:"+factoryID`, `Command: "fdef_…"`); `factory.definition.rolled_back`; `factory.definition.sync_failed`; `factory.definition.sync_candidate` (khi manual sync hợp lệ nhưng chưa apply). Validate read-only không append business event (audit middleware vẫn ghi request).
- Apply idempotent theo **nội dung**: cùng sha với active → 200 no-op (không tạo row/seq mới). Concurrent apply: `SELECT … FOR UPDATE` + `UNIQUE(factory_id, seq)`; `expected_active_id` (nếu gửi) check trong tx → 409. `Idempotency-Key` tuỳ chọn dùng `idempotency.InMemoryStore` như F13/F5 cho retry mạng.
- Alias: unique workspace, immutable. Apply definition có `x-aegis.alias` ≠ factory.alias → 409 `factory_alias_immutable` (tạo factory mới nếu muốn alias khác).

## 9. MCP — 2 tool F15 (anchor §3.8; thêm vào `MCPRegistry` trong `internal/router/mcp_tools.go` + `mcp_factory.go`)

| Tool | Input | Trả về |
|---|---|---|
| `aegis_factory_list` | `{workspace_id?, limit?, cursor?}` | danh sách factory trong các workspace principal được xem (shape = `GET /factories`) |
| `aegis_factory_validate` | `{workspace_id, factory_id?, files?: [{path, content}], source?: "git", commit?, ref?}` — **đúng một** trong `files` / (`factory_id` + `source:"git"`) | `ValidationReport` (read-only, không ghi DB) |

**Không có** `aegis_factory_apply`/`rollback` — apply chỉ human qua REST (D5); tool mới phải đi qua `PolicyGate` R13 như mọi tool (allow/ask/deny; test `tests/integration/policy_wired_test.mjs`), visible trong `tools/list`. MCP scope = principal workspace; sai → lỗi NOT_FOUND như REST. Validate là read-only nên agent được phép (dùng trong vòng tự cải thiện để kiểm tra đề xuất trước khi con người apply).

## 10. CLI — `aegis factory validate <path>`

Vị trí: `cmd/aegis-cli/main.go` thêm `case "factory": runFactory(os.Args[2:])`; code mới `cmd/aegis-cli/factory.go`; gọi thẳng `internal/factory/definition.Validate(os.DirFS(path), …)` (offline, không cần DB/gateway). Cờ: `--json`, `--github-annotations`, `--quiet`, `--max-errors N`. Exit code: `0` valid (warnings OK), `1` có error, `2` usage/IO (không đọc được path). Output text: `factory.yaml:41:14: error E0403_REF_STAGE_MISSING: …`; `--github-annotations`: `::error file=factory.yaml,line=41,col=14::E0403_REF_STAGE_MISSING …`. `--json` = `ValidationReport` đúng như API. `schemaVersion` trong file quyết định; sai → `E0302`.

## 11. Luồng xử lý chính (apply) & ma trận lỗi

```text
human → POST /factories/{id}/definitions/apply {source:"managed", files, expected_active_id?}
  1. bearer → principal; KindHuman? workspace access?  (401 / 403 / 404)
  2. parse + size cap; source khớp factory.source?  (400 / 413 / 422 source_mismatch)
  3. load+validate (L0→L4) → invalid ⇒ 422 + report, KHÔNG ghi gì  (validate = same engine)
  4. sha == active.sha? ⇒ 200 applied:false (no-op)
  5. tx: SELECT factories FOR UPDATE → expected_active_id check → seq=max+1 → INSERT fdef
       → UPDATE factories.definition_id → audit append  (conflict ⇒ 409, rollback tx)
  6. 201 {definition_id, seq, sha256, active:true}; F16 pin fdef_ mới cho work item sau
```

| Tình huống | HTTP | code | Client làm gì |
|---|---|---|---|
| thiếu/sai bearer | 401 | (auth middleware) | refresh token |
| agent gọi apply/sync | 403 | `agent_cannot_apply` | dùng phiên human |
| không có workspace access / factory khác workspace | 404 | `factory_not_found` | không suy đoán tồn tại |
| alias trùng hoặc alias đổi | 409 | `factory_alias_exists` / `factory_alias_immutable` | chọn alias khác / tạo factory mới |
| JSON body hỏng / thiếu field | 400 | `bad_request` | sửa request |
| payload > 1MiB/file, 8MiB/tree | 413 | `definition_too_large` | tách bớt / giảm file |
| definition invalid (validate/apply/sync) | 200 (validate) / 422 (apply,sync) | `definition_invalid` + `diagnostics[]` | sửa theo `path:line:col` |
| `expected_active_id` lệch | 409 | `active_definition_changed` | GET definitions rồi retry |
| `source` không khớp | 422 | `source_mismatch` | dùng source của factory |
| rollback target không tồn tại/khác factory | 404 | `definition_not_found` | chọn `fdef_` hợp lệ |
| sync trên factory managed | 409 | `not_git_backed` | dùng managed apply |
| commit không reachable / git lỗi | 422 / 502 | `git_commit_unreachable` / `git_upstream_error` | cập nhật ref/commit; retry; active không đổi |
| validate có > MaxErrors | 200/422, `truncated:true` | report bị cắt | tăng `--max-errors` / sửa lô đầu |
| x-aegis sai key / workspace mismatch | 422 | `E0303` / `E0518` | sửa `x-aegis` |

## 12. Test plan

- **Unit (Go, `go test -race ./internal/factory/definition/...`)** — fixtures `testdata/valid/minimal` (pure v0.2.0, **không** x-aegis) + `testdata/valid/full` (mọi resource + x-aegis) phải pass. Cases: unknown top-level key (`E0301`), `x-any` foreign pass, `x-aegis` unknown key, `schemaVersion` 0.1/v1alpha1 → `E0302`, duplicate YAML key, frontmatter thiếu/không đóng, CRLF → cùng sha, thứ tự file khác → cùng sha, path `..`/symlink/size, workers+agents trộn, mọi `E04xx`/`E05xx` (bảng mã §5) có fixture line/col đúng, `imports` → `E0410`, router local, nested scope, foreman count, reachability, containment, labels, benchmark 40-hex, budget bounds, x-aegis conflict.
- **Migration/DB (Go, `AEGIS_TEST_PG` hoặc testcontainers):** apply 0016 trên DB sạch (1 transaction); `tests/integration/migration_test.go` thêm case: CHECK alias/sha/seq, unique `(workspace_id, alias)` & `(factory_id, seq)`, UPDATE/DELETE `factory_definitions` bị trigger từ chối, FK active pointer deferred, rollback insert row mới OK. Không sửa migration cũ (R7 guard `--check`).
- **Integration API** (`tests/integration/factory_definition_api_test.go`, Fiber + mock idp + Postgres/gated): CRUD list/detail; validate 200 read-only; apply 201 → list definitions seq; rollback; no-op cùng sha; `expected_active_id` 409; concurrent apply → 1 thắng, seq không trùng; agent token apply 403; cross-workspace 404; anonymous 401 (R1); audit events có mặt.
- **Git** (`httptest` GitHub stub): validate git; apply commit; unreachable commit 422; ref move giữa validate/apply → apply dùng commit cũ; sync unchanged/changed/manual-candidate/on_merge-auto; invalid sync giữ active; 502 upstream không đổi active.
- **MCP**: tools list gồm 2 tool mới; validate OK; policy gate chặn/ask/allow (R13); không có apply tool; `policy_wired_test.mjs` mở rộng.
- **CLI**: `go run ./cmd/aegis-cli factory validate testdata/...` exit 0/1/2; `--json` equal API report; `--github-annotations` format.
- **Load-bearing**: `tests/integration/load_bearing_rules_test.mjs` xanh sau khi thêm R16–R18; `go test -race ./...`; `make lint`; `gitnexus detect_changes()`; graph gate (R15).
- **Cross-phase (F16)**: work item tạo trên snapshot A; apply B; work item cũ vẫn đọc A qua `Store.Snapshot`; work item mới nhận B. (F16 viết test; F15 cung cấp Store.)

## 13. Acceptance criteria (checklist)

- [ ] `aegis factory validate` chạy offline trên fixture pure v0.2.0 **và** fixture full; exit code 0/1/2; `--json` = `ValidationReport`.
- [ ] Mọi field top-level §4.1 parse/validate đúng schema v0.2.0; unknown key bị từ chối kèm `file:line:col`; `x-*` lạ được nhận; duplicate YAML key bị từ chối.
- [ ] `x-aegis` optional; definition không có nó vẫn pass + mặc định an toàn; `x-aegis` sai key/conflict/engine lạ bị báo lỗi đúng §6; 2 thư mục extension chỉ nạp khi có `x-aegis`.
- [ ] Registry `x-aegis` §6.1 (F16 gate, F18 judge/evaluation, F20 metrics/opt-in) validate shape; definition chỉ có core + không x-aegis vẫn pass (không phá D1).
- [ ] Pipeline L0→L4 đúng thứ tự, diagnostics tất định (path→line→col→code), cap `MaxErrors` + `truncated`.
- [ ] `sha256` tất định (khác thứ tự file/CRLF → cùng hash); snapshot lưu `files` + `summary` + `validator_version`.
- [ ] `0016_factories.sql` apply sạch, một transaction; `factory_definitions` UPDATE/DELETE bị chặn; unique/CHECK đúng; không sửa migration đã ship.
- [ ] 7 route §3.7 + 2 MCP tool hoạt động sau auth group; 401/403/404/409/413/422/502 đúng ma trận §11; validate read-only.
- [ ] Apply/rollback/sync chỉ human + workspace access; agent token bị 403; không có MCP apply.
- [ ] Apply tạo snapshot mới, active pointer đổi; same sha → no-op 200; rollback tạo `fdef_` mới cùng sha + parent; concurrent apply không trùng seq; `expected_active_id` 409.
- [ ] Git: commit reachable check; apply pin commit; sync manual/on_merge; invalid không đổi active; PR check bằng CLI chạy được trong workflow.
- [ ] Audit: `factory.created`, `factory.definition.applied|rolled_back`, `factory.definition.sync_failed` có trong ledger; `aegis_factory_list/validate` qua PolicyGate.
- [ ] `internal/factory/definition.Store.Snapshot/ActiveDefinition` dùng được bởi F16; test cross-phase (F16) xanh.
- [ ] R16–R18 thêm vào `docs/architecture/load-bearing-rules.md` với `Enforced by` trỏ test thật; `load_bearing_rules_test.mjs` xanh; `go test -race ./...`, `make lint`, `gitnexus detect_changes()` xanh.

**Đề xuất load-bearing rules (F15):** **R16** — `factory_definitions` bất biến, mọi definition phải qua cùng validator trước khi apply; active pointer chỉ đổi trong tx sau khi validate thành công. *Enforced by:* `tests/integration/factory_definition_immutability_test.go`. **R17** — apply/rollback/sync definition chỉ chấp nhận human principal; agent không thể tự áp dụng definition. *Enforced by:* `tests/integration/factory_definition_authz_test.go`. **R18** — `sha256` snapshot = canonical hash của `files`; apply cùng sha là no-op, không tạo snapshot trùng nội dung. *Enforced by:* `internal/factory/definition/hash_test.go`. (Chưa sửa `load-bearing-rules.md` trong spec này — lead gom khi merge.)

## 14. Task breakdown (ước lượng ~8 người-ngày ≈ 1–1.5 tuần)

| # | Task | Deliverable | Est |
|---|---|---|---|
| T1 | Khung package + embed schema v0.2.0 + gate `schemaVersion` | `internal/factory/definition/{types.go,schemas/}` | 0.5d |
| T2 | Loader: tree walk/path safety/limits, frontmatter, yaml.Node | `loader.go` + unit | 0.5d |
| T3 | Schema validation + map node→line/col + diagnostics | `schema.go`, `errors.go` | 0.75d |
| T4 | Reference validator (worker/runner/stage/repo/scorer/benchmark/automation/router/import) | `refs.go` + unit | 1.0d |
| T5 | Semantic + blueprint graph (nested scope, reachability, containment) + x-aegis | `validate.go`, `xaegis.go` | 1.0d |
| T6 | Canonical hash + Summary | `hash.go` | 0.25d |
| T7 | Migration `0016` + Postgres store + `Snapshot`/`ActiveDefinition` | `db/migrations/0016_factories.sql`, `store.go` | 0.75d |
| T8 | HTTP routes + authz (human/workspace) + audit + CAS | `internal/router/factory_routes.go` | 0.75d |
| T9 | Git adapter: resolve ref/commit, reachable, fetch tree, sync | `internal/factory/definition/git.go` | 0.75d |
| T10 | MCP 2 tool + policy gate test | `internal/router/mcp_factory.go` | 0.25d |
| T11 | CLI `aegis factory validate` | `cmd/aegis-cli/{main.go,factory.go}` | 0.25d |
| T12 | Fixtures + unit/integration/authz/migration/git tests | `testdata/`, `tests/integration/factory_*_test.go` | 1.0d |
| T13 | Docs: R16–R18, PR-check workflow mẫu, runbook | `load-bearing-rules.md`, docs | 0.25d |

Phụ thuộc nội bộ: T1→T2→T3→{T4,T5}→T6→T7→T8→{T9,T10,T11}; T12 song song từ T3. T8/T9 cần chốt câu hỏi mở Q4/Q5 trước khi merge.

## 15. Rủi ro & câu hỏi mở

| Rủi ro | Mức | Giảm thiểu |
|---|---|---|
| Schema upstream v0.2.0 trôi / embed lệch | TB | Pin schema + ghi sha nguồn trong `schemas/README`; test `schemaVersion`; upgrade = PR riêng |
| Line/col từ JSON Schema error không chính xác | TB | Golden test `path:line:col`; fallback `pointer` + line 1; không bịa vị trí |
| YAML bomb / alias expansion / file quá lớn | TB | size/depth/alias caps; only `yaml.Node` parse; reject duplicate keys |
| SSRF / commit lạ qua git URL | Cao | chỉ host `github.com`; regex repo; token server-side; commit phải reachable từ `git_ref`; timeout |
| Race apply / mất seq | TB | row lock + unique(factory_id, seq) + `expected_active_id`; test concurrent |
| Definitions history phình (JSONB) | TB | caps 1MiB/file, 8MiB/tree; retention/GC để câu hỏi mở |
| `imports` chưa resolve làm definition "hợp lệ spec" không apply được | TB | Báo lỗi rõ `E0410` + tài liệu; F15b/F19 resolve; spec cho phép runtime báo lỗi |
| `x-aegis` schema lệch F17/F18/F20 | TB | F15 sở hữu `xaegis.go` + schema; thêm key = sửa F15 + test; các phase chỉ đọc |
| Secret lọt vào prompt/body | TB | `W0304` best-effort scan; giá trị thật vẫn ở secret manager (D7); review PR |
| Work item đang chạy bị đổi definition | Cao | F15 snapshot immutable + Store; F16 bắt buộc pin `definition_snapshot_id` tại creation (test cross-phase) |

**Câu hỏi mở (cần lead chốt trước/sớm khi implement):**
1. **Bổ sung extension** ở §2 + registry §6.1 (x-aegis.alias/selfImprovement/scorerBudget; `routers/`, `self-improvement/` gate bởi x-aegis; key F16 gate, F17 taskClass/complexity/reasoningLevel + router rules, F18 judge/evaluation + runner/branch, F20 metrics/selfImprovement opt-in, selfImprovement.budgetUSD) — chấp nhận không?
2. **Alias**: định dạng slug lowercase (đề xuất) hay cho phép space như Warp (tối đa 60 ký tự)? Alias immutable + unique theo workspace case-insensitive?
3. **Imports/`extends` v1**: chấp nhận validate-shape + reject khi cần resolve (đề xuất) hay bắt buộc resolve ngay trong F15?
4. **Git v1**: chỉ GitHub? token env `AEGIS_FACTORY_GITHUB_TOKEN` (hay secret khác)? PR check bằng workflow CLI (đề xuất) hay bắt buộc GitHub App/Check Run trong F15?
5. **`sync_mode`** default `manual` hay `on_merge` (auto-apply khi merge, không cần người gọi apply)? `sync` gọi bởi human/CI token hay có service principal riêng?
6. **Scorer judge budget (D4)**: F15 đã nới thành warning (`W0305`) + chấp nhận `x-aegis.evaluation.scorerBudgetUsd`/env `AEGIS_SCORER_BUDGET_USD` theo F18 — xác nhận cách hiểu "budget bắt buộc = luôn có default deployment" thay vì validator hard-fail?
7. **`agents/` legacy**: chấp nhận normalize (anchor cho phép) hay reject? Warp `schemaVersion: v1alpha1` definitions: reject v1 (đề xuất) hay cần importer?
8. **`x-aegis.workspaceId`**: bắt buộc với managed definition, hay optional (nếu có phải khớp `factories.workspace_id`)? **Giới hạn/retention**: bao nhiêu snapshot giữ, có GC không?
9. **MCP `aegis_factory_validate`**: có cho phép `files` inline (kèm `workspace_id` check) không, hay chỉ validate theo `factory_id`/git?
