---
id: mcp-server
title: "Máy chủ MCP (Model Context Protocol)"
section: admin
order: 25
keywords: [mcp, model context protocol, jsonrpc, ai, stdio, sse, api-key, trợ lý ảo, llm, tools, automation, smartpss, dahua, kbvision, imou, ezviz, hikvision, seetong, topsee, 8091, H.265+, hdd smart, telemetry, smd, deterrence, nvr channels, audit logs, users sessions, kick session]
ui: ""
covers: ["/mcp", "/mcp/", "/mcp/messages"]
related: [dong-lenh, cau-hinh-yaml, shinobi-nvr, redbida, bao-tri-thiet-bi]
---
## Mục đích

Máy chủ **Model Context Protocol (MCP)** nhúng trực tiếp trong `kspcam` cung cấp
bộ công cụ chuẩn hóa (qua JSON-RPC 2.0) giúp các trợ lý AI (như Antigravity,
Claude Desktop, Cursor, Hermes, ChatGPT) trực tiếp dò tìm, cấu hình, giám sát
sức khỏe phần cứng và vận hành hệ thống camera IP đa hãng (**Dahua / KBVision /
Imou** qua cổng DVRIP `37777`/`8888`, **Hikvision / EZVIZ** qua cổng
`8000`/`8443` và HTTP `80`, **Seetong / Topsee** qua cổng TCP `8091`, **Tiandy**,
**Raysharp**, **Xiongmai**, **TVT**), điều khiển Shinobi NVR và quản lý cấu hình
RedBida.

## Giao thức & Phương thức kết nối

1. **Chế độ dòng lệnh Stdio (`kspcam --mcp`)**:
   - Chạy trực tiếp qua tiến trình cục bộ, giao tiếp qua `stdin` / `stdout`
     (newline-delimited JSON).
   - Tự động chuyển toàn bộ log sang `stderr` để tránh làm sai lệch khung gói
     tin JSON-RPC.

2. **Chế độ HTTP / SSE (`/mcp` trên cổng `:2028`)**:
   - **Stream sự kiện SSE (`GET /mcp`)**: Mở kênh Server-Sent Events nhận thông
     báo và kết quả tác vụ.
   - **Gửi thông điệp (`POST /mcp/messages?sessionId=...`)**: Gửi các lệnh gọi
     JSON-RPC (`tools/list`, `tools/call`).
   - **Gọi trực tiếp không trạng thái (`POST /mcp`)**: Gửi yêu cầu JSON-RPC trực
     tiếp và nhận phản hồi JSON ngay lập tức.

## Bảo mật & Xác thực

- Hỗ trợ bảo mật bằng API Key được cấu hình trong `config.yaml` (`mcp.api_key`).
- Client từ xa truyền API Key qua header `X-MCP-Key: <key>`,
  `Authorization: Bearer <key>`, hoặc tham số URL `?key=<key>`.
- Mặc định cho phép kết nối nội bộ Loopback (`127.0.0.1`, `::1`, `localhost`) mà
  không cần API Key (`mcp.allow_unauthenticated_loopback: true`).
- Mọi công cụ MCP tuân thủ nghiêm ngặt quy tắc **không trả về mật khẩu thô, mã
  băm mật khẩu hay mã xác thực Cloud** trong dữ liệu phản hồi.

## Danh mục công cụ (Tool Catalog)

### Quản lý kho Camera, Cấu hình cốt lõi & Dò tìm

- **Quản lý kho Camera**: `kspcam_list_cameras`, `kspcam_upsert_camera`,
  `kspcam_delete_camera`, `kspcam_probe_camera`.
- **Cấu hình & Hình ảnh / Thực thi tuần tự**: `kspcam_apply_profile`,
  `kspcam_get_picture`, `kspcam_set_picture`, `kspcam_set_channel_name`,
  `kspcam_set_osd`, `kspcam_reboot_camera`, `kspcam_change_password`.
- **Dò tìm & Chẩn đoán**: `kspcam_scan_lan`, `kspcam_try_password`,
  `kspcam_wifi_scan`, `kspcam_get_network`, `kspcam_get_network_traffic`,
  `kspcam_get_nvr_health` (tự động kèm cảnh báo nhiệt độ/lỗi ổ cứng S.M.A.R.T.
  khi đầu ghi hỗ trợ), `kspcam_get_recordings`, `kspcam_get_snapshot`.

