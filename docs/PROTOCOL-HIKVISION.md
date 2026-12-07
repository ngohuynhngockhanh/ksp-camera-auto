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
2. **EZVIZ & Legacy IPCs (`STDXMLConfig` returns `status=13 NET_DVR_NOSUPPORT`, verified live across 4 EZVIZ `V5.3.8` SKUs: `CS-TY1-R101-1G2WF`, `CS-H6c-R105-1L3WF`, `CS-TY2-B0-1G2WF`, `CS-H6c-R105-1J5WF`)**:
   - **Device Identity & Overwrite Flag**: `GetDeviceCfg` / `GetDeviceCfgV40Full` / `SetDeviceCfgV40` (`0x1110C2`/`0x1110C3`, `180B = 0xB4`, `BE32`, `ch=0`, lossless RMW on `DeviceName@0x04..0x23` and `dwRecycleRecord@0x28..0x2B`).
   - **Video & Stream Audio Encode**: `GetCompressCfgV30`/`SetCompressCfgV30` (`0x110040`/`0x110041`, `116B = 0x74`, with mandatory Host `0/1` ↔ Wire `1/3` `StreamType` remap, exact `HCNetSDK.h` resolution/fps/bitrate/codec tables plus EZVIZ 16:9 mappings `169 -> 2880x1616` & `3 -> 768x432`, `StreamAudioSettings` helper for main/sub audio enable + `G.711U`/`G.711A`/`AAC` codec + `PicQuality` + `Complexity`, and mandatory read-back verification).
   - **Full Picture / Color / ISP Tuning**: `GetCCDParamCfg`/`SetCCDParamCfg` (`0x111096`/`0x111095`, `152B = 0x98`, true `0..100` ISP registers for Brightness/Contrast/Sharpness/Saturation/Hue, `Mirror` `0..3` including 180° ceiling flip, Day/Night ICR, WDR, BLC, HLC, SmartIR, White Balance, 3D DNR, 50/60Hz Anti-Flicker, Exposure/Gain) + `CCDParamCfgEx` (`0x111098`/`0x111097`, `496B = 0x1F0`, standard Hikvision IPCs with `Support6 & 0x80`). Legacy `GetVideoEffect`/`SetVideoEffect` (`0x30007`/`0x30008`, `4B`) is kept **only as a last-resort fallback** because live EZVIZ hardware proved it is a lossy 10-step LUT projection (`[0,25,50,75,100,128,160,192,224,255]`) of the real `0..100` ISP registers (factory `50/100` reads back as `100/255`, and `18..19/100` crushes to `0`). HTTP `:80` / `STDXMLConfig` Hikvision devices use `/ISAPI/Image/channels/{ch}`.
   - **Recording Schedule, Disk Quota, SD Property, Format & Live WorkState**: `GetRecordCfgV30`/`SetRecordCfgV30` (`0x110020`/`0x110021`, `508B = 0x1FC`, 7×8 schedule switching 24/7 Continuous `type=0` vs EZVIZ Event `type=13` vs Off, `audioRec`, `preRecord`, `recordDelay`), `GetHDCfg`/`SetHDCfg` (`0x111050`/`0x111051`, `4760B = 0x1298`, SD/HDD capacity, health & R/W vs R/O `byHDAttr`), `FormatDisk`/`FormatDiskV50` (`0x30C00`/`0x30C01`, long-link streamed progress), `GetDiskQuotaCfg`/`SetDiskQuotaCfg` (`0x111161`/`0x111162`, `160B = 0xA0`, picture vs video ratio `%`), and `GetWorkStateV30` (`0x111070`, `11704B = 0x2DB8`, no `dwSize` header — live recording flag, bitrate, client links, disk space).
   - **Audio, Talk Codec & EZVIZ Alarm Sound**: `GetAudioInputCfg`/`SetAudioInputCfg` (`0x113201`/`0x113202`, `8B` no `dwSize` — MicIn/LineIn, mic volume `0..100`, noise filter), `GetAudioOutVolume`/`SetAudioOutVolume` (`0x113026`/`0x113027`, `68B = 0x44`, **BE16 header** — speaker volume `0..100`), `GetAudioTalkCodec`/`SetAudioTalkCodec` (`0x110042`/`0x110043`, `8B` no `dwSize` — two-way voice talk codec), and `GetAlarmSoundMode`/`SetAlarmSoundMode` (`0x120007`/`0x120006`, `24B = 0x18`, **BE16 header** — `0=Hint/Beep`, `1=Alarm/Siren`, `2=Mute`).
   - **Full OSD, EZVIZ Watermark Logo, Privacy Mask & 22×18 Motion Detection**: `GetPicCfgFull`/`SetPicCfgFull` (`0x110010`/`0x110011`, `1968B = 0x7B0`, lossless RMW exposing Channel Name + coordinates, Date/Time OSD + format/12h/week, 4-zone Privacy Mask on `704×576` canvas, and 22×18 LSB-first bit-packed Motion Detection grid/sensitivity/7×8 schedule/linkages) + `GetLogoOverlayCfg`/`SetLogoOverlayCfg` (`0x113023`/`0x113024`, `36B = 0x24`, EZVIZ watermark logo toggle).
   - **Snapshot & Tier-3 MJPEG Rescue**: `CaptureJPEG` (`0x30009`) returns raw JPEG bytes directly (powers both `/api/snapshot` and `/api/live` MJPEG fallback for H.265-only EZVIZ on browsers without HEVC decode).
   - **PTZ & Presets**: `PTZControl` (`0x30200`/`0x30203`, stop via `^cmd`, speed `1..7`) + `PTZPreset` (`0x30200` `SetPreset=8`, `ClearPreset=9`, `GotoPreset=39` for presets `1..32`).
   - **Clock, NTP & Timezone/DST**: `GetTime`/`SetTime` (`0x20500`/`0x20501`), `GetNTP`/`SetNTP` (`0x20112`/`0x20113`), and `GetZoneAndDSTCfg`/`SetZoneAndDSTCfg` (`0x090009`/`0x09000A`, `68B = 0x44`, timezone index e.g. `26 = UTC+07:00` + DST schedule).
   - **Network Card (IPv4/Mask/Gateway/DNS/DHCP, Ports & MTU)**: `GetNetCfgV30`/`SetNetCfgV30` (`0x110000`/`0x110001`, `492B`) & `GetNetCfgV50`/`SetNetCfgV50` (`0x110002`/`0x110003`, `800B`) with strict **reversed-octet IPv4** wire encoding (`[D, C, B, A]`), full `Raw` RMW preservation (preserving `wDVRPort=8000`, `wHttpPortNo=80`, `wMTU`, `byMACAddr`, NIC1, IPv6, PPPoE, and tail bytes), strict IPv4/subnet-mask pre-validation, `NetPortsMTU` selective updater (`HTTPPort`, `SDKPort`, `MTU` `[500..9676]`), and `GetRTSPCfg`/`SetRTSPCfg` (`0x020C02`/`0x020C03`, `60B`).
   - **Wi-Fi, UPnP/NAT & EZVIZ Cloud**: `GetWiFiCfg`/`SetWiFiCfg` (`0x20141`/`0x20142`, `236B`, RMW + `forceEncrypt=true` + zero PSK exposure + `CloseWiFi`), `GetAPInfoList` (`0x20140`, `1048B`, up to 20 APs), `GetWiFiStatus` (`0x20145`, `256B`, **BE16 header**), `GetNATCfg`/`SetNATCfg` (`0x11610B`/`0x11610C`, `240B = 0xF0`, UPnP & NAT port mappings), and `GetEzvizAccessCfg`/`SetEzvizAccessCfg` (`0x113420`/`0x113421`, `516B = 0x204`, **BE16 header** + **`forceEncrypt=true`** + zero raw verification code exposure).
   - **Security Hardening, Exceptions & Dynamic Capabilities XML**: `GetSecurityCfg`/`SetSecurityCfg` (`0x02000B`/`0x02000C`, `40B = 0x28`, **BE16 header**, **`ch >= 1` REQUIRED**, inverted `byIllegalLoginLock` polarity), `GetExceptionCfgV30`/`SetExceptionCfgV30` (`0x110120`/`0x110121`, `644B = 0x284`, 32×20B slots), `GetDeviceAbility` (`0x011000`, safe types `t=1,2,3,5,8,0x0d,0x11`, **never `t=7`**), and `Reboot` (`0x30900`).

