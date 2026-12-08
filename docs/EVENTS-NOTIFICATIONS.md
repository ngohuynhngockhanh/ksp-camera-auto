# Hệ Thống Sự Kiện & Cảnh Báo Thời Gian Thực — EventBus V2 (10 Hãng Camera)

Tài liệu kỹ thuật đầy đủ về **EventBus V2** trong `kspcam` (`internal/eventbus`, `internal/onvif/events.go`, `internal/seetong/mux.go`, và các bộ thu native của 10 hệ sinh thái hãng camera). Toàn bộ đường ống thu thập, khử trùng lặp, lưu đệm ảnh chụp và đẩy cảnh báo chạy **thuần Go (`CGO_ENABLED=0`)**, tối ưu cho **hộp biên ARMv7 / ARM64 RAM 1 GB**, giữ ổn định dưới 1% tải bộ nhớ ngay cả khi giám sát đồng thời 32 camera hoặc 2 đầu ghi NVR nhiều kênh.

---

## 1. Chiến Lược Giao Tiếp Lai — Ưu Tiên Chiều Ra (Outbound-First Hybrid)

`kspcam` kết hợp **3 tầng thu thập sự kiện** để đạt độ phủ 100% trên cả **10 hãng camera** mà không đòi hỏi mở tường lửa ngược hay can thiệp cấu hình trên từng camera:

```mermaid
flowchart LR
    subgraph Cams["10 Hãng Camera & Đầu ghi NVR"]
        T1["Tầng 1: Outbound Native Stream<br/>(Dahua :37777, Hik :80/:8000, Tiandy :3001,<br/>Seetong mux :8091, Xiongmai :34567,<br/>Raysharp Event/Check, TVT WS)"]
        T2["Tầng 2: Universal ONVIF PullPoint<br/>(TP-Link :2020, TVT rtsp, Uniview NAT,<br/>Tiandy NVR cũ, Generic ONVIF)"]
        T3["Tầng 3: Inbound Webhooks & External Edge<br/>(/api/events/webhook/{raysharp,hikvision,<br/>uniview,onvif} + /api/events/ingest)"]
    end

    subgraph Bus["EventBus V2 (1GB RAM Safe)"]
        NORM["Chuẩn hóa 20 EventType + State<br/>(start / end / pulse)"]
        DEDUP["Khử trùng 2 tầng<br/>Exact + Cooldown (5s/2s)<br/>(luôn thông qua end/offline/online)"]
        RING["Ring Metadata-Only<br/>200 sự kiện (~200 KB)"]
        LRU["Snapshot LRU<br/>tối đa 20 ảnh / 3 MiB<br/>+ 2-worker SnapCache"]
    end

    subgraph Sinks["Kênh Đẩy Bất Đồng Bộ (Drop-Oldest Bounded)"]
        SSE["SSE /api/events/stream<br/>(Web UI #events & Detail AI)"]
        MQTT["MQTT Relay Đa Broker<br/>(internal/mqttrelay + legacy compat)"]
        HUB["Central Hub Push<br/>(q=128, batch <=20)"]
        TG["Telegram Bot<br/>(q=64, sendPhoto/sendMessage)"]
        WH["Outbound HMAC Webhook<br/>(q=64, X-Kspcam-Signature)"]
        HOOK["Internal Go Hooks<br/>(q=128, RedBida / Shinobi)"]
    end

    T1 --> NORM
    T2 --> NORM
    T3 --> NORM
    NORM --> DEDUP
    DEDUP --> RING
    DEDUP --> LRU
    RING --> SSE
    RING --> MQTT
    RING --> HUB
    RING --> TG
    RING --> WH
    RING --> HOOK
    LRU -. "GET /api/events/snapshot?id=..." .-> SSE
    LRU -. "sendPhoto multipart" .-> TG
```

1. **Tầng 1 — Kết nối chủ động chiều ra (`kspcam → Camera`, mặc định):**
   - **Không cần ghi cấu hình lên camera**, hoạt động xuyên NAT, VLAN tách biệt và **Outbound Proxy** (`SOCKS5` / `HTTP CONNECT`).
   - Kết nối TCP dài hạn đồng thời là cảm biến phát hiện mất kết nối tức thì (`camera_offline` / `camera_online`).
   - Hoạt động được ngay cả với tài khoản giới hạn quyền (đã xác minh thực địa trên NVR Dahua và tài khoản `rtsp` ONVIF trên NVR TVT).
   - **1 phiên duy nhất trên đầu ghi NVR** thu toàn bộ 16–32 kênh camera con.
