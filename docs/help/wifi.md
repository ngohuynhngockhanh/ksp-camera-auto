---
id: wifi
title: "Cấu hình Wi-Fi (Dahua, Hikvision/EZVIZ, Xiongmai, Uniview & TP-Link)"
section: dahua
order: 30
keywords: [wifi, wi-fi, wf, sóng, mạng không dây, SSID, tên wifi, mật khẩu wifi, pass wifi, quét wifi, dò wifi, kết nối wifi, camera không dây, hikvision, ezviz, xiongmai, xmeye, icsee, NetWork.Wifi, uniview, uniarch, lapi, tp-link, tplink, vigi, tapo, 443]
ui: "#cameras"
covers: ["/api/wifi", "/api/wifi-scan"]
related: [mang-ip-tinh, kho-camera, loi-thuong-gap, uniview, tplink-vigi-tapo]
---
## Mục đích

Đọc và đổi cấu hình **Wi-Fi** cho camera có ăng-ten không dây (**Dahua/KBVision**,
**Hikvision/EZVIZ** qua cổng `8000`/`8443`, **Xiongmai / XMEye / iCSee** qua
cổng `34567`/`80`, **Uniview / Uniarch** qua LAPI cổng `80` và **TP-Link Tapo /
VIGI Wi-Fi** qua HTTPS cổng `443`): xem **trạng thái kết nối**, **SSID** hiện
tại, **quét** các mạng Wi-Fi xung quanh kèm cường độ sóng (khi thiết bị hỗ trợ),
rồi đặt **SSID + mật khẩu** mới cho camera.

> **Lưu ý:** tính năng Wi-Fi hỗ trợ **Dahua/KBVision** (DVRIP),
> **Hikvision/EZVIZ** (giao thức cổng `8000`/`8443`, ví dụ EZVIZ H6c/C6N —
> không cần mở HTTP cổng `80`), **Xiongmai / XMEye / iCSee** (bảng
> `NetWork.Wifi`), **Uniview / Uniarch** (LAPI cổng `80`, kèm quét danh sách
> sóng Wi-Fi trên model có Wi-Fi) và **TP-Link Tapo / VIGI** (HTTPS cổng `443`,
> hỗ trợ quét và tắt Wi-Fi khi đã cắm LAN; nếu đang dùng dự phòng ONVIF `:2020`
> thì không chỉnh được Wi-Fi). Mật khẩu Wi-Fi luôn là trường ghi-một-chiều,
> không đọc ngược ra giao diện. Đầu ghi NVR có dây (**TVT**, **Xiongmai NVR**,
> **Dahua NVR**, **Tiandy**, **Raysharp**, **VIGI NVR**), camera không có
> Wi-Fi hoặc **ONVIF Đa Hãng** sẽ tự ẩn khung sửa Wi-Fi và vẫn giữ phần đổi IP
> tĩnh bình thường.

## Cách dùng

1. Mở tab [Kho camera](#cameras), mở trang chi tiết của camera rồi chọn tab
   **Mạng**. Mục **Wi-Fi** nằm ngay bên dưới phần cấu hình IP.
2. Xem **trạng thái kết nối**, chế độ bảo mật và **SSID** camera đang dùng.
3. Bấm **Quét Wi-Fi** để dò các mạng xung quanh. Mỗi mạng hiện dạng nút bấm
   kèm **cột sóng & % chất lượng**; bấm vào một mạng để tự điền SSID.
4. Nhập **Mật khẩu Wi-Fi** (để trống = giữ nguyên mật khẩu cũ; mật khẩu
   WPA/WPA2-PSK cần từ 8 đến 63 ký tự).
5. Tick ô xác nhận **"Tôi hiểu đổi Wi-Fi sai có thể khiến camera mất kết nối."**
   — chỉ khi tick thì nút lưu mới bật.
6. Bấm **Lưu Wi-Fi** và xác nhận ở hộp thoại hiện lên.
7. Tùy chọn (trên **Hikvision/EZVIZ** và **TP-Link Tapo** khi đã cắm dây mạng
   LAN): bấm **Tắt Wi-Fi** và xác nhận để tắt hoàn toàn bộ thu phát Wi-Fi khi
   không sử dụng.

## Lưu ý

> **Lưu ý:** đổi Wi-Fi sai (sai mật khẩu, chọn nhầm mạng) hoặc bấm **Tắt Wi-Fi**
> trên camera đang chỉ kết nối bằng Wi-Fi sẽ khiến camera **rớt mạng và biến
> mất**. Chỉ bấm **Tắt Wi-Fi** khi camera đã cắm dây mạng LAN ổn định. Khi rớt,
> thường phải cắm dây LAN hoặc reset camera để cấu hình lại.

- Trên **Hikvision/EZVIZ cổng `8000`/`8443`**, cả đọc/ghi Wi-Fi lẫn nút **Quét
  Wi-Fi** đều chạy trực tiếp qua cổng `8000`/`8443` (có mã hoá AES-128 khi
  thiết bị yêu cầu), mật khẩu cũ không bao giờ bị hiển thị ngược lại ra giao
  diện.
- Trên **Dahua/KBVision**, quét Wi-Fi ưu tiên chạy qua kết nối DVRIP và tự lùi
  về cổng HTTP (80) nếu firmware cũ không hỗ trợ RPC quét.
- Sau khi đổi Wi-Fi, camera **chuyển sang mạng mới** và **địa chỉ IP có thể
  đổi**. Bạn cần dò lại IP mới rồi cập nhật host trong [Kho camera](#cameras)
  (xem thêm [Đổi IP tĩnh / DHCP](#help/mang-ip-tinh)).
- Nếu camera không có ăng-ten Wi-Fi hoặc đang dùng Hikvision thuần HTTP cổng
  `80`, mục Wi-Fi sẽ hiện ghi chú thông báo không có/không đọc được Wi-Fi.

## Sự cố thường gặp

- **Quét Wi-Fi báo lỗi** → với Dahua đời cũ, cổng HTTP (80) có thể đang đóng
  (hãy gõ tay **SSID**). Với Hikvision/EZVIZ, đảm bảo kết nối qua cổng `8000`
  (hoặc `8443`) và camera thực sự có module Wi-Fi.
- **Không thấy khung sửa Wi-Fi** → camera là bản có dây (không có Wi-Fi), hoặc
  camera Hikvision đang kết nối qua HTTP cổng `80` (đổi sang cổng `8000` nếu là
  camera Wi-Fi Hikvision/EZVIZ).
- **Lưu Wi-Fi xong mất camera** → cắm dây LAN vào camera để lấy lại kết nối,
  hoặc [Quét LAN](#help/quet-lan) tìm IP mới; nếu vẫn mất thì reset camera.
- **Quét thấy mạng nhưng nối không được** → kiểm tra lại mật khẩu (8–63 ký tự
  cho WPA/WPA2-PSK), và bảo đảm router phát băng tần camera hỗ trợ (nhiều
  camera chỉ nhận **2.4GHz**).
