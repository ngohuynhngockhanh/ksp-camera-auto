const { test, expect } = require('@playwright/test');
const { openApp, assertNoHorizontalOverflow, assertMinTapTarget } = require('./fixtures');

const SAMPLE_RECS = [
  { startTime: '2026-07-26 08:30:00', endTime: '2026-07-26 09:00:00', duration: 1800, events: [] },
  { startTime: '2026-07-26 09:05:00', endTime: '2026-07-26 09:12:00', duration: 420, events: ['Motion'] },
];

test.beforeEach(async ({ page }) => {
  await openApp(page, {
    hash: 'review',
    overrides: { '/api/recordings': { recordings: SAMPLE_RECS } },
  });
});

test('source and playback controls are in two labelled groups', async ({ page }) => {
  await expect(page.getByTestId('review-source')).toBeVisible();
  await expect(page.getByTestId('review-source').locator('legend')).toHaveText('Nguồn');
  // Every playback control now has an accessible name.
  await expect(page.getByRole('button', { name: 'Lùi 10 giây' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Tiến 5 giây' })).toBeVisible();
});

test('the camera picker lists playback-capable devices', async ({ page }) => {
  const cam = page.getByTestId('review-camera');
  // Plain cameras plus one entry per NVR channel.
  await expect(cam.locator('option')).toHaveCount(4);
  await expect(cam.locator('option').first()).toContainText('Cổng chính');
  await expect(cam).toContainText('Đầu ghi tầng 1');
});

test('speed is a select showing the current rate', async ({ page }) => {
  const speed = page.getByTestId('review-speed');
  await expect(speed).toHaveValue('1');
  await speed.selectOption('2');
  await expect.poll(() => page.locator('#rv-video').evaluate(v => v.playbackRate)).toBe(2);
});

test('the QR download is a real dialog with format=fastmp4 and 20-minute cap', async ({ page }) => {
  const qr = page.getByTestId('review-qr');
  await expect(qr).toBeHidden();
  // Pick a valid 1-minute cut range so showQR gets past its guard.
  await page.evaluate(() => {
    document.getElementById('rv-cut-from').value = '2026-07-26T09:00:00';
    document.getElementById('rv-cut-to').value = '2026-07-26T09:01:00';
    document.getElementById('rv-cut-to').dispatchEvent(new Event('change'));
  });
  await page.locator('#rv-qr').click();
  await expect(qr).toBeVisible();
  const href = await page.locator('#rv-qr-link').getAttribute('href');
  expect(href).toContain('format=fastmp4');
  expect(href).toContain('download=1');
  expect(href).toContain('token=tok');
  await page.locator('#rv-qr-close').click();
  await expect(qr).toBeHidden();

  // Enforce 20-minute cap on QR fastmp4 export.
  await page.evaluate(() => {
    document.getElementById('rv-cut-from').value = '2026-07-26T09:00:00';
    document.getElementById('rv-cut-to').value = '2026-07-26T09:25:00';
    document.getElementById('rv-cut-to').dispatchEvent(new Event('change'));
  });
  await page.locator('#rv-qr').click();
  await expect(qr).toBeHidden();
  await expect(page.locator('#toast-container')).toContainText('20 phút');
});

test('Canvas timeline scrubber renders HiDPI track, zooms, and supports keyboard nudging', async ({ page }) => {
  const canvas = page.getByTestId('review-timeline-canvas');
  await expect(canvas).toBeVisible();
  await expect(page.locator('#rv-msg')).toContainText('2 đoạn ghi');

  const metrics = await canvas.evaluate((cv) => {
    const ctx = cv.getContext('2d');
    const data = ctx.getImageData(0, 0, Math.min(cv.width, 300), Math.min(cv.height, 160)).data;
    let nonZero = 0;
    for (let i = 3; i < data.length; i += 4) if (data[i] > 0) nonZero++;
    return { w: cv.width, h: cv.height, nonZero };
  });
  expect(metrics.w).toBeGreaterThanOrEqual(200);
  expect(metrics.h).toBeGreaterThanOrEqual(160);
  expect(metrics.nonZero).toBeGreaterThan(200);

  const spanBefore = await page.getByTestId('scrubber-window-span').textContent();
  await page.getByTestId('scrubber-zoom-in').click();
  await expect(page.getByTestId('scrubber-window-span')).not.toHaveText(spanBefore);

  const playBefore = await page.getByTestId('scrubber-playhead-time').textContent();
  await canvas.focus();
  await page.keyboard.press('Shift+ArrowRight');
  await expect(page.getByTestId('scrubber-playhead-time')).not.toHaveText(playBefore);
});

test('cut nudge buttons adjust start/end timestamps bidirectionally and meet 44px tap targets', async ({ page }) => {
  await page.evaluate(() => {
    document.getElementById('rv-cut-from').value = '2026-07-26T09:00:00';
    document.getElementById('rv-cut-to').value = '2026-07-26T09:01:00';
    document.getElementById('rv-cut-to').dispatchEvent(new Event('change'));
  });

  const startPlus5 = page.locator('[data-nudge-target="cutStart"][data-nudge-sec="5"]');
  const endPlus30 = page.locator('[data-nudge-target="cutEnd"][data-nudge-sec="30"]');
  const endMinus1 = page.locator('[data-nudge-target="cutEnd"][data-nudge-sec="-1"]');

  await assertMinTapTarget(startPlus5, 44);
  await assertMinTapTarget(endPlus30, 44);

  await startPlus5.click();
  await expect(page.locator('#rv-cut-from')).toHaveValue('2026-07-26T09:00:05');

  await endPlus30.click();
  await expect(page.locator('#rv-cut-to')).toHaveValue('2026-07-26T09:01:30');

  await endMinus1.click();
  await expect(page.locator('#rv-cut-to')).toHaveValue('2026-07-26T09:01:29');
});

test('mobile layout orders video visually above controls with zero horizontal overflow', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== 'mobile');
  await assertNoHorizontalOverflow(page);

  const videoBox = await page.locator('#rv-video').boundingBox();
  const sourceBox = await page.getByTestId('review-source').boundingBox();
  const controlsBox = await page.locator('.review-controls').boundingBox();
  expect(videoBox).not.toBeNull();
  expect(sourceBox).not.toBeNull();
  expect(controlsBox).not.toBeNull();
  expect(videoBox.y).toBeLessThan(controlsBox.y);
  expect(videoBox.y).toBeLessThan(sourceBox.y);

  await assertMinTapTarget(page.getByTestId('scrubber-zoom-in'), 44);
  await assertMinTapTarget(page.getByTestId('scrubber-zoom-out'), 44);

  // Advanced custom date/range starts collapsed on mobile and expands without overflow.
  const adv = page.locator('#rv-advanced');
  await expect(adv).not.toHaveAttribute('open', '');
  await adv.locator('summary').click();
  await expect(adv).toHaveAttribute('open', '');
  await assertNoHorizontalOverflow(page);
});
