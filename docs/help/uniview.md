---
id: uniview
title: "Cấu hình Camera & Đầu ghi Uniview / Uniarch (LAPI cổng 80)"
section: admin
order: 40
keywords: [uniview, uniarch, unv, lapi, đầu ghi uniview, camera uniview, digest, media video1, unicast, preset 255, auto tracking, tri-guard, răn đe, khôi phục cấu hình, ezcloud]
ui: ""
covers: []
related: [kho-camera, quet-lan, nvr-bridge, ptz, bao-tri-thiet-bi, hinh-anh-mau-sac, am-thanh-chuyen-dong, ten-kenh-osd, mang-ip-tinh, wifi, mcp-server, shinobi-nvr]
---
## Mục đích

Hỗ trợ quản trị toàn diện dòng Camera IP và Đầu ghi NVR của hãng **Uniview /
Uniarch (`vendor: uniview`)** bằng kiến trúc thuần Go (`CGO_ENABLED=0`):

1. **Tầng LAPI (HTTP JSON) trên cổng `80`, xác thực HTTP Digest**:
   - Tự nhận diện loại thiết bị: **camera IP dùng kênh `0`**, **đầu ghi NVR dùng
     kênh `1..N`** — bạn chỉ cần chọn kênh trên giao diện như các hãng khác.
   - Mở khóa các tab chi tiết: mã hóa luồng, **Chỉnh màu** (ảnh, phơi sáng, cân
     bằng trắng, ngày/đêm, WDR, xoay hình), **Tên kênh & OSD** + tối đa 4 vùng
     che riêng tư, **Âm thanh**, Chuyển động + UMD lọc Người / Phương tiện,
     **Răn đe Tri-Guard** (đèn trắng, đèn-còi), **PTZ** (preset `1–255` và
     **Auto-Tracking**), **Mạng** (IP, cổng, UPnP, EZCloud, lọc IP, **Wi-Fi**),
     **Bảo trì** (ổ cứng + **S.M.A.R.T.**, lịch ghi hình, ngày giờ, sao lưu và
     **khôi phục an toàn giữ nguyên mạng**) và **Kênh NVR** (thêm/sửa/xóa camera
     IP, tìm camera trong LAN).
2. **Tầng RTSP cổng `554`**:
   - Camera IP: `rtsp://<user>:<pass>@<host>:554/media/video1` (luồng chính),
     `/media/video2` (luồng phụ).
   - Đầu ghi: `rtsp://<user>:<pass>@<host>:554/unicast/c<N>/s0/live` (luồng
     chính), `/unicast/c<N>/s1/live` (luồng phụ).

## Cách dùng

1. Mở **Camera → Danh sách**, bấm **Thêm camera**, chọn hãng **Uniview /
   Uniarch**.
2. Để trống **Cổng** (mặc định `80`), nhập **Tài khoản** / **Mật khẩu** quản trị,
   bấm **Lưu**, rồi bấm **Dò**.
3. Mở trang chi tiết camera; với đầu ghi, chọn kênh `1..N` ở ô chọn kênh.
4. Bật **Auto-Tracking** ở tab **PTZ** (chỉ camera PTZ có hỗ trợ).
5. Muốn đưa thiết bị về mặc định mà không mất kết nối, vào tab **Bảo trì**, bấm
   **Khôi phục mặc định (Giữ nguyên IP/Mạng)**.

## Lưu ý

> **Lưu ý:** Khôi phục mặc định xóa cấu hình hình ảnh, OSD, lịch ghi hình… (giữ
> nguyên IP, cổng và tài khoản quản trị). Hãy **Sao lưu cấu hình (Backup)** trước.

- Răn đe **Tri-Guard** chỉ có trên model có đèn/loa; model khác hiện **"Thiết bị
  không hỗ trợ"**.
- Mã đăng ký EZCloud không bao giờ hiển thị dạng thô trên giao diện.
- Âm thanh G.711 của Uniview nên để `acodec = no` trên Shinobi để ghi `0% CPU`.

## Sự cố thường gặp

- Báo tài khoản bị khóa sau nhiều lần sai mật khẩu → Uniview khóa tạm đăng nhập;
  công cụ dừng thử ngay để không kéo dài thời gian khóa. Chờ hết thời gian khóa
  rồi thử lại với đúng mật khẩu.
- Một phần tab **Chỉnh màu** không hiện → model đó không có mục ISP tương ứng,
  các mục còn lại vẫn chỉnh bình thường.
- Đầu ghi không hiện đúng số kênh → kiểm tra camera IP đã được thêm vào đầu ghi
  ở khung **Kênh NVR Trực tiếp & Quản lý** (tab **Bảo trì**).
