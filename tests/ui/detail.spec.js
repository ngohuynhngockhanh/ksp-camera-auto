const { test, expect } = require('@playwright/test');
const { openApp, assertNoHorizontalOverflow } = require('./fixtures');

const CAM = 'cameras/cam/cam-1';

test('tabs are routed and the live preview survives switching them', async ({ page }) => {
  await openApp(page, { hash: CAM + '/osd' });
  await expect(page.getByTestId('camera-detail')).toBeVisible();
  await expect(page.getByTestId('detail-channel-name')).toHaveValue('Cổng chính');

  // Start the stream on the OSD tab...
  await page.getByTestId('live-start').click();
  await expect(page.locator('#cd-live')).toBeVisible();
  await expect(page.getByTestId('live-stop')).toBeVisible();
  const src = await page.locator('#cd-live').getAttribute('src');

  // ...walk through every other tab; the stream must keep running. The old
  // modal stopped it on every tab change, which is what this page fixes.
  for (const tab of ['picture', 'video', 'audio', 'network', 'ptz', 'maint']) {
    await page.getByTestId('detail-tab-' + tab).click();
    await expect(page.locator('#ce-panel-' + tab)).toBeVisible();
    expect(decodeURIComponent(new URL(page.url()).hash)).toBe('#' + CAM + '/' + tab);
    await expect(page.locator('#cd-live')).toBeVisible();
  }
  expect(await page.locator('#cd-live').getAttribute('src')).toBe(src);

  await page.getByTestId('live-stop').click();
  await expect(page.locator('#cd-live')).toBeHidden();
  await expect(page.getByTestId('live-start')).toBeVisible();
});

test('a deep-linked tab opens directly', async ({ page }) => {
  await openApp(page, { hash: CAM + '/ptz' });
  await expect(page.locator('#ce-panel-ptz')).toBeVisible();
  await expect(page.locator('#ce-panel-osd')).toBeHidden();
});

test('unsupported tabs are disabled with a reason, not hidden', async ({ page }) => {
  await openApp(page, {
    hash: 'cameras/cam/cam-2/osd',
    overrides: {
      '/api/cameras': [
        { id: 'cam-2', name: 'Kho hàng', host: '192.168.1.11', port: 80, vendor: 'hikvision', username: 'operator', password: 'secret-two' },
        { id: 'tvt-1', name: 'TVT Cam', host: '192.168.1.60', port: 80, vendor: 'tvt', username: 'admin', password: 'x' },
      ],
    },
  });

  // cam-2 is Hikvision/EZVIZ: PTZ, Picture, Maint, Video, Network are unlocked;
  // Audio and AI remain disabled with a clear reason.
  await expect(page.getByTestId('camera-detail')).toBeVisible();
  for (const tab of ['picture', 'ptz', 'maint', 'video', 'network']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }
  for (const tab of ['audio', 'ai']) {
    const btn = page.getByTestId('detail-tab-' + tab);
    await expect(btn).toBeVisible();
    await expect(btn).toBeDisabled();
    await expect(btn).toHaveAttribute('title', /Chỉ /);
  }

  // Limited vendor (TVT): picture/ptz/audio/maint/network/ai are visible & disabled with reason.
  await page.evaluate(() => { location.hash = '#cameras/cam/tvt-1/osd'; });
  await expect(page.locator('#detail-name')).toHaveText('TVT Cam');
  for (const tab of ['picture', 'ptz', 'audio', 'maint', 'network', 'ai']) {
    const btn = page.getByTestId('detail-tab-' + tab);
    await expect(btn).toBeVisible();
    await expect(btn).toBeDisabled();
    await expect(btn).toHaveAttribute('title', /tvt/i);
  }
  await expect(page.getByTestId('detail-tab-video')).toBeEnabled();
});

