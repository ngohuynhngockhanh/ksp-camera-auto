# Seetong / Topsee (`vendor: "seetong"`, TCP `8091`) — Pure-Go Configuration & Integration Guide

Complete developer, AI-agent (MCP), and field-operator reference for the **pure-Go (`CGO_ENABLED=0`) Seetong / Topsee (`TpseeCAM`)** camera suite in `kspcam`.

All configuration and control operations run natively over **TCP `8091`** (8-byte binary-framed XML over `comm_server`) with **zero cgo**, **zero browser ActiveX plugins**, and **zero dependency on HTTP `:80` Web UI** (which newer firmware such as `TR38Y51` removes entirely, returning HTTP `404` on `:80/` and `:8080/`).

For low-level binary frame headers (`58 91 58 51`), GB2312 XML decoding, exact `Msg_code` tables (including live-verified AI & Deterrence `1300/1301`, `1402/1403`, `1412/1413`, `1415/1414`, `1417/1416`, `1492/1493`, `1498/1499`, `800/820`), single-session `:8091` multiplexing, and field-captured XML schemas, see [PROTOCOL-SEETONG.md](PROTOCOL-SEETONG.md). For real-time 10-vendor event streaming (EventBus V2), see [EVENTS-NOTIFICATIONS.md](EVENTS-NOTIFICATIONS.md). For sibling multi-vendor REST/MCP suites sharing the same unified endpoints and MCP tool names, see [EZVIZ-IVMS-CONFIG-API.md](EZVIZ-IVMS-CONFIG-API.md) and [SMARTPSS-DVRIP-API.md](SMARTPSS-DVRIP-API.md).

---

## 1. Verified Hardware Baseline & Capability Matrix

Empirically verified against live field hardware across the two dominant Seetong / Topsee SoC generations:

| Attribute | Generation A: `TR38Y22-ONVIF-P2P` | Generation B: `TR38Y51-ONVIF-P2P` |
|---|---|---|
| **SoC / Linux Kernel** | **Novatek `NT9856x`** (`Linux 4.19.91 armv7l`) | **HiSilicon `Hi3516CV610`** (`Linux 5.10.221 armv7l`) |
| **Verified Firmware** | `V1.0.1.203 build 2024-03-04 17:59:14` | `V1.0.3.201 build 2025-09-29 19:14:30` |
| **Network Ports** | TCP **`8091`** (Control/PTZ), **`554`** (RTSP), **`80`** (ONVIF), **`8080`**; UDP **`3001`** (Topsee Discovery), **`3702`** (ONVIF) | Identical (`8091, 554, 80, 8080` TCP; `3001, 3702` UDP) |
| **HTTP Banner (`:80`/`:8080`)** | `Server: TpseeCAM` (`:8080` legacy ActiveX shell; `:80/onvif/*` `gSOAP/2.8`) | `Server: TpseeCAM` (`:80/` & `:8080/` return `404`; `:80/onvif/*` serves `gSOAP/2.8`) |
| **Main Stream Limits (`CTRL 1031`)** | `2560×1440` / `2304×1296`: **`7–20 FPS`**; `1080P` / `960P` / `720P`: **`7–30 FPS`** (`100–8000 Kbps`) | `2560×1440` / `2304×1296` / `1080P` / `960P` / `720P`: **`7–25 FPS`** across all resolutions (`100–8000 Kbps`) |
| **Sub Stream Limits (`CTRL 1031`)** | `D1`, `448P`, `VGA`, `640X360`, `CIF` (`7–30 FPS`, `50–2000 Kbps`) | `448P`, `VGA`, `640X360`, `CIF` (no `D1`, `7–25 FPS`, `50–2000 Kbps`) |
| **Video Codecs** | `H.264` (`H264`), `H.265` (`H265`), **`H.265+`** (`H265+` + `H265plus`/`H265subplus`) | `H.264`, `H.265`, **`H.265+`** |
| **Audio Codec (`GET 502`)** | **`G.711` (PCMU, 8000 Hz, mono, 64 kbps)** only — no AAC | **`G.711` (PCMU, 8000 Hz, mono, 64 kbps)** only — no AAC |
| **ISP Controls (`GET 501`)** | `<Capture>` + extended **`<LightConfig>`** + **`<AdvacedMediaConfig>`** (`AEConfig`, `AWBConfig`, `DRCConfig`, `DenoiseConfig`, `DefogConfig`, `StarlightConfig`, `DoubleLight`, `LDCConfig`) | Standard `<Capture>` (`Brightness`–`Sharpness`, Flip/Rotation, TNF/SNF, LDC, IR-Cut, LightBoard) |
| **Local Storage (`CTRL 1014`/`1020`)** | None (`NO_LOCAL_STOARGE`, `no_record` → `[]`) | None (`NO_LOCAL_STOARGE`, `no_record` → `[]`) |
| **Still Image Capture** | Unsupported (`no_picture_capture`) → RTSP single-frame grab | Unsupported (`no_picture_capture`) → RTSP single-frame grab |
| **Local AI — Humanoid & Vehicle** | **Human (`1417/1416`)** + **Vehicle (`1415/1414`)** *(note `SET = GET - 1`)* | **Human (`1417/1416`)** only (`1415` returns `flag=-1` → `ErrUnsupported`) |
| **Local AI — Perimeter & Tripwire (`1600×900`)** | **Human (`1402/1403`)** + **Vehicle (`1412/1413`)** (`Region` 4-pt + `CrossBoundary` 2-pt) | **Human (`1402/1403`)** + **`TrackEnable`** (`1412` returns empty `<SmartConfig/>`) |
| **Active Deterrence & Light** | `LightConfig` (`1300/1301`, stray `>` sanitized) + `LightAudioAlarm` (`1492/1493`) + `IotDriveAway`/`IotDefense` (`800/820`) | `LightConfig` (`1300/1301`) + `LightAudioAlarm` (`1492/1493`) + `IotDriveAway`/`IotDefense` (`800/820`) |
| **Real-Time Alarms** | Muxed TCP `:8091` `ALARM_REPORT_MESSAGE` (`Alarm_flag="1\|0"`); ONVIF PullPoint is a dead stub (`1970-01-01`) | Same (muxed TCP `:8091`; never falls back to ONVIF PullPoint) |

> **Why TCP `8091` instead of ONVIF Media1:** On Seetong firmware, `:80/onvif/media` falsely advertises `<tt:Encoding>H264</tt:Encoding>` even when the camera is encoding `H265` (only `/onvif/media2` reports accurately). Native TCP `8091` runs over one persistent socket and exposes accurate `H.265+` encode parameters, per-resolution FPS ceilings, ISP color/flip/rotation, audio volume, P2P Cloud, auto-reboot scheduling, LAN/MTU/ports, `TSENSOR` SoC temperature, `MAX_UPTIME`, and the native 16-hex hardware serial.

### 1.1 Capability Matrix — Supported vs. Gracefully Gated Surfaces

The `*seetongCamera` adapter implements the core `camera.Camera` surface plus **11 shared multi-vendor iVMS/SmartPSS/AI interfaces** (including `SMDManager`, `DeterrenceManager`, `ImouPTZExtrasManager`, and `AIConfig`) cleanly over multiplexed TCP `8091`:

