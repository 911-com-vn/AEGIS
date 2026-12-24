// node-daemon/executors/emulator_sidecar.mjs — F21+ #98:
// Opt-in Android/iOS emulator control gate via runner label `cap:emulator`.

export const EMULATOR_REQUIRED_LABEL = 'cap:emulator';

export function isEmulatorAllowed(labels = []) {
  return Array.isArray(labels) && labels.some((l) => String(l).trim().toLowerCase() === EMULATOR_REQUIRED_LABEL);
}
