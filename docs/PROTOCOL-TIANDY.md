# Đặc Tả Giao Thức Tiandy Technologies (`internal/tiandy` — Dual-Auth HTTP `:80`/`:8081` Digest & SessionCheck/Logon, ONVIF & RTSP)

Tài liệu kỹ thuật chi tiết cho toàn bộ hệ sinh thái Camera IP và Đầu ghi NVR **Tiandy Technologies** (`TC-C130N`, `TC-C131N`, `TC-C14XN`, dòng IPC 2025 và đầu ghi NVR `TC-R3440`), được triển khai **100% thuần Go (`CGO_ENABLED=0`)**, không cgo, không thư viện C NetSDK và không phụ thuộc thêm gói bên thứ ba trong `go.mod`.

Toàn bộ cấu trúc XML, cơ chế xác thực kép, mã lỗi `<ResponseStatus>`, đường dẫn RTSP/ONVIF và các điểm dị biệt firmware dưới đây đã được khảo sát chỉ-đọc (read-only) trực tiếp trên 40 thiết bị Tiandy thực tế gồm cả ba thế hệ firmware (`NVSS_V26.1`, `NVSS_V26.2`, IPC 2025 và NVR `TC-R3440`).

Để xem bảng ánh xạ đầy đủ 35 interface `internal/camera` (12 Core + 12 iVMS + 10 SmartPSS/NVR + `NVRHealthConfig`), schema REST/MCP và cơ chế suy giảm trang nhã giữa IPC và NVR, xem thêm [TIANDY-CGI-API.md](TIANDY-CGI-API.md).

---

## 1. Ma Trận Phần Cứng & Firmware Thực Địa

| Thuộc tính | IPC 2022–2023 (`TC-C14XN`) | IPC 2024 (`TC-C130N` / `TC-C131N`) | IPC Thế Hệ 2025 | Đầu Ghi NVR (`TC-R3440`) |
|---|---|---|---|---|
| **Hãng / OUI MAC** | Tiandy (`e4:e6:6c`) | Tiandy (`e4:e6:6c`) | Tiandy (`e4:e6:6c`) | Tiandy (`e4:e6:6c`) |
| **Firmware tiêu biểu** | `NVSS_V26.1.1.20230815` | `NVSS_V26.2.01.20240425_SP1` / `20240604_SP1` | Firmware 06/2025 (`jsencrypt.min.js.gz`) | NVR đa kênh (4–40 kênh) |
| **Cổng TCP mở** | **`80`** (HTTP), **`554`** (RTSP), **`3001`** (NetSDK) | **`80`**, **`554`**, **`3001`** | **`80`**, **`554`**, **`3001`** | **`8081`** (HTTP), **`554`** (RTSP), **`3002`** |
| **Chế độ xác thực HTTP** | HTTP Digest (`realm="CGI"`, `MD5`, `qop="auth"`) | HTTP Digest (`realm="CGI"`, `MD5`, `qop="auth"`) | `SessionCheck` → `Logon` → `HttpSession` | `SessionCheck` → `Logon` → `HttpSession` |
| **Ảnh chụp HTTP thuần Go** | `GET /onvif/getsnapshot/?channel=1` (~138 KB JPEG) | `GET /onvif/getsnapshot/?channel=1` (~155 KB JPEG) | `GET /onvif/getsnapshot/?channel=1` | Fallback RTSP `/cam/realmonitor` |
| **Luồng RTSP chuẩn** | `/1/1?transmode=unicast&profile=vam` | `/1/1?transmode=unicast&profile=vaom` | `/1/1?transmode=unicast&profile=vaom` | `/cam/realmonitor?channel=N&subtype=S` |
| **Âm thanh RTSP** | G.711A / G.711U (`PCMA`/`PCMU`) | G.711A / G.711U (`PCMA`/`PCMU`) | G.711A / G.711U | G.711A / G.711U |

---

