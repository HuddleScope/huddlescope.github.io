// Release integrity of the built site (issue #150 / BRAND-07): every page
// names the build it belongs to, and every local stylesheet, script and
// image it references exists in the same build and matches its content
// fingerprint and Subresource Integrity hash. A page that points at a CSS
// file from an older release (or new CSS under an old fingerprint) fails
// here instead of rendering unstyled in production.
import { test, expect } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFileSync, readdirSync, existsSync } from 'node:fs';
import { join, relative, resolve } from 'node:path';

const SITE = resolve(process.env.VISUAL_SITE_DIR ?? '../../dist/visual-site');
const BUILD = process.env.VISUAL_BUILD ?? 'visual-fixture';

function htmlFiles(dir) {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = join(dir, e.name);
    if (e.isDirectory()) return htmlFiles(p);
    return e.name.endsWith('.html') ? [p] : [];
  });
}

const unescape = (s) => s.replace(/&#43;/g, '+').replace(/&#x2b;/gi, '+').replace(/&#x2f;/gi, '/').replace(/&#61;/g, '=').replace(/&amp;/g, '&');

test('every page carries the build marker of this release', () => {
  const pages = htmlFiles(SITE);
  expect(pages.length).toBeGreaterThan(10);
  const wrong = pages
    .map((p) => {
      const m = readFileSync(p, 'utf8').match(/<meta name="huddlescope-build" content="([^"]*)"/);
      return [relative(SITE, p), m?.[1]];
    })
    // Hugo alias redirects are tiny stubs without the site head.
    .filter(([p, build]) => build !== BUILD && !readFileSync(join(SITE, p), 'utf8').includes('http-equiv="refresh"'));
  expect(wrong).toEqual([]);
});

test('local assets resolve and match their fingerprint and integrity', () => {
  const problems = [];
  let checked = 0;
  for (const page of htmlFiles(SITE)) {
    const html = readFileSync(page, 'utf8');
    const tags = html.match(/<(?:link|script|img)\b[^>]*>/g) ?? [];
    for (const tag of tags) {
      const ref = tag.match(/\b(?:href|src)="([^"]+)"/)?.[1];
      if (!ref || !ref.startsWith('/') || ref.startsWith('//')) continue;
      if (/<link\b/.test(tag) && !/rel="(?:stylesheet|icon|apple-touch-icon)"/.test(tag)) continue;
      const file = join(SITE, decodeURIComponent(ref.split(/[?#]/)[0]));
      const where = `${relative(SITE, page)} -> ${ref}`;
      if (!existsSync(file)) {
        problems.push(`${where}: missing from this build (stale reference)`);
        continue;
      }
      checked++;
      const bytes = readFileSync(file);
      const fp = ref.match(/\.([0-9a-f]{64})\.[a-z]+$/)?.[1];
      if (fp && fp !== createHash('sha256').update(bytes).digest('hex')) {
        problems.push(`${where}: content does not match its fingerprint`);
      }
      const integrity = tag.match(/\bintegrity="([^"]+)"/)?.[1];
      if (integrity && unescape(integrity) !== `sha256-${createHash('sha256').update(bytes).digest('base64')}`) {
        problems.push(`${where}: content does not match its integrity hash`);
      }
    }
  }
  expect(problems).toEqual([]);
  expect(checked).toBeGreaterThan(0);
});

test('the stylesheet is fingerprinted, so a CSS change ships under a new URL', () => {
  const html = readFileSync(join(SITE, 'index.html'), 'utf8');
  const css = html.match(/<link rel="stylesheet" href="([^"]+)"/)?.[1];
  expect(css, 'homepage stylesheet').toMatch(/^\/css\/main\.[0-9a-f]{64}\.css$/);
  // Exactly one stylesheet version per build: no leftovers from older ones.
  expect(readdirSync(join(SITE, 'css')).filter((f) => f.endsWith('.css'))).toEqual([css.split('/').pop()]);
});
