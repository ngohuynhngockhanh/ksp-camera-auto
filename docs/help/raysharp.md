---
id: raysharp
title: "Cấu hình Camera & Đầu ghi Raysharp / Advantech / Lorex / Swann (HTTP JSON API cổng 80)"
section: admin
order: 39
keywords: [raysharp, advantech, lorex, swann, vantech, đầu ghi raysharp, transkey, preset 255, che vùng riêng tư, smd, người xe, đèn răn đe, còi hú, AutoHumanTrace, không hỗ trợ]
ui: ""
covers: []
related: [raysharp-ai-events, kho-camera, quet-lan, nvr-bridge, ptz, bao-tri-thiet-bi, hinh-anh-mau-sac, am-thanh-chuyen-dong, ten-kenh-osd, mang-ip-tinh, mcp-server, shinobi-nvr]
---
## Mục đích

Hỗ trợ quản trị toàn diện dòng Camera IP và Đầu ghi NVR do **Raysharp
Technology (`vendor: raysharp`)** sản xuất, gồm các thương hiệu OEM
**Advantech**, **Lorex**, **Swann** (ví dụ đầu ghi `N10256N`, camera `VC31` /
`6M019A`), bằng kiến trúc thuần Go (`CGO_ENABLED=0`):

1. **Tầng HTTP JSON API trên cổng `80`**:
   - Đăng nhập HTTP Digest kèm phiên làm việc; các thao tác nhạy cảm (đổi mật
     khẩu, định dạng ổ cứng, tài khoản, khôi phục) được mã hóa mật khẩu bằng khóa
     tạm **TransKey** — mật khẩu không bao giờ gửi dạng chữ thường qua mạng.
   - Mở khóa các tab chi tiết: mã hóa luồng chính/phụ, **Chỉnh màu**, **Tên kênh
     & OSD** + **che vùng riêng tư**, **Âm thanh**, Chuyển động + **SMD lọc
     Người / Phương tiện**, **Răn đe chủ động** (đèn trắng, đèn đỏ-xanh, còi hú),
     **PTZ** (preset `1–255`, **AutoHumanTrace** tự bám theo người), **Mạng**,
     **Bảo trì** (ổ cứng, lịch ghi hình, ngày giờ/NTP, tài khoản, sao lưu &
     khôi phục) và **Kênh NVR** (thêm/sửa/xóa camera IP, quét LAN).
   - Cấu hình thuật toán AI và sự kiện MQTT xem bài
     [Camera AI Raysharp & Sự kiện](#help/raysharp-ai-events).
2. **Tầng RTSP cổng `554`**:
   - `rtsp://<user>:<pass>@<host>:554/rtsp/streaming?channel=<1..N>&subtype=<0|1>`
     (`subtype=0` luồng chính, `1` luồng phụ). Firmware đời cũ dùng `/ch01/0`.

## Cách dùng

1. Mở **Camera → Danh sách**, bấm **Thêm camera**, chọn hãng **Raysharp /
   Advantech** (dùng chung cho Lorex, Swann).
2. Để trống **Cổng** (mặc định `80`), nhập **Tài khoản** / **Mật khẩu** quản trị,
   bấm **Lưu**, rồi bấm **Dò** để đọc thông số.
3. Mở trang chi tiết camera, chọn kênh (với đầu ghi) và chỉnh từng tab.
4. Muốn bật **AutoHumanTrace**, mở tab **PTZ** trên camera PTZ có hỗ trợ và bật
   công tắc bám theo người.

## Lưu ý

> **Lưu ý:** Đổi mật khẩu, định dạng ổ cứng hoặc khôi phục mặc định là thao tác
> khó hoàn tác. Hãy bấm **Sao lưu cấu hình (Backup)** ở tab **Bảo trì** trước khi
> thực hiện.

- Camera IP nhỏ (một kênh) không có đủ mọi mục như đầu ghi. Khi thiết bị trả
  `404` cho một mục (ví dụ cảnh báo ngoại lệ, ổ cứng, PTZ), giao diện hiện thông
  báo **"Thiết bị không hỗ trợ"** cho mục đó thay vì báo lỗi.
- Khi camera IP đang gắn vào đầu ghi, luồng `channel=0` có thể bị từ chối; công
  cụ tự dùng `channel=1`.
- Tọa độ che vùng riêng tư được quy đổi tự động theo khung hình `704×576`.

## Sự cố thường gặp

- Một tab hiện **"Thiết bị không hỗ trợ"** → model đó không có tính năng tương
  ứng, không phải lỗi kết nối.
- Đổi mật khẩu báo thất bại trên firmware cũ → firmware không có TransKey; công
  cụ tự chuyển sang cách tương thích, nếu vẫn lỗi hãy đổi trên web của thiết bị.
- Xem trực tiếp báo `453 Not Enough Bandwidth` → camera đang bị đầu ghi chiếm
  luồng; giảm số luồng xem đồng thời hoặc xem qua kênh của đầu ghi.
- Âm thanh G.711 làm Shinobi tốn CPU → đặt `acodec = no` cho camera đó.
