const { test, expect } = require('@playwright/test');
const { openApp, assertNoHorizontalOverflow } = require('./fixtures');

/**
 * Collects uncaught pageerrors, console errors (excluding missing static
 * favicon/logo 404 noise), and failed /api/* HTTP responses (>= 400).
 */
function attachErrorTrackers(page) {
  const errors = [];
  page.on('pageerror', err => errors.push(`pageerror: ${err}`));
  page.on('console', msg => {
    if (msg.type() !== 'error') return;
    const txt = msg.text();
    if (/Failed to load resource/.test(txt) && !/\/api\//.test(txt)) return;
    errors.push(`console.error: ${txt}`);
  });
  page.on('response', res => {
    const url = res.url();
    if (/\/api\//.test(url) && res.status() >= 400) {
      errors.push(`api ${res.status()}: ${url}`);
    }
  });
  return errors;
}

/**
 * Builds stateful mocks mirroring internal/server/api_mqtt.go + /api/events/*.
 */
function createMqttState() {
  const state = {
    profilesGetCalls: 0,
    configPosts: [],
    profileUpserts: [],
    profileDeletes: [],
    testPosts: [],
    previewPosts: [],
    reconnectPosts: [],
    flushPosts: [],
    recentCalls: [],
    mqttConfig: {
      enabled: true,
      site: 'xuong_a',
      spool_dir: '/var/lib/kspcam/mqtt-spool',
      profiles: [
        {
          id: 'inut_620_wss',
          name: 'iNut Go Industrial 6.20 WSS',
          enabled: true,
          preset: 'inut_industrial',
          broker_url: 'wss://qthang6-20-red2023.a.inut.vn/mqtt',
          auth_mode: 'client_id_prefix',
          client_id_prefix: '',
          client_id_prefix_set: true,
          client_id: '',
          username: '',
          password: '',
          password_set: true,
          station_name: 'station_620',
          api_secret: '',
          api_secret_set: true,
          tls_insecure_skip_verify: false,
          tls_ca_file: '',
          use_proxy: 'never',
          keepalive_sec: 25,
          ping_timeout_sec: 8,
          write_timeout_sec: 5,
          connect_timeout_sec: 5,
          qos: 1,
          retain: false,
          lwt_enabled: true,
          status_topic: 'inut/cam/xuong_a/box01/status',
          heartbeat_interval_sec: 60,
          topic_prefix: 'inut/cam',
          topic_template: '{prefix}/{site}/{box_id}/{device_id}/{canonical_type}',
          payload_preset: 'industrial_flat',
          custom_template: '',
          emit_scalar_state: true,
          snapshot_policy: 'url_only',
          public_base_url: 'https://box01.example.vn',
          max_snapshot_kb: 32,
          ram_queue_size: 128,
          spool_enabled: true,
          spool_max_kb: 2048,
          spool_ttl_sec: 900,
          drain_rate_per_sec: 10,
          publish_inventory: true,
          routes: [
            {
              name: 'AI WAN Filter',
              enabled: true,
              event_types: ['human', 'vehicle', 'intrusion'],
              states: ['start', 'end'],
              vendors: ['dahua', 'hikvision'],
              device_ids: ['cam-*'],
              tags: ['cong_chinh'],
              channels: [1],
              cooldown_sec: 5,
              max_per_min: 30,
              topic_override: '',
              payload_preset_override: '',
            },
          ],
          commands: {
            enabled: true,
            topic_prefix: 'inut/cam/xuong_a/box01/cmd',
            allowed_actions: ['status', 'poll_now', 'snapshot'],
            hmac_secret: '',
            hmac_secret_set: true,
            max_age_sec: 60,
          },
          hmac_secret_set: true,
          status: {
            id: 'inut_620_wss',
            name: 'iNut Go Industrial 6.20 WSS',
            enabled: true,
            state: 'connected',
            connected: true,
            connected_since: '2026-12-08T01:00:00Z',
            rtt_ms: 42,
            sent_total: 128,
            failed_total: 1,
            dropped_total: 0,
            queued_ram: 2,
            queued_disk: 4,
            reconnects: 1,
            last_pub_at: '2026-12-08T02:55:00Z',
            last_pub_topic: 'inut/cam/xuong_a/box01/cam-1/human',
            last_error: '',
            commands_executed: 3,
          },
        },
        {
          id: 'local_redbida',
          name: 'Local RedBida / FUXA',
          enabled: true,
          preset: 'local_redbida',
          broker_url: 'tcp://127.0.0.1:12369',
          auth_mode: 'none',
          client_id_prefix: '',
          client_id_prefix_set: false,
          client_id: '',
          username: '',
          password: '',
          password_set: false,
          station_name: '',
          api_secret: '',
          api_secret_set: false,
          tls_insecure_skip_verify: false,
          tls_ca_file: '',
          use_proxy: 'never',
          keepalive_sec: 25,
          ping_timeout_sec: 8,
          write_timeout_sec: 5,
          connect_timeout_sec: 5,
          qos: 0,
          retain: false,
          lwt_enabled: false,
          status_topic: '',
          heartbeat_interval_sec: 60,
          topic_prefix: 'kspcam/events',
          topic_template: '{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}',
          payload_preset: 'kspcam_v2',
          custom_template: '',
          emit_scalar_state: false,
          snapshot_policy: 'url_only',
          public_base_url: '',
          max_snapshot_kb: 32,
          ram_queue_size: 128,
          spool_enabled: false,
          spool_max_kb: 2048,
          spool_ttl_sec: 900,
          drain_rate_per_sec: 10,
          publish_inventory: false,
          routes: [],
          commands: {
            enabled: false,
            topic_prefix: '',
            allowed_actions: [],
            hmac_secret: '',
            hmac_secret_set: false,
            max_age_sec: 60,
          },
          hmac_secret_set: false,
          status: {
            id: 'local_redbida',
            name: 'Local RedBida / FUXA',
            enabled: true,
            state: 'disconnected',
            connected: false,
            rtt_ms: 0,
            sent_total: 12,
            failed_total: 2,
            dropped_total: 0,
            queued_ram: 0,
            queued_disk: 0,
            reconnects: 4,
            last_pub_topic: 'kspcam/events/box01/cam-1/ch1/motion',
            last_error: 'dial tcp 127.0.0.1:12369: connect: connection refused',
          },
        },
      ],
    },
    recentByProfile: {
      inut_620_wss: [
        {
          ts: '2026-12-08T02:55:00Z',
          topic: 'inut/cam/xuong_a/box01/cam-1/human',
          bytes: 248,
          qos: 1,
          retain: false,
          latency_ms: 38,
          ok: true,
          payload: JSON.stringify({
            box: 'box01',
            site: 'xuong_a',
            camera: 'Cổng chính',
            device_id: 'cam-1',
            type: 'human',
            state: 'start',
            value: 1,
            alarm: true,
          }),
        },
        {
          ts: '2026-12-08T02:55:01Z',
          topic: 'inut/cam/xuong_a/box01/cam-1/human/state',
          bytes: 1,
          qos: 1,
          retain: true,
          latency_ms: 19,
          ok: true,
          payload: '1',
        },
      ],
      local_redbida: [
        {
          ts: '2026-12-08T02:50:10Z',
          topic: 'kspcam/events/box01/cam-2/ch1/line_cross',
          bytes: 312,
          qos: 0,
          retain: false,
          latency_ms: 0,
          ok: false,
          error: 'broker offline',
          payload: JSON.stringify({ device_id: 'cam-2', event_type: 'line_cross', state: 'start' }),
        },
      ],
    },
  };

  const eventsStatus = {
    enabled: true,
    running: true,
    box_id: 'box01',
    poll_interval_seconds: 2,
    cooldown_seconds: 5,
    capture_snapshots: true,
    max_snapshot_cache: 20,
    snapshot_cache_count: 2,
    snapshot_cache_bytes: 262144,
    mqtt_enabled: true,
    mqtt_connected: true,
    mqtt_profiles_connected: 1,
    mqtt_profiles_total: 2,
    mqtt_broker: '127.0.0.1:12369',
    mqtt_topic_prefix: 'kspcam/events',
    mqtt_published: 140,
    hub_push_enabled: false,
    hub_pushed: 0,
    telegram_enabled: false,
    telegram_sent: 0,
    webhook_enabled: false,
    webhook_sent: 0,
    total_events: 15,
    retained_count: 1,
    last_event_at: '2026-12-08T02:55:00Z',
    collectors: [
      {
        device_id: 'cam-1',
        device_name: 'Cổng chính',
        host: '192.168.1.10',
        vendor: 'dahua',
        mode: 'native_stream',
        connected: true,
        events_total: 14,
        last_event_at: '2026-12-08T02:55:00Z',
      },
      {
        device_id: 'cam-2',
        device_name: 'Kho hàng',
        host: '192.168.1.11',
        vendor: 'hikvision',
        mode: 'auth_error',
        connected: false,
        events_total: 0,
        last_error: 'HTTP 401 Unauthorized — camera account lockout protection active',
      },
    ],
  };

  const overrides = {
    '/api/events/status': eventsStatus,
    '/api/events/list': {
      events: [
        {
          id: 'ev-mqtt-1',
          device_id: 'cam-1',
          device_name: 'Cổng chính',
          vendor: 'dahua',
          channel: 1,
          event_type: 'human',
          state: 'start',
          source: 'native_stream',
          summary: 'Người đi qua cổng chính',
          has_snapshot: false,
          timestamp: '2026-12-08T02:55:00Z',
        },
      ],
      status: eventsStatus,
    },
    '/api/events/stream': ': keepalive\n\n',
    '/api/mqtt/profiles': (route, url) => {
      const method = route.request().method();
      if (method === 'GET') {
        state.profilesGetCalls += 1;
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify(state.mqttConfig),
        });
      }
      if (method === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        state.profileUpserts.push(body);
        const p = body.profile || body;
        const idx = state.mqttConfig.profiles.findIndex(x => x.id === p.id);
        const prev = idx >= 0 ? state.mqttConfig.profiles[idx] : null;
        const merged = {
          ...(prev || {}),
          ...p,
          // Mirror backend secret masking: plaintext cleared, *_set preserved or set when non-empty.
          password: '',
          client_id_prefix: '',
          api_secret: '',
          password_set: !!(p.password || prev?.password_set),
          client_id_prefix_set: !!(p.client_id_prefix || prev?.client_id_prefix_set),
          api_secret_set: !!(p.api_secret || prev?.api_secret_set),
          hmac_secret_set: !!(p.commands?.hmac_secret || prev?.hmac_secret_set),
          commands: {
            ...(p.commands || {}),
            hmac_secret: '',
            hmac_secret_set: !!(p.commands?.hmac_secret || prev?.hmac_secret_set),
          },
          status: prev?.status
            ? { ...prev.status, enabled: !!p.enabled, connected: !!p.enabled && prev.status.connected, state: p.enabled ? prev.status.state : 'disabled' }
            : {
                id: p.id,
                name: p.name,
                enabled: !!p.enabled,
                state: p.enabled ? 'connected' : 'disabled',
                connected: !!p.enabled,
                rtt_ms: p.enabled ? 24 : 0,
                sent_total: 0,
                failed_total: 0,
                dropped_total: 0,
                queued_ram: 0,
                queued_disk: 0,
                reconnects: 0,
              },
        };
        if (idx >= 0) state.mqttConfig.profiles[idx] = merged;
        else state.mqttConfig.profiles.push(merged);
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, profile: merged, status: merged.status }),
        });
      }
      if (method === 'DELETE') {
        const id = url.searchParams.get('id') || '';
        state.profileDeletes.push(id);
        state.mqttConfig.profiles = state.mqttConfig.profiles.filter(x => x.id !== id);
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true }),
        });
      }
      return route.fulfill({ status: 405, contentType: 'application/json', body: '{"error":"method not allowed"}' });
    },
    '/api/mqtt/config': route => {
      const body = JSON.parse(route.request().postData() || '{}');
      state.configPosts.push(body);
      state.mqttConfig.enabled = !!body.enabled;
      state.mqttConfig.site = body.site ?? state.mqttConfig.site;
      state.mqttConfig.spool_dir = body.spool_dir || state.mqttConfig.spool_dir;
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          ok: true,
          enabled: state.mqttConfig.enabled,
          site: state.mqttConfig.site,
          spool_dir: state.mqttConfig.spool_dir,
        }),
      });
    },
    '/api/mqtt/test': route => {
      const body = JSON.parse(route.request().postData() || '{}');
      state.testPosts.push(body);
      if (body.profile_id === 'local_redbida' && !body.profile) {
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            ok: false,
            error: 'dial tcp 127.0.0.1:12369: connect: connection refused',
          }),
        });
      }
      const p = body.profile || state.mqttConfig.profiles.find(x => x.id === body.profile_id) || {};
      const prefix = p.topic_prefix || 'inut/cam';
      const resolvedTopic = `${prefix}/${state.mqttConfig.site || 'site'}/box01/cam-1/human`;
      const payloadObj = {
        box: 'box01',
        site: state.mqttConfig.site || 'site',
        device_id: 'cam-1',
        type: 'human',
        state: 'start',
        value: 1,
        alarm: true,
      };
      const payloadStr = JSON.stringify(payloadObj);
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          ok: true,
          connect_ms: 46,
          publish_ms: 14,
          resolved_client_id_masked: 'pre***_kspcam_box01_t9a1f',
          resolved_topic: resolvedTopic,
          scalar_topic: p.emit_scalar_state ? `${resolvedTopic}/state` : '',
          payload_preview: payloadStr,
          payload_bytes: payloadStr.length,
        }),
      });
    },
    '/api/mqtt/preview': route => {
      const body = JSON.parse(route.request().postData() || '{}');
      state.previewPosts.push(body);
      const p = body.profile || {};
      const ev = body.sample_event || { event_type: 'human', state: 'start' };

      // Simulate unmatched route when a route explicitly restricts event_types and excludes sample_event.
      const enabledRoutes = (p.routes || []).filter(r => r.enabled !== false);
      if (
        enabledRoutes.length > 0 &&
        !enabledRoutes.some(r => !r.event_types?.length || r.event_types.includes(ev.event_type))
      ) {
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ matched: false, payload_bytes: 0 }),
        });
      }

      const prefix = p.topic_prefix || 'inut/cam';
      const site = state.mqttConfig.site || 'default';
      const topic = (p.topic_template || '{prefix}/{site}/{box_id}/{device_id}/{canonical_type}')
        .replace('{prefix}', prefix)
        .replace('{site}', site)
        .replace('{box_id}', 'box01')
        .replace('{device_id}', ev.device_id || 'cam_cong_01')
        .replace('{channel}', String(ev.channel || 1))
        .replace('{canonical_type}', ev.event_type || 'human')
        .replace('{event_type}', ev.event_type || 'human')
        .replace('{state}', ev.state || 'start');

      const largeSnap = p.snapshot_policy === 'thumbnail_b64';
      const payloadObj = {
        box: 'box01',
        site,
        device_id: ev.device_id || 'cam_cong_01',
        type: ev.event_type || 'human',
        state: ev.state || 'start',
        value: ev.state === 'end' ? 0 : 1,
        alarm: ev.state !== 'end',
      };
      const payloadStr = JSON.stringify(payloadObj);
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          matched: true,
          rule_name: enabledRoutes[0]?.name || '',
          topic,
          scalar_topic: p.emit_scalar_state ? `${topic}/state` : '',
          payload: payloadStr,
          payload_bytes: largeSnap ? 4096 : payloadStr.length,
          warning: largeSnap ? 'Gói tin > 2 KB (thumbnail_b64) — cảnh báo băng thông WAN/FRPC' : '',
        }),
      });
    },
    '/api/mqtt/profiles/reconnect': route => {
      const body = JSON.parse(route.request().postData() || '{}');
      state.reconnectPosts.push(body);
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
    },
    '/api/mqtt/profiles/flush-spool': route => {
      const body = JSON.parse(route.request().postData() || '{}');
      state.flushPosts.push(body);
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
    },
    '/api/mqtt/recent': (route, url) => {
      const pid = url.searchParams.get('profile_id') || '';
      const limit = url.searchParams.get('limit') || '30';
      state.recentCalls.push({ profile_id: pid, limit });
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ messages: state.recentByProfile[pid] || [] }),
      });
    },
  };

  return { state, overrides };
}

