---
id: ptz
title: "Điều khiển PTZ, Preset 1–300 & Tính năng Imou (SmartTrack, LensMask)"
section: dahua
order: 40
keywords: [PTZ, xoay, quay, quét, xoay camera, lên xuống, trái phải, zoom, phóng to, thu nhỏ, nét, lấy nét, focus, tốc độ xoay, điều khiển hướng, preset, điểm đặt sẵn, preset 300, lưu vị trí, gọi preset, xóa preset, ezviz, dahua, kbvision, imou, seetong, topsee, 8091, smarttrack, theo dõi thông minh, lensmask, che ống kính, chế độ riêng tư]
ui: "#cameras"
covers: ["/api/ptz", "/api/ptz/presets", "/api/ptz/imou-extras"]
related: [hinh-anh-mau-sac, anh-chup, ten-kenh-osd]
---
## Mục đích

Điều khiển **PTZ** cho camera **Dahua / KBVision / Imou** (cổng DVRIP
`37777`/`8888`), **Hikvision / EZVIZ** (cổng `8000`/`8443`), **Seetong /
Topsee** (cổng TCP `8091`), **Raysharp** và **Xiongmai** có cơ cấu quay: **xoay
8 hướng**, **zoom** (phóng to/thu nhỏ), chỉnh **nét** (focus), quản lý **Điểm
đặt sẵn (PTZ Presets `1–300` trên Dahua/KBVision/Imou, `1–32` trên
Hikvision/EZVIZ, và lệnh gọi/lưu/xóa preset `1–255` trên mẫu PTZ Seetong)**,
cùng hai tính năng riêng cho camera xoay **Imou** là **Theo dõi thông minh
(SmartTrack)** và **Che ống kính riêng tư (LensMask)**. Có khung **ảnh xem trước
/ Xem trực tiếp** ngay bên trái để canh góc chính xác.

> **Lưu ý:** camera **Dahua / KBVision / Imou** điều khiển PTZ, Preset `1–300`
> và tính năng Imou trực tiếp qua phiên cấu hình DVRIP (`37777`/`8888`) không
> cần mở HTTP cổng `80`. Camera **Hikvision / EZVIZ** (như H6c/TY1/TY2) chạy qua
> cổng `8000`/`8443`. Camera **Seetong / Topsee** gửi lệnh PTZ qua TCP **`8091`**
> (tốc độ `1–8`; các bảng danh sách preset và thẻ Imou không áp dụng sẽ tự ẩn).
> Camera cố định không có motor sẽ không di chuyển khi bấm nút.

## Cách dùng

### Xoay 8 hướng, Zoom, Nét và Điểm đặt sẵn (Presets)

