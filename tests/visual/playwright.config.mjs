// Playwright configuration for the HuddleScope visual and accessibility
// suite (issue #150 / BRAND-07). The site under test is the deterministic
// fixture build from scripts/visual-build.sh (dist/visual-site), served
// locally. Run it through scripts/visual-test.sh, which uses the pinned
// Playwright Docker image so screenshots match CI pixel for pixel.
import { defineConfig, devices } from '@playwright/test';

const PORT = 4173;
export const DIRECTORY_PORT = 4174;

export default defineConfig({
  testDir: '.',
  testMatch: '*.spec.mjs',
  // Issue #571 (HS-RD-14): Chromium runs the whole suite; Firefox runs the
  // release-readiness sweep (layout matrix + journeys) and WebKit only its
  // @release-smoke subset. Pixel baselines stay Chromium-only: the engines
  // rasterise text differently, so cross-engine comparison would be noise.
  projects: [
    { name: 'chromium', use: { ...devices['Desktop Chrome'] } },
    {
      name: 'firefox',
      use: { ...devices['Desktop Firefox'] },
      testMatch: 'release-readiness.spec.mjs',
    },
    {
      name: 'webkit-smoke',
      use: { ...devices['Desktop Safari'] },
      testMatch: 'release-readiness.spec.mjs',
      grep: /@release-smoke/,
    },
  ],
  outputDir: 'test-results',
  snapshotPathTemplate: '{testDir}/__screenshots__/{testFilePath}/{arg}{ext}',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: process.env.CI
    ? [['list'], ['html', { open: 'never', outputFolder: 'playwright-report' }]]
    : [['list']],
  expect: {
    toHaveScreenshot: {
      // Anti-aliasing noise only; a layout change moves far more pixels.
      maxDiffPixelRatio: 0.002,
      animations: 'disabled',
      caret: 'hide',
    },
  },
  use: {
    baseURL: `http://127.0.0.1:${PORT}`,
    colorScheme: 'light',
    locale: 'en-US',
    timezoneId: 'UTC',
    trace: 'retain-on-failure',
  },
  webServer: [
    {
      command: `node serve.mjs ${process.env.VISUAL_SITE_DIR ?? '../../dist/visual-site'} ${PORT}`,
      url: `http://127.0.0.1:${PORT}/`,
      reuseExistingServer: !process.env.CI,
      stdout: 'ignore',
    },
    // Issue #406: the complete team directory (scripts/team-directory-build.sh)
    // for tests/visual/team-directory.spec.mjs.
    {
      command: `node serve.mjs ${process.env.DIRECTORY_SITE_DIR ?? '../../dist/team-directory-site'} ${DIRECTORY_PORT}`,
      url: `http://127.0.0.1:${DIRECTORY_PORT}/teams/`,
      reuseExistingServer: !process.env.CI,
      stdout: 'ignore',
    },
  ],
});