test('Hikvision/EZVIZ unlocks Picture sliders, PTZ controls, and Maint (Storage + Time/NTP + Reboot)', async ({ page }) => {
  let picPost = null;
  const ptzCmds = [];
  let autoRebootCalled = false;

  await openApp(page, {
    hash: 'cameras/cam/cam-2/picture',
    overrides: {
      '/api/picture': route => {
        if (route.request().method() === 'POST') {
          picPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({ ok: true, color: { Brightness: 180, Contrast: 110, Saturation: 120, Hue: 130 }, options: {} }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            color: { Brightness: 100, Contrast: 110, Saturation: 120, Hue: 130 },
            options: {},
            caps: { Flip: 'false', Mirror: 'false', Rotate90: 'false', DayNightColor: 'false', WhiteBalance: '0', NightOptions: 'false' },
          }),
        });
      },
      '/api/ptz': route => {
        ptzCmds.push(JSON.parse(route.request().postData()));
        return route.fulfill({ contentType: 'application/json', body: '{"ok":true}' });
      },
      '/api/autoreboot': route => {
        autoRebootCalled = true;
        return route.fulfill({ status: 400, contentType: 'application/json', body: '{"error":"unsupported"}' });
      },
    },
  });

  // Picture tab: color-only EZVIZ sliders appear in Lite mode with unique IDs and save cleanly.
  const brightSlider = page.locator('#ce-picture-lite-body input[data-pf-key="Brightness"]');
  await expect(brightSlider).toBeVisible();
  await expect(brightSlider).toHaveValue('100');
  const duplicates = await page.evaluate(() => {
    const ids = Array.from(document.querySelectorAll('#ce-panel-picture [id]')).map(el => el.id);
    const seen = new Set();
    return ids.filter(id => (seen.has(id) ? true : (seen.add(id), false)));
  });
  expect(duplicates).toEqual([]);
  await brightSlider.fill('180');
  await page.locator('#ce-picture-save').click();
  await expect.poll(() => picPost && picPost.color && picPost.color.Brightness).toBe(180);

  // PTZ tab: start/stop works for Hikvision/EZVIZ.
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.locator('#ce-panel-ptz')).toBeVisible();
  const up = page.locator('.ptz-btn[data-ptz="Up"]');
  await up.hover();
  await page.mouse.down();
  await expect.poll(() => ptzCmds.length).toBeGreaterThan(0);
  await page.mouse.up();
  await expect.poll(() => ptzCmds.length).toBeGreaterThan(1);
  expect(ptzCmds[0]).toMatchObject({ id: 'cam-2', code: 'Up', start: true });
  expect(ptzCmds[ptzCmds.length - 1]).toMatchObject({ id: 'cam-2', code: 'Up', start: false });

  // Maint tab: shows Reboot, Storage, and Device Time/NTP cleanly without calling /api/autoreboot.
  await page.getByTestId('detail-tab-maint').click();
  const maintBody = page.getByTestId('detail-maint-body');
  await expect(maintBody.locator('#maint-reboot-btn')).toBeVisible();
  await expect(maintBody.locator('#maint-storage')).toContainText('SD-0');
  await expect(maintBody.locator('#maint-storage')).toContainText('HEALTHY');
  await expect(maintBody.locator('#dt-value')).toBeVisible();
  expect(autoRebootCalled).toBe(false);
});

test('OSD lines save through /api/osd', async ({ page }) => {
  let osdBody = null;
  await openApp(page, {
    hash: CAM + '/osd',
    overrides: {
      '/api/osd': route => {
        osdBody = JSON.parse(route.request().postData());
        route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, appliedLines: 2 }) });
      },
    },
  });

  await expect(page.locator('.ce-osd-line').first()).toHaveValue('KSP');
  await page.locator('.ce-osd-line').nth(1).fill('Cổng trước');
  await page.getByTestId('detail-save-osd').click();

  await expect.poll(() => osdBody && osdBody.lines[1]).toBe('Cổng trước');
  expect(osdBody.id).toBe('cam-1');
});

