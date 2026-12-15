# KSP Camera Auto - Codebase Knowledge (verified 2026-12-15)

Tai lieu nay la ban do hien tai cua repo, duoc doi chieu tu source code va cac
test/fixture dang co. Khi tai lieu cu mau thuan voi code, uu tien code thuc te.
Chi tiet protocol va API cua tung hang nam trong `GEMINI.md`, `docs/GOTCHAS.md`,
cac tai lieu protocol (`docs/PROTOCOL-{HIKVISION,DAHUA,SEETONG,XIONGMAI,TVT,TIANDY,RAYSHARP,UNIVIEW,TPLINK,ONVIF}.md`),
va 10 tai lieu API cau hinh day du (`docs/EZVIZ-IVMS-CONFIG-API.md`,
`docs/SMARTPSS-DVRIP-API.md`, `docs/SEETONG-CONFIG-API.md`,
`docs/XMEYE-CONFIG-API.md`, `docs/TVT-NVMS-API.md`, `docs/TIANDY-CGI-API.md`,
`docs/RAYSHARP-API.md`, `docs/UNIVIEW-LAPI-API.md`,
`docs/TPLINK-VIGI-TAPO-API.md`, `docs/ONVIF-CONFIG-API.md`).

## 1. What This Repo Is

`ksp-camera-auto` (`kspcam`) la mot binary Go tinh (`CGO_ENABLED=0`) phuc vu web UI va API de:

- quan ly inventory camera/NVR **10 hang chuan pure-Go** (**Hikvision / EZVIZ**, **Dahua / KBVision / Imou**, **Seetong / Topsee**, **Xiongmai / XMEye**, **TVT / Secuvision**, **Tiandy**, **Raysharp / Advantech / Lorex / Swann**, **Uniview / Uniarch**, **TP-Link VIGI & Tapo**, va **Generic ONVIF Profile S/T/G** — HeroSpeed/Longse, Vantech, Questek, Hanwha, Axis, Bosch, OEM);
- probe va cau hinh hang loat camera theo tung thiet bi, tuan tu;
- cau hinh chuyen sau pure-Go (Picture/ISP, Audio, Active Deterrence, OSD/Watermark/Logo, Privacy Mask 4+ vung, Motion + SMD/AI, System Exceptions, Cloud P2P, Ports/UPnP/MTU, Security, Time/NTP/DST, Auto-Reboot, Record Schedule, Storage/Format/S.M.A.R.T., PTZ Presets, NVR Channels CRUD/Discover, Audit Logs, Users/Sessions, Safe Config Backup/Restore);
- xem snapshot/live, recording search va playback/export (bao gom NVR Bridge CMAF-HLS cho tat ca 10 hang);
- discovery trong LAN (6 giao thuc L2: ONVIF WS-Discovery, Dahua DHDiscover, Hik SADP, Seetong UDP `3001`, Xiongmai UDP `34569`, TP-Link UDP `20002`, cong `nmap` 10 cong voi enrichment theo thu tu uu tien & `dedupeNmapResults`) va import monitor tu Shinobi;
- quan ly monitor Shinobi bang REST (co guard `acodec="no"` G.711 zero-CPU cho 8 hang G.711 mac dinh);
- expose **88/89 MCP tools** (core + picture + 30 shared iVMS/SmartPSS + 14 NVR superpowers + Shinobi + RedBida) qua Stdio va HTTP/SSE.

Binary mac dinh duoc build hoan toan pure-Go voi `CGO_ENABLED=0` (khong can C SDK, 0 phu thuoc ngoai moi trong `go.mod`, ke ca Hikvision/EZVIZ cong `8000` nho `internal/hik8000` va Raysharp `TransKey` dung Go `1.25+` stdlib), web assets duoc nhung qua `web/embed.go` (**`38` bai Help Center**). Build `-tags hiksdk` chi con la tuy chon legacy.

- `inut-bida-hub` (`cmd/inut-bida-hub`, `:2090`) phục vụ Central Fleet Hub (`https://inut-bida.p2p.inut.io.vn`), SQLite WAL state/analytics, 1-Click AR Admin SSO (`internal/bidahub/ar_sso.go`), và **Zero-Shell Gemini Compact MCP Server** (`internal/bidahub/mcp_server.go`, `mcp_keys.go`, `mcp_tools.go`). Chi tiết xem [docs/BIDAHUB-MCP.md](docs/BIDAHUB-MCP.md).

## 2. Runtime Map

```text
cmd/kspcam/main.go
  -> config.Load(config.yaml)
  -> config.LoadInventory(cameras.yaml)
  -> server.New(cfg, inventory)
       -> embedded web/static
       -> internal/mcp Server
       -> optional Shinobi client
       -> session store, login limiter, snapshot cache, NVR watchdog
  -> net/http on cfg.server.addr (default :2028)
```

CLI modes:

- `--config <path>`: choose YAML config;
- `--addr <addr>`: override listener;
- `--version`: print build version;
- `--hash-password <pw>`: print bcrypt hash;
- `--import-shinobi <file>` with `--import-hik-port`/`--import-dahua-port`:
  import monitors into the inventory and exit;
- `--mcp`: run MCP JSON-RPC on stdin/stdout; logs stay on stderr.

The repository also contains empty directories `cmd/nvrdiag/` and
`internal/localrecorder/`; they are mentioned by older architecture documents
but currently have no Go source and are not part of `go test ./...`.

## 3. Package Ownership

