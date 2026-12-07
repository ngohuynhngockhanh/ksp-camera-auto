# Đặc Tả Giao Thức Uniview / Uniarch (`internal/uniview` — LAPI V1.0 JSON/HTTP, RFC 7616 Digest & RTSP)

Tài liệu kỹ thuật chi tiết cho dòng camera IP và đầu ghi hình NVR **Zhejiang Uniview Technologies (UNV)** cùng dòng thương hiệu **Uniarch** (`IPC212*`, `IPC232*`, `IPC361*`, `Uniarch IPC-*`, `NVR301*`, `NVR302*`, `NVR501*`, `Uniarch NVR-*`), được triển khai **100% thuần Go (`CGO_ENABLED=0`)**, không cgo, không phụ thuộc thư viện C/SDK và không thêm phụ thuộc mới vào `go.mod` trong package `internal/uniview`.

Để xem tài liệu REST API đầy đủ cho toàn bộ 35 giao diện `internal/camera` (13 lõi + 12 tuyến iVMS/SmartPSS dùng chung + 10 siêu năng lực NVR/SmartPSS), xem thêm [UNIVIEW-LAPI-API.md](UNIVIEW-LAPI-API.md). Các đặc tả giao thức hãng khác trong cùng hệ thống: [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md), [PROTOCOL-HIKVISION.md](PROTOCOL-HIKVISION.md), [PROTOCOL-TVT.md](PROTOCOL-TVT.md), [PROTOCOL-SEETONG.md](PROTOCOL-SEETONG.md), [PROTOCOL-XIONGMAI.md](PROTOCOL-XIONGMAI.md).

---

## 1. Tổng Quan Kiến Trúc & Nhận Diện Thiết Bị

| Thuộc tính | Camera IP Độc Lập (IPC) | Đầu Ghi Hình (NVR) |
|---|---|---|
| **Mã Vendor trong `kspcam`** | `uniview` | `uniview` |
| **Dòng phần cứng tiêu biểu** | `IPC212*`, `IPC232*`, `IPC361*`, `Uniarch IPC-*`, dòng Tri-Guard | `NVR301*`, `NVR302*`, `NVR501*`, `Uniarch NVR-*` |
| **Giao thức điều khiển** | LAPI V1.0 (JSON qua HTTP `:80` / HTTPS `:443`) | LAPI V1.0 (JSON qua HTTP `:80` / HTTPS `:443`) |
| **Xác thực HTTP** | RFC 2617 (`MD5`, `MD5-sess`) & RFC 7616 (`SHA-256`, `SHA-256-sess`) Digest | RFC 2617 & RFC 7616 Digest |
| **Đánh số kênh LAPI** | **`0`** (`/LAPI/V1.0/Channels/0/...`) | **`1..N`** (`/LAPI/V1.0/Channels/1/...` .. `N`) |
| **Đường dẫn RTSP trực tiếp** | `/media/video1` (Main), `/media/video2` (Sub), `/media/video3` (Third) | `/unicast/c<ch1>/s0/live` (Main), `/unicast/c<ch1>/s1/live` (Sub) |
| **Đường dẫn RTSP phát lại** | `/c0/b<unixStart>/e<unixEnd>/replay` | `/c<ch1>/b<unixStart>/e<unixEnd>/replay` |
| **Cổng mặc định** | HTTP `80`, HTTPS `443`, RTSP `554` | HTTP `80`, HTTPS `443`, RTSP `554` |

### 1.1 Cơ Chế Tự Động Phát Hiện Đánh Số Kênh (`ResolveChannelBase`)

Một điểm bất biến quan trọng nhất của giao thức Uniview LAPI V1.0 là sự khác biệt đánh số kênh giữa IPC độc lập và đầu ghi NVR:

1. **Camera IP độc lập (IPC)** đánh số kênh là **`0`** (`/LAPI/V1.0/Channels/0/Media/Video/Streams/DetailInfos`).
2. **Đầu ghi NVR** đánh số kênh từ **`1..N`** (`/LAPI/V1.0/Channels/1/Media/Video/Streams/DetailInfos`).

`internal/uniview.Client` tự động phát hiện và lưu bộ nhớ đệm `chBase` (`0` hoặc `1`) dưới khóa `Client.mu`:

- Nếu cấu hình thiết bị có `IsNVR == true` hoặc `NVRChannel > 0` (`SetNVRHint(true)`) → gán ngay `chBase = 1`.
- Ngược lại, gọi `GET /LAPI/V1.0/System/DeviceBasicInfo`: nếu `DeviceModel` hoặc `DeviceType` chứa tiền tố/từ khóa `NVR`, `XVR`, `DVR` → gán `chBase = 1`.
- Nếu chưa xác định, kiểm tra `GET /LAPI/V1.0/Channels/System/ChannelDetailInfos`: nếu trả danh sách có phần tử `ID >= 1` → gán `chBase = 1`.
- Mặc định còn lại dùng `chBase = 0` (IPC), kèm cơ chế **tự chuyển đổi một lần `0 → 1`** (`doChannelJSON` / `doChannelRaw`) nếu gọi `/LAPI/V1.0/Channels/0/...` nhận mã lỗi `404` / `ErrUnsupported` trong khi `/LAPI/V1.0/Channels/1/...` trả thành công, sau đó ghi nhớ `chBase = 1` cho mọi lệnh kế tiếp.

---

## 2. Tầng Truyền Tải HTTP/HTTPS & Xác Thực RFC 2617 / 7616 Digest (`digest.go`)

### 2.1 Truyền Tải, Proxy & Tự Nâng Cấp HTTPS

- `Client` dùng `http.Client` giữ kết nối bền vững (`keep-alive`) xây trên `proxy.HTTPTransportWithTimeout(nil, timeout)` và hỗ trợ `SetDialContext(dialFn)` cho proxy đầu ra (HTTP CONNECT / SOCKS5).
- Khi `port == 443`, client tự động chọn giao thức `https://` với chứng chỉ tự ký (`InsecureSkipVerify: true`).
- Khi chạy qua `http://` nhưng thiết bị trả chuyển hướng `https://` hoặc phản hồi HTTP `400` yêu cầu HTTPS trên cổng TLS, `doRaw` tự động chuyển sang `https://` một lần và thử lại yêu cầu.
- Mọi lời gọi JSON luôn gửi header `Content-Type: application/json` và `Accept: application/json`.

### 2.2 Bộ Xác Thực Digest Thuần Go (`digestTransport`)

Firmware Uniview / Uniarch phát hành từ 2024 trở đi ưu tiên `algorithm=SHA-256` theo chuẩn **RFC 7616**, trong khi các dòng firmware cũ hơn dùng **RFC 2617 `MD5`**. `internal/uniview/digest.go` hỗ trợ đầy đủ 4 biến thể thuật toán cùng cả 2 chế độ `qop`:

| Thuật toán | Công thức `HA1` | Chế độ `qop` |
|---|---|---|
| `MD5` | `MD5(user:realm:secret)` | `qop=auth` & không `qop` |
| `MD5-sess` | `MD5(MD5(user:realm:secret):nonce:cnonce)` | `qop=auth` & không `qop` |
| `SHA-256` | `SHA256(user:realm:secret)` | `qop=auth` & không `qop` |
| `SHA-256-sess` | `SHA256(SHA256(user:realm:secret):nonce:cnonce)` | `qop=auth` & không `qop` |

Khi máy chủ trả nhiều header `WWW-Authenticate` đồng thời (`MD5` và `SHA-256`), `SelectBestChallenge` tự động ưu tiên thuật toán mạnh nhất (`SHA-256 > SHA-256-sess > MD5 > MD5-sess`).

Các tối ưu bảo vệ kết nối và chống khóa tài khoản:
1. **Lấy trước challenge (Challenge Prefetch trước `PUT`/`POST`/`DELETE`)**: Trước khi gửi yêu cầu ghi đầu tiên khi bộ nhớ đệm challenge của host còn trống, `digestTransport` tự động gửi một lệnh nhẹ `GET /LAPI/V1.0/System/DeviceBasicInfo` để lấy `WWW-Authenticate: Digest` trước. Điều này tránh lỗi nhiều firmware NVR đóng kết nối TCP (RST) giữa chừng khi client đẩy thân JSON vào một kết nối chưa xác thực.
2. **Bộ đếm `nc` tăng đơn điệu & `cnonce` ngẫu nhiên mật mã**: Mỗi host lưu challenge hiện hành kèm bộ đếm `nc` (`%08x`) bảo vệ bằng mutex và `cnonce` 8 byte sinh từ `crypto/rand`.
3. **Thử lại đúng 1 lần khi `stale=true`**: Nếu nhận HTTP `401` kèm `stale=true` hoặc nonce cũ hết hạn, client cập nhật challenge, tua lại thân yêu cầu và thử lại **tối đa 1 lần**. Nếu challenge mới (`nc == 1`) vẫn trả `401` với `stale=false`, dừng ngay lập tức để không kích hoạt cơ chế khóa tài khoản của thiết bị.