| Capability | Seetong Backing Protocol | REST Endpoint(s) | Web UI Tab | Status |
|---|---|---|---|---|
| **Probe, Video Encode & `H.265+`** | `GET 501` / `SET 523`, `CTRL 1012`, `CTRL 1031` | `POST /api/probe`, `POST /api/apply`, `GET /api/fps-capability` | **Video** / **Chỉnh hàng loạt** | **Supported** |
| **Picture / Color / ISP** | `GET 501` / `SET 524`, `CTRL 1020` | `GET/POST /api/picture` | **Chỉnh màu** | **Supported** |
| **Audio (`G.711` 8 kHz & Volumes)** | `GET 502` / `SET 522` + `SET 527` | `GET/POST /api/audio` | **Âm thanh** | **Supported** |
| **Channel Title & Date/Time OSD** | `GET 501` / `SET 525` (UTF-8 ↔ Hex title) | `GET /api/channel-info`, `POST /api/channel-name`, `GET/POST /api/osd-config` | **Tên & OSD** | **Supported** |
| **4-Zone Privacy Mask (`704×576`)** | `GET 501` / `SET 529` (flat `Area1..4` attrs) | `GET/POST /api/privacy-mask` | **Tên & OSD** | **Supported** |
| **Motion Detection Grid (`4×3` / `22×18`)** | `GET 802` / `SET 822` (`BlockCount` RMW) | `GET/POST /api/motion` | **Chuyển động & SMD** | **Supported** |
| **Smart SMD (Human + TR38Y22 Vehicle)** | `GET/SET 1417/1416` (`HumanFormDetection`) + `1415/1414` (`VehicleDetection`) | `GET/POST /api/smd` | **Chuyển động & SMD** | **Supported** *(Vehicle auto-gated on `TR38Y51`)* |
| **Active Deterrence (Light, Siren, DriveAway)** | `1300/1301` (`LightConfig`, stray `>` sanitized) + `1492/1493` (`LightAudioAlarm`) + `800/820` (`IotDriveAway`) | `GET/POST /api/deterrence` | **Âm thanh** / **Chuyển động & SMD** | **Supported** |
| **AI Perimeter, Tripwire & Defense (`1600×900`)** | `1402/1403` (`Region`/`CrossBoundary`), `1412/1413` (Vehicle, `TR38Y22`), `1498/1499` (`SmartDetection`), `800/820` (`IotDefense`) | `GET /api/ai/capabilities`, `GET/POST /api/ai/setting`, `GET/POST /api/ai/linkage` | **Chuyển động & SMD** *(Interactive Snapshot ROI Stage)* | **Supported** |
| **Smart Auto-Tracking (`TrackEnable`)** | `GET/SET 1402/1403` (`TrackEnable` on `TR38Y51`) | `GET/POST /api/ptz/imou-extras` | **PTZ** / **Chuyển động & SMD** | **Supported** *(on `TR38Y51` / `TrackEnable`-capable units)* |
| **Real-Time Alarm Streaming (`EventBus V2`)** | Muxed `:8091` `SharedPool` (`CMD_ALARM_SUBSCRIBE` → `ALARM_REPORT_MESSAGE`, `Alarm_flag="1\|0"`) | `GET /api/events/{status,list,stream,snapshot}` | **Sự kiện (`#events`)** & **Chuyển động & SMD** | **Supported** |
| **Ethernet LAN (DHCP / Static IPv4)** | `GET 305`/`300` / `SET 325` | `GET/POST /api/network` | **Mạng** | **Supported** |
| **Service Ports (`554`/`80`/`8091`) & MTU** | `GET 600` / `SET 620` + `GET 305` / `SET 325` | `GET/POST /api/network-advanced` | **Mạng** | **Supported** |
| **Seetong P2P Cloud (Air-Gapped Toggle)** | `GET 315` / `SET 335` (write-only `Passwd`) | `GET/POST /api/ezviz-cloud`, `GET/POST /api/cloud-p2p` | **Mạng** | **Supported** |
| **Device Clock, NTP, Timezone & DST** | `GET 202` + `CTRL 1048` / `SET 222` + `CTRL 1005` | `GET/POST /api/device-time` | **Bảo trì** | **Supported** |
| **Auto-Reboot Maintain Schedule** | `GET 206` / `SET 228` | `GET/POST /api/autoreboot` | **Bảo trì** | **Supported** |
| **Remote Reboot & Change Password** | `CTRL 1007`, `GET 203` / `SET 223` | `POST /api/reboot`, `POST /api/password` | **Bảo trì** / **Đổi mật khẩu** | **Supported** |
| **Hardware Identity & Capabilities** | `CTRL 1019`, `CTRL 1020`/`1030`/`1031` + live AI/Light probes | `GET /api/capabilities` | **Bảo trì** | **Supported** |
| **PTZ Directional Move, Zoom & Presets** | `PTZ_CONTROL_MESSAGE` (`PTZ_CMD`) | `POST /api/ptz` | **PTZ** | **Supported** |
| **Local Storage Query (`NO_LOCAL_STOARGE`)** | `CTRL 1014` (`Msg_flag="-1"` → `[]`) | `GET /api/storage` | **Bảo trì** | **Supported** *(returns `[]` on diskless IPCs)* |
| **LAN Discovery & Shinobi Import/Sync** | UDP `3001`, ONVIF, TCP `8091` + `TpseeCAM`, RTSP `/mpeg4` | `POST /api/scan`, `POST /api/import`, `/api/shinobi/*` | **Quét mạng** / **Nhập Shinobi** | **Supported** |
| **RTSP Snapshot & Live WebSocket Preview** | RTSP `:554` `/mpeg4cif` → `/mpeg4` (MD5 query) | `GET /api/snapshot`, `WS /api/live/ws` | **Xem hình** / **Chi tiết** | **Supported** |
| **Record Schedule, Format SD, Factory Reset** | `no_record` (`CTRL 1017` & `CTRL 1002` excluded) | `/api/record-schedule`, `POST /api/storage`, `/api/storage/mode` | Hidden automatically | **Intentionally Unsupported** |
| **Exceptions, Security Hardening, Wi-Fi** | Not exposed on wired Seetong IPCs | `/api/exceptions`, `/api/security`, `/api/wifi*` | Hidden automatically | **Unsupported** (`400`/`501`) |
| **NVR / SmartPSS-Only (S.M.A.R.T., NVR Channels, Audit Logs, Users/Kick, Backup/Restore, LensMask)** | Dahua/NVR-specific RPCs | `/api/storage/smart`, `/api/nvr/channels/*`, `/api/device-logs`, `/api/users-sessions*`, `/api/config/*` | Hidden automatically | **Unsupported** (`400`/`501`) |

---

## 2. REST API Conventions, Session Behavior & Security Invariants

- **Authentication & RBAC**:
  - Authenticated **Viewer** or **Admin** sessions (`kspcam_session` cookie) may call read-only `GET` endpoints (`/api/picture`, `/api/audio`, `/api/osd-config`, `/api/privacy-mask`, `/api/motion`, `/api/smd`, `/api/deterrence`, `/api/ptz/imou-extras`, `/api/ai/capabilities`, `/api/ai/setting`, `/api/ai/linkage`, `/api/events/status`, `/api/events/list`, `/api/events/stream`, `/api/events/snapshot`, `/api/network`, `/api/network-advanced`, `/api/ezviz-cloud`, `/api/cloud-p2p`, `/api/device-time`, `/api/autoreboot`, `/api/storage`, `/api/capabilities`, `/api/fps-capability`, `/api/snapshot`).
  - All state-changing `POST` endpoints require **Admin** privileges (`403 Forbidden` for Viewer).