| Package | Responsibility | Main seam |
|---|---|---|
| `internal/config` | YAML defaults cho 10 hang (`AllVendors`, `NormalizeVendor`, `DefaultPortForVendor`), inventory persistence (`Device.Model`), AES-GCM password encryption | `Config`, `Inventory`, `Device` |
| `internal/camera` | Vendor-neutral control surface (10 adapters), 12 shared iVMS/SmartPSS + 11 NVR superpower interfaces, `StreamURIProvider`, `tplink_onvif_bridge.go` & fleet-wide `NVRID == ""` guard | `Camera`, `Profile`, `Open`, `camera_ivms_types.go` |
| `internal/bulk` | Sequential bulk execution and 10-vendor credential testing (default ports & OEM aliases) | `Apply`, `TestCredentials` |
| `internal/server` | HTTP routes, auth, SSE, playback, 10-vendor NVR bridge/health/watchdog, Anti-A, Traffic | `Server.Handler()`, `api_ivms_*.go`, `api_smartpss.go` |
| `internal/dahua` | Pure-Go DVRIP (`:37777`/`:8888`) SmartPSS suite: zero-`:80` Time/Picture/Snapshot, S.M.A.R.T., NVR CRUD, Logs, Users, Multi-frame Config Backup | pure Go TCP/HTTP/RTSP |
| `internal/hik8000` | Pure-Go Hikvision / EZVIZ TCP `:8000` binary protocol (`CCDParamCfg`, iVMS-4200 22 configs, disk format `0x00030C00/01`, playback, pre-2000 stub filter) | pure Go TCP `:8000` |
| `internal/isapi` | Hikvision-compatible XML API and Digest transport (incl. `FormatHDD` & `/ISAPI/Image`) | `Transport`, `Client` |
| `internal/hik` | Adapter over `isapi` | HTTP or SDK-backed client |
| `internal/hiksdk` | Optional legacy HCNetSDK cgo transport | build tag `hiksdk` |
| `internal/seetong` | Pure-Go Seetong / Topsee (`TpseeCAM`) TCP `:8091` XML (`58 91 58 51`), UDP `:3001` discovery, RTSP `/mpeg4`/`/mpeg4cif` MD5 | pure Go TCP `:8091` / UDP `:3001` |
| `internal/xiongmai` | Pure-Go Xiongmai / XMEye dual-transport Sofia TCP `:34567` + HTTP CGI `:80`, UDP `:34569` discovery, NVR/IPC config suite | pure Go TCP `:34567` / HTTP `:80` |
| `internal/tvt` | Pure-Go TVT Digital / Secuvision (`NVMS-9000`) dual-plane HTTP XML + WebSocket config backup + ONVIF 19.6 (with Ch16/Ch04 last-channel fix) | pure Go HTTP/WS/ONVIF |
| `internal/tiandy` | Pure-Go Tiandy Dual-Auth HTTP `:80`/`:8081` (`SessionCheck`/`Logon` + RFC 2617 Digest `realm="CGI"`), native `/onvif/getsnapshot/` & ONVIF helpers, RTSP `:554` (**35** interfaces) | pure Go HTTP/ONVIF/RTSP |
| `internal/raysharp` | Pure-Go Raysharp / Advantech / Lorex / Swann HTTP JSON API V1.0 (`TransKey` stdlib PBKDF2 + X25519 + HKDF + AES-256-GCM, IPC 404/EOF guard, `ensureNVRDevice`, **37** interfaces) | pure Go HTTP/RTSP |
| `internal/uniview` | Pure-Go Uniview / Uniarch LAPI V1.0 JSON HTTP `:80`/HTTPS `:443` + RFC 2617/7616 Digest (`MD5`/`SHA-256`), auto `ch=0` IPC vs `ch=1..N` NVR (`ResolveChannelBase`, **35** interfaces) | pure Go HTTP(S)/RTSP |
| `internal/tplink` | Pure-Go TP-Link VIGI & Tapo Dual-Plane `PlaneStok` (HTTPS `:443` Gen v3 SHA-256 + AES-128-CBC `securePassthrough` / Legacy MD5) → `PlaneONVIF` (`:2020`/`:80` via shared `internal/onvif`), UDP `20002` (**35** interfaces) | pure Go HTTPS/ONVIF/UDP |
| `internal/onvif` | Pure-Go Generic ONVIF Profile S/T/G (`:80`/`:443`), `SyncClock` WS-UsernameToken SHA-1 + Digest/Basic, `RewriteXAddr`, Media2-first `DiscoverTopology`, `0..255↔0..100` Imaging, Profile G `FindEvents` (**21** interfaces) | pure Go SOAP/HTTP/RTSP |
| `internal/discovery` | 6 L2 protocols (ONVIF, Dahua DHDiscover, Hik SADP, Seetong UDP `3001`, Xiongmai UDP `34569`, TP-Link UDP `20002`) + 10-port `nmap` ordered enrichment & `dedupeNmapResults` | `Scan`, `ScanSubnet` |
| `internal/importer` | Shinobi monitor JSON to inventory devices (priority auto-detects all 10 vendors from RTSP path) | `ParseShinobi` |
| `internal/shinobi` | Shinobi REST CRUD, 10-vendor RTSP path/ONVIF URI builders, and G.711 zero-CPU `acodec="no"` guard across 8 G.711-default vendors | `Client`, `SyncReport` |
| `internal/mcp` | JSON-RPC 2.0 / MCP registry (**88/89 tools**), 10-vendor enums & `tplink` scan, Stdio, HTTP/SSE | `Server`, `tools_ivms*.go`, `tools_smartpss.go` |
| `internal/redbida` | MQTT / Node-RED catalog & onboarding preset bridge | pure Go MQTT |
| `internal/traffic` | On-demand AF_PACKET raw socket `iftop`-style live bandwidth monitor (`0%` idle CPU) | pure Go |
| `internal/bidahub` | Central Fleet Hub (`cmd/inut-bida-hub` `:2090`): SQLite WAL fleet/analytics, 8-step hardening & 17-rule RedBida audits, 1-Click AR Admin SSO (`ar_sso.go`), and Zero-Shell Gemini Compact MCP (`mcp_keys.go`, `mcp_server.go`, `mcp_tools.go`) | pure Go HTTP/SQLite/MCP |
| `internal/nvrhealth` | Recording/storage/time & HDD S.M.A.R.T. thermal health classification | report/status model |
| `internal/livehub` | Fan-out realtime WebSocket live stream hub (`/api/live/ws`) across all 10 vendors: native local-protocol drivers (`source_dahua.go`, `source_hik8000.go`, `source_tiandy.go`, `source_xiongmai.go`, `source_seetong.go`, `source_raysharp.go`, `source_tvt.go`, `source_tplink.go`, `source_uniview.go`, `source_onvif.go`) + pure-Go TCP-interleaved RTSP (`source_rtsp.go`), fMP4/raw fan-out, and `Transport()` telemetry | `Hub`, `StreamSource`, `New*Source` |
| `internal/mediaexport` | Parallel RTSP chunk fetch + ffmpeg MP4/MKV remux | `FastMP4Range`, `FastNativeRange` |
| `web/static` | SPA HTML/CSS/JS, single-source `core/vendors.js` (10 vendors, calm `403`/`501` degraded banners), **38-article** help bundle, timeline and QR assets | embedded by `web/embed.go` |
| `tools/docgen` | Build/check `web/static/help/help-index.json` | `go run ./tools/docgen -check` |

