// node-daemon/system_wave_e.mjs — F17-Δ15 #171, #175, #176, #178, #179, #183, #185, #187, #194, #198.

// #171: Screencast pacing gate.
export function shouldSendScreencastFrame(lastSentMs, nowMs, maxFps = 2) {
  const minInterval = 1000 / Math.max(0.1, maxFps);
  return nowMs - lastSentMs >= minInterval;
}

// #175: DOM settle predicate.
export function isPageSettled({ pendingRequests = 0, quietMs = 0, minQuietMs = 300 } = {}) {
  return pendingRequests === 0 && quietMs >= minQuietMs;
}

// #176: Browser element note formatter.
export function formatElementNote(selector, note) {
  return `[element ${selector}] ${String(note ?? '').trim()}`;
}

// #178: Bounded tab crash recovery decision.
export function shouldRespawnRenderer(crashesInWindow, maxCrashes = 3) {
  return crashesInWindow < maxCrashes;
}

// #179: Unsent input preservation snapshot.
export function preserveUnsentText(map, tabId, text) {
  if (text) map.set(tabId, text);
  else map.delete(tabId);
}

// #183: Remote catalog cache entry freshness.
export function isCatalogFresh(fetchedAtMs, nowMs, ttlMs = 60_000) {
  return nowMs - fetchedAtMs < ttlMs;
}

// #185: WSL pane root mapping key.
export function wslPaneRootKey(distro, paneId) {
  return `${distro}:${paneId}`;
}

// #187: Keep-awake assertion only when active runs > 0.
export function shouldKeepAwake(activeRuns) {
  return activeRuns > 0;
}

// #194: Headless Cursor MCP disabled guard.
export function warnIfCursorHeadlessMcpDisabled({ engine, headless, mcpCount }) {
  if (String(engine).toLowerCase() === 'cursor' && headless && mcpCount > 0) {
    return 'cursor_headless_mcp_disabled';
  }
  return null;
}

// #198: Flag synchronous FS calls occurring in the hot loop.
export function isDisallowedSyncFsCall(stackOrName) {
  return /(?:readFileSync|writeFileSync|statSync|readdirSync)/.test(String(stackOrName ?? ''));
}
