# Dahua, KBVision & Imou DVRIP (`:37777` / `:8888`) — Pure-Go SmartPSS Suite

Complete developer, AI-agent (MCP), and field-operator reference for the **pure-Go (`CGO_ENABLED=0`) SmartPSS parity suite** in `kspcam` across **Dahua**, **KBVision**, and **Imou** NVRs, XVRs, and IP cameras.

All capabilities operate natively over **DVRIP TCP `:37777`** (with automatic **`:8888` KBVision fallback** and **STARTTLS/TLSv1.2** support on post-2024 firmware), with **zero cgo**, **zero vendor C SDKs**, and **zero dependency on HTTP Port `:80`**.

For wire-level frame headers, binary login challenge, STARTTLS forensics, and low-level DVRIP JSON-RPC table layouts, see [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md). For the sibling Hikvision/EZVIZ Port `8000` suite sharing the same 12 core REST routes and 30 MCP tools, see [EZVIZ-IVMS-CONFIG-API.md](EZVIZ-IVMS-CONFIG-API.md).

---

## 1. Zero-`:80` Hardening & Architecture

Field NVRs and consumer Imou IPCs routinely disable HTTP `:80`, remap `Web.Port` to a non-standard port (for example, `Web.Port = 81` on `DHI-NVR4232-4KS3`), or sit behind port-forwards that expose only DVRIP `:37777`/`:8888`. Every previously HTTP-dependent Dahua operation in `kspcam` is hardened to run **DVRIP-first**:

| Subsystem | Zero-`:80` DVRIP Primary Path | Dynamic Fallback (Only if DVRIP RPC Unsupported) |
|---|---|---|
| **Device Clock, NTP & DST** (`timeconfig.go`) | `global.getCurrentTime` / `global.setCurrentTime` + `configManager` `NTP` & `Locales` (`DSTEnable`, `DSTBias`, `TimeFormat`, `DSTStart`, `DSTEnd`) + `netApp.adjustTimeWithNTP` / `netApp.getLastStatusWithNTP` | Reads `configManager` `Web.Port` dynamically via `GetWebPort()` before attempting HTTP CGI — never hardcodes `:80`. Never falls back on `ErrAuthFailed` or `ErrAccountLocked`. |
| **Video Input / ISP Caps** (`picture.go`) | `devVideoInput.getCapsEx({"channel": ch})` → fallback `devVideoInput.getCaps({"channel": ch})`, preserving nested sections (`LightingControl`, `VideoInColor`, `VideoImageControl`) while promoting scalar leaf flags for UI controls | Reads `Web.Port` dynamically before trying `/cgi-bin/devVideoInput.cgi?action=getCaps` (capped at `2.5s` timeout so unreachable HTTP stubs never stall `GET /api/picture`). |
| **Multi-Channel Snapshot** (`snapshot.go`, `snapshot_dvrip.go`) | Binary DVRIP frame `0x11` → JPEG chunk stream `0xbc` (terminated by 0-byte `0xbc`) enabled for **every channel `ch >= 0`** (single-channel IPCs and multi-channel NVRs/XVRs alike), strictly 1 login attempt | Discovers both `Web.Port` and `RTSP.Port` (`GetWebPort()` + `GetRTSPPort()`) over DVRIP before falling back to HTTP CGI (`/cgi-bin/snapshot.cgi` on `Web.Port`) or `ffmpeg` RTSP grab (`rtsp://<host>:<RTSP.Port>/cam/realmonitor`, bounded by `KSPCAM_FFMPEG_CONCURRENCY`). |
| **KBVision Port `:8888` Fallback** | `camera.Open()` retries TCP `:8888` only on TCP-unreachable (`ErrDialUnreachable`), never on auth failure (`0x01 0x00`) or lockout (`0x01 0x04`). Discovered port is persisted to inventory automatically. | — |

---

## 2. REST API Conventions, RBAC & Security Invariants

- **Authentication & RBAC**:
  - Authenticated **Viewer** or **Admin** sessions (`kspcam_session` cookie) may call read-only telemetry/inspection `GET` endpoints (including `/api/storage/smart`, `/api/system/telemetry`, `/api/nvr/channels/live`, and the 12 shared iVMS/SmartPSS `GET` endpoints).
  - Sensitive audit/account/mutation endpoints (`GET /api/device-logs`, `GET /api/users-sessions`, `GET /api/smd`, `GET /api/deterrence`, `GET /api/ptz/imou-extras`, and **all `POST` routes**) require **Admin** privileges (`403 Forbidden` for Viewer).
- **Common Parameters**:
  - `id` *(string, required)*: Device ID from `kspcam` inventory (query parameter on `GET`, JSON field on `POST`).
  - `channel` *(int, optional, default `0`)*: 0-based channel index (maps directly to DVRIP `0`-based channel indices).
  - `timeoutSeconds` *(int, optional)*: Per-request timeout override in seconds.
- **Lossless GET-Modify-SET (RMW)**: Every `POST` handler fetches the live DVRIP table (`configManager.getConfig`), mutates only explicitly provided non-nil fields (preserving untouched sibling channels, `VideoWidget.Covers[]`, `Encode.Video`, `Locales.DST*`, `EventHandler`, and firmware casing quirks like lowercase `AudioInDenoise.enable`), writes it back, and returns verified post-write read-back state.
- **Zero-Secret Redaction Guarantee**:
  - `GET /api/nvr/channels/live` **never** returns stored remote camera passwords (`Password` is stripped at parse time and marked `json:"-"`).
  - `GET /api/users-sessions` **never** returns password hashes (`Password` / `Pwd` / `PasswordHash` omitted).
  - `GET /api/device-logs` strips any key matching `pass`, `pwd`, `secret`, or `token` from log `detail`.
  - `POST /api/config/backup` returns **sanitized metadata only** (`sizeBytes`, `sha256`, `sections`, `format`) — raw backup blobs (`OpaquePayload` `json:"-"`) are never serialized to HTTP or MCP responses.
  - Error messages **never** echo plaintext passwords or verification codes.
