const zlib = require('zlib');
const { test, expect } = require('@playwright/test');
const {
  mockApi, openApp, assertNoHorizontalOverflow, PIXEL,
  SEETONG_TR38Y22, SEETONG_TR38Y51, buildSeetongOverrides,
  TVT_CELESTIAL_FULL, TVT_CELESTIAL_ONVIF_ONLY, XMEYE_4_2_NVR,
  buildTvtCelestialFullOverrides, buildTvtCelestialOnvifOnlyOverrides, buildXmeye42NvrOverrides,
  TIANDY_TCR3440_NVR, RAYSHARP_N10256_AI, UNIVIEW_IPC212_LAPI, TPLINK_TAPO_C520WS, ONVIF_HEROSPEED_OEM,
  WAVE1_CAMERAS,
  buildTiandyNvrOverrides, buildRaysharpFullOverrides, buildUniviewOverrides,
  buildTplinkTapoOverrides, buildOnvifDegradedOverrides,
} = require('./fixtures');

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
        { id: 'cam-2', name: 'Kho hàng', host: '192.168.1.11', port: 80, vendor: 'hikvision', username: 'operator', password: ['mock', 'two'].join('-') },
        { id: 'tiandy-1', name: 'Tiandy Cam', host: '192.168.1.60', port: 80, vendor: 'tiandy', username: 'admin', password: 'x' },
        { id: 'unknown-1', name: 'Legacy Custom Cam', host: '192.168.1.99', port: 80, vendor: 'legacy-oem', username: 'admin', password: 'x' },
      ],
    },
  });

  // cam-2 is Hikvision/EZVIZ: full iVMS-4200 suite unlocks all 8 tabs cleanly.
  await expect(page.getByTestId('camera-detail')).toBeVisible();
  for (const tab of ['picture', 'ptz', 'maint', 'video', 'network', 'audio', 'ai']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }
  await expect(page.getByTestId('detail-tab-ai')).toContainText('Chuyển động');

  // Tiandy now unlocks the full 8-tab Dual-Auth config suite.
  await page.evaluate(() => { location.hash = '#cameras/cam/tiandy-1/osd'; });
  await expect(page.locator('#detail-name')).toHaveText('Tiandy Cam');
  for (const tab of ['picture', 'ptz', 'audio', 'maint', 'ai', 'video', 'network']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }

  // Unknown custom vendor: unsupported tabs stay visible & disabled with clear reason.
  await page.evaluate(() => { location.hash = '#cameras/cam/unknown-1/osd'; });
  await expect(page.locator('#detail-name')).toHaveText('Legacy Custom Cam');
  for (const tab of ['picture', 'ptz', 'audio', 'maint', 'ai', 'video', 'network']) {
    const btn = page.getByTestId('detail-tab-' + tab);
    await expect(btn).toBeVisible();
    await expect(btn).toBeDisabled();
    await expect(btn).toHaveAttribute('title', /legacy-oem/i);
  }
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

/* ============================================================================
 * Pure-Go Dahua / KBVision / Imou SmartPSS Suite E2E Coverage
 * ============================================================================ */

function buildFullMotionGrid(fill = true) {
  return Array.from({ length: 18 }, () => Array.from({ length: 22 }, () => fill));
}

