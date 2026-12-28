import test from 'node:test';
import assert from 'node:assert/strict';
import {
  isBlockedManagedGhCommand,
  isLocalOnlyGitCommand,
  resolveManagedGitHubCredential,
} from '../github_identity_broker.mjs';

test('isLocalOnlyGitCommand skips broker for local git ops and asks for network/commit ops', () => {
  assert.equal(isLocalOnlyGitCommand(['-C', '/repo', 'status']), true);
  assert.equal(isLocalOnlyGitCommand(['-c', 'core.autocrlf=false', 'diff', '--stat']), true);
  assert.equal(isLocalOnlyGitCommand(['push', 'origin', 'main']), false);
  assert.equal(isLocalOnlyGitCommand(['commit', '-m', 'msg']), false);
  assert.equal(isLocalOnlyGitCommand(['fetch', 'origin']), false);
});

test('isBlockedManagedGhCommand blocks repo create/new/fork but allows --help and pr view', () => {
  assert.equal(isBlockedManagedGhCommand(['repo', 'create', 'foo']).blocked, true);
  assert.equal(isBlockedManagedGhCommand(['repo', 'new', 'foo']).blocked, true);
  assert.equal(isBlockedManagedGhCommand(['repo', 'fork', 'a/b']).blocked, true);
  assert.equal(isBlockedManagedGhCommand(['repo', 'create', '--help']).blocked, false);
  assert.equal(isBlockedManagedGhCommand(['pr', 'view', '12']).blocked, false);
});

test('resolveManagedGitHubCredential hard-denies low-trust runs and resolves standard identity context', async () => {
  let called = false;
  const denied = await resolveManagedGitHubCredential({
    trustTier: 'low',
    activeIdentityContextId: 'ictx_1',
    fetchCredential: async () => { called = true; return { token: 'ghp_xxx' }; },
  });
  assert.equal(denied.ok, false);
  assert.equal(denied.reason, 'low_trust_credential_denied');
  assert.equal(called, false);

  const ok = await resolveManagedGitHubCredential({
    trustTier: 'standard',
    activeIdentityContextId: 'ictx_1',
    fetchCredential: async (id) => ({ token: `tok_${id}`, authorName: 'Alice', authorEmail: 'alice@example.com' }),
  });
  assert.equal(ok.ok, true);
  assert.equal(ok.token, 'tok_ictx_1');
  assert.equal(ok.authorName, 'Alice');
});