2. **Tầng 2 — Dự phòng tự động ONVIF PullPoint (`internal/onvif/events.go`):**
   - Tự động kích hoạt khi vendor dùng ONVIF làm kênh chính (TP-Link `:2020`, Generic ONVIF) hoặc khi bộ thu Tầng 1 trả về `eventbus.ErrFallbackToONVIF` (TVT tài khoản `rtsp`, Uniview sau NAT, Tiandy NVR cũ `:8081`, Hikvision đóng cả `:80` & `:8000`).
   - **Bất biến bắt buộc trên ONVIF PullPoint:**
     1. Tự đồng bộ đồng hồ `SyncClock` trước khi ký WSSE.
     2. Không bao giờ chặn `CreatePullPointSubscription` theo `GetEventProperties` (một số đầu ghi TVT trả `ter:InvalidArgVal` cho `GetEventProperties` nhưng `PullPoint` trả `200 OK`).
     3. Dùng `RewriteXAddr` cho địa chỉ kết nối TCP/Proxy nhưng **giữ nguyên URI gốc** trong `<wsa:To>` kèm `<wsa:Action>` (bắt buộc trên Tiandy).
     4. Nhận diện stub giả (`WSPullPointSupport="false"`, `MaxPullPoints="0"`, hoặc `TerminationTime <= 1971` như Seetong `1970-01-01T00:00:00Z`) → hủy sạch và trả `ErrPullPointUnsupported` (dừng lặp thử lại).
     5. Tự động gia hạn `wsnt:Renew` (`PT120S`) trước nửa chu kỳ và luôn gửi `wsnt:Unsubscribe` (context tách `3s`) khi thoát để không làm cạn khe `MaxPullPoints` (`4..10` slot) trên camera; nếu `PullMessages` lỗi HTTP `400` (`ErrPullMessagesFault` như gSOAP trên HeroSpeed), hỗ trợ chuyển sang đăng ký đẩy `wsnt:Subscribe` về `/api/events/webhook/onvif`.
3. **Tầng 3 — Webhook chiều vào (`Camera → kspcam`) & Cổng Ingest AI biên:**
   - Cung cấp 4 endpoint webhook theo hãng (`/api/events/webhook/{raysharp,hikvision,uniview,onvif}`) kèm công cụ cấp phát 1-chạm `POST /api/events/provision` tự gắn URL có mã ký HMAC (`?device_id=<id>&token=<hmac>`) hoạt động an toàn kể cả qua NAT.
   - Giữ cổng trung lập hãng `POST /api/events/ingest` cho nguồn AI ngoài biên (như `inut-ai-edge`), nhận 1 sự kiện hoặc lô tối đa `500` sự kiện (giới hạn thân `4 MiB`).

---

## 2. Ma Trận Giao Thức Thông Báo Thời Gian Thực (10 Hãng Camera)

