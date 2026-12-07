# TVT Digital / Secuvision (`vendor: "tvt"`, NVMS-9000 XML/WS + ONVIF 19.6) — Pure-Go Configuration & NVR API Reference

Complete developer, AI-agent (MCP), and field-operator reference for the **pure-Go (`CGO_ENABLED=0`) TVT Digital / Secuvision (`NVMS-9000`)** NVR and IP camera suite in `kspcam`.

All capabilities operate natively over HTTP `:80` (Dual-Plane **NVMS-9000 XML + WebSocket** and **ONVIF 19.6 SOAP**) plus RTSP `:554`, with **zero cgo**, **zero vendor C SDKs**, and **zero browser ActiveX plugins**.

For wire-level challenge/response cryptography (`SHA512(MD5(pw)+"#"+nonce)`, AES-ECB-ZeroPad, `<auth>` blocks), WebSocket binary frame parsing (`"1111"` magic), opaque GUID channel ID caching, dual `<watermark>`/`<waterMark>` tags, NVMS error codes, and the ONVIF 19.6 off-by-one last-channel quirk, see [PROTOCOL-TVT.md](PROTOCOL-TVT.md). For sibling multi-vendor REST/MCP suites sharing the same unified endpoints and MCP tool names, see [SMARTPSS-DVRIP-API.md](SMARTPSS-DVRIP-API.md), [EZVIZ-IVMS-CONFIG-API.md](EZVIZ-IVMS-CONFIG-API.md), and [SEETONG-CONFIG-API.md](SEETONG-CONFIG-API.md).

---

## 1. Dual-Plane Architecture & Verified Hardware Baseline

`internal/tvt.Client` automatically negotiates the highest privilege plane supported by the configured device account on HTTP `:80`:

- **Plane 1 — Full XML Admin (`NVMS-9000` XML + WebSocket)**: Activated when `POST /reqLogin` + `POST /doLogin` succeeds (e.g., an NVR Web Administrator account). Unlocks the complete 300+ XML action suite, high-privilege `<auth>` operations (`formatDisk`, `editDiskMode`, `createUser`, `delUser`, `restoreDefaults`), AES-ECB-ZeroPad IPC credential provisioning, HDD S.M.A.R.T., AI Motion/SMD/Tripwire/Perimeter, Active Deterrence, SmartTrack, PoE power, LAN discovery, audit logs, and WebSocket binary configuration backup.
- **Plane 2 — ONVIF 19.6 SOAP Fallback (`WS-UsernameToken` SHA-1 Digest)**: Activated seamlessly when `POST /doLogin` rejects an ONVIF/RTSP-scoped media account (for example, an `rtsp` account returning `errorCode=536870948` on `/doLogin` while returning HTTP `200` across 12 ONVIF 19.6 services). Read/write operations available in ONVIF 19.6 continue working transparently; multi-source reads degrade gracefully with `"authorityLimited": true`; and XML-only endpoints return an explicit **HTTP `403 Forbidden`** (`camera.ErrAuthorityDenied`) without crashing or issuing blind retries.
- **Plane 3 — Zero-CPU RTSP Replay (`:554`)**: Works identically under both Web Admin and ONVIF/RTSP accounts using NVR wall-clock timezone auto-detection (`GetNVRTimezoneLocation`) and `+5s` `timelen` padding for `-c:v copy` MP4/MKV exports.

### 1.1 Field-Verified Hardware Baseline (Celestial Australia)

| Attribute | 16-Channel NVR: `NVR-0816B2-16P` | 4-Channel NVR: `NVR-0804B1-4P` |
|---|---|---|
| **Vendor / OEM** | TVT Digital / Secuvision Australia | TVT Digital / Secuvision Australia |
| **Model (`HardwareId`)** | `NVR-0816B2-16P` (`200006-V0`) | `NVR-0804B1-4P` (`200011-V0`) |
| **Verified Firmware** | `1.4.8.58721B230425.N0L.U1(16A22G)` | `1.4.10.63532B231010.N0L.U1(4A214)` |
| **Web SPA (`RES_V`)** | `20220914.01` (146 JS files, **307** XML actions) | `20230720.01` (162 JS files, **325** XML actions) |
| **Open TCP Ports** | **`80`** (XML + ONVIF + WS), **`554`** (RTSP), **`6036`** (TVT binary banner) | **`80`**, **`554`**, **`6036`** |
| **Timezone / DST / NTP** | AEDT POSIX **`EST-10EST,M10.1.0,M4.1.0/3`**, `DaylightSavings=true`, `time.windows.com` | AEDT POSIX **`EST-10EST,M10.1.0,M4.1.0/3`**, `DaylightSavings=true`, `time.windows.com` |
| **Channels & Streams** | 16 PoE/IP ch (`H.265 Main10` up to `3072×2048@20fps` & `2880×1620@30fps`; Sub `1280×720`/`704×480`) | 4 PoE/IP ch (`H.265 Main10` up to `3200×1800@20fps` & `3072×2048@20fps`; Sub `1280×720@30fps`) |
| **FW `1.4.10+` SMD Extension** | Tripwire / Perimeter `<objectFilter>` | Motion `<objectFilter>` (`person`/`car`/`motor`) + Tripwire / Perimeter |
| **ONVIF Off-By-One Last Channel** | `Ch16` omitted by `Media1`/`Media2`/`Imaging`/`GetSnapshotUri` — rescued by `GetOSDs`, `GetRecordings`, and direct `GET /onvif/snapshot?16_0` | `Ch04` omitted by `Media1`/`Media2`/`Imaging`/`GetSnapshotUri` — rescued by `GetOSDs`, `GetRecordings`, and direct `GET /onvif/snapshot?4_0` |

### 1.2 Dual-Plane Capability Matrix (Full XML Admin vs. ONVIF-Only `rtsp`)

