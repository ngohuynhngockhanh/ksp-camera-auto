---
id: ten-kenh-osd
title: "Tên kênh, OSD, Logo EZVIZ & Che vùng riêng tư"
section: cameras
order: 40
keywords: [tên kênh, đổi tên kênh, OSD, chữ trên hình, overlay, ngày giờ, định dạng ngày, dòng chữ, hiện chữ, sửa tên, chỉnh OSD, tên camera trên hình, watermark, tắt logo ezviz, che vùng riêng tư, privacy mask, xem trước]
ui: "#cameras"
covers: ["/api/channel-info", "/api/channel-name", "/api/channel-names", "/api/osd", "/api/osd-config", "/api/privacy-mask"]
related: [anh-chup, kho-camera, doc-cau-hinh, hinh-anh-mau-sac]
---
## Mục đích

Đổi **tên kênh** hiển thị ngay trên hình (chữ overlay do chính camera vẽ lên
luồng video), cấu hình **OSD ngày giờ**, **tắt/bật logo watermark EZVIZ**, và
đặt **vùng che riêng tư (Privacy Mask)** trực tiếp trên thiết bị. Tên kênh ở đây
ghi **trên chính camera**, khác với **Tên** trong [Kho camera](#help/kho-camera).

## Cách dùng

1. Mở trang chi tiết của camera từ tab [Kho camera](#cameras) (bấm vào hàng
   camera hoặc **Xem hình** → **Cấu hình chi tiết**). Tab **Tên & OSD** được
   mở sẵn cùng ảnh xem trước bên trái.
2. Chờ vài giây để kspcam đọc cấu hình hiện tại từ camera:
   - **Với Dahua/KBVision và các hãng dùng dòng OSD tự do**: chỉnh **Tên trên
     camera (kênh)** và tối đa 4 **Dòng OSD** kèm ô tick **Hiện**, rồi bấm
     **Lưu tên & OSD**.
   - **Với Hikvision / EZVIZ (cổng `8000`/`8443`)**:
     - **Tên kênh & Vị trí**: nhập tên kênh, bật/tắt **Hiện tên kênh** và đặt
       tọa độ `(X, Y)`.
     - **OSD Ngày giờ**: bật/tắt **Hiện ngày giờ**, chọn định dạng ngày
       (`YYYY-MM-DD`, `MM-DD-YYYY`, `DD-MM-YYYY`), bật/tắt **Hiện thứ**, chọn
       định dạng **12 giờ / 24 giờ** và tọa độ hiển thị.
     - **Logo Watermark "EZVIZ"**: gạt tắt công tắc logo nếu bạn muốn bỏ chữ
       watermark EZVIZ ở góc hình (hiển thị khi model hỗ trợ).
     - Bấm **Lưu** để ghi xuống camera và tự động làm mới ảnh xem trước.
3. **Che vùng riêng tư (Privacy Mask — Hikvision/EZVIZ)**:
   - Bật công tắc **Che vùng riêng tư**.
   - Thêm tối đa **4 vùng che** theo tọa độ `{X, Y, Rộng, Cao}` trên hệ lưới
     chuẩn `704×576`.
   - Bấm **Lưu vùng che** và kiểm tra khung che đen trên ảnh xem trước bên trái.

## Lưu ý

- Trên các dòng **EZVIZ `V5.3.8`**, firmware không hỗ trợ dòng chữ tự do bổ
  sung ngoài Tên kênh và Ngày giờ (`ShowStringNumber = 0`); bạn nên dùng **Tên
  kênh**, **OSD Ngày giờ** và công tắc **Logo Watermark EZVIZ**.
- Tọa độ **Tên kênh**, **Ngày giờ** và **Che vùng riêng tư** của Hikvision/EZVIZ
  nằm trong hệ tọa độ chuẩn `704×576` (công cụ tự kẹp trong giới hạn khung hình
  để tránh lỗi ghi).
- Đổi tên kênh, OSD, logo và vùng che ghi thẳng xuống camera và có hiệu lực ngay
  trên luồng đang xem — không cần khởi động lại thiết bị.

## Sự cố thường gặp

- Mở hộp thoại báo lỗi tải → camera mất kết nối tạm thời; thử lại **Dò** ở
  [Kho camera](#help/kho-camera) rồi mở lại.
- Lưu xong nhưng ảnh xem trước chưa thấy đổi → bấm **Tải lại ảnh** để lấy khung
  hình mới nhất ngoài bộ nhớ đệm.
- Không thấy công tắc **Logo Watermark** → model camera không hỗ trợ tắt logo
  qua cổng `8000`.
- Nhập dòng OSD (Dahua) nhưng camera không hiện chữ → kiểm tra lại ô tick
  **Hiện** của đúng dòng đó đã bật chưa.
