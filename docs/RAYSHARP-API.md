# Raysharp / Advantech / Lorex / Swann (`vendor: "raysharp"`, HTTP JSON API V1.0) — Pure-Go Configuration & NVR API Reference

Complete developer, AI-agent (MCP), and field-operator reference for the **pure-Go (`CGO_ENABLED=0`) Raysharp HTTP JSON API V1.0 / V1.026** NVR and AI IP camera suite in `kspcam`.

All **37 `internal/camera` interfaces** (Core 14 + 12 shared iVMS + 10 SmartPSS/NVR + `NVRHealthConfig`) operate natively over HTTP `:80`/`:443` + RTSP `:554` using only the Go `1.25+` standard library (`crypto/pbkdf2`, `crypto/ecdh`, `crypto/hkdf`, `crypto/aes`, `crypto/cipher`, `crypto/sha256`), with **zero cgo**, **zero third-party crypto/SDK dependencies**, and **zero browser plugins**.

For wire-level authentication (HTTP Digest + `session_80` Cookie + `X-csrftoken`), `TransKey` cryptography (`PBKDF2-HMAC-SHA256` + `X25519` + `HKDF-SHA256` + `AES-256-GCM` in `ct || iv || tag` order), error-code translation, IPC keep-alive 404 recovery, and AI NPU mutual-ability matrices, see [PROTOCOL-RAYSHARP.md](PROTOCOL-RAYSHARP.md). For sibling multi-vendor REST/MCP suites sharing the same unified endpoints, see [SMARTPSS-DVRIP-API.md](SMARTPSS-DVRIP-API.md), [EZVIZ-IVMS-CONFIG-API.md](EZVIZ-IVMS-CONFIG-API.md), [TVT-NVMS-API.md](TVT-NVMS-API.md), [XMEYE-CONFIG-API.md](XMEYE-CONFIG-API.md), and [SEETONG-CONFIG-API.md](SEETONG-CONFIG-API.md).

---

## 1. Architecture & Verified Hardware Baseline

`internal/raysharp.Client` manages an authenticated HTTP JSON API V1.0 session (`POST /API/<Path>` with `{"version":"1.0","data":{...}}`), automatically handling:

- **3-Factor Session Lifecycle**: Lazy 2-step HTTP Digest (`MD5` or `SHA-256`) login on `/API/Web/Login` capturing `Set-Cookie` (`session_80`) + `X-csrftoken`, automatic single re-login on session expiry (`401`, `one_IE`, `no_login`, `expired`, `session_invalid`, `no_heartbeat`, `forced_offline`, `logout`), and clean `/API/Web/Logout` on `Close()`.
- **Pure-Go `TransKey` Secondary Auth & Encryption**: Fetches ephemeral `base_salt` and `base_x_public` from `POST /API/Maintenance/TransKey/Get` to authenticate privileged writes (`Disk/Format`, `Login/Password/Set`, `SystemConfig/User/Set`, `ParamManagement/Get`, `Maintenance/Reset/Set`) with graceful legacy fallback when `TransKey/Get` returns `404`.
- **IPC Keep-Alive 404/EOF Guard**: Immediately purges idle pooled sockets after any non-`2xx` response and retries idempotent read endpoints (`/Get`, `/Range`, `/Search`, `/Check`, `/Progress`) once on unexpected `io.EOF` / `io.ErrUnexpectedEOF` (resolving VC31 IPC abrupt connection resets after `404 not_found`).
- **256-Channel NVR Scale Safety**: Never requests `SystemConfig/User/Range` (`4.67 MB` on 256-ch NVRs); reads `SystemConfig/User/Get` (`77 KB`) and queries `GetPermission` only for enabled user slots.

### 1.1 Field-Verified Hardware Baseline