| Capability / Surface | REST Route(s) | Plane 1: Full XML Admin (`NVMS-9000`) | Plane 2: ONVIF-Only (`rtsp`, ONVIF 19.6) |
|---|---|---|---|
| **Probe, Stream Encode & FPS** | `POST /api/probe`, `POST /api/apply`, `GET /api/fps-capability` | Full R/W (`queryNodeEncodeInfo` / `editNodeEncodeInfo`, `queryNetworkNodeEncodeInfo` / `editNetworkNodeEncodeInfo`; `H265S`/`H264S` SmartCodec) | Full R/W (`Media2.GetVideoEncoderConfigurations`, `GetVideoEncoderConfigurationOptions` [real `MaxFPS`], `SetVideoEncoderConfiguration`); Ch16/Ch04 omitted by ONVIF encoder |
| **Picture / Color / ISP** | `GET/POST /api/picture` | Full ISP R/W (`queryChlVideoParam` / `editChlVideoParam`: Brightness..Saturation, Sharpen, Denoise, Flip/Mirror/Rotate, WDR, BLC/HLC, IR-Cut, SmartIR, WhiteLight, WB, Antiflicker, Defog, Shutter, Gain) | Supported R/W (`/onvif/Imaging` `GetImagingSettings`/`SetImagingSettings`/`GetOptions`: Brightness, Saturation, Contrast, Sharpness, WB AUTO/MANUAL + Cr/CbGain, BLC, WDR, IrCutFilter) |
| **Snapshot (All `1..N` Channels)** | `GET /api/snapshot` | `POST /snapChlPicture` → ONVIF fallback → RTSP 1-frame | `GetSnapshotUri` → **direct `GET /onvif/snapshot?<ch1>_<stream>` (Digest/Basic, rescues `Ch16`/`Ch04`!)** → RTSP 1-frame |
| **Recordings & RTSP Replay** | `GET /api/recordings`, `GET /api/playback` | ONVIF Profile G `SearchRecording` (`O(1)` span + `FindEvents`) → `queryChlRecLog` fallback; RTSP `:554` copy | Identical full support (Profile G `GetRecordingInformation` + `FindEvents` + RTSP `:554` zero-CPU replay) |
| **Network (IPv4 / DHCP / DNS)** | `GET/POST /api/network` | Full R/W (`queryNetCfgV2` / `editNetCfgV2`, multi-NIC, IPv6, MTU) | Full R/W (`Device.GetNetworkInterfaces`/`SetNetworkInterfaces`, `GetDNS`/`SetDNS`, `GetNetworkDefaultGateway`/`SetNetworkDefaultGateway`) |
| **Network Advanced (Ports/UPnP/MTU)** | `GET/POST /api/network-advanced` | Full R/W (`queryNetPortCfg`, `queryRTSPServer`, `queryApiServer`, `queryUPnPCfg`, NIC MTU) | Partial R/W (`Device.GetNetworkProtocols`/`SetNetworkProtocols` HTTP/HTTPS/RTSP + NIC MTU; UPnP unavailable → `authorityLimited: true`) |
| **Device Clock, NTP, Zone & DST** | `GET/POST /api/device-time` | Full R/W (`queryTimeCfg` / `editTimeCfg`: `timezoneInfo`, `daylightSwitch`, `NTP`/`manually`, date/time format) | Full R/W (`Device.GetSystemDateAndTime`/`SetSystemDateAndTime`, `GetNTP`/`SetNTP`, POSIX TZ & DST) |
| **OSD, Channel Name, Watermark & Logo** | `GET /api/channel-info`, `POST /api/channel-name`, `GET/POST /api/osd-config` | Full R/W (`queryIPChlORChlOSD`/`editIPChlORChlOSD`, `editDev`, dual `<watermark>`/`<waterMark>` via `editChlWaterMark`, logo via `editIPChlORChlLogo`) | Supported R/W (`Media2.GetOSDs`/`SetOSD`/`GetOSDOptions` for PlainText name & DateAndTime across **all `1..N` incl. Ch16/Ch04**; watermark/logo XML-only) |
| **Audio Encode & Volumes** | `GET/POST /api/audio` | Full R/W (`queryAudioStreamConfig`/`editAudioStreamConfig`: `G711A`/`G711U`/`AAC`, `MIC`/`LIN`, Mic/Line/Out volumes, denoise, loudspeaker) | Supported R/W (`Media2.GetAudioEncoderConfigurations`/`SetAudioEncoderConfiguration` for codec/bitrate; volumes XML-only) |
| **PTZ Control & Presets (`1..255`)** | `POST /api/ptz`, `GET /api/ptz/presets` | Full R/W (`ptzMoveCall` speed `1..8`, `goToPtzPreset`, `queryChlPresetList`, `editChlPresetPosition`, `editChlPreset`, `delChlPreset`) | Full R/W (`/onvif/PTZ` `ContinuousMove`, `Stop`, `GetPresets`, `GotoPreset`, `SetPreset`, `RemovePreset`, `GetStatus`) |
| **Storage List, Format & Disk Mode** | `GET/POST /api/storage`, `POST /api/storage/mode` | Full R/W (`queryStorageDevInfo`, `queryDiskStatus`, `queryDiskDetailInfo`, `formatDisk` + `<auth>`, `queryDiskMode`/`editDiskMode` + `<auth>`) | **`403 Forbidden` (`ErrAuthorityDenied`)** *(archive span visible via `GetRecordingSummary`)* |
| **HDD S.M.A.R.T. Health** | `GET /api/storage/smart` | Full Read (`queryDiskSmartInfo` + `queryAllDisksHealthStatus` + `queryDiskHealthDetailInfo`; `<55°C`/`55–59°C`/`>=60°C`) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **Record Schedule & Overwrite** | `GET/POST /api/record-schedule` | Full R/W (`queryRecordScheduleList`/`editRecordScheduleList`, `queryScheduleList`/`querySchedule`/`editSchedule`, `queryRecordDistributeInfo`, `queryRecStatus`) | Read-only partial `workState` (from `GetRecordingInformation` + `GetVideoEncoderConfigurations`); **`POST` → `403 Forbidden` (`ErrAuthorityDenied`)** |
| **Privacy Mask (4 Zones)** | `GET/POST /api/privacy-mask` | Full R/W (`queryPrivacyMask` / `editPrivacyMask`, 4 zones, `black`/`white`/`gray`) | **`403 Forbidden` (`ErrAuthorityDenied`)** *(ONVIF `Media2.GetMasks` returns HTTP 400)* |
| **Motion Detection & Linkages** | `GET/POST /api/motion` | Full R/W (`queryMotion`/`editMotion`: `<param>` grid/sensitivity/holdTime + `<trigger>` linkages) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **Smart Motion Detection (SMD / AI)** | `GET/POST /api/smd` | Full R/W (FW `1.4.10+` Motion `<objectFilter>` Person/Car/Motor + `queryTripwire`/`queryPerimeter`) | **`403 Forbidden` (`ErrAuthorityDenied`)** *(ONVIF `Analytics` `RuleSupport=false`)* |
| **Active Deterrence (Light / Siren)** | `GET/POST /api/deterrence` | Full R/W (`queryWhiteLightAlarmOutCfg`, `queryAudioAlarmOutCfg`, `getAlarmOutStatus`/`setAlarmOutStatus`) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **PTZ SmartTrack (`imou-extras`)** | `GET/POST /api/ptz/imou-extras` | SmartTrack R/W (`queryBallIPCATCfg` / `editBallIPCATCfg`); `supportedLensMask: false` | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **System Exceptions (7 Types → 5 Rows)** | `GET/POST /api/exceptions` | Full R/W (`queryAbnormalTrigger` / `editAbnormalTrigger`) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **TVT Cloud P2P / NAT** | `GET/POST /api/ezviz-cloud`, `/api/cloud-p2p` | Full R/W (`queryP2PCfg`/`editP2PCfg` `NAT1_0`/`NAT2_0`, `querySecurityAccess`/`editSecurityAccess`; write-only code) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **Security Hardening** | `GET/POST /api/security` | Full R/W (`queryBasicCfg`, `queryRTSPServer`, `queryApiServer`, `queryOnvifCfg`, `queryPasswordSecurity`, `queryBlackAndWhiteList`, `queryArpCfg`) | Partial read (`GetDiscoveryMode`, `GetNetworkProtocols`, `authorityLimited: true`); **`POST` → `403 Forbidden` (`ErrAuthorityDenied`)** |
| **Auto-Reboot Maintenance** | `GET/POST /api/autoreboot` | Full R/W (`queryAutoMaintenance` / `editAutoMaintenance`, interval `1..365` days, `HH:MM`) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **Device Capabilities** | `GET /api/capabilities` | Full (`querySystemCaps` + `queryBasicCfg` + encode/audio caps; `vendor: "tvt"`, `maxPresets: 255`, `maxPTZSpeed: 8`) | Degraded (`GetServices` + `GetVideoEncoderConfigurationOptions` + `GetOSDOptions` + `Imaging.GetOptions`; XML-only flags `false`) |
| **System Telemetry** | `GET /api/system/telemetry` | Identity (`queryBasicCfg`) + bandwidth/NIC/PoE context (`CPU/RAM/Uptime = 0` honestly — NVMS exposes no raw CPU/RAM XML) | Identity (`Device.GetDeviceInformation`), `CPU/RAM/Uptime = 0`, **`authorityLimited: true`** |
| **NVR Live Channels** | `GET /api/nvr/channels/live` | Full (`queryDevList` + `queryOnlineChlList` + `queryChlStatus` + `queryPoePower`; 0 passwords) | **Live Read-Only Roster** (merges `GetRecordings` + `GetOSDs` real names + `GetVideoEncoderConfigurations`, incl. `Ch16`/`Ch04`!) |
| **NVR LAN Camera Discovery** | `POST /api/nvr/channels/discover` | Full (`queryLanFreeDeviceList`) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **NVR Channel Manage (CRUD)** | `POST /api/nvr/channels/manage` | Full (`createDevList` / `editDev` w/ AES-ECB-ZeroPad creds / `delDevList` + cache invalidation) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **Device Audit Logs** | `GET /api/device-logs` | Full paginated UTC logs (`queryLog`, `LOG_ALL`, up to 500/page) | **`403 Forbidden` (`ErrAuthorityDenied`)** *(ONVIF `GetSystemLog` returns HTTP 400)* |
| **Users & Active Sessions** | `GET /api/users-sessions` | Full (`queryUserList` + `queryAuthGroupList` + `queryOnlineUserInfo`; 0 hashes) | Degraded (`Device.GetUsers`, `sessions: []`, **`authorityLimited: true`**; 0 hashes) |
| **Create / Delete User** | `POST /api/users-sessions/user` | Full (`createUser` / `delUser` with `AuthBlockXML()`) | Supported (`Device.CreateUsers` / `Device.DeleteUsers` for ONVIF users) |
| **Kick Active Session** | `POST /api/users-sessions/kick` | **Honest `501 Not Implemented` (`ErrUnsupported`)** — NVMS-9000 has no force-kick RPC | **Honest `501 Not Implemented` (`ErrUnsupported`)** |
| **Change Account Password** | `POST /api/password` | Full (`editUserPassword` with `PasswordMD5Base64`) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **Remote Reboot** | `POST /api/reboot` | Full (`POST /reboot`) | Full (`Device.SystemReboot`) |
| **Config Backup Export** | `POST /api/config/backup` | Full (`POST /exportConfig` + pure-Go WebSocket `/requestWebsocketConnection` → SHA-256 + `sizeBytes` metadata only) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **Safe Selective Restore** | `POST /api/config/restore-safe` | Full (`POST /restoreDefaults` `<exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch>` + `AuthBlockXML()`, requires `confirm: "RESTORE_EXCEPT_NETWORK"`) | **`403 Forbidden` (`ErrAuthorityDenied`)** |
| **Wi-Fi Scan & Configuration** | `GET/POST /api/wifi`, `GET /api/wifi/scan` | **Honest `501 Not Implemented` (`ErrUnsupported`)** on wired NVRs | **Honest `501 Not Implemented` (`ErrUnsupported`)** |

