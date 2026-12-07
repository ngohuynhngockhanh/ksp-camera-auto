const { test, expect } = require('@playwright/test');
const {
  CAMERAS,
  PIXEL,
  SEETONG_TR38Y22,
  SEETONG_TR38Y51,
  buildSeetongOverrides,
  openApp,
  assertNoHorizontalOverflow,
} = require('./fixtures');

/**
 * Collects uncaught pageerrors and console errors (excluding static-server
 * missing /logo.png or /favicon.ico 404 noise) plus any failed /api/* calls.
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
 * Drags an ROI handle on the live snapshot stage to target normalized (0..1000)
 * coordinates using real pointer/mouse events that work on both Desktop (1440px)
 * and Mobile (390px) Chromium projects.
 */
async function dragRoiHandle(page, handleLocator, stageLocator, targetNormX, targetNormY) {
  await expect(stageLocator).toBeVisible();
  await expect(handleLocator).toBeVisible();
  // Center the stage in the viewport so neither sticky topbar nor mobile bottomnav/toast overlaps handles.
  await stageLocator.evaluate(el => el.scrollIntoView({ block: 'center', inline: 'nearest' }));
  const stageBox = await stageLocator.boundingBox();
  const handleBox = await handleLocator.boundingBox();
  if (!stageBox || !handleBox) {
    throw new Error('ROI stage or handle has no bounding box');
  }

  const startX = handleBox.x + handleBox.width / 2;
  const startY = handleBox.y + handleBox.height / 2;
  const endX = stageBox.x + (targetNormX / 1000) * stageBox.width;
  const endY = stageBox.y + (targetNormY / 1000) * stageBox.height;

  await page.mouse.move(startX, startY);
  await page.mouse.down();
  await page.mouse.move(endX, endY, { steps: 8 });
  await page.mouse.up();
}

function assertNormalizedPoints(points, expectedCount) {
  expect(Array.isArray(points)).toBe(true);
  expect(points).toHaveLength(expectedCount);
  for (const pt of points) {
    expect(Number.isInteger(pt.x)).toBe(true);
    expect(Number.isInteger(pt.y)).toBe(true);
    expect(pt.x).toBeGreaterThanOrEqual(0);
    expect(pt.x).toBeLessThanOrEqual(1000);
    expect(pt.y).toBeGreaterThanOrEqual(0);
    expect(pt.y).toBeLessThanOrEqual(1000);
  }
}

/* ========================================================================== *
 * 1. Seetong TR38Y22: SMD + Active Deterrence + 4-Rule Smart ROI/Tripwire    *
 * ========================================================================== */

