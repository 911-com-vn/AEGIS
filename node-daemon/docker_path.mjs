// node-daemon/docker_path.mjs -- host -> Docker daemon bind-mount paths.
//
// On Windows, AEGIS talks to docker-ce running inside WSL2 Ubuntu
// (tcp://127.0.0.1:2375, bound only on loopback). The Docker DAEMON resolves
// bind-mount sources in its own Linux filesystem, so a Windows path such as
// `C:\AEGIS` would be created as an empty Linux directory named `C:\AEGIS`.
// WSL2 exposes Windows drives under /mnt/<lowercase-drive>, so translate the
// source side of each -v spec before handing argv to `docker`.
//
// POSIX hosts, and specs already expressed as WSL paths (/mnt/c/...), are
// returned unchanged. Pure and platform-injectable for tests.

const WIN_DRIVE_PREFIX_RE = /^([A-Za-z]):([/\\][^:]*)/;

/** Translate one Windows host path to its WSL2 path (no-op elsewhere). */
export function dockerHostPath(raw, { platform = process.platform, wslRoot = '/mnt' } = {}) {
  if (platform !== 'win32' || typeof raw !== 'string') return raw;
  const m = WIN_DRIVE_PREFIX_RE.exec(raw);
  if (!m) return raw;
  const drive = m[1].toLowerCase();
  const path = m[2].replace(/\\/g, '/');
  return `${wslRoot.replace(/\/+$/, '')}/${drive}${path}${raw.slice(m[0].length)}`;
}

/**
 * Translate the source side of one `src:dst[:mode]` bind-mount spec.
 * Already-Linux specs (`/mnt/c/...`, `/var/data/...`) pass through untouched.
 */
export function dockerMountSpec(spec, opts = {}) {
  if (typeof spec !== 'string' || (opts.platform ?? process.platform) !== 'win32') return spec;
  return dockerHostPath(spec, opts);
}

/** Translate a `spec|spec|...` list (the claudeConfigMount form). */
export function dockerMountList(list, opts = {}) {
  if (typeof list !== 'string' || !list) return list;
  return list.split('|').filter(Boolean).map((m) => dockerMountSpec(m, opts)).join('|');
}
