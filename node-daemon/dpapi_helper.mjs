// node-daemon/dpapi_helper.mjs — F17-Δ7 #42:
// Guard against PowerShell Add-Type DPAPI calls under Constrained Language Mode
// (adapted from Orca `windows-dpapi/current-user-unprotect.ts`).

export function selectWindowsDpapiBackend({ hasNativeAddon = false, languageMode = 'FullLanguage' } = {}) {
  if (hasNativeAddon) return { backend: 'native', ok: true };
  if (String(languageMode) !== 'FullLanguage') {
    return {
      backend: 'unavailable',
      ok: false,
      error: 'dpapi_unavailable: PowerShell Add-Type blocked under ConstrainedLanguage; install native addon or set AEGIS_KEYRING_KEY',
    };
  }
  return { backend: 'powershell_fallback', ok: true };
}
