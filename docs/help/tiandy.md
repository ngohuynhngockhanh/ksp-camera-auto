---
id: tiandy
title: "Cấu hình Camera & Đầu ghi Tiandy (HTTP 80/8081, Digest & SessionCheck, ONVIF + RTSP)"
section: admin
order: 38
keywords: [tiandy, TC-C130N, TC-C14XN, TC-R3440, đầu ghi tiandy, camera tiandy, 8081, digest, sessioncheck, onvif, rtsp, preset 256, ổ cứng, S.M.A.R.T., khôi phục cấu hình]
ui: ""
covers: []
related: [kho-camera, quet-lan, nvr-bridge, ptz, bao-tri-thiet-bi, hinh-anh-mau-sac, am-thanh-chuyen-dong, ten-kenh-osd, mang-ip-tinh, mcp-server, shinobi-nvr]
---
## Mục đích

Hỗ trợ quản trị toàn diện dòng Camera IP và Đầu ghi NVR của hãng **Tiandy
Technologies (`vendor: tiandy`)** — ví dụ camera `TC-C130N`, `TC-C131N`,
`TC-C14XN`, dòng camera đời 2025 và đầu ghi `TC-R3440` — bằng kiến trúc thuần
Go (`CGO_ENABLED=0`), không cần cài thêm SDK của hãng:

1. **Tầng HTTP trên cổng `80`** (đầu ghi `TC-R3440` đời cũ dùng cổng **`8081`**,
   công cụ tự chuyển sang khi cổng `80` không phản hồi):
   - Tự nhận diện chế độ xác thực: **HTTP Digest** (camera firmware
     `NVSS_V26.1` / `V26.2`) hoặc **SessionCheck → Logon** (camera đời 2025 và
     đầu ghi NVR) — bạn không cần chọn tay.
   - Mở khóa các tab chi tiết: mã hóa luồng chính/phụ, **Chỉnh màu**, **Tên kênh
     & OSD**, **Âm thanh**, Chuyển động, **Mạng**, **PTZ** (preset `1–256`),
     **Bảo trì** (khởi động lại, ổ cứng, **S.M.A.R.T.**, lịch ghi hình, ngày
     giờ/NTP, sao lưu và **khôi phục cấu hình an toàn giữ nguyên mạng**) và
     **quản lý kênh NVR** (kênh IP qua `InputProxy`, nguồn PoE).
2. **Tầng ONVIF + RTSP cổng `554`**:
   - Lấy đường dẫn luồng chuẩn từ ONVIF, chụp ảnh nhanh và xem trực tiếp.
   - Camera lẻ: `rtsp://<user>:<pass>@<host>:554/1/1?transmode=unicast&profile=vaom`
     (luồng phụ `/1/2`); đầu ghi: `/cam/realmonitor?channel=<N>&subtype=<0|1>`.

## Cách dùng

1. Mở **Camera → Danh sách**, bấm **Thêm camera**, chọn hãng **Tiandy**.
2. Nhập **Host / IP**, để trống **Cổng** (mặc định `80`) hoặc nhập `8081` cho
   đầu ghi `TC-R3440` đời cũ. Camera đã lưu trong kho với cổng cũ `554` vẫn được
   tự nhận, không cần sửa lại.
3. Nhập **Tài khoản** / **Mật khẩu** quản trị của thiết bị, bấm **Lưu**.
4. Bấm **Dò** để đọc thông số, rồi mở trang chi tiết camera để chỉnh từng tab.
5. Với đầu ghi, chọn kênh ở ô chọn kênh trên trang chi tiết; tab **Bảo trì** có
   thêm khung **Kênh NVR Trực tiếp & Quản lý** để xem trạng thái, thêm/sửa/xóa camera IP và bật/tắt
   nguồn PoE.
6. Để khôi phục cấu hình, vào tab **Bảo trì**, khung **Sao lưu & Khôi phục An
   toàn**, bấm **Khôi phục mặc định (Giữ nguyên IP/Mạng)** — địa chỉ IP, cổng
   và tài khoản quản trị được giữ nguyên nên thiết bị không bị mất kết nối.

## Lưu ý

> **Lưu ý:** **Khôi phục mặc định** đưa hình ảnh, OSD, lịch ghi hình… về mặc
> định nhà sản xuất. Hãy bấm **Sao lưu cấu hình (Backup)** trước để có bản lưu
> khi cần cấu hình lại.

- Preset PTZ trên Tiandy hỗ trợ dải **`1–256`** (rộng hơn mức `1–255` của các
  hãng khác).
- Định dạng ổ cứng xóa toàn bộ dữ liệu ghi hình, không thể hoàn tác.
- Trên Shinobi, âm thanh G.711 của Tiandy nên để `acodec = no` để giữ chế độ
  ghi không chuyển mã (`0% CPU`).

## Sự cố thường gặp

- Đầu ghi `TC-R3440` báo không kết nối được ở cổng `80` → nhập cổng `8081`
  trong Kho camera rồi bấm **Dò** lại.
- Báo sai tài khoản/mật khẩu dù đăng nhập web được → camera đời 2025 khóa tạm
  tài khoản sau nhiều lần sai; chờ vài phút rồi thử lại với đúng mật khẩu.
- Một mục báo **"Thiết bị không hỗ trợ"** → model đó không có tính năng tương
  ứng (ví dụ camera không có ổ cứng hoặc không có PTZ), không phải lỗi.
- Camera Tiandy bị nhận nhầm thành Seetong/Hikvision khi quét → sửa lại **Hãng**
  thành **Tiandy** trong [Kho camera](#help/kho-camera).
