/* Shared Playwright fixtures.
 *
 * The UI is served by `python3 -m http.server` (see playwright.config.js), so
 * the Go backend never runs — every /api/* call must be mocked here or it 404s
 * and the feature under test silently renders an error state. mockApi() covers
 * the whole surface app.js + review.js touch; a spec that needs a different
 * answer passes an override rather than re-routing by hand.
 *
 * Response shapes mirror internal/server/api.go. Keep them in sync: a shape
 * drift here turns into a green test over a broken UI.
 */

const CAMERAS = [
  {
    id: 'cam-1', name: 'Cổng chính', host: '192.168.1.10', port: 37777,
    vendor: 'dahua', username: 'admin', password: 'secret-one', nvrId: 'nvr-1', nvrChannel: 1, noStorage: true,
  },
  {
    id: 'cam-2', name: 'Kho hàng', host: '192.168.1.11', port: 80,
    vendor: 'hikvision', username: 'operator', password: 'secret-two',
  },
  {
    id: 'nvr-1', name: 'Đầu ghi tầng 1', host: '192.168.1.253', port: 37777,
    vendor: 'dahua', username: 'admin', password: 'secret-nvr', isNvr: true, nvrWatchdog: true, nvrSyncTimeFromHost: true,
  },
];

// 1x1 transparent GIF — enough for <img> to fire `load` without a real JPEG.
const PIXEL = Buffer.from(
  'R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7', 'base64');

const STREAM_INFO = [
  {
    channel: 1, stream: 0, width: 1920, height: 1080, fps: 25,
    compression: 'H.264', profile: 'Main', audioCodec: 'G.711A',
    audioEnable: false, smartCodec: false, gop: 50, bitrateKbps: 2048,
    bitrateMode: 'CBR', name: 'Cổng chính', osdLines: ['KSP', 'Cổng chính'],
  },
];

const DEFAULTS = {
  '/api/config': { role: 'admin', maxReviewHours: 72, redbidaEnabled: true },
  '/api/settings/proxy': {
    enabled: false, url: '', hasPassword: false,
    noProxy: '127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,::1,localhost',
    strict: true,
  },
  '/api/proxy/test': { ok: true, elapsedMs: 120, egressIp: '203.0.113.10', target: 'https://api.ipify.org' },
  '/api/cameras': CAMERAS,
  '/api/probe': { streams: STREAM_INFO, serialNumber: '8K01234PAZ56789', port: 37777 },
  '/api/fps-capability': { currentFps: 25, maxFps: 25, source: 'capability' },
  '/api/channel-info': {
    name: 'Cổng chính', osdLines: ['KSP', 'Cổng chính'],
    osdEnabled: [true, true], osdSupported: true,
  },
  '/api/channel-name': { ok: true },
  '/api/osd': { ok: true, appliedLines: 2 },
  // Legacy OSD tests expect .ce-osd-line by default; Full OSD specs override /api/osd-config.
  '/api/osd-config': { supported: false },
  '/api/privacy-mask': { supported: false, enabled: false, maxZones: 4, canvasW: 704, canvasH: 576, zones: [] },
  '/api/capabilities': (route, url) => {
    const id = url.searchParams.get('id');
    const dev = CAMERAS.find(c => c.id === id);
    const isHik = dev && (dev.vendor === 'hikvision' || dev.vendor === 'ezviz');
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        vendor: isHik ? 'hikvision' : 'dahua',
        resolutions: ['1920x1080', '704x576'],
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
        maxPresets: isHik ? 32 : 300,
        maxPTZSpeed: isHik ? 7 : 8,
        eventTypes: ['VideoMotion'],
        quotaRatioSupported: false,
        supportsSMART: !isHik,
      }),
    });
  },
  '/api/audio': {
    vendor: 'dahua',
    mainAudioEnabled: true,
    mainAudioCodec: 'AAC',
    subAudioEnabled: false,
    subAudioCodec: 'G.711A',
    micInputType: 0,
    inputType: 'Mic',
    micVolume: 60,
    noiseFilter: true,
    noiseReduction: true,
    speakerVolume: 60,
    supportedAudioCodecs: ['AAC', 'G.711A', 'G.711U'],
    audioDetectSupported: false,
  },
  '/api/deterrence': { supportedLight: false, supportedSpeaker: false, lightOn: false, speakerOn: false },
  '/api/motion': {
    enabled: true,
    sensitivity: 3,
    fullScreen: true,
    grid: [],
    cellCount: 396,
    recordTrigger: true,
    notifyCenter: false,
    audibleWarning: false,
    monitorWarning: false,
    emailWarning: false,
    schedule24x7: true,
  },
  '/api/smd': { enabled: false, sensitivity: 'Middle', human: false, vehicle: false, animal: false, supported: false },
  '/api/exceptions': {
    items: [
      { key: 'diskFull', monitorWarning: false, audibleWarning: false, notifyCenter: false, email: false },
      { key: 'diskError', monitorWarning: false, audibleWarning: false, notifyCenter: false, email: false },
      { key: 'nicBroken', monitorWarning: false, audibleWarning: false, notifyCenter: false, email: false },
      { key: 'ipConflict', monitorWarning: false, audibleWarning: false, notifyCenter: false, email: false },
      { key: 'illAccess', monitorWarning: false, audibleWarning: false, notifyCenter: false, email: false },
    ],
  },
  '/api/ezviz-cloud': { enabled: false, online: false, domain: 'devaccess.easy4ipcloud.com', enableTiming: false },
  '/api/cloud-p2p': { enabled: false, online: false, domain: 'devaccess.easy4ipcloud.com', enableTiming: false },
  '/api/network-advanced': {
    rtspPort: 554, httpPort: 80, dvripPort: 37777, sdkPort: 37777, mtu: 1500, upnpEnabled: false, upnpMappings: [],
  },
  '/api/security': {
    deviceName: 'Cổng chính',
    loginLockEnabled: true,
    onvifEnabled: true,
    cgiEnabled: false,
    sshEnabled: false,
    telnetEnabled: false,
    accessFilterEnabled: false,
    authorityLimited: false,
  },
  '/api/record-schedule': {
    enabled: true, mode: 'continuous', audioRec: true, preRecord: 1, recordDelay: 2, recycleRecord: true,
    quota: { supported: false, picRatio: 0, recRatio: 100 },
  },
  '/api/storage/property': { ok: true },
  '/api/storage/smart': { id: 'cam-1', disks: [] },
  '/api/system/telemetry': {
    id: 'cam-1',
    cpuUsagePercent: 18,
    memoryTotalMB: 512,
    memoryFreeMB: 256,
    memoryUsedPercent: 50,
    uptimeSeconds: 86400,
    serialNumber: '8K01234PAZ56789',
    deviceType: 'IPC-HDW',
    firmwareVersion: 'V2.840.0000000.1.R',
  },
  '/api/ptz/presets': { id: 'cam-1', channel: 0, presets: [] },
  '/api/ptz/imou-extras': { supportedSmartTrack: false, supportedLensMask: false, smartTrack: false, lensMask: false },
  '/api/nvr/channels/live': (route, url) => {
    const id = url.searchParams.get('id');
    const dev = CAMERAS.find(c => c.id === id);
    const channels = dev && dev.isNvr
      ? [{
        channel: 0, name: 'Kênh 1', ip: '192.168.1.10', port: 37777,
        protocol: 'Private', vendor: 'Dahua', username: 'admin',
        status: 'Connected', online: true, bitRateKbps: 2048,
      }]
      : [];
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ id: id || '', totalChannels: channels.length, activeChannels: channels.length, channels }),
    });
  },
  '/api/nvr/channels/discover': { id: 'nvr-1', devices: [] },
  '/api/nvr/channels/manage': { ok: true },
  '/api/device-logs': { id: 'cam-1', total: 0, logs: [] },
  '/api/users-sessions': {
    id: 'cam-1',
    authorityLimited: false,
    users: [{ id: 1, name: 'admin', group: 'admin', memo: '', reserved: true }],
    groups: [{ name: 'admin' }, { name: 'user' }],
    sessions: [],
  },
  '/api/users-sessions/kick': { ok: true },
  '/api/users-sessions/user': { ok: true },
  '/api/config/backup': {
    id: 'cam-1', format: 'pack', sizeBytes: 4096,
    sha256: '0000000000000000000000000000000000000000000000000000000000000000',
    sections: ['Network', 'Encode'],
  },
  '/api/config/restore-safe': { ok: true, preservedTables: ['Network', 'WLan', 'DVRIP', 'Web', 'RTSP', 'User'] },
  '/api/picture': {
    color: { Brightness: 50, Contrast: 50, Saturation: 50, Hue: 50, Gamma: 50 },
    options: { Flip: false, Mirror: false, Rotate90: 0, BacklightMode: 'Off' },
    caps: {},
  },
  // dahua.NetworkConfig: interfaces keyed by name, device-cased field names.
  '/api/network': {
    defaultInterface: 'eth0',
    interfaces: {
      eth0: {
        DhcpEnable: false, IPAddress: '192.168.1.10', SubnetMask: '255.255.255.0',
        DefaultGateway: '192.168.1.1', DnsServers: ['8.8.8.8', '1.1.1.1'],
        PhysicalAddress: '3c:ef:8c:00:11:22', MTU: 1500,
      },
    },
  },
  '/api/wifi': { wlan0: { SSID: 'KSP-WIFI', Enable: true, EncryptionType: 'WPA2-PSK' } },
  '/api/wifi-scan': { devices: [{ ssid: 'KSP-WIFI', linkQuality: 78, authMode: 'WPA2-PSK' }] },
  '/api/storage': {
    devices: [{
      name: 'SD-0', state: 'Success',
      details: [{
        path: '/mnt/sd', type: 'ReadWrite',
        totalBytes: 128000000000, usedBytes: 42000000000,
        isError: false, isNeedFormat: false,
      }],
    }],
  },
  '/api/autoreboot': { enable: true, day: 0, hour: 2, minute: 30 },
  '/api/device-time': {
    currentTime: '2026-07-26 09:00:00', ntpEnable: true, ntpAddress: 'pool.ntp.org',
    ntpPort: 123, updatePeriod: 60, timeZone: 7, timeZoneDesc: 'GMT+07:00',
  },
  '/api/ptz': { ok: true },
  '/api/events/search': { total: 0, items: [] },
  '/api/emap/floors': { floors: [] },
  '/api/emap/pins': { pins: [] },
  '/api/emap/journey': { stops: [] },
  '/api/topology': { box: { id: 'box-1', name: 'Edge Box' }, sites: [], nodes: [], edges: [] },
  '/api/reports/summary': {
    total_events: 0,
    hourly: Array.from({ length: 24 }, (_, h) => ({ hour: h, count: 0 })),
    by_type: {},
    feedback: { confirmed: 0, false_positive: 0, known_person: 0, guest: 0, unverified: 0 },
    tripwire: { in_total: 0, out_total: 0, net: 0 },
  },
  '/api/reports/heatmap': { cols: 16, rows: 9, cells: Array(144).fill(0), max: 0 },
  '/api/barrier/plates': { plates: [] },
  '/api/reboot': { ok: true, note: 'đã gửi lệnh khởi động lại.' },
  '/api/nvr/channels': (route, url) => {
    const id = url.searchParams.get('id');
    const dev = CAMERAS.find(c => c.id === id);
    const channels = dev && dev.isNvr ? [{ channel: 1, name: 'Kênh 1' }, { channel: 2, name: 'Kênh 2' }] : [];
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ channels }) });
  },
  '/api/nvr/health': {
    id: 'nvr-1', status: 'healthy', reasons: [], reachable: true,
    watchdogEnabled: true, syncTimeFromHost: true, hostTimeTrusted: true,
    hostTime: '2026-07-26 23:40:00', nvrTime: '2026-07-26 23:39:58', clockDriftSeconds: -2,
    uptimeMinutes: 120, bootTime: '2026-07-26T21:40:00+07:00', storageHealthy: true,
    storageTotalBytes: 482000000000, storageUsedBytes: 8000000000, storageGrowing: true,
    channels: [{ channel: 0, name: 'Bãi xe', enabled: true, recordEnabled: true, timing24x7: true, latestEnd: '2026-07-26T23:39:00+07:00', staleMinutes: 1, recordedMinutes: 118, coveragePercent: 98.3 }],
    lastCheck: '2026-07-26T23:40:00+07:00', nextCheck: '2026-07-26T23:50:00+07:00',
  },
  '/api/nvr/health/check': { ok: true },
  '/api/nvr/watchdog': { ok: true },
  '/api/nvr/scan': {
    nvr: CAMERAS[2],
    rows: [
      {
        nvrChannel: 1, nvrCamIP: '192.168.1.10', nvrCamName: 'IPC-1', enable: true,
        suggestedCameraId: 'cam-1', suggestedCameraName: 'Cổng chính', noStorage: false,
      },
      {
        nvrChannel: 2, nvrCamIP: '192.168.1.11', nvrCamName: 'IPC-2', enable: true,
        suggestedCameraId: '', suggestedCameraName: '', noStorage: true,
      },
    ],
  },
  '/api/nvr/link': { ok: true, nvrId: 'nvr-1', linked: 2 },
  '/api/channel-names': { ok: true, names: { 'cam-1': 'Cổng chính' }, count: 1 },
  '/api/scan': { devices: [] },
  '/api/scan/try-password': { ok: true },
  '/api/import': { added: 0, skipped: 0 },
  '/api/recordings': { recordings: [] },
  '/api/export-progress': { done: 0, total: 0, phase: '', error: '' },
  '/api/playback-token': { token: 'tok', exp: '2026-07-26T12:00:00Z' },
  '/api/system/metrics': {
    online: true, cpu_pct: 18.4, load_avg_1m: 0.42, cpu_cores: 4, temp_c: 49.5,
    ram_total_mb: 1923, ram_used_mb: 612, ram_available_mb: 1311, ram_used_pct: 32, ram_pct: 31.8,
    kspcam_rss_mb: 24.5, camera_rss_mb: 18.2, goroutines: 42,
    sd_total_gb: 58.2, sd_used_gb: 21.4, sd_used_pct: 37, sd_pct: 36.8,
    ffmpeg_count: 4, uptime_sec: 274320, uptime_human: '3d 4h 12m',
  },
  '/api/password/backup': { hasBackup: false, timestamp: '', count: 0 },
  '/api/password/restore': { ok: true },
  '/api/anti-a': {
    enabled: true, intervalMinutes: 5, mode: 'random',
    bitrateKbps: 2048, smartCodec: true, resolutionWidth: 2560, resolutionHeight: 1440,
    fps: 25, gop: 50, running: true, lastCheck: '2026-12-04T18:55:00Z',
    nextCheck: '2026-12-04T19:00:00Z', infractionsCount: 0,
    statusMessage: 'Đang bảo vệ H.265+', recentLogs: [],
  },
  '/api/anti-a/trigger': { ok: true, enforced: 2, status: { enabled: true, running: true } },
  '/api/events/status': {
    enabled: true, running: true, box_id: 'inut_box_01', poll_interval_seconds: 2,
    mqtt_enabled: true, mqtt_connected: true, mqtt_broker: '127.0.0.1:12369',
    mqtt_topic_prefix: 'kspcam/events', mqtt_include_snapshot: false,
    hub_push_enabled: false, hub_url: '',
    total_events: 12, mqtt_published: 10, hub_pushed: 0, retained_count: 12,
    last_event_at: '2026-12-04T18:58:00Z',
  },
  '/api/events/config': {
    Enabled: true, BoxID: 'inut_box_01', PollIntervalSeconds: 2,
    MQTTEnabled: true, MQTTBrokerHost: '127.0.0.1', MQTTBrokerPort: 12369,
    MQTTTopicPrefix: 'kspcam/events', MQTTIncludeSnapshot: false,
    HubPushEnabled: false, HubURL: '', MaxRetainedEvents: 200,
  },
  '/api/events/list': { events: [], status: { enabled: true, running: true, total_events: 0, mqtt_connected: true, mqtt_broker: '127.0.0.1:12369', mqtt_published: 0 } },
  '/api/events/poll': { ok: true, emitted: 3, status: { enabled: true, running: true, mqtt_connected: true } },
  '/api/mqtt/profiles': { enabled: false, site: '', spool_dir: '/var/lib/kspcam/mqtt-spool', profiles: [] },
  '/api/mqtt/config': { ok: true, enabled: false, site: '', spool_dir: '/var/lib/kspcam/mqtt-spool' },
  '/api/mqtt/test': { ok: true, connect_ms: 18, publish_ms: 6, resolved_client_id_masked: 'kspcam-box01-demo', resolved_topic: 'inut/cam/demo/test', payload_bytes: 120, payload_preview: '{"ok":true}' },
  '/api/mqtt/preview': { matched: true, topic: 'inut/cam/demo/human', payload: '{"type":"human","value":1}', payload_bytes: 26 },
  '/api/mqtt/recent': { messages: [] },
  '/api/mqtt/profiles/reconnect': { ok: true },
  '/api/mqtt/profiles/flush-spool': { ok: true },
  '/api/ai/capabilities': {
    id: 'cam-1',
    channels: [{
      channel: 0, channelKey: 'CH1', channelName: 'Cổng chính', status: 'Online',
      abilities: [
        { category: 'Smart', ability: 'HumanVehicle', state: 'On', enabled: true, mutualAbility: ['FaceDetection'] },
        { category: 'Smart', ability: 'LineCrossing', state: 'Off', enabled: false },
      ],
    }],
  },
  '/api/ai/setting': { id: 'cam-1', channel: 0, ability: 'HumanVehicle', data: { switch: true, sensitivity: 65 }, range: { sensitivity: { min: 1, max: 100 } } },
  '/api/ai/linkage': { id: 'cam-1', channel: 0, ability: 'HumanVehicle', data: { record: true, buzzer: false, email: false, push: true } },
  '/api/ai/event-push': { ok: true },
  '/api/raysharp/raw': { ok: true, response: { result: 'success', data: {} } },
  '/api/scheduler/jobs': { ok: true, jobs: [], running: true },
  '/api/scheduler/jobs/update': { ok: true, job: {} },
  '/api/scheduler/jobs/delete': { ok: true, message: 'deleted', id: '' },
  '/api/scheduler/jobs/toggle': { ok: true, job: {} },
  '/api/scheduler/jobs/run': { ok: true, record: { ok: true } },
  '/api/scheduler/history': { ok: true, history: [] },
  '/api/shinobi/status': { configured: true, connected: true, apiUrl: 'http://127.0.0.1:8080', groupKey: 'bida', monitorCount: 2 },
  '/api/shinobi/monitors': [],
  '/api/shinobi/sync-to-shinobi': { ok: true, created: 0, updated: 0 },
  '/api/shinobi/sync-from-shinobi': { ok: true, added: 0, skipped: 0 },
  '/api/shinobi/videos': [],
  '/api/network/traffic/interfaces': { interfaces: ['eth0', 'lan0'], default: 'eth0' },
  '/api/network/traffic/snapshot': {
    timestamp: '2026-12-04T19:00:00Z', interface: 'eth0',
    stats: { name: 'eth0', rxRate2sBps: 1024000, txRate2sBps: 512000, peakRateBps: 2048000, activeFlows: 1 },
    flows: [{
      srcHost: '192.168.1.10', srcPort: 554, dstHost: '192.168.1.2', dstPort: 44120,
      protocol: 'TCP', service: 'RTSP', direction: 'inbound', isCamera: true, cameraName: 'Cổng chính',
      rate2sBps: 1024000, rate10sBps: 980000, rate40sBps: 950000, totalBytes: 5242880,
    }],
  },
  '/api/rescue/status': { ok: true, primaryCameras: 2, rescuePeers: [], rescuedCameras: [] },
  '/api/rescue/activate': { ok: true, peer: 'peer-1', vipBound: true, cameraOffset: 100, cameraCount: 0, rescuedMids: [] },
  '/api/rescue/deactivate': { ok: true, removedCameras: 0, removedMonitors: 0, remainingPeers: [] },
  '/api/v1/bridge/status': { ok: true, enabled: true, spoolDir: '/dev/shm/kspcam-clips', spoolUsedBytes: 0, spoolMaxBytes: 125829120, lowRamMode: false, maxPerNvr: 1, mappings: [] },
  '/api/v1/bridge/flush-cache': { ok: true },
  '/api/upload-logo': { ok: true, url: 'logo.png', key: 'logo_header', bytes: 128 },
  '/api/redbida/upload-logo': { ok: true, url: 'logo.png', key: 'logo_header', bytes: 128 },
  '/api/redbida/catalog': {
    keys: [
      { key: 'logo_header', label: 'logo header', group: 'Branding / Logo', risk: 'editable', valueType: 'image', editable: true, secret: false },
      { key: 'logo_livestream', label: 'logo livestream', group: 'Branding / Logo', risk: 'editable', valueType: 'image', editable: true, secret: false },
      { key: 'show_toolbar', label: 'show toolbar', group: 'UI / Display', risk: 'editable', valueType: 'boolean', editable: true, secret: false },
      { key: 'mqtt_password', label: 'mqtt password', group: 'Security / Credentials', risk: 'read-only-protected', valueType: 'string', editable: false, secret: true },
      { key: 'button_reboot', label: 'button reboot', group: 'Schedule / Maintenance', risk: 'confirm-required', valueType: 'boolean', editable: true, secret: false },
    ],
  },
  '/api/redbida/refresh': {
    values: [
      { key: 'logo_header', value: 'https://example.test/logo.png', exists: true, meta: { key: 'logo_header', label: 'logo header', group: 'Branding / Logo', risk: 'editable', valueType: 'image', editable: true, secret: false } },
      { key: 'logo_livestream', value: '', exists: true, meta: { key: 'logo_livestream', label: 'logo livestream', group: 'Branding / Logo', risk: 'editable', valueType: 'image', editable: true, secret: false } },
      { key: 'show_toolbar', value: true, exists: true, meta: { key: 'show_toolbar', label: 'show toolbar', group: 'UI / Display', risk: 'editable', valueType: 'boolean', editable: true, secret: false } },
      { key: 'mqtt_password', value: '********', exists: true, meta: { key: 'mqtt_password', label: 'mqtt password', group: 'Security / Credentials', risk: 'read-only-protected', valueType: 'string', editable: false, secret: true } },
      { key: 'button_reboot', value: false, exists: true, meta: { key: 'button_reboot', label: 'button reboot', group: 'Schedule / Maintenance', risk: 'confirm-required', valueType: 'boolean', editable: true, secret: false } },
    ],
    refreshedAt: '2026-08-24T08:00:00Z',
  },
  '/api/redbida/apply': {
    results: [{ key: 'logo_header', applied: true, changed: true, oldValue: 'old', newValue: 'new', meta: { key: 'logo_header', risk: 'editable' } }],
    appliedAt: '2026-08-24T08:00:01Z',
  },
  '/api/redbida/time-status': {
    hostTime: '2026-08-24 15:00:00', ntpSynchronized: true, nodeRedReadOnly: true, driftThresholdSeconds: 60,
  },
  '/api/firmware/inspect': {
    fwId: 'fw_mock12345678',
    fileName: 'DH_IPC-HX3XXX_20240402.bin',
    info: {
      sha256: '2566ff2bd5ab9d02beca583b506c3fba32a16eca31372a1f694d5fb132e79da6',
      sizeBytes: 12718567,
      magicHeader: 'DH',
      hwids: ['IPC-C5AP:01:02:00:100:68:00:01:10:01:01:04:4B0:00:02:00:00:00:01:00:00:40'],
      models: ['IPC-C5AP', 'IPC-HX3XXX'],
      vendor: 'Dahua',
      productVersion: '2.860.0000000.3.R',
      build: '2024-04-02',
      buildDateTime: '2024-04-02 11:47:09',
      securityBaselineVersion: 'V2.4',
      touchesBootloader: true,
      restoresDefault: true,
      hasSignature: true,
      signatureBytes: 256,
      members: [{ name: 'kernel.img', size: 2299552, crc32: '66024603' }],
    },
  },
  '/api/firmware/preflight': {
    fwId: 'fw_mock12345678',
    fileName: 'DH_IPC-HX3XXX_20240402.bin',
    devices: [
      {
        deviceId: 'cam-1', name: 'Cổng chính', host: '192.168.1.10', port: 37777, vendor: 'dahua',
        reachable: true, compatible: true,
        hwid: 'IPC-C5AP:01:02:00:100:68:00:01:10:01:01:04:4B0:00:02:00:00:00:01:00:00:40',
        sn: 'AD0786FPAG01146', currentVersion: '2.860.0000000.26.R', targetVersion: '2.860.0000000.3.R',
        reason: 'Khớp chính xác HWID',
      },
      {
        deviceId: 'cam-2', name: 'Kho hàng', host: '192.168.1.11', port: 80, vendor: 'hikvision',
        reachable: false, compatible: false,
        reason: 'Chỉ hỗ trợ Dahua/KBVision/Imou DVRIP (hiện tại: hikvision)',
      },
    ],
  },
};