## 4. Data and Persistence

Top-level YAML config (`config.example.yaml`):

- `server`: address, admin credentials or `password_hash`, viewer credentials,
  failed-login threshold and lockout minutes;
- `cameras_file`: inventory path, default `cameras.yaml`;
- `defaults`: vendor ports, credentials, operation timeout, bulk new password,
  review-hour limit;
- `shinobi`: `api_url`, `api_key`, `group_key`;
- `mcp`: `enabled`, `api_key`, `allow_unauthenticated_loopback`.

`config.Inventory` is guarded by `sync.RWMutex`. `Upsert`, `Delete` and
`DeleteMany` write through a temporary file and rename it into place. Device
passwords are decrypted in memory and saved as `enc:<base64>` AES-256-GCM.
Key source precedence: `KSPCAM_KEY`, then `KSPCAM_KEY_FILE`, then
`~/.kspcam.key` (0600, auto-created).

Important `config.Device` fields include `id`, `host`, `port`, `vendor`,
credentials, `serialNumber`, `model` (persisted by `/api/probe`), NVR fallback/link
fields (`nvrId`, `nvrChannel`), `isNvr`, and watchdog/time sync flags. IDs default
to `host:port`; multi-channel Shinobi imports may use `host:port-cN`. Default control
ports (`Defaults.DefaultPortForVendor`): `hikvision: 8000`, `dahua: 37777`,
`tiandy: 80`, `raysharp: 80`, `xiongmai: 34567`, `tvt: 80`, `seetong: 8091`,
`uniview: 80`, `tplink: 443`, `onvif: 80`.

## 5. Camera and Vendor Planes

### Common control flow

`camera.Open` selects the adapter by `config.Vendor`. `Camera.Probe` reads
current streams. `Camera.Apply` executes only enabled fields in `camera.Profile`
and emits one `StepResult` per action. Vendor writes are followed by read-back;
callers can distinguish exact, degraded/clamped, and failed/unchanged outcomes.

Capability interfaces keep risky or vendor-specific operations out of the base
interface: FPS, serial, picture, network/Wi-Fi, reboot, storage, remote-device
listing, auto-reboot, device time, NVR health, recording, and PTZ. **Fleet-wide
linked-IPC channel guard (`NVRID == ""`):** across all adapters (`hik8000`, `dahua`,
`tiandy`, `raysharp`, `uniview`, `tplink`, `onvif`, `tvt`, `xiongmai`), when
`d.NVRID != ""`, the entry is a standalone 1-channel IPC linked to a separate NVR
for playback fallback, so direct control (`Probe`, `Apply`, `Snapshot`, `Picture`,
`OSD`, `Audio`, `PTZ`) always targets channel `0` instead of `d.NVRChannel - 1`.

### Dahua / KBVision / Imou (`docs/PROTOCOL-DAHUA.md`, `docs/SMARTPSS-DVRIP-API.md`)

- Pure-Go DVRIP over TCP `37777` (automatic retry on `8888` KBVision fallback, STARTTLS capable) with **Zero-`:80` hardening** (`global.getCurrentTime`/`NTP`/`Locales`, `devVideoInput.getCapsEx`, multi-channel DVRIP snapshot + dynamic `Web.Port`/`RTSP.Port`);
- Full SmartPSS suite implementing all 12 shared `camera_ivms_types.go` + 11 NVR superpower interfaces: HDD S.M.A.R.T. (`params.device`/`params.values`, `<55°C`/`55–59°C`/`>=60°C`), Telemetry, SMD 4.0, Active Deterrence, Imou SmartTrack/LensMask, PTZ Presets `1..300`, NVR Channels CRUD/Discover, Audit Logs (`StartTime`/`BeginTime`), Users/Sessions/Kick, and multi-frame binary `configManager.exportPackConfig` + `restoreExcept`.