---

## 2. REST API Conventions, RBAC & Security Invariants

- **Authentication & RBAC (`kspcam_session` cookie)**:
  - **Viewer** or **Admin** sessions may call read-only inspection `GET` routes permitted by `viewerAllowed` (`/api/cameras`, `/api/recordings`, `/api/live`, `/api/live/ws`, `/api/snapshot`, `/api/nvr/channels`, `/api/record-schedule`, `/api/audio`, `/api/osd-config`, `/api/privacy-mask`, `/api/motion`, `/api/exceptions`, `/api/ezviz-cloud`, `/api/cloud-p2p`, `/api/network-advanced`, `/api/security`, `/api/capabilities`, `/api/storage/smart`, `/api/system/telemetry`, `/api/nvr/channels/live`, `/api/ptz/presets`).
  - Sensitive admin-only `GET` routes (`/api/device-logs`, `/api/users-sessions`, `/api/smd`, `/api/deterrence`, `/api/ptz/imou-extras`, `/api/storage`, `/api/picture`, `/api/network`, `/api/device-time`, `/api/autoreboot`) and **all `POST` state-changing routes** require **Admin** privileges (`HTTP 403 Forbidden` for Viewer).
- **Common Parameters**:
  - `id` *(string, required)*: Device ID from `kspcam` inventory (query string on `GET`, JSON field on `POST`).
  - `channel` *(int, optional, default `0`)*: `0`-based channel index. When targeting a single-channel inventory entry representing an NVR channel (`device.NVRChannel > 0` and `!device.IsNVR`), `channel=0` automatically resolves to `device.NVRChannel - 1`. On the wire, `internal/tvt` transparently resolves `ch0` to the device's opaque string channel `@id` (GUID or `"1".."N"`) for XML calls and `1`-based tokens (`Profile_<ch1>_0`, `entities_<ch1>_0_1`, `Record_<ch1>_0`, `chID=<ch1>`) for ONVIF/RTSP calls.
  - `timeoutSeconds` *(int, optional)*: Per-request timeout override (defaults to `15s` in `internal/tvt`, or server `defaults.timeout_seconds`).
- **Standard HTTP Status Codes (`writeIVMSCameraErr`)**:
  - `200 OK`: Success (with post-write read-back verification on mutating endpoints).
  - `400 Bad Request`: Invalid JSON/parameter (`camera.ErrInvalidParam`, NVMS `536870943`/`536871004`, invalid IPv4/port/preset range, or missing `"confirm": "RESTORE_EXCEPT_NETWORK"`).
  - `401 Unauthorized`: Missing or expired `kspcam_session` cookie.
  - `403 Forbidden`: Either Viewer role attempting an Admin route, **or** device-level **`camera.ErrAuthorityDenied`** (NVMS error `536870953` or an ONVIF-only account such as `rtsp` invoking an XML-only endpoint).
  - `501 Not Implemented`: Capability genuinely unsupported by TVT NVMS-9000 or the target hardware (`camera.ErrUnsupported`, e.g., `POST /api/users-sessions/kick`, Wi-Fi on wired NVRs).
  - `502 Bad Gateway`: Device unreachable, login failure (`536870947`/`536870948` when ONVIF also fails), account lockout (`536870951`), or transport timeout.
- **Zero-Secret Redaction & Safety Invariants**:
  - `GET /api/nvr/channels/live` **never** returns stored remote IPC passwords (`Password` is write-only `json:"-"`). On write (`createDevList`/`editDev`), IPC passwords are encrypted on the wire with `AES-ECB-ZeroPad` using the session's `sessionKey` (`securityVer="1"`).
  - `GET /api/users-sessions` **never** returns password hashes (`UserItemXML` and `ONVIFUser` carry zero password fields).
  - `GET /api/ezviz-cloud` / `GET /api/cloud-p2p` **never** queries or echoes raw cloud security/verification codes (exposes only `hasVerifCode` / `hasSecurityCode` boolean; `NewSecurityCode` is write-only `json:"-"`).
  - `POST /api/config/backup` returns **sanitized metadata only** (`format`, `fileName`, `sizeBytes`, `sha256`, `sections`, `exportedAt`) — raw WebSocket config bytes (`OpaquePayload` `json:"-"`) never leave process memory over HTTP or MCP.
  - `POST /api/config/restore-safe` enforces `"confirm": "RESTORE_EXCEPT_NETWORK"` and always sends `<exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch>` + `AuthBlockXML()` so remote LAN access is never severed.
  - Stored device credentials in `cameras.yaml` are encrypted at rest with AES-GCM; error responses never echo plaintext credentials.

---

## 3. Complete REST API Reference for `vendor: "tvt"`

### 3.1 Core Device, Video, Network, Maintenance, Replay & Shinobi Endpoints