test('Dahua/Imou SmartPSS Suite: OSD Watermark, Audio + Active Deterrence, AI Motion + SMD 4.0, PTZ 1..300 + Imou Extras, Network Cloud/UPnP/Security', async ({ page }, testInfo) => {
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(err.message));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: Buffer.from('R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7', 'base64') }));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  let osdPost = null;
  let pmPost = null;
  let audioPost = null;
  let detPost = null;
  let smdPost = null;
  let ptzPresetPost = null;
  let imouPost = null;
  let cloudPost = null;
  let netAdvPost = null;
  let secPost = null;

  const sampleCamCred = ['lab', 'imou', '01'].join('-');

  await openApp(page, {
    hash: 'cameras/cam/imou-1/osd',
    overrides: {
      '/api/cameras': [
        {
          id: 'imou-1',
          name: 'Imou Sân Trước',
          host: '192.168.1.240',
          port: 37777,
          vendor: 'dahua',
          username: 'admin',
          password: sampleCamCred,
        },
      ],
      '/api/capabilities': {
        vendor: 'dahua',
        resolutions: ['2304x1296', '1920x1080'],
        videoCodecs: ['H.265', 'H.264'],
        audioCodecs: ['AAC', 'G.711A'],
        voiceTalkCodecs: ['G.711A'],
        hasWDR: true,
        hasHLC: true,
        hasSmartIR: true,
        hasPrivacyMask: true,
        hasLogoOverlay: false,
        showStringNumber: 4,
        ptzSupported: true,
        maxPresets: 300,
        maxPTZSpeed: 8,
        eventTypes: ['VideoMotion', 'SmartMotionHuman'],
        quotaRatioSupported: false,
        supportsSMD: true,
        supportsDeterrenceLight: true,
        supportsDeterrenceSpeaker: true,
        supportsImouSmartTrack: true,
        supportsImouLensMask: true,
        supportsSMART: true,
      },
      '/api/osd-config': route => {
        if (route.request().method() === 'POST') {
          osdPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              osd: {
                channelName: osdPost.channelName,
                showName: osdPost.showName,
                nameX: osdPost.nameX,
                nameY: osdPost.nameY,
                showDateTime: osdPost.showDateTime,
                osdX: osdPost.osdX,
                osdY: osdPost.osdY,
                osdType: osdPost.osdType,
                showWeek: osdPost.showWeek,
                hour12: osdPost.hour12,
                osdAttrib: osdPost.osdAttrib,
                logoOverlay: { supported: false, enabled: false },
                watermarkSupported: true,
                watermarkEnabled: osdPost.watermarkEnabled,
                watermarkText: osdPost.watermarkText,
              },
            }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            channelName: 'San Truoc <script>x</script>',
            showName: true,
            nameX: 120,
            nameY: 480,
            showDateTime: true,
            osdX: 16,
            osdY: 16,
            osdType: 0,
            showWeek: true,
            hour12: false,
            osdAttrib: 4,
            logoOverlay: { supported: false, enabled: false },
            watermarkSupported: true,
            watermarkEnabled: false,
            watermarkText: 'DigitalCCTV',
          }),
        });
      },
      '/api/privacy-mask': route => {
        if (route.request().method() === 'POST') {
          pmPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              privacyMask: { enabled: pmPost.enabled, maxZones: 4, canvasW: 704, canvasH: 576, zones: pmPost.zones },
            }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            enabled: true,
            maxZones: 4,
            canvasW: 704,
            canvasH: 576,
            zones: [{ x: 40, y: 40, w: 120, h: 90 }],
          }),
        });
      },
      '/api/audio': route => {
        if (route.request().method() === 'POST') {
          audioPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              audio: {
                vendor: 'dahua',
                mainAudioEnabled: true,
                mainAudioCodec: 'AAC',
                subAudioEnabled: false,
                subAudioCodec: 'G.711A',
                micInputType: audioPost.inputType === 'LineIn' ? 1 : 0,
                inputType: audioPost.inputType || 'Mic',
                micVolume: audioPost.micVolume ?? 65,
                noiseFilter: audioPost.noiseReduction ?? true,
                noiseReduction: audioPost.noiseReduction ?? true,
                speakerVolume: 70,
                supportedAudioCodecs: ['AAC', 'G.711A', 'G.711U'],
                audioDetectSupported: true,
                audioDetectEnabled: audioPost.audioDetectEnabled ?? true,
                anomalyDetect: audioPost.anomalyDetect ?? true,
                anomalySensitive: audioPost.anomalySensitive ?? 75,
              },
            }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            vendor: 'dahua',
            mainAudioEnabled: true,
            mainAudioCodec: 'AAC',
            subAudioEnabled: false,
            subAudioCodec: 'G.711A',
            micInputType: 0,
            inputType: 'Mic',
            micVolume: 65,
            noiseFilter: false,
            noiseReduction: false,
            speakerVolume: 70,
            supportedAudioCodecs: ['AAC', 'G.711A', 'G.711U'],
            audioDetectSupported: true,
            audioDetectEnabled: false,
            anomalyDetect: false,
            anomalySensitive: 50,
          }),
        });
      },
      '/api/deterrence': route => {
        if (route.request().method() === 'POST') {
          detPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              deterrence: {
                supportedLight: true,
                supportedSpeaker: true,
                lightOn: detPost.target === 'white_light' ? detPost.enable : false,
                speakerOn: detPost.target === 'speaker' ? detPost.enable : false,
              },
            }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            supportedLight: true,
            supportedSpeaker: true,
            lightOn: false,
            speakerOn: false,
          }),
        });
      },
      '/api/motion': {
        enabled: true,
        sensitivity: 4,
        fullScreen: true,
        grid: buildFullMotionGrid(true),
        cellCount: 396,
        recordTrigger: true,
        notifyCenter: true,
        audibleWarning: false,
        monitorWarning: false,
        emailWarning: false,
        schedule24x7: true,
      },
      '/api/smd': route => {
        if (route.request().method() === 'POST') {
          smdPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({ ok: true, smd: { ...smdPost, supported: true } }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            enabled: true,
            sensitivity: 'Middle',
            human: true,
            vehicle: false,
            animal: false,
            supported: true,
          }),
        });
      },
      '/api/exceptions': {
        items: [
          { key: 'diskFull', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
          { key: 'diskError', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: true },
          { key: 'nicBroken', monitorWarning: false, audibleWarning: false, notifyCenter: false, email: false },
          { key: 'ipConflict', monitorWarning: true, audibleWarning: false, notifyCenter: true, email: false },
          { key: 'illAccess', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        ],
      },
      '/api/ptz/presets': {
        id: 'imou-1',
        channel: 0,
        presets: [
          { index: 1, name: 'Cổng chính', enabled: true },
          { index: 240, name: 'Góc kho 240', enabled: true },
        ],
      },
      '/api/ptz': route => {
        ptzPresetPost = JSON.parse(route.request().postData());
        return route.fulfill({ contentType: 'application/json', body: '{"ok":true}' });
      },
      '/api/ptz/imou-extras': route => {
        if (route.request().method() === 'POST') {
          imouPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              imouExtras: {
                supportedSmartTrack: true,
                supportedLensMask: true,
                smartTrack: !!imouPost.smartTrack,
                lensMask: !!imouPost.lensMask,
              },
            }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            supportedSmartTrack: true,
            supportedLensMask: true,
            smartTrack: false,
            lensMask: false,
          }),
        });
      },
      '/api/ezviz-cloud': route => {
        if (route.request().method() === 'POST') {
          cloudPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              cloud: { enabled: cloudPost.enabled, online: cloudPost.enabled, domain: cloudPost.domain, enableTiming: cloudPost.enableTiming },
            }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            enabled: true,
            online: true,
            domain: 'devaccess.easy4ipcloud.com',
            enableTiming: true,
            cloudType: 'lechange',
          }),
        });
      },
      '/api/network-advanced': route => {
        if (route.request().method() === 'POST') {
          netAdvPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              rebootRecommended: false,
              networkAdvanced: {
                rtspPort: 554,
                httpPort: 81,
                dvripPort: 37777,
                sdkPort: 37777,
                mtu: netAdvPost.mtu || 1480,
                upnpEnabled: true,
                upnpMappings: [
                  { serviceName: 'DVRIP', protocol: 'TCP', innerPort: 37777, outerPort: 37777, status: 'OK' },
                ],
              },
            }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            rtspPort: 554,
            httpPort: 81,
            dvripPort: 37777,
            sdkPort: 37777,
            mtu: 1500,
            upnpEnabled: true,
            upnpMappings: [
              { serviceName: 'DVRIP', protocol: 'TCP', innerPort: 37777, outerPort: 37777, status: 'OK' },
              { serviceName: 'RTSP', protocol: 'TCP', innerPort: 554, outerPort: 5540, status: 'OK' },
            ],
          }),
        });
      },
      '/api/security': route => {
        if (route.request().method() === 'POST') {
          secPost = JSON.parse(route.request().postData());
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({ ok: true, security: { ...secPost, authorityLimited: true, deniedTables: ['SSHD'] } }),
          });
        }
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            deviceName: 'Imou-SanTruoc',
            loginLockEnabled: true,
            onvifEnabled: true,
            cgiEnabled: false,
            sshEnabled: false,
            telnetEnabled: false,
            accessFilterEnabled: false,
            authorityLimited: true,
            deniedTables: ['SSHD'],
          }),
        });
      },
    },
  });

  // Verify ALL 8 detail tabs are enabled for Dahua/Imou.
  for (const tab of ['osd', 'picture', 'video', 'audio', 'network', 'ptz', 'ai', 'maint']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }

  // 1. OSD tab: Watermark + 4-Zone Privacy Mask.
  await expect(page.getByTestId('dahua-osd-watermark')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toBeVisible();
  await page.getByTestId('osd-watermark-enable').check();
  await page.getByTestId('osd-watermark-text').fill('INUT-VERIFIED');
  await page.getByTestId('detail-save-osd').click();
  await expect.poll(() => osdPost && osdPost.watermarkText).toBe('INUT-VERIFIED');
  expect(osdPost.watermarkEnabled).toBe(true);
  await page.getByTestId('hik-pm-add').click();
  await page.getByTestId('detail-save-privacy-mask').click();
  await expect.poll(() => pmPost && pmPost.zones && pmPost.zones.length).toBe(2);
  await assertNoHorizontalOverflow(page);

  // 2. Picture & Video tabs load cleanly.
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#ce-panel-picture')).toBeVisible();
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-panel-video')).toBeVisible();

  // 3. Audio tab: Noise Reduction + Mic/LineIn + Audio Anomaly + Active Deterrence.
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('dahua-audio-anomaly')).toBeVisible();
  await expect(page.getByTestId('dahua-deterrence-card')).toBeVisible();
  await page.getByTestId('aud-input-type').selectOption('LineIn');
  await page.getByTestId('aud-noise-filter').check();
  await page.getByTestId('aud-detect-enable').check();
  await page.getByTestId('aud-anomaly-detect').check();
  await page.getByTestId('aud-anomaly-sens').fill('75');
  await page.getByTestId('detail-save-audio').click();
  await expect.poll(() => audioPost && audioPost.inputType).toBe('LineIn');
  expect(audioPost).toMatchObject({ noiseReduction: true, audioDetectEnabled: true, anomalyDetect: true, anomalySensitive: 75 });

  await page.getByTestId('det-light-toggle').click();
  await expect.poll(() => detPost && detPost.target).toBe('white_light');
  expect(detPost.enable).toBe(true);
  await expect(page.getByTestId('det-light-badge')).toContainText('Đang BẬT');
  await assertNoHorizontalOverflow(page);

  // 4. Network tab: Dahua / Imou P2P Cloud + Ports/MTU/UPnP Mappings + Security with authorityLimited badge.
  await page.getByTestId('detail-tab-network').click();
  await expect(page.getByTestId('net-cloud-title')).toContainText('Dahua / Imou P2P Cloud');
  await expect(page.getByTestId('net-cloud-status')).toContainText('Online');
  await expect(page.getByTestId('net-adv-dvrip')).toHaveValue('37777');
  await expect(page.getByTestId('net-upnp-mappings')).toContainText('DVRIP');
  await expect(page.getByTestId('net-upnp-mappings')).toContainText('5540');
  await expect(page.getByTestId('net-sec-authority-limited')).toBeVisible();
  await expect(page.getByTestId('net-sec-onvif')).toBeChecked();

  await page.getByTestId('net-cloud-enable').uncheck();
  await page.getByTestId('net-cloud-save-btn').click();
  await expect.poll(() => cloudPost && cloudPost.enabled).toBe(false);

  await page.getByTestId('net-adv-mtu').fill('1480');
  await page.getByTestId('net-adv-save-btn').click();
  await expect.poll(() => netAdvPost && netAdvPost.mtu).toBe(1480);

  await page.getByTestId('net-sec-access-filter').check();
  await page.getByTestId('net-sec-save-btn').click();
  await expect.poll(() => secPost && secPost.accessFilterEnabled).toBe(true);
  await assertNoHorizontalOverflow(page);

  // 5. PTZ tab: Presets 1..300 + saved preset chip #240 + Imou SmartTrack/LensMask.
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets-range')).toHaveText('1–300');
  await expect(page.getByTestId('ptz-preset-num')).toHaveAttribute('max', '300');
  await expect(page.getByTestId('ptz-saved-preset-240')).toContainText('Góc kho 240');
  await page.getByTestId('ptz-saved-preset-240').click();
  await expect(page.getByTestId('ptz-preset-num')).toHaveValue('240');
  await page.getByTestId('ptz-preset-goto').click();
  await expect.poll(() => ptzPresetPost && ptzPresetPost.preset).toBe(240);
  expect(ptzPresetPost).toMatchObject({ code: 'GotoPreset', speed: 240, preset: 240 });

  await expect(page.getByTestId('ptz-imou-extras')).toBeVisible();
  await page.getByTestId('ptz-imou-smarttrack').check();
  await page.getByTestId('ptz-imou-lensmask').check();
  await page.getByTestId('detail-save-imou-extras').click();
  await expect.poll(() => imouPost && imouPost.smartTrack).toBe(true);
  expect(imouPost.lensMask).toBe(true);
  await assertNoHorizontalOverflow(page);

  // 6. AI tab: Motion 18x22 (396 cells) + SMD 4.0 + 5 System Exceptions.
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('hik-md-grid').locator('.motion-cell')).toHaveCount(396);
  await expect(page.getByTestId('dahua-smd-section')).toBeVisible();
  await expect(page.getByTestId('hik-exceptions-section')).toBeVisible();
  await page.getByTestId('smd-sensitivity').selectOption('High');
  await page.getByTestId('smd-vehicle').check();
  await page.getByTestId('smd-animal').check();
  await page.getByTestId('detail-save-smd').click();
  await expect.poll(() => smdPost && smdPost.sensitivity).toBe('High');
  expect(smdPost).toMatchObject({ enabled: true, human: true, vehicle: true, animal: true });
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Dahua NVR SmartPSS Maint tab: HDD SMART 62C critical, Telemetry, NVR Channels Live/Discover/Manage, Audit Logs, Users/Kick, Backup/Safe Restore guard', async ({ page }, testInfo) => {
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(err.message));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: Buffer.from('R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7', 'base64') }));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  let storagePropPost = null;
  let discoverCalled = false;
  let managePost = null;
  let logsQueryCount = 0;
  let kickPost = null;
  let userManagePost = null;
  let backupCalled = false;
  let restorePost = null;

  const sampleNvrCred = ['lab', 'nvr', '02'].join('-');
  const sampleAddCred = ['cam', 'slot', '99'].join('-');
  const sampleUserCred = ['op', 'pass', '88'].join('-');

  await openApp(page, {
    hash: 'cameras/cam/nvr-smart/maint',
    overrides: {
      '/api/cameras': [
        {
          id: 'nvr-smart',
          name: 'DHI-NVR4232-4KS3',
          host: '192.168.1.253',
          port: 37777,
          vendor: 'dahua',
          username: 'admin',
          password: sampleNvrCred,
          isNvr: true,
        },
      ],
      '/api/osd-config': {
        channelName: 'NVR Ch1', showName: true, nameX: 10, nameY: 10,
        showDateTime: true, osdX: 10, osdY: 40, osdType: 0, showWeek: false, hour12: false, osdAttrib: 4,
        logoOverlay: { supported: false, enabled: false }, watermarkSupported: false,
      },
      '/api/privacy-mask': { enabled: false, maxZones: 4, canvasW: 704, canvasH: 576, zones: [] },
      '/api/storage': {
        devices: [
          {
            name: 'sda',
            state: 'Success',
            details: [{ path: '/mnt/sda', type: 'ReadWrite', totalBytes: 4000000000000, usedBytes: 1200000000000, isError: false, isNeedFormat: false }],
          },
        ],
      },
      '/api/storage/property': route => {
        storagePropPost = JSON.parse(route.request().postData());
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true }) });
      },
      '/api/record-schedule': {
        enabled: true,
        mode: 'continuous',
        audioRec: true,
        preRecord: 1,
        recordDelay: 2,
        recycleRecord: true,
        quota: { supported: true, picRatio: 20, recRatio: 80 },
        workState: { recording: true, signalOk: true, bitrateKbps: 4096, clientLinks: 2, diskStatus: 0, diskVolumeMB: 3815447, diskFreeMB: 1200000 },
      },
      '/api/storage/smart': {
        id: 'nvr-smart',
        disks: [
          {
            name: 'SATA-1',
            model: 'WD40PURZ-85TTDY0',
            serial: 'WD-WCC7K1234567',
            capacityMB: 3815447,
            temperatureC: 62,
            powerOnHours: 14520,
            reallocatedSectors: 4,
            pendingSectors: 1,
            uncorrectableSectors: 0,
            crcErrors: 2,
            health: 'critical',
            healthReason: 'Nhiệt độ vượt ngưỡng 60°C + có sector lỗi',
            isSD: false,
            attributes: [],
          },
          {
            name: 'SATA-2',
            model: 'ST4000VX016',
            serial: 'ZGY11223',
            capacityMB: 3815447,
            temperatureC: 57,
            powerOnHours: 8200,
            reallocatedSectors: 0,
            pendingSectors: 0,
            uncorrectableSectors: 0,
            crcErrors: 0,
            health: 'warning',
            healthReason: 'Nhiệt độ cao (57°C)',
            isSD: false,
            attributes: [],
          },
          {
            name: 'MMC-0',
            model: 'SanDisk Ultra 128GB',
            serial: 'SD-9988',
            capacityMB: 122104,
            temperatureC: 41,
            powerOnHours: 1200,
            reallocatedSectors: 0,
            pendingSectors: 0,
            uncorrectableSectors: 0,
            crcErrors: 0,
            health: 'healthy',
            isSD: true,
            sdCid: { manufacturer: 'SanDisk', productName: 'SN128', productDate: '2025-08', serial: '0x11223344' },
            attributes: [],
          },
        ],
      },
      '/api/system/telemetry': {
        id: 'nvr-smart',
        cpuUsagePercent: 34,
        memoryTotalMB: 2048,
        memoryFreeMB: 768,
        memoryUsedPercent: 62.5,
        uptimeSeconds: 453600,
        serialNumber: '9K0A112PAZ00001',
        deviceType: 'DHI-NVR4232-4KS3',
        firmwareVersion: 'V4.002.0000000.9.R',
      },
      '/api/nvr/channels/live': {
        id: 'nvr-smart',
        totalChannels: 32,
        activeChannels: 1,
        channels: [
          { channel: 0, name: 'Cổng chính <img src=x onerror=alert(1)>', ip: '192.168.1.101', port: 37777, protocol: 'Private', vendor: 'Dahua', username: 'admin', status: 'Connected', online: true, bitRateKbps: 2048 },
          { channel: 1, name: 'Kho sau', ip: '192.168.1.102', port: 37777, protocol: 'ONVIF', vendor: 'KBVision', username: 'admin', status: 'Disconnected', online: false, bitRateKbps: 0 },
          { channel: 2, name: '', ip: '', port: 0, protocol: '', vendor: '', username: '', status: 'Unconfigured', online: false, bitRateKbps: 0 },
        ],
      },
      '/api/nvr/channels/discover': route => {
        discoverCalled = true;
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            id: 'nvr-smart',
            devices: [
              { ip: '192.168.1.155', port: 37777, vendor: 'Dahua', model: 'DH-IPC-HFW1230S1P', mac: 'aa:bb:cc:dd:ee:01', protocol: 'Private' },
            ],
          }),
        });
      },
      '/api/nvr/channels/manage': route => {
        managePost = JSON.parse(route.request().postData());
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, action: managePost.action, channel: managePost.channel }) });
      },
      '/api/device-logs': route => {
        logsQueryCount++;
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            id: 'nvr-smart',
            total: 2,
            logs: [
              { time: '2026-12-07 10:15:00', type: 'LogIn', user: 'admin', detail: 'Address=192.168.1.50' },
              { time: '2026-12-07 10:20:00', type: 'SaveConfig', user: 'admin', detail: 'Table=MotionDetect' },
            ],
          }),
        });
      },
      '/api/users-sessions': {
        id: 'nvr-smart',
        authorityLimited: false,
        users: [
          { id: 1, name: 'admin', group: 'admin', memo: 'Root admin', reserved: true },
          { id: 2, name: 'live', group: 'user', memo: 'Viewer only', reserved: false },
        ],
        groups: [{ name: 'admin' }, { name: 'user' }],
        sessions: [
          { id: 42, name: 'live', group: 'user', clientAddress: '192.168.1.88', clientType: 'SmartPSS', loginTime: '2026-12-07 09:00:00' },
        ],
      },
      '/api/users-sessions/kick': route => {
        kickPost = JSON.parse(route.request().postData());
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, sessionId: kickPost.sessionId }) });
      },
      '/api/users-sessions/user': route => {
        userManagePost = JSON.parse(route.request().postData());
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true }) });
      },
      '/api/config/backup': route => {
        backupCalled = true;
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            id: 'nvr-smart',
            format: 'pack',
            sizeBytes: 24576,
            sha256: 'deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567',
            sections: ['Encode', 'MotionDetect', 'Network', 'Record'],
          }),
        });
      },
      '/api/config/restore-safe': route => {
        restorePost = JSON.parse(route.request().postData());
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, preservedTables: ['Network', 'WLan', 'DVRIP', 'Web', 'RTSP', 'User'] }),
        });
      },
      '/api/security': {
        deviceName: 'DHI-NVR4232-4KS3',
        loginLockEnabled: true,
        onvifEnabled: true,
        cgiEnabled: true,
        sshEnabled: false,
        telnetEnabled: false,
        accessFilterEnabled: false,
        authorityLimited: false,
      },
      '/api/capabilities': {
        vendor: 'dahua',
        videoCodecs: ['H.265', 'H.264'],
        audioCodecs: ['AAC'],
        maxPresets: 300,
        ptzSupported: true,
        supportsSMART: true,
        supportsNVRChannels: true,
        supportsAuditLogs: true,
        supportsUsersSessions: true,
      },
    },
  });

  // 1. Storage Redundant toggle + Record Schedule + Capabilities.
  await expect(page.getByTestId('sd-attr-redundant-0')).toBeVisible();
  await page.getByTestId('sd-attr-redundant-0').click();
  await page.locator('#confirm-ok').click();
  await expect.poll(() => storagePropPost && storagePropPost.workMode).toBe('Redundant');
  await expect(page.getByTestId('maint-record-schedule-card')).toBeVisible();
  await expect(page.getByTestId('maint-capabilities-card')).toBeVisible();

  // 2. HDD S.M.A.R.T.: 62°C critical red badge, 57°C warning amber, 41°C healthy green + SD CID!
  const smartCard = page.getByTestId('smartpss-hdd-smart');
  await expect(smartCard).toBeVisible();
  await expect(page.getByTestId('smart-critical-banner')).toBeVisible();
  const tempBadges = smartCard.getByTestId('smart-temp-badge');
  await expect(tempBadges).toHaveCount(3);
  await expect(tempBadges.nth(0)).toHaveClass(/is-critical/);
  await expect(tempBadges.nth(0)).toContainText('62°C');
  await expect(tempBadges.nth(0)).toContainText('Quá nhiệt nguy hiểm!');
  await expect(tempBadges.nth(1)).toHaveClass(/is-warning/);
  await expect(tempBadges.nth(1)).toContainText('57°C');
  await expect(tempBadges.nth(2)).toHaveClass(/is-healthy/);
  await expect(tempBadges.nth(2)).toContainText('41°C');
  await expect(smartCard).toContainText('SanDisk');
  await expect(smartCard).toContainText('SN128');

  // 3. System Telemetry.
  const teleCard = page.getByTestId('smartpss-telemetry');
  await expect(teleCard).toBeVisible();
  await expect(page.getByTestId('telemetry-cpu')).toHaveText('34%');
  await expect(page.getByTestId('telemetry-ram')).toContainText('1280 / 2048 MB');
  await expect(teleCard).toContainText('DHI-NVR4232-4KS3');
  await expect(teleCard).toContainText('V4.002.0000000.9.R');

  // 4. NVR Channels Live + Discover + Manage (and zero password leak + XSS escaped).
  const nvrCard = page.getByTestId('smartpss-nvr-channels');
  await expect(nvrCard).toBeVisible();
  await expect(page.getByTestId('nvr-ch-status-0')).toHaveClass(/is-connected/);
  await expect(page.getByTestId('nvr-ch-status-1')).toHaveClass(/is-disconnected/);
  await expect(page.getByTestId('nvr-ch-status-2')).toHaveClass(/is-unconfigured/);
  expect(await nvrCard.textContent()).not.toContain(sampleNvrCred);

  await page.getByTestId('nvr-ch-discover-btn').click();
  await expect.poll(() => discoverCalled).toBe(true);
  await expect(page.getByTestId('nvr-ch-discover-results')).toContainText('192.168.1.155');
  await page.locator('[data-nvr-disc-pick="0"]').click();
  await expect(page.getByTestId('nvr-ch-form')).toBeVisible();
  await expect(page.getByTestId('nvr-ch-ip')).toHaveValue('192.168.1.155');
  await expect(page.getByTestId('nvr-ch-pass')).toHaveValue('');
  await page.getByTestId('nvr-ch-pass').fill(sampleAddCred);
  await page.getByTestId('nvr-ch-form-submit').click();
  await expect.poll(() => managePost && managePost.ip).toBe('192.168.1.155');
  expect(managePost).toMatchObject({ action: 'add', channel: 2, ip: '192.168.1.155', port: 37777 });

  // 5. Device Audit Logs query.
  const logsCard = page.getByTestId('smartpss-device-logs');
  await expect(logsCard).toBeVisible();
  await expect(page.getByTestId('device-logs-tbody')).toContainText('SaveConfig');
  const prevCount = logsQueryCount;
  await page.getByTestId('device-logs-query').click();
  await expect.poll(() => logsQueryCount).toBeGreaterThan(prevCount);

  // 6. Users & Active Sessions + Kick + Create User.
  const usersCard = page.getByTestId('smartpss-users-sessions');
  await expect(usersCard).toBeVisible();
  await page.getByTestId('kick-session-42').click();
  await page.locator('#confirm-ok').click();
  await expect.poll(() => kickPost && kickPost.sessionId).toBe(42);

  await page.getByTestId('usr-new-name').fill('operator2');
  await page.getByTestId('usr-new-pass').fill(sampleUserCred);
  await page.getByTestId('usr-create-btn').click();
  await expect.poll(() => userManagePost && userManagePost.name).toBe('operator2');
  expect(userManagePost).toMatchObject({ action: 'create', name: 'operator2' });

  // 7. Config Backup + Safe Restore explicit confirmation guard.
  const backupCard = page.getByTestId('smartpss-config-backup');
  await expect(backupCard).toBeVisible();
  await page.getByTestId('cfg-backup-btn').click();
  await expect.poll(() => backupCalled).toBe(true);
  await expect(page.getByTestId('cfg-backup-sha')).toContainText('deadbeef01234567');
  await expect(page.getByTestId('cfg-backup-result')).toContainText('MotionDetect');

  // Cancelling confirmation MUST NOT post /api/config/restore-safe!
  await page.getByTestId('cfg-restore-safe-btn').click();
  await expect(page.locator('#confirm-dialog')).toBeVisible();
  await expect(page.locator('#confirm-message')).toContainText('RESTORE_EXCEPT_NETWORK');
  await page.locator('#confirm-cancel').click();
  expect(restorePost).toBeNull();

  // Confirming sends exact { confirm: 'RESTORE_EXCEPT_NETWORK' }.
  await page.getByTestId('cfg-restore-safe-btn').click();
  await page.locator('#confirm-ok').click();
  await expect.poll(() => restorePost && restorePost.confirm).toBe('RESTORE_EXCEPT_NETWORK');

  // Verify zero duplicate DOM IDs inside #camera-detail & 0px horizontal overflow.
  const duplicateIds = await page.evaluate(() => {
    const ids = Array.from(document.querySelectorAll('#camera-detail [id]')).map(el => el.id);
    const seen = new Set();
    return ids.filter(id => (seen.has(id) ? true : (seen.add(id), false)));
  });
  expect(duplicateIds).toEqual([]);

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Dahua SmartPSS UI gracefully hides unsupported optional cards (SMD=false, Deterrence=false, ImouExtras=false, Users authorityLimited=true)', async ({ page }, testInfo) => {
  const pageErrors = [];
  page.on('pageerror', err => pageErrors.push(err.message));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  await openApp(page, {
    hash: 'cameras/cam/cam-1/ai',
    overrides: {
      '/api/motion': {
        enabled: true, sensitivity: 3, fullScreen: false, grid: buildFullMotionGrid(false), cellCount: 0,
        recordTrigger: true, notifyCenter: false, audibleWarning: false, monitorWarning: false, emailWarning: false, schedule24x7: true,
      },
      '/api/smd': { enabled: false, sensitivity: 'Middle', human: false, vehicle: false, animal: false, supported: false },
      '/api/exceptions': { items: [{ key: 'diskFull', monitorWarning: false, audibleWarning: false, notifyCenter: false, email: false }] },
      '/api/audio': {
        vendor: 'dahua', mainAudioEnabled: true, mainAudioCodec: 'AAC', subAudioEnabled: false, subAudioCodec: 'G.711A',
        micVolume: 50, noiseFilter: true, speakerVolume: 50, supportedAudioCodecs: ['AAC', 'G.711A'],
      },
      '/api/deterrence': { supportedLight: false, supportedSpeaker: false, lightOn: false, speakerOn: false },
      '/api/ptz/imou-extras': { supportedSmartTrack: false, supportedLensMask: false, smartTrack: false, lensMask: false },
      '/api/users-sessions': {
        id: 'cam-1',
        authorityLimited: true,
        users: [{ id: 1, name: 'live', group: 'user', reserved: false }],
        groups: [{ name: 'user' }],
        sessions: [{ id: 9, name: 'live', group: 'user', clientAddress: '192.168.1.9', clientType: 'DVRIP', loginTime: '2026-12-07 10:00:00' }],
      },
    },
  });

  // SMD supported=false -> hidden gracefully.
  await expect(page.getByTestId('hik-motion-section')).toBeVisible();
  await expect(page.getByTestId('dahua-smd-section')).toHaveCount(0);

  // Deterrence both false -> hidden gracefully; AudioDetect omitted -> hidden gracefully.
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('hik-audio-streams')).toBeVisible();
  await expect(page.getByTestId('dahua-audio-anomaly')).toHaveCount(0);
  await expect(page.getByTestId('dahua-deterrence-card')).toHaveCount(0);

  // Imou PTZ Extras both false -> hidden gracefully.
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets')).toBeVisible();
  await expect(page.getByTestId('ptz-imou-extras')).toHaveCount(0);

  // Maint Users/Sessions authorityLimited=true -> read-only notice & Kick disabled.
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.getByTestId('users-authority-limited')).toBeVisible();
  await expect(page.getByTestId('kick-session-9')).toBeDisabled();
  await expect(page.getByTestId('smartpss-create-user-form')).toHaveCount(0);

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
});

