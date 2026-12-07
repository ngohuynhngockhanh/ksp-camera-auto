# EZVIZ & Hikvision Port 8000 (`hik8000`) — Full iVMS-4200 Configuration Suite

Complete developer, AI-agent (MCP), and field-operator reference for the **22-capability pure-Go (`CGO_ENABLED=0`) EZVIZ / Hikvision configuration suite** in `kspcam`.

All capabilities work directly over **Port `8000` (TCP)** and **Port `8443` (SDK-over-TLS)** with **zero cgo** and **zero dependency on HTTP Port `80` / ISAPI** — unlocking full iVMS-4200-class configuration for EZVIZ cameras whose firmware disables HTTP ISAPI and returns `status=13 NET_DVR_NOSUPPORT` on `STDXMLConfig` (`0x117000`). Standard Hikvision IPCs/NVRs on HTTP `:80` or `STDXMLConfig` continue to use ISAPI seamlessly where supported.

---

## 1. Verified Hardware Baseline & 22-Capability Index

Empirically verified against HCNetSDK `v6.1.9.4` disassembly (`libHCGeneralCfgMgr.so`, `libHCCoreDevCfg.so`, `libHCPlayBack.so`, `libHCCore.so`) and live EZVIZ `V5.3.8` (`devVer=0x05003d16`, `devType=31`) hardware across 4 SKUs:

| EZVIZ Model | Sensor / Resolution | Video Codecs | WDR | Flash / RAM | Login Flags (`S2/S6/S7`) |
|---|---|---|---|---|---|
| `CS-TY1-R101-1G2WF` | 2MP (`1920×1080`) | H.264 | No | 8 MB / 128 MB | `S2=0x02`, `S6=0x00`, `S7=0x02` (`msgEncrypt=false`) |
| `CS-TY2-B0-1G2WF` | 2MP (`1920×1080`) | H.264 | No | 8 MB / 128 MB | `S2=0x02`, `S6=0x00`, `S7=0x02` (`msgEncrypt=false`) |
| `CS-H6c-R105-1L3WF` | 3MP (`2304×1296`) | H.264, H.265 | Yes | 8 MB / 128 MB | `S2=0x02`, `S6=0x00`, `S7=0x03` (`msgEncrypt=false`) |
| `CS-H6c-R105-1J5WF` | 3K/5MP (`2880×1616`) | H.264, H.265 | Yes | 16 MB / 128 MB | `S2=0x02`, `S6=0x00`, `S7=0x03` (`msgEncrypt=false`) |

### All 22 Capabilities at a Glance

| # | Capability | Port 8000 Opcode(s) | REST Endpoint | Web UI Tab |
|---:|---|---|---|---|
| 1 | Picture / Color / ISP (`0..100`, 180° flip, Day/Night, WDR, BLC, HLC, SmartIR, DNR, WB, Anti-Flicker, Exposure) | `0x111096` / `0x111095` (`CCDParamCfg`) | `GET/POST /api/picture` | **Chỉnh màu** |
| 2 | Recording Schedule (24/7 Continuous vs EZVIZ Event vs Off, 7×8 segments, pre-rec, delay, audioRec) | `0x110020` / `0x110021` (`RECORDCFG_V30`) | `GET/POST /api/record-schedule` | **Bảo trì** |
| 3 | Device Name & SD Overwrite-When-Full (`recycleRecord`) | `0x1110C2` / `0x1110C3` (`DEVICECFG_V40`) | `GET/POST /api/record-schedule`, `GET/POST /api/security` | **Bảo trì** |
| 4 | Storage Disk Info & R/W vs Read-Only Property (`byHDAttr`) | `0x111050` / `0x111051` (`HDCFG`) | `GET /api/storage`, `POST /api/storage/property` | **Bảo trì** |
| 5 | Format SD Card / HDD (long-link streamed progress) | `0x030C00` / `0x030C01` (`FormatDisk`/`V50`) | `POST /api/storage` | **Bảo trì** |
| 6 | SD Picture vs Video Storage Quota Ratio (`%`) | `0x111161` / `0x111162` (`DISK_QUOTA_CFG`) | `GET/POST /api/record-schedule` | **Bảo trì** |
| 7 | Live Recording & System Health (`WorkState`) | `0x111070` (`WORKSTATE_V30`, RO) | `GET /api/record-schedule` | **Bảo trì** |
| 8 | Stream Audio Enable & Codec (`AAC`/`G.711U`/`G.711A`, main & sub) | `0x110040` / `0x110041` (`COMPRESSCFG_V30`) | `GET/POST /api/audio`, `POST /api/apply` | **Âm thanh** / **Video** |
| 9 | Microphone Input Source, Volume (`0..100`) & Noise Filter | `0x113201` / `0x113202` (`AUDIO_INPUT`) | `GET/POST /api/audio` | **Âm thanh** |
| 10 | Speaker Output Volume (`0..100`) | `0x113026` / `0x113027` (`AUDIOOUT_VOLUME`) | `GET/POST /api/audio` | **Âm thanh** |
| 11 | Two-Way Voice Talk Codec (`AAC`/`G.711U`/`G.711A`) | `0x110042` / `0x110043` (`COMPRESSCFG_AUD`) | `GET/POST /api/audio` | **Âm thanh** |
| 12 | EZVIZ Alarm Sound / Beep / Siren / Mute Mode | `0x120007` / `0x120006` (`ALARMSOUNDMODE`) | `GET/POST /api/audio` | **Âm thanh** |
| 13 | Full Channel Name & Date/Time OSD (format, 12h, week, coords, attrib) | `0x110010` / `0x110011` (`PICCFG_V30`) | `GET/POST /api/osd-config` | **Tên & OSD** |
| 14 | EZVIZ Watermark Logo Overlay Toggle | `0x113023` / `0x113024` (`LOGO_OVERLAYCFG`) | `GET/POST /api/osd-config` | **Tên & OSD** |
| 15 | 4-Zone Privacy Mask (`704×576` coordinate canvas) | `0x110010` / `0x110011` (`PICCFG_V30`) | `GET/POST /api/privacy-mask` | **Tên & OSD** |
| 16 | 22×18 Motion Detection Grid, Sensitivity, Schedule & Linkages | `0x110010` / `0x110011` (`PICCFG_V30`) | `GET/POST /api/motion` | **Chuyển động & Cảnh báo** |
| 17 | Exception Alarm Linkages (`diskFull`, `diskError`, `nicBroken`, `ipConflict`, `illAccess`) | `0x110120` / `0x110121` (`EXCEPTIONCFG_V30`) | `GET/POST /api/exceptions` | **Chuyển động & Cảnh báo** |
| 18 | EZVIZ / Hik-Connect Cloud Access (Online status, Air-Gapped Disable, Domain) | `0x113420` / `0x113421` (`EZVIZ_ACCESS_CFG`) | `GET/POST /api/ezviz-cloud` | **Mạng** |
| 19 | Ethernet IPv4/DHCP, Service Ports (`RTSP`/`HTTP`/`SDK`) & MTU (`500..9676`) | `0x110000`/`01` + `0x020C02`/`03` | `GET/POST /api/network`, `GET/POST /api/network-advanced` | **Mạng** |
| 20 | UPnP / NAT Port Mapping & Wi-Fi Scan / Connect / Status / `CloseWiFi` | `0x11610B`/`0C` + `0x020140..42`/`45` | `GET/POST /api/network-advanced`, `GET/POST /api/wifi`, `POST /api/wifi-scan` | **Mạng** |
| 21 | Device Time, NTP & Timezone / DST Schedule | `0x020500`/`01`, `0x020112`/`13`, `0x090009`/`0A` | `GET/POST /api/device-time` | **Bảo trì** |
| 22 | Security Hardening (`SECURITY_CFG`), Dynamic Capabilities XML (`GetDeviceAbility`) & PTZ Presets `1..32` | `0x02000B`/`0C`, `0x011000`, `0x030200`/`03` | `GET/POST /api/security`, `GET /api/capabilities`, `POST /api/ptz` | **Bảo trì** / **PTZ** |

---

## 2. REST API Conventions & Security Invariants

- **Authentication**: All `GET` routes allow authenticated **Viewer** or **Admin** sessions (`kspcam_session` cookie). All state-changing `POST` routes require **Admin** privileges.
- **Common Parameters**:
  - `id` *(string, required)*: Device ID from `kspcam` inventory (query param on `GET`, JSON field on `POST`).
  - `channel` *(int, optional, default `0`)*: 0-based channel index. Automatically translated to 1-based channel `ch + 1` (default `1`) on `hik8000` and ISAPI.
  - `timeoutSeconds` *(int, optional)*: Per-request timeout override in seconds (defaults to `config.yaml` `defaults.timeout_seconds`, typically `30s`; SD format enforces at least `120s`).