### Hikvision / EZVIZ (`docs/PROTOCOL-HIKVISION.md`, `docs/EZVIZ-IVMS-CONFIG-API.md`)

- Pure-Go TCP `8000` (`internal/hik8000`) AND HTTP(S) ISAPI (`internal/isapi` + `internal/hik`);
- Full iVMS-4200 suite over pure-Go `:8000`: `CCDParamCfg` Picture/Color + 180° flip, Storage Format (`0x00030C00`/`0x00030C01` + ISAPI `FormatHDD`), pre-2000 stub filter, Record Schedule/Quota/WorkState, Audio, OSD/Logo, 4-zone Privacy Mask, 22×18 Motion, 5 Exceptions, EZVIZ Cloud (`verifCode` never exposed), Ports/UPnP/NAT, Security, DST, PTZ Presets `1..32`, Capabilities;
- `-tags hiksdk` remains optional legacy Cgo fallback only.

### Seetong / Topsee (`docs/PROTOCOL-SEETONG.md`, `docs/SEETONG-CONFIG-API.md`)

- Pure-Go TCP `8091` (`58 91 58 51` framed XML, skips unsolicited `ALARM_REPORT_MESSAGE` frames), UDP `3001` broadcast discovery, RTSP `/mpeg4`/`/mpeg4cif` MD5 query auth, Shinobi `acodec="no"` G.711 guard;
- Live-verified across `TR38Y22` (Novatek) and `TR38Y51` (HiSilicon): Video Encode (`H264`/`H265`/`H265+` + `CapList`/`CapListV2`), Picture/ISP, Audio G.711, OSD hex title, flat `<Mask>` 4-zone Privacy Mask, Motion (`4×3`/`22×18`), P2P Cloud, Ports/MTU, Time (`TimeZone=720+offset`, `CTRL 1048` split clock), Auto-Reboot, PTZ, and `NO_LOCAL_STOARGE` handling.

### Xiongmai / XMEye (`docs/PROTOCOL-XIONGMAI.md`, `docs/XMEYE-CONFIG-API.md`)

- Dual-transport pure-Go Sofia TCP `34567` (`MD5_8`) + HTTP CGI `:80` (`RSA-1024 + AES-128-CBC`) + UDP `34569` broadcast discovery (`SO_REUSEADDR` bind);
- Full NVR & IPC suite: `Ret=607` (`ErrUnsupported`) & post-login `Ret=107` (`ErrAuthorityDenied`) mapping, Picture (`VideoColor` + IPC `Camera.Param`), Record Schedule, Storage `DirverType`/WorkMode/Format, honest `smartSupported: false` Disk Health, Audio & WhiteLight Deterrence, OSD + `0..8192` Privacy Mask, `16×12`/`22×18` Motion, IPC/NVR SMD, 5 Exceptions (`Alarm.NetIPConflict`), `NetWork.Upnp`, XMEye P2P (`Conneted`/`Connected`), `System.TimeZone.timeMin`, `AutoMaintain`, PTZ Presets `1..255`, NVR Channels CRUD (`RemoteDeviceV3`+`ChnStatus`), `OPLogQuery`, Users/Groups (`authorityLimited`), Config Backup (`1542` + sanitized JSON fallback), `OPDefaultConfig` Safe Restore.

### TVT Digital / Secuvision (`docs/PROTOCOL-TVT.md`, `docs/TVT-NVMS-API.md`)

- Dual-Plane pure-Go HTTP `:80`: **Plane 1** NVMS-9000 XML (`307/325` actions, nonce+SHA512 `<auth>`, AES-ECB IPC creds, opaque string GUID `@id`, dual `<watermark>`/`<waterMark>`, S.M.A.R.T., PoE Power, LAN Discover/CRUD, Audit Logs, Users/Online, WebSocket `/requestWebsocketConnection` binary backup, `restoreDefaults`) + **Plane 2** ONVIF 19.6 (12 services + off-by-one last-channel `Ch16`/`Ch04` rescue via direct `/onvif/snapshot?<ch1>_<stream>` & `Media2.GetOSDs`, graceful `403 ErrAuthorityDenied` on XML-only features when authenticated with an ONVIF-only account).

### Tiandy Technologies (`docs/PROTOCOL-TIANDY.md`, `docs/TIANDY-CGI-API.md`)

- Pure-Go Dual-Auth HTTP `:80`/`:8081` (`internal/tiandy`, **35** interfaces: 12 Core + 12 iVMS + 10 SmartPSS/NVR + `NVRHealthConfig`): auto-resolves legacy `:554`/`:3001` ports to `:80` with automatic `:8081` fallback for legacy `TC-R3440` NVR, and auto-negotiates `SessionCheck → Logon → HttpSession` (2025 IPC & NVR) vs RFC 2617 HTTP Digest `MD5`/`SHA-256` (`realm="CGI"`, `NVSS_V26.1`/`V26.2` IPC) with split `"cgi"`/`"onvif"` nonce buckets and UTF-8 BOM stripping;
- Native pure-Go HTTP Digest JPEG snapshot (`GET /onvif/getsnapshot/?channel={ch1}`) with RTSP fallback, modular 12+ Picture sub-endpoints, `18×22` Motion, 5 Exceptions, ONVIF `GetUsers`/`GetPresets` fallback (calm `501` on fixed non-PTZ cameras, deduplicated `videoCodecs`, empty `<enabled/>` safe parsing), InputProxy NVR CRUD/PoE PSE, `.box` / sanitized JSON config backup, safe restore (`<net>false</net>`), PTZ presets `1..256`, and `ProbeHTTPBanner` (cleanly separates Tiandy from Seetong `TpseeCAM`).

