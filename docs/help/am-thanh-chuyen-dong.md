---
id: am-thanh-chuyen-dong
title: "Âm thanh, Răn đe chủ động, Chuyển động & SMD 4.0"
section: cameras
order: 45
keywords: [âm thanh, audio, mic, micro, loa, âm lượng, lọc ồn, lọc nhiễu, AAC, G.711, G.711 PCMU, 8000 Hz, acodec, đàm thoại, tiếng bíp, còi hú, tắt tiếng bíp, im lặng, ezviz, dahua, kbvision, imou, seetong, topsee, 8091, răn đe chủ động, deterrence, đèn chớp, loa hú, phát hiện âm thanh bất thường, phát hiện chuyển động, motion, lưới 22x18, lưới 18x22, lưới 4x3, SMD, SMD 4.0, phát hiện người, phát hiện xe, thú cưng, độ nhạy, cảnh báo ngoại lệ, ổ đầy, lỗi thẻ, trùng IP]
ui: "#cameras"
covers: ["/api/audio", "/api/motion", "/api/exceptions", "/api/smd", "/api/deterrence"]
related: [hinh-anh-mau-sac, bao-tri-thiet-bi, ten-kenh-osd, kho-camera]
---
## Mục đích

Quản lý toàn bộ cài đặt **Âm thanh** (luồng chính/phụ, mic, lọc nhiễu âm thanh,
ngõ vào Mic/Line-In, loa, phát hiện âm thanh bất thường, chế độ **Tiếng bíp /
Còi hú / Im lặng** của EZVIZ), **Răn đe chủ động (Active Deterrence — Đèn chớp
& Loa hú)**, **Phát hiện chuyển động (lưới 22×18 hoặc 4×3)**, **SMD 4.0 (Phát
hiện thông minh Người / Xe / Thú cưng)** và **5 Cảnh báo ngoại lệ** trực tiếp
trên camera và đầu ghi **Hikvision / EZVIZ** (cổng `8000`/`8443`), **Dahua /
KBVision / Imou** (cổng DVRIP `37777`/`8888`, không cần mở HTTP cổng `80`) và
**Seetong / Topsee** (cổng TCP `8091`).

## Cách dùng

### Chỉnh âm thanh, lọc nhiễu và răn đe chủ động

