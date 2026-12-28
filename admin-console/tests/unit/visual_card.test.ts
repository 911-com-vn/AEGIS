import { describe, expect, it } from 'vitest';
import { isSafeVisualCardHTML, sanitizeVisualCardHTML } from '~/lib/visual_card';

describe('visual_card allowlist sanitizer', () => {
  it('accepts benign formatting markup and enforces rel=noopener noreferrer on links', () => {
    const safe = '<div class="card"><strong>Build OK</strong><p>See <a href="https://example.com/run/1" target="_blank">details</a></p><br /></div>';
    expect(isSafeVisualCardHTML(safe)).toBe(true);
    const out = sanitizeVisualCardHTML(safe);
    expect(out).toContain('<strong>Build OK</strong>');
    expect(out).toContain('rel="noopener noreferrer"');
  });

  it.each([
    ['iframe srcdoc XSS', '<iframe srcdoc="<script>alert(1)</script>"></iframe>'],
    ['svg animate XSS', '<svg><animate onbegin="alert(1)" attributeName="x"></animate></svg>'],
    ['svg xlink javascript', '<svg><a xlink:href="&#106;avascript:alert(1)"><text>x</text></a></svg>'],
    ['entity-encoded javascript href', '<a href="&#x6a;avascript:alert(1)">click</a>'],
    ['whitespace-obfuscated javascript href', '<a href="java&#x09;script:alert(1)">click</a>'],
    ['data URI link', '<a href="data:text/html,<script>alert(1)</script>">click</a>'],
    ['object tag', '<object data="data:text/html,evil"></object>'],
    ['style tag CSS injection', '<style>body{background:url(https://evil.test/leak)}</style>'],
    ['base tag hijack', '<base href="https://evil.test/">'],
    ['meta refresh', '<meta http-equiv="refresh" content="0;url=https://evil.test">'],
    ['img tag with onerror', '<img src="x" onerror="alert(1)">'],
    ['inline style attribute', '<div style="background:url(https://evil.test)">hi</div>'],
    ['nested angle bracket parser differential', '<div title="<script>">hi</div>'],
    ['html comment', '<div>ok<!-- hidden --></div>'],
    ['unclosed tag', '<div class="x"'],
    ['reverse tabnabbing rel=opener', '<a href="https://evil.test" target="_blank" rel="opener">click</a>'],
    ['UI redressing fixed overlay class', '<div class="fixed inset-0 z-50 bg-red-500">overlay</div>'],
    ['UI redressing responsive important fixed class', '<div class="md:!fixed top-0 left-0">overlay</div>'],
  ])('rejects unsafe payload: %s', (_label, payload) => {
    expect(isSafeVisualCardHTML(payload)).toBe(false);
    expect(sanitizeVisualCardHTML(payload)).toBe('');
  });
});
