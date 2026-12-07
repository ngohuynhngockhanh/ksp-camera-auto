# Uniview / Uniarch (`vendor: "uniview"`, LAPI V1.0) — Pure-Go Configuration & NVR API Reference

Complete developer, AI-agent (MCP), and operator reference for the **100% pure-Go (`CGO_ENABLED=0`) Uniview (UNV) & Uniarch** IP camera and NVR driver in `kspcam`.

All capabilities run natively over **LAPI V1.0 JSON/HTTP (`:80`) / HTTPS (`:443`)** with **RFC 2617 / RFC 7616 MD5 & SHA-256 Digest authentication**, plus **RTSP (`:554`)** live and replay streams — with **zero cgo**, **zero vendor C SDKs**, and **zero additional third-party Go module dependencies**.

For wire-level LAPI V1.0 framing, RFC 7616 Digest negotiation, IPC `0` vs. NVR `1..N` channel numbering auto-detection, PTZ opcodes, and RTSP URL grammar, see [PROTOCOL-UNIVIEW.md](PROTOCOL-UNIVIEW.md). For sibling multi-vendor references sharing the same unified `kspcam` APIs, see [TVT-NVMS-API.md](TVT-NVMS-API.md), [SMARTPSS-DVRIP-API.md](SMARTPSS-DVRIP-API.md), [EZVIZ-IVMS-CONFIG-API.md](EZVIZ-IVMS-CONFIG-API.md), and [SEETONG-CONFIG-API.md](SEETONG-CONFIG-API.md).

---

## 1. Architecture & Supported Device Families

`internal/uniview.Client` and its `internal/camera` adapter (`univiewCamera`) transparently support both standalone IP cameras and multi-channel NVRs under a single vendor key (`"uniview"`):

- **Standalone IP Cameras (IPC — LAPI channel `0`)**: Uniview `IPC212*`, `IPC232*`, `IPC361*`, Tri-Guard active-deterrence cameras, PTZ domes, and Uniarch `IPC-*` models.
- **Network Video Recorders (NVR — LAPI channels `1..N`)**: Uniview `NVR301*`, `NVR302*`, `NVR501*`, and Uniarch `NVR-*` recorders.
- **Automatic Channel Base Detection (`ResolveChannelBase`)**: Detects IPC (`ch=0`) vs. NVR (`ch=1..N`) from `DeviceBasicInfo.DeviceModel`, `Channels/System/ChannelDetailInfos`, and inventory hints (`IsNVR` / `NVRChannel`), backed by a one-shot `0 → 1` fallback if `/Channels/0/...` returns HTTP `404`.
- **Automatic Digest Algorithm Negotiation**: Supports `SHA-256`, `SHA-256-sess`, `MD5`, and `MD5-sess` with `qop=auth` and legacy no-`qop` fallback, prefetching the Digest challenge via `GET /LAPI/V1.0/System/DeviceBasicInfo` prior to the first write (`PUT`/`POST`/`DELETE`) and retrying once on `stale=true`.

---

## 2. Complete 35-Interface Capability Matrix

`*univiewCamera` satisfies **35 compile-time checked `internal/camera` interfaces** (13 core + 12 shared iVMS/SmartPSS + 10 SmartPSS/NVR superpower interfaces):

