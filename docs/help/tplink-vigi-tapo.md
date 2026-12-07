---
id: tplink-vigi-tapo
title: "Cấu hình Camera TP-Link VIGI & Tapo (HTTPS 443, ONVIF 2020, quét UDP 20002)"
section: admin
order: 41
keywords: [tp-link, tplink, vigi, tapo, C200, C210, đầu ghi vigi, 443, 2020, 20002, chế độ riêng tư, gập ống kính, tự động bám theo, thẻ nhớ, tài khoản bị khóa]
ui: ""
covers: []
related: [kho-camera, quet-lan, nvr-bridge, ptz, bao-tri-thiet-bi, hinh-anh-mau-sac, am-thanh-chuyen-dong, ten-kenh-osd, mang-ip-tinh, wifi, mcp-server, shinobi-nvr]
---
## Mục đích

Hỗ trợ quản trị dòng camera **TP-Link Tapo** (`C1xx`–`C5xx`) và hệ **TP-Link
VIGI** (camera `VIGI C2xx`–`C5xx`, đầu ghi `NVR1004H`–`NVR2016H`) với
`vendor: tplink`, bằng kiến trúc thuần Go (`CGO_ENABLED=0`):

1. **Tầng chính HTTPS cổng `443`** (tự chuyển HTTP `80` nếu thiết bị không dùng
   HTTPS):
   - Tự thương lượng kiểu đăng nhập theo đời firmware, mật khẩu luôn được băm/mã
     hóa trước khi gửi.
   - Mở khóa các tab chi tiết: mã hóa luồng, **Chỉnh màu**, **Tên kênh & OSD**,
     **Âm thanh**, Chuyển động, **Mạng** (IP, **Wi-Fi** trên Tapo), **PTZ**
     (preset `1–255`, **Chế độ riêng tư** và **Tự động bám theo**), **Bảo trì**
     (khởi động lại, **thẻ nhớ microSD** trên Tapo / **ổ cứng** trên đầu ghi VIGI,
     ngày giờ).
2. **Tầng dự phòng ONVIF cổng `2020`**: tự dùng khi thiết bị chỉ mở ONVIF (ví dụ
   Tapo đã bật **Tài khoản camera**) hoặc khi bạn nhập cổng `2020`.
3. **Tầng RTSP cổng `554`**: `rtsp://<user>:<pass>@<host>:554/stream1` (luồng
   chính), `/stream2` (luồng phụ).
4. **Quét LAN qua UDP `20002`**: tìm Tapo/VIGI cùng mạng mà không cần mật khẩu.

## Cách dùng

1. Trên ứng dụng Tapo, vào **Cài đặt nâng cao → Tài khoản camera** để tạo tài
   khoản/mật khẩu riêng cho camera (không dùng mật khẩu tài khoản đám mây
   TP-Link).
2. Mở tab [Quét mạng](#scan), chọn **TP-Link VIGI / Tapo (UDP 20002)** hoặc
   **Tất cả**, bấm **Quét LAN**, rồi bấm **Thêm vào kho** ở dòng thiết bị.
3. Hoặc thêm tay: **Camera → Danh sách → Thêm camera**, chọn hãng **TP-Link
   VIGI / Tapo**, để trống **Cổng** (mặc định `443`), nhập tài khoản camera.
4. Bấm **Dò**, rồi mở trang chi tiết để chỉnh từng tab.
5. Trên Tapo có xoay, mở tab **PTZ**:
   - Bật **Chế độ riêng tư (gập ống kính / `lens_mask`)** để gập ống kính vào
     thân máy (camera ngừng ghi hình, hình trực tiếp bị che).
   - Bật **Tự động bám theo (`target_track`)** để camera tự xoay theo người/vật
     chuyển động.

## Lưu ý

> **Lưu ý:** Tapo/VIGI **khóa tạm tài khoản** sau nhiều lần sai mật khẩu (mã
> `-40404`). Công cụ dừng thử ngay khi gặp mã này; đừng bấm **Dò** liên tục vì
> sẽ kéo dài thời gian khóa.

- Khi **Chế độ riêng tư** đang bật, ảnh chụp và luồng trực tiếp sẽ đen/che —
  nhớ tắt khi cần xem lại.
- Định dạng thẻ nhớ/ổ cứng xóa toàn bộ bản ghi, không thể hoàn tác.
- Một số mục nâng cao không có qua cổng ONVIF `2020`; các mục đó hiện thông báo
  **"Thiết bị không hỗ trợ"**.

## Sự cố thường gặp

- Báo tài khoản bị khóa (`-40404`) → không thử lại liên tục; chờ thiết bị tự
  mở khóa (thường vài chục phút) rồi thử lại với đúng tài khoản camera.
- Báo sai mật khẩu dù đăng nhập ứng dụng Tapo được → bạn đang dùng mật khẩu đám
  mây TP-Link; hãy tạo và dùng **Tài khoản camera** như bước 1.
- Quét LAN không thấy camera → máy chạy kspcam phải cùng VLAN và không bị tường
  lửa chặn UDP `20002`; hoặc dùng **Quét nmap** (dò cổng `443` / `2020`).
- Xem trực tiếp bị đen → kiểm tra **Chế độ riêng tư** ở tab **PTZ** đang tắt.