test('Seetong TR38Y22: SMD (Human+Vehicle), Active Deterrence, 4-rule ROI/Tripwire drag & 0..1000 save', async ({ page }) => {
  const errors = attachErrorTrackers(page);
  const smdPosts = [];
  const detPosts = [];
  const aiSettingPosts = [];
  const aiLinkagePosts = [];

  let detState = {
    supported: true,
    supportedLight: true,
    supportedSpeaker: true,
    lightOn: false,
    speakerOn: false,
    lightMode: 1,
    lightVal: 85,
  };

  let smdState = {
    enabled: true,
    sensitivity: 'Middle',
    human: true,
    vehicle: true,
    animal: false,
    supported: true,
    vehicleSupported: true,
    tableName: 'HumanFormDetection+VehicleDetection',
  };

  const ruleFixtures = {
    iot_defense: {
      data: {
        ability: 'iot_defense',
        enable: true,
        switch: true,
        defenseSet: true,
        offlineMsgPush: true,
        driveAwayTime: 30,
        driveAwayLight: true,
        driveAwaySound: false,
        lightAudioAlarmEnable: true,
      },
      range: { driveAwayTime: { min: 1, max: 300 } },
    },
    region_detection: {
      data: {
        ability: 'region_detection',
        enable: true,
        switch: true,
        sensitivity: 60,
        showAlarmLine: true,
        showAlarmCount: false,
        shape: 'polygon',
        points: [
          { x: 200, y: 200 },
          { x: 800, y: 200 },
          { x: 800, y: 800 },
          { x: 200, y: 800 },
        ],
        hasTrackEnable: false,
        lightAlarmEnable: true,
        lightDuration: 15,
        audioAlarmEnable: false,
        audioAlarmTimes: 3,
        emailAlarmEnable: false,
      },
      range: { sensitivity: { min: 1, max: 100 }, shape: 'polygon', coordinateSpace: '0..1000' },
      linkage: {
        lightAlarmEnable: true,
        lightDuration: 15,
        audioAlarmEnable: false,
        audioAlarmTimes: 3,
        emailAlarmEnable: false,
      },
    },
    cross_boundary: {
      data: {
        ability: 'cross_boundary',
        enable: true,
        switch: true,
        sensitivity: 55,
        showAlarmLine: true,
        showAlarmCount: true,
        shape: 'line',
        points: [
          { x: 150, y: 500 },
          { x: 850, y: 500 },
        ],
        hasTrackEnable: false,
        lightAlarmEnable: false,
        lightDuration: 10,
        audioAlarmEnable: true,
        audioAlarmTimes: 4,
        emailAlarmEnable: true,
      },
      range: { sensitivity: { min: 1, max: 100 }, shape: 'line', coordinateSpace: '0..1000' },
      linkage: {
        lightAlarmEnable: false,
        lightDuration: 10,
        audioAlarmEnable: true,
        audioAlarmTimes: 4,
        emailAlarmEnable: true,
      },
    },
    vehicle_region: {
      data: {
        ability: 'vehicle_region',
        enable: false,
        switch: false,
        sensitivity: 50,
        showAlarmLine: true,
        showAlarmCount: false,
        shape: 'polygon',
        points: [
          { x: 100, y: 300 },
          { x: 900, y: 300 },
          { x: 900, y: 850 },
          { x: 100, y: 850 },
        ],
        hasTrackEnable: false,
        lightAlarmEnable: false,
        lightDuration: 15,
        audioAlarmEnable: false,
        audioAlarmTimes: 2,
        emailAlarmEnable: false,
      },
      range: { sensitivity: { min: 1, max: 100 }, shape: 'polygon', coordinateSpace: '0..1000' },
      linkage: {
        lightAlarmEnable: false,
        lightDuration: 15,
        audioAlarmEnable: false,
        audioAlarmTimes: 2,
        emailAlarmEnable: false,
      },
    },
    vehicle_cross_boundary: {
      data: {
        ability: 'vehicle_cross_boundary',
        enable: false,
        switch: false,
        sensitivity: 50,
        showAlarmLine: true,
        showAlarmCount: false,
        shape: 'line',
        points: [
          { x: 250, y: 650 },
          { x: 750, y: 650 },
        ],
        hasTrackEnable: false,
        lightAlarmEnable: false,
        lightDuration: 12,
        audioAlarmEnable: false,
        audioAlarmTimes: 2,
        emailAlarmEnable: false,
      },
      range: { sensitivity: { min: 1, max: 100 }, shape: 'line', coordinateSpace: '0..1000' },
      linkage: {
        lightAlarmEnable: false,
        lightDuration: 12,
        audioAlarmEnable: false,
        audioAlarmTimes: 2,
        emailAlarmEnable: false,
      },
    },
  };

  const overrides = buildSeetongOverrides('TR38Y22', {
    '/api/capabilities': {
      vendor: 'seetong',
      resolutions: ['2560x1440', '1920x1080', '800x448'],
      videoCodecs: ['H.264', 'H.265', 'H.265+'],
      audioCodecs: ['G.711'],
      voiceTalkCodecs: ['G.711'],
      hasWDR: true,
      hasSmartIR: true,
      hasPrivacyMask: true,
      ptzSupported: true,
      maxPresets: 0,
      maxPTZSpeed: 8,
      supportsSMD: true,
      supportsDeterrenceLight: true,
      supportsDeterrenceSpeaker: true,
      supportsImouSmartTrack: false,
      eventTypes: ['VideoMotion', 'HumanForm', 'VehicleDetect', 'RegionDetection', 'CrossBoundary'],
    },
    '/api/smd': route => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        smdPosts.push(body);
        smdState = { ...smdState, ...body, supported: true, vehicleSupported: true };
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, smd: smdState }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(smdState),
      });
    },
    '/api/deterrence': route => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        detPosts.push(body);
        if (body.target === 'white_light') detState = { ...detState, lightOn: !!body.enable };
        if (body.target === 'speaker') detState = { ...detState, speakerOn: !!body.enable };
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, deterrence: detState }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(detState),
      });
    },
    '/api/ai/capabilities': {
      id: SEETONG_TR38Y22.id,
      channels: [{
        channel: 0,
        channelKey: 'CH1',
        channelName: SEETONG_TR38Y22.name,
        status: 'Online',
        abilities: [
          { category: 'Smart', ability: 'human_form', state: 'On', enabled: true },
          { category: 'Smart', ability: 'vehicle_detect', state: 'On', enabled: true },
          { category: 'Perimeter', ability: 'region_detection', state: 'On', enabled: true },
          { category: 'Perimeter', ability: 'cross_boundary', state: 'On', enabled: true },
          { category: 'Perimeter', ability: 'vehicle_region', state: 'Off', enabled: false },
          { category: 'Perimeter', ability: 'vehicle_cross_boundary', state: 'Off', enabled: false },
          { category: 'Deterrence', ability: 'iot_defense', state: 'On', enabled: true },
        ],
      }],
    },
    '/api/ai/setting': (route, url) => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        aiSettingPosts.push(body);
        const f = ruleFixtures[body.ability];
        if (f) f.data = { ...f.data, ...body.changes };
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, data: f ? f.data : body.changes }),
        });
      }
      const ability = url.searchParams.get('ability') || 'region_detection';
      const f = ruleFixtures[ability] || ruleFixtures.region_detection;
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          id: SEETONG_TR38Y22.id,
          channel: 0,
          ability,
          data: f.data,
          range: f.range,
        }),
      });
    },
    '/api/ai/linkage': (route, url) => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        aiLinkagePosts.push(body);
        const f = ruleFixtures[body.ability];
        if (f && f.linkage) f.linkage = { ...f.linkage, ...body.changes };
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, data: f ? f.linkage : body.changes }),
        });
      }
      const ability = url.searchParams.get('ability') || 'region_detection';
      const f = ruleFixtures[ability];
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          id: SEETONG_TR38Y22.id,
          channel: 0,
          ability,
          data: (f && f.linkage) || {},
        }),
      });
    },
    '/api/events/list': { events: [], status: { enabled: true, running: true, mqtt_connected: true } },
    '/api/events/stream': ': keepalive\n\n',
  });

  await openApp(page, { hash: `cameras/cam/${SEETONG_TR38Y22.id}/ai`, overrides });
  await expect(page.locator('#ce-panel-ai')).toBeVisible();
  await expect(page.getByTestId('dahua-smd-section')).toBeVisible();
  await expect(page.getByTestId('seetong-deterrence-section')).toBeVisible();
  await expect(page.getByTestId('ai-perimeter-section')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 1. Seetong TR38Y22 SMD: both Human and Vehicle enabled & editable.
  await expect(page.getByTestId('dahua-smd-section')).toContainText('AI Thông minh Seetong');
  await expect(page.getByTestId('smd-human')).toBeChecked();
  await expect(page.getByTestId('smd-vehicle')).toBeEnabled();
  await expect(page.getByTestId('smd-vehicle')).toBeChecked();
  await page.getByTestId('smd-sensitivity').selectOption('High');
  await page.getByTestId('detail-save-smd').click();
  await expect.poll(() => smdPosts.length).toBe(1);
  expect(smdPosts[0]).toMatchObject({
    id: SEETONG_TR38Y22.id,
    enabled: true,
    sensitivity: 'High',
    human: true,
    vehicle: true,
  });

  // 2. Active Deterrence: LightConfig, LightAudioAlarm, IotDriveAway, IotDefense.
  await page.getByTestId('seetong-det-light-toggle').click();
  await expect.poll(() => detPosts.length).toBe(1);
  expect(detPosts[0]).toMatchObject({ id: SEETONG_TR38Y22.id, target: 'white_light', enable: true });

  await page.getByTestId('seetong-det-speaker-toggle').click();
  await expect.poll(() => detPosts.length).toBe(2);
  expect(detPosts[1]).toMatchObject({ id: SEETONG_TR38Y22.id, target: 'speaker', enable: true });

  await page.getByTestId('seetong-det-driveaway').click();
  await expect.poll(() => detPosts.length).toBe(3);
  expect(detPosts[2]).toMatchObject({ id: SEETONG_TR38Y22.id, enable: true });

  await page.locator('#st-det-da-sound').check();
  await page.locator('#st-det-da-time').fill('45');
  await page.getByTestId('seetong-la-master').uncheck();
  await page.getByTestId('seetong-det-save').click();
  await expect.poll(() => aiSettingPosts.length).toBe(1);
  expect(aiSettingPosts[0]).toMatchObject({
    id: SEETONG_TR38Y22.id,
    ability: 'iot_defense',
    changes: {
      enable: true,
      switch: true,
      driveAwayLight: true,
      driveAwaySound: true,
      offlineMsgPush: true,
      driveAwayTime: 45,
      lightAudioAlarmEnable: false,
    },
  });

  // 3. Smart Perimeter & Tripwire: all 4 tabs rendered on TR38Y22.
  await expect(page.getByTestId('ai-perim-tab-region_detection')).toBeVisible();
  await expect(page.getByTestId('ai-perim-tab-cross_boundary')).toBeVisible();
  await expect(page.getByTestId('ai-perim-tab-vehicle_region')).toBeVisible();
  await expect(page.getByTestId('ai-perim-tab-vehicle_cross_boundary')).toBeVisible();
  await expect(page.getByTestId('ai-perim-track')).toHaveCount(0);

  // Polygon mode over live snapshot backdrop.
  const roiStage = page.getByTestId('ai-roi-stage');
  await expect(roiStage).toBeVisible();
  await expect(roiStage).toHaveClass(/has-bg/);
  await expect(page.getByTestId('ai-roi-bg')).toHaveAttribute('src', /\/api\/snapshot\?.*id=seetong-22/);
  await expect(page.getByTestId('ai-roi-handles').locator('.roi-handle')).toHaveCount(4);

  // Drag polygon vertex #0 from (200,200) -> ~(360,310).
  await dragRoiHandle(page, page.getByTestId('ai-roi-handle-0'), roiStage, 360, 310);

  await page.getByTestId('ai-perim-sens').fill('78');
  await page.getByTestId('ai-perim-sens').dispatchEvent('input');
  await page.getByTestId('ai-perim-show-count').check();
  await page.getByTestId('ai-perim-light-dur').fill('25');
  await page.getByTestId('ai-perim-audio-en').check();
  await page.getByTestId('ai-perim-audio-times').fill('5');
  await page.getByTestId('ai-perim-save').click();

  await expect.poll(() => aiSettingPosts.length).toBe(2);
  await expect.poll(() => aiLinkagePosts.length).toBe(1);

  const regionPost = aiSettingPosts[1];
  expect(regionPost.ability).toBe('region_detection');
  expect(regionPost.changes).toMatchObject({
    enable: true,
    switch: true,
    sensitivity: 78,
    showAlarmLine: true,
    showAlarmCount: true,
  });
  assertNormalizedPoints(regionPost.changes.points, 4);
  expect(regionPost.changes.points[0].x).toBeGreaterThan(260);
  expect(regionPost.changes.points[0].x).toBeLessThan(470);
  expect(regionPost.changes.points[0].y).toBeGreaterThan(240);
  expect(regionPost.changes.points[0].y).toBeLessThan(420);

  expect(aiLinkagePosts[0]).toMatchObject({
    id: SEETONG_TR38Y22.id,
    ability: 'region_detection',
    changes: {
      lightAlarmEnable: true,
      lightDuration: 25,
      audioAlarmEnable: true,
      audioAlarmTimes: 5,
      emailAlarmEnable: false,
    },
  });

  // Switch to Tripwire (`cross_boundary`), verify line mode + drag endpoint handle #1.
  await page.getByTestId('ai-perim-tab-cross_boundary').click();
  await expect(page.getByTestId('ai-roi-root')).toHaveAttribute('data-mode', 'line');
  await expect(page.getByTestId('ai-roi-handles').locator('.roi-handle')).toHaveCount(2);
  await expect(page.getByTestId('ai-roi-svg').locator('.roi-arrow')).toHaveCount(1);

  const lineStage = page.getByTestId('ai-roi-stage');
  await expect(lineStage).toHaveClass(/has-bg/);
  await dragRoiHandle(page, page.getByTestId('ai-roi-handle-1'), lineStage, 680, 300);
  await page.getByTestId('ai-perim-save').click();

  await expect.poll(() => aiSettingPosts.length).toBe(3);
  await expect.poll(() => aiLinkagePosts.length).toBe(2);

  const tripwirePost = aiSettingPosts[2];
  expect(tripwirePost.ability).toBe('cross_boundary');
  assertNormalizedPoints(tripwirePost.changes.points, 2);
  expect(tripwirePost.changes.points[1].x).toBeGreaterThan(560);
  expect(tripwirePost.changes.points[1].x).toBeLessThan(790);
  expect(tripwirePost.changes.points[1].y).toBeGreaterThan(200);
  expect(tripwirePost.changes.points[1].y).toBeLessThan(420);

  // Verify vehicle perimeter & vehicle tripwire tabs switch cleanly.
  await page.getByTestId('ai-perim-tab-vehicle_region').click();
  await expect(page.getByTestId('ai-roi-root')).toHaveAttribute('data-mode', 'polygon');
  await expect(page.getByTestId('ai-roi-handles').locator('.roi-handle')).toHaveCount(4);

  await page.getByTestId('ai-perim-tab-vehicle_cross_boundary').click();
  await expect(page.getByTestId('ai-roi-root')).toHaveAttribute('data-mode', 'line');
  await expect(page.getByTestId('ai-roi-handles').locator('.roi-handle')).toHaveCount(2);

  await assertNoHorizontalOverflow(page);
  expect(errors).toEqual([]);
});

