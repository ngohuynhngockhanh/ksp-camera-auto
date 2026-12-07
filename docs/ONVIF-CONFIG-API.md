# Generic ONVIF Profile S / T / G (`vendor: "onvif"`) — Pure-Go Configuration & NVR API Reference

Complete developer, AI-agent (MCP), and operator reference for the **pure-Go (`CGO_ENABLED=0`) Generic ONVIF Profile S / T / G** camera and NVR driver (`internal/onvif` + `internal/camera/onvif*.go`) in `kspcam`.

All capabilities run natively over HTTP/HTTPS (default port **`80`**, auto-HTTPS on **`443`**, custom ONVIF ports such as **`2020`**, **`8080`**, **`8899`**) and RTSP (discovered dynamically via `GetStreamUri` / `GetReplayUri`, default **`554`**) with **zero cgo**, **zero third-party `go.mod` dependencies**, and **zero browser plugins**.

For wire-level SOAP 1.2 transport, unauthenticated clock-offset synchronization, WS-UsernameToken SHA-1 `PasswordDigest` + RFC 2617/7616 HTTP Digest (`MD5`/`SHA-256`) authentication, XAddr sanitization, and the 11 field-verified OEM quirks (Longse/HeroSpeed, Dahua/Imou, Hikvision, TVT), see [PROTOCOL-ONVIF.md](PROTOCOL-ONVIF.md).

---

## 1. Supported Capability Matrix (21 `internal/camera` Interfaces)

`*onvifCamera` implements **21** standard `internal/camera` interfaces with compile-time conformance assertions and honest capability gating (`HTTP 501 Not Implemented` / `camera.ErrUnsupported` or `HTTP 403 Forbidden` / `camera.ErrAuthorityDenied`) whenever a specific device omits an optional ONVIF service or restricts an account:

| # | `internal/camera` Interface | REST Route(s) | Underlying ONVIF Operations | Graceful Degradation & Behavior |
|---|---|---|---|---|
| 1 | **`Camera`** (`Probe`, `Apply`, `Snapshot`, `ChangePassword`, `ChannelInfo`, `SetChannelName`, `SetOSDLines`, `Close`) | `POST /api/probe`, `POST /api/apply`, `GET /api/snapshot`, `POST /api/password`, `GET /api/channel-info`, `POST /api/channel-name`, `POST /api/osd` | `DiscoverTopology` (Media2 → Media1), `SetVideoEncoderConfiguration`, `GetSnapshotUri` (Digest/Basic → RTSP 1-frame), `Device.SetUser`, `GetOSDs`/`SetOSD`/`CreateOSD` | SmartCodec step reports safe skip (not part of ONVIF spec); `SetChannelName`/`SetOSDLines` auto-creates `PlainText` OSDs when only `DateAndTime` exists. |
| 2 | **`FPSSettings`** | `GET /api/fps-capability` | Media2 `GetVideoEncoderConfigurationOptions` (`FrameRatesSupported` discrete list) → Media1 `FrameRateRange` | Returns `source: "capability"` with exact per-codec/resolution ceiling; safely falls back to `source: "fallback"` when firmware omits options. |
| 3 | **`DeviceIdentity`** | `GET /api/cameras`, inventory sync | `Device.GetDeviceInformation` (`SerialNumber`) | Falls back to primary NIC MAC address (`GetNetworkInterfaces`) if `SerialNumber` is blank. |
| 4 | **`PictureSettings`** | `GET/POST /api/picture`, `GET /api/picture-caps` | `Imaging.GetImagingSettings` / `SetImagingSettings` / `GetOptions` + `Media1.GetVideoSources` merge | **Auto-scales native ranges** (e.g. HeroSpeed `0..255` where `128` = midpoint) cleanly to canonical `0..100` sliders (`colorMax: 100`, `nativeColorMax` reported in caps). |
| 5 | **`NetworkSettings`** | `GET/POST /api/network`, `GET/POST /api/wifi`, `GET /api/wifi/scan` | `Device.GetNetworkInterfaces`/`SetNetworkInterfaces`, `GetDNS`/`SetDNS`, `GetNetworkDefaultGateway`/`SetNetworkDefaultGateway` | Strict IPv4 validation before any write (`400 Bad Request`). Wi-Fi methods cleanly return `501 Not Implemented` (`ErrUnsupported`). |
| 6 | **`Rebooter`** | `POST /api/reboot` | `Device.SystemReboot` | Returns `200 OK` on SOAP ack. |
| 7 | **`DeviceTimeConfig`** | `GET/POST /api/device-time` | `Device.GetSystemDateAndTime`/`SetSystemDateAndTime`, `GetNTP`/`SetNTP` | Reads NTP hostnames from both `<DNSname>` and `<IPv4Address>` regardless of `<Type>`. |
| 8 | **`PTZControl`** | `POST /api/ptz` | `PTZ.ContinuousMove`, `PTZ.Stop`, `GotoPreset`, `SetPreset`, `RemovePreset` | Gated on `HasService(NSPTZ)` (`501` on fixed cameras). Maps speeds `1..8` → `[-1.0, 1.0]`. Focus/Iris codes return `501` (`ErrUnsupported`). |
| 9 | **`PTZPresetManager`** | `GET /api/ptz/presets` | `PTZ.GetPresets` | Gated on `NSPTZ`. Automatically filters firmware placeholder slots (`Nousd0`..`Nousd127` with `x=-1, y=-1`). |
| 10 | **`Recorder`** | `GET /api/recordings`, `GET /api/playback`, download MP4/MKV | Profile G: `Recording.GetRecordings`, `Search.GetRecordingInformation`, `Search.FindEvents` (`tns1:RecordingHistory/Recording/State`, 24h chunks + `EndSearch`), `FindRecordings` fallback, `Replay.GetReplayUri`, `mediaexport` zero-CPU remux | Gated on Profile G services (`501` when omitted). Empty SD (`1970-01-01T00:00:00Z`) returns `[]` cleanly (not an error). |
| 11 | **`RemoteDeviceLister`** | `GET /api/nvr/channels` | `DiscoverTopology` + `GetOSDs` | Lists all ONVIF channels (`0..N-1`) with OSD titles merged best-effort. |
| 12 | **`HikAudioManager`** | `GET/POST /api/audio` | Media2 → Media1 `GetAudioEncoderConfigurations`, `GetAudioEncoderConfigurationOptions`, `SetAudioEncoderConfiguration` | Normalizes `PCMU`→`G.711U`, `PCMA`/`G711`→`G.711A`, `AAC`/`MP4A-LATM`→`AAC`. Volume/mic-only updates return `501` (`ErrUnsupported`). |
| 13 | **`OSDConfigManager`** | `GET/POST /api/osd-config` | Media2 → Media1 `GetOSDs`, `SetOSD`, `CreateOSD`, `DeleteOSD` | Maps ONVIF normalized `[-1..1]` coordinates ↔ canonical `704×576` canvas; preserves `DateAndTime` and `PlainText` overlays independently. Watermark/logo-only requests return `501`. |
| 14 | **`PrivacyMaskManager`** | `GET/POST /api/privacy-mask` | Media2 `GetMasks`, `CreateMask`, `ModifyMask`, `DeleteMask` | Checks `Media2.Capabilities.Mask` first (`501` immediately when `Mask="false"`). Converts `704×576` rectangles ↔ 4-vertex ONVIF polygons in `[-1..1]`. |
| 15 | **`NetworkAdvancedManager`** | `GET/POST /api/network-advanced` | `Device.GetNetworkProtocols`/`SetNetworkProtocols` (HTTP/HTTPS/RTSP) + NIC `MTU` | Sets `rebootRequiredOnPortChange: true`. SDK/UPnP-only writes return `501` (`ErrUnsupported`). |
| 16 | **`SecurityManager`** | `GET/POST /api/security` | `Device.GetHostname`/`SetHostname`, `Device.GetDeviceInformation` | Reports `onvifEnabled: true` and `authorityLimited: true` (`deniedTables: ["SSH","Telnet","LoginLock","AccessFilter"]`). Proprietary security-only writes return `501`. |
| 17 | **`ZoneDSTManager`** | `GET/POST /api/device-time` (Zone/DST fields) | `Device.GetSystemDateAndTime`/`SetSystemDateAndTime` (POSIX `TZ` + `DaylightSavings`) | Converts POSIX TZ sign inversion (e.g. `CST-7` ↔ `UTC+7`, `STD-8DST,M3.2.0/2,M11.1.0/2`) cleanly. |
| 18 | **`CapabilitiesManager`** | `GET /api/capabilities` | Aggregates `GetServices`, `Media2Caps`, `DiscoverTopology`, `GetVideoEncoderConfigurationOptions`, `Imaging.GetOptions`, `GetOSDOptions`, `IsPTZSupported`, `GetPTZNodes`, `HasProfileG` | Reports `vendor: "onvif"`, live `resolutions`, `videoCodecs`, `audioCodecs`, `hasWDR`, `hasPrivacyMask`, `showStringNumber`, `ptzSupported`, `maxPresets`, `supportsNVRChannels`, `supportsUsersSessions: true`, `supportsSecurity: true`. |
| 19 | **`UsersSessionsManager`** | `GET /api/users-sessions`, `POST /api/users-sessions/user`, `POST /api/users-sessions/kick` | `Device.GetUsers`, `Device.CreateUsers`, `Device.DeleteUsers` | **Zero password/hash exposure** on `GET`. `KickSession` honestly returns `501` (`ErrUnsupported`). |
| 20 | **`NVRChannelManager`** | `GET /api/nvr/channels/live`, `POST /api/nvr/channels/discover`, `POST /api/nvr/channels/manage` | Read-only live channel roster from `DiscoverTopology` + `GetOSDs` | `DiscoverNVRCameras` and `ManageNVRChannel` honestly return `501` (`ErrUnsupported`). |
| 21 | **`SystemTelemetryDevice`** | `GET /api/system/telemetry` | `Device.GetDeviceInformation` + `Device.GetSystemDateAndTime` | Reports `serialNumber`, `deviceType` (`Manufacturer Model`), `firmwareVersion`, `processor` (`HardwareId`), `hasRTC`, with `cpuUsagePercent`/`memory*`/`uptimeSeconds` = `0` and `authorityLimited: true` (ONVIF core defines no CPU/RAM counters). |

