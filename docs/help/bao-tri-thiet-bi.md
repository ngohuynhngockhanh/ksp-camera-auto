---
id: bao-tri-thiet-bi
title: "Thiết bị, Ổ cứng S.M.A.R.T., Lịch ghi hình, Nhật ký & Bảo trì"
section: cameras
order: 40
keywords: [thiết bị, bảo trì, khởi động lại, reboot, thẻ nhớ, ổ cứng, lưu trữ, NO_LOCAL_STOARGE, không có thẻ nhớ, format, tự khởi động, maintain, lịch ghi hình, ghi 24/7, ghi liên tục, ghi sự kiện, ghi đè, recycle, quota, chỉ đọc, dự phòng, redundant, workstate, đang ghi, múi giờ, 720+offset, 1140, DST, NTP, bảo mật, telnet, ssh, onvif, cgi, access filter, khóa đăng nhập, mã hóa luồng, khả năng thiết bị, capabilities, H.265+, SMART, nhiệt độ ổ cứng, quá nhiệt, bad sector, tài nguyên, CPU, RAM, uptime, nhật ký, audit log, tài khoản, phiên đăng nhập, kick session, ngắt phiên, sao lưu, backup, khôi phục an toàn, restore, RESTORE_EXCEPT_NETWORK, dahua, kbvision, imou, ezviz, hikvision, seetong, topsee, 8091]
ui: "#cameras"
covers: ["/api/reboot", "/api/storage", "/api/storage/property", "/api/storage/mode", "/api/storage/smart", "/api/record-schedule", "/api/autoreboot", "/api/device-time", "/api/security", "/api/capabilities", "/api/system/telemetry", "/api/device-logs", "/api/users-sessions", "/api/users-sessions/kick", "/api/users-sessions/user", "/api/config/backup", "/api/config/restore-safe", "/api/nvr/health", "/api/nvr/health/check", "/api/nvr/watchdog"]
related: [kho-camera, mang-ip-tinh, wifi, xem-lai, am-thanh-chuyen-dong, nvr-bridge]
---
## Mục đích

Mọi thao tác cấp thiết bị — **Khởi động lại**, **Thẻ nhớ / Ổ cứng & Format**,
**Sức khỏe Ổ cứng & Thẻ nhớ (HDD S.M.A.R.T.)**, **Tài nguyên Hệ thống (CPU /
RAM / Uptime)**, **Lịch ghi hình (24/7 vs Sự kiện)**, **Ngày giờ / NTP / Múi giờ
& DST**, **Bảo mật dịch vụ & Tên thiết bị**, **Thông số khả năng phần cứng**,
**Nhật ký Hệ thống (Audit Logs)**, **Tài khoản & Phiên đăng nhập**, **Sao lưu &
Khôi phục An toàn** và **Tự khởi động lại** — tập trung trong tab **Bảo trì**
của trang chi tiết camera và đầu ghi (hỗ trợ đầy đủ **Dahua / KBVision / Imou**
trực tiếp qua cổng DVRIP `37777`/`8888` không cần mở HTTP cổng `80`,
**Hikvision / EZVIZ** qua cổng `8000`/`8443`, và **Seetong / Topsee** qua cổng
TCP `8091` cho Khởi động lại, Tự khởi động lại, Ngày giờ/NTP/Múi giờ, Lưu trữ
và Khả năng thiết bị).

## Cách dùng

### Thẻ nhớ / Ổ cứng, Chế độ ổ đĩa và Lịch ghi hình