// ndjson builds the "data: {...}\n\n" frame stream that /api/apply and
// /api/password emit and streamPost() consumes.
function ndjson(events) {
  return events.map(e => 'data: ' + JSON.stringify(e) + '\n\n').join('');
}

// applyStream is the happy-path frame sequence for N devices.
function applyStream(devices) {
  const events = [];
  devices.forEach((d, i) => {
    events.push({ type: 'device_start', deviceId: d.id, name: d.name, host: d.host, index: i + 1, total: devices.length });
    events.push({ type: 'step', deviceId: d.id, step: 'encode', detail: 'main: H.264 1920x1080', ok: true });
    events.push({ type: 'device_done', deviceId: d.id, name: d.name, host: d.host, ok: true });
  });
  events.push({ type: 'done' });
  return ndjson(events);
}

// mockApi intercepts every endpoint the UI calls. `overrides` maps a pathname
// (e.g. '/api/storage') to either a JSON-serialisable body or a function
// (route, url) => void for full control (status codes, streams, delays).
async function mockApi(page, overrides = {}) {
  const table = Object.assign({}, DEFAULTS, overrides);

  await page.route('**/api/**', route => {
    const url = new URL(route.request().url());
    const path = url.pathname;

    // Binary endpoints — snapshot returns a JPEG, live is an MJPEG <img> src.
    if (path === '/api/snapshot' || path === '/api/live') {
      return route.fulfill({ status: 200, contentType: 'image/gif', body: PIXEL });
    }
    if (path === '/api/playback') {
      return route.fulfill({ status: 200, contentType: 'video/mp4', body: Buffer.alloc(0) });
    }
    if (path === '/api/events/stream') {
      const custom = table[path];
      if (typeof custom === 'function') return custom(route, url);
      return route.fulfill({
        status: 200,
        contentType: 'text/event-stream',
        body: typeof custom === 'string' ? custom : ': keepalive\n\n',
      });
    }
    // Streaming endpoints.
    if (path === '/api/apply' || path === '/api/password') {
      const custom = table[path];
      if (typeof custom === 'function') return custom(route, url);
      const ids = JSON.parse(route.request().postData() || '{}').deviceIds || [];
      const devices = ids.map(id => CAMERAS.find(c => c.id === id) || { id, name: id, host: id });
      return route.fulfill({
        status: 200,
        contentType: 'text/event-stream',
        body: typeof custom === 'string' ? custom : applyStream(devices),
      });
    }
    if (path === '/api/firmware/apply') {
      const custom = table[path];
      if (typeof custom === 'function') return custom(route, url);
      const body = JSON.parse(route.request().postData() || '{}');
      const ids = body.deviceIds || [];
      const events = [];
      ids.forEach((id, i) => {
        const d = CAMERAS.find(c => c.id === id) || { id, name: id, host: id };
        events.push({ type: 'device_start', deviceId: d.id, name: d.name, host: d.host, index: i + 1, total: ids.length });
        events.push({ type: 'phase', deviceId: d.id, name: d.name, host: d.host, phase: 'backup', progress: 100, message: 'Đã sao lưu cấu hình Network/Encode/RTSP' });
        events.push({ type: 'phase', deviceId: d.id, name: d.name, host: d.host, phase: 'upload', progress: 100, message: 'Đã truyền 12420 / 12420 KB (100%)' });
        if (body.dryRun) {
          events.push({ type: 'phase', deviceId: d.id, name: d.name, host: d.host, phase: 'dry_run_done', progress: 100, message: 'Kiểm chứng truyền tải 100% thành công' });
          events.push({ type: 'device_done', deviceId: d.id, name: d.name, host: d.host, ok: true, message: 'Dry-Run hoàn tất' });
        } else {
          events.push({ type: 'phase', deviceId: d.id, name: d.name, host: d.host, phase: 'verify_and_restore', progress: 100, message: 'Xác nhận sau khởi động: 2.860.0000000.26.R → 2.860.0000000.3.R' });
          events.push({ type: 'device_done', deviceId: d.id, name: d.name, host: d.host, ok: true, message: 'Hoàn tất: 2.860.0000000.26.R → 2.860.0000000.3.R' });
        }
      });
      events.push({ type: 'done' });
      return route.fulfill({
        status: 200,
        contentType: 'text/event-stream',
        body: ndjson(events),
      });
    }

    const entry = table[path];
    if (typeof entry === 'function') return entry(route, url);
    if (entry === undefined) {
      // Loud on purpose: an unmocked endpoint is a fixture gap, not a UI bug.
      return route.fulfill({
        status: 501,
        contentType: 'application/json',
        body: JSON.stringify({ error: `fixture thiếu mock cho ${path}` }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(entry),
    });
  });
}

// openApp mocks the API then loads the SPA at `hash` (default: dashboard) and
// waits for the camera list to have rendered, so specs don't race the boot
// fetch of /api/config + /api/cameras.
async function openApp(page, { hash = '', overrides = {} } = {}) {
  await mockApi(page, overrides);
  await page.goto('/index.html' + (hash ? '#' + hash : ''));
  await page.waitForFunction(() => window.__kspReady === true);
}

async function assertNoHorizontalOverflow(page) {
  const { scrollWidth, innerWidth } = await page.evaluate(() => ({
    scrollWidth: document.documentElement.scrollWidth,
    innerWidth: window.innerWidth,
  }));
  if (scrollWidth > innerWidth) {
    throw new Error(`Horizontal overflow detected: scrollWidth=${scrollWidth} > innerWidth=${innerWidth}`);
  }
}

async function assertMinTapTarget(locator, minPx = 44) {
  const box = await locator.boundingBox();
  if (!box) throw new Error('Tap target has no bounding box');
  if (box.width < minPx || box.height < minPx) {
    throw new Error(`Tap target too small: ${Math.round(box.width)}x${Math.round(box.height)} < ${minPx}px`);
  }
}

const SEETONG_TR38Y22 = {
  id: 'seetong-22',
  name: 'Seetong TR38Y22 Cổng',
  host: '192.168.1.180',
  port: 8091,
  vendor: 'seetong',
  username: 'admin',
  password: ['lab', 'seetong', '22'].join('-'),
  serialNumber: '0123456789ABCDEF',
  noStorage: true,
};

const SEETONG_TR38Y51 = {
  id: 'seetong-51',
  name: 'Seetong TR38Y51 Sân sau',
  host: '192.168.1.181',
  port: 8091,
  vendor: 'seetong',
  username: 'admin',
  password: ['lab', 'seetong', '51'].join('-'),
  serialNumber: 'FEDCBA9876543210',
  noStorage: true,
};

function buildMotionGrid(rows, cols, fill = true) {
  return Array.from({ length: rows }, () => Array.from({ length: cols }, () => !!fill));
}

// buildSeetongOverrides returns mockApi overrides mirroring internal/camera/seetong.go
// for either TR38Y22 (Novatek 4MP 2560x1440, 20fps, H.265+, WDR) or TR38Y51 (HiSilicon
// 1080p 1920x1080, 25fps, 4x3 motion grid). Unimplemented endpoints intentionally return
// 501 so any stray UI call fails loudly in Playwright console/response assertions.
function buildSeetongOverrides(model = 'TR38Y22', extra = {}) {
  const isY51 = String(model).toUpperCase() === 'TR38Y51';
  const cam = isY51 ? SEETONG_TR38Y51 : SEETONG_TR38Y22;
  const mainW = isY51 ? 1920 : 2560;
  const mainH = isY51 ? 1080 : 1440;
  const subW = isY51 ? 704 : 800;
  const subH = isY51 ? 576 : 448;
  const maxFps = isY51 ? 25 : 20;
  const motionRows = isY51 ? 3 : 18;
  const motionCols = isY51 ? 4 : 22;
  const motionGrid = buildMotionGrid(motionRows, motionCols, false);
  motionGrid[0][0] = true;
  motionGrid[1][1] = true;

  const unsupported501 = name => route => route.fulfill({
    status: 501,
    contentType: 'application/json',
    body: JSON.stringify({ error: `seetong does not support ${name}` }),
  });

  return Object.assign({
    '/api/cameras': [SEETONG_TR38Y22, SEETONG_TR38Y51],
    '/api/probe': {
      streams: [
        {
          channel: 1, stream: 0, width: mainW, height: mainH, fps: maxFps,
          compression: 'H.265', profile: 'Main', audioCodec: 'G.711',
          audioEnable: true, smartCodec: !isY51, gop: maxFps * 2, bitrateKbps: isY51 ? 2048 : 3072,
          bitrateMode: 'CBR', name: cam.name, osdLines: [cam.name],
        },
        {
          channel: 1, stream: 1, width: subW, height: subH, fps: 15,
          compression: 'H.264', profile: 'Main', audioCodec: 'G.711',
          audioEnable: true, smartCodec: false, gop: 30, bitrateKbps: 512,
          bitrateMode: 'CBR', name: '', osdLines: [],
        },
      ],
      serialNumber: cam.serialNumber,
      port: 8091,
    },
    '/api/fps-capability': { currentFps: maxFps, maxFps, source: 'capability' },
    '/api/osd-config': {
      channelName: cam.name,
      showName: true,
      nameX: 16,
      nameY: 512,
      showDateTime: true,
      osdX: 16,
      osdY: 16,
      osdType: 0,
      showWeek: true,
      hour12: false,
      osdAttrib: 4,
      logoOverlay: { supported: false, enabled: false },
      watermarkSupported: false,
      timeFormat: 'YYYY-MM-DD',
    },
    '/api/privacy-mask': {
      enabled: true,
      maxZones: 4,
      canvasW: 704,
      canvasH: 576,
      zones: [{ x: 40, y: 60, w: 120, h: 90 }],
    },
    '/api/picture': {
      color: { Brightness: 50, Contrast: 52, Saturation: 48, Sharpness: 55 },
      options: {
        Flip: false,
        Mirror: false,
        Rotation: 0,
        DayNightColor: 1,
        DayNightFilterTime: 5,
        DayNightSensitivity: 3,
        WDREnable: isY51 ? 0 : 1,
        BacklightMode: 0,
        SmartIR: !isY51,
        AntiFlicker: 0,
        WhiteBalance: 13,
        NoiseReduceMode: 1,
        NoiseReduceLevel: 50,
        TNF: 50,
        SNF: 50,
        LDC: 0,
      },
      caps: {
        colorMax: 100,
        SetColor: 'true',
        Sharpness: 'true',
        Flip: 'true',
        Mirror: 'true',
        Rotate90: 'false',
        DayNightColor: 'true',
        WDREnable: isY51 ? 'false' : 'true',
        BacklightMode: 'true',
        HLC: 'false',
        SmartIR: isY51 ? 'false' : 'true',
        AntiFlicker: 'true',
        WhiteBalance: 'true',
        NoiseReduceMode: 'true',
        LDC: 'false',
        NightOptions: 'false',
      },
    },
    '/api/audio': {
      vendor: 'seetong',
      mainAudioEnabled: true,
      mainAudioCodec: 'G.711',
      subAudioEnabled: true,
      subAudioCodec: 'G.711',
      micInputType: 0,
      micVolume: 72,
      noiseFilter: false,
      speakerVolume: 64,
      talkCodec: 'G.711',
      alarmSoundMode: -1,
      supportedAudioCodecs: ['G.711'],
    },
    '/api/network': {
      defaultInterface: 'eth0',
      interfaces: {
        eth0: {
          DhcpEnable: false,
          IPAddress: cam.host,
          SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.1.1',
          DnsServers: ['8.8.8.8', '1.1.1.1'],
          PhysicalAddress: isY51 ? '00:12:34:56:78:51' : '00:12:34:56:78:22',
          MTU: 1470,
        },
      },
    },
    '/api/ezviz-cloud': {
      enabled: true,
      online: true,
      devStatus: 1,
      domain: isY51 ? 'TPSEE510001' : 'TPSEE220001',
      netMode: 1,
      enableTiming: true,
      hasVerifCode: true,
      cloudType: 'seetong',
    },
    '/api/network-advanced': {
      rtspPort: 554,
      httpPort: 80,
      sdkPort: 8091,
      mtu: 1470,
      upnpEnabled: false,
      natEnabled: false,
      rebootRequiredOnPortChange: true,
      webEnabled: true,
      rtspEnabled: true,
      defaultInterface: 'eth0',
    },
    '/api/motion': {
      enabled: true,
      sensitivity: 3,
      fullScreen: false,
      grid: motionGrid,
      cellCount: 2,
      recordTrigger: false,
      notifyCenter: true,
      audibleWarning: false,
      monitorWarning: false,
      emailWarning: false,
      schedule24x7: true,
      supported: true,
    },
    '/api/storage': { devices: [] },
    '/api/autoreboot': { enable: true, day: 0, hour: 3, minute: 0 },
    '/api/device-time': {
      currentTime: '2026-12-07 12:00:00',
      ntpEnable: true,
      ntpAddress: 'pool.ntp.org',
      ntpPort: 123,
      updatePeriod: 60,
      timeZone: 7,
      timeZoneDesc: 'UTC+07:00',
    },
    '/api/capabilities': {
      vendor: 'seetong',
      resolutions: isY51 ? ['1920x1080', '1280x720', '704x576'] : ['2560x1440', '1920x1080', '800x448'],
      videoCodecs: ['H.264', 'H.265', 'H.265+'],
      audioCodecs: ['G.711'],
      voiceTalkCodecs: ['G.711'],
      hasWDR: !isY51,
      hasHLC: false,
      hasSmartIR: !isY51,
      hasPrivacyMask: true,
      hasLogoOverlay: false,
      showStringNumber: 1,
      ptzSupported: true,
      maxPresets: 0,
      maxPTZSpeed: 8,
      eventTypes: ['MotionDetect', 'HumanForm'],
      quotaRatioSupported: false,
      supportsDeterrenceLight: false,
      supportsDeterrenceSpeaker: false,
      supportsSMD: false,
      supportsImouSmartTrack: false,
      supportsImouLensMask: false,
      supportsSMART: false,
      supportsNVRChannels: false,
      supportsAuditLogs: false,
      supportsUsersSessions: false,
      supportsRecordSchedule: false,
      supportsSecurity: false,
      supportsExceptions: false,
    },
    // Unimplemented Seetong endpoints: MUST NOT be called by UI (otherwise 501 fails test).
    '/api/deterrence': unsupported501('/api/deterrence'),
    '/api/smd': unsupported501('/api/smd'),
    '/api/exceptions': unsupported501('/api/exceptions'),
    '/api/ptz/presets': unsupported501('/api/ptz/presets'),
    '/api/ptz/imou-extras': unsupported501('/api/ptz/imou-extras'),
    '/api/wifi': unsupported501('/api/wifi'),
    '/api/security': unsupported501('/api/security'),
    '/api/record-schedule': unsupported501('/api/record-schedule'),
    '/api/storage/smart': unsupported501('/api/storage/smart'),
    '/api/system/telemetry': unsupported501('/api/system/telemetry'),
    '/api/nvr/channels/live': unsupported501('/api/nvr/channels/live'),
    '/api/device-logs': unsupported501('/api/device-logs'),
    '/api/users-sessions': unsupported501('/api/users-sessions'),
  }, extra);
}

const TVT_CELESTIAL_FULL = {
  id: 'tvt-cel-full',
  name: 'TVT Celestial 16ch Admin',
  host: '192.168.10.200',
  port: 80,
  vendor: 'tvt',
  username: 'admin',
  password: ['fixture', 'tvt', 'admin'].join('-'),
  serialNumber: 'TVT-CEL-0816B2-001',
  isNvr: true,
};

const TVT_CELESTIAL_ONVIF_ONLY = {
  id: 'tvt-cel-onvif',
  name: 'TVT Celestial 16ch ONVIF',
  host: '192.168.10.201',
  port: 80,
  vendor: 'tvt',
  username: 'rtsp',
  password: ['fixture', 'tvt', 'rtsp'].join('-'),
  serialNumber: 'TVT-CEL-0816B2-002',
  isNvr: true,
};

const XMEYE_4_2_NVR = {
  id: 'xm-42-nvr',
  name: 'XMEye NBD80N32RA-KL-V3',
  host: '192.168.77.2',
  port: 34567,
  vendor: 'xiongmai',
  username: 'admin',
  password: ['fixture', 'xm', 'nvr'].join('-'),
  serialNumber: 'xm42nbd80n32ra001',
  isNvr: true,
};

function makeNvrChannels(count, prefix, opts = {}) {
  return Array.from({ length: count }, (_, i) => ({
    channel: i,
    name: i === count - 1 && opts.lastName ? opts.lastName : `${prefix} ${String(i + 1).padStart(2, '0')}`,
    address: `192.168.${opts.subnet || 10}.${101 + i}`,
    port: opts.port || 80,
    enable: true,
  }));
}

function buildTvtCelestialFullOverrides(extra = {}) {
  const motionGrid = buildMotionGrid(18, 22, false);
  motionGrid[0][0] = true;
  motionGrid[2][3] = true;

  const unsupported501 = name => route => route.fulfill({
    status: 501,
    contentType: 'application/json',
    body: JSON.stringify({ error: `tvt does not support ${name}` }),
  });

  const remoteChans = makeNvrChannels(16, 'Celestial Cam', { subnet: 10, port: 80, lastName: 'Rear Yard Ch16' });

  return Object.assign({
    '/api/cameras': [TVT_CELESTIAL_FULL, TVT_CELESTIAL_ONVIF_ONLY, XMEYE_4_2_NVR],
    '/api/nvr/channels': { channels: remoteChans },
    '/api/probe': {
      streams: Array.from({ length: 16 }, (_, i) => ({
        channel: i + 1, stream: 0, width: 2560, height: 1440, fps: 25,
        compression: 'H.265', profile: 'Main', audioCodec: 'G.711A',
        audioEnable: true, smartCodec: false, gop: 50, bitrateKbps: 3072,
        bitrateMode: 'CBR', name: remoteChans[i].name, osdLines: [remoteChans[i].name],
      })),
      serialNumber: TVT_CELESTIAL_FULL.serialNumber,
      port: 80,
    },
    '/api/fps-capability': { currentFps: 25, maxFps: 25, source: 'capability' },
    '/api/osd-config': {
      channelName: 'Celestial Cam 01',
      showName: true,
      nameX: 16,
      nameY: 512,
      showDateTime: true,
      osdX: 16,
      osdY: 16,
      osdType: 4,
      showWeek: true,
      hour12: false,
      osdAttrib: 4,
      logoOverlay: { supported: true, enabled: true, x: 560, y: 16, width: 120, height: 32 },
      watermarkSupported: true,
      watermarkEnabled: true,
      watermarkText: 'CELESTIAL-AU',
      timeFormat: 'DD-MM-YYYY',
    },
    '/api/privacy-mask': {
      enabled: true,
      maxZones: 4,
      canvasW: 704,
      canvasH: 576,
      zones: [{ x: 32, y: 48, w: 140, h: 96 }],
    },
    '/api/picture': {
      color: { Brightness: 52, Contrast: 54, Saturation: 50, Sharpness: 60, Hue: 50 },
      options: {
        Flip: false,
        Mirror: false,
        DayNightColor: 'Auto',
        WDREnable: 'On',
        WideDynamicRange: 50,
        BacklightMode: 'Off',
        AntiFlicker: '50Hz',
        WhiteBalance: 'Auto',
        NoiseReduceMode: 'Auto',
        NoiseReduceLevel: 45,
      },
      caps: {
        colorMax: 100,
        SetColor: 'true',
        Sharpness: 'true',
        Flip: 'true',
        Mirror: 'true',
        DayNightColor: 'true',
        WDREnable: 'true',
        BacklightMode: 'true',
        AntiFlicker: 'true',
        WhiteBalance: 'true',
        NoiseReduceMode: 'true',
      },
    },
    '/api/audio': {
      vendor: 'tvt',
      mainAudioEnabled: true,
      mainAudioCodec: 'G.711A',
      subAudioEnabled: false,
      subAudioCodec: 'G.711U',
      micInputType: 0,
      inputType: 'Mic',
      micVolume: 78,
      noiseFilter: true,
      noiseReduction: true,
      speakerVolume: 72,
      talkCodec: 'G.711A',
      supportedAudioCodecs: ['G.711A', 'G.711U', 'AAC'],
    },
    '/api/deterrence': {
      supported: true,
      supportedLight: true,
      supportedSpeaker: true,
      lightOn: false,
      speakerOn: false,
    },
    '/api/motion': {
      enabled: true,
      sensitivity: 4,
      fullScreen: false,
      grid: motionGrid,
      cellCount: 2,
      recordTrigger: true,
      notifyCenter: true,
      audibleWarning: false,
      monitorWarning: true,
      emailWarning: false,
      schedule24x7: true,
      supported: true,
    },
    '/api/smd': {
      enabled: true,
      sensitivity: 'High',
      human: true,
      vehicle: true,
      animal: true,
      supported: true,
    },
    '/api/exceptions': {
      items: [
        { key: 'diskFull', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'diskError', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: true },
        { key: 'nicBroken', monitorWarning: false, audibleWarning: true, notifyCenter: false, email: false },
        { key: 'ipConflict', monitorWarning: true, audibleWarning: false, notifyCenter: true, email: false },
        { key: 'illAccess', monitorWarning: true, audibleWarning: false, notifyCenter: true, email: true },
      ],
    },
    '/api/network': {
      defaultInterface: 'eth0',
      interfaces: {
        eth0: {
          DhcpEnable: false,
          IPAddress: TVT_CELESTIAL_FULL.host,
          SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.10.1',
          DnsServers: ['8.8.8.8', '1.1.1.1'],
          PhysicalAddress: '00:18:ae:16:08:01',
          MTU: 1500,
        },
      },
    },
    '/api/wifi': unsupported501('/api/wifi'),
    '/api/ezviz-cloud': {
      enabled: true,
      online: true,
      devStatus: 1,
      domain: 'nat.autonat.com',
      enableTiming: false,
      hasVerifCode: true,
      cloudType: 'tvt_p2p',
    },
    '/api/network-advanced': {
      rtspPort: 554,
      httpPort: 80,
      httpsPort: 443,
      sdkPort: 6036,
      mtu: 1500,
      upnpEnabled: true,
      natEnabled: true,
      rebootRequiredOnPortChange: true,
      upnpMappings: [{ serviceName: 'HTTP', protocol: 'TCP', innerPort: 80, outerPort: 8080, status: 'OK' }],
    },
    '/api/security': {
      deviceName: 'NVR-0816B2-16P',
      loginLockEnabled: true,
      onvifEnabled: true,
      cgiEnabled: true,
      sshEnabled: false,
      telnetEnabled: false,
      accessFilterEnabled: true,
      accessFilterType: 'BlackAndWhiteList',
      authorityLimited: false,
    },
    '/api/ptz/presets': {
      id: TVT_CELESTIAL_FULL.id,
      channel: 0,
      presets: [
        { index: 1, name: 'Front Gate', enabled: true },
        { index: 120, name: 'Loading Bay', enabled: true },
      ],
    },
    '/api/ptz/imou-extras': {
      supportedSmartTrack: true,
      supportedLensMask: false,
      smartTrack: true,
      lensMask: false,
    },
    '/api/storage': {
      devices: [{
        name: 'SATA-1', state: 'Success',
        details: [{
          path: '/dev/sda', type: 'ReadWrite',
          totalBytes: 4000787030016, usedBytes: 1200000000000,
          isError: false, isNeedFormat: false,
        }],
      }],
    },
    '/api/storage/smart': {
      id: TVT_CELESTIAL_FULL.id,
      disks: [
        {
          name: 'SATA-1',
          model: 'WD40PURZ-85TTDY0',
          serial: 'WD-CEL-001',
          capacityMB: 3815447,
          temperatureC: 42,
          powerOnHours: 8420,
          reallocatedSectors: 0,
          pendingSectors: 0,
          uncorrectableSectors: 0,
          crcErrors: 0,
          health: 'healthy',
          smartSupported: true,
          isSD: false,
          attributes: [],
        },
        {
          name: 'SATA-2',
          model: 'ST4000VX016',
          serial: 'ST-CEL-HOT',
          capacityMB: 3815447,
          temperatureC: 61,
          powerOnHours: 16200,
          reallocatedSectors: 2,
          pendingSectors: 0,
          uncorrectableSectors: 0,
          crcErrors: 1,
          health: 'critical',
          healthReason: 'Nhiệt độ vượt 60°C',
          smartSupported: true,
          isSD: false,
          attributes: [],
        },
      ],
    },
    '/api/system/telemetry': {
      id: TVT_CELESTIAL_FULL.id,
      cpuUsagePercent: 0,
      memoryTotalMB: 0,
      memoryFreeMB: 0,
      memoryUsedPercent: 0,
      uptimeSeconds: 518400,
      serialNumber: TVT_CELESTIAL_FULL.serialNumber,
      deviceType: 'NVR-0816B2-16P',
      firmwareVersion: '1.4.8',
      authorityLimited: false,
    },
    '/api/record-schedule': {
      enabled: true,
      mode: 'continuous',
      audioRec: true,
      preRecord: 2,
      recordDelay: 2,
      recycleRecord: true,
      quota: { supported: false, picRatio: 0, recRatio: 100 },
      workState: { recording: true, signalOk: true, bitrateKbps: 3072, clientLinks: 2, diskStatus: 0, diskVolumeMB: 3815447, diskFreeMB: 1800000 },
    },
    '/api/nvr/channels/live': {
      id: TVT_CELESTIAL_FULL.id,
      totalChannels: 16,
      activeChannels: 2,
      channels: [
        { channel: 0, name: 'Front Door <img src=x onerror=alert(1)>', ip: '192.168.10.101', port: 80, protocol: 'TVT', vendor: 'TVT', username: 'admin', poe: true, status: 'Connected', online: true, bitRateKbps: 3072 },
        { channel: 15, name: 'Rear Yard Ch16', ip: '192.168.10.116', port: 80, protocol: 'ONVIF', vendor: 'Secuvision', username: 'admin', poe: true, status: 'Connected', online: true, bitRateKbps: 2048 },
        { channel: 2, name: '', ip: '', port: 0, protocol: '', vendor: '', username: '', status: 'Unconfigured', online: false, bitRateKbps: 0 },
      ],
    },
    '/api/nvr/channels/discover': {
      id: TVT_CELESTIAL_FULL.id,
      devices: [{ ip: '192.168.10.150', port: 80, vendor: 'TVT', model: 'TD-9442S4', mac: '00:18:ae:aa:bb:cc', protocol: 'TVT' }],
    },
    '/api/nvr/channels/manage': { ok: true },
    '/api/device-logs': {
      id: TVT_CELESTIAL_FULL.id,
      total: 2,
      logs: [
        { time: '2026-12-07 08:30:00', type: 'LogIn', user: 'admin', detail: 'NVMS-9000 XML login' },
        { time: '2026-12-07 09:15:00', type: 'Config', user: 'admin', detail: 'SetChlOSD ch=16' },
      ],
    },
    '/api/users-sessions': {
      id: TVT_CELESTIAL_FULL.id,
      authorityLimited: false,
      users: [
        { id: 1, name: 'admin', group: 'Administrator', memo: 'Root', reserved: true },
        { id: 2, name: 'rtsp', group: 'Operator', memo: 'ONVIF viewer', reserved: false },
      ],
      groups: [{ name: 'Administrator' }, { name: 'Operator' }],
      sessions: [
        { id: 11, name: 'admin', group: 'Administrator', clientAddress: '192.168.10.50', clientType: 'NVMS-9000', loginTime: '2026-12-07 08:30:00' },
      ],
    },
    '/api/users-sessions/user': { ok: true },
    '/api/device-time': {
      currentTime: '2026-12-07 15:00:00',
      ntpEnable: true,
      ntpAddress: 'pool.ntp.org',
      ntpPort: 123,
      updatePeriod: 60,
      timeZone: 11,
      timeZoneDesc: 'EST-10EST,M10.1.0,M4.1.0/3',
      dstEnabled: true,
      dstBiasMin: 60,
    },
    '/api/autoreboot': { enable: true, day: 0, hour: 3, minute: 30 },
    '/api/config/backup': {
      id: TVT_CELESTIAL_FULL.id,
      format: 'tvt-ws-bin',
      sizeBytes: 32768,
      sha256: '11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff',
      sections: ['NetCfgV2', 'ChlOSD', 'Motion', 'DiskMode'],
    },
    '/api/config/restore-safe': { ok: true, preservedTables: ['NetCfgV2', 'NetPortCfg', 'UserList'] },
    '/api/capabilities': {
      vendor: 'tvt',
      resolutions: ['2560x1440', '1920x1080', '704x576'],
      videoCodecs: ['H.265', 'H.264'],
      audioCodecs: ['G.711A', 'G.711U', 'AAC'],
      voiceTalkCodecs: ['G.711A'],
      hasWDR: true,
      hasHLC: true,
      hasSmartIR: true,
      hasPrivacyMask: true,
      hasLogoOverlay: true,
      showStringNumber: 4,
      ptzSupported: true,
      maxPresets: 255,
      maxPTZSpeed: 8,
      eventTypes: ['Motion', 'ObjectFilter', 'DiskFull'],
      supportsSMD: true,
      supportsDeterrenceLight: true,
      supportsDeterrenceSpeaker: true,
      supportsImouSmartTrack: true,
      supportsImouLensMask: false,
      supportsSMART: true,
      supportsNVRChannels: true,
      supportsAuditLogs: true,
      supportsUsersSessions: true,
      supportsRecordSchedule: true,
      supportsSecurity: true,
      supportsExceptions: true,
    },
  }, extra);
}

function buildTvtCelestialOnvifOnlyOverrides(extra = {}) {
  const denied403 = name => route => route.fulfill({
    status: 403,
    contentType: 'application/json',
    body: JSON.stringify({ error: `tvt ${name}: camera: device account lacks required privileges (NVMS XML admin required)` }),
  });
  const unsupported501 = name => route => route.fulfill({
    status: 501,
    contentType: 'application/json',
    body: JSON.stringify({ error: `tvt does not support ${name}` }),
  });

  const remoteChans = makeNvrChannels(16, 'ONVIF Cam', { subnet: 10, port: 80, lastName: 'Rear Yard Ch16' });

  return Object.assign({
    '/api/cameras': [TVT_CELESTIAL_ONVIF_ONLY, TVT_CELESTIAL_FULL],
    '/api/nvr/channels': { channels: remoteChans },
    '/api/probe': {
      streams: Array.from({ length: 16 }, (_, i) => ({
        channel: i + 1, stream: 0, width: 1920, height: 1080, fps: 20,
        compression: 'H.265', profile: 'Main', audioCodec: 'G.711A',
        audioEnable: false, smartCodec: false, gop: 40, bitrateKbps: 2048,
        bitrateMode: 'CBR', name: remoteChans[i].name, osdLines: [remoteChans[i].name],
      })),
      serialNumber: TVT_CELESTIAL_ONVIF_ONLY.serialNumber,
      port: 80,
    },
    '/api/fps-capability': { currentFps: 20, maxFps: 25, source: 'capability' },
    '/api/osd-config': (route, url) => {
      const ch = parseInt(url.searchParams.get('channel') || '0', 10);
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          channelName: ch === 15 ? 'Rear Yard Ch16' : `ONVIF Cam ${String(ch + 1).padStart(2, '0')}`,
          showName: true,
          nameX: 16,
          nameY: 512,
          showDateTime: true,
          osdX: 16,
          osdY: 16,
          osdType: 4,
          showWeek: true,
          hour12: false,
          osdAttrib: 4,
          logoOverlay: { supported: false, enabled: false },
          watermarkSupported: false,
        }),
      });
    },
    '/api/privacy-mask': denied403('privacy-mask'),
    '/api/picture': {
      color: { Brightness: 50, Contrast: 50, Saturation: 50, Sharpness: 50 },
      options: { DayNightColor: 'Auto', BacklightMode: 'Off' },
      caps: { colorMax: 100, SetColor: 'true', Sharpness: 'true', DayNightColor: 'true', BacklightMode: 'true' },
    },
    '/api/audio': denied403('audio'),
    '/api/deterrence': denied403('deterrence'),
    '/api/motion': denied403('motion'),
    '/api/smd': denied403('smd'),
    '/api/exceptions': denied403('exceptions'),
    '/api/network': {
      defaultInterface: 'eth0',
      interfaces: {
        eth0: {
          DhcpEnable: false,
          IPAddress: TVT_CELESTIAL_ONVIF_ONLY.host,
          SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.10.1',
          DnsServers: ['8.8.8.8'],
          PhysicalAddress: '00:18:ae:16:08:02',
          MTU: 1500,
        },
      },
    },
    '/api/wifi': unsupported501('/api/wifi'),
    '/api/ezviz-cloud': denied403('p2p-cloud'),
    '/api/network-advanced': {
      rtspPort: 554,
      httpPort: 80,
      httpsPort: 443,
      sdkPort: 6036,
      mtu: 1500,
      upnpEnabled: false,
      authorityLimited: true,
    },
    '/api/security': denied403('security'),
    '/api/ptz/presets': {
      id: TVT_CELESTIAL_ONVIF_ONLY.id,
      channel: 0,
      presets: [{ index: 1, name: 'ONVIF Home', enabled: true }],
    },
    '/api/ptz/imou-extras': denied403('smarttrack'),
    '/api/storage': denied403('storage'),
    '/api/storage/smart': denied403('storage-smart'),
    '/api/record-schedule': denied403('record-schedule'),
    '/api/system/telemetry': {
      id: TVT_CELESTIAL_ONVIF_ONLY.id,
      cpuUsagePercent: 0,
      memoryTotalMB: 0,
      memoryFreeMB: 0,
      memoryUsedPercent: 0,
      uptimeSeconds: 0,
      serialNumber: TVT_CELESTIAL_ONVIF_ONLY.serialNumber,
      deviceType: 'NVR-0816B2-16P',
      firmwareVersion: '1.4.8',
      authorityLimited: true,
    },
    '/api/nvr/channels/live': {
      id: TVT_CELESTIAL_ONVIF_ONLY.id,
      totalChannels: 16,
      activeChannels: 16,
      authorityLimited: true,
      channels: [
        { channel: 0, name: 'ONVIF Cam 01', ip: '', port: 0, protocol: 'ONVIF', vendor: 'TVT', status: 'Connected', online: true },
        { channel: 15, name: 'Rear Yard Ch16', ip: '', port: 0, protocol: 'ONVIF', vendor: 'TVT', status: 'Connected', online: true },
      ],
    },
    '/api/device-logs': denied403('device-logs'),
    '/api/users-sessions': {
      id: TVT_CELESTIAL_ONVIF_ONLY.id,
      authorityLimited: true,
      users: [{ id: 1, name: 'rtsp', group: 'Operator', memo: 'ONVIF only', reserved: false }],
      groups: [{ name: 'Operator' }],
      sessions: [],
    },
    '/api/device-time': {
      currentTime: '2026-12-07 18:30:00',
      ntpEnable: true,
      ntpAddress: 'au.pool.ntp.org',
      ntpPort: 123,
      updatePeriod: 60,
      timeZone: 11,
      timeZoneDesc: 'EST-10EST,M10.1.0,M4.1.0/3 (AEDT UTC+11)',
      dstEnabled: true,
      dstBiasMin: 60,
    },
    '/api/autoreboot': denied403('autoreboot'),
    '/api/config/backup': denied403('config-backup'),
    '/api/config/restore-safe': denied403('config-restore-safe'),
    '/api/capabilities': {
      vendor: 'tvt',
      resolutions: ['1920x1080', '704x576'],
      videoCodecs: ['H.265', 'H.264'],
      audioCodecs: ['G.711A'],
      hasWDR: false,
      hasHLC: false,
      hasSmartIR: false,
      hasPrivacyMask: false,
      hasLogoOverlay: false,
      ptzSupported: true,
      maxPresets: 255,
      maxPTZSpeed: 8,
      supportsImouSmartTrack: false,
      supportsNVRChannels: true,
      supportsUsersSessions: true,
      supportsSMART: false,
      supportsSMD: false,
      supportsAuditLogs: false,
      supportsRecordSchedule: false,
      supportsSecurity: false,
      supportsExceptions: false,
    },
  }, extra);
}