- **Partial Updates & Lossless RMW**: Every `POST` handler fetches the live binary struct from the camera, merges only the fields present in the JSON payload onto the preserved raw byte buffer (`Raw`), writes it back, and reads back the live state. Untouched fields (reserved bytes, IPv6/PPPoE slots, untouched motion/tamper blocks, operate codes) are preserved byte-for-byte.
- **Error Codes**:
  - `400 Bad Request`: Missing/invalid JSON parameter or device does not implement the requested capability interface.
  - `401 Unauthorized` / `403 Forbidden`: Missing session or non-Admin attempting a `POST`.
  - `501 Not Implemented`: Target camera explicitly reported `ErrUnsupported` (`status=13 NET_DVR_NOSUPPORT`).
  - `502 Bad Gateway`: Device unreachable, auth failure, timeout, or firmware rejected value.
- **Zero-Secret Redaction Guarantee**: `GET` responses, error messages, and logs **never** return Wi-Fi PSKs, EZVIZ verification codes (`byVerificationCode`), EZVIZ operate codes (`byOperateCode`), stream encryption random codes (`szRandCode`), or PPPoE credentials.

---

## 3. REST API Reference

### Endpoint Summary Table

| Method & Path | Auth | Description |
|---|---|---|
| `GET /api/picture` | Viewer/Admin | Read ISP color (`0..100`), ISP options, and capability flags |
| `POST /api/picture` | Admin | Lossless RMW update of color/ISP options + verified read-back |
| `GET /api/record-schedule` | Viewer/Admin | Read 7-day SD recording schedule, overwrite flag, quota, and live `workState` |
| `POST /api/record-schedule` | Admin | Switch mode (`continuous`/`event`/`off`) or update schedule/overwrite/quota |
| `GET /api/storage` | Viewer/Admin | Read SD card / HDD list, capacity, free space, health status |
| `POST /api/storage` | Admin | Format SD card / HDD (`name`) via long-link progress protocol |
| `POST /api/storage/property` | Admin | Set disk R/W vs Read-Only property (`attr`) and `recycle` flag |
| `GET /api/audio` | Viewer/Admin | Read stream audio, mic, noise filter, speaker, talk codec, alarm sound mode |
| `POST /api/audio` | Admin | Update stream audio, mic/speaker volume, talk codec, or EZVIZ alarm sound |
| `GET /api/osd-config` | Viewer/Admin | Read channel name, Date/Time OSD, format/coords, and EZVIZ watermark logo |
| `POST /api/osd-config` | Admin | Update channel name, Date/Time OSD, or toggle EZVIZ watermark logo |
| `GET /api/privacy-mask` | Viewer/Admin | Read privacy mask enable flag and up to 4 zones (`704×576`) |
| `POST /api/privacy-mask` | Admin | Enable/disable privacy mask and write up to 4 mask zones |
| `GET /api/motion` | Viewer/Admin | Read 22×18 motion grid, sensitivity, schedule, and alarm linkages |
| `POST /api/motion` | Admin | Update motion detection enable, sensitivity, grid/fullScreen, linkages, schedule |
| `GET /api/exceptions` | Viewer/Admin | Read 5 exception alarm linkage rows (`diskFull`..`illAccess`) |
| `POST /api/exceptions` | Admin | Update exception alarm linkage actions |
| `GET /api/ezviz-cloud` | Viewer/Admin | Read EZVIZ / Hik-Connect cloud enable, online state, domain, `hasVerifCode` |
| `POST /api/ezviz-cloud` | Admin | Enable/disable cloud, update domain/netMode/timing or write-only `verifCode` |
| `GET /api/network` | Viewer/Admin | Read IPv4, mask, gateway, DNS, DHCP, MAC, MTU per interface |
| `POST /api/network` | Admin | Update static IP / DHCP / gateway / DNS |
| `GET /api/network-advanced` | Viewer/Admin | Read RTSP/HTTP/SDK ports, MTU, UPnP, and NAT flags |
| `POST /api/network-advanced` | Admin | Update RTSP/HTTP/SDK ports, MTU, UPnP, or NAT (returns `rebootRecommended`) |
| `GET /api/wifi` | Viewer/Admin | Read configured Wi-Fi SSID, security mode, and live link status |
| `POST /api/wifi` | Admin | Connect to SSID/passphrase OR disable Wi-Fi (`"disable": true`) |
| `POST /api/wifi-scan` | Admin | Trigger live access-point scan (up to 20 nearby SSIDs with signal `%`) |
| `GET /api/security` | Viewer/Admin | Read deviceName, recycleRecord, Web/RTSP auth, Telnet/SSH, login lock, encryption |
| `POST /api/security` | Admin | Update security hardening flags, deviceName, or recycleRecord |
| `GET /api/device-time` | Viewer/Admin | Read device clock, NTP config, and optional `ZONEANDDST` timezone/DST fields |
| `POST /api/device-time` | Admin | Set device clock, NTP settings, and optional timezone/DST schedule |
| `GET /api/capabilities` | Viewer/Admin | Query dynamic per-SKU capabilities XML (resolutions, codecs, WDR, presets, events) |
| `POST /api/ptz` | Admin | Issue pan/tilt/zoom/focus move OR `GotoPreset`/`SetPreset`/`ClearPreset` (`1..32`) |

---

### 3.1 Picture / Color / ISP (`GET/POST /api/picture`)

Uses `CCDParamCfg` (`0x111096`/`0x111095`) on EZVIZ `:8000`, `/ISAPI/Image/channels/{ch}` on HTTP `:80` / `STDXMLConfig` Hikvision, and legacy `GetVideoEffect` (`0x30007`) only as fallback.

**`GET /api/picture?id=cam-ezviz-01&channel=0`**
```json
{
  "color": {
    "Brightness": 25,
    "Contrast": 52,
    "Saturation": 52,
    "Sharpness": 55,
    "Hue": 50
  },
  "options": {
    "Flip": true,
    "Mirror": true,
    "DayNightColor": 1,
    "DayNightSensitivity": 4,
    "DayNightFilterTime": 3,
    "WDREnable": 1,
    "WideDynamicRange": 50,
    "BacklightMode": 0,
    "BacklightLevel": 0,
    "HLC": true,
    "SmartIR": true,
    "AntiFlicker": 0,
    "WhiteBalance": 1,
    "NoiseReduceMode": 1,
    "NoiseReduceLevel": 50,
    "ExposureMode": 1,
    "GainLevel": 100
  },
  "caps": {
    "colorMax": 100,
    "Flip": true,
    "Mirror": true,
    "DayNightColor": true,
    "WDR": true,
    "Backlight": true,
    "HLC": true,
    "SmartIR": true,
    "WhiteBalance": true,
    "NoiseReduce": true,
    "AntiFlicker": true
  }
}
```

**`POST /api/picture`** (partial delta — e.g. apply anti-glare tuning + 180° ceiling flip)
```json
{
  "id": "cam-ezviz-01",
  "channel": 0,
  "color": { "Brightness": 25, "Contrast": 52, "Sharpness": 55 },
  "options": {
    "Flip": true,
    "Mirror": true,
    "WDREnable": 1,
    "WideDynamicRange": 50,
    "HLC": true
  }
}
```
Response: `{ "ok": true, "color": { ... }, "options": { ... } }` (post-write verified read-back).

**Canonical Hikvision/EZVIZ ISP Enum Mapping**:
- `DayNightColor`: `0` = Always Color (Day, wire `0`), `1` = Auto (wire `2`), `2` = Always B&W (Night, wire `1`) — matches `scheduler/action_daynight.go`!
- `Flip` + `Mirror` → wire `byMirror` (`0x76`): `0` = Normal, `1` = Mirror (LR), `2` = Flip (UD), `3` = 180° Ceiling Flip (`Flip=true, Mirror=true`).
- `WDREnable`: `0` = Off, `1` = On, `2` = Auto (`WideDynamicRange`: `0..100`).
- `BacklightMode`: `0` = Off, `1` = Up, `2` = Down, `3` = Left, `4` = Right, `5` = Center, `6` = Custom (`BacklightLevel`: `0..15`).
- `AntiFlicker`: `0` = 50 Hz, `1` = 60 Hz.
- `WhiteBalance`: `0` = MWB, `1` = AWB1, `2` = AWB2, `3` = Locked, `4` = Outdoor, `5` = Indoor, `6` = Fluorescent, `7` = Sodium, `13` = Auto, `14` = Incandescent, `15` = Warm, `16` = Natural.
- `NoiseReduceMode`: `0` = Off, `1` = Normal, `2` = Expert (`NoiseReduceLevel`: `0..100`).
- `ExposureMode`: `0` = Manual, `1` = Auto (`GainLevel`: `0..100`).

