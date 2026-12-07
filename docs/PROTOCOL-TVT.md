# Đặc Tả Giao Thức TVT Digital / Secuvision (`internal/tvt` — NVMS-9000 XML/WebSocket, ONVIF 19.6 & RTSP Replay)

Tài liệu kỹ thuật chi tiết cho dòng đầu ghi NVR & Camera IP **Shenzhen TVT Digital Technology** (`NVMS-9000`, `TD-33xx`, `TD-31xx`) cùng các thương hiệu OEM (**Secuvision Australia** `NVR-0804B1-4P`, `NVR-0808B2-8P`, `NVR-0816B2-16P`; **Speco Technologies N9K**), được triển khai thuần Go (`CGO_ENABLED=0`, không cgo, không phụ thuộc thư viện C/SDK hay plugin trình duyệt) trong package `internal/tvt`.

Toàn bộ giao thức, mã lỗi, quy ước token ONVIF và các điểm dị biệt firmware dưới đây đã được xác minh trực tiếp (read-only) trên phần cứng thực tế **Celestial Australia** gồm hai thế hệ firmware **`1.4.8`** (`NVR-0816B2-16P`) và **`1.4.10`** (`NVR-0804B1-4P`).

Để xem tài liệu REST API đầy đủ (12 tuyến dùng chung iVMS/SmartPSS + 14 tuyến siêu năng lực NVR), danh sách công cụ MCP và hành vi suy giảm trang nhã theo từng loại tài khoản cho `vendor: "tvt"`, xem thêm [TVT-NVMS-API.md](TVT-NVMS-API.md). Các đặc tả giao thức hãng khác trong cùng hệ thống: [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md), [PROTOCOL-HIKVISION.md](PROTOCOL-HIKVISION.md), [PROTOCOL-SEETONG.md](PROTOCOL-SEETONG.md).

---

## 1. Ma Trận Phần Cứng & Firmware Đã Xác Minh (Celestial Australia)

| Thuộc tính | NVR 16 Kênh: `NVR-0816B2-16P` | NVR 4 Kênh: `NVR-0804B1-4P` |
|---|---|---|
| **Hãng / OEM** | TVT Digital / Secuvision Australia | TVT Digital / Secuvision Australia |
| **Model (`HardwareId`)** | `NVR-0816B2-16P` (`200006-V0`) | `NVR-0804B1-4P` (`200011-V0`) |
| **Firmware (`reqLogin` / ONVIF)** | `1.4.8.58721B230425.N0L.U1(16A22G)` | `1.4.10.63532B231010.N0L.U1(4A214)` |
| **Web SPA (`RES_V`)** | `20220914.01` (146 tệp JS, **307** XML actions) | `20230720.01` (162 tệp JS, **325** XML actions) |
| **Số Serial / MAC mẫu thực địa** | `NF020086R54E` / `58:5B:69:1D:F0:20` | `N8DE508AG0B0` / `58:5B:69:25:8D:E5` |
| **Cổng TCP mở** | **`80`** (HTTP XML + ONVIF + WebSocket), **`554`** (RTSP), **`6036`** (TVT binary `"head"` banner chứa MAC + FW) | **`80`**, **`554`**, **`6036`** |
| **Múi giờ & DST (AEDT `UTC+11`)** | POSIX TZ **`EST-10EST,M10.1.0,M4.1.0/3`**, `DaylightSavings=true`, NTP `time.windows.com` | POSIX TZ **`EST-10EST,M10.1.0,M4.1.0/3`**, `DaylightSavings=true`, NTP `time.windows.com` |
| **Số kênh PoE/IP thực tế** | 16 kênh PoE/IP (`Ch01..Ch16`, 16 track ghi hình `Record_1_0..Record_16_0`) | 4 kênh PoE/IP (`Ch01..Ch04`, 4 track ghi hình `Record_1_0..Record_4_0`) |
| **Chênh lệch AI / Motion** | Motion `param` + `trigger`, Tripwire, Perimeter | Bổ sung **`<objectFilter>`** (`person`/`car`/`motor`) trực tiếp trong `queryMotion`/`editMotion` (FW `1.4.10+`) |
| **Dị biệt ONVIF kênh cuối** | **`Ch16`** bị bỏ sót khỏi `Media1`/`Media2`/`Imaging`/`GetSnapshotUri` (xem Mục 4.3) | **`Ch04`** bị bỏ sót khỏi `Media1`/`Media2`/`Imaging`/`GetSnapshotUri` (xem Mục 4.3) |

### 1.1 Hồ Sơ Luồng Video Thực Địa (Xác Minh Qua ONVIF `Media2` & `Recording`)

- **`NVR-0816B2-16P` (`1.4.8`, 16 track `Initiated`, định dạng OSD `dd/MM/yyyy hh:mm:ss tt`)**:
  - `Ch01`, `Ch07` (`IPC`): Main `H.265 (Main10) 3072×2048 @ 20fps, 4096 kbps VBR, GOP=40` / Sub `704×480 @ 30fps, 512 kbps`.
  - `Ch02`, `Ch04..06`, `Ch08..10`: Main `H.265 (Main10) 2880×1620 @ 30fps, 4096 kbps VBR, GOP=40` / Sub `704×480 @ 30fps, 512 kbps`.
  - `Ch03`: Main `1920×1080 @ 30fps, 2048 kbps, GOP=60` / Sub `704×480 @ 30fps, 512 kbps`.
  - `Ch11..15`: Main `1920×1080 @ 30fps, 2048 kbps, GOP=60` / Sub `1280×720 @ 30fps, 1024 kbps`.
  - `Ch16` (`Table 15`): hiện diện trong `Media2.GetOSDs`, `Recording.GetRecordings`, RTSP `chID=16`, và ảnh chụp trực tiếp `/onvif/snapshot?16_0` (`120,228` byte JPEG hợp lệ), nhưng bị thiếu trong `Media1`/`Media2` video encoder & `Imaging`.
- **`NVR-0804B1-4P` (`1.4.10`, 4 track `Initiated`)**:
  - `Ch01` (`Table 14`): Main `3072×2048 @ 20fps, 4096 kbps` / Sub `1280×720 @ 30fps`.
  - `Ch02..03` (`IPC`): Main `3200×1800 @ 20fps, 4096 kbps` / Sub `1280×720 @ 30fps`.
  - `Ch04` (`Table 2`): hiện diện trong `Media2.GetOSDs`, `Recording.GetRecordings`, RTSP `chID=4`, và `/onvif/snapshot?4_0` (`104,701` byte JPEG hợp lệ), nhưng bị thiếu trong `Media1`/`Media2` video encoder & `Imaging`.

---

## 2. Nhận Diện Thiết Bị, Khám Phá LAN & Đường Dẫn RTSP