test('the network tab renders the single shared editor', async ({ page }) => {
  await openApp(page, { hash: CAM + '/network' });
  const body = page.getByTestId('detail-network-body');
  await expect(body).toBeVisible();
  await expect(page.locator('#net-ip')).toHaveValue('192.168.1.10');
  await expect(page.locator('#net-gw')).toHaveValue('192.168.1.1');
  // There is exactly one network editor in the document now — the modal copy
  // (ids ce-net-*) is gone.
  await expect(page.locator('#ce-net-body')).toHaveCount(0);
});

test('the maintenance tab reads storage and the reboot control', async ({ page }) => {
  await openApp(page, { hash: CAM + '/maint' });
  const body = page.getByTestId('detail-maint-body');
  await expect(body.locator('#maint-reboot-btn')).toBeVisible();
  await expect(body.locator('#maint-storage')).toContainText('SD-0');
  await expect(body.locator('#maint-storage')).toContainText('HEALTHY');
});

test('PTZ buttons drive start and stop commands', async ({ page }) => {
  const cmds = [];
  await openApp(page, {
    hash: CAM + '/ptz',
    overrides: {
      '/api/ptz': route => {
        cmds.push(JSON.parse(route.request().postData()));
        route.fulfill({ contentType: 'application/json', body: '{"ok":true}' });
      },
    },
  });

  const up = page.locator('.ptz-btn[data-ptz="Up"]');
  await up.hover();
  await page.mouse.down();
  await expect.poll(() => cmds.length).toBeGreaterThan(0);
  await page.mouse.up();
  await expect.poll(() => cmds.length).toBeGreaterThan(1);

  expect(cmds[0]).toMatchObject({ code: 'Up', start: true });
  expect(cmds[cmds.length - 1]).toMatchObject({ code: 'Up', start: false });
});

test('the NVR channel picker is populated from the device', async ({ page }) => {
  await openApp(page, { hash: 'cameras/cam/nvr-1/osd' });
  const sel = page.getByTestId('detail-channel');
  await expect(sel).toBeEnabled();
  await expect(sel.locator('option')).toHaveCount(2);
  await expect(sel.locator('option').first()).toContainText('Kênh 1');
});

test('a plain camera has no channel picker to fiddle with', async ({ page }) => {
  await openApp(page, { hash: CAM + '/osd' });
  await expect(page.getByTestId('detail-channel')).toBeDisabled();
});

test('picture tab assigns unique IDs across lite and full editors', async ({ page }) => {
  await openApp(page, { hash: CAM + '/picture' });
  await expect(page.locator('#ce-picture-lite-body [data-pf-key="WhiteBalance"]')).toBeVisible();
  const duplicates = await page.evaluate(() => {
    const ids = Array.from(document.querySelectorAll('#ce-panel-picture [id]')).map(el => el.id);
    const seen = new Set();
    return ids.filter(id => (seen.has(id) ? true : (seen.add(id), false)));
  });
  expect(duplicates).toEqual([]);
});

