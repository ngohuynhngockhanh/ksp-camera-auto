const { test, expect } = require('@playwright/test');
const { openApp, assertNoHorizontalOverflow } = require('./fixtures');

test('System view renders Outbound Proxy card, tests connection, and saves settings', async ({ page }) => {
  const savedPayloads = [];
  const testPayloads = [];
  let proxyState = {
    enabled: false,
    url: '',
    hasPassword: false,
    noProxy: '127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,::1,localhost',
    strict: true,
  };

  await openApp(page, {
    hash: 'system',
    overrides: {
      '/api/settings/proxy': (route) => {
        if (route.request().method() === 'POST') {
          const body = JSON.parse(route.request().postData() || '{}');
          savedPayloads.push(body);
          proxyState = {
            enabled: !!body.enabled,
            url: body.url ? body.url.replace(/:([^:@]+)@/, ':***@') : '',
            hasPassword: body.url?.includes(':') && body.url?.includes('@'),
            noProxy: body.noProxy ?? proxyState.noProxy,
            strict: body.strict !== false,
          };
          return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(proxyState) });
        }
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(proxyState) });
      },
      '/api/proxy/test': (route) => {
        const body = JSON.parse(route.request().postData() || '{}');
        testPayloads.push(body);
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, elapsedMs: 145, egressIp: '113.161.42.99', target: 'https://api.ipify.org' }),
        });
      },
    },
  });

  const panel = page.locator('[data-testid="sys-proxy-panel"]');
  await expect(panel).toBeVisible();
  await expect(panel.locator('[data-testid="sys-proxy-state"]')).toContainText('Đã tắt');
  await assertNoHorizontalOverflow(page);

  await panel.locator('[data-testid="sys-proxy-enabled"]').check();
  await panel.locator('[data-testid="sys-proxy-url"]').fill('http://inut:SecretPass@proxy.example:50011');
  await panel.locator('[data-testid="sys-proxy-test"]').click();

  await expect.poll(() => testPayloads.length).toBe(1);
  expect(testPayloads[0].proxy).toBe('http://inut:SecretPass@proxy.example:50011');
  await expect(panel.locator('[data-testid="sys-proxy-test-msg"]')).toContainText('113.161.42.99');

  await panel.locator('[data-testid="sys-proxy-save"]').click();
  await expect.poll(() => savedPayloads.length).toBe(1);
  expect(savedPayloads[0]).toMatchObject({
    enabled: true,
    url: 'http://inut:SecretPass@proxy.example:50011',
    strict: true,
  });
  await expect(panel.locator('[data-testid="sys-proxy-state"]')).toContainText('Đang bật');
  await expect(panel.locator('[data-testid="sys-proxy-url"]')).toHaveValue('http://inut:***@proxy.example:50011');
});

test('Add/Edit Camera modal supports per-camera Proxy URL and Test button', async ({ page }) => {
  const upsertPayloads = [];
  const testPayloads = [];

  await openApp(page, {
    hash: 'cameras/list',
    overrides: {
      '/api/cameras': (route) => {
        if (route.request().method() === 'POST') {
          const body = JSON.parse(route.request().postData() || '{}');
          upsertPayloads.push(body);
          return route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              id: `${body.host}:${body.port || 37777}`,
              ...body,
              proxy: body.proxy ? body.proxy.replace(/:([^:@]+)@/, ':***@') : '',
              hasProxyAuth: true,
            }),
          });
        }
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify([]),
        });
      },
      '/api/proxy/test': (route) => {
        const body = JSON.parse(route.request().postData() || '{}');
        testPayloads.push(body);
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, elapsedMs: 88, target: body.target }),
        });
      },
    },
  });

  await page.locator('#camera-add-open').click();
  await expect(page.locator('#camera-form-dialog')).toBeVisible();
  await page.locator('[data-testid="form-name"]').fill('Remote NVR');
  await page.locator('[data-testid="form-host"]').fill('remote.ddns.example');
  await page.locator('[data-testid="form-port"]').fill('37779');
  await page.locator('[data-testid="form-proxy"]').fill('socks5://u:p@proxy.example:1080');

  await page.locator('[data-testid="form-proxy-test"]').click();
  await expect.poll(() => testPayloads.length).toBe(1);
  expect(testPayloads[0]).toMatchObject({
    proxy: 'socks5://u:p@proxy.example:1080',
    target: 'remote.ddns.example:37779',
  });
  await expect(page.locator('[data-testid="form-proxy-test-msg"]')).toContainText('88ms');

  await page.locator('[data-testid="form-submit"]').click();
  await expect.poll(() => upsertPayloads.length).toBe(1);
  expect(upsertPayloads[0].proxy).toBe('socks5://u:p@proxy.example:1080');
});
