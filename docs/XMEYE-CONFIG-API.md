# Xiongmai / XMEye (`vendor: "xiongmai"`, Sofia TCP `:34567` + HTTP CGI `:80`) — Pure-Go Configuration & NVR Operations API

Complete developer, AI-agent (MCP), and field-operator reference for the **pure-Go (`CGO_ENABLED=0`) Xiongmai / XMEye / iCSee / Vitacam / JFTech** configuration and NVR operations suite in `kspcam`.

All capabilities run natively over **dual-transport auto-negotiation** — **Sofia binary TCP `:34567` (`MD5_8`)** and **HTTP CGI `:80` (`RSA-1024 + AES-128-CBC` ZeroPadding + RFC 6455 WebSocket)** — plus **UDP `:34569`** LAN discovery, with **zero cgo**, **zero ActiveX browser plugins**, and **zero vendor C SDKs**.

For wire-level 20-byte Sofia framing, RSA/AES handshake math, exact `MsgID`/CGI tables, `XMHead` playback demuxing, and field-captured hardware profiles, see [PROTOCOL-XIONGMAI.md](PROTOCOL-XIONGMAI.md). For sibling multi-vendor REST/MCP suites sharing the same unified endpoints and MCP tool names, see [SMARTPSS-DVRIP-API.md](SMARTPSS-DVRIP-API.md), [EZVIZ-IVMS-CONFIG-API.md](EZVIZ-IVMS-CONFIG-API.md), and [SEETONG-CONFIG-API.md](SEETONG-CONFIG-API.md).

---

## 1. Verified Hardware Baseline & Capability Matrix

Empirically verified (read-only) against live field hardware across all three Xiongmai firmware classes:

| Attribute | Dual-Stack 32-Ch NVR (`NBD80N32RA-KL-V3`) | Standalone 8 MB IPC (`IPC_NT98520_50N20-4L`) | RSA-Hardened 16-Ch NVR (`NBD80S16S-KL`) |
|---|---|---|---|
| **Device Type / Channels** | `DeviceType: 4` (`VideoIn: 0, Dig: 32`) | `DeviceType: 0` (`VideoIn: 1, AudioIn: 1`) | `VideoIn: 0, Dig: 16` |
| **Verified Firmware** | `V4.03.R11.H778024R.12201.140000.0000000` (`2024-03-26`) | `V5.00.R02.H65689J6.10000.140100.0000000` (`2022-09-27`) | `V4.03.R11.C6380233.12201.140000.0000000` (`2023-04-14`) |
| **Control Transports** | **BOTH** Sofia TCP `:34567` (`MD5_8`) **AND** HTTP CGI `:80` (RSA+AES) | **Sofia TCP `:34567` only** (HTTP `:80` closed) | **HTTP CGI `:80` (RSA+AES)** (`:34567` returns `Ret=205` → auto-fallback) |
| **Random Admin Alias** | Standard username | Standard username | `GetRandomUser` maps `admin` → `admin1` automatically |
| **Motion Grid (`1360 MotionArea`)** | **`16×12`** (resampled ↔ canonical `22×18`) | **`22×18`** (native 1:1) | `16×12` / `22×18` dynamic |
| **SMD / AI Table** | `Detect.Analyze.[ch]` (`PEARule`) + `Detect.CarShapeDetection.[ch]` | `Detect.HumanDetection.[ch]` (+ `CarShapeDetection`) | Model-dependent (`607` handled cleanly) |
| **Picture / ISP** | `AVEnc.VideoColor.[ch]` (`Camera.*` → `607`) | `AVEnc.VideoColor.[ch]` + `Camera.Param`/`ParamEx`/`WhiteLight`/`ClearFog` | `AVEnc.VideoColor.[ch]` |
| **Storage & Disk Health** | 1× 2 TB SATA HDD (`Status: 0`, **`smartSupported: false`**) | Diskless / SD model-dependent | 1× 1 TB SATA HDD (`Status: 0`, **`smartSupported: false`**) |
| **Snapshot Path** | `OPSnap` / HTTP / WS `HttpRealplay` / RTSP | `OPSnap` (`1560`, ~108 KB JPEG) / RTSP | WS `HttpRealplay` on `:80` / RTSP |

### 1.1 Dual-Transport Auto-Negotiation & Anti-Lockout Rules

- **Configured port `34567` (default) or `0`**: Tries `SofiaTCPTransport(:34567)` first; automatically falls back to `CGITransport(:80)` on `Ret = 205` (`ErrRSAHandshakeRequired`) or TCP dial failure (`ErrDialUnreachable`).
- **Configured port `80` (or custom HTTP port `!= 34567`)**: Tries `CGITransport` first; automatically falls back to `SofiaTCPTransport(:34567)` on dial error, timeout, or HTTP `404` (standalone IPCs).
- **Zero double-probe on bad credentials**: If the first transport returns `ErrAuthFailed` (`Ret = 106` / `203` or login-stage `107`) or `ErrAccountLocked` (`Ret = 206` / `207`), `Client` stops immediately without probing the second transport.

### 1.2 Full Capability Matrix (`vendor: "xiongmai"`)

The `*xiongmaiCamera` adapter implements the core `camera.Camera` surface + `PictureSettings` + **all 12 shared `camera_ivms_types.go` interfaces** + **9 of 10 SmartPSS/NVR superpower interfaces** (cleanly omitting Dahua/Imou-only `ImouPTZExtrasManager`):