---

## 3. Cấu Trúc Gói Tin LAPI V1.0 & Bảng Ánh Xạ Lỗi

Mọi phản hồi JSON LAPI V1.0 tuân theo khung `Envelope`:

```json
{
  "Response": {
    "ResponseURL": "/LAPI/V1.0/System/DeviceBasicInfo",
    "CreatedID": -1,
    "ResponseCode": 0,
    "SubResponseCode": 0,
    "ResponseString": "Succeed",
    "StatusCode": 0,
    "StatusString": "Succeed",
    "Data": { }
  }
}
```

### 3.1 Ánh Xạ Mã Lỗi Chuẩn Hóa

| Điều kiện HTTP / LAPI | Sentinel `internal/uniview` | Sentinel `internal/camera` | HTTP API `kspcam` |
|---|---|---|---|
| `ResponseCode == 0` & `StatusCode == 0` (HTTP 2xx) | `nil` | `nil` | `200 OK` |
| HTTP `401` kèm chuỗi `"lock"` hoặc `SubResponseCode` `1011`/`1012` | `ErrAccountLocked` | wrapped error | `502` / thông báo khóa |
| HTTP `401` (sau 1 lần thử lại) | `ErrAuthFailed` | wrapped error | `502` / sai xác thực |
| HTTP `403`, mã `403`/`1020`, chuỗi `"No Permission"`/`"Authority"` | `ErrAuthorityDenied` | `camera.ErrAuthorityDenied` | `403 Forbidden` |
| HTTP `404`/`405`/`501`, mã `404`/`501`/`1003`, chuỗi `"Not Support"`/`"Not Exist"` | `ErrUnsupported` | `camera.ErrUnsupported` | `501 Not Implemented` |
| HTTP `400`, mã `400`/`1002`/`1004`, chuỗi `"Invalid Param"` | `ErrInvalidParam` | `camera.ErrInvalidParam` | `400 Bad Request` |

### 3.2 Bộ Giải Mã JSON Linh Hoạt Cho Khác Biệt Firmware

Do các thế hệ firmware Uniview và Uniarch mã hóa cùng một trường theo nhiều kiểu dữ liệu khác nhau, `internal/uniview` cung cấp các kiểu giải mã dung sai cao:

- **`FlexInt` / `FlexInt64` / `FlexBool` / `FlexString`**: chấp nhận đồng thời số JSON (`2`, `1`, `0`), chuỗi số (`"2"`, `"1"`), và boolean (`true`/`false`).
- **`EncodeFormat` / `VideoCodec`**: chuẩn hóa cả mã số (`0` → `"H.264"`, `1`/`3` → `"MJPEG"`, `2` → `"H.265"`) lẫn chuỗi chữ (`"H.264"`, `"H.265"`, `"HEVC"`, `"MJPEG"`).
- **`FlexResolution`**: giải mã đồng thời chuỗi `"2560x1440"` / `"1920*1080"` và đối tượng `{"Width": 2560, "Height": 1440}`.
- **`UCode` (SmartCodec)**: ánh xạ `0` = Tắt, `1` = Basic, `2` = Advanced sang cờ `SmartCodec` (`UCode > 0`).
- **Tọa độ OSD & PrivacyMask**: tự động chuyển đổi giữa hệ tọa độ chuẩn hóa `0..10000` của Uniview LAPI (hỗ trợ cả `X/Y/Width/Height` và `TopLeft/BottomRight`) và không gian chuẩn `704×576` của `kspcam`.

---

## 4. Ma Trận Điểm Cuối LAPI V1.0 Đã Triển Khai

