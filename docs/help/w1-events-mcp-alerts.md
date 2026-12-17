---
id: w1-events-mcp-alerts
title: "Tìm kiếm sự kiện FTS5, Audit, Kiosk PIN, Telegram 2 chiều & Home Assistant"
section: admin
order: 95
keywords:
  - tìm kiếm sự kiện
  - FTS5
  - tiếng Việt không dấu
  - phản hồi sự kiện
  - báo giả
  - nhật ký kiểm toán
  - audit log
  - khóa màn hình kiosk
  - mã PIN
  - telegram 2 chiều
  - ghép đôi pair
  - home assistant
  - auto-discovery
  - MCP 2025-03-26
ui: ""
covers:
  - "/api/events/search"
  - "/api/events/feedback"
  - "/api/audit/logs"
  - "/api/kiosk/config"
  - "/api/kiosk/unlock"
  - "/api/kiosk"
  - "/api/telegram/bot"
  - "/api/mqtt/ha-discovery/status"
  - "/api/mqtt/ha-discovery/publish"
related: [su-kien-canh-bao, tram-mqtt-relay, mcp-server]
---

## Mục đích

Trang này hướng dẫn bạn sử dụng bộ công cụ giám sát và cảnh báo nâng cao trên thiết bị iNut Smartcity:

- **Tìm kiếm sự kiện tiếng Việt (FTS5):** tra cứu nhanh hàng chục nghìn sự kiện AI theo từ khóa không dấu (tự động khớp cả chữ `đ`/`Đ` thành `d`), tên camera, loại cảnh báo và biển số xe.
- **Đánh dấu phản hồi sự kiện:** gắn nhãn **Xác nhận**, **Báo giả**, **Gia đình** hoặc **Khách** trực tiếp trên giao diện web hoặc nút bấm Telegram để theo dõi độ chính xác AI.
- **Nhật ký kiểm toán (Audit Logs):** theo dõi lịch sử thao tác quản trị, tự động hóa và MCP; mọi mật khẩu, token và mã PIN đều được ẩn tự động.
- **Khóa màn hình Kiosk bằng mã PIN:** bảo vệ màn hình giám sát trực 24/7 khỏi thao tác ngoài ý muốn bằng mã PIN mã hóa PBKDF2-HMAC-SHA256 (100.000 vòng).
- **Telegram Bot 2 chiều & Home Assistant Auto-Discovery:** ghép đôi an toàn bằng mã 120 giây, chụp ảnh tức thời `/snap`, bật/tắt cảnh báo `/arm` `/disarm`, đặt giờ yên lặng và tự động khai báo tối đa 200 camera lên Home Assistant qua MQTT.
- **MCP 2025-03-26 Streamable HTTP:** nâng cấp giao thức trợ lý AI hỗ trợ phiên `Mcp-Session-Id`, tài nguyên chỉ đọc (`kspcam://status`, `kspcam://cameras`, `kspcam://events/recent`, `kspcam://health/summary`) và 3 mẫu quy trình chẩn đoán.

## Cách dùng

### Tìm kiếm sự kiện & gắn nhãn phản hồi

1. Mở mục **Sự kiện** và nhập từ khóa vào ô **Tìm kiếm sự kiện toàn văn** (ví dụ: gõ `xe do cong truoc` sẽ khớp cả `Xe đỏ cổng trước`).
2. Kết hợp bộ lọc theo **ID camera**, **Loại sự kiện**, **Biển số** hoặc **Nhãn phản hồi** rồi bấm **Tìm kiếm**.
3. Với tài khoản quản trị, bấm các nút biểu tượng **Xác nhận**, **Báo giả**, **Gia đình** hoặc **Khách** ngay trên từng dòng để lưu phản hồi.

### Xem Nhật ký kiểm toán & bật khóa Kiosk