| Capability | Xiongmai Wire Backing (Sofia `:34567` / CGI `:80`) | REST Endpoint(s) | Status |
|---|---|---|---|
| **Probe, Encode, FPS & Bulk Apply** | `AVEnc.Encode` / `bypass@AVEnc.Encode.[nDig]` / `NetWork.ChnStatus`, `1360 EncodeCapability` | `POST /api/probe`, `GET /api/fps-capability`, `POST /api/apply` | **Supported** *(persists `SerialNo` on `/api/probe`)* |
| **Picture / Color / ISP** | `AVEnc.VideoColor.[ch]` + IPC `Camera.Param`/`ParamEx`/`WhiteLight`/`ClearFog` | `GET/POST /api/picture` | **Supported** *(IPC ISP degrades cleanly on NVR `607`)* |
| **Record Schedule & Overwrite** | `Record.[ch]`, `General.General.OverWrite`, `WorkState.ChannelState[ch]`, `StorageInfo` | `GET/POST /api/record-schedule` | **Supported** |
| **Storage Info, Work Mode & Format** | `1020 StorageInfo` (`DirverType`), `1450 OPStorageManager` (`SetType` / `Clear`) | `GET/POST /api/storage`, `POST /api/storage/mode` (`/api/storage/property`) | **Supported** |
| **Audio Volume, Format & Stream Audio** | `fVideo.Volume.[ch]`, `fVideo.AudioInFormat.[ch]`, `AVEnc.Encode`/`Simplify.Encode`, `1360 TalkAudioFormat` | `GET/POST /api/audio` | **Supported** |
| **Full OSD & Channel Titles** | `AVEnc.VideoWidget.[ch]`, `1048/1046 ChannelTitle`, `fVideo.OSDInfo`, `General.Location`, `General.General.FontSize` | `GET /api/channel-info`, `POST /api/channel-name`, `POST /api/osd`, `GET/POST /api/osd-config` | **Supported** |
| **4-Zone Privacy Mask (`0..8192 ↔ 704×576`)** | `AVEnc.VideoWidget.[ch].Covers[]`, `1360 BlindCapability.BlindCoverNum` | `GET/POST /api/privacy-mask` | **Supported** |
| **Motion Detection (`16×12`/`22×18`)** | `Detect.MotionDetect.[ch]` + `1360 MotionArea` dynamic resampling | `GET/POST /api/motion` | **Supported** |
| **System Exceptions (5 Tables)** | `Storage.StorageLowSpace`/`Failure`/`NotExist`, `Alarm.NetAbort`, **`Alarm.NetIPConflict`** | `GET/POST /api/exceptions` | **Supported** *(partial `107` degradation)* |
| **XMEye / iCSee Cloud P2P** | `NetWork.Nat` + `Status.NatInfo` (handles `"Conneted"` typo) | `GET/POST /api/ezviz-cloud`, `GET/POST /api/cloud-p2p` | **Supported** |
| **Ethernet LAN, Ports, UPnP & MTU** | `NetWork.NetCommon`/`NetDHCP`/`NetDNS`, **`NetWork.Upnp`**, `NetWork.RTSP`, `NetWork.Nat.XMeyeMTU` | `GET/POST /api/network`, `GET/POST /api/network-advanced` | **Supported** |
| **Wi-Fi (Write-Only Passphrase)** | `NetWork.Wifi` (never echoes `Keys` on GET) | `GET/POST /api/wifi` | **Supported** *(model-dependent; `607` → `501`)* |
| **Security & IP Access Filter** | `General.General` + `NetWork.NetIPFilter` (`Banned`/`Trusted` LE hex IPs) | `GET/POST /api/security` | **Supported** *(partial `107` degradation)* |
| **Clock, NTP, TimeZone (`timeMin`) & DST** | `1452 OPTimeQuery`/`OPTimeSetting`, `NetWork.NetNTP`, **`System.TimeZone`**, `General.Location` | `GET/POST /api/device-time` | **Supported** |
| **Auto-Reboot Maintain Schedule** | `General.AutoMaintain` (short `"Tuesday"` & `"EveryTuesday"` + `AutoDeleteFilesDays`) | `GET/POST /api/autoreboot` | **Supported** |
| **Capabilities (`1360` No-Prefix)** | All 9 `1360` tables (`SystemFunction`, `EncodeCapability`, `BlindCapability`, `MotionArea`, `TalkAudioFormat`, `PTZProtocol`, `NetAbility`, `Camera`, `DeviceDesc`) | `GET /api/capabilities` | **Supported** |
| **PTZ Control & Presets (`1..255`)** | `1400 OPPTZControl` (`Direction*`, `ZoomTile`, `GotoPreset`/`SetPreset`/`ClearPreset`), `Uart.PTZPreset` | `POST /api/ptz`, `GET /api/ptz/presets` | **Supported** *(`presets: []` on NVR `607`)* |
| **Disk Health (Honest `SmartSupported: false`)** | `1020 StorageInfo` (`Status`, `DirverType`, capacity, timestamps) | `GET /api/storage/smart` | **Supported** *(honest non-SMART health)* |
| **System Telemetry** | `1020 SystemInfo` (`DeviceRunTime * 60`) + `WorkState` + `NetAbility` | `GET /api/system/telemetry` | **Supported** *(CPU/RAM reported `0`, `hasRTC: true`)* |
| **Smart Motion / Human & Vehicle (SMD)** | IPC `Detect.HumanDetection.[ch]` / NVR `Detect.Analyze.[ch]` (`PEARule`) + `Detect.CarShapeDetection.[ch]` | `GET/POST /api/smd` | **Supported** |
| **Active Deterrence (WhiteLight / Voice)** | `Camera.WhiteLight` + `SystemFunction.OtherFunction.{SupportPCSetDoubleLight,SupportAlarmVoiceTips}` | `GET/POST /api/deterrence` | **Supported on IPC** *(`501` on pure NVR `607`)* |
| **NVR Live Channels, LAN Scan & CRUD** | `NetWork.RemoteDeviceV3` + `NetWork.ChnStatus` + `WorkState` + `ChannelTitle` + UDP `:34569` `DiscoverUDP` | `GET /api/nvr/channels/live`, `POST /api/nvr/channels/discover`, `POST /api/nvr/channels/manage` | **Supported** *(0 remote passwords echoed)* |
| **Device Audit Logs (Paginated)** | `1442 OPLogQuery` / `/cgi-bin/getlog.cgi` (128/page advancing `LogPosition`) | `GET /api/device-logs` | **Supported** |
| **Users, Groups & Account CRUD** | `1470/1472/1474/1486/1488` / `/cgi-bin/usermanager.cgi` | `GET /api/users-sessions`, `POST /api/users-sessions/user` | **Supported** *(`authorityLimited: true` on `107`; 0 hashes)* |
| **Sanitized Config Backup & Safe Restore** | `1542 ConfigExport` → sanitized 27-table JSON bundle fallback; `1450 OPDefaultConfig` (`NetCommon:false, NetServer:false, Account:false`) | `POST /api/config/backup`, `POST /api/config/restore-safe` | **Supported** |
| **LAN Discovery (`method: "xiongmai"`)** | UDP `:34569` bind (`SO_REUSEADDR` + `SO_BROADCAST`) `1530`/`1531` + `:80` `GetPreLoginInfo` | `POST /api/scan` | **Supported** |
| **Playback & NVR Health Watchdog** | `1440 OPFileQuery`, Sofia `1420/1422/1424` / WS `HttpPlayBack`, `XMFrameDemuxer` / `XMStreamExtractor` | `GET /api/recordings`, `GET /api/playback`, `GET /api/nvr/health` | **Supported** |
| **Active Session Kick** | Not exposed by Xiongmai/XMEye firmware | `POST /api/users-sessions/kick` | **Unsupported (`501`)** *(honest `ErrUnsupported`)* |
| **Imou SmartTrack / LensMask** | Dahua/Imou-specific RPCs (`LeSmartTrack`/`LeLensMask`) | `GET/POST /api/ptz/imou-extras` | **Unsupported (`501`)** *(hidden on Xiongmai UI)* |

---

## 2. REST API Conventions, RBAC, Error Semantics & Security Invariants

### 2.1 Authentication & Role-Based Access Control (RBAC)

Every `/api/*` route sits behind session authentication (`kspcam_session` cookie) with an `8 MiB` request body limit:
- **Viewer (`role: "viewer"`) — Read-Only Allowlist (`GET` only)**:
  - Core & playback: `GET /api/cameras`, `GET /api/config`, `GET /api/snapshot`, `GET /api/recordings`, `GET /api/live`, `WS /api/live/ws`, `GET /api/nvr/channels`, `GET /api/export-progress`, `GET/POST /api/playback-token`.
  - Shared iVMS/SmartPSS read routes: `GET /api/record-schedule`, `GET /api/audio`, `GET /api/osd-config`, `GET /api/privacy-mask`, `GET /api/motion`, `GET /api/exceptions`, `GET /api/ezviz-cloud`, `GET /api/cloud-p2p`, `GET /api/network-advanced`, `GET /api/security`, `GET /api/capabilities`.
  - NVR / SmartPSS read routes: `GET /api/storage/smart`, `GET /api/system/telemetry`, `GET /api/nvr/channels/live`, `GET /api/ptz/presets`.
- **Admin (`role: "admin"`) — Required For**:
  - **All `POST` routes** (every write, scan, probe, reboot, format, manage, backup, restore, kick, trigger).
  - **Privileged `GET` routes**: `GET /api/device-logs`, `GET /api/users-sessions`, `GET /api/smd`, `GET /api/deterrence`, `GET /api/picture`, `GET /api/network`, `GET /api/wifi`, `GET /api/wifi/scan`, `GET /api/storage`, `GET /api/device-time`, `GET /api/autoreboot`, `GET /api/channel-info`, `GET /api/fps-capability`, `GET /api/nvr/health`.

### 2.2 Common Parameters & HTTP Error Classification

- **Common parameters**:
  - `id` *(string, required)*: Device ID in `kspcam` inventory (query param on `GET`, JSON field on `POST`).
  - `channel` *(int, optional, default `0`)*: 0-based channel index (`0..31` on a 32-ch NVR; `0` on a standalone IPC; auto-resolved from `device.NVRChannel - 1` on linked NVR child entries).
  - `timeoutSeconds` *(int, optional)*: Per-request timeout override in seconds (default `15s` in `internal/xiongmai` or server `defaults.timeout_seconds`).
- **Consistent HTTP Status Codes (`writeIVMSCameraErr`)**:
  - `200 OK`: Success (write endpoints return verified post-write read-back state).
  - `400 Bad Request`: `camera.ErrInvalidParam`, malformed JSON, out-of-range preset (`1..255`), invalid IPv4/MTU/port, or missing `"confirm": "RESTORE_EXCEPT_NETWORK"`.
  - `401 Unauthorized` / `403 Forbidden`: Unauthenticated session, Viewer calling an Admin route, OR **post-login device `Ret = 107` (`ErrAuthorityDenied`)** when the device account lacks admin privileges for that operation.
  - `501 Not Implemented`: **`Ret = 607` / `609` / `102` / `103` (`ErrUnsupported`)** or unimplemented optional interface (such as `/api/ptz/imou-extras` or `/api/users-sessions/kick` on Xiongmai).
  - `502 Bad Gateway`: Device unreachable, login authentication failure (`Ret = 106` / `203` or login-stage `107`), lockout (`Ret = 206` / `207`), or network timeout.

### 2.3 Graceful `Ret = 107` Degradation, Lossless RMW & Zero-Secret Guarantees

- **Graceful `Ret = 107` (`authorityLimited`) Degradation**:
  - Live field accounts frequently lack privileges on a subset of tables (e.g. `Users`/`Groups`/`ConfigExport` on `NBD80N32RA-KL-V3`, or config tables for `nvruser` on `IPC_NT98520_50N20-4L`).
  - Multi-table `GET` endpoints (`GetUsersAndSessions`, `GetExceptions`, `GetSecurityConfig`, `GetEzvizCloud`, `GetNetworkAdvanced`, `GetPictureCaps`) catch post-login `Ret = 107` per table/method, set **`authorityLimited: true`**, populate `deniedTables` / `deniedMethods`, and still return every permitted section instead of failing wholesale.
  - Write operations return `ErrAuthorityDenied` (`HTTP 403`) immediately without blind retries.
