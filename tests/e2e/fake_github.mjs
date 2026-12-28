// The part of the GitHub API that AEGIS uses, in front of a real git repository.
import { execFileSync } from 'node:child_process';
import { createServer } from 'node:http';

const who = { GIT_AUTHOR_NAME: 'gh', GIT_AUTHOR_EMAIL: 'gh@example.invalid', GIT_COMMITTER_NAME: 'gh', GIT_COMMITTER_EMAIL: 'gh@example.invalid' };

/** @param {string} repo a repository that stands for the one on GitHub */
export async function startGitHub(repo, { fullName = 'acme/live' } = {}) {
  const git = (args, input) => execFileSync('git', ['-C', repo, ...args], { input, env: { ...process.env, ...who }, stdio: ['pipe', 'pipe', 'pipe'] });
  const text = (...args) => git(args).toString().trim();
  const state = {
    pulls: [], calls: [], tokens: new Set(), comments: [], posted: [],
    checks: new Map(), // sha -> check runs
    logs: new Map(), // job id -> text
    runs: [], // workflow runs
    issues: [],
    fail: null, // (method, path) => status, to simulate trouble
  };
  const head = (branch) => { try { return text('rev-parse', '--verify', `refs/heads/${branch}`); } catch { return ''; } };
  const view = (p) => ({ ...p, head: { ref: p.branch, sha: p.merged ? p.headSha : head(p.branch) || p.headSha }, html_url: `https://github.test/${fullName}/pull/${p.number}` });
  const NOT_FOUND = [404, { message: 'Not Found' }];

  const routes = [
    ['GET', /^\/git\/ref\/heads\/(.+)$/, (m) => (head(m[1]) ? [200, { object: { sha: head(m[1]) } }] : NOT_FOUND)],
    ['GET', /^\/git\/commits\/(\w+)$/, (m) => { try { return [200, { tree: { sha: text('rev-parse', '--verify', `${m[1]}^{tree}`) }, parents: text('rev-list', '--parents', '-n1', m[1]).split(' ').slice(1).map((sha) => ({ sha })) }]; } catch { return NOT_FOUND; } }],
    ['POST', /^\/git\/blobs$/, (_m, b) => [201, { sha: git(['hash-object', '-w', '--stdin'], Buffer.from(b.content, b.encoding)).toString().trim() }]],
    ['POST', /^\/git\/trees$/, (_m, b) => {
      const files = new Map(text('ls-tree', '-r', b.base_tree).split('\n').filter(Boolean).map((l) => { const [meta, path] = l.split('\t'); return [path, meta]; }));
      for (const e of b.tree) if (e.sha === null) files.delete(e.path); else files.set(e.path, `${e.mode} blob ${e.sha}`);
      git(['read-tree', '--empty']);
      git(['update-index', '--index-info'], [...files].map(([p, meta]) => `${meta}\t${p}\n`).join(''));
      return [201, { sha: text('write-tree') }];
    }],
    ['POST', /^\/git\/commits$/, (_m, b) => [201, { sha: text('commit-tree', b.tree, ...b.parents.flatMap((p) => ['-p', p]), '-m', b.message) }]],
    ['POST', /^\/git\/refs$/, (_m, b) => { git(['update-ref', b.ref, b.sha, '0'.repeat(40)]); return [201, {}]; }],
    ['PATCH', /^\/git\/refs\/heads\/(.+)$/, (m, b) => { git(['merge-base', '--is-ancestor', head(m[1]), b.sha]); git(['update-ref', `refs/heads/${m[1]}`, b.sha]); return [200, {}]; }],
    ['GET', /^\/pulls$/, (_m, _b, q) => [200, state.pulls.filter((p) => `${fullName.split('/')[0]}:${p.branch}` === q.get('head')).map(view)]],
    ['POST', /^\/pulls$/, (_m, b) => {
      const p = { number: 100 + state.pulls.length, title: b.title, body: b.body, draft: b.draft, base: b.base, branch: b.head, headSha: head(b.head), state: 'open', merged: false, merge_commit_sha: '', reviews: [], lines: [], talk: [], closedBy: null };
      state.pulls.push(p);
      return [201, view(p)];
    }],
    ['GET', /^\/pulls\/(\d+)$/, (m) => [200, view(state.pull(m[1]))]],
    ['GET', /^\/pulls\/(\d+)\/reviews$/, (m) => [200, state.pull(m[1]).reviews]],
    ['GET', /^\/pulls\/(\d+)\/comments$/, (m) => [200, state.pull(m[1]).lines]],
    ['GET', /^\/issues$/, () => [200, state.issues]],
    ['GET', /^\/issues\/(\d+)\/events$/, (m) => [200, state.issues.find((i) => i.number === Number(m[1]))?.events ?? []]],
    ['GET', /^\/issues\/(\d+)$/, (m) => [200, { closed_by: state.pull(m[1])?.closedBy ?? null }]],
    ['GET', /^\/issues\/(\d+)\/comments$/, (m) => [200, state.pull(m[1]).talk]],
    ['POST', /^\/issues\/(\d+)\/comments$/, (_m, b) => { state.posted.push(b.body); return [201, { html_url: 'https://github.test/c/1' }]; }],
    ['GET', /^\/commits\/(\w+)\/check-runs$/, (m) => [200, { check_runs: state.checks.get(m[1]) ?? [] }]],
    ['GET', /^\/check-runs\/(\d+)\/annotations$/, (m) => [200, [...state.checks.values()].flat().find((c) => c.id === Number(m[1]))?.annotations ?? []]],
    ['GET', /^\/actions\/jobs\/(\d+)\/logs$/, (m) => [200, state.logs.get(Number(m[1])) ?? '']],
    ['GET', /^\/actions\/runs$/, (_m, _b, q) => [200, { workflow_runs: state.runs.filter((r) => (!q.get('branch') || r.head_branch === q.get('branch')) && (!q.get('status') || r.status === q.get('status'))) }]],
    ['GET', /^\/commits$/, (_m, _b, q) => [200, text('log', `--since=${q.get('since')}`, '--format=%H%x00%B%x01', q.get('sha')).split('\x01').map((l) => l.trim()).filter(Boolean).map((l) => { const [sha, message] = l.split('\0'); return { sha, commit: { message } }; })]],
    ['GET', /^\/compare\/(\w+)\.\.\.(\w+)$/, (m) => [200, { commits: text('log', '--format=%H%x09%an%x09%s', `${m[1]}..${m[2]}`).split('\n').filter(Boolean).reverse().map((l) => { const [sha, name, message] = l.split('\t'); return { sha, commit: { message, author: { name } } }; }) }]],
    ['GET', /^\/contents\/(.+)$/, (m, _b, q) => { try { return [200, { encoding: 'base64', content: git(['show', `${q.get('ref')}:${decodeURIComponent(m[1])}`]).toString('base64') }]; } catch { return NOT_FOUND; } }],
  ];
  state.pull = (n) => state.pulls.find((p) => p.number === Number(n));
  state.head = head;
  state.git = text;

  state.handle = (req, res) => {
    let raw = '';
    req.on('data', (c) => { raw += c; });
    req.on('end', () => {
      const url = new URL(req.url, 'http://x');
      state.calls.push(`${req.method} ${req.url}`);
      state.tokens.add(req.headers.authorization);
      const prefix = `/repos/${fullName}`;
      let answer = NOT_FOUND;
      const trouble = state.fail?.(req.method, url.pathname);
      if (trouble) answer = [trouble, { message: 'trouble' }];
      else if (url.pathname.startsWith(prefix)) {
        const path = url.pathname.slice(prefix.length);
        for (const [method, re, fn] of routes) {
          const m = method === req.method && re.exec(path);
          if (!m) continue;
          try { answer = fn(m, raw ? JSON.parse(raw) : null, url.searchParams); } catch (err) { answer = [422, { message: String(err.stderr ?? err) }]; }
          break;
        }
      }
      res.writeHead(answer[0]).end(typeof answer[1] === 'string' ? answer[1] : JSON.stringify(answer[1]));
    });
  };
  const server = createServer(state.handle);
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  return Object.assign(state, { url: `http://127.0.0.1:${server.address().port}`, close: () => server.close() });
}