| # | Hệ sinh thái Hãng | Tầng 1: Native Outbound (`kspcam → Cam`) | Tầng 2: ONVIF Fallback | Tầng 3: Inbound Webhook (`Cam → kspcam`) | Các loại sự kiện chính | Lưu ý Phiên, NAT & Xác thực |
|---|---|---|---|---|---|---|
| 1 | **Dahua / KBVision / Imou** | **DVRIP TCP `:37777` (`internal/dahua/events.go`)**: `eventManager.factory.instance` → `eventManager.attach(["All"])`, ghép khung phân mảnh `\xf6`, keepalive `0xa1`, dọn sạch `detach`+`destroy` | `/onvif/event_service` PullPoint | *(Dahua IPC/NVR có `AlarmServer`; Imou không có)* | `motion`, `human`, `vehicle`, `line_cross`, `intrusion`, `face`, `audio`, `tamper`, `videoloss`, `disk_*`, `net_error`, `illegal_access` | **Đa phiên an toàn** (xác minh trên cả NVR & Imou). Hoạt động trên Imou nơi HTTP CGI `:80` bị chặn và với tài khoản không phải admin. 1 kết nối NVR phủ đủ 32 kênh. |
| 2 | **Hikvision / EZVIZ** | **1) ISAPI (`internal/isapi/events.go`)**: `GET /ISAPI/Event/notification/alertStream` (Digest multipart + ảnh `image/jpeg` đính kèm)<br>**2) Thuần Go Port `8000`/`8443` (`internal/hik/events_port8000.go`)**: `0x111010` V41 (fallback `0x111000`) → giải mã `0x1100`, `0x1102`, `0x1106`, `0x4000`, `0x4007`, `0x4010`, `0x6012` | `/onvif/Events` *(khi cả ISAPI và `:8000` không sẵn sàng)* | **`POST /api/events/webhook/hikvision`** (cấp phát 1-chạm qua `PUT /ISAPI/Event/notification/httpHosts`) | `motion` (`VMD`), `line_cross`, `intrusion`, `region_enter`/`exit`, `face`, `audio`, `tamper`, `videoloss`, `disk_full`/`disk_error`, `net_error`, `illegal_access` | `alertStream` lọc bỏ nhịp tim `videoloss/inactive` (`ActivePostCount==0`) nhưng giữ nguyên cạnh giải trừ `inactive` cho các sự kiện khác. Port `8000` thuần Go (`CGO_ENABLED=0`) giải quyết camera EZVIZ đóng cổng `:80`. |
| 3 | **Tiandy** | **NVSS Binary TCP `:3001` (`internal/tiandy/events.go`)**: `0xF5EAF5F1`, đăng nhập MD5 muối 2 bước, đọc chiều dài `hdr[6:8]-20` (fallback `hdr[16:20]`), heartbeat 20B mỗi `5s`, giải mã `INNER\tALARM\t<TYPE>\t<ch>\t<state>` | **`/onvif/events` PullPoint** *(cho NVR cũ `:8081`)* — **bắt buộc `<wsa:To>` + `<wsa:Action>`** | *(ISAPI `httpHosts` & `alertStream` trả `400 notSupport` trên nhiều đời)* | `motion` (`MD`/`VMD`), `human`/`vehicle` (`SMD_ALARM_AREA`), `line_cross`/`intrusion` (`VCA`), `videoloss`, `audio`, `disk_*` | **Đa phiên an toàn** (không đụng `livehub` RealPlay). Tự fallback sang ONVIF PullPoint nếu cổng NVSS không hỗ trợ. |
| 4 | **Seetong / Topsee** | **Ghép kênh đơn phiên TCP `:8091` (`internal/seetong/mux.go`)**: `SharedPool` dùng chung 1 socket cho EventBus (`CMD_ALARM_SUBSCRIBE`) và RPC cấu hình/PTZ; giải mã `Alarm_flag="1"\|"0"` → `start`/`end` | **KHÔNG DÙNG** (firmware trả stub `WSPullPointSupport="false"` & `1970-01-01`) | *(Không có webhook cục bộ)* | `motion` (`code=14`), `human` (`code=40` `HumanFormAlarmOn/Off`), `intrusion` (`1402`), `line_cross` (`1402`), `vehicle` (`TR38Y22`) | **CỰC KỲ QUAN TRỌNG:** `comm_server` `:8091` là **đơn phiên tuyệt đối** — bắt buộc đi qua `seetong.SubscribeAlarmsShared` để không đá văng RPC. Không bao giờ fallback ONVIF. |
| 5 | **Xiongmai / XMEye / iCSee** | **Sofia TCP `:34567` (`internal/xiongmai/events.go`)**: phiên riêng (hỗ trợ AES/RSA), gửi `GUARD_REQ (1500)` → `1501 Ret=100`, nghe `ALARM_REQ (1504)`, `KeepAlive (1006)` mỗi `AliveInterval` (`20s`), đóng bằng `UNGUARD_REQ (1502)` | *(Thường đóng cổng `:8899`)* | *(Chỉ có `AlarmServer` nhị phân `:15002`)* | `motion`, `human` (`HumanDectionNVRNew`), `vehicle` (`CarShape`), `face`, `line_cross`/`intrusion` (`VideoAnalyze`), `tamper`, `videoloss`, `io_alarm`, `disk_*`, `net_error` | **Đa phiên an toàn** (xác minh trên cả IPC & NVR 32 kênh). 1 phiên Sofia trên NVR nhận đủ sự kiện của cả 32 kênh. |
| 6 | **Raysharp (Advantech / Lorex / Swann)** | **Persistent Session Long-Poll (`internal/raysharp/ai.go`)**: `PollEventCheckLoop` trên `/API/Event/Check` (`plus_eventchk="eventAiPushPic"`), giữ sống Cookie + CSRF + con trỏ vòng (`reader_id`/`sequence`/`lap_number`) | *(Không cần — native kèm ảnh cắt AI)* | **`POST/GET /api/events/webhook/raysharp`** (cấp phát qua `EventPush` / `Notification`, hỗ trợ token NAT + IP cục bộ) | `motion`, `human`, `vehicle`, `face` (`FD`), `lpr` (`LPD`), `line_cross` (`LCD`), `intrusion`, `region_enter`/`exit`, `audio`, `tamper`, `videoloss`, `io_alarm`, `disk_*` | Tái sử dụng phiên giữa các nhịp poll (chỉ đăng nhập lại khi `401`/`ErrSessionExpired` và tự reset con trỏ khi `readerID_invalid`). |
| 7 | **TVT / Secuvision (NVMS-9000)** | **WebSocket NVMS-9000 (`internal/tvt/events.go`)**: `/requestWebsocketConnection?sessionID=...` cho tài khoản **Web Admin** (ánh xạ GUID→kênh, WS ping, `/device/alarm/unsubscribe`) | **Kênh CHÍNH cho tài khoản `rtsp`/ONVIF!** (`/onvif/Events` PullPoint, `MaxPullPoints=10`) | *(Web Admin HTTP Push nội bộ)* | `motion` (kèm `person`/`car`/`motor` trên FW `1.4.10+`), `line_cross`, `intrusion`, `face`, `lpr`, `audio`, `disk_*`, `net_error`, `illegal_access` | Tài khoản `rtsp`/ONVIF trả ngay `ErrAuthorityDenied` (0 lần quay WS) → Supervisor chuyển thẳng sang ONVIF PullPoint mượt mà. |
| 8 | **Uniview / Uniarch (LAPI V1.0)** | Fallback tự động sang **ONVIF PullPoint** khi camera nằm sau NAT / VLAN kín | **ONVIF Profile S/T PullPoint** (chiều ra an toàn qua NAT/Proxy) | **`POST /api/events/webhook/uniview`** (`POST/PUT/DELETE /LAPI/V1.0/System/Event/Subscription` qua `POST /api/events/provision`) | `motion`, `human`/`vehicle` (UMD), `line_cross`, `intrusion`, `region_enter`/`exit`, `audio`, `tamper`, `face`, `lpr`, `disk_*`, `net_error`, `illegal_access` | Hỗ trợ RFC 7616 SHA-256 Digest; tự ánh xạ `Channels/0` (IPC) và `Channels/1..N` (NVR). |
| 9 | **TP-Link VIGI / Tapo** | Dùng **ONVIF PullPoint** làm kênh thời gian thực cục bộ chính (tự thử cổng **`:2020`** cho Tapo khi chưa đặt cổng ONVIF) | **ONVIF PullPoint (`:2020/onvif/service` → `:80`)** | *(Chỉ hỗ trợ đẩy đám mây Tapo/VIGI)* | `motion`, `human`, `vehicle`, `pet`, `line_cross`, `intrusion`, `tamper`, `audio`, `disk_*`, `net_error` | Yêu cầu bật **Camera Account** trên ứng dụng Tapo để mở ONVIF `:2020`. |
| 10 | **Generic ONVIF** *(HeroSpeed / Longse / Axis / Hanwha / Bosch / OEM)* | **ONVIF PullPoint (`internal/onvif/events.go`)**: `CreatePullPointSubscription` + `PullMessages` + `Renew` + `Unsubscribe` | Chính thức (Native Standard) | **`POST /api/events/webhook/onvif`** (nhận SOAP `<wsnt:Notify>` từ `wsnt:Subscribe` — dự phòng hoàn hảo khi camera gSOAP trả `400` cho `PullMessages`) | `motion`, `line_cross`, `intrusion`, `tamper`, `human`, `vehicle`, `audio`, `io_alarm`, `disk_error`, `videoloss`, OEM `tnshik:*` | Lọc bỏ các bản tin khởi tạo `PropertyOperation="Initialized"` có giá trị `false` để không phát sinh cảnh báo `end` giả lúc mới kết nối. |