/* ========================================================================== *
 * 2. Seetong TR38Y51: Vehicle disabled, TrackEnable saved, human-only tabs   *
 * ========================================================================== */

test('Seetong TR38Y51: Vehicle checkbox disabled, TrackEnable saved, only human perimeter/tripwire tabs rendered', async ({ page }) => {
  const errors = attachErrorTrackers(page);
  const smdPosts = [];
  const aiSettingPosts = [];
  const aiLinkagePosts = [];

  const overrides = buildSeetongOverrides('TR38Y51', {
    '/api/capabilities': {
      vendor: 'seetong',
      resolutions: ['1920x1080', '1280x720', '704x576'],
      videoCodecs: ['H.264', 'H.265'],
      audioCodecs: ['G.711'],
      voiceTalkCodecs: ['G.711'],
      hasWDR: false,
      hasSmartIR: false,
      hasPrivacyMask: true,
      ptzSupported: true,
      maxPresets: 0,
      maxPTZSpeed: 8,
      supportsSMD: true,
      supportsDeterrenceLight: true,
      supportsDeterrenceSpeaker: true,
      supportsImouSmartTrack: true,
      eventTypes: ['VideoMotion', 'HumanForm', 'RegionDetection', 'CrossBoundary'],
    },
    '/api/smd': route => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        smdPosts.push(body);
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            ok: true,
            smd: { ...body, supported: true, vehicleSupported: false, tableName: 'HumanFormDetection' },
          }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          enabled: true,
          sensitivity: 'Middle',
          human: true,
          vehicle: false,
          animal: false,
          supported: true,
          vehicleSupported: false,
          tableName: 'HumanFormDetection',
        }),
      });
    },
    '/api/deterrence': {
      supported: true,
      supportedLight: true,
      supportedSpeaker: true,
      lightOn: false,
      speakerOn: false,
    },
    '/api/ai/capabilities': {
      id: SEETONG_TR38Y51.id,
      channels: [{
        channel: 0,
        channelKey: 'CH1',
        channelName: SEETONG_TR38Y51.name,
        status: 'Online',
        abilities: [
          { category: 'Smart', ability: 'human_form', state: 'On', enabled: true },
          { category: 'Perimeter', ability: 'region_detection', state: 'On', enabled: true },
          { category: 'Perimeter', ability: 'cross_boundary', state: 'Off', enabled: false },
          { category: 'Deterrence', ability: 'iot_defense', state: 'On', enabled: true },
        ],
      }],
    },
    '/api/ai/setting': (route, url) => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        aiSettingPosts.push(body);
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, data: body.changes }),
        });
      }
      const ability = url.searchParams.get('ability') || 'region_detection';
      if (ability === 'iot_defense') {
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            id: SEETONG_TR38Y51.id,
            channel: 0,
            ability: 'iot_defense',
            data: { enable: true, switch: true, driveAwayLight: true, driveAwaySound: false, driveAwayTime: 20, offlineMsgPush: false },
            range: { driveAwayTime: { min: 1, max: 300 } },
          }),
        });
      }
      const isLine = ability === 'cross_boundary';
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          id: SEETONG_TR38Y51.id,
          channel: 0,
          ability,
          data: {
            ability,
            enable: true,
            switch: true,
            sensitivity: 65,
            showAlarmLine: true,
            showAlarmCount: false,
            shape: isLine ? 'line' : 'polygon',
            points: isLine
              ? [{ x: 200, y: 500 }, { x: 800, y: 500 }]
              : [{ x: 180, y: 180 }, { x: 820, y: 180 }, { x: 820, y: 820 }, { x: 180, y: 820 }],
            hasTrackEnable: true,
            trackEnable: false,
            lightAlarmEnable: true,
            lightDuration: 15,
            audioAlarmEnable: false,
            audioAlarmTimes: 3,
          },
          range: { sensitivity: { min: 1, max: 100 } },
        }),
      });
    },
    '/api/ai/linkage': route => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        aiLinkagePosts.push(body);
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, data: body.changes }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          id: SEETONG_TR38Y51.id,
          channel: 0,
          data: { lightAlarmEnable: true, lightDuration: 15, audioAlarmEnable: false, audioAlarmTimes: 3 },
        }),
      });
    },
    '/api/events/list': { events: [], status: { enabled: true, running: true } },
    '/api/events/stream': ': keepalive\n\n',
  });

  await openApp(page, { hash: `cameras/cam/${SEETONG_TR38Y51.id}/ai`, overrides });
  await expect(page.getByTestId('dahua-smd-section')).toBeVisible();
  await expect(page.getByTestId('ai-perimeter-section')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // Vehicle checkbox MUST be disabled with clear unsupported notice, and omitted from POST payload.
  await expect(page.getByTestId('smd-human')).toBeEnabled();
  await expect(page.getByTestId('smd-human')).toBeChecked();
  await expect(page.getByTestId('smd-vehicle')).toBeDisabled();
  await expect(page.getByTestId('smd-vehicle')).toHaveAttribute('title', /không hỗ trợ.*Xe/i);
  await expect(page.getByTestId('dahua-smd-section')).toContainText('Không hỗ trợ');

  await page.getByTestId('detail-save-smd').click();
  await expect.poll(() => smdPosts.length).toBe(1);
  expect(smdPosts[0]).toMatchObject({ id: SEETONG_TR38Y51.id, enabled: true, human: true });
  expect(smdPosts[0].vehicle).toBeUndefined();

  // Only human perimeter & tripwire tabs exist; vehicle tabs are hidden.
  await expect(page.getByTestId('ai-perim-tab-region_detection')).toBeVisible();
  await expect(page.getByTestId('ai-perim-tab-cross_boundary')).toBeVisible();
  await expect(page.getByTestId('ai-perim-tab-vehicle_region')).toHaveCount(0);
  await expect(page.getByTestId('ai-perim-tab-vehicle_cross_boundary')).toHaveCount(0);

  // TrackEnable toggle is visible and persisted via POST /api/ai/setting.
  const trackCb = page.getByTestId('ai-perim-track');
  await expect(trackCb).toBeVisible();
  await expect(trackCb).not.toBeChecked();
  await trackCb.check();

  await page.getByTestId('ai-perim-save').click();
  await expect.poll(() => aiSettingPosts.length).toBe(1);
  await expect.poll(() => aiLinkagePosts.length).toBe(1);
  expect(aiSettingPosts[0]).toMatchObject({
    id: SEETONG_TR38Y51.id,
    ability: 'region_detection',
    changes: {
      enable: true,
      trackEnable: true,
    },
  });
  assertNormalizedPoints(aiSettingPosts[0].changes.points, 4);

  // Cross boundary tab also shows TrackEnable cleanly.
  await page.getByTestId('ai-perim-tab-cross_boundary').click();
  await expect(page.getByTestId('ai-roi-root')).toHaveAttribute('data-mode', 'line');
  await expect(page.getByTestId('ai-perim-track')).toBeVisible();

  await assertNoHorizontalOverflow(page);
  expect(errors).toEqual([]);
});