| Miền chức năng | Điểm cuối & Phương thức LAPI V1.0 | Ghi chú giao thức |
|---|---|---|
| **Định danh & Năng lực** | `GET /LAPI/V1.0/System/DeviceBasicInfo`, `GET /LAPI/V1.0/System/Capabilities` | Trích xuất model, serial, firmware, MAC, cờ PTZ/UMD/Tri-Guard/Wi-Fi |
| **Giám sát CPU/RAM/Uptime** | `GET /LAPI/V1.0/System/DiagnoseInfo` (fallback `GET /LAPI/V1.0/System/Status`) | Tự quy đổi KB/MB, tính `%` RAM đang dùng |
| **Thời gian, NTP, DST** | `GET/PUT /LAPI/V1.0/System/Time`, `/System/Time/NTP`, `/System/Time/DST` | `TimeMode` (`0`=Manual, `1`=NTP), quy tắc DST theo tháng/tuần/thứ |
| **Khởi động lại & Tự bảo trì** | `PUT /LAPI/V1.0/System/Reboot`; `GET/PUT /LAPI/V1.0/System/AutoMaintain` | Hẹn lịch khởi động lại định kỳ theo ngày/giờ `HH:MM` |
| **Người dùng & Đổi mật khẩu** | `GET/POST/PUT/DELETE /LAPI/V1.0/System/Security/Users` (+ `/<id>`) | Không bao giờ trả về mật khẩu hoặc mã băm khi đọc |
| **Nhật ký kiểm toán** | `POST /LAPI/V1.0/System/Log/Query` | Phân trang `Offset`/`Limit` (tối đa 500 bản ghi/lần) |
| **Sao lưu & Khôi phục an toàn** | `GET /LAPI/V1.0/System/Config/Export`; `PUT /LAPI/V1.0/System/FactoryDefault` | Export chỉ trả `SizeBytes` + `SHA256` + tên mục; FactoryDefault **cố định `{"Mode": 1}`** (giữ nguyên IP/mạng & tài khoản, tuyệt đối không gửi `Mode: 0`) |
| **Luồng Video & Năng lực** | `GET/PUT /LAPI/V1.0/Channels/<id>/Media/Video/Streams/DetailInfos`; `GET .../Streams/Capability` | Đọc/ghi đầy đủ codec, độ phân giải, FPS, bitrate, CBR/VBR, GOP, `UCode` |
| **Chụp ảnh tĩnh (Snapshot)** | `GET /LAPI/V1.0/Channels/<id>/Media/Video/Streams/<0\|1>/Snapshot` | Xác thực header JPEG SOI `0xFF 0xD8`; tự thử luồng `1` nếu luồng `0` trả 404; hỗ trợ cả ảnh thô và Base64 bọc JSON |
| **Âm thanh** | `GET/PUT /LAPI/V1.0/Channels/<id>/Media/Audio/Streams/0`, `/Audio/Input`, `/Audio/Output` | `G.711U`/`G.711A`/`AAC`, Mic/LineIn, độ lợi đầu vào/ra `0..100`, khử nhiễu |
| **Hình ảnh / ISP** | `GET/PUT /LAPI/V1.0/Channels/<id>/Media/Video/Image/{Enhance,Exposure,WhiteBalance,IRCut,Rotation,WDR}` | 6 điểm cuối độc lập; suy giảm trang nhã khi một phần ISP trả 404 |
| **OSD & Vùng che riêng tư** | `GET/PUT /LAPI/V1.0/Channels/<id>/Media/OSD`; `.../Media/PrivacyMask` | Hỗ trợ cả `ContentList` và `OSDFieldList`; tối đa 4 vùng che |
| **Chuyển động & UMD (SMD)** | `GET/PUT /LAPI/V1.0/Channels/<id>/Event/MotionDetection`; `.../Smart/UltraMotionDetection` | Lưới 18×22, độ nhạy `1..100 ↔ 0..5`; UMD lọc Người & Phương tiện |
| **Ngoại lệ & Răn đe chủ động** | `GET/PUT /LAPI/V1.0/System/Event/Exception`; `.../Channels/<id>/Alarm/{WhiteLight,SoundLightAlarm,AlarmOutput}` | 5 loại ngoại lệ hệ thống; răn đe Tri-Guard trả `ErrUnsupported` trên máy không hỗ trợ |
| **Mạng, Cổng, UPnP, EZCloud, Bảo mật, Wi-Fi** | `GET/PUT /LAPI/V1.0/Network/{Interfaces,Ports,UPnP,EZCloud,WiFi}` (+ `/WiFi/APList`), `/System/Security/{IPFilter,AccessControl}` | Kiểm tra IPv4 nghiêm ngặt; EZCloud không bao giờ trả lại mã đăng ký thô |
| **Lưu trữ & S.M.A.R.T.** | `GET/PUT /LAPI/V1.0/Storage/Containers/DetailInfos`; `PUT .../Containers/<id>/Format`; `GET /LAPI/V1.0/Storage/SMART` | Phân loại sức khỏe ổ cứng: `healthy` (`<55°C`), `warning` (`55–59°C` / sector lỗi nhẹ), `critical` (`>=60°C` / sector không sửa được) |
| **Lịch ghi hình & Tìm kiếm VOD** | `GET/PUT /LAPI/V1.0/Channels/<id>/Record/Schedule` (fallback `.../Storage/Schedule/Record`); `POST .../Record/Query` | Lịch 7 ngày (`0=Thứ 2..6=Chủ nhật`); xuất clip qua RTSP replay |
| **Kênh NVR & Tìm camera LAN** | `GET/POST /LAPI/V1.0/Channels/System/ChannelDetailInfos` (`PUT/DELETE .../<id>`), `POST .../SearchDevices` | Quản trị CRUD kênh IP trên NVR, không trả mật khẩu kênh |
| **PTZ, Preset & AutoTracking** | `PUT /LAPI/V1.0/Channels/<id>/PTZ/PTZCtrl`; `GET/PUT/DELETE .../PTZ/Presets`; `GET/PUT .../PTZ/AutoTracking` | Tốc độ `1..9`, tối đa 255 điểm preset |

