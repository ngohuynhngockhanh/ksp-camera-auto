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
- **Channel name** (⚠ from the official spec PDF, not live-verified):
  `configManager.getConfig {name:"ChannelTitle"}` → `table[ch].Name` (string).
  Same table for get/set.
- **4-line custom OSD** (⚠ NOT live-verified, see `docs/GOTCHAS.md`):
  `configManager.getConfig {name:"VideoWidget"}` → `table[ch].CustomTitle[]`
  (array, position/color/`EncodeBlend` confirmed by the spec PDF §4.9; the
  `.Text` content field is the wider Dahua ecosystem's standard name but not
  in the locally shipped v1.40 PDF).
- **Snapshot** (⚠ NOT live-verified — plain HTTP, separate from this DVRIP
  session): `GET http://<host>:80/cgi-bin/snapshot.cgi?channel=<n>` (0-based,
  no sub-stream selector), Digest or Basic auth. See spec PDF §4.1.3.
- **Picture/color tuning** (⚠ NOT live-verified, from the spec PDF §4.2/§4.3):
  `configManager.getConfig {name:"VideoColor"}` → `table[ch][0]` (0 =
  "Color Config 1"; only index 0 is used) with `Brightness`/`Contrast`/`Hue`/
  `Saturation` (all `[0-100]`) + `TimeSection`. `configManager.getConfig
  {name:"VideoInOptions"}` → `table[ch]` with `Flip`/`Mirror`/`Rotate90`
  (`{0,1,2}`)/`WhiteBalance` (`{Disable,Auto,Custom,Sunny,Cloudy,Home,Office,
  Night}`)/`GainRed`/`GainGreen`/`GainBlue` (effective only when
  `WhiteBalance=Custom`)/`Backlight`/`ExposureMode`/`ExposureSpeed`/
  `AntiFlicker`/`DayNightColor`/`ReferenceLevel`, plus two nested day/night
  sub-profiles `NightOptions.*`/`NormalOptions.*` mirroring most of the same
  fields (+ `SwitchMode`, `BrightnessThreshold`, `Sunrise*`/`Sunset*`,
  `BacklightRegion[4]`). `internal/dahua/picture.go`'s `GetPicture`/
  `SetPicture` read/write these as raw decoded maps rather than a hand-typed
  struct — see that file's doc comment for why (field set varies by
  model/firmware per `GetVideoInputCaps`). `GetVideoInputCaps` (§4.3.1, CGI
  `devVideoInput.cgi?action=getCaps`, same port-80 caveat as Snapshot) reports
  which fields a given channel actually supports.
- **Network config** (⚠ NOT live-verified, spec PDF §5.2/§5.6): `Network` and
  `WLan` are **object-shaped** (keyed by interface name, e.g. `eth0`; `WLan`
  interfaces are typically `eth2`), unlike every table above which is an
  array indexed by channel — `internal/dahua/network.go` adds a separate
  `getObjectTable`/`setObjectTable` pair for this shape.
  `Network.<iface>.{DhcpEnable,IPAddress,SubnetMask,DefaultGateway,
  DnsServers[0..1],MTU,PhysicalAddress}` (`Network.DefaultInterface`/
  `.Domain`/`.Hostname` are scalar siblings, not per-interface).
  `WLan.<iface>.{Enable,Encryption,KeyType,KeyID,KeyFlag,Keys[0..3],LinkMode,
  SSID}`. Both round-trip through the same DVRIP `configManager` session as
  everything else — no port 80 needed to read/write static IP or Wi-Fi
  credentials. **Wi-Fi AP scan is the one exception**: `GET
  /cgi-bin/wlan.cgi?action=scanWlanDevices` (§5.6.3) is CGI-only, text/plain
  `wlanDevice[N].{SSID,BSSID,AuthMode,LinkQuality}` response — same port-80 +
  Digest transport as Snapshot, with the same "may be unreachable if only
  DVRIP is NAT'd" caveat.
- **KBVision port fallback**: some KBVision units serve DVRIP on **8888**
  instead of 37777. `camera.Open()` retries on 8888 when the configured port
  fails at the TCP-connect stage (`dahua.ErrDialUnreachable` — see
  `dhip.go`'s `Dial`), never on a login/auth failure. A successful 8888 retry
  is persisted so the management UI and later connections show/use the
  verified port directly.

Capabilities RPCs are unreliable across firmware — probe `getConfig`/read-back
rather than assuming a fixed value set.
