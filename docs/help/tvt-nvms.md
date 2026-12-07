---
id: tvt-nvms
title: "Cấu hình Đầu ghi & Camera TVT / Secuvision (NVMS-9000 & ONVIF Profile S/G)"
section: admin
order: 37
keywords: [tvt, secuvision, speco, nvms, nvms-9000, onvif, profile-g, chid, nvr-0816b2, nvr-0804b1, smarttrack, smart, poe, nvr]
ui: ""
covers: []
related: [mcp-server, kho-camera, nvr-bridge, bao-tri-thiet-bi, hinh-anh-mau-sac, am-thanh-chuyen-dong, ptz, mang-ip-tinh, shinobi-nvr]
---
## Mục đích

Hỗ trợ quản trị toàn diện và trích xuất ghi hình Hybrid `0% CPU` cho dòng đầu
ghi NVR và Camera IP của **Shenzhen TVT Digital Technology (`vendor: tvt`)**,
bao gồm các dòng OEM quốc tế như **Secuvision** (`NVR-0804B1-4P`,
`NVR-0808B2-8P`, `NVR-0816B2-16P`) và **Speco Technologies N9K** bằng kiến trúc
đa tầng thuần Go (`CGO_ENABLED=0`):

1. **Tầng HTTP XML `NVMS-9000` trên cổng `80` (`/reqLogin` + `/doLogin`)**:
   - Xác thực 2 bước thách thức `MD5` + `SHA-512` kèm phiên WebSocket nhị phân
     và mã hóa mật khẩu camera IP khi quản lý kênh NVR.
   - Mở khóa đầy đủ 8 tab chi tiết, 30 công cụ MCP chung và bộ quản trị NVR nâng
     cao: mã hóa luồng chính/phụ, chỉnh màu/ISP đầy đủ, OSD + Watermark kép +
     Logo + 4 vùng che riêng tư, Âm thanh & Răn đe chủ động (`WhiteLight` /
     `AudioAlarmOut`), Chuyển động + SMD (`ObjectFilter` Người/Ô tô/Xe máy,
     `Tripwire` / `Perimeter`) + 5 Cảnh báo ngoại lệ, PTZ Preset `1–255` & **TVT
     SmartTrack**, Mạng/Cổng/UPnP/TVT P2P-NAT/Bảo mật & Danh sách đen trắng IP,
     Ổ cứng/Format/RAID (`queryStorageDevInfo` / `queryDiskStatus` /
     `queryDiskMode`), **HDD S.M.A.R.T.** (`<55°C` / `55–59°C` / `≥60°C`), Lịch
     ghi hình, Ngày giờ/NTP/DST, Tự bảo trì (`Auto-Maintenance`), Kênh NVR trực
     tiếp (+ PoE Power, Quét LAN/PoE, Thêm/Sửa/Xóa kênh), Nhật ký kiểm toán,
     Tài khoản & Phiên online, Sao lưu WebSocket (`SHA-256`) và Khôi phục an
     toàn (`RESTORE_EXCEPT_NETWORK`).
2. **Tầng Chuẩn Mở `ONVIF 19.6 (Profile S + Profile G)`**:
   - Tự động chuyển mạch liền mạch khi tài khoản cấu hình là tài khoản chuyên
     dụng ONVIF/RTSP (không có quyền Web Admin): vẫn hỗ trợ chỉnh mã hóa luồng,
     **ONVIF Imaging**, **Tên kênh & OSD** trên **đầy đủ `1..N` kênh (bao gồm
     cả kênh cuối như Ch16 / Ch04)**, chụp ảnh nhanh, **ONVIF PTZ** (`1–255`),
     IP/DNS/Gateway/Cổng HTTP-HTTPS-RTSP, Đồng hồ/NTP/DST, **Danh sách kênh NVR
     chỉ xem**, truy vấn sự kiện ghi hình và khởi động lại.
   - Các mục chỉ có trên NVMS-9000 XML sẽ trả thông báo giới hạn quyền (`403`)
     rõ ràng thay vì gây lỗi treo trang.
3. **Tầng RTSP Live & Replay `0% CPU` trên cổng `554`**:
   - Luồng trực tiếp: `rtsp://<user>:<pass>@<host>:554/chID=<1..N>&streamType=main|sub&linkType=tcp`.
   - Luồng phát lại / trích xuất Hybrid: `rtsp://<user>:<pass>@<host>:554/chID=<1..N>&date=YYYY-MM-DD&time=HH:MM:SS&timelen=<sec+5>&streamType=main&linkType=tcp`, kết hợp chia mảnh song song (`-c:v copy -an -tag:v hvc1 -movflags +faststart`) trong `/dev/shm/kspcam-clips` và tự đặt `acodec = no` trên Shinobi cho âm thanh G.711.
