# Tiandy Technologies (`vendor: "tiandy"`, Dual-Auth HTTP `:80`/`:8081` + ONVIF + RTSP) — Pure-Go Configuration & NVR API Reference

Complete developer, AI-agent (MCP), and field-operator reference for the **100% pure-Go (`CGO_ENABLED=0`) Tiandy Technologies** IP camera and NVR driver (`internal/tiandy` + `internal/camera/tiandy*.go`) in `kspcam`.

All capabilities run natively over standard **HTTP `:80` / `:8081` (CGI/ISAPI XML)**, **ONVIF SOAP 1.2**, and **RTSP `:554`**, with **zero cgo**, **zero new `go.mod` dependencies**, **zero proprietary C NetSDKs**, and **zero browser plugins**.

For wire-level authentication handshakes, Digest nonce invalidation handling, UTF-8 BOM stripping, firmware typo workarounds, and RTSP/discovery fingerprinting, see [PROTOCOL-TIANDY.md](PROTOCOL-TIANDY.md).

---

## 1. Dual-Auth Architecture & Supported Hardware Profiles

`internal/tiandy.Client` automatically resolves both the HTTP control port and the authentication protocol on first contact without requiring manual per-firmware flags:

| Profile | Representative Models & Firmware | Control Port Resolution | Negotiated Auth Mode | Snapshot Path |
|---|---|---|---|---|
| **2022–2024 Standalone IPC** | `TC-C130N`, `TC-C131N` (`NVSS_V26.2`), `TC-C14XN` (`NVSS_V26.1`) | `:80` (auto-resolved from `0` / `554` / `3001`) | **RFC 2617 HTTP Digest** (`MD5`, `qop="auth"`, `realm="CGI"`, automatic stale-nonce & post-`400` single retry) | Pure-Go `GET /onvif/getsnapshot/?channel={ch1}` (`realm="gSOAP Web Service"`) |
| **2025-Generation IPC** | 2025 Tiandy IPCs (`SessionCheck` on `:80`) | `:80` | **CGI Session Auth** (`SessionCheck` → iterated `SHA-256` `Logon` → `HttpSession` header) | Pure-Go `GET /onvif/getsnapshot/?channel={ch1}` |
| **Legacy Multi-Channel NVR** | `TC-R3440` and sibling Tiandy NVRs | `:80` refused → automatic fallback to **`:8081`** | **CGI Session Auth** (`SessionCheck` → `Logon` → `HttpSession` header) | Pure-Go HTTP snapshot → automatic RTSP sub-stream fallback |

---

## 2. Complete 35-Interface Capability Matrix (`*tiandyAdapter`)

`internal/camera/tiandy.go`, `internal/camera/tiandy_ivms.go`, and `internal/camera/tiandy_smartpss.go` implement **35 vendor-agnostic `internal/camera` interfaces** (12 Core + 12 shared `camera_ivms_types.go` + 10 SmartPSS/NVR + `NVRHealthConfig`), all compile-time verified with `var _ Interface = (*tiandyAdapter)(nil)`.

### 2.1 Core 12 Interfaces (`internal/camera/tiandy.go`)

