// node-daemon/session_replay.mjs - what to tell an engine that cannot open the
// session it should go on with.
//
// The gateway sends the recorded history of the session with the dispatch
// (internal/factory/replay). It is used only when the session itself is lost:
// the last run was on another node, the engine has forgotten it, or it was kept
// in a container that is gone.

import { readWorkSteps } from './work_steps.mjs';

/** The history that came with a dispatch, or ''. */
export function replayOf(dispatch, scrub = (text) => text) {
  const context = dispatch?.context ?? {};
  if (!dispatch?.session_id || context.context_mode === 'blind_review') return '';
  // The caller already said what happened before.
  if (context.handoff || context.previous_messages?.length > 0) return '';
  return typeof context.session_replay === 'string' ? scrub(context.session_replay).trim() : '';
}

/** True when the last run of the session was on this node. */
export function sessionIsHere({ baseDir, sessionId, lastRunId }) {
  if (!lastRunId) return true;
  try {
    return readWorkSteps(baseDir, sessionId, 1)[0]?.turn_id === lastRunId;
  } catch {
    return false;
  }
}

/** The start and the end of a tool's output: a command ends with its exit status. */
export function clipOutput(text, head = 1600, tail = 400) {
  const left = text.length - head - tail;
  return left <= 0 ? text : `${text.slice(0, head)}\n[${left} characters left out]\n${text.slice(-tail)}`;
}

export function withReplay(replay, prompt) {
  // Append replay AFTER the prompt's static prefix so KV prompt cache stays hot.
  return replay ? `${prompt}\n\n${replay}` : prompt;
}

export function saysSessionNotFound(text) {
  return /\b(no|unknown|invalid|could not find|cannot find|failed to find)\b[^\n]{0,40}\b(session|conversation)\b|\b(session|conversation)\b[^\n]{0,80}\b(not found|does not exist|no longer exists|expired)\b/i.test(String(text ?? ''));
}

/**
 * Run an engine on this machine. When its session is lost, it starts a new one
 * with the history, once.
 * @param {{start: (prompt: string, onEvent: (e: object) => void, session: {sessionId: string, newSession: boolean}) => object|null,
 *   prompt: string, sessionId?: string, replay: string, here: boolean, stopped?: () => boolean,
 *   onEvent: (e: object) => void, onReplay?: (why: string) => void}} opts
 * @returns {{child: object|null}} child is the process that runs now
 */
export function runWithReplay({ start, prompt, sessionId = '', replay, here, stopped = () => false, onEvent, onReplay = () => {} }) {
  const current = { child: null };
  const startNew = (why) => {
    onReplay(why);
    current.child = start(withReplay(replay, prompt), onEvent, { sessionId: '', newSession: true });
  };
  if (!replay) {
    current.child = start(prompt, onEvent, { sessionId, newSession: false });
  } else if (!here) {
    startNew('the session is not on this node');
  } else {
    let worked = false;
    current.child = start(prompt, (e) => {
      if (e.kind === 'stdout' && e.tag !== 'err') worked = true;
      if (e.kind === 'eof' && e.code !== 0 && !worked && !stopped() && saysSessionNotFound(e.stderrTail)) {
        startNew('the engine no longer has the session');
        return;
      }
      onEvent(e);
    }, { sessionId, newSession: false });
  }
  return current;
}
