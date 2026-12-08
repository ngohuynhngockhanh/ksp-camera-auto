---
id: mcp-server
title: "Máy chủ MCP (Model Context Protocol)"
section: admin
order: 25
keywords: [mcp, model context protocol, jsonrpc, ai, stdio, sse, api-key, trợ lý ảo, llm, tools, automation, smartpss, dahua, kbvision, imou, ezviz, hikvision, tvt, secuvision, nvms, xiongmai, xmeye, icsee, sofia, 34567, 34569, preset 256, preset 255, smarttrack, seetong, topsee, 8091, tiandy, raysharp, transkey, uniview, uniarch, lapi, tp-link, vigi, tapo, 20002, onvif, H.265+, hdd smart, telemetry, smd, deterrence, nvr channels, audit logs, users sessions, kick session, events, eventbus, telegram, webhook, provision, ai linkage, mqtt relay, kspcam_mqtt_status, kspcam_mqtt_profiles, kspcam_mqtt_test, kspcam_mqtt_preview, kspcam_mqtt_recent, kspcam_mqtt_publish, client_id_prefix]
ui: ""
covers: ["/mcp", "/mcp/", "/mcp/messages"]
related: [su-kien-canh-bao, tram-mqtt-relay, raysharp-ai-events, dong-lenh, cau-hinh-yaml, shinobi-nvr, redbida, bao-tri-thiet-bi, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Máy chủ **Model Context Protocol (MCP)** nhúng trực tiếp trong `kspcam` cung cấp
bộ công cụ chuẩn hóa (qua JSON-RPC 2.0) giúp các trợ lý AI (như Antigravity,
Claude Desktop, Cursor, Hermes, ChatGPT) trực tiếp dò tìm, cấu hình, giám sát
sức khỏe phần cứng và vận hành hệ thống camera IP đa hãng (**Dahua / KBVision /
Imou** qua cổng DVRIP `37777`/`8888`, **Hikvision / EZVIZ** qua cổng
`8000`/`8443` và HTTP `80`, **TVT Digital / Secuvision** qua cổng `80` song tầng
NVMS-9000 XML + ONVIF 19.6, **Xiongmai / XMEye** tự đàm phán Sofia TCP `34567`
& HTTP CGI `80`, **Seetong / Topsee** qua cổng TCP `8091`, **Tiandy**
(`80`/`8081`), **Raysharp / Advantech / Lorex / Swann** (`80`), **Uniview /
Uniarch** (LAPI `80`), **TP-Link VIGI / Tapo** (HTTPS `443` / ONVIF `2020`) và
**ONVIF Đa Hãng** (`80` — Longse, HeroSpeed, Vantech, Questek, Hanwha, Axis,
Bosch, OEM)), điều khiển Shinobi NVR và quản lý cấu hình RedBida.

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

### 30 Công cụ Cấu hình Chung iVMS / SmartPSS (Đầy đủ 10 Hệ sinh thái Hãng)

Toàn bộ **30 công cụ cấu hình thiết bị nâng cao** dưới đây hỗ trợ đồng bộ trên
cả **10 hệ sinh thái hãng** (các mục model không có hoặc tài khoản thiếu quyền
trả lỗi không hỗ trợ / giới hạn quyền rõ ràng):
- **Hikvision / EZVIZ (`:8000`/`:8443`)**: đầy đủ 30 công cụ, `maxPreset = 32`.
- **Dahua / KBVision / Imou (`:37777`/`:8888`)**: đầy đủ 30 công cụ qua DVRIP
  (không cần mở cổng `80`), `maxPreset = 300`.
- **TVT Digital / Secuvision (`vendor: "tvt"`, cổng `80`)**: hỗ trợ đầy đủ 30
  công cụ với **`maxPreset = 255`** (tài khoản Web Admin NVMS-9000 XML dùng đủ
  toàn bộ; tài khoản ONVIF-only hỗ trợ các công cụ đọc/ghi ONVIF 19.6 và trả lỗi
  giới hạn quyền `ErrAuthorityDenied` sạch cho mục chỉ có trên XML; riêng Wi-Fi
  trả không hỗ trợ trung thực trên đầu ghi dây LAN).
- **Xiongmai / XMEye (`vendor: "xiongmai"`, Sofia `:34567` / HTTP CGI `:80`)**:
  hỗ trợ đầy đủ 30 công cụ với **`maxPreset = 255`**, bao gồm `kspcam_scan_lan`
  với `method: "xiongmai"` (UDP `:34569`), `NetWork.Wifi` (ghi-một-chiều),
  XMEye/iCSee P2P Cloud, `NetIPFilter` và lưới chuyển động `16×12`/`22×18`.
- **Seetong / Topsee (`vendor: "seetong"`, TCP `8091`)**: hỗ trợ đầy đủ **11
  nhóm tính năng gốc** qua phiên ghép kênh đơn phiên `:8091` (Âm thanh `G.711`,
  OSD, Che vùng riêng tư `704×576`, Phát hiện chuyển động, **AI SMD Người/Xe**,
  **Răn đe chủ động Đèn/Loa/Xua đuổi**, **Luật AI Vùng cấm 4 đỉnh & Vượt rào 2
  điểm** + `TrackEnable` trên `TR38Y51`, Seetong P2P Cloud, Mạng & Cổng dịch vụ
  `554`/`80`/`8091` + MTU, Ngày giờ/NTP/Múi giờ `720+offset`, Khả năng thiết bị
  `H.265+`, kèm Chỉnh màu, PTZ, Quét LAN UDP `3001`, Chụp ảnh RTSP và
  `kspcam_get_storage` trả `[]` sạch trên máy `NO_LOCAL_STOARGE`).
- **Tiandy (`vendor: "tiandy"`, cổng `80` / `8081`)**: `maxPreset = 256`, tự
  nhận xác thực Digest hoặc SessionCheck/Logon (cổng kho cũ `554` vẫn tự nhận),
  hỗ trợ HDD/S.M.A.R.T., kênh NVR (`InputProxy`/PoE) và khôi phục an toàn giữ
  mạng.
- **Raysharp / Advantech / Lorex / Swann (`vendor: "raysharp"`, cổng `80`)**:
  `maxPreset = 255`, mã hóa mật khẩu `TransKey`, che vùng riêng tư, SMD
  người/xe, răn đe, `AutoHumanTrace`, kênh NVR; mục `404` trên IPC nhỏ trả
  không hỗ trợ an toàn.
- **Uniview / Uniarch (`vendor: "uniview"`, LAPI cổng `80`)**:
  `maxPreset = 255`, tự nhận IPC kênh `0` / NVR kênh `1..N`, UMD, Tri-Guard,
  `Auto-Tracking`, Wi-Fi, HDD S.M.A.R.T., kênh NVR và khôi phục an toàn giữ
  mạng.
- **TP-Link VIGI / Tapo (`vendor: "tplink"`, HTTPS `443` / ONVIF `2020`)**:
  `maxPreset = 255`, `kspcam_scan_lan` `method: "tplink"` (UDP `20002`), Tapo
  **Chế độ riêng tư (`lens_mask`)** & **Tự động bám theo (`target_track`)**,
  Wi-Fi, thẻ nhớ microSD / HDD VIGI NVR; dừng ngay khi bị khóa tài khoản
  (`-40404`).
- **ONVIF Đa Hãng (`vendor: "onvif"`, cổng `80`)**: `maxPreset = 255`, tự đồng
  bộ đồng hồ trước khi đăng nhập, hỗ trợ Profile S/T/G (mã hóa, Imaging, OSD,
  che vùng Media2, PTZ, mạng, ngày giờ, tài khoản, xem lại Profile G, danh sách
  kênh NVR chỉ xem); trả không hỗ trợ (`501`) / thiếu quyền (`403`) trung thực.

- **Lưu trữ & Lịch ghi hình (5)**: `kspcam_get_storage`, `kspcam_format_storage`,
  `kspcam_set_storage_property`, `kspcam_get_record_schedule`,
  `kspcam_set_record_schedule`.
- **Âm thanh (2)**: `kspcam_get_audio`, `kspcam_set_audio` (luồng chính/phụ,
  mic, lọc nhiễu, loa, codec đàm thoại, chế độ còi/bíp EZVIZ, phát hiện âm thanh
  bất thường trên Dahua, âm lượng/ngõ vào TVT và `fVideo.Volume` trên Xiongmai).
- **OSD, Watermark & Che vùng riêng tư (5)**: `kspcam_get_channel_info`,
  `kspcam_get_osd_config`, `kspcam_set_osd_config`, `kspcam_get_privacy_mask`,
  `kspcam_set_privacy_mask`.
- **Chuyển động & Cảnh báo Ngoại lệ (4)**: `kspcam_get_motion`,
  `kspcam_set_motion`, `kspcam_get_exceptions`, `kspcam_set_exceptions`.
- **Mạng, Cổng dịch vụ, Wi-Fi & Đám mây P2P (7)**: `kspcam_set_network`,
  `kspcam_get_wifi`, `kspcam_set_wifi`, `kspcam_get_network_advanced`,
  `kspcam_set_network_advanced`, `kspcam_get_ezviz_cloud`,
  `kspcam_set_ezviz_cloud` (hỗ trợ cả EZVIZ/Hik-Connect, Dahua/Imou P2P, **TVT
  P2P/NAT**, **XMEye / iCSee P2P Cloud** lẫn **Seetong P2P Cloud** — không bao
  giờ trả ngược mật khẩu hay mã bảo mật Cloud).
- **Ngày giờ/DST, Bảo mật, Khả năng & PTZ (7)**: `kspcam_get_device_time`,
  `kspcam_set_device_time`, `kspcam_get_security`, `kspcam_set_security`,
  `kspcam_get_capabilities`, `kspcam_ptz_move`, `kspcam_ptz_preset` (`1–300`
  trên Dahua/KBVision/Imou, **`1–256`** trên **Tiandy**, **`1–255`** trên TVT,
  Xiongmai, Seetong, Raysharp, Uniview, TP-Link và ONVIF Đa Hãng, `1–32` trên
  Hikvision/EZVIZ).

### 14 Công cụ Mở rộng NVR / SmartPSS (Đa hãng)

Bộ 14 công cụ siêu quyền NVR dưới đây hỗ trợ trên **Dahua / KBVision / Imou**,
**TVT Digital**, **Xiongmai / XMEye**, đồng thời mở rộng cho **Tiandy**,
**Raysharp**, **Uniview / Uniarch**, **TP-Link VIGI / Tapo** và **ONVIF Đa
Hãng** theo đúng phần cứng thiết bị hỗ trợ (mục không có trả `ErrUnsupported`,
thiếu quyền trả `ErrAuthorityDenied`):

| Công cụ MCP | Tham số chính | Chức năng & Phạm vi hãng |
|---|---|---|
| `kspcam_get_hdd_smart` | `id` | Đọc sức khỏe ổ cứng S.M.A.R.T. (`<55°C`/`55–59°C`/`≥60°C`, bad sectors) trên **Dahua** & **TVT** (Web Admin), và báo cáo sức khỏe ổ đĩa trung thực (`smartSupported: false`) từ `StorageInfo` trên **Xiongmai** |
| `kspcam_get_system_telemetry` | `id` | Đọc model, serial, firmware trên **Dahua**, **TVT** & **Xiongmai**; kèm CPU/RAM/Uptime trên Dahua và Uptime trên Xiongmai |
| `kspcam_get_smd` | `id`, `channel` | Đọc trạng thái SMD / AI: SMD 4.0 (**Dahua**), **Seetong** (`HumanFormDetection` + `VehicleDetection` trên `TR38Y22`), `ObjectFilter` Người/Ô tô/Xe máy + `Tripwire`/`Perimeter` (**TVT**), và IPC `HumanDetection` / NVR `Analyze`+`CarShape` (**Xiongmai**) |
| `kspcam_set_smd` | `id`, `channel`, `enabled`, `sensitivity`, `human`, `vehicle`, `animal` | Bật/tắt và chỉnh bộ lọc AI SMD trên **Dahua**, **Seetong**, **TVT** (Web Admin) & **Xiongmai** |
| `kspcam_get_deterrence` | `id`, `channel` | Kiểm tra khả năng và trạng thái Răn đe chủ động (Đèn chớp / Loa hú) trên **Dahua/Imou**, **Seetong** (`LightConfig`+`LightAudioAlarm`+`IotDriveAway`), **TVT** (Web Admin) & camera IP hai đèn **Xiongmai** |
| `kspcam_trigger_deterrence` | `id`, `target`, `enable`, `channel` | Kích hoạt hoặc dừng đèn chớp (`white_light`) hoặc loa hú (`speaker`) trên **Dahua/Imou**, **Seetong**, **TVT** (`WhiteLight`/`AudioAlarmOut`) & IPC **Xiongmai** (`Camera.WhiteLight`) |
| `kspcam_get_imou_ptz_extras` | `id`, `channel` | Đọc trạng thái SmartTrack & LensMask trên **Imou**, **TVT SmartTrack**, hoặc **Seetong `TR38Y51` `TrackEnable`** (`supportedLensMask: false`); trả không hỗ trợ trên Xiongmai |
| `kspcam_set_imou_ptz_extras` | `id`, `channel`, `smartTrack`, `lensMask` | Bật/tắt Imou SmartTrack/LensMask, **TVT SmartTrack** (`editBallIPCATCfg`), hoặc **Seetong `TR38Y51` `TrackEnable`**; trả không hỗ trợ trên Xiongmai |
| `kspcam_get_nvr_channels_live` | `id` | Lấy danh sách kênh trực tiếp NVR (trạng thái, IP, cổng, giao thức, bitrate; không trả mật khẩu) trên **Dahua**, **TVT** (kèm PoE Power, và chế độ chỉ xem đủ cả Kênh 16/4 trên tài khoản ONVIF) & **Xiongmai** (`RemoteDeviceV3`+`ChnStatus`+`WorkState`) |
| `kspcam_discover_nvr_lan` | `id`, `ipBegin`, `ipEnd` | Quét tìm camera IP LAN sẵn sàng gắn kênh NVR trên **Dahua**, **TVT** (Web Admin) & **Xiongmai** (UDP `:34569`) |
| `kspcam_manage_nvr_channel` | `id`, `action`, `channel` | Thêm (`add`), sửa (`update`) hoặc xóa (`delete`) camera IP trên kênh NVR **Dahua**, **TVT** (Web Admin) & **Xiongmai** (`RemoteDeviceV3`) |
| `kspcam_query_device_logs` | `id`, `start`, `end`, `limit` | Tra cứu nhật ký kiểm toán phân trang (đã lọc bỏ trường nhạy cảm) trên **Dahua**, **TVT** (Web Admin) & **Xiongmai** (`OPLogQuery`, 128 dòng/trang) |
| `kspcam_get_users_sessions` | `id` | Liệt kê tài khoản, nhóm quyền (không trả mật khẩu/hash) trên **Dahua**, **TVT** (kèm phiên online trên Web Admin, `authorityLimited` trên ONVIF) & **Xiongmai** (`authorityLimited` khi `Ret = 107`) |
| `kspcam_kick_session` | `id`, `sessionId` | Ngắt cưỡng bức phiên đăng nhập đang hoạt động trên **Dahua / KBVision / Imou**; trả không hỗ trợ trung thực trên **TVT** và **Xiongmai** (firmware không có RPC đá phiên) |

### Quản lý Sự kiện Thời gian thực (EventBus V2) & Luật AI Cục bộ

Bộ công cụ cho phép trợ lý AI theo dõi cảnh báo của cả **10 hãng camera**, cấu
hình Telegram/Webhook/MQTT (tuyệt đối không lộ bí mật), đăng ký Webhook 1-chạm
và chỉnh quy tắc AI trên **Raysharp** & **Seetong**:

| Công cụ MCP | Tham số chính | Chức năng |
|---|---|---|
| `kspcam_events_list` | `device_id`, `vendor`, `event_type`, `limit` | Đọc danh sách sự kiện gần nhất từ vòng đệm EventBus V2 |
| `kspcam_events_status` | *(không bắt buộc)* | Xem sức khỏe EventBus, dung lượng bộ đệm ảnh LRU, bộ đếm MQTT/Hub/Telegram/Webhook và trạng thái từng bộ thu camera |
| `kspcam_events_config` | `action` (`get`/`set`), các trường cấu hình | Đọc hoặc cập nhật cấu hình EventBus V2 (luôn che bí mật, chỉ trả cờ `*_set`) |
| `kspcam_events_provision` | `id`, `callback_host`, `callback_port` | Cấp phát Webhook đẩy 1-chạm có mã ký HMAC cho Hikvision, Uniview, Raysharp hoặc ONVIF |
| `kspcam_ai_get_capabilities` | `id` | Đọc danh sách năng lực AI và trạng thái Bật/Tắt theo kênh (Raysharp & Seetong) |
| `kspcam_ai_get_setting` | `id`, `channel`, `ability` | Đọc tham số & dải giá trị của một luật AI (vd. `region_detection`, `cross_boundary`, `human_form`, `HumanVehicle`) |
| `kspcam_ai_set_setting` | `id`, `channel`, `ability`, `changes` | Ghi cập nhật luật AI kèm xác minh đọc lại |
| `kspcam_ai_get_linkage` | `id`, `channel`, `ability` | Đọc liên kết báo động (Đèn, Loa hú, Email, ghi hình) của một luật AI |
| `kspcam_ai_set_linkage` | `id`, `channel`, `ability`, `changes` | Cập nhật liên kết báo động cho một luật AI |

### Quản lý Trạm trung chuyển MQTT Đa Broker (6 công cụ)

Bộ công cụ giúp trợ lý AI giám sát, tạo nhanh profile iNut Go Industrial /
SCADA / RedBida, xem trước định tuyến & payload và kiểm thử bắn tin 1-chạm mà
tuyệt đối không trả lộ bí mật (`password`, `client_id_prefix`, `api_secret`,
`hmac_secret` — xem [Trạm trung chuyển MQTT Đa Broker](#help/tram-mqtt-relay)):

| Công cụ MCP | Tham số chính | Chức năng |
|---|---|---|
| `kspcam_mqtt_status` | (không bắt buộc) | Xem trạng thái sống, RTT (`ms`), bộ đếm gửi/lỗi/bỏ, hàng đợi RAM + Disk Spool và lỗi gần nhất của toàn bộ profile MQTT |
| `kspcam_mqtt_profiles` | `action` (`list`/`upsert`/`delete`/`toggle`), `id`, `preset`, `profile` | Liệt kê, thêm/sửa (hỗ trợ tạo nhanh theo `preset`), bật/tắt hoặc xóa profile MQTT Broker (luôn che bí mật) |
| `kspcam_mqtt_test` | `profile_id` hoặc `profile` | Kiểm thử kết nối và bắn tin đồng bộ, trả về `connect_ms`, `publish_ms`, `resolved_client_id_masked`, topic và payload |
| `kspcam_mqtt_preview` | `profile`, `sample_event` | Xem trước kết quả khớp luật `routes`, topic, sub-topic `/state` và dung lượng gói mà không bắn ra mạng |
| `kspcam_mqtt_recent` | `profile_id`, `limit` | Đọc danh sách các tin nhắn MQTT gần nhất đã phát cùng độ trễ (`latency_ms`) và lỗi |
| `kspcam_mqtt_publish` | `profile_id`, `topic`, `payload`, `qos`, `retain` | Bắn một bản tin kiểm thử có kiểm soát qua profile chỉ định (giới hạn `64 KB`, chặn wildcard `+`/`#`, yêu cầu quyền Admin/Loopback) |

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
- Với **TVT Digital (`vendor: "tvt"`)**: nếu thiết bị đang đăng nhập bằng tài
  khoản chỉ có quyền ONVIF/RTSP, các công cụ đọc/ghi ONVIF (như `probe`,
  `apply_profile`, `picture`, `osd_config`, `device_time`, `ptz_move`,
  `ptz_preset`, `nvr_channels_live`, `snapshot` bao gồm cả Kênh 16/4) vẫn hoạt
  động bình thường; các công cụ chỉ có trên NVMS-9000 XML trả về lỗi giới hạn
  quyền (`ErrAuthorityDenied`) rõ ràng. Khi đồng bộ lên Shinobi, hệ thống tự
  đặt `acodec=no` cho âm thanh G.711.
- Với **Xiongmai / XMEye (`vendor: "xiongmai"`)**: các công cụ tự đàm phán Sofia
  TCP `:34567` và HTTP CGI `:80`, xử lý hạ cấp sạch với `authorityLimited: true`
  khi gặp `Ret = 107`, báo cáo trung thực `smartSupported: false` ở
  `kspcam_get_hdd_smart`, và trả thông báo không hỗ trợ sạch cho các tính năng
  không có trên phần cứng (như Răn đe trên đầu ghi NVR thuần hay Imou PTZ Extras).
- Với camera **Seetong / Topsee (`vendor: "seetong"`, cổng `8091`)**, các công
  cụ AI cục bộ (`kspcam_get_smd`/`set_smd`, `kspcam_get_deterrence`/`trigger_deterrence`,
  `kspcam_ai_*`, `kspcam_get_imou_ptz_extras` trên `TR38Y51`) hoạt động trực tiếp
  trên phiên ghép kênh `:8091`. Các công cụ chỉ dành cho thiết bị có thẻ nhớ/ổ
  cứng hoặc đặc thù NVR/Dahua (như `kspcam_format_storage`,
  `kspcam_get_record_schedule`, `kspcam_get_hdd_smart`, `kspcam_get_security`,
  `kspcam_get_wifi`) sẽ tự trả thông báo không hỗ trợ an toàn thay vì gây lỗi
  phiên. Khi đồng bộ lên Shinobi qua `shinobi_sync_to_shinobi`, công cụ tự gắn
  URL RTSP `/mpeg4` (xác thực MD5) và `acodec=no` cho luồng âm thanh G.711.
- Luôn ưu tiên dùng các công cụ đọc (`kspcam_get_*`) để kiểm tra trạng thái thực
  tế trước khi gọi các công cụ thay đổi cấu hình (`kspcam_set_*`,
  `kspcam_manage_nvr_channel`, `kspcam_kick_session`).
- Với 5 hãng mới ([Tiandy](#help/tiandy), [Raysharp](#help/raysharp),
  [Uniview](#help/uniview), [TP-Link VIGI / Tapo](#help/tplink-vigi-tapo)
  và [ONVIF Đa Hãng](#help/onvif-da-hang)), công cụ luôn trả về thông báo
  không hỗ trợ hoặc giới hạn quyền rõ ràng cho những tính năng model không có,
  và dừng thử ngay khi thiết bị báo khóa tài khoản tạm thời.
