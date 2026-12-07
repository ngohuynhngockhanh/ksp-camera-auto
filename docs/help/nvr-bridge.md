---
id: nvr-bridge
title: "Cầu nối NVR & Quản lý Kênh Đầu ghi Trực tiếp (Đa hãng)"
section: admin
order: 12
keywords:
  - nvr bridge
  - x-kspcam-key
  - v_nvr
  - không thẻ nhớ
  - /dev/shm/kspcam-clips
  - faststart
  - mpegts
  - dvrip live
  - bridge stream
  - bridge channels
  - quản lý kênh nvr
  - thêm camera vào đầu ghi
  - xóa kênh nvr
  - sửa kênh nvr
  - quét camera lan từ nvr
  - trạng thái kênh đầu ghi
  - dahua nvr
  - kbvision xvr
  - tvt nvr
  - secuvision
  - poe power
  - công suất poe
  - onvif roster
  - xiongmai nvr
  - xmeye nvr
  - RemoteDeviceV3
  - ChnStatus
  - WorkState
  - udp 34569
  - tiandy nvr
  - inputproxy
  - raysharp nvr
  - uniview nvr
  - vigi nvr
  - tplink nvr
  - onvif profile g
ui: "#nvr"
covers:
  - /api/v1/bridge/status
  - /api/v1/bridge/recordings
  - /api/v1/bridge/clip.mp4
  - /api/v1/bridge/hls/playlist.m3u8
  - /api/v1/bridge/hls/init.mp4
  - /api/v1/bridge/hls/seg.m4s
  - /api/v1/bridge/hls/status
  - /api/v1/bridge/hls/
  - /api/v1/bridge/export-progress
  - /api/v1/bridge/flush-cache
  - /api/v1/bridge/stream
  - /api/v1/bridge/channels
  - /api/nvr/channels/live
  - /api/nvr/channels/discover
  - /api/nvr/channels/manage
related:
  - xem-lai
  - shinobi-nvr
  - bao-tri-thiet-bi
  - tvt-nvms
  - xiongmai-dvrip
  - tiandy
  - raysharp
  - uniview
  - tplink-vigi-tapo
  - onvif-da-hang
---

## Mục đích

Tài liệu này hướng dẫn hai nhóm tính năng cốt lõi cho đầu ghi NVR/XVR:

1. **Cầu nối NVR / Thẻ nhớ Camera (`NVR Bridge`)**: Cho phép `go-shinobi-ksp` và
   `redbida-go` đọc danh sách ghi hình, xem tua chậm Slow-Mo `0.05x–8x`, trích
   xuất clip MP4 chuẩn `+faststart` và nhận luồng trực tiếp 24/7 qua giao thức
   gốc mà không cần encode lại bằng CPU.
2. **Quản lý Kênh Đầu ghi NVR Trực tiếp (Dahua / KBVision, TVT / Secuvision,
   Xiongmai / XMEye, Tiandy, Raysharp, Uniview / Uniarch, TP-Link VIGI & ONVIF
   Đa Hãng)**: Theo dõi trạng thái trực tuyến từng kênh trên đầu ghi (bao gồm
   nguồn PoE trên đầu ghi TVT / Tiandy PoE), quét camera IP mới từ mạng LAN và
   **Thêm / Sửa / Xóa kênh camera IP** ngay trong giao diện web kspcam.

## Quản lý Kênh NVR Trực tiếp

1. Mở [Kho camera](#cameras), bấm vào đầu ghi cần quản lý (**Dahua / KBVision**,
   **TVT / Secuvision**, **Xiongmai / XMEye**, **Tiandy**, **Raysharp /
   Advantech**, **Uniview / Uniarch**, **TP-Link VIGI** hoặc **ONVIF Đa Hãng**)
   rồi chuyển sang tab **Bảo trì**.
2. Cuộn xuống thẻ **Kênh NVR Trực tiếp & Quản lý**:
   - Xem tổng số kênh hỗ trợ, số kênh đang hoạt động và bảng chi tiết từng kênh
     gồm: **Số kênh**, **Tên kênh**, **Địa chỉ IP & Cổng**, **Giao thức**
     (`Private` / `TVT` / `NETIP` / `ONVIF` / `RTSP`), **Bitrate** và **Trạng
     thái kết nối**:
     - **Xanh (`Connected`)**: camera đang kết nối và truyền hình ổn định.
     - **Đỏ (`Disconnected`)**: kênh đã khai báo nhưng đang mất kết nối mạng
       hoặc sai mật khẩu camera.
     - **Xám (`Unconfigured`)**: khe kênh còn trống, chưa gán camera.
