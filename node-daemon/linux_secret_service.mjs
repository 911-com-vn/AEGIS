// node-daemon/linux_secret_service.mjs — F17-Δ9 #43:
// Detect whether Linux Secret Service D-Bus session bus is available.

export function checkLinuxSecretService(env = process.env) {
  const addr = env.DBUS_SESSION_BUS_ADDRESS || '';
  if (!addr) {
    return { available: false, hint: 'DBUS_SESSION_BUS_ADDRESS unset; unlock keyring or provide AEGIS_KEYRING_KEY' };
  }
  return { available: true, hint: null };
}