- **Lossless GET-Modify-SET (RMW)**:
  - Every `POST` fetches the live table first (`<Table>.[ch]` with automatic fallback to `<Table>`), mutates only explicitly supplied fields while preserving wire types (`"0x00000001"` hex strings vs ints/bools in `Camera.Param`), untouched time segments (`VideoColor[1]`), `VideoWidget.Covers[]`, `AutoMaintain.AutoDeleteFilesDays` + weekday style (`"Tuesday"` vs `"EveryTuesday"`), `EventHandler.TimeSection`, and existing NVR remote camera passwords when left blank on `update`.
- **Zero-Secret Redaction Guarantee**:
  - `GET /api/nvr/channels/live` **never** reads or serializes `Decoder[].PassWord` (`NVRChannelManageRequest.Password` is `json:"-"`).
  - `GET /api/wifi` **never** echoes `NetWork.Wifi.Keys` — returns only `hasPassword: true|false` (`WiFiUpdate.Password` is `json:"-"`).
  - `GET /api/users-sessions` **never** reads or returns password hashes (`AddUserRequest.Password` is `json:"-"`).
  - `POST /api/config/backup` **never** returns raw backup bytes (`OpaquePayload` is `json:"-"`), and the deterministic JSON-bundle fallback recursively strips every key matching `pass`, `pwd`, `secret`, `token`, `keys`, `dtak`, `verk`, `salt`, `privatekey`, or `authkey`.
- **Mandatory Safe-Restore Guard**:
  - `POST /api/config/restore-safe` rejects any call with `HTTP 400` unless `"confirm": "RESTORE_EXCEPT_NETWORK"` is provided, and hard-enforces `NetCommon: false`, `NetServer: false`, and `Account: false` in `OPDefaultConfig` so remote IP/port/account connectivity is never severed.

---

## 3. Complete REST API Reference for `vendor: "xiongmai"`

### 3.1 Endpoint Summary Tables

#### A. Core Operations, Discovery, Playback & NVR Health

| Method & Path | Auth | Xiongmai Wire Backing |
|---|---|---|
| `GET/POST /api/cameras` | Viewer (GET) / Admin (POST) | Inventory CRUD with `"vendor": "xiongmai"`, default `"port": 34567` (or `80`) |
| `POST /api/scan` | Admin | **`"method": "xiongmai"`** (or `"all"`) → UDP `:34569` `DiscoverUDP` (`1530`/`1531`) + `:80` `GetPreLoginInfo` enrichment on `"nmap"` |
| `POST /api/probe` | Admin | `AVEnc.Encode` / `bypass@` / `NetWork.ChnStatus` + `1020 SystemInfo` (persists `SerialNo` to inventory) |
| `GET /api/fps-capability` | Admin | `1360 EncodeCapability` + `GetStreamInfo` (safe 25 fps fallback) |
| `POST /api/apply` | Admin | `AVEnc.Encode` / `AVEnc.SmartH264[V2]` / `fVideo.OSDInfo` / `ChannelTitle` (GOP auto-converted frames ↔ seconds) |
| `GET/POST /api/picture` | Admin | `AVEnc.VideoColor.[ch]` (`0..100`) + best-effort IPC `Camera.Param`/`ParamEx`/`WhiteLight`/`ClearFog` |
| `GET/POST /api/network` | Admin | `NetWork.NetCommon` (LE hex IPv4) + `NetWork.NetDHCP` + `NetWork.NetDNS` |
| `GET/POST /api/wifi` | Admin | `NetWork.Wifi` (zero `Keys` leakage on GET; preserves `Keys` when password omitted on POST) |
| `GET/POST /api/autoreboot` | Admin | `General.AutoMaintain` (`"Tuesday"` & `"EveryTuesday"` + `AutoDeleteFilesDays` preserved) |
| `GET/POST /api/storage` | Admin | GET: `1020 StorageInfo` (`DirverType` work mode); POST: `1450 OPStorageManager` `Action: "Clear"` |
| `POST /api/reboot` | Admin | `1450 OPMachine` `Action: "Reboot"` |
| `POST /api/password` | Admin | Sofia `1482` / CGI `/cgi-bin/usermanager.cgi` (`ModifyPassword`, `MD5_8`) |
| `GET /api/snapshot` | Viewer / Admin | Sofia `1560 OPSnap` → CGI `/webcapture.jpg` → WS `HttpRealplay` → RTSP 1-frame grab |
| `GET /api/recordings`, `GET /api/playback` | Viewer / Admin | `1440 OPFileQuery` + Sofia `1420/1422/1424` or WS `HttpPlayBack` (`XMFrameDemuxer` / `XMStreamExtractor`) |
| `GET /api/nvr/health`, `POST /api/nvr/scan`, `POST /api/nvr/link` | Admin | `SystemInfo.DeviceRunTime`, `Record`, `StorageInfo`, `NetWork.RemoteDeviceV3` + `NetWork.ChnStatus` |

#### B. All 12 Shared iVMS / SmartPSS Endpoints (Full `vendor: "xiongmai"` Parity)

| # | Method & Path | Auth | Xiongmai Wire Backing |
|---:|---|---|---|
| 1 | `GET/POST /api/record-schedule` | Viewer (GET) / Admin (POST) | `Record.[ch]` + `General.General.OverWrite` + `WorkState.ChannelState[ch]` + `StorageInfo` |
| 2 | `POST /api/storage/mode` *(alias `/api/storage/property`)* | Admin | `1450 OPStorageManager` `Action: "SetType"` (`ReadWrite`/`ReadOnly`/`Redundant`/`SnapShot`) + optional `OverWrite` |
| 3 | `GET/POST /api/audio` | Viewer (GET) / Admin (POST) | `fVideo.Volume.[ch]` + `fVideo.AudioInFormat.[ch]` + `AVEnc.Encode`/`Simplify.Encode` + `1360 TalkAudioFormat` |
| 4 | `GET/POST /api/osd-config` | Viewer (GET) / Admin (POST) | `AVEnc.VideoWidget.[ch]` + `1048/1046 ChannelTitle` + `General.Location` + `General.General.FontSize` |
| 5 | `GET/POST /api/privacy-mask` | Viewer (GET) / Admin (POST) | `AVEnc.VideoWidget.[ch].Covers[]` (`0..8192` ↔ `704×576` PAL, capped by `BlindCapability.BlindCoverNum`) |
| 6 | `GET/POST /api/motion` | Viewer (GET) / Admin (POST) | `Detect.MotionDetect.[ch]` + `1360 MotionArea` (`16×12` NVR / `22×18` IPC ↔ canonical `22×18`) |
| 7 | `GET/POST /api/exceptions` | Viewer (GET) / Admin (POST) | `Storage.StorageLowSpace`, `Storage.StorageFailure`, `Storage.StorageNotExist`, `Alarm.NetAbort`, **`Alarm.NetIPConflict`** |
| 8 | `GET/POST /api/ezviz-cloud` *(alias `/api/cloud-p2p`)* | Viewer (GET) / Admin (POST) | `NetWork.Nat` + `Status.NatInfo` (treats `"Conneted"` and `"Connected"` as `online: true`) |
| 9 | `GET/POST /api/network-advanced` | Viewer (GET) / Admin (POST) | `NetWork.NetCommon` + **`NetWork.Upnp`** + `NetWork.RTSP` + `NetWork.Nat` (`XMeyeMTU`) |
| 10 | `GET/POST /api/security` | Viewer (GET) / Admin (POST) | `General.General` (`MachineName`, `OverWrite`, `AutoLogout`) + `NetWork.NetIPFilter` (`Banned`/`Trusted`) |
| 11 | `GET/POST /api/device-time` | Admin | `1452 OPTimeQuery`/`OPTimeSetting` + `NetWork.NetNTP` + **`System.TimeZone.timeMin`** + `General.Location` DST |
| 12 | `GET /api/capabilities` | Viewer / Admin | All 9 `1360` ability tables (NO `Ability.` prefix) |
| *(+)* | `GET /api/ptz/presets`, `POST /api/ptz` | Viewer (GET) / Admin (POST) | `Uart.PTZPreset.[ch]` (`[]` on NVR `607`) & `1400 OPPTZControl` (presets **`1..255`**, speed `1..8`) |

#### C. All 14 NVR / SmartPSS Superpower Endpoints

