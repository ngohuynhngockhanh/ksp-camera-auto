const { test, expect } = require('@playwright/test');
const { DEFAULTS, openApp, assertNoHorizontalOverflow } = require('./fixtures');

const FLEET_PREFIX = '/fleet/proxy/box-1/kspcam/';

test.describe('Help View, Deep-Links, Mobile Layout & Fleet Proxy <base href>', () => {
  test('Help index loads, filters search, selects articles, handles chatbox, and has zero horizontal overflow', async ({ page }) => {
    await openApp(page, { hash: 'help' });

    await expect(page.locator('#view-help')).toBeVisible();
    const tocLinks = page.locator('#help-results .help-toc a');
    await expect(tocLinks.first()).toBeVisible();
    const initialCount = await tocLinks.count();
    expect(initialCount).toBeGreaterThan(5);
    await expect(page.locator('#help-article')).toBeHidden();
    await assertNoHorizontalOverflow(page);

    // Search filter with Vietnamese diacritics
    const searchInput = page.locator('#help-search');
    await searchInput.fill('mật khẩu');
    const hits = page.locator('#help-results .help-hit');
    await expect(hits.first()).toBeVisible();
    await expect(hits.first().locator('mark').first()).toBeVisible();

    // Clear search returns TOC
    await searchInput.fill('');
    await expect(tocLinks.first()).toBeVisible();

    // Select an article from TOC
    await page.locator('#help-results a[href="#help/gioi-thieu"]').click();
    await expect(page).toHaveURL(/#help\/gioi-thieu$/);
    await expect(page.locator('#help-article')).toBeVisible();
    await expect(page.locator('#help-article .help-art-title')).toContainText('Giới thiệu');
    await expect(page.locator('#help-article .help-art-body')).toBeVisible();
    await assertNoHorizontalOverflow(page);

    // Quick chat chip works
    await page.locator('#chat-chips [data-chat-chip]').first().click();
    await expect(page.locator('#chat-log .chat-msg.user')).toHaveCount(1);
    await expect(page.locator('#chat-log .chat-msg.bot .chat-card').first()).toBeVisible();
    await assertNoHorizontalOverflow(page);
  });

  test('Help deep-link #help/<slug> renders article immediately on boot', async ({ page }) => {
    await openApp(page, { hash: 'help/quet-lan' });

    await expect(page.locator('#view-help')).toBeVisible();
    await expect(page.locator('#help-article')).toBeVisible();
    await expect(page.locator('#help-article .help-art-title')).toContainText('Quét LAN');
    await assertNoHorizontalOverflow(page);

    // Back link returns to #help list
    await page.locator('#help-article a[href="#help"]').click();
    await expect(page).toHaveURL(/#help$/);
    await expect(page.locator('#help-article')).toBeHidden();
    await expect(page.locator('#help-results .help-toc a').first()).toBeVisible();
  });

  test('Fleet Proxy <base href="/fleet/proxy/box-1/kspcam/"> resolves API, Help, and RedBida fetches under proxy prefix', async ({ page }) => {
    const proxiedApiPaths = [];
    const proxiedHelpPaths = [];
    const rootLeaks = [];

    // Catch any accidental root /api/ or /help/ leaks
    await page.route('**/api/**', (route) => {
      const url = new URL(route.request().url());
      if (!url.pathname.startsWith(FLEET_PREFIX)) {
        rootLeaks.push(url.pathname);
      }
      return route.fallback();
    });
    await page.route('**/help/**', (route) => {
      const url = new URL(route.request().url());
      if (!url.pathname.startsWith(FLEET_PREFIX)) {
        rootLeaks.push(url.pathname);
      }
      return route.fallback();
    });

    // Inject <base href="/fleet/proxy/box-1/kspcam/"> into index.html
    await page.route('**/index.html', async (route) => {
      const resp = await route.fetch();
      const html = (await resp.text()).replace(
        '<head>',
        `<head>\n<base href="${FLEET_PREFIX}">`
      );
      await route.fulfill({ status: 200, contentType: 'text/html; charset=utf-8', body: html });
    });

    // Serve proxied /fleet/proxy/box-1/kspcam/** routes
    await page.route(`**${FLEET_PREFIX}**`, async (route) => {
      const url = new URL(route.request().url());
      const rel = url.pathname.slice(FLEET_PREFIX.length);

      if (rel.startsWith('api/')) {
        proxiedApiPaths.push(url.pathname);
        const key = '/' + rel;
        const entry = DEFAULTS[key];
        if (typeof entry === 'function') return entry(route, url);
        if (entry === undefined) {
          return route.fulfill({ status: 404, contentType: 'application/json', body: JSON.stringify({ error: `unmocked ${key}` }) });
        }
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(entry) });
      }

      if (rel.startsWith('help/')) {
        proxiedHelpPaths.push(url.pathname);
      }

      const upstream = new URL('/' + rel, url.origin).toString();
      const resp = await route.fetch({ url: upstream });
      await route.fulfill({ response: resp });
    });

    await page.goto('/index.html#help');
    await page.waitForFunction(() => window.__kspReady === true);
    await expect(page.locator('#help-results .help-toc a').first()).toBeVisible();

    expect(proxiedApiPaths).toContain(`${FLEET_PREFIX}api/config`);
    expect(proxiedApiPaths).toContain(`${FLEET_PREFIX}api/cameras`);
    expect(proxiedHelpPaths).toContain(`${FLEET_PREFIX}help/help-index.json`);
    expect(rootLeaks).toEqual([]);

    // Clicking article link inside Help stays in SPA without full-page reload
    await page.locator('#help-results a[href="#help/gioi-thieu"]').click();
    await expect(page.locator('#help-article')).toBeVisible();
    await expect(page.locator('#help-article .help-art-title')).toContainText('Giới thiệu');

    // Navigate to #redbida under Fleet Proxy and verify RedBida API + upload-logo resolve under prefix
    await page.evaluate(() => { location.hash = '#redbida'; });
    await expect(page.locator('#redbida-key-count')).toHaveText('5');
    await expect(page.locator('#redbida-ntp-status')).toHaveText('NTP tốt');
    expect(proxiedApiPaths).toContain(`${FLEET_PREFIX}api/redbida/catalog`);
    expect(proxiedApiPaths).toContain(`${FLEET_PREFIX}api/redbida/refresh`);
    expect(proxiedApiPaths).toContain(`${FLEET_PREFIX}api/redbida/time-status`);

    await page.evaluate(() => window.redbidaUploadLogo('logo_header', 'data:image/png;base64,iVBORw0KGgo='));
    expect(proxiedApiPaths).toContain(`${FLEET_PREFIX}api/redbida/upload-logo`);
    expect(rootLeaks).toEqual([]);
  });

  test('RedBida 17-rule copy consistency, logo upload endpoint, mobile sub-tabs, floating bar & zero overflow', async ({ page }, testInfo) => {
    let uploadCalledUrl = '';
    await openApp(page, {
      hash: 'redbida',
      overrides: {
        '/api/redbida/upload-logo': async (route) => {
          uploadCalledUrl = new URL(route.request().url()).pathname;
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ ok: true, url: 'logo.png', key: 'logo_header', bytes: 68 }),
          });
        },
      },
    });

    await expect(page.locator('#redbida-key-count')).toHaveText('5');
    await expect(page.locator('#redbida-inspector-panel')).toContainText('17');
    await expect(page.locator('#redbida-inspector-score-text')).toContainText('/ 17');
    await assertNoHorizontalOverflow(page);

    // Direct upload-logo via button
    await page.locator('[data-red-file="logo_header"]').setInputFiles({
      name: 'logo.png',
      mimeType: 'image/png',
      buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64'),
    });
    await page.locator('[data-red-upload="logo_header"]').click();
    await expect.poll(() => uploadCalledUrl).toBe('/api/redbida/upload-logo');

    if (testInfo.project.name === 'mobile') {
      const subtabs = page.locator('#redbida-mobile-subtabs');
      await expect(subtabs).toBeVisible();
      const pills = subtabs.locator('.redbida-subtab-pill');
      await expect(pills).toHaveCount(5);
      await expect(pills.nth(0)).toHaveText('Cấu hình');
      await expect(pills.nth(1)).toHaveText('Inspector');
      await expect(pills.nth(2)).toHaveText('Preset');
      await expect(pills.nth(3)).toHaveText('20 Tab');
      await expect(pills.nth(4)).toHaveText('Hub');

      await pills.nth(1).click();
      await expect(pills.nth(1)).toHaveClass(/active/);

      // Trigger floating bar and verify it sits cleanly above #bottomnav
      await page.locator('[data-red-row="show_toolbar"] select').selectOption('false');
      const floatingBar = page.locator('#redbida-floating-bar');
      await expect(floatingBar).toBeVisible();
      const navBox = await page.locator('#bottomnav').boundingBox();
      expect(navBox).toBeTruthy();
      await expect.poll(async () => {
        const barBox = await floatingBar.boundingBox();
        return barBox ? barBox.y + barBox.height : Infinity;
      }).toBeLessThanOrEqual(navBox.y - 4);
      await assertNoHorizontalOverflow(page);
    }
  });

  test('Viewer role skips all admin RedBida API calls', async ({ page }) => {
    const redbidaApiCalls = [];
    await openApp(page, {
      hash: 'redbida',
      overrides: {
        '/api/config': { role: 'viewer', maxReviewHours: 72, redbidaEnabled: true },
        '/api/redbida/catalog': async (route) => {
          redbidaApiCalls.push('/api/redbida/catalog');
          await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(DEFAULTS['/api/redbida/catalog']) });
        },
        '/api/redbida/refresh': async (route) => {
          redbidaApiCalls.push('/api/redbida/refresh');
          await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(DEFAULTS['/api/redbida/refresh']) });
        },
        '/api/redbida/time-status': async (route) => {
          redbidaApiCalls.push('/api/redbida/time-status');
          await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(DEFAULTS['/api/redbida/time-status']) });
        },
      },
    });

    await expect(page.locator('body')).toHaveClass(/role-viewer/);
    await expect(page.locator('#view-review')).toBeVisible();
    await page.evaluate(async () => {
      await window.redbidaOnShow?.();
      await window.redbidaLoadCatalog?.();
      await window.redbidaRefresh?.();
      await window.redbidaTimeStatus?.();
    });
    expect(redbidaApiCalls).toEqual([]);
  });
});