---

### 3.2 Recording Schedule, Overwrite, Quota & Live WorkState (`GET/POST /api/record-schedule`)

Factory EZVIZ cameras ship configured for **Event-only** recording (`allDay=false`, `00:00-24:00 type=13`). Use `mode: "continuous"` to enable true 24/7 continuous SD recording.

**`GET /api/record-schedule?id=cam-ezviz-01&channel=0`**
```json
{
  "enabled": true,
  "mode": "continuous",
  "audioRec": true,
  "redundancyRec": false,
  "preRecord": 2,
  "recordDelay": 2,
  "streamType": 0,
  "recycleRecord": true,
  "deviceName": "EZVIZ H6c",
  "quota": {
    "supported": true,
    "picRatio": 2,
    "recRatio": 98
  },
  "workState": {
    "recording": true,
    "signalOk": true,
    "bitrateKbps": 1680,
    "clientLinks": 1,
    "diskStatus": 0,
    "diskVolumeMB": 60906,
    "diskFreeMB": 2048
  },
  "days": [
    {
      "day": 0,
      "allDay": true,
      "recordType": 0,
      "segments": [
        { "startH": 0, "startM": 0, "stopH": 24, "stopM": 0, "recordType": 0 }
      ]
    }
  ]
}
```

**`POST /api/record-schedule`** (switch to 24/7 Continuous + overwrite + audio; also accepts optional `redundancyRec`, `streamType`, and explicit 7-day `days[]` when `mode` is omitted or `"custom"`)
```json
{
  "id": "cam-ezviz-01",
  "channel": 0,
  "mode": "continuous",
  "audioRec": true,
  "preRecord": 2,
  "recordDelay": 2,
  "recycleRecord": true,
  "picRatio": 0,
  "recRatio": 100
}
```
Response: `{ "ok": true, "schedule": <GET shape> }`.

**Enum Reference**:
- `mode`: `"continuous"` (24/7 timed `type=0`), `"event"` (EZVIZ motion/event `type=13`), `"off"`, or `"custom"` (when sending explicit `days[]`).
- `recordType` (per day/segment): `0` = Continuous/Timed, `1` = Motion, `2` = Alarm, `3` = Motion|Alarm, `4` = Motion&Alarm, `5` = Command, `6` = Smart (remaps ↔ wire `0x09`), `13` = EZVIZ All-Event.
- `preRecord` (`0..7`): `0` = 0s, `1` = 5s, `2` = 10s, `3` = 15s, `4` = 20s, `5` = 25s, `6` = 30s, `7` = Max.
- `recordDelay` (`0..6`): `0` = 5s, `1` = 10s, `2` = 30s, `3` = 1 min, `4` = 2 min, `5` = 5 min, `6` = 10 min.
- `streamType`: `0` = Main stream, `1` = Sub stream, `2` = Main & Sub, `3` = Stream 3.
- `workState.diskStatus`: `0` = Active/OK, `1` = Sleep, `2` = Abnormal, `4` = Unformatted, `6` = Formatting, `7` = Full.

---

### 3.3 Storage Info, Format & R/W Property (`GET/POST /api/storage`, `POST /api/storage/property`)

**`GET /api/storage?id=cam-ezviz-01`**
```json
{
  "devices": [
    {
      "name": "0",
      "state": "OK",
      "details": [
        {
          "path": "SD-0",
          "type": "ReadWrite",
          "totalBytes": 63864569856,
          "usedBytes": 61717086208,
          "isError": false,
          "isNeedFormat": false
        }
      ]
    }
  ]
}
```

**`POST /api/storage`** (Format SD card — **destructive, erases all recordings**)
```json
{
  "id": "cam-ezviz-01",
  "name": "0",
  "timeoutSeconds": 180
}
```
Response: `{ "ok": true, "name": "0", "note": "đã gửi lệnh format. Thẻ đang được định dạng, đọc lại sau ít giây." }`.

**`POST /api/storage/property`** (Toggle SD Read/Write vs Read-Only via `SetHDCfg` `0x111051`)
```json
{
  "id": "cam-ezviz-01",
  "hdNo": 0,
  "attr": 0,
  "recycle": true
}
```
- `attr`: `0` = ReadWrite, `1` = Redundancy, `2` = ReadOnly.
- Response: `{ "ok": true }`.

---

### 3.4 Audio, Mic, Speaker, Talk Codec & EZVIZ Alarm Sound (`GET/POST /api/audio`)

Preserves 100% backward compatibility with Dahua responses while returning structured Hikvision/EZVIZ audio controls (`"vendor": "hikvision"`).

**`GET /api/audio?id=cam-ezviz-01&channel=0`**
```json
{
  "vendor": "hikvision",
  "mainAudioEnabled": true,
  "mainAudioCodec": "AAC",
  "subAudioEnabled": true,
  "subAudioCodec": "AAC",
  "micInputType": 0,
  "micVolume": 80,
  "noiseFilter": true,
  "speakerVolume": 75,
  "talkCodec": "AAC",
  "alarmSoundMode": 2,
  "supportedAudioCodecs": ["AAC", "G.711U", "G.711A"]
}
```

**`POST /api/audio`** (e.g. silence EZVIZ camera beeps, enable AAC audio + mic noise filter)
```json
{
  "id": "cam-ezviz-01",
  "channel": 0,
  "mainAudioEnabled": true,
  "mainAudioCodec": "AAC",
  "micInputType": 0,
  "micVolume": 80,
  "noiseFilter": true,
  "speakerVolume": 60,
  "talkCodec": "AAC",
  "alarmSoundMode": 2
}
```
Response: `{ "ok": true, "audio": <GET shape> }`.

**Enum Reference**:
- `micInputType`: `0` = MicIn (built-in mic), `1` = LineIn.
- `mainAudioCodec` / `subAudioCodec` / `talkCodec`: `"AAC"` (wire `7`), `"G.711U"` (wire `1`), `"G.711A"` (wire `2`).
- `alarmSoundMode`: `0` = Hint / Beep, `1` = Alarm / Siren, `2` = Mute / Silent.

---

### 3.5 Full OSD, EZVIZ Watermark Logo & 4-Zone Privacy Mask (`GET/POST /api/osd-config`, `GET/POST /api/privacy-mask`)

**`GET /api/osd-config?id=cam-ezviz-01&channel=0`**
```json
{
  "channelName": "Table 01",
  "showName": true,
  "nameX": 544,
  "nameY": 32,
  "showDateTime": true,
  "osdX": 0,
  "osdY": 544,
  "osdType": 4,
  "showWeek": false,
  "hour12": false,
  "osdAttrib": 4,
  "logoOverlay": {
    "supported": true,
    "enabled": false,
    "x": 16,
    "y": 24,
    "width": 160,
    "height": 60
  }
}
```

**`POST /api/osd-config`** (disable "EZVIZ" watermark logo, enable DD-MM-YYYY timestamp & channel name)
```json
{
  "id": "cam-ezviz-01",
  "channel": 0,
  "channelName": "Table 01",
  "showName": true,
  "nameX": 544,
  "nameY": 32,
  "showDateTime": true,
  "osdX": 0,
  "osdY": 544,
  "osdType": 4,
  "showWeek": false,
  "hour12": false,
  "osdAttrib": 4,
  "logoOverlayEnabled": false
}
```
Response: `{ "ok": true, "osd": <GET shape> }`.

**OSD Enum Reference**:
- `osdType`: `0` = `YYYY-MM-DD`, `1` = `MM-DD-YYYY`, `2` = `YYYY年MM月DD日`, `3` = `MM月DD日YYYY年`, `4` = `DD-MM-YYYY`, `5` = `DD月MM月YYYY年`, `6` = `MM/DD/YYYY`, `7` = `DD/MM/YYYY`.
- `osdAttrib`: `1` = Transparent/Flashing, `2` = Transparent/Non-Flashing, `3` = Flashing/Opaque, `4` = Non-Flashing/Opaque.
- *Note on `SHOWSTRING_V30` (`0x110130`/`0x110131`)*: EZVIZ `V5.3.8` reports `<ShowStringNumber>0</ShowStringNumber>` in `<BasicCapability>`, meaning free-form extra text overlays are not rendered by firmware; use `channelName` + Date/Time OSD + `logoOverlayEnabled` instead.