| # | Method & Path | Auth | Xiongmai Behavior & Backing |
|---:|---|---|---|
| 1 | `GET /api/storage/smart` | Viewer / Admin | **Supported** — Honest **`smartSupported: false`** disk health from `1020 StorageInfo` (`Status`, `DirverType`, capacity, recording timestamps) |
| 2 | `GET /api/system/telemetry` | Viewer / Admin | **Supported** — Live `uptimeSeconds = DeviceRunTime * 60`, `serialNumber`, `deviceType`, `firmwareVersion`, `hasRTC: true` (CPU%/RAM% reported `0`) |
| 3 | `GET/POST /api/smd` | Admin | **Supported** — IPC `Detect.HumanDetection.[ch]`; NVR `Detect.Analyze.[ch]` (`PEARule`) + `Detect.CarShapeDetection.[ch]` |
| 4 | `GET/POST /api/deterrence` | Admin | **Supported on IPC** — `Camera.WhiteLight` (`Open`/`Close`) & `EventHandler.VoiceEnable`; clean **`501`** on pure NVR (`607`) |
| 5 | `GET/POST /api/ptz/imou-extras` | Admin | **Unsupported (`501`)** — Dahua/Imou-only; not implemented on `*xiongmaiCamera` |
| 6 | `GET /api/nvr/channels/live` | Viewer / Admin | **Supported** — Joins `NetWork.RemoteDeviceV3` + `NetWork.ChnStatus` + `WorkState` + `ChannelTitle` (0 passwords echoed) |
| 7 | `POST /api/nvr/channels/discover` | Admin | **Supported** — Runs local LAN UDP `:34569` `xiongmai.DiscoverUDP` (`1530`/`1531`) |
| 8 | `POST /api/nvr/channels/manage` | Admin | **Supported** — `add`/`update`/`delete` on `NetWork.RemoteDeviceV3.[digIdx]` (preserves blank password on `update`) |
| 9 | `GET /api/device-logs` | Admin | **Supported** — Paginated `OPLogQuery` (`1442` / `/cgi-bin/getlog.cgi`, 128/page advancing `LogPosition`) |
| 10 | `GET /api/users-sessions` | Admin | **Supported** — `1470`/`1472`/`1474` or `/cgi-bin/usermanager.cgi`; degrades cleanly with **`authorityLimited: true`** on `Ret = 107` (0 hashes; `sessions: []`) |
| 11 | `POST /api/users-sessions/kick` | Admin | **Unsupported (`501`)** — Honest `ErrUnsupported` (XMEye exposes no session-kick RPC) |
| 12 | `POST /api/users-sessions/user` | Admin | **Supported** — `create` (`1486` / `AddUser`, `MD5_8`) & `delete` (`1488` / `DeleteUser`) |
| 13 | `POST /api/config/backup` | Admin | **Supported** — Tries Sofia `1542` (`sofia-bin`) → automatic **sanitized JSON bundle** (`json-bundle`, up to 27 tables, secrets stripped, SHA-256) on `107` or CGI |
| 14 | `POST /api/config/restore-safe` | Admin | **Supported** — Requires `confirm: "RESTORE_EXCEPT_NETWORK"`; calls `1450 OPDefaultConfig` with `NetCommon:false, NetServer:false, Account:false` |

---

### 3.2 Detailed Reference — Core Discovery & 12 Shared iVMS/SmartPSS Endpoints

#### 1. Add Device, UDP `:34569` LAN Scan & Probe (`/api/cameras`, `/api/scan`, `/api/probe`)

**Add a Xiongmai NVR or IPC (`POST /api/cameras`, Admin):**
```json
{
  "name": "NVR-XMEye-01",
  "host": "192.168.1.93",
  "port": 34567,
  "vendor": "xiongmai",
  "username": "admin",
  "password": "<device-password>",
  "isNVR": true
}
```
*(Set `"port": 80` to prefer HTTP CGI RSA+AES first on RSA-hardened NVRs; either port auto-negotiates to the other when needed.)*

**Scan LAN specifically for Xiongmai / XMEye devices (`POST /api/scan`, Admin):**
```json
{
  "method": "xiongmai"
}
```
Response (`200 OK`):
```json
[
  {
    "ip": "192.168.1.93",
    "port": 34567,
    "vendor": "xiongmai",
    "model": "HVR/NVR",
    "mac": "00:12:42:86:3f:f9",
    "name": "NBD80N32RA-KL-V3",
    "via": "xiongmai"
  },
  {
    "ip": "192.168.1.94",
    "port": 34567,
    "vendor": "xiongmai",
    "model": "IPC",
    "mac": "00:12:43:87:2f:e5",
    "name": "IPC_NT98520_50N20-4L",
    "via": "xiongmai"
  }
]
```
> **UDP `:34569` Bind Requirement:** `xiongmai.DiscoverUDP` binds local `udp4 :34569` (`SO_REUSEADDR`/`SO_REUSEPORT` + `SO_BROADCAST`) because Xiongmai devices broadcast `MsgID 1531` replies to destination port `34569` rather than the caller's ephemeral port. Running `"method": "all"` includes Xiongmai alongside ONVIF, Dahua, Hikvision SADP, and Seetong concurrently.

**Probe (`POST /api/probe`, Admin):** Reads stream encode parameters (with `NetWork.ChnStatus` fallback for RTSP-proxy NVR channels) and persists `SystemInfo.SerialNo` to the device's inventory record.

---

#### 2. Picture / Color / ISP (`GET/POST /api/picture`)

Reads `AVEnc.VideoColor.[ch]` (`0..100`, aliasing `Sharpness` ↔ `Acutance`) plus best-effort IPC ISP tables (`Camera.Param.[ch]`, `Camera.ParamEx.[ch]`, `Camera.WhiteLight`, `Camera.ClearFog`). On pure NVRs where `Camera.*` returns `Ret = 607`, `GET /api/picture` still succeeds with full `VideoColor` sliders and accurately marks IPC-only `caps` flags `false`.

**`GET /api/picture?id=nvr-xm-01&channel=0`** *(Admin)*:
```json
{
  "color": {
    "Brightness": 50,
    "Contrast": 50,
    "Saturation": 50,
    "Hue": 50,
    "Acutance": 50,
    "Sharpness": 50,
    "Gain": 0,
    "Whitebalance": 50
  },
  "options": {},
  "caps": {
    "colorMax": 100,
    "Brightness": true,
    "Contrast": true,
    "Saturation": true,
    "Hue": true,
    "Sharpness": true,
    "CameraParam": false,
    "CameraParamEx": false,
    "WDR": false,
    "WhiteLight": false
  }
}
```
On standalone IPCs (`IPC_NT98520_50N20-4L`), `options` additionally exposes `Flip`/`PictureFlip`, `Mirror`/`PictureMirror`, `DayNightColor`, `WhiteBalance`, `BacklightMode`, `AntiFlicker`/`RejectFlicker`, `IRcutMode`, `WDREnable`/`WideDynamicRange` (`BroadTrends`), `CoridorMode`, `SmartIR` (`PreventOverExpo`), `HLC` (`LightRestrainLevel`), `WhiteLightWorkMode`, and `ClearFogEnable`/`ClearFogLevel`.

---

#### 3. Recording Schedule & Storage Work Mode (`GET/POST /api/record-schedule`, `POST /api/storage/mode`)

- **`GET/POST /api/record-schedule`**:
  - Maps canonical `mode`: `"continuous"` ↔ `RecordMode = "ManualRecord"` (or `"ConfigRecord"` with 24/7 `0x00000007` mask), `"event"` ↔ `"ConfigRecord"` (`0x00000006` Detect+Alarm mask), `"off"` ↔ `"ClosedRecord"`.
  - Reads/writes per-channel `Record.[ch]` (`PacketLength` `1..120` min, `PreRecord` `0..60` sec, `Redundancy`, `Mask[7][6]`, `TimeSection[7][6]`) and `General.General.OverWrite` (`"OverWrite"` ↔ `recycleRecord: true`, `"StopRecord"` ↔ `false`), enriched with live `WorkState.ChannelState[ch]` (`recording`, `bitrateKbps`) and aggregate `StorageInfo` (`diskStatus`, `diskVolumeMB`, `diskFreeMB`).
- **`POST /api/storage/mode`** (and alias **`POST /api/storage/property`**):
  - Calls `1450 OPStorageManager` `Action: "SetType"` (`SerialNo`, `PartNo`, `Type`) to switch a disk (`"Disk-0"` or `hdNo: 0`) between **`"ReadWrite"`** (`DirverType: 0`), **`"ReadOnly"`** (`1`), **`"Redundant"`** (`2`), and **`"Snapshot"`** (`3` → wire `"SnapShot"`), plus optional `recycle` toggle on `General.General.OverWrite`.

---

#### 4. Audio (`GET/POST /api/audio`)

Aggregates `fVideo.Volume.[ch]` (`AudioMode`, `LeftVolume`, `RightVolume` `0..100`), `fVideo.AudioInFormat.[ch]` (degrades gracefully on IPC `Ret = 607`), `AVEnc.Encode` / `Simplify.Encode` (`AudioEnable` + `Audio.Compression` for Main & Extra streams), and `1360 TalkAudioFormat` (`G.711A`, `G.711U`, `AAC`).

---

#### 5. Full OSD & 4-Zone Privacy Mask (`GET/POST /api/osd-config`, `GET/POST /api/privacy-mask`)

- **`GET/POST /api/osd-config`**:
  - Reads/writes `AVEnc.VideoWidget.[ch]` (`ChannelTitle.Name`, `ChannelTitleAttribute`, `TimeTitleAttribute` — preserving `Covers[]` untouched!), `ChannelTitle` (`1048`/`1046`), `General.Location` (`DateFormat`: `"YYMMDD"`/`"MMDDYY"`/`"DDMMYY"`, `DateSeparator`, `TimeFormat`: `"24"`/`"12"`), and `General.General.FontSize`.
  - Coordinates scale bidirectionally between Xiongmai's `0..8192` `RelativePos` and `kspcam`'s `704×576` PAL canvas.