1. Đăng nhập tài khoản **Quản trị viên** và mở bảng **Nhật ký kiểm toán quản trị** để lọc thao tác theo tác nhân (`admin`, `mcp`, `telegram`) hoặc tiền tố hành động (`kiosk.`, `event.`).
2. Trong bảng **Khóa màn hình Kiosk**, nhập **Mã PIN mới** (4–32 ký tự), chọn thời gian **Tự khóa sau (phút)**, tích **Bật chế độ Kiosk** rồi bấm **Lưu cấu hình**.
3. Bấm **Khóa ngay** khi cần khóa tức thời; để mở lại, nhập đúng mã PIN vào hộp thoại **Mở khóa Kiosk**.

### Ghép đôi Telegram Bot 2 chiều

1. Thiết lập Bot Token trong mục [Sự kiện & cảnh báo](#help/su-kien-canh-bao), sau đó bật **Telegram Bot 2 chiều** và **Long-polling getUpdates**, tùy chọn đặt **Giờ yên lặng** (ví dụ `22:00` đến `06:00`) rồi bấm **Lưu cấu hình**.
2. Bấm **Tạo mã ghép đôi /pair (120s)** và gửi lệnh `/pair <MÃ>` từ ứng dụng Telegram tới bot trong vòng 120 giây.
3. Sau khi ghép đôi thành công, bạn có thể gửi các lệnh `/status`, `/snap <tên camera>`, `/arm`, `/disarm 30m` hoặc `/disarm 1h`, và bấm trực tiếp 4 nút phản hồi dưới tin nhắn cảnh báo.

### Xuất bản Home Assistant MQTT Auto-Discovery

1. Cấu hình ít nhất một hồ sơ kết nối broker tại [Trạm MQTT Relay](#help/tram-mqtt-relay).
2. Trong mục **Home Assistant MQTT Auto-Discovery**, kiểm tra **Discovery Prefix** (mặc định `homeassistant`) và **Base Topic** (mặc định `kspcam`).
3. Bấm **Xem trước** để kiểm tra số camera đủ điều kiện (tối đa 200 camera × 8 thực thể: `online`, `motion`, `person`, `vehicle`, `fire`, `smoke`, `fall`, `lpr`), sau đó bấm **Xuất bản lên HA**.

## Lưu ý

> **Lưu ý:** Nếu nhập sai mã PIN Kiosk quá 5 lần liên tiếp, hệ thống sẽ tự tạm khóa xác thực trong 60 giây để chống dò mã.

- Bộ lọc bảo vệ SSRF tự động chặn địa chỉ webhook trỏ tới dải link-local/metadata (`169.254.0.0/16`, `fe80::/10`, `0.0.0.0/8`) và mặc định chặn mạng nội bộ trừ khi bạn chủ động cho phép LAN riêng.
- Cổng MCP `2025-03-26` áp dụng giới hạn kích thước gói tin 1 MiB, tắt CORS wildcard `*` (chỉ chấp nhận origin hợp lệ) và hỗ trợ hủy phiên qua `DELETE /mcp` kèm header `Mcp-Session-Id`.
- Thiết bị iNut Smartcity xuất xưởng sẽ có sẵn tính năng này; nếu thiết bị của bạn chưa được cập nhật, vui lòng liên hệ Công ty Cổ phần iNut (iNut JSC) để được hỗ trợ nâng cấp OTA.

## Sự cố thường gặp

- **Tìm kiếm có chữ `đ` nhưng không thấy kết quả:** đảm bảo kho lưu trữ sự kiện SQLite đang bật; dữ liệu mới ghi sẽ được lập chỉ mục tự động kèm chuyển đổi `đ → d`.
- **Không xem được Nhật ký kiểm toán (lỗi 403):** tài khoản **Xem lại (viewer)** không có quyền xem Audit Logs — hãy đăng nhập bằng tài khoản **Quản trị viên**.
- **Lệnh `/pair` báo hết hạn:** mã ghép đôi chỉ có hiệu lực 120 giây và dùng một lần; hãy bấm **Tạo mã ghép đôi** lại trên giao diện web.
- **Xuất bản Home Assistant báo không tìm thấy hồ sơ MQTT:** kiểm tra ít nhất một hồ sơ MQTT Relay đang ở trạng thái **Đã kết nối** trước khi bấm **Xuất bản lên HA**.