## 2. Nhận Diện Thiết Bị, Khám Phá LAN & Đường Dẫn RTSP (`discovery.go`)

### 2.1 Phân Tách Tuyệt Đối Tiandy vs Seetong vs Hikvision (`ProbeHTTPBanner`)

Trong mạng LAN hỗn hợp nhiều hãng camera, `tiandy.ProbeHTTPBanner` nhận diện Tiandy không cần đăng nhập theo 3 bước xác định 100%:

1. **Loại trừ nhanh Seetong/Topsee**: Nếu HTTP trả header `Server: TpseeCAM` hoặc `gSOAP/2.8` (Seetong mở cổng `8091`/`3000`, đóng `3001`), từ chối ngay (`IsTiandy = false`).
2. **Kiểm tra `GET /conf/conf.js`** (tự động cắt UTF-8 BOM `0xEF 0xBB 0xBF`): Cả firmware 2022–2024 lẫn 2025 đều trả HTTP `200` chứa cấu hình giao diện `theme: "tiandy"`.
3. **Kiểm tra `GET /CGI/Security/SessionCheck?timeStamp=1`** (và dự phòng `GET /ISAPI/Security/userCheck?timeStamp=1`):
   - HTTP `200` chứa `<SessionCheck><session>...</session><key>...</key><iterations>...</iterations></SessionCheck>` → xác nhận Tiandy chế độ **`session`** (IPC 2025 hoặc NVR `TC-R3440`).
   - HTTP `401` với `WWW-Authenticate: Digest qop="auth", realm="CGI", nonce="..."` → xác nhận Tiandy chế độ **`digest`** (IPC `NVSS_V26.1`/`V26.2`; Hikvision không dùng `realm="CGI"`).

### 2.2 Nhận Diện ONVIF WS-Discovery & Cổng TCP

- **ONVIF WS-Discovery (`UDP 239.255.255.250:3702`)**: Camera Tiandy không quảng bá chuỗi `"tiandy"` trong Scopes, mà phát:
  - `onvif://www.onvif.org/hardware/TC-C130N...`, `TC-C131N...`, `TC-C14XN...`, `TC-R...`, `TC-H...`, `TC-N...`
  - `onvif://www.onvif.org/location/city/tianjin`
- **Cổng TCP đặc trưng**: Cổng **`3001`** mở đồng thời cùng **`80`** và **`554`** (trong khi Seetong mở `3000`/`8080`/`8091` và đóng `3001`).

### 2.3 Quy Ước Đường Dẫn RTSP (`IsTiandyRTSPPath`, `ParseChannelFromRTSP`, `BuildRTSPLivePath`)

- Máy chủ RTSP của Tiandy (`RTSP_V1.0.0.220623.1.2.4`) chấp nhận hầu hết đường dẫn sau khi xác thực RTSP Digest thành công, tuy nhiên đường dẫn chuẩn từ ONVIF `GetStreamUri` là:
  - **IPC độc lập (`isNVR=false`)**: `/<ch1>/<stream1>?transmode=unicast&profile=vaom` (hoặc `profile=vam` trên `TC-C14XN`), với `stream1 = 1` (luồng chính), `2` (luồng phụ), `3` (luồng thứ 3).
  - **Đầu ghi NVR (`isNVR=true`)**: `/cam/realmonitor?channel=<ch1>&subtype=<stream0>` (luồng trực tiếp) và `/cam/playback?channel=<ch1>&starttime=YYYY_MM_DD_HH_MM_SS&endtime=YYYY_MM_DD_HH_MM_SS` (xem lại).
- **Nhận diện đường dẫn (`IsTiandyRTSPPath`)**: Khớp `profile=vaom`, `profile=vam`, `transmode=unicast` hoặc dạng số ngắn `^/\d+/\d+$` (ví dụ `/1/1`, `/1/2`).
- **Tối ưu CPU trên Shinobi**: Do Tiandy xuất âm thanh mặc định `G.711A`/`G.711U`, cấu hình Shinobi nên đặt `acodec="no"` để giữ mức 0% CPU copy thuần.

