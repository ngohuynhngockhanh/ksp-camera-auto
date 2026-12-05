# Hikvision & EZVIZ — ISAPI (port 80) and Pure-Go SDK Protocol (port 8000 / TLS 8443)

Three transport paths exist in `kspcam`, with **zero cgo** required in default builds (`CGO_ENABLED=0` across `amd64`, `arm64`, `armv7`):
- **ISAPI over HTTP Digest (port 80)** — pure Go (`internal/isapi`), tried first when configured port is not `8000`/`8443`.
- **Pure-Go Hikvision/EZVIZ Binary SDK Protocol (port 8000 TCP / 8443 SDK-over-TLS)** — pure Go (`internal/hik8000`), used directly when configured port is `8000`/`8443`, and **automatically negotiated as fallback** when HTTP ISAPI fails with `404`/`403`/connection-refused/unreachable (never retried on `401 Unauthorized`).
- **Optional HCNetSDK cgo shim (`-tags hiksdk`)** — legacy fallback kept compiling cleanly alongside the pure-Go backend.

## Pure-Go Port 8000 / TLS 8443 (`internal/hik8000`)

### 2-Step Auth & Auto-TLS
- 2-step ephemeral RSA-1024 (with automatic `0x514` RSA-2048 retry on the same socket) + Salted SHA-256 + HMAC-MD5 / HMAC-SHA256 login (`0x10000`).
- Supports both Status `99` (RSA PKCS#1 v1.5) and Status `100` (Base64 challenge with `byIfVer=0x63`).
- `AutoTLS: true` tries plain TCP `:8000` first and falls back to SDK-over-TLS `:8443` (TLS 1.2+) only on transport/handshake failures — never on `ErrAuthFailed` / `ErrUserLocked`.
- Post-login short-link commands use 4-round AES-128 checksum (`userIndexSeed` when `bySupport4 & 0x40`, ms-tick when `SupportExt0@0x5C & 0x01`, AES-128-ECB message encryption when `bySupport7@0x50 & 0x80`).

### Dual-Path Runtime Operation (`STDXMLConfig` + Legacy Binary Commands)
Once authenticated on Port 8000/8443, `hikCamera` lazily probes `NET_DVR_STDXMLConfig` (`0x117000` `GET /ISAPI/System/deviceInfo`) once per connection:
1. **Standard Hikvision NVRs/IPCs (`STDXMLConfig` supported)**:
   - Reuses `internal/isapi` (`isapi.NewWithTransport(cli)`) verbatim over Port 8000!
   - If ISAPI snapshot fails over `STDXMLConfig`, automatically falls back to binary `CaptureJPEG` (`0x30009`).
2. **EZVIZ & Legacy IPCs (`STDXMLConfig` returns `status=13 NET_DVR_NOSUPPORT`, verified live on EZVIZ `CS-H6c-R105-1J5WF`)**:
   - **Device & Encode Probe/Apply**: `GetDeviceCfg` (`0x1110c2`) + `GetCompressCfg`/`SetCompressCfg` (`0x110040`/`0x110041`, with mandatory Host `0/1` ↔ Wire `1/3` `StreamType` remap, exact `HCNetSDK.h` resolution/fps/bitrate/codec tables plus EZVIZ 16:9 mappings `169 -> 2880x1616` & `3 -> 768x432`, and mandatory read-back verification).
   - **Channel Name & OSD**: `GetPicCfg`/`SetPicCfg` (`0x110010`/`0x110011`, 1968-byte RMW preserving untouched motion grids/masks verbatim).
   - **Snapshot & Tier-3 MJPEG Rescue**: `CaptureJPEG` (`0x30009`) returns raw JPEG bytes directly (powers both `/api/snapshot` and `/api/live` MJPEG fallback for H.265-only EZVIZ on browsers without HEVC decode).
   - **PTZ**: `PTZControl` (`0x30200`/`0x30203`, stop via `^cmd`, speed `1..7`) + `PTZPreset` (`GotoPreset`, `SetPreset`, `ClearPreset`).
   - **Picture Tuning**: `GetVideoEffect`/`SetVideoEffect` (`0x30007`/`0x30008` — Brightness/Contrast/Saturation/Hue `0..255`).
   - **Clock & NTP**: `GetTime`/`SetTime` (`0x20500`/`0x20501`) + `GetNTP`/`SetNTP` (`0x20112`/`0x20113`).
   - **Storage & Reboot**: `GetHDCfg` (`0x111050` — SD/HDD capacity & health) + `Reboot` (`0x30900`).
   - **Network Card (IPv4/Mask/Gateway/DNS/DHCP)**: `GetNetCfgV30`/`SetNetCfgV30` (`0x110000`/`0x110001`, 492B) & `GetNetCfgV50`/`SetNetCfgV50` (`0x110002`/`0x110003`, 800B) with strict **reversed-octet IPv4** wire encoding (`[D, C, B, A]`), full `Raw` RMW preservation (never clobbering `wDVRPort=8000`, `wHttpPortNo=80`, `wMTU`, `byMACAddr`, NIC1, IPv6, PPPoE, or unknown tail bytes), strict IPv4/subnet-mask pre-validation, mandatory AES-128-ECB encryption (`forceEncrypt: true`) whenever `bySupport7 & 0x80` is set, and automatic fallback from STDXML `/ISAPI/System/Network/interfaces` on `NOSUPPORT`.
   - **Wi-Fi Config, Live AP Scan, Status & RTSP Port**: `GetWiFiCfg`/`SetWiFiCfg` (`0x20141`/`0x20142`, 236B, RMW + mandatory AES-128-ECB + zero PSK exposure in GET/errors/logs), `GetAPInfoList` (`0x20140`, 1048B, up to 20 APs with signal `0..100` mapped directly to `LinkQuality`), `GetWiFiStatus` (`0x20145`, `bUseChannel=1`, 256B accepting both `BE32(256)` `[00 00 01 00]` and EZVIZ `BE16(256)+0000` `[01 00 00 00]` header variants), and `GetRTSPCfg` (`0x20C02`, 60B).

### Live Realtime Video over Port 8000 (`internal/livehub/source_hik8000.go`)
- `OpenRealPlay` opens a dedicated TCP/TLS stream socket (`0x30000` 12B/16B + `0x130000` sub-stream fallback), parses the 40-byte `IMKH` header, and demuxes both **MPEG-PS (`SysFormat == 2`)** and **Hik-RTP (`SysFormat == 4`, verified on EZVIZ `CS-H6c` H.265 + AAC-HBR)** with optional 3-round/10-round AES stream decryption and `0x30006` heartbeats.
- `/api/live/ws` dispatches `VendorHikvision`:
  - `port == 8000 || port == 8443`: tries `livehub.NewHik8000Source` first, falling back to RTSP `:554`.
  - Other ports (e.g. `port: 80`): tries RTSP `:554` first, falling back automatically to `livehub.NewHik8000Source` on Port `8000` (`AutoTLS: true`).
- SADP discovery (`internal/discovery/sadp.go`) parses `<CommandPort>`, `<SDKServerStatus>`, `<SDKOverTLSServerStatus>`, `<SDKOverTLSPort>`, `<DeviceSN>`, `<DeviceDescription>` and sets `Port: 8000` (or `8443`) for EZVIZ `CS-*` models automatically.

## ISAPI basics

- HTTP **Digest** auth (MD5, qop=auth); Go stdlib has no client → `internal/isapi/digest.go`.
- Channel id = `channelNo*100 + streamType`: `101` main, `102` sub. On an NVR,
  cameras appear as `101, 201, …, 801`. Read them all in ONE call:
  `GET /ISAPI/Streaming/channels` → `StreamingChannelList`.
- State-changing PUT returns `<ResponseStatus><statusCode>1` on success.

### GET-modify-PUT must preserve the FULL document
Real cameras/NVRs reject a trimmed re-marshalled `StreamingChannel` with
`statusCode 4 "Invalid XML Content"`. So the setters do **raw-XML mutation**: GET
the full doc, replace only the target tag values, PUT the whole doc back.

### Field mapping
- **Resolution**: `videoResolutionWidth` / `videoResolutionHeight`; `maxFrameRate`
  is **fps×100** (2500 = 25fps). NVR pass-through channels report `maxFrameRate=0`
  ("theo nguồn").
- **Codec**: `videoCodecType` = `H.264` / `H.265` / `MJPEG`.
- **Smart Codec (H.264+/H.265+)**: TWO conventions — support both:
  1. **Inline** `<Video><SmartCodec><enabled>true</enabled></SmartCodec>` in the
     StreamingChannel doc. **Preferred** — many cameras/NVR channels REJECT the
     sub-resource with `Invalid Operation`.
  2. Standalone `PUT /ISAPI/Streaming/channels/<id>/smartCodec`. Fallback only.
  H.265+ requires the base codec to be H.265 first.
- **I-frame interval (GOP)**: `<Video><GovLength>` in **frames** (verified live).
  Some firmware exposes `<keyFrameInterval>` instead — often in **ms**, so
  convert `frames→ms = gop*1000/fps` (fps = `maxFrameRate`/100); `gopEdits`
  prefers `GovLength` when both exist.
- **Bitrate**: `<Video>` children — `<videoQualityControlType>` = `VBR`/`CBR`
  (case-sensitive; some firmware serves lowercase `vbr`/`cbr` and rejects the
  wrong case, so mode writes match the device's current casing). VBR cap =
  `<vbrUpperCap>` (Kbps), floor `<vbrLowerCap>`; CBR target = `<constantBitRate>`.
  **When Smart Codec (H.264+/H.265+) is ON the device treats the configured
  bitrate as AVERAGE** — write `<vbrAverageCap>` if present, else fall back to
  `<vbrUpperCap>`/`<constantBitRate>`. Read-back (`bitrateFromVideo`) mirrors the
  same precedence so verify doesn't false-fail.
- **Audio AAC**: `<Audio><audioCompressionType>AAC</audioCompressionType>`.
- **Password change**: `PUT /ISAPI/Security/users/<id>` (id 1 = admin) with
  `<User><id>1</id><userName>…</userName><password>…</password></User>`.
- **Channel name** (⚠ write path not live-verified): `<channelName>` inside the
  StreamingChannel doc — already a struct field (`ChannelName`), just wasn't
  read/written for this purpose before. Same `mutateStreamChannelStrict`
  pattern as GOP/bitrate.
- **Snapshot**: `GET /ISAPI/Streaming/channels/<id>/picture` → raw JPEG bytes,
  no XML envelope. Confirmed by this repo's own
  `docs-sdk/hikvision/hikvision-best-practices-README.md`; not tested live in
  this codebase (the live test camera here is SDK-8000-only).
- **OSD text overlay** (⚠ entirely unverified, see `docs/GOTCHAS.md`):
  `GET/PUT /ISAPI/System/Video/inputs/channels/<id>/overlays` (note: `<id>` here
  is the native channel number, NOT the compound streaming-channel id) →
  `<VideoOverlay><TextOverlayList><TextOverlay><id>/<enabled>/<displayText></TextOverlay>…`.
  Standard Hikvision ISAPI convention from general domain knowledge, not
  confirmed against a live device or any reference doc in this repo.

## HCNetSDK on 8000 (the `hiksdk` build)

The 8000 protocol is closed and **cannot be black-box cloned**: it is silent to
probes and its handshake is encrypted (the SDK bundles libcrypto/ssl). Verified
live against a DS-7108NI-Q1/M NVR.

**Solution:** optional cgo backend `internal/hiksdk` (build tag `hiksdk`):
- A C++ shim exposes plain-C `hik_login`/`hik_stdxml` over the C++ `HCNetSDK.h`.
- `NET_DVR_Login_V30` on 8000 → `NET_DVR_STDXMLConfig` carries ISAPI XML.
- `internal/isapi` was refactored to a pluggable `Transport`; the SDK session
  implements it, so ALL the ISAPI get/set logic is reused unchanged.
- GET → the SDK out-buffer; PUT → the SDK status-buffer (the ResponseStatus).

Build/run:
```bash
make build-hiksdk HIKSDK=/path/to/HCNetSDK   # dir with incEn/ and lib/
KSPCAM_HIKSDK_PATH=<HIKSDK>/lib ./kspcam-hiksdk --addr 0.0.0.0:2028
```
The SDK is downloaded from Hikvision's official site (Akamai bot-protected → must
be fetched via a browser, not curl) into `docs-sdk/` (gitignored, never committed).
Dev oracle: `tools/hik-oracle/` (links the SDK to study/prove the 8000 path).