### Intentionally Unimplemented Proprietary Interfaces
The following vendor-specific interfaces are **not** implemented on `*onvifCamera` (the server layer automatically responds `501 Not Implemented` without making useless SOAP calls):
- `StorageManager` / `StorageWorkModeManager` / `HDDHealthDevice` (no ONVIF disk format or S.M.A.R.T. WSDL)
- `RecordScheduleManager` / `NVRHealthConfig` (no universal ONVIF weekly recording schedule WSDL)
- `MotionManager` / `SMDManager` / `ExceptionManager` / `DeterrenceManager` / `ImouPTZExtrasManager` / `EzvizCloudManager`
- `AutoRebootConfig`, `DeviceLogReader`, `ConfigBackupRestoreManager`, `AIConfig`, `RawRPC`

---

## 2. Error Sentinel & HTTP Status Mapping

| `internal/onvif` Sentinel | `internal/camera` Sentinel | HTTP Status | Trigger Conditions |
|---|---|---|---|
| `onvif.ErrInvalidParam` | `camera.ErrInvalidParam` | `400 Bad Request` | Negative channel, invalid IPv4/mask/gateway/DNS, invalid port/MTU/preset range, empty credential, or SOAP `ter:InvalidArgVal` / `ter:SettingsInvalid`. |
| `onvif.ErrAuthFailed` | *(raw auth error)* | `401` / `502` | HTTP `401` after Digest+Basic retry, or SOAP `ter:NotAuthorized` / `FailedAuthentication` prior to any authenticated success. |
| `onvif.ErrAccountLocked` | *(raw lockout error)* | `403` / `423` | SOAP Fault or HTTP body indicating account lockout (`account lock`, `is locked`, `too many`, `0 attempt`). Stops immediately without retry. |
| `onvif.ErrAuthorityDenied` | `camera.ErrAuthorityDenied` | `403 Forbidden` | HTTP `403` or SOAP `ter:NotAuthorized` on a privileged operation (`GetUsers`, `SetNetworkInterfaces`, `SystemReboot`, etc.) after session authentication already succeeded. |
| `onvif.ErrUnsupported` | `camera.ErrUnsupported` | `501 Not Implemented` | Service omitted from `GetServices` (e.g. Profile G, PTZ, Media2 Mask=`false`), SOAP `ter:ActionNotSupported` / `OptionalActionNotImplemented` / `NoPTZProfile`, or non-ONVIF feature (`Wi-Fi`, `KickSession`, `ManageNVRChannel`). |