- **Common Parameters**:
  - `id` *(string, required)*: Device ID from `kspcam` inventory (query parameter on `GET`, JSON field on `POST`).
  - `channel` *(int, optional, default `0`)*: 0-based channel index (Seetong IPCs are single-channel `0`).
  - `timeoutSeconds` *(int, optional)*: Per-request timeout override in seconds (defaults to `15s` in `internal/seetong`, or server `defaults.timeout_seconds`).
- **Single-Session `comm_server` Multiplexing (`internal/seetong/mux.go` — `SharedPool`)**:
  - Seetong's `comm_server` daemon on TCP `8091` is strictly single-session. `seetong.DefaultSharedPool()` maintains **1 authenticated TCP `8091` socket per `(host, port, credHash, proxyHash)`** shared transparently between EventBus alarm streaming (`SubscribeAlarmsShared`) and on-demand `camera.Open()` / `ForceIFrame()` / config / AI / PTZ RPCs.
  - A single dedicated `readLoop` dispatches `ALARM_REPORT_MESSAGE` non-blockingly (drop-oldest buffer cap `64`, parsing `Alarm_flag="1"|"0"` into `"start"`/`"end"`), drops `AUXPTZ_HEARTBEAT_MESSAGE`, and delivers RPC replies to the `rpcMu`-serialized caller.
  - When alarm subscribers are attached, periodic `AUXPTZ_HEARTBEAT_MESSAGE` keepalives run every `20s`. When `rpcRefs == 0 && subs == 0`, the socket and goroutines tear down immediately. Transient transport errors (`EOF`, `EPIPE`, `ECONNRESET`) retry at most **1 time** on RPC — never retrying on `ErrAuthFailed`.
- **Lossless XML Read-Modify-Write (RMW)**:
  - Every write operation performs `GET → mutate only specified attributes → SET` on an order-preserving XML tree. Untouched streams, `<AdvanceEncodeConfig>`, `TR38Y22`'s `<LightConfig>` and `<AdvacedMediaConfig>` (preserving the firmware spelling), `<EnableTimeList>`, `<AlarmAction>`, and sibling `<Account>` records remain intact.
- **Zero-Secret Redaction Guarantee**:
  - `GET /api/ezviz-cloud` / `GET /api/cloud-p2p` **never** returns the Seetong P2P password (`P2PUpdate.Passwd` is marked `json:"-"` write-only; `GET` exposes only `hasVerifCode` / `hasPassword` boolean).
  - `GET 203` user queries expose only `username`, `group`, `status`, and `hasPassword` — never raw or hashed passwords.
  - `GET /api/snapshot` redacts `username=...` and `password=...` query tokens to `<REDACTED>` from any `ffmpeg` stderr error output.
  - `cameras.yaml` encrypts all stored camera credentials at rest using AES-GCM.
- **Destructive Command Safety Gate**:
  - **`CTRL 1002` (Factory Reset)** and **`CTRL 1017` (Format SD)** are **deliberately omitted** from `internal/seetong` and cannot be invoked through REST or MCP.
- **Standard HTTP Status Codes**:
  - `200 OK`: Success (with verified post-write read-back on `POST`).
  - `400 Bad Request`: Invalid JSON/parameter (e.g., non-contiguous IPv4 netmask, `MTU` outside `576..1500`, invalid rotation, out-of-range volume/speed) or target vendor does not implement the requested optional interface.
  - `401 Unauthorized` / `403 Forbidden`: Unauthenticated session or non-Admin attempting a `POST`.
  - `501 Not Implemented`: Target camera explicitly reports `ErrUnsupported`.
  - `502 Bad Gateway`: Camera unreachable on TCP `8091`, authentication failed, encrypted `57 81 59 52` frame, or timeout.

---

## 3. Complete REST API Reference for Seetong

### 3.1 Endpoint Summary Table

| Method & Path | Auth | Seetong Wire Backing (`TCP 8091` / `RTSP 554` / `UDP 3001`) |
|---|---|---|
| `GET/POST /api/cameras` | Viewer / Admin | Inventory CRUD with `"vendor": "seetong"`, default `"port": 8091` |
| `POST /api/probe` | Admin | `GET 501` (`<Encode>`) + `CTRL 1031` (`MediaCapability`) + `CTRL 1012` (`VersionInfo`) + `GET 502` (`<Audio>`) |
| `GET /api/fps-capability` | Viewer / Admin | `CTRL 1031` → `MaxFPSForResolution(stream, w, h)` (e.g. `20` for 4MP `TR38Y22`, `30` for 1080p `TR38Y22`, `25` for `TR38Y51`) |
| `POST /api/apply` | Admin | `GET 501` → `SET 523` (Main/Sub resolution, `H.264`/`H.265`/`H.265+`, SmartCodec, FPS, GOP/`Initquant`, Bitrate, CBR/VBR) |
| `GET/POST /api/picture` | Viewer / Admin | `GET 501` → `SET 524` (`<Capture>` + `CTRL 1020` caps; `0..255` ↔ `0..100` scaling; preserves `<LightConfig>`/`<AdvacedMediaConfig>`) |
| `GET/POST /api/audio` | Viewer / Admin | `GET 502` → `SET 522` (enable/G.711) & `SET 527` (Mic `CaptureVolume`, Speaker `PlayVolume` `0..100`) |
| `GET /api/channel-info`, `POST /api/channel-name` | Viewer / Admin | `GET 501` → `SET 525` (`TitleOverlay@Title` UTF-8 ↔ lowercase hex) |
| `GET/POST /api/osd-config` | Viewer / Admin | `GET 501` → `SET 525` (`<Overlay>`, `<TimeOverlay>`, `<TitleOverlay>`) |
| `GET/POST /api/privacy-mask` | Viewer / Admin | `GET 501` → `SET 529` (`<Mask>` 4 zones on `704×576` PAL canvas, synced to `<MainStream/>` & `<SubStream/>`) |
| `GET/POST /api/motion` | Viewer / Admin | `GET 802` → `SET 822` (`<MotionDetectAlarm>` `4×3` or `22×18` grid, sensitivity, lossless schedule/action RMW) |
| `GET/POST /api/smd` | Viewer / Admin | `GET 1417` → `SET 1416` (`HumanFormDetection`) + `GET 1415` → `SET 1414` (`VehicleDetection`, `TR38Y22` only); note `SET = GET - 1` |
| `GET/POST /api/deterrence` | Viewer / Admin | `GET 1300` → `SET 1301` (`LightConfig`, stray `>` sanitized) + `1492/1493` (`LightAudioAlarm`) + `800/820` (`IotDriveAway`) |
| `GET/POST /api/ptz/imou-extras` | Viewer / Admin | `GET 1402` → `SET 1403` (`TrackEnable` smart auto-tracking on `TR38Y51`; `lensMask` unsupported) |
| `GET /api/ai/capabilities` | Viewer / Admin | Dynamic probe of `1417`, `1415`, `1402`, `1412`, `800` → up to 7 normalized abilities (`human_form` .. `iot_defense`) |
| `GET/POST /api/ai/setting` | Viewer / Admin | Lossless RMW on `1417/1416`, `1415/1414`, `1402/1403`, `1412/1413`, `800/820` (`0..1000` ↔ `1600×900` polygon/tripwire) |
| `GET/POST /api/ai/linkage` | Viewer / Admin | Per-rule Light (`1..60s`), Audio (`1..10` times), Email (`0..240`), push schedule slots, `LightAudioAlarm`, `IotDriveAway` |
| `GET/POST /api/network` | Viewer / Admin | `GET 305`/`300` → `SET 325` (`<LANConfig>` DHCP, IPv4, Netmask, Gateway, DNS1/2, MAC) |
| `GET/POST /api/network-advanced` | Viewer / Admin | `GET 600` → `SET 620` (`VideoPort=554`, `WEBPort=80`, `PTZPort=8091`) + `GET 305` → `SET 325` (`MTU 576..1500`) |
| `GET/POST /api/ezviz-cloud` *(alias `/api/cloud-p2p`)* | Viewer / Admin | `GET 315` → `SET 335` (`<P2PConfig Enable SyncTime User Passwd/>`; `Passwd` write-only) |
| `GET/POST /api/device-time` | Viewer / Admin | `GET 202` + `CTRL 1048` → `SET 222` + `CTRL 1005` (`TimeZone = 720 + offsetMin`, NTP, DST) |
| `GET/POST /api/autoreboot` | Viewer / Admin | `GET 206` → `SET 228` (`<MaintainConfig Enable Day Time/>`, `Day=7` daily) |
| `GET /api/storage` | Viewer / Admin | `CTRL 1014` (`[]` cleanly on `NO_LOCAL_STOARGE` / `Msg_flag="-1"`) |
| `POST /api/reboot` | Admin | `CTRL 1007` (closes socket immediately after ACK) |
| `POST /api/password` | Admin | `GET 203` → `SET 223` (`<UserConfig>` lossless RMW) |
| `GET /api/capabilities` | Viewer / Admin | `CTRL 1020` + `CTRL 1030` + `CTRL 1031` (`vendor: "seetong"`, codecs, picture/feature booleans) |
| `POST /api/ptz` | Admin | `PTZ_CONTROL_MESSAGE` / `PTZ_CMD` (`up`..`right_down`, `zoomtele`, `zoomwide`, `stop`, presets `1..255`) |
| `GET /api/snapshot` | Viewer / Admin | `ffmpeg` TCP RTSP 1-frame grab from `/mpeg4cif` (fallback `/mpeg4`) with MD5 query auth |
| `WS /api/live/ws` | Viewer / Admin | Live RTSP WebSocket preview via `seetong.BuildRTSPPath` |
| `POST /api/scan` | Admin | Parallel UDP `3001` (`DiscoverUDP`) + ONVIF detection + nmap TCP `8091` + `Server: TpseeCAM` HTTP enrichment |
| `POST /api/import` | Admin | Shinobi JSON importer auto-detecting `/mpeg4` & `/mpeg4cif` → `vendor: "seetong"`, port `8091` |
| `POST /api/shinobi/sync-to-shinobi` | Admin | Generates MD5 RTSP `/mpeg4` URL and enforces `acodec="no"` for G.711 zero-transcoding |