---

## 3. Tầng Truyền Tải HTTP Dual-Auth (`internal/tiandy/transport.go`)

`httpTransport` hợp nhất toàn bộ giao tiếp HTTP CGI/ISAPI/ONVIF vào một tầng duy nhất, an toàn đa luồng (`sync.Mutex` + `initMu`), tự động thích ứng không cần người dùng chọn thủ công chế độ xác thực hay cổng cũ/mới:

### 3.1 Tự Động Giải Quyết Cổng Điều Khiển (Smart Port Resolution)

- Nếu người dùng cấu hình cổng HTTP tường minh hợp lệ (`1..65535` và khác `554`, `3001`) → kết nối trực tiếp tới cổng đó (ví dụ `:80`, `:8080`, `:8081`).
- Nếu cổng cấu hình là `0`, `554` (tồn dư từ cấu hình RTSP cũ) hoặc `3001` → tự động thử **`:80`** trước; chỉ khi kết nối TCP tới `:80` thất bại (connection refused / unreachable) mới tự động dự phòng sang **`:8081`** (dành cho NVR đời cũ `TC-R3440`). Nếu `:80` trả bất kỳ phản hồi HTTP nào (kể cả `401`/`403`), giữ nguyên `:80`.

### 3.2 Tự Động Thương Lượng Xác Thực Kép

Ở lần gọi đầu tiên (`ensureReady`), transport gửi `GET /CGI/Security/SessionCheck?timeStamp=<ms>` kèm header `If-Modified-Since: 0`:

1. **Chế Độ 1 — Session Mode (`SessionCheck` → `Logon` → `HttpSession`)**:
   - Kích hoạt khi `/CGI/Security/SessionCheck` trả HTTP `200` kèm `<session>`, `<key>` và `<iterations>` (`N > 0`).
   - Thuật toán băm đăng nhập:
     ```text
     H_0 = UPPER(HEX(SHA256(username + password)))
     H_i = UPPER(HEX(SHA256(H_{i-1} + key)))   (lặp i = 1..N)
     ```
   - Gửi `POST /CGI/Security/Logon?timeStamp=<ms>` với `<User><username>...</username><passwd>H_N</passwd><sessionTmp>...</sessionTmp></User>`.
   - Gắn header `HttpSession: <session>` cho mọi truy vấn `/CGI/*` và `/ISAPI/*`. Khi phiên hết hạn (`401`/`403`), xoá cache phiên, đăng nhập lại **đúng 1 lần** và gửi lại yêu cầu.

2. **Chế Độ 2 — HTTP Digest Mode (RFC 2617 `MD5`, `qop="auth"`)**:
   - Kích hoạt khi `/CGI/Security/SessionCheck` trả HTTP `401` (`WWW-Authenticate: Digest ...`) hoặc `404`.
   - Hỗ trợ đầy đủ `qop="auth"`, chế độ legacy RFC 2069 không có `qop`, `MD5` / `SHA-256`, và fallback `Basic` nếu thiết bị chỉ yêu cầu Basic.
   - **Tách bucket cache nonce**: Lưu cache thử thách riêng cho bucket `"cgi"` (`realm="CGI"`) và `"onvif"` (`realm="gSOAP Web Service"`), tránh ghi đè nonce qua lại khi gọi xen kẽ `/CGI/*` và `/onvif/*`.
   - **Xử lý dị biệt `CGI_V3.0.0.20220616` (Nonce Invalidation)**: Firmware Tiandy 2022–2024 huỷ nonce đang cache sau khi trả HTTP `400` hoặc sau một số lệnh `POST`/`PUT`. Do đó:
     - Mọi phản hồi `400` lập tức xoá cache nonce của bucket hiện tại.
     - Mọi phản hồi `401` (bao gồm stale nonce) tự động đọc `WWW-Authenticate` mới, đặt lại `nc=0` và thử lại **đúng 1 lần** với thân yêu cầu được tua lại sạch sẽ.