- **Mandatory Safe-Restore Guard**: `POST /api/config/restore-safe` rejects any request with HTTP `400 Bad Request` unless the body explicitly supplies `"confirm": "RESTORE_EXCEPT_NETWORK"`, and preserves network/port/account tables (`Network`, `WLan`, `DVRIP`, `Web`, `Https`, `RTSP`, `User`) by default so remote management access is never severed.
- **Graceful Non-Admin Degradation (`285278249`)**: When `kspcam` connects to a Dahua device with a restricted (non-admin) account, multi-table `GET`s degrade gracefully instead of failing wholesale, returning `authorityLimited: true` alongside `deniedTables` / `deniedMethods`.
- **Standard HTTP Error Codes**:
  - `400 Bad Request`: Invalid parameter, out-of-range value, missing `confirm: "RESTORE_EXCEPT_NETWORK"`, or device does not implement the requested interface.
  - `401 Unauthorized` / `403 Forbidden`: Missing session or insufficient role.
  - `501 Not Implemented`: Target device/firmware does not support the capability (`ErrUnsupported`, `ErrDeterrenceUnsupported`, `ErrSMDUnsupported`, `ErrImouExtraUnsupported`).
  - `502 Bad Gateway`: Device unreachable, auth failure, lockout (`0x01 0x04`), timeout, or `285278249` authority denial on write.

---

## 3. Complete Locked REST API Reference

### 3.1 Endpoint Summary Table

#### A. Shared iVMS-4200 / SmartPSS Endpoints (Now Full Dahua/KBVision/Imou Parity)

| Method & Path | Auth | Dahua DVRIP Backing RPC / Tables |
|---|---|---|
| `GET/POST /api/record-schedule` | Viewer (GET) / Admin (POST) | `Record[ch]`, `RecordMode[ch]`, `StorageGroup`, `MediaGlobal`, `StorageChannelQuota`/`StorageQuota`, `recordManager.getStateAll` |
| `POST /api/storage/mode` *(+ `/api/storage/property`)* | Admin | `StorageDeviceManager.setWorkMode` → fallback `devStorage.setDeviceFunc` (`ReadWrite`/`ReadOnly`/`Redundant`) |
| `GET/POST /api/audio` | Viewer (GET) / Admin (POST) | `Encode[ch]` Main/Sub audio, `AudioInputVolume`, `AudioOutputVolume`, `AudioInDenoise`, `AudioInput`, `AudioDetect[ch]`, `devAudioEncode.getTypes` |
| `GET/POST /api/osd-config` | Viewer (GET) / Admin (POST) | `VideoWidget[ch]`, `ChannelTitle[ch]`, `Locales.TimeFormat`, `VideoWaterMark[ch]` |
| `GET/POST /api/privacy-mask` | Viewer (GET) / Admin (POST) | `VideoWidget[ch].Covers[]` (4 zones on `0..8192` canvas) |
| `GET/POST /api/motion` | Viewer (GET) / Admin (POST) | `MotionDetect[ch]` (`18×22` grid = 396 cells, V3 `MotionDetectWindow[0]` + V2 fallback, `EventHandler`) |
| `GET/POST /api/exceptions` | Viewer (GET) / Admin (POST) | `StorageLowSpace`/`StorageNotExist`, `StorageFailure`, `NetAbort`, `IPConflict`, `LoginFailureAlarm` |
| `GET/POST /api/ezviz-cloud` *(alias `/api/cloud-p2p`)* | Viewer (GET) / Admin (POST) | `VSP_PaaS` (DMSS / Easy4ip / Imou Lechange) + `T2UServer` (legacy P2P) |
| `GET/POST /api/network-advanced` | Viewer (GET) / Admin (POST) | `DVRIP`, `Web`, `Https`, `RTSP`, `Network.<iface>.MTU`, `UPnP`, `netApp.getUPnPStatus` |
| `GET/POST /api/security` | Viewer (GET) / Admin (POST) | `General`, `VSP_ONVIF`, `VSP_CGI`, `SSHD`, `Telnet`, `AccessFilter` |
| `GET/POST /api/device-time` | Viewer (GET) / Admin (POST) | `global.getCurrentTime`/`setCurrentTime`, `NTP`, `Locales`, `netApp.adjustTimeWithNTP` |
| `GET /api/capabilities` | Viewer / Admin | `encode.getCaps`, `encode.getSmartCaps`, `devVideoInput.getCapsEx`/`getCaps`, `devAudioEncode.getTypes`, `devAudioInput.getCaps`, `storage.getCaps`, `recordManager.getCaps` |
| `GET /api/ptz/presets` *(+ `POST /api/ptz`)* | Viewer (GET) / Admin (POST) | `ptz.factory.instance` → `ptz.getPresets` / `ptz.start` / `ptz.stop` (`1..300`), Imou `LeCollectionPoint` fallback |

#### B. 14 New SmartPSS Endpoints

| # | Method & Path | Auth | Purpose |
|---:|---|---|---|
| 1 | `GET /api/storage/smart` | Viewer / Admin | HDD S.M.A.R.T. health, temperature °C, bad sectors, power-on hours, and microSD CID info |
| 2 | `GET /api/system/telemetry` | Viewer / Admin | Live CPU %, RAM total/free/used MB, uptime, firmware, serial, and device type |
| 3 | `GET/POST /api/smd` | Admin | Smart Motion Detection (SMD 4.0) — Human / Vehicle / Animal AI filter & sensitivity |
| 4 | `GET/POST /api/deterrence` | Admin | Active Deterrence (`CoaxialControlIO`) — WhiteLight strobe & Speaker/Siren status and trigger |
| 5 | `GET/POST /api/ptz/imou-extras` | Admin | Imou PTZ Smart Auto-Tracking (`LeSmartTrack`) & Physical Lens Privacy Mask (`LeLensMask`) |
| 6 | `GET /api/nvr/channels/live` | Viewer / Admin | Live NVR/XVR channel list with status (`Connected`/`Disconnected`/`Unconfigured`), IP/port/protocol/bitrate (0 passwords) |
| 7 | `POST /api/nvr/channels/discover` | Admin | Trigger NVR-side LAN IP camera scan (`deviceDiscovery.ipScan`) |
| 8 | `POST /api/nvr/channels/manage` | Admin | Add, update, or delete an IP camera channel on the NVR (`LogicDeviceManager` / `RemoteDevice`) |
| 9 | `GET /api/device-logs` | Admin | Query device audit/event logs (`log.startFind` + `doFind`, sanitized) |
| 10 | `GET /api/users-sessions` | Admin | List configured device users, permission groups, and active client sessions (0 password hashes) |
| 11 | `POST /api/users-sessions/kick` | Admin | Forcibly disconnect an active session (`userManager.kickOut`) |
| 12 | `POST /api/users-sessions/user` | Admin | Create or delete a device user account (`userManager.addUser` / `deleteUser`) |
| 13 | `POST /api/config/backup` | Admin | Export config pack and return sanitized metadata (`sizeBytes`, `sha256`, `sections`, `format`) |
| 14 | `POST /api/config/restore-safe` | Admin | Selective factory reset (`configManager.restoreExcept`) preserving network/ports/users — requires `confirm: "RESTORE_EXCEPT_NETWORK"` |

