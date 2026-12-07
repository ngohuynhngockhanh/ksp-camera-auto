const { test, expect } = require('@playwright/test');
const { openApp, assertNoHorizontalOverflow } = require('./fixtures');

// Real ISO-BMFF fMP4 segments produced by internal/fmp4.Muxer (H.264 320x180 High, avc1.64000C)
// so Chromium's real MediaSource / SourceBuffer validates and decodes genuine fMP4 frames.
const FMP4_INIT = Buffer.from(
  'AAAAIGZ0eXBpc29tAAACAGlzb21pc281aXNvNm1wNDEAAAJ8bW9vdgAAAGxtdmhkAAAAAAAAAAAAAAAAAAAD6AAAAAAAAQAAAQAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAAABAAAAAAAAAAAAAAAAAABAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAgAAAeB0cmFrAAAAXHRraGQAAAADAAAAAAAAAAAAAAABAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAAABAAAAAAAAAAAAAAAAAABAAAAAAUAAAAC0AAAAAAF8bWRpYQAAACBtZGhkAAAAAAAAAAAAAAAAAAFfkAAAAABVxAAAAAAALWhkbHIAAAAAAAAAAHZpZGUAAAAAAAAAAAAAAABWaWRlb0hhbmRsZXIAAAABJ21pbmYAAAAUdm1oZAAAAAEAAAAAAAAAAAAAACRkaW5mAAAAHGRyZWYAAAAAAAAAAQAAAAx1cmwgAAAAAQAAAOdzdGJsAAAAm3N0c2QAAAAAAAAAAQAAAIthdmMxAAAAAAAAAAEAAAAAAAAAAAAAAAAAAAAAAUAAtABIAAAASAAAAAAAAAABAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAGP//AAAANWF2Y0MBZAAM/+EAGGdkAAyssgKDPz4CIAAAAwAgAAAGQeKFSQEABmjrw8siwP34+AAAAAAQc3R0cwAAAAAAAAAAAAAAEHN0c2MAAAAAAAAAAAAAABRzdHN6AAAAAAAAAAAAAAAAAAAAEHN0Y28AAAAAAAAAAAAAAChtdmV4AAAAIHRyZXgAAAAAAAAAAQAAAAEAAAAAAAAAAAAAAAA=',
  'base64',
);
const FMP4_KEY = Buffer.from(
  'AAAAZG1vb2YAAAAQbWZoZAAAAAAAAAABAAAATHRyYWYAAAAQdGZoZAACAAAAAAABAAAAFHRmZHQBAAAAAAAAAAAAAAAAAAAgdHJ1bgAABwEAAAABAAAAbAAADhAAAABAAgAAAAAAAEhtZGF0AAAAPGWIhAv//ttb8yyqUoqtDkb6MJL9cOrL3cKlA0ZQztPJepmAAEkzYFfwjSJ0aVgCaAAAO4LyBFcFlIIDsw==',
  'base64',
);
const FMP4_P = Buffer.from(
  'AAAAZG1vb2YAAAAQbWZoZAAAAAAAAAACAAAATHRyYWYAAAAQdGZoZAACAAAAAAABAAAAFHRmZHQBAAAAAAAAAAAADhAAAAAgdHJ1bgAABwEAAAABAAAAbAAADhAAAAAPAQEAAAAAABdtZGF0AAAAC0GaOxCv/jhAAD0g',
  'base64',
);

function tagFrame(tag, payload) {
  return Buffer.concat([Buffer.from([tag]), payload]);
}

function g711Frame(tag, samples) {
  const hdr = Buffer.alloc(9);
  hdr[0] = tag;
  return Buffer.concat([hdr, samples]);
}

function rawFrame(tag, payload) {
  const hdr = Buffer.alloc(9);
  hdr[0] = tag;
  return Buffer.concat([hdr, payload]);
}

