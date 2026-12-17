---
id: w3-talk-and-vms-uplink
title: Đàm Thoại 2 Chiều (PTT), Phát Loa Đa Kênh & Kết Nối KSP VMS
section: cameras
order: 15
keywords:
  - đàm thoại 2 chiều
  - push to talk
  - ptt
  - phát loa đa kênh
  - g711
  - onvif backchannel
  - ksp vms
  - hardware locked uplink
  - ghép nối vms
  - ed25519
covers:
  - /api/talk/capabilities
  - /api/talk/ws
  - /api/talk/tone
  - /api/vms/pair-token
  - /api/vms/handshake
  - /api/vms/catalog
  - /api/vms/feed/
  - /api/vms/snapshot/
  - /api/vms/snapshot
  - /api/vms/events/stream
  - /api/vms/ptz
  - /api/vms/talk/
  - /api/vms/talk
  - /api/vms/deterrence
  - /api/vms/recordings/
  - /api/vms/recordings
  - /api/vms/playback/
  - /api/vms/playback
related:
  - kho-camera
  - ptz
  - su-kien-canh-bao
---

Thiết bị iNut Smartcity (`kspcam`) tích hợp sẵn hai phân hệ truyền thông độ trễ thấp không cần cài thêm phần mềm bên thứ ba: **Đàm thoại 2 chiều / Phát loa đồng loạt (PTT & Broadcast)** và **Cổng kết nối phần cứng KSP VMS Uplink (`/api/vms/*`)** dành riêng cho ứng dụng quản trị trung tâm **KSP VMS Desktop**.

## 1. Đàm Thoại 2 Chiều (PTT) & Phát Loa Đa Kênh

Hệ thống xử lý âm thanh G.711 A-law (`PCMA`) và u-law (`PCMU`) 8 kHz trực tiếp trên thiết bị, tự động chọn giao thức phù hợp cho từng hãng camera:

- **Hikvision**: ưu tiên ISAPI TwoWayAudio (`/ISAPI/System/TwoWayAudio/channels/1/{open,audioData,close}`), dự phòng ONVIF RTSP Backchannel.
- **Dahua / KBVision**: ưu tiên ONVIF RTSP Backchannel (`Require: www.onvif.org/ver20/backchannel`), dự phòng khung âm thanh DVRIP.
- **Xiongmai / XMeye**: ưu tiên giao thức Sofia `OPTalk`, dự phòng ONVIF RTSP Backchannel.
- **Các hãng chuẩn ONVIF khác**: sử dụng ONVIF RTSP Backchannel truyền RTP/AVP/TCP xen kẽ.

### Các API Đàm thoại (Chỉ Quản trị viên)
- `GET /api/talk/capabilities?id=<deviceId>&channel=0`: Kiểm tra danh sách giao thức đàm thoại được hỗ trợ và chuẩn nén mặc định (`pcma` hoặc `pcmu`).
- `GET (WebSocket) /api/talk/ws?ids=cam1,cam2&channel=0&codec=pcm16&rate=8000`: Nhận khung âm thanh PCM16 từ micro trình duyệt (`AudioWorklet`) và phân phối đồng thời tối đa `talk.max_broadcast_targets` camera (mặc định `16`). Lỗi trên một camera bị cô lập hoàn toàn, không làm gián đoạn các camera còn lại.
- `POST /api/talk/tone`: Phát âm báo răn đe chuẩn `587 Hz` (mặc định `1500 ms`) tới một hoặc nhiều camera cùng lúc.

## 2. Cổng Kết Nối Phần Cứng KSP VMS Uplink (`/api/vms/*`)

Để bảo vệ an toàn hệ thống camera nội bộ, ứng dụng **KSP VMS Desktop** chỉ kết nối tới thiết bị `kspcam` chính hãng thông qua xác thực mật mã phần cứng **Ed25519 + Machine-ID** — tuyệt đối **không lộ mật khẩu camera** và **không truyền đường dẫn luồng gốc ra ngoài thiết bị**.

