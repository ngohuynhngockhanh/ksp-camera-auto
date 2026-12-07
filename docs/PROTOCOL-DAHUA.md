# Dahua / KBVision — DVRIP protocol (port 37777)

KBVision is a Dahua OEM: identical protocols. The forwarded "config port"
(37777 family) speaks **DVRIP**, NOT DHIP. (DHIP — magic `0x2000000044484950` —
only runs on the HTTP/HTTPS ports and TCP/5000.) Reverse-engineered from mcw0's
DahuaConsole; reference sources live in `docs-sdk/dahua/` (gitignored).

## Framing (32-byte header)

All frames: a 32-byte header + payload.

- **Login (`\xa0` request / `\xb0` response)** — binary handshake below.
- **JSON (`\xf6`)** — after login, JSON-RPC. Header:
  - `[0:4]` = `0xf6000000` (big-endian marker)
  - `[4:8]` = **chunk length** of THIS frame (LE)
  - `[8:12]` = request id (LE)
  - `[16:20]` = **total** JSON length (LE) — see multi-frame below
  - `[24:28]` = session id (LE)

> **Multi-frame (critical):** a large JSON response (e.g. an NVR's whole `Encode`
> config) is split across SEVERAL `\xf6` frames, each with its own 32-byte
> header. `header[16:20]` on the first frame is the TOTAL payload size; keep
> reading (header + chunk) frames and concatenating until you have `total` bytes.
> `header[16:20]` is a length ONLY for `\xf6` frames — on `\xb0` login frames it
> is not a length, so never apply the "too large" check there. (Both were real
> bugs — see GOTCHAS.)

## Login (two-step MD5 challenge)

1. Send realm request: header `0xa0010000` + 20×`0x00` + `0x050201010000a1aa`, no payload.
2. Device replies (`\xb0`) with text `Realm:Login to <REALM>\r\nRandom:<RANDOM>\r\n`.
   - `realm` = the full `Login to <hex>` string; `random` = the Random value.
3. Compute the login hash (verified against official Dahua NetSDK `EncryptUserNameAndPasswdForDigestLogin`):
   - `gen1` = Dahua "sofia" 8-char hash of the password (`DH_Superencipherment`: MD5 → 8-char `[0-9A-Za-z]` compressor).
   - `gen2` (`H1`) = `UPPER(MD5(user:random:UPPER(MD5(user:realm:pass))))`.
   - `gen1Challenge` (`H2`) = `UPPER(MD5(user:random:gen1))` (case-sensitive `user`).
   - `loginHash = user + "&&" + H1 + H2`.
4. Send login: header `0xa0050000` + `LE32(len(hash))` + 16×`0x00` +
   `0x050200080000a1aa`, payload = the hash string.
5. Response header: `ErrorCode` at `[8:12]` (`0x0008` = OK; `0x01 0x00` = wrong password, `0x01 0x01` = invalid username, `0x01 0x04` = account locked with optional `LockLeftTime:<seconds>\r\n` in response body), `SessionID` at `[16:20]`.

### Post-2024 DVRIP STARTTLS & Auth Forensics

- **STARTTLS upgrade on DVRIP**: Sending `hdr[1] = 0x07` (`a0 07 00 60 ... 05 02 <client> 01 00 00 a1 aa`) triggers a `0xb0` acknowledgement with `err = 0x01 0x0f`. The client then upgrades the **same** TCP socket to `TLSv1.2` and runs Step 1 (`0xa0 ... 01`) + Step 2 (`0xa0 ... 08`) inside the TLS session.
- **Remaining attempts counter (`hdr[29]` / `byLeftLogTimes`)**: On `0x01 0x00` auth-failure responses, `hdr[29]` reports the remaining login attempts before lockout (`0` once locked).
- **Anti-username-enumeration**: Post-2024 NVR firmwares return `0x01 0x00` for **both** wrong password and nonexistent/wrong-case usernames rather than distinguishing `0x01 0x01`.
- **Per-username lockout across IPs (`0x01 0x04`)**: Lockout is enforced per account username across source IPs and includes `LockLeftTime:<seconds>\r\n` (typically `LockLeftTime:1800`, 30 minutes) in the `0xb0` body. Clients must never trigger blind fallback retries after `0x01 0x00` or `0x01 0x04`.