> For the full REST API JSON contract, MCP AI tool catalog, and operator Web UI walkthrough covering all 22 capabilities, see [`docs/EZVIZ-IVMS-CONFIG-API.md`](EZVIZ-IVMS-CONFIG-API.md).

### Critical Binary Protocol Invariants (HCNetSDK v6.1.9.4 + Live EZVIZ `V5.3.8`)

Disassembly of HCNetSDK `v6.1.9.4` (`libHCGeneralCfgMgr.so`, `libHCCoreDevCfg.so`, `libHCPlayBack.so`, `libHCCore.so`) and live verification across 4 EZVIZ `V5.3.8` models (`devVer=0x05003d16`, `devType=31`, `Support0=0x80`, `Support1=0x61`, `Support2=0x02`, `Support4=0x45`, `Support6=0x00`, `Support7=0x02|0x03`, `msgEncrypt=false`, `msTick=false`) established five mandatory wire invariants:

1. **`BE16 wSize` Wire Header Rule (NEVER send `BE32` on these structs!)**:
   Seven wire structs pack `BE16(size)` at bytes `[0:2]` followed by `0x00, 0x00` at `[2:4]` (SDK `HPR_Htons`/`HPR_Ntohs`, where `size = BE16(b[0:2]) + b[3]*0xFFFF`). Sending standard `BE32(size)` (`[00 00 hi lo]`) on SET fails on firmware:
   - `0x113026`/`0x113027` (`INTER_AUDIOOUT_VOLUME`, `68B = 0x0044`)
   - `0x113420`/`0x113421` (`INTER_EZVIZ_ACCESS_CFG`, `516B = 0x0204`)
   - `0x120007`/`0x120006` (`INTER_ALARMSOUNDMODE_CFG`, `24B = 0x0018`)
   - `0x02000B`/`0x02000C` (`INTER_SECURITY_CFG`, `40B = 0x0028`)
   - `0x120004` (`GET_SECURITYMODE`, `24B = 0x0018`, sensitive — never log `szRandCode`)
   - `0x020145` (`_INTER_WIFI_STATUS`, `256B = 0x0100`; parser accepts both `BE16` and `BE32` variants)
   - `0x030C01` (`INTER_FORMAT_HDD` request for `FormatDiskV50`, `48B = 0x0030`)
   All other binary config structs use standard `BE32(dwSize)`, except 8B structs (`0x113201`/`02` `AUDIO_INPUT`, `0x110042`/`43` `COMPRESSCFG_AUD`) and `0x111070` (`WORKSTATE_V30`, `11704B`) which have **no** size header.