### 30 Công cụ Cấu hình Chung iVMS / SmartPSS (Hikvision/EZVIZ, Dahua/KBVision/Imou & Seetong/Topsee)

Toàn bộ 30 công cụ cấu hình thiết bị nâng cao dưới đây đều chạy thuần giao thức
nhị phân trên **Hikvision / EZVIZ (`:8000`/`:8443`)** và **Dahua / KBVision /
Imou (`:37777`/`:8888`, không cần mở cổng `80`)**; riêng **Seetong / Topsee
(`vendor: "seetong"`, TCP `8091`)** hỗ trợ trực tiếp **8 nhóm tính năng gốc**
(Âm thanh `G.711`, OSD, Che vùng riêng tư `704×576`, Phát hiện chuyển động,
Seetong P2P Cloud, Mạng & Cổng dịch vụ `554`/`80`/`8091` + MTU, Ngày giờ/NTP/Múi
giờ `720+offset`, Khả năng thiết bị `H.265+`, kèm Chỉnh màu, PTZ, Quét LAN UDP
`3001`, Chụp ảnh RTSP và `kspcam_get_storage` trả `[]` sạch trên máy
`NO_LOCAL_STOARGE`):

- **Lưu trữ & Lịch ghi hình (5)**: `kspcam_get_storage`, `kspcam_format_storage`,
  `kspcam_set_storage_property`, `kspcam_get_record_schedule`,
  `kspcam_set_record_schedule`.
- **Âm thanh (2)**: `kspcam_get_audio`, `kspcam_set_audio` (luồng chính/phụ,
  mic, lọc nhiễu, loa, codec đàm thoại, chế độ còi/bíp EZVIZ hoặc phát hiện âm
  thanh bất thường trên Dahua).
- **OSD, Watermark & Che vùng riêng tư (5)**: `kspcam_get_channel_info`,
  `kspcam_get_osd_config`, `kspcam_set_osd_config`, `kspcam_get_privacy_mask`,
  `kspcam_set_privacy_mask`.
- **Chuyển động & Cảnh báo Ngoại lệ (4)**: `kspcam_get_motion`,
  `kspcam_set_motion`, `kspcam_get_exceptions`, `kspcam_set_exceptions`.
- **Mạng, Cổng dịch vụ, Wi-Fi & Đám mây P2P (7)**: `kspcam_set_network`,
  `kspcam_get_wifi`, `kspcam_set_wifi`, `kspcam_get_network_advanced`,
  `kspcam_set_network_advanced`, `kspcam_get_ezviz_cloud`,
  `kspcam_set_ezviz_cloud` (hỗ trợ cả EZVIZ/Hik-Connect, Dahua/Imou P2P lẫn
  **Seetong P2P Cloud** — không bao giờ trả ngược mật khẩu P2P).
- **Ngày giờ/DST, Bảo mật, Khả năng & PTZ (7)**: `kspcam_get_device_time`,
  `kspcam_set_device_time`, `kspcam_get_security`, `kspcam_set_security`,
  `kspcam_get_capabilities`, `kspcam_ptz_move`, `kspcam_ptz_preset` (`1–300`
  trên Dahua/KBVision/Imou, `1–32` trên Hikvision/EZVIZ).

### 14 Công cụ SmartPSS Mở rộng cho Dahua / KBVision / Imou