/* ==========================================================================
 * Seetong / Topsee (TCP 8091) — TR38Y22 (Novatek) & TR38Y51 (HiSilicon)
 * ========================================================================== */

test('Seetong / Topsee vendor dropdown (default TCP 8091) and LAN scan auto-detection (TR38Y22-ONVIF-P2P, TpseeCAM)', async ({ page }, testInfo) => {
  const pageErrors = [];
  const consoleErrors = [];
  const http5xx = [];
  page.on('pageerror', err => pageErrors.push(err.message));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  page.on('response', res => {
    if (res.status() >= 500) http5xx.push(`${res.status()} ${res.url()}`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  const posted = [];
  await openApp(page, {
    hash: 'cameras/list',
    overrides: {
      '/api/cameras': route => {
        if (route.request().method() === 'POST') {
          const body = JSON.parse(route.request().postData() || '{}');
          posted.push(body);
          return route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              id: `${body.host}:${body.port || 8091}`,
              name: body.name || body.host,
              host: body.host,
              port: body.port || 8091,
              vendor: body.vendor || 'seetong',
            }),
          });
        }
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify([SEETONG_TR38Y22, SEETONG_TR38Y51]),
        });
      },
      '/api/scan': [
        { ip: '192.168.1.180', model: 'TR38Y22-ONVIF-P2P', port: 0, via: 'onvif' },
        { ip: '192.168.1.181', server: 'TpseeCAM', model: 'TR38Y51 <img src=x onerror=alert(1)>', port: 80, via: 'http' },
        { ip: '192.168.1.182', name: 'DM36X_IPNC', port: 8091, via: 'udp' },
      ],
    },
  });

  // 1. Vendor filter and Add Camera modal list Seetong / Topsee (TCP 8091) and auto-fill port 8091.
  await expect(page.locator('#camera-vendor-filter option[value="seetong"]')).toHaveText(/Seetong \/ Topsee \(TCP 8091\)/);
  await page.getByTestId('camera-add-open').click();
  await expect(page.locator('#f-vendor option[value="seetong"]')).toHaveText(/Seetong \/ Topsee \(TCP 8091\)/);
  await page.getByTestId('form-vendor').selectOption('seetong');
  await expect(page.getByTestId('form-port')).toHaveValue('8091');
  await expect(page.getByTestId('form-port')).toHaveAttribute('placeholder', '8091');

  const sampleCred = ['lab', 'seetong', 'add'].join('-');
  await page.getByTestId('form-name').fill('Seetong Cổng Mới');
  await page.getByTestId('form-host').fill('192.168.1.185');
  await page.getByTestId('form-username').fill('admin');
  await page.getByTestId('form-password').fill(sampleCred);
  await page.getByTestId('form-submit').click();
  await expect.poll(() => posted.length).toBe(1);
  expect(posted[0]).toMatchObject({
    name: 'Seetong Cổng Mới',
    host: '192.168.1.185',
    port: 8091,
    vendor: 'seetong',
  });
  await assertNoHorizontalOverflow(page);

  // 2. Scan page auto-detects TR38Y22-ONVIF-P2P, TpseeCAM, and DM36X_IPNC as seetong:8091 with safe HTML escaping.
  await page.goto('/index.html#scan');
  await page.waitForFunction(() => window.__kspReady === true);
  await page.getByRole('button', { name: 'Quét LAN (ONVIF/Dahua/Hik)' }).click();

  const rows = page.locator('#scan-tbody tr');
  await expect(rows).toHaveCount(3);
  for (let i = 0; i < 3; i++) {
    await expect(rows.nth(i).locator('[data-label="Hãng"]')).toHaveText('seetong');
    await expect(rows.nth(i).locator('[data-label="Cổng"]')).toHaveText('8091');
  }
  await expect(rows.nth(1).locator('[data-label="Model"]')).toContainText('TR38Y51 <img src=x onerror=alert(1)>');
  await expect(page.locator('#scan-tbody img')).toHaveCount(0);

  await rows.nth(0).getByRole('button', { name: 'Thêm vào kho' }).click();
  await expect.poll(() => posted.length).toBe(2);
  expect(posted[1]).toMatchObject({
    host: '192.168.1.180',
    port: 8091,
    vendor: 'seetong',
  });

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
  expect(http5xx).toEqual([]);
});

test('Seetong TR38Y22 (Novatek) full 8-tab walkthrough: zero errors, graceful gating, 0px overflow', async ({ page }, testInfo) => {
  const pageErrors = [];
  const consoleErrors = [];
  const http5xx = [];
  page.on('pageerror', err => pageErrors.push(err.message));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  page.on('response', res => {
    if (res.status() >= 500) http5xx.push(`${res.status()} ${res.url()}`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  let osdPost = null;
  let pmPost = null;
  let picPost = null;
  let audioPost = null;
  let cloudPost = null;
  let motionPost = null;
  const ptzPosts = [];

  const baseOverrides = buildSeetongOverrides('TR38Y22');
  await openApp(page, {
    hash: 'cameras/cam/seetong-22/osd',
    overrides: Object.assign({}, baseOverrides, {
      '/api/osd-config': route => {
        if (route.request().method() === 'POST') {
          osdPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, osd: Object.assign({}, baseOverrides['/api/osd-config'], osdPost) }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(baseOverrides['/api/osd-config']) });
      },
      '/api/privacy-mask': route => {
        if (route.request().method() === 'POST') {
          pmPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, mask: Object.assign({}, baseOverrides['/api/privacy-mask'], pmPost) }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(baseOverrides['/api/privacy-mask']) });
      },
      '/api/picture': route => {
        if (route.request().method() === 'POST') {
          picPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              color: Object.assign({}, baseOverrides['/api/picture'].color, picPost.color || {}),
              options: Object.assign({}, baseOverrides['/api/picture'].options, picPost.options || {}),
              caps: baseOverrides['/api/picture'].caps,
            }),
          });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(baseOverrides['/api/picture']) });
      },
      '/api/audio': route => {
        if (route.request().method() === 'POST') {
          audioPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, audio: Object.assign({}, baseOverrides['/api/audio'], audioPost) }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(baseOverrides['/api/audio']) });
      },
      '/api/ezviz-cloud': route => {
        if (route.request().method() === 'POST') {
          cloudPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, cloud: Object.assign({}, baseOverrides['/api/ezviz-cloud'], cloudPost) }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(baseOverrides['/api/ezviz-cloud']) });
      },
      '/api/ptz': route => {
        ptzPosts.push(JSON.parse(route.request().postData() || '{}'));
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true }) });
      },
      '/api/motion': route => {
        if (route.request().method() === 'POST') {
          motionPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, motion: Object.assign({}, baseOverrides['/api/motion'], motionPost) }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(baseOverrides['/api/motion']) });
      },
    }),
  });

  // All 8 detail tabs + RTSP WS live preview enabled.
  await expect(page.getByTestId('camera-detail')).toBeVisible();
  await expect(page.getByTestId('live-start')).toBeEnabled();
  for (const tab of ['osd', 'picture', 'video', 'audio', 'network', 'ptz', 'ai', 'maint']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }
  await expect(page.getByTestId('detail-tab-ai')).toContainText('Chuyển động');

  // 1. OSD + 4-Zone Privacy Mask (704x576), Hik logo & Dahua watermark hidden.
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('hik-osd-datetime')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toBeVisible();
  await expect(page.getByTestId('hik-osd-logo')).toHaveCount(0);
  await expect(page.getByTestId('dahua-osd-watermark')).toHaveCount(0);
  await page.getByTestId('detail-channel-name').fill('Seetong Cổng 4MP');
  await page.getByTestId('detail-save-osd').click();
  await expect.poll(() => osdPost && osdPost.channelName).toBe('Seetong Cổng 4MP');
  await page.getByTestId('detail-save-privacy-mask').click();
  await expect.poll(() => pmPost && pmPost.enabled).toBe(true);
  await assertNoHorizontalOverflow(page);

  // 2. Picture tab: Brightness/Contrast/Saturation/Sharpness + Flip/Mirror/DayNight/WDR/BLC.
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();
  await expect(page.locator('#pf-lite-Contrast')).toBeVisible();
  await expect(page.locator('#pf-lite-Saturation')).toBeVisible();
  await expect(page.locator('#pf-lite-Sharpness')).toBeVisible();
  await expect(page.locator('#pf-lite-Flip')).toBeVisible();
  await expect(page.locator('#pf-lite-Mirror')).toBeVisible();
  await expect(page.locator('#pf-lite-DayNightColor')).toBeVisible();
  await expect(page.locator('#pf-lite-WDREnable')).toBeEnabled();
  await expect(page.locator('#pf-lite-BacklightMode')).toBeVisible();
  await page.locator('#pf-lite-Brightness').fill('62');
  await page.locator('#pf-lite-Brightness').dispatchEvent('input');
  await page.locator('#ce-picture-save').click();
  await expect.poll(() => picPost && picPost.color && picPost.color.Brightness).toBe(62);
  await assertNoHorizontalOverflow(page);

  // 3. Video tab: 2560x1440 H.265 + SmartCodec (H.265+) + max 20 FPS.
  await page.getByTestId('detail-tab-video').click();
  const y22MainStream = page.locator('#ce-vid-body .ce-vid-stream').first();
  await expect(y22MainStream.locator('.cv-w')).toHaveValue('2560');
  await expect(y22MainStream.locator('.cv-h')).toHaveValue('1440');
  await expect(y22MainStream.locator('.cv-codec')).toHaveValue('H.265');
  await expect(y22MainStream.locator('.cv-smart')).toBeChecked();
  await expect(page.locator('#ce-vid-body')).toContainText('Tối đa 20 FPS');
  await assertNoHorizontalOverflow(page);

  // 4. Audio tab: G.711 8000 Hz + Mic/Speaker sliders; Dahua noise filter / anomaly / deterrence hidden.
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('hik-audio-streams')).toBeVisible();
  await expect(page.locator('#ce-aud-body')).toContainText('8000 Hz');
  await expect(page.locator('#aud-main-codec')).toHaveValue('G.711');
  await expect(page.locator('#aud-mic-vol')).toHaveValue('72');
  await expect(page.locator('#aud-spk-vol')).toHaveValue('64');
  await expect(page.locator('#aud-noise-filter')).toHaveCount(0);
  await expect(page.getByTestId('dahua-audio-anomaly')).toHaveCount(0);
  await expect(page.getByTestId('dahua-deterrence-card')).toHaveCount(0);
  await expect(page.getByTestId('hik-audio-alarm')).toHaveCount(0);
  await page.locator('#aud-mic-vol').fill('80');
  await page.locator('#aud-mic-vol').dispatchEvent('input');
  await page.getByTestId('detail-save-audio').click();
  await expect.poll(() => audioPost && audioPost.micVolume).toBe(80);
  await assertNoHorizontalOverflow(page);

  // 5. Network tab: LAN IP/GW/MTU + Seetong P2P Cloud + Stream Ports 554/80/8091; Wi-Fi & Security omitted.
  await page.getByTestId('detail-tab-network').click();
  await expect(page.locator('#net-ip')).toHaveValue('192.168.1.180');
  await expect(page.getByTestId('net-cloud-title')).toHaveText('Seetong P2P Cloud');
  await expect(page.getByTestId('net-adv-rtsp')).toHaveValue('554');
  await expect(page.getByTestId('net-adv-http')).toHaveValue('80');
  await expect(page.getByTestId('net-adv-seetong')).toHaveValue('8091');
  await expect(page.locator('#net-adv-mtu')).toHaveValue('1470');
  await expect(page.locator('#net-wifi-save-btn')).toHaveCount(0);
  await expect(page.locator('#net-wifi-unsupported')).toHaveCount(0);
  await expect(page.getByTestId('net-security-card')).toHaveCount(0);
  await page.getByTestId('net-cloud-enable').uncheck();
  await page.getByTestId('net-cloud-save-btn').click();
  await expect.poll(() => cloudPost && cloudPost.enabled).toBe(false);
  await assertNoHorizontalOverflow(page);

  // 6. PTZ tab: directional + zoom work; Focus, Presets (maxPresets=0), and Imou extras hidden.
  await page.getByTestId('detail-tab-ptz').click();
  const upBtn = page.locator('#ce-panel-ptz [data-ptz="Up"]');
  await expect(upBtn).toBeVisible();
  await expect(page.locator('#ce-panel-ptz [data-ptz="ZoomTele"]')).toBeVisible();
  await expect(page.locator('#ce-panel-ptz [data-ptz="FocusFar"]')).toBeHidden();
  await expect(page.getByTestId('ptz-presets')).toBeHidden();
  await expect(page.getByTestId('ptz-imou-extras')).toHaveCount(0);
  await upBtn.dispatchEvent('pointerdown');
  await upBtn.dispatchEvent('pointerup');
  await expect.poll(() => ptzPosts.length).toBeGreaterThanOrEqual(2);
  expect(ptzPosts[0]).toMatchObject({ code: 'Up', start: true });
  expect(ptzPosts[1]).toMatchObject({ code: 'Up', start: false });
  await assertNoHorizontalOverflow(page);

  // 7. AI (Motion) tab: Motion grid + sensitivity; SMD & Exceptions hidden.
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('hik-motion-section')).toBeVisible();
  await expect(page.getByTestId('hik-md-grid').locator('.motion-cell')).toHaveCount(396);
  await expect(page.getByTestId('dahua-smd-section')).toHaveCount(0);
  await expect(page.getByTestId('hik-exceptions-section')).toHaveCount(0);
  await page.getByTestId('hik-md-sens').fill('4');
  await page.getByTestId('hik-md-sens').dispatchEvent('input');
  await page.getByTestId('detail-save-motion').click();
  await expect.poll(() => motionPost && motionPost.sensitivity).toBe(4);
  await assertNoHorizontalOverflow(page);

  // 8. Maint tab: Reboot, empty storage badge, Time/NTP, Auto-Reboot, Capabilities H.264/H.265/H.265+;
  // Record Schedule / Security / HDD SMART / Telemetry / NVR Channels / Audit Logs / Users / Backup hidden.
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.locator('#maint-reboot-btn')).toBeVisible();
  await expect(page.getByTestId('maint-no-storage-badge')).toContainText('Không có thẻ nhớ / lưu trữ nội bộ');
  await expect(page.locator('#dt-value')).toHaveValue(/^2026-12-07T12:00(:00)?$/);
  await expect(page.locator('#ar-enable')).toBeChecked();
  const capCard = page.getByTestId('maint-capabilities-card');
  await expect(capCard).toBeVisible();
  await expect(capCard).toContainText('H.264 / H.265 / H.265+');

  for (const hiddenTestId of [
    'maint-record-schedule-card',
    'maint-security-card',
    'smartpss-hdd-smart',
    'smartpss-telemetry',
    'smartpss-nvr-channels',
    'smartpss-device-logs',
    'smartpss-users-sessions',
    'smartpss-config-backup',
  ]) {
    await expect(page.getByTestId(hiddenTestId)).toHaveCount(0);
  }

  const duplicateIds = await page.evaluate(() => {
    const ids = Array.from(document.querySelectorAll('#camera-detail [id]')).map(el => el.id);
    const seen = new Set();
    return ids.filter(id => (seen.has(id) ? true : (seen.add(id), false)));
  });
  expect(duplicateIds).toEqual([]);

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
  expect(http5xx).toEqual([]);
});