/* ========================================================================== *
 * 1. #events 3 Sub-Tabs, Lazy MQTT Mount, auth_error Lockout Badge & #system *
 * ========================================================================== */

test('#events 3 sub-tabs, auth_error lockout badge, lazy MQTT mount, and #system MQTT Relay pill jump', async ({ page }) => {
  const errors = attachErrorTrackers(page);
  const { state, overrides } = createMqttState();

  await openApp(page, { hash: 'events', overrides });
  await expect(page.getByTestId('view-events')).toBeVisible();
  await expect(page.getByTestId('ev-subtabs')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // All 3 segmented sub-tabs exist with live 1/2 pill.
  await expect(page.getByTestId('ev-tab-live')).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByTestId('ev-tab-mqtt')).toHaveAttribute('aria-selected', 'false');
  await expect(page.getByTestId('ev-tab-sinks')).toHaveAttribute('aria-selected', 'false');
  await expect(page.getByTestId('ev-tab-mqtt-pill')).toHaveText('1/2');

  // Lazy mount invariant: /api/mqtt/profiles MUST NOT be called while on default live tab.
  expect(state.profilesGetCalls).toBe(0);
  await expect(page.getByTestId('ev-mqtt-panel')).toBeHidden();

  // Collectors Health displays auth_error lockout protection badge & summary pill.
  const colSection = page.getByTestId('ev-collectors-section');
  await expect(colSection).toBeVisible();
  await expect(colSection).toContainText('1 sai mật khẩu');
  const authBadge = page.getByTestId('ev-collector-auth-error');
  await expect(authBadge).toBeVisible();
  await expect(authBadge).toContainText('Sai mật khẩu (đã dừng)');
  await expect(authBadge).toHaveAttribute('title', /0 lần thử lại/);
  await expect(page.getByTestId('ev-collectors-table')).toContainText('Đã dừng (Khóa bảo vệ)');

  // Switch to Sinks sub-tab: hides live feed & collectors, keeps EventBus/Telegram/Webhook config visible.
  await page.getByTestId('ev-tab-sinks').click();
  await expect(page.getByTestId('ev-tab-sinks')).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByTestId('ev-feed-section')).toBeHidden();
  await expect(page.getByTestId('ev-config-section')).toBeVisible();
  await expect(page.getByTestId('ev-mqtt-panel')).toBeHidden();
  expect(state.profilesGetCalls).toBe(0);
  await assertNoHorizontalOverflow(page);

  // Switch to Trạm MQTT (Relay) sub-tab: lazily fetches /api/mqtt/profiles and mounts console.
  await page.getByTestId('ev-tab-mqtt').click();
  await expect(page.getByTestId('ev-tab-mqtt')).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByTestId('ev-mqtt-panel')).toBeVisible();
  await expect(page.getByTestId('mqtt-relay-console')).toBeVisible();
  await expect.poll(() => state.profilesGetCalls).toBeGreaterThanOrEqual(1);
  await expect(page.getByTestId('mqtt-profile-card')).toHaveCount(2);
  await assertNoHorizontalOverflow(page);

  // Navigate to #system -> verify multi-broker MQTT Relay pill -> click to jump straight to #events/mqtt.
  await page.evaluate(() => { location.hash = '#system'; });
  await expect(page.locator('#view-system')).toBeVisible();
  const relayPill = page.getByTestId('sys-events-mqtt-relay');
  await expect(relayPill).toBeVisible();
  await expect(relayPill).toHaveText('MQTT Relay: 1/2 ON');
  await expect(relayPill).toHaveAttribute('href', '#events/mqtt');
  await expect(page.getByTestId('sys-events-mqtt-open')).toHaveAttribute('href', '#events/mqtt');
  await assertNoHorizontalOverflow(page);

  await relayPill.click();
  await expect(page.getByTestId('view-events')).toBeVisible();
  await expect(page.getByTestId('ev-tab-mqtt')).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByTestId('ev-mqtt-panel')).toBeVisible();
  await expect(page.getByTestId('mqtt-profiles-grid')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  expect(errors).toEqual([]);
});

