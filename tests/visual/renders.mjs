// Page-layout renders for design reviews (issue #402 / UX-01). Run through
// scripts/ux-renders.sh, which builds both fixture sites and runs this in the
// pinned Playwright image.
//
// Usage: node renders.mjs <visual-site> <league-site> <out-dir>
//
// For every page and width it writes <out>/<page>-<width>.png (full page) and
// adds to <out>/report.json: the horizontal overflow, and the vertical gap in
// px between consecutive blocks of the page (the children of the page
// section and of the block containers listed in CONTAINERS), so a spacing
// change can be compared as numbers as well as pictures.
import { spawn } from 'node:child_process';
import { mkdir, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { chromium } from '@playwright/test';

const [visualSite, leagueSite, outDir] = process.argv.slice(2).map((p) => resolve(p));
if (!visualSite || !leagueSite || !outDir) {
  console.error('usage: node renders.mjs <visual-site> <league-site> <out-dir>');
  process.exit(2);
}

const WIDTHS = [360, 768, 1440];

// site: which fixture build serves the page.
const PAGES = [
  { name: 'home', site: 'visual', path: '/' },
  { name: 'sources', site: 'visual', path: '/sources/' },
  { name: 'nfl', site: 'league', path: '/nfl/' },
  { name: 'nfl-conferences', site: 'league', path: '/nfl/conferences/' },
  { name: 'nfl-conference-afc', site: 'league', path: '/nfl/conferences/afc/' },
  { name: 'ncaa-teams', site: 'league', path: '/ncaa/teams/' },
  { name: 'ncaa-fcs', site: 'league', path: '/ncaa/fcs/' },
  { name: 'teams', site: 'league', path: '/teams/' },
  { name: 'team-chiefs', site: 'league', path: '/nfl/teams/chiefs/' },
];

// Elements whose children are themselves major blocks of the page.
const CONTAINERS = '.home-primary, .home-news-layout, .teams-conferences, .teams-league, .sources-page > section';

function serve(root, port) {
  const child = spawn('node', ['serve.mjs', root, String(port)], { stdio: ['ignore', 'pipe', 'inherit'] });
  return new Promise((ok) => child.stdout.once('data', () => ok(child)));
}

const servers = [await serve(visualSite, 4190), await serve(leagueSite, 4191)];
const base = { visual: 'http://127.0.0.1:4190', league: 'http://127.0.0.1:4191' };
await mkdir(outDir, { recursive: true });

const browser = await chromium.launch();
const report = {};
try {
  for (const { name, site, path } of PAGES) {
    for (const width of WIDTHS) {
      const page = await browser.newPage({ viewport: { width, height: 900 }, colorScheme: 'light', locale: 'en-US', timezoneId: 'UTC' });
      await page.goto(base[site] + path);
      await page.evaluate(() => document.fonts.ready);
      const metrics = await page.evaluate((containers) => {
        const label = (el) => {
          const cls = [...el.classList].slice(0, 2).join('.');
          return `${el.tagName.toLowerCase()}${cls ? '.' + cls : ''}`;
        };
        const gaps = [];
        const measure = (parent) => {
          const kids = [...parent.children].filter((el) => {
            const r = el.getBoundingClientRect();
            return r.height > 0 && getComputedStyle(el).position !== 'absolute';
          });
          for (let i = 1; i < kids.length; i++) {
            const a = kids[i - 1].getBoundingClientRect();
            const b = kids[i].getBoundingClientRect();
            // Side-by-side columns are not a vertical gap.
            if (b.top < a.bottom - 1) continue;
            gaps.push({ in: label(parent), from: label(kids[i - 1]), to: label(kids[i]), px: Math.round(b.top - a.bottom) });
          }
        };
        const root = document.querySelector('main > section, main > article, main > div');
        if (root) {
          measure(root);
          root.querySelectorAll(containers).forEach(measure);
        }
        return {
          overflow: document.documentElement.scrollWidth - window.innerWidth,
          height: document.documentElement.scrollHeight,
          gaps,
        };
      }, CONTAINERS);
      report[`${name}@${width}`] = { path, ...metrics };
      await page.screenshot({ path: join(outDir, `${name}-${width}.png`), fullPage: true, animations: 'disabled' });
      await page.close();
    }
  }
} finally {
  await browser.close();
  servers.forEach((s) => s.kill());
}
await writeFile(join(outDir, 'report.json'), JSON.stringify(report, null, 2) + '\n');
console.log(`${Object.keys(report).length} renders written to ${outDir}`);
