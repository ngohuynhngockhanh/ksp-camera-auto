---
id: nhap-shinobi
title: "Nhập từ Shinobi"
section: import
order: 10
keywords: [nhập shinobi, shinobi, import, nhập camera, monitor, json, rtsp, mpeg4, mpeg4cif, chID, tvt, xiongmai, xmeye, 34567, seetong, topsee, 8091, tiandy, raysharp, uniview, uniarch, media video1, unicast, tp-link, vigi, tapo, stream1, stream2, onvif, g.711, acodec, cli, dòng lệnh, đầu ghi, chuyển hệ thống, nhập hàng loạt, kho camera]
ui: "#import"
covers: ["/api/import"]
related: [kho-camera, quet-lan, dong-lenh, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Nhập nhanh nhiều camera cùng lúc từ file cấu hình **monitor JSON của
Shinobi** (NVR mã nguồn mở), thay vì gõ tay từng cam. Công cụ tự bóc IP và
tài khoản/mật khẩu, tự đoán **Hãng** và cổng cấu hình từ đường dẫn RTSP:
`/Streaming/Channels` → Hikvision (`80`/`8000`), `/cam/realmonitor` →
Dahua/KBVision (`37777`), **`/chID=...&streamType=...`** → **TVT / Secuvision
(`80`)**, **`/user=..._channel=..._stream=...`** → **Xiongmai / XMEye
(`34567`)**, **`/mpeg4` / `/mpeg4cif`** (hoặc `username=...&password=<md5>`) →
**Seetong / Topsee (`8091`)**, **`/rtsp/streaming`** → **Raysharp (`80`)**,
**`/<ch>/<stream>?transmode=unicast&profile=vaom|vam`** → **Tiandy (`80`)**,
**`/media/video1|2`** (IPC) & **`/unicast/c<N>/s0|s1/live`** (NVR) → **Uniview
/ Uniarch (`80`)**, và **`/stream1` / `/stream2`** (hoặc `/ch<N>/stream1`) →
**TP-Link VIGI / Tapo (`443`)**.

## Cách dùng

1. Mở tab [Nhập từ Shinobi](#import).
2. Kiểm tra **Cổng Hik** (mặc định `80`) và **Cổng Dahua** (mặc định `37777`)
   — đây là cổng cấu hình sẽ gán cho camera vừa nhập, khác với cổng RTSP xem
   hình.
3. Nạp dữ liệu bằng một trong hai cách:
   - Bấm **Chọn file JSON** và chọn file export monitor của Shinobi, hoặc
   - Dán trực tiếp nội dung JSON vào ô **JSON Shinobi**.
4. Bấm **Nhập vào kho**. Thông báo hiện số camera đã nhập thành công, và số
   bị bỏ qua (thiếu host, không đọc được URL).
5. Vào tab [Kho camera](#cameras) để kiểm tra lại danh sách vừa nhập — nếu
   công cụ đoán sai Hãng hoặc tài khoản/mật khẩu chưa đúng, sửa lại thủ công
   ở đó.

Ngoài giao diện web, có thể nhập bằng **dòng lệnh** (hữu ích khi chạy trên
máy chủ không mở trình duyệt):

```bash
./kspcam --import-shinobi monitors.json \
  --import-hik-port 80 --import-dahua-port 37777
```

Lệnh này đọc file JSON, nạp thẳng vào file cấu hình camera rồi thoát (không
chạy web server). Xem thêm các cờ dòng lệnh khác ở bài
[Tham số dòng lệnh](#help/dong-lenh).

## Lưu ý

- Công cụ đoán **Hãng** dựa vào đường dẫn RTSP trong JSON:
  - `/mpeg4`, `/mpeg4cif` hoặc đường dẫn chứa `username=...&password=` được tự
    động nhận diện là **Seetong / Topsee** (`8091`).
  - `/rtsp/streaming` → **Raysharp** (`80`); `/1/1?transmode=unicast&profile=vaom`
    (hoặc `vam`) → **Tiandy** (`80`); `/media/video1|2` và `/unicast/cN/s0/live`
    → **Uniview / Uniarch** (`80`); `/stream1` / `/stream2` → **TP-Link VIGI /
    Tapo** (`443`).
  - Đầu ghi **Tiandy NVR** dùng đường dẫn `/cam/realmonitor` giống Dahua, và các
    camera **ONVIF Đa Hãng (OEM)** có đường dẫn tùy biến không khớp mẫu trên —
    hãy kiểm tra và đổi đúng cột **Hãng** / **Cổng** trong [Kho
    camera](#help/kho-camera) sau khi nhập.
- **Lưu ý khi đồng bộ ngược lên Shinobi**: với **Seetong**, **TVT**, **Tiandy**,
  **Raysharp** và **Uniview** dùng âm thanh **G.711 (PCMU/PCMA)**, nên giữ
  **`acodec = no`** để bảo đảm `0% CPU` transcode trên hộp ghi hình ARM (riêng
  Seetong tự dùng URL `/mpeg4` xác thực MD5 chữ thường).
- Tài khoản/mật khẩu lấy từ URL RTSP (`rtsp://user:pass@...`) hoặc từ trường
  `muser`/`mpass` trong JSON của Shinobi.
- Cổng Hik/Dahua/Seetong nhập ở đây là **cổng cấu hình** (ISAPI `80`, DVRIP
  `37777`, Seetong **`8091`**), không phải cổng RTSP `554` thường thấy trong URL.

## Sự cố thường gặp

- Thông báo "bỏ qua ... (thiếu host)" → monitor đó trong JSON không có IP/host
  hợp lệ (URL RTSP trống hoặc sai định dạng), Shinobi bỏ qua camera này.
- Nhập báo lỗi JSON không hợp lệ → JSON phải là một mảng monitor, hoặc object
  có khóa `monitors`/`data` chứa mảng đó; kiểm tra lại file export từ Shinobi.
- Nhập xong nhưng camera không **Dò** được → hãng hoặc cổng cấu hình bị đoán
  sai; sửa lại ở [Kho camera](#help/kho-camera) rồi bấm **Dò** lại.