- **Mã Vendor trong `kspcam`**: `tvt` (`config.VendorTVT`).
- **Cổng mặc định**: HTTP điều khiển **`80`** (`DefaultHTTPPort = 80`), RTSP **`554`** (`DefaultRTSPPort = 554`), giao thức nhị phân TVT **`6036`**.
- **Nhận diện không cần xác thực (`Pre-login Probe` — `tvt.ProbePreLogin` & `discovery.enrichPort80TVT`)**:
  - Quét song song các thiết bị mở cổng `80` bằng `POST http://<host>:80/reqLogin` (timeout `1500ms`, `Content-Type: application/xml`):
    ```xml
    <?xml version="1.0" encoding="utf-8" ?>
    <request version="1.0" systemType="NVMS-9000" clientType="WEB"><token>null</token></request>
    ```
  - Thiết bị TVT trả HTTP `200` không cần đăng nhập với `<response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>...</nonce><sessionId>{...}</sessionId><softwareVersion>...</softwareVersion></content></response>`.
  - `ProbePreLogin` trích xuất `SystemType`, `ProtocolVer`, `Nonce`, và `SessionID` (cắt bỏ `{}`).
- **Đường dẫn RTSP trực tiếp (Live Stream, kênh `1-based`)**:
  - Luồng chính (`stream=0`): `rtsp://<user>:<pass>@<host>:554/chID=<1..N>&streamType=main&linkType=tcp` (`BuildRTSPLivePath(ch1, 0)`)
  - Luồng phụ (`stream=1`): `rtsp://<user>:<pass>@<host>:554/chID=<1..N>&streamType=sub&linkType=tcp` (`BuildRTSPLivePath(ch1, 1)`)
  - *Quy tắc bóc kênh (`ParseChannelFromRTSP` & `IsTVTRTSPPath`)*: Chuỗi `chID=2&streamType=main&linkType=tcp` nằm trực tiếp trong `URL.Path` (không có `?`). Hàm `ParseChannelFromRTSP` dùng biểu thức `(?i)(?:^|[/?&])chid=(\d+)`; `IsTVTRTSPPath` kiểm tra sự kết hợp `chid=` cùng `streamtype=` hoặc `linktype=`.
  - *Tích hợp Shinobi NVR*: Luồng âm thanh mặc định của TVT là `G.711` (`PCMU`/`PCMA` 8 kHz), nên `shinobi/sync.go` tự động đặt `acodec = "no"` (`streamAcodec = "no"`, `recordAcodec = "no"`) để giữ mức **0% CPU zero-transcoding**.
- **Đường dẫn RTSP phát lại (`BuildRTSPPlaybackURL` — Zero-CPU Clip Export)**:
  - `rtsp://<user>:<pass>@<host>:554/chID=<1..N>&date=YYYY-MM-DD&time=HH:MM:SS&timelen=<durSec+5>&streamType=main&linkType=tcp`
  - **Múi giờ địa phương NVR**: `date` và `time` bắt buộc tính theo **giờ đồng hồ địa phương của đầu ghi NVR** (được `GetNVRTimezoneLocation` xác định tự động bằng hiệu số `LocalDateTime - UTCDateTime` từ ONVIF `GetSystemDateAndTime`, lưu cache `FixedZone("TVT+HH:MM", ...)` để hoạt động chính xác kể cả khi NVR ở múi giờ DST như AEDT `UTC+11` còn máy chủ `kspcam` ở `UTC+7`).
  - **Bù thời lượng `+5s`**: `timelen = durSec + 5` giúp dòng RTP không bị cắt sớm ở ranh giới kết thúc đoạn clip; kết hợp `StreamPlaybackFast` (`-c:v copy -an -tag:v hvc1 -movflags +faststart`, phân đoạn song song 1–3 luồng) và `StreamNative` (xuất MKV giữ nguyên video + âm thanh G.711 với 0% CPU).

---

## 3. Tầng 1 — Giao Thức Web XML Nguyên Bản `NVMS-9000` & WebSocket (`internal/tvt`)

`Client.ensureAuth(ctx)` luôn thử xác thực Tầng 1 (`loginXML`) trước. Nếu tài khoản có quyền quản trị Web (`admin` hoặc tài khoản NVMS hợp lệ), `c.xmlAuthed = true` và toàn bộ 300+ XML actions trên cổng HTTP `:80` được mở khóa. Nếu `/doLogin` từ chối thông tin đăng nhập (ví dụ tài khoản ONVIF/RTSP như `rtsp` trả `errorCode=536870948`), `ensureAuth` tự động kiểm tra Tầng 2 ONVIF (`GetDeviceInformation`) và chuyển sang chế độ `c.onvifOnly = true` (trừ khi gặp `ErrAccountLocked` `536870951` — dừng ngay không thử lại).

### 3.1 Xác Thực 2 Bước, Giữ `nonce` & Giải Mã `sessionKey` (`client.go`)

1. **Bước 1 — Lấy Challenge (`POST /reqLogin`)**:
   ```xml
   <?xml version="1.0" encoding="utf-8" ?>
   <request version="1.0" systemType="NVMS-9000" clientType="WEB"><token>null</token></request>
   ```
   Phản hồi trả `<nonce>`, `<sessionId>{GUID}</sessionId>` (cắt dấu `{}` thành `sid`), và `<token>`.
2. **Bước 2 — Đăng nhập (`POST /doLogin`, header `Cookie: sessionId=<sid>`)**:
   - `md5Hex = hex_lower(MD5(password))` (32 ký tự ASCII hex thường)
   - `sha512Hex = hex_lower(SHA512(md5Hex + "#" + nonce))` (`ComputePasswordDigest`)
   - Thân XML:
     ```xml
     <?xml version="1.0" encoding="utf-8" ?>
     <request version="1.0" systemType="NVMS-9000" clientType="WEB">
       <token><tok></token>
       <content>
         <userName><![CDATA[<username>]]></userName>
         <password><![CDATA[<sha512Hex>]]></password>
       </content>
     </request>
     ```
   - Phản hồi thành công trả `<sessionKey>` (Base64 AES-ECB) và `<securityVer>`.
   - `Client` giải mã `sessionKey` bằng **`DecryptECBZeroPad(b64Cipher, md5Hex)`** (AES-256-ECB vì `md5Hex` dài 32 byte ASCII, hoặc 16/24 byte; cắt byte đệm `\x00` cuối) và **bắt buộc lưu lại `c.nonce`, `c.sessionKey`, `c.securityVer`** suốt vòng đời phiên (được xóa sạch trong `Close()`).