Then all calls are JSON-RPC `{"method","params","id","session"}` over `\xf6` frames.

## Config get/set (`configManager`)

- `configManager.getConfig {name:"Encode"}` → `params.table` (array, one per channel).
- `configManager.setConfig {name:"Encode", table:[…]}` — send back the full table.
- Channel N: `table[N].MainFormat[0]` (main), `ExtraFormat[0]/[1]` (sub1/sub2).

### Field mapping (verified on live cams/NVR)
- **Resolution**: `Video.Width` / `Video.Height` (integers) + `CustomResolutionName`
  (`"WxH"`). NOT a `resolution` string. Device **errors** on unsupported values
  (code 268959743) — offer only supported resolutions.
- **Codec**: `Video.Compression` = `H.264` / `H.264H` (High) / `H.264B` (Baseline)
  / `H.265` / `MJPG`; `Video.Profile` = `Main`/`High`/`Baseline`. Unsupported
  codec is **silently ignored** (no error) → always read back to verify.
- **Smart Codec / H.265+**: SEPARATE config `SmartEncode.table[ch].Enable` (bool),
  per-channel.
- **I-frame interval (GOP)**: `Video.GOP` (integer, **frames**; verified live —
  e.g. 50/60).
- **Bitrate**: `Video.BitRate` (integer, **Kbps**) + `Video.BitRateControl` =
  `VBR`/`CBR`. Same `Encode` table as resolution/codec, so it round-trips through
  the same `getTable`/`setTable`. The device may **clamp** to a supported step —
  read back and report the accepted value rather than hard-failing.
- **Audio AAC**: `MainFormat[0].Audio.Compression = "AAC"` + `AudioEnable = true`.
- **Password change**: `userManager.modifyPassword {name, pwd, pwdOld}` (pwdOld =
  the current login credential; hash form varies by firmware).
- **Channel name**:
  `configManager.getConfig {name:"ChannelTitle"}` (or indexed `ChannelTitle[ch]`) → `table[ch].Name` (string). Same table for get/set.
- **Full OSD, Custom Titles & Watermark**:
  `configManager.getConfig {name:"VideoWidget"}` → `table[ch]` containing `ChannelTitle`, `TimeTitle` (`ShowWeek`, `EncodeBlend`, `PreviewBlend`, `Rect`), `CustomTitle[]` (`Text`, `EncodeBlend`, `PreviewBlend`, `Rect`, `TextAlign`), `Covers[]` (Privacy Mask), `FontSize` / `FontSizeExtra1` / `FontSizeScale`. All coordinates use Dahua's `0..8192` normalized canvas (`[x1, y1, x2, y2]`). Anti-tamper watermark lives in `VideoWaterMark[ch]` (`Enable`, `String`). Date/time format string lives in `Locales.TimeFormat`.
- **Snapshot (Zero-`:80` first)**:
  Primary path on **all channels (`ch >= 0`)** is pure DVRIP binary frame `0x11` (32-byte header with `payLen=40`, `hdr[28]=0x0a`; 40-byte payload with `p[0]=channel`, `p[24]=0x01`) streaming JPEG chunks in `0xbc` frames terminated by a 0-length `0xbc` frame (`internal/dahua/snapshot_dvrip.go`). Only if DVRIP snapshot fails (never on `ErrAuthFailed` / `ErrAccountLocked`) does `GetSnapshot` discover `Web.Port` and `RTSP.Port` via DVRIP before falling back to HTTP CGI (`GET http://<host>:<Web.Port>/cgi-bin/snapshot.cgi?channel=<n>`, Digest/Basic auth) and RTSP (`rtsp://<host>:<RTSP.Port>/cam/realmonitor?channel=<n+1>&subtype=1`).