3. **Quét camera LAN từ đầu ghi NVR**:
   - Bấm **Quét camera LAN từ NVR** (trên Dahua có thể nhập dải IP đầu/cuối hoặc
     để trống để đầu ghi tự quét lớp mạng `/24` hiện tại).
   - Danh sách camera IP tìm thấy (IP, cổng, hãng, model, MAC, serial, giao
     thức) sẽ hiển thị để bạn chọn thêm nhanh vào kênh trống.
4. **Thêm / Sửa / Xóa kênh NVR**:
   - Bấm **Thêm kênh** hoặc **Sửa** ở một dòng kênh: nhập **Số kênh**, **Tên**,
     **Địa chỉ IP**, **Cổng** (mặc định `37777` với Dahua, `80` với TVT,
     `34567` với Xiongmai `NETIP` hoặc `80` với `ONVIF`), **Giao thức**, **Tài
     khoản** và **Mật khẩu** (khi sửa kênh, nếu để trống ô mật khẩu thì đầu ghi
     giữ nguyên mật khẩu cũ).
   - Bấm **Xóa kênh** (có hộp thoại xác nhận) để gỡ camera khỏi khe kênh đó.

### Ghi chú riêng theo hãng đầu ghi

- **Dahua / KBVision (cổng DVRIP `37777` / `8888`)**: hoạt động hoàn toàn qua
  giao thức DVRIP nhị phân, không cần mở HTTP cổng `80`.
- **TVT / Secuvision (cổng `80`, song tầng NVMS-9000 XML + ONVIF 19.6)**:
  - Với tài khoản **Web Admin (`NVMS-9000 XML`)**: hiển thị danh sách kênh trực
    tiếp đầy đủ kèm **công suất nguồn PoE (PoE Power)** của từng cổng (trên các
    đầu ghi tích hợp switch PoE), hỗ trợ **Quét camera LAN/PoE chưa gắn** ngay
    từ đầu ghi và **Thêm / Sửa / Xóa kênh** (mật khẩu camera IP được mã hóa an
    toàn trước khi gửi xuống đầu ghi).
  - Với tài khoản chỉ có quyền **ONVIF/RTSP**: vẫn hiển thị **Danh sách kênh
    trực tiếp ở chế độ chỉ xem (ONVIF Read-Only Roster)** cho **toàn bộ `1..N`
    kênh** (tự động ghép đủ cả kênh cuối cùng như Kênh 16 / Kênh 4 trên đầu ghi
    TVT). Các thao tác **Quét LAN** và **Thêm / Sửa / Xóa kênh** yêu cầu tài
    khoản Web Admin (tài khoản ONVIF-only sẽ nhận thông báo giới hạn quyền
    `403` an toàn).
- **Xiongmai / XMEye (cổng `34567` / `80`)**:
  - **Kênh NVR Trực tiếp**: tổng hợp theo thời gian thực từ **`RemoteDeviceV3`**,
    **`ChnStatus`**, **`WorkState`** và tên kênh để hiển thị chính xác IP, cổng,
    giao thức (`NETIP` / `ONVIF`), trạng thái kết nối và bitrate thực tế của
    từng kênh kỹ thuật số.
  - **Quét camera LAN**: chạy dò tìm **UDP `:34569`** trên mạng nội bộ để phát
    hiện nhanh các camera IP Xiongmai / XMEye sẵn sàng gán vào kênh NVR.
  - **Thêm / Sửa / Xóa kênh**: cập nhật trực tiếp khe kênh trong bảng
    `RemoteDeviceV3` mà không làm hỏng các kênh lân cận; khi bấm **Sửa**, để
    trống mật khẩu sẽ bảo toàn mật khẩu camera IP đang lưu trên đầu ghi.
- **Tiandy (cổng `80` / `8081`)**: đọc/quản lý kênh IP qua `InputProxy` kèm
  trạng thái nguồn **PoE** (trên đầu ghi có switch PoE), hỗ trợ quét LAN và
  **Thêm / Sửa / Xóa kênh**.
- **Raysharp / Advantech / Lorex / Swann (cổng `80`)**: đọc danh sách kênh IP
  (`IPChannel`), quét camera LAN và **Thêm / Sửa / Xóa kênh** (mật khẩu gửi lên
  được mã hóa an toàn).
- **Uniview / Uniarch (LAPI cổng `80`)**: đọc đầy đủ kênh `1..N` trên đầu ghi,
  quét camera trong LAN (`SearchDevices`) và **Thêm / Sửa / Xóa kênh**.