3. **Gọi lệnh & Tự động đăng nhập lại (`CallXML` / `callXMLBuilder`)**:
   - Mọi lệnh XML gửi `POST /<action>` với header `Content-Type: application/xml; charset=utf-8`, `Cookie: sessionId=<sid>` và vỏ:
     ```xml
     <?xml version="1.0" encoding="utf-8" ?>
     <request version="1.0" systemType="NVMS-9000" clientType="WEB">
       <token><tok></token>
       <!-- inner XML -->
     </request>
     ```
   - Nếu NVR trả `errorCode="536871011"` (`IDCS_LOGIN_OVERTIME`), `callXMLBuilder` tự động gọi lại `loginXML` **đúng 1 lần**, sau đó gọi lại hàm dựng payload (`buildInner`) để bất kỳ khối `<auth>` hay trường mã hóa bằng `sessionKey` nào đều được tính toán lại với `nonce`/`sessionKey` mới nhất.
   - Nếu `Client` đang ở chế độ ONVIF-only (`!c.xmlAuthed`), mọi lệnh gọi `CallXML` trả ngay **`ErrAuthorityDenied`** mà không gửi request vô ích.
   - Khi `Close()`, `Client` gửi `POST /doLogout` (timeout 2s) để giải phóng slot phiên Web trên NVR và xóa sạch `sessionID`, `token`, `nonce`, `sessionKey`, `chIDCache`.

### 3.2 Các Cơ Chế Mật Mã Đặc Thù Của NVMS-9000

| Cơ chế | Công thức / Cấu trúc Wire | Hàm `internal/tvt` | Endpoints sử dụng |
|---|---|---|---|
| **Khối `<auth>` đặc quyền cao** | `<auth><userName>U</userName><password>SHA512(MD5(pw)+"#"+nonce)</password></auth>` | `(*Client).AuthBlockXML()` | `formatDisk`, `restoreDefaults`, `editDiskMode`, `createUser`, `delUser`, `editDevDefaultPwd` |
| **Mã hóa mật khẩu IPC thêm vào NVR** | `Base64(AES-ECB-ZeroPad(plain, sessionKey))` kèm `<password securityVer="1"><![CDATA[...]]></password>` (fallback `Base64(plain)` nếu NVR không trả `sessionKey`) | `EncryptECBZeroPad`, `encryptIPCField` | `createDevList`, `editDev` |
| **Đổi mật khẩu & tạo tài khoản** | `Base64(hex_lower(MD5(pw)))` trong `<oldPassword encryptType="md5">` và `<password encryptType="md5">` | `PasswordMD5Base64` | `editUserPassword`, `createUser` |

### 3.3 Bảng Mã Lỗi `NVMS-9000` (`mapNVMSError`)

| Mã `errorCode` | Ý nghĩa trên Firmware TVT | Sentinel Go (`internal/tvt`) | Hành vi trong `Client` & `kspcam` |
|---|---|---|---|
| `536870943` | Tham số không hợp lệ (`INVALID_PARAM`) | `ErrInvalidParam` | Trả HTTP `400 Bad Request` |
| `536870947` | Sai tên đăng nhập hoặc mật khẩu | `ErrAuthFailed` | Trong `ensureAuth`: thử chuyển sang Tầng 2 ONVIF |
| `536870948` | Xác thực Web thất bại (vd. tài khoản ONVIF-only `rtsp`) | `ErrAuthFailed` | Trong `ensureAuth`: chuyển mượt sang Tầng 2 ONVIF (`onvifOnly = true`) |
| `536870951` | Tài khoản bị khóa tạm thời do đăng nhập sai nhiều lần | `ErrAccountLocked` | **Dừng ngay**, không fallback ONVIF, không retry mù quáng (HTTP `502`) |
| `536870953` | Không đủ quyền thực thi lệnh (`NO_AUTHORITY`) | `ErrAuthorityDenied` | Ánh xạ sang `camera.ErrAuthorityDenied` → HTTP **`403 Forbidden`** |
| `536871004` | Giá trị cấu hình ngoài phạm vi / sai định dạng | `ErrInvalidParam` | Trả HTTP `400 Bad Request` |
| `536871011` | Hết hạn phiên Web (`IDCS_LOGIN_OVERTIME`) | `ErrSessionTimeout` *(alias `ErrSessionExpired`)* | Tự động đăng nhập lại 1 lần + tái tính `<auth>` qua `callXMLBuilder` |

### 3.4 Quy Ước Chuỗi ID Kênh Mờ (`Opaque String GUID @id`) & Dual Watermark

1. **ID kênh là chuỗi mờ (thường là GUID `{...}`), KHÔNG phải số nguyên**:
   - Trong toàn bộ mã nguồn JS của NVMS-9000 v1.4.8/1.4.10, các thuộc tính `<item id="...">`, `<chl id="...">`, `<chlId>`, `<diskId>`, `<authGroupId>`, và `<schedule id="...">` đều là **chuỗi mờ** (ví dụ `{A1B2C3D4-...}` hoặc chuỗi số `"1"`). Ép kiểu `int` sẽ làm hỏng hoàn toàn mọi thao tác đọc/ghi kênh trên các đầu ghi cấp GUID.
   - `Client` duy trì bảng ánh xạ hai chiều (`chIDCache: ch0 -> string`, `idToCh0: string -> ch0`) qua `ChannelID(ctx, ch0)` và `loadChannelIDCache`:
     - Tự động nạp lười từ `POST /queryDevList` (fallback `POST /queryNodeList`).
     - Xếp thứ tự theo các thẻ tường minh `chlIndex` → `chlNum` → `index` (hỗ trợ cả `0-based` lẫn `1-based`) → số nguyên trong `@id` → vị trí tuần tự, và fallback `strconv.Itoa(ch0 + 1)` nếu thiết bị dùng ID số.
     - Tự động gọi `InvalidateChannelIDCache()` ngay sau khi `createDevList`, `editDev`, hoặc `delDevList` thành công.
2. **Hai cặp thẻ Watermark song song (`osd.js` vs `waterMark.js`)**:
   - Giao diện `osd.js` dùng `<watermark><value>...</value><switch>true|false</switch></watermark>`.
   - Giao diện `waterMark.js` dùng `<waterMark><switch>true|false</switch><customText>...</customText></waterMark>`.
   - `parseDualWatermark` đọc hiểu cả hai dạng (ưu tiên `<waterMark>` khi có mặt); `SetOSD` và `SetChlWaterMark` phát đồng thời cả hai thẻ `<watermark>` và `<waterMark>` trong cùng payload `editChlWaterMark` để đảm bảo tương thích trên mọi firmware `1.4.8` và `1.4.10`.
