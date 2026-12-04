const { test, expect } = require('@playwright/test');
const { openApp, ndjson, assertNoHorizontalOverflow } = require('./fixtures');

test('Shinobi view renders status, monitors, state toggles, and stays overflow-free', async ({ page }) => {
  const monitorPosts = [];
  await openApp(page, {
    hash: 'shinobi',
    overrides: {
      '/api/shinobi/status': {
        configured: true, connected: true,
        apiUrl: 'http://127.0.0.1:8080', groupKey: 'bida_club', monitorCount: 2,
      },
      '/api/shinobi/monitors': (route) => {
        if (route.request().method() === 'POST') {
          monitorPosts.push(JSON.parse(route.request().postData() || '{}'));
          return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
        }
        return route.fulfill({
          status: 200, contentType: 'application/json',
          body: JSON.stringify([
            { mid: 'camera01', name: 'Bàn 01', host: '192.168.1.10', port: '554', mode: 'record', type: 'h264', details: { vcodec: 'copy' } },
            { mid: 'camera02', name: 'Bàn 02', host: '192.168.1.11', port: '554', mode: 'start', type: 'h264', details: { vcodec: 'copy' } },
          ]),
        });
      },
    },
  });

  await expect(page.locator('#view-shinobi')).toBeVisible();
  await expect(page.locator('#shinobi-stat-badge')).toContainText('Đã kết nối');
  await expect(page.locator('#shinobi-stat-group')).toHaveText('bida_club');
  await expect(page.locator('#shinobi-tbody tr')).toHaveCount(2);
  await expect(page.locator('#shinobi-tbody')).toContainText('Bàn 01');
  await assertNoHorizontalOverflow(page);

  await page.locator('#shinobi-tbody button[data-shinobi-action="state"][data-mid="camera01"][data-state="stop"]').click();
  await expect.poll(() => monitorPosts.length).toBe(1);
  expect(monitorPosts[0]).toMatchObject({ action: 'state', monitorId: 'camera01', state: 'stop' });

  await page.locator('#shinobi-add-btn').click();
  await expect(page.locator('#shinobi-edit-modal')).toBeVisible();
  await page.locator('#shinobi-modal-cancel').click();
  await expect(page.locator('#shinobi-edit-modal')).toBeHidden();
});

test('Scheduler panel renders jobs, history, and SheetModal without horizontal overflow', async ({ page }) => {
  const ranJobs = [];
  await openApp(page, {
    hash: 'automation/scheduler',
    overrides: {
      '/api/scheduler/jobs': {
        ok: true, running: true,
        jobs: [{
          id: 'job-day-color', name: 'Sáng bật Full Color', enabled: true,
          actionType: 'picture_day_night',
          schedule: { time: '07:00', daysOfWeek: [1, 2, 3, 4, 5] },
          action: { deviceIds: ['cam-1'], dayNightColor: 0, supplementLight: 'auto', channel: 0 },
          nextRunAt: '2026-12-05T07:00:00+07:00', lastStatus: 'success', lastMessage: 'OK',
        }],
      },
      '/api/scheduler/jobs/run': (route) => {
        ranJobs.push(JSON.parse(route.request().postData() || '{}'));
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true, record: { status: 'success', message: 'Applied' } }) });
      },
      '/api/scheduler/history': {
        ok: true,
        history: [{
          triggeredAt: '2026-12-04T07:00:00+07:00', jobId: 'job-day-color', jobName: 'Sáng bật Full Color',
          actionType: 'picture_day_night', durationMs: 420, status: 'success', message: '1/1 OK',
        }],
      },
    },
  });

  await expect(page.locator('#camera-task-scheduler')).toBeVisible();
  await expect(page.locator('#scheduler-stat-total')).toHaveText('1');
  await expect(page.locator('#scheduler-jobs-tbody')).toContainText('Sáng bật Full Color');
  await expect(page.locator('#scheduler-history-tbody')).toContainText('420 ms');
  await assertNoHorizontalOverflow(page);

  await page.getByTestId('job-run-job-day-color').click();
  await expect.poll(() => ranJobs.length).toBe(1);
  expect(ranJobs[0]).toEqual({ id: 'job-day-color' });

  await page.getByTestId('scheduler-add-btn').click();
  await expect(page.locator('#scheduler-job-modal')).toBeVisible();
  await page.locator('#sched-modal-cancel').click();
  await expect(page.locator('#scheduler-job-modal')).toBeHidden();
});