2. **`forceEncrypt=true` Whitelist (`DetermineEncryptEnableFlag`)**:
   On EZVIZ `V5.3.8`, `bySupport7 & 0x80 == 0` (`msgEncrypt=false`), so ordinary commands run unencrypted. Per `libHCCoreDevCfg.so:DetermineEncryptEnableFlag`, **only** the following binary config opcodes require `forceEncrypt: true` (AES-128-ECB payload encryption):
   - `0x113420` / `0x113421` (`EZVIZ_ACCESS_CFG` GET **and** SET)
   - `0x020141` / `0x020142` (`WIFI_CFG` GET **and** SET)
   - `0x110000`..`0x110003` (`NETCFG_V30` / `NETCFG_V50` — `0x110000` GET requires `forceEncrypt: true`; `0x110001` SET encrypts when `msgEncrypt=true` and runs unencrypted on EZVIZ when `msgEncrypt=false`)
   All other binary config opcodes (`RECORDCFG_V30`, `CCDPARAMCFG`, `PICCFG_V30`, `COMPRESSCFG_V30`, `AUDIO_INPUT`, `AUDIOOUT_VOLUME`, `ALARMSOUNDMODE`, `LOGO_OVERLAYCFG`, `NAT_CFG`, `ZONEANDDST`, `SECURITY_CFG`, `EXCEPTIONCFG_V30`, `GetDeviceAbility`, `FormatDisk`) run **unencrypted** on EZVIZ (`forceEncrypt: false`).

