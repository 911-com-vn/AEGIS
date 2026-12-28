#!/usr/bin/env node
/**
 * AEGIS Agent Report Archive Indexer & CLI Filter
 *
 * Usage:
 *   node docs/agent-reports/rebuild-index.mjs
 *   node docs/agent-reports/rebuild-index.mjs --list [--agent <name>] [--since YYYY-MM-DD] [--until YYYY-MM-DD]
 */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __filename = fileURLToPath(import.meta.url);
const REPORTS_ROOT = path.dirname(__filename);
const INDEX_PATH = path.join(REPORTS_ROOT, "INDEX.md");

const AGENT_META = {
  "dead-code-cleaner": {
    label: "Dead Code Cleaner",
    description: "Dọn dẹp dead code (CodeGraph + GitNexus + Design-Doc Gate)",
  },
  "security-reviewer": {
    label: "Security Reviewer",
    description: "Rà soát & vá lỗ hổng bảo mật fail-closed",
  },
  "perf-bottleneck-reviewer": {
    label: "Perf & Bottleneck Reviewer",
    description: "Tìm điểm nghẽn hiệu năng & tối ưu có benchmark Before/After",
  },
  "live-verifier": {
    label: "Independent Live Verifier",
    description: "Kiểm chứng & đo đạc độc lập trên hệ thống thật (Postgres EXPLAIN ANALYZE, live gatewayd, Docker, Vite)",
  },
};

function parseFrontmatter(content) {
  const match = content.match(/^---\r?\n([\s\S]*?)\r?\n---/);
  if (!match) return {};
  const data = {};
  for (const rawLine of match[1].split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;
    const idx = line.indexOf(":");
    if (idx === -1) continue;
    const key = line.slice(0, idx).trim();
    let val = line.slice(idx + 1).trim();
    if (
      (val.startsWith('"') && val.endsWith('"')) ||
      (val.startsWith("'") && val.endsWith("'"))
    ) {
      val = val.slice(1, -1);
    }
    data[key] = val;
  }
  return data;
}

function escapeCell(str) {
  return String(str || "—").replace(/\|/g, "\\|").replace(/\r?\n/g, " ");
}

function loadReports() {
  const reports = [];
  const entries = fs.readdirSync(REPORTS_ROOT, { withFileTypes: true });
  for (const entry of entries) {
    if (!entry.isDirectory() || entry.name.startsWith(".")) continue;
    const agentDir = path.join(REPORTS_ROOT, entry.name);
    const files = fs
      .readdirSync(agentDir, { withFileTypes: true })
      .filter((f) => f.isFile() && f.name.endsWith(".md"));

    for (const file of files) {
      const fullPath = path.join(agentDir, file.name);
      const raw = fs.readFileSync(fullPath, "utf8");
      const fm = parseFrontmatter(raw);
      const agent = fm.agent || entry.name;
      const timestamp = fm.timestamp || file.name.slice(0, 15);
      const date = fm.date || timestamp.slice(0, 10);
      reports.push({
        agent,
        dir: entry.name,
        file: file.name,
        relPath: `./${entry.name}/${file.name}`,
        timestamp,
        date,
        title: fm.title || file.name.replace(/\.md$/, ""),
        scope: fm.scope || "—",
        status: fm.status || "recorded",
        pr: fm.pr || "",
        prUrl: fm.pr_url || "",
        branch: fm.branch || "—",
        commit: fm.commit || "—",
        summary: fm.summary || "—",
      });
    }
  }

  // Sort newest first (descending by ISO timestamp, fallback filename)
  reports.sort((a, b) => {
    const cmp = b.timestamp.localeCompare(a.timestamp);
    return cmp !== 0 ? cmp : b.file.localeCompare(a.file);
  });
  return reports;
}

function formatPR(r) {
  if (r.pr && r.prUrl) return `[#${r.pr}](${r.prUrl})`;
  if (r.pr) return `#${r.pr}`;
  return "—";
}

function formatStatus(status) {
  const map = {
    merged: "✅ merged",
    pr_open: "🟡 pr_open",
    audit_only: "📋 audit_only",
    verified: "✅ verified",
    partial: "🟠 partial",
    failed: "🔴 failed",
    blocked: "🔴 blocked",
  };
  return map[status] || status;
}