- **TP-Link VIGI NVR (HTTPS `443`)**: hiển thị danh sách kênh đầu ghi VIGI và
  hỗ trợ thêm/quản lý camera IP trực tiếp; khi chuyển sang dự phòng ONVIF
  (`:2020`), chỉ xem danh sách kênh.
- **ONVIF Đa Hãng (cổng `80`)**: hiển thị **danh sách kênh trực tiếp chỉ xem**
  (ONVIF Roster); các thao tác Quét LAN và Thêm/Sửa/Xóa kênh không có trong
  chuẩn ONVIF nên hiển thị thông báo **"Thiết bị không hỗ trợ"** (`501`).

> **Lưu ý:** vì lý do bảo mật, hệ thống **không bao giờ đọc ngược hay hiển thị
> mật khẩu camera IP đã lưu trên đầu ghi** ra giao diện web hoặc API trên mọi
> hãng. Khi cần cập nhật mật khẩu camera mới cho một kênh, hãy nhập trực tiếp
> vào ô mật khẩu trong thao tác **Sửa kênh**.

## Cầu nối NVR / Thẻ nhớ Camera (0% CPU Encode)

Khi thiết bị quản lý không gắn thẻ nhớ riêng hoặc thẻ nhớ gặp sự cố vật lý, cầu
nối nội bộ **NVR / Cam-SD Bridge** trên `kspcam (:2028)` cho phép
`go-shinobi-ksp (:8080)` và `redbida-go (:2023)` đọc danh sách ghi hình, xem tua
chậm Slow-Mo `0.05x–8x` và cắt/tải clip MP4 chuẩn `+faststart` trực tiếp từ ổ
cứng đầu ghi NVR (Dahua, Hikvision, **TVT / Secuvision**, **Xiongmai / XMEye**,
**Tiandy**, **Raysharp**, **Uniview / Uniarch**, **TP-Link VIGI**, **ONVIF
Profile G**) hoặc thẻ nhớ lắp trong camera IP (kể cả **Tapo**):

- **Tuyệt đối không encode bằng CPU**: Toàn bộ quá trình đóng gói sang MP4 sử
  dụng `100% stream copy` (`-c:v copy`, `-c:a copy` hoặc `-an` nếu luồng âm
  thanh G.711 không tương thích container MP4), kèm thẻ `-tag:v hvc1` và
  `-movflags +faststart` để đặt `moov` atom ngay đầu file, tương thích hoàn toàn
  với iPhone Safari và ứng dụng Ảnh (Photos) trên iOS.
- **Kho đệm RAM `/dev/shm/kspcam-clips`**: Clip được trích xuất qua mạng dây LAN
  với tốc độ cao vào bộ nhớ RAM `/dev/shm`, tự động giới hạn dung lượng LRU
  (`120 MB` trên thiết bị RAM 1 GB, `240 MB` trên thiết bị RAM 2–4 GB) và tự dọn
  sau `10 phút`.
- **Bảo vệ phần cứng đầu ghi & thẻ nhớ camera**: Giới hạn tối đa `2` luồng trích
  xuất đồng thời trên mỗi địa chỉ IP đầu ghi NVR (`max_per_nvr: 2`), và khóa
  cứng `1` luồng tuần tự đối với camera IP lẻ chạy thẻ nhớ riêng.

### Camera EZVIZ / Hikvision thẻ nhớ qua cổng 8000

- Camera EZVIZ (ví dụ `CS-H6c`) không hỗ trợ phát lại RTSP theo thời gian (RTSP
  chỉ trả về luồng âm thanh). Cầu nối tự động tìm bản ghi và trích xuất clip trực
  tiếp qua **cổng 8000** của camera, nhanh khoảng `8x` thời gian thực.
- Clip trả về vẫn là MP4 chuẩn `+faststart` (`moov` trước `mdat`, thẻ `hvc1`),
  phục vụ `HTTP 206 Partial Content` như mọi nguồn khác — `go-shinobi-ksp` và
  `redbida-go` dùng được ngay, không cần cấu hình thêm.
- Camera Hikvision chỉ mở HTTP (cổng 80) vẫn dùng đường RTSP như trước; đầu ghi
  Dahua và đầu ghi Hikvision HTTP không thay đổi.

### Luồng trực tiếp 24/7 qua giao thức gốc (`MPEG-TS` / `fMP4` — không dùng RTSP)

Bên cạnh chức năng xem lại VOD, cầu nối hỗ trợ cấp luồng video trực tiếp 24/7
cho `go-shinobi-ksp` ghi hình và phát HLS trực tiếp bằng **`-c:v copy`** (không
mã hóa lại video trên CPU):

