# TP-Link VIGI & Tapo (`vendor: "tplink"`, Dual-Plane `stok` JSON-RPC + ONVIF Fallback) — Pure-Go API Reference

Complete developer, AI-agent, and operator reference for the **100% pure-Go (`CGO_ENABLED=0`) TP-Link VIGI & Tapo** camera and NVR driver (`internal/tplink` + `internal/camera/tplink*.go`).

All capabilities run natively over HTTPS `:443` / HTTP `:80` (`stok` JSON-RPC with Generation v3 SHA-256 + AES-128-CBC `securePassthrough` and Legacy MD5 fallback), ONVIF Profile S/T/G (`:2020` / `:80`), UDP `20002` LAN discovery, and RTSP `:554` — with **zero cgo**, **zero external dependencies added to `go.mod`**, and **zero vendor C SDKs**.

For wire-level cryptography (`digest_passwd`, `lsk`/`ivb`, PKCS#7, `Tapo_tag`, `Seq`), UDP `20002` framing/CRC32, and error-code mappings, see [PROTOCOL-TPLINK.md](PROTOCOL-TPLINK.md).

---

## 1. Dual-Plane Architecture & Pluggable ONVIF Backend

`internal/tplink.Client` automatically negotiates the highest-capability control plane supported by the device and account:

- **Plane 1 — Native `stok` JSON-RPC (`PlaneStok`, HTTPS `:443` / HTTP `:80`)**:
  - Automatically negotiates **Generation v3** (`encrypt_type: "3"`, SHA-256 challenge + `lsk`/`ivb` + AES-128-CBC-PKCS7 `securePassthrough` + `Seq` & `Tapo_tag` headers) and transparently falls back to **Legacy MD5** (`hashed: true` + plaintext `/stok=<token>/ds`) on older Tapo/VIGI firmware.
  - Auto-refreshes expired `stok` tokens **once** on `-40401` / `-40413`.
  - Unlocks full Tapo features (`lens_mask` privacy shutter, `target_track` auto-tracking, `people_detection`/`vehicle_detection`/`pet_detection`, `msg_alarm` siren & spotlight, Wi-Fi station/scan/disable, TP-Link Cloud status) AND full VIGI IPC/NVR features (`chmng` multi-channel CRUD & LAN discovery, `harddisk_manage` + S.M.A.R.T., `record_plan`, `playback`, `syslog`, `auto_reboot`, `user_management`).
- **Plane 2 — Automatic ONVIF Fallback (`PlaneONVIF`, `:2020` / `:80`)**:
  - Triggered automatically when port `2020` is configured, when Plane 1 encounters TLS/HTTP `403`/`404` or unfamiliar cloud-locked `encrypt_type`, or when `-40401` occurs because a Tapo local **Camera Account** was supplied instead of the cloud password.
  - **Never triggered on account lockout** (`-40404` / `-40407` returns `ErrAccountLocked` immediately).
  - Backed by the clean `tplink.ONVIFBackend` interface and `tplink.RegisterONVIFBackendFactory(...)`: ships with a built-in pure-Go `WS-UsernameToken` SHA-1 SOAP fallback backend out of the box, and accepts any shared ONVIF client factory (e.g. `internal/onvif.Client`) with zero coupling.

---

## 2. Full 35-Interface Capability Matrix (`*tplinkCamera`)

`*tplinkCamera` satisfies all **35** `internal/camera` interfaces (12 core + 13 shared iVMS/SmartPSS incl. `WiFiDisabler` + 10 SmartPSS/NVR superpowers), verified by compile-time assertions in `internal/camera/tplink.go`, `tplink_ivms.go`, `tplink_smartpss.go`, and `tplink_test.go`.

| Interface / Capability | REST Surface | Plane 1: `stok` JSON-RPC | Plane 2: ONVIF Fallback (`:2020`/`:80`) |
|---|---|---|---|
| `Camera` (`Probe`, `Apply`, `Snapshot`, `ChannelInfo`, `SetChannelName`, `SetOSDLines`, `ChangePassword`) | `/api/probe`, `/api/apply`, `/api/snapshot`, `/api/channel-info`, `/api/channel-name`, `/api/password` | Full R/W (`video`, `osd`, `system.get_snapshot`, `user_management.change_admin_password`, RTSP snapshot fallback) | Full R/W (`GetProfiles`, `SetVideoEncoder`, `GetSnapshotUri`, `GetChannelOSD`/`SetChannelOSD`, `SetUsers`) |
| `FPSSettings` | `/api/fps-capability` | Real ceilings via `video_capability` | Real ceilings via `GetVideoEncoderOptions` |
| `DeviceIdentity` | Serial probe | `device_info.basic_info` (`serial_number` / `dev_id`) | `GetDeviceInformation` |
| `PictureSettings` | `/api/picture` | Full ISP R/W (`image.common` + `image.switch`: brightness, contrast, saturation, sharpness, hue, flip/mirror/rotate, WDR, HLC/BLC, day/night, SmartIR, WB, antiflicker, DNR, defog) | Supported R/W (`Imaging.GetImagingSettings` / `SetImagingSettings` / `GetOptions`) |
| `NetworkSettings` + `WiFiDisabler` | `/api/network`, `/api/wifi`, `/api/wifi/scan` | Full wired IPv4/DHCP (`network.wan`) + full Wi-Fi status/config/scan/disable (`wlan.sta_info`, `wlan.scan_ap_list`; **ZERO PSK leaked**) | Wired/interface R/W (`GetNetworkInterfaces`, `GetDNS`, `GetDefaultGateway`); Wi-Fi → `ErrUnsupported` |
| `NetworkAdvancedManager` | `/api/network-advanced` | Full HTTP/HTTPS/RTSP/ONVIF ports, UPnP mappings, MTU (`rebootRecommended: true` on port change) | HTTP/HTTPS/RTSP protocols + MTU (`authorityLimited: true`) |
| `DeviceTimeConfig` & `ZoneDSTManager` | `/api/device-time` | Full R/W (`system.clock_status`, `system.basic`, `system.dst`) | Full R/W (`GetSystemDateAndTime`/`SetSystemDateAndTime`, `GetNTP`/`SetNTP`, POSIX TZ) |
| `AutoRebootConfig` | `/api/autoreboot` | Full R/W (`auto_reboot.common`: `Everyday`/`Mon`..`Sun`, `HH:MM`) | `ErrAuthorityDenied` (HTTP `403`) |
| `Rebooter` | `/api/reboot` | `do system.reboot` | `SystemReboot` |
| `PTZControl` & `PTZPresetManager` | `/api/ptz`, `/api/ptz/presets` | Full R/W (`motor.move`/`lens_zoom`/`stop`; `preset.preset` parallel arrays & `preset_list`, `goto_preset`/`set_preset`/`remove_preset`) | Full R/W (`ContinuousMove`, `Stop`, `GetPresets`, `GotoPreset`, `SetPreset`, `RemovePreset`) |
| **`ImouPTZExtrasManager`** | `/api/ptz/imou-extras` | **Full Tapo & VIGI support**: `lens_mask.lens_mask_info` (privacy shutter) + `target_track.target_track_info` (auto-tracking) | `ErrUnsupported` (HTTP `501`) |
| `HikAudioManager` | `/api/audio` | Full R/W (`audio_config.microphone` + `speaker`: codec, mic/speaker volume, mute, noise cancelling, input type) | Codec read/write (`GetAudioEncoder`/`SetAudioEncoder`); volumes → `ErrAuthorityDenied` |
| `OSDConfigManager` | `/api/osd-config` | Full R/W (`osd`: `logo`, `date`, `week`, `font`, `label_info_1..3`; `0..10000` ↔ `704×576`) | Plain text & DateTime OSD if exposed by backend |
| `PrivacyMaskManager` | `/api/privacy-mask` | Full R/W (`cover`: up to 4 zones, `0..10000` ↔ `704×576`, strict bounds validation) | `ErrAuthorityDenied` |
| `MotionManager` | `/api/motion` | Full R/W (`motion_detection`: sensitivity `0..5` ↔ `0..100`, `18×22` grid ↔ `0..10000` regions, linkages) | `ErrAuthorityDenied` |
| `SMDManager` | `/api/smd` | Full R/W (`people_detection` → Human, `vehicle_detection` → Vehicle, `pet_detection` → Animal) | `ErrUnsupported` |
| `DeterrenceManager` | `/api/deterrence` | Full R/W (`msg_alarm.manual_msg_alarm` siren + `white_lamp_config`/`led` spotlight) | `ErrUnsupported` |
| `ExceptionManager` | `/api/exceptions` | Full R/W (`exception_detection`: `diskFull`, `diskError`, `nicBroken`, `ipConflict`, `illAccess`) | `ErrAuthorityDenied` |
| `EzvizCloudManager` | `/api/ezviz-cloud`, `/api/cloud-p2p` | Full R/W (`cloud_config`, `CloudType: "tplink-cloud"`, **ZERO cloud secrets returned**) | `ErrAuthorityDenied` |
| `SecurityManager` | `/api/security` | Full R/W (`security`: `login_lock`, `ip_filter`, `access_control`, ONVIF toggle, RTSP auth, loop overwrite) | Read-only partial (`authorityLimited: true`); write → `ErrAuthorityDenied` |
| `StorageManager` & `StorageWorkModeManager` | `/api/storage`, `/api/storage/mode` | Full R/W (`harddisk_manage`: microSD & SATA HDD info, explicit `format_hd`, `rw`/`ro`/`redundant`, loop toggle) | `ErrAuthorityDenied` |
| `HDDHealthDevice` | `/api/storage/smart` | Full Read (`harddisk_manage.hd_info` + `smart_info`; `<55°C` healthy / `55–59°C` warning / `>=60°C` critical) | `ErrAuthorityDenied` |
| `RecordScheduleManager` | `/api/record-schedule` | Full R/W (`record_plan.chn<N>_channel` 7-day schedules + `harddisk.loop` overwrite) | `ErrAuthorityDenied` |
| `Recorder` | `/api/recordings`, `/api/playback` | `playback.search_video_with_utc` + VIGI NVR RTSP replay (`/replay/<ch1>/1/avm`, zero-CPU MP4/MKV) | ONVIF Profile G `FindRecordings` if supported by backend |
| `RemoteDeviceLister` & `NVRChannelManager` | `/api/nvr/channels/live`, `/discover`, `/manage` | Full VIGI NVR `chmng` live roster (**ZERO passwords**), LAN `discover_device` (with IPv4 range filter), `add_channel`/`edit_channel`/`delete_channel` | Read-only multi-profile roster; discover/manage → `ErrAuthorityDenied` |
| `SystemTelemetryDevice` | `/api/system/telemetry` | `device_info` + `system.sys` (CPU%, RAM MB, uptime, firmware, serial) | `GetDeviceInformation` (`authorityLimited: true`) |
| `DeviceLogReader` | `/api/device-logs` | `syslog.get_log_list` (capped up to 500 entries) | `ErrAuthorityDenied` |
| `UsersSessionsManager` | `/api/users-sessions`, `/user`, `/kick` | `user_management` (`user_list` + `third_account`, create/delete; **ZERO password hashes**); `KickSession` → `ErrUnsupported` | `GetUsers`/`CreateUsers`/`DeleteUsers` (`authorityLimited: true`); `KickSession` → `ErrUnsupported` |
| `ConfigBackupRestoreManager` | `/api/config/backup`, `/restore-safe` | SHA-256 + `sizeBytes` + section list only (no raw bytes/secrets); `RestoreConfigSafe` executes soft network-preserving reset only | `ErrAuthorityDenied` |
| `CapabilitiesManager` | `/api/capabilities` | `Vendor: "tplink"`, aggregates `video_capability`, `lens_mask`, `target_track`, SMD, deterrence, SMART, `chmng` | Degraded (`GetServices`, `GetVideoEncoderOptions`, `GetImagingOptions`) |

---

## 3. Shared Integration & Wiring Guide (Wave 2 Entry Points)

`internal/tplink` and `internal/camera/tplink*.go` are completely self-contained and ready for one-line shared wiring:

1. **Vendor constant (`internal/config/config.go`)**:
   - Add `VendorTPLink Vendor = "tplink"` and `Defaults.TPLinkPort = 443`.
2. **Camera opener (`internal/camera/camera.go`)**:
   ```go
   case config.VendorTPLink:
       return openTPLink(ctx, d, timeout)
   ```
3. **Plugging in a shared ONVIF client (optional)**:
   ```go
   tplink.RegisterONVIFBackendFactory(func(cfg tplink.ONVIFBackendConfig) (tplink.ONVIFBackend, error) {
       // wrap shared ONVIF client implementing tplink.ONVIFBackend
   })
   ```
4. **LAN Discovery & Importer helpers (`internal/tplink/discovery.go`)**:
   - `tplink.DiscoverUDP20002(ctx, timeout)` — pure-Go UDP `20002` Tapo/VIGI broadcast discovery.
   - `tplink.ProbeStokHTTPS(ctx, host, port, timeout)` — unauthenticated HTTPS `:443` / HTTP `:80` `stok` probe.
   - `tplink.IsTPLinkRTSPPath(raw)` & `tplink.ParseChannelFromRTSP(rawURL, path)` — evaluate **after** vendor-specific paths (Dahua, Hikvision, Uniview, TVT, Raysharp, Xiongmai, Seetong) so generic `/stream1` / `/stream2` never shadow other vendors.
   - `tplink.BuildRTSPLivePath(isNVR, ch1, stream)` & `tplink.BuildRTSPPlaybackURL(...)` — standard Tapo/VIGI live & replay URL construction.

---

## 4. Security & Safety Invariants

- **Zero Credential Leakage**: Raw credentials, `stok` tokens, derived `lsk`/`ivb` AES keys, Wi-Fi PSKs, NVR channel passwords, and cloud secrets are never logged, never included in error messages (URLs are redacted to `/stok=***/ds`), and never serialized into GET JSON responses.
- **Key Zeroing**: `Client.Close()` and `reloginOnce()` wipe `lsk` and `ivb` slices in place with `ZeroBytes`.
- **Safe Reset Guard**: `RestoreConfigSafe` strictly issues soft, network-preserving reset (`soft_reset` with `preserve_network: true`) and returns `ErrUnsupported` if unsupported by firmware.
- **Explicit Format Guard**: `FormatStorage` requires an explicit non-empty disk identifier and never formats implicitly.
- **Lockout Respect**: `-40404` / `-40407` immediately returns `ErrAccountLocked` with zero retry loops and zero ONVIF fallback probes.