- **`GET/POST /api/privacy-mask`**:
  - Reads/writes `AVEnc.VideoWidget.[ch].Covers[0..N]` capped by `1360 BlindCapability.BlindCoverNum` (default `4`), scaling `704×576` PAL rectangles ↔ `0..8192` `[left, top, right, bottom]` while keeping `EncodeBlend` and `PreviewBlend` synchronized and preserving `ChannelTitleAttribute` / `TimeTitleAttribute`.
  - Passing `"zones": []` explicitly clears all cover rectangles; omitting `"zones"` toggles existing masks via `"enabled"`.

---

#### 6. Motion Detection (`GET/POST /api/motion`) & Exceptions (`GET/POST /api/exceptions`)

- **`GET/POST /api/motion`**:
  - Dynamically queries `1360 MotionArea` to discover the device's native grid (**`16×12`** on `NBD80N32RA-KL-V3` NVR vs **`22×18`** on `IPC_NT98520_50N20-4L` IPC).
  - Decodes `Detect.MotionDetect.[ch].Region[32]` hex row bitmasks and resamples losslessly (`ResampleMotionGrid`) onto the unified `18×22` `grid[][]bool` contract (`fullScreen`, `cellCount`).
  - Maps `Level` (`1..6`) and `EventHandler` linkages (`RecordEnable`, `BeepEnable`, `TipEnable`, `MailEnable`, `MessageEnable`, `AlarmOutEnable`, `TimeSection[7][6]`).
- **`GET/POST /api/exceptions`**:
  - Reads/writes all **5 live-verified Xiongmai exception tables**:
    - `diskFull` → `Storage.StorageLowSpace` *(includes `LowerLimit`)*
    - `diskError` → `Storage.StorageFailure` *(also syncs `Storage.StorageNotExist` when `diskNotExist` is not passed separately)*
    - `diskNotExist` → `Storage.StorageNotExist`
    - `nicBroken` → `Alarm.NetAbort`
    - `ipConflict` → **`Alarm.NetIPConflict`** *(exact name — `Alarm.IPConflict` returns `607`!)*
  - Degrades cleanly with `authorityLimited: true` + `deniedTables` when an account gets `Ret = 107` on a subset of tables.

---

#### 7. XMEye Cloud P2P, Network Advanced, Security, Wi-Fi, Time/DST & Capabilities

- **`GET/POST /api/ezviz-cloud`** *(alias **`/api/cloud-p2p`**)*:
  - Reads `NetWork.Nat` (`NatEnable`, `Addr`, `Port`, `XMeyeMTU`) + `Status.NatInfo` (`NatStatus`, `NaInfoCode`).
  - Handles the live firmware typo **`"NatStatus": "Conneted"`** alongside `"Connected"` as **`online: true`**.
  - Set `"enabled": false` to disable outbound XMEye / iCSee P2P cloud connectivity on air-gapped LAN sites.
- **`GET/POST /api/network-advanced`**:
  - Reads/writes `NetWork.NetCommon` (`HttpPort`, `TCPPort`, `UDPPort`, `SSLPort`, `HostName`), **`NetWork.Upnp`** *(exact casing — `NetWork.UPNP` returns `607`)*, `NetWork.RTSP` (`IsServer`, `Server.Port`), and `NetWork.Nat` (`NatEnable`, `XMeyeMTU` `576..1500`).
  - Returns `rebootRecommended: true` whenever any service port changes or firmware responds `Ret = 603`.
- **`GET/POST /api/security`**:
  - Reads/writes `General.General` (`MachineName`, `OverWrite`, `AutoLogout`) and `NetWork.NetIPFilter` (`Enable`, `Banned[64]`, `Trusted[64]` decoded/encoded as Little-Endian hex IPv4 strings).
- **`GET/POST /api/wifi`**:
  - Reads/writes `NetWork.Wifi` (`Enable`, `SSID`, `Auth`, `EncrypType`, `HostIP`, `Submask`, `GateWay`, `Channel`). Never echoes `Keys` on `GET` (`hasPassword` boolean only); preserves existing `Keys` when password is omitted on `POST`.
- **`GET/POST /api/device-time`**:
  - Combines `1452 OPTimeQuery`/`OPTimeSetting`, `NetWork.NetNTP` (`Enable`, `Server.Name`, `Server.Port`, `UpdatePeriod`), **`System.TimeZone.timeMin`** (minutes **West** of UTC, e.g. **`-420` = `UTC+07:00`**), and `General.Location` (`DSTRule`, `DSTStart`, `DSTEnd`, `DateFormat`, `DateSeparator`, `TimeFormat`).
- **`GET /api/capabilities`**:
  - Queries all 9 `1360` ability tables without any `Ability.` prefix (`SystemFunction`, `EncodeCapability`, `BlindCapability`, `MotionArea`, `TalkAudioFormat`, `PTZProtocol`, `NetAbility`, `Camera`, `DeviceDesc`), tolerating per-SKU absences (`Camera`/`DeviceDesc` = `101` on pure NVRs, `NetAbility` = `103` on IPCs).
  - Returns `vendor: "xiongmai"`, `maxPresets: 255`, `maxPTZSpeed: 8`, `hasPrivacyMask`, `supportsSMD`, `supportsDeterrenceLight`, `supportsDeterrenceSpeaker`, `supportsNVRChannels`, `supportsAuditLogs`, `supportsUsersSessions`, `supportsRecordSchedule`, `supportsSecurity`, `supportsExceptions`, and **`supportsSMART: false`**.
- **`GET /api/ptz/presets` & `POST /api/ptz`**:
  - `GET /api/ptz/presets` reads `Uart.PTZPreset.[ch]` (returns `presets: []` cleanly when a pure NVR returns `Ret = 607`; returns `403` on `Ret = 107`).
  - `POST /api/ptz` drives `1400 OPPTZControl` for directional moves, `ZoomTile`/`ZoomWide`, `Focus*`, `Iris*` (speed `1..8`, `Preset: 65535`) and **`GotoPreset` / `SetPreset` / `ClearPreset`** with **`preset: 1..255`** (`Step: 0`).

---

### 3.3 Detailed Reference — All 14 NVR / SmartPSS Superpower Endpoints

#### 1. Honest Disk Health (`GET /api/storage/smart`)

Because Xiongmai/XMEye firmware exposes **no ATA S.M.A.R.T. or temperature RPC**, `kspcam` reports disk health honestly from `1020 StorageInfo` (`Status`, `DirverType`, capacity, used/free MB, recording start/end timestamps) with **`"smartSupported": false`** — never fabricating temperatures or sector counters.

**`GET /api/storage/smart?id=nvr-xm-01`** *(Viewer / Admin)*:
```json
{
  "id": "nvr-xm-01",
  "disks": [
    {
      "name": "Disk-0",
      "model": "ST2000VX008-2E3164",
      "serial": "W4Z00001",
      "workGroup": "ReadWrite",
      "capacityMB": 1907729,
      "usedMB": 1642100,
      "temperatureC": 0,
      "powerOnHours": 0,
      "reallocatedSectors": 0,
      "pendingSectors": 0,
      "uncorrectableSectors": 0,
      "crcErrors": 0,
      "health": "healthy",
      "healthReason": "StorageInfo reports OK (S.M.A.R.T. not exposed by XMEye firmware)",
      "smartSupported": false,
      "isSD": false,
      "attributes": []
    }
  ]
}
```
Health rules: `Status != 0` → `"critical"`; `WorkMode == "ReadOnly"` with `0 MB` free → `"warning"`; otherwise `"healthy"`.

---

#### 2. System Telemetry (`GET /api/system/telemetry`)

Reads `1020 SystemInfo` (`DeviceRunTime` in minutes → `uptimeSeconds = DeviceRunTime * 60`, `SerialNo`, `HardWare`/`DeviceModel`, `SoftWareVersion`) + `WorkState` + `NetAbility`. Because XMEye exposes no live CPU%/RAM% RPC, `cpuUsagePercent` and `memoryTotalMB` are cleanly reported as `0` with `hasRTC: true`.

**`GET /api/system/telemetry?id=nvr-xm-01`** *(Viewer / Admin)*:
```json
{
  "id": "nvr-xm-01",
  "cpuUsagePercent": 0,
  "memoryTotalMB": 0,
  "memoryFreeMB": 0,
  "memoryUsedPercent": 0,
  "uptimeSeconds": 80299680,
  "serialNumber": "e7fdf3b5f6fc610ajuga",
  "deviceType": "NBD80N32RA-KL-V3",
  "firmwareVersion": "V4.03.R11.H778024R.12201.140000.0000000",
  "hasRTC": true
}
```

---

#### 3. Smart Motion Detection — Human & Vehicle (`GET/POST /api/smd`)