3. **Các tên thẻ đặc thù / chính tả firmware cần lưu ý**:
   - `queryBasicCfg`: thẻ phiên bản nhân Linux trên NVMS-9000 viết sai chính tả là **`<kenerlVersion>`** (parser đọc `<kenerlVersion>` trước rồi fallback `<kernelVersion>`).
   - `queryDiskInfo` **KHÔNG TỒN TẠI** trên NVMS-9000 v1.4.8/1.4.10: mọi thao tác đọc ổ cứng & S.M.A.R.T. phải dùng bộ endpoint thật `queryStorageDevInfo` + `queryDiskStatus` + `queryDiskDetailInfo` + `queryDiskSmartInfo` + `queryAllDisksHealthStatus` + `queryDiskHealthDetailInfo`.

### 3.5 Danh Mục Đầy Đủ Các NVMS-9000 XML Actions Đã Triển Khai (`internal/tvt`)

#### A. Phiên, Hệ Thống, Khả Năng & Khôi Phục (`client.go`, `xml_plane.go`, `xml_system_net.go`)

| Action (`POST /<action>`) | Chức năng & Thẻ XML chính | Phương thức Go |
|---|---|---|
| `reqLogin` / `doLogin` / `doLogout` | Handshake nonce + `SHA512(MD5(pw)+"#"+nonce)`, `sessionKey`, `securityVer`, đăng xuất | `ProbePreLogin`, `loginXML`, `Close` |
| `queryBasicCfg` | `name`, `productModel`, `softwareVersion`, `hardwareVersion`, `kenerlVersion`, `mcuVersion`, `sn`, `deviceNumber`, `videoType`, `apiVersion`, `onvifVersion` | `GetBasicCfg`, `getBasicCfgXML` |
| `querySystemCaps` | `chlMaxCount`, `ipChlMaxCount`, `poeChlMaxCount`, `supportRaid`, `supportFaceMatch`, `supportPlateMatch`, `supportAlarmAudioConfig`, `supportModifyPoeMode`, `supportDiskHealth`, `supportSmartTrack` | `GetSystemCaps` |
| `queryTimeCfg` / `editTimeCfg` | `timezoneInfo{timeZone, daylightSwitch}`, `synchronizeInfo{type=manually\|NTP, ntpServer, currentTime}`, `formatInfo{date, time}` | `GetTimeCfgXML`, `SetTimeCfgXML` |
| `queryAutoMaintenance` / `editAutoMaintenance` | `autoMaintenanceCfg{switch, interval[1..365], time[HH:MM]}` | `GetAutoMaintenance`, `SetAutoMaintenance` |
| `reboot` | Khởi động lại thiết bị từ xa | `rebootXML` |
| `exportConfig` | Kích hoạt tạo gói sao lưu cấu hình (`fileId`, `fileName`) trước khi tải qua WebSocket | `ExportConfigBackupXML` |
| `restoreDefaults` | Khôi phục cài đặt gốc an toàn giữ nguyên mạng: `<exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch>` + **`AuthBlockXML()`** | `RestoreDefaultsExceptNetworkXML` |

#### B. Lưu Trữ, Chế Độ Đĩa & Sức Khỏe S.M.A.R.T. (`xml_plane.go`, `xml_smart.go`)

| Action (`POST /<action>`) | Chức năng & Thẻ XML chính | Phương thức Go |
|---|---|---|
| `queryStorageDevInfo` | `cycleRecord`, `diskList>item@id{name, diskInterfaceType, slotIndex, serialNum, model, firmwareVersion, size, freeSpace, recStartDate, recEndDate, diskStatus, diskEncryptStatus, property, diskGroup}`, `raidList` | `GetStorageDevInfo`, `GetStorageInfo` |
| `queryDiskStatus` | Trạng thái R/W & mã hóa từng đĩa (`diskStatus`: `read/write` \| `read` \| `bad`, `diskEncryptStatus`, `property`) | `GetDiskStatus` |
| `queryDiskDetailInfo` | Chi tiết mở rộng cho 1 `<condition><diskId>...</diskId></condition>` | `GetDiskDetailInfo` |
| `queryDiskSmartInfo` | `<condition><diskId/></condition>` → `diskStatus`, `powerOnDays`, `powerOnHours`, `temperature`, `smartItems>item@id{name, value, worstValue, threshold, rawValue, smartStatus}` | `GetDisksSMART` |
| `queryAllDisksHealthStatus` | Tổng quan tình trạng sức khỏe toàn bộ đĩa (`normal` \| `advisory` \| `warning`) | `GetDisksSMART` |
| `queryDiskHealthDetailInfo` | Chi tiết sức khỏe, nhiệt độ, `powerOnDays`, model/serial cho 1 `diskId` | `GetDisksSMART` |
| `formatDisk` | Định dạng đĩa `<diskIds type="list"><item>...</item></diskIds>` + **`AuthBlockXML()`** | `FormatDisk` |
| `queryDiskMode` / `editDiskMode` | Chế độ đĩa & RAID (`diskMode`, `raidSwitch`, `diskList>item@id{property, diskGroup}`); ghi yêu cầu **`AuthBlockXML()`** | `GetDiskMode`, `SetDiskMode` |

*Quy tắc phân loại sức khỏe S.M.A.R.T. (`ClassifyDiskSMARTHealth`)*:
- **Nhiệt độ**: `< 55°C` → `healthy`; `55..59°C` → `warning` (`high_temperature`); `>= 60°C` → `critical` (`critical_temperature`). Hỗ trợ giải mã byte thấp `raw & 0xFF` cho thuộc tính ATA `194`/`190` khi đóng gói 48-bit.
- **Sector & Ngưỡng ATA**: `UncorrectableSectors > 0` (ID `187`/`198`) → `critical`; `ReallocatedSectors >= 100` (ID `5`/`196`) → `critical` (`> 0` → `warning`); `PendingSectors >= 10` (ID `197`) → `critical` (`> 0` → `warning`); bất kỳ thuộc tính nào có `Value <= Threshold` → `critical`; đọc thêm `ReadErrorRate` (ID `1`), `PowerOnHours` (ID `9` hoặc `powerOnDays * 24`), `CRCErrors` (ID `199`).

#### C. Luồng Video, ISP, OSD, Che Riêng Tư, Âm Thanh & Răn Đe (`xml_plane.go`, `xml_media_events.go`)