---

## 3. Security & Coordinate Conventions

1. **Zero Secret Leakage**:
   - `onvif.User` contains strictly `Username` and `UserLevel` — any `<Password>` element returned by buggy firmware on `GetUsers` is discarded during XML unmarshalling and never stored or serialized.
   - `SOAPError` and wrapped errors never include credentials or `Authorization` headers.
   - `ChangePassword` (`Device.SetUser`) preserves the target account's existing `UserLevel` from `GetUsers` and validates non-empty credentials before transmitting.
2. **Coordinate System Normalization**:
   - **OSD & Privacy Mask (`704×576` PAL canvas ↔ ONVIF `[-1.0, 1.0]`)**:
     - `x_onvif = (x_px / 704) * 2 - 1` (`-1.0` = left edge, `+1.0` = right edge)
     - `y_onvif = 1 - (y_px / 576) * 2` (`+1.0` = top edge, `-1.0` = bottom edge)
   - **Imaging (`0..100` UI sliders ↔ camera native `[Min, Max]`)**:
     - Read: `pct = round((clamp(raw, Min, Max) - Min) / (Max - Min) * 100)`
     - Write: `native = round(Min + (pct / 100) * (Max - Min))`
   - **PTZ Velocity (`1..8` UI speed ↔ ONVIF `[-1.0, 1.0]`)**:
     - `vel = clamp(speed, 1, 8) / 8.0`, signed per direction (`Left`/`Down`/`ZoomOut` negative, `Right`/`Up`/`ZoomIn` positive).
3. **Channel Indexing**:
   - `channel` parameters in REST/Go interfaces are **0-based** (`0` for standalone IPCs, `0..N-1` for NVRs).
   - `Probe` stamps **1-based** `StreamInfo.Channel` (`1..N`) to match `kspcam`'s multi-vendor UI convention.
   - When an inventory entry links to an NVR channel (`device.NVRChannel > 0 && !device.IsNVR`), `channel=0` automatically resolves to `device.NVRChannel - 1`.

---

## 4. Constructor & Wave 2 Shared Wiring

Inside `internal/camera`, `onvifCamera` exposes package-private:
```go
func openONVIF(ctx context.Context, d config.Device, timeout time.Duration) (*onvifCamera, error)
```
and exported helpers on `*onvifCamera`:
- `Client() *onvif.Client` — access to the reusable ONVIF client
- `StreamURI(ctx, channel, stream) (string, error)` — dynamically discovered, host-rewritten live RTSP URI (for live WebSocket streaming and Shinobi sync)

Wave 2 wires `vendor: "onvif"` into `internal/config`, `internal/camera.Open()` (`case config.VendorONVIF: return openONVIF(ctx, d, timeout)`), `internal/discovery`, `internal/importer`, `internal/shinobi`, `internal/server`, and `internal/mcp`.