1. Mở [Kho camera](#cameras), bấm vào hàng của thiết bị cần xem và chọn tab
   **Bảo trì** (cấu hình IP, Wi-Fi, cổng dịch vụ và đám mây nằm ở tab **Mạng**
   ngay cạnh).
2. **Thẻ nhớ / Ổ cứng & Format**:
   - Xem dung lượng tổng, dung lượng trống và trạng thái thẻ nhớ/ổ cứng.
   - Chuyển chế độ hoạt động của từng ổ đĩa giữa **Đọc/Ghi (ReadWrite)**, **Chỉ
     đọc (ReadOnly)** và **Dự phòng (Redundant)** trên cả **Dahua/KBVision** lẫn
     **Hikvision/EZVIZ**.
   - Bấm **Format thẻ nhớ / ổ cứng** (yêu cầu xác nhận) để định dạng thẻ/ổ mới
     hoặc xử lý lỗi lưu trữ.
3. **Lịch ghi hình & Trạng thái ghi trực tiếp**:
   - Xem huy hiệu trạng thái thực tế từ thiết bị: **Đang ghi / Không ghi**,
     bitrate hiện tại, số kết nối đang xem và dung lượng lưu trữ.
   - Chọn nhanh giữa 3 chế độ: **Ghi 24/7 Liên tục**, **Chỉ khi có chuyển
     động/sự kiện** (theo lịch) hoặc **Tắt ghi**.
   - Bật/tắt **Ghi đè tự động khi đầy**, **Ghi âm kèm video**, chỉnh **Tiền ghi**,
     **Trễ dừng ghi** hoặc **Tỷ lệ phân bổ thẻ nhớ** (khi model hỗ trợ), rồi bấm
     **Lưu lịch ghi hình**.
4. **Ngày giờ, NTP & Múi giờ / DST**:
   - Bật **NTP**, bấm đồng bộ theo giờ trình duyệt hoặc chỉnh **Múi giờ** và
     **Giờ mùa hè (DST)**. Trên Dahua/KBVision/Imou, thao tác chạy trực tiếp qua
     cổng DVRIP (`37777`/`8888`), hoạt động ngay cả khi thiết bị tắt cổng `80`
     hoặc đổi cổng Web sang `81`.
   - Trên **Seetong / Topsee (TCP `8091`)**, đồng hồ, NTP, DST và múi giờ chạy
     trực tiếp qua cổng `8091`. Công cụ tự động quy đổi múi giờ sang chuẩn nội
     bộ `720 + số phút lệch UTC` của Seetong (ví dụ **Việt Nam `UTC+7` =
     `1140`**) và áp dụng ngay lập tức.
5. **Tự khởi động lại & Khả năng thiết bị (bao gồm Seetong / Topsee)**:
   - Bật **Lịch tự khởi động lại** theo thứ trong tuần hoặc **Hằng ngày** và
     nhập giờ chạy (`HH:MM:SS`, hệ thống tự chuẩn hóa định dạng giờ của Seetong).
   - Mở khung **Khả năng thiết bị** để kiểm tra nhanh các chuẩn nén video
     (`H.264 / H.265 / H.265+` SmartCodec), âm thanh (`G.711` trên Seetong) và
     dải FPS tối đa thực tế theo từng độ phân giải.

### Giám sát Sức khỏe Ổ cứng S.M.A.R.T. & Tài nguyên Hệ thống (Dahua / KBVision / Imou)

1. Cuộn tới thẻ **Sức khỏe Ổ cứng & Thẻ nhớ (HDD S.M.A.R.T.)** trong tab **Bảo trì**:
   - Xem tên ổ đĩa (`/dev/sda`, `/dev/sdb` hoặc khe thẻ nhớ), mã model, số serial,
     dung lượng, số giờ chạy (**Power-On Hours**), số sector lỗi
     (**Reallocated / Pending / Uncorrectable**) và lỗi cáp SATA (**CRC Errors**).
   - Theo dõi huy hiệu **Nhiệt độ ổ cứng (°C)** tự động phân ngưỡng an toàn:
     - **Dưới `55°C` (Xanh — Bình thường)**: ổ cứng hoạt động ổn định.
     - **`55–59°C` (Vàng — Cảnh báo nóng)**: nhiệt độ cao, nên kiểm tra quạt và
       luồng gió tủ đầu ghi.
     - **Từ `60°C` trở lên (Đỏ — Quá nhiệt nguy hiểm!)**: cần xử lý tản nhiệt
       hoặc kiểm tra ổ cứng ngay để tránh mất dữ liệu ghi hình.
   - Trên camera dùng thẻ microSD, thẻ sẽ hiển thị thông tin nhận diện thẻ nhớ
     (**SD CID**). Cảnh báo quá nhiệt/bad sector của đầu ghi cũng tự động được
     đưa lên bảng kiểm tra sức khỏe NVR.
2. Xem thẻ **Tài nguyên Hệ thống (System Telemetry)** để theo dõi mức sử dụng
   **CPU (%)**, thanh **RAM đã dùng / tổng (MB)**, thời gian chạy liên tục
   (**Uptime**), mã phần cứng và phiên bản firmware.

### Nhật ký Hệ thống, Tài khoản & Phiên đăng nhập (Dahua / KBVision / Imou)

1. **Nhật ký Hệ thống (Device Audit Logs)**:
   - Chọn khoảng **Từ ngày/giờ** — **Đến ngày/giờ** và bấm **Tra cứu** để xem
     bảng nhật ký (`Thời gian | Loại | Tài khoản | Chi tiết`) như đăng nhập,
     thay đổi cấu hình, khởi động lại hoặc sự kiện ổ cứng.
   - Dữ liệu nhạy cảm (như trường mật khẩu/token) được tự động lọc bỏ khỏi chi
     tiết nhật ký.
2. **Tài khoản & Phiên đăng nhập (Users & Active Sessions)**:
   - Xem danh sách tài khoản, nhóm quyền (không bao giờ hiển thị mật khẩu hoặc
     chuỗi băm mật khẩu) và bảng các phiên đang đăng nhập trực tiếp từ xa (địa
     chỉ IP khách, loại kết nối, thời điểm đăng nhập).
   - Bấm **Ngắt phiên (Kick)** bên cạnh một phiên lạ hoặc bị treo để đá kết nối
     đó ra khỏi thiết bị ngay lập tức.
   - Dùng biểu mẫu **Tạo tài khoản** / **Xóa tài khoản** khi cần cấp quyền xem
     riêng cho nhân viên vận hành.
3. **Bảo mật & Khả năng thiết bị**:
   - Đổi **Tên thiết bị**, bật **Khóa đăng nhập sai**, đảm bảo **Telnet / SSH**
     đang tắt trên hệ thống sản xuất, và trên Dahua/KBVision có thể kiểm soát
     thêm công tắc **ONVIF**, **CGI** và **Bộ lọc truy cập (AccessFilter)**.
   - Mở khung **Khả năng thiết bị** để xem đúng chuẩn nén video/âm thanh, độ
     phân giải tối đa, hỗ trợ WDR, SMD, Răn đe chủ động, PTZ Preset và số kênh.

### Sao lưu & Khôi phục An toàn (Dahua / KBVision / Imou)

1. Cuộn tới thẻ **Sao lưu & Khôi phục An toàn** trong tab **Bảo trì**:
   - Bấm **Sao lưu cấu hình** để xuất gói cấu hình trên thiết bị và nhận biên
     bản kiểm chứng an toàn gồm dung lượng (`sizeBytes`), mã băm `SHA-256` và
     danh sách các mục cấu hình đã sao lưu (không làm lộ mật khẩu thô ra trình
     duyệt).
   - Bấm **Khôi phục an toàn (Giữ nguyên mạng)** khi cần đưa cấu hình hình ảnh,
     lịch ghi và cảnh báo về mặc định nhà sản xuất mà **không làm mất kết nối từ
     xa**. Hệ thống bắt buộc xác nhận cụm từ `RESTORE_EXCEPT_NETWORK` trước khi
     gửi lệnh xuống thiết bị.

> **Lưu ý:** đối với đầu ghi NVR/XVR Dahua/KBVision, tab **Bảo trì** còn hiển
> thị thẻ **Kênh NVR Trực tiếp & Quản lý** (quét camera LAN từ đầu ghi, thêm /
> sửa / xóa kênh). Xem hướng dẫn chi tiết tại [Cầu nối & Quản lý Kênh NVR](#help/nvr-bridge).

## Lưu ý

- **Camera Seetong / Topsee không có khe thẻ nhớ (`NO_LOCAL_STOARGE`)**: các mẫu
  phổ biến như `TR38Y22` và `TR38Y51` không có bộ nhớ cục bộ (`NO_LOCAL_STOARGE`
  / `no_record`) nên khu vực lưu trữ hiển thị gọn huy hiệu **"Không có thẻ nhớ /
  lưu trữ nội bộ"** thay vì báo lỗi. Đồng thời, các thẻ không áp dụng (Lịch ghi
  hình, Format, HDD S.M.A.R.T., Kênh NVR, Nhật ký kiểm toán, Quản lý tài khoản /
  phiên) sẽ tự ẩn gọn gàng; hai lệnh phá hủy **Factory Reset** và **Format thẻ**
  cố ý không được mở cho Seetong để bảo vệ an toàn thiết bị.
- **Khôi phục an toàn (`RESTORE_EXCEPT_NETWORK`)** mặc định giữ lại các bảng
  `Network`, `WLan`, `DVRIP`, `Web`, `Https`, `RTSP` và `User` để giữ nguyên IP,
  Wi-Fi, cổng dịch vụ và tài khoản quản trị — tránh mất điều khiển thiết bị từ xa.
- **Mặc định xuất xưởng của EZVIZ là ghi theo sự kiện**: nếu bạn cần xem lại
  liên tục 24/7 trên thẻ nhớ, hãy chọn **Ghi 24/7 Liên tục** và bật **Ghi đè tự
  động khi đầy**.
- Đồng hồ thiết bị lệch làm mốc thời gian bản ghi sai và tìm theo khoảng giờ ra
  kết quả rỗng; hãy bật NTP hoặc đồng bộ giờ trình duyệt.
- **Format thẻ nhớ / ổ cứng** xóa toàn bộ bản ghi trên thiết bị và không thể hoàn tác.
- Nếu thiết bị hiển thị huy hiệu **Giới hạn quyền (Authority Limited)** ở thẻ
  Bảo mật hoặc Tài khoản/Phiên, nghĩa là tài khoản đang cấu hình không có đủ
  quyền quản trị (`admin`); các mục bị giới hạn sẽ tự chuyển sang chế độ chỉ xem
  hoặc ẩn bớt thay vì làm lỗi toàn bộ trang.

> **Lưu ý:** bật **Mã hóa luồng (Stream Encryption)** trên Hikvision/EZVIZ sẽ
> mã hóa luồng video trực tiếp/RTSP bằng khóa thiết bị — chỉ bật khi hệ thống
> xem lại/đầu ghi của bạn đã cấu hình khóa giải mã tương ứng. Không tắt xác thực
> Web trên mạng dùng chung.

## Sự cố thường gặp

- **Ổ cứng NVR báo cảnh báo vàng (`55–59°C`) hoặc đỏ (`≥60°C`)** → vệ sinh lưới
  lọc bụi, kiểm tra quạt tản nhiệt đầu ghi và đảm bảo đầu ghi không đặt trong tủ
  kín bí nhiệt; nếu xuất hiện **Reallocated / Pending / Uncorrectable Sectors**
  tăng dần, hãy sao lưu dữ liệu và lên kế hoạch thay ổ cứng mới.
- **Tra cứu Nhật ký Hệ thống trên camera Imou trả về danh sách trống** → nhiều
  mẫu camera Imou tiêu dùng (như `IPC-A22EP-D`, `IPC-A32EP-L`) không lưu nhật
  ký cục bộ trên flash (`MaxSize = 0`); đây là hành vi bình thường của firmware.
- **Bấm Ngắt phiên (Kick) hoặc Tạo/Xóa tài khoản báo từ chối quyền** → kiểm tra
  lại tài khoản đăng nhập vào thiết bị trong [Kho camera](#cameras) phải thuộc
  nhóm `admin`, đồng thời tài khoản đang đăng nhập web kspcam phải có quyền Admin.
- **Thẻ nhớ EZVIZ có cắm nhưng chỉ có từng đoạn rời rạc, không ghi liên tục** →
  vào tab **Bảo trì → Lịch ghi hình Thẻ nhớ**, chuyển từ **Chỉ khi có chuyển
  động/sự kiện** sang **Ghi 24/7 Liên tục**, bật **Ghi đè tự động khi đầy** rồi
  bấm **Lưu**.
- **Mở tab Bảo trì của camera Seetong thấy báo "Không có thẻ nhớ / lưu trữ nội
  bộ" và không thấy khung Lịch ghi hình hay S.M.A.R.T.** → đây là hành vi bình
  thường trên các camera Seetong không gắn khe thẻ nhớ (`TR38Y22` / `TR38Y51`,
  cờ `NO_LOCAL_STOARGE`); ghi hình cho các camera này thực hiện tập trung trên
  Shinobi NVR.
- **Format thẻ nhớ / ổ cứng báo lỗi bảo vệ ghi** → kiểm tra ổ/thẻ có đang đặt ở
  chế độ **Chỉ đọc (ReadOnly)** không; chuyển lại về **Đọc/Ghi (ReadWrite)** rồi
  thử format lại.