| Action (`POST /<action>`) | Chức năng & Thẻ XML chính | Phương thức Go |
|---|---|---|
| `queryNodeEncodeInfo` / `editNodeEncodeInfo` | Luồng chính: `<an res fps QoI audio bitType>`, `<mn>`, `<main enct aGOP mGOP>` (`H265`, `H265S`, `H264`, `H264S`, `MJPEG`) | `probeAllXML`, `SetStreamConfig` |
| `queryNetworkNodeEncodeInfo` / `editNetworkNodeEncodeInfo` | Luồng phụ: `<sub res fps QoI bitType enct GOP>` | `probeAllXML`, `SetStreamConfig` |
| `snapChlPicture` | Chụp ảnh JPEG mã hóa Base64 cho `<chlId>` | `snapshotXML` |
| `queryChlVideoParam` / `editChlVideoParam` | `<chl id="...">`: `bright`, `contrast`, `hue`, `saturation`, `sharpen{switch,value}`, `denoise{switch,value}`, `flipSwitch`, `mirrorSwitch`, `imageRotate`, `WDR{switch,value}`, `backlightCompensation{mode,HWDRLevel}`, `IRCutMode`, `smartIR{switch,level}`, `Whitelight{WhitelightMode,WhitelightStrength}`, `whiteBalance{mode,red,blue}`, `antiflicker`, `fogReduction`, `shutter`, `gain` | `GetChlVideoParam`, `SetChlVideoParam` |
| `queryIPChlORChlOSD` / `editIPChlORChlOSD` | `chlName{switch, X, Y, name}`, `time{switch, X, Y, dateFormat, timeFormat}` | `GetChannelOSD`, `GetChlOSD`, `SetChlOSD` |
| `queryChlWaterMark` / `editChlWaterMark` | Watermark kép (`<watermark>` + `<waterMark>`) | `GetChlWaterMark`, `SetChlWaterMark`, `SetOSD` |
| `queryIPChlORChlLogo` / `editIPChlORChlLogo` | Logo phủ trên video (`switch`, `opacity`, `X`, `Y`) | `GetChlLogo`, `SetChlLogo` |
| `queryPrivacyMask` / `editPrivacyMask` | Tối đa 4 vùng che riêng tư: `privacyMask>item@id{switch, rectangle{X,Y,width,height}, color=black\|white\|gray}` | `GetPrivacyMask`, `SetPrivacyMask` |
| `queryAudioStreamConfig` / `editAudioStreamConfig` | `audioInSwitch`, `audioEncode` (`G711A`/`G711U`/`AAC`), `audioInput` (`MIC`/`LIN`), `audioOutput`, `loudSpeaker`, `volume{micInVolume, linInVolume, audioOutVolume}`, `denoiseSwitch` | `GetAudioStreamConfig`, `SetAudioStreamConfig` |
| `queryWhiteLightAlarmOutCfg` / `editWhiteLightAlarmOutCfg` | Răn đe đèn trắng: `lightSwitch`, `durationTime` (`1..60s`), `frequency` | `GetWhiteLightAlarmOut`, `SetWhiteLightAlarmOut` |
| `queryAudioAlarmOutCfg` / `editAudioAlarmOutCfg` | Răn đe loa hú/cảnh báo âm thanh: `switch`, `audioType`, `alarmTimes`, `audioVolume` | `GetAudioAlarmOut`, `SetAudioAlarmOut` |
| `getAlarmOutStatus` / `setAlarmOutStatus` | Đọc/kích hoạt trạng thái ngõ ra cảnh báo (relay) | `GetAlarmOutStatus`, `SetAlarmOutStatus` |

#### D. Chuyển Động, AI SMD/Tripwire/Perimeter, Ngoại Lệ & PTZ/SmartTrack (`xml_media_events.go`)

| Action (`POST /<action>`) | Chức năng & Thẻ XML chính | Phương thức Go |
|---|---|---|
| `queryMotion` / `editMotion` | Truy vấn 2 phần: `<requireField><param/></requireField>` (`switch`, `sensitivity@min/@max`, `holdTime`, `area>item`, FW `1.4.10+` `<objectFilter><person><car><motor>`) và `<requireField><trigger/></requireField>` (`sysRec`, `alarmOut`, `preset`, `sysSnap`, `buzzerSwitch`, `popVideoSwitch`, `emailSwitch`, `sysAudio`, `pushSwitch`) | `GetMotionXML`, `SetMotionXML` |
| `queryTripwire` / `editTripwire` | Hàng rào ảo / vượt vạch (`switch`, `holdTime`, `objectFilter{person,car,motor}`, `lines`) | `GetTripwire`, `SetTripwire` |
| `queryPerimeter` / `editPerimeter` | Xâm nhập vùng cấm (`switch`, `holdTime`, `objectFilter{person,car,motor}`, `regions`) | `GetPerimeter`, `SetPerimeter` |
| `queryAbnormalTrigger` / `editAbnormalTrigger` | 7 loại ngoại lệ: `diskFull`, `diskRWError`, `networkBreak`, `ipConflict`, `illegalAccess`, `noDisk`, `raidException` + `triggerAlarmOut`, `buzzerSwitch`, `emailSwitch`, `popVideoSwitch`, `sysAudio`, `pushSwitch` | `GetAbnormalTrigger`, `SetAbnormalTrigger` |
| `ptzMoveCall` | `<chlId>`, `<actionType>` (`Up`, `Down`, `Left`, `Right`, `LeftUp`, `RightUp`, `LeftDown`, `RightDown`, `ZoomIn`, `ZoomOut`, `Near`, `Far`, `IrisOpen`, `IrisClose`, `StopAction`), `<speed>` (`1..8`) | `PTZMoveXML` |
| `goToPtzPreset` / `queryChlPresetList` / `editChlPresetPosition` / `editChlPreset` / `delChlPreset` | Gọi, liệt kê (`presets@maxCount`), lưu vị trí, đặt tên, xóa điểm đặt sẵn PTZ (`1..255`) | `GotoPTZPresetXML`, `GetPTZPresetsXML`, `SetPTZPresetXML`, `DeletePTZPresetXML` |
| `queryBallIPCATCfg` / `editBallIPCATCfg` | **TVT SmartTrack** (tự động bám theo mục tiêu PTZ): `autoTrackSwitch`/`switch`, `trackDuration`, `returnHomeSwitch`, `returnHomeTime`, `sensitivity` | `GetBallIPCATCfg`, `SetBallIPCATCfg` |

#### E. Mạng, Cổng Dịch Vụ, P2P/NAT, Bảo Mật, Lịch Ghi Hình, Kênh NVR, PoE, Nhật Ký & Tài Khoản (`xml_system_net.go`, `xml_plane.go`)

