# KSP Camera Auto - Codebase Knowledge (verified 2026-12-07)

Tai lieu nay la ban do hien tai cua repo, duoc doi chieu tu source code va cac
test/fixture dang co. Khi tai lieu cu mau thuan voi code, uu tien code thuc te.
Chi tiet protocol va API cua tung hang nam trong `GEMINI.md`, `docs/GOTCHAS.md`,
cac tai lieu protocol (`docs/PROTOCOL-{HIKVISION,DAHUA,SEETONG,XIONGMAI,TVT,RAYSHARP}.md`),
va 5 tai lieu API cau hinh day du (`docs/EZVIZ-IVMS-CONFIG-API.md`,
`docs/SMARTPSS-DVRIP-API.md`, `docs/SEETONG-CONFIG-API.md`,
`docs/XMEYE-CONFIG-API.md`, `docs/TVT-NVMS-API.md`).

## 1. What This Repo Is

`ksp-camera-auto` (`kspcam`) la mot binary Go tinh (`CGO_ENABLED=0`) phuc vu web UI va API de:

- quan ly inventory camera/NVR da hang (**Hikvision / EZVIZ**, **Dahua / KBVision / Imou**, **Seetong / Topsee**, **Xiongmai / XMEye**, **TVT / Secuvision**, **Tiandy**, **Raysharp**);
- probe va cau hinh hang loat camera theo tung thiet bi, tuan tu;
- cau hinh chuyen sau pure-Go (Picture/ISP, Audio, Active Deterrence, OSD/Watermark/Logo, Privacy Mask 4 vung, Motion + SMD/AI, System Exceptions, Cloud P2P, Ports/UPnP/MTU, Security, Time/NTP/DST, Auto-Reboot, Record Schedule, Storage/Format/S.M.A.R.T., PTZ Presets, NVR Channels CRUD/Discover, Audit Logs, Users/Sessions, Safe Config Backup/Restore);
- xem snapshot/live, recording search va playback/export (bao gom NVR Bridge CMAF-HLS);
- discovery trong LAN (ONVIF, Dahua DHDiscover, Hik SADP, Seetong UDP `3001`, Xiongmai UDP `34569`, nmap) va import monitor tu Shinobi;
- quan ly monitor Shinobi bang REST;
- expose **88/89 MCP tools** (core + picture + 30 shared iVMS/SmartPSS + 14 NVR superpowers + Shinobi + RedBida) qua Stdio va HTTP/SSE.

Binary mac dinh duoc build hoan toan pure-Go voi `CGO_ENABLED=0` (khong can C SDK ke ca Hikvision/EZVIZ cong `8000` nho `internal/hik8000`), web assets duoc nhung qua `web/embed.go` (`33` bai Help Center). Build `-tags hiksdk` chi con la tuy chon legacy.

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
| `internal/config` | YAML defaults, inventory persistence, AES-GCM password encryption | `Config`, `Inventory`, `Device` |
| `internal/camera` | Vendor-neutral control surface, 12 shared iVMS/SmartPSS + 11 NVR superpower interfaces | `Camera`, `Profile`, `Open`, `camera_ivms_types.go` |
| `internal/bulk` | Sequential bulk execution and credential testing | `Apply`, progress events |
| `internal/server` | HTTP routes, auth, SSE, playback, NVR bridge/health/watchdog, Anti-A, Traffic | `Server.Handler()`, `api_ivms_*.go`, `api_smartpss.go` |
| `internal/dahua` | Pure-Go DVRIP (`:37777`/`:8888`) SmartPSS suite: zero-`:80` Time/Picture/Snapshot, S.M.A.R.T., NVR CRUD, Logs, Users, Multi-frame Config Backup | pure Go TCP/HTTP/RTSP |
| `internal/hik8000` | Pure-Go Hikvision / EZVIZ TCP `:8000` binary protocol (`CCDParamCfg`, iVMS-4200 22 configs, disk format `0x00030C00/01`, playback, pre-2000 stub filter) | pure Go TCP `:8000` |
| `internal/isapi` | Hikvision-compatible XML API and Digest transport (incl. `FormatHDD` & `/ISAPI/Image`) | `Transport`, `Client` |
| `internal/hik` | Adapter over `isapi` | HTTP or SDK-backed client |
| `internal/hiksdk` | Optional legacy HCNetSDK cgo transport | build tag `hiksdk` |
| `internal/seetong` | Pure-Go Seetong / Topsee (`TpseeCAM`) TCP `:8091` XML (`58 91 58 51`), UDP `:3001` discovery, RTSP `/mpeg4`/`/mpeg4cif` MD5 | pure Go TCP `:8091` / UDP `:3001` |
| `internal/xiongmai` | Pure-Go Xiongmai / XMEye dual-transport Sofia TCP `:34567` + HTTP CGI `:80`, UDP `:34569` discovery, NVR/IPC config suite | pure Go TCP `:34567` / HTTP `:80` |
| `internal/tvt` | Pure-Go TVT Digital / Secuvision (`NVMS-9000`) dual-plane HTTP XML + WebSocket config backup + ONVIF 19.6 (with Ch16/Ch04 last-channel fix) | pure Go HTTP/WS/ONVIF |
| `internal/raysharp` | Raysharp / Advantech NVR & AI IP Camera HTTP JSON API V1.0 | pure Go HTTP |
| `internal/tiandy` | Tiandy RTSP media + session-auth ISAPI config plane | pure Go |
| `internal/discovery` | ONVIF, Dahua DHDiscover, Hik SADP, Seetong UDP `3001`, Xiongmai UDP `34569`, nmap scan | `Scan`, `ScanSubnet` |
| `internal/importer` | Shinobi monitor JSON to inventory devices (auto-detects Dahua, Hikvision, Seetong `/mpeg4`, Xiongmai, TVT, Tiandy, Raysharp) | `ParseShinobi` |
| `internal/shinobi` | Shinobi REST CRUD and manual two-way sync (`acodec="no"` G.711 guard) | `Client`, `SyncReport` |
| `internal/mcp` | JSON-RPC 2.0 / MCP registry (**88/89 tools**), Stdio, HTTP/SSE | `Server`, `tools_ivms*.go`, `tools_smartpss.go` |
| `internal/redbida` | MQTT / Node-RED catalog & onboarding preset bridge | pure Go MQTT |
| `internal/traffic` | On-demand AF_PACKET raw socket `iftop`-style live bandwidth monitor (`0%` idle CPU) | pure Go |
| `internal/bidahub` | Analytics edge agent & hub ingest/realtime aggregation | pure Go |
| `internal/nvrhealth` | Recording/storage/time & HDD S.M.A.R.T. thermal health classification | report/status model |
| `internal/mediaexport` | Parallel RTSP chunk fetch + ffmpeg MP4/MKV remux | `FastMP4Range`, `FastNativeRange` |
| `web/static` | SPA HTML/CSS/JS, 33-article help bundle, timeline and QR assets | embedded by `web/embed.go` |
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
credentials, serial number, NVR fallback/link fields, `isNvr`, and watchdog/time
sync flags. IDs default to `host:port`; multi-channel Shinobi imports may use
`host:port-cN`.

