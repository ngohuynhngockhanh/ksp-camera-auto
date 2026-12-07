# Đặc Tả Giao Thức ONVIF Profile S / T / G Đa Hãng (`internal/onvif` — `vendor: "onvif"`)

Tài liệu kỹ thuật chi tiết cho trình điều khiển **ONVIF Profile S / Profile T / Profile G thuần Go** (`CGO_ENABLED=0`, không cgo, không phụ thuộc thư viện bên thứ ba ngoài Go stdlib) trong package `internal/onvif` của `kspcam`.

Trình điều khiển này đóng hai vai trò chiến lược trong kiến trúc `kspcam`:
1. **Họ thiết bị tổng quát (`vendor: "onvif"`)** — lưới an toàn phổ quát cho các camera OEM phổ biến tại Việt Nam và quốc tế (**Longse / HeroSpeed**, **Vantech**, **Questek**, **Global**, **Hanwha / Wisenet**, **Axis**, **Bosch**, **YooSee / V380 / Jortan** có bật ONVIF).
2. **Tầng dự phòng ONVIF tái sử dụng** — được thiết kế độc lập để chia sẻ làm Tầng 2 (Plane 2 ONVIF fallback) cho các hãng khác (như TP-Link Tapo/VIGI trên cổng `:2020` hoặc đầu ghi có tài khoản ONVIF-only).

Để xem bảng ánh xạ đầy đủ 21 giao diện `internal/camera`, các tuyến REST API, mã trạng thái HTTP và quy ước suy giảm trang nhã theo khả năng thiết bị, xem thêm [ONVIF-CONFIG-API.md](ONVIF-CONFIG-API.md). Các đặc tả giao thức hãng khác trong cùng hệ thống: [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md), [PROTOCOL-HIKVISION.md](PROTOCOL-HIKVISION.md), [PROTOCOL-TVT.md](PROTOCOL-TVT.md), [PROTOCOL-SEETONG.md](PROTOCOL-SEETONG.md), [PROTOCOL-XIONGMAI.md](PROTOCOL-XIONGMAI.md), [PROTOCOL-RAYSHARP.md](PROTOCOL-RAYSHARP.md).

---

## 1. Kiến Trúc Tổng Thể & Chuẩn Mực Kỹ Thuật

| Thành phần | Tệp nguồn | Trách nhiệm cốt lõi |
|---|---|---|
| **Transport & SOAP 1.2 Core** | `internal/onvif/client.go` | Quản lý keep-alive `http.Client` qua `internal/proxy`, tự động HTTPS khi `port == 443`, bộ phân tích SOAP 1.2 / 1.1 Fault, chuẩn hóa 5 sentinel lỗi (`ErrAuthFailed`, `ErrAccountLocked`, `ErrAuthorityDenied`, `ErrInvalidParam`, `ErrUnsupported`). |
| **Đồng bộ đồng hồ & Đa xác thực** | `internal/onvif/auth.go` | `SyncClock` không xác thực (`GetSystemDateAndTime`) đo lệch giờ UTC trước mọi lệnh xác thực, `WS-UsernameToken` SHA-1 `PasswordDigest`, RFC 2617/7616 HTTP Digest (`MD5`, `MD5-sess`, `SHA-256`, `SHA-256-sess`), HTTP Basic fallback (`httpGetDigestBasic`). |
| **Khám phá Dịch vụ & Chuẩn hóa XAddr** | `internal/onvif/services.go` | `GetServices(IncludeCapability=true)` hỗ trợ cả `<Capabilities>` và `<Capabilities2>`, dự phòng `GetCapabilities(All)`, bộ lọc `RewriteXAddr`, kiểm tra sự tồn tại dịch vụ (`HasService`), hàm dò nhẹ `ProbeONVIFHTTP`. |
| **Quản trị Thiết bị (`tds:*`)** | `internal/onvif/device.go` | `GetDeviceInformation`, `GetScopes`, `Get/SetHostname`, `Get/SetDiscoveryMode`, `Get/SetSystemDateAndTime`, `Get/SetNTP` (xử lý DNS trong thẻ `IPv4Address`), `Get/SetNetworkInterfaces`, `Get/SetDNS`, `Get/SetDefaultGateway`, `Get/SetNetworkProtocols`, `Get/Create/Set/DeleteUsers`, `SystemReboot`. |
| **Media2 / Media1, Đồ thị Profile, OSD & Privacy Mask** | `internal/onvif/media.go` | `DiscoverTopology` gom nhóm theo `VideoSourceConfiguration.SourceToken`, ưu tiên Media2 (H.265/PCMU/CBR/GOP/FrameRatesSupported) + dự phòng Media1, `GetStreamUri`, `GetSnapshotUri` + `Snapshot` (HTTP Digest/Basic → RTSP 1-frame fallback), `Get/Options/Set/Create/DeleteOSD`, Media2 `Get/Create/Modify/DeleteMask`. |
| **Imaging & PTZ (`timg:*`, `tptz:*`)** | `internal/onvif/imaging_ptz.go` | `Get/SetImagingSettings`, `GetImagingOptions`, `GetImagingStatus`, trộn trường mở rộng từ `Media1.GetVideoSources`, quy đổi thang giá trị gốc `[Min, Max]` (vd. `0..255`) ↔ `0..100`; PTZ `GetNodes`/`GetConfigurations`/`GetStatus`/`ContinuousMove`/`Stop`/`GetPresets` (lọc placeholder `Nousd*`)/`GotoPreset`/`SetPreset`/`RemovePreset`. |
| **Profile G Ghi hình & Phát lại** | `internal/onvif/profile_g.go` | `GetRecordings`, `GetRecordingSummary`, `GetRecordingInformation` (chặn mốc rỗng `1970-01-01`), `FindEvents` chia khối 24h ngược thời gian kèm `defer EndSearch`, dự phòng `FindRecordings`, `GetReplayUri`, `StreamPlayback` / `StreamPlaybackFast` / `StreamNative` (0% CPU stream-copy qua `internal/mediaexport`). |