| Attribute | 256-Channel AI NVR (`N10256N`) | 3K AI IP Camera (`6M019A`) |
|---|---|---|
| **Vendor / ODM** | Raysharp Technology (Advantech / Lorex / Swann / Vantech ODM) | Raysharp Technology |
| **Model / Hardware** | `N10256N` (`N10256-16HDD`) / `2M023` | `IP Camera` / `6M019A` |
| **Firmware / HTTP API** | `VC1.3.0-260212` / `V1.026` | `VC31.35.1.3.6-260302` / `V1.0` |
| **OUI MAC Prefix** | `38:24:F1` (dual NIC: `lan1` + `lan2`) | `38:24:F1` (`wan`) |
| **Open TCP Ports** | `80`, `443`, `554`, `19102` (Private), `65001..65012` (Virtual Host) | `80`, `443`, `554` |
| **Channels & Media** | Up to 256 IP channels (`CH1..CH256`); H.265/H.264/H.265+; G.711A/U | 1 channel (`CH1`), 3K `2880×1620@25fps`, 13 AI abilities, Floodlight, RedBlueLight, Siren, PrivacyProtection |
| **RTSP Live Path** | `/rtsp/streaming?channel=<1..256>&subtype=<0\|1\|2>` | `/rtsp/streaming?channel=1&subtype=<0\|1\|2>` |
| **Config Backup Size** | `~120 KB` Base64 `.bin` via `ParamManagement/Get` | `~19.9 KB` Base64 `.bin` via `ParamManagement/Get` |

---

## 2. Complete 37-Interface Capability Matrix (NVR vs IPC)

### 2.1 Core 14 + `NVRHealthConfig` Endpoints

| # | Interface | REST Route(s) | Raysharp Wire Backing | NVR (`N10256N`) | IPC (`6M019A`) |
|---:|---|---|---|---|---|
| 1 | `Camera` | `POST /api/probe`, `POST /api/apply`, `GET /api/snapshot`, `GET /api/channel-info`, `POST /api/channel-name`, `POST /api/password` | `StreamConfig/{Main,Sub,Mobile}Stream/{Get,Set}`, `ChannelConfig/OSD/{Get,Set}`, `Snapshot/Get`, `Login/Password/Set` (+ `TransKey` X25519/AES-256-GCM) | Full R/W | Full R/W |
| 2 | `FPSSettings` | `GET /api/fps-capability` | `StreamConfig/{Main,Sub}Stream/Range` (`streaminfo[].fps.ranges`) | Full Read | Full Read |
| 3 | `DeviceIdentity` | `POST /api/probe` (serial persistence) | `SystemInfo/Base/Get` (`p2p_id` → `mac_address` → `device_id`) | Full Read | Full Read |
| 4 | `PictureSettings` | `GET/POST /api/picture` | `ChannelConfig/Color/{Get,Set}` + `ChannelConfig/ImageControl/{Range,Get,Set}` | Full R/W | Full R/W |
| 5 | `NetworkSettings` | `GET/POST /api/network`, `GET/POST /api/wifi`, `GET /api/wifi/scan` | `NetworkConfig/NetBase/{Get,Set}` (dual-NIC `lan1`/`lan2` or `wan`, leading-zero IPv4 normalization); Wi-Fi SET returns honest `501 ErrUnsupported` | Full R/W (Wired) | Full R/W (Wired) |
| 6 | `Rebooter` | `POST /api/reboot` | `Maintenance/DeviceReboot/Set` | Supported | Supported |
| 7 | `AutoRebootConfig` | `GET/POST /api/autoreboot` | `Maintenance/AutoReboot/{Get,Set}` | Full R/W | Full R/W |
| 8 | `DeviceTimeConfig` | `GET/POST /api/device-time` | `SystemConfig/DateTime/{Get,Set}` + `SystemConfig/NTP/{Get,Set}` | Full R/W | Full R/W |
| 9 | `PTZControl` | `POST /api/ptz` | `PreviewChannel/PTZ/Control` (`Ptz_Cmd_Up..RightDown`, `ZoomMinus`/`Add`, `FocusMinus`/`Add`, `IrisMinus`/`Add`, `CallPreset`/`AddPreset`/`ClearPreset` `1..255`) | Full R/W | Full R/W |
| 10 | `StorageManager` | `GET/POST /api/storage` | `StorageConfig/Disk/Get` (`id`, `total_size`, `free_size`, `disk_type`, `device_type`, `model`, `serial_no`) + `StorageConfig/Disk/Format` (`hdd_id`, `AllHddData`, `SecondaryAuth`) | Full R/W | Full R/W (SD) |
| 11 | `RemoteDeviceLister` | `GET /api/nvr/channels` | `ChannelConfig/IPChannel/Get` | Full Read | `501 ErrUnsupported` |
| 12 | `Recorder` | `GET /api/recordings`, `GET /api/playback` | `Playback/SearchRecord/Search` + RTSP `:554` copy | Full Read | Full Read |
| 13 | `AIConfig` | `GET/POST /api/ai/*` | `Event/ChnSmart/Get`, `Event/SettingConfig/{Range,Get,Set}`, `Event/AlarmLinkage/{Get,Set}`, `AlarmConfig/EventPush/Set` / `Event/Notification/Set` | Full R/W | Full R/W |
| 14 | `RawRPC` | `POST /api/raysharp/raw` | Direct pass-through to all 300+ `/API/<Path>` routes | Full R/W | Full R/W |
| 15 | `NVRHealthConfig` | NVR Health Watchdog | `SystemInfo/Record/Get` + `RecordConfig/{Get,Set}` + `Schedules/Record/{Get,Set}`; `GetUptime` returns honest `ErrUnsupported` | Full R/W | Supported (1-ch) |