---

### 3.2 Shared iVMS/SmartPSS Endpoints — Dahua Extensions & Mapping

All 12 shared endpoints preserve 100% backwards compatibility with Hikvision/EZVIZ clients while exposing additional Dahua-native optional (`omitempty`) fields:

1. **`GET/POST /api/record-schedule`**:
   - Maps `mode`: `"continuous"` ↔ `RecordMode.Mode = 1` (Manual 24×7), `"event"` ↔ `RecordMode.Mode = 0` (Auto/Schedule), `"off"` ↔ `RecordMode.Mode = 2` (Off).
   - Maps `recycleRecord` ↔ `StorageGroup.OverWrite`, `preRecord` ↔ `Record[ch].PreRecord`, `redundancyRec` ↔ `Record[ch].Redundancy`, `streamType` ↔ `Record[ch].Stream`, `packetLength` (`1..60` min) ↔ `MediaGlobal.PacketLength`, `quota` ↔ `StorageChannelQuota`/`StorageQuota`, and `workState.recording` ↔ `recordManager.getStateAll`.
2. **`POST /api/storage/mode`** (and **`POST /api/storage/property`**):
   - Changes disk work mode on Dahua NVRs/XVRs between `"ReadWrite"` (`attr: 0`), `"Redundant"` (`attr: 1`), and `"ReadOnly"` (`attr: 2`) for a named disk (e.g. `"/dev/sda"`).
3. **`GET/POST /api/audio`**:
   - Standard fields: `mainAudioEnabled`, `mainAudioCodec` (`AAC` / `G.711A` / `G.711U` ↔ `G.711Mu`), `subAudioEnabled`, `subAudioCodec`, `micVolume` (`0..100`), `speakerVolume` (`0..100`).
   - Dahua optional extensions:
     - `noiseReduction` *(bool)*: `AudioInDenoise[ch].enable` (lowercase key preserved on wire).
     - `inputType` *(string)*: `"Mic"` or `"LineIn"` (`AudioInput[ch].AudioSource`).
     - `audioDetectSupported` *(bool, GET)*, `audioDetectEnabled`, `anomalyDetect`, `anomalySensitive` (`0..100`): `AudioDetect[ch]`.
4. **`GET/POST /api/osd-config`**:
   - Standard fields: `channelName` (`ChannelTitle[ch].Name`), `showName`, `nameX`/`nameY`, `showDateTime`, `osdX`/`osdY`, `showWeek`, `hour12`, `osdType`.
   - Dahua optional extensions:
     - `watermarkSupported` *(bool, GET)*, `watermarkEnabled` *(bool)*, `watermarkText` *(string)*: `VideoWaterMark[ch].{Enable, String}` (anti-tamper watermark).
     - `fontSize` *(int)*: `VideoWidget[ch].FontSize`.
     - `timeFormat` *(string)*: `Locales.TimeFormat`.
5. **`GET/POST /api/privacy-mask`**:
   - Reads/writes up to 4 mask zones via `VideoWidget[ch].Covers[]` with `canvasW: 8192`, `canvasH: 8192` (compared to `704×576` on Hikvision/EZVIZ). Both `EncodeBlend` and `PreviewBlend` are kept synchronized; OSD titles and cover colors are preserved untouched.
6. **`GET/POST /api/motion`**:
   - Maps Dahua's 18-row × 22-bit `Region` bitmask (`0x3FFFFF` = full row, 396 cells total) directly into the shared `18×22` `grid[][]bool` contract. Supports both V3 (`MotionDetectWindow[0]`) and legacy V2 top-level `Region`. NVRs without local `MotionDetect` return `supported: false` cleanly.
7. **`GET/POST /api/exceptions`**:
   - Reads/writes the 5 canonical exception rows:
     - `diskFull` → `StorageLowSpace` (fallback `StorageNotExist`)
     - `diskError` → `StorageFailure`
     - `nicBroken` → `NetAbort`
     - `ipConflict` → `IPConflict`
     - `illAccess` → `LoginFailureAlarm`
8. **`GET/POST /api/ezviz-cloud`** and alias **`GET/POST /api/cloud-p2p`**:
   - Identical handler mounted at both paths. On Dahua/KBVision/Imou, maps `enabled` ↔ `VSP_PaaS.Enable` (fallback `T2UServer.Enable`), `online` ↔ `VSP_PaaS.Online`, `domain` ↔ `VSP_PaaS.RsServerIP` (e.g. `devaccess.easy4ipcloud.com`), `enableTiming` ↔ `VSP_PaaS.TimeSync`, plus optional `cloudType` (`"easy4ip"` | `"lechange"`), `devBind`, `t2uEnabled`, `authorityLimited`. Allows air-gapped LAN operation by setting `"enabled": false`.
9. **`GET/POST /api/network-advanced`**:
   - Standard fields: `rtspPort` (`RTSP.Port`), `httpPort` (`Web.Port`), `sdkPort` / `dvripPort` (`DVRIP.TCPPort`), `mtu` (`Network.<defaultIface>.MTU`, `576..9000`), `upnpEnabled` (`UPnP.Enable`).
   - Dahua optional extensions: `dvripPort`, `httpsPort`, `httpsEnabled`, `webEnabled`, `rtspEnabled`, `defaultInterface`, `upnpWorking`, `upnpInnerIP`, `upnpOuterIP`, `upnpMappings` *(array of `{serviceName, protocol, innerPort, outerPort, status}` from `netApp.getUPnPStatus`)*, `authorityLimited`. Returns `rebootRecommended: true` whenever any port changes.