1. Mở trang chi tiết camera từ tab [Kho camera](#cameras), chọn tab **Âm thanh**.
2. Trong mục **Âm thanh luồng video**, bật/tắt âm thanh cho **Luồng chính** và
   **Luồng phụ**, chọn chuẩn nén **AAC** (khuyến nghị để phát tốt trên trình
   duyệt và file MP4), **G.711U** hoặc **G.711A**.
3. Trong mục **Micro & Lọc ồn**, chọn nguồn vào (**Mic tích hợp** hoặc **Line-In**),
   kéo thanh **Âm lượng Mic (0–100)** và bật **Lọc nhiễu âm thanh** để giảm
   tiếng quạt/điều hòa.
4. Trong mục **Loa & Đàm thoại**, chỉnh **Âm lượng Loa (0–100)** và chọn
   **Codec đàm thoại 2 chiều** (**AAC / G.711U / G.711A** khi model hỗ trợ).
5. Tùy theo hãng camera đang kết nối, các mục mở rộng tương ứng sẽ tự hiển thị:
   - **Với Hikvision / EZVIZ** — mục **Âm thanh cảnh báo EZVIZ** cho chọn nhanh
     1 trong 3 chế độ: **Tiếng bíp** (phát tiếng bíp nhẹ), **Còi hú** (còi báo
     động lớn) hoặc **Im lặng** (tắt hẳn tiếng bíp/còi từ loa camera).
   - **Với Dahua / KBVision / Imou** — mục **Phát hiện âm thanh bất thường**
     cho bật/tắt cảnh báo âm thanh đột biến và kéo **Độ nhạy âm thanh (0–100)**.
   - **Với Seetong / Topsee (TCP `8091`)** — thiết bị chỉ hỗ trợ chuẩn âm thanh
     **`G.711` (PCMU `8000 Hz`, mono, `64 kbps`)**, không có AAC; bạn có thể
     bật/tắt âm thanh luồng và kéo thanh **Âm lượng Mic (0–100)** / **Âm lượng
     Loa (0–100)**. Các thẻ riêng của Dahua/EZVIZ (lọc ồn, phát hiện âm thanh
     bất thường, răn đe chủ động) tự động ẩn gọn gàng.
6. Bấm **Lưu cấu hình âm thanh**.
7. **Răn đe chủ động (Active Deterrence — Dahua / KBVision / Imou có đèn/loa)**:
   - Cuộn xuống thẻ **Răn đe chủ động** ngay trong tab **Âm thanh** (chỉ hiển
     thị trên các mẫu camera hỗ trợ điều khiển đèn/loa).
   - Bấm bật/tắt **Đèn chớp cảnh báo (White Light)** hoặc **Loa hú báo động
     (Speaker / Siren)** để kích hoạt hoặc dừng ngay tại chỗ.

### Thiết lập phát hiện chuyển động, SMD 4.0 và cảnh báo ngoại lệ

1. Chuyển sang tab **Chuyển động & Cảnh báo** trên trang chi tiết camera hoặc
   đầu ghi.
2. Trong khung **Phát hiện chuyển động**:
   - Bật công tắc **Kích hoạt phát hiện chuyển động** và kéo **Độ nhạy**
     (`0–5` trên Hikvision/EZVIZ; độ nhạy và ngưỡng tương ứng trên Dahua/Imou).
   - Bấm **Toàn màn hình** để quét cả khung hình, hoặc nhấn/kéo trực tiếp trên
     **Lưới 22×18** (`396` ô) để chọn riêng vùng cần theo dõi (có nút **Chọn
     hết** / **Xóa hết**).
   - Bật **Lịch 24/7** và chọn các liên kết mong muốn: **Ghi thẻ nhớ / ổ cứng**,
     **Đẩy về trung tâm/App**, **Còi/Tiếng bíp**, **Cảnh báo màn hình**, **Email**.
   - Bấm **Lưu phát hiện chuyển động**.
3. **Phát hiện thông minh SMD 4.0 (Dahua / KBVision / Imou)**:
   - Cuộn tới thẻ **Smart Motion Detection (SMD 4.0)** (tự ẩn trên các thiết bị
     không hỗ trợ SMD).
   - Bật công tắc **Kích hoạt SMD**, chọn **Độ nhạy** (**Thấp / Trung bình /
     Cao** — `Low` / `Middle` / `High`), tick lọc đối tượng **Người (Human)**,
     **Phương tiện (Vehicle)** và **Thú cưng (Animal)** nếu firmware hỗ trợ, rồi
     bấm **Lưu SMD**.
4. Trong khung **Cảnh báo Ngoại lệ**, tick các hành động cảnh báo cho 5 sự kiện:
   **Ổ đầy**, **Lỗi ổ cứng / thẻ nhớ**, **Mất kết nối mạng**, **Trùng IP** và
   **Đăng nhập sai**, rồi bấm **Lưu ngoại lệ**.

## Lưu ý

- Để xem trực tiếp và tải clip MP4 có tiếng ổn định trên điện thoại/trình duyệt,
  nên bật **Âm thanh luồng chính** với chuẩn nén **AAC** (trên Dahua/Hikvision/EZVIZ).
- Với camera **Seetong / Topsee** (`TR38Y22` / `TR38Y51`), phần cứng chỉ xuất
  **G.711 (PCMU 8 kHz)** nên khi đồng bộ ghi hình Shinobi, hệ thống tự động đặt
  **`acodec = no`** để tránh ngốn CPU transcode âm thanh trên hộp ghi hình ARM.
- Trên **Seetong / Topsee**, khung **Phát hiện chuyển động** hỗ trợ lưới `4×3`
  hoặc `22×18` cùng thanh độ nhạy (giữ nguyên lịch và hành động báo động gốc
  của camera khi lưu); các thẻ **SMD 4.0** và **5 Cảnh báo Ngoại lệ** không có
  trên firmware `TR38Y22`/`TR38Y51` nên tự động ẩn.
- Trên một số đầu ghi NVR Dahua (như `DHI-NVR4232-4KS3`), cấu hình phát hiện
  chuyển động chi tiết nằm trên từng camera IP chứ không mở bảng cục bộ trên đầu
  ghi; giao diện sẽ tự động ẩn khung không khả dụng để tránh báo lỗi giả.
- Trên camera **Imou** đời không có loa còi hoặc camera cố định thông thường,
  thẻ **Răn đe chủ động** sẽ tự ẩn hoặc báo không hỗ trợ an toàn.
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
- **Không thấy khung SMD 4.0 hoặc Răn đe chủ động** → model camera/đầu ghi đang
  kết nối không có phần cứng AI SMD hoặc không hỗ trợ đèn chớp/loa hú chủ động.
- **Bật phát hiện chuyển động nhưng không thấy kích hoạt** → kiểm tra trên lưới
  22×18 đã có ít nhất một ô được tô sáng, **Độ nhạy** từ `1` trở lên và **Lịch
  24/7** đang bật.
- **Lưu Cảnh báo Ngoại lệ báo không đủ quyền** → tài khoản camera đang khai báo
  trong [Kho camera](#cameras) không phải tài khoản quản trị (`admin`); hãy cập
  nhật tài khoản có quyền quản trị rồi thử lại.