3. **`CCDParamCfg` (`0x111096`/`0x111095`) `Support2 & 0x08` Framing & `Support6 & 0x80` Ex Gating**:
   Verified from `libHCGeneralCfgMgr.so:ConfigDevAdvancedCfg` and `libHCCore.so`:
   - Check `DeviceInfo.Support6 & 0x80`: only try `CCDParamCfgEx` (`0x111098`/`0x111097`, `496B = 0x1F0`, always prepends `BE32(ch)`, ext block at `0x98..0x9B` carries `BE16(0x0158), 0, 0`) when bit 7 is set (standard Hikvision IPCs; `0` on EZVIZ), falling back to `0x111096`/`0x111095` on `status=13`.
   - For `CCDParamCfg` (`0x111096`/`0x111095`, `152B = 0x98`, `forceEncrypt=false`), **MUST check `DeviceInfo.Support2 & 0x08`**:
     - When `(Support2 & 0x08) == 0` (**all EZVIZ models**): **DO NOT prepend 4B channel!** GET payload = `nil` (`0B`); SET payload = raw `152B` (`[BE32(0x98), ...]`). Prepending `BE32(1)` shifts the struct by 4 bytes and corrupts/fails the write.
     - When `(Support2 & 0x08) != 0` (multi-channel/newer Hikvision): GET payload = `BE32(ch)` (`4B`); SET payload = `BE32(ch) || 152B` (`156B`).

4. **Channel Prefix & Special Field Quirks**:
   - `SECURITY_CFG` (`0x02000B`/`0x02000C`): **`ch >= 1` (`BE32(1)`) is REQUIRED** on both GET and SET (`nil` returns `status=7 NET_DVR_CHANNEL_ERROR`). Byte `0x0B` (`byIllegalLoginLock`) has **inverted polarity** per `HCNetSDK.h`: `0 = Enabled/Open (default)`, `1 = Disabled/Close`.
   - `EZVIZ_ACCESS_CFG` (`0x113421` SET): SDK `ConvertEZVIZAccessCfg` sets byte `0x47` (`byRes1`) to `0xFF` on SET. Bytes `0x48..0x67` (`byVerificationCode[32]`) and `0x6C..0xAB` (`byOperateCode[64]`) are **sensitive** — preserve via `Raw` only, never log or return in JSON (`HasVerifCode bool` only).
   - `RECORDCFG_V30` (`0x110020`/`0x110021`): Host `RecordSchedTypeSmart = 6` remaps to/from wire `0x09` (`libHCPlayBack.so:ConV30RecordCfg`). Factory EZVIZ ships with `allDay=false` and `seg[0] = 00:00-24:00 type=13` (EZVIZ Event-only, **not** `type=0` 24/7 Continuous).
   - `PICCFG_V30` (`0x110010`/`0x110011`, `1968B`): Motion guard-time schedule `struAlarmTime[7][8]` sits at **`0x578..0x657`** (16B `RelAlarmOut` + pad after `0x568`), NOT `0x570`; verified in `g_fConV30PicCfg`. Privacy mask coordinates clamp to `704×576` (`X+W <= 704`, `Y+H <= 576`).
   - `FormatDisk` (`0x30C00` / `0x30C01`): Dedicated long-link socket (same chunk framing as playback). Uses `FormatDiskV50` (`0x30C01`, `48B BE16(0x0030)` + `BE32(diskNo)` + network-order locate IP) when `DeviceInfo.SupportExt[8] & 0x80 != 0` (login wire offset `0x64` bit 7), falling back to legacy `FormatDisk` (`0x30C00`, `BE32(diskNo)`) on `status=6/13/14`. Progress chunks: `0x1C` (`BE32(disk), BE32(percent)`), `0x1D` success, `0x0C` no disk, `0x10` disk error / write-protect.

5. **Avoid `GetDeviceAbility` (`0x011000`) `abilityType = 7`**:
   `t=7` (`DEVICE_RAID_ABILITY` / `ABILITY_IPC_FRONT_V20`) returns `status=1000` and drops the active TCP session on `CS-H6c-R105-1J5WF`. `hik8000.Client.GetDeviceAbility` locally blocks `t=7` (`ErrUnsafeAbilityType`) before dialing. Safe verified ability types across all 4 EZVIZ SKUs: `t=1` (`BasicCapability`), `t=2` (`NetworkSetting`), `t=3`/`t=8` (`AudioVideoCompressInfo`), `t=5` (`CAMERAPARA`), `t=0x0D` (`NetAppAbility`), `t=0x11` (`EventAbility` & `PTZAbility`).

### Verified Port 8000 Binary Configuration Matrix (EZVIZ `V5.3.8`)