test('Anti-A Guardian renders status, saves config, and triggers enforce cleanly', async ({ page }) => {
  const savedConfigs = [];
  const triggers = [];
  await openApp(page, {
    hash: 'automation/anti-a',
    overrides: {
      '/api/anti-a': (route) => {
        if (route.request().method() === 'POST') {
          savedConfigs.push(JSON.parse(route.request().postData() || '{}'));
          return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
        }
        return route.fulfill({
          status: 200, contentType: 'application/json',
          body: JSON.stringify({
            enabled: true, running: true, intervalMinutes: 15, mode: 'random',
            infractionsCount: 1, statusMessage: 'Đã chặn 1 lần đổi H.264',
            lastCheck: '2026-12-04T18:45:00Z', nextCheck: '2026-12-04T19:00:00Z',
            recentLogs: [{
              timestamp: '2026-12-04T18:45:00Z', cameraId: 'cam-1', cameraName: 'Cổng chính',
              host: '192.168.1.10', detectedCodec: 'H.264', smartCodec: false,
              actionTaken: 'Khóa H.265+', success: true,
            }],
          }),
        });
      },
      '/api/anti-a/trigger': (route) => {
        triggers.push(route.request().method());
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true, enforced: 2 }) });
      },
    },
  });

  await expect(page.locator('#camera-panel-anti-a')).toBeVisible();
  await expect(page.locator('#anti-a-status-badge')).toContainText('Đang bảo vệ');
  await expect(page.locator('#anti-a-infractions-count')).toContainText('1 lần');
  await expect(page.locator('#anti-a-logs-tbody')).toContainText('Cổng chính');
  await assertNoHorizontalOverflow(page);

  await page.locator('#anti-a-interval-input').fill('20');
  await page.locator('#anti-a-mode-select').selectOption('full');
  await page.locator('#anti-a-save-btn').click();
  await expect.poll(() => savedConfigs.length).toBe(1);
  expect(savedConfigs[0]).toMatchObject({ enabled: true, intervalMinutes: 20, mode: 'full' });

  await page.locator('#anti-a-trigger-btn').click();
  await expect.poll(() => triggers.length).toBe(1);
  await expect(page.locator('#anti-a-msg')).toContainText('2 camera');
});

test('Traffic Inspector renders snapshot, manages SSE lifecycle, and stops on view exit', async ({ page }) => {
  let streamHits = 0;
  await openApp(page, {
    hash: 'automation/traffic',
    overrides: {
      '/api/network/traffic/stream': (route) => {
        streamHits += 1;
        return route.fulfill({
          status: 200,
          contentType: 'text/event-stream',
          body: ndjson([{
            timestamp: '2026-12-04T19:01:00Z', interface: 'eth0',
            stats: { rxRate2sBps: 2500000, txRate2sBps: 640000, peakRateBps: 3200000, activeFlows: 1 },
            flows: [{
              srcHost: '192.168.1.10', srcPort: 554, dstHost: '192.168.1.2', dstPort: 44120,
              service: 'RTSP', isCamera: true, cameraName: 'Cổng chính',
              rate2sBps: 2500000, rate10sBps: 2400000, rate40sBps: 2200000, totalBytes: 10485760,
            }],
          }]),
        });
      },
    },
  });

  await expect(page.locator('#camera-panel-traffic')).toBeVisible();
  await expect(page.locator('#traffic-iface-select')).toHaveValue('eth0');
  await expect(page.locator('#traffic-stat-rx')).toContainText('1.02 Mbps');
  await expect(page.locator('#traffic-tbody')).toContainText('Cổng chính');
  await assertNoHorizontalOverflow(page);

  await page.locator('#traffic-toggle-btn').click();
  await expect.poll(() => streamHits).toBeGreaterThanOrEqual(1);
  await expect(page.locator('#traffic-stat-rx')).toContainText('2.50 Mbps');
  await expect(page.locator('#traffic-toggle-btn')).toContainText('Dừng Giám Sát');
  expect(await page.evaluate(() => window.__kspCore.store.get('traffic.streaming'))).toBe(true);

  // Navigate away -> stream must stop cleanly
  await page.evaluate(() => { location.hash = '#dashboard'; });
  await expect(page.locator('#view-dashboard')).toBeVisible();
  expect(await page.evaluate(() => window.__kspCore.store.get('traffic.streaming'))).toBe(false);
  await expect(page.locator('#traffic-status-badge')).toContainText('Đã dừng');
});