| Action (`POST /<action>`) | Chức năng & Thẻ XML chính | Phương thức Go |
|---|---|---|
| `queryNetCfgV2` / `editNetCfgV2` | `defaultNic`, `curWorkMode`, `nicConfigs>item@id{ip, mask, gateway, dhcpSwitch, mtu, dns1, dns2, ipv4DnsDhcpSwitch, mac, ipV6Switch, ipV6}` | `GetNetCfgV2`, `SetNetCfgV2` |
| `queryNetStatus` | Trạng thái link, tốc độ, `rxRate`/`txRate` từng NIC | `GetNetStatus` |
| `queryNetPortCfg` / `editNetPortCfg` | `httpPort`, `httpsPort`, `netPort`, `posPort`, `virtualHostEnabled` | `GetNetPortCfg`, `SetNetPortCfg` |
| `queryRTSPServer` / `editRTSPServer` | `rtspServerSwitch`, `rtspAuthType` (`digest`/`basic`/`none`), `rtspPort`, `anonymousAccess` | `GetRTSPServer`, `SetRTSPServer` |
| `queryApiServer` / `editApiServer` | `apiserverSwitch`, `authenticationType`, `port` | `GetApiServer`, `SetApiServer` |
| `queryUPnPCfg` / `editUPnPCfg` | `switch`, `mappingType` (`auto`/`manual`), `ports>item{portType, externalPort, internalPort, status}` | `GetUPnPCfg`, `SetUPnPCfg` |
| `queryP2PCfg` / `editP2PCfg` | `switch@index`, `natServerState`, `natServerType` (`NAT1_0`/`NAT2_0`), `sn`, `qrCodeContent` *(không bao giờ truy vấn mã bảo mật cloud thô)* | `GetP2PCfg`, `SetP2PCfg` |
| `querySecurityAccess` / `editSecurityAccess` | `switch`, `allowAnonymous`, `authMode`, `hasSecurityCode` *(chỉ ghi `NewSecurityCode`, gắn `json:"-"`, tuyệt đối không echo)* | `GetSecurityAccess`, `SetSecurityAccess` |
| `queryOnvifCfg` / `editOnvifCfg` | `switch`/`onvifSwitch`, `authType`, `version`, `discoverySwitch` | `GetOnvifCfg`, `SetOnvifCfg` |
| `queryPasswordSecurity` / `editPasswordSecurity` | `pwdSecLevel` (`weak`/`medium`/`strong`), `expiration`, `lockEnable`, `lockTimes`, `lockDuration` | `GetPasswordSecurity`, `SetPasswordSecurity` |
| `queryBlackAndWhiteList` / `editBlackAndWhiteList` | Bộ lọc IP: `switch`, `filterType` (`allow`/`refuse`), `filterList>item>ip` | `GetBlackAndWhiteList`, `SetBlackAndWhiteList` |
| `queryArpCfg` / `editArpCfg` | Chống giả mạo ARP: `switch`, `autoBind`, `gatewayIp`, `gatewayMac` | `GetArpCfg`, `SetArpCfg` |
| `queryRecordScheduleList` / `editRecordScheduleList` / `queryScheduleList` / `querySchedule` / `editSchedule` | Ánh xạ kênh ↔ GUID mẫu lịch (`scheduleRec`, `motionRec`, `alarmRec`, `intelligentRec`) và chi tiết khung giờ tuần (`weekly>day>item`) | `GetRecordScheduleXML`, `SetRecordScheduleXML` |
| `queryRecordDistributeInfo` / `editRecordDistributeInfo` | `loopRecSwitch`, `doubleStreamRecSwitch`, ngân sách băng thông (`maxBitrate`, `usedBitrate`, `remainBitrate`) | `GetRecordDistributeInfo`, `SetRecordDistributeInfo` |
| `queryRecStatus` / `queryChlRecLog` | Trạng thái ghi trực tiếp (`on`/`off`/`abnormal`, độ phân giải, FPS, `recTypes`) & tra cứu đoạn ghi | `GetRecStatus`, `findRecordingsXML` |
| `queryDevList` / `queryOnlineChlList` / `queryChlStatus` / `queryPoePower` | Danh sách kênh IP (ID chuỗi mờ), trạng thái online/motion/AI/recording, tổng công suất & công suất từng cổng PoE (`totalPower`, `remainPower`, `poePort`) | `GetDevListDetailed`, `GetOnlineChlList`, `GetChlStatus`, `GetPoePower` |
| `queryLanFreeDeviceList` / `createDevList` / `editDev` / `delDevList` | Quét camera chưa gán trên LAN/PoE; thêm/sửa kênh IP (mã hóa mật khẩu IPC bằng AES-ECB-ZeroPad); xóa kênh theo ID chuỗi | `DiscoverLanFreeDevices`, `AddDevList`, `EditDev`, `DeleteDevList` |
| `queryLog` | Tra cứu nhật ký kiểm toán phân trang (`pageIndex`, `pageSize` ≤ 500, `logType="LOG_ALL"`, UTC `startTime`/`endTime`) | `QueryLogsXML` |
| `queryUserList` / `queryAuthGroupList` / `queryOnlineUserInfo` | Danh sách tài khoản (không có hash mật khẩu), nhóm quyền, phiên đang trực tuyến (`loginType`, `ip`, `time`, `previewChlCount`, `playbackChlCount`) | `GetUserListXML`, `GetOnlineUsersXML` |
| `createUser` / `delUser` / `editUserPassword` | Tạo/xóa tài khoản (kèm **`AuthBlockXML()`**) và đổi mật khẩu (`PasswordMD5Base64`) | `CreateUserXML`, `DeleteUserXML`, `EditUserPasswordXML` |

*Lưu ý về ngắt phiên (`KickSession`)*: Giao thức NVMS-9000 không cung cấp XML action nào để cưỡng chế ngắt phiên người dùng trực tuyến (`queryOnlineUserInfo` chỉ đọc). Adapter trả về lỗi **`ErrUnsupported`** trung thực.

### 3.6 Tải Bản Sao Lưu Cấu Hình Nhị Phân Qua WebSocket (`ws_backup.go`)

Khác với Dahua/Xiongmai xuất cấu hình qua RPC/HTTP trực tiếp, NVMS-9000 sử dụng luồng hai bước HTTP XML + WebSocket nhị phân trên cùng cổng `:80` (triển khai thuần Go dùng `github.com/coder/websocket` sẵn có trong `go.mod`):

1. **Khởi tạo tệp sao lưu**: Gửi `POST /exportConfig` (XML có phiên) → NVR trả `<fileId>` (mặc định `"config_file"`) và `<fileName>` (mặc định `"tvt_config_backup.cfg"`).
2. **Mở kết nối WebSocket**: Quay số `ws://<host>:<port>/requestWebsocketConnection?sessionID=<sid>` (hoặc `wss://` khi dùng HTTPS) kèm header `Cookie: sessionId=<sid>`.
3. **Bắt đầu & Xác nhận từng khối (Text JSON Control Messages)**:
   - Client gửi: `{"url": "/device/file/download/start", "data": {"file_id": "<fileId>"}}`.
   - Khi nhận khối có số thứ tự `seq`, client xác nhận: `{"url": "/device/file/download/confirm", "data": {"file_id": "<fileId>", "seq": <seq>}}`.
   - Khi nhận cờ hoàn tất (`/download/end`, `status: "complete"/"finished"`, `end: true`, `eof: true`, hoặc đủ `file_size`), client gửi `{"url": "/device/file/download/stop", "data": {"file_id": "<fileId>"}}` và đóng sạch.