---

## 3. Kiến Trúc EventBus V2 & Ngân Sách RAM 1 GB (ARMv7 / ARM64)

### 3.1 Mô hình Sự kiện Chuẩn hóa (`internal/eventbus/types.go`)
Mọi sự kiện từ 10 hãng đều được chuẩn hóa về cấu trúc `eventbus.Event` (tương thích ngược 100% trường JSON cũ):
- **20 loại sự kiện chuẩn (`CanonicalEventTypes`):**
  `motion`, `human`, `vehicle`, `pet`, `face`, `lpr`, `line_cross`, `intrusion`, `region_enter`, `region_exit`, `tamper`, `audio`, `io_alarm`, `disk_full`, `disk_error`, `videoloss`, `camera_offline`, `camera_online`, `net_error`, `illegal_access`.
- **Trạng thái (`state`):** `"start"` (bắt đầu kích hoạt), `"end"` (kết thúc/giải trừ), `"pulse"` (xung đơn không có cạnh tắt).
- **Nguồn thu (`source`):** `"native_stream"`, `"longpoll"`, `"onvif_pull"`, `"webhook"`, `"inut-ai-edge"`, `"supervisor"`, `"test"`.
- **Liên kết ảnh chụp gọn nhẹ:** `has_snapshot: true`, `snapshot_url: "/api/events/snapshot?id=<event_id>"`.

### 3.2 Bảo vệ RAM 1 GB — Vòng Đệm Metadata & Snapshot LRU `3 MiB`
- **Vòng đệm sự kiện chỉ lưu metadata (`MaxRetainedEvents = 200`):** Trước khi lưu vào ring buffer (khoảng **`~200 KB`** RAM), `Bus.Publish` luôn xóa sạch `SnapshotB64` và `BackgroundB64` khỏi bản sao giữ lại — loại bỏ hoàn toàn nguy cơ tràn `40–55 MB` RAM khi 200 sự kiện liên tiếp có ảnh Base64.
- **Bộ nhớ đệm ảnh JPEG tách biệt (`internal/eventbus/snapshots.go` — `snapshotLRU`):**
  - Giới hạn kép: tối đa **`20` ảnh** (`max_snapshot_cache`) **VÀ** trần tổng dung lượng cứng **`3 MiB`** (`DefaultMaxSnapshotBytes = 3 * 1024 * 1024`). Khi vượt một trong hai ngưỡng, ảnh cũ nhất (LRU) được đẩy ra ngay lập tức.
  - Phục vụ trình duyệt và khách gọi API qua `GET /api/events/snapshot?id=<event_id>` (`Content-Type: image/jpeg`, `Cache-Control: private, max-age=60`, trả `404` nếu đã bị đẩy khỏi LRU).
- **Nhóm worker chụp ảnh theo yêu cầu (On-Demand Snapshot Pool):**
  - Khi sự kiện đến chưa kèm JPEG (và `capture_snapshots: true`, `state != "end"`), Bus đẩy tác vụ chụp vào hàng đợi giới hạn (`snapshotQueueCap = 32`) với đúng **`2` worker song song** (`snapshotWorkerCount = 2`, timeout **`3 giây`**).
  - Gọi qua bộ nhớ đệm `snapCache` có sẵn của máy chủ (`TTL 4s` + `single-flight` theo từng camera/kênh) nên **không bao giờ gây bão `ffmpeg`** dù nhiều sự kiện nổ đồng thời.

### 3.3 Khử Trùng Lặp & Chống Dội 2 Tầng (Two-Stage Dedup & Cooldown)
1. **Tầng 1 — Exact Dedup (cửa sổ `5 giây`):** Loại bỏ gói trùng chính xác bộ `(device_id, channel, event_type, state, timestamp)`.
2. **Tầng 2 — Per-Rule Cooldown:** Giảm nhiễu các luồng sự kiện dội liên tục `1 Hz` theo khóa `(device_id, channel, event_type)` với thời gian nghỉ cấu hình được (`cooldown_seconds`, mặc định **`5 giây`** cho `motion` và **`2 giây`** cho luật AI/Vượt rào/Xâm nhập).
3. **Bất biến chuyển trạng thái:** Các sự kiện **`state == "end"`**, **`camera_offline`** và **`camera_online`** **luôn được đi qua** tầng cooldown để bảo đảm trạng thái hiển thị không bị kẹt.