function renderIndex(reports) {
  const byAgent = new Map();
  for (const key of Object.keys(AGENT_META)) byAgent.set(key, []);
  for (const r of reports) {
    if (!byAgent.has(r.agent)) byAgent.set(r.agent, []);
    byAgent.get(r.agent).push(r);
  }

  const lines = [];
  lines.push("# AEGIS Agent Activity Reports — Master Index");
  lines.push("");
  lines.push(
    "> Kho lưu trữ toàn bộ báo cáo hoạt động của các specialist agent AEGIS, tự động tổng hợp theo **thời gian** và **loại agent**."
  );
  lines.push(
    "> Chạy `node docs/agent-reports/rebuild-index.mjs` sau khi thêm báo cáo mới (hoặc dùng `--list --agent <name> --since YYYY-MM-DD` để lọc nhanh từ terminal)."
  );
  lines.push("");

  // Overview stats
  lines.push("## Tổng quan (Overview)");
  lines.push("");
  lines.push("| Loại Agent | Số lần chạy | Lần chạy gần nhất | Thư mục |");
  lines.push("|---|---:|---|---|");
  for (const [agentKey, list] of byAgent.entries()) {
    const meta = AGENT_META[agentKey] || { label: agentKey };
    const latest = list.length > 0 ? `\`${list[0].timestamp}\`` : "Chưa có";
    lines.push(
      `| **${meta.label}** (\`${agentKey}\`) | ${list.length} | ${latest} | \`docs/agent-reports/${agentKey}/\` |`
    );
  }
  lines.push("");

  // Section 1: Chronological Timeline
  lines.push("## 1. Theo thời gian (Chronological Timeline — Mới nhất trước)");
  lines.push("");
  if (reports.length === 0) {
    lines.push("_Chưa có báo cáo nào được ghi nhận._");
  } else {
    lines.push(
      "| Thời gian | Loại Agent | Phạm vi | Tóm tắt kết quả | PR | Trạng thái | Báo cáo |"
    );
    lines.push("|---|---|---|---|---|---|---|");
    for (const r of reports) {
      const label = (AGENT_META[r.agent] && AGENT_META[r.agent].label) || r.agent;
      lines.push(
        `| \`${escapeCell(r.timestamp)}\` | **${escapeCell(label)}** | ${escapeCell(r.scope)} | ${escapeCell(r.summary)} | ${formatPR(r)} | ${formatStatus(r.status)} | [${r.file}](${r.relPath}) |`
      );
    }
  }
  lines.push("");

  // Section 2: Grouped by Agent Type
  lines.push("## 2. Theo loại Agent (By Agent Type)");
  lines.push("");
  for (const [agentKey, list] of byAgent.entries()) {
    const meta = AGENT_META[agentKey] || { label: agentKey, description: "" };
    lines.push(`### ${meta.label} (\`${agentKey}\`)`);
    if (meta.description) {
      lines.push(`_${meta.description}_`);
    }
    lines.push("");
    if (list.length === 0) {
      lines.push("_Chưa có báo cáo nào._");
    } else {
      lines.push("| Thời gian | Phạm vi | Tóm tắt kết quả | PR | Trạng thái | Báo cáo |");
      lines.push("|---|---|---|---|---|---|");
      for (const r of list) {
        lines.push(
          `| \`${escapeCell(r.timestamp)}\` | ${escapeCell(r.scope)} | ${escapeCell(r.summary)} | ${formatPR(r)} | ${formatStatus(r.status)} | [${r.file}](${r.relPath}) |`
        );
      }
    }
    lines.push("");
  }

  // Section 3: Conventions & CLI Filter
  lines.push("## 3. Quy chuẩn lưu trữ & Tra cứu nhanh");
  lines.push("");
  lines.push(
    "- **Đường dẫn file:** `docs/agent-reports/<agent-name>/<YYYY-MM-DD>_<HHMM>_<slug>.md`"
  );
  lines.push(
    "- **YAML Frontmatter bắt buộc:** `agent`, `timestamp` (ISO-8601), `date`, `title`, `scope`, `status` (`merged` | `pr_open` | `audit_only` | `blocked`), `pr`, `pr_url`, `branch`, `commit`, `summary`."
  );
  lines.push("- **Tra cứu nhanh từ terminal:**");
  lines.push("  ```powershell");
  lines.push("  # Xem tất cả báo cáo theo thời gian");
  lines.push("  node docs/agent-reports/rebuild-index.mjs --list");
  lines.push("  # Lọc theo loại agent");
  lines.push("  node docs/agent-reports/rebuild-index.mjs --list --agent security-reviewer");
  lines.push("  # Lọc theo khoảng ngày");
  lines.push("  node docs/agent-reports/rebuild-index.mjs --list --since 2026-12-28 --until 2026-12-31");
  lines.push("  ```");
  lines.push("");

  return lines.join("\n");
}

function main() {
  const args = process.argv.slice(2);
  const reports = loadReports();

  if (args.includes("--list")) {
    const getArg = (flag) => {
      const idx = args.indexOf(flag);
      return idx !== -1 && args[idx + 1] ? args[idx + 1] : null;
    };
    const agentFilter = getArg("--agent");
    const sinceFilter = getArg("--since");
    const untilFilter = getArg("--until");

    const filtered = reports.filter((r) => {
      if (agentFilter && r.agent !== agentFilter) return false;
      if (sinceFilter && r.date < sinceFilter) return false;
      if (untilFilter && r.date > untilFilter) return false;
      return true;
    });

    if (filtered.length === 0) {
      console.log("No matching agent reports found.");
      return;
    }
    for (const r of filtered) {
      const prText = r.pr ? `PR #${r.pr}` : "no-PR";
      console.log(
        `${r.timestamp} | ${r.agent.padEnd(24)} | ${r.status.padEnd(10)} | ${prText.padEnd(8)} | ${r.summary} -> docs/agent-reports/${r.dir}/${r.file}`
      );
    }
    return;
  }

  const md = renderIndex(reports);
  fs.writeFileSync(INDEX_PATH, md, "utf8");
  console.log(`Updated ${INDEX_PATH} (${reports.length} reports indexed).`);
}

main();