| Feature | GET / SET Opcodes | Wire Size | Size Header | Channel Prefix | `forceEncrypt` | Go Implementation (`internal/hik8000`) |
|---|---|---:|---|---|---|---|
| Device Info / Name / SD Overwrite | `0x1110C2` / `0x1110C3` | `180B` (`0xB4`) | `BE32` | `ch=0` (none) | `false` | `binary_cfg.go`, `binary_record.go` |
| Video & Stream Audio Encode | `0x110040` / `0x110041` | `116B` (`0x74`) | `BE32` | `ch=1` | `false` | `binary_cfg.go`, `binary_audio.go` |
| Picture / Color / ISP (`CCDParamCfg`) | `0x111096` / `0x111095` | `152B` (`0x98`) | `BE32` | `Support2 & 0x08` (`none` on EZVIZ) | `false` | `binary_ccd.go` |
| Picture Ex (`CCDParamCfgEx`, Hik IPC) | `0x111098` / `0x111097` | `496B` (`0x1F0`) | `BE32` + `BE16@0x98` | `ch=1` (`Support6 & 0x80`) | `false` | `binary_ccd.go` |
| Recording Schedule (`RECORDCFG_V30`) | `0x110020` / `0x110021` | `508B` (`0x1FC`) | `BE32` | `ch=1` | `false` | `binary_record.go` |
| Storage List & R/W Property (`HDCFG`) | `0x111050` / `0x111051` | `4760B` (`0x1298`) | `BE32` | `ch=0` (none) | `false` | `binary_cfg.go`, `binary_record.go` |
| Format SD / HDD (`FormatDisk` / `V50`) | `0x030C00` / `0x030C01` | `4B` / `48B` | none / **`BE16`** | long-link `diskNo` | `false` | `binary_format.go` |
| SD Picture/Video Quota (`DISK_QUOTA`) | `0x111161` / `0x111162` | `160B` (`0xA0`) | `BE32` | `ch=1` | `false` | `binary_record.go` |
| Live Recording Health (`WORKSTATE_V30`) | `0x111070` (RO) | `11704B` (`0x2DB8`) | **none** | `ch=0` (none) | `false` | `binary_record.go` |
| Mic Volume & Noise Filter (`AUDIO_INPUT`) | `0x113201` / `0x113202` | `8B` | **none** | `ch=1` | `false` | `binary_audio.go` |
| Speaker Volume (`AUDIOOUT_VOLUME`) | `0x113026` / `0x113027` | `68B` (`0x44`) | **`BE16`** | `ch=1` | `false` | `binary_audio.go` |
| Two-Way Talk Codec (`COMPRESSCFG_AUD`) | `0x110042` / `0x110043` | `8B` | **none** | `ch=0` (none) | `false` | `binary_audio.go` |
| EZVIZ Alarm Sound (`ALARMSOUNDMODE`) | `0x120007` / `0x120006` | `24B` (`0x18`) | **`BE16`** | `ch=1` | `false` | `binary_audio.go` |
| Full OSD, Privacy Mask, Motion (`PICCFG`) | `0x110010` / `0x110011` | `1968B` (`0x7B0`) | `BE32` | `ch=1` | `false` | `binary_osd_event.go` |
| EZVIZ Watermark Logo (`LOGO_OVERLAY`) | `0x113023` / `0x113024` | `36B` (`0x24`) | `BE32` | `ch=1` | `false` | `binary_osd_event.go` |
| EZVIZ / Hik-Connect Cloud (`EZVIZ_ACCESS`) | `0x113420` / `0x113421` | `516B` (`0x204`) | **`BE16`** | `ch=1` | **`true`** | `binary_net_sec.go` |
| Network IPv4 / Ports / MTU (`NETCFG_V30`) | `0x110000` / `0x110001` | `492B` (`0x1EC`) | `BE32` | `ch=0` (none) | **`true`** (GET) | `network.go`, `binary_net_sec.go` |
| RTSP Port (`RTSPCFG`) | `0x020C02` / `0x020C03` | `60B` (`0x3C`) | `BE32` | `ch=0` (none) | `false` | `network.go`, `binary_net_sec.go` |
| UPnP / NAT Mapping (`NAT_CFG`) | `0x11610B` / `0x11610C` | `240B` (`0xF0`) | `BE32` | `ch=0` (none) | `false` | `binary_net_sec.go` |
| Wi-Fi Scan / Config / Status | `0x020140`..`42`, `0x020145` | `1048B`/`236B`/`256B` | `BE32` / **`BE16`** (`45`) | `ch=0` / `ch=1` (`45`) | **`true`** (`41`/`42`) | `network.go` |
| Device Time & NTP | `0x020500`/`01`, `0x020112`/`13` | `28B` / `80B` | none / `BE32` | `ch=0` (none) | `false` | `binary_cfg.go` |
| Timezone & DST (`ZONEANDDST`) | `0x090009` / `0x09000A` | `68B` (`0x44`) | `BE32` | `ch=0` (none) | `false` | `binary_net_sec.go` |
| Security Hardening (`SECURITY_CFG`) | `0x02000B` / `0x02000C` | `40B` (`0x28`) | **`BE16`** | **`ch=1` REQUIRED** | `false` | `binary_net_sec.go` |
| Exception Linkages (`EXCEPTIONCFG_V30`) | `0x110120` / `0x110121` | `644B` (`0x284`) | `BE32` | `ch=0` (none) | `false` | `binary_net_sec.go` |
| Dynamic Capabilities XML (`GetAbility`) | `0x011000` (RO) | XML | `BE32(type)` + XML | none (**block `t=7`**) | `false` | `binary_ability.go` |
| PTZ Move & Presets (`1..32`) / Reboot | `0x030200`/`03`, `0x030900` | `8B`/`12B` / `0B` | none | `ch=1` / none | `false` | `binary_cfg.go` |