1. Mở tab [Kho camera](#cameras), bấm vào camera cần điều khiển để mở trang chi
   tiết rồi chuyển sang tab **PTZ** (hoặc bấm nút **Bàn xoay PTZ** trên danh sách).
2. Bật **Xem trực tiếp** ở khung bên trái để thấy góc quay theo thời gian thực.
3. Dùng **bàn phím 8 hướng** (hoặc phím mũi tên / `W A S D`): **giữ** nút hướng
   để camera quay, **thả tay** ra là dừng.
4. Kéo thanh **Tốc độ** để chỉnh nhanh/chậm (`1–8` trên Dahua/KBVision/Imou,
   `1–7` trên Hikvision/EZVIZ).
5. **Zoom & Nét**: bấm **Zoom + (gần)**, **Zoom − (xa)**, **Nét xa** hoặc
   **Nét gần** (trên các model có ống kính motor).
6. **Điểm đặt sẵn (PTZ Presets)**:
   - Công cụ tự động tải danh sách các preset đang lưu trên thiết bị (hỗ trợ cả
     camera PTZ Dahua, đầu ghi NVR và bảng `LeCollectionPoint` trên camera Imou).
   - Xoay camera tới đúng góc mong muốn.
   - Chọn nhanh một ô từ **1–8** hoặc nhập số preset hợp lệ (**`1–300`** cho
     Dahua/KBVision/Imou, **`1–32`** cho Hikvision/EZVIZ).
   - Bấm **Lưu vị trí** để ghi góc hiện tại vào số preset đó.
   - Khi cần quay lại góc đã lưu, chọn số preset rồi bấm **Gọi** — khung ảnh
     xem trước sẽ tự động tải lại sau khi camera xoay tới vị trí.
   - Bấm **Xóa** để xóa một preset không còn dùng.

### Bật/tắt Theo dõi thông minh (SmartTrack) & Che ống kính (LensMask) trên Imou

1. Trong tab **PTZ** của camera xoay **Imou** (ví dụ `IPC-A22EP-D`, `IPC-A32EP-L`),
   cuộn xuống thẻ **Tính năng mở rộng Imou (Imou PTZ Extras)**.
2. Bật hoặc tắt **Theo dõi thông minh (SmartTrack)** để camera tự động xoay bám
   theo người di chuyển trong khung hình.
3. Trên các mẫu hỗ trợ màn trập vật lý (ví dụ `IPC-A32EP-L`), bật hoặc tắt
   **Che ống kính riêng tư (LensMask)** để quay cụp ống kính vào trong thân máy
   khi cần tạm dừng ghi hình riêng tư.
4. Thay đổi được lưu ngay xuống camera và cập nhật trạng thái thực tế.

## Lưu ý

- **Dải tốc độ và số Preset theo hãng**:
  - **Dahua / KBVision / Imou**: tốc độ `1–8`, hỗ trợ tối đa **`300` điểm đặt
    sẵn (`1–300`)**.
  - **Hikvision / EZVIZ**: tốc độ `1–7`, hỗ trợ tối đa **`32` điểm đặt sẵn
    (`1–32`)**.
  - **Seetong / Topsee (TCP `8091`)**: tốc độ `1–8` cho 8 hướng quay và
    `Zoom +`/`Zoom −`, hỗ trợ lệnh preset `1–255` trên các model có motor PTZ
    (các mẫu cố định như `TR38Y22`/`TR38Y51` không có motor sẽ bỏ qua lệnh xoay).
- Thẻ **Imou PTZ Extras** chỉ hiển thị các công tắc mà mẫu camera thực tế có hỗ
  trợ (ví dụ `IPC-A22EP-D` chỉ có **SmartTrack**, không có **LensMask**; camera
  Dahua chuẩn không có 2 công tắc này sẽ tự ẩn thẻ gọn gàng).
- Nút giữ-để-quay dùng cơ chế **giữ thì chạy, thả thì dừng**. Nếu lỡ nhả chuột
  ra ngoài vùng nút mà camera vẫn quay, bấm lại rồi thả đúng trên nút để gửi
  lệnh dừng; chuyển tab hoặc đóng trang cũng tự gửi lệnh dừng.
- Đặt **tốc độ thấp** (`1–3`) khi cần canh góc chính xác trước khi bấm **Lưu vị trí**.

> **Lưu ý:** khi bật **Che ống kính riêng tư (LensMask)** trên camera Imou, ống
> kính sẽ quay úp vào thân máy và khung hình xem trực tiếp/ghi hình sẽ tối đen
> cho đến khi bạn gạt tắt lại.

## Sự cố thường gặp

- **Bấm nút mà camera không quay** → camera là loại cố định (không có PTZ), đang
  bật **Che ống kính riêng tư (LensMask)**, hoặc cổng cấu hình chưa thông.
- **Không thấy tab PTZ** → camera thuộc hãng chưa hỗ trợ PTZ qua API (ví dụ
  Tiandy/TVT), hoặc khai báo sai hãng trong [Kho camera](#cameras). Với
  Hikvision/EZVIZ đảm bảo mở cổng `8000` (hoặc `8443`); với Dahua/KBVision/Imou
  đảm bảo mở cổng `37777` (hoặc `8888`); với **Seetong / Topsee** đảm bảo mở
  cổng **`8091`**.
- **Gọi Preset nhưng camera không quay** → số preset đó chưa từng được bấm
  **Lưu vị trí** trên camera, hoặc vượt quá số preset tối đa của model.
- **Không thấy công tắc Che ống kính (LensMask) trên camera Imou** → mẫu camera
  đó (như dòng `IPC-A22EP-D`) không hỗ trợ chế độ cụp ống kính trên firmware.
- **Quay được nhưng không dừng** → thả tay đúng trên nút để gửi lệnh dừng, hoặc
  rời khỏi tab (công cụ tự động gửi lệnh dừng).