**`GET /api/privacy-mask?id=cam-ezviz-01&channel=0`**
```json
{
  "enabled": true,
  "maxZones": 4,
  "canvasW": 704,
  "canvasH": 576,
  "zones": [
    { "x": 100, "y": 80, "w": 160, "h": 120 }
  ]
}
```

**`POST /api/privacy-mask`** (up to 4 rectangles, automatically clamped to `704×576` with `x+w <= 704`, `y+h <= 576`; omitting `"zones"` preserves existing masks, while `"zones": []` explicitly clears all zones)
```json
{
  "id": "cam-ezviz-01",
  "channel": 0,
  "enabled": true,
  "zones": [
    { "x": 100, "y": 80, "w": 160, "h": 120 },
    { "x": 450, "y": 400, "w": 200, "h": 140 }
  ]
}
```
Response: `{ "ok": true, "privacyMask": <GET shape> }`.

---

### 3.6 Motion Detection (`22×18`) & Exception Alarm Linkages (`GET/POST /api/motion`, `GET/POST /api/exceptions`)

**`GET /api/motion?id=cam-ezviz-01&channel=0`**
```json
{
  "enabled": true,
  "sensitivity": 2,
  "fullScreen": true,
  "grid": [[true, true, "... 22 bools per row × 18 rows ..."]],
  "cellCount": 396,
  "recordTrigger": true,
  "notifyCenter": true,
  "audibleWarning": false,
  "monitorWarning": false,
  "emailWarning": false,
  "schedule24x7": true
}
```

**`POST /api/motion`**
```json
{
  "id": "cam-ezviz-01",
  "channel": 0,
  "enabled": true,
  "sensitivity": 3,
  "fullScreen": true,
  "recordTrigger": true,
  "notifyCenter": true,
  "audibleWarning": false,
  "monitorWarning": false,
  "emailWarning": false,
  "schedule24x7": true
}
```
- `sensitivity`: `0` (lowest) to `5` (highest). Pass `grid` (18×22 boolean matrix) instead of `fullScreen: true` for custom detection zones.
- Response: `{ "ok": true, "motion": <GET shape> }`.

**`GET /api/exceptions?id=cam-ezviz-01`**
```json
{
  "items": [
    { "key": "diskFull", "label": "Ổ đầy", "monitorWarning": false, "audibleWarning": false, "notifyCenter": true, "alarmOut": false, "email": false },
    { "key": "diskError", "label": "Lỗi thẻ nhớ / ổ cứng", "monitorWarning": false, "audibleWarning": true, "notifyCenter": true, "alarmOut": false, "email": false },
    { "key": "nicBroken", "label": "Mất kết nối mạng", "monitorWarning": false, "audibleWarning": false, "notifyCenter": false, "alarmOut": false, "email": false },
    { "key": "ipConflict", "label": "Trùng địa chỉ IP", "monitorWarning": false, "audibleWarning": false, "notifyCenter": true, "alarmOut": false, "email": false },
    { "key": "illAccess", "label": "Đăng nhập trái phép", "monitorWarning": false, "audibleWarning": false, "notifyCenter": true, "alarmOut": false, "email": false }
  ]
}
```

**`POST /api/exceptions`**
```json
{
  "id": "cam-ezviz-01",
  "items": [
    { "key": "diskError", "monitorWarning": false, "audibleWarning": false, "notifyCenter": true, "alarmOut": false, "email": false }
  ]
}
```
Response: `{ "ok": true, "exceptions": <GET shape> }`.

---

### 3.7 EZVIZ / Hik-Connect Cloud Access (`GET/POST /api/ezviz-cloud`)

**`GET /api/ezviz-cloud?id=cam-ezviz-01`**
```json
{
  "enabled": true,
  "online": true,
  "devStatus": 1,
  "domain": "litedev.vn.ezvizlife.com",
  "netMode": 0,
  "enableTiming": false,
  "hasVerifCode": false
}
```
> **Security invariant**: The raw verification code is **never** returned in GET responses or logs — only `hasVerifCode: bool`.

**`POST /api/ezviz-cloud`** (disable cloud for air-gapped LAN operation)
```json
{
  "id": "cam-ezviz-01",
  "enabled": false
}
```
- Optional write-only fields: `domain` (≤ 64 bytes), `netMode` (`0`=Reserved, `1`=Auto, `2`=WiredPrio, `3`=Wired, `4`=Wireless), `enableTiming` (`bool`), `verifCode` (write-only, ≤ 32 bytes; omitted/empty preserves existing code via `Raw`).
- Response: `{ "ok": true, "cloud": <GET shape> }`.

---

### 3.8 Network Ports / MTU, UPnP / NAT & Wi-Fi (`GET/POST /api/network-advanced`, `GET/POST /api/wifi`)

**`GET /api/network-advanced?id=cam-ezviz-01`**
```json
{
  "rtspPort": 554,
  "httpPort": 80,
  "sdkPort": 8000,
  "mtu": 1500,
  "upnpEnabled": true,
  "natEnabled": true,
  "rebootRequiredOnPortChange": true
}
```

**`POST /api/network-advanced`**
```json
{
  "id": "cam-ezviz-01",
  "rtspPort": 554,
  "httpPort": 80,
  "sdkPort": 8000,
  "mtu": 1500,
  "upnpEnabled": false,
  "natEnabled": false
}
```
- `mtu` valid range: `500..9676`.
- Response: `{ "ok": true, "networkAdvanced": <GET shape>, "rebootRecommended": false }` (`rebootRecommended` is `true` whenever `rtspPort`, `httpPort`, or `sdkPort` changed).

**`POST /api/wifi` — Connect OR Disable (`CloseWiFi`)**
```json
{
  "id": "cam-ezviz-01",
  "interface": "wlan0",
  "ssid": "MyOfficeWiFi",
  "password": "<new-passphrase-or-empty-to-keep>",
  "encryption": "WPA2-PSK"
}
```
Disable Wi-Fi radio cleanly (`CloseWiFi` — use only on wired Ethernet cameras!):
```json
{
  "id": "cam-ezviz-01",
  "interface": "wlan0",
  "disable": true
}
```
Response: `{ "ok": true }`.

---

### 3.9 Security Hardening & Device Name (`GET/POST /api/security`)

**`GET /api/security?id=cam-ezviz-01`**
```json
{
  "deviceName": "EZVIZ H6c",
  "recycleRecord": true,
  "commuMode": 0,
  "webAuth": 1,
  "rtspAuth": 0,
  "telnetEnabled": false,
  "sshEnabled": false,
  "loginLockEnabled": true,
  "streamEncryptEnabled": false,
  "antiAttackEnabled": false
}
```

**`POST /api/security`** (partial update — also accepts `recycleRecord`, `commuMode`, `webAuth`, `rtspAuth`, `streamEncryptEnabled`)
```json
{
  "id": "cam-ezviz-01",
  "deviceName": "Cam-Entrance-01",
  "loginLockEnabled": true,
  "telnetEnabled": false,
  "sshEnabled": false,
  "antiAttackEnabled": true
}
```
Response: `{ "ok": true, "security": <GET shape> }`.

**Enum Reference**:
- `commuMode`: `0` = Compatibility, `1` = Security.
- `webAuth`: `0` = Digest, `1` = Basic, `2` = Digest/Basic.
- `rtspAuth`: `0` = Disabled, `1` = Basic, `2` = Digest, `3` = Digest/Basic.
- > **Warning**: Enabling `streamEncryptEnabled: true` encrypts RTSP/RealPlay video streams with the device verification key; ensure downstream NVR/playback consumers have the key configured before enabling.

---

### 3.10 Device Time, NTP & Timezone / DST (`GET/POST /api/device-time`)

Extended cleanly with optional `ZONEANDDST` (`0x090009`/`0x09000A`) fields while preserving existing Dahua/Hikvision fields.

**`GET /api/device-time?id=cam-ezviz-01`**
```json
{
  "currentTime": "2026-12-07 10:15:00",
  "ntpEnable": true,
  "ntpAddress": "pool.ntp.org",
  "ntpPort": 123,
  "updatePeriod": 60,
  "timeZone": 7,
  "timeZoneDesc": "UTC+07:00",
  "timezoneIndex": 26,
  "dstEnabled": false,
  "dstBiasMin": 0
}
```

