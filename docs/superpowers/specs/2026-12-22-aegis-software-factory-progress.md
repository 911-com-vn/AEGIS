# AEGIS Software Factory — Bảng tiến độ tổng thể F15–F20

> **Cập nhật lần cuối:** 2026-12-22  
> **Chương trình:** AEGIS Platform Software Factory (theo mô hình Warp Factories)  
> **Direction:** [aegis-software-factory-direction.md](../../architecture/aegis-software-factory-direction.md)  
> **Contract anchor (normative):** [2026-12-21-aegis-software-factory-spec-index.md](./2026-12-21-aegis-software-factory-spec-index.md) — D1–D7, L1–L20, R16–R29

## 0. Trạng thái tổng quan

| Hạng mục | Trạng thái |
|---|---|
| Nghiên cứu & định hướng | ✅ Xong (2026-12-21) |
| Contract anchor + quyết định D1–D7 + lead review L1–L20 + rules R16–R29 | ✅ Xong (2026-12-21) |
| 6 spec thiết kế F15–F20 (~2,515 dòng) | ✅ Xong (2026-12-21) |
| **Implementation** | ⬜ **Chưa bắt đầu — 0/6 phase** |
| Plan implement (writing-plans) | ⬜ Chưa — bước kế tiếp là F15 |
| Test/acceptance | ⬜ Chưa |

**Giai đoạn hiện tại: Design complete → chuẩn bị plan + implement F15 (Factory Definition as Code).**

## 1. Bảng tiến độ theo phase

| Phase | Tên | Spec | Spec | Plan | Impl | Test | Migration | Ước lượng | Phụ thuộc |
|---|---|---|---|---|---|---|---|---|---|
| **F15** | Factory Definition as Code | [F15](./2026-12-21-aegis-f15-factory-definition-design.md) (382d) | ✅ | ⬜ | ⬜ | ⬜ | `0016_factories.sql` | ~8 người-ngày (13 task) | — |
| **F16** | Work Item + Blueprint runtime + Foreman + Gates | [F16](./2026-12-21-aegis-f16-work-item-blueprint-design.md) (413d) | ✅ | ⬜ | ⬜ | ⬜ | `0017_work_items.sql` | ~9.75 ngày (10 task) | F15 |
| **F17** | Workers + Skills + Model Router | [F17](./2026-12-21-aegis-f17-workers-skills-router-design.md) (416d) | ✅ | ⬜ | ⬜ | ⬜ | `0018_worker_runtime.sql` | ~7–8 ngày (10 task) | F15, F16 |
| **F18** | Scorers + Benchmarks | [F18](./2026-12-21-aegis-f18-scorers-benchmarks-design.md) (450d) | ✅ | ⬜ | ⬜ | ⬜ | `0019_scorers_benchmarks.sql` | ~12–13 ngày (9 task) | F16, F17 |
| **F19** | Integrations + Event automations + Factory endpoints/MCP | [F19](./2026-12-21-aegis-f19-integrations-automations-design.md) (449d) | ✅ | ⬜ | ⬜ | ⬜ | `0020_automation_triggers.sql` | ~15 ngày (9 task) | F16 |
| **F20** | Self-improvement + Metrics + Artifacts | [F20](./2026-12-21-aegis-f20-self-improvement-metrics-design.md) (405d) | ✅ | ⬜ | ⬜ | ⬜ | `0021_self_improvement.sql` | ~19–20 ngày (13 task) | F18, F19 |
| **Tổng** | | **~2,515 dòng** | **6/6** | **0/6** | **0/6** | **0/6** | **0016–0021** | **~72–75 người-ngày / 64 task** | |

## 2. Milestones

| Mốc | Điều kiện hoàn thành | Trạng thái | Ngày |
|---|---|---|---|
| **M0 — Design** | direction + anchor + 6 spec + lead review | ✅ Done | 2026-12-21 |
| **M1 — F15 Definition as Code** | `aegis factory validate` trên definition OFS mẫu; `0016` apply; apply human-only; snapshot immutable | ⬜ | |
| **M2 — F16 Work Item + Blueprint runtime** | 1 work item chạy hết blueprint với gate qua approval broker; đủ audit + decision evidence | ⬜ | |
| **M3 — F17 Workers** | worker.md → engine/model/skills/router → DispatchTask; worker snapshot bất biến | ⬜ | |
| **M4 — F18 Evaluation** | LLM judge scorers + benchmark suite trên task pin SHA | ⬜ | |
| **M5 — F19 Integrations** | webhook → automation filter → work item; reply về nguồn; Factory MCP tool; endpoint `POST /factories/{id}/work-items` | ⬜ | |
| **M6 — F20 Improvement** | self-improvement 2 mode + metrics dashboard + artifacts | ⬜ | |

## 3. Deliverables đã có

| Artifact | Đường dẫn | Ngày | Commit |
|---|---|---|---|
| Phân tích định hướng | docs/architecture/aegis-software-factory-direction.md | 2026-12-21 | 164e276 |
| Contract anchor (D1–D7, L1–L20, R16–R29) | docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md | 2026-12-21 | 1c9ea2d, d155aab |
| F15 spec | docs/superpowers/specs/2026-12-21-aegis-f15-factory-definition-design.md | 2026-12-21 | d155aab |
| F16 spec | docs/superpowers/specs/2026-12-21-aegis-f16-work-item-blueprint-design.md | 2026-12-21 | d155aab |
| F17 spec | docs/superpowers/specs/2026-12-21-aegis-f17-workers-skills-router-design.md | 2026-12-21 | d155aab |
| F18 spec | docs/superpowers/specs/2026-12-21-aegis-f18-scorers-benchmarks-design.md | 2026-12-21 | d155aab |
| F19 spec | docs/superpowers/specs/2026-12-21-aegis-f19-integrations-automations-design.md | 2026-12-21 | d155aab |
| F20 spec | docs/superpowers/specs/2026-12-21-aegis-f20-self-improvement-metrics-design.md | 2026-12-21 | d155aab |
| Bảng tiến độ này | docs/superpowers/specs/2026-12-22-aegis-software-factory-progress.md | 2026-12-22 | (commit này) |