4. **Bóc tiêu đề khung nhị phân (`stripNVMSWSBinaryFrame`)**:
   - **Định dạng A — Magic `"1111"` (`0x31313131`, 16 byte cố định)**:
     ```text
      0..3        4..7             8..11              12..15             16..(16+hdrLen)  (16+hdrLen)..
     +-----------+----------------+------------------+------------------+----------------+--------------+
     | "1111"    | ver/frameType  | jsonHeaderLen LE | payloadLen LE    | JSON meta      | Raw payload  |
     +-----------+----------------+------------------+------------------+----------------+--------------+
     ```
   - **Định dạng B — 4-byte độ dài JSON header (LE hoặc BE)**: `[0:4]` độ dài `N`, `[4:4+N]` chuỗi JSON `{...}`, `[4+N:]` dữ liệu nhị phân thô.
5. **Giới hạn & Bảo mật**: Trần bộ nhớ **`64 MiB`** (`maxConfigBackupBytes = 64 << 20`). Kết quả `ConfigBackupResult` tính `SHA256` + `SizeBytes` (`Format: "tvt-nvms-config"`), còn mảng byte thô `OpaquePayload` gắn thẻ **`json:"-"`** để không bao giờ rò rỉ dữ liệu cấu hình nhị phân qua REST API hay MCP.

---

## 4. Tầng 2 — ONVIF 19.6 SOAP over HTTP `:80` (`onvif_plane.go`, `onvif_ext.go`)

Khi thiết bị TVT được kết nối bằng tài khoản phân quyền riêng cho ONVIF/RTSP (tạo qua `NetCfg/onvif.js`, ví dụ tài khoản `rtsp`), cổng `:80` từ chối `/doLogin` với `536870948` nhưng mở toàn bộ **12 dịch vụ ONVIF 19.6** với mã HTTP `200`.

### 4.1 Xác Thực `WS-UsernameToken` & Phân Loại SOAP Fault

- Mọi cuộc gọi SOAP (`Content-Type: application/soap+xml; charset=utf-8`) đính kèm `WS-UsernameToken PasswordDigest`:
  - Tạo `nonce` ngẫu nhiên 16 byte và dấu thời gian UTC `created` (`2006-01-02T15:04:05Z`).
  - `PasswordDigest = Base64(SHA1(nonceBytes || createdBytes || passwordBytes))`.
- **Phân loại lỗi SOAP**:
  - HTTP `401`/`403` hoặc nội dung chứa `NotAuthorized` / `FailedAuthentication` → **`ErrAuthFailed`**.
  - `ter:ActionNotSupported` hoặc `ter:OptionalActionNotImplemented` → **`ErrUnsupported`**.
- **Fallback đường dẫn chữ hoa/thường (`soapCallPaths`)**: Khi một endpoint trả HTTP `404`, client tự động thử các biến thể chuẩn (ví dụ `/onvif/Media2` → `/onvif/media2`, `/onvif/SearchRecording` → `/onvif/search` → `/onvif/search_service`, `/onvif/Imaging` → `/onvif/imaging`, `/onvif/PTZ` → `/onvif/ptz`, `/onvif/DeviceIO` → `/onvif/deviceio` → `/onvif/device_service`).

### 4.2 Danh Sách 12 Dịch Vụ ONVIF 19.6 Đã Xác Minh Thực Địa

| # | Dịch vụ ONVIF 19.6 | Endpoint chính trên TVT | Quy ước Token & Lệnh đã xác minh HTTP `200` |
|---:|---|---|---|
| 1 | **Device** (`tds`) | `/onvif/device_service` | `GetDeviceInformation`, `GetScopes`, `GetServices(IncludeCapability=true)`, `GetHostname`, `GetDiscoveryMode`, `GetNetworkInterfaces`/`SetNetworkInterfaces`, `GetDNS`/`SetDNS`, `GetNetworkDefaultGateway`/`SetNetworkDefaultGateway`, `GetNetworkProtocols`/`SetNetworkProtocols`, `GetSystemDateAndTime`/`SetSystemDateAndTime`, `GetNTP`/`SetNTP`, `GetUsers`/`CreateUsers`/`DeleteUsers`, `SystemReboot` *(lưu ý: `GetSystemLog` trả HTTP 400)* |
| 2 | **Media1** (`trt`) | `/onvif/Media1` | `GetProfiles` (`Profile_<ch1>_<stream>`), `GetSnapshotUri` *(lưu ý: bỏ sót kênh cuối)* |
| 3 | **Media2** (`tr2`) | `/onvif/Media2` | `GetVideoEncoderConfigurations` (`entities_<ch1>_<stream>_1`, báo đúng `H265` vs `H264`), `GetVideoEncoderConfigurationOptions` (độ phân giải, `MaxFPS`, `GovLengthRange 6..90`, bitrate), `SetVideoEncoderConfiguration`, `GetOSDs`/`SetOSD`/`GetOSDOptions` *(bao phủ đủ 1..N kể cả kênh cuối!)*, `GetAudioEncoderConfigurations`/`GetAudioEncoderConfigurationOptions`/`SetAudioEncoderConfiguration` *(PCMU/G711 128 kbps)* *(lưu ý: `GetMasks` trả HTTP 400)* |
| 4 | **Imaging** (`timg`) | `/onvif/Imaging` | `GetImagingSettings`, `SetImagingSettings`, `GetOptions` (token `entities_<ch1>_0_1` với fallback `DeviceIO`/`Media1`: `Brightness 0..100`, `ColorSaturation 0..100`, `Contrast 0..100`, `Sharpness 0..255`, `WhiteBalance AUTO/MANUAL + CrGain/CbGain 0..100`, `BacklightCompensation`, `WideDynamicRange`, `IrCutFilter`) |
| 5 | **PTZ** (`tptz`) | `/onvif/PTZ` | `ContinuousMove`, `Stop`, `GetPresets`, `GotoPreset`, `SetPreset`, `RemovePreset`, `GetStatus` (`Profile_<ch1>_0` với fallback `Media1.GetProfiles`) |
| 6 | **DeviceIO** (`tmd`) | `/onvif/DeviceIO` | `GetVideoSources` (lấy `VideoSourceToken` cho Imaging) |
| 7 | **Recording** (`trc`) | `/onvif/Recording` | `GetRecordings` (`Record_<ch1>_0` — liệt kê đủ toàn bộ `1..N` kể cả kênh cuối!) |
| 8 | **SearchRecording** (`tse`) | `/onvif/SearchRecording` | `GetRecordingSummary`, `GetRecordingInformation` (~25ms `O(1)`), `FindEvents`, `GetEventSearchResults`, `EndSearch` |
| 9 | **Replay** (`trp`) | `/onvif/Replay` | Khả năng phát lại ONVIF Profile G (phát lại thực tế dùng RTSP `:554` nhanh hơn) |
| 10 | **Events** (`tev`) | `/onvif/Events` | Nguồn sự kiện ONVIF (được lọc qua chủ đề `tns1:RecordingHistory/Recording/State` trong `SearchRecording`) |
| 11 | **Analytics** | `/onvif/Analytics` | Dịch vụ mở nhưng quảng bá **`RuleSupport=false`** → AI/SMD cần Tầng 1 XML |
| 12 | **Receiver** | `/onvif/Receiver` | `GetReceivers` (thông tin nhận luồng NVR) |