/* ========================================================================== *
 * 3. 10-Vendor Live SSE in detail/ai.js + Lightbox + 1-Click Webhook Prov    *
 * ========================================================================== */

test('10-Vendor Live SSE inside detail/ai.js: streamed event, Vietnamese badge, snapshot lightbox & Webhook Provision', async ({ page }) => {
  const errors = attachErrorTrackers(page);
  const snapshotIds = [];
  const provisionPosts = [];

  const hikLiveEvent = {
    id: 'ev-hik-901',
    device_id: 'cam-2',
    device_name: 'Kho hàng',
    vendor: 'hikvision',
    channel: 1,
    event_type: 'line_cross',
    state: 'start',
    source: 'native_stream',
    has_snapshot: true,
    snapshot_url: '/api/events/snapshot?id=ev-hik-901',
    timestamp: '2026-12-08T03:30:00Z',
  };

  const dahuaLiveEvent = {
    id: 'ev-dh-902',
    device_id: 'cam-1',
    device_name: 'Cổng chính',
    vendor: 'dahua',
    channel: 1,
    event_type: 'human',
    state: 'start',
    source: 'native_stream',
    has_snapshot: true,
    snapshot_url: '/api/events/snapshot?id=ev-dh-902',
    timestamp: '2026-12-08T03:31:00Z',
  };

  const overrides = {
    '/api/events/list': {
      events: [],
      status: { enabled: true, running: true, mqtt_connected: true, mqtt_broker: '127.0.0.1:12369', mqtt_published: 4 },
    },
    '/api/events/stream':
      'data: ' + JSON.stringify(hikLiveEvent) + '\n\n' +
      'data: ' + JSON.stringify(dahuaLiveEvent) + '\n\n',
    '/api/events/snapshot': (route, url) => {
      snapshotIds.push(url.searchParams.get('id'));
      return route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL });
    },
    '/api/events/provision': route => {
      const body = JSON.parse(route.request().postData() || '{}');
      provisionPosts.push(body);
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          ok: true,
          id: body.id,
          vendor: 'hikvision',
          webhook_url: `http://${body.callback_host}:${body.callback_port}/api/events/webhook/hikvision?device_id=${body.id}&token=tok_hmac_902`,
          message: 'Đã cấu hình ISAPI httpHosts thành công.',
        }),
      });
    },
  };

  // A. Hikvision camera (cam-2): Live SSE + Vietnamese canonical badge + snapshot lightbox + 1-click Webhook Provision.
  await openApp(page, { hash: 'cameras/cam/cam-2/ai', overrides });
  await expect(page.getByTestId('cam-live-events-section')).toBeVisible();
  await expect(page.getByTestId('cam-sse-status')).toBeVisible();
  await expect(page.getByTestId('cam-sse-status')).toHaveText(/Live SSE|Kết nối lại/);

  const camTbody = page.locator('#ce-ai-events-tbody');
  await expect(camTbody).toContainText('Vượt rào');
  await expect(camTbody).toContainText('Bắt đầu');
  await expect(camTbody).toContainText('Native Stream');
  // Must filter out other cameras' SSE events (Dahua ev-dh-902 must NOT appear on cam-2).
  await expect(camTbody).not.toContainText('Người');

  // Thumbnail button opens #ev-snapshot-dialog with /api/events/snapshot?id=ev-hik-901.
  const thumbBtn = camTbody.getByTestId('ev-thumb-btn').first();
  await expect(thumbBtn).toBeVisible();
  await thumbBtn.click();

  const dlg = page.getByTestId('ev-snapshot-dialog');
  await expect(dlg).toBeVisible();
  await expect(page.getByTestId('ev-snapshot-img')).toHaveAttribute('src', /api\/events\/snapshot\?id=ev-hik-901/);
  await expect.poll(() => snapshotIds).toContain('ev-hik-901');
  await page.locator('#ev-snapshot-close').click();
  await expect(dlg).toBeHidden();

  // 1-click Webhook Provision displays tokenized URL.
  await expect(page.getByTestId('cam-provision-box')).toBeVisible();
  await page.locator('#ce-prov-host').fill('192.168.1.50');
  await page.locator('#ce-prov-port').fill('2028');
  await page.getByTestId('cam-provision-webhook').click();

  await expect.poll(() => provisionPosts.length).toBe(1);
  expect(provisionPosts[0]).toEqual({
    id: 'cam-2',
    callback_host: '192.168.1.50',
    callback_port: 2028,
  });
  await expect(page.locator('#ce-prov-url-box')).toBeVisible();
  await expect(page.locator('#ce-prov-url-text')).toHaveText(
    'http://192.168.1.50:2028/api/events/webhook/hikvision?device_id=cam-2&token=tok_hmac_902',
  );
  await assertNoHorizontalOverflow(page);

  // B. Dahua camera (cam-1): Live SSE also renders (not hidden by isMotionVendor) without webhook provision box.
  await page.evaluate(() => { location.hash = '#cameras/cam/cam-1/ai'; });
  await expect(page.getByTestId('cam-live-events-section')).toBeVisible();
  await expect(page.locator('#ce-ai-events-tbody')).toContainText('Người');
  await expect(page.locator('#ce-ai-events-tbody')).toContainText('Bắt đầu');
  await expect(page.getByTestId('cam-provision-box')).toHaveCount(0);

  await assertNoHorizontalOverflow(page);
  expect(errors).toEqual([]);
});