### Raysharp / Advantech / Lorex / Swann (`docs/PROTOCOL-RAYSHARP.md`, `docs/RAYSHARP-API.md`)

- Pure-Go HTTP JSON API V1.0 (`internal/raysharp`, **37** interfaces: 14 Core + 12 iVMS + 10 SmartPSS/NVR + `NVRHealthConfig`) with Go `1.25+` stdlib `TransKey` crypto (`PBKDF2-HMAC-SHA256` `iter=10086` + `X25519` + `HKDF-SHA256` + `AES-256-GCM` `ct||iv||tag`) for `SecondaryAuth` Disk Format, encrypted password change, and `ParamManagement/Get` config backup (`SizeBytes` + `SHA256` only, raw buffer wiped);
- Typed `APIError` sentinel mapping, IPC keep-alive 404/EOF recovery (`CloseIdleConnections()` + single idempotent retry), `ensureNVRDevice` guard (instant calm `501` on IPC without stalling on `ChannelConfig/IPChannel/Get`), `MM/DD/YYYY` recording search with diskless empty-slice handling, `18×22 ↔ 30×44` Motion resampling, dual-path SMD, `704×576` OSD/PrivacyMask, PTZ `1..255`, `User/Range` 4.67 MB trap avoidance (zero password/hash echo, `ADMIN` delete blocked), and `factory_type: "restore_defaults"` safe restore.

### Uniview / Uniarch (`docs/PROTOCOL-UNIVIEW.md`, `docs/UNIVIEW-LAPI-API.md`)

- Pure-Go LAPI V1.0 JSON over HTTP `:80` / auto-HTTPS `:443` (`internal/uniview`, **35** interfaces: 13 Core + 12 iVMS + 10 SmartPSS/NVR) with RFC 2617/7616 Digest (`MD5`, `MD5-sess`, `SHA-256`, `SHA-256-sess`, prefers `SHA-256`, prefetch before writes, anti-lockout halt) and mutex-cached `ResolveChannelBase` auto-detecting IPC `ch=0` vs NVR `ch=1..N` (with one-shot `0 → 1` fallback);
- Full media/ISP/event/NVR coverage (`UCode` SmartCodec, 6 `Image/*` endpoints, UMD/SMD, Tri-Guard `Deterrence`, Storage/Format/S.M.A.R.T., `Channels/System/ChannelDetailInfos` CRUD & `SearchDevices`, PTZ opcodes `0x0102..0x0901` & presets `1..255`, hardcoded safe restore `{"Mode":1}`, zero `EZCloud` bind code or password echo), plus RTSP `/media/video1..3` (IPC), `/unicast/c<ch1>/s<0..2>/live` (NVR), and `/c<ch>/b<unixStart>/e<unixEnd>/replay`.

### TP-Link VIGI & Tapo (`docs/PROTOCOL-TPLINK.md`, `docs/TPLINK-VIGI-TAPO-API.md`)

- Pure-Go Dual-Plane (`internal/tplink`, **35** interfaces: 12 Core + 13 iVMS incl. `WiFiDisabler` + 10 SmartPSS/NVR): **Plane 1 (`PlaneStok`, HTTPS `:443`/`:80`)** auto-negotiates Gen v3 (`encrypt_type: "3"` SHA-256 challenge + `lsk`/`ivb` + AES-128-CBC `securePassthrough` + `Seq`/`Tapo_tag`) with automatic Legacy MD5 (`hashed: true`) fallback, token redaction & key zeroing, Tapo `lens_mask`/`target_track`/SMD/siren/spotlight/Wi-Fi, VIGI NVR `chmng` CRUD & `harddisk_manage` S.M.A.R.T., and network-preserving `soft_reset`;
- **Plane 2 (`PlaneONVIF`, `:2020`/`:80`)** wired directly onto shared `*onvif.Client` via `internal/camera/tplink_onvif_bridge.go` (`tplink.RegisterONVIFBackendFactory`, zero import cycle, never triggered on lockout `-40404`/`-40407`), plus pure-Go UDP `20002` discovery (`0x02000001` salted CRC32) and RTSP `/stream1..2` / `/live/<ch1>/<1|2>/avm` / `/replay/<ch1>/<1|2>/avm`.

### Generic ONVIF Profile S/T/G (`docs/PROTOCOL-ONVIF.md`, `docs/ONVIF-CONFIG-API.md`)

- Pure-Go ONVIF Profile S/T/G (`internal/onvif`, **21** interfaces: 10 Core + 7 iVMS + 4 SmartPSS/NVR) covering HeroSpeed/Longse, Vantech, Questek, Hanwha, Axis, Bosch, and generic OEMs over HTTP `:80`/HTTPS `:443`;
- Unauthenticated `SyncClock` (`GetSystemDateAndTime`) before `WS-UsernameToken` SHA-1 + RFC 2617/7616 Digest + Basic fallback, dynamic `GetServices` (`<Capabilities>` + `<Capabilities2>`) with mandatory `RewriteXAddr` sanitizer (fixes empty-port & bogus-host XAddrs), Media2-first/Media1-fallback `DiscoverTopology`, native Imaging scaling (`0..255 ↔ 0..100`), `Nousd*` PTZ placeholder filter, Media2 Privacy Mask & OSD (`CreateOSD` fallback), Profile G 24h reverse-chron `FindEvents` + `defer EndSearch` + `1970-01-01` empty guard + `GetAuthenticatedReplayUri`, and calm `501`/`403` gating for unsupported/restricted services.

