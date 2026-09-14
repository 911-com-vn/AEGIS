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

//
// Default tool names denied by the readonly profile. A write or destructive
// tool is never on an allowlist that is meant to be read-only. Operator may
// override via AEGIS_READONLY_DISALLOWED_TOOLS.
//
export function readonlyDisallowedTools(env = process.env) {
  const raw = env.AEGIS_READONLY_DISALLOWED_TOOLS || "Edit,Write,MultiEdit,NotebookEdit";
  return raw.split(",").map((s) => s.trim()).filter(Boolean);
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