| Method & Path | Auth | Plane 1 (XML Admin) / Plane 2 (ONVIF 19.6) Wire Backing |
|---|---|---|
| `GET/POST /api/cameras` | Viewer (GET) / Admin (POST) | Inventory CRUD with `"vendor": "tvt"`, default `"port": 80`, optional `"rtspPort": 554`, `"isNvr": true`, `"nvrChannel": 1..N` |
| `POST /api/probe` | Admin | XML: `queryBasicCfg` (persists serial) + `queryNodeEncodeInfo` + `queryNetworkNodeEncodeInfo` + `queryIPChlORChlOSD`. ONVIF: `GetDeviceInformation` + `Media2.GetVideoEncoderConfigurations` + `Media2.GetOSDs` |
| `GET /api/fps-capability` | Admin | XML/ONVIF: `Media2.GetVideoEncoderConfigurationOptions` (real per-stream `maxFps`) with profile fallback |
| `POST /api/apply` | Admin | XML: `editNodeEncodeInfo` (Main, `H265S`/`H264S` SmartCodec) & `editNetworkNodeEncodeInfo` (Sub) + `editChlWaterMark`. ONVIF: `Media2.SetVideoEncoderConfiguration` |
| `GET/POST /api/picture` | Admin | XML: `queryChlVideoParam` / `editChlVideoParam` (full ISP). ONVIF: `/onvif/Imaging` `GetImagingSettings` / `SetImagingSettings` / `GetOptions` |
| `GET/POST /api/network` | Admin | XML: `queryNetCfgV2` / `editNetCfgV2`. ONVIF: `Device.GetNetworkInterfaces`/`SetNetworkInterfaces`, `GetDNS`/`SetDNS`, `GetNetworkDefaultGateway`/`SetNetworkDefaultGateway` |
| `GET/POST /api/autoreboot` | Admin | XML: `queryAutoMaintenance` / `editAutoMaintenance` (`switch`, `interval: 1..365`, `time: "HH:MM"`). ONVIF-only: **`403 ErrAuthorityDenied`** |
| `GET/POST /api/storage` | Admin | XML: `queryStorageDevInfo` + `queryDiskStatus` + `queryDiskDetailInfo`; `POST` format via `formatDisk` + `AuthBlockXML()`. ONVIF-only: **`403 ErrAuthorityDenied`** |
| `POST /api/ptz` | Admin | XML: `ptzMoveCall` (`Up`..`RightDown`, `ZoomIn`/`ZoomOut`, `Near`/`Far`, `IrisOpen`/`IrisClose`, `StopAction`; speed `1..8`), `goToPtzPreset`/`editChlPresetPosition`/`delChlPreset` (**presets `1..255`**). ONVIF: `/onvif/PTZ` `ContinuousMove`/`Stop`/`GotoPreset`/`SetPreset`/`RemovePreset` |
| `POST /api/password` | Admin | XML: `editUserPassword` (`PasswordMD5Base64` old + new). ONVIF-only: **`403 ErrAuthorityDenied`** |
| `POST /api/reboot` | Admin | XML: `POST /reboot`. ONVIF: `Device.SystemReboot` |
| `GET /api/snapshot` | Viewer / Admin | 3-tier fallback: XML `snapChlPicture` → ONVIF `GetSnapshotUri` → **direct `GET /onvif/snapshot?<ch1>_<stream>` (Digest/Basic; rescues `Ch16`/`Ch04`)** → RTSP `ffmpeg` 1-frame |
| `GET /api/recordings`, `GET /api/playback` | Viewer / Admin | ONVIF Profile G `SearchRecording` (`GetRecordingInformation` + `FindEvents` `tns1:RecordingHistory/Recording/State` + `EndSearch`) → XML `queryChlRecLog` fallback; RTSP `:554` zero-CPU stream copy (`timelen = durSec + 5`, NVR local TZ) |
| `WS /api/live/ws` | Viewer / Admin | Live RTSP WebSocket preview via `tvt.BuildRTSPLivePath` (`/chID=<1..N>&streamType=main\|sub&linkType=tcp`) |
| `POST /api/scan` | Admin | Port-80 parallel enrichment (`enrichPort80TVT` → `POST /reqLogin` unauthenticated NVMS-9000 detection) + ONVIF WS-Discovery |
| `POST /api/import`, `POST /api/shinobi/sync-to-shinobi` | Admin | Auto-detects `/chID=<N>&streamType=...&linkType=...` (`IsTVTRTSPPath` / `ParseChannelFromRTSP`) → `vendor: "tvt"`, port `80`; sets Shinobi `acodec="no"` for G.711 zero-CPU recording |

---

### 3.2 All 12 Shared iVMS / SmartPSS Endpoints (`vendor: "tvt"`)

| # | Method & Path | Auth | Plane 1 (NVMS-9000 XML) | Plane 2 (ONVIF-Only `rtsp` Behavior) |
|---:|---|---|---|---|
| 1 | `GET/POST /api/record-schedule` | Viewer (GET) / Admin (POST) | `queryRecordScheduleList`/`editRecordScheduleList`, `queryScheduleList`/`querySchedule`/`editSchedule`, `queryRecordDistributeInfo`/`editRecordDistributeInfo`, `queryRecStatus` | `GET`: partial read-only `workState` from `GetRecordingInformation` + `GetVideoEncoderConfigurations`; `POST`: **`403 ErrAuthorityDenied`** |
| 2 | `POST /api/storage/mode` *(alias `/api/storage/property`)* | Admin | `queryDiskMode` / `editDiskMode` + `AuthBlockXML()` (`read/write`, `read`, `redundant`) & `editRecordDistributeInfo` (`loopRecSwitch`) | **`403 ErrAuthorityDenied`** |
| 3 | `GET/POST /api/audio` | Viewer (GET) / Admin (POST) | `queryAudioStreamConfig`/`editAudioStreamConfig` (`G711A`/`G711U`/`AAC`, `MIC`/`LIN`, `micInVolume`, `linInVolume`, `audioOutVolume`, `denoiseSwitch`, `loudSpeaker`) + `queryNodeEncodeInfo` `audio` | `GET`/`POST` encoder codec/bitrate via `Media2.GetAudioEncoderConfigurations`/`SetAudioEncoderConfiguration`; volume/input fields require XML Admin |
| 4 | `GET/POST /api/osd-config` | Viewer (GET) / Admin (POST) | `queryIPChlORChlOSD`/`editIPChlORChlOSD`, `editDev`, `queryChlWaterMark`/`editChlWaterMark` (dual `<watermark>`/`<waterMark>`), `queryIPChlORChlLogo`/`editIPChlORChlLogo` | `GET`/`POST` PlainText channel name & DateAndTime via `Media2.GetOSDs`/`SetOSD`/`GetOSDOptions` (**covers all `1..N` incl. `Ch16`/`Ch04`**); watermark/logo require XML Admin |
| 5 | `GET/POST /api/privacy-mask` | Viewer (GET) / Admin (POST) | `queryPrivacyMask` / `editPrivacyMask` (up to 4 rectangular zones, `color`: `black`/`white`/`gray`) | **`403 ErrAuthorityDenied`** |
| 6 | `GET/POST /api/motion` | Viewer (GET) / Admin (POST) | `queryMotion` / `editMotion` (`<requireField><param/></requireField>` grid/sensitivity/holdTime + `<requireField><trigger/></requireField>` linkages) | **`403 ErrAuthorityDenied`** |
| 7 | `GET/POST /api/exceptions` | Viewer (GET) / Admin (POST) | `queryAbnormalTrigger` / `editAbnormalTrigger` mapping NVMS `diskFull`, `diskRWError` (+ `noDisk`/`raidException`), `networkBreak`, `ipConflict`, `illegalAccess` ↔ canonical 5 rows | **`403 ErrAuthorityDenied`** |
| 8 | `GET/POST /api/ezviz-cloud` *(alias `/api/cloud-p2p`)* | Viewer (GET) / Admin (POST) | `queryP2PCfg`/`editP2PCfg` (`NAT1_0`/`NAT2_0`, `natServerState`, `sn`, `qrCodeContent`) + `querySecurityAccess`/`editSecurityAccess` (`verifCode` write-only) | **`403 ErrAuthorityDenied`** |
| 9 | `GET/POST /api/network-advanced` | Viewer (GET) / Admin (POST) | `queryNetPortCfg`/`editNetPortCfg`, `queryRTSPServer`/`editRTSPServer`, `queryApiServer`/`editApiServer`, `queryUPnPCfg`/`editUPnPCfg`, `queryNetCfgV2` MTU | `GET`/`POST` HTTP/HTTPS/RTSP ports via `Device.GetNetworkProtocols`/`SetNetworkProtocols` + MTU via `GetNetworkInterfaces` (`authorityLimited: true` for UPnP/NetPort) |
| 10 | `GET/POST /api/security` | Viewer (GET) / Admin (POST) | `queryBasicCfg`, `queryRecordDistributeInfo`, `queryRTSPServer`, `queryApiServer`, `queryOnvifCfg`/`editOnvifCfg`, `queryPasswordSecurity`/`editPasswordSecurity`, `queryBlackAndWhiteList`/`editBlackAndWhiteList`, `queryArpCfg`/`editArpCfg` | `GET`: partial read (`GetDiscoveryMode`, `GetNetworkProtocols`, `authorityLimited: true`); `POST`: **`403 ErrAuthorityDenied`** |
| 11 | `GET/POST /api/device-time` | Admin | `queryTimeCfg` / `editTimeCfg` (Zone, DST `daylightSwitch`, `NTP`/`manually`, `ntpServer`, `currentTime`) | `GET`/`POST`: `Device.GetSystemDateAndTime`/`SetSystemDateAndTime` + `GetNTP`/`SetNTP` (POSIX TZ e.g. `EST-10EST,M10.1.0,M4.1.0/3`) |
| 12 | `GET /api/capabilities` | Viewer / Admin | `querySystemCaps` + `queryBasicCfg` + encoder/audio capabilities (`vendor: "tvt"`, `maxPresets: 255`, `maxPTZSpeed: 8`, accurate `supports*` flags) | Degraded (`GetServices` + `GetVideoEncoderConfigurationOptions` + `GetOSDOptions` + `Imaging.GetOptions`; XML-only `supports*` flags set to `false`) |