### 4.3 Dị Biệt Nghiêm Trọng: Lỗi Off-By-One Kênh Cuối Trên ONVIF (`Ch16` & `Ch04`)

Trên cả hai thế hệ firmware thực địa (`NVR-0816B2-16P` FW `1.4.8` tại `Ch16` và `NVR-0804B1-4P` FW `1.4.10` tại `Ch04`), máy chủ ONVIF của TVT mắc lỗi **off-by-one** ở kênh cuối cùng `N`:

| Thành phần ONVIF / HTTP / RTSP | Kênh `1 .. N-1` | Kênh cuối `N` (`Ch16` trên 16P / `Ch04` trên 4P) |
|---|---|---|
| `Media1.GetProfiles` & `Media1.GetSnapshotUri` | Thành công (`Profile_<ch1>_<stream>`) | **Bị bỏ sót / SOAP Fault `ter:NoProfile`** |
| `Media2.GetVideoEncoderConfigurations` | Thành công (`entities_<ch1>_<stream>_1`) | **Bị bỏ sót / SOAP Fault `ter:NoConfig`** |
| `DeviceIO.GetVideoSources` & `Imaging.*` | Thành công (`entities_<ch1>_0_1`) | **Bị bỏ sót** |
| **`Media2.GetOSDs`** | Thành công | **THÀNH CÔNG** — trả đúng tên kênh thật (vd. `"Table 15"`, `"Table 2"`)! |
| **`Recording.GetRecordings` & `SearchRecording`** | Thành công (`Record_<ch1>_0`) | **THÀNH CÔNG** — đủ track `Record_16_0`, `Record_4_0` & khoảng ghi! |
| **RTSP `:554` (`/chID=<N>&...`)** | Thành công | **THÀNH CÔNG** (`chID=16`, `chID=4`) |
| **Chụp ảnh trực tiếp `GET /onvif/snapshot?<ch1>_<stream>`** | Thành công (HTTP Digest/Basic) | **THÀNH CÔNG** — trả JPEG hợp lệ (`120,228B` trên `Ch16`, `104,701B` trên `Ch04`)! |

**Cách `internal/tvt` khắc phục triệt để**:
1. **Chụp ảnh 3 tầng (`Snapshot` + `snapshotONVIF` + `httpGetDigestBasic`)**:
   - Nếu có Tầng 1 XML: thử `POST /snapChlPicture` trước.
   - Tầng 2 ONVIF (`snapshotONVIF`): thử `Media1.GetSnapshotUri` trước; khi gặp `ter:NoProfile` (kênh cuối) hoặc lỗi tải ảnh, **tự động gọi trực tiếp `GET http://<host>:<port>/onvif/snapshot?<ch0+1>_<stream>`**.
   - Hàm `httpGetDigestBasic` gửi yêu cầu thăm dò không xác thực trước (tránh lộ Basic rõ ràng lên NVR hỗ trợ Digest), sau đó xử lý chuẩn **RFC 2617 HTTP Digest** (`MD5` & `MD5-sess`, hỗ trợ cả `qop="auth"` lẫn không `qop`, lọc đúng khi server nối nhiều scheme `Digest ..., Basic ...`), rồi mới fallback sang HTTP Basic; xác thực tiêu đề JPEG SOI (`0xFF 0xD8`, kích thước > 200 byte, trần 8 MiB).
   - Tầng 3 cuối cùng: `snapshotRTSP` gọi `ffmpeg` cắt 1 khung TCP từ RTSP `:554`.
2. **Liệt kê đủ `1..N` kênh cùng tên OSD thật (`getRemoteDevicesONVIF`)**:
   - Hợp nhất đồng thời 3 nguồn: `Recording.GetRecordings` (`Record_<ch1>_0`) + `Media2.GetOSDs` (lấy `PlainText` tên kênh thật như `"Table 15"`, `"Table 2"`) + `Media2.GetVideoEncoderConfigurations`/`Media1.GetProfiles`. Nhờ vậy kênh cuối không bao giờ biến mất khỏi danh sách kênh NVR ngay cả khi dùng tài khoản `rtsp`.

### 4.4 Tra Cứu Lịch Sử Ghi Hình ONVIF Profile G (`findRecordingsONVIF`)

`FindRecordings` ưu tiên ONVIF Profile G trước vì hoạt động đồng nhất trên cả hai loại tài khoản (Admin XML & `rtsp` ONVIF) và cho ranh giới thời gian UTC chính xác tới từng giây (chỉ fallback sang `queryChlRecLog` XML khi ONVIF lỗi):

1. Gọi `GetRecordingInformation(Record_<ch1>_0)` trong 1 vòng khứ hồi (`~25ms`, độ phức tạp `O(1)`) để lấy `[EarliestRecording, LatestRecording]` và cắt khoảng truy vấn `[start, end]`.
2. Chia khoảng truy vấn thành các phân đoạn ngược chiều thời gian tối đa **24 giờ** (mới nhất trước, chừa ngân sách an toàn `4s` trước `ctx.Deadline` để luôn trả đoạn mới nhất thay vì timeout) và gọi `FindEvents` lọc chặt theo chủ đề:
   `tns1:RecordingHistory/Recording/State` (`IsRecording=true/false`, `IncludeStartState=true`, `KeepAliveTime=PT10S`).
3. Phân trang tối đa 40 trang (`MaxResults=200`, `WaitTime=PT2S`) qua `GetEventSearchResults`, ghép các khoảng cách nhau ≤ `3s` (`coalesceRecordings`), và **luôn gọi `defer EndSearch(SearchToken)`** (timeout `2s`) để tránh rò rỉ bộ đếm phiên tìm kiếm trên NVR.
4. **Không bịa khối ghi hình giả**: Nếu `FindEvents` hoàn tất với 0 sự kiện → trả về mảng rỗng `nil` (không tạo khối 1 giờ giả trên khoảng trống ghi chuyển động). Chỉ degrade sang `sliceHourlyRecordings` khi khoảng truy vấn cực dài (`> 7 ngày`) hoặc NVR không hỗ trợ `FindEvents`.