Automatically adapts to the target Xiongmai hardware class:
- **Standalone IPC (`IPC_NT98520_50N20-4L`)**: Reads/writes **`Detect.HumanDetection.[ch]`** (`Enable`, `Sensitivity`, `PedRule`) plus optional `Detect.CarShapeDetection.[ch]`.
- **NVR (`NBD80N32RA-KL-V3`)**: When `Detect.HumanDetection` returns `Ret = 607`, automatically reads/writes **`Detect.Analyze.[ch]`** (`RuleConfig.PEARule.PerimeterRule.{TypeHuman, TypeVehicle}`) + **`Detect.CarShapeDetection.[ch]`** (`Enable`, `Level`).

**`POST /api/smd`** *(Admin)*:
```json
{
  "id": "nvr-xm-01",
  "channel": 1,
  "enabled": true,
  "sensitivity": "Middle",
  "human": true,
  "vehicle": false
}
```
Response (`200 OK`):
```json
{
  "ok": true,
  "enabled": true,
  "sensitivity": "Middle",
  "human": true,
  "vehicle": false,
  "animal": false,
  "supported": true,
  "tableName": "Detect.Analyze+Detect.CarShapeDetection"
}
```

---

#### 4. Active Deterrence (`GET/POST /api/deterrence`)

Controls dual-light spotlight (`Camera.WhiteLight.WorkMode`: `"Open"` / `"Close"`) and alarm voice tips (`Detect.MotionDetect.[ch].EventHandler.VoiceEnable` when `SystemFunction.OtherFunction.SupportAlarmVoiceTips` is true).
- On pure NVRs (`NBD80N32RA-KL-V3`) where `Camera.WhiteLight` returns `Ret = 607` and no deterrence capability flags exist, both `GET` and `POST` cleanly return **`HTTP 501 Not Implemented`** (`ErrUnsupported`).
- On double-light IPCs (`Camera.SupportIntellDoubleLight = 1`), `POST /api/deterrence` accepts `"target": "white_light"` (or `"light"`) and `"target": "speaker"` with `"enable": true|false`.

---

#### 5. Imou PTZ Extras (`GET/POST /api/ptz/imou-extras`)

Intentionally **not implemented** on `vendor: "xiongmai"` — returns **`HTTP 501 Not Implemented`**. The Web UI automatically omits this panel for Xiongmai devices.

---

#### 6. Live NVR Channel Roster (`GET /api/nvr/channels/live`)

Joins `NetWork.RemoteDeviceV3` (resolving hex `SingleConnId` `"0x00000004"` → `Decoder[3]`, **stripping `PassWord`**), `NetWork.ChnStatus` (`Status`, `CurRes`, `MaxRes`), `1020 WorkState.ChannelState` (`Bitrate` kbps, `Record`), and `ChannelTitle`.

**`GET /api/nvr/channels/live?id=nvr-xm-01`** *(Viewer / Admin)*:
```json
{
  "id": "nvr-xm-01",
  "totalChannels": 32,
  "activeChannels": 10,
  "curLocal": 0,
  "curRemote": 12,
  "channels": [
    {
      "channel": 1,
      "name": "VIP 3",
      "ip": "192.168.1.107",
      "port": 34567,
      "protocol": "NETIP",
      "username": "nvruser",
      "enable": true,
      "status": "Connected",
      "online": true,
      "bitRateKbps": 1372
    }
  ]
}
```

---

#### 7. NVR LAN Camera Discovery (`POST /api/nvr/channels/discover`)

Runs local-subnet Sofia UDP `:34569` discovery (`xiongmai.DiscoverUDP`, MsgID `1530`/`1531`) to find Xiongmai IPCs ready to bind onto NVR channels.

**`POST /api/nvr/channels/discover`** *(Admin)*:
```json
{
  "id": "nvr-xm-01",
  "timeoutSeconds": 3
}
```
Response (`200 OK`): `{ "id": "nvr-xm-01", "devices": [{ "ip": "192.168.1.94", "port": 34567, "httpPort": 80, "vendor": "xiongmai", "model": "IPC", "mac": "00:12:43:87:2f:e5", "serial": "88fdae56c511eb7awujd", "protocol": "NETIP" }] }`.

---

#### 8. Manage NVR Channel (`POST /api/nvr/channels/manage`)

Adds, updates, or removes a digital channel slot in `NetWork.RemoteDeviceV3.[digIdx]` (falling back to full `NetWork.RemoteDeviceV3` RMW):
- **`"action": "add"`**: Requires valid IPv4 `ip`; sets `Enable: true`, `SingleConnId: "0x00000001"` (or active decoder slot), defaults `protocol: "NETIP"`, `port: 34567` (`80` for `"ONVIF"`), `username: "admin"`, and writes `PassWord` (write-only). Optionally updates `ChannelTitle` when `name` is supplied.
- **`"action": "update"`**: Partial RMW — **leaving `password` blank preserves the existing remote password on the NVR**.
- **`"action": "delete"`**: Sets `Enable: false` and `SingleConnId: "0x00000000"` cleanly without corrupting sibling slots.

**`POST /api/nvr/channels/manage`** *(Admin)*:
```json
{
  "id": "nvr-xm-01",
  "action": "add",
  "channel": 12,
  "name": "BAN 9",
  "ip": "192.168.1.120",
  "port": 34567,
  "protocol": "NETIP",
  "username": "admin",
  "password": "<camera-password>",
  "remoteChannel": 0
}
```
Response (`200 OK`): `{ "ok": true, "action": "add", "channel": 12 }`.

---

#### 9. Device Audit Logs (`GET /api/device-logs`)

Queries `OPLogQuery` over Sofia `MsgID 1442` or HTTP CGI `/cgi-bin/getlog.cgi`, automatically paginating **128 entries per page** by advancing `LogPosition` (`+len(batch)` or `last.Position + 1`) up to `limit` (capped at `2000` in `internal/xiongmai`, default `100` on REST).

**`GET /api/device-logs?id=nvr-xm-01&start=2026-12-06%2000:00:00&end=2026-12-07%2023:59:59&limit=256`** *(Admin)*:
```json
{
  "id": "nvr-xm-01",
  "total": 128,
  "logs": [
    {
      "id": 0,
      "time": "2026-12-06 02:26:16",
      "type": "Logout",
      "user": "System",
      "detail": ".rtsp:192.168.1.254"
    }
  ]
}
```

---

#### 10. Users & Groups (`GET /api/users-sessions`) — Graceful `Ret = 107` Degradation

Queries Sofia `1472 Users`, `1474 Groups`, and `1470 FullAuthorityList` (or CGI `/cgi-bin/usermanager.cgi` `GetAllUser` / `GetAllGroup` / `GetAllAuthority`). Password hashes are **never** populated or returned. Because XMEye exposes no live-session list RPC, `sessions` is always `[]`.

When the authenticated account receives **`Ret = 107` (`ErrAuthorityDenied`)** — verified on `NBD80N32RA-KL-V3` over both Sofia and CGI — the endpoint degrades gracefully instead of returning an error:

**`GET /api/users-sessions?id=nvr-xm-01`** *(Admin)*:
```json
{
  "id": "nvr-xm-01",
  "authorityLimited": true,
  "deniedMethods": ["Users", "Groups", "AuthorityList"],
  "users": [],
  "groups": [],
  "sessions": []
}
```

---

#### 11. Kick Active Session (`POST /api/users-sessions/kick`)

Xiongmai/XMEye firmware exposes no remote session-kick RPC. Calling `POST /api/users-sessions/kick` honestly returns **`HTTP 501 Not Implemented`** (`ErrUnsupported`). The Web UI automatically hides the Kick action on Xiongmai devices.

---

#### 12. Create / Delete Device User (`POST /api/users-sessions/user`)

Creates or removes a device account via Sofia `1486` / `1488` or CGI `/cgi-bin/usermanager.cgi` (`AddUser` / `DeleteUser`). Passwords are hashed client-side with `MD5_8` (write-only) and never echoed in responses or errors.

**`POST /api/users-sessions/user`** *(Admin)*:
```json
{
  "id": "nvr-xm-01",
  "action": "create",
  "name": "operator1",
  "password": "<new-account-password>",
  "group": "user",
  "memo": "Front desk viewer",
  "sharable": true
}
```
Delete: `{ "id": "nvr-xm-01", "action": "delete", "name": "operator1" }`.  
Response (`200 OK`): `{ "ok": true, "action": "create", "name": "operator1" }` (or `HTTP 403` when the device returns `Ret = 107`).

---

#### 13. Sanitized Config Backup Export (`POST /api/config/backup`)

1. **Primary path**: Attempts native Sofia `MsgID 1542` (`ConfigExport`, multi-packet binary export → `format: "sofia-bin"`).
2. **Automatic deterministic JSON-bundle fallback**: When Sofia `1542` returns **`Ret = 107`** (verified on `NBD80N32RA-KL-V3`) or when connected via **HTTP CGI `:80`** (which has no binary export), `ExportConfigBackup` automatically collects up to **27 readable config tables** (`General.*`, `System.TimeZone`, `NetWork.*`, `ChannelTitle`, `AVEnc.*`, `Record`, `Detect.*`, `Storage.*`, `Alarm.*`), **recursively strips every secret key** (`pass`, `pwd`, `secret`, `token`, `keys`, `dtak`, `verk`, `salt`, `privatekey`, `authkey`), encodes deterministic JSON, and computes its `SHA-256` digest (`format: "json-bundle"`).
3. Raw payload bytes stay inside `OpaquePayload` (`json:"-"`) and are **never** serialized over HTTP or MCP.