---

### 3.3 All 14 NVR Superpower Endpoints (+ `GET /api/ptz/presets`)

#### Summary Table

| # | Method & Path | Auth | Plane 1 (XML Admin) | Plane 2 (ONVIF-Only `rtsp`) |
|---:|---|---|---|---|
| 0 | `GET /api/ptz/presets` | Viewer / Admin | `queryChlPresetList` (`1..255`) | `/onvif/PTZ` `GetPresets` (`Profile_<ch1>_0`) |
| 1 | `GET /api/storage/smart` | Viewer / Admin | `queryStorageDevInfo` + `queryDiskStatus` + `queryDiskSmartInfo` + `queryAllDisksHealthStatus` + `queryDiskHealthDetailInfo` | **`403 ErrAuthorityDenied`** |
| 2 | `GET /api/system/telemetry` | Viewer / Admin | `queryBasicCfg` + `queryNetStatus` + `queryRecordDistributeInfo` + `queryPoePower` (`CPU/RAM/Uptime=0`) | `Device.GetDeviceInformation` (`CPU/RAM/Uptime=0`, **`authorityLimited: true`**) |
| 3 | `GET/POST /api/smd` | Admin | FW `1.4.10+` `queryMotion`/`editMotion` `<objectFilter>` + `queryTripwire`/`queryPerimeter` | **`403 ErrAuthorityDenied`** |
| 4 | `GET/POST /api/deterrence` | Admin | `queryWhiteLightAlarmOutCfg`/`editWhiteLightAlarmOutCfg` + `queryAudioAlarmOutCfg`/`editAudioAlarmOutCfg` + `getAlarmOutStatus`/`setAlarmOutStatus` | **`403 ErrAuthorityDenied`** |
| 5 | `GET/POST /api/ptz/imou-extras` | Admin | **TVT SmartTrack**: `queryBallIPCATCfg` / `editBallIPCATCfg` (`supportedLensMask: false`) | **`403 ErrAuthorityDenied`** |
| 6 | `GET /api/nvr/channels/live` | Viewer / Admin | `queryDevList` + `queryOnlineChlList` + `queryChlStatus` + `queryPoePower` (0 passwords) | **Live Read-Only Roster**: merges `GetRecordings` + `GetOSDs` + `GetVideoEncoderConfigurations` (all `1..N` incl. `Ch16`/`Ch04`!) |
| 7 | `POST /api/nvr/channels/discover` | Admin | `queryLanFreeDeviceList` (unadded LAN/PoE IP cameras) | **`403 ErrAuthorityDenied`** |
| 8 | `POST /api/nvr/channels/manage` | Admin | `createDevList` / `editDev` (AES-ECB-ZeroPad IPC creds) / `delDevList` + channel ID cache invalidation | **`403 ErrAuthorityDenied`** |
| 9 | `GET /api/device-logs` | Admin | `queryLog` (UTC `startTime`/`endTime`, `logType="LOG_ALL"`, paginated) | **`403 ErrAuthorityDenied`** |
| 10 | `GET /api/users-sessions` | Admin | `queryUserList` + `queryAuthGroupList` + `queryOnlineUserInfo` (0 password hashes) | `Device.GetUsers`, `sessions: []`, **`authorityLimited: true`** (0 hashes) |
| 11 | `POST /api/users-sessions/kick` | Admin | **Honest `501 ErrUnsupported`** (NVMS-9000 exposes no kick RPC) | **Honest `501 ErrUnsupported`** |
| 12 | `POST /api/users-sessions/user` | Admin | `createUser` / `delUser` with `AuthBlockXML()` | `Device.CreateUsers` / `Device.DeleteUsers` |
| 13 | `POST /api/config/backup` | Admin | `POST /exportConfig` + WebSocket `/requestWebsocketConnection` → SHA-256 + `sizeBytes` metadata only | **`403 ErrAuthorityDenied`** |
| 14 | `POST /api/config/restore-safe` | Admin | `POST /restoreDefaults` (`<exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch>` + `AuthBlockXML()`), requires `confirm: "RESTORE_EXCEPT_NETWORK"` | **`403 ErrAuthorityDenied`** |

---

#### Detailed Endpoint Specifications & Sanitized Payloads

##### 1. HDD S.M.A.R.T. Health (`GET /api/storage/smart`)
- **Dual-Plane**: XML Admin aggregates `queryStorageDevInfo` + `queryDiskStatus` + `queryDiskSmartInfo` + `queryAllDisksHealthStatus` + `queryDiskHealthDetailInfo` (never calls the non-existent `/queryDiskInfo`). ONVIF-only returns `HTTP 403 Forbidden` (`camera.ErrAuthorityDenied`).
- **Health Thresholds (`ClassifyDiskSMARTHealth`)**: `< 55°C` = `"healthy"`, `55–59°C` = `"warning"`, `>= 60°C` = `"critical"`; also escalates on uncorrectable (`187`/`198`), reallocated (`5`/`196`), pending (`197`) sectors, `Value <= Threshold`, or `bad`/`warning` disk status.

**`GET /api/storage/smart?id=nvr-tvt-16p`** *(Viewer / Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "disks": [
    {
      "name": "SATA-1",
      "model": "ST4000VX007-2DT166",
      "serial": "ZDH8A1B2",
      "bus": "SATA",
      "workGroup": "ReadWrite",
      "capacityMB": 3815447,
      "usedMB": 3420100,
      "temperatureC": 41,
      "powerOnHours": 14880,
      "reallocatedSectors": 0,
      "pendingSectors": 0,
      "uncorrectableSectors": 0,
      "crcErrors": 0,
      "health": "healthy",
      "smartSupported": true,
      "isSD": false,
      "attributes": [
        { "id": 5, "name": "Reallocated_Sector_Ct", "value": 100, "worst": 100, "threshold": 10, "raw": 0, "status": "normal" },
        { "id": 194, "name": "Temperature_Celsius", "value": 41, "worst": 48, "threshold": 0, "raw": 41, "status": "normal" }
      ]
    }
  ]
}
```

##### 2. System Telemetry (`GET /api/system/telemetry`)
- **Dual-Plane**: XML Admin calls `queryBasicCfg` (reading NVMS `<kenerlVersion>`) + `queryNetStatus` + `queryRecordDistributeInfo` + `queryPoePower`. ONVIF-only calls `Device.GetDeviceInformation` and sets `"authorityLimited": true`. Because NVMS-9000 exposes no raw CPU% / RAM% / uptime XML counters, `cpuUsagePercent`, `memoryTotalMB`, and `uptimeSeconds` honestly return `0`.

**`GET /api/system/telemetry?id=nvr-tvt-16p`** *(Viewer / Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "cpuUsagePercent": 0,
  "memoryTotalMB": 0,
  "memoryFreeMB": 0,
  "memoryUsedPercent": 0,
  "uptimeSeconds": 0,
  "serialNumber": "NF020086R54E",
  "deviceType": "NVR-0816B2-16P",
  "firmwareVersion": "1.4.8.58721B230425.N0L.U1(16A22G)",
  "authorityLimited": false
}
```