/* ========================================================================== *
 * 2. Quick-Add Presets, Dynamic Auth/TLS, Secret Masking, Preview, Routes,   *
 *    Spool & Opt-In 2-Way Command Bridge                                     *
 * ========================================================================== */

test('Quick-Add Presets & Profile Editor: auth modes, secret masking, TLS, live preview, routes, spool & 2-way commands', async ({ page }) => {
  const errors = attachErrorTrackers(page);
  const { state, overrides } = createMqttState();

  await openApp(page, { hash: 'events/mqtt', overrides });
  await expect(page.getByTestId('mqtt-relay-console')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  const dlg = page.getByTestId('mqtt-profile-dialog');

  // --- A. Verify all 4 Quick-Add Presets ---
  // 1) iNut Go Industrial 6.20 WSS
  await page.getByTestId('mqtt-preset-inut-wss').click();
  await expect(dlg).toBeVisible();
  await expect(page.getByTestId('mqtt-ed-broker-url')).toHaveValue('wss://qthang6-20-red2023.a.inut.vn/mqtt');
  await expect(page.getByTestId('mqtt-ed-auth-mode')).toHaveValue('client_id_prefix');
  await expect(page.locator('#mqtt-ed-auth-prefix')).toBeVisible();
  await expect(page.locator('#mqtt-ed-auth-standard')).toBeHidden();
  await expect(page.locator('#mqtt-ed-auth-dc')).toBeHidden();
  await expect(page.locator('#mqtt-ed-tls-box')).toBeVisible();
  await expect(page.getByTestId('mqtt-ed-emit-scalar')).toBeChecked();
  await expect(page.getByTestId('mqtt-ed-spool-enabled')).toBeChecked();
  await expect(page.getByTestId('mqtt-ed-cmd-enabled')).not.toBeChecked();
  await assertNoHorizontalOverflow(page);
  await page.locator('#mqtt-ed-cancel-btn').click();
  await expect(dlg).toBeHidden();

  // 2) iNut Go Industrial 6.20 TCP :55620 (no TLS + warning on ssl://:55620)
  await page.getByTestId('mqtt-preset-inut-tcp').click();
  await expect(dlg).toBeVisible();
  await expect(page.getByTestId('mqtt-ed-broker-url')).toHaveValue('tcp://a.inut.vn:55620');
  await expect(page.locator('#mqtt-ed-tls-box')).toBeHidden();
  await expect(page.locator('#mqtt-ed-broker-hint')).toBeVisible();
  await expect(page.locator('#mqtt-ed-broker-hint')).toContainText('TCP thuần qua FRPC');
  // Typing ssl://a.inut.vn:55620 triggers critical no-TLS-on-55620 warning
  await page.getByTestId('mqtt-ed-broker-url').fill('ssl://a.inut.vn:55620');
  await expect(page.locator('#mqtt-ed-broker-hint')).toHaveClass(/is-err/);
  await expect(page.locator('#mqtt-ed-tls-box')).toBeVisible();
  await page.locator('#mqtt-ed-cancel-btn').click();
  await expect(dlg).toBeHidden();

  // 3) Local RedBida
  await page.getByTestId('mqtt-preset-local').click();
  await expect(dlg).toBeVisible();
  await expect(page.getByTestId('mqtt-ed-broker-url')).toHaveValue('tcp://127.0.0.1:12369');
  await expect(page.getByTestId('mqtt-ed-auth-mode')).toHaveValue('none');
  await expect(page.locator('#mqtt-ed-tls-box')).toBeHidden();
  await expect(page.getByTestId('mqtt-ed-payload-preset')).toHaveValue('kspcam_v2');
  await expect(page.getByTestId('mqtt-ed-spool-enabled')).not.toBeChecked();
  await page.locator('#mqtt-ed-cancel-btn').click();
  await expect(dlg).toBeHidden();

  // 4) Custom SCADA/EMQX + Dynamic Auth Mode switching + Routes + Spool + Commands + Draft Test + Save
  await page.getByTestId('mqtt-preset-custom').click();
  await expect(dlg).toBeVisible();
  await expect(page.getByTestId('mqtt-ed-broker-url')).toHaveValue('ssl://mqtt.example.com:8883');
  await expect(page.getByTestId('mqtt-ed-auth-mode')).toHaveValue('standard');
  await expect(page.locator('#mqtt-ed-auth-standard')).toBeVisible();
  await expect(page.locator('#mqtt-ed-tls-box')).toBeVisible();

  // Cycle through dc_otp -> none -> client_id_prefix -> standard
  await page.getByTestId('mqtt-ed-auth-mode').selectOption('dc_otp');
  await expect(page.locator('#mqtt-ed-auth-dc')).toBeVisible();
  await expect(page.locator('#mqtt-ed-client-id-wrap')).toBeHidden();

  await page.getByTestId('mqtt-ed-auth-mode').selectOption('none');
  await expect(page.locator('#mqtt-ed-auth-dc')).toBeHidden();
  await expect(page.locator('#mqtt-ed-client-id-wrap')).toBeVisible();

  await page.getByTestId('mqtt-ed-auth-mode').selectOption('client_id_prefix');
  await expect(page.locator('#mqtt-ed-auth-prefix')).toBeVisible();
  await expect(page.locator('#mqtt-ed-client-id-wrap')).toBeHidden();

  const demoCred = ['demo', 'cred', '01'].join('-');
  const demoHmac = ['demo', 'hmac', '01'].join('-');
  await page.getByTestId('mqtt-ed-auth-mode').selectOption('standard');
  await expect(page.locator('#mqtt-ed-auth-standard')).toBeVisible();
  await page.getByTestId('mqtt-ed-name').fill('EMQX SCADA Plant');
  await page.getByTestId('mqtt-ed-id').fill('emqx_plant');
  await page.locator('#mqtt-ed-username').fill('scada_pub');
  await page.getByTestId('mqtt-ed-password').fill(demoCred);

  // Verify conditional TLS hides on ws:// and returns on wss://
  await page.getByTestId('mqtt-ed-broker-url').fill('ws://mqtt.internal:8083/mqtt');
  await expect(page.locator('#mqtt-ed-tls-box')).toBeHidden();
  await page.getByTestId('mqtt-ed-broker-url').fill('wss://mqtt.example.com/mqtt');
  await expect(page.locator('#mqtt-ed-tls-box')).toBeVisible();

  // Verify snapshot policy dynamic warning + Live Preview >2KB WAN badge
  await page.getByTestId('mqtt-ed-snapshot-policy').selectOption('thumbnail_b64');
  await expect(page.locator('#mqtt-ed-max-snap-wrap')).toBeVisible();
  await expect(page.locator('#mqtt-ed-snap-warning')).toBeVisible();
  await page.getByTestId('mqtt-ed-preview-btn').click();
  await expect(page.getByTestId('mqtt-preview-bytes')).toContainText('4.00 KB');
  await expect(page.getByTestId('mqtt-preview-out')).toContainText('cảnh báo băng thông WAN');

  // Switch back to url_only and verify clean compact preview + scalar /state
  await page.getByTestId('mqtt-ed-snapshot-policy').selectOption('url_only');
  await expect(page.locator('#mqtt-ed-snap-warning')).toBeHidden();
  await page.getByTestId('mqtt-ed-preview-btn').click();
  await expect(page.getByTestId('mqtt-preview-topic')).toContainText('inut/cam/xuong_a/box01/cam_cong_01/human');
  await expect(page.getByTestId('mqtt-preview-scalar')).toContainText('/state');

  // Add routing rule & test unmatched preview when switching sample event to motion
  await page.getByTestId('mqtt-ed-add-route').click();
  const routeCard = page.getByTestId('mqtt-route-card').first();
  await expect(routeCard).toBeVisible();
  await routeCard.locator('[data-route-field="name"]').fill('AI Intrusion Only');
  await routeCard.locator('[data-route-field="device_ids"]').fill('cam-1, cam-2');
  await routeCard.locator('[data-route-field="tags"]').fill('cong_chinh, khu_a');
  await routeCard.locator('[data-route-field="channels"]').fill('1, 2');
  await routeCard.locator('[data-route-field="cooldown_sec"]').fill('8');
  await routeCard.locator('[data-route-field="max_per_min"]').fill('20');

  await page.locator('#mqtt-preview-sample-type').selectOption('motion');
  await page.getByTestId('mqtt-ed-preview-btn').click();
  await expect(page.getByTestId('mqtt-preview-out')).toContainText('Không khớp luật lọc');

  // Spool config
  await page.locator('#mqtt-ed-ram-queue').fill('256');
  await page.locator('#mqtt-ed-spool-max-kb').fill('1024');
  await page.locator('#mqtt-ed-spool-ttl').fill('600');
  await page.locator('#mqtt-ed-drain-rate').fill('15');

  // Opt-In 2-Way Command Bridge (disabled by default -> enable -> configure)
  await expect(page.locator('#mqtt-ed-cmd-fields')).toBeHidden();
  await page.getByTestId('mqtt-ed-cmd-enabled').check();
  await expect(page.locator('#mqtt-ed-cmd-fields')).toBeVisible();
  await page.locator('#mqtt-ed-cmd-prefix').fill('inut/cam/xuong_a/box01/cmd');
  await page.locator('#mqtt-ed-cmd-max-age').fill('45');
  await page.getByTestId('mqtt-ed-cmd-hmac').fill(demoHmac);
  await dlg.locator('input[data-mqtt-cmd-action][value="status"]').check();
  await dlg.locator('input[data-mqtt-cmd-action][value="snapshot"]').check();

  // Test unsaved draft inside editor
  await page.getByTestId('mqtt-ed-test-btn').click();
  await expect(page.getByTestId('mqtt-ed-test-result')).toContainText('Kết nối & bắn tin thử thành công');
  await expect(page.getByTestId('mqtt-ed-test-result')).toContainText('pre***_kspcam_box01_t9a1f');
  await assertNoHorizontalOverflow(page);

  // Save new profile
  await page.getByTestId('mqtt-ed-save-btn').click();
  await expect(dlg).toBeHidden();
  await expect.poll(() => state.profileUpserts.length).toBe(1);
  expect(state.profileUpserts[0].profile).toMatchObject({
    id: 'emqx_plant',
    name: 'EMQX SCADA Plant',
    broker_url: 'wss://mqtt.example.com/mqtt',
    auth_mode: 'standard',
    username: 'scada_pub',
    password: demoCred,
    ram_queue_size: 256,
    spool_max_kb: 1024,
    spool_ttl_sec: 600,
    drain_rate_per_sec: 15,
    commands: {
      enabled: true,
      topic_prefix: 'inut/cam/xuong_a/box01/cmd',
      allowed_actions: ['status', 'snapshot'],
      hmac_secret: demoHmac,
      max_age_sec: 45,
    },
  });
  expect(state.profileUpserts[0].profile.routes[0]).toMatchObject({
    name: 'AI Intrusion Only',
    device_ids: ['cam-1', 'cam-2'],
    tags: ['cong_chinh', 'khu_a'],
    channels: [1, 2],
    cooldown_sec: 8,
    max_per_min: 20,
  });

  // --- B. Secret Masking Preservation on Edit of Existing Profile ---
  const card620 = page.locator('[data-mqtt-profile-id="inut_620_wss"]');
  await card620.getByTestId('mqtt-card-edit').click();
  await expect(dlg).toBeVisible();
  await expect(page.getByTestId('mqtt-prefix-saved')).toBeVisible();
  await expect(page.getByTestId('mqtt-ed-client-id-prefix')).toHaveAttribute('type', 'password');
  await expect(page.getByTestId('mqtt-ed-client-id-prefix')).toHaveValue('');
  await expect(page.getByTestId('mqtt-hmac-saved')).toBeVisible();
  await expect(page.getByTestId('mqtt-ed-cmd-hmac')).toHaveValue('');

  // Change name only, leave secrets untouched ("") -> verify payload sends "" to preserve enc: secrets!
  await page.getByTestId('mqtt-ed-name').fill('iNut 6.20 WSS Updated');
  await page.getByTestId('mqtt-ed-save-btn').click();
  await expect(dlg).toBeHidden();
  await expect.poll(() => state.profileUpserts.length).toBe(2);
  expect(state.profileUpserts[1].profile).toMatchObject({
    id: 'inut_620_wss',
    name: 'iNut 6.20 WSS Updated',
    client_id_prefix: '',
    password: '',
    api_secret: '',
    commands: {
      hmac_secret: '',
    },
  });

  await assertNoHorizontalOverflow(page);
  expect(errors).toEqual([]);
});

/* ========================================================================== *
 * 3. Live Broker Cards Actions, Global Save & Live MQTT Inspector            *
 * ========================================================================== */

test('Live Broker Cards (Test, Reconnect, Flush Spool, Toggle, Delete), Global Config Save & Live Inspector', async ({ page }) => {
  const errors = attachErrorTrackers(page);
  const { state, overrides } = createMqttState();

  await openApp(page, { hash: 'events/mqtt', overrides });
  await expect(page.getByTestId('mqtt-relay-console')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 1. Global Config Save (site + spool_dir + master switch)
  await page.getByTestId('mqtt-global-site').fill('nha_may_b');
  await page.getByTestId('mqtt-global-save').click();
  await expect.poll(() => state.configPosts.length).toBe(1);
  expect(state.configPosts[0]).toEqual({
    enabled: true,
    site: 'nha_may_b',
    spool_dir: '/var/lib/kspcam/mqtt-spool',
  });

  // 2. Card Test OK on connected profile (shows connect_ms, publish_ms, masked client_id, scalar /state)
  const card620 = page.locator('[data-mqtt-profile-id="inut_620_wss"]');
  await card620.getByTestId('mqtt-card-test').click();
  await expect.poll(() => state.testPosts.length).toBe(1);
  expect(state.testPosts[0]).toEqual({ profile_id: 'inut_620_wss' });
  const okBanner = card620.getByTestId('mqtt-test-banner');
  await expect(okBanner).toBeVisible();
  await expect(okBanner).toContainText('Connect: 46 ms');
  await expect(okBanner).toContainText('Publish: 14 ms');
  await expect(okBanner).toContainText('pre***_kspcam_box01_t9a1f');
  await expect(okBanner).toContainText('/state');

  // Dismiss inline test banner
  await card620.locator('[data-mqtt-action="dismiss-test"]').click();
  await expect(card620.getByTestId('mqtt-test-banner')).toHaveCount(0);

  // 3. Card Test Error on offline profile + Reconnect + Flush Spool
  const cardLocal = page.locator('[data-mqtt-profile-id="local_redbida"]');
  await expect(cardLocal.getByTestId('mqtt-card-error')).toContainText('connection refused');
  await cardLocal.getByTestId('mqtt-card-test').click();
  await expect.poll(() => state.testPosts.length).toBe(2);
  await expect(cardLocal.getByTestId('mqtt-test-banner')).toContainText('Test kết nối thất bại');

  await card620.getByTestId('mqtt-card-reconnect').click();
  await expect.poll(() => state.reconnectPosts.length).toBe(1);
  expect(state.reconnectPosts[0]).toEqual({ id: 'inut_620_wss' });

  await card620.getByTestId('mqtt-card-flush').click();
  await expect.poll(() => state.flushPosts.length).toBe(1);
  expect(state.flushPosts[0]).toEqual({ id: 'inut_620_wss' });

  // 4. Toggle profile OFF (verifies secrets stay "" in upsert payload!)
  await card620.getByTestId('mqtt-card-toggle').click();
  await expect.poll(() => state.profileUpserts.length).toBe(1);
  expect(state.profileUpserts[0].profile).toMatchObject({
    id: 'inut_620_wss',
    enabled: false,
    client_id_prefix: '',
    password: '',
    api_secret: '',
    commands: { hmac_secret: '' },
  });
  await expect(page.locator('[data-mqtt-profile-id="inut_620_wss"] [data-testid="mqtt-card-status"]')).toHaveText('Tạm tắt');

  // 5. Live MQTT Inspector: expand -> loads GET /api/mqtt/recent, switches profile, expands JSON payload
  const inspSection = page.getByTestId('mqtt-inspector-section');
  await inspSection.locator('summary').click();
  await expect.poll(() => state.recentCalls.length).toBeGreaterThanOrEqual(1);
  await expect(page.getByTestId('mqtt-insp-tbody')).toContainText('inut/cam/xuong_a/box01/cam-1/human');
  await expect(page.getByTestId('mqtt-insp-tbody')).toContainText('38 ms');
  await page.getByTestId('mqtt-insp-tbody').locator('details summary').first().click();
  await expect(page.getByTestId('mqtt-insp-tbody')).toContainText('"alarm": true');

  // Switch Inspector profile dropdown to local_redbida
  await page.getByTestId('mqtt-insp-profile').selectOption('local_redbida');
  await expect.poll(() => state.recentCalls.some(c => c.profile_id === 'local_redbida')).toBe(true);
  await expect(page.getByTestId('mqtt-insp-tbody')).toContainText('broker offline');
  await assertNoHorizontalOverflow(page);

  // 6. Delete profile via confirm dialog
  await page.locator('[data-mqtt-profile-id="local_redbida"]').getByTestId('mqtt-card-delete').click();
  await expect(page.locator('#confirm-dialog')).toBeVisible();
  await page.locator('#confirm-ok').click();
  await expect.poll(() => state.profileDeletes.length).toBe(1);
  expect(state.profileDeletes[0]).toBe('local_redbida');
  await expect(page.getByTestId('mqtt-profile-card')).toHaveCount(1);

  await assertNoHorizontalOverflow(page);
  expect(errors).toEqual([]);
});