test('Admin #system console renders all 4 panels and handles Bridge, Rescue, and Event Bus actions', async ({ page }) => {
  const posts = { flush: 0, rescueActivate: [], rescueDeactivate: [], eventsConfig: [], eventsPoll: 0 };

  await openApp(page, {
    hash: 'system',
    overrides: {
      '/api/v1/bridge/status': {
        ok: true, enabled: true, spoolDir: '/dev/shm/kspcam-clips',
        spoolUsedBytes: 31457280, spoolMaxBytes: 125829120, lowRamMode: false, maxPerNvr: 2,
        mappings: [
          { mid: 'camera01', cameraId: 'cam-1', cameraName: 'Cổng chính', sourceId: 'nvr-1', sourceHost: '192.168.1.253', vendor: 'dahua', channel: 0, isCamSd: false },
          { mid: 'camera02', cameraId: 'cam-2', cameraName: 'Kho hàng', sourceId: 'cam-2', sourceHost: '192.168.1.11', vendor: 'hikvision', channel: 0, isCamSd: true },
        ],
      },
      '/api/v1/bridge/flush-cache': (route) => {
        posts.flush += 1;
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
      },
      '/api/rescue/status': {
        ok: true, primaryCameras: 4,
        rescuePeers: [{
          name: 'inut_205_122', enabled: true, iface: 'lan0', vip: '192.168.5.122/24',
          camera_offset: 4, camera_count: 6, match_hosts: ['192.168.5.122', 'store-magic-1.video.io.vn'],
        }],
        rescuedCameras: [{ id: '192.168.1.50:80-c1', name: 'Camera05', rescueFrom: 'inut_205_122' }],
      },
      '/api/rescue/activate': (route) => {
        posts.rescueActivate.push(JSON.parse(route.request().postData() || '{}'));
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
      },
      '/api/rescue/deactivate': (route) => {
        posts.rescueDeactivate.push(JSON.parse(route.request().postData() || '{}'));
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true, removedCameras: 6 }) });
      },
      '/api/events/config': (route) => {
        if (route.request().method() === 'POST') {
          posts.eventsConfig.push(JSON.parse(route.request().postData() || '{}'));
          return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
        }
        return route.fulfill({
          status: 200, contentType: 'application/json',
          body: JSON.stringify({
            Enabled: true, BoxID: 'inut_box_01', PollIntervalSeconds: 3,
            MQTTEnabled: true, MQTTBrokerHost: '127.0.0.1', MQTTBrokerPort: 12369,
            MQTTTopicPrefix: 'kspcam/events', MQTTIncludeSnapshot: false,
            HubPushEnabled: false, HubURL: '', MaxRetainedEvents: 200,
          }),
        });
      },
      '/api/events/poll': (route) => {
        posts.eventsPoll += 1;
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true, emitted: 4 }) });
      },
    },
  });

  await expect(page.locator('#view-system')).toBeVisible();
  // 1. Box Metrics
  const metrics = page.getByTestId('sys-metrics-panel');
  await expect(metrics).toContainText('18.4%');
  await expect(metrics).toContainText('49.5°C');
  await expect(metrics).toContainText('612/1923 MB');
  await expect(metrics).toContainText('4 tiến trình FFmpeg');
  await expect(metrics).toContainText('3d 4h 12m');
  await expect(metrics.locator('.sys-meter-fill')).toHaveCount(2);

  // 2. NVR Bridge mappings + Flush Cache
  const bridgePanel = page.getByTestId('sys-bridge-panel');
  await expect(bridgePanel).toContainText('camera01');
  await expect(bridgePanel).toContainText('Cổng chính');
  await expect(bridgePanel).toContainText('192.168.1.253');
  await expect(bridgePanel).toContainText('Cam-SD');
  await page.getByTestId('sys-bridge-flush').click();
  await expect.poll(() => posts.flush).toBe(1);
  await expect(page.locator('#toast-container')).toContainText('Đã xóa bộ đệm NVR Bridge');

  // 3. Box Rescue status + Activate SheetModal + Deactivate confirm
  const rescuePanel = page.getByTestId('sys-rescue-panel');
  await expect(rescuePanel).toContainText('inut_205_122');
  await expect(rescuePanel).toContainText('192.168.5.122/24');
  await expect(rescuePanel).toContainText('store-magic-1.video.io.vn');

  await page.getByTestId('sys-rescue-activate-open').click();
  await expect(page.getByTestId('rescue-activate-dialog')).toBeVisible();
  await page.getByTestId('rescue-peer-name').fill('inut_peer_99');
  await page.getByTestId('rescue-iface').fill('lan0');
  await page.getByTestId('rescue-vip').fill('192.168.5.99/24');
  await page.getByTestId('rescue-match-hosts').fill('192.168.5.99, peer99.video.io.vn');
  await page.getByTestId('rescue-camera-offset').fill('8');
  await page.getByTestId('rescue-monitors-json').fill('[{"mid":"camera01","host":"192.168.1.50"}]');
  await page.getByTestId('rescue-activate-submit').click();
  await expect.poll(() => posts.rescueActivate.length).toBe(1);
  expect(posts.rescueActivate[0]).toMatchObject({
    peerName: 'inut_peer_99', iface: 'lan0', vip: '192.168.5.99/24',
    matchHosts: ['192.168.5.99', 'peer99.video.io.vn'], cameraOffset: 8,
    monitorsJson: [{ mid: 'camera01', host: '192.168.1.50' }],
  });

  await page.getByTestId('sys-rescue-deactivate').first().click();
  await expect(page.locator('#confirm-dialog')).toBeVisible();
  await page.locator('#confirm-ok').click();
  await expect.poll(() => posts.rescueDeactivate.length).toBe(1);
  expect(posts.rescueDeactivate[0]).toEqual({ peerName: 'inut_205_122' });

  // 4. Event Bus status + config save + poll
  const eventsPanel = page.getByTestId('sys-events-panel');
  await expect(eventsPanel).toContainText('MQTT Đã kết nối');
  await expect(eventsPanel).toContainText('12');
  await page.locator('#ev-cfg-poll-sec').fill('5');
  await page.locator('#ev-cfg-mqtt-topic').fill('kspcam/custom');
  await page.getByTestId('sys-events-save').click();
  await expect.poll(() => posts.eventsConfig.length).toBe(1);
  expect(posts.eventsConfig[0]).toMatchObject({
    Enabled: true, BoxID: 'inut_box_01', PollIntervalSeconds: 5,
    MQTTEnabled: true, MQTTBrokerHost: '127.0.0.1', MQTTBrokerPort: 12369,
    MQTTTopicPrefix: 'kspcam/custom', MaxRetainedEvents: 200,
  });

  await page.getByTestId('sys-events-poll').click();
  await expect.poll(() => posts.eventsPoll).toBe(1);
  await expect(page.locator('#toast-container')).toContainText('4 sự kiện mới');

  await assertNoHorizontalOverflow(page);
});

test('Viewer role stays locked to #review and cannot access #system', async ({ page }) => {
  let adminEndpointsHit = 0;
  const countAdminHit = (route) => {
    adminEndpointsHit += 1;
    return route.fulfill({ status: 403, contentType: 'application/json', body: JSON.stringify({ error: 'forbidden' }) });
  };

  await openApp(page, {
    hash: 'system',
    overrides: {
      '/api/config': { role: 'viewer', maxReviewHours: 72, redbidaEnabled: false },
      '/api/system/metrics': countAdminHit,
      '/api/v1/bridge/status': countAdminHit,
      '/api/rescue/status': countAdminHit,
      '/api/events/status': countAdminHit,
      '/api/events/config': countAdminHit,
    },
  });

  await expect(page.locator('#view-review')).toBeVisible();
  await expect(page.locator('#view-system')).toBeHidden();
  await expect(page).toHaveURL(/#review/);

  // Attempt direct hash navigation to #system as viewer
  await page.evaluate(() => { location.hash = '#system'; });
  await expect(page.locator('#view-review')).toBeVisible();
  await expect(page.locator('#view-system')).toBeHidden();
  expect(adminEndpointsHit).toBe(0);
});
