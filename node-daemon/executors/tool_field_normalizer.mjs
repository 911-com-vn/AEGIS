// node-daemon/executors/tool_field_normalizer.mjs — F17-Δ7 #9:
// Normalize command/cwd/output/exitCode spelling variants across ACP servers
// (adapted from Orca `antigravity-dialect.ts`).

export function normalizeToolInput(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return raw;
  const command = raw.CommandLine ?? raw.command_line ?? raw.commandLine ?? raw.command;
  const cwd = raw.Cwd ?? raw.WorkingDirectory ?? raw.working_dir ?? raw.workingDir ?? raw.cwd;
  if (command === undefined && cwd === undefined) return raw;
  const out = { ...raw };
  if (command !== undefined) out.command = String(command);
  if (cwd !== undefined) out.cwd = String(cwd);
  return out;
}

export function normalizeToolOutput(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return raw;
  const stdout = raw.combinedOutput ?? raw.combined_output ?? raw.stdout;
  const exitCode = raw.exitCode ?? raw.exit_code;
  if (stdout === undefined && exitCode === undefined) return raw;
  const out = { ...raw };
  if (stdout !== undefined) out.stdout = String(stdout);
  if (exitCode !== undefined && Number.isFinite(Number(exitCode))) out.exitCode = Number(exitCode);
  return out;
}
