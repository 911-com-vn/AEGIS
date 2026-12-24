// node-daemon/agy_env_sanitizer.mjs — F17-Δ6 #4:
// Windows case-insensitive duplicate env scrubbing and leaked auth cleanup
// for Antigravity (`agy`) ACP launches (adapted from Orca
// `antigravity-acp-environment-sanitizer.ts` & `antigravity-acp-launch-spec.ts`).

const AUTH_KEYS_BY_METHOD = {
  'gemini-api-key': new Set(['GEMINI_API_KEY', 'GOOGLE_GEMINI_BASE_URL']),
  'agent-platform': new Set([
    'GOOGLE_APPLICATION_CREDENTIALS',
    'GOOGLE_CLOUD_PROJECT',
    'GOOGLE_CLOUD_LOCATION',
    'GOOGLE_CLOUD_QUOTA_PROJECT',
    'CLOUDSDK_CORE_PROJECT',
  ]),
};

export function isCrashpadPipeEnvKey(key) {
  return String(key).toUpperCase().startsWith('CHROME_CRASHPAD_PIPE_NAME');
}

export function scrubAgyEnvironment(env, { inherited = {}, authMethod = null, platform = process.platform } = {}) {
  const out = { ...env };
  const kept = authMethod ? AUTH_KEYS_BY_METHOD[authMethod] : undefined;
  const allKeys = new Set([...Object.keys(out), ...Object.keys(inherited)]);
  const removed = [];

  for (const key of allKeys) {
    const norm = platform === 'win32' ? key.toUpperCase() : key;
    const dupUpdater = platform === 'win32' && norm === 'AGY_CLI_DISABLE_AUTO_UPDATE' && key !== 'AGY_CLI_DISABLE_AUTO_UPDATE';
    const leakedAuth =
      !kept?.has(norm) &&
      (norm === 'GEMINI_API_KEY' ||
        norm === 'GCLOUD_PROJECT' ||
        norm === 'CLOUDSDK_CORE_PROJECT' ||
        norm.startsWith('GOOGLE_') ||
        norm.startsWith('AGY_ACP_'));
    if (dupUpdater || isCrashpadPipeEnvKey(key) || leakedAuth) {
      if (Object.hasOwn(out, key)) {
        delete out[key];
        removed.push(key);
      }
    }
  }
  return { env: out, removed };
}