function buildXmeye42NvrOverrides(extra = {}) {
  const motionGrid = buildMotionGrid(18, 22, false);
  motionGrid[1][2] = true;
  motionGrid[4][5] = true;

  const unsupported501 = name => route => route.fulfill({
    status: 501,
    contentType: 'application/json',
    body: JSON.stringify({ error: `xiongmai does not support ${name}` }),
  });

  const remoteChans = makeNvrChannels(32, 'XM IPC', { subnet: 77, port: 34567 });

  return Object.assign({
    '/api/cameras': [XMEYE_4_2_NVR, TVT_CELESTIAL_FULL],
    '/api/nvr/channels': { channels: remoteChans },
    '/api/probe': {
      streams: [
        {
          channel: 1, stream: 0, width: 2560, height: 1440, fps: 20,
          compression: 'H.265', profile: 'Main', audioCodec: 'G.711A',
          audioEnable: true, smartCodec: false, gop: 40, bitrateKbps: 2048,
          bitrateMode: 'CBR', name: 'XM IPC 01', osdLines: ['XM IPC 01'],
        },
      ],
      serialNumber: XMEYE_4_2_NVR.serialNumber,
      port: 34567,
    },
    '/api/fps-capability': { currentFps: 20, maxFps: 25, source: 'capability' },
    '/api/osd-config': {
      channelName: 'XM IPC 01',
      showName: true,
      nameX: 32,
      nameY: 512,
      showDateTime: true,
      osdX: 32,
      osdY: 24,
      osdType: 0,
      showWeek: true,
      hour12: false,
      osdAttrib: 4,
      logoOverlay: { supported: false, enabled: false },
      watermarkSupported: false,
      fontSize: 32,
      timeFormat: 'YYYY-MM-DD',
    },
    '/api/privacy-mask': {
      enabled: true,
      maxZones: 4,
      canvasW: 704,
      canvasH: 576,
      zones: [{ x: 64, y: 80, w: 128, h: 96 }],
    },
    '/api/picture': {
      color: { Brightness: 50, Contrast: 50, Saturation: 50, Hue: 50, Sharpness: 50 },
      options: { Flip: false, Mirror: false, DayNightColor: 'Auto', WhiteBalance: 'Auto', AntiFlicker: '50Hz' },
      caps: { colorMax: 100, SetColor: 'true', Sharpness: 'true', Flip: 'true', Mirror: 'true' },
    },
    '/api/audio': {
      vendor: 'xiongmai',
      mainAudioEnabled: true,
      mainAudioCodec: 'G.711A',
      subAudioEnabled: true,
      subAudioCodec: 'G.711A',
      micInputType: 0,
      micVolume: 70,
      noiseFilter: false,
      speakerVolume: 80,
      talkCodec: 'G.711A',
      supportedAudioCodecs: ['G.711A', 'G.711U', 'AAC'],
    },
    '/api/deterrence': {
      supported: false,
      supportedLight: false,
      supportedSpeaker: false,
      lightOn: false,
      speakerOn: false,
    },
    '/api/motion': {
      enabled: true,
      sensitivity: 4,
      fullScreen: false,
      grid: motionGrid,
      cellCount: 2,
      recordTrigger: true,
      notifyCenter: true,
      audibleWarning: false,
      monitorWarning: true,
      emailWarning: false,
      schedule24x7: true,
      supported: true,
    },
    '/api/smd': {
      enabled: true,
      sensitivity: 'Middle',
      human: true,
      vehicle: true,
      animal: false,
      supported: true,
      tableName: 'Detect.Analyze.[0]',
    },
    '/api/exceptions': {
      items: [
        { key: 'diskFull', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'diskError', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'nicBroken', monitorWarning: false, audibleWarning: true, notifyCenter: false, email: false },
        { key: 'ipConflict', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'illAccess', monitorWarning: false, audibleWarning: false, notifyCenter: false, email: false },
      ],
    },
    '/api/network': {
      defaultInterface: 'eth0',
      interfaces: {
        eth0: {
          DhcpEnable: false,
          IPAddress: XMEYE_4_2_NVR.host,
          SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.77.1',
          DnsServers: ['8.8.8.8', '1.1.1.1'],
          PhysicalAddress: '00:12:17:42:00:02',
          MTU: 1500,
        },
      },
    },
    '/api/wifi': { supported: false },
    '/api/ezviz-cloud': {
      enabled: true,
      online: true,
      devStatus: 1,
      status: 'Conneted',
      domain: 'xmeye.net',
      enableTiming: true,
      hasVerifCode: false,
      cloudType: 'xmeye_p2p',
    },
    '/api/network-advanced': {
      rtspPort: 554,
      httpPort: 80,
      sdkPort: 34567,
      mtu: 1500,
      upnpEnabled: true,
      natEnabled: false,
      rebootRequiredOnPortChange: true,
      upnpMappings: [],
    },
    '/api/security': {
      deviceName: 'NBD80N32RA-KL-V3',
      loginLockEnabled: true,
      onvifEnabled: true,
      cgiEnabled: true,
      sshEnabled: false,
      telnetEnabled: false,
      accessFilterEnabled: true,
      accessFilterType: 'NetIPFilter',
      authorityLimited: false,
    },
    '/api/ptz/presets': {
      id: XMEYE_4_2_NVR.id,
      channel: 0,
      presets: [
        { index: 1, name: 'Gate', enabled: true },
        { index: 200, name: 'Yard', enabled: true },
      ],
    },
    // MUST NEVER be called by UI on vendor="xiongmai" (501 trap catches stray calls!).
    '/api/ptz/imou-extras': unsupported501('/api/ptz/imou-extras'),
    '/api/storage': {
      devices: [{
        name: 'HDD-0', state: 'Success',
        details: [{
          path: 'Part-0', type: 'ReadWrite',
          totalBytes: 6001175126016, usedBytes: 2400000000000,
          isError: false, isNeedFormat: false,
        }],
      }],
    },
    '/api/storage/smart': {
      id: XMEYE_4_2_NVR.id,
      disks: [{
        name: 'HDD-0',
        model: 'XMEye SATA Partition',
        serial: '',
        capacityMB: 5723166,
        usedMB: 2288818,
        temperatureC: 0,
        powerOnHours: 0,
        reallocatedSectors: 0,
        pendingSectors: 0,
        uncorrectableSectors: 0,
        crcErrors: 0,
        health: 'healthy',
        healthReason: 'Đọc/Ghi (DirverType=0, Status=Normal)',
        smartSupported: false,
        isSD: false,
        attributes: [],
      }],
    },
    '/api/system/telemetry': {
      id: XMEYE_4_2_NVR.id,
      cpuUsagePercent: 0,
      memoryTotalMB: 0,
      memoryFreeMB: 0,
      memoryUsedPercent: 0,
      uptimeSeconds: 172800,
      serialNumber: XMEYE_4_2_NVR.serialNumber,
      deviceType: 'NBD80N32RA-KL-V3',
      firmwareVersion: 'V4.03.R11.C6380258.12201.140000',
      authorityLimited: false,
    },
    '/api/record-schedule': {
      enabled: true,
      mode: 'continuous',
      audioRec: true,
      preRecord: 1,
      recordDelay: 2,
      recycleRecord: true,
      packetLength: 60,
      quota: { supported: false, picRatio: 0, recRatio: 100 },
      workState: { recording: true, signalOk: true, bitrateKbps: 2048, clientLinks: 1, diskStatus: 0, diskVolumeMB: 5723166, diskFreeMB: 3434348 },
    },
    '/api/nvr/channels/live': {
      id: XMEYE_4_2_NVR.id,
      totalChannels: 32,
      activeChannels: 10,
      channels: [
        { channel: 0, name: 'XM IPC 01 <script>alert(1)</script>', ip: '192.168.77.101', port: 34567, protocol: 'NETIP', vendor: 'Xiongmai', username: 'admin', status: 'Connected', online: true, bitRateKbps: 2048 },
        { channel: 1, name: 'XM IPC 02', ip: '192.168.77.102', port: 34567, protocol: 'NETIP', vendor: 'Xiongmai', username: 'admin', status: 'Disconnected', online: false, bitRateKbps: 0 },
        { channel: 2, name: '', ip: '', port: 0, protocol: '', vendor: '', username: '', status: 'Unconfigured', online: false, bitRateKbps: 0 },
      ],
    },
    '/api/nvr/channels/discover': {
      id: XMEYE_4_2_NVR.id,
      devices: [{ ip: '192.168.77.120', port: 34567, vendor: 'xiongmai', model: 'IPC_NT98520_50N20-4L', mac: '00:12:17:99:88:77', protocol: 'NETIP' }],
    },
    '/api/nvr/channels/manage': { ok: true },
    '/api/device-logs': {
      id: XMEYE_4_2_NVR.id,
      total: 2,
      logs: [
        { time: '2026-12-07 09:00:00', type: 'LogIn', user: 'admin', detail: 'Sofia TCP 34567' },
        { time: '2026-12-07 09:45:00', type: 'SaveConfig', user: 'admin', detail: 'Detect.MotionDetect.[0]' },
      ],
    },
    '/api/users-sessions': {
      id: XMEYE_4_2_NVR.id,
      authorityLimited: true,
      users: [
        { id: 1, name: 'admin', group: 'admin', memo: 'Default admin', reserved: true },
        { id: 2, name: 'nvruser', group: 'user', memo: 'IPC viewer', reserved: false },
      ],
      groups: [{ name: 'admin' }, { name: 'user' }],
      sessions: [
        { id: 7, name: 'admin', group: 'admin', clientAddress: '192.168.77.10', clientType: 'Sofia', loginTime: '2026-12-07 09:00:00' },
      ],
    },
    '/api/device-time': {
      currentTime: '2026-12-07 14:00:00',
      ntpEnable: true,
      ntpAddress: 'pool.ntp.org',
      ntpPort: 123,
      updatePeriod: 60,
      timeZone: 7,
      timeZoneDesc: 'UTC+07:00',
      dstEnabled: false,
      dstBiasMin: 60,
    },
    '/api/autoreboot': { enable: true, day: 2, hour: 3, minute: 0 },
    '/api/config/backup': {
      id: XMEYE_4_2_NVR.id,
      format: 'xmeye-json',
      sizeBytes: 18432,
      sha256: 'abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789',
      sections: ['NetCommon', 'AVEnc.VideoColor', 'Detect.MotionDetect', 'Record'],
    },
    '/api/config/restore-safe': { ok: true, preservedTables: ['NetCommon', 'NetWork.Wifi', 'Users'] },
    '/api/capabilities': {
      vendor: 'xiongmai',
      resolutions: ['2560x1440', '1920x1080', '704x576'],
      videoCodecs: ['H.265', 'H.264'],
      audioCodecs: ['G.711A', 'G.711U'],
      voiceTalkCodecs: ['G.711A'],
      hasWDR: true,
      hasHLC: false,
      hasSmartIR: false,
      hasPrivacyMask: true,
      hasLogoOverlay: false,
      showStringNumber: 2,
      ptzSupported: true,
      maxPresets: 255,
      maxPTZSpeed: 8,
      eventTypes: ['MotionDetect', 'PEA', 'NetIPConflict'],
      supportsSMD: true,
      supportsDeterrenceLight: false,
      supportsDeterrenceSpeaker: false,
      supportsImouSmartTrack: false,
      supportsImouLensMask: false,
      supportsSMART: false,
      supportsNVRChannels: true,
      supportsAuditLogs: true,
      supportsUsersSessions: true,
      supportsRecordSchedule: true,
      supportsSecurity: true,
      supportsExceptions: true,
    },
  }, extra);
}

