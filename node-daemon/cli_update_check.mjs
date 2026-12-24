// node-daemon/cli_update_check.mjs — F17-Δ13 #190:
// Report available CLI updates without auto-updating mid-run.
import { compareSemver } from './runtime_blocklist.mjs';

export function checkCliUpdateAvailable({ engine, currentVersion, latestVersion }) {
  if (!currentVersion || !latestVersion) return { updateAvailable: false, engine };
  return {
    engine,
    currentVersion,
    latestVersion,
    updateAvailable: compareSemver(currentVersion, latestVersion) < 0,
    autoUpdate: false,
  };
}
