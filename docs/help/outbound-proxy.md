---
id: outbound-proxy
title: "Outbound Proxy (HTTP CONNECT & SOCKS5)"
section: admin
order: 15
keywords: [proxy, outbound proxy, http connect, https, socks5, socks5h, no_proxy, strict, fail-closed, ddns, wan, ma hoa, kiem tra proxy]
ui: "#system"
covers: ["/api/settings/proxy", "/api/proxy/test"]
related: [cau-hinh-yaml, kho-camera, nvr-bridge]
---
## Mục đích

**Outbound Proxy** cho phép định tuyến các kết nối từ kspcam ra camera/đầu ghi
ở xa (qua tên miền DDNS hoặc IP công cộng) đi qua máy chủ trung gian
**HTTP/HTTPS CONNECT** hoặc **SOCKS5/SOCKS5H**. Toàn bộ giao thức nhị phân và
web (Dahua DVRIP, Hikvision Port 8000/8443, ISAPI, RTSP, Xiongmai, Tiandy,
Raysharp, TVT) đều đi qua cùng một bộ định tuyến proxy thuần Go, đồng thời các
camera trong mạng LAN nội bộ vẫn đi thẳng nhờ danh sách `No-Proxy`.

## Cách dùng

### 1. Cấu hình Outbound Proxy toàn cục

1. Mở tab **Hệ thống** (`#system`) bằng tài khoản quản trị (`admin`).
2. Trong thẻ **Outbound Proxy (HTTP CONNECT / SOCKS5)**:
   - Bật **Bật Outbound Proxy toàn cục**.
   - Nhập **Proxy URL** theo một trong các định dạng:
     - `http://user:pass@proxy.example:8080` (HTTP CONNECT)
     - `https://user:pass@proxy.example:443` (HTTPS CONNECT có mã hóa TLS)
     - `socks5://user:pass@proxy.example:1080` hoặc `socks5h://...` (SOCKS5 có
       xác thực tài khoản; tên miền DDNS luôn được gửi để proxy tự phân giải DNS)
   - Chỉnh **No-Proxy** nếu cần (mặc định bỏ qua
     `127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,::1,localhost` để
     camera nội bộ LAN không đi vòng qua proxy WAN).
   - Giữ bật **Fail-closed (Strict)** để khi proxy gặp sự cố, hệ thống báo lỗi
     ngay và không bao giờ tự quay về IP trực tiếp.
3. Bấm **Kiểm tra Proxy** để xác minh kết nối và IP thoát (`egressIp`), sau đó
   bấm **Lưu cấu hình Proxy**.

### 2. Cấu hình Proxy riêng cho từng camera/NVR

1. Mở **Camera → Danh sách**, bấm **Thêm camera** hoặc **⋯ → Sửa thông tin kho**.
2. Ở ô **Outbound Proxy (tùy chọn)**:
   - **Để trống**: thừa kế cấu hình proxy toàn cục (nếu đang bật và host không
     nằm trong `No-Proxy`).
   - **Nhập URL proxy cụ thể** (vd. `http://user:pass@proxy.example:50011`):
     luôn dùng proxy này cho riêng thiết bị đó (bỏ qua `No-Proxy` toàn cục).
   - **Nhập `direct` hoặc `none`**: ép thiết bị luôn kết nối trực tiếp, bỏ qua
     proxy toàn cục.
3. Bấm **Kiểm tra** ngay cạnh ô nhập để thử thông luồng qua proxy tới địa chỉ
   `host:port` của camera trước khi lưu.

## Lưu ý

- **Bảo mật mật khẩu proxy**: cả `proxy.url` trong `config.yaml` lẫn `proxy` của
  từng thiết bị trong `cameras.yaml` đều được **mã hóa AES-256-GCM (`enc:...`)**
  khi ghi ra đĩa. Trên giao diện web và API, mật khẩu proxy luôn được che ẩn
  (dạng dấu sao) và không bao giờ xuất hiện trong thông báo lỗi hay nhật ký.
- Khi sửa camera hoặc cấu hình proxy toàn cục mà không đổi máy chủ proxy, giữ
  nguyên phần mật khẩu đã che sẽ **tự động bảo toàn mật khẩu proxy đã lưu**.
- Tài khoản chỉ xem (`viewer`) không có quyền xem/đổi cài đặt proxy toàn cục
  hoặc gọi API kiểm tra proxy.
- Với đầu ghi Dahua/KBVision nằm sau NAT truy cập qua proxy, nếu kênh phụ
  `AddObject` trả về IP mạng LAN nội bộ (vd. `192.168.x.x`), kspcam tự động
  quay về địa chỉ và cổng công cộng của kênh điều khiển để luồng xem trực tiếp
  và tải clip hoạt động ổn định qua proxy.

## Sự cố thường gặp

- **Lỗi xác thực proxy (HTTP 407 hoặc SOCKS5 auth failed)** → kiểm tra lại tên
  đăng nhập và mật khẩu trong Proxy URL; nếu mật khẩu có ký tự đặc biệt (`@`,
  `:`, `#`, `%`), hãy mã hóa URL (URL-encode) trước khi nhập.
- **Camera LAN tự đi qua proxy** → kiểm tra mục **No-Proxy** có chứa dải mạng
  nội bộ (`192.168.0.0/16`, `10.0.0.0/8`, `172.16.0.0/12`) và ô Proxy riêng của
  camera đang để trống hoặc `direct`.
- **Proxy hỏng nhưng không muốn rò IP thật** → đảm bảo tùy chọn **Fail-closed
  (Strict)** luôn bật (mặc định là bật).