### Tier 3 — Confirmed Unsupported (`status=13 NET_DVR_NOSUPPORT`) on EZVIZ `V5.3.8`

Empirically verified across all 4 EZVIZ models (`CS-TY1-R101-1G2WF`, `CS-H6c-R105-1L3WF`, `CS-TY2-B0-1G2WF`, `CS-H6c-R105-1J5WF`). Do not probe these opcodes on EZVIZ `:8000` firmware:
- **STDXML / ISAPI-over-8000**: `0x117000..0x117003` (including `SUPPLEMENTLIGHT` `3728` and all `/ISAPI/*` paths)
- **Recording / Storage V40+**: `0x110022` (`RECORDCFG_V40`), `0x020220` (`RECORDCFG_V1`), `0x116119` (`HDCFG_V40`), `0x113106` (`HDCFG_V50`), `0x116288` (`HD_STATUS`), `0x111052` (`HDGROUP_CFG`), `0x111142` (`HOLIDAY_RECORD`), `0x106301` (`RECORD_PACK`), `0x116013` (`RECORD_CHANNEL_INFO`), `0x040000` (`WORKSTATE_V1`)
- **Audio (NVR/Justice variants)**: `0x116168`/`0x11616A`/`0x11616B` (`AUDIOIN/OUT_VOLUME_CFG`), `0x116309` (`VIDEO_AUDIOIN_CFG`)
- **Display / ISP**: `0x110012` (`PICCFG_V40`), `0x020234` (`SHOWSTRING_V1`), `0x11305A` (`PRIVACY_MASKS_ENABLECFG`), `0x113207` (`CORRIDOR_MODE`), `0x113007` (`DEHAZE`), `0x111098` (`CCDPARAMCFG_EX`), `0x113041` (`ISPCameraParamCfg`), `0x111166` (`VideoInputEffect`), `0x126018` (`WDRCfg`). *(Note: `0x113309` `GetAEModeCfg`, `0x113303` `GetLowLightCfg`, `0x030292` `GET_PTZPOS`, and `0x110130` `SHOWSTRING_V30` with `<ShowStringNumber>0</ShowStringNumber>` return zero/empty stubs.)*
- **Network / Services**: `0x110002` (`NETCFG_V50`), `0x020108` (`NETCFG_OTHER`), `0x116151` (`CLOUD_STORAGE_CFG`), `0x020110` (`NETAPPCFG`), `0x02011A` (`DDNSCFG_EX`), `0x090400` (`EMAILPARACFG`), `0x020002` (`FTPCFG`), `0x113043` (`DEVSERVER_CFG` — LED/IR/Sleep), `0x113021` (`IPADDR_FILTERCFG`); `0x020143` (`WIFI_WORKMODE`) returns an empty `0B` stub
- **Maintenance / Users / Password**: `0x1119D5` (`AUTO_REBOOT_CFG`), `0x020900` (`EXCEPTIONCFG_V1`), `0x110030` (`USERCFG_V30`), `0x110032` (`USERCFG_V40`), `0x020800` (`USERCFG_V1`), `0x020008` (`PASSWORD_MANAGE_CFG`) — **remote password change & scheduled auto-reboot are not exposed on EZVIZ `:8000`**
- **PTZ Patrol / Auto-Tracking / Sensors**: `0x030210` (`PTZ_CRUISE`), `0x030293` (`PTZSCOPE`), `0x11301D` (`PRESET_NUM`), `0x113413` (`PRESET_NAME`), `0x11330D` (`PTZ_PARKACTION`), `0x113049` (`POWEROFFMEMCFG`), `0x11303C` (`BASICPARAMCFG`), `0x11303E` (`PTZOSDCFG`), `0x11301F` (`MOTION_TRACK_CFG`), `0x113057` (`SMARTTRACKCFG`), `0x11340A` (`SCHED_AUTOTRACK`), `0x113047` (`PTZ_TRACK_PARAM`), `0x11305D` (`PTZLOCKCFG`), `0x120002` (`TEST_SPOT`), `0x120005` (`TEMP_HUMI`)