| # | Interface | Tiandy Wire Endpoint(s) | IPC Behavior | NVR Behavior |
|---|---|---|---|---|
| 1 | `Camera` (`Probe`, `Apply`, `ChannelInfo`, `SetChannelName`, `SetOSDLines`) | `GET/PUT /CGI/Streaming/channels/{ch}/type/{1..3}` (full-doc merge-PUT + `opt`/`max` strip), `GET/PUT /CGI/System/Video/inputs/channels/{ch}/overlays/type/1` | Probes streams 1..3 with name & OSD lines | Enumerates active `InputProxy` channels + stream 1 encode info |
| 2 | `Camera.Snapshot` | Primary: `GET /onvif/getsnapshot/?channel={ch}` (HTTP Digest). Fallback: RTSP `/cam/realmonitor` | Pure-Go JPEG (`138–155 KB`, zero ffmpeg) | Pure-Go JPEG or automatic RTSP fallback |
| 3 | `Camera.ChangePassword` | `PUT /ISAPI/Security/users` (Tiandy DES-ECB Base64 fields via `MD5(access+curPass+salt)[12:20]`), fallback ONVIF `SetUser` | Full support | Full support |
| 4 | `FPSSettings` | `GET /ISAPI/Streaming/channels/{ch}/dynamicCap` (`ResolutionAvailableDscriptorList`), fallback `opt="..."` on `<maxFrameRate>` | Exact per-resolution FPS ceiling (`source: "capability"`) | Exact per-resolution FPS ceiling |
| 5 | `DeviceIdentity` | `GET /CGI/System/deviceInfo` (fallback `/ISAPI/System/deviceInfo`, `serialNumber` / `factoryNumber`) | Full support | Full support |
| 6 | `PictureSettings` | Template 0 modular ISP (`color`, `sharpness`, `WDREX`, `BLC`, `lightSuppression`, `whiteBalance`, `noiseReduce`, `smartIR/template/0/type/0`, `Defog` `<enbaled>`, `ImageStyle`, `SceneMode`) + `irLight` + `WhiteLight` + `VideoTurn/{1,2,4,5}` | Full 12+ sub-endpoint R/W | Full per-channel R/W |
| 7 | `NetworkSettings` | `GET/PUT /ISAPI/System/Network/interfaces/{1..2}/ipAddress` (synthesized collection); Wi-Fi `/interfaces/0/wireless` + `accessPointList` | Full wired IPv4/DHCP/DNS; Wi-Fi returns `501` (`ErrUnsupported`) when `bWireless=false` | Full multi-NIC wired R/W |
| 8 | `Rebooter` | `PUT /ISAPI/System/reboot` (fallback `PUT /CGI/System/reboot/type/1`) | Full support | Full support |
| 9 | `AutoRebootConfig` | `GET/PUT /CGI/System/AutoReboot` (`never`, `everyday`, `Monday..Sunday`, `hour`, `minute`) | Full support | Full support |
| 10 | `DeviceTimeConfig` | `GET/PUT /ISAPI/System/time` (`CST+7:00:00`) + `GET/PUT /CGI/System/Network/NTP` (`<Inerval>`) | Full R/W | Full R/W |
| 11 | `PTZControl` | `PUT /ISAPI/PTZCtrl/channels/{ch}/continuous`, `PUT/DELETE /ISAPI/PTZCtrl/channels/{ch}/presets/{1..256}[/goto]` | Supported on PTZ SKUs; fixed bullets return `ErrUnsupported` (`statusCode 3/4`) | Full per-channel PTZ |
| 12 | `StorageManager` | `GET /ISAPI/ContentMgmt/Storage/hdd/` (fallback `/CGI/ContentMgmt/Storage/hdd/`), `PUT .../hdd/{id}/format` | Returns `[]` cleanly on diskless IPC (`<hddList/>`) | Full SATA HDD list & format |
| 13 | `RemoteDeviceLister` | `GET /ISAPI/ContentMgmt/InputProxy/channels` | Returns `[]` cleanly on standalone IPC | Full NVR IP camera roster |
| 14 | `Recorder` | `POST /ISAPI/ContentMgmt/search` (`CMSearchDescription_record.xml`) + TCP `:554` synthetic fallback + RTSP `StreamPlayback`/`StreamPlaybackFast`/`StreamNative` | Search + RTSP replay | Search + parallel RTSP replay |

### 2.2 All 12 Shared `camera_ivms_types.go` Interfaces (`internal/camera/tiandy_ivms.go`)