### 2.2 All 12 Shared iVMS Configuration Interfaces (`internal/camera/raysharp_ivms.go`)

| # | Interface | REST Route(s) | Auth | Raysharp Wire Backing | NVR | IPC |
|---:|---|---|---|---|---|---|
| 1 | `RecordScheduleManager` | `GET/POST /api/record-schedule`, `POST /api/storage/property` | Viewer (GET) / Admin (POST) | `RecordConfig/{Get,Set}`, `Schedules/Record/{Get,Set}`, `StorageConfig/Disk/{Get,Control,Set}` (`over_write`, `disk_type`), `SystemInfo/Record/Get` | `200 OK` | `200 OK` |
| 2 | `StorageWorkModeManager` | `POST /api/storage/mode` | Admin | `StorageConfig/Disk/Control` (`editHDD`, `Info:{id, disk_type}`) → `Disk/Set` fallback (`ReadAndWriteDisk`, `ReadOnlyDisk`, `RedundantDisk`) | `200 OK` | `200 OK` |
| 3 | `HikAudioManager` | `GET/POST /api/audio` | Viewer (GET) / Admin (POST) | `DeviceConfig/Audio/{Range,Get,Set}` (`G711A\|G711U`, volumes `0..10` ↔ `0..100`, `Mic By Camera\|Line In`) + `StreamConfig/{Main,Sub}Stream` `audio` + `AlarmConfig/Siren/{Get,Set}` | `200 OK` | `200 OK` |
| 4 | `OSDConfigManager` | `GET/POST /api/osd-config` | Viewer (GET) / Admin (POST) | `ChannelConfig/OSD/{Get,Set}` (`name`, `datetime`, `alarm` in native `704×576`; `logoOverlay.supported: false`) | `200 OK` | `200 OK` |
| 5 | `PrivacyMaskManager` | `GET/POST /api/privacy-mask` | Viewer (GET) / Admin (POST) | `ChannelConfig/VideoCover/{Range,Get,Set}` (`privacy_zone_enable`, `zone_info[]` in native `704×576`; up to 4–6 zones) | `200 OK` | `200 OK` |
| 6 | `MotionManager` | `GET/POST /api/motion` | Viewer (GET) / Admin (POST) | `Event/SettingConfig/{Range,Get,Set}` (`MotionDetection`: `switch`, `sensitivity 1..8 ↔ 0..5`, `30×44 ↔ 18×22` lossless grid) + `Event/AlarmLinkage/{Get,Set}` + `Event/Plan/{Get,Set}` | `200 OK` | `200 OK` |
| 7 | `ExceptionManager` | `GET/POST /api/exceptions` | Viewer (GET) / Admin (POST) | `AlarmConfig/Exception/{Get,Set}` (`disk_error`→`diskError`, `no_space_on_disk`→`diskFull`, `video_loss`→`videoLoss`, `fan_abnormal`→`fanAbnormal`) | `200 OK` | `501 ErrUnsupported` (`404`) |
| 8 | `EzvizCloudManager` | `GET/POST /api/ezviz-cloud`, `/api/cloud-p2p` | Viewer (GET) / Admin (POST) | `NetworkConfig/NetBase/{Get,Set}` (`p2p_switch`) + `SystemInfo/Base/Get` (`p2p_id`, `network_state`); `cloudType: "raysharp_p2p"`; never leaks `qrcode_str` | `200 OK` | `200 OK` |
| 9 | `NetworkAdvancedManager` | `GET/POST /api/network-advanced` | Viewer (GET) / Admin (POST) | `NetworkConfig/NetBase/{Get,Set}` (`port[]`, `extern_ip`, UPnP mappings) + `NetworkConfig/https/{Get,Set}` + `NetworkConfig/Rtsp/{Get,Set}` | `200 OK` | `200 OK` |
| 10 | `SecurityManager` | `GET/POST /api/security` | Viewer (GET) / Admin (POST) | `SystemConfig/General/{Get,Set}`, `StorageConfig/Disk/Get`, `NetworkConfig/NetBase/{Get,Set}` (`video_encrypt_transfer`), `NetworkConfig/IPFilter/{Get,Set}`, `NetworkConfig/Onvif/{Get,Set}` (NVR), `NetworkConfig/Rtsp/{Get,Set}` (IPC) | `200 OK` | `200 OK` (no ONVIF) |
| 11 | `ZoneDSTManager` | `GET/POST /api/device-time` | Admin | `SystemConfig/DateTime/{Get,Set}` (`time_zone: "GMT-12:00".."GMT+13:00"`) + `SystemConfig/DST/{Get,Set}` (`dst_enable`, `time_offset`, `Week\|Date`) | `200 OK` | `200 OK` |
| 12 | `CapabilitiesManager` | `GET /api/capabilities` | Viewer / Admin | Synthesized from `Login/DeviceInfo/Get`, `Login/ChannelInfo/Get`, `StreamConfig/MainStream/Range`, `DeviceConfig/Audio/Range`, `ChannelConfig/ImageControl/Range`, `Login/DevicePage/Get` | `200 OK` | `200 OK` |