- **Picture/color tuning & Zero-`:80` Video Input Caps**:
  `configManager.getConfig {name:"VideoColor"}` → `table[ch][0]` (`Brightness`/`Contrast`/`Hue`/`Saturation` `[0..100]` + `TimeSection`). `configManager.getConfig {name:"VideoInOptions"}` → `table[ch]` (`Flip`/`Mirror`/`Rotate90` `{0,1,2}`/`WhiteBalance`/`GainRed`/`GainGreen`/`GainBlue`/`Backlight`/`ExposureMode`/`ExposureSpeed`/`AntiFlicker`/`DayNightColor`/`ReferenceLevel`, plus nested `NightOptions.*`/`NormalOptions.*`). Changing `DayNightColor` also synchronizes `VideoInDayNight`, `LightGlobal`, `Lighting_V2`, and `LightingScheme` symmetrically across Dahua IPC arrays and Imou flat maps.
  `(*Client).GetVideoInputCaps(ch)` queries pure DVRIP `devVideoInput.getCapsEx({"channel":ch})` → fallback `devVideoInput.getCaps({"channel":ch})` (preserving nested sections like `LightingControl`/`VideoInColor`/`VideoImageControl` while promoting scalar leaf flags), falling back to HTTP CGI `/cgi-bin/devVideoInput.cgi?action=getCaps` on dynamically discovered `Web.Port` only when DVRIP is unavailable.
- **Network config**: `Network` and `WLan` are **object-shaped** (keyed by interface name, e.g. `eth0`; `WLan` interfaces are typically `eth2`), unlike channel-indexed array tables — handled via `getObjectTable`/`setObjectTable`.
  `Network.<iface>.{DhcpEnable,IPAddress,SubnetMask,DefaultGateway,DnsServers[0..1],MTU,PhysicalAddress}` (`Network.DefaultInterface`/`.Domain`/`.Hostname` are scalar siblings).
  `WLan.<iface>.{Enable,Encryption,KeyType,KeyID,KeyFlag,Keys[0..3],LinkMode,SSID}`. Both round-trip purely over DVRIP `configManager` without port 80. **Wi-Fi AP scan** (`GET /cgi-bin/wlan.cgi?action=scanWlanDevices`) remains CGI-only (text/plain `wlanDevice[N].{SSID,BSSID,AuthMode,LinkQuality}` over Digest auth).
