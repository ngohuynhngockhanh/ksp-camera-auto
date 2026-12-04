const { defineConfig, devices } = require('@playwright/test');

module.exports = defineConfig({
  testDir: './tests/ui',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['line'], ['html', { open: 'never' }]],
  use: {
    baseURL: 'http://127.0.0.1:4173',
    trace: 'retain-on-failure',
  },
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    {
      name: 'mobile',
      testMatch: [
        '**/mobile.spec.js', '**/nav.spec.js', '**/auth_viewer.spec.js',
        '**/cameras.spec.js', '**/m1_challenger.spec.js',
        '**/detail.spec.js', '**/bulk.spec.js', '**/m1_challenger2.spec.js',
        '**/review.spec.js',
        '**/scan.spec.js', '**/nvr.spec.js', '**/ops_views.spec.js',
      ],
      use: { ...devices['Pixel 5'], viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true },
    },
  ],
  webServer: {
    command: 'python3 -m http.server 4173 --directory web/static',
    url: 'http://127.0.0.1:4173/index.html',
    reuseExistingServer: true,
    stdout: 'ignore',
  },
});