### Quy trình Ghép nối (Pairing) & Xác thực Phiên
1. **Tạo mã ghép nối trên giao diện quản trị Box (`GET/POST/DELETE /api/vms/pair-token`)**:
   - Chỉ tài khoản Quản trị viên trên giao diện web của Box mới được quyền tạo, xoay vòng hoặc thu hồi mã ghép nối (`kspvms_...`).
   - Mã ghép nối được mã hóa AES-256-GCM khi lưu trữ và chỉ hiển thị đúng một lần lúc khởi tạo; không bao giờ được xuất lại qua MCP hay API trạng thái.
2. **Bắt tay chứng thực phần cứng (`POST /api/vms/handshake`)**:
   - Trình khách KSP VMS gửi `nonce` ngẫu nhiên kèm `pairing_token`.
   - Thiết bị `kspcam` ký số bằng khóa riêng Ed25519 của Box trên chuỗi chuẩn `kspvms-v1|<box_id>|<machine_id>|<nonce>|<ts>` và cấp `session_token` HMAC-SHA256 thời hạn 12 giờ.
3. **Truy cập dữ liệu bằng Header `Authorization: Bearer`**:
   - Mọi tuyến `/api/vms/*` sau bước bắt tay đều bắt buộc truyền `Authorization: Bearer <session_token>` qua HTTP header và **từ chối tuyệt đối** mọi yêu cầu gắn `?token=` trên URL (trả về mã `401 Unauthorized`).

### Danh mục các tuyến `/api/vms/*`
- `GET /api/vms/catalog`: Trả về danh sách camera và kênh khả dụng của Box (không chứa mật khẩu, không chứa đường dẫn RTSP).
- `GET /api/vms/feed/{id}?ch=0&stream=0|1&format=fmp4|ws`:
  - `format=fmp4`: Luồng ISO-BMFF `video/mp4` liên tục (tái sử dụng 1 kết nối camera duy nhất từ `livehub`, không phát sinh thêm phiên kéo tới camera và không giới hạn thời gian phiên 10 phút) dùng cho ghi hình 24/7.
  - `format=ws`: Luồng WebSocket nhị phân độ trễ thấp (hỗ trợ cả video và âm thanh G.711) dùng cho màn hình giám sát trực tiếp.
- `GET /api/vms/snapshot/{id}` (hoặc `/api/vms/snapshot?id=`): Lấy ảnh chụp JPEG qua bộ đệm dùng chung.
- `GET /api/vms/events/stream`: Luồng SSE sự kiện cảnh báo thời gian thực, hỗ trợ `Last-Event-ID` để phát lại các sự kiện bị bỏ lỡ khi mất mạng tạm thời.
- `POST /api/vms/ptz`: Điều khiển xoay/zoom/điểm đặt sẵn PTZ.
- `WS /api/vms/talk/{id}` (hoặc `/api/vms/talk?ids=`): Đàm thoại 2 chiều và phát loa đa kênh từ phòng điều khiển VMS.
- `POST /api/vms/deterrence`: Kích hoạt đèn chiếu sáng (`white_light`/`light`), còi hú (`speaker`) hoặc ngõ ra rơ-le mở cổng (`alarm_out` kèm `pulseMs`).
- `GET /api/vms/recordings/{id}` & `GET /api/vms/playback/{id}`: Tra cứu và phát lại video lưu trên thẻ nhớ camera hoặc đầu ghi NVR cục bộ.

## 3. Công cụ MCP An Toàn (AI Trợ Lý)

- `kspcam_vms_uplink_status`: Đọc trạng thái ghép nối VMS (mã Box, dấu vân tay khóa công khai Ed25519, số phiên VMS đang hoạt động) — tuyệt đối không tạo hay hiển thị mã ghép nối bí mật.
- `kspcam_talk_broadcast_tone`: Phát âm báo răn đe `587 Hz` tới danh sách camera chỉ định.