test.describe('Phase 2 Realtime WebSocket Live Player', () => {
  test('buildWsUrl resolves root and Fleet Proxy <base href> paths cleanly', async ({ page }) => {
    await openApp(page, { hash: 'cameras/list' });

    const urls = await page.evaluate(async () => {
      const { buildWsUrl } = await import('/js/core/url.js');
      const rootWs = buildWsUrl('api/live/ws', { id: 'cam-1', channel: 0, stream: 1, mode: 'fmp4' });

      const base = document.createElement('base');
      base.href = '/fleet/proxy/inut_204_157/kspcam/';
      document.head.appendChild(base);
      const fleetWs = buildWsUrl('/api/live/ws', { id: 'cam-1', channel: 2, stream: 0, mode: 'raw' });

      base.href = 'https://hub.bida.inut.io.vn/fleet/proxy/inut_204_157/kspcam/';
      const fleetWss = buildWsUrl('api/live/ws', { id: 'cam-1', stream: 1 });
      base.remove();

      return { rootWs, fleetWs, fleetWss };
    });

    expect(urls.rootWs).toBe('ws://127.0.0.1:4173/api/live/ws?id=cam-1&channel=0&stream=1&mode=fmp4');
    expect(urls.fleetWs).toBe('ws://127.0.0.1:4173/fleet/proxy/inut_204_157/kspcam/api/live/ws?id=cam-1&channel=2&stream=0&mode=raw');
    expect(urls.fleetWss).toBe('wss://hub.bida.inut.io.vn/fleet/proxy/inut_204_157/kspcam/api/live/ws?id=cam-1&stream=1');
  });

  test('WS fMP4 playback, SD<->HD switch_stream, mute/unmute, telemetry, fullscreen, and zero overflow', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    const clientCmds = [];
    let wsConnectUrl = '';
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      wsConnectUrl = ws.url();
      ws.send(JSON.stringify({
        type: 'meta',
        codec: 'H.264',
        codecString: 'avc1.64000C',
        width: 320,
        height: 180,
        fps: 25,
        audioCodec: 'G.711A',
        sampleRate: 8000,
        channels: 1,
        stream: 1,
        channel: 0,
      }));
      ws.send(tagFrame(0x01, FMP4_INIT));
      ws.send(tagFrame(0x02, FMP4_KEY));
      ws.send(tagFrame(0x02, FMP4_P));
      ws.send(JSON.stringify({ type: 'stats', fps: 25, kbps: 512, viewers: 1, dropped: 0, stream: 1 }));

      ws.onMessage(msg => {
        if (typeof msg !== 'string') return;
        const cmd = JSON.parse(msg);
        clientCmds.push(cmd);
        if (cmd.cmd === 'switch_stream') {
          ws.send(JSON.stringify({
            type: 'meta',
            codec: 'H.264',
            codecString: 'avc1.64000C',
            width: 320,
            height: 180,
            fps: 30,
            stream: cmd.stream,
            channel: 0,
          }));
          ws.send(tagFrame(0x01, FMP4_INIT));
          ws.send(tagFrame(0x02, FMP4_KEY));
          ws.send(g711Frame(0x03, Buffer.alloc(160, 0xD5)));
        }
      });
    });

    await openApp(page, { hash: 'cameras/cam/cam-1/osd' });
    await expect(page.getByTestId('camera-detail')).toBeVisible();

    await page.getByTestId('live-start').click();

    // Tier 1 WS fMP4 video becomes visible; legacy MJPEG img remains hidden.
    const video = page.locator('#cd-live-video');
    await expect(video).toBeVisible();
    await expect(page.locator('#cd-live')).toBeHidden();
    expect(wsConnectUrl).toContain('/api/live/ws');
    expect(wsConnectUrl).toContain('id=cam-1');
    expect(wsConnectUrl).toContain('stream=1');
    expect(wsConnectUrl).toContain('mode=fmp4');

    // Telemetry pill and WS toolbar appear cleanly with zero horizontal overflow.
    const telemetry = page.locator('#cd-live-telemetry');
    await expect(telemetry).toBeVisible();
    await expect(telemetry).toContainText('H.264');
    await expect(telemetry).toContainText('25fps');
    await expect(telemetry).toContainText('WS');
    await assertNoHorizontalOverflow(page);

    // Fullscreen button targets #cd-live-video while WS fMP4 is active.
    await page.evaluate(() => {
      window.__videoFsCalled = false;
      const v = document.getElementById('cd-live-video');
      if (v) v.requestFullscreen = async () => { window.__videoFsCalled = true; };
    });
    await page.locator('#cd-live-fullscreen').click();
    expect(await page.evaluate(() => window.__videoFsCalled)).toBe(true);

    // Toggle mute/unmute updates button state and video.muted.
    const muteBtn = page.locator('#cd-live-mute');
    await expect(muteBtn).toHaveAttribute('aria-pressed', 'true');
    expect(await video.evaluate(v => v.muted)).toBe(true);
    await muteBtn.click();
    await expect(muteBtn).toHaveAttribute('aria-pressed', 'false');
    await expect(muteBtn).toContainText('Âm thanh');
    expect(await video.evaluate(v => v.muted)).toBe(false);

    // SD -> HD switch_stream sends JSON command on the same WS and updates telemetry + label.
    const qualityBtn = page.locator('#cd-live-quality');
    await expect(qualityBtn).toHaveText('SD');
    await qualityBtn.click();
    await expect.poll(() => clientCmds.find(c => c.cmd === 'switch_stream' && c.stream === 0)).toBeTruthy();
    await expect(qualityBtn).toHaveText('HD');
    await expect(telemetry).toContainText('30fps');
    await assertNoHorizontalOverflow(page);

    // Switch back HD -> SD.
    await qualityBtn.click();
    await expect.poll(() => clientCmds.find(c => c.cmd === 'switch_stream' && c.stream === 1)).toBeTruthy();
    await expect(qualityBtn).toHaveText('SD');

    // Stop cleanly hides video & toolbar.
    await page.getByTestId('live-stop').click();
    await expect(video).toBeHidden();
    await expect(page.locator('#cd-live-toolbar')).toBeHidden();
    await expect(page.getByTestId('live-start')).toBeVisible();
    expect(pageErrors).toEqual([]);
  });

  test('automatic Tier-3 MJPEG fallback when WS returns server error before first frame', async ({ page }) => {
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      ws.send(JSON.stringify({
        type: 'error',
        code: 'unsupported_vendor',
        message: 'vendor does not support WS yet',
      }));
      ws.close({ code: 1008, reason: 'unsupported_vendor' });
    });

    await openApp(page, { hash: 'cameras/cam/cam-1/osd' });
    await page.getByTestId('live-start').click();

    // Must immediately fall back to #cd-live MJPEG <img>.
    const img = page.locator('#cd-live');
    await expect(img).toBeVisible();
    await expect(img).toHaveAttribute('src', /\/api\/live\?/);
    await expect(page.locator('#cd-live-video')).toBeHidden();
    await expect(page.locator('#cd-live-toolbar')).toBeHidden();

    // Fullscreen button now targets #cd-live when MJPEG fallback is active.
    await page.evaluate(() => {
      window.__imgFsCalled = false;
      const el = document.getElementById('cd-live');
      if (el) el.requestFullscreen = async () => { window.__imgFsCalled = true; };
    });
    await page.locator('#cd-live-fullscreen').click();
    expect(await page.evaluate(() => window.__imgFsCalled)).toBe(true);
    await assertNoHorizontalOverflow(page);
  });

  test('mid-stream WS disconnect exits live state cleanly and shows disconnect status', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    let serverWs = null;
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      serverWs = ws;
      ws.send(JSON.stringify({
        type: 'meta',
        codec: 'H.264',
        codecString: 'avc1.64000C',
        width: 320,
        height: 180,
        fps: 25,
        stream: 1,
        channel: 0,
      }));
      ws.send(tagFrame(0x01, FMP4_INIT));
      ws.send(tagFrame(0x02, FMP4_KEY));
    });

    await openApp(page, { hash: 'cameras/cam/cam-1/osd' });
    await page.getByTestId('live-start').click();

    const video = page.locator('#cd-live-video');
    await expect(video).toBeVisible();
    await expect(page.locator('#cd-live-toolbar')).toBeVisible();

    // Simulate camera/socket dropping mid-playback (must NOT stay frozen or silently keep ticking).
    serverWs.close({ code: 1001, reason: 'stream_eof' });

    await expect(video).toBeHidden();
    await expect(page.locator('#cd-live-toolbar')).toBeHidden();
    await expect(page.getByTestId('live-start')).toBeVisible();
    await expect(page.getByTestId('live-stop')).toBeHidden();
    await expect(page.locator('#cd-live-status')).toContainText('đã ngắt');
    expect(pageErrors).toEqual([]);
  });

  test('non-Dahua (Hikvision) unlocks live-start and streams WS fMP4 realtime with zero overflow', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    let wsConnectUrl = '';
    const clientCmds = [];
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      wsConnectUrl = ws.url();
      ws.send(JSON.stringify({
        type: 'meta',
        codec: 'H.264',
        codecString: 'avc1.64000C',
        width: 320,
        height: 180,
        fps: 25,
        stream: 1,
        channel: 0,
      }));
      ws.send(tagFrame(0x01, FMP4_INIT));
      ws.send(tagFrame(0x02, FMP4_KEY));
      ws.send(tagFrame(0x02, FMP4_P));
      ws.send(JSON.stringify({ type: 'stats', fps: 25, kbps: 480, viewers: 1, dropped: 0, stream: 1 }));

      ws.onMessage(msg => {
        if (typeof msg !== 'string') return;
        const cmd = JSON.parse(msg);
        clientCmds.push(cmd);
        if (cmd.cmd === 'switch_stream') {
          ws.send(JSON.stringify({
            type: 'meta',
            codec: 'H.264',
            codecString: 'avc1.64000C',
            width: 320,
            height: 180,
            fps: 25,
            stream: cmd.stream,
            channel: 0,
          }));
          ws.send(tagFrame(0x01, FMP4_INIT));
          ws.send(tagFrame(0x02, FMP4_KEY));
        }
      });
    });

    // cam-2 is Hikvision in shared fixtures.
    await openApp(page, { hash: 'cameras/cam/cam-2/osd' });
    await expect(page.getByTestId('camera-detail')).toBeVisible();

    const startBtn = page.getByTestId('live-start');
    await expect(startBtn).toBeVisible();
    await expect(startBtn).toBeEnabled();

    await startBtn.click();

    const video = page.locator('#cd-live-video');
    await expect(video).toBeVisible();
    await expect(page.locator('#cd-live')).toBeHidden();
    expect(wsConnectUrl).toContain('id=cam-2');
    expect(wsConnectUrl).toContain('mode=fmp4');

    const telemetry = page.locator('#cd-live-telemetry');
    await expect(telemetry).toBeVisible();
    await expect(telemetry).toContainText('H.264');
    await expect(telemetry).toContainText('WS');
    await assertNoHorizontalOverflow(page);

    // Switch SD -> HD on Hikvision RTSP stream.
    const qualityBtn = page.locator('#cd-live-quality');
    await qualityBtn.click();
    await expect.poll(() => clientCmds.find(c => c.cmd === 'switch_stream' && c.stream === 0)).toBeTruthy();
    await expect(qualityBtn).toHaveText('HD');
    await assertNoHorizontalOverflow(page);

    await page.getByTestId('live-stop').click();
    await expect(video).toBeHidden();
    await expect(startBtn).toBeVisible();
    expect(pageErrors).toEqual([]);
  });

  test('Hikvision/EZVIZ falls back to Tier-3 MJPEG (/api/live) when WS fails (e.g. non-HEVC browser)', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      ws.send(JSON.stringify({
        type: 'error',
        code: 'unsupported_codec',
        message: 'H.265 not supported in browser MSE',
      }));
      ws.close({ code: 1008, reason: 'unsupported_codec' });
    });

    // cam-2 is Hikvision (now in MJPEG_FALLBACK_VENDORS via CaptureJPEG / ISAPI).
    await openApp(page, { hash: 'cameras/cam/cam-2/osd' });
    const startBtn = page.getByTestId('live-start');
    await expect(startBtn).toBeEnabled();
    await startBtn.click();

    const img = page.locator('#cd-live');
    await expect(img).toBeVisible();
    await expect(img).toHaveAttribute('src', /\/api\/live\?.*id=cam-2/);
    await expect(page.locator('#cd-live-video')).toBeHidden();
    await assertNoHorizontalOverflow(page);

    await page.getByTestId('live-stop').click();
    await expect(img).toBeHidden();
    expect(pageErrors).toEqual([]);
  });

  test('non-MJPEG vendor shows graceful Vietnamese status on WS failure without requesting /api/live', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    let mjpegRequests = 0;
    page.on('request', req => {
      const u = new URL(req.url());
      if (u.pathname === '/api/live') mjpegRequests++;
    });

    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      ws.send(JSON.stringify({
        type: 'error',
        code: 'upstream_error',
        message: 'rtsp 192.168.1.13:554: dial failed',
      }));
      ws.close({ code: 1008, reason: 'upstream_error' });
    });

    // raysharp is WS-only (NOT in MJPEG_FALLBACK_VENDORS).
    await openApp(page, {
      hash: 'cameras/cam/rs-ws-1/osd',
      overrides: {
        '/api/cameras': [
          { id: 'rs-ws-1', name: 'Raysharp Cam', host: '192.168.1.13', port: 80, vendor: 'raysharp', username: 'admin', password: 'x' },
        ],
      },
    });
    const startBtn = page.getByTestId('live-start');
    await expect(startBtn).toBeEnabled();
    await startBtn.click();

    // Must NOT fall back to /api/live MJPEG; must stop cleanly and show Vietnamese status message.
    await expect(page.locator('#cd-live-status')).toContainText('giao thức trực tiếp / RTSP');
    await expect(page.locator('#cd-live-status')).toContainText(/Không thể mở luồng trực tiếp|Snapshot/);
    await expect(page.locator('#cd-live')).toBeHidden();
    await expect(page.locator('#cd-live-video')).toBeHidden();
    await expect(startBtn).toBeVisible();
    await expect(page.getByTestId('live-stop')).toBeHidden();
    expect(mjpegRequests).toBe(0);
    await assertNoHorizontalOverflow(page);
    expect(pageErrors).toEqual([]);
  });

  test('all 6 vendors unlock live-start in camera detail and Quick PTZ modal', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    const allSix = [
      { id: 'v-dh', name: 'Cam DH', host: '192.168.1.10', port: 37777, vendor: 'dahua', username: 'admin', password: 'x' },
      { id: 'v-hik', name: 'Cam HIK', host: '192.168.1.11', port: 80, vendor: 'hikvision', username: 'admin', password: 'x' },
      { id: 'v-td', name: 'Cam TD', host: '192.168.1.12', port: 554, vendor: 'tiandy', username: 'admin', password: 'x' },
      { id: 'v-rs', name: 'Cam RS', host: '192.168.1.13', port: 80, vendor: 'raysharp', username: 'admin', password: 'x' },
      { id: 'v-xm', name: 'Cam XM', host: '192.168.1.14', port: 34567, vendor: 'xiongmai', username: 'admin', password: 'x' },
      { id: 'v-tvt', name: 'Cam TVT', host: '192.168.1.15', port: 80, vendor: 'tvt', username: 'rtsp', password: 'x' },
    ];

    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      ws.send(JSON.stringify({
        type: 'meta',
        codec: 'H.264',
        codecString: 'avc1.64000C',
        width: 320,
        height: 180,
        fps: 25,
        stream: 1,
        channel: 0,
      }));
      ws.send(tagFrame(0x01, FMP4_INIT));
      ws.send(tagFrame(0x02, FMP4_KEY));
    });

    await openApp(page, {
      hash: 'cameras/list',
      overrides: { '/api/cameras': allSix },
    });

    // Quick PTZ on non-Dahua (Xiongmai) unlocks #quick-ptz-live-start and plays WS live.
    const xmRow = page.locator('[data-testid="camera-row"]').filter({ hasText: 'Cam XM' });
    await xmRow.locator('[data-action="quick-ptz"]').click();
    const ptzDlg = page.locator('#quick-ptz-dialog');
    await expect(ptzDlg).toBeVisible();
    const ptzLiveStart = page.locator('#quick-ptz-live-start');
    await expect(ptzLiveStart).toBeEnabled();
    await ptzLiveStart.click();
    await expect(page.locator('#quick-ptz-live-video')).toBeVisible();
    await page.locator('#quick-ptz-live-stop').click();
    await expect(page.locator('#quick-ptz-live-video')).toBeHidden();
    await page.locator('#quick-ptz-close').click();

    // Every one of the 6 vendors unlocks data-testid="live-start" in camera detail.
    for (const c of allSix) {
      await page.evaluate(id => { location.hash = `#cameras/cam/${encodeURIComponent(id)}/osd`; }, c.id);
      await expect(page.locator('#detail-name')).toHaveText(c.name);
      await expect(page.getByTestId('live-start')).toBeEnabled();
    }
    expect(pageErrors).toEqual([]);
  });

  test('fullscreen expands live <video> to full viewport in both native :fullscreen and pseudo-fullscreen fallback', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      ws.send(JSON.stringify({
        type: 'meta',
        codec: 'H.264',
        codecString: 'avc1.64000C',
        width: 320,
        height: 180,
        fps: 25,
        stream: 1,
        channel: 0,
      }));
      ws.send(tagFrame(0x01, FMP4_INIT));
      ws.send(tagFrame(0x02, FMP4_KEY));
    });

    await openApp(page, { hash: 'cameras/cam/cam-1/osd' });
    await page.getByTestId('live-start').click();
    const video = page.locator('#cd-live-video');
    await expect(video).toBeVisible();

    const vp = page.viewportSize();

    // 1. Native Fullscreen API: must break out of 480px desktop and 148px mobile preview caps.
    await page.locator('#cd-live-fullscreen').click();
    await expect.poll(() => page.evaluate(() => document.fullscreenElement?.id || '')).toBe('cd-live-video');
    const nativeGeom = await video.evaluate(v => {
      const r = v.getBoundingClientRect();
      const cs = getComputedStyle(v);
      return { w: r.width, h: r.height, maxWidth: cs.maxWidth, maxHeight: cs.maxHeight };
    });
    expect(nativeGeom.maxWidth).toBe('none');
    expect(nativeGeom.maxHeight).toBe('none');
    expect(nativeGeom.w).toBeGreaterThanOrEqual(vp.width - 2);
    expect(nativeGeom.h).toBeGreaterThanOrEqual(vp.height - 2);

    await page.evaluate(() => document.exitFullscreen());
    await expect.poll(() => page.evaluate(() => document.fullscreenElement)).toBeNull();

    // 2. Pseudo-fullscreen fallback (iOS / blocked Fullscreen API): must also fill full viewport
    //    and elevate .detail-preview above .topbar, exiting cleanly on Escape.
    await video.evaluate(v => {
      v.requestFullscreen = () => Promise.reject(new Error('blocked'));
    });
    await page.locator('#cd-live-fullscreen').click();
    await expect(video).toHaveClass(/is-pseudo-fullscreen/);
    const pseudoGeom = await page.evaluate(() => {
      const v = document.getElementById('cd-live-video');
      const r = v.getBoundingClientRect();
      const previewZ = parseInt(getComputedStyle(document.getElementById('cd-preview')).zIndex, 10) || 0;
      const topbarZ = parseInt(getComputedStyle(document.querySelector('.topbar')).zIndex, 10) || 0;
      return { w: r.width, h: r.height, previewZ, topbarZ };
    });
    expect(pseudoGeom.w).toBeGreaterThanOrEqual(vp.width - 2);
    expect(pseudoGeom.h).toBeGreaterThanOrEqual(vp.height - 2);
    expect(pseudoGeom.previewZ).toBeGreaterThan(pseudoGeom.topbarZ);

    await page.keyboard.press('Escape');
    await expect(video).not.toHaveClass(/is-pseudo-fullscreen/);
    await page.getByTestId('live-stop').click();
    expect(pageErrors).toEqual([]);
  });

  test('renders native transport badges (TPS 555, NVSS 3001, etc.) in live-telemetry pill across vendors', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    const transports = [
      { id: 'cam-st', name: 'Cam Seetong', vendor: 'seetong', port: 8091, transport: 'seetong-tps-555', expected: 'TPS 555', codec: 'H.265', fps: 20 },
      { id: 'cam-td', name: 'Cam Tiandy', vendor: 'tiandy', port: 80, transport: 'tiandy-3001', expected: 'NVSS 3001', codec: 'H.264', fps: 25 },
      { id: 'cam-xm', name: 'Cam XM', vendor: 'xiongmai', port: 34567, transport: 'xm-34567', expected: 'Sofia 34567', codec: 'H.264', fps: 15 },
      { id: 'cam-uv', name: 'Cam Uniview', vendor: 'uniview', port: 80, transport: 'uniview-rtsp+lapi', expected: 'LAPI+RTSP', codec: 'H.264', fps: 25 },
    ];
    const byId = Object.fromEntries(transports.map(t => [t.id, t]));

    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      const u = new URL(ws.url());
      const item = byId[u.searchParams.get('id')] || transports[0];
      ws.send(JSON.stringify({
        type: 'meta',
        codec: item.codec,
        fps: item.fps,
        stream: 1,
        channel: 0,
        transport: item.transport,
      }));
      ws.send(tagFrame(0x01, FMP4_INIT));
      ws.send(tagFrame(0x02, FMP4_KEY));
    });

    await openApp(page, {
      hash: 'cameras/cam/cam-st/osd',
      overrides: {
        '/api/cameras': transports.map((t, idx) => ({
          id: t.id, name: t.name, host: `192.168.1.${50 + idx}`, port: t.port,
          vendor: t.vendor, username: 'admin', password: 'x',
        })),
      },
    });

    // Verify formatTransportBadge covers all 10-vendor native + RTSP transport keys cleanly.
    const badgeMap = await page.evaluate(async () => {
      const { formatTransportBadge } = await import('/js/components/live-preview.js');
      const keys = [
        'dvrip', 'hik8000', 'tiandy-3001', 'xm-34567', 'seetong-tps-555',
        'raysharp-fmp4', 'tvt-ws', 'tplink-http-8800', 'uniview-rtsp+lapi',
        'onvif-rtsp+syncpt', 'tvt-rtsp+onvif', 'seetong-rtsp', 'raysharp-rtsp',
        'tplink-rtsp', 'rtsp', '',
      ];
      return Object.fromEntries(keys.map(k => [k, formatTransportBadge(k)]));
    });
    expect(badgeMap).toEqual({
      dvrip: 'DVRIP',
      hik8000: 'Hik8000',
      'tiandy-3001': 'NVSS 3001',
      'xm-34567': 'Sofia 34567',
      'seetong-tps-555': 'TPS 555',
      'raysharp-fmp4': 'Native MP4',
      'tvt-ws': 'NVMS WS',
      'tplink-http-8800': 'Native 8800',
      'uniview-rtsp+lapi': 'LAPI+RTSP',
      'onvif-rtsp+syncpt': 'ONVIF+RTSP',
      'tvt-rtsp+onvif': 'ONVIF+RTSP',
      'seetong-rtsp': 'RTSP',
      'raysharp-rtsp': 'RTSP',
      'tplink-rtsp': 'RTSP',
      rtsp: 'RTSP',
      '': '',
    });

    for (const item of transports) {
      await page.evaluate(id => { location.hash = `#cameras/cam/${encodeURIComponent(id)}/osd`; }, item.id);
      await expect(page.locator('#detail-name')).toHaveText(item.name);
      await page.getByTestId('live-start').click();

      const telemetry = page.locator('#cd-live-telemetry');
      await expect(telemetry).toBeVisible();
      await expect(telemetry).toHaveText(`${item.codec} · ${item.fps}fps · ${item.expected} · WS`);
      await assertNoHorizontalOverflow(page);

      await page.getByTestId('live-stop').click();
      await expect(telemetry).toBeHidden();
    }
    expect(pageErrors).toEqual([]);
  });

  test('automatic MSE fmp4 unsupported_codec seamlessly retries WebCodecs mode=raw on <canvas> without MJPEG fallback', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    let mjpegRequests = 0;
    page.on('request', req => {
      const u = new URL(req.url());
      if (u.pathname === '/api/live') mjpegRequests++;
    });

    const wsUrls = [];
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      const url = ws.url();
      wsUrls.push(url);
      const mode = new URL(url).searchParams.get('mode');
      if (mode === 'fmp4') {
        ws.send(JSON.stringify({
          type: 'meta',
          codec: 'H.265',
          codecString: 'hvc1.1.6.L93.B0',
          fps: 20,
          stream: 1,
          channel: 0,
          transport: 'seetong-tps-555',
        }));
        ws.send(tagFrame(0x01, FMP4_INIT));
        return;
      }
      if (mode === 'raw') {
        ws.send(JSON.stringify({
          type: 'meta',
          codec: 'H.265',
          fps: 20,
          stream: 1,
          channel: 0,
          transport: 'seetong-tps-555',
        }));
        ws.send(tagFrame(0x10, Buffer.from(JSON.stringify({
          videoCodec: 'hev1.1.6.L93.B0',
          width: 320,
          height: 180,
        }))));
        ws.send(rawFrame(0x11, Buffer.from([0x00, 0x00, 0x00, 0x01, 0x26, 0x01])));
      }
    });

    await openApp(page, { hash: 'cameras/cam/cam-1/osd' });

    // Force MSE isTypeSupported -> false while mocking WebCodecs VideoDecoder as supported.
    await page.evaluate(() => {
      if (window.MediaSource) {
        window.MediaSource.isTypeSupported = () => false;
      }
      if (window.ManagedMediaSource) {
        window.ManagedMediaSource.isTypeSupported = () => false;
      }
      class MockVideoDecoder {
        constructor({ output, error }) {
          this._output = output;
          this._error = error;
          this.state = 'unconfigured';
        }
        static async isConfigSupported() {
          return { supported: true };
        }
        configure() {
          this.state = 'configured';
        }
        decode() {
          const frame = document.createElement('canvas');
          frame.width = 320;
          frame.height = 180;
          frame.displayWidth = 320;
          frame.displayHeight = 180;
          frame.close = () => {};
          this._output(frame);
        }
        close() {
          this.state = 'closed';
        }
      }
      window.VideoDecoder = MockVideoDecoder;
      window.EncodedVideoChunk = class MockEncodedVideoChunk {
        constructor(init) { Object.assign(this, init); }
      };
    });

    await page.getByTestId('live-start').click();

    // Must seamlessly retry with mode=raw and activate <canvas> without falling back to MJPEG.
    const canvas = page.locator('#cd-live-canvas');
    await expect(canvas).toBeVisible();
    await expect(page.locator('#cd-live-video')).toBeHidden();
    await expect(page.locator('#cd-live')).toBeHidden();
    expect(mjpegRequests).toBe(0);

    await expect.poll(() => wsUrls.length).toBe(2);
    expect(wsUrls[0]).toContain('mode=fmp4');
    expect(wsUrls[1]).toContain('mode=raw');

    const telemetry = page.locator('#cd-live-telemetry');
    await expect(telemetry).toBeVisible();
    await expect(telemetry).toHaveText('H.265 · 20fps · TPS 555 · WC');
    await assertNoHorizontalOverflow(page);

    await page.getByTestId('live-stop').click();
    await expect(canvas).toBeHidden();
    await expect(page.locator('#cd-live-toolbar')).toBeHidden();
    expect(pageErrors).toEqual([]);
  });

  test('MSE fmp4 -> WebCodecs raw fallback stops after one raw retry and degrades to MJPEG when WebCodecs also fails', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    const wsUrls = [];
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      const url = ws.url();
      wsUrls.push(url);
      const mode = new URL(url).searchParams.get('mode');
      if (mode === 'fmp4') {
        ws.send(JSON.stringify({ type: 'meta', codec: 'H.265', codecString: 'hvc1.1.6.L93.B0', fps: 20, stream: 1, transport: 'dvrip' }));
        ws.send(tagFrame(0x01, FMP4_INIT));
        return;
      }
      if (mode === 'raw') {
        ws.send(JSON.stringify({ type: 'meta', codec: 'H.265', fps: 20, stream: 1, transport: 'dvrip' }));
        ws.send(tagFrame(0x10, Buffer.from(JSON.stringify({ videoCodec: 'hev1.1.6.L93.B0', width: 320, height: 180 }))));
      }
    });

    await openApp(page, { hash: 'cameras/cam/cam-1/osd' });

    await page.evaluate(() => {
      if (window.MediaSource) window.MediaSource.isTypeSupported = () => false;
      if (window.ManagedMediaSource) window.ManagedMediaSource.isTypeSupported = () => false;
      window.VideoDecoder = class UnsupportedMockVideoDecoder {
        static async isConfigSupported() { return { supported: false }; }
      };
      window.EncodedVideoChunk = class MockEncodedVideoChunk {
        constructor(init) { Object.assign(this, init); }
      };
    });

    await page.getByTestId('live-start').click();

    // After fmp4 -> raw both fail, cam-1 (Dahua) degrades cleanly to Tier-3 MJPEG without looping.
    const img = page.locator('#cd-live');
    await expect(img).toBeVisible();
    await expect(img).toHaveAttribute('src', /\/api\/live\?/);
    await expect(page.locator('#cd-live-canvas')).toBeHidden();
    await expect(page.locator('#cd-live-video')).toBeHidden();
    expect(wsUrls.length).toBe(2);
    expect(wsUrls[0]).toContain('mode=fmp4');
    expect(wsUrls[1]).toContain('mode=raw');

    await page.getByTestId('live-stop').click();
    expect(pageErrors).toEqual([]);
  });

  test('all 10 vendors unlock live-start in camera detail', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    const allTen = [
      { id: 'v10-dh', name: 'V10 Dahua', host: '192.168.1.10', port: 37777, vendor: 'dahua', username: 'admin', password: 'x' },
      { id: 'v10-hik', name: 'V10 Hik', host: '192.168.1.11', port: 8000, vendor: 'hikvision', username: 'admin', password: 'x' },
      { id: 'v10-td', name: 'V10 Tiandy', host: '192.168.1.12', port: 80, vendor: 'tiandy', username: 'admin', password: 'x' },
      { id: 'v10-rs', name: 'V10 Raysharp', host: '192.168.1.13', port: 80, vendor: 'raysharp', username: 'admin', password: 'x' },
      { id: 'v10-xm', name: 'V10 Xiongmai', host: '192.168.1.14', port: 34567, vendor: 'xiongmai', username: 'admin', password: 'x' },
      { id: 'v10-tvt', name: 'V10 TVT', host: '192.168.1.15', port: 80, vendor: 'tvt', username: 'admin', password: 'x' },
      { id: 'v10-st', name: 'V10 Seetong', host: '192.168.1.16', port: 8091, vendor: 'seetong', username: 'admin', password: 'x' },
      { id: 'v10-uv', name: 'V10 Uniview', host: '192.168.1.17', port: 80, vendor: 'uniview', username: 'admin', password: 'x' },
      { id: 'v10-tp', name: 'V10 TPLink', host: '192.168.1.18', port: 443, vendor: 'tplink', username: 'admin', password: 'x' },
      { id: 'v10-onv', name: 'V10 ONVIF', host: '192.168.1.19', port: 80, vendor: 'onvif', username: 'admin', password: 'x' },
    ];

    await openApp(page, {
      hash: 'cameras/list',
      overrides: { '/api/cameras': allTen },
    });

    for (const c of allTen) {
      await page.evaluate(id => { location.hash = `#cameras/cam/${encodeURIComponent(id)}/osd`; }, c.id);
      await expect(page.locator('#detail-name')).toHaveText(c.name);
      await expect(page.getByTestId('live-start')).toBeEnabled();
    }
    expect(pageErrors).toEqual([]);
  });

  test('MSE stability: inspects fMP4 keyframes, suppresses duplicate 0x01 init, protects 8s GOP from trim eviction, and avoids mid-GOP hard-seeks', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    function withTfdtSec(baseBuf, sec) {
      const out = Buffer.from(baseBuf);
      out.writeBigUInt64BE(BigInt(Math.round(sec * 90000)), 60);
      return out;
    }

    let serverWs = null;
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      serverWs = ws;
      ws.send(JSON.stringify({
        type: 'meta',
        codec: 'H.265',
        codecString: 'hvc1.1.6.L150.0',
        width: 2304,
        height: 1296,
        fps: 25,
        stream: 0,
        channel: 0,
        transport: 'tiandy-3001',
      }));
      ws.send(tagFrame(0x01, FMP4_INIT));
      ws.send(tagFrame(0x02, withTfdtSec(FMP4_KEY, 0)));
      ws.send(tagFrame(0x02, withTfdtSec(FMP4_KEY, 8)));
      ws.send(tagFrame(0x02, withTfdtSec(FMP4_KEY, 16)));
    });

    await openApp(page, { hash: 'cameras/cam/cam-1/osd' });

    // 1. Verify inspectFmp4Chunk parses keyframe/delta flags and 90kHz tfdt accurately.
    const inspected = await page.evaluate(async ([keyB64, pB64]) => {
      const { inspectFmp4Chunk } = await import('/js/components/live-player.js');
      const toU8 = b64 => Uint8Array.from(atob(b64), c => c.charCodeAt(0));
      return {
        key: inspectFmp4Chunk(toU8(keyB64)),
        delta: inspectFmp4Chunk(toU8(pB64)),
      };
    }, [FMP4_KEY.toString('base64'), FMP4_P.toString('base64')]);
    expect(inspected.key).toEqual({ isVideo: true, isKey: true, ptsSec: 0 });
    expect(inspected.delta.isVideo).toBe(true);
    expect(inspected.delta.isKey).toBe(false);
    expect(inspected.delta.ptsSec).toBeCloseTo(0.04, 4);

    // 2. Instrument MediaSource/SourceBuffer + <video> buffered/currentTime to test
    //    duplicate init suppression, 8s GOP trim protection, and gentle playbackRate catchup.
    await page.evaluate(() => {
      window.__mseLog = { msCreated: 0, appends: 0, removes: [], seeks: [] };
      const v = document.getElementById('cd-live-video');
      window.__mockState = { cur: 3.5, ranges: [[0, 6.0]] };
      Object.defineProperty(v, 'buffered', {
        configurable: true,
        get() {
          const r = window.__mockState.ranges;
          return { length: r.length, start: i => r[i][0], end: i => r[i][1] };
        },
      });
      Object.defineProperty(v, 'currentTime', {
        configurable: true,
        get() { return window.__mockState.cur; },
        set(val) { window.__mseLog.seeks.push(val); window.__mockState.cur = val; },
      });
      v.play = () => Promise.resolve();

      class MockSourceBuffer extends EventTarget {
        constructor() { super(); this.updating = false; }
        appendBuffer() {
          window.__mseLog.appends++;
          this.updating = true;
          queueMicrotask(() => {
            this.updating = false;
            this.dispatchEvent(new Event('updateend'));
          });
        }
        remove(start, end) {
          window.__mseLog.removes.push([start, end]);
          if (window.__mockState.ranges.length) {
            window.__mockState.ranges[0][0] = Math.max(window.__mockState.ranges[0][0], end);
          }
          this.updating = true;
          queueMicrotask(() => {
            this.updating = false;
            this.dispatchEvent(new Event('updateend'));
          });
        }
      }
      class MockMediaSource extends EventTarget {
        constructor() {
          super();
          this.readyState = 'closed';
          window.__mseLog.msCreated++;
          queueMicrotask(() => {
            this.readyState = 'open';
            this.dispatchEvent(new Event('sourceopen'));
          });
        }
        static isTypeSupported() { return true; }
        addSourceBuffer() { return new MockSourceBuffer(); }
        endOfStream() { this.readyState = 'ended'; }
      }
      window.MediaSource = MockMediaSource;
      window.ManagedMediaSource = undefined;
      URL.createObjectURL = () => 'blob:mock-ms';
      URL.revokeObjectURL = () => {};
      Object.defineProperty(v, 'src', { configurable: true, get: () => '', set: () => {} });
    });

    await page.getByTestId('live-start').click();
    await expect(page.locator('#cd-live-video')).toBeVisible();
    await expect.poll(() => page.evaluate(() => window.__mseLog.appends)).toBe(4); // 1 init + 3 keys

    // At lag=2.5s (cur=3.5, end=6.0) inside an 8s GOP: must speed up playbackRate smoothly (1.2),
    // NEVER hard-seek into mid-GOP P-frames!
    const lagCheck = await page.evaluate(() => ({
      seeks: window.__mseLog.seeks.slice(),
      rate: document.getElementById('cd-live-video').playbackRate,
    }));
    expect(lagCheck.seeks).toEqual([]);
    expect(lagCheck.rate).toBe(1.2);

    // Duplicate identical 0x01 init mid-stream must be suppressed (0 new MediaSources, 0 extra appends).
    serverWs.send(tagFrame(0x01, FMP4_INIT));
    await page.waitForTimeout(100);
    const dupCheck = await page.evaluate(() => ({
      msCreated: window.__mseLog.msCreated,
      appends: window.__mseLog.appends,
    }));
    expect(dupCheck.msCreated).toBe(1);
    expect(dupCheck.appends).toBe(4);

    // Simulate 8s GOP trim at cur=24.5 with buf=[0, 25.0] and active GOP keyframe at 16.0s:
    // sb.remove MUST NOT evict the active keyframe at 16.0s (cut must be < 16.0, keeping >=12s).
    await page.evaluate(() => {
      window.__mockState.ranges = [[0, 25.0]];
      window.__mockState.cur = 24.5;
    });
    serverWs.send(tagFrame(0x02, withTfdtSec(FMP4_P, 24.8)));
    await expect.poll(() => page.evaluate(() => window.__mseLog.removes.length)).toBeGreaterThanOrEqual(1);
    const removes = await page.evaluate(() => window.__mseLog.removes);
    expect(removes[0][0]).toBe(0);
    expect(removes[0][1]).toBeLessThan(12.6); // strictly <= cur - 12 and strictly before 16.0s active IDR!

    await page.getByTestId('live-stop').click();
    expect(pageErrors).toEqual([]);
  });

  test('post-active MSE <video> decode error recovers in-place with keyframe request, and persistent startup decode error exits cleanly without black screen', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    const clientCmds = [];
    let serverWs = null;
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      serverWs = ws;
      ws.send(JSON.stringify({
        type: 'meta',
        codec: 'H.265',
        codecString: 'hvc1.1.6.L150.0',
        width: 640,
        height: 360,
        fps: 20,
        stream: 1,
        channel: 0,
        transport: 'seetong-tps-555',
      }));
      ws.send(tagFrame(0x01, FMP4_INIT));
      ws.send(tagFrame(0x02, FMP4_KEY));
      ws.onMessage(msg => {
        if (typeof msg === 'string') clientCmds.push(JSON.parse(msg));
      });
    });

    // Use Seetong (WS-only, non-MJPEG) to verify both mid-stream recovery and clean startup failure exit.
    await openApp(page, {
      hash: 'cameras/cam/st-recover/osd',
      overrides: {
        '/api/cameras': [
          { id: 'st-recover', name: 'Seetong Cam', host: '192.168.1.151', port: 80, vendor: 'seetong', username: 'admin', password: 'x' },
        ],
      },
    });

    await page.evaluate(() => {
      window.__msCount = 0;
      window.__appendedPayloads = [];
      const v = document.getElementById('cd-live-video');
      v.play = () => Promise.resolve();
      // Disable WebCodecs to mirror plain http:// browser environment.
      window.VideoDecoder = undefined;
      class MockSourceBuffer extends EventTarget {
        constructor() { super(); this.updating = false; }
        appendBuffer(buf) {
          window.__appendedPayloads.push(buf.byteLength);
          this.updating = true;
          queueMicrotask(() => {
            this.updating = false;
            this.dispatchEvent(new Event('updateend'));
          });
        }
      }
      class MockMediaSource extends EventTarget {
        constructor() {
          super();
          this.readyState = 'closed';
          window.__msCount++;
          queueMicrotask(() => {
            this.readyState = 'open';
            this.dispatchEvent(new Event('sourceopen'));
          });
        }
        static isTypeSupported() { return true; }
        addSourceBuffer() { return new MockSourceBuffer(); }
        endOfStream() { this.readyState = 'ended'; }
      }
      window.MediaSource = MockMediaSource;
      window.ManagedMediaSource = undefined;
      URL.createObjectURL = () => 'blob:mock-ms';
      URL.revokeObjectURL = () => {};
      Object.defineProperty(v, 'src', { configurable: true, get: () => '', set: () => {} });
    });

    await page.getByTestId('live-start').click();
    const video = page.locator('#cd-live-video');
    await expect(video).toBeVisible();
    await expect.poll(() => page.evaluate(() => window.__appendedPayloads.length)).toBe(2); // init + key

    // 1. Mark playback healthy (loadeddata), then fire mid-stream <video> 'error':
    //    must rebuild MediaSource in-place, request keyframe, drop orphan P-frame, and accept next IDR!
    await video.evaluate(v => {
      Object.defineProperty(v, 'readyState', { configurable: true, get: () => 4 });
      v.dispatchEvent(new Event('playing'));
      v.dispatchEvent(new Event('error'));
    });

    await expect.poll(() => page.evaluate(() => window.__msCount)).toBe(2);
    await expect.poll(() => clientCmds.filter(c => c.cmd === 'keyframe').length).toBeGreaterThanOrEqual(1);
    const countAfterReset = await page.evaluate(() => window.__appendedPayloads.length);

    // Send orphan P-frame before keyframe: MUST be dropped while mseNeedKey=true!
    serverWs.send(tagFrame(0x02, FMP4_P));
    await page.waitForTimeout(80);
    expect(await page.evaluate(() => window.__appendedPayloads.length)).toBe(countAfterReset);

    // Send fresh IDR keyframe: MUST be appended and keep video visible!
    serverWs.send(tagFrame(0x02, FMP4_KEY));
    await expect.poll(() => page.evaluate(() => window.__appendedPayloads.length)).toBe(countAfterReset + 1);
    await expect(video).toBeVisible();

    await page.getByTestId('live-stop').click();

    // 2. Persistent Frame-1 decode error on http:// (no WebCodecs, before any frame decodes):
    //    must NOT hang on a pitch-black visible <video>; must exit cleanly with Vietnamese status!
    await page.evaluate(() => {
      const v = document.getElementById('cd-live-video');
      Object.defineProperty(v, 'readyState', { configurable: true, get: () => 0 });
    });
    await page.getByTestId('live-start').click();
    await expect(video).toBeVisible();
    await expect.poll(() => page.evaluate(() => window.__msCount)).toBe(3);

    // First decode error triggers 1 MSE rebuild; second immediate decode error exits cleanly.
    await video.evaluate(v => v.dispatchEvent(new Event('error')));
    await expect.poll(() => page.evaluate(() => window.__msCount)).toBe(4);
    await video.evaluate(v => v.dispatchEvent(new Event('error')));

    await expect(video).toBeHidden();
    await expect(page.getByTestId('live-start')).toBeVisible();
    await expect(page.locator('#cd-live-status')).toContainText('giải mã');
    expect(pageErrors).toEqual([]);
  });

  test('WebCodecs mode=raw enforces decodeQueueSize backpressure and auto-recovers on mid-stream VideoDecoder error', async ({ page }) => {
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    const clientCmds = [];
    let serverWs = null;
    await page.routeWebSocket(/\/api\/live\/ws/, ws => {
      const mode = new URL(ws.url()).searchParams.get('mode');
      if (mode === 'fmp4') {
        ws.send(JSON.stringify({
          type: 'meta',
          codec: 'H.265',
          codecString: 'hvc1.1.6.L150.0',
          fps: 25,
          stream: 1,
          channel: 0,
          transport: 'tiandy-3001',
        }));
        ws.send(tagFrame(0x01, FMP4_INIT));
        return;
      }
      serverWs = ws;
      ws.send(JSON.stringify({
        type: 'meta',
        codec: 'H.265',
        fps: 25,
        stream: 1,
        channel: 0,
        transport: 'tiandy-3001',
      }));
      ws.send(tagFrame(0x10, Buffer.from(JSON.stringify({
        videoCodec: 'hvc1.1.6.L150.0',
        width: 640,
        height: 360,
      }))));
      ws.send(rawFrame(0x11, Buffer.from([0x00, 0x00, 0x00, 0x01, 0x26, 0x01])));
      ws.onMessage(msg => {
        if (typeof msg === 'string') clientCmds.push(JSON.parse(msg));
      });
    });

    await openApp(page, { hash: 'cameras/cam/cam-1/osd' });

    await page.evaluate(() => {
      if (window.MediaSource) window.MediaSource.isTypeSupported = () => false;
      if (window.ManagedMediaSource) window.ManagedMediaSource.isTypeSupported = () => false;
      window.__wcLog = { instances: [], decodedTypes: [] };
      class MockVideoDecoder {
        constructor({ output, error }) {
          this._output = output;
          this._error = error;
          this.state = 'unconfigured';
          this.decodeQueueSize = 0;
          window.__wcLog.instances.push(this);
        }
        static async isConfigSupported() { return { supported: true }; }
        configure() { this.state = 'configured'; }
        decode(chunk) {
          window.__wcLog.decodedTypes.push(chunk.type);
          const frame = document.createElement('canvas');
          frame.width = 640; frame.height = 360;
          frame.displayWidth = 640; frame.displayHeight = 360;
          frame.close = () => {};
          this._output(frame);
        }
        close() { this.state = 'closed'; }
      }
      window.VideoDecoder = MockVideoDecoder;
      window.EncodedVideoChunk = class MockEncodedVideoChunk {
        constructor(init) { Object.assign(this, init); }
      };
    });

    await page.getByTestId('live-start').click();
    const canvas = page.locator('#cd-live-canvas');
    await expect(canvas).toBeVisible();
    await expect.poll(() => page.evaluate(() => window.__wcLog.decodedTypes.length)).toBe(1);

    // 1. Backpressure: decodeQueueSize > 8 must drop delta frame and request keyframe.
    await page.evaluate(() => { window.__wcLog.instances[0].decodeQueueSize = 12; });
    serverWs.send(rawFrame(0x12, Buffer.from([0x00, 0x00, 0x00, 0x01, 0x02, 0x01])));
    await page.waitForTimeout(80);
    expect(await page.evaluate(() => window.__wcLog.decodedTypes)).toEqual(['key']);
    expect(clientCmds.some(c => c.cmd === 'keyframe')).toBe(true);

    // 2. Mid-stream VideoDecoder error must reconfigure cleanly and resume on next keyframe!
    await page.evaluate(() => {
      const dec = window.__wcLog.instances[0];
      dec.state = 'closed';
      dec._error(new Error('simulated decode error'));
    });
    await expect.poll(() => page.evaluate(() => window.__wcLog.instances.length)).toBe(2);
    serverWs.send(rawFrame(0x11, Buffer.from([0x00, 0x00, 0x00, 0x01, 0x26, 0x01])));
    await expect.poll(() => page.evaluate(() => window.__wcLog.decodedTypes.length)).toBe(2);
    await expect(canvas).toBeVisible();

    await page.getByTestId('live-stop').click();
    expect(pageErrors).toEqual([]);
  });
});
