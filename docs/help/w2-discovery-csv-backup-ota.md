---
id: w2-discovery-csv-backup-ota
title: "Quét theo NIC, Khôi phục IP DHCP, CSV, Tuần tra PTZ, Sao lưu .kspcfg & OTA"
section: admin
order: 85
keywords: [nic, card mạng, interfaces, dhcp, ip recovery, khôi phục ip, mac, serial, csv, nhập csv, xuất csv, 200 camera, ptz patrol, tuần tra ptz, preset, dwell, backup, sao lưu, kspcfg, pbkdf2, aes-256-gcm, support bundle, gói hỗ trợ, ẩn mật khẩu, redacted, ota, cập nhật, ed25519, sha256, rollback, blocklist]
covers: ["/api/scan/interfaces", "/api/ip-recovery/status", "/api/ip-recovery/run", "/api/cameras/csv", "/api/cameras/csv/import", "/api/ptz/patrol", "/api/backup/kspcfg/export", "/api/backup/kspcfg/import", "/api/support/bundle", "/api/updater/check", "/api/updater/apply"]
related: [quet-lan, kho-camera, ptz, scheduler, bao-tri-thiet-bi, mcp-server]
---
## Mục đích

Tập hợp các công cụ vận hành quy mô lớn giúp quản trị viên triển khai nhanh, giữ hệ thống ổn định khi IP camera thay đổi theo DHCP, sao lưu cấu hình mã hóa an toàn, trích xuất gói chẩn đoán sạch bí mật và cập nhật phần mềm có chữ ký số Ed25519.

## Quét LAN theo từng card mạng (Per-NIC) & Khôi phục IP DHCP

- **Liệt kê card mạng hoạt động (`GET /api/scan/interfaces`)**: trả về danh sách giao diện mạng vật lý đang bật (tự loại bỏ loopback và giao diện ảo) kèm địa chỉ IPv4, dải mạng CIDR và địa chỉ MAC.
- **Quét theo NIC (`POST /api/scan`)**: truyền thêm trường tùy chọn `iface` (ví dụ `eth0`, `end0`) để giới hạn kết quả dò UDP trong đúng dải mạng của card đó, hoặc tự động điền `subnet` khi chạy chế độ `nmap`.
- **Khôi phục IP DHCP tự động (`GET /api/ip-recovery/status`, `POST /api/ip-recovery/run`)**: dò lại các camera đang ngoại tuyến theo địa chỉ MAC hoặc số Serial đã chuẩn hóa từ kết quả quét LAN mới, cập nhật IP trong kho camera mà vẫn giữ nguyên ID, mật khẩu và liên kết lịch trình, kèm nhật ký kiểm toán. Hỗ trợ `dry_run: true` để xem trước trước khi ghi.

## Nhập / Xuất CSV không mật khẩu (tối đa 200 camera)

- **Xuất danh sách (`GET /api/cameras/csv`)**: tải tệp CSV chuẩn gồm các cột `id,name,vendor,ip,port,rtsp_port,http_port,username,channel,location,tags`. Tuyệt đối không xuất mật khẩu camera hoặc thông tin xác thực proxy.
- **Nhập hàng loạt (`POST /api/cameras/csv/import`)**: kiểm tra hợp lệ và nhập tối đa **200 camera** mỗi lần. Hỗ trợ chế độ `dry_run: true` xem trước danh sách tạo mới/cập nhật/lỗi. Khi cập nhật trùng `id` đã có trong kho, mật khẩu đã mã hóa hiện tại luôn được bảo toàn tuyệt đối.

## Lập lịch tuần tra PTZ (PTZ Preset Patrol)

- **Điều khiển & lập lịch (`GET /api/ptz/patrol`, `POST /api/ptz/patrol`)**: cho phép camera PTZ di chuyển tuần tự qua các bước điểm đặt sẵn `[ { "preset": 1, "dwell_sec": 10 } ]` với giới hạn an toàn động cơ (`dwell_sec` từ 2 đến 3600 giây, tối đa 32 bước), hỗ trợ dừng khẩn cấp sạch sẽ và tích hợp loại tác vụ `ptz_patrol` vào [Lịch tự động](#help/scheduler).

## Sao lưu mã hóa `.kspcfg` & Gói chẩn đoán `SupportBundle.zip`

- **Sao lưu & khôi phục mã hóa (`POST /api/backup/kspcfg/export`, `POST /api/backup/kspcfg/import`)**: chỉ dành cho tài khoản quản trị (Admin). Dữ liệu cấu hình, kho camera và lịch trình được nén và mã hóa xác thực bằng **PBKDF2-HMAC-SHA256** (100.000 vòng lặp, salt ngẫu nhiên 16 byte) kết hợp **AES-256-GCM** với mật khẩu do quản trị viên đặt (tối thiểu 8 ký tự). Hỗ trợ `dry_run: true` khi khôi phục.
- **Xuất gói chẩn đoán (`GET /api/support/bundle`)**: tạo tệp `SupportBundle.zip` gồm thông số hệ thống, cấu hình đã làm sạch, danh sách camera đã che thông tin nhạy cảm, nhật ký gần đây và tệp kiểm toàn vẹn `SHA256SUMS.txt`. Mọi mật khẩu camera/NVR, khóa API, token ghép nối, khóa ký và token thông báo đều được thay thế hoàn toàn bằng chuỗi che ẩn (`REDACTED`).

## Tự cập nhật OTA có chữ ký số Ed25519

- **Kiểm tra phiên bản (`GET /api/updater/check`)**: chế độ chỉ đọc, kiểm tra manifest từ máy chủ OTA HTTPS, đối chiếu danh sách phiên bản bị chặn (`.blocklist`) và xác minh chữ ký số **Ed25519** trên mã băm **SHA-256** hex chữ thường mà không tải hay thay đổi tệp thực thi.
- **Áp dụng cập nhật (`POST /api/updater/apply`)**: chỉ cho phép thực hiện từ giao diện Web Admin với xác nhận tường minh (`confirm: true`), không mở qua công cụ MCP. Gói tải về trong thư mục tạm `.dl/` phải khớp 100% SHA-256 và chữ ký Ed25519 trước khi tráo tệp thực thi nguyên tử. Nếu phiên bản mới khởi động lỗi 3 lần liên tiếp (`.health`), hệ thống tự động đưa vào `.blocklist` và khôi phục bản trước đó.

## Lưu ý

- Mọi thao tác sao lưu, khôi phục `.kspcfg`, tải `SupportBundle.zip` và áp dụng OTA đều giới hạn riêng cho quyền quản trị (Admin).
- Các công cụ MCP tương ứng (`kspcam_list_nics`, `kspcam_export_cameras_csv`, `kspcam_ip_recovery_status`, `kspcam_updater_check`) tuân thủ nguyên tắc chỉ đọc/xem trước và không bao giờ tiết lộ mật khẩu hay thực thi lệnh ghi đè cấu hình/OTA.
- Thiết bị khi xuất xưởng được tích hợp sẵn kênh cập nhật chính hãng; nếu cần hỗ trợ cấu hình chứng chỉ xác thực OTA hoặc nâng cấp gói tính năng, vui lòng liên hệ Công ty Cổ phần iNut (iNut JSC).