### 2.3 All 10 SmartPSS / NVR Superpower Interfaces (`internal/camera/raysharp_smartpss.go`)

| # | Interface | REST Route(s) | Auth | Raysharp Wire Backing | NVR | IPC |
|---:|---|---|---|---|---|---|
| 1 | `PTZPresetManager` | `GET /api/ptz/presets` | Viewer / Admin | `PreviewChannel/PTZ/Get` (`preset_point_obj[]` or legacy `preset_point[]`) | `200 OK` | `200 OK` |
| 2 | `HDDHealthDevice` | `GET /api/storage/smart` | Viewer / Admin | Honest health from `StorageConfig/Disk/Get` (`model`, `serial_no`, `firmware`, `device_type`→`isSD`, `total_size`/`free_size`, `status`→`healthy\|warning\|critical`; `smartSupported: false`, `attributes: []`) | `200 OK` | `200 OK` |
| 3 | `SystemTelemetryDevice` | `GET /api/system/telemetry` | Viewer / Admin | Honest identity from `SystemInfo/Base/Get` + `SystemInfo/Network/Get`; `cpuUsagePercent: 0`, `memory*: 0`, `uptimeSeconds: 0` | `200 OK` | `200 OK` |
| 4 | `SMDManager` | `GET/POST /api/smd` | Admin | Dual-path: primary `Event/SettingConfig` (`MotionDetection` `smart_motion_detection` + `target_type`), fallback `Event/SettingConfig` (`HumanVehicle` `switch` + `detection_type`) | `200 OK` | `200 OK` |
| 5 | `DeterrenceManager` | `GET/POST /api/deterrence` | Admin | `PreviewChannel/Floodlight2AudioAlarm/{Get,Set}` (`operation_type: "Floodlight"\|"AudioAlarm"\|"RedBlueLight"`) + `Login/ChannelInfo/Get` + `AlarmConfig/{Deterrence,Siren}/Get` | `200 OK` | `200 OK` |
| 6 | `ImouPTZExtrasManager` | `GET/POST /api/ptz/imou-extras` | Admin | **LensMask**: `PreviewChannel/ControlBtn/{Get,Set}` (`operation_type: "privacy_protection"`). **SmartTrack**: `PreviewChannel/PTZ/Range` (`Ptz_QuickUse_AutoHumanTrace`) + `AI/Setup/Tracking/{Get,Set}` (honest `supportedSmartTrack: false` when absent) | `200 OK` | `200 OK` (`LensMask` live) |
| 7 | `NVRChannelManager` | `GET /api/nvr/channels/live`, `POST /api/nvr/channels/discover`, `POST /api/nvr/channels/manage` | Viewer (GET) / Admin (POST) | `ChannelConfig/IPChannel/{Get,Set}` (`AddOrEditChannel` / `remove_ipc`) + `SystemInfo/Channel/Get` + `Login/ChannelInfo/Get` + `ChannelConfig/RemoteDev/Search` | `200 OK` | `501 ErrUnsupported` (`404`) |
| 8 | `DeviceLogReader` | `GET /api/device-logs` | Admin | `Maintenance/Log/Range` (date format) + `Maintenance/Log/Search` (`data.log[]`, sensitive detail values redacted) | `200 OK` | `200 OK` |
| 9 | `UsersSessionsManager` | `GET /api/users-sessions`, `POST /api/users-sessions/user`, `POST /api/users-sessions/kick` | Admin | `SystemConfig/User/Get` + `GetPermission` (ZERO passwords, NEVER `User/Range`); `SavePassword` (`TransKey`) + `SavePermission` on free `USERx` slot; `ADMIN` delete blocked (`400`); `KickSession` → `501 ErrUnsupported` | `200 OK` | `200 OK` |
| 10 | `ConfigBackupRestoreManager` | `POST /api/config/backup`, `POST /api/config/restore-safe` | Admin | `SecondaryAuth` + `Maintenance/ParamManagement/Get` (`SizeBytes` + `SHA256` only, zero raw `.bin` exposure); `SecondaryAuth` + `Maintenance/Reset/Set` (`factory_type: "restore_defaults"`, preserves `["Network","Users"]`) | `200 OK` | `200 OK` |

