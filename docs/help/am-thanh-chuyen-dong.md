---
id: am-thanh-chuyen-dong
title: "Âm thanh, Tiếng bíp/Còi EZVIZ & Phát hiện chuyển động"
section: cameras
order: 45
keywords: [âm thanh, audio, mic, micro, loa, âm lượng, lọc ồn, lọc nhiễu, AAC, G.711, đàm thoại, tiếng bíp, còi hú, tắt tiếng bíp, im lặng, ezviz, phát hiện chuyển động, motion, lưới 22x18, độ nhạy, cảnh báo ngoại lệ, ổ đầy, lỗi thẻ, trùng IP]
ui: "#cameras"
covers: ["/api/audio", "/api/motion", "/api/exceptions"]
related: [hinh-anh-mau-sac, bao-tri-thiet-bi, ten-kenh-osd, kho-camera]
---
## Mục đích

Quản lý toàn bộ cài đặt **Âm thanh** (luồng chính/phụ, mic, lọc ồn, loa, codec
đàm thoại 2 chiều, chế độ **Tiếng bíp / Còi hú / Im lặng** của EZVIZ) cùng
**Phát hiện chuyển động (lưới 22×18)** và **Cảnh báo ngoại lệ** trực tiếp trên
camera **Hikvision / EZVIZ** (cổng `8000`/`8443`) và **Dahua/KBVision**.

## Cách dùng

### Chỉnh âm thanh và tắt tiếng bíp EZVIZ

1. Mở trang chi tiết camera từ tab [Kho camera](#cameras), chọn tab **Âm thanh**.
2. Trong mục **Âm thanh luồng video**, bật/tắt âm thanh cho **Luồng chính** và
   **Luồng phụ**, chọn chuẩn nén **AAC** (khuyến nghị để phát tốt trên trình
   duyệt và file MP4), **G.711U** hoặc **G.711A**.
3. Trong mục **Micro & Lọc ồn**, chọn nguồn vào (**Mic tích hợp** hoặc **Line-In**),
   kéo thanh **Âm lượng Mic (0–100)** và bật **Lọc nhiễu môi trường** để giảm
   tiếng quạt/điều hòa.
4. Trong mục **Loa & Đàm thoại**, chỉnh **Âm lượng Loa (0–100)** và chọn
   **Codec đàm thoại 2 chiều** (**AAC / G.711U / G.711A**).
5. Trong mục **Âm thanh cảnh báo EZVIZ**, bấm chọn nhanh 1 trong 3 chế độ:
   - **Tiếng bíp** — phát tiếng bíp nhẹ khi có cảnh báo.
   - **Còi hú** — phát còi báo động âm lượng lớn.
   - **Im lặng** — tắt hẳn tiếng bíp/còi phát ra từ loa camera.
6. Bấm **Lưu cấu hình âm thanh**.

### Thiết lập phát hiện chuyển động (22×18) và cảnh báo ngoại lệ

1. Chuyển sang tab **Chuyển động & Cảnh báo** trên trang chi tiết camera
   Hikvision/EZVIZ.
2. Trong khung **Phát hiện chuyển động**:
   - Bật công tắc **Kích hoạt phát hiện chuyển động** và kéo **Độ nhạy (0–5)**.
   - Bấm **Toàn màn hình** để quét cả khung hình, hoặc nhấn/kéo trực tiếp trên
     **Lưới 22×18** để chọn riêng vùng cần theo dõi (có nút **Chọn hết** /
     **Xóa hết**).
   - Bật **Lịch 24/7** và chọn các liên kết mong muốn: **Ghi thẻ nhớ**,
     **Đẩy về trung tâm/App**, **Còi/Tiếng bíp**, **Cảnh báo màn hình**, **Email**.
   - Bấm **Lưu phát hiện chuyển động**.
3. Trong khung **Cảnh báo Ngoại lệ**, tick các hành động cảnh báo cho 5 sự kiện:
   **Ổ đầy**, **Lỗi thẻ nhớ**, **Mất kết nối mạng**, **Trùng IP** và
   **Đăng nhập sai**, rồi bấm **Lưu ngoại lệ**.

## Lưu ý

- Để xem trực tiếp và tải clip MP4 có tiếng ổn định trên điện thoại/trình duyệt,
  nên bật **Âm thanh luồng chính** với chuẩn nén **AAC**.
- Nếu bạn đang dùng chế độ ghi hình thẻ nhớ **Chỉ khi có sự kiện** (mặc định của
  EZVIZ), hãy đảm bảo đã bật **Phát hiện chuyển động** kèm liên kết **Ghi thẻ
  nhớ**; hoặc chuyển hẳn sang **Ghi 24/7 Liên tục** trong tab **Bảo trì** (xem
  [Thiết bị & bảo trì camera](#help/bao-tri-thiet-bi)).
- Công tắc **Âm thanh cảnh báo EZVIZ = Im lặng** chỉ tắt tiếng bíp/còi phát ra
  loa camera, không ảnh hưởng tới thu âm của micro vào video.

## Sự cố thường gặp

- **Xem trực tiếp hoặc tải clip không có tiếng** → kiểm tra mục **Âm thanh
  luồng chính** đã bật và chọn **AAC** chưa, đồng thời kiểm tra **Âm lượng Mic**
  không bị kéo về `0`.
- **Camera EZVIZ kêu bíp liên tục khi có người đi qua** → vào tab **Âm thanh**,
  chọn chế độ **Im lặng** ở mục **Âm thanh cảnh báo EZVIZ** (hoặc tắt liên kết
  **Còi/Tiếng bíp** trong **Phát hiện chuyển động**) rồi lưu lại.
- **Bật phát hiện chuyển động nhưng không thấy kích hoạt** → kiểm tra trên lưới
  22×18 đã có ít nhất một ô được tô sáng, **Độ nhạy** từ `1` trở lên và **Lịch
  24/7** đang bật.
