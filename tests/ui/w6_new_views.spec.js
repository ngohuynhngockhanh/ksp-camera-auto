const { test, expect } = require('@playwright/test');
const { openApp, assertNoHorizontalOverflow } = require('./fixtures');

function collectErrors(page) {
  const errors = [];
  page.on('pageerror', e => errors.push(String(e)));
  page.on('console', m => {
    if (m.type() !== 'error') return;
    if (/Failed to load resource|WebSocket|net::ERR_|ServiceWorker/i.test(m.text())) return;
    errors.push(m.text());
  });
  return errors;
}

const W6_API_MOCKS = {
  '/api/emap/floors': { floors: [{ id: 'f1', name: 'Tầng 1', image_path: 'emap/f1.png', width: 1200, height: 800 }] },
  '/api/emap/pins': { pins: [{ id: 'p1', floor_id: 'f1', device_id: 'cam-1', channel: 0, label: 'Cổng chính', x_norm: 0.4, y_norm: 0.5, angle_deg: 45, fov_deg: 75, range_norm: 0.16, zone_name: 'Sảnh' }] },
  '/api/emap/journey': { stops: [] },
  '/api/topology': {
    box: { id: 'box-1', name: 'Edge Box' },
    sites: [{ name: 'Mặc định', nvrs: [], standalone: [] }],
    nodes: [{ id: 'box-1', kind: 'box', label: 'Edge Box' }],
    edges: [],
  },
  '/api/reports/summary': {
    total_events: 12,
    hourly: Array.from({ length: 24 }, (_, h) => ({ hour: h, count: h === 9 ? 5 : 0 })),
    by_type: { human: 8, vehicle: 4 },
    feedback: { confirmed: 6, false_positive: 1, known_person: 0, guest: 0, unverified: 5 },
    tripwire: { in_total: 14, out_total: 11, net: 3 },
  },
  '/api/reports/heatmap': {
    cols: 16,
    rows: 9,
    cells: Array(144).fill(0).map((_, i) => (i === 20 ? 9 : 1)),
    max: 9,
  },
  '/api/barrier/plates': {
    plates: [
      { plate_norm: '51A12345', plate_raw: '51A-123.45', list_type: 'whitelist', owner_name: 'Nguyễn Văn A', note: 'VIP', expires_at: 0, updated_at: 1734400000 },
    ],
  },
  '/api/events/search': { total: 0, items: [] },
};

test('W6 new modular views (#live-wall, #emap, #analytics) mount cleanly with zero JS errors', async ({ page }, testInfo) => {
  const errors = collectErrors(page);
  await openApp(page, { hash: 'live-wall', overrides: W6_API_MOCKS });

  // 1. Live Wall (#live-wall)
  await expect(page.locator('#view-live-wall')).toBeVisible();
  const hasKSPModules = await page.evaluate(() => !!(window.KSPModules?.views?.['live-wall'] && window.KSPModules?.views?.['emap'] && window.KSPModules?.views?.['analytics']));
  expect(hasKSPModules).toBe(true);
  if (testInfo.project.name === 'mobile') {
    await assertNoHorizontalOverflow(page);
  }

  // 2. E-Map & Topology (#emap)
  await page.evaluate(() => { location.hash = '#emap'; });
  await expect(page.locator('#view-emap')).toBeVisible();
  if (testInfo.project.name === 'mobile') {
    await assertNoHorizontalOverflow(page);
  }

  // 3. Analytics, 16x9 Heatmap & Barrier CRUD (#analytics)
  await page.evaluate(() => { location.hash = '#analytics'; });
  await expect(page.locator('#view-analytics')).toBeVisible();
  await expect(page.locator('#view-analytics')).toContainText('Tổng mật độ: 152');
  await page.locator('[data-an-tab="barrier"]').click();
  await expect(page.locator('#view-analytics')).toContainText('51A-123.45');
  if (testInfo.project.name === 'mobile') {
    await assertNoHorizontalOverflow(page);
  }

  // 4. Review v2 hook mounted on #review
  await page.evaluate(() => { location.hash = '#review'; });
  await expect(page.locator('#view-review')).toBeVisible();
  const hasReviewV2 = await page.evaluate(() => document.getElementById('view-review')?.dataset.rv2Mounted === '1');
  expect(hasReviewV2).toBe(true);

  expect(errors).toEqual([]);
});