**`POST /api/device-time`**
```json
{
  "id": "cam-ezviz-01",
  "ntpEnable": true,
  "ntpAddress": "pool.ntp.org",
  "ntpPort": 123,
  "updatePeriod": 60,
  "timezoneIndex": 26,
  "dstEnabled": false,
  "dstBiasMin": 0
}
```
Optional DST transition points (`beginPoint`, `endPoint`) accept `{ "month": 0..11, "weekNo": 0..4, "weekDate": 0..6, "hour": 0..23, "minute": 0..59 }`.
Response: updated `GET` shape.

---

### 3.11 Dynamic Device Capabilities (`GET /api/capabilities`)

Queries safe `GetDeviceAbility` (`0x011000`) XML sections (`t=1`, `t=8`/`t=3`, `t=5`, `t=0x0D`, `t=0x11` — **never `t=7`**) so UI controls and automation know exact per-SKU hardware support.

**`GET /api/capabilities?id=cam-ezviz-01`**
```json
{
  "resolutions": ["2880x1616", "1920x1080", "768x432", "640x360"],
  "videoCodecs": ["H.264", "H.265"],
  "audioCodecs": ["G.711U", "G.711A", "AAC"],
  "voiceTalkCodecs": ["G.711U", "G.711A", "AAC"],
  "hasWDR": true,
  "hasHLC": true,
  "hasSmartIR": true,
  "hasPrivacyMask": true,
  "hasLogoOverlay": true,
  "showStringNumber": 0,
  "ptzSupported": true,
  "maxPresets": 32,
  "eventTypes": ["motion", "diskFull", "diskError", "nicBroken", "ipConflict", "illAccess"],
  "quotaRatioSupported": true
}
```

---

### 3.12 PTZ Movement & Presets `1..32` (`POST /api/ptz`)

**Directional Pan/Tilt/Zoom/Focus** (`speed` is clamped `1..7` on `hik8000`; send `start: true` on press and `start: false` on release):
```json
{
  "id": "cam-ezviz-01",
  "channel": 0,
  "code": "Right",
  "speed": 4,
  "start": true
}
```
Supported move `code` values: `Up`, `Down`, `Left`, `Right`, `LeftUp`, `RightUp`, `LeftDown`, `RightDown`, `ZoomTele`, `ZoomWide`, `FocusFar`, `FocusNear`, `IrisLarge`, `IrisSmall`, `PanAuto`.

**PTZ Presets (`1..32`)** (`GotoPreset`, `SetPreset`, `ClearPreset` — accepts explicit `preset` or `speed` as preset index `1..32`):
```json
{
  "id": "cam-ezviz-01",
  "channel": 0,
  "code": "GotoPreset",
  "preset": 1,
  "speed": 1,
  "start": true
}
```
Response: `{ "ok": true }`.

---

## 4. MCP Tools Reference (AI Agent Automation)

`kspcam`'s built-in MCP server (`kspcam --mcp` over stdio, or HTTP/SSE at `/mcp`) exposes standardized `kspcam_*` tools for AI agents.

### Camera Inventory, Diagnostics & Media Tools (Existing Core)

| MCP Tool | Required Args | Purpose |
|---|---|---|
| `kspcam_list_cameras` | *(none)* | List all cameras/NVRs in inventory with vendor, host, port, metadata |
| `kspcam_probe_camera` | `id` | Probe live stream encode parameters (resolution, codec, FPS, GOP, bitrate, audio) |
| `kspcam_apply_profile` | `deviceIds`, `profile` | Sequentially apply video encode / AAC audio / SmartCodec / OSD profile |
| `kspcam_get_snapshot` | `id` | Capture live JPEG frame (`0x30009` on EZVIZ `:8000`) |
| `kspcam_get_recordings` | `id`, `startTime`, `endTime` | Search SD card / NVR recordings (`0x111040` on EZVIZ `:8000`) |
| `kspcam_get_channel_info` | `id` | Read on-camera hardware channel title, OSD text lines, and OSD support flag |
| `kspcam_set_channel_name` | `id`, `name` | Set on-camera hardware channel title |
| `kspcam_set_osd` | `id`, `lines` | Configure free-text OSD lines (where firmware supports text slots) |
| `kspcam_get_network` | `id` | Read IPv4, DHCP, mask, gateway, DNS, MAC, MTU |
| `kspcam_set_network` | `id`, `interface` | Update IPv4 static IP, subnet mask, gateway, DNS, or DHCP mode |
| `kspcam_wifi_scan` | `id` | Scan nearby Wi-Fi APs (`0x020140` on EZVIZ `:8000`) |
| `kspcam_reboot_camera` | `id` | Trigger remote hardware reboot (`0x030900`) |
| `kspcam_get_nvr_health` | `id` | Inspect NVR / recorder health and recording status |

### iVMS-4200 EZVIZ / Hikvision Configuration MCP Tools

| MCP Tool | Required Args | Optional Args | Purpose |
|---|---|---|---|
| `kspcam_get_picture` | `id` | `channel`, `timeoutSeconds` | Read ISP color (`0..100`), Flip/Mirror, Day/Night, WDR, BLC, HLC, SmartIR, WB, DNR, Exposure + `caps` |
| `kspcam_set_picture` | `id` | `channel`, `config`, `color`, `options`, `timeoutSeconds` | Lossless RMW update of color/ISP options + verified post-write read-back |
| `kspcam_get_record_schedule` | `id` | `channel`, `timeoutSeconds` | Read SD recording mode (`continuous`/`event`/`off`/`custom`), overwrite flag, quota, live `workState` |
| `kspcam_set_record_schedule` | `id` | `channel`, `mode`, `enabled`, `audioRec`, `redundancyRec`, `preRecord`, `recordDelay`, `streamType`, `recycleRecord`, `picRatio`, `recRatio`, `days`, `timeoutSeconds` | Switch 24/7 vs Event vs Off recording, overwrite flag, audio recording, quota |
| `kspcam_get_storage` | `id` | `timeoutSeconds` | Read SD card / HDD capacity, free space, health status |
| `kspcam_format_storage` | `id`, `name`, `confirm` | `timeoutSeconds` | Format SD card / HDD (`confirm: true` safety guard required) |
| `kspcam_set_storage_property` | `id`, `attr` | `hdNo`, `recycle`, `timeoutSeconds` | Set SD card ReadWrite (`0`) / Redundancy (`1`) / ReadOnly (`2`) & recycle |
| `kspcam_get_audio` | `id` | `channel`, `timeoutSeconds` | Read main/sub stream audio, mic volume/noise filter, speaker volume, talk codec, EZVIZ alarm sound |
| `kspcam_set_audio` | `id` | `channel`, `mainAudioEnabled`, `mainAudioCodec`, `subAudioEnabled`, `subAudioCodec`, `micInputType`, `micVolume`, `noiseFilter`, `speakerVolume`, `talkCodec`, `alarmSoundMode`, `timeoutSeconds` | Configure stream audio, mic/speaker levels, talk codec, or Mute/Beep/Siren |
| `kspcam_get_osd_config` | `id` | `channel`, `timeoutSeconds` | Read channel name, Date/Time OSD settings, and EZVIZ watermark logo state |
| `kspcam_set_osd_config` | `id` | `channel`, `channelName`, `showName`, `nameX`, `nameY`, `showDateTime`, `osdX`, `osdY`, `osdType`, `showWeek`, `hour12`, `osdAttrib`, `logoOverlayEnabled`, `timeoutSeconds` | Update OSD text/timestamp layout or toggle EZVIZ watermark logo |
| `kspcam_get_privacy_mask` | `id` | `channel`, `timeoutSeconds` | Read privacy mask enable flag and up to 4 `704×576` zones |
| `kspcam_set_privacy_mask` | `id` | `channel`, `enabled`, `zones`, `timeoutSeconds` | Enable/disable privacy mask and set up to 4 rectangles |
| `kspcam_get_motion` | `id` | `channel`, `timeoutSeconds` | Read 22×18 motion grid, sensitivity, schedule, and linkages |
| `kspcam_set_motion` | `id` | `channel`, `enabled`, `sensitivity`, `fullScreen`, `grid`, `recordTrigger`, `notifyCenter`, `audibleWarning`, `monitorWarning`, `emailWarning`, `schedule24x7`, `timeoutSeconds` | Configure motion detection grid, sensitivity, schedule, and alarm linkages |
| `kspcam_get_exceptions` | `id` | `timeoutSeconds` | Read exception alarm linkages (`diskFull`, `diskError`, `nicBroken`, `ipConflict`, `illAccess`) |
| `kspcam_set_exceptions` | `id`, `items` | `timeoutSeconds` | Update exception alarm linkage flags |
| `kspcam_get_ezviz_cloud` | `id` | `timeoutSeconds` | Read EZVIZ / Hik-Connect cloud status, domain, `hasVerifCode` (never echoes code) |
| `kspcam_set_ezviz_cloud` | `id` | `enabled`, `domain`, `netMode`, `enableTiming`, `verifCode`, `timeoutSeconds` | Enable/disable cloud for air-gapped LAN or update domain/timing |
| `kspcam_get_network_advanced` | `id` | `timeoutSeconds` | Read RTSP/HTTP/SDK ports, MTU, UPnP, and NAT flags |
| `kspcam_set_network_advanced` | `id` | `rtspPort`, `httpPort`, `sdkPort`, `mtu`, `upnpEnabled`, `natEnabled`, `timeoutSeconds` | Update service ports, MTU, UPnP, or NAT (`rebootRecommended` on port change) |
| `kspcam_get_wifi` | `id` | `timeoutSeconds` | Read current Wi-Fi SSID, security mode, and connection status |
| `kspcam_set_wifi` | `id` | `interface`, `ssid`, `password`, `encryption`, `disable`, `timeoutSeconds` | Join Wi-Fi SSID or disable Wi-Fi (`disable: true`) |
| `kspcam_get_security` | `id` | `timeoutSeconds` | Read deviceName, recycleRecord, Web/RTSP auth, Telnet/SSH, loginLock, streamEncrypt |
| `kspcam_set_security` | `id` | `deviceName`, `recycleRecord`, `commuMode`, `webAuth`, `rtspAuth`, `telnetEnabled`, `sshEnabled`, `loginLockEnabled`, `streamEncryptEnabled`, `antiAttackEnabled`, `timeoutSeconds` | Apply security hardening toggles or rename device |
| `kspcam_get_device_time` | `id` | `timeoutSeconds` | Read device time, NTP, timezone index, and DST settings |
| `kspcam_set_device_time` | `id` | `currentTime`, `ntpEnable`, `ntpAddress`, `ntpPort`, `updatePeriod`, `timeZone`, `timeZoneDesc`, `timezoneIndex`, `dstEnabled`, `dstBiasMin`, `beginPoint`, `endPoint`, `timeoutSeconds` | Sync clock, NTP, timezone, or DST schedule |
| `kspcam_get_capabilities` | `id` | `timeoutSeconds` | Fetch dynamic per-SKU capabilities XML (resolutions, codecs, WDR, presets, events) |
| `kspcam_ptz_move` | `id`, `code` | `channel`, `speed`, `start`, `timeoutSeconds` | Start/stop directional PTZ pan/tilt/zoom/focus (`speed` clamped `1..7` on Hikvision/EZVIZ) |
| `kspcam_ptz_preset` | `id`, `code`, `preset` | `channel`, `timeoutSeconds` | Invoke `GotoPreset`, `SetPreset`, or `ClearPreset` (`preset`: `1..32`) |