## 6. HTTP Surface

Public: `/login`, `/logout`, `/healthz`.

Authenticated API families:

- inventory/import/probe: `/api/cameras*`, `/api/import`, `/api/probe`,
  `/api/fps-capability`;
- bulk/config: `/api/apply`, `/api/password`, `/api/channel-*`, `/api/osd`,
  `/api/picture`, `/api/network`, `/api/wifi*`, `/api/device-time`,
  `/api/autoreboot`, `/api/ptz`, `/api/reboot`, `/api/storage`;
- discovery: `/api/scan`, `/api/scan/try-password`;
- media: `/api/snapshot`, `/api/live`, `/api/live/ws`, `/api/recordings`, `/api/playback`,
  `/api/playback-token`, `/api/export-progress`;
- NVR: `/api/nvr/scan`, `/api/nvr/link`, `/api/nvr/channels`,
  `/api/nvr/health`, `/api/nvr/health/check`, `/api/nvr/watchdog`;
- Shinobi: `/api/shinobi/status`, `/api/shinobi/monitors`, sync-to/from routes,
  and `/api/shinobi/videos`;
- embedded MCP: `GET/POST /mcp`, `POST /mcp/messages`.

Sessions use the `kspcam_session` HttpOnly cookie with a 12-hour in-memory TTL.
Viewer accounts are read-only for config, camera list, recordings, live,
snapshot and playback-token. Login failures are limited per client IP (default
5 failures, 30-minute lockout). Request bodies are capped at 8 MiB on API
handlers.

Playback links can be signed with a short-lived HMAC token, allowing a QR-scanned
phone to fetch `/api/playback` without an admin session. The HMAC key is random
per server process, so tokens do not survive restart.

## 7. MCP Surface

Protocol version: `2024-11-05`, JSON-RPC `2.0`.

Transports:

- `kspcam --mcp`: newline-delimited JSON-RPC on stdin/stdout;
- HTTP stateless `POST /mcp`;
- HTTP SSE `GET /mcp` plus `POST /mcp/messages?sessionId=...`.

The registry currently exposes **88 core tools** (`89` when optional live runtime extensions are active):
- Core / inventory / discovery / picture (`17`): `kspcam_list_cameras`, `kspcam_upsert_camera` (all 10 vendors + `model` field), `kspcam_delete_camera`, `kspcam_probe_camera` (persists `serialNumber` & `model`), `kspcam_apply_profile`, `kspcam_set_channel_name`, `kspcam_set_osd`, `kspcam_reboot_camera`, `kspcam_change_password`, `kspcam_scan_lan` (supports `tplink` UDP `20002` + `nmap` deduped 10-port scan), `kspcam_try_password`, `kspcam_wifi_scan`, `kspcam_get_network`, `kspcam_get_nvr_health`, `kspcam_get_recordings`, `kspcam_get_snapshot`, `kspcam_get_picture`, `kspcam_set_picture` (see `internal/mcp/tools_*.go`).
- Shared iVMS-4200 / SmartPSS config tools (`30`, working across all 10 pure-Go vendors via capability interfaces with calm unsupported/authority errors; PTZ preset ceilings: Dahua `300`, Tiandy `256`, Xiongmai/TVT/Raysharp/Uniview/TP-Link/ONVIF `255`, Hikvision `32`): record schedule, storage property/mode, audio, OSD config, privacy mask, motion, exceptions, cloud P2P, network advanced, security, zone/DST, PTZ presets, capabilities.
- SmartPSS / NVR superpower tools (`14`, working across Dahua, Xiongmai, TVT, Tiandy, Raysharp, Uniview, TP-Link, and Generic ONVIF where supported): `kspcam_get_hdd_smart`, `kspcam_get_system_telemetry`, `kspcam_get_smd`, `kspcam_set_smd`, `kspcam_get_deterrence`, `kspcam_trigger_deterrence`, `kspcam_get_imou_ptz_extras`, `kspcam_set_imou_ptz_extras`, `kspcam_get_nvr_channels_live`, `kspcam_discover_nvr_lan`, `kspcam_manage_nvr_channel`, `kspcam_query_device_logs`, `kspcam_get_users_sessions`, `kspcam_kick_session`.
- Shinobi (`9`) & RedBida (`6`) orchestration tools.

HTTP MCP auth accepts loopback bypass when configured, `X-MCP-Key`, Bearer
token, or `key`/`apiKey` query parameters. `MCPConfig.Enabled` is present in the
configuration model; route registration is currently performed by
`server.New` regardless, so treat the flag as a compatibility/configuration
surface until an explicit enforcement check is added.

## 8. Shinobi Sync Rules

`internal/shinobi` builds deterministic monitor IDs from host/port or NVR
channel. `SyncToShinobi` creates or updates monitors only when relevant fields
changed, using vendor-specific RTSP builders (`BuildRTSPLivePath` for Tiandy,
Uniview, TP-Link, Seetong, etc. and dynamic `GetStreamUri` with `/0` fallback for
Generic ONVIF) and enforcing **G.711 zero-CPU `acodec="no"` (`streamAcodec`/`recordAcodec="no"`)**
across all 8 G.711-default vendors (`raysharp`, `xiongmai`, `tvt`, `seetong`,
`tiandy`, `uniview`, `tplink`, `onvif`). `SyncFromShinobi` / `internal/importer`
parses `AutoHost`, detects vendor in strict priority order (`Dahua → Raysharp →
Xiongmai → TVT → Seetong → Hikvision → Uniview → Tiandy → TP-Link → Generic ONVIF`),
preserves existing NVR links/watchdog flags, and groups multi-channel hosts.
Sync is manual; there is no background inventory-to-Shinobi reconciliation loop.