### 3.3 Chuẩn Hóa XML & Ánh Xạ Lỗi Có Kiểu

- **Cắt UTF-8 BOM (`0xEF 0xBB 0xBF`)**: Thực hiện tự động trên mọi phản hồi văn bản/XML (xử lý triệt để lỗi parse `/CGI/Device/AllCapabilities/AllCapabilities` và `/conf/conf.js`).
- **Cắt thuộc tính gợi ý `opt="..."` / `max="..."`**: Tiandy gắn thuộc tính `opt`/`max` khi trả `GET`, nhưng từ chối chính tài liệu đó khi `PUT` (`statusCode=254 Parameter Error`). Mọi thao tác `PUT` đều gọi `stripOptMax` sau khi ghép (merge) trên tài liệu XML đầy đủ.
- **Ánh xạ mã lỗi về 5 sentinel chuẩn**:

| Điều kiện HTTP / XML `<ResponseStatus>` | Sentinel `internal/tiandy` | Ánh xạ `internal/camera` (HTTP REST) |
|---|---|---|
| HTTP `401` có `<passwdLeftValue>0</passwdLeftValue>` hoặc `locked` | `ErrAccountLocked` | Lỗi khoá tài khoản |
| HTTP `401` sau khi thử lại 1 lần | `ErrAuthFailed` | Lỗi xác thực (`401`) |
| HTTP `403`, `lowPrivilege`/`noPermission`, hoặc `Invalid Operation` (không phải `notSupport`) | `ErrAuthorityDenied` | `camera.ErrAuthorityDenied` (`403`) |
| `statusCode=6` / `254` (`Parameter Error`) hoặc `badParameters` | `ErrInvalidParam` | `camera.ErrInvalidParam` (`400`) |
| HTTP `400`/`404`/`501`, `statusCode=3`/`4`, `notSupport`, `badXmlFormat` | `ErrUnsupported` | `camera.ErrUnsupported` (`501`) |

---

## 4. Ảnh Chụp Thuần Go (`/onvif/getsnapshot/`) & Tầng Bổ Trợ ONVIF

### 4.1 Native Pure-Go HTTP Snapshot (`snapshot.go`)

- **Đường chính**: `GET /onvif/getsnapshot/?channel={ch1}` xác thực HTTP Digest (`realm="gSOAP Web Service"`). Xác nhận chữ ký JPEG `FF D8 FF` trực tiếp trong bộ nhớ (~30ms, 0% CPU `ffmpeg`).
- **Xử lý lỗi xác thực**: Nếu nhận `ErrAuthFailed` hoặc `ErrAccountLocked`, dừng và trả lỗi ngay lập tức (không fallback sang `ffmpeg`).
- **Dự phòng cho NVR đời cũ**: Chỉ khi `/onvif/getsnapshot/` không được hỗ trợ hoặc trả lỗi phi-xác-thực (như `TC-R3440`), mới tự động lấy 1 khung hình từ luồng phụ RTSP qua `ffmpeg`.

### 4.2 Tầng Bổ Trợ ONVIF SOAP 1.2 (`DoONVIF`)

Tạo phong bì SOAP 1.2 kèm tiêu đề WS-Security `UsernameToken` (`Nonce` 16 byte ngẫu nhiên, `Created` UTC ISO-8601, `PasswordDigest = Base64(SHA1(nonce + created + secret))`) đồng thời đi qua tầng HTTP Digest của bucket `"onvif"`. Sử dụng cho:
- `POST /onvif/device`: `GetUsers` (trả danh sách tài khoản plaintext không chứa mật khẩu — xác minh `200 OK` trên `TC-C130N` & `TC-C14XN`), dự phòng `SetUser` / `CreateUsers` / `DeleteUsers`.
- `POST /onvif/ptz`: `GetPresets` dự phòng khi `/ISAPI/PTZCtrl/channels/{ch}/presets` không hỗ trợ.