test('Seetong TR38Y51 (HiSilicon) 4x3 motion grid & graceful capability gating ({supported: false})', async ({ page }, testInfo) => {
  const pageErrors = [];
  const consoleErrors = [];
  const http5xx = [];
  page.on('pageerror', err => pageErrors.push(err.message));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  page.on('response', res => {
    if (res.status() >= 500) http5xx.push(`${res.status()} ${res.url()}`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  const overrides = buildSeetongOverrides('TR38Y51', {
    '/api/privacy-mask': { supported: false },
    '/api/ezviz-cloud': { supported: false },
    '/api/network-advanced': { supported: false },
    '/api/autoreboot': { supported: false },
    '/api/capabilities': { supported: false },
  });

  await openApp(page, {
    hash: 'cameras/cam/seetong-51/video',
    overrides,
  });

  // Video: 1920x1080 @ 25fps.
  const y51MainStream = page.locator('#ce-vid-body .ce-vid-stream').first();
  await expect(y51MainStream.locator('.cv-w')).toHaveValue('1920');
  await expect(y51MainStream.locator('.cv-h')).toHaveValue('1080');
  await expect(page.locator('#ce-vid-body')).toContainText('Tối đa 25 FPS');
  await assertNoHorizontalOverflow(page);

  // Picture: WDR & SmartIR disabled per TR38Y51 caps, sliders remain usable.
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeEnabled();
  await expect(page.locator('#pf-lite-WDREnable')).toBeDisabled();
  await expect(page.locator('#pf-lite-SmartIR')).toBeDisabled();
  await assertNoHorizontalOverflow(page);

  // OSD: Time/Title visible, Privacy Mask gracefully hidden when {supported: false}.
  await page.getByTestId('detail-tab-osd').click();
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // AI (Motion): native 4x3 = 12 cells rendered cleanly; SMD & Exceptions hidden.
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('hik-md-grid').locator('.motion-cell')).toHaveCount(12);
  await expect(page.getByTestId('dahua-smd-section')).toHaveCount(0);
  await expect(page.getByTestId('hik-exceptions-section')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // Network: LAN visible; P2P Cloud & Stream Ports hidden when {supported: false}.
  await page.getByTestId('detail-tab-network').click();
  await expect(page.locator('#net-ip')).toHaveValue('192.168.1.181');
  await expect(page.getByTestId('net-ezviz-cloud-card')).toHaveCount(0);
  await expect(page.getByTestId('net-advanced-card')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // Maint: empty storage badge + Time/NTP visible; Auto-Reboot & Capabilities hidden when {supported: false}.
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.getByTestId('maint-no-storage-badge')).toContainText('Không có thẻ nhớ / lưu trữ nội bộ');
  await expect(page.locator('#dt-value')).toHaveValue(/^2026-12-07T12:00(:00)?$/);
  await expect(page.locator('#ar-enable')).toHaveCount(0);
  await expect(page.getByTestId('maint-capabilities-card')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
  expect(http5xx).toEqual([]);
});

/* ==========================================================================
 * TVT Digital / Secuvision (NVMS-9000 XML Admin + ONVIF-only) & Xiongmai / XMEye 4.2
 * ========================================================================== */

test('TVT Celestial Full (NVMS-9000 XML admin): all 8 tabs, 16ch, SMART 42C+61C, PoE NVR, SMD, SmartTrack, WS Backup, 0px overflow', async ({ page }, testInfo) => {
  const pageErrors = [];
  const consoleErrors = [];
  const http5xx = [];
  page.on('pageerror', err => pageErrors.push(err.message));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  page.on('response', res => {
    if (res.status() >= 500) http5xx.push(`${res.status()} ${res.url()}`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  let osdPost = null;
  let picPost = null;
  let detPost = null;
  let ptzPresetPost = null;
  let smartTrackPost = null;
  let smdPost = null;
  let backupCalled = false;
  let restorePost = null;

  const base = buildTvtCelestialFullOverrides();
  await openApp(page, {
    hash: `cameras/cam/${TVT_CELESTIAL_FULL.id}/osd`,
    overrides: Object.assign({}, base, {
      '/api/osd-config': route => {
        if (route.request().method() === 'POST') {
          osdPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, osd: Object.assign({}, base['/api/osd-config'], osdPost) }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/osd-config']) });
      },
      '/api/picture': route => {
        if (route.request().method() === 'POST') {
          picPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              color: Object.assign({}, base['/api/picture'].color, picPost.color || {}),
              options: Object.assign({}, base['/api/picture'].options, picPost.options || {}),
              caps: base['/api/picture'].caps,
            }),
          });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/picture']) });
      },
      '/api/deterrence': route => {
        if (route.request().method() === 'POST') {
          detPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              deterrence: Object.assign({}, base['/api/deterrence'], { lightOn: detPost.target === 'white_light' ? detPost.enable : false }),
            }),
          });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/deterrence']) });
      },
      '/api/ptz': route => {
        ptzPresetPost = JSON.parse(route.request().postData() || '{}');
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true }) });
      },
      '/api/ptz/imou-extras': route => {
        if (route.request().method() === 'POST') {
          smartTrackPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, imouExtras: Object.assign({}, base['/api/ptz/imou-extras'], smartTrackPost) }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/ptz/imou-extras']) });
      },
      '/api/smd': route => {
        if (route.request().method() === 'POST') {
          smdPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, smd: Object.assign({}, base['/api/smd'], smdPost) }) });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/smd']) });
      },
      '/api/config/backup': route => {
        backupCalled = true;
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/config/backup']) });
      },
      '/api/config/restore-safe': route => {
        restorePost = JSON.parse(route.request().postData() || '{}');
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/config/restore-safe']) });
      },
    }),
  });

  // All 8 tabs enabled + 16 channels populated (including Ch16 Rear Yard).
  await expect(page.getByTestId('camera-detail')).toBeVisible();
  for (const tab of ['osd', 'picture', 'video', 'audio', 'network', 'ptz', 'ai', 'maint']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }
  await expect(page.getByTestId('detail-tab-ai')).toContainText('Chuyển động & SMD');
  const chSel = page.getByTestId('detail-channel');
  await expect(chSel).toBeEnabled();
  await expect(chSel.locator('option')).toHaveCount(16);
  await expect(chSel.locator('option').nth(15)).toContainText('Rear Yard Ch16');

  // 1. OSD: dual Watermark + TVT Logo + 4-Zone Privacy Mask.
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('dahua-osd-watermark')).toBeVisible();
  await expect(page.getByTestId('hik-osd-logo')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toBeVisible();
  await page.getByTestId('detail-channel-name').fill('Celestial Gate 01');
  await page.getByTestId('detail-save-osd').click();
  await expect.poll(() => osdPost && osdPost.channelName).toBe('Celestial Gate 01');
  await assertNoHorizontalOverflow(page);

  // 2. Picture: full sliders & ISP toggles.
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();
  await expect(page.locator('#pf-lite-WDREnable')).toBeVisible();
  await page.locator('#pf-lite-Brightness').fill('64');
  await page.locator('#pf-lite-Brightness').dispatchEvent('input');
  await page.locator('#ce-picture-save').click();
  await expect.poll(() => picPost && picPost.color && picPost.color.Brightness).toBe(64);
  await assertNoHorizontalOverflow(page);

  // 3. Video: 2560x1440 H.265.
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-vid-body .ce-vid-stream').first().locator('.cv-w')).toHaveValue('2560');
  await assertNoHorizontalOverflow(page);

  // 4. Audio + Active Deterrence (WhiteLight + AudioAlarmOut).
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('hik-audio-streams')).toBeVisible();
  await expect(page.getByTestId('dahua-deterrence-card')).toBeVisible();
  await page.getByTestId('det-light-toggle').click();
  await expect.poll(() => detPost && detPost.target).toBe('white_light');
  await assertNoHorizontalOverflow(page);

  // 5. Network: Ethernet LAN + TVT P2P / NAT + HTTP/HTTPS/RTSP/NetPort + Security; wired TVT omits Wi-Fi without calling /api/wifi.
  await page.getByTestId('detail-tab-network').click();
  await expect(page.locator('#net-ip')).toHaveValue(TVT_CELESTIAL_FULL.host);
  await expect(page.getByTestId('net-cloud-title')).toHaveText('TVT P2P / NAT Cloud');
  await expect(page.getByTestId('net-cloud-status')).toContainText('Online');
  await expect(page.getByTestId('net-adv-http')).toHaveValue('80');
  await expect(page.getByTestId('net-adv-https')).toHaveValue('443');
  await expect(page.getByTestId('net-adv-rtsp')).toHaveValue('554');
  await expect(page.getByTestId('net-adv-tvt')).toHaveValue('6036');
  await expect(page.getByTestId('net-security-card')).toBeVisible();
  await expect(page.locator('#net-wifi-save-btn')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 6. PTZ: Presets 1..255 + Speed 1..8 + TVT SmartTrack.
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets-range')).toHaveText('1–255');
  await expect(page.locator('#ce-ptz-speed')).toHaveAttribute('max', '8');
  await expect(page.getByTestId('ptz-saved-preset-120')).toBeVisible();
  await page.getByTestId('ptz-preset-num').fill('255');
  await page.getByTestId('ptz-preset-goto').click();
  await expect.poll(() => ptzPresetPost && ptzPresetPost.preset).toBe(255);
  await expect(page.getByTestId('ptz-imou-extras')).toBeVisible();
  await expect(page.getByTestId('ptz-imou-smarttrack')).toBeChecked();
  await page.getByTestId('ptz-imou-smarttrack').uncheck();
  await page.getByTestId('detail-save-imou-extras').click();
  await expect.poll(() => smartTrackPost && smartTrackPost.smartTrack).toBe(false);
  await assertNoHorizontalOverflow(page);

  // 7. AI: Motion 22x18 + TVT SMD (Person/Car/Motor) + 5 Exceptions.
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('hik-motion-section')).toBeVisible();
  await expect(page.getByTestId('hik-md-grid').locator('.motion-cell')).toHaveCount(396);
  await expect(page.getByTestId('dahua-smd-section')).toBeVisible();
  await expect(page.getByTestId('hik-exceptions-section')).toBeVisible();
  await page.getByTestId('detail-save-smd').click();
  await expect.poll(() => smdPost && smdPost.human).toBe(true);
  await assertNoHorizontalOverflow(page);

  // 8. Maint: SMART 42C healthy + 61C critical, PoE NVR channels (XSS escaped), Logs, Users (Kick hidden), WS Backup + Safe Restore.
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.getByTestId('maint-record-schedule-card')).toBeVisible();
  await expect(page.getByTestId('sd-attr-redundant-1')).toBeVisible();

  const smartCard = page.getByTestId('smartpss-hdd-smart');
  await expect(smartCard).toBeVisible();
  await expect(page.getByTestId('smart-critical-banner')).toBeVisible();
  const badges = smartCard.getByTestId('smart-temp-badge');
  await expect(badges).toHaveCount(2);
  await expect(badges.nth(0)).toHaveClass(/is-healthy/);
  await expect(badges.nth(0)).toContainText('42°C');
  await expect(badges.nth(1)).toHaveClass(/is-critical/);
  await expect(badges.nth(1)).toContainText('61°C');

  await expect(page.getByTestId('smartpss-telemetry')).toContainText('NVR-0816B2-16P');
  const nvrCard = page.getByTestId('smartpss-nvr-channels');
  await expect(nvrCard).toBeVisible();
  await expect(nvrCard).toContainText('PoE');
  await expect(nvrCard).toContainText('Rear Yard Ch16');
  await expect(nvrCard.locator('img')).toHaveCount(0);

  await expect(page.getByTestId('smartpss-device-logs')).toContainText('SetChlOSD');
  const usersCard = page.getByTestId('smartpss-users-sessions');
  await expect(usersCard).toBeVisible();
  await expect(usersCard.locator('[data-kick-session]')).toHaveCount(0);

  await expect(page.getByTestId('maint-capabilities-card')).toContainText('255 PTZ presets');
  await page.getByTestId('cfg-backup-btn').click();
  await expect.poll(() => backupCalled).toBe(true);
  await expect(page.getByTestId('cfg-backup-result')).toContainText('tvt-ws-bin');

  await page.getByTestId('cfg-restore-safe-btn').click();
  await page.locator('#confirm-ok').click();
  await expect.poll(() => restorePost && restorePost.confirm).toBe('RESTORE_EXCEPT_NETWORK');

  const duplicateIds = await page.evaluate(() => {
    const ids = Array.from(document.querySelectorAll('#camera-detail [id]')).map(el => el.id);
    const seen = new Set();
    return ids.filter(id => (seen.has(id) ? true : (seen.add(id), false)));
  });
  expect(duplicateIds).toEqual([]);
  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
  expect(http5xx).toEqual([]);
});