---

### 3.2 Detailed Endpoint Contracts & Examples

#### 1. Add Camera, Probe, FPS Ceiling & Bulk Apply (`/api/cameras`, `/api/probe`, `/api/fps-capability`, `/api/apply`)

**Add a Seetong camera (`POST /api/cameras`, Admin):**
```json
{
  "name": "Camera01",
  "host": "192.168.1.50",
  "port": 8091,
  "vendor": "seetong",
  "username": "admin",
  "password": "<device-password>"
}
```

**Check per-resolution FPS ceiling (`GET /api/fps-capability?id=192.168.1.50:8091&channel=0&stream=0&width=2560&height=1440`):**
```json
{
  "currentFps": 20,
  "maxFps": 20,
  "source": "capability"
}
```
On `TR38Y22`, `2560×1440` returns `maxFps: 20` while `1920×1080` returns `maxFps: 30`; on `TR38Y51`, all main resolutions return `maxFps: 25`.

**Apply `H.265+` SmartCodec profile (`POST /api/apply`, Admin):**
```json
{
  "ids": ["192.168.1.50:8091"],
  "profile": {
    "setCodec": true,
    "codec": "H.265",
    "setSmartCodec": true,
    "smartCodec": true,
    "setResolution": true,
    "width": 2560,
    "height": 1440,
    "setFps": true,
    "fps": 20,
    "setGop": true,
    "gop": 80,
    "setBitrate": true,
    "bitrate": 3000,
    "bitrateMode": "VBR",
    "streams": [0]
  }
}
```
- **SmartCodec (`H.265+`) wire mapping**: Setting `codec: "H.265"` with `smartCodec: true` (or `codec: "H.265+"`) atomically writes `EncodeFormat="H265+"` on `<EncodeConfig>` AND sets `H265plus="1"` (main stream) or `H265subplus="1"` (sub stream) inside `<AdvanceEncodeConfig>`.
- **`GOP` ↔ `Initquant`**: `profile.gop` writes directly to `<EncodeConfig Initquant="..."/>` (I-frame interval in frames).

---

#### 2. Picture / Color / ISP (`GET/POST /api/picture`)

Reads `<Capture>` (plus optional `<LightConfig>` and `<AdvacedMediaConfig>` on `TR38Y22`) from `GET 501` and writes lossless partial updates via `SET 524`.

- **Scale Mapping**: Seetong natively stores `Brightness`, `Contrast`, `Saturation`, and `Sharpness` in `0..255` (midpoint `128`). The adapter cleanly converts between Seetong's `0..255` hardware range and the standard `0..100` UI slider range.
- **Supported ISP Options**: `Flip` (`VFlip`), `Mirror` (`HFlip`), `Rotation` (`0`, `90`, `180`, `270`), `DayNightColor` (`DayNight`), `Backlight` (`BackLight`), `WhiteBalance`, `AntiFlicker` (`TVSystem` `50Hz`/`60Hz`), `NoiseReduce` (`TNF`/`SNF`), `LDC`, `SmartIR` / `PreventOverexposure`, IR-Cut mode/sensitivity/schedule, and LightBoard brightness (`0..255`).

**`GET /api/picture?id=192.168.1.50:8091&channel=0`** *(Viewer / Admin)*
```json
{
  "color": {
    "Brightness": 50,
    "Contrast": 50,
    "Saturation": 50,
    "Sharpness": 50
  },
  "options": {
    "Flip": false,
    "Mirror": false,
    "Rotation": 0,
    "DayNightColor": 1,
    "AntiFlicker": 0
  },
  "caps": {
    "colorMax": 100,
    "Flip": true,
    "Mirror": true,
    "Rotation": true,
    "DayNightColor": true,
    "Backlight": true,
    "WhiteBalance": true,
    "NoiseReduce": true,
    "LDC": true,
    "SmartIR": true
  }
}
```

**`POST /api/picture`** *(Admin — partial delta)*
```json
{
  "id": "192.168.1.50:8091",
  "channel": 0,
  "color": { "Brightness": 45, "Contrast": 55 },
  "options": { "Flip": true, "Mirror": true }
}
```
Response: `{ "ok": true, "color": { ... }, "options": { ... } }`. On `TR38Y22`, untouched `<LightConfig>` and `<AdvacedMediaConfig>` children are preserved losslessly.

---

#### 3. Audio (`GET/POST /api/audio`)

Backed by `GET 502` (`<Audio><Capture/><Encode/><Play/></Audio>`), `SET 522` (encode enable/codec), and `SET 527` (mic/speaker volume `0..100`).

**`GET /api/audio?id=192.168.1.50:8091&channel=0`** *(Viewer / Admin)*
```json
{
  "vendor": "seetong",
  "mainAudioEnabled": true,
  "mainAudioCodec": "G.711",
  "subAudioEnabled": true,
  "subAudioCodec": "G.711",
  "micVolume": 80,
  "speakerVolume": 70,
  "supportedAudioCodecs": ["G.711"]
}
```