## 9. Discovery and Media Constraints

L2 broadcast/multicast discovery runs 6 probes concurrently (**ONVIF WS-Discovery**,
**Dahua DHDiscover**, **Hik SADP**, **Seetong UDP `3001`**, **Xiongmai UDP `34569`**,
and **TP-Link UDP `20002`**) and requires the same L2 broadcast domain; unknown
WS-Discovery `XAddr` devices default cleanly to `vendor: "onvif"`.
`ScanSubnet`/nmap is the routed-subnet option across 10 ports
(`80,443,2020,3001,8000,8091,34567,37777,37778,8888`) with strict ordered HTTP/HTTPS
enrichment (`Raysharp → Xiongmai → TVT → Tiandy → Seetong → Uniview → TPLink →
Generic ONVIF` last) followed by per-IP `dedupeNmapResults`. Discovery errors are
best-effort and do not discard results from other methods.

`mediaexport` uses ffmpeg, temporary files and bounded parallel RTSP chunks.
Whole-file exports are serialized process-wide to protect small deploy boxes;
chunk concurrency is separately bounded. NVR Bridge progressive CMAF-HLS
(`internal/server/bridge_hls_ingest.go`) supports native/RTSP ingest lanes across
all 10 vendors (`uniview-rtsp`, `tplink-rtsp`, `onvif-rtsp` via Profile G
`GetAuthenticatedReplayUri`, `tiandy-rtsp`, `raysharp-rtsp`, plus Hikvision/Dahua/
Xiongmai/TVT fast lanes), dropping incompatible G.711 audio in pure Go
(`AudioAACOnly: true`). MP4 exports may transcode G.711 audio to AAC; native MKV
preserves the original audio/video bitstreams.

### Realtime Live View (`internal/livehub` + `web/static/js/components/live-*.js`)

`/api/live/ws` fans out single upstream camera sessions to multiple browsers with
zero server-side transcoding across **all 10 camera vendors** (2 existing native
drivers + 8 newly added vendor realplay/livehub drivers):

| Vendor | Vendor RealPlay Driver | LiveHub Source | `meta.transport` → UI Badge |
|---|---|---|---|
| Dahua / KBVision / Imou | `internal/dahua/realplay.go` (DVRIP `:37777`/`:8888`) | `internal/livehub/source_dahua.go` | `dvrip` → `DVRIP` (RTSP fallback → `RTSP`) |
| Hikvision / EZVIZ | `internal/hik8000/realplay.go` (TCP `:8000` / TLS `:8443`) | `internal/livehub/source_hik8000.go` | `hik8000` → `Hik8000` (RTSP fallback → `RTSP`) |
| Tiandy | `internal/tiandy/realplay.go` (NVSS TCP `:3001`/`:3000`) | `internal/livehub/source_tiandy.go` | `tiandy-3001` → `NVSS 3001` (RTSP fallback → `RTSP`) |
| Xiongmai / XMEye | `internal/xiongmai/realplay.go` (Sofia TCP `:34567`) | `internal/livehub/source_xiongmai.go` | `xm-34567` → `Sofia 34567` (RTSP fallback → `RTSP`) |
| Seetong / Topsee | `internal/seetong/realplay.go` (TPS `:555` + `CTRL 1032` over `:8091`) | `internal/livehub/source_seetong.go` | `seetong-tps-555` → `TPS 555` (`seetong-rtsp` → `RTSP`) |
| Raysharp / Advantech | `internal/raysharp/realplay.go` (HTTP `/live.mp4` fMP4) | `internal/livehub/source_raysharp.go` | `raysharp-fmp4` → `Native MP4` (`raysharp-rtsp` → `RTSP`) |
| TVT / Secuvision | `internal/tvt/realplay.go` (NVMS WebSocket) | `internal/livehub/source_tvt.go` | `tvt-ws` → `NVMS WS` (`tvt-rtsp+onvif` → `ONVIF+RTSP`) |
| TP-Link VIGI & Tapo | `internal/tplink/realplay.go` (HTTP `:8800`) | `internal/livehub/source_tplink.go` | `tplink-http-8800` → `Native 8800` (`tplink-rtsp` → `RTSP`) |
| Uniview / Uniarch | `internal/uniview/realplay.go` (LAPI keyframe + RTSP) | `internal/livehub/source_uniview.go` | `uniview-rtsp+lapi` → `LAPI+RTSP` |
| Generic ONVIF | `internal/onvif/media.go` (`SetSynchronizationPoint` + `GetStreamUri`) | `internal/livehub/source_onvif.go` | `onvif-rtsp+syncpt` → `ONVIF+RTSP` |

Frontend (`web/static/js/components/live-player.js`, `live-preview.js`):
- `CONNECT_TIMEOUT_MS = 8000` tolerates cold 2–4s GOPs and native TCP handshakes over VPN/LAN while activating immediately on first media chunk.
- Automatic **MSE (`mode=fmp4`) → WebCodecs (`mode=raw`)** retry on pre-active `unsupported_codec`, `sourcebuffer_error`, or `sourcebuffer_decode_error` (when `supportsWebCodecs()` and `<canvas>` are available), falling back to Tier-3 MJPEG (`/api/live`, for `dahua`/`hikvision`/`tiandy`) or calm Vietnamese status copy only if WebCodecs also fails.
- Telemetry pill (`#cd-live-telemetry`) renders `formatTransportBadge(lastMeta.transport)` alongside codec, FPS, and transport mode (`WS` for MSE, `WC` for WebCodecs).

