// node-daemon/account_drift.mjs — F17-Δ7 #20:
// Detect account drift / email mismatch after a re-login
// (adapted from Orca `native-account-drift.ts`).

export function detectAccountDrift(expected, actual) {
  const norm = (s) => String(s ?? '').trim().toLowerCase();
  const expEmail = norm(expected?.email);
  const actEmail = norm(actual?.email);
  const expId = norm(expected?.accountId);
  const actId = norm(actual?.accountId);

  if (expId && actId && expId !== actId) {
    return { drifted: true, reason: 'account_id_mismatch', expected: expected.accountId, actual: actual.accountId };
  }
  if (expEmail && actEmail && expEmail !== actEmail) {
    return { drifted: true, reason: 'email_mismatch', expected: expected.email, actual: actual.email };
  }
  return { drifted: false, reason: 'ok' };
}