| Công cụ MCP | Tham số chính | Chức năng |
|---|---|---|
| `kspcam_get_hdd_smart` | `id` | Đọc sức khỏe ổ cứng S.M.A.R.T. (nhiệt độ °C, giờ chạy, bad sectors, lỗi CRC) và thông tin CID thẻ microSD |
| `kspcam_get_system_telemetry` | `id` | Đọc CPU %, RAM tổng/trống/đã dùng (MB), thời gian hoạt động (uptime), model và firmware |
| `kspcam_get_smd` | `id`, `channel` | Đọc trạng thái Smart Motion Detection (SMD 4.0: Người / Xe / Thú cưng, độ nhạy) |
| `kspcam_set_smd` | `id`, `channel`, `enabled`, `sensitivity`, `human`, `vehicle`, `animal` | Bật/tắt và chỉnh bộ lọc AI SMD 4.0 |
| `kspcam_get_deterrence` | `id`, `channel` | Kiểm tra khả năng và trạng thái Răn đe chủ động (Đèn chớp / Loa hú) |
| `kspcam_trigger_deterrence` | `id`, `target`, `enable`, `channel` | Kích hoạt hoặc dừng đèn chớp (`white_light`) hoặc loa hú (`speaker`) |
| `kspcam_get_imou_ptz_extras` | `id`, `channel` | Đọc trạng thái Imou SmartTrack (theo dõi thông minh) và LensMask (che ống kính) |
| `kspcam_set_imou_ptz_extras` | `id`, `channel`, `smartTrack`, `lensMask` | Bật/tắt Imou SmartTrack và/hoặc LensMask |
| `kspcam_get_nvr_channels_live` | `id` | Lấy danh sách kênh trực tiếp trên đầu ghi NVR/XVR (trạng thái, IP, cổng, giao thức, bitrate; không trả mật khẩu) |
| `kspcam_discover_nvr_lan` | `id`, `ipBegin`, `ipEnd` | Kích hoạt đầu ghi NVR quét tìm camera IP trên mạng LAN |
| `kspcam_manage_nvr_channel` | `id`, `action`, `channel` | Thêm (`add`), sửa (`update`) hoặc xóa (`delete`) camera IP trên kênh NVR |
| `kspcam_query_device_logs` | `id`, `start`, `end`, `limit` | Tra cứu nhật ký kiểm toán / sự kiện thiết bị (đã lọc bỏ trường nhạy cảm) |
| `kspcam_get_users_sessions` | `id` | Liệt kê tài khoản, nhóm quyền và các phiên đăng nhập đang hoạt động (không trả mật khẩu/hash) |
| `kspcam_kick_session` | `id`, `sessionId` | Ngắt cưỡng bức một phiên đăng nhập đang hoạt động khỏi thiết bị |

### Quản lý Shinobi NVR & RedBida

- **Quản lý Shinobi NVR**: `shinobi_list_monitors`, `shinobi_add_monitor`,
  `shinobi_edit_monitor`, `shinobi_delete_monitor`, `shinobi_sync_to_shinobi`,
  `shinobi_sync_from_shinobi`, `shinobi_sync_inventory`,
  `shinobi_change_monitor_state`, `shinobi_get_videos`.
- **RedBida & Onboarding**: `redbida_list_catalog`, `redbida_get_keys`,
  `redbida_set_keys`, `redbida_apply_onboarding_preset`,
  `redbida_trigger_go2rtc`, `redbida_get_time_status`.

## Lưu ý

- Khi gọi công cụ ghi cấu hình trên thiết bị Dahua/KBVision bằng tài khoản không
  phải `admin`, thiết bị có thể trả về lỗi giới hạn quyền hoặc gắn cờ
  `authorityLimited: true` trên các công cụ đọc như `kspcam_get_security` và
  `kspcam_get_users_sessions`.
- Với camera **Seetong / Topsee (`vendor: "seetong"`, cổng `8091`)**, các công
  cụ chỉ dành cho thiết bị có thẻ nhớ/ổ cứng hoặc đặc thù NVR/Dahua (như
  `kspcam_format_storage`, `kspcam_get_record_schedule`, `kspcam_get_hdd_smart`,
  `kspcam_get_smd`, `kspcam_get_security`, `kspcam_get_wifi`) sẽ tự trả thông
  báo không hỗ trợ an toàn thay vì gây lỗi phiên. Khi đồng bộ lên Shinobi qua
  `shinobi_sync_to_shinobi`, công cụ tự gắn URL RTSP `/mpeg4` (xác thực MD5) và
  `acodec=no` cho luồng âm thanh G.711.
- Luôn ưu tiên dùng các công cụ đọc (`kspcam_get_*`) để kiểm tra trạng thái thực
  tế trước khi gọi các công cụ thay đổi cấu hình (`kspcam_set_*`,
  `kspcam_manage_nvr_channel`, `kspcam_kick_session`).