## 10. Tests, Builds, and Verification

Make targets:

```text
make build          # static kspcam, CGO_ENABLED=0
make test           # go test ./...
make vet            # go vet ./...
make fmt            # go fmt ./...
make build-all     # linux amd64, armv7, arm64
make build-hiksdk  # optional cgo HCNetSDK build
make docs           # regenerate help-index.json
make docs-check     # verify help coverage
```

Current verified suite (`2026-12-07`, 10-vendor pure-Go Vietnam Camera Fleet): **32/32 Go test packages PASS** (`CGO_ENABLED=0 go vet ./...`, `go test -count=1 ./...`, `-race` `0` races; `+3` new driver packages `internal/uniview`, `internal/tplink`, `internal/onvif`), **270/270 Playwright UI tests PASS** (`14` skipped, `0` failures across Desktop `1366×900` & Mobile `390×844` covering all 10 vendors, all 8 detail tabs, and `403`/`501` degraded banners), and **`docgen -check` PASS (`38` Vietnamese Help Center articles)**.

## 11. Change Navigation

| Task | Start here |
|---|---|
| Add/modify HTTP endpoint | `internal/server/server.go`, then handler in `api.go`, `api_ivms_*.go`, `api_smartpss.go`, or `api_shinobi.go` |
| Change bulk behavior | `internal/bulk/bulk.go`, `credtest.go`, `internal/camera/camera.go` |
| Add vendor operation | vendor client (`dahua`/`hik8000`/`seetong`/`xiongmai`/`tvt`/`tiandy`/`raysharp`/`uniview`/`tplink`/`onvif`), then `internal/camera/camera_ivms_types.go` adapter, then server route or MCP tool |
| Change Dahua wire behavior | `internal/dahua/dhip.go`, `dvrip_*.go`, and `docs/PROTOCOL-DAHUA.md` / `docs/SMARTPSS-DVRIP-API.md` |
| Change Hikvision / EZVIZ | `internal/hik8000/*`, `internal/isapi/*`, `internal/hik/*`, and `docs/PROTOCOL-HIKVISION.md` / `docs/EZVIZ-IVMS-CONFIG-API.md` |
| Change Seetong / Topsee | `internal/seetong/*`, `internal/camera/seetong.go`, and `docs/PROTOCOL-SEETONG.md` / `docs/SEETONG-CONFIG-API.md` |
| Change Xiongmai / XMEye | `internal/xiongmai/*`, `internal/camera/xiongmai*.go`, and `docs/PROTOCOL-XIONGMAI.md` / `docs/XMEYE-CONFIG-API.md` |
| Change TVT / Secuvision | `internal/tvt/*`, `internal/camera/tvt*.go`, and `docs/PROTOCOL-TVT.md` / `docs/TVT-NVMS-API.md` |
| Change Tiandy | `internal/tiandy/*`, `internal/camera/tiandy*.go`, and `docs/PROTOCOL-TIANDY.md` / `docs/TIANDY-CGI-API.md` |
| Change Raysharp / Advantech | `internal/raysharp/*`, `internal/camera/raysharp*.go`, and `docs/PROTOCOL-RAYSHARP.md` / `docs/RAYSHARP-API.md` |
| Change Uniview / Uniarch | `internal/uniview/*`, `internal/camera/uniview*.go`, and `docs/PROTOCOL-UNIVIEW.md` / `docs/UNIVIEW-LAPI-API.md` |
| Change TP-Link VIGI & Tapo | `internal/tplink/*`, `internal/camera/tplink*.go`, `tplink_onvif_bridge.go`, and `docs/PROTOCOL-TPLINK.md` / `docs/TPLINK-VIGI-TAPO-API.md` |
| Change Generic ONVIF S/T/G | `internal/onvif/*`, `internal/camera/onvif*.go`, and `docs/PROTOCOL-ONVIF.md` / `docs/ONVIF-CONFIG-API.md` |
| Change inventory/config | `internal/config/config.go`, `inventory.go`, `crypto.go` |
| Add MCP tool | `internal/mcp/tools_*.go`, then `internal/mcp/*_test.go` |
| Change Bida Hub / Bida Hub MCP | `internal/bidahub/{server,mcp_keys,mcp_server,mcp_tools,ar_sso,sqlite,store}.go`, `internal/bidahub/static/*`, tests in `mcp_test.go`, and `docs/BIDAHUB-MCP.md` |
| Change Shinobi mapping/sync | `internal/shinobi/sync.go`, `client.go`, `internal/importer/shinobi.go`, tests |
| Change UI | `web/static/js/core/vendors.js`, `components/live-player.js`, `components/live-preview.js`, `views/camera-detail.js`, `detail/*.js`, matching `tests/ui/live_ws.spec.js`, `detail.spec.js` & `fixtures.js` |
| Change help content | `docs/help/*.md`, run `CGO_ENABLED=0 go run ./tools/docgen && CGO_ENABLED=0 go run ./tools/docgen -check` |

## 12. Known Documentation Drift / Follow-up

- `GEMINI.md`, `AGENTS.md` and older architecture notes still mention empty `cmd/nvrdiag` and `internal/localrecorder` directories; prefer this file and the per-vendor `*-API.md` docs.
- `MCPConfig.Enabled` is not currently enforced by route construction.
- Always validate risky write operations (e.g., storage format, safe restore, network IP change) on a single maintenance device with explicit user confirmation; see `docs/GOTCHAS.md`.