10. **`GET/POST /api/security`**:
    - Standard fields: `deviceName` (`General.MachineName`), `loginLockEnabled` (`General.LockLoginEnable`), `sshEnabled` (`SSHD.Enable`), `telnetEnabled` (`Telnet.Enable`).
    - Dahua optional extensions: `onvifEnabled` (`VSP_ONVIF.ServiceStart`), `cgiEnabled` (`VSP_CGI.ServiceStart`), `accessFilterEnabled` (`AccessFilter.Enable`), `accessFilterType`, `lockLoginTimes`, `loginFailLockTime`, `authorityLimited` *(bool)*, `deniedTables` *(`[]string`)*.
11. **`GET/POST /api/device-time`**:
    - Runs purely over DVRIP (`global.getCurrentTime`/`setCurrentTime` + `NTP` + `Locales`) with zero port `:80` traffic.
12. **`GET /api/capabilities`**:
    - Aggregates `resolutions`, `videoCodecs`, `audioCodecs`, `hasWDR`, `hasHLC`, `hasSmartIR`, `hasPrivacyMask`, `ptzSupported`, `maxPresets` (`300` on Dahua), `quotaRatioSupported`.
    - Dahua optional extensions: `vendor: "dahua"`, `maxPTZSpeed: 8`, `supportsDeterrenceLight`, `supportsDeterrenceSpeaker`, `supportsSMD`, `supportsImouSmartTrack`, `supportsImouLensMask`, `supportsSMART`, `supportsNVRChannels`, `supportsAuditLogs`, `supportsUsersSessions`.
13. **`GET /api/ptz/presets?id=...&channel=0`** and **`POST /api/ptz`**:
    - `GET /api/ptz/presets` returns saved presets from `ptz.getPresets` (with Imou `LeCollectionPoint` fallback).
    - `POST /api/ptz` supports directional moves (`speed: 1..8`) and `GotoPreset` / `SetPreset` / `ClearPreset` with `preset: 1..300` (passing `arg2 = presetNum`, never clamped to `8`).

---

### 3.3 Detailed Reference for the 14 New SmartPSS Endpoints

#### 1. HDD S.M.A.R.T. & MicroSD Health (`GET /api/storage/smart`)

Queries `StorageDeviceManager.getDeviceInfos`, `storage.getDeviceAllInfo`, and per-disk `devStorage.getSmartValue` (SATA HDDs) or `devStorage.getDeviceInfo` + `CIDInfo` (microSD/MMC).

**`GET /api/storage/smart?id=nvr-dahua-01`** *(Viewer / Admin)*
```json
{
  "id": "nvr-dahua-01",
  "disks": [
    {
      "name": "/dev/sda",
      "model": "WDC WD40PURZ-85TTDY0",
      "serial": "WD-WCC7K0000001",
      "capacityMB": 3815447,
      "temperatureC": 42,
      "powerOnHours": 14280,
      "reallocatedSectors": 0,
      "pendingSectors": 0,
      "uncorrectableSectors": 0,
      "crcErrors": 0,
      "health": "healthy",
      "healthReason": "",
      "isSD": false,
      "attributes": [
        { "id": 5, "name": "Reallocated_Sector_Ct", "value": 200, "worst": 200, "threshold": 140, "raw": 0 },
        { "id": 9, "name": "Power_On_Hours", "value": 81, "worst": 81, "threshold": 0, "raw": 14280 },
        { "id": 194, "name": "Temperature_Celsius", "value": 108, "worst": 94, "threshold": 0, "raw": 42 }
      ]
    }
  ]
}
```
On microSD-equipped IPCs, `isSD: true` and `sdCid` carries `{ "productName", "productDate", "manufacturer", "serial" }`. On Imou IPCs with no SD card installed, `disks` is `[]` (HTTP `200`).

**NVR Health Integration (`GET /api/nvr/health`)**: When an NVR implements HDD S.M.A.R.T. health, `GET /api/nvr/health` automatically enriches the response with optional `diskHealth` and `diskAlerts` arrays (flagging `temperatureC >= 55` Warning, `temperatureC >= 60` Critical, and non-zero bad sectors) without failing if S.M.A.R.T. is unavailable.

---

#### 2. System Telemetry (`GET /api/system/telemetry`)

Queries `magicBox.getCPUUsage`, `magicBox.getMemoryInfo`, and `magicBox.getSystemInfoNew` (fallback `magicBox.getSystemInfo`).

**`GET /api/system/telemetry?id=nvr-dahua-01`** *(Viewer / Admin)*
```json
{
  "id": "nvr-dahua-01",
  "cpuUsagePercent": 24,
  "memoryTotalMB": 1024,
  "memoryFreeMB": 482,
  "memoryUsedPercent": 52.9,
  "uptimeSeconds": 432100,
  "serialNumber": "9K00000PAZ00001",
  "deviceType": "DHI-NVR4232-4KS3",
  "firmwareVersion": "4.002.0000000.5.R"
}
```

---

#### 3. Smart Motion Detection — SMD 4.0 (`GET/POST /api/smd`)

Reads/writes `SmartMotionDetect[ch]` with automatic `LocalSmartMotionDetect[ch]` fallback on Dahua NVRs.

**`GET /api/smd?id=cam-dahua-01&channel=0`** *(Admin)*
```json
{
  "enabled": true,
  "sensitivity": "Middle",
  "human": true,
  "vehicle": true,
  "animal": false,
  "supported": true
}
```

**`POST /api/smd`** *(Admin)*
```json
{
  "id": "cam-dahua-01",
  "channel": 0,
  "enabled": true,
  "sensitivity": "High",
  "human": true,
  "vehicle": true,
  "animal": false
}
```
Valid `sensitivity` values: `"Low"`, `"Middle"`, `"High"`. Devices without SMD return `supported: false` on `GET` and HTTP `501` on `POST`.

---

#### 4. Active Deterrence (`GET/POST /api/deterrence`)

Controls strobe white light and siren/speaker via `CoaxialControlIO.getCaps`, `getStatus`, and `control`.

**`GET /api/deterrence?id=cam-imou-02&channel=0`** *(Admin)*
```json
{
  "supportedLight": true,
  "supportedSpeaker": true,
  "lightOn": false,
  "speakerOn": false
}
```