---

## 5. Port 8000 (`hik8000`) Wire Protocol Matrix & Invariants

### 5.1 Five Mandatory Wire Protocol Rules

1. **`BE16 wSize` Wire Header Rule**:
   Seven structs pack **`BE16(size)` at `[0:2]` + `0x00, 0x00` at `[2:4]`** (SDK `HPR_Htons`/`HPR_Ntohs`, decoding `BE16(b[0:2]) + b[3]*0xFFFF`) rather than `BE32(dwSize)`. Sending `BE32` on SET fails on firmware:
   - `0x113026`/`0x113027` (`AUDIOOUT_VOLUME`, `68B = 0x0044`)
   - `0x113420`/`0x113421` (`EZVIZ_ACCESS_CFG`, `516B = 0x0204`)
   - `0x120007`/`0x120006` (`ALARMSOUNDMODE`, `24B = 0x0018`)
   - `0x02000B`/`0x02000C` (`SECURITY_CFG`, `40B = 0x0028`)
   - `0x120004` (`GET_SECURITYMODE`, `24B = 0x0018`, sensitive)
   - `0x020145` (`WIFI_STATUS`, `256B = 0x0100`)
   - `0x030C01` (`FormatDiskV50` `INTER_FORMAT_HDD` request, `48B = 0x0030`)

2. **`forceEncrypt=true` Whitelist (`DetermineEncryptEnableFlag`)**:
   EZVIZ `V5.3.8` negotiates `msgEncrypt=false` (`Support7 & 0x80 == 0`). **Only** these binary config commands require `forceEncrypt: true` (AES-128-ECB payload encryption):
   - `0x113420` / `0x113421` (`EZVIZ_ACCESS_CFG` GET & SET)
   - `0x020141` / `0x020142` (`WIFI_CFG` GET & SET)
   - `0x110000` (`NETCFG_V30` GET; `0x110001` SET runs unencrypted when `msgEncrypt=false` and encrypted when `msgEncrypt=true`)
   All other binary config commands run unencrypted on EZVIZ (`forceEncrypt: false`).

3. **`CCDParamCfg` (`0x111096`/`0x111095`) `Support2 & 0x08` Gating**:
   - Check `DeviceInfo.Support6 & 0x80` first for `CCDParamCfgEx` (`0x111098`/`0x111097`, `496B`, always `BE32(ch)` prefix; unsupported on EZVIZ).
   - For `CCDParamCfg` (`0x111096`/`0x111095`, `152B = 0x98`):
     - If `(DeviceInfo.Support2 & 0x08) == 0` (**all EZVIZ models**): **DO NOT prepend `BE32(ch)`!** GET sends `nil` (`0B`); SET sends raw `152B`. Prepending `BE32(1)` shifts every byte by 4 and corrupts/fails the write.
     - If `(DeviceInfo.Support2 & 0x08) != 0` (multi-ch Hikvision): GET sends `BE32(ch)` (`4B`); SET sends `BE32(ch) || 152B` (`156B`).
   - Do **not** use `0x30007`/`0x30008` (`VideoEffect`) as primary picture control — EZVIZ quantizes it through a lossy 10-step LUT (`[0,25,50,75,100,128,160,192,224,255]`).

4. **Avoid `GetDeviceAbility` (`0x011000`) `t=7`**:
   Calling `abilityType = 7` (`DEVICE_RAID_ABILITY` / `ABILITY_IPC_FRONT_V20`) returns `status=1000` and **drops the active TCP session** on `CS-H6c-R105-1J5WF`. `hik8000.Client.GetDeviceAbility` blocks `t=7` locally with `ErrUnsafeAbilityType`. Always use the verified safe set: `t=1` (`BasicCapability`), `t=2` (`NetworkSetting`), `t=3`/`t=8` (`AudioVideoCompressInfo`), `t=5` (`CAMERAPARA`), `t=0x0D` (`NetAppAbility`), `t=0x11` (`EventAbility`, `PTZAbility`).

5. **Verified Subtle Wire Offsets & Polarities**:
   - `SECURITY_CFG` (`0x02000B`/`0x02000C`): **`ch >= 1` (`BE32(1)`) is required** (`nil` returns `status=7`), and `byIllegalLoginLock` (`0x0B`) is **inverted** (`0` = Lock Enabled, `1` = Lock Disabled).
   - `PICCFG_V30` (`0x110010`/`0x110011`, `1968B`): Motion grid (`0x260..0x55F`, 64×12B LSB-first; active 22×18 region = 396 bits), Sensitivity (`0x560`), Enable (`0x561`), HandleType (`0x564..0x567`), RelAlarmOut (`0x568..0x573` + 4B pad), **Schedule `struAlarmTime[7][8]` at `0x578..0x657`** (NOT `0x570`), RelRecordChan (`0x658..0x65F`), Privacy Mask `dwEnableHide` (`0x768`) + 4×8B `struShelter` (`0x76C..0x78B`), Date/Time OSD (`0x78C..0x79A`).
   - `EZVIZ_ACCESS_CFG` (`0x113421` SET): SDK writes `0xFF` to byte `0x47` (`byRes1`) on SET; bytes `0x48..0x67` (`byVerificationCode`) and `0x6C..0xAB` (`byOperateCode`) stay strictly inside `Raw`.
   - `RECORDCFG_V30` (`0x110020`/`0x110021`, `508B`): Host `RecordSchedTypeSmart = 6` ↔ wire `0x09`.
   - `WORKSTATE_V30` (`0x111070`, `11704B`): **No `dwSize` header** — begins immediately at `0x00` with `BE32 dwDeviceStatic`, followed by `33 × 12B` `HDStatic` (`0x04..0x18F`) and `64 × 172B` (`0xAC`) `Channels` (`0x190..0x2C8F`).

### 5.2 Complete Supported Binary Opcode Matrix