- **KBVision port fallback**: some KBVision units serve DVRIP on **8888**
  instead of 37777. `camera.Open()` retries on 8888 when the configured port
  fails at the TCP-connect stage (`dahua.ErrDialUnreachable` — see
  `dhip.go`'s `Dial`), never on a login/auth failure. A successful 8888 retry
  is persisted so the management UI and later connections show/use the
  verified port directly.

---

## DVRIP JSON-RPC Error Codes & Factory Object Lifecycle

### Common Error Codes (Field-Verified)

| Code | Meaning | Behavior in `internal/dahua` |
|---:|---|---|
| `285278249` | `Authority:check failure` (non-admin account lacks privilege for table/RPC) | Wrapped as `ErrDVRIPAuthorityDenied`. On multi-table `GET`s (`GetSecurityDVRIP`, `GetUsersAndSessions`, `GetCloudP2P`, `GetNetworkAdvancedDVRIP`, `GetExceptionsDVRIP`), degrades gracefully with `AuthorityLimited=true` and populates `DeniedTables`/`DeniedMethods` instead of aborting the whole read. On writes, fails immediately without blind retries. |
| `268959743` | Invalid parameter / unsupported value | Used for unsupported encode resolutions and for NVR vs IPC `log.startFind` parameter-name detection (`StartTime` vs `BeginTime`). |

### Factory Object Lifecycle Discipline

Several DVRIP subsystems instantiate server-side stateful objects via `<module>.factory.instance`, returning an integer `objID` in `result`, followed by object-scoped RPCs (`CallObject(method, objID, params)`):

- `devStorage.factory.instance` → `devStorage.getSmartValue` / `devStorage.getDeviceInfo` / `devStorage.setDeviceFunc` → **`defer devStorage.destroy`**
- `ptz.factory.instance` → `ptz.start` / `ptz.stop` / `ptz.getPresets` → **`defer ptz.destroy`**
- `deviceDiscovery.factory.instance` → `deviceDiscovery.ipScan` → **`defer deviceDiscovery.destroy`**
- `log.factory.instance` → `log.startFind` → `log.getCount` → `log.doFind` → **`defer log.stopFind` + `log.destroy`**

Every factory caller MUST release its handle via `destroy` (and `stopFind` when a log find token was opened) to avoid exhausting the embedded device's object pool.

---

## SmartPSS Pure-Go DVRIP RPC Tables (`internal/dahua/`)

All tables below run strictly over TCP `:37777` (with `:8888` KBVision fallback) using `CGO_ENABLED=0` and lossless GET-modify-SET (`configManager.getConfig` / `configManager.setConfig`) so untouched fields and sibling channels are preserved verbatim.

### 1. Time, NTP, DST & Dynamic Service Port Discovery (`timeconfig.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `global.getCurrentTime` / `global.setCurrentTime` | `{"time": "YYYY-MM-DD HH:MM:SS"}` | Primary Zero-`:80` clock read/write. |
| `configManager` → `NTP` | Object: `Enable`, `Address`, `Port` (`123`), `UpdatePeriod` (min), `TimeZone` (index), `TimeZoneDesc` | Lossless RMW. |
| `configManager` → `Locales` | Object: `DSTEnable`, `DSTBias`/`DSTOffset`, `TimeFormat`, `DSTStart`/`DSTEnd` (`{Month,Week,Day,Hour,Minute}`) | Shared with OSD `TimeFormat`; writes preserve DST rules verbatim. |
| `netApp.adjustTimeWithNTP` | `null` | Triggers immediate on-demand NTP clock synchronization. |
| `netApp.getLastStatusWithNTP` | Response `params.Info` / `params`: `LastStatus` (bool), `Time` (string) | Reports most recent NTP sync result. |
| `configManager` → `Web` | Object: `Port` (e.g. `80`, `81`, `8080`), `Enable` | Queried via `GetWebPort()` before any HTTP CGI fallback (Zero-`:80` hardening). |

### 2. Recording Schedule, Storage Modes & HDD S.M.A.R.T. (`dvrip_record_cap.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `configManager` → `Record` (`Record[ch]`) | Array[ch]: `Enable`, `PreRecord` (sec), `MaxRecordTime`, `Redundancy`, `Stream` (`0`=Main, `1`=Sub), `Format`, `HolidayEnable`, `TimeSection[7][6]` | Per-channel recording schedule. |
| `configManager` → `RecordMode` (`RecordMode[ch]`) | Array[ch]: `Mode` (`0`=Auto/Schedule, `1`=Manual/24×7, `2`=Off), `ModeExtra1`, `ModeExtra2` | Controls continuous vs schedule vs stopped recording. |
| `configManager` → `StorageGroup` | Array or Object: `Name` (`"ReadWrite"`), `OverWrite` (bool), `FileHoldTime` | Overwrite-when-full policy. |
| `configManager` → `MediaGlobal` | Object: `PacketLength` (`1..60` min), `PacketSize`, `PacketType` | Recording segment pack length. |
| `configManager` → `StorageChannelQuota` / `StorageQuota` | Optional per-channel or global `Days`, `Bitrate`, `StreamMode`, `PicRatio`, `RecRatio` | Probed best-effort; skipped cleanly if unsupported. |
| `recordManager.getStateAll` | Response array/object per channel: `Main.{State,Flags}`, `Extra1.{State,Flags}` | Live recording state (`recording`/`true`/`manual`/`timing`). |
| `StorageDeviceManager.setWorkMode` | `{"name": "/dev/sda", "workMode": "ReadWrite"\|"ReadOnly"\|"Redundant"}` | Primary disk work-mode switcher; falls back to `devStorage.factory.instance` → `devStorage.setDeviceFunc` (`type`/`func`) + `devStorage.destroy`. |
| `StorageDeviceManager.getDeviceInfos` | Returns disk `Name`, `Module`/`Model`, `Firmware`, `SerialNo`, `BUS` (`SATA`/`MMC`), `Parent`/`WorkGroup`, `State`, `Capacity` | Primary physical HDD inventory on NVRs/XVRs. |
| `storage.getDeviceAllInfo` | Returns `info[]` with `Name`, `State`, `Detail[].{TotalBytes,UsedBytes,Type,IsError,IsNeedFormat}`, and optional `CIDInfo.{ProductName,ProductDate,Manufacturer,Serial}` | Used for SD/MMC cards and partition/capacity merge. **Imou quirk**: empty SD slot may return `result: false` with empty error message and `params.info: []` — treated as 0 disks, not an error. |
| `devStorage.factory.instance` → `devStorage.getSmartValue` → `devStorage.destroy` | `{"name": "/dev/sda"}` → ATA S.M.A.R.T. attributes (array or ID-keyed map) | Parses IDs `1` (`ReadErrorRate`), `5` (`ReallocatedSectors`), `9` (`PowerOnHours`), `194` (`Temperature_Celsius`, fallback `190` `Airflow_Temperature_Cel`), `197` (`PendingSectors`), `198` (`UncorrectableSectors`), `199` (`CRCErrors`). Supports 6-byte LE raw arrays and 48-bit packed temperature words (extracts lowest byte when `raw > 200`). |
| `devStorage.factory.instance` → `devStorage.getDeviceInfo` → `devStorage.destroy` | `{"name": "/dev/mmc0"}` → `FileSystem`, `BUS`, `Total`, `Remain` | Enriches SD/MMC slots where ATA S.M.A.R.T. is not applicable. |

### 3. Aggregated Capabilities (`dvrip_record_cap.go`)

`GetDeviceCapabilitiesDVRIP(ctx, ch)` aggregates 7 pure-DVRIP capability RPCs, skipping unavailable or authority-gated RPCs gracefully:

1. `encode.getCaps` (`{"channel": ch}`) — supported resolutions & video codecs (`H.264`, `H.264H`, `H.264B`, `H.265`, `MJPG`).
2. `encode.getSmartCaps` (`{"channel": ch}`) — Smart Codec / H.265+ capability array.
3. `devVideoInput.getCapsEx` → fallback `devVideoInput.getCaps` (`{"channel": ch}`) — WDR, HLC, SmartIR, Flip, Mirror, Rotate90, `LightingControl` light types.
4. `devAudioEncode.getTypes` (`{"channel": ch}` → fallback `null`) — supported audio codecs (`AAC`, `G.711A`, `G.711Mu`, `PCM`, `G.726`).
5. `devAudioInput.getCaps` (`{"channel": ch}`) — `Mic` / `LineIn` input counts.
6. `storage.getCaps` — storage quota capability flags.
7. `recordManager.getCaps` — `PacketLength` min/max bounds.

### 4. Audio Control & Active Deterrence (`dvrip_audio_osd.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `configManager` → `Encode[ch]` | `MainFormat[0..N].{AudioEnable, Audio.{Compression,Frequency,Bitrate\|BitRate,Depth}}`, `ExtraFormat[0].*` | Lossless RMW on audio keys ONLY — never modifies `Video` sub-object. Normalizes `G.711U` ↔ `G.711Mu`. |
| `configManager` → `AudioInputVolume` | Array of ints `[0..100]` (or `[{"Volume": n}]`) | Mic gain `[0..100]`; preserves exact wire shape on write. |
| `configManager` → `AudioOutputVolume` | Array of ints `[0..100]` (or `[{"Volume": n}]`) | Speaker volume `[0..100]`. |
| `configManager` → `AudioInDenoise` | Array[ch]: `{"enable": bool}` | **Case quirk**: Dahua/Imou firmware uses lowercase `"enable"` — preserved verbatim on RMW. |
| `configManager` → `AudioInput` | Array[ch]: `{"AudioSource": "Mic"\|"LineIn"}` | Audio input source selector. |
| `configManager` → `AudioDetect` (`AudioDetect[ch]`) | Array[ch]: `Enable`, `AnomalyDetect`, `AnomalySensitive` (`0..100`), `EventHandler` | Abnormal sound / audio anomaly detection. |
| `CoaxialControlIO.getCaps` | `{"channel": ch}` → `SupportControlSpeaker`, `SupportControlLight` (`SupportControlWhiteLight`) | Capabilities probe before triggering deterrence; degrades cleanly (`Supported=false` / `ErrDeterrenceUnsupported`) when unsupported (e.g. Imou FamA or fixed IPCs). |
| `CoaxialControlIO.getStatus` | `{"channel": ch}` → `Speaker` (`"On"\|"Off"`), `WhiteLight` (`"On"\|"Off"`) | Live deterrence actuator status. |
| `CoaxialControlIO.control` | `{"channel": ch, "info": [{"Type": 1\|2, "IO": 1\|2}]}` (fallback flat `{channel, Type, IO}`) | `Type=1` WhiteLight, `Type=2` Speaker/Siren; `IO=1` On/Trigger, `IO=2` Off/Stop. |

### 5. Full OSD, Watermark & Privacy Mask (`dvrip_audio_osd.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `configManager` → `VideoWidget` (`VideoWidget[ch]`) | `ChannelTitle.{EncodeBlend,PreviewBlend,Rect}`, `TimeTitle.{EncodeBlend,PreviewBlend,Rect,ShowWeek}`, `CustomTitle[].{Text,EncodeBlend,PreviewBlend,Rect,TextAlign}`, `FontSize`, `FontSizeExtra1`, `FontSizeScale`, `Covers[]` | Lossless RMW: OSD writes preserve `Covers[]`, `FrontColor`, `BackColor`; Privacy Mask writes preserve OSD titles and colors. |
| `configManager` → `ChannelTitle` (`ChannelTitle[ch]`) | `Name` (string) | Hardware channel title string. |
| `configManager` → `VideoWaterMark` (`VideoWaterMark[ch]`) | Array[ch] or object: `Enable` (bool), `String` (text) | Anti-tamper video watermark overlay. |
| `VideoWidget[ch].Covers[]` | 4 slots (default): `EncodeBlend`, `PreviewBlend`, `Rect: [x1,y1,x2,y2]` on `0..8192` canvas, `BackColor` | Maps `{x, y, w, h}` ↔ `[x, y, x+w, y+h]` with `EncodeBlend` and `PreviewBlend` synchronized. |

### 6. Motion Detection (18×22), SMD 4.0 & System Exceptions (`dvrip_motion_exc.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `configManager` → `MotionDetect` (`MotionDetect[ch]`) | `Enable`, `Level` (`0..6`), `DetectVersion`, `MotionDetectWindow[0].{Sensitive (0..100), Threshold (0..100), Region[18]}` (V2 fallback: top-level `Region`/`Sensitive`/`Threshold`), `EventHandler.{RecordEnable,LogEnable,BeepEnable,MailEnable,SnapshotEnable,AlarmOutEnable,VoiceEnable,LightingLink,TimeSection}` | `Region` is 18 rows × 22-bit mask (`0x3FFFFF` = full row, bit `c` = col `c`, 396 cells total). NVRs that delegate motion to IPCs (e.g. `DHI-NVR4232-4KS3`) return RPC error and degrade to `Supported=false` on GET / `ErrMotionUnsupported` on SET. |
| `configManager` → `SmartMotionDetect` / `LocalSmartMotionDetect` | Array[ch]: `Enable`, `Sensitivity` (`"Low"\|"Middle"\|"High"`), `ObjectTypes.{Human,Vehicle,Animal}` (or flat `Human`/`Vehicle`/`Animal`) | Tries `SmartMotionDetect[ch]` first, falls back to `LocalSmartMotionDetect[ch]` (Dahua NVRs). Preserves `EventHandler` and layout on RMW. |
| `configManager` → 5 Exception tables | `StorageLowSpace` (fallback `StorageNotExist`) → `diskFull`; `StorageFailure` → `diskError`; `NetAbort` → `nicBroken`; `IPConflict` → `ipConflict`; `LoginFailureAlarm` → `illAccess` | Maps `Enable` + `EventHandler.{BeepEnable,LogEnable,MailEnable,AlarmOutEnable,TipEnable}` across object or `[0]` array shapes. Missing or `285278249`-denied tables degrade cleanly (`Supported=false`). |

### 7. PTZ Presets (`1..300`) & Imou Extras (`ptz.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `ptz.factory.instance` → `ptz.start` / `ptz.stop` | `{"channel": ch, "code": code, "arg1": 0, "arg2": speedOrPreset, "arg3": 0}` | Standard motion codes (`Up`, `Down`, `Left`, `Right`, `LeftUp`, `RightUp`, `LeftDown`, `RightDown`, `ZoomTele`, `ZoomWide`, `FocusFar`, `FocusNear`, `IrisLarge`, `IrisSmall`, `PanAuto`) clamp `arg2` to `[1..8]`. Preset codes (`GotoPreset`, `SetPreset`, `ClearPreset`, optionally `"Code:<N>"`) pass `arg2 = presetNum` in **`[1..300]`** (NOT clamped to 8). |
| `ptz.factory.instance` → `ptz.getPresets` → `ptz.destroy` | `{"channel": ch}` (fallback `null`) → `presets[]` (`Index`, `Name`, `Pan`, `Tilt`, `Zoom`, `StayTime`, `Speed`, `Enable`) | Primary preset listing on Dahua NVRs and PTZ IPCs. |
| `configManager` → `LeCollectionPoint` | Full table first (flat array `[{Pan,Tilt,Zoom,...}]`, nested array, or wrapper `{Points\|CollectionPoints}`), fallback `LeCollectionPoint[ch]` | Imou consumer PTZ preset fallback when `ptz.getPresets` is absent/empty. |
| `configManager` → `LeSmartTrack` | Typically `[{"Enable": bool}]` | Imou PTZ Smart Auto-Tracking (present on Imou FamA & FamB/H2). |
| `configManager` → `LeLensMask` | Typically `{"Enable": bool}` | Imou physical lens privacy shutter / sleep mode (present on Imou FamB/H2 e.g. `IPC-A32EP-L`; absent on Imou FamA & standard Dahua — degrades with `LensMaskSupported=false`). |

### 8. Cloud/P2P, Ports/UPnP/MTU, Security & System Telemetry (`dvrip_net_sec.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `configManager` → `VSP_PaaS` | Object: `Enable`, `Online`, `DevBind`, `Type` (`"easy4ip"\|"lechange"`), `RsServerIP`, `TimeSync` | DMSS / Easy4ip / Imou Lechange Cloud. |
| `configManager` → `T2UServer` | Object: `Enable` | Legacy P2P tunnel toggle; fallback when `VSP_PaaS` absent. |
| `configManager` → `DVRIP`, `Web`, `Https`, `RTSP`, `UPnP` | `DVRIP.{TCPPort,UDPPort,MaxConnections}`; `Web.{Port,Enable}`; `Https.{Port,Enable}`; `RTSP.{Port,Enable}`; `UPnP.Enable`; `Network.<defaultIface>.MTU` (`576..9000`) | Any port change sets `RebootRecommended=true`. |
| `netApp.getUPnPStatus` (fallback `UPnPPortmap.getUPnPStatus`) | `working`/`status`, `innerIP`, `outerIP`, `portMap[]` (`ServiceName`, `Protocol`, `InnerPort`, `OuterPort`, `Status`) | Live UPnP NAT port-mapping status. |
| `configManager` → `General`, `VSP_ONVIF`, `VSP_CGI`, `SSHD`, `Telnet`, `AccessFilter` | `General.{MachineName,LockLoginEnable,LockLoginTimes (1..100),LoginFailLockTime (10..86400)}`; `VSP_ONVIF.ServiceStart`; `VSP_CGI.ServiceStart`; `SSHD.Enable`; `Telnet.Enable`; `AccessFilter.{Enable,Type}` | Non-admin `285278249` degrades per table into `AuthorityLimited=true` + `DeniedTables[]`. |
| `magicBox.getCPUUsage` | `params.usage` (or direct scalar `0..100`) | Live CPU utilization `%`. |
| `magicBox.getMemoryInfo` | `params.{total,free}` | Auto-normalizes bytes (`>= 16 MiB`), KiB (`>= 16 KiB`), or MB into `MemoryTotalMB`/`MemoryFreeMB`/`MemoryUsedMB`. |
| `magicBox.getSystemInfoNew` (fallback `magicBox.getSystemInfo`) | `processor`, `deviceType`, `hardwareVersion`, `serialNumber`, `hasRTC` | Hardware / SoC telemetry. |

### 9. NVR Channel Management & LAN Discovery (`dvrip_nvr_channels.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `LogicDeviceManager.getCameraAll` | `params.camera[]` (`Channel`/`UniqueChannel`, `DeviceID`, `Name`, `Enable`, `DeviceInfo.{Address,Port,HttpPort,RtspPort,ProtocolType,DeviceType,Vendor,UserName,PoE,PoEPort,AudioInputChannels}`) | Passwords are **explicitly stripped and never stored/returned**. Falls back to `configManager` `RemoteDevice` when unavailable (not on `285278249`). |
| `LogicDeviceManager.getCameraState` | `{"uniqueChannels": [-1]}` → `params.states[]` (`channel`, `connectionState`) | Normalized to `"Connected"` \| `"Disconnected"` \| `"Unconfigured"`. |
| `LogicDeviceManager.getVideoInputChannels` | `channelCountInfo.{CurLocal,CurRemote,MaxTotal}` | Local analog/CVI + remote IP + max channel capacity. |
| `LogicDeviceManager.addCamera` / `setCamera` | `{"cameras": [{Channel,UniqueChannel,DeviceID,Enable,DeviceInfo,VideoInputs}]}` | Falls back to `configManager` `RemoteDevice` (`uuid:System_CONFIG_NETCAMERA_INFO_<ch>`) on non-authority failure. `UpdateNVRCamera` preserves omitted fields and existing passwords. |
| `LogicDeviceManager.deleteCameraByGroup` | `{"uniqueChannels": [ch]}` | Falls back to deleting matching slot from `RemoteDevice`. |
| `deviceDiscovery.factory.instance` → `deviceDiscovery.ipScan` → `deviceDiscovery.destroy` | `{"ipBegin": "...", "ipEnd": "...", "timeout": sec}` (fallback direct `deviceDiscovery.ipScan`) | Scans the NVR's LAN subnet (auto-derived `/24` from default interface when range omitted) for IP cameras. |

### 10. Audit Logs, Users/Sessions & Safe Config Backup/Restore (`dvrip_audit_users.go`)

| RPC / Config Table | Parameters / Key Fields | Notes |
|---|---|---|
| `log.getCaps` | `caps.MaxSize` | Consumer Imou IPCs report `MaxSize == 0` (no persistent local audit log) → returns empty slice cleanly (`nil` error). |
| `log.factory.instance` → `log.startFind` → `log.getCount` → `log.doFind` → `log.stopFind` + `log.destroy` | `startFind`: `{"condition": {"StartTime": ..., "EndTime": ...}}` → **fallback `BeginTime`/`EndTime` on code `268959743`**; `doFind`: `{"token": t, "count": <=100}` | NVR requires `StartTime`/`EndTime`, some IPCs require `BeginTime`/`EndTime`. Sensitive keys (`pass`/`pwd`/`secret`/`token`) are stripped from `Detail`. |
| `userManager.getUserInfoAll` / `getGroupInfoAll` / `getActiveUserInfoAll` | Users (`Id`, `Name`, `Group`, `Memo`, `AuthorityList`, `Reserved`, `Sharable`), Groups, Active sessions (`Id`, `Name`, `Group`, `ClientAddress`, `ClientType`, `LoginTime`) | **Password hashes are never extracted or returned.** Non-admin `285278249` degrades per method (`AuthorityLimited=true`, `DeniedMethods[]`). |
| `userManager.kickOut` | `{"id": sessionID}` | Forcibly disconnects an active session (admin required). |
| `userManager.addUser` / `deleteUser` | `addUser`: `{"user": {Name,Password,Group,Memo,AuthorityList,Sharable,Reserved,AuthorityType}}`; `deleteUser`: `{"name": name}` | Tries gen2 MD5 realm hash (`passwordHash`) + `AuthorityType: "Default"` first, falling back to legacy plaintext on older firmware; never echoes credentials in errors. |
| `configManager.exportPackConfig` | `null` | Returns sanitized `ConfigBackupMetadata` (`format`, `fileName`, `sizeBytes`, `sha256`, `sections`, `exportedAt`). Raw `OpaquePayload` is marked `json:"-"` and never serialized to HTTP/MCP responses. |
| `configManager.restoreExcept` | `{"names": ["Network","WLan","DVRIP","Web","Https","RTSP","User"]}` | Selective factory reset preserving remote network access and accounts (`DefaultRestorePreserveTables`). Empty `names` list is rejected. |

Capabilities RPCs vary across firmware generations — always probe `getConfig`/read-back and handle `AuthorityLimited` / `Supported=false` degradation cleanly rather than assuming every model exposes every table.