| Domain | `internal/camera` Interface(s) | LAPI V1.0 Endpoint(s) | Notes & Degradation Behavior |
|---|---|---|---|
| **Probe & Stream Encoding** | `Camera` (`Probe`, `Apply`), `FPSSettings` | `GET/PUT /Channels/<id>/Media/Video/Streams/DetailInfos`, `GET .../Capability` | H.264 / H.265 / MJPEG, resolution, FPS (clamped to capability ceiling), GOP, bitrate CBR/VBR, **UCode (`0`/`1`/`2`) → `SmartCodec`** |
| **Hardware Identity** | `DeviceIdentity` | `GET /System/DeviceBasicInfo` | Serial number, model, firmware, hardware version, MAC |
| **Snapshot** | `Camera.Snapshot` | `GET /Channels/<id>/Media/Video/Streams/<0\|1>/Snapshot` | Verifies JPEG SOI (`0xFF 0xD8`); automatic `0 → 1` stream fallback on 404; handles raw JPEG and JSON base64 payloads |
| **Channel Name & OSD** | `Camera` (`ChannelInfo`, `SetChannelName`, `SetOSDLines`), `OSDConfigManager` | `GET/PUT /Channels/<id>/Media/OSD` | `0..10000` normalized coordinates mapped bidirectionally to canonical `704×576`; up to 4 custom OSD lines with `{name}` template expansion |
| **Audio** | `HikAudioManager` | `GET/PUT /Channels/<id>/Media/Audio/{Streams/0,Input,Output}` | `G.711U`, `G.711A`, `AAC`; Mic/LineIn selection; input/output gains `0..100`; noise suppression |
| **Image / ISP** | `PictureSettings` | `GET/PUT /Channels/<id>/Media/Video/Image/{Enhance,Exposure,WhiteBalance,IRCut,Rotation,WDR}` | Full color, 2D/3D DNR, defog, exposure/anti-flicker/BLC/HLC, WB, IR-Cut/SmartIR, flip/mirror/rotation, WDR; graceful per-sub-endpoint fallback |
| **Privacy Mask** | `PrivacyMaskManager` | `GET/PUT /Channels/<id>/Media/PrivacyMask` | Up to 4 rectangular zones converted between `0..10000` and `704×576` with strict bounds validation |
| **Motion Detection** | `MotionManager` | `GET/PUT /Channels/<id>/Event/MotionDetection` | Canonical `18×22` grid (auto-scaled if device grid differs), sensitivity `1..100 ↔ 0..5`, 24×7 plan, alarm linkages |
| **Smart Motion (UMD / SMD)** | `SMDManager` | `GET/PUT /Channels/<id>/Smart/UltraMotionDetection` | Human & motor/non-motor vehicle filters, `Low`/`Middle`/`High` sensitivity; reports `supported: false` cleanly if hardware returns 404 |
| **System Exceptions** | `ExceptionManager` | `GET/PUT /System/Event/Exception` | Maps `DiskFull`, `DiskError`, `NICBroken`, `IPConflict`, `IllegalAccess` to canonical exception keys |
| **Active Deterrence** | `DeterrenceManager` | `GET/PUT /Channels/<id>/Alarm/{WhiteLight,SoundLightAlarm,AlarmOutput}` | Controls Tri-Guard white light & siren; returns **`501 Not Implemented` (`ErrUnsupported`)** on non-Tri-Guard devices |
| **Network & Wi-Fi** | `NetworkSettings`, `WiFiDisabler` | `GET/PUT /Network/Interfaces`, `GET/PUT /Network/WiFi`, `GET /Network/WiFi/APList` | Strict IPv4 validation before PUT; full Wi-Fi status, connect, disable, and AP scan; returns `ErrUnsupported` on wired-only models |
| **Advanced Network (Ports / UPnP / MTU)** | `NetworkAdvancedManager` | `GET/PUT /Network/Ports`, `GET/PUT /Network/UPnP`, `GET/PUT /Network/Interfaces` | HTTP/HTTPS/RTSP/Server ports, UPnP port mapping status, NIC MTU; sets `rebootRecommended: true` whenever any service port changes |
| **EZCloud P2P** | `EzvizCloudManager` | `GET/PUT /Network/EZCloud` | Reports `cloudType: "ezcloud"`, online/bind state, `hasVerifCode`; **NEVER echoes raw bind/register codes on GET** |
| **Security Hardening** | `SecurityManager` | `GET/PUT /System/Security/IPFilter`, `/System/Security/AccessControl` (fallback `/LoginLock`) | IP allow/deny filter, login failure lockout, Telnet/SSH/ONVIF toggles, Web/RTSP auth modes, stream encryption |
| **Time, NTP, Timezone & DST** | `DeviceTimeConfig`, `ZoneDSTManager` | `GET/PUT /System/Time`, `/System/Time/NTP`, `/System/Time/DST` | Manual/NTP clock sync, UTC offset, DST enable/bias/transition points |
| **Reboot & Auto-Maintain** | `Rebooter`, `AutoRebootConfig` | `PUT /System/Reboot`, `GET/PUT /System/AutoMaintain` | Immediate remote reboot and scheduled daily/weekly auto-reboot (`HH:MM`) |
| **Storage, Format & Work Mode** | `StorageManager`, `StorageWorkModeManager`, `RecordScheduleManager.SetStorageProperty` | `GET/PUT /Storage/Containers/DetailInfos`, `PUT /Storage/Containers/<id>/Format` | HDD & SD card capacity/status, overwrite toggle, `ReadWrite`/`ReadOnly`/`Redundant` modes, disk format |
| **HDD S.M.A.R.T. Health** | `HDDHealthDevice` | `GET /Storage/SMART` | Temperature (`<55°C` healthy, `55–59°C` warning, `>=60°C` critical), power-on hours, reallocated/pending/uncorrectable/CRC counters, raw ATA attributes |
| **Record Schedule & VOD Replay** | `RecordScheduleManager`, `Recorder` | `GET/PUT /Channels/<id>/Record/Schedule` (fallback `/Storage/Schedule/Record`), `POST /Channels/<id>/Record/Query`, RTSP `:554` | Weekly 7-day schedule (`continuous`/`event`/`off`/`custom`), recording index query, zero-CPU parallel MP4 & native MKV export |
| **NVR Channel Roster & CRUD** | `RemoteDeviceLister`, `NVRChannelManager` | `GET/POST/PUT/DELETE /Channels/System/ChannelDetailInfos`, `POST /Channels/System/SearchDevices` | Live channel roster (**ZERO passwords exposed**), LAN camera search, add/update/delete IP channel slots |
| **PTZ, Presets & AutoTracking** | `PTZControl`, `PTZPresetManager`, `ImouPTZExtrasManager` | `PUT /Channels/<id>/PTZ/PTZCtrl`, `GET/PUT/DELETE .../PTZ/Presets`, `GET/PUT .../PTZ/AutoTracking` | Pan/tilt/diagonal/zoom/focus/iris (speed `1..8` mapped to LAPI `1..9`), presets `1..255`, PTZ AutoTracking (`LensMask` returns `ErrUnsupported`) |
| **Users, Sessions & Password** | `Camera.ChangePassword`, `UsersSessionsManager` | `GET/POST/PUT/DELETE /System/Security/Users` (+ `/<id>`) | Account list (**ZERO password hashes**), create/delete users, password rotation; `KickSession` returns honest `ErrUnsupported` (`501`) |
| **Audit Logs** | `DeviceLogReader` | `POST /System/Log/Query` | Paginated device system/operation audit logs (up to 500 entries per query) |
| **Capabilities & Telemetry** | `CapabilitiesManager`, `SystemTelemetryDevice` | `GET /System/Capabilities`, `GET /System/DiagnoseInfo` (fallback `/System/Status`) | `vendor: "uniview"`, resolutions/codecs, live CPU%, RAM total/free/used, uptime seconds |
| **Config Backup & Safe Reset** | `ConfigBackupRestoreManager` | `GET /System/Config/Export`, `PUT /System/FactoryDefault` | Export returns `sizeBytes` + `sha256` + section names ONLY (zero raw backup dump); Safe Restore sends **`{"Mode": 1}` ONLY** |