---

## 3. HTTP Status Codes, RBAC & Security Invariants

### 3.1 Consistent Error Translation (`writeIVMSCameraErr`)

- `200 OK`: Success (mutating endpoints return post-write read-back verification).
- `400 Bad Request` (`camera.ErrInvalidParam`): Out-of-range parameters, invalid IPv4/port/grid/zone bounds, unknown PTZ code, attempting to delete `ADMIN`, or Raysharp `param_error` / `illegal_param` / `time_error` / `invalid_region_error`.
- `401 Unauthorized`: Missing or expired `kspcam_session` cookie.
- `403 Forbidden` (`camera.ErrAuthorityDenied`): Viewer calling an Admin route, or device returning `no_permission` / `overreach` / `black_ip` / `current_pwd_error` / `user_auth_failed` / `verify_failed`.
- `501 Not Implemented` (`camera.ErrUnsupported`): Feature genuinely absent on firmware or device class (e.g., `GET /api/exceptions` or `GET /api/nvr/channels/live` on a standalone IPC, `POST /api/users-sessions/kick`, `SetWiFiConfig` on wired models, or enabling `SmartTrack` when `AutoHumanTrace` is absent).
- `502 Bad Gateway`: Unreachable device, Digest login failure (`raysharp.ErrAuthFailed`), or network timeout.

### 3.2 Mandatory Security & Safety Invariants