**`POST /api/deterrence`** *(Admin)*
```json
{
  "id": "cam-imou-02",
  "channel": 0,
  "target": "white_light",
  "enable": true
}
```
Valid `target` values: `"white_light"` (`CoaxialControlIO` `Type=1`) or `"speaker"` (`Type=2`). Verifies `CoaxialControlIO.getCaps` first and returns HTTP `501` cleanly when unsupported on the SKU.

---

#### 5. Imou PTZ Extras — SmartTrack & LensMask (`GET/POST /api/ptz/imou-extras`)

Controls Imou PTZ auto-tracking (`LeSmartTrack`) and physical lens privacy shutter (`LeLensMask`).

**`GET /api/ptz/imou-extras?id=cam-imou-a32&channel=0`** *(Admin)*
```json
{
  "supportedSmartTrack": true,
  "supportedLensMask": true,
  "smartTrack": true,
  "lensMask": false
}
```

**`POST /api/ptz/imou-extras`** *(Admin — omit either boolean to leave it untouched)*
```json
{
  "id": "cam-imou-a32",
  "channel": 0,
  "smartTrack": true,
  "lensMask": false
}
```

---

#### 6. NVR Live Channels (`GET /api/nvr/channels/live`)

Merges `LogicDeviceManager.getCameraAll`, `LogicDeviceManager.getCameraState({"uniqueChannels":[-1]})`, and `LogicDeviceManager.getVideoInputChannels` (with `RemoteDevice` fallback). **Passwords are never included.**

**`GET /api/nvr/channels/live?id=nvr-dahua-01`** *(Viewer / Admin)*
```json
{
  "id": "nvr-dahua-01",
  "totalChannels": 32,
  "activeChannels": 14,
  "channels": [
    {
      "channel": 0,
      "name": "Cam 01 - Gate",
      "ip": "192.168.1.101",
      "port": 37777,
      "protocol": "Private",
      "vendor": "Dahua",
      "username": "admin",
      "status": "Connected",
      "online": true,
      "videoStandard": "PAL",
      "bitRateKbps": 2048
    }
  ]
}
```
Normalized `status` values: `"Connected"`, `"Disconnected"`, `"Unconfigured"`.

---

#### 7. NVR LAN Camera Discovery (`POST /api/nvr/channels/discover`)

Triggers `deviceDiscovery.factory.instance` → `deviceDiscovery.ipScan` → `defer deviceDiscovery.destroy` directly from the NVR's network interface. If `ipBegin`/`ipEnd` are omitted, automatically derives the NVR's default `/24` subnet.

**`POST /api/nvr/channels/discover`** *(Admin)*
```json
{
  "id": "nvr-dahua-01",
  "ipBegin": "192.168.1.1",
  "ipEnd": "192.168.1.254",
  "timeoutSeconds": 8
}
```
Response:
```json
{
  "id": "nvr-dahua-01",
  "devices": [
    {
      "ip": "192.168.1.105",
      "port": 37777,
      "vendor": "Dahua",
      "model": "DH-IPC-HFW1230S1P",
      "mac": "00:11:22:33:44:55",
      "serial": "8J00000PAZ00005",
      "protocol": "Private"
    }
  ]
}
```

---

#### 8. NVR Channel Management CRUD (`POST /api/nvr/channels/manage`)

Adds, updates, or deletes an IP camera bound to a 0-based NVR channel via `LogicDeviceManager.{addCamera,setCamera,deleteCameraByGroup}` (with `RemoteDevice` fallback).

**`POST /api/nvr/channels/manage`** *(Admin)*
```json
{
  "id": "nvr-dahua-01",
  "action": "add",
  "channel": 15,
  "name": "Cam 16 - Lobby",
  "ip": "192.168.1.116",
  "port": 37777,
  "protocol": "Private",
  "username": "admin",
  "password": "<write-only-camera-password>"
}
```
Supported `action` values: `"add"`, `"update"` (omitting `password` preserves the existing credential on the NVR), `"delete"` (requires only `id`, `action`, `channel`).
Response: `{ "ok": true, "action": "add", "channel": 15 }`.

---

#### 9. Device Audit & Event Logs (`GET /api/device-logs`)

Queries `log.factory.instance` → `log.startFind` → `log.getCount` → paginated `log.doFind` → `defer log.stopFind + log.destroy`. Automatically handles NVR `StartTime`/`EndTime` vs IPC `BeginTime`/`EndTime` (`268959743`) and Imou `MaxSize=0`.

**`GET /api/device-logs?id=nvr-dahua-01&start=2026-12-06%2000:00:00&end=2026-12-07%2023:59:59&limit=100`** *(Admin)*
```json
{
  "id": "nvr-dahua-01",
  "total": 2,
  "logs": [
    {
      "time": "2026-12-07 09:14:22",
      "type": "Account.LogIn",
      "user": "admin",
      "detail": "Address=192.168.1.10, Type=TCP"
    },
    {
      "time": "2026-12-07 09:15:05",
      "type": "Config.Save",
      "user": "admin",
      "detail": "Name=Encode"
    }
  ]
}
```

---

#### 10. Users, Groups & Active Sessions (`GET /api/users-sessions`)

Queries `userManager.getUserInfoAll`, `getGroupInfoAll`, and `getActiveUserInfoAll`. **Zero password hashes are returned.**

**`GET /api/users-sessions?id=nvr-dahua-01`** *(Admin)*
```json
{
  "id": "nvr-dahua-01",
  "authorityLimited": false,
  "users": [
    { "id": 1, "name": "admin", "group": "admin", "reserved": true, "sharable": true }
  ],
  "groups": [
    { "name": "admin", "memo": "Administrators" },
    { "name": "user", "memo": "Operators" }
  ],
  "sessions": [
    {
      "id": 2147483651,
      "name": "admin",
      "group": "admin",
      "clientAddress": "192.168.1.10",
      "clientType": "DVRIP",
      "loginTime": "2026-12-07 09:14:22"
    }
  ]
}
```

---

#### 11. Kick Active Client Session (`POST /api/users-sessions/kick`)

Forcibly disconnects an active session by ID via `userManager.kickOut`.

**`POST /api/users-sessions/kick`** *(Admin)*
```json
{
  "id": "nvr-dahua-01",
  "sessionId": 2147483651
}
```
Response: `{ "ok": true }`.

---

#### 12. Create / Delete Device User (`POST /api/users-sessions/user`)

Creates or removes a device account via `userManager.addUser` / `userManager.deleteUser`. Uses gen2 realm-hashed credentials first with automatic legacy fallback; never echoes credentials in errors.

