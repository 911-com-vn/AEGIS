// node-daemon/readonly_shell_policy.mjs - 4-layer read-only shell command
// evaluator for restricted profiles (readonly / blind_review): blocking only
// Edit/Write leaves Bash able to mutate. Fail-closed: anything unrecognised is refused.
//   L1  no shell control / chaining / redirection / subshell operators
//   L2  strict read-only command allowlist + mutating/exec flag denylist
//   L3  Windows dual-shell intersection: on win32 the POSIX sh analyzer AND the PowerShell
//       analyzer must BOTH classify the command as read-only
//   L4  refusal reasons use static rule labels only, never the command text,
//       so a secret in the command can never be echoed back

const GIT_SUBCOMMANDS = new Set(['status', 'diff', 'log', 'show', 'branch', 'rev-parse']);
const SIMPLE_COMMANDS = new Set(['ls', 'cat', 'head', 'tail', 'rg', 'grep', 'find', 'pwd', 'wc', 'stat']);
// PowerShell is case-insensitive, so these are compared lower-case. The allowlist itself
// stays the POSIX command set (PowerShell's cat/ls/grep/head/tail aliases are the same ones).
const PS_DENIED = new Set(['set-content', 'remove-item', 'invoke-expression', 'iex', 'out-file']);
// [label, pattern] per command - the label is static, the matched text is never reported.
const GIT_DENY = [['--ext-diff', /^--ext-diff(=|$)/], ['--textconv', /^--textconv(=|$)/], ['--output', /^--output(=|$)/]];
const ARG_DENY = {
  find: [['find -exec', /^-exec(dir)?$/], ['find -delete', /^-delete$/], ['find -fprint', /^-f(print0?|printf|ls)$/], ['find -ok', /^-ok(dir)?$/]],
  rg: [['--pre', /^--pre(=|$)/], ['--hostname-bin', /^--hostname-bin(=|$)/]], // both run an arbitrary command
};
const GH_API_MUTATING = /^(?:-X|--method|-f|-F)$/;
// git branch lists with one of these; without one a positional argument creates a branch.
const BRANCH_LISTING = /^(?:--list|-l|--contains|--no-contains|--merged|--no-merged|--points-at)$/;
const BRANCH_MUTATING = /^(?:-[dDmMcCuu]$|--delete|--move|--copy|--edit-description|--set-upstream-to|--unset-upstream|--track|--create-reflog|--force)$/;
const POSIX_CONTROLS = new Set([';', '&', '|', '>', '<', '`']);
const PS_CONTROLS = new Set([';', '&', '|', '>', '<', '`', '(', ')', '{', '}', '[', ']']);
// Control characters / Unicode line separators are tokenized differently by different shells.
const CONTROL_CHARS = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f\u0085\u2028\u2029]/;

const allow = () => ({ ok: true, allowed: true, layer: 0, reason: '' });
const deny = (layer, label) => ({ ok: false, allowed: false, layer, reason: `read-only shell policy: ${label} is not permitted` });

// Split a command line the way its shell does, refusing any control operator
// outside single quotes (and $() / ${} / backtick inside double quotes).
// `backslash` enables POSIX escaping; PowerShell has none. Returns the tokens,
// or the static label of the operator found (never text from the command).
function tokenize(command, { backslash, controls }) {
  const tokens = [];
  let cur = '';
  let open = false;
  let quote = null;
  const fail = (label) => ({ error: label });
  const expansion = (c, n) => c === '$' && (n === '(' || n === '{');
  for (let i = 0; i < command.length; i++) {
    const c = command[i];
    const n = command[i + 1];
    if (c === '\n' || c === '\r') return fail('a newline');
    if (quote === "'") {
      if (c === "'") quote = null; else cur += c;
      continue;
    }
    if (quote === '"') {
      if (c === '"') { quote = null; continue; }
      if (c === '`' || expansion(c, n)) return fail(c === '`' ? 'a backtick' : 'a $() / ${} expansion');
      if (backslash && c === '\\' && n !== undefined && '"\\$`'.includes(n)) { cur += n; i++; continue; }
      cur += c;
      continue;
    }
    if (backslash && c === '\\') {
      if (n === undefined) return fail('a trailing backslash');
      cur += n;
      i++;
      continue;
    }
    if (c === "'" || c === '"') { quote = c; open = true; continue; }
    if (c === ' ' || c === '\t') {
      if (open) { tokens.push(cur); cur = ''; open = false; }
      continue;
    }
    if (controls.has(c)) return fail(`shell operator "${c}"`);
    if (expansion(c, n)) return fail('a $() / ${} expansion');
    cur += c;
    open = true;
  }
  if (quote) return fail('an unterminated quote');
  if (open) tokens.push(cur);
  return { tokens };
}