---

## 2. Khám Phá XAddr Động & 4 Quy Ước Đường Dẫn Đa Hãng

Một sai lầm kinh điển khi viết client ONVIF là gán cứng đường dẫn `/onvif/media_service` hoặc `/onvif/Media1`. Khảo sát thực địa cho thấy các hãng sử dụng ít nhất **4 quy ước XAddr khác nhau**:

| Họ thiết bị / Firmware | Device | Media1 / Media2 | Imaging / PTZ | Profile G (Recording / Search / Replay) |
|---|---|---|---|---|
| **Longse / HeroSpeed** (FW `9.1.51.5`, `20.1.33.1`) | `/onvif` *(thống nhất 1 URL)* | `/onvif` | `/onvif` | `/onvif` *(chỉ trên FW `20.1.33.1+`)* |
| **Dahua / Imou / Lechange** | `/onvif/device_service` | `/onvif/media_service`, `/onvif/media2_service` | `/onvif/imaging_service`, `/onvif/ptz_service` | `/onvif/recording_service`, `/onvif/search_service`, `/onvif/replay_service` |
| **Hikvision / OEM** | `/onvif/device_service` | `/onvif/Media`, `/onvif/Media2` | `/onvif/Imaging`, `/onvif/PTZ` | `/onvif/Recording`, `/onvif/SearchRecording`, `/onvif/Replay` |
| **TVT / Secuvision** | `/onvif/device_service` | `/onvif/Media1`, `/onvif/Media2` | `/onvif/Imaging`, `/onvif/PTZ` | `/onvif/Recording`, `/onvif/SearchRecording`, `/onvif/Replay` |
| **TP-Link Tapo / VIGI** | `:2020/onvif/device_service` | `:2020/onvif/service` | `:2020/onvif/service` | *(không quảng bá)* |

### 2.1 Quy Tắc Chuẩn Hóa XAddr Bắt Buộc (`RewriteXAddr`)

Thực tế triển khai qua NAT, port-forward, proxy hoặc firmware OEM xuất hiện các XAddr lỗi cú pháp hoặc mang IP/hostname nội bộ không thể kết nối trực tiếp:
- **Cổng rỗng sau dấu `:`**: HeroSpeed `GetCapabilities` trả `http://192.168.77.146:/onvif/DeviceIO`.
- **Hostname giả (placeholder)**: HeroSpeed `GetRecordings` / `GetReplayUri` có thể trả `http://Camera-IP/onvif/recording_service` hoặc `rtsp://Camera-IP:554/...`.
- **IP LAN nội bộ sau NAT / Proxy**: Thiết bị trả IP LAN gốc trong khi `kspcam` gọi qua IP port-forward hoặc proxy.

