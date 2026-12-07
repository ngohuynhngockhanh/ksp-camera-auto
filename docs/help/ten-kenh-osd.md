---
id: ten-kenh-osd
title: "Tên kênh, OSD, Watermark & Che vùng riêng tư"
section: cameras
order: 40
keywords: [tên kênh, đổi tên kênh, OSD, chữ trên hình, overlay, ngày giờ, định dạng ngày, dòng chữ, hiện chữ, sửa tên, chỉnh OSD, tên camera trên hình, watermark, watermark chống giả mạo, tắt logo ezviz, che vùng riêng tư, privacy mask, dahua, kbvision, imou, seetong, topsee, 8091, 704x576, hex, xem trước]
ui: "#cameras"
covers: ["/api/channel-info", "/api/channel-name", "/api/channel-names", "/api/osd", "/api/osd-config", "/api/privacy-mask"]
related: [anh-chup, kho-camera, doc-cau-hinh, hinh-anh-mau-sac]
---
## Mục đích

Đổi **tên kênh** hiển thị ngay trên hình (chữ overlay do chính camera vẽ lên
luồng video), cấu hình **OSD ngày giờ & vị trí hiển thị**, bật **Watermark chống
giả mạo** (Dahua / KBVision / Imou) hoặc tắt **Logo Watermark EZVIZ**
(Hikvision / EZVIZ), và đặt tối đa **4 vùng che riêng tư (Privacy Mask)** trực
tiếp trên thiết bị. Tên kênh ở đây ghi **trên chính camera**, khác với **Tên**
trong [Kho camera](#help/kho-camera).

## Cách dùng

1. Mở trang chi tiết của camera từ tab [Kho camera](#cameras) (bấm vào hàng
   camera hoặc **Xem hình** → **Cấu hình chi tiết**). Tab **Tên & OSD** được
   mở sẵn cùng ảnh xem trước bên trái.
2. Chờ vài giây để kspcam đọc cấu hình hiện tại từ camera:
   - **Tên kênh & Vị trí**: nhập **Tên trên camera (kênh)**, bật/tắt **Hiện tên
     kênh** và chỉnh tọa độ hiển thị `(X, Y)`.
   - **OSD Ngày giờ**: bật/tắt **Hiện ngày giờ**, chọn định dạng ngày
     (`YYYY-MM-DD`, `MM-DD-YYYY`, `DD-MM-YYYY`), bật/tắt **Hiện thứ**, chọn
     định dạng **12 giờ / 24 giờ** và tọa độ hiển thị.
   - **Dòng chữ tự do (Dahua / KBVision / các hãng hỗ trợ)**: nhập tối đa 4
     **Dòng OSD** kèm ô tick **Hiện** để gắn thêm thông tin (ví dụ tên cơ sở,
     số bàn, số quầy).
   - **Watermark chống giả mạo (Dahua / KBVision / Imou)**: bật công tắc
     **Watermark chống giả mạo** và nhập chuỗi ký tự xác thực cần nhúng vào luồng
     video (hiển thị khi thiết bị hỗ trợ).
   - **Logo Watermark "EZVIZ" (Hikvision / EZVIZ cổng `8000`/`8443`)**: gạt tắt
     công tắc logo nếu bạn muốn bỏ chữ watermark EZVIZ ở góc hình.
   - Bấm **Lưu** để ghi xuống camera và tự động làm mới ảnh xem trước.
3. **Che vùng riêng tư (Privacy Mask — Dahua / KBVision / Imou, Hikvision /
   EZVIZ & Seetong / Topsee)**:
   - Bật công tắc **Che vùng riêng tư**.
   - Thêm tối đa **4 vùng che** theo tọa độ `{X, Y, Rộng, Cao}` để che khu vực
     nhạy cảm (màn hình thu ngân, cửa sổ nhà dân, khu vực cá nhân).
   - Bấm **Lưu vùng che** và kiểm tra khung che đen trên ảnh xem trước bên trái.

## Lưu ý

- Hệ tọa độ khung hình khác nhau theo hãng và công cụ tự động chuẩn hóa cho bạn:
  - **Dahua / KBVision / Imou**: dùng hệ tọa độ chuẩn `0–8192` trên cả tên kênh,
    ngày giờ và 4 vùng che riêng tư; mọi thao tác chạy trực tiếp qua cổng DVRIP
    `37777`/`8888` và không làm mất cài đặt OSD khi sửa vùng che (hoặc ngược lại).
  - **Hikvision / EZVIZ**: dùng hệ tọa độ chuẩn `704×576` (công cụ tự kẹp trong
    giới hạn khung hình để tránh lỗi ghi).
  - **Seetong / Topsee (TCP `8091`)**: hỗ trợ **Tên kênh**, **OSD Ngày giờ** và
    tối đa **4 vùng che riêng tư** trên khung `704×576` (tự động đồng bộ cả
    luồng chính và luồng phụ; tắt công tắc vùng che sẽ xóa sạch cả 4 vùng). Tên
    kênh được công cụ tự mã hóa/giải mã định dạng hex UTF-8 của thiết bị; các
    mục không có trên Seetong (như Logo EZVIZ hay Watermark Dahua) tự động ẩn.
- Trên các dòng **EZVIZ `V5.3.8`**, firmware không hỗ trợ dòng chữ tự do bổ
  sung ngoài Tên kênh và Ngày giờ; bạn nên dùng **Tên kênh**, **OSD Ngày giờ**
  và công tắc **Logo Watermark EZVIZ**.
- Đổi tên kênh, OSD, watermark và vùng che ghi thẳng xuống camera và có hiệu lực
  ngay trên luồng đang xem — không cần khởi động lại thiết bị.

## Sự cố thường gặp

- Mở hộp thoại báo lỗi tải → camera mất kết nối tạm thời; thử lại **Dò** ở
  [Kho camera](#help/kho-camera) rồi mở lại.
- Lưu xong nhưng ảnh xem trước chưa thấy đổi → bấm **Tải lại ảnh** để lấy khung
  hình mới nhất ngoài bộ nhớ đệm.
- Không thấy mục **Watermark chống giả mạo** hoặc **Logo Watermark** → model
  camera đang kết nối không hỗ trợ tính năng này trên firmware hiện tại.
- Nhập dòng OSD (Dahua) nhưng camera không hiện chữ → kiểm tra lại ô tick
  **Hiện** của đúng dòng đó đã bật chưa.
- Vẽ vùng che riêng tư nhưng không thấy che trên hình → kiểm tra công tắc tổng
  **Che vùng riêng tư** đã bật và kích thước `Rộng`/`Cao` lớn hơn `0`.
