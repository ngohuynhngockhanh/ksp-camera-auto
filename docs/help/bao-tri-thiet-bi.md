---
id: bao-tri-thiet-bi
title: "Thiết bị, Ổ cứng S.M.A.R.T., Lịch ghi hình, Nhật ký & Bảo trì"
section: cameras
order: 40
keywords: [thiết bị, bảo trì, khởi động lại, reboot, thẻ nhớ, ổ cứng, lưu trữ, NO_LOCAL_STOARGE, không có thẻ nhớ, format, tự khởi động, maintain, auto-maintenance, lịch ghi hình, ghi 24/7, ghi liên tục, ghi sự kiện, ghi đè, recycle, quota, chỉ đọc, dự phòng, redundant, RAID, DiskMode, DirverType, workstate, đang ghi, múi giờ, 720+offset, 1140, timeMin, DST, NTP, bảo mật, telnet, ssh, onvif, cgi, access filter, khóa đăng nhập, mã hóa luồng, khả năng thiết bị, capabilities, H.265+, SMART, smartSupported, nhiệt độ ổ cứng, quá nhiệt, bad sector, tài nguyên, CPU, RAM, uptime, nhật ký, audit log, OPLogQuery, tài khoản, phiên đăng nhập, online session, kick session, ngắt phiên, authorityLimited, onvif-only, 403, 501, sao lưu, backup, websocket backup, khôi phục an toàn, restore, OPDefaultConfig, RESTORE_EXCEPT_NETWORK, dahua, kbvision, imou, ezviz, hikvision, tvt, secuvision, nvms, xiongmai, xmeye, icsee, 34567, seetong, topsee, 8091, tiandy, raysharp, transkey, uniview, uniarch, tp-link, vigi, tapo, microsd]
ui: "#cameras"
covers: ["/api/reboot", "/api/storage", "/api/storage/property", "/api/storage/mode", "/api/storage/smart", "/api/record-schedule", "/api/autoreboot", "/api/device-time", "/api/security", "/api/capabilities", "/api/system/telemetry", "/api/device-logs", "/api/users-sessions", "/api/users-sessions/kick", "/api/users-sessions/user", "/api/config/backup", "/api/config/restore-safe", "/api/nvr/health", "/api/nvr/health/check", "/api/nvr/watchdog"]
related: [kho-camera, mang-ip-tinh, wifi, xem-lai, am-thanh-chuyen-dong, nvr-bridge, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Mọi thao tác cấp thiết bị — **Khởi động lại**, **Thẻ nhớ / Ổ cứng & Format**,
**Sức khỏe Ổ cứng & Thẻ nhớ (HDD S.M.A.R.T.)**, **Tài nguyên Hệ thống (CPU /
RAM / Uptime)**, **Lịch ghi hình (24/7 vs Sự kiện)**, **Ngày giờ / NTP / Múi giờ
& DST**, **Bảo mật dịch vụ & Tên thiết bị**, **Thông số khả năng phần cứng**,
**Nhật ký Hệ thống (Audit Logs)**, **Tài khoản & Phiên đăng nhập**, **Sao lưu &
Khôi phục An toàn** và **Tự khởi động lại** — tập trung trong tab **Bảo trì**
của trang chi tiết camera và đầu ghi. Hỗ trợ đầy đủ **Dahua / KBVision / Imou**
(cổng DVRIP `37777`/`8888`, không cần mở HTTP cổng `80`), **Hikvision / EZVIZ**
(cổng `8000`/`8443`), **TVT / Secuvision** (cổng `80`, song tầng NVMS-9000 XML +
ONVIF 19.6), **Xiongmai / XMEye** (cổng `34567`/`80`, tự đàm phán Sofia TCP &
HTTP CGI), **Seetong / Topsee** (cổng TCP `8091`), **Tiandy** (`80`/`8081`),
**Raysharp / Advantech** (`80`), **Uniview / Uniarch** (LAPI `80`), **TP-Link
VIGI / Tapo** (HTTPS `443` / ONVIF `2020`) và **ONVIF Đa Hãng** (`80` — khởi
động lại, ngày giờ/NTP, tài khoản, thông số khả năng).

## Cách dùng

### Thẻ nhớ / Ổ cứng, Chế độ ổ đĩa và Lịch ghi hình

1. Mở [Kho camera](#cameras), bấm vào hàng của thiết bị cần xem và chọn tab
   **Bảo trì** (cấu hình IP, Wi-Fi, cổng dịch vụ và đám mây nằm ở tab **Mạng**
   ngay cạnh).
2. **Thẻ nhớ / Ổ cứng, Chế độ ổ đĩa & Format**:
   - Xem dung lượng tổng, dung lượng trống và trạng thái thẻ nhớ/ổ cứng.
   - Chuyển chế độ hoạt động của từng ổ đĩa giữa **Đọc/Ghi (ReadWrite)**, **Chỉ
     đọc (ReadOnly)** và **Dự phòng (Redundant)** trên **Dahua/KBVision**,
     **Hikvision/EZVIZ**, **TVT / Secuvision** (hỗ trợ **RAID / DiskMode** khi
     đăng nhập tài khoản Web Admin) và **Xiongmai / XMEye** (đọc chuẩn trường
     `DirverType`, hỗ trợ thêm chế độ **Ảnh chụp / Snapshot**), cùng **Tiandy**
     (ổ cứng/thẻ nhớ), **Raysharp** (định dạng ổ đĩa được bảo vệ bằng mã hóa
     **TransKey**), **Uniview / Uniarch** (lưu trữ LAPI) và **TP-Link** (**thẻ
     nhớ microSD** trên Tapo, **ổ cứng HDD** trên đầu ghi VIGI).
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
   - Trên **TVT / Secuvision**, tài khoản **Web Admin** chỉnh đầy đủ lịch ghi
     hình và ghi đè vòng; tài khoản **ONVIF-only** chỉ xem trạng thái ghi hiện
     tại và báo giới hạn quyền (`403`) khi lưu.
   - Trên **Xiongmai / XMEye**, hỗ trợ chỉnh chế độ ghi, độ dài gói ghi
     (`PacketLength`), tiền ghi (`PreRecord`) và ghi đè khi đầy (`OverWrite`).
4. **Ngày giờ, NTP & Múi giờ / DST**:
   - Bật **NTP**, bấm đồng bộ theo giờ trình duyệt hoặc chỉnh **Múi giờ** và
     **Giờ mùa hè (DST)**.
   - Trên **Dahua/KBVision/Imou**, thao tác chạy trực tiếp qua cổng DVRIP
     (`37777`/`8888`), hoạt động ngay cả khi thiết bị tắt cổng `80` hoặc đổi
     cổng Web sang `81`.
   - Trên **TVT / Secuvision**, đồng hồ, **NTP**, **Múi giờ** và **DST** hoạt
     động đầy đủ trên **cả tài khoản Web Admin lẫn tài khoản ONVIF/RTSP** (hỗ
     trợ cả định dạng múi giờ POSIX có giờ mùa hè như AEDT).
   - Trên **Xiongmai / XMEye**, hỗ trợ đồng bộ giờ, **NTP**, **Múi giờ** (tự
     động quy đổi chuẩn phút lệch Tây UTC `timeMin` của XMEye, ví dụ Việt Nam
     `UTC+07:00` = `-420`) và **DST**.
   - Trên **Seetong / Topsee (TCP `8091`)**, đồng hồ, NTP, DST và múi giờ chạy
     trực tiếp qua cổng `8091`. Công cụ tự động quy đổi múi giờ sang chuẩn nội
     bộ `720 + số phút lệch UTC` của Seetong (ví dụ **Việt Nam `UTC+7` =
     `1140`**) và áp dụng ngay lập tức.
5. **Tự khởi động lại & Khả năng thiết bị**:
   - **Dahua / KBVision / Imou, Xiongmai / XMEye & Seetong / Topsee**: bật
     **Lịch tự khởi động lại** theo thứ trong tuần hoặc **Hằng ngày** và nhập
     giờ chạy (Xiongmai tự tương thích cả tên thứ ngắn/dài của các đời firmware
     và bảo toàn cài đặt tự xóa tệp cũ).
   - **TVT / Secuvision** (tài khoản Web Admin): bật **Tự động bảo trì
     (`Auto-Maintenance`)** theo chu kỳ `1–365 ngày` và giờ chạy `HH:MM`.
   - Mở khung **Khả năng thiết bị** để kiểm tra nhanh các chuẩn nén video
     (`H.264 / H.265 / H.265+` SmartCodec), âm thanh, giới hạn PTZ Preset và
     các tính năng AI/lưu trữ thực tế thiết bị hỗ trợ.

### Giám sát Sức khỏe Ổ cứng S.M.A.R.T. & Tài nguyên Hệ thống

1. Cuộn tới thẻ **Sức khỏe Ổ cứng & Thẻ nhớ (HDD S.M.A.R.T.)** trong tab **Bảo trì**:
   - **Dahua / KBVision / Imou, TVT / Secuvision (Web Admin), Tiandy & Uniview / Uniarch**:
     - Xem tên ổ đĩa (`/dev/sda`, `SATA-1` hoặc khe thẻ nhớ), mã model, số
       serial, dung lượng, số giờ chạy (**Power-On Hours**), số sector lỗi
       (**Reallocated / Pending / Uncorrectable**) và lỗi cáp SATA (**CRC Errors**).
     - Theo dõi huy hiệu **Nhiệt độ ổ cứng (°C)** tự động phân 3 ngưỡng an toàn:
       - **Dưới `55°C` (Xanh — Bình thường)**: ổ cứng hoạt động ổn định.
       - **`55–59°C` (Vàng — Cảnh báo nóng)**: nhiệt độ cao, nên kiểm tra quạt và
         luồng gió tủ đầu ghi.
       - **Từ `60°C` trở lên (Đỏ — Quá nhiệt nguy hiểm!)**: cần xử lý tản nhiệt
         hoặc kiểm tra ổ cứng ngay để tránh mất dữ liệu ghi hình.
     - Trên camera Dahua dùng thẻ microSD, thẻ hiển thị thêm thông tin nhận diện
       thẻ nhớ (**SD CID**). Cảnh báo quá nhiệt/bad sector của đầu ghi cũng tự
       động được đưa lên bảng kiểm tra sức khỏe NVR.
   - **Xiongmai / XMEye**:
     - Firmware XMEye không cung cấp giao thức đọc cảm biến nhiệt độ hay bảng
       thuộc tính ATA S.M.A.R.T., nên công cụ hiển thị trung thực trạng thái
       **Không hỗ trợ S.M.A.R.T. (`smartSupported: false`)** kèm sức khỏe ổ đĩa
       tổng hợp từ trạng thái `StorageInfo`, chế độ ổ đĩa (`DirverType`) và dung
       lượng thực tế — **tuyệt đối không giả lập nhiệt độ hay số bad sector**.
2. Xem thẻ **Tài nguyên Hệ thống (System Telemetry)** để theo dõi thông tin phần
   cứng, phiên bản firmware, thời gian chạy liên tục (**Uptime** — hỗ trợ trên
   Dahua và Xiongmai), và trên **Dahua / KBVision / Imou** theo dõi thêm mức
   sử dụng **CPU (%)** và thanh **RAM đã dùng / tổng (MB)** (trên TVT và
   Xiongmai, vì firmware không xuất bộ đếm CPU%/RAM% thô nên các chỉ số này hiển
   thị `0` trung thực).

### Nhật ký Hệ thống, Tài khoản & Phiên đăng nhập (Dahua, TVT & Xiongmai)

1. **Nhật ký Hệ thống (Device Audit Logs)**:
   - Chọn khoảng **Từ ngày/giờ** — **Đến ngày/giờ** và bấm **Tra cứu** để xem
     bảng nhật ký (`Thời gian | Loại | Tài khoản | Chi tiết`) như đăng nhập,
     thay đổi cấu hình, khởi động lại hoặc sự kiện ổ cứng.
   - Hỗ trợ phân trang đầy đủ trên **Dahua / KBVision**, **TVT / Secuvision**
     (tài khoản Web Admin) và **Xiongmai / XMEye** (tự động phân trang 128 dòng/lượt
     qua **`OPLogQuery`** trên cả Sofia lẫn HTTP CGI).
   - Dữ liệu nhạy cảm (như trường mật khẩu/token) được tự động lọc bỏ khỏi chi
     tiết nhật ký.
2. **Tài khoản & Phiên đăng nhập (Users & Active Sessions)**:
   - Xem danh sách tài khoản, nhóm quyền (không bao giờ hiển thị mật khẩu hoặc
     chuỗi băm mật khẩu) và trên **Dahua / KBVision** hoặc **TVT / Secuvision
     (tài khoản Web Admin)** xem bảng **các phiên đang đăng nhập trực tuyến
     (Online Sessions)** (địa chỉ IP khách, loại kết nối, thời điểm đăng nhập).
   - Bấm **Ngắt phiên (Kick)** (chỉ hỗ trợ trên **Dahua / KBVision / Imou**) bên
     cạnh một phiên lạ hoặc bị treo để đá kết nối đó ra khỏi thiết bị ngay lập
     tức. Trên **TVT** và **Xiongmai**, firmware không cung cấp lệnh đá phiên
     nên nút **Ngắt phiên** tự động ẩn.
   - Dùng biểu mẫu **Tạo tài khoản** / **Xóa tài khoản** khi cần cấp quyền xem
     riêng cho nhân viên vận hành (hỗ trợ trên Dahua, TVT và Xiongmai khi tài
     khoản đang dùng đủ quyền quản trị).
   - Trên **Xiongmai / XMEye** (khi tài khoản bị giới hạn quyền `Ret = 107`) và
     **TVT / Secuvision** (tài khoản ONVIF-only), thẻ tự chuyển sang chế độ chỉ
     xem kèm huy hiệu **Giới hạn quyền (`authorityLimited`)** thay vì báo lỗi
     toàn trang.
3. **Bảo mật & Khả năng thiết bị**:
   - Đổi **Tên thiết bị**, bật **Khóa đăng nhập sai**, đảm bảo **Telnet / SSH**
     đang tắt trên hệ thống sản xuất, và kiểm soát dịch vụ **ONVIF**, **CGI**,
     **Bộ lọc IP** (`AccessFilter` trên Dahua, `Black/WhiteList` và Chính sách
     mật khẩu trên TVT, `NetIPFilter` trên Xiongmai).
   - Mở khung **Khả năng thiết bị** để xem đúng chuẩn nén video/âm thanh, độ
     phân giải tối đa, hỗ trợ WDR, SMD, Răn đe chủ động, PTZ Preset và số kênh.

### Sao lưu & Khôi phục An toàn (Dahua, TVT, Xiongmai, Tiandy, Raysharp & Uniview)

1. Cuộn tới thẻ **Sao lưu & Khôi phục An toàn** trong tab **Bảo trì**:
   - Bấm **Sao lưu cấu hình** để xuất gói cấu hình trên thiết bị và nhận biên
     bản kiểm chứng an toàn gồm dung lượng (`sizeBytes`), mã băm `SHA-256` và
     danh sách các mục cấu hình đã sao lưu (không bao giờ làm lộ mật khẩu thô ra
     trình duyệt):
     - **TVT / Secuvision** (tài khoản Web Admin): tải gói cấu hình nhị phân qua
       kênh **WebSocket** trực tiếp từ đầu ghi và chỉ trả về biên bản kiểm chứng
       an toàn.
     - **Xiongmai / XMEye**: ưu tiên xuất nhị phân Sofia và **tự động chuyển
       sang gói sao lưu JSON đã lọc sạch mọi khóa bí mật** kèm mã băm `SHA-256`
       khi kết nối qua HTTP CGI cổng `80` hoặc khi tài khoản bị giới hạn quyền
       xuất nhị phân.
   - Bấm **Khôi phục an toàn (Giữ nguyên mạng)** khi cần đưa cấu hình hình ảnh,
     lịch ghi và cảnh báo về mặc định nhà sản xuất mà **không làm mất kết nối từ
     xa**. Hệ thống bắt buộc xác nhận cụm từ `RESTORE_EXCEPT_NETWORK` trước khi
     gửi lệnh xuống thiết bị:
     - **Dahua / KBVision**: giữ nguyên các bảng `Network`, `WLan`, `DVRIP`,
       `Web`, `Https`, `RTSP` và `User`.
     - **TVT / Secuvision** (tài khoản Web Admin): bật cờ giữ nguyên mạng
       (`exceptNetworkConfigSwitch = true`) để bảo toàn IP, gateway, DNS và cổng.
     - **Xiongmai / XMEye**: gọi lệnh **`OPDefaultConfig`** luôn khóa giữ
       nguyên cấu hình mạng (`NetCommon`, `NetServer`) và tài khoản (`Account`).
     - **Tiandy, Raysharp & Uniview**: đều hỗ trợ **khôi phục an toàn giữ nguyên
       mạng** (IP, cổng, tài khoản được bảo toàn để không mất kết nối từ xa; trên
       Raysharp thao tác sao lưu/khôi phục dùng xác thực mã hóa **TransKey**).

> **Lưu ý:** đối với đầu ghi NVR/XVR **Dahua/KBVision**, **TVT / Secuvision**,
> **Xiongmai / XMEye**, **Tiandy**, **Raysharp**, **Uniview / Uniarch**,
> **TP-Link VIGI** và **ONVIF Đa Hãng** (chỉ xem), tab **Bảo trì** còn hiển thị
> thẻ **Kênh NVR Trực tiếp & Quản lý**. Xem hướng dẫn chi tiết tại
> [Cầu nối & Quản lý Kênh NVR](#help/nvr-bridge).

## Lưu ý

- **Tài khoản TVT chỉ có quyền ONVIF/RTSP (`403`)**: nếu đầu ghi TVT trong kho
  đang dùng tài khoản ONVIF/RTSP (chẳng hạn tài khoản chuyên cấp luồng RTSP
  thay vì Web Admin), các thao tác khởi động lại, đồng bộ giờ/NTP/DST và xem
  trạng thái cơ bản vẫn chạy bình thường; còn các mục chuyên sâu chỉ có trên
  NVMS-9000 XML (Ổ cứng/Format, RAID/DiskMode, HDD S.M.A.R.T., lưu Lịch ghi
  hình, Auto-Maintenance, Nhật ký kiểm toán, Sao lưu WebSocket và Khôi phục an
  toàn) sẽ hiển thị **thông báo giới hạn quyền (`403`)** nhẹ nhàng thay vì lỗi
  treo trang. Để dùng đầy đủ toàn bộ tính năng, hãy cập nhật tài khoản Web Admin
  trong [Kho camera](#cameras).
- **Camera Seetong / Topsee không có khe thẻ nhớ (`NO_LOCAL_STOARGE`)**: các mẫu
  phổ biến như `TR38Y22` và `TR38Y51` không có bộ nhớ cục bộ (`NO_LOCAL_STOARGE`
  / `no_record`) nên khu vực lưu trữ hiển thị gọn huy hiệu **"Không có thẻ nhớ /
  lưu trữ nội bộ"** thay vì báo lỗi. Đồng thời, các thẻ không áp dụng (Lịch ghi
  hình, Format, HDD S.M.A.R.T., Kênh NVR, Nhật ký kiểm toán, Quản lý tài khoản /
  phiên) sẽ tự ẩn gọn gàng; hai lệnh phá hủy **Factory Reset** và **Format thẻ**
  cố ý không được mở cho Seetong để bảo vệ an toàn thiết bị.
- **Khôi phục an toàn (`RESTORE_EXCEPT_NETWORK`)** luôn bảo toàn cấu hình mạng
  (IP, gateway, DNS, cổng dịch vụ) và tránh ngắt kết nối điều khiển từ xa trên
  Dahua, TVT, Xiongmai, Tiandy, Raysharp và Uniview.
- **Camera IP nhỏ Raysharp, TP-Link (qua dự phòng ONVIF `:2020`) & ONVIF Đa
  Hãng**: những thẻ không có trên phần cứng/giao thức (như HDD S.M.A.R.T., nhật
  ký, sao lưu) sẽ hiện thông báo **"Thiết bị không hỗ trợ"** (`501`) hoặc
  **"không đủ quyền"** (`403`) nhẹ nhàng thay vì gây lỗi trang.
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
- **Đầu ghi Xiongmai / XMEye báo không có nhiệt độ S.M.A.R.T.
  (`smartSupported: false`)** → đây là hành vi trung thực vì firmware XMEye
  không cung cấp giao thức đọc cảm biến nhiệt độ hay ATA S.M.A.R.T.; hệ thống
  vẫn theo dõi tình trạng lỗi ổ cứng và dung lượng thực tế từ `StorageInfo`.
- **Đầu ghi TVT hiển thị thông báo giới hạn quyền (`403`) ở S.M.A.R.T., Ổ cứng,
  Nhật ký hoặc Sao lưu** → tài khoản khai báo trong [Kho camera](#cameras) chỉ
  có quyền ONVIF/RTSP; đổi sang tài khoản quản trị Web (`admin`) của đầu ghi TVT
  rồi tải lại trang.
- **Thẻ Tài khoản & Phiên trên Xiongmai hiện huy hiệu `Giới hạn quyền`
  (`authorityLimited`)** → tài khoản đang dùng bị firmware XMEye từ chối quyền
  đọc bảng người dùng (`Ret = 107`); dùng tài khoản quản trị gốc của đầu ghi nếu
  cần thêm/xóa tài khoản.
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