### 3.4 Bộ Giám Sát `Supervisor` (`internal/eventbus/supervisor.go`)
- **Bật/tắt nóng & Đồng bộ kho tức thì:** Gọi `POST /api/events/config` lập tức lưu bền vững xuống `config.yaml` (`config.SaveEventsConfig`) và khởi chạy/dừng bộ thu ngay không cần khởi động lại tiến trình; thêm/sửa/xóa camera trong kho tự động gọi `SyncInventory()` để cập nhật danh sách bộ thu.
- **Tái kết nối thông minh & Chống nhấp nháy Offline:** Lịch chờ lũy tiến kèm jitter **`2s → 5s → 15s → 30s → 60s`**; chỉ phát `camera_offline` sau khi trượt liên tiếp (`threshold = 2`, `debounce = 5s`) và tự phát `camera_online` khi kết nối lại ổn định.
- **Loại trừ theo thiết bị:** Danh sách `disabled_devices` cho phép tắt thu thập sự kiện riêng cho từng ID thiết bị.
- **Tôn trọng Outbound Proxy:** Toàn bộ bộ thu truyền `proxy.DialContext` khi thiết bị hoặc hệ thống bật Outbound Proxy.

### 3.5 Cơ Chế Chống Khóa Tài Khoản Camera (Auth-Lockout Guard)
Để tránh tình trạng một camera bị đổi mật khẩu làm bộ thu tự động thử lại liên tục và khiến firmware camera **khóa tài khoản 30 phút**, EventBus V2 tích hợp lớp bảo vệ **Auth-Lockout Guard** (`internal/eventbus/types.go`, `supervisor.go`, `collect_vendors.go`):
- **Phân loại lỗi xác thực trên đủ 10 hãng (`ErrAuthFailed` & `IsAuthError(err)`):** Nhận diện thống nhất `ErrAuthFailed`, các chuỗi lỗi đăng nhập/khóa tài khoản đặc thù của 10 hãng (`unauthorized`, `invalid password`, `wrong password`, `password error`, `auth fail`, `login fail`, `notauthorized`, `locklefttime`, `account locked`, `user locked`, `temporarily locked`, `authority denied`, `-40404`, `-40407`, `268632079`, `268632081`) và các mã token có ranh giới chữ số (`401`, `ret=203`, `ret=205`, `ret=207` — tránh khớp nhầm số cổng TCP như `:401:`).
- **Không phá vỡ fallback hợp lệ (`ErrFallbackToONVIF`):** `IsAuthError` luôn trả về `false` khi lỗi bao bọc `ErrFallbackToONVIF`, bảo đảm tài khoản giới hạn quyền hợp lệ (như tài khoản `rtsp`/ONVIF trên TVT) vẫn chuyển tiếp sang ONVIF PullPoint bình thường.
- **Ngắt mạch trong từng bộ thu hãng (`collect_vendors.go`):** Các bộ thu Dahua, Hikvision, Tiandy và ONVIF kiểm tra `IsAuthError(err)` trước khi thử cổng hoặc giao thức phụ, ngăn việc dội mật khẩu sai sang nhiều cổng cùng lúc.
- **Dừng ngay với 0 lần thử lại (`Mode: "auth_error"`):** Khi nhận lỗi xác thực/khóa tài khoản, `Supervisor` lập tức đặt trạng thái bộ thu thành **`Mode: "auth_error"`**, `Connected: false`, ghi `LastError`, **không quay vòng backoff** và **không fallback ONVIF** — giữ nguyên trạng thái tạm dừng (parked) đến khi có thay đổi thông tin kết nối.
- **Tự động đánh thức khi đổi mật khẩu (`credSig` & `endpointSig`):** `Supervisor` theo dõi chữ ký băm **SHA-256** của thông tin đăng nhập (`credSig = sha256(Username + Password + Proxy)`) và chữ ký điểm cuối (`endpointSig = ID|Host|Port|RTSPPort|Vendor`). Các sửa đổi thuần hiển thị (như đổi `Name` hoặc `Tags`) **không** đánh thức bộ thu đang parked; ngay khi người dùng cập nhật lại mật khẩu, tài khoản, địa chỉ/cổng hoặc hãng trong Kho camera, `SyncInventory()` lập tức khởi chạy lại bộ thu và kết nối lại tự động.

### 3.6 Sáu Kênh Đẩy Bất Đồng Bộ & Tích Hợp `MQTTRelay` (`dropOldestQueue[T]`)
Mọi kênh xuất sự kiện chạy trên goroutine worker riêng với hàng đợi vòng **drop-oldest** — khi mạng WAN, MQTT Broker hay Telegram mất kết nối, `Bus.Publish()` **không bao giờ bị treo** và **không bao giờ rò rỉ goroutine**:

| Kênh (Sink) | Hàng đợi | Cơ chế gửi & Bảo mật |
|---|---|---|
| **1. SSE (`GET /api/events/stream`)** | `32` / client | Đẩy JSON thời gian thực tới Web UI (`#events` & tab AI của từng camera), nhịp giữ kết nối `15s`. |
| **2. MQTT Relay Đa Broker (`internal/mqttrelay/`) & Legacy MQTT** | Theo từng profile (`128` RAM + Disk Spool tùy chọn) / Legacy `128` | Gắn qua giao diện tách rời **`eventbus.MQTTRelay`** (`Bus.SetMQTTRelay(r)`). Hỗ trợ đồng thời nhiều broker (`tcp://`, `ssl://`, `ws://`, `wss://`), `client_id_prefix`, `industrial_flat` + scalar `/state`, Store-and-Forward 2 tầng và cầu lệnh 2 chiều opt-in. Xem chi tiết tại [MQTT-RELAY.md](MQTT-RELAY.md). |
| **3. Central Hub Push** | `128` (gộp lô tối đa `20`) | Gửi HTTP POST gộp lô tới `<hub_url>/api/agent/events`; khóa `hub_secret` mã hóa `enc:`. |
| **4. Telegram Bot** | `64` | Định dạng HTML gọn đẹp; bỏ qua cạnh `end` để tránh nhắn đúp; chờ tối đa `3.5s` nếu ảnh chụp đang lấy rồi dùng **`sendPhoto`** (multipart) khi `telegram_include_photo: true`, ngược lại dùng **`sendMessage`**. Giới hạn tần suất theo từng camera (`telegram_min_interval_sec`, mặc định `10s`). `telegram_bot_token` mã hóa `enc:`, tuyệt đối không ghi log. |
| **5. Outbound HMAC Webhook** | `64` | Gửi JSON chỉ chứa metadata (kèm `snapshot_url`), header `User-Agent: kspcam-eventbus/2`, `X-Kspcam-Event-ID`, `X-Kspcam-Event-Type` và **`X-Kspcam-Signature: sha256=<hex HMAC-SHA256>`** khi có `webhook_secret` (`enc:`). Timeout mặc định `5s`, thử lại tối đa `1` lần (bỏ qua lỗi `4xx` trừ `429`). |
| **6. Internal Go Hooks (`AddHook`)** | `128` | Callback nội bộ có `recover()` chống panic để tích hợp sự kiện sang RedBida / Shinobi. |

**Chi tiết tích hợp `MQTTRelay` & khắc phục rò rỉ MQTT cũ:**
- **Giao diện tách rời không vòng lặp import (`internal/eventbus/types.go`):**
  ```go
  type MQTTRelay interface {
      PublishEvent(ev Event, snapReady <-chan struct{}, getSnap func(string) ([]byte, bool))
      HasActiveProfiles() bool
      ConnectedCount() (connected, total int)
      Close()
  }
  ```
- **Không gửi trùng lặp:** Khi `relay != nil && relay.HasActiveProfiles()`, `Bus.Publish()` chuyển thẳng `(ringEv, snapReady, b.GetSnapshot)` sang `relay.PublishEvent(...)` và bỏ qua hoàn toàn hàng đợi MQTT đơn broker cũ (`events.mqtt_*`).
- **Tích hợp trạng thái tổng hợp (`GET /api/events/status`):** Bổ sung hai trường JSON cộng thêm `mqtt_profiles_connected` và `mqtt_profiles_total`; trường `mqtt_connected` bằng `true` khi client cũ hoặc ít nhất 1 profile MQTT Relay đang kết nối, và `mqtt_enabled` bằng `true` khi `events.mqtt_enabled || relay.HasActiveProfiles()`. `Bus.Close()` (và bí danh `Bus.Stop()`) đóng sạch `mqttRelay` đúng 1 lần qua `stopOnce`.
- **Gia cố kênh MQTT đơn broker cũ (`internal/eventbus/sinks.go`):** Triệt tiêu rò rỉ goroutine khi mất mạng bằng `SetAutoReconnect(false)`, ngắt kết nối vô điều kiện mọi client cũ trước khi quay lại, cố định `WriteTimeout = 5s`, `KeepAlive = 25s`, `PingTimeout = 8s` và tuần tự hóa kết nối với khoảng nghỉ tối thiểu `5s` khi broker mất kết nối.

---

## 4. Cấu Hình `config.yaml` (`events:`)

```yaml
events:
  enabled: true
  box_id: "box-01"
  poll_interval_seconds: 2
  cooldown_seconds: 5             # 5s cho motion; luật AI tự động dùng tối đa 2s
  capture_snapshots: true         # tự chụp ảnh nền qua snapCache khi sự kiện thiếu ảnh
  max_snapshot_cache: 20          # tối đa 20 ảnh JPEG trong RAM (trần cứng 3 MiB)
  max_retained_events: 200        # vòng đệm metadata trong RAM

  # MQTT nội bộ
  mqtt_enabled: false
  mqtt_broker_host: "127.0.0.1"
  mqtt_broker_port: 12369
  mqtt_username: ""
  mqtt_password: ""               # tự mã hóa "enc:..." khi lưu qua UI/API
  mqtt_topic_prefix: "kspcam/events"
  mqtt_include_snapshot: false

  # Đẩy về Central Hub
  hub_push_enabled: false
  hub_url: ""
  hub_secret: ""                  # tự mã hóa "enc:..."

  # Cảnh báo Telegram Bot
  telegram_enabled: false
  telegram_bot_token: ""          # tự mã hóa "enc:..." — không bao giờ trả ngược plaintext
  telegram_chat_id: ""
  telegram_event_types: ["human", "vehicle", "intrusion", "line_cross", "camera_offline"]
  telegram_min_interval_sec: 10
  telegram_include_photo: true

  # Outbound Webhook ký HMAC-SHA256
  webhook_enabled: false
  webhook_url: ""
  webhook_secret: ""              # tự mã hóa "enc:..."
  webhook_event_types: []         # rỗng = gửi mọi loại sự kiện
  webhook_timeout_sec: 5

  # Tùy chọn bỏ qua một số camera cụ thể
  disabled_devices: []
```