**`POST /api/config/backup`** *(Admin)*:
```json
{
  "id": "nvr-xm-01"
}
```
Response (`200 OK`):
```json
{
  "id": "nvr-xm-01",
  "format": "json-bundle",
  "fileName": "xiongmai-config-20261207-134000.json",
  "sizeBytes": 61420,
  "sha256": "4b227777d4dd1fc61c6f884f48641d02b4d121d3fd328cb08b5531fcacdabf8a",
  "sections": [
    "AVEnc.VideoColor",
    "AVEnc.VideoWidget",
    "Alarm.NetAbort",
    "Alarm.NetIPConflict",
    "ChannelTitle",
    "Detect.MotionDetect",
    "General.AutoMaintain",
    "General.General",
    "General.Location",
    "NetWork.Nat",
    "NetWork.NetCommon",
    "NetWork.NetDHCP",
    "NetWork.NetDNS",
    "NetWork.NetIPFilter",
    "NetWork.NetNTP",
    "NetWork.RTSP",
    "NetWork.RemoteDeviceV3",
    "NetWork.Upnp",
    "Record",
    "Storage.StorageFailure",
    "Storage.StorageLowSpace",
    "Storage.StorageNotExist",
    "System.TimeZone"
  ],
  "exportedAt": "2026-12-07T13:40:00Z"
}
```

---

#### 14. Safe Network-Preserving Restore (`POST /api/config/restore-safe`)

Invokes `1450 OPDefaultConfig` (Sofia) or `/cgi-bin/opdev.cgi` `OPDefaultConfig` (CGI) with selective reset flags:
- Resets by default: `General`, `Encode`, `Record`, `CommPtz`, `Alarm`, `Preview`, `CameraPARAM`, `Tour`, `Snap`.
- **ALWAYS preserved (safety invariant)**: **`NetCommon: false`**, **`NetServer: false`**, and **`Account: false`** (plus any extra section names listed in `preserveTables`, such as `"Encode"` or `"Record"`).
- **Mandatory confirmation token**: Rejects with `HTTP 400` and sends zero device commands unless `"confirm": "RESTORE_EXCEPT_NETWORK"`.

**`POST /api/config/restore-safe`** *(Admin)*:
```json
{
  "id": "nvr-xm-01",
  "confirm": "RESTORE_EXCEPT_NETWORK",
  "preserveTables": ["Record"]
}
```
Response (`200 OK`):
```json
{
  "ok": true,
  "id": "nvr-xm-01",
  "preservedTables": ["Account", "NetCommon", "NetServer", "Record"]
}
```

---

## 4. Complete MCP Tool Reference for `vendor: "xiongmai"`

`kspcam`'s built-in MCP server (`kspcam --mcp` over stdio, or HTTP/SSE at `/mcp`) exposes the full multi-vendor toolset transparently for `vendor: "xiongmai"` devices via runtime Go interface dispatch.

### 4.1 Core, Discovery, Picture & NVR Health MCP Tools (17 Tools)

| Category | MCP Tools | Xiongmai Notes |
|---|---|---|
| **Inventory & Probe (4)** | `kspcam_list_cameras`, `kspcam_upsert_camera`, `kspcam_delete_camera`, `kspcam_probe_camera` | `vendor: "xiongmai"`, default `port: 34567`; `probe` persists `SerialNo` |
| **Encode, OSD & Maint (5)** | `kspcam_apply_profile`, `kspcam_set_channel_name`, `kspcam_set_osd`, `kspcam_reboot_camera`, `kspcam_change_password` | Auto-converts GOP frames ↔ seconds (`1..12s`); `MD5_8` password change |
| **Discovery, Network & Media (6)** | `kspcam_scan_lan`, `kspcam_try_password`, `kspcam_get_network`, `kspcam_get_nvr_health`, `kspcam_get_recordings`, `kspcam_get_snapshot` | `kspcam_scan_lan` supports **`method: "xiongmai"`** (UDP `:34569` bind) and `"all"` |
| **Picture / Color / ISP (2)** | `kspcam_get_picture`, `kspcam_set_picture` | `AVEnc.VideoColor.[ch]` (`0..100`) + IPC `Camera.Param`/`ParamEx`/`WhiteLight`/`ClearFog` |

### 4.2 All 30 Shared iVMS / SmartPSS MCP Tools (Full `vendor: "xiongmai"` Parity)

| Category | Shared MCP Tools (30 Tools) | Xiongmai Wire Mapping |
|---|---|---|
| **Storage & Recording (5)** | `kspcam_get_storage`, `kspcam_format_storage`, `kspcam_set_storage_property`, `kspcam_get_record_schedule`, `kspcam_set_record_schedule` | `StorageInfo` (`DirverType`), `OPStorageManager` (`Clear` / `SetType`), `Record.[ch]` + `General.General.OverWrite` |
| **Time, NTP & DST (2)** | `kspcam_get_device_time`, `kspcam_set_device_time` | `OPTimeQuery`/`OPTimeSetting` + `NetWork.NetNTP` + **`System.TimeZone.timeMin`** + `General.Location` |
| **PTZ & Presets (2)** | `kspcam_ptz_move`, `kspcam_ptz_preset` | `OPPTZControl`: speed `1..8`, **`maxPreset = 255`** (`GotoPreset` / `SetPreset` / `ClearPreset`) |
| **Network, Ports & Wi-Fi (5)** | `kspcam_set_network`, `kspcam_get_wifi`, `kspcam_set_wifi`, `kspcam_get_network_advanced`, `kspcam_set_network_advanced` | `NetWork.NetCommon`/`NetDHCP`/`NetDNS`, `NetWork.Wifi` (0 `Keys` echo), **`NetWork.Upnp`**, `NetWork.RTSP`, `NetWork.Nat.XMeyeMTU` |
| **Audio (2)** | `kspcam_get_audio`, `kspcam_set_audio` | `fVideo.Volume.[ch]`, `fVideo.AudioInFormat.[ch]`, `AVEnc.Encode`/`Simplify.Encode`, `TalkAudioFormat` |
| **OSD & Privacy Mask (5)** | `kspcam_get_channel_info`, `kspcam_get_osd_config`, `kspcam_set_osd_config`, `kspcam_get_privacy_mask`, `kspcam_set_privacy_mask` | `AVEnc.VideoWidget.[ch]`, `ChannelTitle`, `fVideo.OSDInfo`, `0..8192` ↔ `704×576` PAL (`BlindCoverNum = 4`) |
| **Motion & Exceptions (4)** | `kspcam_get_motion`, `kspcam_set_motion`, `kspcam_get_exceptions`, `kspcam_set_exceptions` | `Detect.MotionDetect.[ch]` (`16×12`/`22×18` ↔ `22×18`), 5 exception tables incl. **`Alarm.NetIPConflict`** |
| **Cloud P2P (2)** | `kspcam_get_ezviz_cloud`, `kspcam_set_ezviz_cloud` | Maps XMEye / iCSee P2P `NetWork.Nat` + `Status.NatInfo` (`"Conneted"` typo handled) |
| **Security & Capabilities (3)** | `kspcam_get_security`, `kspcam_set_security`, `kspcam_get_capabilities` | `General.General` + `NetWork.NetIPFilter` (LE hex IPs); all 9 `1360` ability tables |

### 4.3 All 14 SmartPSS / NVR Superpower MCP Tools