### 4.1 Bảng Mã Lệnh PTZ (`PTZCtrl`)

Thân yêu cầu gửi tới `PUT /LAPI/V1.0/Channels/<id>/PTZ/PTZCtrl`:
```json
{"PTZCmd": 1026, "Para1": 5, "Para2": 5, "Para3": 0}
```

| Thao tác | Mã thập lục phân (`PTZCmd`) | Tham số (`Para1`, `Para2`) |
|---|---|---|
| Dừng (`Stop`) | `0x0901` | `0`, `0` |
| Lên (`Up`) / Xuống (`Down`) | `0x0402` / `0x0404` | tốc độ `1..9`, tốc độ `1..9` |
| Phải (`Right`) / Trái (`Left`) | `0x0502` / `0x0504` | tốc độ `1..9`, tốc độ `1..9` |
| Lên-Trái / Lên-Phải | `0x0702` / `0x0802` | tốc độ `1..9`, tốc độ `1..9` |
| Xuống-Trái / Xuống-Phải | `0x0704` / `0x0804` | tốc độ `1..9`, tốc độ `1..9` |
| Phóng to (`ZoomIn`) / Thu nhỏ (`ZoomOut`) | `0x0302` / `0x0304` | tốc độ `1..9`, tốc độ `1..9` |
| Lấy nét gần (`FocusNear`) / xa (`FocusFar`) | `0x0202` / `0x0204` | tốc độ `1..9`, tốc độ `1..9` |
| Mở khẩu (`IrisOpen`) / Đóng khẩu (`IrisClose`) | `0x0102` / `0x0104` | tốc độ `1..9`, tốc độ `1..9` |
| Gọi điểm Preset (`GotoPreset`) | `0x0602` | `Para1 = presetID (1..255)`, `Para2 = 0` |

---

## 5. Đường Dẫn RTSP, Khám Phá LAN & Ghi Hình Không Tốn CPU

- **RTSP Live (`BuildRTSPLivePath`)**:
  - **IPC độc lập**: `/media/video1` (luồng chính), `/media/video2` (luồng phụ), `/media/video3` (luồng thứ 3).
  - **NVR**: `/unicast/c<ch1>/s0/live` (luồng chính), `/unicast/c<ch1>/s1/live` (luồng phụ), `/unicast/c<ch1>/s2/live` (luồng thứ 3).
- **RTSP Replay (`BuildRTSPPlaybackURL`)**:
  - `rtsp://<user>:<pass>@<host>:<rtspPort>/c<lapiCh>/b<unixStart>/e<unixEnd>/replay`
  - Kết hợp `internal/mediaexport.FastMP4Range` (xuất MP4 `+faststart` song song 1–3 phiên) và `FastNativeRange` (xuất MKV giữ nguyên luồng hình & âm thanh G.711 với **0% CPU**).
- **Quy tắc âm thanh Shinobi**: Luồng mặc định của Uniview thường dùng G.711U/G.711A 8 kHz; khuyến nghị mặc định `acodec = "no"` (`streamAcodec = "no"`, `recordAcodec = "no"`) để bảo toàn chế độ zero-transcoding 0% CPU.
- **Khám phá LAN (`ProbeLAPIHTTP`, `IsUniviewRTSPPath`, `ParseChannelFromRTSP`)**:
  - Thăm dò không cần xác thực `GET /LAPI/V1.0/System/DeviceBasicInfo`: nhận diện HTTP `200` (gói LAPI JSON) hoặc HTTP `401` kèm `WWW-Authenticate: Digest` mang dấu hiệu Uniview/Uniarch/LAPI (loại trừ ngay các realm Hikvision/Dahua/Axis để tránh nhận nhầm).
  - Phân tích đường dẫn RTSP chuẩn `/media/video[123]`, `/unicast/c(\d+)/s\d+/live`, và `/c(\d+)/b\d+/e\d+/replay`.