##### 3. Smart Motion Detection / AI ObjectFilter (`GET/POST /api/smd`)
- **Dual-Plane**: XML Admin reads/writes FW `1.4.10+` `queryMotion`/`editMotion` `<objectFilter>` (`<person>`, `<car>`, `<motor>`) and checks `queryTripwire`/`queryPerimeter` when motion object filters are absent. ONVIF-only returns `HTTP 403 Forbidden` (`camera.ErrAuthorityDenied`; ONVIF `Analytics` advertises `RuleSupport=false`).

**`POST /api/smd`** *(Admin)*
```json
{
  "id": "nvr-tvt-4p",
  "channel": 0,
  "enabled": true,
  "sensitivity": "Middle",
  "human": true,
  "vehicle": true
}
```

##### 4. Active Deterrence (`GET/POST /api/deterrence`)
- **Dual-Plane**: XML Admin reads/writes `queryWhiteLightAlarmOutCfg`/`editWhiteLightAlarmOutCfg` (`lightSwitch`, `durationTime` `1..60s`, `frequency`), `queryAudioAlarmOutCfg`/`editAudioAlarmOutCfg` (`switch`, `audioType`, `alarmTimes`, `audioVolume`), and `getAlarmOutStatus`/`setAlarmOutStatus`. ONVIF-only returns `HTTP 403 Forbidden`.

**`POST /api/deterrence`** *(Admin)*
```json
{
  "id": "nvr-tvt-4p",
  "channel": 0,
  "target": "white_light",
  "enable": true
}
```
Supported `target` values: `"white_light"` (strobe/spotlight) and `"speaker"` (siren/audio alarm out).

##### 5. PTZ SmartTrack (`GET/POST /api/ptz/imou-extras`)
- **Dual-Plane**: On `vendor: "tvt"`, this shared route maps directly to **TVT SmartTrack** (`POST /queryBallIPCATCfg` & `POST /editBallIPCATCfg`, controlling `<autoTrackSwitch>`/`<switch>`, `<trackDuration>`, `<returnHomeSwitch>`, `<returnHomeTime>`, `<sensitivity>`). Physical lens shutter is not a TVT feature (`"supportedLensMask": false`). ONVIF-only returns `HTTP 403 Forbidden`.

**`GET /api/ptz/imou-extras?id=nvr-tvt-16p&channel=1`** *(Admin)*
```json
{
  "supportedSmartTrack": true,
  "supportedLensMask": false,
  "smartTrack": true,
  "lensMask": false
}
```
**`POST /api/ptz/imou-extras`** *(Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "channel": 1,
  "smartTrack": true
}
```

##### 6. Live NVR Channels Roster (`GET /api/nvr/channels/live`)
- **Dual-Plane**:
  - **XML Admin**: Aggregates `queryDevList` (opaque `@id`, IP, port, protocol, model, username — **never password**) + `queryOnlineChlList` + `queryChlStatus` (`online`, `motionStatus`, `intelligentStatus`, `recStatus`) + `queryPoePower` (`totalPower`, `remainPower`, per-port `switch`/`power`).
  - **ONVIF-Only (`rtsp`)**: Returns a **live read-only roster** by merging `Recording.GetRecordings` + `Media2.GetOSDs` (real channel names!) + `Media2.GetVideoEncoderConfigurations` (codec/bitrate), guaranteeing that every channel `1..N` — **including the off-by-one last channel (`Ch16` `"Table 15"`, `Ch04` `"Table 2"`)** — is enumerated cleanly.

**`GET /api/nvr/channels/live?id=nvr-tvt-16p`** *(Viewer / Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "totalChannels": 16,
  "activeChannels": 16,
  "channels": [
    {
      "channel": 1,
      "deviceId": "{A1B2C3D4-0002}",
      "name": "Table 8",
      "ip": "192.168.1.102",
      "port": 80,
      "protocol": "TVT",
      "enable": true,
      "poe": true,
      "status": "Connected",
      "online": true,
      "bitRateKbps": 4096
    },
    {
      "channel": 15,
      "name": "Table 15",
      "enable": true,
      "status": "Connected",
      "online": true
    }
  ]
}
```

##### 7. NVR LAN / PoE Camera Discovery (`POST /api/nvr/channels/discover`)
- **Dual-Plane**: XML Admin invokes `POST /queryLanFreeDeviceList` to discover unadded IP cameras on the NVR's LAN and internal PoE switch. ONVIF-only returns `HTTP 403 Forbidden` (`camera.ErrAuthorityDenied`).

**`POST /api/nvr/channels/discover`** *(Admin)*
```json
{ "id": "nvr-tvt-16p", "timeoutSeconds": 15 }
```

##### 8. NVR Channel CRUD (`POST /api/nvr/channels/manage`)
- **Dual-Plane**: XML Admin maps `"add"` → `createDevList`, `"update"` → `editDev`, `"delete"` → `delDevList` (resolving 0-based `channel` to the opaque string `@id`, encrypting non-empty `password` with `AES-ECB-ZeroPad` + `securityVer="1"`, and calling `InvalidateChannelIDCache()` on success). ONVIF-only returns `HTTP 403 Forbidden`.

**`POST /api/nvr/channels/manage`** *(Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "action": "add",
  "channel": 15,
  "name": "Table 15",
  "ip": "192.168.1.116",
  "port": 80,
  "protocol": "ONVIF",
  "username": "admin",
  "password": "<write-only-camera-credential>"
}
```
Supported `action` values: `"add"`, `"update"` (omitting `password` preserves the stored credential), `"delete"` (requires `id`, `action`, `channel`).

##### 9. Device Audit & System Logs (`GET /api/device-logs`)
- **Dual-Plane**: XML Admin calls `POST /queryLog` with UTC `startTime`/`endTime`, `logType="LOG_ALL"`, `pageIndex`, and `pageSize` (clamped `<= 500`). ONVIF-only returns `HTTP 403 Forbidden` (`Device.GetSystemLog` returns HTTP 400 on TVT NVRs).

**`GET /api/device-logs?id=nvr-tvt-16p&start=2026-12-06%2000:00:00&end=2026-12-07%2023:59:59&limit=100`** *(Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "total": 1,
  "logs": [
    {
      "time": "2026-12-07 06:10:00",
      "type": "LOG_OPERATION",
      "user": "admin",
      "detail": "WEB 192.168.1.10 Edit encode configuration"
    }
  ]
}
```

##### 10. Users, Permission Groups & Active Sessions (`GET /api/users-sessions`)
- **Dual-Plane**:
  - **XML Admin**: Calls `queryUserList` + `queryAuthGroupList` + `queryOnlineUserInfo` (zero password hashes; reports `loginType`, `ip`, `time`, `previewChlCount`, `playbackChlCount`).
  - **ONVIF-Only (`rtsp`)**: Calls `Device.GetUsers` (zero password hashes), returns `sessions: []`, and sets `"authorityLimited": true`.

