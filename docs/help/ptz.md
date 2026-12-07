---
id: ptz
title: "Điều khiển PTZ & Điểm đặt sẵn Preset (Dahua, Hikvision/EZVIZ, Raysharp, Xiongmai)"
section: dahua
order: 40
keywords: [PTZ, xoay, quay, quét, xoay camera, lên xuống, trái phải, zoom, phóng to, thu nhỏ, nét, lấy nét, focus, tốc độ xoay, điều khiển hướng, preset, điểm đặt sẵn, lưu vị trí, gọi preset, xóa preset, ezviz]
ui: "#cameras"
covers: ["/api/ptz"]
related: [hinh-anh-mau-sac, anh-chup, ten-kenh-osd]
---
## Mục đích

Điều khiển **PTZ** cho camera **Dahua/KBVision**, **Hikvision/EZVIZ** (qua cổng
`8000`/`8443`), **Raysharp** và **Xiongmai** có cơ cấu quay: **xoay 8 hướng**,
**zoom** (phóng to/thu nhỏ), chỉnh **nét** (focus) và quản lý **Điểm đặt sẵn
(PTZ Presets 1–32)**. Có khung **ảnh xem trước / Xem trực tiếp** ngay bên trái
để canh góc chính xác.

> **Lưu ý:** camera **Hikvision/EZVIZ** (như dòng EZVIZ H6c/TY1/TY2) điều khiển
> PTZ và Preset `1–32` trực tiếp qua cổng `8000`/`8443` (tự động chuyển từ cổng
> `80` nếu HTTP bị tắt). Camera cố định không có motor sẽ không di chuyển khi
> bấm nút.

## Cách dùng

1. Mở tab [Kho camera](#cameras), bấm vào camera cần điều khiển để mở trang chi
   tiết rồi chuyển sang tab **PTZ** (hoặc bấm nút **Bàn xoay PTZ** trên danh sách).
2. Bật **Xem trực tiếp** ở khung bên trái để thấy góc quay theo thời gian thực.
3. Dùng **bàn phím 8 hướng** (hoặc phím mũi tên / `W A S D`): **giữ** nút hướng
   để camera quay, **thả tay** ra là dừng.
4. Kéo thanh **Tốc độ** để chỉnh nhanh/chậm (`1–7` trên Hikvision/EZVIZ, `1–8`
   trên Dahua).
5. **Zoom & Nét**: bấm **Zoom + (gần)**, **Zoom − (xa)**, **Nét xa** hoặc
   **Nét gần** (trên các model có ống kính motor).
6. **Điểm đặt sẵn (PTZ Presets 1–32)**:
   - Xoay camera tới đúng góc mong muốn.
   - Chọn nhanh một ô từ **1–8** hoặc nhập số từ **1–32** vào ô chọn preset.
   - Bấm **Lưu vị trí** để ghi góc hiện tại vào số preset đó.
   - Khi cần quay lại góc đã lưu, chọn số preset rồi bấm **Gọi** — khung ảnh
     xem trước sẽ tự động tải lại sau khi camera xoay tới vị trí.
   - Bấm **Xóa** để xóa một preset không còn dùng.

## Lưu ý

- Trên **Hikvision/EZVIZ**, tốc độ PTZ hỗ trợ từ `1` đến `7` và hỗ trợ tối đa
  `32` điểm đặt sẵn (Presets `1–32`); công cụ tự giới hạn thanh trượt tốc độ
  đúng dải `1–7` cho thiết bị Hikvision/EZVIZ.
- Trên **Dahua/KBVision**, lệnh PTZ chạy qua **kết nối cấu hình DVRIP** đang
  dùng và tự chuyển sang HTTP CGI khi cần.
- Nút giữ-để-quay dùng cơ chế **giữ thì chạy, thả thì dừng**. Nếu lỡ nhả chuột
  ra ngoài vùng nút mà camera vẫn quay, bấm lại rồi thả đúng trên nút để gửi
  lệnh dừng; chuyển tab hoặc đóng trang cũng tự gửi lệnh dừng.
- Đặt **tốc độ thấp** (`1–3`) khi cần canh góc chính xác trước khi bấm **Lưu vị trí**.

## Sự cố thường gặp

- **Bấm nút mà camera không quay** → camera là loại cố định (không có PTZ),
  hoặc cổng cấu hình chưa thông.
- **Không thấy tab PTZ** → camera thuộc hãng chưa hỗ trợ PTZ qua API (ví dụ
  Tiandy/TVT), hoặc khai báo sai hãng trong [Kho camera](#cameras). Với
  Hikvision/EZVIZ, đảm bảo mở cổng `8000` (hoặc `8443`).
- **Gọi Preset nhưng camera không quay** → số preset đó chưa từng được bấm
  **Lưu vị trí** trên camera, hoặc vượt quá số preset tối đa của model.
- **Quay được nhưng không dừng** → thả tay đúng trên nút để gửi lệnh dừng, hoặc
  rời khỏi tab (công cụ tự động gửi lệnh dừng).