/** L2 on a token list. @returns {string} '' when read-only, else a static reason. */
function checkCommand(cmd, args) {
  if (cmd === 'git') {
    if (args[0] === '-c') return '"git -c"';
    const [sub, ...rest] = args;
    if (!GIT_SUBCOMMANDS.has(sub)) return 'a command outside the read-only allowlist';
    for (const [label, re] of GIT_DENY) if (rest.some((a) => re.test(a))) return `flag "${label}" for git`;
    if (sub === 'branch') {
      if (rest.some((a) => BRANCH_MUTATING.test(a))) return 'a mutating "git branch" flag';
      const positional = rest.filter((a) => !a.startsWith('-'));
      if (positional.length && !rest.some((a) => BRANCH_LISTING.test(a))) return '"git branch" without a listing flag';
    }
    return '';
  }
  if (cmd === 'node') return args.length === 1 && args[0] === '--version' ? '' : 'anything but "node --version"';
  if (cmd === 'go') return args.length === 1 && args[0] === 'version' ? '' : 'anything but "go version"';
  if (cmd === 'gh' && args[0] === 'api') return args.some((a) => GH_API_MUTATING.test(a)) ? '"gh api" with -X/--method/-f/-F' : '"gh api"';
  if (cmd === 'sed' && args.some((a) => /^-i|^--in-place(=|$)/.test(a))) return '"sed -i"';
  for (const [label, re] of ARG_DENY[cmd] ?? []) {
    if (args.some((a) => re.test(a))) return `flag "${label}"`;
  }
  return SIMPLE_COMMANDS.has(cmd) ? '' : 'a command outside the read-only allowlist';
}

function analyze(command, shell) {
  if (typeof command !== 'string' || !command.trim()) return deny(1, 'an empty or non-string command');
  if (CONTROL_CHARS.test(command)) return deny(1, 'a control character');
  const scan = tokenize(command, { backslash: shell === 'sh', controls: shell === 'sh' ? POSIX_CONTROLS : PS_CONTROLS });
  if (scan.error) return deny(1, scan.error);
  if (!scan.tokens.length) return deny(1, 'an empty command');
  // PowerShell resolves command names case-insensitively; sh does not.
  const [word, ...args] = scan.tokens;
  const cmd = shell === 'powershell' ? word.toLowerCase() : word;
  if (shell === 'powershell' && PS_DENIED.has(cmd)) return deny(2, `the PowerShell command "${cmd}"`);
  const reason = checkCommand(cmd, args);
  return reason ? deny(2, reason) : allow();
}

/** L1+L2 for POSIX sh/bash. */
export function analyzePosixShellCommand(command) {
  return analyze(command, 'sh');
}

/** L1+L2 for PowerShell (subexpressions, call operator, pipelines, cmdlets). */
export function analyzePowerShellCommand(command) {
  return analyze(command, 'powershell');
}

// L3: classify a shell command for a read-only profile. `platform` defaults to
// the running one; the result is { ok, allowed, layer, reason }.
export function evaluateReadOnlyShellCommand(command, { platform = process.platform } = {}) {
  const sh = analyzePosixShellCommand(command);
  if (platform !== 'win32') return sh;
  // Dual-shell intersection: one analyzer accepting is never enough on Windows.
  const powershell = analyzePowerShellCommand(command);
  return !sh.ok ? sh : !powershell.ok ? powershell : allow();
}
