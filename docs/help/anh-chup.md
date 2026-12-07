---
id: anh-chup
title: "Ảnh chụp nhanh"
section: cameras
order: 30
keywords: [ảnh chụp, chụp hình, xem hình, xem hình hàng loạt, snapshot, tất cả kênh, lightbox, phóng to, tải lại ảnh, kiểm tra hình ảnh, gallery, đầu ghi, xem trực tiếp, live, realtime, websocket, webcodecs, h.265, dvrip, hik8000, nvss, sofia, tps 555]
ui: "#cameras"
covers: ["/api/snapshot", "/api/live", "/api/live/ws"]
related: [kho-camera, doc-cau-hinh, ten-kenh-osd]
---
## Mục đích

Chụp một khung hình JPEG trực tiếp từ camera để kiểm tra nhanh: cam có sống
không, hình có mờ/lệch màu không, OSD hiện đúng chưa — không cần mở phần mềm
xem camera riêng.

## Cách dùng

1. Xem hình một camera: ở tab [Kho camera](#cameras), bấm **Xem hình** trên
   dòng camera. Hộp thoại **Xem hình** mở ra, chụp theo đúng **Kênh** và
   **Luồng áp dụng** đang chọn ở thẻ Chỉnh hàng loạt (mặc định kênh 1, luồng
   Main).
2. Xem tất cả kênh (đầu ghi nhiều kênh): bấm **Tất cả kênh** trên dòng
   camera — kspcam tự dò các kênh thiết bị đang có rồi mở lưới ảnh main
   stream của từng kênh.
3. Xem hàng loạt nhiều camera: tick chọn các camera trong danh sách, kéo
   xuống thẻ Chỉnh hàng loạt, bấm **Xem hình hàng loạt**. Ảnh được tải theo
   từng đợt nhỏ (không tải cùng lúc tất cả) để không làm quá tải camera/đầu
   ghi yếu.
4. Trong lưới ảnh: mỗi ô có nút tải lại (icon vòng tròn) để chụp ảnh mới, và
   nút **Cấu hình chi tiết** để mở nhanh trang chỉnh
   [Tên kênh & OSD](#help/ten-kenh-osd) cho đúng kênh đó.
5. Bấm vào một ảnh để phóng to (lightbox); trong lightbox có **Tải lại** để
   chụp ảnh mới và **Đóng** để quay về lưới.
6. Ô nào lỗi sẽ hiện thẳng thông báo lỗi từ camera thay vì icon vỡ hình — bấm
   vào ô lỗi để thử chụp lại.

## Xem trực tiếp thời gian thực (Realtime WebSocket — Đủ 10 hãng, giao thức gốc nội mạng)

- Khi bấm **▶ Xem trực tiếp** trong trang chi tiết camera hoặc cửa sổ PTZ nhanh,
  trình duyệt kết nối WebSocket thời gian thực (`/api/live/ws`) phát trực tiếp
  luồng video H.265/H.264 gốc kèm âm thanh (AAC / G.711A / G.711U) không cần
  giải mã lại trên máy chủ (`0%` CPU chuyển mã).
- Hệ thống hỗ trợ đầy đủ **10 hãng camera**, ưu tiên giao thức truyền hình
  trực tiếp gốc của từng hãng trên mạng nội bộ và tự động lùi về RTSP khi cần
  (hiển thị huy hiệu giao thức ngay trên thanh trạng thái, ví dụ
  `H.265 · 20fps · TPS 555 · WS`):

| Hãng camera / đầu ghi | Giao thức trực tiếp ưu tiên | Huy hiệu hiển thị | Dự phòng tự động |
|---|---|---|---|
| **Dahua / KBVision / Imou** | DVRIP TCP cổng `37777` (hoặc `8888`) | `DVRIP` | RTSP → MJPEG (`/api/live`) |
| **Hikvision / EZVIZ** | RealPlay thuần cổng `8000` / TLS `8443` | `Hik8000` | RTSP → MJPEG (`/api/live`) |
| **Tiandy** | NVSS nhị phân TCP cổng `3001` | `NVSS 3001` | RTSP → MJPEG (`/api/live`) |
| **Seetong / Topsee** | TPS trực tiếp cổng `555` + gọi khung hình chính `CTRL 1032` | `TPS 555` | RTSP (`/mpeg4cif` → `/mpeg4`) |
| **Xiongmai / XMEye / iCSee** | Sofia TCP cổng `34567` | `Sofia 34567` | RTSP |
| **Raysharp / Advantech / Lorex / Swann** | HTTP fMP4 gốc `/live.mp4` | `Native MP4` | RTSP |
| **TVT / Secuvision** | Kênh NVMS WebSocket trực tiếp | `NVMS WS` | ONVIF + RTSP (`ONVIF+RTSP`) |
| **TP-Link VIGI & Tapo** | Kênh HTTP cục bộ cổng `8800` | `Native 8800` | RTSP |
| **Uniview / Uniarch** | Điều khiển LAPI kết hợp RTSP TCP-interleaved | `LAPI+RTSP` | RTSP |
| **ONVIF Đa Hãng** | Lệnh gọi khung hình đồng bộ ONVIF SyncPoint + RTSP | `ONVIF+RTSP` | RTSP |

- Bạn có thể chuyển nhanh luồng **SD / HD**, bật/tắt tiếng (**Âm thanh**), hoặc
  bật chế độ **Siêu nhanh** (WebCodecs trên kết nối HTTPS, hiển thị huy hiệu
  `WC`) để điều khiển PTZ mượt mà với độ trễ tối thiểu.
- **Tự động chuyển đổi MSE → WebCodecs cho luồng H.265**: nếu trình duyệt không
  hỗ trợ giải mã H.265/HEVC qua MSE (`fmp4`), trình phát tự động đóng kết nối
  cũ và thử lại ngay bằng **WebCodecs (`raw`)** trên khung hình `<canvas>` mà
  không làm rơi phiên xem (khi trình duyệt hỗ trợ WebCodecs).
- Nhiều người cùng xem một camera sẽ chia sẻ chung một kết nối tới camera để
  không làm quá tải thiết bị. Khi cả WebSocket MSE lẫn WebCodecs đều không mở
  được luồng:
  - Camera **Dahua / KBVision**, **Hikvision / EZVIZ** và **Tiandy** tự động lùi
    về luồng ảnh liên tiếp MJPEG (`/api/live` — với Hikvision/EZVIZ dùng ảnh
    chụp trực tiếp qua cổng `8000` hoặc ISAPI).
  - Các hãng còn lại (**Seetong**, **Xiongmai**, **Raysharp**, **TVT**,
    **TP-Link**, **Uniview**, **ONVIF Đa Hãng**) dừng sạch và hiện thông báo
    tiếng Việt rõ ràng để bạn kiểm tra cổng giao thức trực tiếp / RTSP hoặc dùng
    **Ảnh chụp (Snapshot)**.

## Lưu ý

- Ảnh chụp qua RTSP bằng ffmpeg trên máy chủ kspcam, không phải chụp trực
  tiếp trên trình duyệt — nên **có thể mất vài giây** mới hiện, đặc biệt khi
  máy chủ cấu hình yếu hoặc đang có nhiều ảnh được chụp cùng lúc (kspcam giới
  hạn số tiến trình chụp chạy song song để tránh treo máy chủ).
- Ảnh vừa chụp được **giữ tạm vài giây** trên máy chủ — mở lại cùng một kênh
  ngay sau đó có thể trả về đúng ảnh cũ thay vì chụp mới; dùng nút **tải lại**
  nếu cần ảnh thật mới nhất.
- Đóng hộp thoại Xem hình / lightbox sẽ giải phóng ảnh đã tải trong trình
  duyệt — mở lại sẽ chụp lại từ đầu.

## Sự cố thường gặp

- Ô ảnh báo lỗi kết nối/timeout → camera không phản hồi kịp; bấm vào ô để thử
  lại, hoặc tăng **Timeout mỗi thiết bị** (nút ⚙ trên thanh tiêu đề) nếu cam/đầu ghi
  vốn chậm.
- Ảnh không đổi dù đã đổi cấu hình → dùng nút **tải lại** (ảnh có thể đang
  được phục vụ từ bộ nhớ đệm vài giây gần nhất).
- **Tất cả kênh** báo "Không tìm thấy kênh nào" → chưa dò lần nào; bấm
  [Dò](#help/doc-cau-hinh) cho camera đó trước rồi thử lại.
- Nhiều ô cùng báo lỗi khi xem hàng loạt số lượng lớn → máy chủ đang giới hạn
  số ảnh chụp cùng lúc để không treo; đợi các ô khác tải xong rồi bấm lại các
  ô lỗi.