/* ==========================================================================
 * Wave 1 Pure-Go 5-Vendor Fixtures:
 *   Tiandy, Raysharp, Uniview / Uniarch, TP-Link VIGI & Tapo, Generic ONVIF
 * ========================================================================== */

const MOCK_WAVE1_CRED = ['fixture', 'wave1', 'cred'].join('-');

const TIANDY_TCR3440_NVR = {
  id: 'tiandy-nvr-1',
  name: 'Tiandy TC-R3440 NVR',
  host: '192.168.10.21',
  port: 80,
  vendor: 'tiandy',
  username: 'admin',
  password: MOCK_WAVE1_CRED,
  serialNumber: 'TD3440NVR00001',
  isNvr: true,
};

const RAYSHARP_N10256_AI = {
  id: 'raysharp-nvr-1',
  name: 'Raysharp N10256N AI',
  host: '192.168.1.9',
  port: 80,
  vendor: 'raysharp',
  username: 'admin',
  password: MOCK_WAVE1_CRED,
  serialNumber: 'RSN10256N00009',
  isNvr: true,
};

const UNIVIEW_IPC212_LAPI = {
  id: 'uniview-ipc-1',
  name: 'Uniview IPC2124LE',
  host: '192.168.10.31',
  port: 80,
  vendor: 'uniview',
  username: 'admin',
  password: MOCK_WAVE1_CRED,
  serialNumber: 'UNV2124LE00031',
  isNvr: false,
};