**`GET /api/users-sessions?id=nvr-tvt-16p`** *(Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "authorityLimited": false,
  "users": [
    { "name": "admin", "group": "Administrator", "reserved": true }
  ],
  "groups": [
    { "name": "Administrator" },
    { "name": "Operator" }
  ],
  "sessions": [
    {
      "id": 1,
      "name": "admin",
      "clientAddress": "192.168.1.10",
      "clientType": "WEB",
      "loginTime": "2026-12-07 06:00:12"
    }
  ]
}
```

##### 11. Kick Active Client Session (`POST /api/users-sessions/kick`)
- **Dual-Plane**: Returns **`HTTP 501 Not Implemented`** (`camera.ErrUnsupported`) on **both** XML Admin and ONVIF-only planes, because TVT NVMS-9000 firmware provides no force-disconnect RPC for active sessions.

##### 12. Create / Delete Device User (`POST /api/users-sessions/user`)
- **Dual-Plane**:
  - **XML Admin**: `"create"` calls `POST /createUser` (`PasswordMD5Base64` + `AuthBlockXML()`); `"delete"` calls `POST /delUser` (`AuthBlockXML()`).
  - **ONVIF-Only**: Calls `Device.CreateUsers` / `Device.DeleteUsers` (managing ONVIF users).

**`POST /api/users-sessions/user`** *(Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "action": "create",
  "name": "operator1",
  "password": "<write-only-new-credential>",
  "group": "Operator"
}
```

##### 13. Sanitized Config Backup Export (`POST /api/config/backup`)
- **Dual-Plane**: XML Admin calls `POST /exportConfig` and streams the binary configuration archive over pure-Go WebSocket (`ws://<host>:<port>/requestWebsocketConnection?sessionID=<sid>`, `/device/file/download/start` `file_id: "config_file"`), strips the NVMS binary header (`"1111"` or 4-byte length-prefixed JSON), enforces a `64 MiB` cap, and returns **sanitized metadata only** (`OpaquePayload` stays `json:"-"`). ONVIF-only returns `HTTP 403 Forbidden`.

**`POST /api/config/backup`** *(Admin)*
```json
{ "id": "nvr-tvt-16p" }
```
Response:
```json
{
  "id": "nvr-tvt-16p",
  "format": "tvt-nvms-config",
  "fileName": "tvt_config_backup.cfg",
  "sizeBytes": 131072,
  "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "sections": ["nvms-9000-binary-config"],
  "exportedAt": "2026-12-07T06:12:00Z"
}
```

##### 14. Safe Network-Preserving Factory Restore (`POST /api/config/restore-safe`)
- **Dual-Plane**: XML Admin invokes `POST /restoreDefaults` with `<exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch>` and `AuthBlockXML()`, preserving LAN IP, gateway, DNS, and ports. ONVIF-only returns `HTTP 403 Forbidden`.
- **Mandatory Safety Guard**: Any request omitting `"confirm": "RESTORE_EXCEPT_NETWORK"` is rejected with **`HTTP 400 Bad Request`** before contacting the NVR.

**`POST /api/config/restore-safe`** *(Admin)*
```json
{
  "id": "nvr-tvt-16p",
  "confirm": "RESTORE_EXCEPT_NETWORK"
}
```

---

## 4. Complete MCP Tool Reference (`vendor: "tvt"`)

`kspcam`'s built-in MCP server (`kspcam --mcp` over stdio, or HTTP/SSE at `/mcp`) dispatches every shared and NVR superpower tool purely by Go capability interface, enabling AI agents to operate TVT / Secuvision NVRs through the same unified tool catalog as Hikvision, Dahua, Xiongmai, and Seetong.

### 4.1 Core & Picture MCP Tools

| Category | MCP Tools | Dual-Plane Notes (`vendor: "tvt"`) |
|---|---|---|
| **Inventory & Discovery** | `kspcam_list_cameras`, `kspcam_upsert_camera`, `kspcam_delete_camera`, `kspcam_scan_lan`, `kspcam_probe_camera`, `kspcam_try_password` | `vendor: "tvt"`, default `port: 80`; `kspcam_scan_lan` identifies NVMS-9000 via unauthenticated `POST /reqLogin` |
| **Video Encode & OSD** | `kspcam_apply_profile`, `kspcam_set_channel_name`, `kspcam_set_osd` | XML Admin: full encode + `editDev` + dual watermark; ONVIF-only: `Media2` encode + `SetOSD` (all `1..N`) |
| **Picture / ISP** | `kspcam_get_picture`, `kspcam_set_picture` | XML Admin: full `queryChlVideoParam`/`editChlVideoParam`; ONVIF-only: `/onvif/Imaging` |
| **Snapshot, Replay & Health** | `kspcam_get_snapshot`, `kspcam_get_recordings`, `kspcam_get_nvr_health`, `kspcam_get_network` | `kspcam_get_snapshot` rescues `Ch16`/`Ch04` via direct `/onvif/snapshot?<ch1>_<stream>`; `kspcam_get_recordings` uses ONVIF Profile G `FindEvents` |
| **Reboot & Password** | `kspcam_reboot_camera`, `kspcam_change_password` | Reboot works on both planes; `kspcam_change_password` requires XML Admin (`editUserPassword`) |

### 4.2 All 30 Shared iVMS / SmartPSS MCP Tools (`tools_ivms.go`)

| Category | MCP Tool Names | XML Admin vs. ONVIF-Only (`rtsp`) |
|---|---|---|
| **Storage & Recording (5)** | `kspcam_get_storage`, `kspcam_format_storage`, `kspcam_set_storage_property`, `kspcam_get_record_schedule`, `kspcam_set_record_schedule` | XML Admin: Full (`queryStorageDevInfo`/`formatDisk`/`editDiskMode`/schedules); ONVIF-only: `get_record_schedule` partial read-only, others return `ErrAuthorityDenied` |
| **Time & DST (2)** | `kspcam_get_device_time`, `kspcam_set_device_time` | Full R/W on **both** XML Admin and ONVIF-only (supports AEDT POSIX TZ + DST + NTP) |
| **PTZ & Presets (2)** | `kspcam_ptz_move` *(speed `1..8`)*, `kspcam_ptz_preset` *(**presets `1..255`** on TVT)* | Full R/W on **both** XML Admin (`ptzMoveCall`/preset XML) and ONVIF-only (`/onvif/PTZ`) |
| **Network, Ports & Wi-Fi (5)** | `kspcam_set_network`, `kspcam_get_network_advanced`, `kspcam_set_network_advanced`, `kspcam_get_wifi`, `kspcam_set_wifi` | LAN & HTTP/HTTPS/RTSP ports work on **both** planes (UPnP/NetPort XML-only); `get_wifi`/`set_wifi` return honest `ErrUnsupported` on wired NVRs |
| **Audio (2)** | `kspcam_get_audio`, `kspcam_set_audio` | XML Admin: full codec/input/volume/denoise; ONVIF-only: `Media2` audio encoder |
| **OSD & Privacy Mask (5)** | `kspcam_get_channel_info`, `kspcam_get_osd_config`, `kspcam_set_osd_config`, `kspcam_get_privacy_mask`, `kspcam_set_privacy_mask` | Channel info & OSD work on **both** planes (all `1..N` incl. `Ch16`/`Ch04`); watermark/logo & 4-zone privacy mask require XML Admin (`ErrAuthorityDenied` on ONVIF-only) |
| **Motion & Exceptions (4)** | `kspcam_get_motion`, `kspcam_set_motion`, `kspcam_get_exceptions`, `kspcam_set_exceptions` | XML Admin: Full R/W (`queryMotion`/`queryAbnormalTrigger`); ONVIF-only: `ErrAuthorityDenied` |
| **TVT Cloud P2P (2)** | `kspcam_get_ezviz_cloud`, `kspcam_set_ezviz_cloud` | XML Admin: Full R/W (`queryP2PCfg`/`editP2PCfg` `NAT1_0`/`NAT2_0`, 0 raw security codes); ONVIF-only: `ErrAuthorityDenied` |
| **Security & Capabilities (3)** | `kspcam_get_security`, `kspcam_set_security`, `kspcam_get_capabilities` | XML Admin: Full; ONVIF-only: partial `get_security` (`authorityLimited: true`) & ONVIF `get_capabilities`, `set_security` returns `ErrAuthorityDenied` |

