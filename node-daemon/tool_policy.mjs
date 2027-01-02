// node-daemon/tool_policy.mjs - enforce an AllowedTools / DisallowedTools policy
// at the ENGINE-CLI boundary for restricted profiles (read-only), not only in
// a platform proxy.
//
// Adopted from Agent Orchestrator, whose LaunchConfig carries AllowedTools and
// DisallowedTools and documents the invariant:
//
//   "They are the enforced read-only guarantee the reviewer relies on:
//    bypassPermissions ignores both lists, so a restricted launch must leave
//    Permissions off bypass."
//
// Pushing the policy INTO the CLI matters because a proxy can be bypassed, but
// the agent's own permission system is the last line the agent itself obeys.
// The fail-safe direction is therefore the same as AO: a restricted profile on
// an engine with no verified native tool restriction must NOT run unrestricted
// - it is refused, loudly, at dispatch time.
//
// CLI flags are VERIFIED, not assumed (run on 2026-09-13):
//   claude        2.1.270 : --allowedTools <tools...> / --disallowedTools <tools...> / --permission-mode
//   codex exec    0.153.4 : --sandbox <read-only|workspace-write|danger-full-access>
//   agy/qodercli          : no verified native tool-restriction mechanism
//   deepseek (api)        : no CLI at all

// Profiles that MUST run with a restricted tool policy.
export const RESTRICTED_PROFILES = Object.freeze(new Set(["readonly"]));

//
// Per-engine capability now lives IN the engine matrix (engineCapabilities),
// not here - item 7 removed this parallel table so an engine's capability is a
// single row, not a scattered map. This module only translates a policy to argv
// given what the engine declares it can do (toolRestriction).
//
import { engineCapabilities } from './executors/engine_matrix.mjs';
import { evaluateReadOnlyShellCommand } from './readonly_shell_policy.mjs';

//
// Default tool names denied by the readonly profile. A write or destructive
// tool is never on an allowlist that is meant to be read-only. Operator may
// override via AEGIS_READONLY_DISALLOWED_TOOLS.
//
export function readonlyDisallowedTools(env = process.env) {
  const raw = env.AEGIS_READONLY_DISALLOWED_TOOLS || "Edit,Write,MultiEdit,NotebookEdit";
  return raw.split(",").map((s) => s.trim()).filter(Boolean);
}

// Tool names whose input is a shell command line; blocking Edit/Write alone leaves them able to mutate.
const SHELL_TOOLS = new Set(['bash', 'shell', 'sh', 'run_shell_command', 'run_command', 'execute_command', 'exec', 'terminal', 'local_shell']);
const COMMAND_KEYS = ['command', 'cmd', 'script', 'commandLine', 'command_line'];

// The command line a shell tool would run, or null when none can be inspected. An argv
// array is judged as a command line, so a wrapper is refused; only [shell, -c, script] is unwrapped.
function shellCommandOf(toolInput) {
  if (typeof toolInput === 'string') return toolInput;
  if (!toolInput || typeof toolInput !== 'object') return null;
  for (const key of COMMAND_KEYS) {
    const v = toolInput[key];
    if (typeof v === 'string') return v;
    if (Array.isArray(v) && v.every((x) => typeof x === 'string')) {
      return v.length >= 3 && /^-[a-z]*c$/.test(v[1]) ? v.slice(2).join(' ') : v.join(' ');
    }
  }
  return null;
}

// Decide one tool call against a policy (null = no restriction): disallowedTools are denied
// outright and every shell command goes through the 4-layer read-only evaluator, fail-closed. Pure.
export function evaluateToolUse(policy, toolName, toolInput = {}, opts = {}) {
  if (!policy) return { ok: true, reason: '' };
  const name = String(toolName ?? '').trim();
  if ((policy.disallowedTools ?? []).includes(name)) {
    return { ok: false, reason: `tool "${name}" is not permitted by the restricted "${policy.profile}" profile` };
  }
  if (!SHELL_TOOLS.has(name.toLowerCase())) return { ok: true, reason: '' };
  const command = shellCommandOf(toolInput);
  if (command === null) {
    return { ok: false, reason: `a shell tool with no inspectable command is not permitted by the restricted "${policy.profile}" profile` };
  }
  const r = evaluateReadOnlyShellCommand(command, opts);
  return { ok: r.allowed, reason: r.reason };
}

//
// A restricted profile maps to a concrete policy per engine.
// Returns null for any non-restricted profile (no restriction to apply).
//
export function policyForProfile(profile, env = process.env) {
  if (!profile || !RESTRICTED_PROFILES.has(profile)) return null;
  return { profile: profile, disallowedTools: readonlyDisallowedTools(env), sandbox: "read-only" };
}

//
// Translate a policy into CLI argv for a specific engine. Pure.
//
// policy: null means no restriction, so nothing is passed. A non-null policy
// is only produced for a RESTRICTED profile, so this is the fail-safe gate.
//
export function resolveEnginePolicy(engine, policy) {
  if (!policy) return { ok: true, args: [] };
  // Ask the ENGINE what it can do (AO intent: the capability sits on the
  // engine, not in an omni map). toolRestriction is allow+deny | sandbox | none.
  const mode = engineCapabilities(engine).toolRestriction;
  if (!mode || mode === "none") {
    return {
      ok: false,
      reason: "engine \"" + engine + "\" cannot enforce the restricted \"" + policy.profile + "\" profile - refusing to run it unrestricted (AO fail-closed invariant)",
    };
  }
  if (mode === "allow+deny") {
    const args = [];
    if (policy.disallowedTools.length) args.push("--disallowedTools", ...policy.disallowedTools);
    if (policy.allowedTools && policy.allowedTools.length) args.push("--allowedTools", ...policy.allowedTools);
    if (!args.length) return { ok: false, reason: "restricted profile \"" + policy.profile + "\" produced no deny/allow list for " + engine };
    return { ok: true, args: args };
  }
  if (mode === "sandbox") {
    if (!policy.sandbox) return { ok: false, reason: "sandbox engine " + engine + " needs a sandbox mode for the restricted profile" };
    return { ok: true, args: ["--sandbox", policy.sandbox] };
  }
  return { ok: false, reason: "unknown tool capability for " + engine };
}