| # | Interface | REST Route(s) | Tiandy Endpoint(s) | Notes & Graceful Degradation |
|---|---|---|---|---|
| 15 | `RecordScheduleManager` | `GET/POST /api/record-schedule` | `GET/PUT /CGI/ContentMgmt/record/tracks/{ch}`, `/CGI/ContentMgmt/preAlarmRecord/channels/{ch}`, `/CGI/ContentMgmt/Storage/Policy`, `/CGI/ContentMgmt/Storage/quota/1` | Returns `501` (`ErrUnsupported`) on diskless IPCs where track endpoints return HTTP `400` |
| 16 | `StorageWorkModeManager` | `POST /api/storage/mode` | `PUT /CGI/ContentMgmt/Storage/ModeAndHddInfo` (`RW` / `RO` / `Redundancy`) | Maps `ReadWrite` / `ReadOnly` / `Redundant`; returns `501` on diskless IPC |
| 17 | `HikAudioManager` | `GET/POST /api/audio` | `GET/PUT /ISAPI/System/TwoWayAudio/channels/{ch}` + stream `Audio/enabled` on `/CGI/Streaming/channels/{ch}/type/{1,2}` | `vendor: "tiandy"`, codecs `G.711A`/`G.711U`/`AAC`, `MicIn`/`LineIn`, volumes `0..100`, `noisereduce` |
| 18 | `OSDConfigManager` | `GET/POST /api/osd-config` | `GET/PUT /CGI/System/Video/inputs/channels/{ch}/overlays/type/1` + `GET/PUT .../Logo` | Channel name, DateTime style/12h/week, fontSize, 5 custom lines, Logo overlay |
| 19 | `PrivacyMaskManager` | `GET/POST /api/privacy-mask` | `GET/PUT /ISAPI/System/Video/inputs/channels/{ch}/PrivacyMask` | Up to 4 rectangular regions mapped to 4-vertex `<RegionCoordinatesList>` |
| 20 | `MotionManager` | `GET/POST /api/motion` | `GET/PUT /ISAPI/System/Video/inputs/channels/{ch}/motionDetection` (`18×22` `<gridMap>`), `/ISAPI/Event/schedules/motionDetections/{ch}`, `/ISAPI/Event/triggers/VMD/channels/{ch}` | Native `18×22` MSB-first hex bitmap, sensitivity `0..5` ↔ `0..100`, 7-day schedule, linkages |
| 21 | `ExceptionManager` | `GET/POST /api/exceptions` | `GET/PUT /ISAPI/Event/triggers/{diskfull,diskerror,nicbroken,ipconflict,illaccess}` | All 5 system exceptions live-verified on `TC-C130N` and `TC-C14XN` |
| 22 | `EzvizCloudManager` | `GET/POST /api/ezviz-cloud`, `/api/cloud-p2p` | `GET/PUT /CGI/System/Platform` (`platformName=p2p`) + `GET /CGI/System/Network/InternetStatus` | `cloudType: "tiandy_p2p"`, zero credential exposure |
| 23 | `NetworkAdvancedManager` | `GET/POST /api/network-advanced` | `GET/PUT /ISAPI/Security/adminAccesses` (`HTTP`, `HTTPS`, `RTSP`, `DATA_PORT`), `/ISAPI/System/Network/UPnP` + `/UPnP/ports/status`, NIC `MTU` | Handles UPnP absence gracefully (e.g. `TC-C14XN` HTTP `400`) |
| 24 | `SecurityManager` | `GET/POST /api/security` | `GET/PUT /CGI/System/Network/ProtocolAuthType`, `/ISAPI/System/Network/ipFilter`, `/CGI/System/TelnetCtrl`, `/CGI/System/Platform` (`onvif`/`cgi`) | Full R/W across auth mode, IP allow/deny filter, Telnet, ONVIF, CGI |
| 25 | `ZoneDSTManager` | `GET/POST /api/device-time` | `GET/PUT /ISAPI/System/time` (`CST±H:MM:SS[DST+HH:MM:SS,M...,M...]`) | Direct-sign Tiandy timezone parsing & round-trip formatting |
| 26 | `CapabilitiesManager` | `GET /api/capabilities` | `GET /CGI/Device/AllCapabilities/AllCapabilities` (UTF-8 BOM stripped) + `/ISAPI/System/basic/capabilities` + `/ISAPI/Smart/channels/1/capabilities` + `dynamicCap` | `vendor: "tiandy"`, `maxPresets: 256`, `maxPTZSpeed: 8`, honest per-SKU feature flags |

### 2.3 All 10 SmartPSS/NVR Interfaces + `NVRHealthConfig` (`internal/camera/tiandy_smartpss.go`)

| # | Interface | REST Route(s) | Tiandy Endpoint(s) | Notes & Security Invariants |
|---|---|---|---|---|
| 27 | `PTZPresetManager` | `GET /api/ptz/presets` | `GET /ISAPI/PTZCtrl/channels/{ch}/presets` → ONVIF `/onvif/ptz` `GetPresets` fallback | Presets `1..256` with Pan/Tilt/Zoom coordinates when reported |
| 28 | `HDDHealthDevice` | `GET /api/storage/smart` | `GET /ISAPI/ContentMgmt/Storage/hdd/` + `GET .../hdd/{id}/SMARTTest/status` | Empty `[]` on diskless IPC; `<55°C` healthy / `55–59°C` warning / `>=60°C` critical |
| 29 | `SystemTelemetryDevice` | `GET /api/system/telemetry` | `GET /CGI/System/deviceInfo` | Live **`CPUUsagePercent`** (`<CPU>`), **`MemoryUsedPercent`** (`<Memory>`), serial, model, FW, uptime |
| 30 | `SMDManager` | `GET/POST /api/smd` | `GET /ISAPI/Smart/channels/{ch}/capabilities` + `GET/PUT /CGI/Smart/{HumanDetect,LineDetection,FieldDetection}/1/channels/{ch}/Scene/0/Model/1` | Honest `supported: false` on non-AI IPCs; `POST` returns `501` (`ErrUnsupported`) |
| 31 | `DeterrenceManager` | `GET/POST /api/deterrence` | `GET/PUT /ISAPI/Image/channels/{ch}/WhiteLight` (`<contrltype>`) + `PUT /CGI/Event/PlayAudio` | Gated by `AllCapabilities` `bWhiteLightSet` / `!bNoLoudSpeaker` |
| 32 | `ImouPTZExtrasManager` | `GET/POST /api/ptz/imou-extras` | `AllCapabilities` `oVCA.bNoIntelliTrace` | Honest `supportedSmartTrack`/`supportedLensMask: false` on fixed IPCs; write returns `501` |
| 33 | `NVRChannelManager` | `GET /api/nvr/channels/live`, `POST /api/nvr/channels/discover`, `POST /api/nvr/channels/manage` | `GET /ISAPI/ContentMgmt/InputProxy/channels`, `.../channels/status`, `/CGI/ContentMgmt/InputProxy/channels/pseStatus` (PoE), `.../search`, `POST/PUT/DELETE .../channels/{ch}` | Zero passwords in responses; standalone IPC (`bDigital=false`) returns `501` (`ErrUnsupported`) |
| 34 | `DeviceLogReader` | `GET /api/device-logs` | `POST /ISAPI/ContentMgmt/logSearch` (`CMSearchDescription_log.xml`, `<searchResultPostion>`) | Returns `User` / `System` / `Alarm` entries with timestamps, actor, IP, and detail |
| 35 | `UsersSessionsManager` | `GET /api/users-sessions`, `POST /api/users-sessions/user`, `POST /api/users-sessions/kick` | Users: ONVIF `GetUsers` → `/ISAPI/Security/users` fallback. Sessions: `GET /CGI/System/Network/ConnectInfo`. CRUD: `/ISAPI/Security/users` → ONVIF `CreateUsers`/`DeleteUsers` | **ZERO password hashes**; refuses to delete `Admin` (`400`); `KickSession` returns `501` (`ErrUnsupported`) |
| 36 | `ConfigBackupRestoreManager` | `POST /api/config/backup`, `POST /api/config/restore-safe` | Export: `PUT /CGI/UploadCheck` + `POST /CGI/System/S/configData/export/{ts}.box` (NVR) or sanitized multi-section JSON bundle (IPC). Restore: `PUT /ISAPI/System/factoryReset/type/0` | Export returns **only `sizeBytes` + `sha256` + `sections`** (never raw secret bytes). Restore strictly sends **`<net>false</net>`**! |
| 37 | `NVRHealthConfig` | Watchdog / health internal interface | `GET/PUT /CGI/ContentMgmt/record/tracks/{ch}` + `/CGI/System/deviceInfo` uptime | Per-channel 24×7 recording state, timing-record re-enable, uptime |