**`POST /api/users-sessions/user`** *(Admin)*
```json
{
  "id": "nvr-dahua-01",
  "action": "create",
  "name": "operator1",
  "password": "<new-account-password>",
  "group": "user",
  "memo": "Front desk viewer"
}
```
To delete: `{ "id": "nvr-dahua-01", "action": "delete", "name": "operator1" }`.
Response: `{ "ok": true }`.

---

#### 13. Sanitized Config Backup Export (`POST /api/config/backup`)

Invokes `configManager.exportPackConfig` and returns **sanitized metadata only** (size, SHA-256 digest, section names, format — raw payload stays out of JSON).

**`POST /api/config/backup`** *(Admin)*
```json
{
  "id": "nvr-dahua-01"
}
```
Response:
```json
{
  "id": "nvr-dahua-01",
  "sizeBytes": 48192,
  "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "sections": ["ChannelTitle", "Encode", "General", "Record", "VideoWidget"],
  "format": "pack"
}
```

---

#### 14. Safe Selective Config Restore (`POST /api/config/restore-safe`)

Invokes `configManager.restoreExcept` to reset device settings back to factory defaults **while preserving network, Wi-Fi, service ports, and user accounts** (`DefaultRestorePreserveTables = ["Network", "WLan", "DVRIP", "Web", "Https", "RTSP", "User"]`).

**`POST /api/config/restore-safe`** *(Admin)*
```json
{
  "id": "nvr-dahua-01",
  "confirm": "RESTORE_EXCEPT_NETWORK",
  "preserveTables": ["Network", "WLan", "DVRIP", "Web", "Https", "RTSP", "User"]
}
```
- **Mandatory Safety Guard**: If `confirm` is missing or not strictly `"RESTORE_EXCEPT_NETWORK"`, the server returns `HTTP 400 Bad Request` and sends **zero** commands to the device.
- If `preserveTables` is omitted, defaults to `DefaultRestorePreserveTables`.
- Response: `{ "ok": true, "preservedTables": ["Network", "WLan", "DVRIP", "Web", "Https", "RTSP", "User"] }`.

---

## 4. Complete MCP Tool Reference

`kspcam`'s built-in MCP server (`kspcam --mcp` over stdio, or HTTP/SSE at `/mcp`) exposes both the shared multi-vendor suite and the 14 SmartPSS-specific operational tools.

### 4.1 All 30 Shared iVMS/SmartPSS MCP Tools (Now Supported on Dahua/KBVision/Imou!)

Because `*dahuaCamera` implements all 12 shared `camera_ivms_types.go` interfaces over pure DVRIP (`:37777`/`:8888`), **every one of the 30 iVMS MCP tools** (plus `kspcam_get_picture` & `kspcam_set_picture`) now works transparently on **Dahua, KBVision, and Imou** devices as well as Hikvision/EZVIZ:

| Category | Shared MCP Tools (30 Tools + 2 Picture Tools) |
|---|---|
| **Storage & Recording (5)** | `kspcam_get_storage`, `kspcam_format_storage`, `kspcam_set_storage_property`, `kspcam_get_record_schedule`, `kspcam_set_record_schedule` |
| **Time & DST (2)** | `kspcam_get_device_time`, `kspcam_set_device_time` *(Zero-`:80` on Dahua!)* |
| **PTZ & Presets (2)** | `kspcam_ptz_move` *(speed `1..8` on Dahua)*, `kspcam_ptz_preset` *(presets `1..300` on Dahua)* |
| **Network, Ports & Wi-Fi (5)** | `kspcam_set_network`, `kspcam_get_wifi`, `kspcam_set_wifi`, `kspcam_get_network_advanced`, `kspcam_set_network_advanced` |
| **Audio (2)** | `kspcam_get_audio`, `kspcam_set_audio` *(incl. Dahua denoise, Mic/LineIn, AudioDetect)* |
| **OSD & Privacy Mask (5)** | `kspcam_get_channel_info`, `kspcam_get_osd_config`, `kspcam_set_osd_config` *(incl. Dahua `VideoWaterMark`)*, `kspcam_get_privacy_mask`, `kspcam_set_privacy_mask` |
| **Motion & Exceptions (4)** | `kspcam_get_motion`, `kspcam_set_motion`, `kspcam_get_exceptions`, `kspcam_set_exceptions` |
| **Cloud / P2P (2)** | `kspcam_get_ezviz_cloud`, `kspcam_set_ezviz_cloud` *(maps Dahua `VSP_PaaS` / `T2UServer`)* |
| **Security & Capabilities (3)** | `kspcam_get_security`, `kspcam_set_security`, `kspcam_get_capabilities` |
| **Picture / Color / ISP (2)** | `kspcam_get_picture`, `kspcam_set_picture` *(Zero-`:80` `devVideoInput.getCapsEx` on Dahua!)* |

### 4.2 14 New SmartPSS MCP Tools