## 5. Camera and Vendor Planes

### Common control flow

`camera.Open` selects the adapter by `config.Vendor`. `Camera.Probe` reads
current streams. `Camera.Apply` executes only enabled fields in `camera.Profile`
and emits one `StepResult` per action. Vendor writes are followed by read-back;
callers can distinguish exact, degraded/clamped, and failed/unchanged outcomes.

Capability interfaces keep risky or vendor-specific operations out of the base
interface: FPS, serial, picture, network/Wi-Fi, reboot, storage, remote-device
listing, auto-reboot, device time, NVR health, recording, and PTZ.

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

### Tiandy & Raysharp

- **Tiandy**: RTSP `:554` media/playback + `:8081` session-auth ISAPI config plane.
- **Raysharp**: HTTP JSON API V1.0 (`docs/PROTOCOL-RAYSHARP.md`) with AI event workspace.

## 6. HTTP Surface

Public: `/login`, `/logout`, `/healthz`.

Authenticated API families:

- inventory/import/probe: `/api/cameras*`, `/api/import`, `/api/probe`,
  `/api/fps-capability`;
- bulk/config: `/api/apply`, `/api/password`, `/api/channel-*`, `/api/osd`,
  `/api/picture`, `/api/network`, `/api/wifi*`, `/api/device-time`,
  `/api/autoreboot`, `/api/ptz`, `/api/reboot`, `/api/storage`;
- discovery: `/api/scan`, `/api/scan/try-password`;
- media: `/api/snapshot`, `/api/live`, `/api/recordings`, `/api/playback`,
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
- Core / inventory / discovery / picture (`17`): `kspcam_list_cameras`, `kspcam_upsert_camera`, `kspcam_delete_camera`, `kspcam_probe_camera`, `kspcam_apply_profile`, `kspcam_set_channel_name`, `kspcam_set_osd`, `kspcam_reboot_camera`, `kspcam_change_password`, `kspcam_scan_lan`, `kspcam_try_password`, `kspcam_wifi_scan`, `kspcam_get_network`, `kspcam_get_nvr_health`, `kspcam_get_recordings`, `kspcam_get_snapshot`, `kspcam_get_picture`, `kspcam_set_picture` (see `internal/mcp/tools_*.go`).
- Shared iVMS-4200 / SmartPSS config tools (`30`, working across Hikvision/EZVIZ, Dahua/KBVision/Imou, Seetong, Xiongmai, and TVT via capability interfaces): record schedule, storage property/mode, audio, OSD config, privacy mask, motion, exceptions, cloud P2P, network advanced, security, zone/DST, PTZ presets, capabilities.
- SmartPSS / NVR superpower tools (`14`, working across Dahua, Xiongmai, and TVT): `kspcam_get_hdd_smart`, `kspcam_get_system_telemetry`, `kspcam_get_smd`, `kspcam_set_smd`, `kspcam_get_deterrence`, `kspcam_trigger_deterrence`, `kspcam_get_imou_ptz_extras`, `kspcam_set_imou_ptz_extras`, `kspcam_get_nvr_channels_live`, `kspcam_discover_nvr_lan`, `kspcam_manage_nvr_channel`, `kspcam_query_device_logs`, `kspcam_get_users_sessions`, `kspcam_kick_session`.
- Shinobi (`9`) & RedBida (`6`) orchestration tools.

