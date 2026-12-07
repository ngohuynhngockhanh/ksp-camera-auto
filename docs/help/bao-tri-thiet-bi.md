---
id: bao-tri-thiet-bi
title: "Thiết bị, Lịch ghi hình thẻ nhớ, Bảo mật & Bảo trì camera"
section: cameras
order: 40
keywords: [thiết bị, bảo trì, khởi động lại, reboot, thẻ nhớ, lưu trữ, format, tự khởi động, lịch ghi hình, ghi 24/7, ghi liên tục, ghi sự kiện, ghi đè, recycle, quota, chỉ đọc, workstate, đang ghi, múi giờ, DST, NTP, bảo mật, telnet, ssh, khóa đăng nhập, mã hóa luồng, khả năng thiết bị, capabilities, ezviz, hikvision]
ui: "#cameras"
covers: ["/api/reboot", "/api/storage", "/api/storage/property", "/api/record-schedule", "/api/autoreboot", "/api/device-time", "/api/security", "/api/capabilities", "/api/nvr/health", "/api/nvr/health/check", "/api/nvr/watchdog"]
related: [kho-camera, mang-ip-tinh, wifi, xem-lai, am-thanh-chuyen-dong]
---
## Mục đích

Mọi thao tác cấp thiết bị — **Khởi động lại**, **Thẻ nhớ / Ổ cứng & Format**,
**Lịch ghi hình thẻ nhớ (24/7 vs Sự kiện)**, **Ngày giờ / NTP / Múi giờ & DST**,
**Bảo mật & Tên thiết bị**, **Thông số khả năng phần cứng** và **Tự khởi động
lại** — tập trung trong tab **Bảo trì** của trang chi tiết camera. Việc liên
kết đầu ghi ở lại tab **Đầu ghi** vì thao tác trên nhiều camera cùng lúc.

## Cách dùng

1. Mở **Camera → Danh sách**, bấm vào hàng của thiết bị cần xem và chọn tab
   **Bảo trì** (cấu hình IP, Wi-Fi, cổng dịch vụ và đám mây EZVIZ nằm ở tab
   **Mạng** ngay cạnh).
2. **Thẻ nhớ / Ổ cứng & Format**:
   - Xem dung lượng tổng, dung lượng trống và trạng thái thẻ nhớ/ổ cứng.
   - Bấm **Format thẻ nhớ** (yêu cầu xác nhận) để định dạng thẻ mới hoặc xử lý
     thẻ lỗi — hỗ trợ đầy đủ **Dahua/KBVision**, **Hikvision/EZVIZ** (cổng
     `8000`/`8443`), **Raysharp** và **Xiongmai**.
   - Trên **Hikvision/EZVIZ**, có thể chuyển thuộc tính thẻ giữa **Đọc/Ghi (R/W)**
     và **Chỉ đọc (R/O)** ngay cạnh thẻ lưu trữ.
3. **Lịch ghi hình Thẻ nhớ & Trạng thái ghi trực tiếp (Hikvision/EZVIZ)**:
   - Xem huy hiệu trạng thái thực tế từ camera: **Đang ghi / Không ghi**,
     bitrate hiện tại (`kbps`), số kết nối đang xem và dung lượng SD.
   - Chọn nhanh 1 chạm giữa 3 chế độ: **Ghi 24/7 Liên tục**, **Chỉ khi có chuyển
     động/sự kiện** hoặc **Tắt ghi thẻ**.
   - Bật/tắt **Ghi đè tự động khi đầy**, **Ghi âm kèm video**, chọn **Tiền ghi**
     (`0–30 giây`) và **Trễ dừng ghi** (`5 giây – 10 phút`).
   - Điều chỉnh **Tỷ lệ phân bổ thẻ nhớ** (Ảnh `%` / Video `%`) nếu model hỗ trợ,
     sau đó bấm **Lưu lịch ghi hình**.
4. **Ngày giờ, NTP & Múi giờ / DST**:
   - Bật **NTP**, bấm đồng bộ theo giờ trình duyệt hoặc chỉnh **Múi giờ** và
     **Giờ mùa hè (DST)** khi thiết bị hỗ trợ.
5. **Bảo mật & Tên thiết bị (Hikvision/EZVIZ)**:
   - Đổi **Tên thiết bị**, kiểm tra phương thức xác thực **Web / RTSP**, bật
     **Khóa đăng nhập sai**, **Chống tấn công** và đảm bảo **Telnet / SSH** đang
     tắt trên hệ thống sản xuất.
6. **Thông số Khả năng Thiết bị (Hikvision/EZVIZ)**:
   - Mở khung thu gọn **Khả năng thiết bị** để xem đúng chuẩn nén video
     (`H.264`/`H.265`), chuẩn âm thanh (`AAC`/`G.711`), độ phân giải tối đa,
     hỗ trợ **WDR**, **Che vùng riêng tư**, số **Preset PTZ** và sự kiện của
     đúng model đang kết nối.

## Lưu ý

- **Mặc định xuất xưởng của EZVIZ là ghi theo sự kiện**: nếu bạn cần xem lại
  liên tục 24/7 trên thẻ nhớ, hãy chọn **Ghi 24/7 Liên tục** và bật **Ghi đè tự
  động khi đầy**.
- Đồng hồ thiết bị lệch làm mốc thời gian bản ghi sai và tìm theo khoảng giờ ra
  kết quả rỗng; hãy bật NTP hoặc đồng bộ giờ trình duyệt.
- **Format thẻ nhớ** xóa toàn bộ bản ghi trên thiết bị và không thể hoàn tác.
- Camera EZVIZ qua cổng `8000` không hỗ trợ lịch **Tự khởi động lại** (chỉ có
  trên Dahua/Raysharp/Xiongmai). Sau khi bấm **Khởi động lại**, camera thường
  mất kết nối khoảng 30–60 giây.

> **Lưu ý:** bật **Mã hóa luồng (Stream Encryption)** sẽ mã hóa luồng video
> trực tiếp/RTSP bằng khóa thiết bị — chỉ bật khi hệ thống xem lại/đầu ghi của
> bạn đã cấu hình khóa giải mã tương ứng. Không tắt xác thực Web trên mạng dùng
> chung.

## Sự cố thường gặp

- **Thẻ nhớ EZVIZ có cắm nhưng chỉ có từng đoạn rời rạc, không ghi liên tục** →
  vào tab **Bảo trì → Lịch ghi hình Thẻ nhớ**, chuyển từ **Chỉ khi có chuyển
  động/sự kiện** sang **Ghi 24/7 Liên tục**, bật **Ghi đè tự động khi đầy** rồi
  bấm **Lưu**.
- **Format thẻ nhớ báo lỗi bảo vệ ghi / không thành công** → kiểm tra thẻ có
  đang bị đặt chế độ **Chỉ đọc (R/O)** không; chuyển lại về **Đọc/Ghi (R/W)**
  rồi thử format lại. Nếu vẫn lỗi, thẻ microSD có thể đã hỏng vật lý.
- **Huy hiệu báo "Không ghi" dù đã chọn Ghi 24/7** → kiểm tra thẻ nhớ có đang ở
  trạng thái `OK` không, có cần format lần đầu không, và dung lượng trống còn đủ
  hay đã tắt **Ghi đè tự động khi đầy**.