test('Raysharp AI tab configures sensitivity, alarm linkage, event push, and live SSE feed', async ({ page }) => {
  let linkageBody = null;
  let pushBody = null;
  await openApp(page, {
    hash: 'cameras/cam/rs-1/ai',
    overrides: {
      '/api/cameras': [
        { id: 'rs-1', name: 'Raysharp AI', host: '192.168.1.50', port: 80, vendor: 'raysharp', username: 'admin', password: 'x' },
      ],
      '/api/ai/linkage': route => {
        if (route.request().method() === 'POST') {
          linkageBody = JSON.parse(route.request().postData());
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, data: linkageBody.changes }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ id: 'rs-1', channel: 0, ability: 'HumanVehicle', data: { record: true, buzzer: false, email: false, push: true } }) });
      },
      '/api/ai/event-push': route => {
        pushBody = JSON.parse(route.request().postData());
        return route.fulfill({ contentType: 'application/json', body: '{"ok":true}' });
      },
      '/api/events/stream': 'data: ' + JSON.stringify({ id: 'ev-1', device_id: 'rs-1', channel: 1, event_type: 'human_vehicle', source: 'webhook', timestamp: '2026-12-04 20:00:00' }) + '\n\n',
    },
  });

  await expect(page.locator('#ce-ai-body')).toContainText('HumanVehicle');
  await expect(page.locator('#ce-ai-events-tbody')).toContainText('human_vehicle');

  await page.locator('[data-ai-ability="HumanVehicle"]').click();
  await expect(page.getByTestId('ai-ability-editor')).toBeVisible();
  await expect(page.locator('#ai-ed-sens')).toHaveAttribute('type', 'range');
  await page.locator('#ai-ed-sens').fill('80');
  await expect(page.locator('#ai-ed-sens-out')).toHaveText('80');

  await page.locator('.ai-linkage-cb[data-linkage-key="buzzer"]').check();
  await page.locator('#ai-linkage-save').click();
  await expect.poll(() => linkageBody && linkageBody.changes.buzzer).toBe(true);

  await page.locator('#ai-push-host').fill('192.168.1.2');
  await page.locator('#ai-push-save').click();
  await expect.poll(() => pushBody && pushBody.targetHost).toBe('192.168.1.2');
});

test('Hikvision/EZVIZ Network tab reads & saves IPv4/DHCP/Gateway/DNS and Wi-Fi + AP scan', async ({ page }) => {
  const pageErrors = [];
  page.on('pageerror', err => pageErrors.push(err.message));

  let netPost = null;
  let wifiPost = null;

  await openApp(page, {
    hash: 'cameras/cam/ezviz-1/network',
    overrides: {
      '/api/cameras': [
        { id: 'ezviz-1', name: 'EZVIZ Phòng khách', host: '192.168.1.230', port: 8000, vendor: 'hikvision', username: 'admin', password: 'secret' },
      ],
      '/api/network': route => {
        if (route.request().method() === 'POST') {
          netPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({ ok: true, note: 'Đã lưu cấu hình mạng.' }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            defaultInterface: '1',
            interfaces: {
              1: {
                DhcpEnable: true,
                IPAddress: '192.168.1.230',
                SubnetMask: '255.255.255.0',
                DefaultGateway: '192.168.1.1',
                DnsServers: ['8.8.8.8', '8.8.4.4'],
                PhysicalAddress: '02:00:5e:aa:bb:cc',
                MTU: 1500,
              },
            },
          }),
        });
      },
      '/api/wifi': route => {
        if (route.request().method() === 'POST') {
          wifiPost = JSON.parse(route.request().postData());
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true }) });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            wlan0: {
              SSID: 'Lab-WiFi-5G',
              Enable: true,
              Encryption: 'WPA2-PSK',
              EncryptType: 'AES',
              Connected: true,
              Status: 1,
              IPAddress: '192.168.1.230',
              PhysicalAddress: '02:00:5e:aa:bb:cc',
            },
          }),
        });
      },
      '/api/wifi-scan': {
        devices: [
          { ssid: 'Lab-WiFi-5G', bssid: '', authMode: 'WPA2-PSK', linkQuality: 94 },
          { ssid: 'Lab-WiFi-2G', bssid: '', authMode: 'WPA-PSK', linkQuality: 42 },
        ],
      },
    },
  });

  await expect(page.getByTestId('detail-network-body')).toBeVisible();
  await expect(page.locator('#net-dhcp')).toBeChecked();
  await expect(page.locator('#net-static-fields')).toBeHidden();
  await expect(page.locator('#net-macmtu')).toContainText('02:00:5e:aa:bb:cc');
  await expect(page.locator('#net-macmtu')).toContainText('1500');

  // Switch DHCP off -> fill static IPv4/Mask/GW/DNS -> confirm & save.
  await page.locator('#net-dhcp').uncheck();
  await expect(page.locator('#net-static-fields')).toBeVisible();
  await expect(page.locator('#net-ip')).toHaveValue('192.168.1.230');
  await page.locator('#net-ip').fill('192.168.1.99');
  await page.locator('#net-dns1').fill('1.1.1.1');
  await page.locator('#net-dns2').fill('8.8.8.8');
  await page.locator('#net-confirm-risk').check();
  await page.locator('#net-save-btn').click();
  await page.locator('#confirm-ok').click();

  await expect.poll(() => netPost && netPost.ipAddress).toBe('192.168.1.99');
  expect(netPost).toMatchObject({
    id: 'ezviz-1',
    interface: '1',
    dhcpEnable: false,
    ipAddress: '192.168.1.99',
    subnetMask: '255.255.255.0',
    gateway: '192.168.1.1',
    dns: ['1.1.1.1', '8.8.8.8'],
  });

  // Wi-Fi metadata, AP scan with RSSI bars, chip click, and save.
  await expect(page.locator('#net-wifi-meta')).toContainText('Đã kết nối');
  await expect(page.locator('#net-wifi-meta')).toContainText('WPA2-PSK');
  await expect(page.locator('#net-wifi-ssid')).toHaveValue('Lab-WiFi-5G');

  await page.locator('#net-wifi-scan-btn').click();
  const chips = page.locator('#net-wifi-scan-results .wifi-rssi-meter');
  await expect(chips).toHaveCount(2);
  await expect(chips.nth(0)).toContainText('Lab-WiFi-5G');
  await expect(chips.nth(0)).toContainText('(94%)');
  await expect(chips.nth(0).locator('.wifi-signal-bar.active-high')).toHaveCount(4);
  await expect(chips.nth(1)).toContainText('Lab-WiFi-2G');
  await expect(chips.nth(1)).toContainText('(42%)');
  await expect(chips.nth(1).locator('.wifi-signal-bar.active-med')).toHaveCount(1);

  await chips.nth(1).click();
  await expect(page.locator('#net-wifi-ssid')).toHaveValue('Lab-WiFi-2G');
  const fixtureKey = 'lab-wifi-fixture-01';
  await page.locator('#net-wifi-pass').fill(fixtureKey);
  await page.locator('#net-wifi-confirm-risk').check();
  await page.locator('#net-wifi-save-btn').click();
  await page.locator('#confirm-ok').click();

  await expect.poll(() => wifiPost && wifiPost.ssid).toBe('Lab-WiFi-2G');
  expect(wifiPost).toMatchObject({
    id: 'ezviz-1',
    interface: 'wlan0',
    ssid: 'Lab-WiFi-2G',
  });
  expect(wifiPost.password).toBe(fixtureKey);

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
});