> **Bảo mật bí mật tại nơi lưu trữ:** `telegram_bot_token`, `webhook_secret`, `hub_secret` và `mqtt_password` được mã hóa AES-256-GCM với tiền tố `enc:` bằng khóa `~/.kspcam.key`. API `GET /api/events/config` không bao giờ trả về chuỗi bí mật mà chỉ trả cờ boolean `*_set` (`telegram_bot_token_set`, `webhook_secret_set`, `hub_secret_set`, `mqtt_password_set`). Khi gửi `POST /api/events/config` với trường bí mật bỏ trống hoặc `"***"`, máy chủ giữ nguyên bí mật đã lưu.

---

## 5. Danh Mục REST API Sự Kiện & AI

### 5.1 Các Endpoint EventBus V2

| Phương thức & Đường dẫn | Quyền truy cập | Chức năng chính |
|---|---|---|
| `GET /api/events/status` | Viewer / Admin | Trạng thái tổng EventBus, bộ đếm (`total_events`, `retained_count`, `snapshot_cache_count`, `snapshot_cache_bytes`, `mqtt_published`, `mqtt_profiles_connected`, `mqtt_profiles_total`, `hub_pushed`, `telegram_sent`, `webhook_sent`) và bảng sức khỏe từng bộ thu **`collectors[]`** (`device_id`, `vendor`, `mode` — bao gồm `"auth_error"` khi dừng chống khóa tài khoản, `connected`, `last_event_at`, `last_error`, `events_total`, `reconnects`). |
| `GET /api/events/config` | Admin | Đọc cấu hình EventBus V2 hiện tại (đã che toàn bộ secret, kèm các cờ `*_set`). |
| `POST /api/events/config` | Admin | Cập nhật cấu hình EventBus V2, **lưu nguyên tử xuống `config.yaml`**, và **khởi động/dừng nóng** toàn bộ bộ thu & kênh đẩy ngay lập tức. |
| `GET /api/events/list` | Viewer / Admin | Lấy danh sách sự kiện gần nhất từ vòng đệm 200 mục (hỗ trợ lọc `device_id`, `vendor`, `event_type`, `limit`). |
| `GET /api/events/stream` | Viewer / Admin | Luồng **Server-Sent Events (`text/event-stream`)** phát trực tiếp sự kiện thời gian thực (giữ kết nối mỗi `15s`). |
| `GET /api/events/snapshot?id=<event_id>` | Viewer / Admin | Tải ảnh chụp JPEG từ bộ nhớ đệm LRU `3 MiB` (`Content-Type: image/jpeg`, `Cache-Control: private, max-age=60`; `404` nếu không có/đã bị đẩy ra). |
| `POST /api/events/poll` | Admin | Kích hoạt quét/làm mới tức thì cho bộ thu dạng poll và trả thống kê mới nhất. |
| `POST /api/events/ingest` | `inut-ai-edge` / API Key / Admin / Loopback | Cổng nạp sự kiện trung lập hãng: nhận 1 đối tượng JSON hoặc mảng tối đa **`500`** sự kiện (giới hạn `4 MiB`), chuẩn hóa và phát đi toàn bộ sink. |
| `POST /api/events/provision` | Admin | **Cấp phát Webhook 1-chạm** cho camera (`{id, callback_host, callback_port}`): sinh URL có chữ ký HMAC (`?device_id=...&token=...`) và tự đẩy cấu hình lên camera (`hikvision` → `HttpHostNotification`, `uniview` → LAPI `Event/Subscription`, `raysharp` → `EventPush`, `onvif` → `wsnt:Subscribe`). |
| `POST /api/events/test-sink` | Admin | Gửi 1 sự kiện kiểm thử đồng bộ qua kênh đã cấu hình (`{"sink": "telegram"}`, `{"sink": "webhook"}` hoặc `{"sink": "mqtt"}`), trả về `{"ok": true}` hoặc thông báo lỗi chi tiết. Với kiểm thử từng profile MQTT Relay chi tiết, xem `/api/mqtt/test` tại [MQTT-RELAY.md](MQTT-RELAY.md). |
| `POST/GET /api/events/webhook/raysharp` | Token HMAC hoặc LAN/VPN/Inventory | Nhận HTTP Push từ camera/NVR Raysharp (hỗ trợ cả `?device_id=...&token=...` xuyên NAT lẫn khớp IP cục bộ cũ). |
| `POST /api/events/webhook/hikvision` | Token HMAC hoặc LAN/VPN/Inventory | Nhận `HttpHostNotification` XML/multipart (kèm ảnh `image/jpeg` đính kèm nếu có) từ camera/NVR Hikvision. |
| `POST /api/events/webhook/uniview` | Token HMAC hoặc LAN/VPN/Inventory | Nhận thông báo sự kiện JSON/XML từ LAPI `Event/Subscription` của camera/NVR Uniview. |
| `POST /api/events/webhook/onvif` | Token HMAC hoặc LAN/VPN/Inventory | Nhận gói đẩy SOAP `<wsnt:Notify>` từ các thiết bị ONVIF `WS-BaseNotification` (bao gồm các thiết bị gSOAP có `PullMessages` lỗi 400). |