### Live Realtime Video over Port 8000 (`internal/livehub/source_hik8000.go`)
- `OpenRealPlay` opens a dedicated TCP/TLS stream socket (`0x30000` 12B/16B + `0x130000` sub-stream fallback), parses the 40-byte `IMKH` header, and demuxes both **MPEG-PS (`SysFormat == 2`)** and **Hik-RTP (`SysFormat == 4`, verified on EZVIZ `CS-H6c` H.265 + AAC-HBR)** with optional 3-round/10-round AES stream decryption and `0x30006` heartbeats.
- `/api/live/ws` dispatches `VendorHikvision`:
  - `port == 8000 || port == 8443`: tries `livehub.NewHik8000Source` first, falling back to RTSP `:554`.
  - Other ports (e.g. `port: 80`): tries RTSP `:554` first, falling back automatically to `livehub.NewHik8000Source` on Port `8000` (`AutoTLS: true`).
- SADP discovery (`internal/discovery/sadp.go`) parses `<CommandPort>`, `<SDKServerStatus>`, `<SDKOverTLSServerStatus>`, `<SDKOverTLSPort>`, `<DeviceSN>`, `<DeviceDescription>` and sets `Port: 8000` (or `8443`) for EZVIZ `CS-*` models automatically.

### SD-Card Recording Search & Playback/Download over Port 8000 (`internal/hik8000/playback.go`)
Verified against HCNetSDK v6.1.9.4 (`libHCPlayBack.so`, `libHCCoreDevCfg.so`, `libHCCore.so`) and live on EZVIZ `CS-H6c` (V5.3.8): `0x111040` search ~180 ms for ~170 segments; `GetFileByTime` 15 s 2880x1616 HEVC+AAC clip in ~1.8 s (~8.3x realtime). RTSP `/Streaming/tracks/101?starttime=…` on EZVIZ returns an **audio-only SDP** (no `m=video`), so Port 8000 is the only working SD path there.