| # | MCP Tool | Required Args | Optional Args | Purpose |
|---:|---|---|---|---|
| 1 | `kspcam_get_hdd_smart` | `id` | `timeoutSeconds` | Read physical HDD S.M.A.R.T. health, temperature °C (`healthy`/`warning`/`critical`), power-on hours, bad sectors, and microSD CID info |
| 2 | `kspcam_get_system_telemetry` | `id` | `timeoutSeconds` | Read live CPU %, RAM total/free/used MB, uptime, hardware/firmware version, and serial number |
| 3 | `kspcam_get_smd` | `id` | `channel`, `timeoutSeconds` | Read Smart Motion Detection (SMD 4.0) enable, sensitivity (`Low`/`Middle`/`High`), and Human/Vehicle/Animal flags |
| 4 | `kspcam_set_smd` | `id` | `channel`, `enabled`, `sensitivity`, `human`, `vehicle`, `animal`, `timeoutSeconds` | Update SMD 4.0 AI detection filters via lossless RMW |
| 5 | `kspcam_get_deterrence` | `id` | `channel`, `timeoutSeconds` | Check Active Deterrence (`CoaxialControlIO`) support and live WhiteLight / Speaker state |
| 6 | `kspcam_trigger_deterrence` | `id`, `target`, `enable` | `channel`, `timeoutSeconds` | Trigger or stop `white_light` strobe or `speaker` siren (verifies caps before firing) |
| 7 | `kspcam_get_imou_ptz_extras` | `id` | `channel`, `timeoutSeconds` | Read Imou `LeSmartTrack` auto-tracking and `LeLensMask` privacy shutter state |
| 8 | `kspcam_set_imou_ptz_extras` | `id` | `channel`, `smartTrack`, `lensMask`, `timeoutSeconds` | Toggle Imou SmartTrack auto-tracking and/or physical LensMask shutter |
| 9 | `kspcam_get_nvr_channels_live` | `id` | `timeoutSeconds` | Inspect live NVR/XVR channel roster with connection status, IP, port, protocol, and bitrate (never returns passwords) |
| 10 | `kspcam_discover_nvr_lan` | `id` | `ipBegin`, `ipEnd`, `timeoutSeconds` | Trigger NVR-side LAN IP camera discovery (`deviceDiscovery.ipScan`) |
| 11 | `kspcam_manage_nvr_channel` | `id`, `action`, `channel` | `name`, `ip`, `port`, `protocol`, `username`, `password`, `timeoutSeconds` | Add, update, or delete an IP camera channel on a Dahua/KBVision NVR |
| 12 | `kspcam_query_device_logs` | `id` | `start`, `end`, `limit`, `timeoutSeconds` | Query sanitized device audit/event logs (`StartTime`/`BeginTime` auto-handled; Imou `MaxSize=0` returns `[]`) |
| 13 | `kspcam_get_users_sessions` | `id` | `timeoutSeconds` | List device users, permission groups, and active client sessions (0 password hashes; graceful `285278249` degradation) |
| 14 | `kspcam_kick_session` | `id`, `sessionId` | `timeoutSeconds` | Forcibly disconnect an active client session via `userManager.kickOut` |

---

## 5. Field-Verified Firmware Matrix & Quirks

### 5.1 Field-Verified Hardware Matrix

| Device Family / Model | DVRIP Port | Web Port Quirk | Storage / S.M.A.R.T. | SMD / Motion / Deterrence | PTZ / Imou Extras | Audit Logs & Security Notes |
|---|---|---|---|---|---|---|
| **Dahua NVR** (`DHI-NVR4232-4KS3`) | `:37777` (STARTTLS capable) | `Web.Port=81` (HTTP `:80` closed — Zero-`:80` critical!) | SATA HDDs via `StorageDeviceManager` + `devStorage.getSmartValue` | `LocalSmartMotionDetect[ch]`; delegates local `MotionDetect` to IPCs (`Supported=false`) | `ptz.getPresets` (`1..300`) | `log.startFind` requires `StartTime`/`EndTime` (`BeginTime` returns `268959743`); full `LogicDeviceManager` + `deviceDiscovery.ipScan` |
| **KBVision XVR** (`KX-A7108SD6`) | `:37777` or `:8888` fallback | Standard or remapped | SATA HDDs via `StorageDeviceManager` + S.M.A.R.T. | `MotionDetect[ch]` + `SmartMotionDetect[ch]` / `LocalSmartMotionDetect[ch]` | `ptz.getPresets` (`1..300`) | Hybrid local CVI + remote IP channels (`CurLocal` + `CurRemote` in `getVideoInputChannels`) |
| **Dahua IPC** (`DH-IPC-HFW1230S1P`) | `:37777` | Optional `:80` | microSD/MMC (when equipped) via `storage.getDeviceAllInfo` + `CIDInfo` | `MotionDetect[ch]` (`18×22` V3 `MotionDetectWindow[0]`) + `SmartMotionDetect[ch]` | Fixed IPC (PTZ unsupported) | Some IPC builds require `BeginTime`/`EndTime` in `log.startFind` (auto-retried on `268959743`) |
| **Imou IPC FamA** (`IPC-A22EP-D`) | `:37777` | Stub / closed | microSD only; **empty slot** returns `result:false` + `params.info:[]` (treated as `0` disks) | `MotionDetect[ch]`; `CoaxialControlIO` `SupportControlSpeaker=0` → clean `501` | `LeCollectionPoint` presets + **`LeSmartTrack`**, **no `LeLensMask`** | `log.getCaps` reports **`MaxSize=0`** → clean empty log list `[]` |
| **Imou IPC FamB / H2** (`IPC-A32EP-L`) | `:37777` | Stub / closed | microSD + `CIDInfo`; empty slot handled cleanly | `MotionDetect[ch]`; `SmartMotionDetect[ch]` / `CoaxialControlIO` model-dependent | `LeCollectionPoint` presets + **`LeSmartTrack`** + **`LeLensMask`** (physical privacy shutter) | `log.getCaps` **`MaxSize=0`** → clean `[]`; `VSP_PaaS.Type="lechange"` |

### 5.2 Critical Firmware Quirks & Invariants

1. **`log.startFind` `StartTime`/`EndTime` vs `BeginTime`/`EndTime` + Imou `MaxSize=0`**:
   - Dahua NVRs (e.g. `DHI-NVR4232-4KS3`) require `condition: {"StartTime": ..., "EndTime": ...}` and reject `BeginTime` with error code `268959743`.
   - Certain Dahua IPC firmwares require `condition: {"BeginTime": ..., "EndTime": ...}` and reject `StartTime` with `268959743`.
   - `QueryDeviceLogs` always checks `log.getCaps` first (`MaxSize == 0` on consumer Imou cameras → immediately returns empty slice `[]` with `nil` error), tries `StartTime`/`EndTime`, and automatically falls back to `BeginTime`/`EndTime` on `268959743`. It always runs `defer log.stopFind` + `log.destroy`.
2. **Non-Admin `285278249` (`Authority:check failure`) Graceful Degradation**:
   - Restricted operator accounts (e.g. a live-view-only NVR user) receive JSON-RPC error `285278249` on admin-only tables (`SSHD`, `Telnet`, `AccessFilter`, `userManager.getUserInfoAll`, etc.).
   - Read endpoints (`GetSecurityDVRIP`, `GetUsersAndSessions`, `GetCloudP2P`, `GetNetworkAdvancedDVRIP`, `GetExceptionsDVRIP`) catch `285278249` per table/method, set `authorityLimited: true`, record `deniedTables`/`deniedMethods`, and return all permitted fields cleanly. Write endpoints return `ErrDVRIPAuthorityDenied` immediately without blind retries.