**Bất biến của `internal/onvif`**:
1. Luôn cắt bỏ dấu `:` rỗng trước `/` hoặc `?`.
2. **Luôn giữ nguyên `Path` + `RawQuery`** khám phá từ thiết bị, đồng thời **viết lại `scheme://host:port`** về đúng đích kết nối đã cấu hình trên `Client` (với RTSP, giữ nguyên cổng phát hiện từ `GetStreamUri`/`GetReplayUri` — chẳng hạn `:80` hoặc `:554` — trừ khi người dùng đặt `SetRTSPPort` tường minh).
3. Chấp nhận **cả hai thẻ `<Capabilities>` và `<Capabilities2>`** khi đọc `GetServices` (vì HeroSpeed FW `9.1.51.5` bọc năng lực Media2 trong `<Capabilities2 ...>` còn FW `20.1.33.1` dùng `<Capabilities ...>`).
4. Khi `GetServices` đã trả về danh mục dịch vụ hợp lệ mà **không có** các dịch vụ tùy chọn (`Media2`, `PTZ`, `Recording`, `Search`, `Replay`), `callService` trả ngay `ErrUnsupported` thay vì gửi request mù vào đường dẫn không tồn tại.

---

## 3. Đồng Bộ Đồng Hồ & Chuỗi Xác Thực Đa Tầng (`auth.go`)

### 3.1 Đồng Bộ Lệch Giờ Trước Lệnh Xác Thực Đầu Tiên (`SyncClock`)

Nhiều firmware ONVIF (đặc biệt Dahua/Imou/Lechange và Axis/Hanwha) từ chối WS-UsernameToken có trường `<Created>` lệch quá vài phút so với đồng hồ nội bộ camera và đếm vào hạn mức khóa tài khoản (ví dụ HTTP `400` `ter:NotAuthorized` — *"You still have 5 attempt(s)"*).

`Client` tự động thực hiện:
1. Trước lệnh SOAP có xác thực đầu tiên, gọi **không xác thực** `<tds:GetSystemDateAndTime/>` trên `/onvif/device_service` (dự phòng `/onvif`).
2. Tính độ lệch `clockOffset = camUTC - localMidpointUTC` và đồng thời tính múi giờ địa phương thiết bị (`LocalDateTime - UTCDateTime`).
3. Mọi header `WS-UsernameToken` về sau đều đóng dấu:
   - `Nonce`: 16 byte ngẫu nhiên từ `crypto/rand` (mã hóa Base64 khi gửi XML).
   - `Created`: `time.Now().UTC().Add(clockOffset).Format("2006-01-02T15:04:05Z")`.
   - `PasswordDigest`: `Base64(SHA1(nonce_raw || Created || secret))`.

### 3.2 Chuỗi Xác Thực SOAP & Ảnh Chụp (`Snapshot`)

- **Trên SOAP POST (`soapCall`)**:
  1. Gửi SOAP 1.2 kèm `WS-UsernameToken` SHA-1 `PasswordDigest` (và kèm HTTP Digest đã lưu cache nếu thiết bị từng yêu cầu).
  2. Nếu nhận HTTP `401` kèm `WWW-Authenticate: Digest ...`: thử lại đúng 1 lần với **RFC 2617 / RFC 7616 HTTP Digest** (hỗ trợ đầy đủ `MD5`, `MD5-sess`, `SHA-256`, `SHA-256-sess`, `qop=auth` và chế độ không `qop`) **đồng thời** giữ header WSSE mới (tương thích thiết bị yêu cầu xác thực kép như Axis/Bosch/Hanwha).
  3. Nếu nhận HTTP `401` với `Basic` (hoặc không quảng bá Digest): thử lại 1 lần với HTTP Basic + WSSE.
  4. **Phân biệt `ErrAuthFailed`, `ErrAccountLocked` và `ErrAuthorityDenied`**:
     - Thông điệp khóa (`account lock`, `is locked`, `too many`, `0 attempt`) → `ErrAccountLocked` (không bao giờ lặp thử lại).
     - `ter:NotAuthorized` khi phiên chưa từng xác thực thành công → `ErrAuthFailed`.
     - `ter:NotAuthorized` hoặc HTTP `403` trên thao tác đặc quyền cao (`GetUsers`, `SetNetworkInterfaces`, `SystemReboot`, ...) sau khi `GetDeviceInformation` đã thành công → `ErrAuthorityDenied` (`HTTP 403 Forbidden`).