## 4. Quyết định đã chốt (tóm tắt)

**User (2026-12-21) — D1–D7:** D1 tương thích Open Factory Spec v0.2.0 100%; D2 foreman là agent hội thoại; D3 definition lưu git + managed; D4 LLM judge khai báo được; D5 self-improvement tham số `definition_pr` | `console_proposal`; D6 runner label/setup/networkPolicy per factory; D7 giữ governance AEGIS (approval broker, budget, audit, capability, merge thuộc repo).

**Lead review (2026-12-21) — L1–L20** (đầy đủ: anchor §5.1). Đáng nhớ:

- **L2** `definition_snapshot_id` (`fdef_*`) là tên canonical toàn bộ 6 spec.
- **L4–L6** gate: `PrincipalID=system:foreman`, human được tự trả lời gate (decision-auth vẫn chặn agent); TTL 24h, expiry → reissue giữ `awaiting_gate`; `done` reopen được bằng follow-up.
- **L8** `imports/extends` defer **F15b** (OFS §4.1 optional capability, lỗi `E0410_IMPORT_UNRESOLVED`).
- **L19** improvement run không phải work item; `console_proposal` qua approval broker `factory.improvement`; F20 sở hữu `artifacts`.
- **L17** capability scope names (`factory.read`, `work_item.*`) **chưa enforce** v1 → follow-up.

## 5. Follow-up / nợ kỹ thuật (ngoài estimate, defer có chủ đích)

| # | Việc | Xuất phát | Kế hoạch |
|---|---|---|---|
| 1 | **F15b**: `imports/extends` resolution (git-hosted shared components; `warp/*` không có ngoài Warp) | L8 / F15 | sau F15 |
| 2 | Enforce capability scope names (`factory.read`, `work_item.*`) + permissions config | L17 / F19 | sau F16 |
| 3 | Router LLM classifier (`type: prompt/complexity`) | L11 / F17 | F18+ |
| 4 | Grounding injection vào prompt F17 | L12 / F17 | sau F17 |
| 5 | Preview URL serving (v1 chỉ record) | F20 | F20.1 |
| 6 | Retention / GC definition snapshot | F15 | sau F15 |
| 7 | GitHub App thay token tĩnh | F19 | sau F19 |
| 8 | GitLab / Azure DevOps / Teams / Jira adapters | F19 | sau v1 |
| 9 | Artifact blob shared storage/S3 cho HA | F20 | trước prod |

## 6. Rủi ro chính (từ 6 spec)

| Rủi ro | Ảnh hưởng | Giảm thiểu |
|---|---|---|
| Nested scope (stage groups) phức tạp | F16 runtime sai | goldens trước, feature flag nếu trượt |
| LLM judge bias / chi phí | F18 chất lượng + ngân sách | rubric cố định, sample rate, budget `scor:` cứng, transcript cap |
| Prompt injection vào judge | score sai | delimiter + system instruction, output chỉ nhận label |
| Self-improvement đề xuất sai | definition hỏng | không auto-apply; approval broker + PR review; audit |
| Snapshot/definition drift | work item bị reroute | pin `definition_snapshot_id`; không đọc active definition |
| Webhook spoof | tạo work item giả | verify HMAC fail-closed; delivery idempotency |

## 7. Việc tiếp theo (next actions)

1. Viết plan implement **F15** (writing-plans) → `docs/superpowers/plans/2026-12-22-aegis-f15-factory-definition.md`.
2. Implement F15 → đạt **M1**.
3. F16 → F17/F18 (song song khả thi) → F19 → F20.
4. **Sau mỗi phase**: cập nhật bảng §1, milestone §2, mục §8.

## 8. Lịch sử cập nhật

| Ngày | Nội dung |
|---|---|
| 2026-12-21 | Direction analysis (`164e276`) |
| 2026-12-21 | Contract anchor D1–D7 (`1c9ea2d`) |
| 2026-12-21 | 6 spec F15–F20 + lead review L1–L20 + R16–R29 (`d155aab`) |
| 2026-12-22 | Tạo file tiến độ tổng thể này |
| 2026-12-22 | Bổ sung kiến trúc học từ Microsoft AI Agent Platform (`microsoft_ai_agent_platform_vi.html`) vào spec F17–F20 và contract anchor (R30–R32): Tiered Isolation + Warm Pool + Egress Credential Broker + Hybrid Local/Cloud Router (F17); Deterministic Rubric + Trace→Golden Promotion + Practice DB Clone + Candidate Diff Mode (F18); Outbound DLP/Attribution + DB Admission Control + Legacy Intake (F19); Regression-Gated Candidate Eval F20→F18 + Full-Harness Optimization (F20) |

## 9. Cách cập nhật file này

- Đổi `⬜` → `🔄` khi bắt đầu phase, `🔄` → `✅` khi acceptance criteria của spec được tick đủ.
- Điền cột Plan (link tới plan file khi có), cập nhật dòng Milestones + ngày.
- Thêm dòng vào §8 mỗi lần cập nhật.