const TPLINK_TAPO_C520WS = {
  id: 'tplink-tapo-1',
  name: 'TP-Link Tapo C520WS',
  host: '192.168.10.41',
  port: 443,
  vendor: 'tplink',
  username: 'admin',
  password: MOCK_WAVE1_CRED,
  serialNumber: 'TPLK520WS00041',
  isNvr: false,
};

const ONVIF_HEROSPEED_OEM = {
  id: 'onvif-oem-1',
  name: 'HeroSpeed Longse ONVIF',
  host: '192.168.77.146',
  port: 80,
  vendor: 'onvif',
  username: 'admin',
  password: MOCK_WAVE1_CRED,
  serialNumber: 'HSONVIF000146',
  isNvr: false,
};

const WAVE1_CAMERAS = [
  TIANDY_TCR3440_NVR,
  RAYSHARP_N10256_AI,
  UNIVIEW_IPC212_LAPI,
  TPLINK_TAPO_C520WS,
  ONVIF_HEROSPEED_OEM,
];

function statusRoute(status, error) {
  return route => route.fulfill({
    status,
    contentType: 'application/json',
    body: JSON.stringify({ error }),
  });
}

function buildTiandyNvrOverrides(extra = {}) {
  const motionGrid = buildMotionGrid(18, 22, false);
  motionGrid[0][0] = true;
  motionGrid[3][4] = true;
  const chans = makeNvrChannels(8, 'Tiandy PoE', { subnet: 10, port: 80 });
  return Object.assign({
    '/api/cameras': WAVE1_CAMERAS,
    '/api/nvr/channels': { channels: chans },
    '/api/probe': {
      streams: Array.from({ length: 8 }, (_, i) => ({
        channel: i + 1, stream: 0, width: 2560, height: 1440, fps: 25,
        compression: 'H.265', profile: 'Main', audioCodec: 'G.711A',
        audioEnable: true, smartCodec: true, gop: 50, bitrateKbps: 2048,
        bitrateMode: 'CBR', name: chans[i].name, osdLines: [chans[i].name],
      })),
      serialNumber: TIANDY_TCR3440_NVR.serialNumber,
    },
    '/api/osd-config': {
      channelName: 'Tiandy PoE 01', showName: true, nameX: 48, nameY: 512,
      showDateTime: true, osdX: 48, osdY: 32, osdType: 0, showWeek: true,
      hour12: false, osdAttrib: 4, canvasW: 704, canvasH: 576,
      logoOverlay: { supported: true, enabled: false, x: 16, y: 16, width: 64, height: 32 },
      watermarkSupported: false,
    },
    '/api/privacy-mask': {
      enabled: true, maxZones: 4, canvasW: 704, canvasH: 576,
      zones: [{ x: 100, y: 100, w: 120, h: 80 }],
    },
    '/api/picture': {
      color: { Brightness: 52, Contrast: 50, Saturation: 55, Hue: 50, Sharpness: 48 },
      options: { Flip: false, Mirror: false, WDREnable: 1, NoiseReduceMode: 1, DayNightColor: 2 },
      caps: { colorMax: 100, SetColor: 'true', Sharpness: 'true', Flip: 'true', Mirror: 'true' },
    },
    '/api/audio': {
      vendor: 'tiandy', mainAudioEnabled: true, mainAudioCodec: 'G.711A',
      subAudioEnabled: true, subAudioCodec: 'G.711A', micVolume: 65,
      speakerVolume: 75, supportedAudioCodecs: ['G.711A', 'G.711U', 'AAC'],
    },
    '/api/deterrence': {
      supported: true, supportedLight: true, supportedSpeaker: true,
      lightOn: false, speakerOn: false,
    },
    '/api/motion': {
      enabled: true, sensitivity: 4, fullScreen: false, grid: motionGrid,
      cellCount: 2, recordTrigger: true, notifyCenter: true, schedule24x7: true, supported: true,
    },
    '/api/smd': {
      enabled: true, sensitivity: 'Middle', human: true, vehicle: true, animal: false, supported: true,
    },
    '/api/exceptions': {
      items: [
        { key: 'diskFull', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'diskError', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'nicBroken', monitorWarning: true, audibleWarning: false, notifyCenter: true, email: false },
        { key: 'ipConflict', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'illAccess', monitorWarning: true, audibleWarning: false, notifyCenter: false, email: false },
      ],
    },
    '/api/network': {
      defaultInterface: 'eth0',
      interfaces: {
        eth0: {
          DhcpEnable: false, IPAddress: TIANDY_TCR3440_NVR.host, SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.10.1', DnsServers: ['8.8.8.8', '1.1.1.1'],
          PhysicalAddress: '00:22:33:44:55:21', MTU: 1500,
        },
      },
    },
    '/api/wifi': { supported: false },
    '/api/ezviz-cloud': {
      enabled: true, online: true, status: 'Online', domain: 'easylive.tiandy.com',
      enableTiming: false, hasVerifCode: false,
    },
    '/api/network-advanced': {
      rtspPort: 554, httpPort: 80, httpsPort: 443, sdkPort: 3001, mtu: 1500,
      upnpEnabled: true, natEnabled: false, upnpMappings: [],
    },
    '/api/security': {
      deviceName: 'TC-R3440', loginLockEnabled: true, onvifEnabled: true,
      cgiEnabled: true, sshEnabled: false, telnetEnabled: false, accessFilterEnabled: true,
    },
    '/api/ptz/presets': {
      id: TIANDY_TCR3440_NVR.id, channel: 0,
      presets: [{ index: 1, name: 'Cổng chính' }, { index: 256, name: 'Góc kho' }],
    },
    '/api/ptz/imou-extras': { supportedSmartTrack: false, supportedLensMask: false, smartTrack: false, lensMask: false },
    '/api/storage': {
      devices: [{
        name: 'HDD-1', state: 'Success',
        details: [{ path: 'SATA-1', type: 'ReadWrite', totalBytes: 4000787030016, usedBytes: 1200000000000, isError: false, isNeedFormat: false }],
      }],
    },
    '/api/storage/smart': {
      id: TIANDY_TCR3440_NVR.id,
      disks: [{
        name: 'HDD-1', model: 'WD40PURZ', serial: 'WD-TD-001', capacityMB: 3815447, usedMB: 1144409,
        temperatureC: 39, powerOnHours: 1200, reallocatedSectors: 0, pendingSectors: 0,
        uncorrectableSectors: 0, crcErrors: 0, health: 'healthy', healthReason: 'SMART OK', smartSupported: true, isSD: false, attributes: [],
      }],
    },
    '/api/system/telemetry': {
      id: TIANDY_TCR3440_NVR.id, cpuUsagePercent: 28, memoryTotalMB: 1024, memoryFreeMB: 512,
      memoryUsedPercent: 50, uptimeSeconds: 259200, serialNumber: TIANDY_TCR3440_NVR.serialNumber,
      deviceType: 'TC-R3440', firmwareVersion: 'NVSS_V26.2',
    },
    '/api/record-schedule': {
      enabled: true, mode: 'continuous', audioRec: true, preRecord: 5, recordDelay: 10, recycleRecord: true,
      quota: { supported: false, picRatio: 0, recRatio: 100 },
      workState: { recording: true, signalOk: true, bitrateKbps: 2048, clientLinks: 1, diskStatus: 0, diskVolumeMB: 3815447, diskFreeMB: 2671038 },
    },
    '/api/nvr/channels/live': {
      id: TIANDY_TCR3440_NVR.id, totalChannels: 8, activeChannels: 2,
      channels: [
        { channel: 0, name: 'Tiandy PoE 01', ip: '192.168.10.101', port: 80, protocol: 'Tiandy', vendor: 'Tiandy', username: 'admin', poe: true, status: 'Connected', online: true, bitRateKbps: 2048 },
        { channel: 1, name: 'Tiandy PoE 02', ip: '192.168.10.102', port: 80, protocol: 'ONVIF', vendor: 'Tiandy', username: 'admin', poe: true, status: 'Connected', online: true, bitRateKbps: 1536 },
      ],
    },
    '/api/device-logs': {
      id: TIANDY_TCR3440_NVR.id, total: 1,
      logs: [{ time: '2026-12-07 10:00:00', type: 'LogIn', user: 'admin', detail: 'SessionCheck/Logon' }],
    },
    '/api/users-sessions': {
      id: TIANDY_TCR3440_NVR.id, authorityLimited: false,
      users: [{ id: 1, name: 'admin', group: 'Administrator', memo: 'Root', reserved: true }],
      groups: [{ name: 'Administrator' }, { name: 'Operator' }],
      sessions: [{ id: 1, name: 'admin', group: 'Administrator', clientAddress: '192.168.10.5', clientType: 'HTTP', loginTime: '2026-12-07 10:00:00' }],
    },
    '/api/device-time': {
      currentTime: '2026-12-07 16:00:00', ntpEnable: true, ntpAddress: 'pool.ntp.org',
      ntpPort: 123, updatePeriod: 60, timeZone: 7, timeZoneDesc: 'CST+7:00:00', dstEnabled: false,
    },
    '/api/autoreboot': { enable: true, day: 1, hour: 3, minute: 30 },
    '/api/config/backup': {
      id: TIANDY_TCR3440_NVR.id, format: 'tiandy-box', sizeBytes: 40960,
      sha256: '111122223333444455556666777788889999aaaabbbbccccddddeeeeffff0000', sections: ['System', 'Network', 'Streaming'],
    },
    '/api/config/restore-safe': { ok: true, preservedTables: ['Network'] },
    '/api/capabilities': {
      vendor: 'tiandy', resolutions: ['2560x1440', '1920x1080'], videoCodecs: ['H.265', 'H.264'],
      audioCodecs: ['G.711A', 'G.711U', 'AAC'], hasWDR: true, hasHLC: true, hasSmartIR: true,
      hasPrivacyMask: true, hasLogoOverlay: true, ptzSupported: true, maxPresets: 256, maxPTZSpeed: 8,
      supportsSMD: true, supportsDeterrenceLight: true, supportsDeterrenceSpeaker: true,
      supportsSMART: true, supportsNVRChannels: true, supportsAuditLogs: true, supportsUsersSessions: true,
    },
  }, extra);
}