- **Trên ảnh chụp HTTP GET (`httpGetDigestBasic`)**:
  - Cùng một hãng có thể thay đổi kiểu xác thực giữa hai bản firmware (đã xác minh thực địa trên HeroSpeed: `/snap.jpg` yêu cầu **HTTP Basic** trên FW `9.1.51.5` nhưng yêu cầu **HTTP Digest** trên FW `20.1.33.1`).
  - Quy trình: thử GET không xác thực → thử HTTP Digest (`MD5`/`MD5-sess`/`SHA-256`/`SHA-256-sess`) → thử HTTP Basic → kiểm tra chữ ký JPEG hợp lệ (`len > 200` và `0xFF 0xD8`) → nếu thất bại, tự động chuyển sang chụp 1 khung hình qua RTSP (`GetAuthenticatedStreamUri` + `ffmpeg -frames:v 1`).

---

## 4. Đồ Thị Profile Động & 11 Điểm Dị Biệt Thực Địa Đã Xử Lý

Thay vì dùng regex giả định token có số như `Profile_1_1` (vốn thất bại hoàn toàn trên camera độc lập có token phi số như `mainStream_Profile_Token`, `VideoStream`, `OsdToken`), `DiscoverTopology` xây dựng **Đồ thị Profile Động**:

1. **Ưu tiên Media2 (`tr2:GetProfiles(All)`), dự phòng Media1 (`trt:GetProfiles`)**: Nếu thiết bị chỉ trả Media1 `GetProfiles` nhưng vẫn có `tr2:GetVideoEncoderConfigurations` / `tr2:GetAudioEncoderConfigurations`, trình điều khiển tự động trộn cấu hình Media2 để đọc chính xác `H.265`, `ConstantBitRate`, `GovLength`, `Profile`, và `PCMU` vs `PCMA`.
2. **Gom nhóm theo `VideoSourceConfiguration.SourceToken`**:
   - Camera 1 mắt (HeroSpeed, Imou, Tapo, Hikvision IPC) → 1 nguồn `ch=0`.
   - Đầu ghi NVR nhiều kênh (`VideoSource_1`..`VideoSource_16`) → sắp xếp **theo giá trị số học** (`1, 2, ..., 10`, không bị sai thứ tự chuỗi `1, 10, 2`).
3. **Sắp xếp luồng trong mỗi kênh**:
   - Ưu tiên diện tích `Width × Height` giảm dần (luồng chính = `0`, luồng phụ 1 = `1`, luồng phụ 2 = `2`).
   - Khi hai luồng bằng độ phân giải, ưu tiên từ khóa token/tên (`main`/`major`/`stream1`/`000` < `sub`/`second`/`stream2`/`001` < `third`/`mobile`/`stream3`/`002`).

### Bảng Tổng Hợp 11 Dị Biệt Thực Địa & Cách Xử Lý Trong `internal/onvif`