3. **HDD S.M.A.R.T. Thermal Thresholds & Raw Decoding**:
   - **Thermal classification** (surfaced in `/api/storage/smart`, `/api/nvr/health`, and Web UI badges):
     - **`< 55°C`**: **Healthy** (green — normal operating temperature)
     - **`55–59°C`**: **Warning** (amber — elevated thermal load; inspect NVR airflow/fan)
     - **`>= 60°C`**: **Critical** (red — dangerous overheating; immediate cooling/disk action required)
   - **Sector & cable health**: Flags `reallocatedSectors` (ID `5`), `pendingSectors` (ID `197`), `uncorrectableSectors` (ID `198`), `crcErrors` (ID `199`, SATA cable/backplane signal errors), `powerOnHours` (ID `9`), `readErrorRate` (ID `1`), and any ATA attribute where `Value <= Threshold`.
   - **48-bit packed temperature quirk**: Many SATA drives pack min/max temperature into upper bytes of attribute `194`/`190` raw data (`raw > 200`); `decodeSmartTemperatureC` extracts the lowest byte (`raw & 0xFF`) when `1..149`.
   - **SD/MMC & Imou fallback**: Non-SATA devices skip `getSmartValue` and enrich via `storage.getDeviceAllInfo` (`CIDInfo`) + `devStorage.getDeviceInfo`. Imou empty SD slots (`result: false` + empty `info: []`) return `[]` cleanly.
4. **PTZ Presets `1..300` & Imou PTZ Extras**:
   - Standard continuous pan/tilt/zoom codes clamp `arg2` (speed) to `[1..8]`.
   - Preset commands (`GotoPreset`, `SetPreset`, `ClearPreset`, including `"GotoPreset:12"` colon syntax) pass **`arg2 = presetNum` in `[1..300]`** without clamping to `8` (`arg1=0, arg3=0`).
   - `GetPTZPresets` queries `ptz.factory.instance` → `ptz.getPresets` → `defer ptz.destroy`, falling back to the full `LeCollectionPoint` table on Imou PTZ IPCs (which store presets as a flat array of point objects).
   - Imou `LeSmartTrack` (auto-tracking) is typically an array `[{"Enable": bool}]`; `LeLensMask` (physical shutter) is typically a flat object `{"Enable": bool}` and is absent on FamA models (`IPC-A22EP-D`) and standard Dahua IPCs.
5. **Other Wire-Verified Quirks**:
   - `AudioInDenoise`: firmware expects lowercase `"enable"` (not `"Enable"`) — preserved verbatim during lossless RMW.
   - `CoaxialControlIO.control`: sends structured `info: [{"Type": 1|2, "IO": 1|2}]` with automatic fallback to flat `{"Type", "IO"}`.
   - `VideoWidget` / `Covers[]`: Dahua uses a `0..8192` coordinate canvas (`[x1, y1, x2, y2]`) vs Hikvision's `704×576` PAL canvas.
   - Post-2024 DVRIP auth lockout (`0x01 0x04`): Lockout is enforced **per username across source IPs** (`LockLeftTime:1800`). Never retry blindly after `0x01 0x00` or `0x01 0x04`.

---

## 6. Operator Web UI Playbooks (SmartPSS Parity)

Open **Kho camera → click any Dahua / KBVision / Imou device** to access all 8 detail tabs alongside the live preview pane:

1. **HDD S.M.A.R.T. & System Telemetry (Tab Bảo trì)**:
   - Monitor disk temperatures (`<55°C` green, `55–59°C` amber, `>=60°C` red), power-on hours, bad/reallocated/pending/uncorrectable sectors, CRC errors, and microSD CID info.
   - Inspect live CPU%, RAM used/total MB, uptime, and firmware pills.
2. **NVR Live Channels, LAN Discovery & CRUD (Tab Bảo trì on NVRs)**:
   - View every NVR channel's status badge (`Connected` / `Disconnected` / `Unconfigured`), IP, port, protocol, and bitrate.
   - Click **Quét camera LAN từ NVR** to run on-NVR `deviceDiscovery.ipScan`, then add, edit, or remove IP camera slots directly.
3. **SMD 4.0 & Motion Detection 18×22 (Tab Chuyển động & Cảnh báo)**:
   - Paint zones on the interactive `18×22` grid, enable **SMD 4.0** (**Người / Xe / Thú cưng**, sensitivity `Low`/`Middle`/`High`), and configure the 5 **System Exception** alarm rows.
4. **Audio, Denoise & Active Deterrence (Tab Âm thanh)**:
   - Configure Main/Sub stream audio (`AAC` recommended), Mic/Speaker volume, **Lọc nhiễu âm thanh**, `Mic`/`LineIn`, **Phát hiện âm thanh bất thường**, and toggle **Răn đe chủ động (Đèn chớp & Loa hú)** on supported cameras.
5. **OSD, Anti-Tamper Watermark & 4-Zone Privacy Mask (Tab Tên & OSD)**:
   - Position channel title and timestamp, enable **Watermark chống giả mạo (`VideoWaterMark`)**, and place up to 4 privacy masks (`0..8192` canvas).
6. **PTZ Presets `1–300` & Imou SmartTrack / LensMask (Tab PTZ)**:
   - Pan/tilt/zoom at speed `1–8`, list/goto/set/clear presets `1–300`, and toggle **Theo dõi thông minh (SmartTrack)** or **Che ống kính riêng tư (LensMask)** on Imou PTZ models.
7. **Cloud P2P, Service Ports / UPnP & Security Hardening (Tab Mạng & Bảo trì)**:
   - Toggle **Dahua / Imou P2P Cloud** off for air-gapped LAN sites, inspect/adjust `DVRIP`/`Web`/`HTTPS`/`RTSP` ports, `MTU`, and active UPnP port mappings, and harden `ONVIF`/`CGI`/`SSH`/`Telnet`/`AccessFilter` (respecting `authorityLimited` badge on non-admin sessions).
8. **Audit Logs, Active Sessions & Safe Restore (Tab Bảo trì)**:
   - Search device logs by time range, inspect configured users and active sessions with one-click **Ngắt phiên (Kick)**, export sanitized config backup digests, or perform a safe factory restore (`RESTORE_EXCEPT_NETWORK`) that preserves IP/Wi-Fi/ports/users.