- **Long-link framing** (search AND VOD): dedicated TCP/TLS socket; one standard setup request (`forceEncrypt=false`) + one 16-byte `respFrame` (`dwStatus==1`, decrypt payload when `dwFlags & 0x01000000`), then streamed chunks `BE32(chunkLen, inclusive, >= 8)` + `BE32(status)` + `body[chunkLen-8]`. `chunkLen` is clamped as `uint32` to 4 MiB before any `int` conversion (ARMv7-safe).
- **`msgEncrypt` exemption**: `0x111040`/`0x30100`, `0x30102`/`0x30101` setup and all `0x301xx` PlayBackControl frames are **never** request-encrypted even when `bySupport7 & 0x80`; replies are still decrypted when flagged.
- **Timestamps** (`dwStartTime`/`dwStopTime` in entries): pseudo-Unix seconds of the **device-local wall clock** (`HPR_ExpTimeFromTimeGMT`). Decode with `time.Unix(raw,0).UTC()` fields re-placed in the local zone (`hik8000.WallClockFromPseudoUnix`) — never `.In(loc)` (would shift +7 h in Vietnam). `NET_DVR_TIME` request fields are the wall clock verbatim.
- **`FindFiles`** (`FindFile_V30/V40` `0x111040`, 148 B request, channel 1-based, `dwFileType=0xFF`, `dwIsLocked=0xFF`): chunks `0x19` searching → `0x1B` batches (`BE32(count)` + 80 B `INTER_FILEINFO_V30`: `sFileName[32]`, start, stop, size, `byLocked@0x4C`, `byStreamType@0x4F`) → `0x1A` finished; `0x0E` = search exception. Record type = last two ASCII digits of `sFileName` (`00` scheduled, `01` motion, `02` alarm, `06` manual, `13` EZVIZ event). Falls back to legacy `0x30100` (80 B req / 44 B entries) on pre-V30 firmware or `NOSUPPORT`; `0x111042` (V50) is NOSUPPORT on EZVIZ and unused. Search close = just close the socket (no wire packet).
- **`OpenPlaybackByTime` / `DownloadByTime`** (`0x30102`, 64 B: channel, 2× `NET_DVR_TIME`, `byDownload@0x35` = 1 download / 0 playback, `byStreamType@0x3C`): after the setup ACK send mandatory `0x30103` PLAYSTART (`BE32(0)`, no reply), a `0x30109` heartbeat every 5 s, and `0x30104` PLAYSTOP on close/cancel. Chunks: `0x13` (`BE32 totalBytes, seconds, frames, headLen` + 40 B `IMKH`), `0x14`/`0x5A`/`0x5B`/`0x4B1`/`0x4B2` media, `0x15` clean EOF, `0x20` no resource, `0x5C`/`0x5D` progress/total. SD playback on EZVIZ is `IMKH.SysFormat=2` **MPEG-PS** and unencrypted (live RealPlay is Hik-RTP `SysFormat=4`); the demuxer is chosen per `SysFormat` with optional AES 3R/10R `StreamSecret`.
- **`DownloadByName`** (`0x30101`, raw ASCII file name without NUL): no `0x13`, media starts with `0x14`, ends on `0x15`. `0x11610a` (v2) is NOSUPPORT on EZVIZ.
- **`WriteFMP4`**: pure-Go remux of `PlaybackSession` frames into fragmented MP4 (`hvc1`/`avc1` + `mp4a`), starting at the first keyframe with parameter sets; zero ffmpeg.

`hikCamera` wiring (`internal/camera`): in binary mode (Port 8000/8443 session without STDXMLConfig, e.g. EZVIZ) `FindRecordings` → `FindFiles` (also used when ISAPI search over STDXML is unsupported), `StreamPlayback`/`StreamPlaybackFast` → `OpenPlaybackByTime` + `WriteFMP4`, and any Port 8000 session's `StreamNative` → range-exact `DownloadByTime` (IMKH + MPEG-PS). HTTP-only ISAPI devices keep RTSP playback and ISAPI download unchanged.

NVR / Cam-SD bridge (`internal/server/bridge.go`): for standalone `[Cam-SD]` Hikvision/EZVIZ cameras and Port 8000/8443 sources, the clip pipeline first opens the camera; when `camera.BinaryPlayback.HasBinaryPlayback()` it pulls `DownloadByTime` into the RAM spool and remuxes with 100% stream copy into `+faststart` MP4 (`moov` before `mdat`, `hvc1`) — falling back to the pure-Go fMP4 writer if ffmpeg remux fails, and to RTSP only for HTTP-only devices. Dahua and Hikvision HTTP-ISAPI NVR paths are unchanged.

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
- **Picture / Color / ISP (`internal/isapi/picture.go`, `internal/hik/picture.go`)**:
  `GET/PUT /ISAPI/Image/channels/<ch>` (1-based native channel, works over HTTP `:80` Digest and over Port `8000` `STDXMLConfig` on standard Hikvision IPCs/NVRs). Uses raw-XML mutation preserving the full `<ImageChannel>` document to read/write `<Color>` (`brightnessLevel`, `contrastLevel`, `saturationLevel`, `hueLevel`), `<Sharpness>`, `<ImageFlip>` (`CLOSE`/`LEFTRIGHT`/`UPDOWN`/`CENTER`), `<IrcutFilter>` (`day`/`auto`/`night`, sensitivity, filter time), `<WDR>` (`close`/`open`/`auto`, level), `<BLC>`, `<HLC>`, `<SmartIR>`, `<PowerLineFrequency>` (`50hz`/`60hz`), `<WhiteBalance>`, `<NoiseReduce>`, `<Exposure>`, and `<Gain>`.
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