| # | MCP Tool | Required Args | Optional Args | Xiongmai Status & Behavior |
|---:|---|---|---|---|
| 1 | `kspcam_get_hdd_smart` | `id` | `timeoutSeconds` | **Supported** — Honest `smartSupported: false` disk health from `StorageInfo` |
| 2 | `kspcam_get_system_telemetry` | `id` | `timeoutSeconds` | **Supported** — Uptime (`DeviceRunTime * 60`), serial, model, firmware, `hasRTC: true` |
| 3 | `kspcam_get_smd` | `id` | `channel`, `timeoutSeconds` | **Supported** — IPC `Detect.HumanDetection.[ch]` / NVR `Detect.Analyze.[ch]` + `CarShapeDetection` |
| 4 | `kspcam_set_smd` | `id` | `channel`, `enabled`, `sensitivity`, `human`, `vehicle`, `animal`, `timeoutSeconds` | **Supported** — Lossless RMW on IPC/NVR SMD tables (`animal` ignored gracefully) |
| 5 | `kspcam_get_deterrence` | `id` | `channel`, `timeoutSeconds` | **Supported on IPC** — `Camera.WhiteLight` + `SupportAlarmVoiceTips` (error/unsupported on pure NVR `607`) |
| 6 | `kspcam_trigger_deterrence` | `id`, `target`, `enable` | `channel`, `timeoutSeconds` | **Supported on IPC** — `white_light` / `speaker` (unsupported on pure NVR `607`) |
| 7 | `kspcam_get_imou_ptz_extras` | `id` | `channel`, `timeoutSeconds` | **Unsupported** — Dahua/Imou-only (returns clean unsupported error) |
| 8 | `kspcam_set_imou_ptz_extras` | `id` | `channel`, `smartTrack`, `lensMask`, `timeoutSeconds` | **Unsupported** — Dahua/Imou-only (returns clean unsupported error) |
| 9 | `kspcam_get_nvr_channels_live` | `id` | `timeoutSeconds` | **Supported** — Full 32-ch live roster (`RemoteDeviceV3` + `ChnStatus` + `WorkState`, 0 passwords) |
| 10 | `kspcam_discover_nvr_lan` | `id` | `ipBegin`, `ipEnd`, `timeoutSeconds` | **Supported** — Runs local UDP `:34569` `DiscoverUDP` (`1530`/`1531`) |
| 11 | `kspcam_manage_nvr_channel` | `id`, `action`, `channel` | `name`, `ip`, `port`, `protocol`, `username`, `password`, `remoteChannel`, `enable`, `timeoutSeconds` | **Supported** — `add`/`update`/`delete` on `NetWork.RemoteDeviceV3` (password write-only) |
| 12 | `kspcam_query_device_logs` | `id` | `start`, `end`, `limit`, `timeoutSeconds` | **Supported** — Paginated `OPLogQuery` (`1442` / `getlog.cgi`, 128/page) |
| 13 | `kspcam_get_users_sessions` | `id` | `timeoutSeconds` | **Supported** — Users/Groups with `authorityLimited: true` on `Ret=107` (0 hashes; `sessions: []`) |
| 14 | `kspcam_kick_session` | `id`, `sessionId` | `timeoutSeconds` | **Unsupported** — Honest `ErrUnsupported` (XMEye exposes no session-kick RPC) |

*(Note: Account creation/deletion (`POST /api/users-sessions/user`), config backup (`POST /api/config/backup`), and safe restore (`POST /api/config/restore-safe`) are gated as Admin-only REST endpoints and Web UI actions.)*

---

## 5. Live-Verified Firmware Quirks & Troubleshooting Reference

| Symptom / Quirk | Root Cause on Xiongmai Firmware | How `kspcam` Handles It Automatically |
|---|---|---|
| **`Ret = 607` on optional tables** | Live NVRs and IPCs return `607` (`RetConfigNotFound`), not just `609`, for absent tables | Mapped to `ErrUnsupported` (`HTTP 501`) and tolerated on optional multi-table reads |
| **Post-login `Ret = 107`** | Authenticated user lacks authority for a table/RPC (NOT a wrong password!) | Post-login `107` → `ErrAuthorityDenied` (`HTTP 403` or `authorityLimited: true`); only login-stage `107` maps to `ErrAuthFailed` |
| **UDP scan returns `0` cameras** | Xiongmai `1531` replies broadcast to destination port `34569`, not sender's ephemeral port | `DiscoverUDP` binds `udp4 :34569` (`SO_REUSEADDR` + `SO_BROADCAST`), falling back to `:0` only if port is busy |
| **P2P shows offline despite working** | `Status.NatInfo` returns typo **`"NatStatus": "Conneted"`** | Both `"Conneted"` and `"Connected"` evaluate to `online: true` |
| **Storage work mode always `"ReadWrite"`** | `StorageInfo.Partition[]` uses typo **`"DirverType"`** (`0..3`) and `"PlysicalNo"` | `GetStorageInfoDetailed` reads `DirverType` (fallback `DriverType`) and maps `0..3` accurately |
| **Auto-reboot weekday misparsed as `0`** | `General.AutoMaintain` uses short `"Tuesday"` (no `"Every"` prefix) on newer NVRs | Parses both `"Tuesday"` and `"EveryTuesday"` and preserves the device's original style + `AutoDeleteFilesDays` on write |
| **Wrong timezone offset (`UTC-7` vs `UTC+7`)** | `System.TimeZone.timeMin` is **minutes West of UTC** (`-420` = `UTC+07:00`) | `FormatTimeZoneMin` / `ParseTimeZoneToMin` invert sign cleanly and keep `General.Location` DST in sync |
| **`UPnP` or `IPConflict` fails with `607`** | Case-sensitive exact names are **`NetWork.Upnp`** and **`Alarm.NetIPConflict`** | Exact verified names used everywhere in `internal/xiongmai` |
| **Ability RPC fails with `101`/`607`** | `1360` ability tables take **NO `Ability.` prefix** (`MotionArea`, `BlindCapability`, etc.) | All 9 tables queried by bare name; per-SKU `101`/`103` absences tolerated |
| **Motion grid misaligned on NVR** | NVR `MotionArea` is **`16×12`** while IPC is **`22×18`** | `ResampleMotionGrid` resamples dynamically between native grid and canonical `22×18` without mask dilation or losing single cells |
| **`bypass@*` returns `607` on `NBD80N32RA-KL-V3`** | SmartNet NVR channels reject `bypass@*` on several firmwares | `encode.go` falls back from `bypass@` → `AVEnc.Encode` → `NetWork.ChnStatus`; media/event tables query local `<Table>.[ch]` directly |
| **`ConfigExport` (`1542`) denied (`107`) or on CGI** | Restricted accounts return `107` on `1542`; HTTP CGI has no binary export | `ExportConfigBackup` falls back to deterministic 27-table sanitized JSON bundle + SHA-256 with all secret keys stripped |

---

## 6. Operator Web UI Playbooks

Open **Kho camera → select any `vendor: "xiongmai"` NVR or IPC** to operate all 8 detail tabs alongside the live preview pane:

1. **Quét mạng (`Quét mạng` → `Xiongmai / XMEye UDP 34569`)**: Discovers all local-LAN Xiongmai NVRs and IPCs over UDP `:34569`, then one-click tests credentials and imports into inventory.
2. **Video & Luồng (`Tab Video`)**: Selects any channel (`0..31` on 32-ch NVRs, `0` on IPCs) to inspect and tune resolution, codec (`H.264`/`H.265`), FPS, GOP (auto-converted to seconds), bitrate, and SmartH264.
3. **Chỉnh màu & ISP (`Tab Chỉnh màu`)**: Adjusts `VideoColor` sliders (`0..100`) on both NVRs and IPCs, plus extended IPC ISP controls (`Flip`, `Mirror`, `DayNight`, `WDR`, `WhiteLight`, `ClearFog`) automatically driven by `/api/picture` `caps`.
4. **PTZ & Điểm đặt sẵn (`Tab PTZ`)**: Controls directional pan/tilt/zoom (speed `1..8`) and `1..255` presets (`GotoPreset` / `SetPreset` / `ClearPreset`); cleanly omits Dahua/Imou-only controls.
5. **Âm thanh & Răn đe (`Tab Âm thanh`)**: Tunes stream audio, codec (`G.711A`/`G.711U`/`AAC`), Left/Right volume, and (on double-light IPCs) Active Deterrence WhiteLight / Voice toggles (automatically hidden on pure NVRs).
6. **Chuyển động, SMD & Ngoại lệ (`Tab Chuyển động & SMD`)**: Edits the interactive `22×18` motion grid (auto-resampled to `16×12` on NVRs), toggles **Human / Vehicle SMD**, and configures all 5 system exception rows (`diskFull`, `diskError`, `nicBroken`, `ipConflict`).
7. **Tên kênh, OSD & Vùng che (`Tab Tên & OSD`)**: Edits channel title, date/time format & font size, and draws up to 4 privacy masks (`704×576` ↔ `0..8192`).
8. **Mạng & Bảo trì (`Tab Mạng` & `Tab Bảo trì`)**:
   - **Mạng**: Static IP/DHCP/DNS, **XMEye / iCSee P2P Cloud** toggle (with accurate `"Conneted"` online pill), `34567`/`80`/`554` ports + UPnP + MTU, IP filter (`NetIPFilter`), and Wi-Fi (when supported).
   - **Bảo trì**: Record Schedule, Disk Work Mode (`ReadWrite`/`ReadOnly`/`Redundant`/`Snapshot`) & Format, honest **Disk Health (`S.M.A.R.T. không được firmware XMEye cung cấp`)**, System Telemetry, **NVR Live Channels + LAN UDP `:34569` Scan + CRUD**, paginated **Audit Logs**, **Users & Groups** (with non-blocking `authorityLimited` badge on `Ret=107` and Kick hidden), **Time/NTP/TZ (`UTC+7`) & DST**, **Auto-Reboot**, and **Config Backup (JSON/Bin SHA-256) + Safe Restore (`RESTORE_EXCEPT_NETWORK`)**.
   - Whenever a restricted account receives `HTTP 403` (`Ret = 107`) or a model returns `HTTP 501` (`Ret = 607`), the UI renders a compact informational note or hides the unsupported card cleanly with zero console errors.