**`POST /api/audio`** *(Admin)*
```json
{
  "id": "192.168.1.50:8091",
  "channel": 0,
  "mainAudioEnabled": true,
  "micVolume": 75,
  "speakerVolume": 60
}
```
- **Hardware constraint**: Both `TR38Y22` and `TR38Y51` support only **`G.711` (PCMU 8000 Hz, mono, 64 kbps)** — **AAC is not available**. Dahua-only fields (`noiseReduction`, `anomalyDetect`) and EZVIZ alarm-sound modes are omitted/ignored cleanly.

---

#### 4. Channel Name, OSD & 4-Zone Privacy Mask (`/api/channel-info`, `/api/osd-config`, `/api/privacy-mask`)

- **UTF-8 ↔ Hex Title Encoding**: Seetong stores `<TitleOverlay Title="..."/>` as lowercase hex bytes of UTF-8 (for example, `"Camera01"` ↔ `"43616d6572613031"`). `kspcam` automatically decodes hex (stripping trailing `0x00` padding and falling back to plaintext if firmware returns plain text) on `GET` and hex-encodes on `SET 525`.
- **Privacy Mask (`704×576` PAL canvas, 4 zones)**: `GET 501` / `SET 529` reads and writes up to 4 rectangular masks using the live-verified flat attribute schema `Area1PosX`..`Area4Height` synchronized across both `<MainStream/>` and `<SubStream/>`. Disabling privacy mask (`"enabled": false`) zeros all 4 areas on both streams.

**`GET /api/osd-config?id=192.168.1.50:8091&channel=0`** *(Viewer / Admin)*
```json
{
  "channelName": "Camera01",
  "showName": true,
  "nameX": 16,
  "nameY": 520,
  "showDateTime": true,
  "osdX": 16,
  "osdY": 16,
  "showWeek": true,
  "logoOverlay": { "supported": false, "enabled": false }
}
```

**`POST /api/privacy-mask`** *(Admin)*
```json
{
  "id": "192.168.1.50:8091",
  "channel": 0,
  "enabled": true,
  "zones": [
    { "x": 40, "y": 60, "w": 180, "h": 120 }
  ]
}
```
Response: `{ "ok": true, "privacyMask": { "enabled": true, "maxZones": 4, "canvasW": 704, "canvasH": 576, "zones": [...] } }`.

---

#### 5. Motion Detection (`GET/POST /api/motion`)

Backed by `GET 802` / `SET 822` (`<MotionDetectAlarm>`).

- **Packed Grid Encoding**: Seetong packs grid dimensions into `BlockCount = (cols << 16) | rows`:
  - `4 × 3` default grid: `(4 << 16) | 3 = 262147` (`BlockConfig` = 12 `'0'`/`'1'` chars).
  - `22 × 18` detailed grid: `(22 << 16) | 18 = 1441810` (`BlockConfig` = 396 `'0'`/`'1'` chars).
- **Lossless RMW**: Updating enable state, sensitivity, or grid cells strictly preserves the camera's `<EnableTimeList>` and `<AlarmAction>` sub-trees.

**`POST /api/motion`** *(Admin)*
```json
{
  "id": "192.168.1.50:8091",
  "channel": 0,
  "enabled": true,
  "sensitivity": 3,
  "fullScreen": true
}
```

---

#### 5.1 Local AI SMD, Active Deterrence, SmartTrack & Perimeter/Tripwire (`/api/smd`, `/api/deterrence`, `/api/ptz/imou-extras`, `/api/ai/*`)

- **Smart Motion Detection (`GET/POST /api/smd`)**:
  - Backed by **`HumanFormDetection` (`GET 1417` → `SET 1416`)** on both generations and **`VehicleDetection` (`GET 1415` → `SET 1414`)** on `TR38Y22` (note **`SET = GET - 1`**!).
  - Maps Seetong `DetectionSens` (`1..100`) ↔ `Low` (`<=33`, default `25`), `Middle` (`34..66`, default `50`), `High` (`>=67`, default `80`), AND also accepts exact numeric strings `"1"`..`"100"` while preserving the camera's exact numeric sensitivity if the caller re-submits the same bucket.
  - On `TR38Y51`, `tableName` is `"HumanFormDetection"` and attempting to enable `"vehicle": true` returns `ErrUnsupported` (`501`) cleanly.
