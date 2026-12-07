---
id: xiongmai-dvrip
title: "Cấu hình Camera & Đầu ghi Xiongmai / XMEye / iCSee (Sofia 34567 & CGI 80)"
section: admin
order: 36
keywords: [xiongmai, xmeye, icsee, vitacam, jftech, sofia, dvrip, 34567, 34569, cgi, hvr, nvr, RemoteDeviceV3, VideoWidget, OPLogQuery]
ui: ""
covers: []
related: [mcp-server, kho-camera, chinh-hang-loat, bao-tri-thiet-bi, nvr-bridge, hinh-anh-mau-sac, am-thanh-chuyen-dong, ptz, mang-ip-tinh, shinobi-nvr]
---
## Mục đích

Hỗ trợ quản trị toàn diện dòng Camera IP (Vitacam, iCSee, XMEye, JFTech) và Đầu ghi DVR/HVR/NVR của hãng **Hangzhou Xiongmai Technology (`vendor: xiongmai`)** bằng kiến trúc thuần Go (`CGO_ENABLED=0`), tự động đàm phán song song cả hai giao thức:

1. **Giao thức Nhị phân Sofia DVRIP trên cổng TCP `34567` (`SofiaTCPTransport`)**:
   - Đóng gói khung 20-byte Little-Endian, xác thực băm `MD5_8`, tự động ghép mảnh đa gói cho các dòng Camera IP độc lập (như Vitacam, iCSee 8MB Flash không mở HTTP cổng 80) và đầu ghi đa giao thức.
2. **Giao thức HTTP CGI + WebSocket trên cổng `80` (`CGITransport`)**:
   - Xác thực khóa công khai **RSA-1024** kết hợp phiên mã hóa **`AES-128-CBC`** cho các đầu ghi HVR/NVR Xiongmai đời mới yêu cầu bắt tay bảo mật (`Ret = 205` trên cổng `34567`).

## Các tính năng hỗ trợ

- **Tự động dò tìm & Nhận diện (`Discovery` & `Shinobi Sync`)**:
  - Quét broadcast **UDP `34569`** (`method: "xiongmai"`), quét nmap cổng `34567`, thăm dò `GetPreLoginInfo` trên cổng `80` và tự động nhận diện đường dẫn RTSP `/user=..._channel=1_stream=0.sdp?real_stream`.
- **Đọc thông số, Chỉnh hàng loạt & Chỉnh màu/ISP (`Probe`, `Apply` & `Picture`)**:
  - Chuyển đổi tự động bảng mã độ phân giải Xiongmai và quy đổi chuẩn xác `GOP` theo giây (`1..12s`) sang khung hình; chỉnh thanh màu **`VideoColor`** (`0–100`) trên cả NVR lẫn IPC cùng bộ ISP `Camera.Param` / `ParamEx` / `WhiteLight` / `ClearFog` trên camera IP độc lập.
- **OSD, 4 vùng che, Âm thanh, Chuyển động, SMD & PTZ `1–255`**:
  - Quản lý `AVEnc.VideoWidget` (OSD + 4 vùng che riêng tư quy đổi `0–8192 ↔ 704×576`), âm thanh `fVideo.Volume`, răn đe `Camera.WhiteLight` (trên IPC hai đèn), phát hiện chuyển động tự quy đổi lưới `16×12` (NVR) / `22×18` (IPC), SMD (IPC `HumanDetection` / NVR `Analyze`+`CarShape`), 5 cảnh báo ngoại lệ và PTZ Preset `1–255` qua `OPPTZControl`.
- **Mạng, P2P Cloud, Bảo trì & Quản lý Kênh NVR Trực tiếp**:
  - Đọc/ghi `NetCommon` (chuyển đổi IP Hex Little-Endian tự động), `Upnp`, `RTSP`, XMEye/iCSee P2P Cloud, `NetIPFilter`, Wi-Fi (ghi-một-chiều), Ổ cứng (`DirverType` + Format + báo cáo sức khỏe trung thực `smartSupported: false`), Lịch ghi hình, Giờ/NTP/Múi giờ/DST, Tự khởi động lại, Kênh NVR trực tiếp (`RemoteDeviceV3` + `ChnStatus` + `WorkState` + quét LAN UDP `34569` + Thêm/Sửa/Xóa kênh), Nhật ký phân trang `OPLogQuery`, Tài khoản/Nhóm (`authorityLimited`), Sao lưu (nhị phân hoặc JSON đã lọc sạch bí mật + `SHA-256`) và Khôi phục an toàn `OPDefaultConfig` (`RESTORE_EXCEPT_NETWORK`).
- **Xem lại & Cắt clip Hybrid `0% CPU` (`OPFileQuery` + `OPPlayBack` / `HttpPlayBack`)**:
  - Truy vấn phân trang bản ghi qua `OPFileQuery` và rút luồng H.264/H.265 gốc qua WebSocket nhị phân hoặc Sofia, đóng gói `+faststart` trực tiếp trong `/dev/shm/kspcam-clips`.
