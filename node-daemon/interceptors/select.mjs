// node-daemon/interceptors/select.mjs — which interceptor strategy an engine
// gets, and which of those strategies the daemon can actually RUN.
//
// Two different questions, deliberately answered by two different functions:
//
//   selectInterceptor(engine)  CAPABILITY. What strategy fits this engine, and
//                              what can that strategy do (inject / block).
//                              docs/architecture/interceptor-matrix.md mirrors
//                              this table and tests/integration/
//                              interceptor_matrix_test.mjs enforces it.
//
//   planDispatch(engine)       EXECUTION. What the daemon will actually do on
//                              the next dispatch, including the fallback when
//                              the declared strategy is not deployed.
//
// Why the second exists: the matrix was green, its test passed, and the daemon
// still ran `wrapper` for every engine because nothing ever called
// selectInterceptor. A table that describes intent while the runtime does
// something else is worse than no table - it reads as evidence. planDispatch is
// the single place the daemon asks, and tests/integration/dispatch_plan_test.mjs
// binds the two together so they cannot drift again.

const PROXY_URL = 'http://127.0.0.1:18080/proxy';

/**
 * The strategy table. Capability only - see planDispatch for deployment.
 * @param {string} engine
 */
export function selectInterceptor(engine) {
  switch (engine) {
    case 'claude':
      return { strategy: 'hook', env: {}, can_inject: true, can_block: false };
    case 'codex':
    case 'qodercli':
    case 'opencode':
    case 'agy':
      return {
        strategy: 'proxy', flavor: 'openai',
        env: { OPENAI_BASE_URL: PROXY_URL },
        can_inject: true, can_block: true,
      };
    case 'anthropic-apikey':
      return {
        strategy: 'proxy', flavor: 'anthropic',
        env: { ANTHROPIC_BASE_URL: PROXY_URL },
        can_inject: true, can_block: true,
      };
    default:
      return { strategy: 'wrapper', env: {}, can_inject: false, can_block: false };
  }
}

/**
 * Strategies the daemon can actually run today.
 *
 * `wrapper` - always available: it parses the agent's stdout, which every
 *             engine produces.
 *
 * `hook`    - available since claude staging installs the hooks (see
 *             claude_staging.mergeClaudeHooks). Partial on purpose: the
 *             UserPromptSubmit hook injects the grounding dossier and works
 *             end to end today, while a hook-originated EVENT (Stop ->
 *             turn_event) is only written to AEGIS_HOOK_LOG inside the
 *             container and is not yet routed into the envelope. See
 *             "Open wiring" in the design doc.
 *
 * `proxy`   - deliberately NOT deployed, for two independent reasons:
 *             1. startProxy() has no production caller; nothing listens on
 *                18080.
 *             2. PROXY_URL is 127.0.0.1, which inside a container is the
 *                container itself. A container-placed engine would need
 *                host.docker.internal or the bridge gateway instead. Four of
 *                the five proxy engines (codex, qodercli, opencode, agy) are
 *                container- or host-placed, so this is not a detail.
 * Applying that env today would break every codex run, which is exactly why
 * planDispatch refuses to forward the env of an undeployed strategy.
 */
export const DEPLOYED_STRATEGIES = Object.freeze(new Set(['wrapper', 'hook']));

/**
 * What the daemon will actually do for this engine on the next dispatch.
 *
 * Never throws and never returns an undeployed strategy, so a caller cannot
 * accidentally act on a declaration the runtime cannot honour.
 *
 * @param {string} engine
 * @returns {{engine: string, strategy: string, declaredStrategy: string,
 *            deployed: boolean, fallback: string|null, note: string|null,
 *            env: Record<string,string>, can_inject: boolean, can_block: boolean, flavor?: string}}
 */
export function planDispatch(engine) {
  const declared = selectInterceptor(engine);
  if (DEPLOYED_STRATEGIES.has(declared.strategy)) {
    return { ...declared, engine, declaredStrategy: declared.strategy, deployed: true, fallback: null, note: null };
  }
  // Fall back to the wrapper WITHOUT the declared strategy's env. The env is
  // the dangerous half: OPENAI_BASE_URL pointing at a proxy nobody runs turns
  // a working engine into one that fails every model call.
  const fallback = selectInterceptor('__undeployed_fallback__');
  return {
    ...fallback,
    engine,
    declaredStrategy: declared.strategy,
    deployed: false,
    fallback: declared.strategy,
    note: `engine "${engine}" declares the "${declared.strategy}" strategy, which this daemon does not deploy; running "${fallback.strategy}" instead`,
  };
}
