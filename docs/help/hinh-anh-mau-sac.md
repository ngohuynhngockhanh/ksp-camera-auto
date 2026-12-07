---
id: hinh-anh-mau-sac
title: "Chỉnh màu hình ảnh (Dahua, Hikvision/EZVIZ, Seetong, Raysharp)"
section: dahua
order: 10
keywords: [chỉnh màu, màu, độ sáng, sáng, tối, độ tương phản, bão hòa, sắc độ, độ sắc nét, ngược sáng, chống chói, WDR, BLC, HLC, SmartIR, cân bằng trắng, ngày đêm, xoay ảnh, lật ảnh, lật 180, gắn trần, preset, bida chống chói, phơi sáng, chống nhấp nháy, giảm nhiễu, LDC, chống lóa hồng ngoại, ezviz, hikvision, seetong, topsee, 8091]
ui: "#cameras"
covers: ["/api/picture"]
related: [anh-chup, ten-kenh-osd, ptz, am-thanh-chuyen-dong]
---
## Mục đích

Chỉnh **màu và hình ảnh** cho từng kênh camera: độ sáng, tương phản, bão hòa,
độ sắc nét, sắc độ, cân bằng trắng, chế độ ngày/đêm, lật ảnh 180° gắn trần và
các mức **chống ngược sáng / giảm nhiễu** (WDR, BLC, HLC, SmartIR, 3D DNR).
Khung xem bên trái tự làm mới ảnh ngay sau khi lưu để bạn kiểm tra trực tiếp.

> **Lưu ý:** hỗ trợ đầy đủ **Dahua/KBVision**, **Hikvision/EZVIZ** (trực tiếp
> qua cổng `8000`/`8443` với thang màu chuẩn `0–100` cùng đầy đủ tùy chọn ISP,
> và qua HTTP ISAPI cổng `80` trên camera Hikvision chuẩn), **Seetong / Topsee**
> (trực tiếp qua TCP **`8091`** — tự động quy đổi thang màu `0–255` của thiết bị
> sang `0–100` trên giao diện) và **Raysharp**.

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
- Trên **Seetong / Topsee** (TCP `8091`), công cụ hỗ trợ **Độ sáng**, **Tương
  phản**, **Bão hòa**, **Độ sắc nét**, **Lật dọc (Flip) / Gương ngang (Mirror)**,
  **Xoay ảnh (`0°/90°/180°/270°`)**, **Ngày/Đêm**, **BLC**, **Cân bằng trắng**,
  **Chống nhấp nháy (`50Hz/60Hz`)**, **Giảm nhiễu (TNF/SNF)**, **LDC** và
  **Chống lóa hồng ngoại**. Riêng dòng `TR38Y22` (Novatek) được bảo toàn nguyên
  vẹn cấu hình ISP mở rộng (`LightConfig` / `AdvacedMediaConfig`) khi lưu, còn
  `TR38Y51` (HiSilicon) hiển thị gọn các mục `<Capture>` mà thiết bị hỗ trợ.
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
- Báo lỗi tải hoặc lưu → kiểm tra cổng cấu hình (Dahua `37777`, Hikvision/EZVIZ
  `8000`/`8443`, **Seetong / Topsee `8091`**) và quyền tài khoản admin; thử
  [Đọc cấu hình (Dò)](#help/doc-cau-hinh) trước.