| Subsystem | GET / SET Opcode | Size | Header | Ch Prefix | `forceEncrypt` | Key Offsets / Notes |
|---|---|---:|---|---|---|---|
| `CCDParamCfg` | `0x111096` / `0x111095` | `152B` | `BE32` | `Support2 & 0x08` | `false` | `0x04..08` Color, `0x09` EnableFunc, `0x34` WDR, `0x48` DayNight, `0x6C` DNR, `0x74` Freq, `0x76` Mirror |
| `RECORDCFG_V30` | `0x110020` / `0x110021` | `508B` | `BE32` | `ch=1` | `false` | `0x04` dwRecord, `0x08` AllDay[7], `0x24` Segs[7][8], `0x1E4` Delay, `0x1E8` PreRec, `0x1F1` AudioRec |
| `DEVICECFG_V40` | `0x1110C2` / `0x1110C3` | `180B` | `BE32` | `ch=0` | `false` | `0x04..23` DeviceName, `0x28..2B` `BE32 dwRecycleRecord` |
| `HDCFG` | `0x111050` / `0x111051` | `4760B` | `BE32` | `ch=0` | `false` | Entry `i` @ `0x08+i*0x90`: `+0x10` `byHDAttr`, `+0x14` HDGroup, `+0x18` `byRecycling` |
| `FormatDisk` / `V50` | `0x030C00` / `0x030C01` | `4B` / `48B` | none / **`BE16`** | long-link | `false` | V50 when `SupportExt[8] & 0x80`; chunks `0x1C` progress, `0x1D` done, `0x0C`/`0x10` fail |
| `DISK_QUOTA_CFG` | `0x111161` / `0x111162` | `160B` | `BE32` | `ch=1` | `false` | `0x04` PicQuota(48B), `0x34` RecordQuota(48B), `+0x00` Type, `+0x18` Ratio `%` |
| `WORKSTATE_V30` | `0x111070` (RO) | `11704B` | **none** | `ch=0` | `false` | `0x00` DevStatic, `0x04` HD[33], `0x190` Chan[64] (`+0` rec, `+1` sig, `+4` bps, `+8` links) |
| `COMPRESSCFG_V30` | `0x110040` / `0x110041` | `116B` | `BE32` | `ch=1` | `false` | Host `0/1` ↔ wire `1/3` `StreamType`, `AudioEncType` (`1`/`2`/`7`), `PicQuality`, `Complexity` |
| `AUDIO_INPUT` | `0x113201` / `0x113202` | `8B` | **none** | `ch=1` | `false` | `[0]` InputType (`0/1`), `[1]` Volume (`0..100`), `[2]` NoiseFilter (`0/1`) |
| `AUDIOOUT_VOLUME` | `0x113026` / `0x113027` | `68B` | **`BE16`** | `ch=1` | `false` | `[4]` Volume (`0..100`) |
| `COMPRESSCFG_AUD` | `0x110042` / `0x110043` | `8B` | **none** | `ch=0` | `false` | `[0]` EncType (`1/2/7`), `[1]` SampleRate (`1=16kHz`), `[2]` BitRate, `[7]` Support |
| `ALARMSOUNDMODE` | `0x120007` / `0x120006` | `24B` | **`BE16`** | `ch=1` | `false` | `[4:8]` `BE32(ch)`, `[8:12]` `BE32(SoundMode: 0=Beep, 1=Siren, 2=Mute)` |
| `PICCFG_V30` | `0x110010` / `0x110011` | `1968B` | `BE32` | `ch=1` | `false` | Name `0x04..23`/`0x68..6F`, Motion `0x260..65F`, Mask `0x768..78B`, OSD `0x78C..79A` |
| `LOGO_OVERLAYCFG` | `0x113023` / `0x113024` | `36B` | `BE32` | `ch=1` | `false` | `0x04` Enable, `0x08` X, `0x0C` Y, `0x10` W, `0x12` H, `0x14..23` Name[16] |
| `EZVIZ_ACCESS_CFG` | `0x113420` / `0x113421` | `516B` | **`BE16`** | `ch=1` | **`true`** | `0x04` En, `0x05` Status, `0x07..46` Domain, `0x47=0xFF`, `0x68` NetMode, `0x6A` Timing |
| `NETCFG_V30` | `0x110000` / `0x110001` | `492B` | `BE32` | `ch=0` | **`true`** (GET) | Reversed-octet IPv4 `[D,C,B,A]`, `0x038` SDKPort, `0x03A` MTU, `0x14E` HTTPPort |
| `RTSPCFG` | `0x020C02` / `0x020C03` | `60B` | `BE32` | `ch=0` | `false` | `0x04:0x06` `BE16(RTSPPort)`, `0x2E:0x30` `BE16(RTSPSPort)` |
| `NAT_CFG` | `0x11610B` / `0x11610C` | `240B` | `BE32` | `ch=0` | `false` | `0x04` UPnP, `0x06` NAT, `0x08` RouterIP, 16B port entries @ `0x20/30/40/94/A4/B4` |
| `WIFI_*` | `0x020140..42`, `0x020145` | `1048/236/256B` | `BE32`/`BE16` | `ch=0` / `ch=1` | **`true`** (`41/42`) | AP scan (20 entries), SSID/PSK RMW, status (`0x020145` BE16) |
| `ZONEANDDST` | `0x090009` / `0x09000A` | `68B` | `BE32` | `ch=0` | `false` | `0x04` ZoneIdx (`26=UTC+7`), `0x14` EnDST, `0x18` `uint8` BiasMin, `0x1C`/`0x30` Points |
| `SECURITY_CFG` | `0x02000B` / `0x02000C` | `40B` | **`BE16`** | **`ch=1` REQ** | `false` | `0x04` Commu, `0x07` WebAuth, `0x08` RTSPAuth, `0x09` Telnet, `0x0A` SSH, `0x0B` Lock (inv!), `0x0C` Enc, `0x0D` AntiAttack |
| `EXCEPTIONCFG_V30` | `0x110120` / `0x110121` | `644B` | `BE32` | `ch=0` | `false` | 32×20B slots: `0`=DiskFull, `1`=DiskError, `2`=NICBroken, `3`=IPConflict, `4`=IllegalAccess |
| `GetDeviceAbility` | `0x011000` (RO) | XML | `BE32(t)`+XML | none | `false` | Safe `t=1,2,3,5,8,0x0D,0x11`; **NEVER `t=7`** |
| `PTZControl` | `0x030200` / `0x030203` | `8B`/`12B` | none | `ch=1` | `false` | Speed `1..7`; Presets `Set=8`, `Clear=9`, `Goto=39` (`1..32`) |

### 5.3 Tier 3 — Confirmed Unsupported (`status=13 NET_DVR_NOSUPPORT`) on EZVIZ `V5.3.8`

Every opcode below was probed against all 4 live EZVIZ `V5.3.8` models and confirmed unsupported (`status=13`, or empty/zero stub). Engineers should **not** spend time implementing or probing these on EZVIZ `:8000`:

- **ISAPI / STDXML over Port 8000**: `0x117000..0x117003` (including `SUPPLEMENTLIGHT` `3728` and all `/ISAPI/*` routes)
- **Recording / Storage V40+**: `0x110022` (`RECORDCFG_V40`), `0x020220` (`RECORDCFG_V1`), `0x116119` (`HDCFG_V40`), `0x113106` (`HDCFG_V50`), `0x116288` (`HD_STATUS`), `0x111052` (`HDGROUP_CFG`), `0x111142` (`HOLIDAY_RECORD`), `0x106301` (`RECORD_PACK`), `0x116013` (`RECORD_CHANNEL_INFO`), `0x040000` (`WORKSTATE_V1`)
- **Audio (NVR/Justice variants)**: `0x116168`, `0x11616A`, `0x11616B` (`AUDIOIN/OUT_VOLUME_CFG`), `0x116309` (`VIDEO_AUDIOIN_CFG`)
- **Display / ISP**: `0x110012` (`PICCFG_V40`), `0x020234` (`SHOWSTRING_V1`), `0x11305A` (`PRIVACY_MASKS_ENABLECFG`), `0x113207` (`CORRIDOR_MODE`), `0x113007` (`DEHAZE`), `0x111098` (`CCDPARAMCFG_EX`), `0x113041` (`ISPCameraParamCfg`), `0x111166` (`VideoInputEffect`), `0x126018` (`WDRCfg`). *(Zero/empty stubs: `0x113309` `GetAEModeCfg`, `0x113303` `GetLowLightCfg`, `0x030292` `GET_PTZPOS`, `0x110130` `SHOWSTRING_V30` when `<ShowStringNumber>0</ShowStringNumber>`.)*
- **Network / Services**: `0x110002` (`NETCFG_V50`), `0x020108` (`NETCFG_OTHER`), `0x116151` (`CLOUD_STORAGE_CFG`), `0x020110` (`NETAPPCFG`), `0x02011A` (`DDNSCFG_EX`), `0x090400` (`EMAILPARACFG`), `0x020002` (`FTPCFG`), `0x113043` (`DEVSERVER_CFG` — LED/IR/Sleep), `0x113021` (`IPADDR_FILTERCFG`); `0x020143` (`WIFI_WORKMODE`) returns `0B` stub
- **Users, Password & Auto-Reboot**: `0x1119D5` (`AUTO_REBOOT_CFG`), `0x020900` (`EXCEPTIONCFG_V1`), `0x110030` (`USERCFG_V30`), `0x110032` (`USERCFG_V40`), `0x020800` (`USERCFG_V1`), `0x020008` (`PASSWORD_MANAGE_CFG`) — **remote password change and scheduled auto-reboot are not exposed on EZVIZ `:8000`**
- **PTZ Patrol / Auto-Tracking / Sensors**: `0x030210` (`PTZ_CRUISE`), `0x030293` (`PTZSCOPE`), `0x11301D` (`PRESET_NUM`), `0x113413` (`PRESET_NAME`), `0x11330D` (`PTZ_PARKACTION`), `0x113049` (`POWEROFFMEMCFG`), `0x11303C` (`BASICPARAMCFG`), `0x11303E` (`PTZOSDCFG`), `0x11301F` (`MOTION_TRACK_CFG`), `0x113057` (`SMARTTRACKCFG`), `0x11340A` (`SCHED_AUTOTRACK`), `0x113047` (`PTZ_TRACK_PARAM`), `0x11305D` (`PTZLOCKCFG`), `0x120002` (`TEST_SPOT`), `0x120005` (`TEMP_HUMI`)

---

## 6. Operator Web UI Guide (Common Field Playbooks)

Open **Kho camera → click camera row (or Xem hình → Cấu hình chi tiết)** to access all 8 detail tabs (**Tên & OSD**, **Chỉnh màu**, **Video**, **Âm thanh**, **Mạng**, **PTZ**, **Chuyển động & Cảnh báo**, **Bảo trì**) alongside a live snapshot/video preview pane.

### 6.1 Apply Picture Presets & 180° Ceiling Flip (Tab **Chỉnh màu**)
1. Choose one of the quick presets at the top of **Chỉnh màu**:
   - **Tiêu chuẩn**: balanced factory defaults (`50 / 50 / 50 / 50 / 50`).
   - **Mềm mại**: slightly lower contrast & saturation (`50 / 42 / 35 / 42`).
   - **Sống động**: higher contrast, saturation, and sharpness (`52 / 62 / 65 / 68`).
   - **Bida chống chói**: lowers brightness (`25`) + enables **WDR (50)** + **HLC** to eliminate overhead billiard-table lamp glare.
   - **Đặt mặc định**: resets color/WDR/DNR/Day-Night to defaults **while preserving your ceiling flip/mirror orientation**.
2. For ceiling-mounted domes (EZVIZ H6c/TY1/TY2), toggle **Lật 180° (Gắn trần)** (sets both `Flip` + `Mirror` = `byMirror=3`).
3. Click **Lưu chỉnh màu** — the left preview snapshot automatically refreshes so you verify the change immediately.

### 6.2 Switch EZVIZ SD Card from Event-Only to 24/7 Continuous Recording (Tab **Bảo trì**)
1. Open **Bảo trì → Lịch ghi hình Thẻ nhớ**.
2. Inspect the live badge (**Đang ghi** / **Không ghi**, bitrate `kbps`, connected clients, SD free space).
3. Click **Ghi 24/7 Liên tục** (switches `RECORDCFG_V30` from factory EZVIZ `type=13` Event-Only to `type=0` 24/7 Continuous), or select **Chỉ khi có chuyển động/sự kiện** / **Tắt ghi thẻ**.
4. Confirm **Ghi đè tự động khi đầy (`recycleRecord`)** and **Ghi âm kèm video (`audioRec`)** are enabled, adjust **Tiền ghi** (`5–10s`) and **Trễ dừng ghi** (`30s`), and click **Lưu**.
5. Optional: adjust **Tỷ lệ phân bổ thẻ nhớ** (`picRatio` / `recRatio`, e.g. `0%` photo / `100%` video), toggle **Đọc/Ghi (R/W)** vs **Chỉ đọc (R/O)**, or **Format thẻ nhớ** when commissioning a brand-new microSD card.

### 6.3 Silence EZVIZ Camera Beeps / Configure Siren & Audio (Tab **Âm thanh**)
1. Open **Âm thanh**.
2. Under **Âm thanh cảnh báo EZVIZ**, click **Im lặng (Mute)** to stop annoying startup/motion beeps, **Tiếng bíp (Hint)** for subtle chimes, or **Còi hú (Alarm)** for active deterrence.
3. Enable **Âm thanh luồng chính** / **Luồng phụ** and pick **AAC** (best browser/MP4 compatibility) or **G.711U / G.711A**.
4. Adjust **Âm lượng Mic (`0–100`)**, enable **Lọc nhiễu môi trường**, adjust **Âm lượng Loa (`0–100`)**, and choose **Codec đàm thoại 2 chiều**, then click **Lưu**.

### 6.4 Disable "EZVIZ" Watermark Logo & Add Privacy Masks (Tab **Tên & OSD**)
1. Open **Tên & OSD**.
2. Toggle off **Logo Watermark "EZVIZ"** (shown automatically on models supporting `LOGO_OVERLAYCFG`), customize **Tên kênh** + **Ngày giờ** (`DD-MM-YYYY`, 24h/12h, coordinates), and click **Lưu**.
3. To mask sensitive areas (cashier screen, street window), enable **Che vùng riêng tư (Privacy Mask)**, add up to **4 zones** `{x, y, w, h}` on the `704×576` coordinate canvas, and click **Lưu** — the preview refreshes automatically.

### 6.5 Configure 22×18 Motion Detection Grid & Exceptions (Tab **Chuyển động & Cảnh báo**)
1. Open **Chuyển động & Cảnh báo**.
2. Enable **Phát hiện chuyển động**, set **Độ nhạy (`0–5`)**, and either click **Toàn màn hình** or drag across the **22×18 interactive grid** to paint active zones.
3. Enable **Lịch 24/7** and select linkages (**Ghi thẻ nhớ**, **Đẩy về trung tâm/App**, **Còi/Tiếng bíp**, **Màn hình**, **Email**), then click **Lưu**.
4. Below Motion Detection, configure **Cảnh báo Ngoại lệ** for `Ổ đầy`, `Lỗi thẻ`, `Mất mạng`, `Trùng IP`, and `Đăng nhập sai`.

### 6.6 Air-Gapped LAN Mode (Disable EZVIZ Cloud), Ports/UPnP, Security & PTZ Presets
- **Disable Cloud (Tab Mạng → Đám mây EZVIZ / Hik-Connect)**: Toggle **Bật/Tắt Cloud** off and save — the camera stays 100% operable on LAN (`:8000` / `:554`) without outbound cloud dependency.
- **Ports / MTU / UPnP (Tab Mạng → Cổng dịch vụ, MTU & UPnP/NAT)**: Adjust `RTSP`/`HTTP`/`SDK` ports, `MTU`, or turn off `UPnP`/`NAT` for strict LAN networks. Changing ports requires rebooting the camera.
- **Disable Wi-Fi (Tab Mạng → Wi-Fi)**: On Ethernet-wired EZVIZ cameras, click **Tắt Wi-Fi (`CloseWiFi`)** and confirm to shut down the unused radio. *(Do not disable Wi-Fi on wireless-only cameras!)*
- **Security Hardening (Tab Bảo trì → Bảo mật & Tên thiết bị)**: Keep **Khóa đăng nhập sai (`loginLockEnabled`)** ON and **Telnet/SSH** OFF. Avoid enabling `streamEncryptEnabled` unless all NVR/playback consumers have the encryption key configured.
- **PTZ Presets `1..32` (Tab PTZ)**: Aim the camera with the 8-way pad (speed `1–7`), pick preset slot `1–8` (or enter `1–32`), click **Lưu vị trí (`SetPreset`)** to store it, **Gọi (`GotoPreset`)** to snap back (preview auto-refreshes), or **Xóa (`ClearPreset`)**.
