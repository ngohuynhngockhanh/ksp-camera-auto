---
id: ten-kenh-osd
title: "Tên kênh, OSD, Watermark & Che vùng riêng tư"
section: cameras
order: 40
keywords: [tên kênh, đổi tên kênh, OSD, chữ trên hình, overlay, ngày giờ, định dạng ngày, dòng chữ, hiện chữ, sửa tên, chỉnh OSD, tên camera trên hình, watermark, watermark chống giả mạo, tắt logo ezviz, logo, che vùng riêng tư, privacy mask, kéo thả vùng che, ảnh nền, chụp lại ảnh nền, tỉ lệ khung hình, dahua, kbvision, imou, tvt, secuvision, nvms, ch16, ch04, xiongmai, xmeye, icsee, VideoWidget, 0-8192, 34567, seetong, topsee, 8091, tiandy, raysharp, uniview, uniarch, tp-link, vigi, tapo, onvif, media2, 704x576, hex, xem trước]
ui: "#cameras"
covers: ["/api/channel-info", "/api/channel-name", "/api/channel-names", "/api/osd", "/api/osd-config", "/api/privacy-mask"]
related: [anh-chup, kho-camera, doc-cau-hinh, hinh-anh-mau-sac, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Đổi **tên kênh** hiển thị ngay trên hình (chữ overlay do chính camera vẽ lên
luồng video), cấu hình **OSD ngày giờ & vị trí hiển thị**, bật **Watermark chống
giả mạo / Watermark & Logo** (Dahua / KBVision / Imou, TVT / Secuvision) hoặc
tắt **Logo Watermark EZVIZ** (Hikvision / EZVIZ), và đặt tối đa **4 vùng che
riêng tư (Privacy Mask)** trực tiếp trên thiết bị (hỗ trợ **Dahua / KBVision /
Imou**, **Hikvision / EZVIZ**, **TVT / Secuvision**, **Xiongmai / XMEye**,
**Seetong / Topsee**, **Tiandy**, **Raysharp**, **Uniview / Uniarch**, **TP-Link
VIGI / Tapo** và **ONVIF Đa Hãng**). Tên kênh ở đây ghi **trên chính camera**,
khác với **Tên** trong [Kho camera](#help/kho-camera).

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
   - **Watermark & Logo (Dahua / KBVision / Imou & TVT / Secuvision)**: bật công
     tắc **Watermark** và nhập chuỗi ký tự xác thực cần nhúng vào luồng video;
     trên đầu ghi/camera **TVT / Secuvision** dùng tài khoản Web Admin còn hỗ
     trợ bật/tắt **Logo** trên kênh.
   - **Logo Watermark "EZVIZ" (Hikvision / EZVIZ cổng `8000`/`8443`)**: gạt tắt
     công tắc logo nếu bạn muốn bỏ chữ watermark EZVIZ ở góc hình.
   - Bấm **Lưu** để ghi xuống camera và tự động làm mới ảnh xem trước.
3. **Che vùng riêng tư (Privacy Mask — đa hãng, bao gồm Media2 trên ONVIF Đa
   Hãng)**:
   - Bật công tắc **Bật che vùng riêng tư trên hình**.
   - Khung bố cục trực quan tự động chụp **ảnh nền trực tiếp** từ camera và tự
     khớp đúng **tỉ lệ khung hình thực tế** (ví dụ `16:9`, `4:3`, `5:4`...) để
     bạn căn chỉnh vùng che ngay trên góc nhìn thật trên cả **máy tính (chuột)**
     lẫn **điện thoại (cảm ứng)**:
     - **Kéo thả trực tiếp trên vùng trống** của ảnh để vẽ nhanh một vùng che
       mới, hoặc bấm **+ Thêm vùng** để chèn khung mặc định không chồng lấn.
     - **Kéo phần thân khung che** để di chuyển vị trí, **kéo 4 chấm góc** để
       điều chỉnh kích thước, hoặc bấm dấu **`✕`** ngay trên khung để xóa.
     - Bảng tọa độ `{X, Y, Rộng, Cao}` phía dưới đồng bộ hai chiều tức thì với
       khung kéo thả để bạn tinh chỉnh từng điểm ảnh khi cần (hỗ trợ tối đa
       **4 vùng** hoặc nhiều hơn tùy model).
     - Dùng nút **Chụp lại ảnh nền** để lấy khung hình mới nhất hoặc bấm **Ảnh
       nền** để ẩn/hiện ảnh nền (nếu camera tạm thời chưa trả về ảnh chụp, bạn
       vẫn có thể kéo thả và nhập tọa độ vùng che bình thường).
   - Bấm **Lưu che vùng riêng tư** và kiểm tra khung che trên ảnh xem trước bên
     trái.

## Lưu ý

- Hệ tọa độ khung hình và phạm vi hỗ trợ khác nhau theo hãng, công cụ tự động
  chuẩn hóa cho bạn:
  - **Dahua / KBVision / Imou**: dùng hệ tọa độ chuẩn `0–8192` trên cả tên kênh,
    ngày giờ và 4 vùng che riêng tư; mọi thao tác chạy trực tiếp qua cổng DVRIP
    `37777`/`8888` và không làm mất cài đặt OSD khi sửa vùng che (hoặc ngược lại).
  - **Hikvision / EZVIZ**: dùng hệ tọa độ chuẩn `704×576` (công cụ tự kẹp trong
    giới hạn khung hình để tránh lỗi ghi).
  - **TVT / Secuvision (cổng `80`)**:
    - Với tài khoản **Web Admin (`NVMS-9000 XML`)**: hỗ trợ đầy đủ **Tên kênh**,
      **OSD Ngày giờ**, **Watermark** (tự động xử lý tương thích cả hai dạng thẻ
      watermark giữa các đời firmware), **Logo** và tối đa **4 vùng che riêng tư**
      (`black` / `white` / `gray`).
    - Với tài khoản chỉ có quyền **ONVIF/RTSP**: vẫn đọc và đổi được **Tên kênh**
      và **OSD Ngày giờ** trên **toàn bộ `1..N` kênh** (bao gồm cả kênh cuối
      như **Kênh 16 trên đầu ghi 16 kênh** hay **Kênh 4 trên đầu ghi 4 kênh**
      vốn thường bị thiếu ở danh sách luồng ONVIF tiêu chuẩn). Các mục chỉ có
      trên XML như **Watermark**, **Logo** và **Che vùng riêng tư** sẽ trả thông
      báo giới hạn quyền (`403`) và cần tài khoản Web Admin.
  - **Xiongmai / XMEye (cổng `34567` / `80`)**:
    - Đọc và ghi **Tên kênh**, **OSD Ngày giờ**, định dạng ngày/giờ và cỡ chữ
      qua bảng **`AVEnc.VideoWidget`**, **`ChannelTitle`** và `General.Location`.
    - Hỗ trợ tối đa **4 vùng che riêng tư** (`AVEnc.VideoWidget.Covers`), tự
      động quy đổi hai chiều giữa hệ tọa độ **`0–8192`** của XMEye và khung
      **`704×576`** trên giao diện, đồng bộ cả luồng xem trực tiếp lẫn luồng
      ghi hình mà **không làm mất tên kênh hay ngày giờ** đã đặt.
  - **Seetong / Topsee (TCP `8091`)**: hỗ trợ **Tên kênh**, **OSD Ngày giờ** và
    tối đa **4 vùng che riêng tư** trên khung `704×576` (tự động đồng bộ cả
    luồng chính và luồng phụ; tắt công tắc vùng che sẽ xóa sạch cả 4 vùng). Tên
    kênh được công cụ tự mã hóa/giải mã định dạng hex UTF-8 của thiết bị; các
    mục không có trên Seetong (như Logo EZVIZ hay Watermark Dahua) tự động ẩn.
  - **Tiandy (`80`/`8081`), Raysharp (`80`), Uniview (`80`) & TP-Link VIGI /
    Tapo (`443`/`2020`)**: hỗ trợ **Tên kênh**, **OSD Ngày giờ** và **Che vùng
    riêng tư** (Raysharp dùng khung `704×576`, tối đa 4–6 vùng tùy kênh;
    Uniview tối đa 4 vùng che; TP-Link hỗ trợ vùng che và chữ OSD tùy dòng).
  - **ONVIF Đa Hãng (cổng `80`)**: đọc/ghi **Tên kênh** và **OSD Ngày giờ** qua
    ONVIF Media2/Media1 (tự quy đổi hệ tọa độ chuẩn hóa `[-1..1]` ↔ `704×576`),
    và hỗ trợ **Che vùng riêng tư** khi camera có **ONVIF Media2 Mask**; nếu
    firmware cũ không có Media2 Mask, mục này hiện thông báo **"Thiết bị không
    hỗ trợ"** (`501`).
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
  camera đang kết nối không hỗ trợ tính năng này trên firmware hiện tại, hoặc
  đầu ghi **TVT** đang đăng nhập bằng tài khoản ONVIF/RTSP thay vì Web Admin.
- Nhập dòng OSD (Dahua) nhưng camera không hiện chữ → kiểm tra lại ô tick
  **Hiện** của đúng dòng đó đã bật chưa.
- Vẽ vùng che riêng tư nhưng không thấy che trên hình → kiểm tra công tắc tổng
  **Bật che vùng riêng tư trên hình** đã bật và kích thước `Rộng`/`Cao` lớn hơn
  `0`; với **TVT**, đảm bảo dùng tài khoản Web Admin (`NVMS-9000 XML`) vì tài
  khoản ONVIF-only không có quyền sửa vùng che (`403`).
- Không thấy ảnh nền phía sau khung kéo thả vùng che riêng tư → bấm **Chụp lại
  ảnh nền** và đảm bảo nút **Ảnh nền** đang bật; khi camera tạm thời chưa trả về
  ảnh chụp, khung kéo thả và bảng tọa độ vẫn hoạt động bình thường.
