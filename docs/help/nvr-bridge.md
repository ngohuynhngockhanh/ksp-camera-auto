---
id: nvr-bridge
title: Cầu nối NVR / Thẻ nhớ Camera cho Shinobi-Go & RedBida-Go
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
related:
  - xem-lai
  - shinobi-nvr
---

Khi Edge Box không gắn thẻ nhớ `/media/usb1` hoặc thẻ nhớ gặp sự cố vật lý, cầu nối nội bộ **NVR / Cam-SD Bridge** trên `kspcam (:2028)` cho phép `go-shinobi-ksp (:8080)` và `redbida-go (:2023)` đọc danh sách ghi hình, xem tua chậm Slow-Mo `0.05x–8x` và cắt/tải clip MP4 chuẩn `+faststart` trực tiếp từ ổ cứng đầu ghi NVR (Dahua, Hikvision, Tiandy, Raysharp) hoặc thẻ nhớ lắp trong camera IP.

## Nguyên tắc vận hành an toàn (0% CPU Encode)

- **Tuyệt đối không encode bằng CPU**: Toàn bộ quá trình đóng gói sang MP4 sử dụng `100% stream copy` (`-c:v copy`, `-c:a copy` hoặc `-an` nếu luồng âm thanh G.711 không tương thích container MP4), kèm thẻ `-tag:v hvc1` và `-movflags +faststart` để đặt `moov` atom ngay đầu file, tương thích hoàn toàn với iPhone Safari và ứng dụng Ảnh (Photos) trên iOS.
- **Kho đệm RAM `/dev/shm/kspcam-clips`**: Clip được trích xuất qua mạng dây LAN với tốc độ cao vào bộ nhớ RAM `/dev/shm`, tự động giới hạn dung lượng LRU (`120 MB` trên box RAM 1 GB, `240 MB` trên box RAM 2–4 GB) và tự dọn sau `10 phút`.
- **Bảo vệ phần cứng đầu ghi & thẻ nhớ camera**: Giới hạn tối đa `2` luồng trích xuất đồng thời trên mỗi địa chỉ IP đầu ghi NVR (`max_per_nvr: 2`), và khóa cứng `1` luồng tuần tự đối với camera IP lẻ chạy thẻ nhớ riêng.

## Camera EZVIZ / Hikvision thẻ nhớ qua cổng 8000

- Camera EZVIZ (ví dụ `CS-H6c`) không hỗ trợ phát lại RTSP theo thời gian (RTSP chỉ trả về luồng âm thanh). Cầu nối tự động tìm bản ghi và trích xuất clip trực tiếp qua **cổng 8000** của camera, nhanh khoảng `8x` thời gian thực.
- Clip trả về vẫn là MP4 chuẩn `+faststart` (`moov` trước `mdat`, thẻ `hvc1`), phục vụ `HTTP 206 Partial Content` như mọi nguồn khác — `go-shinobi-ksp` và `redbida-go` dùng được ngay, không cần cấu hình thêm.
- Camera Hikvision chỉ mở HTTP (cổng 80) vẫn dùng đường RTSP như trước; đầu ghi Dahua và đầu ghi Hikvision HTTP không thay đổi.

## Luồng trực tiếp 24/7 qua giao thức gốc (`MPEG-TS` / `fMP4` — không dùng RTSP)

Bên cạnh chức năng xem lại VOD, cầu nối hỗ trợ cấp luồng video trực tiếp 24/7 cho `go-shinobi-ksp` ghi hình và phát HLS trực tiếp bằng **`-c:v copy`** (không mã hóa lại video trên CPU):

- **`GET /api/v1/bridge/stream`**:
  - Tham số truy vấn: `id=<deviceId>` hoặc `mid=<monitorId>`, `channel=<0-based>` (hoặc bí danh `ch=<0-based>`, mặc định `0`), `stream=<0..3>` (`0` luồng chính HD, `1` luồng phụ SD), `format=mpegts|fmp4` (mặc định `mpegts`), `audio=0|1` (mặc định `1`).
  - Đối với đầu ghi / camera **Dahua & KBVision**, cầu nối kéo luồng trực tiếp qua giao thức nhị phân **DVRIP** (tự dùng chung phiên điều khiển cho nhiều kênh trên cùng một đầu ghi và tự động chuyển cổng dự phòng `8888`), đóng gói thuần Go sang `MPEG-TS` (`video/mp2t`, H.264/H.265 + ADTS AAC; tự loại bỏ âm thanh G.711 không tương thích) và chỉ trả `HTTP 200` (kèm header `X-Kspcam-Video-Codec: h264|h265`) khi đã nhận đủ khung hình khóa IDR đầu tiên.
  - Nếu kênh bị giới hạn quyền tài khoản đầu ghi, endpoint trả về `HTTP 403`; kênh mất kết nối trả `HTTP 503`; hết thời gian chờ khung hình khóa đầu tiên trả `HTTP 504`.
  - Hỗ trợ chia sẻ 1 kết nối gốc cho nhiều tiến trình đọc cùng lúc (fan-out) và đóng ngay phiên đầu ghi khi không còn bên đọc nào, giới hạn tối đa `max_live_streams` (mặc định `64` luồng đồng thời, chạy liên tục 24/7 không giới hạn phiên 10 phút).
- **`GET /api/v1/bridge/channels`**:
  - Tham số truy vấn: `id=<deviceId>`, `probe_live=0|1` (mặc định `1`), `stream=<0..3>` (mặc định `0`).
  - Đọc tên kênh gốc (`ChannelTitle` / danh sách kênh từ đầu ghi) và tùy chọn dò luồng trực tiếp ngắn từng kênh để phân loại chính xác kênh được cấp quyền (`permitted: true`, `online: true`, chuẩn nén `h264`/`h265`, độ phân giải, âm thanh), kênh không có quyền (`permitted: false`) hoặc kênh ngoại tuyến (`online: false`).

## Cấu hình xác thực `X-Kspcam-Key`

Cấu hình trong `/opt/ksp-cam/config.yaml`:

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

Các dịch vụ nội bộ trên cùng thiết bị (`127.0.0.1`) truyền khóa qua header `X-Kspcam-Key` khi gọi nhóm endpoint `/api/v1/bridge/status`, `/api/v1/bridge/recordings`, `/api/v1/bridge/clip.mp4`, `/api/v1/bridge/flush-cache`, `/api/v1/bridge/stream` và `/api/v1/bridge/channels`.
