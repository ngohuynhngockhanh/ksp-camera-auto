---
id: onvif-da-hang
title: "Cấu hình Camera ONVIF Đa Hãng (Longse / HeroSpeed / Vantech / Questek / Hanwha / Axis / Bosch / OEM)"
section: admin
order: 42
keywords: [onvif, đa hãng, longse, herospeed, vantech, questek, hanwha, axis, bosch, oem, profile s, profile g, lệch giờ, che vùng, không hỗ trợ]
ui: ""
covers: []
related: [kho-camera, quet-lan, ptz, ten-kenh-osd, hinh-anh-mau-sac, mang-ip-tinh, xem-lai, bao-tri-thiet-bi, loi-thuong-gap, mcp-server, shinobi-nvr]
---
## Mục đích

Quản lý các camera và đầu ghi **không có trình điều khiển riêng** nhưng hỗ trợ
chuẩn mở **ONVIF** (`vendor: onvif`) — ví dụ **Longse**, **HeroSpeed**,
**Vantech**, **Questek**, **Hanwha (Wisenet)**, **Axis**, **Bosch** và các dòng
OEM khác — bằng trình điều khiển thuần Go (`CGO_ENABLED=0`):

1. **Profile S / T trên cổng `80`**: đọc/chỉnh mã hóa luồng (H.264/H.265,
   bitrate, GOP), **Chỉnh màu** (ONVIF Imaging), **Tên kênh & OSD**, **che vùng
   riêng tư** (khi thiết bị hỗ trợ Media2), **Âm thanh**, **PTZ** (di chuyển,
   preset `1–255`), **Mạng** (IP/DNS/Gateway, cổng HTTP/HTTPS/RTSP), ngày
   giờ/NTP, tài khoản, chụp ảnh nhanh và khởi động lại.
2. **Profile G**: tìm bản ghi và **xem lại / cắt clip** trực tiếp trên thiết bị
   có ghi hình (thẻ nhớ hoặc đầu ghi).
3. **Tự đồng bộ đồng hồ trước khi đăng nhập**: công cụ đọc giờ của camera rồi
   mới gửi thông tin đăng nhập, tránh lỗi sai mật khẩu do lệch giờ.
4. Đường dẫn RTSP được lấy tự động từ thiết bị (`GetStreamUri`), không cần nhập
   tay.

## Cách dùng

1. Mở tab [Quét mạng](#scan), chọn **ONVIF WS-Discovery** hoặc **Tất cả**, bấm
   **Quét LAN**, rồi bấm **Thêm vào kho** — thiết bị không thuộc hãng riêng nào
   được gắn hãng **ONVIF Đa Hãng**.
2. Hoặc thêm tay: **Camera → Danh sách → Thêm camera**, chọn hãng **ONVIF Đa
   Hãng**, để trống **Cổng** (mặc định `80`) hoặc nhập cổng ONVIF của thiết bị.
3. Nhập tài khoản có quyền ONVIF (nên dùng tài khoản quản trị), bấm **Dò**.
4. Mở trang chi tiết camera và chỉnh các tab có sẵn; tab **Xem lại** dùng cho
   thiết bị hỗ trợ Profile G.

## Lưu ý

> **Lưu ý:** Một số camera chỉ cho phép ONVIF khi đã **bật ONVIF và tạo tài
> khoản ONVIF** trên web của thiết bị. Hãy bật trước khi thêm vào kspcam.

- Chuẩn ONVIF không bao gồm mọi tính năng riêng của hãng. Mục không có trên
  thiết bị hiện thông báo **"Thiết bị không hỗ trợ"** (HTTP `501`); mục cần quyền
  cao hơn hiện **"không đủ quyền"** (HTTP `403`). Đây là thông báo bình thường,
  **không phải lỗi**.
- Đổi cổng HTTP/RTSP có thể cần khởi động lại thiết bị mới có hiệu lực.
- Nhiều thiết bị khóa tạm tài khoản sau vài lần sai; công cụ dừng thử ngay khi
  phát hiện bị khóa.

## Sự cố thường gặp

- Báo sai mật khẩu dù mật khẩu đúng → đồng hồ camera lệch quá nhiều; bấm **Dò**
  lại (công cụ tự đồng bộ giờ), nếu vẫn lỗi hãy chỉnh giờ/NTP trên web của camera.
- Tab hiện **"Thiết bị không hỗ trợ"** → model không có dịch vụ ONVIF tương ứng
  (ví dụ camera cố định không có PTZ, firmware cũ không có Media2 để che vùng).
- Hiện **"không đủ quyền"** → tài khoản đang dùng chỉ có quyền xem; đổi sang tài
  khoản quản trị ONVIF.
- Không thấy thiết bị khi quét LAN → thiết bị tắt WS-Discovery hoặc khác VLAN;
  thêm tay ở [Kho camera](#help/kho-camera).
- Tab **Xem lại** trống → thiết bị không hỗ trợ Profile G hoặc chưa có bản ghi.