/* ========================================================================== *
 * 4. Global #events Tab & #system V2 Card (Nav, KPIs, Collectors, SSE, etc.) *
 * ========================================================================== */

test('Global #events Tab & #system V2 Card: nav, KPIs, Collectors, SSE prepend, filters, lightbox, secret masking & test-sink', async ({ page }, testInfo) => {
  const errors = attachErrorTrackers(page);
  const configPosts = [];
  const testSinkPosts = [];
  const snapshotIds = [];

  const eventsStatus = {
    enabled: true,
    running: true,
    box_id: 'inut_box_99',
    poll_interval_seconds: 2,
    cooldown_seconds: 8,
    capture_snapshots: true,
    max_snapshot_cache: 20,
    snapshot_cache_count: 3,
    snapshot_cache_bytes: 524288,
    mqtt_enabled: true,
    mqtt_connected: true,
    mqtt_broker: '127.0.0.1:12369',
    mqtt_topic_prefix: 'kspcam/events',
    mqtt_published: 30,
    hub_push_enabled: true,
    hub_url: 'https://hub.example/api/agent/events',
    hub_pushed: 12,
    telegram_enabled: true,
    telegram_sent: 7,
    webhook_enabled: true,
    webhook_url: 'https://hooks.example/camera-events',
    webhook_sent: 5,
    total_events: 42,
    retained_count: 2,
    last_event_at: '2026-12-08T03:20:00Z',
    collectors: [
      { device_id: 'cam-1', device_name: 'Cổng chính', host: '192.168.1.10', vendor: 'dahua', mode: 'native_stream', connected: true, events_total: 18, last_event_at: '2026-12-08T03:19:00Z' },
      { device_id: 'cam-2', device_name: 'Kho hàng', host: '192.168.1.11', vendor: 'hikvision', mode: 'native_stream', connected: true, events_total: 14, last_event_at: '2026-12-08T03:18:00Z' },
      { device_id: 'seetong-22', device_name: 'Seetong TR38Y22 Cổng', host: '192.168.1.180', vendor: 'seetong', mode: 'native_stream', connected: true, events_total: 6, last_event_at: '2026-12-08T03:15:00Z' },
      { device_id: 'tvt-1', device_name: 'TVT Hành lang', host: '192.168.1.253', vendor: 'tvt', mode: 'onvif_pull', connected: false, events_total: 1, last_error: 'ONVIF PullPoint timeout' },
      { device_id: 'rs-1', device_name: 'Raysharp AI NVR', host: '192.168.1.90', vendor: 'raysharp', mode: 'longpoll', connected: true, events_total: 3, last_event_at: '2026-12-08T03:10:00Z' },
    ],
  };

  let eventsConfig = {
    Enabled: true,
    BoxID: 'inut_box_99',
    PollIntervalSeconds: 2,
    CooldownSeconds: 8,
    CaptureSnapshots: true,
    MaxSnapshotCache: 20,
    MaxRetainedEvents: 200,
    MQTTEnabled: true,
    MQTTBrokerHost: '127.0.0.1',
    MQTTBrokerPort: 12369,
    MQTTTopicPrefix: 'kspcam/events',
    MQTTUsername: 'box_user',
    MQTTPassword: '',
    mqtt_password_set: true,
    MQTTIncludeSnapshot: false,
    HubPushEnabled: true,
    HubURL: 'https://hub.example/api/agent/events',
    HubSecret: '',
    hub_secret_set: true,
    TelegramEnabled: true,
    TelegramBotToken: '',
    telegram_bot_token_set: true,
    TelegramChatID: '-1001234567890',
    TelegramEventTypes: ['human', 'intrusion'],
    TelegramMinIntervalSec: 15,
    TelegramIncludePhoto: true,
    WebhookEnabled: true,
    WebhookURL: 'https://hooks.example/camera-events',
    WebhookSecret: '',
    webhook_secret_set: true,
    WebhookEventTypes: ['vehicle', 'line_cross'],
    WebhookTimeoutSec: 7,
  };

  const initialEvents = [
    {
      id: 'ev-init-1',
      device_id: 'cam-1',
      device_name: 'Cổng chính',
      vendor: 'dahua',
      channel: 1,
      event_type: 'vehicle',
      state: 'start',
      source: 'native_stream',
      summary: 'Phát hiện xe tải ra cổng',
      has_snapshot: true,
      snapshot_url: '/api/events/snapshot?id=ev-init-1',
      timestamp: '2026-12-08T03:19:00Z',
    },
    {
      id: 'ev-init-2',
      device_id: 'seetong-22',
      device_name: 'Seetong TR38Y22 Cổng',
      vendor: 'seetong',
      channel: 1,
      event_type: 'intrusion',
      state: 'start',
      source: 'native_stream',
      summary: 'Xâm nhập vùng cấm sân trước',
      has_snapshot: false,
      timestamp: '2026-12-08T03:15:00Z',
    },
  ];

  const liveSseEvent = {
    id: 'ev-sse-live-1',
    device_id: 'cam-2',
    device_name: 'Kho hàng',
    vendor: 'hikvision',
    channel: 1,
    event_type: 'human',
    state: 'start',
    source: 'native_stream',
    summary: 'Phát hiện người cổng kho',
    has_snapshot: true,
    snapshot_url: '/api/events/snapshot?id=ev-sse-live-1',
    timestamp: '2026-12-08T03:35:00Z',
  };

  const overrides = {
    '/api/cameras': [...CAMERAS, SEETONG_TR38Y22],
    '/api/events/status': () => {}, // replaced below
    '/api/events/config': route => {
      if (route.request().method() === 'POST') {
        const body = JSON.parse(route.request().postData() || '{}');
        configPosts.push(body);
        eventsConfig = {
          ...eventsConfig,
          ...body,
          // Backend always clears plaintext secrets and keeps *_set flags true.
          MQTTPassword: '',
          HubSecret: '',
          TelegramBotToken: '',
          WebhookSecret: '',
          mqtt_password_set: true,
          hub_secret_set: true,
          telegram_bot_token_set: true,
          webhook_secret_set: true,
        };
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ ok: true, config: eventsConfig, status: eventsStatus }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(eventsConfig),
      });
    },
    '/api/events/list': { events: initialEvents, status: eventsStatus },
    '/api/events/stream': 'data: ' + JSON.stringify(liveSseEvent) + '\n\n',
    '/api/events/snapshot': (route, url) => {
      snapshotIds.push(url.searchParams.get('id'));
      return route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL });
    },
    '/api/events/test-sink': route => {
      const body = JSON.parse(route.request().postData() || '{}');
      testSinkPosts.push(body);
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ ok: true, message: `Đã gửi thử ${body.sink} OK` }),
      });
    },
  };
  overrides['/api/events/status'] = eventsStatus;

  // Boot at #dashboard and navigate to #events via the navigation tab (Desktop sidebar / Mobile drawer).
  await openApp(page, { hash: 'dashboard', overrides });
  if (testInfo.project.name === 'mobile') {
    await page.getByRole('button', { name: 'Menu' }).click();
    await expect(page.locator('#drawer')).toHaveClass(/open/);
    await page.locator('#drawer [data-nav-hash="events"]').click();
  } else {
    await page.locator('#sidebar-nav [data-nav-hash="events"]').click();
  }

  await expect(page.getByTestId('view-events')).toBeVisible();
  await expect(page.getByTestId('ev-kpi-grid')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  // 1. KPIs & Collectors Health table (multi-vendor statuses).
  await expect(page.getByTestId('ev-kpi-collectors')).toHaveText('4 / 5');
  await expect(page.getByTestId('ev-kpi-total')).toContainText('43'); // 42 + 1 streamed live SSE event

  const colTable = page.getByTestId('ev-collectors-table');
  await expect(colTable).toBeVisible();
  await expect(colTable.locator('tbody tr')).toHaveCount(5);
  await expect(colTable).toContainText('Dahua');
  await expect(colTable).toContainText('Hikvision');
  await expect(colTable).toContainText('Seetong');
  await expect(colTable).toContainText('TVT');
  await expect(colTable).toContainText('Raysharp');
  await expect(colTable).toContainText('ONVIF PullPoint timeout');

  // 2. Live SSE prepend above preloaded events.
  const feedRows = page.locator('#ev-feed-tbody tr');
  await expect(feedRows).toHaveCount(3);
  await expect(feedRows.first()).toHaveAttribute('data-ev-id', 'ev-sse-live-1');
  await expect(feedRows.first()).toContainText('Người');
  await expect(feedRows.first()).toContainText('Kho hàng');

  // 3. Filters: Vendor, Type, Search, and Clear.
  await page.locator('#ev-filter-vendor').selectOption('seetong');
  await expect(feedRows).toHaveCount(1);
  await expect(feedRows.first()).toHaveAttribute('data-ev-id', 'ev-init-2');
  await expect(feedRows.first()).toContainText('Xâm nhập');

  await page.locator('#ev-filter-clear').click();
  await expect(feedRows).toHaveCount(3);

  await page.locator('#ev-filter-type').selectOption('vehicle');
  await expect(feedRows).toHaveCount(1);
  await expect(feedRows.first()).toHaveAttribute('data-ev-id', 'ev-init-1');

  await page.locator('#ev-filter-clear').click();
  await page.locator('#ev-filter-search').fill('cong kho');
  await expect(feedRows).toHaveCount(1);
  await expect(feedRows.first()).toHaveAttribute('data-ev-id', 'ev-sse-live-1');

  await page.locator('#ev-filter-clear').click();
  await expect(feedRows).toHaveCount(3);

  // 4. Snapshot lightbox opens and fetches /api/events/snapshot?id=...
  await feedRows.first().getByTestId('ev-thumb-btn').click();
  const dlg = page.getByTestId('ev-snapshot-dialog');
  await expect(dlg).toBeVisible();
  await expect(page.getByTestId('ev-snapshot-img')).toHaveAttribute('src', /api\/events\/snapshot\?id=ev-sse-live-1/);
  await expect.poll(() => snapshotIds).toContain('ev-sse-live-1');
  await page.locator('#ev-snapshot-close').click();
  await expect(dlg).toBeHidden();

  // 5. EventBus / Telegram / Webhook config secret masking (*_set === true -> sends "" when untouched).
  await expect(page.getByTestId('ev-tg-token-saved')).toBeVisible();
  await expect(page.getByTestId('ev-wh-secret-saved')).toBeVisible();
  await expect(page.getByTestId('ev-f-tg-token')).toHaveAttribute('type', 'password');
  await expect(page.getByTestId('ev-f-tg-token')).toHaveValue('');
  await expect(page.getByTestId('ev-f-wh-secret')).toHaveAttribute('type', 'password');
  await expect(page.getByTestId('ev-f-wh-secret')).toHaveValue('');
  await expect(page.locator('#ev-f-hub-secret')).toHaveValue('');
  await expect(page.locator('#ev-f-mqtt-pass')).toHaveValue('');

  await page.getByTestId('ev-f-cooldown').fill('12');
  await page.getByTestId('ev-cfg-save').click();
  await expect.poll(() => configPosts.length).toBe(1);
  expect(configPosts[0]).toMatchObject({
    Enabled: true,
    CooldownSeconds: 12,
    MQTTPassword: '',
    HubSecret: '',
    TelegramBotToken: '',
    WebhookSecret: '',
    TelegramEnabled: true,
    TelegramChatID: '-1001234567890',
    TelegramEventTypes: ['human', 'intrusion'],
    WebhookEnabled: true,
    WebhookURL: 'https://hooks.example/camera-events',
    WebhookEventTypes: ['vehicle', 'line_cross'],
  });

  // 6. Test Sink buttons (Telegram & Webhook).
  await page.getByTestId('ev-test-telegram').click();
  await expect.poll(() => testSinkPosts.length).toBe(1);
  expect(testSinkPosts[0]).toEqual({ sink: 'telegram' });
  await expect(page.locator('#ev-test-tg-msg')).toContainText('telegram');

  await page.getByTestId('ev-test-webhook').click();
  await expect.poll(() => testSinkPosts.length).toBe(2);
  expect(testSinkPosts[1]).toEqual({ sink: 'webhook' });
  await expect(page.locator('#ev-test-wh-msg')).toContainText('webhook');

  await assertNoHorizontalOverflow(page);

  // 7. #system Event Bus V2 card renders V2 pills and links straight to #events.
  await page.evaluate(() => { location.hash = '#system'; });
  await expect(page.locator('#view-system')).toBeVisible();
  const sysEvPanel = page.getByTestId('sys-events-panel');
  await expect(sysEvPanel).toBeVisible();
  await expect(sysEvPanel.getByTestId('sys-events-collectors')).toContainText('4/5');
  await expect(sysEvPanel.getByTestId('sys-events-telegram')).toContainText('Telegram: BẬT');
  await expect(sysEvPanel.getByTestId('sys-events-webhook')).toContainText('Webhook: BẬT');
  await assertNoHorizontalOverflow(page);

  const openEventsLink = sysEvPanel.getByTestId('sys-events-open');
  await expect(openEventsLink).toHaveAttribute('href', '#events');
  await openEventsLink.click();
  await expect(page.getByTestId('view-events')).toBeVisible();
  await assertNoHorizontalOverflow(page);

  expect(errors).toEqual([]);
});