test('Hikvision HTTP-only wired camera handles 501 /api/wifi gracefully on Network tab', async ({ page }) => {
  const pageErrors = [];
  page.on('pageerror', err => pageErrors.push(err.message));

  await openApp(page, {
    hash: 'cameras/cam/cam-2/network',
    overrides: {
      '/api/network': {
        defaultInterface: '1',
        interfaces: {
          1: {
            DhcpEnable: false,
            IPAddress: '192.168.1.11',
            SubnetMask: '255.255.255.0',
            DefaultGateway: '192.168.1.1',
            DnsServers: ['8.8.8.8'],
            PhysicalAddress: '02:00:5e:00:00:11',
            MTU: 1500,
          },
        },
      },
      '/api/wifi': route => route.fulfill({
        status: 501,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'cấu hình SSID/mật khẩu Wi-Fi chỉ hỗ trợ qua cổng 8000/8443 cho Hikvision/EZVIZ' }),
      }),
    },
  });

  await expect(page.getByTestId('detail-network-body')).toBeVisible();
  await expect(page.locator('#net-ip')).toHaveValue('192.168.1.11');
  await expect(page.locator('#net-gw')).toHaveValue('192.168.1.1');
  await expect(page.locator('#net-wifi-unsupported')).toBeVisible();
  await expect(page.locator('#net-wifi-save-btn')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
});