---

## 3. Security & Safety Invariants

1. **Network-Preserving Factory Restore Only (`Mode: 1`)**:
   - `Client.FactoryDefaultSafe` and `univiewCamera.RestoreConfigSafe` strictly emit `PUT /LAPI/V1.0/System/FactoryDefault` with `{"Mode": 1}` (soft reset preserving IP/network configuration and user accounts). Hard wipe (`Mode: 0`) is never sent.
2. **Zero Credential Leakage on Read Surfaces**:
   - `GetEZCloud` / `GetEzvizCloud` converts any device-reported `RegisterCode` / `BindCode` / `VerificationCode` into a boolean `HasVerifCode` flag and discards the plaintext code.
   - `GetUsers` / `GetUsersAndSessions` omits all password and hash fields.
   - `GetChannelDetailInfos` / `GetNVRChannelsLive` omits all remote IPC passwords.
   - `ExportConfigBackup` hashes the exported payload in memory (`SHA-256`) and returns metadata only (`SizeBytes`, `SHA256`, `Sections`, `ExportedAt`).
3. **Anti-Lockout Authentication Discipline**:
   - `digestTransport` performs at most one authenticated retry on stale nonce (`stale=true`), immediately halts on invalid credentials (`nc == 1` + `stale=false`), and explicitly classifies lockout responses (`SubResponseCode` `1011`/`1012` or `"locked"`) as `ErrAccountLocked`.
4. **Strict Input Validation**:
   - Static IP, subnet mask, gateway, DNS servers, and NVR channel IPs are strictly validated as dotted-decimal IPv4 before any network write.
   - Service ports (`1..65535`), MTU (`576..9000`), PTZ presets (`1..255`), audio volumes (`0..100`), motion sensitivity (`0..5`), and privacy mask bounds (`704×576`) are validated upfront, returning `camera.ErrInvalidParam` (HTTP `400`).

---

## 4. Integration Wiring Reference

For `internal/camera` and fleet integration:

- **Constructor**: `openUniview(ctx context.Context, d config.Device, timeout time.Duration) (Camera, error)` in `internal/camera/uniview.go` handles default port resolution (`80`), custom `RTSPPort`, NVR hint (`IsNVR || NVRChannel > 0`), and outbound proxy routing via `proxy.NewRouterDialer`.
- **Discovery & Importer Helpers** (in `internal/uniview/discovery.go`):
  - `ProbeLAPIHTTP(ctx, host, port, timeout, dialFns...)` for HTTP/HTTPS port-80/443 enrichment.
  - `IsUniviewRTSPPath(s)` and `ParseChannelFromRTSP(rawURL, path)` for Shinobi/inventory import.
  - `BuildRTSPLivePath(isNVR, channel1Based, stream)` and `BuildRTSPPlaybackURL(host, rtspPort, user, secret, lapiCh, start, end)` for Shinobi sync and NVR bridge replay.
