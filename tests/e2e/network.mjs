import { connect as dial, createServer } from 'node:net';

/** The network of a node or the gateway: a proxy to port on this machine that can be cut. */
export async function startNetwork(port) {
  let up = true;
  const socks = new Set();
  const proxy = createServer((a) => {
    if (!up) { a.destroy(); return; }
    const b = dial(port, '127.0.0.1');
    for (const s of [a, b]) { socks.add(s); s.on('error', () => {}); s.on('close', () => { a.destroy(); b.destroy(); socks.delete(s); }); }
    a.pipe(b).pipe(a);
  });
  await new Promise((resolve) => proxy.listen(0, '127.0.0.1', resolve));
  return {
    port: proxy.address().port,
    cut() { up = false; for (const s of socks) s.destroy(); },
    restore() { up = true; },
    close() { proxy.close(); for (const s of socks) s.destroy(); },
  };
}