1. **Zero Secret Leakage on Reads**:
   - `GET /api/users-sessions` never decodes or emits password fields or hashes (`rawUserSlot` omits all credential keys).
   - `GET /api/nvr/channels/live` never emits stored remote IPC credentials (`Password` is `json:"-"`).
   - `GET /api/ezviz-cloud` / `GET /api/cloud-p2p` intentionally discards `qrcode_str` and exposes only `enabled`, `online`, `domain` (`p2p_id`), and `cloudType: "raysharp_p2p"`.
   - `GET /api/device-logs` redacts any log `content` containing `password=`/`passwd=`/`secret=`/`cipher=`.
   - `POST /api/config/backup` decodes `data.param` in memory, hashes with SHA-256, zeroes the byte slice immediately, and returns only metadata (`format`, `fileName`, `sizeBytes`, `sha256`, `sections`, `exportedAt`).
2. **Non-Destructive Factory Reset (`restore_defaults`)**:
   - `POST /api/config/restore-safe` requires `"confirm": "RESTORE_EXCEPT_NETWORK"` and **always** sends `"factory_type": "restore_defaults"` with PBKDF2 `base_secondary_authentication`, preserving both Network settings and the Admin password (`preservedTables: ["Network", "Users"]`). Full factory wipe is never sent.
3. **Reserved Admin Account Protection**:
   - `POST /api/users-sessions/user` strictly refuses `action: "delete"` (or overwriting via `action: "create"`) targeting `ADMIN` / `admin` (`HTTP 400 ErrInvalidParam`).
4. **Encrypted Credential Transport**:
   - `POST /api/password` and `POST /api/users-sessions/user` (`create`) use pure-Go `TransKey` (`PBKDF2-HMAC-SHA256` + `X25519` + `HKDF-SHA256` + `AES-256-GCM`) whenever `/API/Maintenance/TransKey/Get` is supported.

---

## 4. Sanitized REST Payload Examples

### 4.1 Recording Schedule (`GET /api/record-schedule?id=nvr-rs-01&channel=0`)

```json
{
  "enabled": true,
  "mode": "continuous",
  "audioRec": true,
  "redundancyRec": false,
  "preRecord": 1,
  "recordDelay": 0,
  "streamType": 0,
  "recycleRecord": true,
  "deviceName": "N10256N",
  "quota": { "supported": false, "picRatio": 0, "recRatio": 0 },
  "workState": {
    "recording": true,
    "signalOk": true,
    "bitrateKbps": 3072,
    "clientLinks": 0,
    "diskStatus": 0,
    "diskVolumeMB": 3815447,
    "diskFreeMB": 2000000
  },
  "days": [
    { "day": 0, "allDay": true, "recordType": 0, "segments": [{ "startH": 0, "startM": 0, "stopH": 24, "stopM": 0, "recordType": 0 }] }
  ]
}
```

### 4.2 Active Deterrence (`POST /api/deterrence`)

```json
// Request
{ "id": "ipc-rs-3k", "channel": 0, "target": "white_light", "enable": true }

// Response (200 OK)
{
  "supported": true,
  "supportedLight": true,
  "supportedSpeaker": true,
  "lightOn": true,
  "speakerOn": false
}
```

### 4.3 Privacy Protection LensMask (`POST /api/ptz/imou-extras`)

```json
// Request
{ "id": "ipc-rs-3k", "channel": 0, "lensMask": true }

// Response (200 OK)
{
  "supportedSmartTrack": false,
  "supportedLensMask": true,
  "smartTrack": false,
  "lensMask": true
}
```

### 4.4 Config Backup Export (`POST /api/config/backup`)

```json
// Request
{ "id": "nvr-rs-01" }

// Response (200 OK — zero raw bytes exposed)
{
  "format": "raysharp-bin",
  "fileName": "raysharp-config-backup.bin",
  "sizeBytes": 120192,
  "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "sections": ["raysharp-param-binary"],
  "exportedAt": "2026-12-07T08:45:00Z"
}
```

### 4.5 Safe Selective Restore (`POST /api/config/restore-safe`)

```json
// Request
{ "id": "nvr-rs-01", "confirm": "RESTORE_EXCEPT_NETWORK" }

// Response (200 OK)
{
  "ok": true,
  "preservedTables": ["Network", "Users"]
}
```