### 4.3 All 14 NVR Superpower MCP Tools (`tools_smartpss.go`)

| # | MCP Tool | Required Args | Optional Args | XML Admin (`NVMS-9000`) | ONVIF-Only (`rtsp`) |
|---:|---|---|---|---|---|
| 1 | `kspcam_get_hdd_smart` | `id` | `timeoutSeconds` | Full HDD S.M.A.R.T., temp °C (`<55`/`55–59`/`>=60`), sectors, health | `ErrAuthorityDenied` |
| 2 | `kspcam_get_system_telemetry` | `id` | `timeoutSeconds` | Model, serial, FW (`queryBasicCfg`); `CPU/RAM/Uptime = 0` | `GetDeviceInformation` (`authorityLimited: true`) |
| 3 | `kspcam_get_smd` | `id` | `channel`, `timeoutSeconds` | FW `1.4.10+` Motion `<objectFilter>` + Tripwire/Perimeter | `ErrAuthorityDenied` |
| 4 | `kspcam_set_smd` | `id` | `channel`, `enabled`, `sensitivity`, `human`, `vehicle`, `animal`, `timeoutSeconds` | Updates Motion `<objectFilter>` / smart rules | `ErrAuthorityDenied` |
| 5 | `kspcam_get_deterrence` | `id` | `channel`, `timeoutSeconds` | Reads WhiteLight + AudioAlarmOut + AlarmOut status | `ErrAuthorityDenied` |
| 6 | `kspcam_trigger_deterrence` | `id`, `target`, `enable` | `channel`, `timeoutSeconds` | Triggers/stops `white_light` or `speaker` | `ErrAuthorityDenied` |
| 7 | `kspcam_get_imou_ptz_extras` | `id` | `channel`, `timeoutSeconds` | Reads **TVT SmartTrack** (`queryBallIPCATCfg`); `supportedLensMask: false` | `ErrAuthorityDenied` |
| 8 | `kspcam_set_imou_ptz_extras` | `id` | `channel`, `smartTrack`, `lensMask`, `timeoutSeconds` | Toggles **TVT SmartTrack** (`editBallIPCATCfg`) | `ErrAuthorityDenied` |
| 9 | `kspcam_get_nvr_channels_live` | `id` | `timeoutSeconds` | Live channel roster + online/rec/PoE (0 passwords) | **Live read-only roster** (`GetRecordings`+`GetOSDs`+`Media2`, incl. `Ch16`/`Ch04`!) |
| 10 | `kspcam_discover_nvr_lan` | `id` | `ipBegin`, `ipEnd`, `timeoutSeconds` | NVR-side LAN/PoE discovery (`queryLanFreeDeviceList`) | `ErrAuthorityDenied` |
| 11 | `kspcam_manage_nvr_channel` | `id`, `action`, `channel` | `name`, `ip`, `port`, `protocol`, `username`, `password`, `timeoutSeconds` | Add/Update/Delete via `createDevList`/`editDev`/`delDevList` (AES-ECB creds) | `ErrAuthorityDenied` |
| 12 | `kspcam_query_device_logs` | `id` | `start`, `end`, `limit`, `timeoutSeconds` | Paginated UTC audit logs via `queryLog` (`LOG_ALL`) | `ErrAuthorityDenied` |
| 13 | `kspcam_get_users_sessions` | `id` | `timeoutSeconds` | Users, auth groups, online sessions (0 hashes) | `Device.GetUsers`, `sessions: []`, `authorityLimited: true` |
| 14 | `kspcam_kick_session` | `id`, `sessionId` | `timeoutSeconds` | **Honest `ErrUnsupported`** (NVMS-9000 has no kick RPC) | **Honest `ErrUnsupported`** |

*(Note: User CRUD `POST /api/users-sessions/user`, Config Backup `POST /api/config/backup`, Safe Restore `POST /api/config/restore-safe`, and Preset Listing `GET /api/ptz/presets` are exposed over the REST API and Web UI.)*

---

## 5. Field-Verified Quirks & Operational Guidance

1. **Handling ONVIF-Only (`rtsp`) vs. Full Web Admin Accounts**:
   - Many production TVT / Secuvision deployments provision a dedicated ONVIF/RTSP user (`rtsp`) for video ingest while keeping the Web Admin account restricted.
   - `kspcam` never fails onboarding on `rtsp` accounts: live view, snapshots (all `1..N` channels), Profile G timeline search, zero-CPU RTSP clip export, stream encode tuning, ONVIF Imaging, OSD, Audio encode, Network IP/DNS/Gateway, NTP/TZ/DST, PTZ, and read-only NVR channel rosters all work out of the box.
   - When an operator opens an XML-only feature (HDD S.M.A.R.T., Motion/SMD, Active Deterrence, Privacy Mask, LAN Discovery, Audit Logs, WebSocket Config Backup, Safe Restore), the REST API returns `HTTP 403 Forbidden` (`camera.ErrAuthorityDenied`) so callers and UIs can clearly advise upgrading the device entry to a Web Admin account.
2. **ONVIF Off-By-One Last-Channel Rescue (`Ch16` & `Ch04`)**:
   - Never rely solely on `Media1.GetProfiles` or `Media1.GetSnapshotUri` for channel counts or snapshots on TVT NVRs: both `NVR-0816B2-16P` (`1.4.8`) and `NVR-0804B1-4P` (`1.4.10`) omit the last channel (`Ch16` / `Ch04`) from `Media1`/`Media2`/`Imaging`.
   - `internal/tvt` automatically merges `Recording.GetRecordings` + `Media2.GetOSDs` for full channel discovery and falls back to `GET /onvif/snapshot?<ch1>_<stream>` (RFC 2617 Digest + Basic) for last-channel JPEGs.
3. **Opaque GUID `@id` Channel Addressing**:
   - NVMS-9000 channel IDs are opaque strings (`{GUID}` or numeric strings). Always pass `0`-based `channel` indices to `kspcam` REST/MCP endpoints; `internal/tvt.Client` resolves and caches the underlying `@id` automatically and invalidates the cache after any `createDevList`/`editDev`/`delDevList` mutation.
4. **High-Privilege `<auth>` Nonce Freshness**:
   - Operations carrying `<auth>` (`formatDisk`, `editDiskMode`, `createUser`, `delUser`, `restoreDefaults`) compute `SHA512(MD5(pw)+"#"+nonce)` lazily inside `callXMLBuilder`, so an automatic relogin triggered by session timeout `536871011` refreshes the `<auth>` digest transparently.
5. **Account Lockout Protection (`536870951`)**:
   - If `/doLogin` returns `errorCode=536870951` (`ErrAccountLocked`), `kspcam` aborts immediately without falling back to ONVIF or triggering retry loops that would extend the NVR lockout window.
6. **Zero-CPU Shinobi & Replay Best Practices**:
   - TVT NVRs stream `G.711` (`PCMU`/`PCMA`) audio by default. Keep Shinobi monitors configured with `acodec="no"` (applied automatically by `POST /api/shinobi/sync-to-shinobi`) to maintain `0%` CPU zero-transcoding.
   - RTSP replay URLs always format `date` and `time` in the NVR's local timezone (e.g., AEDT `UTC+11` with POSIX TZ `EST-10EST,M10.1.0,M4.1.0/3`) and add `+5s` to `timelen` to avoid premature TCP stream stalls across motion-recording boundaries.