---

## 3. Mandatory Safety & Security Invariants

1. **Network-Preserving Factory Restore (`RestoreConfigSafe`)**:
   - Always transmits `tiandy.SafeFactoryResetBody` to `PUT /ISAPI/System/factoryReset/type/0`:
     ```xml
     <?xml version="1.0" encoding="UTF-8"?>
     <default><channel>true</channel><net>false</net><event>true</event><syscnf>true</syscnf><storage>true</storage><preview>true</preview></default>
     ```
   - `<net>false</net>` guarantees the camera's IP address, subnet mask, gateway, and DNS remain untouched so remote devices are never bricked offline.
2. **Zero Credential Exposure**:
   - `ExportConfigBackup` never returns raw configuration bytes over JSON; it returns only `format`, `fileName`, `sizeBytes`, `sha256`, `sections`, and `exportedAt`. On IPCs that reject binary `.box` export with HTTP `400`, the synthesized fallback bundle omits all user, credential, session, and token fields.
   - `GetUsersAndSessions` and `GetNVRChannelsLive` never echo passwords or password hashes.
   - `ManageUser` rejects any attempt to delete `"Admin"` / `"admin"` with `camera.ErrInvalidParam`.
3. **Strict IPv4 Validation**:
   - `SetStaticIP`, `ManageNVRChannel` (`add`/`update`), and `DiscoverNVRCameras` validate all IPv4 addresses/masks/gateways/DNS servers before sending any HTTP request to the device.

---

## 4. Discovery & RTSP Helper API (`internal/tiandy/discovery.go`)

```go
// Unauthenticated HTTP banner & auth mode probe (detects both Digest & Session Tiandy, rejects Seetong)
info, err := tiandy.ProbeHTTPBanner(ctx, host, 80, 2*time.Second)
// info.IsTiandy == true, info.AuthMode == "digest" | "session", info.AuthRealm == "CGI"

// RTSP path identification & channel extraction (1-based)
ok := tiandy.IsTiandyRTSPPath("/1/1?transmode=unicast&profile=vaom") // true
ch1, ok := tiandy.ParseChannelFromRTSP("rtsp://user:cred@10.1.1.219:554/1/1?transmode=unicast&profile=vaom", "") // 1, true

// Live RTSP path construction
ipcPath := tiandy.BuildRTSPLivePath(false, 1, 0) // "/1/1?transmode=unicast&profile=vaom"
nvrPath := tiandy.BuildRTSPLivePath(true, 4, 1)  // "/cam/realmonitor?channel=4&subtype=1"
```

---

## 5. Verification Commands

```bash
CGO_ENABLED=0 go vet ./internal/tiandy/... ./internal/camera/...
CGO_ENABLED=1 go test -race -count=1 ./internal/tiandy/... ./internal/camera/...
```