- **Active Deterrence (`GET/POST /api/deterrence`)**:
  - `target: "white_light"` controls `LightConfig@LightCtrl` (`GET 1300` → `SET 1301`, automatically sanitizing `TR38Y22`'s stray `>` before `LightModeRange=`), falling back to `IotDriveAway@IotAlarmLightEnable` (`800/820`) if `1300` is absent.
  - `target: "speaker"` controls master `LightAudioAlarm` (`1492/1493`) and syncs `IotDriveAway@IotAlarmSoundEnable` (`800/820`) when present.
- **Smart Auto-Tracking (`GET/POST /api/ptz/imou-extras`)**:
  - Exposes `TR38Y51`'s `TrackEnable` attribute inside `GET/SET 1402/1403` (`supportedSmartTrack: true`, `supportedLensMask: false`). On `TR38Y22` (which lacks `TrackEnable`), returns `supportedSmartTrack: false` cleanly.
- **Unified AI Rules & Linkages (`GET /api/ai/capabilities`, `GET/POST /api/ai/setting`, `GET/POST /api/ai/linkage`)**:
  - Exposes up to **7 normalized Seetong AI abilities**:
    1. `human_form` (`1417/1416`, both gens)
    2. `vehicle_detect` (`1415/1414`, `TR38Y22` only)
    3. `region_detection` (4-vertex polygon on `1402/1403`, both gens, `+TrackEnable` on `TR38Y51`)
    4. `cross_boundary` (2-point tripwire on `1402/1403`, both gens, `+TrackEnable` on `TR38Y51`)
    5. `vehicle_region` (4-vertex polygon on `1412/1413`, `TR38Y22` only)
    6. `vehicle_cross_boundary` (2-point tripwire on `1412/1413`, `TR38Y22` only)
    7. `iot_defense` (`IotDefense` + `IotDriveAway` + `OFFLINE_MSG_PUSH` on `800/820` + `LightAudioAlarm` `1492/1493`, both gens)
  - Coordinates are normalized transparently between **`0..1000`** (REST/MCP/Web UI `roi-stage.js`) and Seetong's virtual **`1600×900`** canvas (`LineCoordinates="[x1,y1],...,`").

**`POST /api/ai/setting`** *(Admin — configure 4-vertex Human Perimeter on `0..1000` canvas)*
```json
{
  "id": "192.168.1.50:8091",
  "channel": 0,
  "ability": "region_detection",
  "changes": {
    "enable": true,
    "sensitivity": 65,
    "showAlarmLine": true,
    "showAlarmCount": true,
    "points": [
      { "x": 150, "y": 200 },
      { "x": 850, "y": 200 },
      { "x": 850, "y": 850 },
      { "x": 150, "y": 850 }
    ]
  }
}
```

**`POST /api/ai/linkage`** *(Admin — enable 15s white-light + 3× siren alarm for `region_detection`)*
```json
{
  "id": "192.168.1.50:8091",
  "channel": 0,
  "ability": "region_detection",
  "changes": {
    "lightAlarmEnable": true,
    "lightDuration": 15,
    "audioAlarmEnable": true,
    "audioAlarmTimes": 3,
    "emailAlarmEnable": false
  }
}
```

---

#### 6. Ethernet LAN, Service Ports & Seetong P2P Cloud (`/api/network`, `/api/network-advanced`, `/api/ezviz-cloud` / `/api/cloud-p2p`)

- **Ethernet LAN (`GET/POST /api/network`)**: Backed by `GET 305`/`300` → `SET 325`. Enforces strict canonical IPv4 validation (`IPAddress`, `Gateway`, `DNS1`, `DNS2`) and contiguous subnet mask validation (`Netmask`) before sending anything to the camera.
- **Service Ports & MTU (`GET/POST /api/network-advanced`)**: Backed by `GET 600` → `SET 620` (`VideoPort` default `554`, `WEBPort` default `80`, `PTZPort` / control port default `8091`) combined with `LANConfig@MTU` (`576..1500`, Seetong default **`1470`**). Returns `rebootRecommended: true` whenever any port is modified.
- **Seetong P2P Cloud (`GET/POST /api/ezviz-cloud` and alias `/api/cloud-p2p`)**: Backed by `GET 315` → `SET 335` (`<P2PConfig Enable SyncTime User Passwd/>`).
  - Allows disabling P2P (`"enabled": false`) for air-gapped LAN sites.
  - Controls cloud time sync (`"enableTiming"` ↔ `SyncTime`).
  - **Zero-secret guarantee**: `GET` returns `hasVerifCode` (`true`/`false`) only; omitting `verifCode` on `POST` preserves the existing `Passwd` stored on the camera.

**`GET /api/cloud-p2p?id=192.168.1.50:8091`** *(Viewer / Admin)*
```json
{
  "enabled": false,
  "online": false,
  "domain": "",
  "enableTiming": false,
  "hasVerifCode": true,
  "cloudType": "seetong"
}
```

**`POST /api/cloud-p2p`** *(Admin — disable P2P Cloud for air-gapped LAN)*
```json
{
  "id": "192.168.1.50:8091",
  "enabled": false,
  "enableTiming": false
}
```

---

#### 7. Device Time (`720 + offsetMin`), Auto-Reboot, Storage & Reboot (`/api/device-time`, `/api/autoreboot`, `/api/storage`, `/api/reboot`)

- **Timezone Formula (`TimeZone = 720 + offsetMinutes`)**:
  - `UTC+0` (`0 min`) → **`720`**
  - **Vietnam `UTC+7` (`+420 min`)** → **`1140`**
  - `UTC-5` (`-300 min`) → **`420`**
  - `GET /api/device-time` combines `GET 202` (`<TimeConfig>`, `<NTPConfig>`, `<DST>`) with `CTRL 1048` live clock (handling split `Year/Month/Day/Hour/Minute/Second` attributes).
  - `POST /api/device-time` writes `SET 222` followed by `CTRL 1005` so time/timezone changes apply immediately.
- **Auto-Reboot Maintain (`GET/POST /api/autoreboot`)**:
  - Backed by `GET 206` / `SET 228` (`<MaintainConfig Enable Day Time/>`, where `Day` `0..6` = weekday and `7` = daily).
  - Automatically normalizes space-padded firmware timestamps such as `Time=" 0: 0: 0"` into canonical `"00:00:00"`.
- **Storage Info (`GET /api/storage`)**:
  - Backed by `CTRL 1014`. On `TR38Y22` / `TR38Y51` (`NO_LOCAL_STOARGE` / `no_record`), the camera responds with `Msg_flag="-1"` and `kspcam` returns an empty JSON array `[]` with HTTP `200` (never a 5xx error). On SD-equipped Seetong SKUs, `<DeviceInfo DevName Mounted Total Used Free Percent/>` entries are returned.
  - Formatting (`POST /api/storage`) is intentionally unsupported (`CTRL 1017` omitted).
- **Reboot (`POST /api/reboot`)**: Sends `CTRL 1007` and closes the TCP `8091` socket cleanly upon ACK.

---

#### 8. PTZ Control (`POST /api/ptz`)

Backed by `PTZ_CONTROL_MESSAGE` (`Msg_code="PTZ_CMD"`):
- **Directional & Zoom commands**: `Up`, `Down`, `Left`, `Right`, `LeftUp`, `LeftDown`, `RightUp`, `RightDown`, `ZoomTele`, `ZoomWide`, `Stop` (speed clamped to `1..8`, `0` on stop).
- **Preset commands** *(on motorized PTZ Seetong models)*: `GotoPreset` (`callpreset`), `SetPreset` (`setpreset`), `ClearPreset` (`clearpreset`) with 1-based index `1..255`.
- Fixed bullet/dome models (`TR38Y22` / `TR38Y51`) accept or ignore motor frames harmlessly; `GET /api/ptz/presets` is not implemented so the Web UI hides preset-listing/Imou panels cleanly.

---

#### 9. Dynamic Capabilities (`GET /api/capabilities`)

Aggregates `CTRL 1020` (`SystemConfigString`, split on `" + "` tokens), `CTRL 1030` (`IPC_Type`, `DevType`), `CTRL 1031` (`VideoCap` 11-col `CapList` / 15-col `CapListV2`, `AudioCap`, `VideoBestParameter`), plus live feature probes against `1417`, `1415`, `1402`, `1300`, `1492`, and `800` to accurately distinguish `TR38Y22` vs `TR38Y51`.

**`GET /api/capabilities?id=192.168.1.50:8091`** *(Viewer / Admin — example on `TR38Y22`)*
```json
{
  "vendor": "seetong",
  "resolutions": ["2560x1440", "2304x1296", "1920x1080", "1280x960", "1280x720"],
  "videoCodecs": ["H.264", "H.265", "H.265+"],
  "audioCodecs": ["G.711"],
  "hasPrivacyMask": true,
  "hasLogoOverlay": false,
  "ptzSupported": true,
  "maxPTZSpeed": 8,
  "maxPresets": 255,
  "quotaRatioSupported": false,
  "supportsDeterrenceLight": true,
  "supportsDeterrenceSpeaker": true,
  "supportsSMD": true,
  "supportsImouSmartTrack": false,
  "supportsImouLensMask": false,
  "eventTypes": ["MotionDetect", "HumanForm", "RegionDetection", "CrossBoundary", "VehicleDetect"],
  "supportsSMART": false,
  "supportsNVRChannels": false,
  "supportsAuditLogs": false,
  "supportsUsersSessions": false,
  "supportsRecordSchedule": false,
  "supportsSecurity": false,
  "supportsExceptions": false
}
```
On `TR38Y51`, `supportsImouSmartTrack` becomes `true` (when `TrackEnable` is present in `GET 1402`) and `VehicleDetect` is omitted from `eventTypes`. The remaining capability booleans (`supportsRecordSchedule`, `supportsSecurity`, `supportsExceptions`, `supportsSMART`, etc.) continue to drive **Graceful Capability Gating** in the Web UI with zero console or HTTP 5xx errors.

> **Configuration default (`config.yaml`):** `defaults.seetong_port` defaults to **`8091`** when omitted for `vendor: "seetong"` devices.

---

## 4. Complete MCP Tool Reference for Seetong

`kspcam`'s built-in MCP server (`kspcam --mcp` over stdio, or HTTP/SSE at `/mcp`) accepts `"vendor": "seetong"` (default port `8091`) across inventory, discovery, core configuration, Shinobi sync, and the 8 supported multi-vendor capability families:

### 4.1 Supported MCP Tools on Seetong (`vendor: "seetong"`)

| Category | MCP Tools | Seetong Notes |
|---|---|---|
| **Inventory & Probe** | `kspcam_list_cameras`, `kspcam_upsert_camera`, `kspcam_delete_camera`, `kspcam_probe_camera` | Filter/upsert with `vendor: "seetong"`, `port: 8091`; probe reads `H.265+`, resolutions, FPS, model |
| **Encode & Bulk Profile** | `kspcam_apply_profile` | Lossless `SET 523`; supports `H.264`/`H.265`/`H.265+` (`smartCodec: true`), `gop` (`Initquant`), `fps`, `bitrate` |
| **Picture / Color / ISP** | `kspcam_get_picture`, `kspcam_set_picture` | Auto-scales `0..100` ↔ `0..255`; Flip/Mirror/Rotation/DayNight/BLC/LDC/NoiseFilter; preserves `TR38Y22` extended ISP |
| **Audio (`G.711`)** | `kspcam_get_audio`, `kspcam_set_audio` | `G.711` PCMU `8000 Hz` enable + Mic/Speaker volume `0..100` |
| **OSD & Privacy Mask** | `kspcam_get_channel_info`, `kspcam_set_channel_name`, `kspcam_set_osd`, `kspcam_get_osd_config`, `kspcam_set_osd_config`, `kspcam_get_privacy_mask`, `kspcam_set_privacy_mask` | UTF-8 ↔ Hex title auto-conversion; 4-zone `704×576` mask synced on Main & Sub streams |
| **Motion Detection** | `kspcam_get_motion`, `kspcam_set_motion` | `4×3` or `22×18` grid + sensitivity; preserves `<EnableTimeList>` & `<AlarmAction>` |
| **Smart SMD & Active Deterrence** | `kspcam_get_smd`, `kspcam_set_smd`, `kspcam_get_deterrence`, `kspcam_trigger_deterrence` | Human (`1417/1416`) + `TR38Y22` Vehicle (`1415/1414`); White Light (`1300/1301`), Sound-Light (`1492/1493`), `IotDriveAway` (`800/820`) |
| **Local AI Rules & Linkages** | `kspcam_ai_get_capabilities`, `kspcam_ai_get_setting`, `kspcam_ai_set_setting`, `kspcam_ai_get_linkage`, `kspcam_ai_set_linkage` | 7 normalized rules (`human_form`, `vehicle_detect`, `region_detection`, `cross_boundary`, `vehicle_region`, `vehicle_cross_boundary`, `iot_defense`), `0..1000` ↔ `1600×900` coords |
| **Real-Time Events (`EventBus V2`)** | `kspcam_events_list`, `kspcam_events_status`, `kspcam_events_config` | Live `:8091` muxed `ALARM_REPORT_MESSAGE` events (`motion`, `human`, `vehicle`, `intrusion`, `line_cross`) with `start`/`end` states |
| **LAN, Ports & P2P Cloud** | `kspcam_get_network`, `kspcam_set_network`, `kspcam_get_network_advanced`, `kspcam_set_network_advanced`, `kspcam_get_ezviz_cloud`, `kspcam_set_ezviz_cloud` | Strict IPv4/netmask check; `MTU 576..1500`; RTSP `554`/HTTP `80`/Control `8091`; air-gapped P2P toggle (0 password leaks) |
| **Time, Storage, Caps & Reboot** | `kspcam_get_device_time`, `kspcam_set_device_time`, `kspcam_get_storage`, `kspcam_get_capabilities`, `kspcam_reboot_camera`, `kspcam_change_password` | `TimeZone = 720 + offsetMin`; `kspcam_get_storage` returns `[]` cleanly on `NO_LOCAL_STOARGE` |
| **PTZ & SmartTrack** | `kspcam_ptz_move`, `kspcam_ptz_preset`, `kspcam_get_imou_ptz_extras`, `kspcam_set_imou_ptz_extras` | Speed `1..8`, presets `1..255` on PTZ models; `TrackEnable` (`1402/1403`) on `TR38Y51` (`lensMask` returns `ErrUnsupported`) |
| **Discovery, Creds & Snapshot** | `kspcam_scan_lan`, `kspcam_try_password`, `kspcam_get_snapshot` | UDP `3001` broadcast-back + ONVIF + nmap `8091`; RTSP `/mpeg4cif` → `/mpeg4` snapshot |
| **Shinobi NVR Sync** | `shinobi_sync_to_shinobi`, `shinobi_sync_from_shinobi`, `shinobi_sync_inventory` | Auto-detects `/mpeg4` as `seetong:8091`; syncs with MD5 RTSP URL & `acodec="no"` |

### 4.2 Unsupported MCP Tools on Diskless Seetong IPCs

Calling NVR/SD/Dahua/EZVIZ-specific tools against a `TR38Y22`/`TR38Y51` Seetong camera returns a clean error without crashing or corrupting the session:
- Storage/Recording: `kspcam_format_storage`, `kspcam_set_storage_property`, `kspcam_get_record_schedule`, `kspcam_set_record_schedule`, `kspcam_get_recordings`, `kspcam_get_hdd_smart`
- Wi-Fi / Exceptions / Security: `kspcam_get_wifi`, `kspcam_set_wifi`, `kspcam_wifi_scan`, `kspcam_get_exceptions`, `kspcam_set_exceptions`, `kspcam_get_security`, `kspcam_set_security`
- NVR / SmartPSS-only: `kspcam_get_system_telemetry`, `kspcam_get_nvr_channels_live`, `kspcam_discover_nvr_lan`, `kspcam_manage_nvr_channel`, `kspcam_query_device_logs`, `kspcam_get_users_sessions`, `kspcam_kick_session` (plus `lensMask` on `kspcam_set_imou_ptz_extras`, and `vehicle: true` / `vehicle_*` AI rules on `TR38Y51`)

---

## 5. Discovery, RTSP, Shinobi Integration & Field Quirks

### 5.1 Multi-Layer Discovery & Vendor Auto-Detection
1. **Native Topsee UDP `3001` (`SYSTEM_SEARCHIPC_MESSAGE`)**:
   - Seetong cameras ignore the probe's ephemeral source port and **broadcast `Msg_code="3"` back to `255.255.255.255:3001`**.
   - `DiscoverUDP` binds UDP `:3001` directly with `SO_REUSEADDR | SO_REUSEPORT | SO_BROADCAST`, extracts `DeviceModule` (`TR38Y22`/`TR38Y51`), 16-hex `SerialNumber`, `DevID`, `<LANConfig>`, `<StreamAccess>` (`PTZPort`, `WEBPort`, `VideoPort`), hex-decoded `OsdStr`, and `FileSystemVersion` — without needing credentials.
2. **ONVIF WS-Discovery (`UDP 3702`)**:
   - Any device advertising `tr38y`, `seetong`, `topsee`, `tpsee`, `dm36x_ipnc`, or `onvif_ipnc` is automatically normalized to `vendor: "seetong"` with default port **`8091`**.
3. **Routed Subnet Scan (`nmap` + HTTP Banner Enrichment)**:
   - `nmap` includes TCP **`8091`** (mapped directly to `"seetong"`).
   - Port `80` results are enriched by checking the HTTP `Server: TpseeCAM` banner and probing TCP `8091`, catching Seetong cameras even across routed subnets where UDP `3001` broadcast cannot cross routers.

### 5.2 RTSP Query-String MD5 Authentication & Shinobi Integration
- **RTSP URL Format** (LIVE555 server on TCP `554`, query-string MD5 — **not** `user:pass@` userinfo):
  - Main stream (`stream=0`): `rtsp://<host>:554/mpeg4?username=<user>&password=<md5_lower>`
  - Sub stream (`stream=1`): `rtsp://<host>:554/mpeg4cif?username=<user>&password=<md5_lower>`
- **Shinobi Importer Auto-Detection (`internal/importer/shinobi.go`)**:
  - Monitors whose RTSP path contains `/mpeg4`, `/mpeg4cif`, or `username=...&password=` query parameters are automatically imported as **`vendor: "seetong"`** on default control port **`8091`** (preventing fallback mis-classification as Hikvision).
- **Shinobi Zero-Transcoding Audio Guard (`internal/shinobi/sync.go`)**:
  - Because `TR38Y22` and `TR38Y51` output **`G.711` (PCMU 8000 Hz)** rather than AAC, syncing a Seetong camera to Shinobi automatically builds the MD5 `/mpeg4` path and enforces `acodec = "no"`, `streamAcodec = "no"`, and `recordAcodec = "no"` — keeping edge ARM boxes at 0% CPU audio transcoding while preserving MP4/HLS compatibility.
- **Snapshot Pipeline**:
  - Because `CTRL 1020` sets `no_picture_capture`, HTTP and TCP `8091` still-JPEG endpoints do not exist. `kspcam` grabs one JPEG frame over TCP RTSP using `ffmpeg` from sub-stream `/mpeg4cif` first (minimal bandwidth/latency) and falls back to main stream `/mpeg4` automatically.

### 5.3 Field-Verified Firmware Quirks Checklist
1. **`NO_LOCAL_STOARGE` (firmware typo)**: `CTRL 1020` literally spells `NO_LOCAL_STOARGE` (transposed `A`/`R`). `kspcam` matches both `no_local_stoarge` and `no_local_storage` alongside `no_record`.
2. **`<AdvacedMediaConfig>` (firmware typo)**: `TR38Y22` spells the extended ISP tag without the `n`. Lossless RMW preserves the exact tag name on wire.
3. **`TimeZone = 720 + offsetMinutes`**: Vietnam (`UTC+7`, `+420` min) is encoded as **`1140`** on wire.
4. **Space-padded `MaintainConfig@Time`**: Firmware may emit `Time=" 0: 0: 0"` (`%2d:%2d:%2d`); `kspcam` normalizes whitespace into `"00:00:00"`.
5. **Flat `<Mask>` attributes**: Real hardware stores 16 flat attributes `Area1PosX`..`Area4Height` directly on `<MainStream/>` and `<SubStream/>` without an outer `Enable` attribute; `kspcam` infers `Enabled` from any positive `W > 0 && H > 0` zone and zeros all 4 zones on disable.
6. **`CTRL 1031` CSV parsing**: `CapListV2` uses `+` inside both `H265+` and `compatSubIDs` (`+20+21+22+23`), while `CTRL 1020` `SystemConfigString` uses `" + "` as flag delimiter — parsed with separate tokenizers.
7. **`TR38Y51` `H265+` flag asymmetry**: `TR38Y51` can report `EncodeFormat="H265+"` even when `AdvanceEncodeConfig@H265plus="0"`; `kspcam` treats either condition as `smartCodec: true`.
8. **`SET = GET - 1` for Full-Frame Object Detection**: Unlike `1300/1301`, `1402/1403`, `1412/1413`, `1492/1493`, and `1498/1499` (`SET = GET + 1`), **`VehicleDetection` uses `GET 1415` → `SET 1414`** and **`HumanFormDetection` uses `GET 1417` → `SET 1416`** (`1416`/`1418` return `Msg_flag="-1"` on live hardware).
9. **`TR38Y22` `GET 1300` malformed stray `>`**: Firmware emits `<LightConfig ... LightVal="100">\r\nLightModeRange="0,1,2">\r\n</LightConfig>`. `SanitizeLightConfigXML` strips the stray `>` before parsing and emits clean XML on `SET 1301`.
10. **Three distinct coordinate spaces**: Smart AI Perimeter/Tripwire (`1402`/`1412`) operates on a virtual **`1600×900`** 16:9 canvas with trailing commas (`[x1,y1],[x2,y2],`), separate from Privacy Mask (`704×576`) and Motion Grid (`4×3` / `22×18`).
11. **`Alarm_flag="0"|"1"` clear edges & dead ONVIF PullPoint stub**: `ALARM_REPORT_MESSAGE` clear frames set `Alarm_flag="0"` (`IsActive() == false`, `State = "end"`). Seetong's `/onvif/events` returns `WSPullPointSupport="false"` and `1970-01-01T00:00:00Z` stub responses, so EventBus V2 exclusively streams alarms over the multiplexed `:8091` `SharedPool`.

---

## 6. Operator Web UI Workflows

Open **Kho camera → click any Seetong / Topsee camera (`TCP 8091`)** to access all supported tabs alongside the RTSP WebSocket live preview pane:

1. **Video & Bulk Apply (`Video` / `Chỉnh hàng loạt`)**: Tune resolution, `H.264`/`H.265`/`H.265+` SmartCodec, FPS (bounded dynamically per resolution via `CTRL 1031`), GOP (`Initquant`), and VBR/CBR bitrate.
2. **Picture / Color (`Chỉnh màu`)**: Adjust Brightness/Contrast/Saturation/Sharpness (`0–100`), Flip/Mirror/Rotation, Day/Night, BLC, White Balance, `50Hz/60Hz`, and noise filters while keeping `TR38Y22` extended ISP tables intact.
3. **OSD & Privacy Mask (`Tên & OSD`)**: Set the channel title (hex-encoded automatically), toggle Date/Time/Weekday OSD, and configure up to 4 privacy masks (`704×576`).
4. **Audio & Active Deterrence (`Âm thanh`)**: Toggle `G.711` (`8000 Hz`) audio, adjust Mic/Speaker volume (`0–100`), and trigger White Light (`1300/1301`) or Master Sound-Light Deterrence (`1492/1493`).
5. **Motion, Local AI SMD, Perimeter/Tripwire & Live Events (`Chuyển động & SMD`)**:
   - Paint motion zones (`4×3` or `22×18`) over the live camera snapshot.
   - Toggle **AI Thông minh Seetong (Người / Xe)** (`HumanFormDetection` on both gens; `VehicleDetection` automatically enabled on `TR38Y22` and gated on `TR38Y51`), **Phòng vệ tổng (`IotDefense`)**, and Active Deterrence controls.
   - Drag 4-vertex polygons (**Xâm nhập vùng cấm**) or 2-point tripwire lines (**Vượt rào**) directly onto the live snapshot stage (`0..1000` ↔ `1600×900`), tune sensitivity (`1–100`), OSD line/count overlays, `TrackEnable` (`TR38Y51`), and Light/Audio/Email linkages.
   - Inspect live `:8091` SSE alarm events (or monitor all cameras together in the top-level **Sự kiện (`#events`)** tab).
6. **PTZ (`PTZ`)**: Pan/tilt/zoom at speed `1–8` on motorized Seetong units and toggle `TrackEnable` where supported (`TR38Y51`).
7. **Network & Seetong P2P Cloud (`Mạng`)**: Configure DHCP/Static IPv4/Mask/Gateway/DNS, adjust `RTSP (554)` / `HTTP (80)` / `Seetong (8091)` ports and `MTU (576–1500)`, or toggle **Seetong P2P Cloud** off for air-gapped LAN operation.
8. **Maintenance (`Bảo trì`)**: View dynamically probed capabilities (`H.264 / H.265 / H.265+`, SMD, Deterrence), sync NTP/Timezone (`UTC+7` = `1140`), schedule Auto-Reboot (`MaintainConfig`), reboot remotely, or confirm clean **"Không có thẻ nhớ / lưu trữ nội bộ"** status on `NO_LOCAL_STOARGE` SKUs.