### 5.2 Các Endpoint Cấu Hình AI Cục Bộ (Raysharp & Seetong)

| Phương thức & Đường dẫn | Quyền truy cập | Chức năng chính |
|---|---|---|
| `GET /api/ai/capabilities` | Viewer / Admin | Đọc danh sách thuật toán AI đang hỗ trợ và trạng thái `On`/`Off` theo từng kênh (Raysharp 13 thuật toán; Seetong tối đa 7 luật: `human_form`, `vehicle_detect`, `region_detection`, `cross_boundary`, `vehicle_region`, `vehicle_cross_boundary`, `iot_defense`). |
| `GET/POST /api/ai/setting` | Viewer / Admin | Đọc/ghi tham số luật AI (công tắc, độ nhạy, vùng đa giác / đường vượt rào hệ `0..1000`, OSD, `trackEnable` trên Seetong `TR38Y51`). |
| `GET/POST /api/ai/linkage` | Viewer / Admin | Đọc/ghi liên kết báo động (Đèn chớp, Loa hú, Email, ghi hình, lịch đẩy thông báo). |
| `POST /api/ai/event-push` | Admin | Cấu hình HTTP EventPush chuyên biệt cho thiết bị Raysharp. |
| `GET/POST /api/smd` | Viewer / Admin | Bật/tắt & chỉnh độ nhạy SMD đa hãng (Dahua, TVT, Xiongmai, Seetong `1417/1416` + `1415/1414`, Raysharp, Uniview, TP-Link). |
| `GET/POST /api/deterrence` | Viewer / Admin | Kích hoạt Đèn trắng / Loa hú răn đe chủ động đa hãng (bao gồm Seetong `1300/1301`, `1492/1493`, `800/820`). |

---

## 6. Công Cụ MCP Cho Sự Kiện & AI (`internal/mcp/tools_ai_events.go`)

Trợ lý AI kết nối qua Stdio (`kspcam --mcp`) hoặc HTTP/SSE (`/mcp`) có thể điều khiển toàn bộ hệ thống sự kiện và cấu hình AI cục bộ:

| Công cụ MCP | Chức năng & Tham số chính |
|---|---|
| `kspcam_events_list` | Lấy danh sách sự kiện gần nhất từ EventBus V2 (lọc theo `device_id`, `vendor`, `event_type`, `limit`). |
| `kspcam_events_status` | Xem sức khỏe EventBus V2, dung lượng Snapshot LRU, thống kê từng sink (MQTT/Hub/Telegram/Webhook) và trạng thái từng bộ thu camera (`collectors[]`). |
| `kspcam_events_config` | Đọc hoặc cập nhật cấu hình EventBus V2 (bật/tắt bus, cooldown, snapshot capture, MQTT, Hub, Telegram, Outbound Webhook, `disabled_devices` — luôn che bí mật, không bao giờ trả token/secret thô). |
| `kspcam_events_provision` | Cấp phát 1-chạm Webhook có mã ký HMAC từ camera về `kspcam` (`id`, `callback_host`, `callback_port`) cho Hikvision, Uniview, Raysharp và ONVIF. |
| `kspcam_ai_get_capabilities` | Đọc các năng lực AI hỗ trợ trên camera/NVR (Raysharp & Seetong). |
| `kspcam_ai_get_setting` | Đọc cấu hình chi tiết & dải giá trị của một luật AI (`id`, `channel`, `ability`). |
| `kspcam_ai_set_setting` | Ghi cập nhật luật AI (`id`, `channel`, `ability`, `changes`) kèm xác minh đọc lại. |
| `kspcam_ai_get_linkage` | Đọc cấu hình liên kết báo động (Đèn/Loa/Email/Ghi hình) cho một luật AI (`id`, `channel`, `ability`). |
| `kspcam_ai_set_linkage` | Cập nhật liên kết báo động cho một luật AI (`id`, `channel`, `ability`, `changes`). |

---

## 7. Tài Liệu Liên Quan

- [MQTT-RELAY.md](MQTT-RELAY.md) — Kiến trúc Trạm trung chuyển MQTT Đa Broker (`internal/mqttrelay/`), REST API `/api/mqtt/*`, 6 công cụ MCP `kspcam_mqtt_*` và hướng dẫn mở rộng 1–500+ hộp biên.
- [PROTOCOL-SEETONG.md](PROTOCOL-SEETONG.md) & [SEETONG-CONFIG-API.md](SEETONG-CONFIG-API.md) — Đặc tả mã lệnh AI/Răn đe `:8091`, ghép kênh `SharedPool` và API Seetong.
- [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md), [PROTOCOL-HIKVISION.md](PROTOCOL-HIKVISION.md), [PROTOCOL-TIANDY.md](PROTOCOL-TIANDY.md), [PROTOCOL-XIONGMAI.md](PROTOCOL-XIONGMAI.md), [PROTOCOL-TVT.md](PROTOCOL-TVT.md), [PROTOCOL-UNIVIEW.md](PROTOCOL-UNIVIEW.md), [PROTOCOL-RAYSHARP.md](PROTOCOL-RAYSHARP.md), [PROTOCOL-TPLINK.md](PROTOCOL-TPLINK.md), [PROTOCOL-ONVIF.md](PROTOCOL-ONVIF.md).