HTTP MCP auth accepts loopback bypass when configured, `X-MCP-Key`, Bearer
token, or `key`/`apiKey` query parameters. `MCPConfig.Enabled` is present in the
configuration model; route registration is currently performed by
`server.New` regardless, so treat the flag as a compatibility/configuration
surface until an explicit enforcement check is added.

## 8. Shinobi Sync Rules

`internal/shinobi` builds deterministic monitor IDs from host/port or NVR
channel. `SyncToShinobi` creates or updates monitors only when relevant fields
changed. `SyncFromShinobi` parses `AutoHost`, detects vendor from RTSP path,
preserves existing NVR links/watchdog flags, and groups multi-channel hosts.
Sync is manual; there is no background inventory-to-Shinobi reconciliation loop.

## 9. Discovery and Media Constraints

ONVIF, Dahua DHDiscover and Hik SADP require the same L2 broadcast domain.
`ScanSubnet`/nmap is the routed-subnet option and only infers open camera-like
ports. Discovery errors are best-effort and do not discard results from other
methods.

`mediaexport` uses ffmpeg, temporary files and bounded parallel RTSP chunks.
Whole-file exports are serialized process-wide to protect small deploy boxes;
chunk concurrency is separately bounded. MP4 may transcode Tiandy G.711 audio
to AAC; native MKV preserves the original audio/video bitstreams.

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

Current verified suite (`2026-12-07`, `HEAD 3b61f27`): **27/27 Go test packages PASS** (`-race` `0` races), **258/258 Playwright UI tests PASS** (`0` failures across Desktop `1366×900` & Mobile `390×844`), and **`docgen -check` PASS (`33` Vietnamese Help Center articles)**.

## 11. Change Navigation

| Task | Start here |
|---|---|
| Add/modify HTTP endpoint | `internal/server/server.go`, then handler in `api.go`, `api_ivms_*.go`, `api_smartpss.go`, or `api_shinobi.go` |
| Change bulk behavior | `internal/bulk/bulk.go`, `internal/camera/camera.go` |
| Add vendor operation | vendor client (`dahua`/`hik8000`/`seetong`/`xiongmai`/`tvt`), then `internal/camera/camera_ivms_types.go` adapter, then server route or MCP tool |
| Change Dahua wire behavior | `internal/dahua/dhip.go`, `dvrip_*.go`, and `docs/PROTOCOL-DAHUA.md` / `docs/SMARTPSS-DVRIP-API.md` |
| Change Hikvision / EZVIZ | `internal/hik8000/*`, `internal/isapi/*`, `internal/hik/*`, and `docs/PROTOCOL-HIKVISION.md` / `docs/EZVIZ-IVMS-CONFIG-API.md` |
| Change Seetong / Topsee | `internal/seetong/*`, `internal/camera/seetong.go`, and `docs/PROTOCOL-SEETONG.md` / `docs/SEETONG-CONFIG-API.md` |
| Change Xiongmai / XMEye | `internal/xiongmai/*`, `internal/camera/xiongmai*.go`, and `docs/PROTOCOL-XIONGMAI.md` / `docs/XMEYE-CONFIG-API.md` |
| Change TVT / Secuvision | `internal/tvt/*`, `internal/camera/tvt*.go`, and `docs/PROTOCOL-TVT.md` / `docs/TVT-NVMS-API.md` |
| Change inventory/config | `internal/config/config.go`, `inventory.go`, `crypto.go` |
| Add MCP tool | `internal/mcp/tools_*.go`, then `internal/mcp/*_test.go` |
| Change Shinobi mapping/sync | `internal/shinobi/sync.go`, `client.go`, tests |
| Change UI | `web/static/js/views/camera-detail.js`, `detail/*.js`, matching `tests/ui/detail.spec.js` & `fixtures.js` |
| Change help content | `docs/help/*.md`, run `CGO_ENABLED=0 go run ./tools/docgen && CGO_ENABLED=0 go run ./tools/docgen -check` |

## 12. Known Documentation Drift / Follow-up

- `GEMINI.md`, `AGENTS.md` and older architecture notes still mention empty `cmd/nvrdiag` and `internal/localrecorder` directories; prefer this file and the per-vendor `*-API.md` docs.
- `MCPConfig.Enabled` is not currently enforced by route construction.
- Always validate risky write operations (e.g., storage format, safe restore, network IP change) on a single maintenance device with explicit user confirmation; see `docs/GOTCHAS.md`.