test('TVT Celestial ONVIF-only (rtsp): OSD Ch16, AEDT UTC+11, ONVIF Picture/Net/PTZ/Users, graceful 403 notices, 0px overflow', async ({ page }, testInfo) => {
  const pageErrors = [];
  const jsConsoleErrors = [];
  const http5xx = [];
  page.on('pageerror', err => pageErrors.push(err.message));
  page.on('console', msg => {
    if (msg.type() === 'error') {
      const txt = msg.text();
      // Expected Chromium resource log for mocked HTTP 403 XML-only endpoints.
      if (!txt.includes('status of 403')) jsConsoleErrors.push(`${txt} (${msg.location()?.url || ''})`);
    }
  });
  page.on('response', res => {
    if (res.status() >= 500) http5xx.push(`${res.status()} ${res.url()}`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  await openApp(page, {
    hash: `cameras/cam/${TVT_CELESTIAL_ONVIF_ONLY.id}/osd`,
    overrides: buildTvtCelestialOnvifOnlyOverrides(),
  });

  // 1. OSD Ch16 via ONVIF + Privacy Mask 403 graceful permission notice.
  const chSel = page.getByTestId('detail-channel');
  await expect(chSel.locator('option')).toHaveCount(16);
  await chSel.selectOption('15');
  await expect(page.getByTestId('detail-channel-name')).toHaveValue('Rear Yard Ch16');
  await expect(page.getByTestId('pm-authority-notice')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 2. Picture via ONVIF Imaging.
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 3. Video via ONVIF streams.
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-vid-body .ce-vid-stream').first()).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 4. Audio 403 graceful notice; Deterrence 403 hidden cleanly.
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('audio-authority-notice')).toBeVisible();
  await expect(page.getByTestId('dahua-deterrence-card')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 5. Network: ONVIF LAN + Ports (authorityLimited badge); Cloud P2P & Security 403 notices; NO /api/wifi call.
  await page.getByTestId('detail-tab-network').click();
  await expect(page.locator('#net-ip')).toHaveValue(TVT_CELESTIAL_ONVIF_ONLY.host);
  await expect(page.getByTestId('net-adv-authority-limited')).toBeVisible();
  await expect(page.getByTestId('net-cloud-authority-notice')).toBeVisible();
  await expect(page.getByTestId('net-sec-authority-notice')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 6. PTZ: ONVIF directional + Presets 1..255; SmartTrack skipped (supportsImouSmartTrack=false).
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets-range')).toHaveText('1–255');
  await expect(page.getByTestId('ptz-imou-extras')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 7. AI: Motion/SMD/Exceptions 403 -> clean non-blocking notices.
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('motion-authority-notice')).toBeVisible();
  await expect(page.getByTestId('smd-authority-notice')).toBeVisible();
  await expect(page.getByTestId('exceptions-authority-notice')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 8. Maint: Time AEDT UTC+11, read-only NVR roster, authorityLimited Users/Telemetry, graceful 403 notices on XML-only cards.
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.locator('#dt-timezone')).toHaveValue('11');
  await expect(page.locator('#dt-timezone-desc')).toHaveValue(/AEDT UTC\+11/);
  await expect(page.locator('#dt-dst-enable')).toBeChecked();
  await expect(page.getByTestId('nvr-ch-authority-limited')).toBeVisible();
  await expect(page.getByTestId('nvr-ch-discover-btn')).toBeDisabled();
  await expect(page.getByTestId('users-authority-limited')).toBeVisible();
  await expect(page.getByTestId('telemetry-authority-limited')).toBeVisible();
  await expect(page.getByTestId('storage-authority-notice')).toBeVisible();
  await expect(page.getByTestId('smart-authority-notice')).toBeVisible();
  await expect(page.getByTestId('record-schedule-authority-notice')).toBeVisible();
  await expect(page.getByTestId('logs-authority-notice')).toBeVisible();
  await expect(page.getByTestId('autoreboot-authority-notice')).toBeVisible();

  const duplicateIds = await page.evaluate(() => {
    const ids = Array.from(document.querySelectorAll('#camera-detail [id]')).map(el => el.id);
    const seen = new Set();
    return ids.filter(id => (seen.has(id) ? true : (seen.add(id), false)));
  });
  expect(duplicateIds).toEqual([]);
  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(jsConsoleErrors).toEqual([]);
  expect(http5xx).toEqual([]);
});

test('XMEye 4.2 NVR (NBD80N32RA-KL-V3 32ch): all 8 tabs, smartSupported=false, Conneted P2P, authorityLimited Users, UDP 34569 scan, 0px overflow', async ({ page }, testInfo) => {
  const pageErrors = [];
  const consoleErrors = [];
  const http5xx = [];
  page.on('pageerror', err => pageErrors.push(err.message));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  page.on('response', res => {
    if (res.status() >= 500) http5xx.push(`${res.status()} ${res.url()}`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }

  let scanReqBody = null;
  let backupCalled = false;
  let restorePost = null;

  const base = buildXmeye42NvrOverrides();
  await openApp(page, {
    hash: `cameras/cam/${XMEYE_4_2_NVR.id}/osd`,
    overrides: Object.assign({}, base, {
      '/api/config/backup': route => {
        backupCalled = true;
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/config/backup']) });
      },
      '/api/config/restore-safe': route => {
        restorePost = JSON.parse(route.request().postData() || '{}');
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/config/restore-safe']) });
      },
      '/api/scan': route => {
        scanReqBody = JSON.parse(route.request().postData() || '{}');
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify([
            { ip: '192.168.77.2', port: 34567, vendor: 'xiongmai', model: 'NBD80N32RA-KL-V3', mac: '00:12:17:42:00:02', via: 'xiongmai' },
          ]),
        });
      },
    }),
  });

  // All 8 tabs enabled + 32 channels populated!
  for (const tab of ['osd', 'picture', 'video', 'audio', 'network', 'ptz', 'ai', 'maint']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }
  await expect(page.getByTestId('detail-tab-ai')).toContainText('Chuyển động & SMD');
  await expect(page.getByTestId('detail-channel').locator('option')).toHaveCount(32);

  // 1. OSD + 4-Zone Privacy Mask.
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 2. Picture.
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();
  await expect(page.locator('#pf-lite-Sharpness')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 3. Video.
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-vid-body .ce-vid-stream').first().locator('.cv-w')).toHaveValue('2560');
  await assertNoHorizontalOverflow(page);

  // 4. Audio (Deterrence unsupported=false hidden cleanly).
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('hik-audio-streams')).toBeVisible();
  await expect(page.getByTestId('dahua-deterrence-card')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 5. Network: XMEye / iCSee P2P Cloud (Online from "Conneted"), 34567/80/554/UPnP/MTU, NetIPFilter Security, wired NVR omits Wi-Fi.
  await page.getByTestId('detail-tab-network').click();
  await expect(page.locator('#net-ip')).toHaveValue(XMEYE_4_2_NVR.host);
  await expect(page.getByTestId('net-cloud-title')).toHaveText('XMEye / iCSee P2P Cloud');
  await expect(page.getByTestId('net-cloud-status')).toContainText('Online');
  await expect(page.getByTestId('net-adv-xiongmai')).toHaveValue('34567');
  await expect(page.getByTestId('net-adv-http')).toHaveValue('80');
  await expect(page.getByTestId('net-adv-rtsp')).toHaveValue('554');
  await expect(page.getByTestId('net-security-card')).toBeVisible();
  await expect(page.locator('#net-wifi-save-btn')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 6. PTZ: Presets 1..255, speed 1..8; /api/ptz/imou-extras MUST NEVER be called (501 trap!).
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets-range')).toHaveText('1–255');
  await expect(page.getByTestId('ptz-saved-preset-200')).toBeVisible();
  await expect(page.getByTestId('ptz-imou-extras')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 7. AI: Motion 22x18 + XMEye SMD (PEARule) + 5 Exceptions (incl. ipConflict).
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('hik-motion-section')).toBeVisible();
  await expect(page.getByTestId('hik-md-grid').locator('.motion-cell')).toHaveCount(396);
  await expect(page.getByTestId('dahua-smd-section')).toBeVisible();
  await expect(page.getByTestId('hik-exceptions-section')).toContainText('Trùng IP');
  await assertNoHorizontalOverflow(page);

  // 8. Maint: smartSupported=false honest disk health, Telemetry, 32ch NVR Channels (XSS escaped), Logs, authorityLimited Users (Kick hidden), Backup/Restore.
  await page.getByTestId('detail-tab-maint').click();
  const smartCard = page.getByTestId('smartpss-hdd-smart');
  await expect(smartCard).toBeVisible();
  await expect(page.getByTestId('smart-unsupported-banner')).toBeVisible();
  await expect(page.getByTestId('smart-critical-banner')).toHaveCount(0);
  await expect(smartCard.getByTestId('smart-temp-badge')).toContainText('Không hỗ trợ SMART');
  await expect(smartCard.getByTestId('smart-unsupported-cell')).toBeVisible();

  await expect(page.getByTestId('smartpss-telemetry')).toContainText('NBD80N32RA-KL-V3');
  const nvrCard = page.getByTestId('smartpss-nvr-channels');
  await expect(nvrCard).toContainText('10/32 kênh online');
  await expect(nvrCard.locator('script')).toHaveCount(0);
  await expect(page.getByTestId('smartpss-device-logs')).toContainText('Detect.MotionDetect');

  const usersCard = page.getByTestId('smartpss-users-sessions');
  await expect(usersCard).toBeVisible();
  await expect(page.getByTestId('users-authority-badge')).toBeVisible();
  await expect(page.getByTestId('users-authority-limited')).toBeVisible();
  await expect(usersCard.locator('[data-kick-session]')).toHaveCount(0);
  await expect(page.getByTestId('smartpss-create-user-form')).toHaveCount(0);

  await page.getByTestId('cfg-backup-btn').click();
  await expect.poll(() => backupCalled).toBe(true);
  await expect(page.getByTestId('cfg-backup-result')).toContainText('xmeye-json');
  await page.getByTestId('cfg-restore-safe-btn').click();
  await page.locator('#confirm-ok').click();
  await expect.poll(() => restorePost && restorePost.confirm).toBe('RESTORE_EXCEPT_NETWORK');

  const duplicateIds = await page.evaluate(() => {
    const ids = Array.from(document.querySelectorAll('#camera-detail [id]')).map(el => el.id);
    const seen = new Set();
    return ids.filter(id => (seen.has(id) ? true : (seen.add(id), false)));
  });
  expect(duplicateIds).toEqual([]);
  await assertNoHorizontalOverflow(page);

  // Scan page: select "xiongmai" (Xiongmai / XMEye UDP 34569) and verify POST /api/scan payload.
  await page.goto('/index.html#scan');
  await page.waitForFunction(() => window.__kspReady === true);
  await page.getByTestId('scan-method').selectOption('xiongmai');
  await page.locator('#scan-lan-btn').click();
  await expect.poll(() => scanReqBody && scanReqBody.method).toBe('xiongmai');
  const row = page.locator('#scan-tbody tr').first();
  await expect(row.locator('[data-label="Hãng"]')).toHaveText('xiongmai');
  await expect(row.locator('[data-label="Cổng"]')).toHaveText('34567');
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
  expect(http5xx).toEqual([]);
});

/* ==========================================================================
 * Wave 1 Pure-Go 5-Vendor E2E Suite (Tiandy, Raysharp, Uniview, TP-Link, ONVIF)
 * ========================================================================== */

test('Wave 1 5-vendor badges, filters, Add/Edit default ports, and TP-Link UDP 20002 scan', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  let scanReqBody = null;
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => { if (msg.type() === 'error') consoleErrors.push(msg.text()); });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  await openApp(page, {
    hash: 'dashboard',
    overrides: {
      '/api/cameras': WAVE1_CAMERAS,
      '/api/scan': route => {
        scanReqBody = JSON.parse(route.request().postData() || '{}');
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify([
            { ip: '192.168.10.41', port: 20002, vendor: 'Tapo', model: 'Tapo C520WS', mac: '98:da:c4:10:00:41', via: 'tplink' },
            { ip: '192.168.77.146', port: 0, vendor: 'HeroSpeed', model: 'HS-IPC-400', mac: '00:12:34:77:01:46', via: 'onvif' },
            { ip: '192.168.10.31', port: 0, vendor: 'Uniarch', model: 'IPC2124LE', mac: '48:ea:63:10:00:31', via: 'onvif' },
            { ip: '192.168.10.21', port: 0, vendor: 'Tiandy', model: 'TC-R3440', mac: '00:22:33:44:55:21', via: 'nmap' },
          ]),
        });
      },
    },
  });

  // 1. Dashboard 10-vendor breakdown renders all 5 Wave 1 vendors cleanly.
  const breakdown = page.locator('#dash-vendor-breakdown');
  for (const label of ['Tiandy', 'Raysharp', 'Uniview', 'TP-Link', 'ONVIF']) {
    await expect(breakdown).toContainText(label);
  }
  await assertNoHorizontalOverflow(page);

  // 2. Camera List badges (table + grid) and vendor filter.
  await page.evaluate(() => { location.hash = '#cameras/list'; });
  await expect(page.getByTestId('camera-row')).toHaveCount(5);
  for (const v of ['tiandy', 'raysharp', 'uniview', 'tplink', 'onvif']) {
    await expect(page.locator(`#cam-tbody .vendor-chip.vendor-${v}`).first()).toBeAttached();
  }
  await page.getByTestId('camera-vendor-filter').selectOption('tplink');
  await expect(page.getByTestId('camera-row')).toHaveCount(1);
  await expect(page.getByTestId('camera-row').first()).toContainText('TP-Link Tapo C520WS');
  await page.getByTestId('camera-vendor-filter').selectOption('onvif');
  await expect(page.getByTestId('camera-row')).toHaveCount(1);
  await expect(page.getByTestId('camera-row').first()).toContainText('HeroSpeed Longse ONVIF');
  await page.getByTestId('camera-vendor-filter').selectOption('');
  await expect(page.getByTestId('camera-row')).toHaveCount(5);

  // Switch to Grid view and verify vendor badges.
  await page.getByTestId('camera-view-grid').click();
  for (const v of ['tiandy', 'raysharp', 'uniview', 'tplink', 'onvif']) {
    await expect(page.locator(`#cam-grid .cam-card-vendor-badge.vendor-${v}`)).toHaveCount(1);
  }
  await assertNoHorizontalOverflow(page);
  await page.getByTestId('camera-view-table').click();

  // 3. Add Camera modal auto-fills default ports & Vietnamese hints for all 5 Wave 1 vendors.
  await page.locator('#camera-add-open').click();
  await expect(page.locator('#camera-form-dialog')).toBeVisible();
  const portChecks = [
    ['tiandy', '80', /8081/],
    ['raysharp', '80', /HTTP JSON/i],
    ['uniview', '80', /LAPI/i],
    ['tplink', '443', /2020/],
    ['onvif', '80', /HeroSpeed|Longse/i],
  ];
  for (const [vendor, expectedPort, hintRe] of portChecks) {
    await page.getByTestId('form-vendor').selectOption(vendor);
    await expect(page.getByTestId('form-port')).toHaveValue(expectedPort);
    await expect(page.getByTestId('form-vendor-hint')).toHaveText(hintRe);
  }
  await page.locator('#camera-form-cancel').click();
  await assertNoHorizontalOverflow(page);

  // 4. Scan page: select "tplink" UDP 20002 method and verify normalization for all Wave 1 hits.
  await page.evaluate(() => { location.hash = '#scan'; });
  await page.getByTestId('scan-method').selectOption('tplink');
  await page.locator('#scan-lan-btn').click();
  await expect.poll(() => scanReqBody && scanReqBody.method).toBe('tplink');
  await expect(page.locator('#scan-tbody tr')).toHaveCount(4);
  await expect(page.locator('#scan-tbody tr').nth(0).locator('[data-label="Hãng"]')).toHaveText('tplink');
  await expect(page.locator('#scan-tbody tr').nth(0).locator('[data-label="Cổng"]')).toHaveText('443');
  await expect(page.locator('#scan-tbody tr').nth(1).locator('[data-label="Hãng"]')).toHaveText('onvif');
  await expect(page.locator('#scan-tbody tr').nth(1).locator('[data-label="Cổng"]')).toHaveText('80');
  await expect(page.locator('#scan-tbody tr').nth(2).locator('[data-label="Hãng"]')).toHaveText('uniview');
  await expect(page.locator('#scan-tbody tr').nth(3).locator('[data-label="Hãng"]')).toHaveText('tiandy');
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Tiandy Dual-Auth NVR full 8-tab suite (presets 1–256, SMART, PoE channels, backup)', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => { if (msg.type() === 'error') consoleErrors.push(msg.text()); });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  await openApp(page, {
    hash: `cameras/cam/${TIANDY_TCR3440_NVR.id}/osd`,
    overrides: buildTiandyNvrOverrides(),
  });

  for (const tab of ['osd', 'picture', 'video', 'audio', 'network', 'ptz', 'ai', 'maint']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }
  await expect(page.getByTestId('detail-channel').locator('option')).toHaveCount(8);

  // 1. OSD + Privacy Mask
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 2. Picture
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 3. Video
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-vid-body .ce-vid-stream').first().locator('.cv-w')).toHaveValue('2560');
  await assertNoHorizontalOverflow(page);

  // 4. Audio + Deterrence
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('hik-audio-streams')).toBeVisible();
  await expect(page.getByTestId('dahua-deterrence-card')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 5. Network: Tiandy EasyLive Cloud, Port 3001 + HTTPS 443, Tiandy Security
  await page.getByTestId('detail-tab-network').click();
  await expect(page.getByTestId('net-cloud-title')).toHaveText('Tiandy EasyLive / P2P Cloud');
  await expect(page.getByTestId('net-adv-tiandy')).toHaveValue('3001');
  await expect(page.getByTestId('net-adv-https')).toHaveValue('443');
  await expect(page.getByTestId('net-security-card')).toContainText('Tiandy Security');
  await assertNoHorizontalOverflow(page);

  // 6. PTZ: Presets 1..256
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets-range')).toHaveText('1–256');
  await expect(page.getByTestId('ptz-saved-preset-256')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 7. AI: Motion + Tiandy SMD + Exceptions
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('hik-motion-section')).toBeVisible();
  await expect(page.getByTestId('dahua-smd-section')).toContainText('Tiandy AI');
  await expect(page.getByTestId('hik-exceptions-section')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 8. Maint: Storage, HDD S.M.A.R.T., Telemetry, PoE NVR Channels, Logs, Users, Safe Backup
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.getByTestId('smartpss-hdd-smart')).toContainText('WD40PURZ');
  await expect(page.getByTestId('smartpss-telemetry')).toContainText('TC-R3440');
  await expect(page.getByTestId('smartpss-nvr-channels')).toContainText('2/8 kênh online');
  await expect(page.getByTestId('smartpss-device-logs')).toContainText('SessionCheck/Logon');
  await expect(page.getByTestId('smartpss-users-sessions')).toBeVisible();
  await expect(page.getByTestId('smartpss-config-backup')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Raysharp HTTP JSON full 8-tab suite (AI + Motion/SMD, Deterrence, PTZ extras, Maint)', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => { if (msg.type() === 'error') consoleErrors.push(msg.text()); });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  await openApp(page, {
    hash: `cameras/cam/${RAYSHARP_N10256_AI.id}/osd`,
    overrides: buildRaysharpFullOverrides(),
  });

  // 1. OSD + Privacy Mask
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toBeVisible();

  // 2. Picture
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();

  // 3. Video
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-vid-body .ce-vid-stream').first().locator('.cv-w')).toHaveValue('2560');

  // 4. Audio + Floodlight/Siren Deterrence
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('hik-audio-streams')).toBeVisible();
  await expect(page.getByTestId('dahua-deterrence-card')).toBeVisible();

  // 5. Network: Raysharp P2P + Ports + Security
  await page.getByTestId('detail-tab-network').click();
  await expect(page.getByTestId('net-cloud-title')).toHaveText('Raysharp / Lorex P2P Cloud');
  await expect(page.getByTestId('net-security-card')).toContainText('Raysharp Security');

  // 6. PTZ: Presets 1..255 + AutoHumanTrace / LensMask
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets-range')).toHaveText('1–255');
  await expect(page.getByTestId('ptz-saved-preset-255')).toBeVisible();
  await expect(page.getByTestId('ptz-imou-extras')).toContainText('Raysharp PTZ');
  await expect(page.getByTestId('ptz-imou-smarttrack')).toBeChecked();

  // 7. AI: Raysharp AI abilities + Webhook + appended Motion & SMD cards
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.locator('#ce-ai-body')).toContainText('PID');
  await expect(page.getByTestId('hik-motion-section')).toBeVisible();
  await expect(page.getByTestId('dahua-smd-section')).toContainText('Raysharp SMD');

  // 8. Maint
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.getByTestId('smartpss-telemetry')).toContainText('N10256N');
  await expect(page.getByTestId('smartpss-nvr-channels')).toContainText('1/4 kênh online');
  await expect(page.getByTestId('smartpss-config-backup')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Uniview / Uniarch LAPI full 8-tab suite (Wi-Fi CloseWiFi, EZCloud, Tri-Guard, Auto-Tracking, UMD)', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => { if (msg.type() === 'error') consoleErrors.push(msg.text()); });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  await openApp(page, {
    hash: `cameras/cam/${UNIVIEW_IPC212_LAPI.id}/osd`,
    overrides: buildUniviewOverrides(),
  });

  // 1. OSD + Privacy Mask
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toBeVisible();

  // 2. Picture
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();

  // 3. Video
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-vid-body .ce-vid-stream').first().locator('.cv-w')).toHaveValue('2560');

  // 4. Audio + Tri-Guard Deterrence
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('hik-audio-streams')).toBeVisible();
  await expect(page.getByTestId('dahua-deterrence-card')).toBeVisible();

  // 5. Network: Wi-Fi + CloseWiFi, Uniview EZCloud, Security
  await page.getByTestId('detail-tab-network').click();
  await expect(page.locator('#net-wifi-ssid')).toHaveValue('FactoryWiFi');
  await expect(page.locator('#net-wifi-disable-btn')).toBeVisible();
  await expect(page.getByTestId('net-cloud-title')).toHaveText('Uniview EZCloud / EZView');
  await expect(page.getByTestId('net-security-card')).toContainText('Uniview Security');

  // 6. PTZ: Presets 1..255 + Uniview Auto-Tracking (without LensMask)
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets-range')).toHaveText('1–255');
  await expect(page.getByTestId('ptz-imou-extras')).toContainText('Uniview Auto-Tracking');
  await expect(page.getByTestId('ptz-imou-smarttrack')).toBeChecked();
  await expect(page.getByTestId('ptz-imou-lensmask')).toHaveCount(0);

  // 7. AI: Motion + Uniview UMD/SMD + Exceptions
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('hik-motion-section')).toBeVisible();
  await expect(page.getByTestId('dahua-smd-section')).toContainText('Uniview UMD / SMD');

  // 8. Maint: microSD SMART + Telemetry + Logs + Backup
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.getByTestId('smartpss-hdd-smart')).toContainText('UNV microSD');
  await expect(page.getByTestId('smartpss-telemetry')).toContainText('IPC2124LE-ADF28KM-G');
  await expect(page.getByTestId('smartpss-config-backup')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('TP-Link VIGI & Tapo full 8-tab suite (Privacy Shutter lens_mask & Auto-Tracking target_track save)', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  let extrasPost = null;
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => { if (msg.type() === 'error') consoleErrors.push(msg.text()); });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  const base = buildTplinkTapoOverrides();
  await openApp(page, {
    hash: `cameras/cam/${TPLINK_TAPO_C520WS.id}/osd`,
    overrides: Object.assign({}, base, {
      '/api/ptz/imou-extras': route => {
        if (route.request().method() === 'POST') {
          extrasPost = JSON.parse(route.request().postData() || '{}');
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
              ok: true,
              imouExtras: {
                supportedSmartTrack: true,
                supportedLensMask: true,
                smartTrack: !!extrasPost.smartTrack,
                lensMask: !!extrasPost.lensMask,
              },
            }),
          });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(base['/api/ptz/imou-extras']) });
      },
    }),
  });

  // 1. OSD + Privacy Mask
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('hik-privacy-mask')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 2. Picture
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();

  // 3. Video
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-vid-body .ce-vid-stream').first().locator('.cv-w')).toHaveValue('2560');

  // 4. Audio + Siren/Spotlight Deterrence
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('hik-audio-streams')).toBeVisible();
  await expect(page.getByTestId('dahua-deterrence-card')).toBeVisible();

  // 5. Network: Tapo Wi-Fi + CloseWiFi, TP-Link Cloud, HTTPS 443 + ONVIF 2020, Security
  await page.getByTestId('detail-tab-network').click();
  await expect(page.locator('#net-wifi-ssid')).toHaveValue('HomeTapoWiFi');
  await expect(page.locator('#net-wifi-disable-btn')).toBeVisible();
  await expect(page.getByTestId('net-cloud-title')).toHaveText('TP-Link Cloud (Tapo / VIGI)');
  await expect(page.getByTestId('net-adv-https')).toHaveValue('443');
  await expect(page.getByTestId('net-adv-tplink')).toHaveValue('2020');
  await expect(page.getByTestId('net-security-card')).toContainText('TP-Link Security');

  // 6. PTZ: Presets 1..255 + Tapo Privacy Shutter (lens_mask) & Auto-Tracking (target_track) toggle + POST save
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-presets-range')).toHaveText('1–255');
  await expect(page.getByTestId('ptz-imou-extras')).toContainText('TP-Link Tapo / VIGI');
  await expect(page.getByTestId('ptz-imou-smarttrack')).toBeChecked();
  await expect(page.getByTestId('ptz-imou-lensmask')).not.toBeChecked();
  await page.getByTestId('ptz-imou-lensmask').check();
  await page.getByTestId('detail-save-imou-extras').click();
  await expect.poll(() => extrasPost && extrasPost.lensMask).toBe(true);
  await expect(page.getByTestId('ptz-imou-lensmask')).toBeChecked();
  await assertNoHorizontalOverflow(page);

  // 7. AI: Motion + TP-Link SMD (Human/Vehicle/Pet)
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('dahua-smd-section')).toContainText('TP-Link SMD');
  await expect(page.getByTestId('smd-animal')).toBeChecked();

  // 8. Maint: microSD Storage, Telemetry, Logs, Safe Backup
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.getByTestId('smartpss-telemetry')).toContainText('Tapo C520WS');
  await expect(page.getByTestId('smartpss-device-logs')).toContainText('Tapo stok Gen3');
  await expect(page.getByTestId('smartpss-config-backup')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Generic ONVIF (HeroSpeed/Longse) 8-tab suite renders calm 403/501 degraded banners with zero JS errors', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  let imouExtrasCalled = false;
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => {
    if (msg.type() === 'error') {
      const txt = msg.text();
      // Expected Chromium resource logs for intentionally mocked HTTP 403/501 degraded endpoints.
      if (!txt.includes('status of 403') && !txt.includes('status of 501')) {
        consoleErrors.push(`${txt} (${msg.location()?.url || ''})`);
      }
    }
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  const base = buildOnvifDegradedOverrides();
  await openApp(page, {
    hash: `cameras/cam/${ONVIF_HEROSPEED_OEM.id}/osd`,
    overrides: Object.assign({}, base, {
      '/api/ptz/imou-extras': route => {
        imouExtrasCalled = true;
        return route.fulfill({ status: 501, contentType: 'application/json', body: JSON.stringify({ error: 'must not be called' }) });
      },
    }),
  });

  // All 8 tabs enabled even on Generic ONVIF.
  for (const tab of ['osd', 'picture', 'video', 'audio', 'network', 'ptz', 'ai', 'maint']) {
    await expect(page.getByTestId('detail-tab-' + tab)).toBeEnabled();
  }

  // 1. OSD succeeds; Media2 Privacy Mask 501 renders calm degraded banner (no red error).
  await expect(page.getByTestId('hik-osd-name')).toBeVisible();
  await expect(page.getByTestId('pm-unsupported-notice')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 2. Picture: ONVIF Imaging 0..100 scaled cleanly.
  await page.getByTestId('detail-tab-picture').click();
  await expect(page.locator('#pf-lite-Brightness')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 3. Video: H.265 stream probed cleanly.
  await page.getByTestId('detail-tab-video').click();
  await expect(page.locator('#ce-vid-body .ce-vid-stream').first().locator('.cv-w')).toHaveValue('2560');
  await assertNoHorizontalOverflow(page);

  // 4. Audio: 501 degraded banner (zero red error message).
  await page.getByTestId('detail-tab-audio').click();
  await expect(page.getByTestId('audio-unsupported-notice')).toBeVisible();
  await expect(page.locator('#ce-aud-msg.err')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 5. Network: Static IP, Ports (no bogus SDK port), ONVIF Security, no P2P cloud.
  await page.getByTestId('detail-tab-network').click();
  await expect(page.locator('#net-ip')).toHaveValue(ONVIF_HEROSPEED_OEM.host);
  await expect(page.getByTestId('net-adv-http')).toHaveValue('80');
  await expect(page.getByTestId('net-adv-rtsp')).toHaveValue('554');
  await expect(page.locator('#net-adv-sdk')).toHaveCount(0);
  await expect(page.getByTestId('net-security-card')).toContainText('ONVIF Security');
  await expect(page.getByTestId('net-ezviz-cloud-card')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 6. PTZ: Fixed-lens ONVIF 501 renders calm degraded banner; imou-extras NEVER called.
  await page.getByTestId('detail-tab-ptz').click();
  await expect(page.getByTestId('ptz-degraded-notice')).toBeVisible();
  expect(imouExtrasCalled).toBe(false);
  await assertNoHorizontalOverflow(page);

  // 7. AI: 501 degraded banner (no red error).
  await page.getByTestId('detail-tab-ai').click();
  await expect(page.getByTestId('ai-degraded-notice')).toBeVisible();
  await expect(page.locator('#ce-ai-msg.err')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  // 8. Maint: Storage 501 degraded banner + Users 403 authority notice + Telemetry + Time/NTP; no Config Backup card on ONVIF.
  await page.getByTestId('detail-tab-maint').click();
  await expect(page.getByTestId('storage-unsupported-notice')).toBeVisible();
  await expect(page.getByTestId('users-authority-notice')).toBeVisible();
  await expect(page.getByTestId('smartpss-telemetry')).toContainText('HS-IPC-400');
  await expect(page.getByTestId('smartpss-config-backup')).toHaveCount(0);
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

/* ============================================================================
 * Motion Overlay Snapshot Backdrop & Dynamic Aspect-Ratio Locking E2E Coverage
 * ============================================================================ */

const PNG_CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) c = (c & 1) ? (0xedb88320 ^ (c >>> 1)) : (c >>> 1);
    t[i] = c >>> 0;
  }
  return t;
})();

function pngCrc32(buf) {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) c = PNG_CRC_TABLE[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function pngChunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length, 0);
  const typeBuf = Buffer.from(type, 'ascii');
  const crcBuf = Buffer.alloc(4);
  crcBuf.writeUInt32BE(pngCrc32(Buffer.concat([typeBuf, data])), 0);
  return Buffer.concat([len, typeBuf, data, crcBuf]);
}

function buildSolidPng(width, height, r = 34, g = 68, b = 102) {
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 2; // RGB
  const stride = 1 + width * 3;
  const raw = Buffer.alloc(stride * height);
  for (let y = 0; y < height; y++) {
    const rowOff = y * stride;
    raw[rowOff] = 0; // filter None
    for (let x = 0; x < width; x++) {
      const px = rowOff + 1 + x * 3;
      raw[px] = r;
      raw[px + 1] = g;
      raw[px + 2] = b;
    }
  }
  const idat = zlib.deflateSync(raw);
  return Buffer.concat([sig, pngChunk('IHDR', ihdr), pngChunk('IDAT', idat), pngChunk('IEND', Buffer.alloc(0))]);
}

const PNG_16_9 = buildSolidPng(320, 180, 28, 78, 128);
const PNG_4_3 = buildSolidPng(320, 240, 46, 98, 72);

async function expectAlignedBoxes(locA, locB, maxDelta = 2) {
  const a = await locA.boundingBox();
  const b = await locB.boundingBox();
  expect(a).not.toBeNull();
  expect(b).not.toBeNull();
  expect(Math.abs(a.x - b.x)).toBeLessThanOrEqual(maxDelta);
  expect(Math.abs(a.y - b.y)).toBeLessThanOrEqual(maxDelta);
  expect(Math.abs(a.width - b.width)).toBeLessThanOrEqual(maxDelta);
  expect(Math.abs(a.height - b.height)).toBeLessThanOrEqual(maxDelta);
  return { a, b };
}

test('Motion overlay snapshot backdrop locks 16:9 and 4:3 aspect ratios pixel-aligned with grid, supports drag-paint + save, refresh, and bg toggle', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  let motionPost = null;
  let currentPng = PNG_16_9;
  const motionSnapRequests = [];

  await mockApi(page, {
    '/api/motion': route => {
      if (route.request().method() === 'POST') {
        motionPost = JSON.parse(route.request().postData() || '{}');
        const activeCount = (motionPost.grid || []).flat().filter(Boolean).length;
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            ok: true,
            motion: {
              ...motionPost,
              cellCount: activeCount,
            },
          }),
        });
      }
      return route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          enabled: true,
          sensitivity: 3,
          fullScreen: false,
          grid: buildFullMotionGrid(false),
          cellCount: 0,
          recordTrigger: true,
          notifyCenter: false,
          audibleWarning: false,
          monitorWarning: false,
          emailWarning: false,
          schedule24x7: true,
        }),
      });
    },
  });

  // Override /api/snapshot AFTER mockApi so LIFO routing serves our real-dimension PNGs.
  await page.route('**/api/snapshot**', route => {
    const url = new URL(route.request().url());
    if (url.searchParams.has('_t')) {
      motionSnapRequests.push({
        id: url.searchParams.get('id'),
        channel: url.searchParams.get('channel'),
        t: url.searchParams.get('_t'),
        r: url.searchParams.get('_r'),
      });
    }
    return route.fulfill({ status: 200, contentType: 'image/png', body: currentPng });
  });

  await page.goto('/index.html#' + CAM + '/ai');
  await page.waitForFunction(() => window.__kspReady === true);

  const stage = page.getByTestId('hik-md-stage');
  const bg = page.getByTestId('hik-md-bg');
  const grid = page.getByTestId('hik-md-grid');
  const ratioBadge = page.getByTestId('hik-md-ratio');
  const refreshBtn = page.getByTestId('hik-md-snap-refresh');
  const bgToggleBtn = page.getByTestId('hik-md-bg-toggle');

  // a) 16:9 snapshot loads /api/snapshot?id=...&channel=... and locks stage aspect ratio to 16:9.
  await expect(stage).toBeVisible();
  await expect(stage).toHaveClass(/has-bg/);
  await expect(stage).not.toHaveClass(/is-bg-loading/);
  await expect(stage).not.toHaveClass(/is-bg-error/);
  await expect(ratioBadge).toHaveText('16:9 · 320×180');

  expect(motionSnapRequests.length).toBeGreaterThanOrEqual(1);
  expect(motionSnapRequests[0].id).toBe('cam-1');
  expect(motionSnapRequests[0].channel).toBe('0');
  expect(Number(motionSnapRequests[0].t)).toBeGreaterThan(0);

  const bgPointerEvents = await bg.evaluate(el => getComputedStyle(el).pointerEvents);
  expect(bgPointerEvents).toBe('none');

  // b) Stage aspect ratio matches 16:9 and #hik-md-grid aligns pixel-for-pixel with #hik-md-bg.
  const stageBox16 = await stage.boundingBox();
  expect(stageBox16).not.toBeNull();
  expect(Math.abs((stageBox16.width / stageBox16.height) - (16 / 9))).toBeLessThan(0.05);
  await expectAlignedBoxes(grid, bg, 2);
  await assertNoHorizontalOverflow(page);

  // c) Drag-painting cells over the snapshot backdrop toggles .is-active, updates counter, and saves cleanly.
  await grid.scrollIntoViewIfNeeded();
  const startCell = grid.locator('.motion-cell[data-r="0"][data-c="0"]');
  const endCell = grid.locator('.motion-cell[data-r="0"][data-c="3"]');
  const startBox = await startCell.boundingBox();
  const endBox = await endCell.boundingBox();
  expect(startBox).not.toBeNull();
  expect(endBox).not.toBeNull();

  await page.mouse.move(startBox.x + startBox.width / 2, startBox.y + startBox.height / 2);
  await page.mouse.down();
  await page.mouse.move(endBox.x + endBox.width / 2, endBox.y + endBox.height / 2, { steps: 10 });
  await page.mouse.up();

  for (let c = 0; c <= 3; c++) {
    await expect(grid.locator(`.motion-cell[data-r="0"][data-c="${c}"]`)).toHaveClass(/is-active/);
  }
  await expect(page.locator('#hik-md-cell-count')).toHaveText('4 / 396 ô');

  await page.getByTestId('detail-save-motion').click();
  await expect.poll(() => motionPost && motionPost.id).toBe('cam-1');
  expect(motionPost.fullScreen).toBe(false);
  expect(motionPost.grid[0].slice(0, 4)).toEqual([true, true, true, true]);
  expect(motionPost.grid.flat().filter(Boolean).length).toBe(4);
  await expect(stage).toHaveClass(/has-bg/);

  // d) Refresh snapshot with a 4:3 PNG -> updated _t, ratio badge updates, stage locks to 4:3 pixel-aligned.
  const prevReqCount = motionSnapRequests.length;
  const prevT = Number(motionSnapRequests[prevReqCount - 1].t);
  currentPng = PNG_4_3;
  await refreshBtn.click();

  await expect.poll(() => motionSnapRequests.length).toBeGreaterThan(prevReqCount);
  const latestReq = motionSnapRequests[motionSnapRequests.length - 1];
  expect(Number(latestReq.t)).toBeGreaterThan(prevT);
  expect(Number(latestReq.r)).toBeGreaterThan(0);

  await expect(ratioBadge).toHaveText('4:3 · 320×240');
  await expect(stage).toHaveClass(/has-bg/);
  await expect(stage).not.toHaveClass(/is-bg-loading/);
  const stageBox43 = await stage.boundingBox();
  expect(stageBox43).not.toBeNull();
  expect(Math.abs((stageBox43.width / stageBox43.height) - (4 / 3))).toBeLessThan(0.05);
  await expectAlignedBoxes(grid, bg, 2);

  // d2) Background visibility toggle flips .is-bg-hidden and aria-pressed cleanly.
  await expect(bgToggleBtn).toHaveAttribute('aria-pressed', 'true');
  await expect(stage).not.toHaveClass(/is-bg-hidden/);

  await bgToggleBtn.click();
  await expect(bgToggleBtn).toHaveAttribute('aria-pressed', 'false');
  await expect(stage).toHaveClass(/is-bg-hidden/);

  await bgToggleBtn.click();
  await expect(bgToggleBtn).toHaveAttribute('aria-pressed', 'true');
  await expect(stage).not.toHaveClass(/is-bg-hidden/);

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Motion overlay degrades gracefully on HTTP 502 snapshot error while keeping grid visible, clickable, and zero overflow', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => {
    if (msg.type() === 'error') {
      const txt = msg.text();
      if (!txt.includes('status of 502')) {
        consoleErrors.push(`${txt} (${msg.location()?.url || ''})`);
      }
    }
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  let motionPost = null;
  let snapFail = true;

  await mockApi(page, {
    '/api/motion': route => {
      if (route.request().method() === 'POST') {
        motionPost = JSON.parse(route.request().postData() || '{}');
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true }) });
      }
      return route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          enabled: true,
          sensitivity: 3,
          fullScreen: false,
          grid: buildFullMotionGrid(false),
          cellCount: 0,
          recordTrigger: true,
          notifyCenter: false,
          audibleWarning: false,
          monitorWarning: false,
          emailWarning: false,
          schedule24x7: true,
        }),
      });
    },
  });

  await page.route('**/api/snapshot**', route => {
    if (snapFail) {
      return route.fulfill({ status: 502, contentType: 'text/plain', body: 'Bad Gateway' });
    }
    return route.fulfill({ status: 200, contentType: 'image/png', body: PNG_4_3 });
  });

  await page.goto('/index.html#' + CAM + '/ai');
  await page.waitForFunction(() => window.__kspReady === true);

  const stage = page.getByTestId('hik-md-stage');
  const grid = page.getByTestId('hik-md-grid');
  const hint = page.getByTestId('hik-md-bg-hint');

  await expect(stage).toHaveClass(/is-bg-error/);
  await expect(stage).not.toHaveClass(/has-bg/);
  await expect(stage).not.toHaveClass(/is-bg-loading/);
  await expect(hint).toBeVisible();
  await expect(hint).toContainText('Chưa tải được ảnh nền');

  // Grid cells remain 100% visible, clickable, and savable without a snapshot.
  await expect(grid).toBeVisible();
  await expect(grid.locator('.motion-cell')).toHaveCount(396);
  const cell = grid.locator('.motion-cell[data-r="2"][data-c="5"]');
  await cell.scrollIntoViewIfNeeded();
  const cellBox = await cell.boundingBox();
  expect(cellBox).not.toBeNull();
  expect(cellBox.width).toBeGreaterThan(5);
  expect(cellBox.height).toBeGreaterThan(5);
  await page.mouse.click(cellBox.x + cellBox.width / 2, cellBox.y + cellBox.height / 2);
  await expect(cell).toHaveClass(/is-active/);
  await expect(page.locator('#hik-md-cell-count')).toHaveText('1 / 396 ô');

  await page.getByTestId('detail-save-motion').click();
  await expect.poll(() => motionPost && motionPost.grid?.[2]?.[5]).toBe(true);

  // Recovery: clicking refresh once snapshot comes back online clears is-bg-error and locks 4:3.
  snapFail = false;
  await page.getByTestId('hik-md-snap-refresh').click();
  await expect(stage).toHaveClass(/has-bg/);
  await expect(stage).not.toHaveClass(/is-bg-error/);
  await expect(hint).toHaveText('');
  await expect(page.getByTestId('hik-md-ratio')).toHaveText('4:3 · 320×240');

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

