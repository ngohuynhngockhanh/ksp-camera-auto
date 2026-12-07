---
id: ptz
title: "Điều khiển PTZ, Preset & Theo dõi thông minh (SmartTrack / LensMask)"
section: dahua
order: 40
keywords: [PTZ, xoay, quay, quét, xoay camera, lên xuống, trái phải, zoom, phóng to, thu nhỏ, nét, lấy nét, focus, tốc độ xoay, điều khiển hướng, preset, điểm đặt sẵn, preset 300, preset 256, preset 255, lưu vị trí, gọi preset, xóa preset, ezviz, dahua, kbvision, imou, tvt, secuvision, tvt smarttrack, onvif ptz, xiongmai, xmeye, icsee, OPPTZControl, 34567, seetong, topsee, 8091, tiandy, raysharp, AutoHumanTrace, uniview, uniarch, auto-tracking, tp-link, vigi, tapo, lens_mask, target_track, smarttrack, theo dõi thông minh, tự động bám theo, lensmask, che ống kính, chế độ riêng tư]
ui: "#cameras"
covers: ["/api/ptz", "/api/ptz/presets", "/api/ptz/imou-extras"]
related: [hinh-anh-mau-sac, anh-chup, ten-kenh-osd, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Điều khiển **PTZ** cho camera và đầu ghi **Dahua / KBVision / Imou** (cổng
DVRIP `37777`/`8888`), **Hikvision / EZVIZ** (cổng `8000`/`8443`), **TVT /
Secuvision** (cổng `80` — NVMS-9000 XML và dự phòng **ONVIF PTZ**), **Xiongmai
/ XMEye** (cổng `34567`/`80` qua `OPPTZControl`), **Seetong / Topsee** (cổng
TCP `8091`), **Tiandy** (cổng `80`/`8081`), **Raysharp / Advantech** (cổng
`80`), **Uniview / Uniarch** (cổng `80`), **TP-Link VIGI / Tapo** (HTTPS
`443` / ONVIF `2020`) và **ONVIF Đa Hãng** (cổng `80`) có cơ cấu quay: **xoay 8
hướng**, **zoom** (phóng to/thu nhỏ), chỉnh **nét** (focus), quản lý **Điểm đặt
sẵn (PTZ Presets: `1–300` trên Dahua/KBVision/Imou, `1–256` trên Tiandy,
`1–255` trên TVT, Xiongmai, Seetong, Raysharp, Uniview, TP-Link và ONVIF Đa
Hãng, `1–32` trên Hikvision/EZVIZ)**, cùng tính năng **Theo dõi thông minh**
(Imou SmartTrack, TVT SmartTrack, Raysharp AutoHumanTrace, Uniview
Auto-Tracking, Tapo **Tự động bám theo / `target_track`**) và **Che ống kính
riêng tư** (Imou LensMask, Tapo **Chế độ riêng tư / `lens_mask`**, Raysharp).
Có khung **ảnh xem trước / Xem trực tiếp** ngay bên trái để canh góc chính xác.

> **Lưu ý:** camera **Dahua / KBVision / Imou** điều khiển PTZ, Preset `1–300`
> và tính năng Imou trực tiếp qua phiên cấu hình DVRIP (`37777`/`8888`) không
> cần mở HTTP cổng `80`. Camera **Hikvision / EZVIZ** (như H6c/TY1/TY2) chạy qua
> cổng `8000`/`8443`. Đầu ghi/camera **TVT / Secuvision** chạy qua cổng `80`
> trên cả tài khoản Web Admin (hỗ trợ đầy đủ Preset `1–255` và **TVT
> SmartTrack**) lẫn tài khoản ONVIF/RTSP (tự động chuyển mạch **ONVIF PTZ**).
> Thiết bị **Xiongmai / XMEye** điều khiển PTZ và Preset `1–255` qua lệnh
> `OPPTZControl` trên cổng `34567` hoặc HTTP CGI `80` (tự động ẩn thẻ Imou
> không áp dụng). Camera **Seetong / Topsee** gửi lệnh PTZ qua TCP **`8091`**
> (tốc độ `1–8`). Camera cố định không có motor sẽ không di chuyển khi bấm nút.

## Cách dùng

### Xoay 8 hướng, Zoom, Nét và Điểm đặt sẵn (Presets)

1. Mở tab [Kho camera](#cameras), bấm vào camera cần điều khiển để mở trang chi
   tiết rồi chuyển sang tab **PTZ** (hoặc bấm nút **Bàn xoay PTZ** trên danh sách).
2. Bật **Xem trực tiếp** ở khung bên trái để thấy góc quay theo thời gian thực.
3. Dùng **bàn phím 8 hướng** (hoặc phím mũi tên / `W A S D`): **giữ** nút hướng
   để camera quay, **thả tay** ra là dừng.
4. Kéo thanh **Tốc độ** để chỉnh nhanh/chậm (`1–8` trên Dahua/KBVision/Imou,
   TVT/Secuvision, Xiongmai/XMEye và Seetong; `1–7` trên Hikvision/EZVIZ).
5. **Zoom & Nét**: bấm **Zoom + (gần)**, **Zoom − (xa)**, **Nét xa** hoặc
   **Nét gần** (trên các model có ống kính motor).
6. **Điểm đặt sẵn (PTZ Presets)**:
   - Công cụ tự động tải danh sách các preset đang lưu trên thiết bị (hỗ trợ
     Dahua/KBVision/Imou, Hikvision/EZVIZ, **TVT / Secuvision** trên cả XML lẫn
     ONVIF PTZ, và **Xiongmai / XMEye** khi thiết bị hỗ trợ đọc bảng preset).
   - Xoay camera tới đúng góc mong muốn.
   - Chọn nhanh một ô từ **1–8** hoặc nhập số preset hợp lệ (**`1–300`** cho
     Dahua/KBVision/Imou, **`1–256`** cho **Tiandy**, **`1–255`** cho **TVT**,
     **Xiongmai**, **Seetong**, **Raysharp**, **Uniview**, **TP-Link** và
     **ONVIF Đa Hãng**, **`1–32`** cho Hikvision/EZVIZ).
   - Bấm **Lưu vị trí** để ghi góc hiện tại vào số preset đó.
   - Khi cần quay lại góc đã lưu, chọn số preset rồi bấm **Gọi** — khung ảnh
     xem trước sẽ tự động tải lại sau khi camera xoay tới vị trí.
   - Bấm **Xóa** để xóa một preset không còn dùng.

### Bật/tắt Theo dõi thông minh (SmartTrack) & Che ống kính (LensMask)

1. **Trên camera xoay Imou** (ví dụ `IPC-A22EP-D`, `IPC-A32EP-L`):
   - Cuộn xuống thẻ **Tính năng mở rộng Imou PTZ** trong tab **PTZ**.
   - Bật hoặc tắt **Theo dõi thông minh (SmartTrack)** để camera tự động xoay
     bám theo người di chuyển trong khung hình.
   - Trên các mẫu hỗ trợ màn trập vật lý (ví dụ `IPC-A32EP-L`), bật hoặc tắt
     **Che ống kính riêng tư (LensMask)** để quay cụp ống kính vào trong thân
     máy khi cần tạm dừng ghi hình riêng tư, rồi bấm **Lưu Imou PTZ**.
2. **Trên camera PTZ TVT / Secuvision** (tài khoản Web Admin):
   - Cuộn xuống thẻ **Theo dõi thông minh (TVT SmartTrack)** (nhãn
     `TVT SmartTrack`) trong tab **PTZ**.
   - Bật hoặc tắt **Theo dõi thông minh (SmartTrack)** để camera quay quét TVT
     tự động bám theo đối tượng chuyển động, rồi bấm **Lưu SmartTrack**.
   - Mục **Che ống kính (LensMask)** không có trên phần cứng TVT nên tự động ẩn.
   - Nếu đang đăng nhập đầu ghi TVT bằng tài khoản chỉ có quyền ONVIF/RTSP, thẻ
     **TVT SmartTrack** sẽ tự ẩn gọn gàng (xoay PTZ và Preset `1–255` vẫn chạy
     bình thường qua ONVIF PTZ).
3. **Trên camera TP-Link Tapo / VIGI** (như Tapo `C200`/`C210`/`C520WS`, VIGI
   `C540`, kết nối HTTPS `443`):
   - Bật/tắt **Chế độ riêng tư (gập ống kính / `lens_mask`)** để cụp ống kính
     khi cần riêng tư và bật/tắt **Tự động bám theo (`target_track`)** để camera
     tự xoay theo chuyển động.
4. **Trên camera PTZ Raysharp (`AutoHumanTrace`), Uniview (`Auto-Tracking`) &
   Seetong (`TR38Y51` `TrackEnable`)**:
   - Bật/tắt công tắc tự động bám theo người/đối tượng ngay trong thẻ tính năng
     mở rộng ở tab **PTZ** (trên Seetong `TR38Y51`, tùy chọn bám mục tiêu cũng
     có thể chỉnh ngay trong thẻ **Vùng cấm & Vượt rào AI**; mẫu cố định không
     hỗ trợ sẽ tự ẩn).

## Lưu ý

- **Dải tốc độ và số Preset theo hãng**:
  - **Dahua / KBVision / Imou**: tốc độ `1–8`, hỗ trợ tối đa **`300` điểm đặt
    sẵn (`1–300`)**.
  - **TVT / Secuvision (cổng `80`)**: tốc độ `1–8`, hỗ trợ tối đa **`255` điểm
    đặt sẵn (`1–255`)** qua NVMS-9000 XML và tự động dự phòng sang **ONVIF PTZ**
    khi dùng tài khoản ONVIF/RTSP; hỗ trợ **TVT SmartTrack** (`queryBallIPCATCfg`)
    với tài khoản Web Admin trên các camera PTZ tương thích.
  - **Xiongmai / XMEye (cổng `34567` / `80`)**: tốc độ `1–8`, hỗ trợ tối đa
    **`255` điểm đặt sẵn (`1–255`)** qua lệnh `OPPTZControl` (`GotoPreset` /
    `SetPreset` / `ClearPreset`). Trên một số đầu ghi NVR Xiongmai không lưu
    danh sách preset cục bộ, danh sách tải về có thể trống nhưng bạn vẫn gọi, lưu
    và xóa trực tiếp theo số preset `1–255`. Thẻ SmartTrack / LensMask của Imou
    không áp dụng trên Xiongmai và luôn được ẩn gọn.
  - **Hikvision / EZVIZ**: tốc độ `1–7`, hỗ trợ tối đa **`32` điểm đặt sẵn
    (`1–32`)**.
  - **Seetong / Topsee (TCP `8091`)**: tốc độ `1–8` cho 8 hướng quay và
    `Zoom +`/`Zoom −`, hỗ trợ lệnh preset `1–255` trên các model có motor PTZ
    (các mẫu cố định như `TR38Y22`/`TR38Y51` không có motor sẽ bỏ qua lệnh xoay).
  - **Tiandy (cổng `80` / `8081`)**: hỗ trợ xoay 8 hướng, zoom, nét và tối đa
    **`256` điểm đặt sẵn (`1–256`)**.
  - **Raysharp / Advantech (cổng `80`)**: hỗ trợ xoay, zoom, tối đa **`255`
    điểm đặt sẵn (`1–255`)**, **AutoHumanTrace** và che ống kính trên model hỗ
    trợ.
  - **Uniview / Uniarch (LAPI `80`)**: tốc độ `1–9`, hỗ trợ tối đa **`255` điểm
    đặt sẵn (`1–255`)** và **Auto-Tracking** trên camera PTZ.
  - **TP-Link VIGI / Tapo (HTTPS `443` / ONVIF `2020`)**: hỗ trợ xoay, tối đa
    **`255` điểm đặt sẵn (`1–255`)**, cùng **Chế độ riêng tư (`lens_mask`)** và
    **Tự động bám theo (`target_track`)** trên Tapo / VIGI PTZ qua cổng `443`.
  - **ONVIF Đa Hãng (cổng `80`)**: hỗ trợ xoay, zoom và tối đa **`255` điểm đặt
    sẵn (`1–255`)** trên thiết bị có dịch vụ ONVIF PTZ; camera cố định hiện
    thông báo **"Thiết bị không hỗ trợ"** (`501`).
- Thẻ **Imou PTZ Extras** / **TVT SmartTrack** chỉ hiển thị các công tắc mà mẫu
  camera thực tế có hỗ trợ (ví dụ `IPC-A22EP-D` chỉ có **SmartTrack**, không có
  **LensMask**; camera cố định không hỗ trợ sẽ tự ẩn thẻ gọn gàng).
- Nút giữ-để-quay dùng cơ chế **giữ thì chạy, thả thì dừng**. Nếu lỡ nhả chuột
  ra ngoài vùng nút mà camera vẫn quay, bấm lại rồi thả đúng trên nút để gửi
  lệnh dừng; chuyển tab hoặc đóng trang cũng tự gửi lệnh dừng.
- Đặt **tốc độ thấp** (`1–3`) khi cần canh góc chính xác trước khi bấm **Lưu vị trí**.

> **Lưu ý:** khi bật **Che ống kính riêng tư (`LensMask` / `lens_mask`)** trên
> camera Imou hoặc TP-Link Tapo, ống kính sẽ quay úp vào thân máy và khung hình
> xem trực tiếp/ghi hình sẽ tối đen cho đến khi bạn gạt tắt lại.

## Sự cố thường gặp

- **Bấm nút mà camera không quay** → camera là loại cố định (không có PTZ), đang
  bật **Che ống kính riêng tư (`LensMask` / `lens_mask`)**, hoặc cổng cấu hình
  chưa thông.
- **Không thấy tab PTZ hoặc tab báo không hỗ trợ (`501`)** → model là camera cố
  định không có dịch vụ PTZ, hoặc khai báo sai hãng/cổng trong
  [Kho camera](#cameras) (Dahua `37777`/`8888`, Hikvision/EZVIZ `8000`/`8443`,
  TVT/Raysharp/Uniview/ONVIF `80`, Tiandy `80`/`8081`, Xiongmai `34567`/`80`,
  Seetong `8091`, TP-Link `443`/`2020`).
- **Gọi Preset nhưng camera không quay** → số preset đó chưa từng được bấm
  **Lưu vị trí** trên camera, hoặc vượt quá số preset tối đa của model (`300`
  trên Dahua, `256` trên Tiandy, `255` trên TVT/Xiongmai/Seetong/Raysharp/Uniview/TP-Link/ONVIF,
  `32` trên Hikvision/EZVIZ).
- **Không thấy thẻ TVT SmartTrack trên đầu ghi TVT** → tính năng này chỉ có trên
  camera PTZ TVT hỗ trợ tự động bám mục tiêu và yêu cầu tài khoản **Web Admin**
  (tài khoản ONVIF/RTSP sẽ tự ẩn thẻ này).
- **Không thấy công tắc Che ống kính (LensMask) trên camera Imou** → mẫu camera
  đó (như dòng `IPC-A22EP-D`) không hỗ trợ chế độ cụp ống kính trên firmware.
- **Quay được nhưng không dừng** → thả tay đúng trên nút để gửi lệnh dừng, hoặc
  rời khỏi tab (công cụ tự động gửi lệnh dừng).
