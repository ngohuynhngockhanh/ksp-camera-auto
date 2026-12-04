const { test, expect } = require('@playwright/test');
const { openApp, assertNoHorizontalOverflow, assertMinTapTarget } = require('./fixtures');

test('login page renders self-contained UI, password toggle, and lockout message', async ({ page }, testInfo) => {
  await page.goto('/login.html?err=locked');
  await expect(page.locator('#err')).toBeVisible();
  await expect(page.locator('#err')).toContainText('30 phút');

  const pw = page.locator('#password');
  const toggle = page.locator('#pw-toggle');
  await expect(pw).toHaveAttribute('type', 'password');
  await expect(pw).toHaveAttribute('autocomplete', 'new-password');
  await toggle.click();
  await expect(pw).toHaveAttribute('type', 'text');

  await page.locator('#theme-toggle').click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');

  if (testInfo.project.name === 'mobile') {
    await assertNoHorizontalOverflow(page);
    await assertMinTapTarget(toggle, 44);
    await assertMinTapTarget(page.locator('button[type="submit"]'), 44);
  }
});

test('viewer role locks UI strictly to #review and hides admin chrome', async ({ page }, testInfo) => {
  await openApp(page, {
    hash: 'cameras/list',
    overrides: {
      '/api/config': { role: 'viewer', maxReviewHours: 72, redbidaEnabled: false },
    },
  });

  await expect(page.locator('#view-review')).toBeVisible();
  await expect(page.locator('body')).toHaveClass(/role-viewer/);
  await expect(page.getByTestId('settings-toggle')).toBeHidden();
  if (testInfo.project.name === 'mobile') {
    await expect(page.locator('#bottomnav')).toBeHidden();
  }
});

test('dashboard displays 6-vendor summary, box telemetry, and has zero mobile overflow', async ({ page }, testInfo) => {
  await openApp(page, { hash: 'dashboard' });
  await expect(page.locator('#stat-total')).toHaveText('3');
  await expect(page.locator('#dash-vendor-breakdown')).toContainText('Raysharp');
  await expect(page.locator('#dash-box-health')).toContainText('18.4%');
  if (testInfo.project.name === 'mobile') {
    await assertNoHorizontalOverflow(page);
  }
});