/* ============================================================================
 * Privacy Mask Interactive Canvas + Snapshot Backdrop E2E Coverage (#843)
 * ============================================================================ */

test('Privacy Mask interactive canvas locks 16:9 and 4:3 backdrop, supports move, resize, draw-to-create, 2-way table sync without refetch, refresh, bg toggle, and save', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  let pmPost = null;
  let currentPng = PNG_16_9;
  const pmSnapRequests = [];

  await mockApi(page, {
    '/api/osd-config': {
      channelName: 'Cổng chính',
      showName: true,
      nameX: 120,
      nameY: 480,
      showDateTime: true,
      osdX: 16,
      osdY: 16,
      osdType: 0,
      showWeek: true,
      hour12: false,
      osdAttrib: 4,
      logoOverlay: { supported: false, enabled: false },
      watermarkSupported: false,
    },
    '/api/privacy-mask': route => {
      if (route.request().method() === 'POST') {
        pmPost = JSON.parse(route.request().postData() || '{}');
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({
            ok: true,
            privacyMask: {
              enabled: !!pmPost.enabled,
              maxZones: 4,
              canvasW: 8192,
              canvasH: 8192,
              zones: pmPost.zones || [],
            },
          }),
        });
      }
      return route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          enabled: true,
          maxZones: 4,
          canvasW: 8192,
          canvasH: 8192,
          zones: [{ x: 800, y: 800, w: 2600, h: 2600 }],
        }),
      });
    },
  });

  await page.route('**/api/snapshot**', route => {
    const url = new URL(route.request().url());
    if (url.searchParams.has('_t')) {
      pmSnapRequests.push({
        id: url.searchParams.get('id'),
        channel: url.searchParams.get('channel'),
        t: url.searchParams.get('_t'),
        r: url.searchParams.get('_r'),
      });
    }
    return route.fulfill({ status: 200, contentType: 'image/png', body: currentPng });
  });

  await page.goto('/index.html#' + CAM + '/osd');
  await page.waitForFunction(() => window.__kspReady === true);

  const stage = page.getByTestId('hik-pm-preview');
  const bg = page.getByTestId('hik-pm-bg');
  const overlay = page.getByTestId('hik-pm-overlay');
  const ratioBadge = page.getByTestId('hik-pm-ratio');
  const refreshBtn = page.getByTestId('hik-pm-snap-refresh');
  const bgToggleBtn = page.getByTestId('hik-pm-bg-toggle');

  // 1. 16:9 snapshot backdrop loads & aligns pixel-for-pixel with interactive overlay.
  await expect(stage).toBeVisible();
  await expect(stage).toHaveClass(/has-bg/);
  await expect(stage).not.toHaveClass(/is-bg-loading/);
  await expect(stage).not.toHaveClass(/is-bg-error/);
  await expect(ratioBadge).toHaveText('16:9 · 320×180');
  expect(pmSnapRequests.length).toBe(1);
  expect(pmSnapRequests[0].id).toBe('cam-1');
  expect(pmSnapRequests[0].channel).toBe('0');

  const bgPointerEvents = await bg.evaluate(el => getComputedStyle(el).pointerEvents);
  expect(bgPointerEvents).toBe('none');

  const stageBox16 = await stage.boundingBox();
  expect(stageBox16).not.toBeNull();
  expect(Math.abs((stageBox16.width / stageBox16.height) - (16 / 9))).toBeLessThan(0.05);
  await expectAlignedBoxes(overlay, bg, 2);
  await assertNoHorizontalOverflow(page);

  // 2. Drag-move box #0 -> live updates .pm-x/.pm-y in table with ZERO snapshot refetch.
  await stage.scrollIntoViewIfNeeded();
  const box0 = page.getByTestId('hik-pm-box-0');
  const box0Rect = await box0.boundingBox();
  const overlayRect = await overlay.boundingBox();
  expect(box0Rect).not.toBeNull();
  expect(overlayRect).not.toBeNull();

  const grabX = box0Rect.x + box0Rect.width * 0.5;
  const grabY = box0Rect.y + 8;
  const moveDx = overlayRect.width * 0.15;
  const moveDy = overlayRect.height * 0.15;

  await page.mouse.move(grabX, grabY);
  await page.mouse.down();
  await page.mouse.move(grabX + moveDx, grabY + moveDy, { steps: 8 });
  await page.mouse.up();

  const row0 = page.locator('#ce-pm-tbody tr[data-pm-row="0"]');
  const movedX = Number(await row0.locator('.pm-x').inputValue());
  const movedY = Number(await row0.locator('.pm-y').inputValue());
  const movedW = Number(await row0.locator('.pm-w').inputValue());
  const movedH = Number(await row0.locator('.pm-h').inputValue());
  expect(movedX).toBeGreaterThan(1500);
  expect(movedY).toBeGreaterThan(1500);
  expect(movedW).toBe(2600);
  expect(movedH).toBe(2600);
  expect(pmSnapRequests.length).toBe(1);

  // 3. Corner resize (SE handle) -> live updates .pm-w/.pm-h clamped inside 8192x8192, ZERO refetch.
  const seHandle = page.getByTestId('hik-pm-handle-0-se');
  const seRect = await seHandle.boundingBox();
  expect(seRect).not.toBeNull();
  const seX = seRect.x + seRect.width / 2;
  const seY = seRect.y + seRect.height / 2;
  await page.mouse.move(seX, seY);
  await page.mouse.down();
  await page.mouse.move(seX + overlayRect.width * 0.12, seY + overlayRect.height * 0.12, { steps: 8 });
  await page.mouse.up();

  const resizedW = Number(await row0.locator('.pm-w').inputValue());
  const resizedH = Number(await row0.locator('.pm-h').inputValue());
  expect(resizedW).toBeGreaterThan(2900);
  expect(resizedH).toBeGreaterThan(2900);
  expect(movedX + resizedW).toBeLessThanOrEqual(8192);
  expect(movedY + resizedH).toBeLessThanOrEqual(8192);
  expect(pmSnapRequests.length).toBe(1);

  // 4. Draw-to-create on empty bottom-right overlay region -> creates zone #2 (hik-pm-box-1), ZERO refetch.
  const drawStartX = overlayRect.x + overlayRect.width * 0.72;
  const drawStartY = overlayRect.y + overlayRect.height * 0.10;
  const drawEndX = overlayRect.x + overlayRect.width * 0.94;
  const drawEndY = overlayRect.y + overlayRect.height * 0.42;
  await page.mouse.move(drawStartX, drawStartY);
  await page.mouse.down();
  await page.mouse.move(drawEndX, drawEndY, { steps: 8 });
  await expect(page.getByTestId('hik-pm-draft')).toBeVisible();
  await page.mouse.up();

  const box1 = page.getByTestId('hik-pm-box-1');
  await expect(box1).toBeVisible();
  const row1 = page.locator('#ce-pm-tbody tr[data-pm-row="1"]');
  expect(Number(await row1.locator('.pm-w').inputValue())).toBeGreaterThan(1000);
  expect(Number(await row1.locator('.pm-h').inputValue())).toBeGreaterThan(1500);
  expect(pmSnapRequests.length).toBe(1);

  // 5. 2-way Table -> Canvas sync: editing row 1's X updates box #1 inline style without snapshot refetch.
  await row1.locator('.pm-x').fill('5000');
  await row1.locator('.pm-x').dispatchEvent('change');
  const box1LeftPct = await box1.evaluate(el => parseFloat(el.style.left));
  expect(Math.abs(box1LeftPct - (5000 / 8192) * 100)).toBeLessThan(0.5);
  expect(pmSnapRequests.length).toBe(1);

  // 6. "+ Thêm vùng" & on-box delete button work cleanly without refetching snapshot.
  await page.getByTestId('hik-pm-add').click();
  await expect(page.getByTestId('hik-pm-box-2')).toBeVisible();
  expect(pmSnapRequests.length).toBe(1);
  await page.getByTestId('hik-pm-box-del-2').click();
  await expect(page.getByTestId('hik-pm-box-2')).toHaveCount(0);
  expect(pmSnapRequests.length).toBe(1);

  // 7. Refresh snapshot with 4:3 PNG -> updated _t + _r, ratio locks to 4:3 pixel-aligned.
  const prevT = Number(pmSnapRequests[pmSnapRequests.length - 1].t);
  currentPng = PNG_4_3;
  await refreshBtn.click();
  await expect.poll(() => pmSnapRequests.length).toBe(2);
  expect(Number(pmSnapRequests[1].t)).toBeGreaterThan(prevT);
  expect(Number(pmSnapRequests[1].r)).toBeGreaterThan(0);

  await expect(ratioBadge).toHaveText('4:3 · 320×240');
  await expect(stage).toHaveClass(/has-bg/);
  await expect(stage).not.toHaveClass(/is-bg-loading/);
  const stageBox43 = await stage.boundingBox();
  expect(stageBox43).not.toBeNull();
  expect(Math.abs((stageBox43.width / stageBox43.height) - (4 / 3))).toBeLessThan(0.05);
  await expectAlignedBoxes(overlay, bg, 2);

  // 8. Background visibility toggle flips .is-bg-hidden and aria-pressed.
  await expect(bgToggleBtn).toHaveAttribute('aria-pressed', 'true');
  await expect(stage).not.toHaveClass(/is-bg-hidden/);
  await bgToggleBtn.click();
  await expect(bgToggleBtn).toHaveAttribute('aria-pressed', 'false');
  await expect(stage).toHaveClass(/is-bg-hidden/);
  await bgToggleBtn.click();
  await expect(bgToggleBtn).toHaveAttribute('aria-pressed', 'true');
  await expect(stage).not.toHaveClass(/is-bg-hidden/);

  // 9. Save posts normalized zones cleanly via POST /api/privacy-mask.
  await page.getByTestId('detail-save-privacy-mask').click();
  await expect.poll(() => pmPost && pmPost.zones && pmPost.zones.length).toBe(2);
  expect(pmPost.enabled).toBe(true);
  expect(pmPost.zones[0]).toMatchObject({ x: movedX, y: movedY, w: resizedW, h: resizedH });
  expect(pmPost.zones[1].x).toBe(5000);

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Privacy Mask degrades gracefully on HTTP 502 snapshot failure while keeping draw-to-create and save interactive', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => {
    if (msg.type() === 'error') {
      const txt = msg.text();
      if (!txt.includes('status of 502')) {
        consoleErrors.push(`${txt} (${msg.location()?.url || ''})`);
      }
    }
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  let pmPost = null;
  let snapFail = true;

  await mockApi(page, {
    '/api/osd-config': {
      channelName: 'Kho hàng',
      showName: true,
      nameX: 16,
      nameY: 500,
      showDateTime: true,
      osdX: 16,
      osdY: 16,
      osdType: 0,
      showWeek: true,
      hour12: false,
      osdAttrib: 4,
      logoOverlay: { supported: false, enabled: false },
      watermarkSupported: false,
    },
    '/api/privacy-mask': route => {
      if (route.request().method() === 'POST') {
        pmPost = JSON.parse(route.request().postData() || '{}');
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true }) });
      }
      return route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          enabled: true,
          maxZones: 4,
          canvasW: 704,
          canvasH: 576,
          zones: [],
        }),
      });
    },
  });

  await page.route('**/api/snapshot**', route => {
    if (snapFail) {
      return route.fulfill({ status: 502, contentType: 'text/plain', body: 'Bad Gateway' });
    }
    return route.fulfill({ status: 200, contentType: 'image/png', body: PNG_4_3 });
  });

  await page.goto('/index.html#' + CAM + '/osd');
  await page.waitForFunction(() => window.__kspReady === true);

  const stage = page.getByTestId('hik-pm-preview');
  const overlay = page.getByTestId('hik-pm-overlay');
  const hint = page.getByTestId('hik-pm-bg-hint');

  await expect(stage).toHaveClass(/is-bg-error/);
  await expect(stage).not.toHaveClass(/has-bg/);
  await expect(stage).not.toHaveClass(/is-bg-loading/);
  await expect(hint).toBeVisible();
  await expect(hint).toContainText('Chưa tải được ảnh nền');

  // Draw-to-create still works cleanly on the fallback grid stage.
  await overlay.scrollIntoViewIfNeeded();
  const rect = await overlay.boundingBox();
  expect(rect).not.toBeNull();
  expect(rect.height).toBeGreaterThan(100);
  await page.mouse.move(rect.x + rect.width * 0.15, rect.y + rect.height * 0.15);
  await page.mouse.down();
  await page.mouse.move(rect.x + rect.width * 0.55, rect.y + rect.height * 0.55, { steps: 8 });
  await page.mouse.up();

  await expect(page.getByTestId('hik-pm-box-0')).toBeVisible();
  await page.getByTestId('detail-save-privacy-mask').click();
  await expect.poll(() => pmPost && pmPost.zones && pmPost.zones.length).toBe(1);
  expect(pmPost.zones[0].w).toBeGreaterThan(150);
  expect(pmPost.zones[0].h).toBeGreaterThan(150);

  // Recovery when snapshot comes back online.
  snapFail = false;
  await page.getByTestId('hik-pm-snap-refresh').click();
  await expect(stage).toHaveClass(/has-bg/);
  await expect(stage).not.toHaveClass(/is-bg-error/);
  await expect(hint).toHaveText('');
  await expect(page.getByTestId('hik-pm-ratio')).toHaveText('4:3 · 320×240');

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