---

## 5. Danh Mục Các Điểm Dị Biệt Firmware Tiandy (Field-Verified Quirks)

1. **`<Inerval>` thay vì `<Interval>`**: Endpoint `/CGI/System/Network/NTP` viết sai chính tả thành `<Inerval>`. Driver đọc chấp nhận cả hai thẻ và ghi ra đúng `<Inerval>`.
2. **`<enbaled>` thay vì `<enabled>`**: Endpoint `/CGI/Image/channels/{ch}/Defog/template/0` viết sai chính tả thành `<enbaled>`. Driver đọc cả hai và ghi đúng `<enbaled>`.
3. **`<ResolutionAvailableDscriptorList>`**: Endpoint `/ISAPI/Streaming/channels/{ch}/dynamicCap` bỏ sót chữ `e` trong `Descriptor`. Driver hỗ trợ cả hai biến thể.
4. **`<searchResultPostion>`**: Cả `/ISAPI/ContentMgmt/logSearch` và `/ISAPI/ContentMgmt/search` đều yêu cầu đúng thẻ `<searchResultPostion>` (thiếu chữ `i`).
5. **`<contrltype>`**: Endpoint `/ISAPI/Image/channels/{ch}/WhiteLight` dùng thẻ `<contrltype>` (thiếu chữ `o`).
6. **Chữ hoa `Channels` trên `VideoTurn`**: `/CGI/Image/Channels/{ch}/VideoTurn/{mode}` với `1` = Lật ngang (MirrorH), `2` = Lật dọc (FlipV), `4` = Bình thường, `5` = Xoay 180°.
7. **Dấu múi giờ `CST+7:00:00`**: Khác với chuẩn POSIX đảo dấu của Hikvision (`CST-7:00:00`), camera Tiandy tại Việt Nam (`UTC+7`) dùng dấu thuận trực tiếp `CST+7:00:00` (có thể kèm hậu tố `DST+01:00:00,M...,M...`).
8. **Mã hoá DES-ECB Base64 trong `/ISAPI/Security/users`**: Khoá DES 8 byte rút từ `hex(MD5(access + curPass + salt))[12:20]`, mã hoá từng khối 8 byte ECB + Base64 bằng `crypto/des` thuần stdlib.
9. **Khôi phục mặc định an toàn giữ nguyên mạng (`RestoreConfigSafe`)**: Gửi `PUT /ISAPI/System/factoryReset/type/0` với thân XML cố định có `<net>false</net>`:
   ```xml
   <?xml version="1.0" encoding="UTF-8"?>
   <default><channel>true</channel><net>false</net><event>true</event><syscnf>true</syscnf><storage>true</storage><preview>true</preview></default>
   ```

---

## 6. Ghi Hình, Tìm Kiếm & Xuất Video (`storage_nvr.go`, `playback.go`)

- **Tìm kiếm đoạn ghi (`SearchRecordings`)**: Gửi `POST /ISAPI/ContentMgmt/search` theo mẫu `CMSearchDescription_record.xml` (track `ch1*100 + 1`). Khi thiết bị trả `ErrUnsupported` (NVR đời cũ như `TC-R3440`), tự động chuyển sang `FindRecordingsContext` (kiểm tra sống cổng TCP `:554` trong `<=2s` rồi trả cửa sổ thời gian tổng hợp).
- **Xuất MP4 / MKV (`StreamPlayback`, `StreamPlaybackFast`, `StreamNative`)**: Tận dụng luồng phát lại RTSP `/cam/playback?channel=<ch1>&starttime=...&endtime=...` theo giờ địa phương thiết bị; hỗ trợ remux song song nhiều phân đoạn 30 giây (`hev1 -> hvc1` cho Safari/iOS) và xuất MKV copy nguyên bản cả video HEVC lẫn âm thanh G.711.