function buildRaysharpFullOverrides(extra = {}) {
  const motionGrid = buildMotionGrid(18, 22, false);
  motionGrid[1][2] = true;
  const chans = makeNvrChannels(4, 'Raysharp Cam', { subnet: 1, port: 80 });
  return Object.assign({
    '/api/cameras': WAVE1_CAMERAS,
    '/api/nvr/channels': { channels: chans },
    '/api/probe': {
      streams: Array.from({ length: 4 }, (_, i) => ({
        channel: i + 1, stream: 0, width: 2560, height: 1440, fps: 20,
        compression: 'H.265', profile: 'Main', audioCodec: 'G.711A',
        audioEnable: true, smartCodec: false, gop: 40, bitrateKbps: 2048,
        bitrateMode: 'CBR', name: chans[i].name, osdLines: [chans[i].name],
      })),
      serialNumber: RAYSHARP_N10256_AI.serialNumber,
    },
    '/api/osd-config': {
      channelName: 'Raysharp Cam 01', showName: true, nameX: 40, nameY: 500,
      showDateTime: true, osdX: 40, osdY: 24, osdType: 0, showWeek: true,
      hour12: false, osdAttrib: 4, canvasW: 704, canvasH: 576,
      logoOverlay: { supported: false, enabled: false }, watermarkSupported: false,
    },
    '/api/privacy-mask': {
      enabled: true, maxZones: 4, canvasW: 704, canvasH: 576,
      zones: [{ x: 80, y: 90, w: 140, h: 100 }],
    },
    '/api/picture': {
      color: { Brightness: 50, Contrast: 52, Saturation: 50, Hue: 50 },
      options: { Flip: false, Mirror: false, DayNightColor: 1 },
      caps: { colorMax: 100, Flip: 'true', Mirror: 'true' },
    },
    '/api/audio': {
      vendor: 'raysharp', mainAudioEnabled: true, mainAudioCodec: 'G.711A',
      subAudioEnabled: true, subAudioCodec: 'G.711A', micVolume: 70,
      speakerVolume: 80, supportedAudioCodecs: ['G.711A', 'G.711U', 'AAC'],
    },
    '/api/deterrence': {
      supported: true, supportedLight: true, supportedSpeaker: true,
      lightOn: false, speakerOn: false,
    },
    '/api/ai/capabilities': {
      channels: [{
        channel: 0, channelKey: 'CH1',
        abilities: [{ ability: 'PID', category: 'Perimeter', enabled: true, mutualAbility: [] }],
      }],
    },
    '/api/events/list': { events: [], status: { total_events: 0, mqtt_connected: true, mqtt_broker: '127.0.0.1:12369', mqtt_published: 0 } },
    '/api/motion': {
      enabled: true, sensitivity: 5, fullScreen: false, grid: motionGrid,
      cellCount: 1, recordTrigger: true, notifyCenter: true, schedule24x7: true, supported: true,
    },
    '/api/smd': {
      enabled: true, sensitivity: 'High', human: true, vehicle: true, animal: false, supported: true,
    },
    '/api/exceptions': {
      items: [
        { key: 'diskFull', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'diskError', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
      ],
    },
    '/api/network': {
      defaultInterface: 'eth0',
      interfaces: {
        eth0: {
          DhcpEnable: false, IPAddress: RAYSHARP_N10256_AI.host, SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.1.1', DnsServers: ['8.8.8.8'],
          PhysicalAddress: '00:23:63:10:00:09', MTU: 1500,
        },
      },
    },
    '/api/wifi': { supported: false },
    '/api/ezviz-cloud': {
      enabled: true, online: true, status: 'Online', domain: 'p2p.raysharp.cn', enableTiming: false,
    },
    '/api/network-advanced': {
      rtspPort: 554, httpPort: 80, httpsPort: 443, sdkPort: 9000, mtu: 1500, upnpEnabled: true, upnpMappings: [],
    },
    '/api/security': {
      deviceName: 'N10256N', loginLockEnabled: true, onvifEnabled: true,
      cgiEnabled: true, sshEnabled: false, telnetEnabled: false, accessFilterEnabled: true,
    },
    '/api/ptz/presets': {
      id: RAYSHARP_N10256_AI.id, channel: 0,
      presets: [{ index: 1, name: 'Sảnh' }, { index: 255, name: 'Hàng rào' }],
    },
    '/api/ptz/imou-extras': {
      supportedSmartTrack: true, supportedLensMask: true, smartTrack: true, lensMask: false,
    },
    '/api/storage': {
      devices: [{
        name: 'HDD-1', state: 'Success',
        details: [{ path: 'SATA-1', type: 'ReadWrite', totalBytes: 2000398934016, usedBytes: 500000000000, isError: false, isNeedFormat: false }],
      }],
    },
    '/api/storage/smart': {
      id: RAYSHARP_N10256_AI.id,
      disks: [{
        name: 'HDD-1', model: 'ST2000VX015', serial: 'RS-HDD-01', capacityMB: 1907729, usedMB: 476837,
        temperatureC: 37, powerOnHours: 900, reallocatedSectors: 0, pendingSectors: 0,
        uncorrectableSectors: 0, crcErrors: 0, health: 'healthy', healthReason: 'OK', smartSupported: false, isSD: false, attributes: [],
      }],
    },
    '/api/system/telemetry': {
      id: RAYSHARP_N10256_AI.id, cpuUsagePercent: 22, memoryTotalMB: 2048, memoryFreeMB: 1024,
      memoryUsedPercent: 50, uptimeSeconds: 86400, serialNumber: RAYSHARP_N10256_AI.serialNumber,
      deviceType: 'N10256N', firmwareVersion: 'V8.2.3-202509',
    },
    '/api/record-schedule': {
      enabled: true, mode: 'continuous', audioRec: true, preRecord: 5, recordDelay: 10, recycleRecord: true,
      quota: { supported: false, picRatio: 0, recRatio: 100 },
      workState: { recording: true, signalOk: true, bitrateKbps: 2048, clientLinks: 1, diskStatus: 0, diskVolumeMB: 1907729, diskFreeMB: 1430892 },
    },
    '/api/nvr/channels/live': {
      id: RAYSHARP_N10256_AI.id, totalChannels: 4, activeChannels: 1,
      channels: [
        { channel: 0, name: 'Raysharp IPC 01', ip: '192.168.1.10', port: 80, protocol: 'Raysharp', vendor: 'Raysharp', username: 'admin', status: 'Connected', online: true, bitRateKbps: 2048 },
      ],
    },
    '/api/device-logs': {
      id: RAYSHARP_N10256_AI.id, total: 1,
      logs: [{ time: '2026-12-07 11:00:00', type: 'Config', user: 'admin', detail: 'TransKey encrypted update' }],
    },
    '/api/users-sessions': {
      id: RAYSHARP_N10256_AI.id, authorityLimited: false,
      users: [{ id: 1, name: 'ADMIN', group: 'admin', memo: 'Root', reserved: true }],
      groups: [{ name: 'admin' }, { name: 'user' }],
      sessions: [],
    },
    '/api/device-time': {
      currentTime: '2026-12-07 16:05:00', ntpEnable: true, ntpAddress: 'time.google.com',
      ntpPort: 123, updatePeriod: 60, timeZone: 7, timeZoneDesc: 'UTC+07:00', dstEnabled: false,
    },
    '/api/autoreboot': { enable: true, day: 0, hour: 4, minute: 0 },
    '/api/config/backup': {
      id: RAYSHARP_N10256_AI.id, format: 'raysharp-bin', sizeBytes: 122880,
      sha256: '22223333444455556666777788889999aaaabbbbccccddddeeeeffff00001111', sections: ['ParamManagement'],
    },
    '/api/config/restore-safe': { ok: true, preservedTables: ['NetBase'] },
    '/api/capabilities': {
      vendor: 'raysharp', resolutions: ['2560x1440', '1920x1080'], videoCodecs: ['H.265', 'H.264'],
      audioCodecs: ['G.711A', 'AAC'], hasWDR: true, hasPrivacyMask: true, ptzSupported: true,
      maxPresets: 255, maxPTZSpeed: 8, supportsSMD: true, supportsDeterrenceLight: true,
      supportsDeterrenceSpeaker: true, supportsImouSmartTrack: true, supportsImouLensMask: true,
      supportsNVRChannels: true, supportsAuditLogs: true, supportsUsersSessions: true,
    },
  }, extra);
}

function buildUniviewOverrides(extra = {}) {
  const motionGrid = buildMotionGrid(18, 22, false);
  motionGrid[0][1] = true;
  return Object.assign({
    '/api/cameras': WAVE1_CAMERAS,
    '/api/nvr/channels': { channels: [{ channel: 0, name: 'Uniview Cổng' }] },
    '/api/probe': {
      streams: [
        { channel: 1, stream: 0, width: 2560, height: 1440, fps: 25, compression: 'H.265', profile: 'Main', audioCodec: 'G.711U', audioEnable: true, smartCodec: true, gop: 50, bitrateKbps: 2048, bitrateMode: 'CBR', name: 'Uniview Cổng', osdLines: ['Uniview Cổng'] },
      ],
      serialNumber: UNIVIEW_IPC212_LAPI.serialNumber,
    },
    '/api/osd-config': {
      channelName: 'Uniview Cổng', showName: true, nameX: 48, nameY: 500,
      showDateTime: true, osdX: 48, osdY: 32, osdType: 0, showWeek: true,
      hour12: false, osdAttrib: 4, canvasW: 704, canvasH: 576,
      logoOverlay: { supported: false, enabled: false }, watermarkSupported: false,
    },
    '/api/privacy-mask': {
      enabled: true, maxZones: 4, canvasW: 704, canvasH: 576,
      zones: [{ x: 64, y: 64, w: 120, h: 90 }],
    },
    '/api/picture': {
      color: { Brightness: 50, Contrast: 50, Saturation: 50, Hue: 50, Sharpness: 55 },
      options: { Flip: false, Mirror: false, WDREnable: 1, NoiseReduceMode: 1, DayNightColor: 2 },
      caps: { colorMax: 100, SetColor: 'true', Sharpness: 'true', Flip: 'true', Mirror: 'true' },
    },
    '/api/audio': {
      vendor: 'uniview', mainAudioEnabled: true, mainAudioCodec: 'G.711U',
      subAudioEnabled: false, subAudioCodec: 'G.711U', micVolume: 60,
      speakerVolume: 70, supportedAudioCodecs: ['G.711U', 'G.711A', 'AAC'],
    },
    '/api/deterrence': {
      supported: true, supportedLight: true, supportedSpeaker: true,
      lightOn: false, speakerOn: false,
    },
    '/api/motion': {
      enabled: true, sensitivity: 5, fullScreen: false, grid: motionGrid,
      cellCount: 1, recordTrigger: true, notifyCenter: true, schedule24x7: true, supported: true,
    },
    '/api/smd': {
      enabled: true, sensitivity: 'Middle', human: true, vehicle: true, animal: false, supported: true,
    },
    '/api/exceptions': {
      items: [
        { key: 'diskFull', monitorWarning: true, audibleWarning: true, notifyCenter: true, email: false },
        { key: 'ipConflict', monitorWarning: true, audibleWarning: false, notifyCenter: true, email: false },
      ],
    },
    '/api/network': {
      defaultInterface: 'eth0',
      interfaces: {
        eth0: {
          DhcpEnable: false, IPAddress: UNIVIEW_IPC212_LAPI.host, SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.10.1', DnsServers: ['8.8.8.8'],
          PhysicalAddress: '48:ea:63:10:00:31', MTU: 1500,
        },
      },
    },
    '/api/wifi': {
      wlan0: { SSID: 'FactoryWiFi', Status: 1, Connected: true, Encryption: 'WPA2-PSK', IPAddress: '192.168.10.131' },
    },
    '/api/wifi/disable': { ok: true },
    '/api/ezviz-cloud': {
      enabled: true, online: true, status: 'Online', domain: 'en.ezcloud.uniview.com', enableTiming: true,
    },
    '/api/network-advanced': {
      rtspPort: 554, httpPort: 80, httpsPort: 443, sdkPort: 0, mtu: 1500, upnpEnabled: true, upnpMappings: [],
    },
    '/api/security': {
      deviceName: 'IPC2124LE', loginLockEnabled: true, onvifEnabled: true,
      cgiEnabled: true, sshEnabled: false, telnetEnabled: false, accessFilterEnabled: true,
    },
    '/api/ptz/presets': {
      id: UNIVIEW_IPC212_LAPI.id, channel: 0,
      presets: [{ index: 1, name: 'Lối vào' }, { index: 255, name: 'Sân sau' }],
    },
    '/api/ptz/imou-extras': {
      supportedSmartTrack: true, supportedLensMask: false, smartTrack: true, lensMask: false,
    },
    '/api/storage': {
      devices: [{
        name: 'SD-0', state: 'Success',
        details: [{ path: 'microSD', type: 'ReadWrite', totalBytes: 128000000000, usedBytes: 32000000000, isError: false, isNeedFormat: false }],
      }],
    },
    '/api/storage/smart': {
      id: UNIVIEW_IPC212_LAPI.id,
      disks: [{
        name: 'SD-0', model: 'UNV microSD', serial: 'SD-UNV-31', capacityMB: 122070, usedMB: 30517,
        temperatureC: 35, powerOnHours: 400, reallocatedSectors: 0, pendingSectors: 0,
        uncorrectableSectors: 0, crcErrors: 0, health: 'healthy', healthReason: 'SMART Healthy', smartSupported: true, isSD: true, attributes: [],
      }],
    },
    '/api/system/telemetry': {
      id: UNIVIEW_IPC212_LAPI.id, cpuUsagePercent: 18, memoryTotalMB: 512, memoryFreeMB: 256,
      memoryUsedPercent: 50, uptimeSeconds: 43200, serialNumber: UNIVIEW_IPC212_LAPI.serialNumber,
      deviceType: 'IPC2124LE-ADF28KM-G', firmwareVersion: 'IPC_Q1201-B0029P23',
    },
    '/api/record-schedule': {
      enabled: true, mode: 'continuous', audioRec: true, preRecord: 5, recordDelay: 10, recycleRecord: true,
      quota: { supported: false, picRatio: 0, recRatio: 100 },
      workState: { recording: true, signalOk: true, bitrateKbps: 2048, clientLinks: 1, diskStatus: 0, diskVolumeMB: 122070, diskFreeMB: 91553 },
    },
    '/api/nvr/channels/live': { supported: false },
    '/api/device-logs': {
      id: UNIVIEW_IPC212_LAPI.id, total: 1,
      logs: [{ time: '2026-12-07 12:00:00', type: 'LogIn', user: 'admin', detail: 'LAPI Digest SHA-256' }],
    },
    '/api/users-sessions': {
      id: UNIVIEW_IPC212_LAPI.id, authorityLimited: false,
      users: [{ id: 1, name: 'admin', group: 'admin', memo: 'LAPI Admin', reserved: true }],
      groups: [{ name: 'admin' }, { name: 'operator' }],
      sessions: [],
    },
    '/api/device-time': {
      currentTime: '2026-12-07 16:10:00', ntpEnable: true, ntpAddress: 'pool.ntp.org',
      ntpPort: 123, updatePeriod: 60, timeZone: 7, timeZoneDesc: 'UTC+07:00', dstEnabled: false,
    },
    '/api/autoreboot': { enable: true, day: 0, hour: 3, minute: 0 },
    '/api/config/backup': {
      id: UNIVIEW_IPC212_LAPI.id, format: 'uniview-lapi', sizeBytes: 14336,
      sha256: '3333444455556666777788889999aaaabbbbccccddddeeeeffff000011112222', sections: ['DeviceBasicInfo', 'Network', 'Streams'],
    },
    '/api/config/restore-safe': { ok: true, preservedTables: ['Network'] },
    '/api/capabilities': {
      vendor: 'uniview', resolutions: ['2560x1440', '1920x1080'], videoCodecs: ['H.265', 'H.264'],
      audioCodecs: ['G.711U', 'G.711A'], hasWDR: true, hasPrivacyMask: true, ptzSupported: true,
      maxPresets: 255, maxPTZSpeed: 8, supportsSMD: true, supportsDeterrenceLight: true,
      supportsDeterrenceSpeaker: true, supportsImouSmartTrack: true, supportsImouLensMask: false,
      supportsSMART: true, supportsAuditLogs: true, supportsUsersSessions: true,
    },
  }, extra);
}

function buildTplinkTapoOverrides(extra = {}) {
  const motionGrid = buildMotionGrid(18, 22, false);
  motionGrid[2][2] = true;
  return Object.assign({
    '/api/cameras': WAVE1_CAMERAS,
    '/api/nvr/channels': { channels: [{ channel: 0, name: 'Tapo Phòng khách' }] },
    '/api/probe': {
      streams: [
        { channel: 1, stream: 0, width: 2560, height: 1440, fps: 20, compression: 'H.264', profile: 'Main', audioCodec: 'G.711A', audioEnable: true, smartCodec: false, gop: 40, bitrateKbps: 2048, bitrateMode: 'VBR', name: 'Tapo Phòng khách', osdLines: ['Tapo Phòng khách'] },
      ],
      serialNumber: TPLINK_TAPO_C520WS.serialNumber,
    },
    '/api/osd-config': {
      channelName: 'Tapo Phòng khách', showName: true, nameX: 50, nameY: 500,
      showDateTime: true, osdX: 50, osdY: 30, osdType: 0, showWeek: false,
      hour12: false, osdAttrib: 4, canvasW: 704, canvasH: 576,
      logoOverlay: { supported: true, enabled: false }, watermarkSupported: false,
    },
    '/api/privacy-mask': {
      enabled: true, maxZones: 4, canvasW: 704, canvasH: 576,
      zones: [{ x: 120, y: 120, w: 160, h: 100 }],
    },
    '/api/picture': {
      color: { Brightness: 55, Contrast: 50, Saturation: 52, Sharpness: 50 },
      options: { Flip: false, Mirror: false, WDREnable: 1, DayNightColor: 2 },
      caps: { colorMax: 100, SetColor: 'true', Sharpness: 'true', Flip: 'true', Mirror: 'true' },
    },
    '/api/audio': {
      vendor: 'tplink', mainAudioEnabled: true, mainAudioCodec: 'G.711A',
      subAudioEnabled: true, subAudioCodec: 'G.711A', micVolume: 75,
      speakerVolume: 85, supportedAudioCodecs: ['G.711A', 'G.711U'],
    },
    '/api/deterrence': {
      supported: true, supportedLight: true, supportedSpeaker: true,
      lightOn: false, speakerOn: false,
    },
    '/api/motion': {
      enabled: true, sensitivity: 4, fullScreen: false, grid: motionGrid,
      cellCount: 1, recordTrigger: true, notifyCenter: true, schedule24x7: true, supported: true,
    },
    '/api/smd': {
      enabled: true, sensitivity: 'Middle', human: true, vehicle: true, animal: true, supported: true,
    },
    '/api/exceptions': {
      items: [
        { key: 'diskFull', monitorWarning: true, audibleWarning: false, notifyCenter: true, email: false },
      ],
    },
    '/api/network': {
      defaultInterface: 'wlan0',
      interfaces: {
        wlan0: {
          DhcpEnable: true, IPAddress: TPLINK_TAPO_C520WS.host, SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.10.1', DnsServers: ['8.8.8.8'],
          PhysicalAddress: '98:da:c4:10:00:41', MTU: 1500,
        },
      },
    },
    '/api/wifi': {
      wlan0: { SSID: 'HomeTapoWiFi', Status: 1, Connected: true, Encryption: 'WPA2-PSK', IPAddress: TPLINK_TAPO_C520WS.host },
    },
    '/api/wifi/disable': { ok: true },
    '/api/ezviz-cloud': {
      enabled: true, online: true, status: 'Online', domain: 'tplinkcloud.com', enableTiming: true,
    },
    '/api/network-advanced': {
      rtspPort: 554, httpPort: 80, httpsPort: 443, sdkPort: 2020, mtu: 1500, upnpEnabled: true, upnpMappings: [],
    },
    '/api/security': {
      deviceName: 'Tapo_C520WS', loginLockEnabled: true, onvifEnabled: true,
      cgiEnabled: false, sshEnabled: false, telnetEnabled: false, accessFilterEnabled: false,
    },
    '/api/ptz/presets': {
      id: TPLINK_TAPO_C520WS.id, channel: 0,
      presets: [{ index: 1, name: 'Sofa' }, { index: 8, name: 'Cửa chính' }],
    },
    '/api/ptz/imou-extras': {
      supportedSmartTrack: true, supportedLensMask: true, smartTrack: true, lensMask: false,
    },
    '/api/storage': {
      devices: [{
        name: 'microSD-0', state: 'Success',
        details: [{ path: 'microSD', type: 'ReadWrite', totalBytes: 64000000000, usedBytes: 16000000000, isError: false, isNeedFormat: false }],
      }],
    },
    '/api/storage/smart': { supported: false },
    '/api/system/telemetry': {
      id: TPLINK_TAPO_C520WS.id, cpuUsagePercent: 31, memoryTotalMB: 256, memoryFreeMB: 110,
      memoryUsedPercent: 57, uptimeSeconds: 90000, serialNumber: TPLINK_TAPO_C520WS.serialNumber,
      deviceType: 'Tapo C520WS', firmwareVersion: '1.2.8 Build 250410',
    },
    '/api/record-schedule': {
      enabled: true, mode: 'motion', audioRec: true, preRecord: 5, recordDelay: 10, recycleRecord: true,
      quota: { supported: false, picRatio: 0, recRatio: 100 },
      workState: { recording: true, signalOk: true, bitrateKbps: 2048, clientLinks: 1, diskStatus: 0, diskVolumeMB: 61035, diskFreeMB: 45776 },
    },
    '/api/nvr/channels/live': { supported: false },
    '/api/device-logs': {
      id: TPLINK_TAPO_C520WS.id, total: 1,
      logs: [{ time: '2026-12-07 13:00:00', type: 'System', user: 'admin', detail: 'Tapo stok Gen3 AES-128-CBC' }],
    },
    '/api/users-sessions': {
      id: TPLINK_TAPO_C520WS.id, authorityLimited: false,
      users: [{ id: 1, name: 'admin', group: 'admin', memo: 'Tapo Owner', reserved: true }],
      groups: [{ name: 'admin' }],
      sessions: [],
    },
    '/api/device-time': {
      currentTime: '2026-12-07 16:15:00', ntpEnable: true, ntpAddress: 'pool.ntp.org',
      ntpPort: 123, updatePeriod: 60, timeZone: 7, timeZoneDesc: 'UTC+07:00', dstEnabled: false,
    },
    '/api/autoreboot': { enable: true, day: 0, hour: 3, minute: 0 },
    '/api/config/backup': {
      id: TPLINK_TAPO_C520WS.id, format: 'tplink-json', sizeBytes: 8192,
      sha256: '444455556666777788889999aaaabbbbccccddddeeeeffff0000111122223333', sections: ['device_info', 'video', 'motor'],
    },
    '/api/config/restore-safe': { ok: true, preservedTables: ['wlan', 'network'] },
    '/api/capabilities': {
      vendor: 'tplink', resolutions: ['2560x1440', '640x360'], videoCodecs: ['H.264'],
      audioCodecs: ['G.711A'], hasWDR: true, hasPrivacyMask: true, hasLogoOverlay: true,
      ptzSupported: true, maxPresets: 255, maxPTZSpeed: 8, supportsSMD: true,
      supportsDeterrenceLight: true, supportsDeterrenceSpeaker: true,
      supportsImouSmartTrack: true, supportsImouLensMask: true, supportsAuditLogs: true, supportsUsersSessions: true,
    },
  }, extra);
}

function buildOnvifDegradedOverrides(extra = {}) {
  return Object.assign({
    '/api/cameras': WAVE1_CAMERAS,
    '/api/nvr/channels': { channels: [{ channel: 0, name: 'HeroSpeed Gate' }] },
    '/api/probe': {
      streams: [
        { channel: 1, stream: 0, width: 2560, height: 1440, fps: 20, compression: 'H.265', profile: 'Main', audioCodec: 'PCMU', audioEnable: true, smartCodec: false, gop: 40, bitrateKbps: 2048, bitrateMode: 'CBR', name: 'HeroSpeed Gate', osdLines: ['HeroSpeed Gate'] },
      ],
      serialNumber: ONVIF_HEROSPEED_OEM.serialNumber,
    },
    '/api/osd-config': {
      channelName: 'HeroSpeed Gate', showName: true, nameX: 40, nameY: 500,
      showDateTime: true, osdX: 40, osdY: 30, osdType: 0, showWeek: false,
      hour12: false, osdAttrib: 4, canvasW: 704, canvasH: 576,
      logoOverlay: { supported: false, enabled: false }, watermarkSupported: false,
    },
    // Media1-only ONVIF IPC: Privacy Mask returns HTTP 501 (calm degraded banner)
    '/api/privacy-mask': statusRoute(501, 'onvif Media2 Mask capability not supported'),
    '/api/picture': {
      color: { Brightness: 50, Contrast: 55, Saturation: 50, Sharpness: 48 },
      options: { WDREnable: 1, DayNightColor: 2 },
      caps: { colorMax: 100, SetColor: 'true', Sharpness: 'true' },
    },
    // Audio-less OEM ONVIF IPC: returns HTTP 501 (calm degraded banner)
    '/api/audio': statusRoute(501, 'onvif audio encoder not supported on this device'),
    '/api/deterrence': statusRoute(501, 'onvif does not support deterrence'),
    // Generic ONVIF: Motion/Exceptions not exposed -> HTTP 501 (calm degraded banner, zero red error)
    '/api/motion': statusRoute(501, 'onvif motion grid not supported'),
    '/api/exceptions': statusRoute(501, 'onvif exceptions not supported'),
    '/api/smd': statusRoute(501, 'onvif smd not supported'),
    '/api/network': {
      defaultInterface: 'eth0',
      interfaces: {
        eth0: {
          DhcpEnable: false, IPAddress: ONVIF_HEROSPEED_OEM.host, SubnetMask: '255.255.255.0',
          DefaultGateway: '192.168.77.1', DnsServers: ['8.8.8.8'],
          PhysicalAddress: '00:12:34:77:01:46', MTU: 1500,
        },
      },
    },
    '/api/network-advanced': {
      rtspPort: 554, httpPort: 80, httpsPort: 443, sdkPort: 0, mtu: 1500, upnpEnabled: false, upnpMappings: [],
    },
    '/api/security': {
      deviceName: 'HeroSpeed-OEM', loginLockEnabled: false, onvifEnabled: true,
      cgiEnabled: false, sshEnabled: false, telnetEnabled: false, accessFilterEnabled: false,
    },
    // Fixed-lens ONVIF IPC: PTZ presets returns HTTP 501; imou-extras MUST NEVER be called
    '/api/ptz/presets': statusRoute(501, 'onvif PTZ service not available on fixed camera'),
    '/api/ptz/imou-extras': statusRoute(501, 'onvif must not call imou-extras'),
    // Profile S-only ONVIF IPC: Storage returns HTTP 501, Users returns HTTP 403 (authority denied!)
    '/api/storage': statusRoute(501, 'onvif does not expose storage management'),
    '/api/storage/smart': statusRoute(501, 'onvif does not support SMART'),
    '/api/record-schedule': statusRoute(501, 'onvif does not support record schedule'),
    '/api/nvr/channels/live': statusRoute(501, 'single-channel ONVIF IPC'),
    '/api/device-logs': statusRoute(501, 'onvif does not expose device logs'),
    '/api/users-sessions': statusRoute(403, 'HTTP 403: authority denied (ter:NotAuthorized)'),
    '/api/system/telemetry': {
      id: ONVIF_HEROSPEED_OEM.id, cpuUsagePercent: 0, memoryTotalMB: 0, memoryFreeMB: 0,
      memoryUsedPercent: 0, uptimeSeconds: 0, serialNumber: ONVIF_HEROSPEED_OEM.serialNumber,
      deviceType: 'HS-IPC-400', firmwareVersion: '9.1.51.5',
    },
    '/api/device-time': {
      currentTime: '2026-12-07 16:20:00', ntpEnable: true, ntpAddress: 'time.google.com',
      ntpPort: 123, updatePeriod: 60, timeZone: 7, timeZoneDesc: 'UTC+07:00', dstEnabled: false,
    },
    '/api/capabilities': {
      vendor: 'onvif', resolutions: ['2560x1440', '640x480'], videoCodecs: ['H.265', 'H.264'],
      audioCodecs: ['PCMU'], hasWDR: true, hasPrivacyMask: false, ptzSupported: false,
      maxPresets: 0, maxPTZSpeed: 8, supportsUsersSessions: true,
    },
  }, extra);
}

module.exports = {
  CAMERAS, STREAM_INFO, DEFAULTS, PIXEL, mockApi, openApp, ndjson, applyStream,
  assertNoHorizontalOverflow, assertMinTapTarget,
  SEETONG_TR38Y22, SEETONG_TR38Y51, buildSeetongOverrides,
  TVT_CELESTIAL_FULL, TVT_CELESTIAL_ONVIF_ONLY, XMEYE_4_2_NVR,
  buildTvtCelestialFullOverrides, buildTvtCelestialOnvifOnlyOverrides, buildXmeye42NvrOverrides,
  TIANDY_TCR3440_NVR, RAYSHARP_N10256_AI, UNIVIEW_IPC212_LAPI, TPLINK_TAPO_C520WS, ONVIF_HEROSPEED_OEM,
  WAVE1_CAMERAS,
  buildTiandyNvrOverrides, buildRaysharpFullOverrides, buildUniviewOverrides,
  buildTplinkTapoOverrides, buildOnvifDegradedOverrides,
};