/* ============================================================================
 * Tiandy NVSS sshSupported:false Security UI Regression Coverage (#842/#850)
 * ============================================================================ */

test('Tiandy sshSupported:false disables SSH checkbox with NVSS hint and omits sshEnabled on save in Network and Maint tabs', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  const secPosts = [];
  const base = buildTiandyNvrOverrides();
  const tiandySec = Object.assign({}, base['/api/security'], {
    sshEnabled: false,
    sshSupported: false,
  });

  await openApp(page, {
    hash: `cameras/cam/${TIANDY_TCR3440_NVR.id}/network`,
    overrides: Object.assign({}, base, {
      '/api/security': route => {
        if (route.request().method() === 'POST') {
          const payload = JSON.parse(route.request().postData() || '{}');
          secPosts.push(payload);
          return route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({ ok: true, security: tiandySec }),
          });
        }
        return route.fulfill({ contentType: 'application/json', body: JSON.stringify(tiandySec) });
      },
    }),
  });

  // 1. Network tab: #net-sec-ssh disabled + unchecked + hint; POST omits sshEnabled.
  const netSsh = page.locator('#net-sec-ssh');
  await expect(netSsh).toBeVisible();
  await expect(netSsh).toBeDisabled();
  await expect(netSsh).not.toBeChecked();
  await expect(page.getByTestId('net-sec-ssh-hint')).toHaveText('Không hỗ trợ trên firmware Tiandy NVSS');

  await page.getByTestId('net-sec-save-btn').click();
  await expect.poll(() => secPosts.length).toBe(1);
  expect('sshEnabled' in secPosts[0]).toBe(false);
  expect(secPosts[0].id).toBe(TIANDY_TCR3440_NVR.id);
  await assertNoHorizontalOverflow(page);

  // 2. Maint tab: #sec-ssh disabled + unchecked + hint; POST omits sshEnabled.
  await page.getByTestId('detail-tab-maint').click();
  const maintSsh = page.locator('#sec-ssh');
  await expect(maintSsh).toBeVisible();
  await expect(maintSsh).toBeDisabled();
  await expect(maintSsh).not.toBeChecked();
  await expect(page.getByTestId('maint-sec-ssh-hint')).toHaveText('Không hỗ trợ trên firmware Tiandy NVSS');

  await page.locator('#sec-save-btn').click();
  await expect.poll(() => secPosts.length).toBe(2);
  expect('sshEnabled' in secPosts[1]).toBe(false);
  expect(secPosts[1].id).toBe(TIANDY_TCR3440_NVR.id);
  await assertNoHorizontalOverflow(page);

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test('Privacy Mask auto-enables on first zone draw/add when initially disabled and force-refreshes snapshot backdrop after save', async ({ page }, testInfo) => {
  if (testInfo.project.name === 'desktop') {
    await page.setViewportSize({ width: 1366, height: 900 });
  }
  const pageErrors = [];
  const consoleErrors = [];
  page.on('pageerror', err => pageErrors.push(String(err)));
  page.on('console', msg => {
    if (msg.type() === 'error') consoleErrors.push(`${msg.text()} (${msg.location()?.url || ''})`);
  });
  await page.route('**/logo.png', route => route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL }));

  const pmPosts = [];
  const snapReqs = [];
  let serverPm = { enabled: false, maxZones: 4, canvasW: 704, canvasH: 576, zones: [] };

  await mockApi(page, {
    '/api/osd-config': {
      channelName: 'Ban Bida 01',
      showName: true,
      nameX: 16,
      nameY: 500,
      showDateTime: true,
      osdX: 16,
      osdY: 16,
      osdType: 0,
      showWeek: true,
      hour12: false,
      osdAttrib: 4,
      logoOverlay: { supported: false, enabled: false },
      watermarkSupported: false,
    },
    '/api/privacy-mask': route => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        pmPosts.push(body);
        serverPm = {
          enabled: !!body.enabled,
          maxZones: 4,
          canvasW: 704,
          canvasH: 576,
          zones: body.enabled ? (body.zones || []) : [],
        };
        return route.fulfill({
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, privacyMask: serverPm }),
        });
      }
      return route.fulfill({ contentType: 'application/json', body: JSON.stringify(serverPm) });
    },
  });

  await page.route('**/api/snapshot**', route => {
    const url = new URL(route.request().url());
    if (url.searchParams.has('_t')) {
      snapReqs.push({
        t: url.searchParams.get('_t'),
        r: url.searchParams.get('_r'),
      });
    }
    return route.fulfill({ status: 200, contentType: 'image/png', body: PNG_16_9 });
  });

  await page.goto('/index.html#' + CAM + '/osd');
  await page.waitForFunction(() => window.__kspReady === true);

  const stage = page.getByTestId('hik-pm-preview');
  const chkEnable = page.getByTestId('hik-pm-enable');
  await expect(stage).toHaveClass(/has-bg/);
  await expect(stage).toHaveClass(/is-mask-disabled/);
  await expect(chkEnable).not.toBeChecked();
  expect(snapReqs.length).toBe(1);

  // 1. Clicking "+ Thêm vùng" when initially disabled auto-enables Privacy Mask!
  await page.getByTestId('hik-pm-add').click();
  await expect(page.getByTestId('hik-pm-box-0')).toBeVisible();
  await expect(chkEnable).toBeChecked();
  await expect(stage).not.toHaveClass(/is-mask-disabled/);
  await expect(page.locator('#ce-pm-status-badge')).toHaveText('Đang BẬT');

  // 2. Save posts enabled:true + 1 zone, then automatically fires a forced (_r) snapshot refresh (~450ms).
  await page.getByTestId('detail-save-privacy-mask').click();
  await expect.poll(() => pmPosts.length).toBe(1);
  expect(pmPosts[0].enabled).toBe(true);
  expect(pmPosts[0].zones.length).toBe(1);
  await expect(page.locator('#ce-pm-msg')).toContainText('BẬT, 1 vùng');

  await expect.poll(() => snapReqs.length, { timeout: 3000 }).toBeGreaterThanOrEqual(2);
  expect(Number(snapReqs[snapReqs.length - 1].r)).toBeGreaterThan(0);

  // 3. Explicit uncheck + save disables Privacy Mask cleanly.
  await page.getByTestId('hik-pm-enable').uncheck();
  await expect(page.getByTestId('hik-pm-preview')).toHaveClass(/is-mask-disabled/);
  await page.getByTestId('detail-save-privacy-mask').click();
  await expect.poll(() => pmPosts.length).toBe(2);
  expect(pmPosts[1].enabled).toBe(false);
  await expect(page.locator('#ce-pm-msg')).toContainText('TẮT, 0 vùng');

  await assertNoHorizontalOverflow(page);
  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});
