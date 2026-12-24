// node-daemon/captcha_guard.mjs — F17-Δ13 #172:
// Detect CAPTCHA / anti-bot gates and immediately hand off to human.

const RE_CAPTCHA = /\b(recaptcha|hcaptcha|turnstile|altcha|verify you are human|are you a robot)\b/i;

export function detectCaptchaChallenge({ title = '', bodyText = '', url = '' } = {}) {
  const sample = `${title}\n${bodyText}\n${url}`;
  const hit = RE_CAPTCHA.exec(sample);
  if (!hit) return { blocked: false, kind: null };
  return { blocked: true, kind: hit[1].toLowerCase(), action: 'handoff_to_human' };
}