- **`GET /api/v1/bridge/stream`**:
  - Tham số truy vấn: `id=<deviceId>` hoặc `mid=<monitorId>`, `channel=<0-based>`
    (hoặc bí danh `ch=<0-based>`, mặc định `0`), `stream=<0..3>` (`0` luồng chính
    HD, `1` luồng phụ SD), `format=mpegts|fmp4` (mặc định `mpegts`), `audio=0|1`
    (mặc định `1`).
  - Đối với đầu ghi / camera **Dahua & KBVision**, cầu nối kéo luồng trực tiếp
    qua giao thức nhị phân **DVRIP** (tự dùng chung phiên điều khiển cho nhiều
    kênh trên cùng một đầu ghi và tự động chuyển cổng dự phòng `8888`), đóng gói
    sang `MPEG-TS` (`video/mp2t`, H.264/H.265 + ADTS AAC; tự loại bỏ âm thanh
    G.711 không tương thích) và chỉ trả `HTTP 200` (kèm header
    `X-Kspcam-Video-Codec: h264|h265`) khi đã nhận đủ khung hình khóa IDR đầu tiên.
  - Nếu kênh bị giới hạn quyền tài khoản đầu ghi, endpoint trả về `HTTP 403`;
    kênh mất kết nối trả `HTTP 503`; hết thời gian chờ khung hình khóa đầu tiên
    trả `HTTP 504`.
  - Hỗ trợ chia sẻ 1 kết nối gốc cho nhiều tiến trình đọc cùng lúc (fan-out) và
    đóng ngay phiên đầu ghi khi không còn bên đọc nào, giới hạn tối đa
    `max_live_streams` (mặc định `64` luồng đồng thời, chạy liên tục 24/7).
- **`GET /api/v1/bridge/channels`**:
  - Tham số truy vấn: `id=<deviceId>`, `probe_live=0|1` (mặc định `1`),
    `stream=<0..3>` (mặc định `0`).
  - Đọc tên kênh gốc từ đầu ghi và tùy chọn dò luồng trực tiếp ngắn từng kênh để
    phân loại chính xác kênh được cấp quyền (`permitted: true`, `online: true`),
    kênh không có quyền (`permitted: false`) hoặc kênh ngoại tuyến (`online: false`).

## Cấu hình xác thực `X-Kspcam-Key`

Cấu hình cầu nối trong tệp cấu hình dịch vụ (`config.yaml`):

```yaml
bridge:
  enabled: true
  api_key: ""
  spool_dir: "/dev/shm/kspcam-clips"
  max_spool_mb: 0
  clip_ttl_seconds: 600
  max_per_nvr: 2
  max_live_streams: 64
```

Các dịch vụ nội bộ trên cùng thiết bị (`127.0.0.1`) truyền khóa qua header
`X-Kspcam-Key` khi gọi nhóm endpoint `/api/v1/bridge/status`,
`/api/v1/bridge/recordings`, `/api/v1/bridge/clip.mp4`,
`/api/v1/bridge/flush-cache`, `/api/v1/bridge/stream` và `/api/v1/bridge/channels`.

## Sự cố thường gặp

- **Kênh NVR hiển thị trạng thái đỏ (`Disconnected`)** → kiểm tra nguồn PoE/dây
  mạng tới camera IP, bấm **Sửa kênh** để nhập lại đúng IP/cổng/mật khẩu camera.
- **Bấm Quét camera LAN từ NVR không thấy camera mới** → kiểm tra camera mới đã
  cắm cùng dải mạng hoặc cùng cổng PoE với đầu ghi chưa; trên Dahua có thể nhập
  đúng dải IP `ipBegin`–`ipEnd`, còn trên **Xiongmai** quét dùng UDP `:34569`
  nên máy chạy kspcam cần nằm cùng LAN/VLAN với camera cần tìm.
- **Đầu ghi TVT chỉ hiện danh sách kênh để xem, bấm Quét LAN hoặc Thêm/Sửa/Xóa
  báo giới hạn quyền (`403`)** → tài khoản đầu ghi TVT đang dùng trong
  [Kho camera](#cameras) là tài khoản ONVIF/RTSP (chỉ hỗ trợ đọc danh sách kênh
  trực tiếp); đổi sang tài khoản quản trị Web (`admin`) để quản lý đầy đủ.
- **Thêm/Sửa/Xóa kênh NVR báo từ chối quyền** → tài khoản kết nối tới đầu ghi
  trong [Kho camera](#cameras) cần có quyền quản trị (`admin`).
