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

module.exports = {
  CAMERAS, STREAM_INFO, DEFAULTS, PIXEL, mockApi, openApp, ndjson, applyStream,
  assertNoHorizontalOverflow, assertMinTapTarget,
  SEETONG_TR38Y22, SEETONG_TR38Y51, buildSeetongOverrides,
};
