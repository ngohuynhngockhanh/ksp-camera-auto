---
id: hinh-anh-mau-sac
title: "Chỉnh màu hình ảnh (Đa hãng — Dahua, Hikvision, TVT, Xiongmai, Tiandy, Raysharp, Uniview, TP-Link, ONVIF)"
section: dahua
order: 10
keywords: [chỉnh màu, màu, độ sáng, sáng, tối, độ tương phản, bão hòa, sắc độ, độ sắc nét, ngược sáng, chống chói, WDR, BLC, HLC, SmartIR, cân bằng trắng, ngày đêm, xoay ảnh, lật ảnh, lật 180, gắn trần, preset, bida chống chói, phơi sáng, chống nhấp nháy, giảm nhiễu, LDC, chống lóa hồng ngoại, chống sương mù, Defog, ClearFog, WhiteLight, ezviz, hikvision, tvt, secuvision, nvms, onvif imaging, xiongmai, xmeye, icsee, VideoColor, Camera.Param, 34567, seetong, topsee, 8091, tiandy, raysharp, uniview, uniarch, lapi, tp-link, vigi, tapo, onvif]
ui: "#cameras"
covers: ["/api/picture"]
related: [anh-chup, ten-kenh-osd, ptz, am-thanh-chuyen-dong, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Chỉnh **màu và hình ảnh** cho từng kênh camera: độ sáng, tương phản, bão hòa,
độ sắc nét, sắc độ, cân bằng trắng, chế độ ngày/đêm, lật ảnh 180° gắn trần và
các mức **chống ngược sáng / giảm nhiễu** (WDR, BLC, HLC, SmartIR, 3D DNR).
Khung xem bên trái tự làm mới ảnh ngay sau khi lưu để bạn kiểm tra trực tiếp.

> **Lưu ý:** hỗ trợ đầy đủ **Dahua/KBVision**, **Hikvision/EZVIZ** (trực tiếp
> qua cổng `8000`/`8443` với thang màu chuẩn `0–100` cùng đầy đủ tùy chọn ISP,
> và qua HTTP ISAPI cổng `80` trên camera Hikvision chuẩn), **TVT / Secuvision**
> (cổng `80` — đầy đủ ISP qua **NVMS-9000 XML** cho tài khoản Web Admin và tự
> động chuyển mạch **ONVIF Imaging** cho tài khoản ONVIF/RTSP), **Xiongmai /
> XMEye** (cổng `34567`/`80` — bộ thanh màu `VideoColor` trên cả đầu ghi NVR lẫn
> camera IP, cộng thêm tham số ISP `Camera.Param` / `ParamEx` trên camera IP độc
> lập), **Seetong / Topsee** (trực tiếp qua TCP **`8091`** — tự động quy đổi
> thang màu `0–255` của thiết bị sang `0–100` trên giao diện), **Tiandy** (cổng
> `80`/`8081`), **Raysharp / Advantech** (cổng `80`), **Uniview / Uniarch**
> (LAPI cổng `80`), **TP-Link VIGI / Tapo** (HTTPS `443` / ONVIF `2020`) và
> **ONVIF Đa Hãng** (cổng `80`, ONVIF Imaging).

## Cách dùng

1. Mở tab [Kho camera](#cameras), bấm vào camera cần chỉnh để mở trang chi tiết
   (hoặc bấm **Xem hình** → **Cấu hình chi tiết**).
2. Chuyển sang tab **Chỉnh màu**.
3. Chọn chế độ chỉnh:
   - **Cơ bản** — hiển thị các nút **Preset nhanh** (trên Hikvision/EZVIZ gồm:
     **Tiêu chuẩn**, **Mềm mại**, **Sống động**, **Bida chống chói** và
     **Đặt mặc định**), thanh trượt màu (**Độ sáng**, **Tương phản**,
     **Bão hòa**, **Độ sắc nét**, **Tông màu**), công tắc **Lật 180° (Gắn trần)**
     hoặc **Lật dọc (Flip) / Gương ngang (Mirror)**, **Chế độ ngày/đêm**
     (Luôn màu / Tự động / Đen trắng), **Chống ngược sáng (WDR/BLC/HLC/SmartIR)**,
     **Cân bằng trắng**, **Chống nhấp nháy (50Hz/60Hz)** và **Giảm nhiễu (3D DNR)**.
   - **Đầy đủ** — đọc/ghi trực tiếp toàn bộ thông số hình ảnh gốc mà camera
     trả về (gồm cả hồ sơ **Ban đêm** và **Ban ngày phụ** trên Dahua).
4. Kéo thanh trượt hoặc bấm chọn một preset phù hợp.
5. Bấm **Lưu chỉnh màu**. Công cụ ghi xuống camera, đọc lại giá trị thực tế và
   tự động chụp mới ảnh xem trước bên trái.

## Lưu ý

- Trên **Hikvision/EZVIZ**, preset **Đặt mặc định** chỉ đưa màu sắc, WDR,
  giảm nhiễu và ngày/đêm về mặc định — **giữ nguyên hướng Lật 180° / Gắn trần**
  để hình không bị lộn ngược.
- Preset **Bida chống chói** giảm độ sáng về mức cân bằng (`25`), bật **WDR (50)**
  và **HLC** giúp hình bàn bida dưới đèn trần công suất cao không bị lóa trắng.
- Các thanh chống ngược sáng (WDR/BLC/HLC/SmartIR) chỉ hiển thị hoặc có tác
  dụng khi **phần cứng model camera thực sự hỗ trợ** (ví dụ dòng EZVIZ H6c hỗ
  trợ WDR, trong khi một số dòng 2MP không có WDR phần cứng).
- Trên **TVT / Secuvision (cổng `80`)**:
  - Với tài khoản **Web Admin (`NVMS-9000 XML`)**: hỗ trợ đầy đủ thanh màu
    (**Độ sáng**, **Tương phản**, **Bão hòa**, **Tông màu**), **Độ sắc nét**,
    **Giảm nhiễu**, **Lật dọc (Flip) / Gương ngang (Mirror) / Xoay ảnh**,
    **WDR**, **BLC / HLC**, **IR-Cut**, **SmartIR**, **Đèn ánh sáng trắng
    (WhiteLight)**, **Cân bằng trắng**, **Chống nhấp nháy**, **Chống sương mù
    (Defog)**, **Màn trập (Shutter)** và **Độ lợi (Gain)**.
  - Với tài khoản chỉ có quyền **ONVIF/RTSP**: công cụ tự động dùng **ONVIF
    Imaging** để chỉnh **Độ sáng**, **Tương phản**, **Bão hòa**, **Độ sắc nét**,
    **Cân bằng trắng**, **BLC**, **WDR** và **IR-Cut** mà không bị lỗi (chỉ lưu
    ý trên một số đầu ghi TVT, kênh cuối cùng không được ONVIF Imaging mở nên
    cần tài khoản Web Admin để chỉnh ISP cho kênh cuối).
- Trên **Xiongmai / XMEye (cổng `34567` / `80`)**:
  - Luôn hỗ trợ bộ thanh màu chuẩn **`VideoColor`** (`0–100`: **Độ sáng**,
    **Tương phản**, **Bão hòa**, **Tông màu/Hue**, **Độ sắc nét/Sharpness**,
    **Gain**, **Cân bằng trắng**) trên cả **Đầu ghi NVR/HVR** lẫn **Camera IP**.
  - Trên **Camera IP độc lập (IPC)** hỗ trợ bảng **`Camera.Param` /
    `Camera.ParamEx`**, giao diện tự động mở thêm các tùy chọn ISP: **Lật dọc
    (Flip) / Gương ngang (Mirror)**, **Chế độ ngày/đêm**, **Cân bằng trắng**,
    **BLC / HLC**, **Chống nhấp nháy**, **IR-Cut**, **WDR**, **Chế độ hành lang
    (Corridor)**, **SmartIR**, **Đèn ánh sáng trắng (`WhiteLight`)** và **Chống
    sương mù (`ClearFog`)**. Trên đầu ghi NVR thuần không mở bảng ISP riêng của
    camera, các mục không áp dụng tự ẩn gọn gàng và vẫn lưu thanh màu bình
    thường.
- Trên **Seetong / Topsee** (TCP `8091`), công cụ hỗ trợ **Độ sáng**, **Tương
  phản**, **Bão hòa**, **Độ sắc nét**, **Lật dọc (Flip) / Gương ngang (Mirror)**,
  **Xoay ảnh (`0°/90°/180°/270°`)**, **Ngày/Đêm**, **BLC**, **Cân bằng trắng**,
  **Chống nhấp nháy (`50Hz/60Hz`)**, **Giảm nhiễu (TNF/SNF)**, **LDC** và
  **Chống lóa hồng ngoại**. Riêng dòng `TR38Y22` (Novatek) được bảo toàn nguyên
  vẹn cấu hình ISP mở rộng (`LightConfig` / `AdvacedMediaConfig`) khi lưu, còn
  `TR38Y51` (HiSilicon) hiển thị gọn các mục `<Capture>` mà thiết bị hỗ trợ.
- Trên **Tiandy (`80`/`8081`)** và **Raysharp (`80`)**: hỗ trợ đầy đủ thanh màu
  và các tùy chọn ISP (ngày/đêm, WDR/BLC, lật/xoay ảnh, cân bằng trắng) theo khả
  năng từng model; mục không có trên camera IP nhỏ tự ẩn hoặc hiển thị thông báo
  **"Thiết bị không hỗ trợ"** thay vì báo lỗi.
- Trên **Uniview / Uniarch (LAPI `80`)**: tách thành 6 nhóm ISP độc lập (ảnh,
  phơi sáng, cân bằng trắng, IR-Cut, xoay ảnh, WDR); nếu một nhóm trả `404` trên
  model nhỏ thì các nhóm còn lại vẫn chỉnh bình thường.
- Trên **TP-Link VIGI / Tapo (`443`/`2020`)** và **ONVIF Đa Hãng (`80`)**: tự
  động quy đổi thang màu gốc của thiết bị về `0–100`; các mục không có trong
  ONVIF Imaging bị khóa gọn thay vì báo lỗi khi lưu.
- Công cụ chỉ gửi những trường **bạn thực sự thay đổi** và giữ nguyên toàn bộ
  tham số còn lại trên thiết bị.

## Sự cố thường gặp

- Không thấy tab **Chỉnh màu** → kiểm tra lại cột **Hãng** ở [Kho camera](#cameras).
  Với Hikvision/EZVIZ, đảm bảo kết nối qua cổng `8000`/`8443` (hoặc cổng `80`
  ISAPI trên camera Hikvision chuẩn).
- Đã lưu nhưng ảnh **không đổi** → bấm **Tải lại ảnh** ở khung xem bên trái;
  một số model cần 1–2 giây để bộ xử lý ảnh (ISP) áp thông số mới.
- Kéo WDR/BLC mà cảnh vẫn chói đèn trần → thử chọn preset **Bida chống chói**
  hoặc giảm nhẹ **Độ sáng (Brightness)** xuống `20–30` kèm bật **HLC**.
- Thấy thông báo **Không đủ quyền quản trị** trên **TVT** hoặc **Xiongmai** →
  tài khoản đang khai báo trong [Kho camera](#cameras) là tài khoản giới hạn
  quyền; đổi sang tài khoản quản trị (`admin`) nếu cần chỉnh đầy đủ ISP.
- Báo lỗi tải hoặc lưu → kiểm tra cổng cấu hình (Dahua `37777`, Hikvision/EZVIZ
  `8000`/`8443`, **TVT / Raysharp / Uniview / ONVIF `80`**, **Tiandy
  `80`/`8081`**, **Xiongmai `34567`/`80`**, **Seetong `8091`**, **TP-Link
  `443`/`2020`**) và quyền tài khoản admin; thử [Đọc cấu hình
  (Dò)](#help/doc-cau-hinh) trước.