| # | Dị biệt thực địa | Xử lý trong `internal/onvif` |
|---|---|---|
| 1 | 4 kiểu XAddr khác nhau + XAddr lỗi (`http://<ip>:/onvif/...`, `http://Camera-IP/...`) | `GetServices` + `GetCapabilities` fallback + `RewriteXAddr` bắt buộc. |
| 2 | Lệch đồng hồ camera gây `ter:NotAuthorized` / đếm khóa tài khoản | Tự động `SyncClock` (unauth `GetSystemDateAndTime`) trước lệnh WSSE đầu tiên. |
| 3 | Ảnh chụp `/snap.jpg` dùng Basic ở FW cũ và Digest ở FW mới cùng hãng | `httpGetDigestBasic` thử unauth → Digest (MD5/SHA-256) → Basic → RTSP fallback. |
| 4 | Token hoàn toàn không có chữ số (`mainStream_Profile_Token`, `VideoStream`, `OsdToken`) | Đồ thị `DiscoverTopology` gom theo `VideoSourceToken`, không phụ thuộc regex số. |
| 5 | Media1 ẩn `H.265` và `<Capabilities2>` thay vì `<Capabilities>` | Ưu tiên Media2, giải mã cả `<Capabilities>` & `<Capabilities2>`, đọc `FrameRatesSupported` dạng danh sách rời rạc. |
| 6 | Camera mới xuất xưởng chỉ có `DateAndTime` OSD, chưa có `PlainText` OSD | Kiểm tra `M2.GetOSDOptions` (`PlainText > 0`), gọi `CreateOSD` khi chưa có và giữ nguyên `DateAndTime` OSD. |
| 7 | RTSP ghép cổng `:80` (dual-protocol mux) & `GetNetworkProtocols` báo sai cờ `RTSP Enabled=false` | Giữ nguyên cổng từ `GetStreamUri` trừ khi `SetRTSPPort` ghi đè; đọc nguyên trạng `GetNetworkProtocols`. |
| 8 | Imaging dùng thang gốc `0..255` (giữa = `128`) & trường WDR/BLC/IRCut chỉ nằm trong `Media1.GetVideoSources` | Trộn `GetVideoSources.Imaging` + quy đổi `ScaleNativeToPercent` / `ScalePercentToNative` qua `Imaging.GetOptions`. |
| 9 | PTZ trả 128 slot trống `Nousd0..127` (`x=-1, y=-1`) dù camera cố định không quảng bá PTZ | `IsPTZSupported` kiểm tra `HasService(NSPTZ)` + `PTZConfiguration`/`GetNodes`; `GetPTZPresets` lọc sạch `IsPlaceholderPreset`. |
| 10 | `GetNTP` ghi tên miền (`time.windows.com`) vào thẻ `<Type>IPv4</Type><IPv4Address>` | `GetNTP` đọc cả `DNSname`, `IPv4Address`, `IPv6Address` bất kể giá trị `<Type>`. |
| 11 | Profile G: thiết bị không có dịch vụ trả `ActionNotSupported`, thiết bị có SD rỗng trả mốc `1970-01-01T00:00:00Z` | Cổng hóa theo `HasService(NSRecording/NSSearch/NSReplay)` → `ErrUnsupported`; `isEmptyRecordingSpan` trả danh sách rỗng thay vì lỗi; luôn gọi `defer EndSearch`. |

---

## 5. Khám Phá LAN & Ghép Nối Đợt 2 (Wave 2 Integration Notes)

- **`ProbeONVIFHTTP(ctx, host, port, timeout, dialFn...)`**: Gửi `POST /onvif/device_service` (dự phòng `/onvif`) không xác thực bằng `GetSystemDateAndTime`, nhận diện chính xác thiết bị ONVIF ngay cả khi thiết bị yêu cầu xác thực (trả `401` hoặc SOAP Fault chứa `soap-envelope`/`www.onvif.org`).
- **Tái sử dụng bởi các hãng khác**: `*onvif.Client` xuất đầy đủ các hàm cấp cao (`GetDeviceInformation`, `DiscoverTopology`, `GetVideoEncoderConfigurationOptions`, `SetVideoEncoderConfiguration`, `GetStreamUri`, `Snapshot`, `GetImagingSettings`/`SetImagingSettings`/`GetImagingOptions`, `GetChannelOSDs`/`SetOSD`/`CreateOSD`, `GetMasks`/`CreateMask`/`ModifyMask`/`DeleteMask`, `IsPTZSupported`/`PTZContinuousMove`/`PTZStop`/`GetPTZPresets`/`GotoPTZPreset`/`SetPTZPreset`/`RemovePTZPreset`, `GetNetworkInterfaces`/`SetNetworkInterfaces`, `GetSystemDateAndTime`/`SetSystemDateAndTime`, `GetNTP`/`SetNTP`, `SystemReboot`, `FindRecordings`/`GetReplayUri`), sẵn sàng cắm trực tiếp vào các bộ chuyển đổi dự phòng ONVIF như `internal/tplink`.
- **An toàn âm thanh Shinobi**: Các camera ONVIF phổ thông thường xuất âm thanh mặc định `PCMU`/`PCMA` (G.711 8 kHz); khi đồng bộ với Shinobi NVR, cần đặt `acodec="no"` cho các luồng G.711 để duy trì ghi hình 0% CPU không chuyển mã.
