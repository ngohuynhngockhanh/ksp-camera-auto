# Trạm Trung Chuyển MQTT Đa Broker — MQTT Relay Station (`internal/mqttrelay/`)

Tài liệu kỹ thuật đầy đủ về **Trạm Trung Chuyển MQTT Đa Broker (`internal/mqttrelay/`)** trong `kspcam`. Hệ thống cho phép một hộp biên `kspcam` **RAM 1 GB (ARMv7 / ARM64)** phân phối đồng thời cảnh báo & sự kiện từ **10 hãng camera** tới nhiều MQTT Broker độc lập (ví dụ: RedBida / FUXA nội bộ, iNut Go Industrial qua FRPC/WSS/VPN, và các nền tảng SCADA / EMQX / Mosquitto / Node-RED bên ngoài) với độ tin cậy cao, cô lập lỗi tuyệt đối, bảo vệ thẻ nhớ/eMMC và tối ưu băng thông WAN.

---

## 1. Kiến Trúc Tổng Thể & Cô Lập Lỗi (`internal/mqttrelay/`)

Toàn bộ gói `internal/mqttrelay/` viết **thuần Go (`CGO_ENABLED=0`)**, không thêm phụ thuộc mới vào `go.mod` (tái sử dụng `github.com/eclipse/paho.mqtt.golang v1.5.1` cùng thư viện chuẩn `crypto/tls`, `text/template`, `crypto/hmac`, `crypto/sha1`, `crypto/sha256`).

```mermaid
flowchart LR
    subgraph Bus["EventBus V2 (internal/eventbus)"]
        EV["Bus.Publish(ev)<br/>(20 Canonical Types)"]
        SNAP["Snapshot LRU (3 MiB)<br/>+ snapReady chan"]
    end

    subgraph Relay["MQTT Relay Manager (internal/mqttrelay/)"]
        MGR["Manager<br/>SetConfig / Hot-Reload từng Profile"]
        W1["Worker #1: Local RedBida / FUXA<br/>(tcp://127.0.0.1:12369, kspcam_v2)"]
        W2["Worker #2: iNut Go Industrial<br/>(wss://.../mqtt hoặc FRPC TCP :1993)<br/>client_id_prefix + industrial_flat + /state"]
        W3["Worker #3: Cloud EMQX / SCADA<br/>(ssl://...:8883, custom_template)"]
        RT["Smart Router + Cooldown<br/>+ Rate Limit + Device.Tags"]
        SP["2-Tier Store-and-Forward<br/>Tier-1 RAM Ring + Tier-2 Rotating JSONL"]
        CMD["Phase 3 Opt-In Command Bridge<br/>(Retain Drop + Allowlist + HMAC + Replay Guard)"]
    end

    subgraph Isolated["Cô Lập Tuyệt Đối (Không Đụng Chạm)"]
        RB["internal/redbida/mqtt.go<br/>127.0.0.1:12369 (/private/i_gets, /private/i_sets)"]
    end

    EV --> MGR
    SNAP -. "getSnap / snapReady" .-> MGR
    MGR --> W1
    MGR --> W2
    MGR --> W3
    W2 --> RT
    RT --> SP
    W2 <--> CMD
```

### 1.1 Cấu Trúc Gói `internal/mqttrelay/`
| Tệp | Trách nhiệm chính |
|---|---|
| `manager.go` | Quản lý vòng đời toàn bộ profile (`Start`, `SetConfig`, `Statuses`, `ProfileStatus`, `RecentMessages`, `CommandAudit`, `ReconnectProfile`, `FlushSpool`, `TestProfile`, `PreviewEvent`, `PublishManual`, `PublishInventoryNow`, `Close`). Thực thi giao diện `eventbus.MQTTRelay` (`PublishEvent`, `HasActiveProfiles`, `ConnectedCount`, `Close`) không gây vòng lặp import. |
| `worker.go` | Mỗi profile chạy trên **1 goroutine độc lập** với **đúng 1 `paho.Client` được quản lý chặt** (`SetAutoReconnect(false)` — triệt tiêu rò rỉ goroutine/socket khi mạng WAN/FRPC đứt dài hạn). Điều phối backoff lũy tiến `1s → 2s → 4s → ... → 60s` kèm jitter ngẫu nhiên `±30%`, Birth/LWT, Heartbeat và Retained Camera Inventory. |
| `router.go` | Đánh giá bộ lọc `routes[]` theo `device_ids` (glob `*`), `vendors`, `tags` (`config.Device.Tags`), `channels`, `event_types` (chuẩn hóa) và `states`; áp dụng `cooldown_sec` theo luật và giới hạn tốc độ cửa sổ trượt `max_per_min`. |
| `render.go` | Render Topic Template an toàn (lọc ký tự `/`, `+`, `#`, `\x00`, khoảng trắng), dựng payload (`kspcam_v2`, `industrial_flat`, `custom_template`), phát gói scalar `/state` (`1`/`0`) và áp dụng chính sách ảnh chụp (`snapshot_policy`). |
| `spool.go` | Hàng đợi chống mất tin 2 tầng: **Tier 1 Priority RAM Ring** + **Tier 2 Rotating JSONL Disk Spool** chống mòn thẻ nhớ/eMMC + xả nhịp nhàng `live_first` khi có mạng lại. |
| `cmdbridge.go` | Cầu lệnh 2 chiều tùy chọn (**Phase 3 — tắt mặc định**): nhận lệnh `<cmd_prefix>/+`, loại gói `Retained`, kiểm tra allowlist, cửa sổ thời gian chống phát lại, chữ ký HMAC-SHA256, giới hạn đồng thời, xuất ACK và nhật ký kiểm toán 50 lệnh. |

### 1.2 Các Bất Biến Cô Lập & Tương Thích Ngược
1. **Cô lập hoàn toàn khỏi RedBida cục bộ (`127.0.0.1:12369`):**
   - Kênh cấu hình RedBida trong `internal/redbida/mqtt.go` (`/private/i_gets`, `/private/i_sets`) chạy trên kết nối riêng, hoàn toàn tách biệt với `internal/mqttrelay/`.
   - Sự cố đứt mạng WAN/FRPC hay bão sự kiện camera **không bao giờ** làm chậm hoặc ngắt thao tác ghi cấu hình RedBida.
   - `mqttrelay` không bao giờ đẩy sự kiện camera lên nhánh `/private/*` trên cổng `12369`, và không bao giờ định tuyến RPC RedBida sang broker công nghiệp từ xa.
2. **Tương thích ngược `events.mqtt_*` & `inut-bida-hub`:**
   - Khi `mqtt.enabled == false` và `len(mqtt.profiles) == 0` nhưng cấu hình cũ `events.mqtt_enabled == true`, `Manager` tự động tạo profile ảo `id: "legacy-default"` giữ nguyên topic `{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}` và định dạng `kspcam_v2` (tương thích 100% với `internal/bidahub/ai_events.go`).
   - Khi `mqttrelay.HasActiveProfiles() == true`, `eventbus.Bus` chuyển toàn bộ sự kiện sang `mqttrelay.PublishEvent(...)` và bỏ qua hàng đợi MQTT cũ để bảo đảm **0 tin trùng lặp**.
3. **Hot-Reload theo từng Profile:**
   - Khi chỉnh sửa hoặc thêm/xóa 1 profile, `Manager.SetConfig(...)` chỉ khởi động lại đúng profile thay đổi — các profile khác giữ nguyên phiên TCP/WSS đang sống.
4. **Ngân sách RAM 1 GB (ARMv7 / ARM64):**
   - Mỗi profile hoạt động tiêu thụ khoảng **`150–300 KB` RSS** (gồm ring đệm RAM 128 mục và vòng kiểm tra 30 tin gần nhất). Chạy đồng thời `5` broker chiếm **`< 2 MB` RSS**.

---

## 2. Chế Độ Xác Thực, Giao Thức Truyền Tải & Tương Thích iNut Go Industrial (`:1993` / FRPC)

### 2.1 Tham Số Giao Thức Bắt Buộc
Mọi worker của `internal/mqttrelay/` chuẩn hóa sẵn thông số chống treo kết nối NAT/FRPC:
- **Phiên bản giao thức:** Cố định **MQTT v3.1.1 (`protocolVersion = 4`)** và `clean_session = true` (broker nhúng trên iNut Go Industrial chỉ hỗ trợ MQTT v3.1.1 / v3.1 và từ chối MQTT v5.0 bằng `CONNACK 0x01`).
- **QoS:** Chỉ hỗ trợ `0` hoặc `1` (`0..1`; iNut Go Industrial hạ cấp QoS `2` xuống QoS `1`).
- **Timer chống nửa-mở (half-open TCP) qua FRPC / CGNAT:**
  - `keepalive_sec`: mặc định **`25s`** (giới hạn `10..300s`) — nhỏ hơn ngưỡng timeout rỗi `60s` của FRPC `tcp_mux`, Nginx và CGNAT di động.
  - `ping_timeout_sec`: mặc định **`8s`** (`2..60s`).
  - `write_timeout_sec`: mặc định **`5s`** (`2..30s`) — khớp với hạn ghi `5s` của broker iNut Go Industrial, chống treo goroutine khi đường truyền đứng hình.
  - `connect_timeout_sec`: mặc định **`5s`** (`2..30s`).
- **Backoff tái kết nối kèm Jitter:** `1s → 2s → 4s → ... → 60s` với **`±30%` crypto-random jitter** giúp hàng trăm hộp biên không dội kết nối cùng lúc (thundering herd) và không chạm ngưỡng tarpit 32 khe trên broker.

### 2.2 Bốn Chế Độ Xác Thực (`auth_mode`)

| `auth_mode` | Cách sinh `ClientID` & Xác thực | Bí mật mã hóa (`enc:`) | Phạm vi áp dụng |
|---|---|---|---|
| `none` | `kspcam-<slug(box_id)>-<slug(profile_id)>` (hoặc `client_id` tùy chỉnh); không gửi user/pass. | Không | Broker nội bộ không xác thực (ví dụ RedBida `127.0.0.1:12369`). |
| `standard` | `client_id` cố định theo box + profile; gửi `username` và `password`. | `password` | EMQX, Mosquitto, HiveMQ, Home Assistant, broker SCADA chuẩn. |
| `client_id_prefix` | **`<client_id_prefix>_kspcam_<slug(box_id)>_<slug(profile_id)>`** (tối đa `128` ký tự, duy nhất theo từng box + profile). Broker xác thực bằng `strings.HasPrefix(clientID, allowedPrefix)` và bỏ qua username/password. | `client_id_prefix` (luôn che dạng `<prefix***>_kspcam_...` trong API/UI/MCP/log) | **Bắt buộc cho iNut Go Industrial (`:1993` / `:2023/mqtt` / FRPC)** chế độ toàn quyền topic (Non-`DC.`). |
| `dc_otp` | Sinh `ClientID` có chữ ký động: `DC.<8hex-salt>.<station_name>.<expUnix>.<base64(sha1(salt+station_name+expUnix+api_secret))>` (hạn `1 giờ`, tự làm mới mỗi lần tái kết nối). | `api_secret` | Trạm iNut Go Industrial chế độ ACL khóa chặt vào `/station/<station_name>/...`. |

> **Chú ý chống vòng lặp đá phiên (Duplicate-ID Kick Loop):** Khi nhiều hộp `kspcam` cùng kết nối tới một trạm iNut Go Industrial dùng chung `client_id_prefix`, hậu tố `_kspcam_<box_id>_<profile_id>` bảo đảm mỗi hộp biên có một `ClientID` duy nhất, không bao giờ đá phiên của hộp khác.

### 2.3 Hướng Dẫn Chọn Tầng Truyền Tải (`broker_url` & `use_proxy`)

`mqttrelay` hỗ trợ đủ 4 lược đồ: `tcp://`, `ssl://` (`tls://` và `mqtts://` tự chuẩn hóa về `ssl://`), `ws://`, `wss://` (chuỗi `host:port` không có scheme mặc định thành `tcp://`). Khi dùng `ssl://`/`wss://`, hỗ trợ `tls_ca_file` (PEM) và `tls_insecure_skip_verify`. Trường `use_proxy` nhận `never` (mặc định), `auto`, `global` hoặc URL proxy cụ thể (`SetCustomOpenConnectionFn` qua `internal/proxy`).

| Môi trường mạng | Định dạng `broker_url` | Đánh giá bảo mật & lưu ý vận hành |
|---|---|---|
| **Internet công cộng (Khuyên dùng cho iNut Go Industrial)** | `wss://<ten-mien-tram>/mqtt` | **Mã hóa TLS đầu cuối qua HTTPS/WebSocket** (`/mqtt` trên cổng web backend `:2023`), che kín hoàn toàn `<client_id_prefix>` và payload trên Internet. |
| **Internet qua cổng TCP FRPC thô** | `tcp://<frpc-host>:<remote-port>` | Đường truyền **TCP thuần (không có TLS)**, FRPC gắn `proxy_protocol_version = v2` để broker ghi nhận Real WAN IP. **CẤM bật TLS (`ssl://`) vào cổng TCP này** — gói TLS `ClientHello (0x16)` gửi vào `:1993` sẽ bị bộ lọc forensics nhận diện là `tls_scanner` và khóa IP `30 giây`! |
| **Mạng VPN nội bộ hoặc LAN** | `tcp://<ip-vpn-hoac-lan>:1993` | Đường hầm VPN đã mã hóa ở tầng mạng, độ trễ thấp, kết nối thẳng tới cổng `:1993`. |
| **Cloud Broker chuyên dụng (EMQX / Mosquitto)** | `ssl://<mqtt-domain>:8883` hoặc `wss://<mqtt-domain>/mqtt` | Mã hóa TLS/mTLS chuẩn công nghiệp cho đội xe lớn `150–500+` hộp biên. |

### 2.4 Đặc Thù Anti-Spam & Giới Hạn Trên Broker iNut Go Industrial (`:1993`)
- **Chống spam / Tarpit / Cooldown** theo khóa `(RealIP, ClientID)`:
  - `1–4` lần sai xác thực trong `60s` → từ chối ngay `CONNACK 0x05`.
  - `5–9` lần trong `60s` → tarpit trễ dần (`2s → 5s → 10s`, tối đa `32` khe).
  - `≥ 10` lần trong `60s` → chặn cooldown `30s` (gói thăm dò không phải MQTT hoặc TLS trên cổng TCP kích hoạt cooldown theo toàn bộ IP).
- **Lưu trữ & Retained Store:** Hoàn toàn trong RAM (`Session Present = 0`), LRU retained tối đa **`10.000` topic** và **`256 KiB`/gói**; gói tối đa `4 MiB`, hàng đợi ra mỗi client `2.048` gói. Vì vậy chỉ bật `retain` cho các topic trạng thái ít biến thể (`status`, `heartbeat`, `inventory`, `/state`), không bật `retain` trên mọi sự kiện tức thời.

---

## 3. Định Tuyến Thông Minh, Mẫu Topic, Payload & Chính Sách Ảnh

### 3.1 Nhãn Camera (`Device.Tags`) & Luật Định Tuyến (`routes[]`)
Mỗi camera trong `cameras.yaml` hỗ trợ trường tùy chọn `tags: []` (ví dụ: `["cong_chinh", "kho_lanh", "ai_critical"]`) để phân nhóm định tuyến linh hoạt mà không phải sửa lại khi đổi IP.

Mỗi profile chứa danh sách `routes[]` (`MQTTRouteRule`). Khi `routes` rỗng, mọi sự kiện đều được chuyển tiếp. Khi có ít nhất 1 luật bật (`enabled: true`, mặc định `true` trong YAML):
- **Điều kiện khớp (AND giữa các trường khác rỗng, OR trong cùng danh sách):**
  - `event_types`: chuẩn hóa qua `eventbus.NormalizeEventType` (vd. `["human", "vehicle", "intrusion", "line_cross", "camera_offline", "camera_online", "disk_error"]`).
  - `states`: `["start", "end", "pulse"]`.
  - `vendors`: vd. `["dahua", "hikvision", "seetong"]`.
  - `device_ids`: hỗ trợ ký tự đại diện glob `*` (vd. `"cam-cong-*"`).
  - `tags`: khớp với bất kỳ nhãn nào trong `Device.Tags`.
  - `channels`: danh sách số kênh `1..N`.
- **Chống lặp & giới hạn lưu lượng theo luật:**
  - `cooldown_sec` (`0..3600`): thời gian nghỉ theo khóa `(device_id, channel, event_type)`.
  - `max_per_min` (`0..6000`): giới hạn số tin/phút theo cửa sổ trượt.
  - **Bất biến SCADA:** Các sự kiện `camera_offline`, `camera_online` và cạnh giải trừ `state == "end"` (khi luật có đăng ký `"end"`) **luôn được đi qua** cooldown/rate-limit để đèn báo hoặc coil cảnh báo trên FUXA/PLC không bao giờ bị kẹt ở trạng thái `ON`.
- **Ghi đè theo luật:** Hỗ trợ `topic_override` và `payload_preset_override` riêng cho từng luật.

### 3.2 Mẫu Topic An Toàn (`topic_template`)
Hỗ trợ 14 biến thay thế: `{prefix}`, `{site}`, `{box_id}`, `{device_id}`, `{device_name}`, `{vendor}`, `{host}`, `{channel}`, `{channel_key}`, `{event_type}`, `{canonical_type}`, `{sub_type}`, `{state}`, `{source}`.
- Mọi giá trị biến đi qua `sanitizeTopicSegment` (loại bỏ `/`, `+`, `#`, `\x00`, khoảng trắng) để chống tiêm ký tự wildcard MQTT.
- Topic sau render được kiểm tra không rỗng, không chứa `+`/`#` và dài tối đa **`256` byte**.
- **Quy ước không gian tên khuyên dùng:**
  - Profile `inut_industrial`: `topic_prefix = "inut/cam"`, `topic_template = "{prefix}/{site}/{box_id}/{device_id}/{canonical_type}"` — tương thích quy ước `inut/*` và không xung đột với `inut/iec104/*`, `inut/iec61850/*`, `data/*`, `/station/*`.
  - Profile `local_redbida` / mặc định: `topic_prefix = "kspcam/events"`, `topic_template = "{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}"`.

### 3.3 Ba Bộ Khuôn Payload (`payload_preset`) & Sub-topic Scalar `/state`

1. **`industrial_flat`** (`< 350B`, mặc định cho preset `inut_industrial` — lý tưởng cho **iNut Go Industrial / FUXA Pro / Node-RED / SCADA**):
   JSON phẳng 1 cấp có sẵn cờ số & boolean:
   ```json
   {
     "box": "box-xuong-01",
     "site": "xuong_a",
     "camera": "Cam Cổng Chính",
     "device_id": "cam-cong-1",
     "ch": 1,
     "vendor": "hikvision",
     "type": "human",
     "state": "start",
     "value": 1,
     "alarm": true,
     "ts": 1765161600,
     "ts_iso": "2026-12-08T02:40:00Z",
     "summary": "Human detected on CH1",
     "snap_url": "/api/events/snapshot?id=ev_12345"
   }
   ```
   Trong đó `value = 1`, `alarm = true` cho `start`/`pulse`; `value = 0`, `alarm = false` cho `end`.

2. **Tùy chọn `emit_scalar_state: true` (Zero-Glue cho FUXA SCADA):**
   - Song song với gói JSON chính trên `<topic>`, worker phát thêm 1 gói **retained** có payload số thuần **`"1"`** (`start`/`pulse`) hoặc **`"0"`** (`end`) tới **`<topic>/state`**.
   - Các tag `MQTTclient` của **FUXA Pro** (`type: number`, `options: None`) gắn thẳng vào `<topic>/state` để đổi màu biểu tượng, ghi nhật ký cảnh báo hoặc chạy kịch bản xuất ngõ ra Modbus TCP / PLC / còi báo động mà **không cần viết bất kỳ đoạn JSONPath hay script tách chuỗi nào**.

3. **`kspcam_v2`** (`< 600B`, mặc định cho `local_redbida` / `custom`):
   Gói JSON `eventbus.Event` chuẩn hóa đầy đủ (đã xóa dữ liệu ảnh thô, `metadata` giới hạn `2 KB`), tương thích trực tiếp với `inut-bida-hub`.

4. **`custom_template`**:
   Sử dụng `text/template` chuẩn Go, kiểm tra cú pháp ngay lúc lưu, giới hạn đầu ra **`8 KB`**, chỉ mở danh sách hàm an toàn (`lower`, `upper`, `slug`, `json`, `unix`, `boolInt`).

### 3.4 Chính Sách Ảnh Chụp (`snapshot_policy`)

| Giá trị | Hành vi | Khuyến nghị băng thông |
|---|---|---|
| **`url_only`** *(mặc định)* | Chỉ gửi `has_snapshot` và đường dẫn `snapshot_url` (ghép thêm `public_base_url` nếu cấu hình). | **An toàn nhất cho WAN/FRPC** — mỗi sự kiện `< 600B`, không làm nghẽn kênh MQTT. |
| `none` | Loại bỏ hoàn toàn mọi trường liên quan tới ảnh. | Tối ưu cho kết nối 4G/SCADA chỉ cần tín hiệu số. |
| `thumbnail_b64` | Chờ tối đa `1.5s` theo `snapReady`, chỉ nhúng Base64 nếu kích thước `<= max_snapshot_kb` (mặc định `32 KB`, trần cứng `64 KB`; nếu lớn hơn sẽ tự lược bỏ trường ảnh). | Chỉ nên dùng trên mạng LAN/VPN băng thông rộng. |
| `separate_topic` | Gửi nhanh gói JSON cảnh báo trên `<topic>`, sau đó gửi ảnh JPEG nhị phân thô lên `<topic>/snapshot` (QoS 0, tiết kiệm 33% so với Base64, không bao giờ ghi xuống disk spool). | Phù hợp với consumer đọc ảnh tách luồng trên LAN. |

---

## 4. Bộ Đệm Chống Mất Tin 2 Tầng, LWT / Heartbeat, Inventory & Cầu Lệnh 2 Chiều

### 4.1 Bộ Đệm Store-and-Forward 2 Tầng (An Toàn RAM 1 GB & Chống Mòn Thẻ Nhớ/eMMC)
- **Tầng 1 — Priority RAM Ring:** Kích thước `ram_queue_size` (mặc định `128`, giới hạn `16..2048`, chiếm `< 128 KB` RAM). Khi hàng đợi đầy, bộ đệm đẩy bỏ tin ưu tiên thấp (`motion`, `end`) trước để giữ lại cảnh báo trọng yếu (`human`, `vehicle`, `intrusion`, `line_cross`, `camera_offline`, `disk_error`), đồng thời tăng bộ đếm `dropped_total`.
- **Tầng 2 — Rotating JSONL Disk Spool (Tùy chọn `spool_enabled: true`):**
  - Lưu tại `<spool_dir>/<slug(profile_id)>/seg_a.jsonl` và `seg_b.jsonl` (mặc định `spool_dir: "/var/lib/kspcam/mqtt-spool"`).
  - Trần dung lượng `spool_max_kb` (mặc định `2048 KB`, `64..8192 KB`) và thời hạn `spool_ttl_sec` (mặc định `900s`, `60..86400s` — tin quá hạn tự loại khi xả).
  - **Bảo vệ độ bền thẻ nhớ/eMMC:** **Tuyệt đối 0 lần ghi đĩa khi broker đang kết nối bình thường!** Chỉ ghi xuống đĩa khi:
    1. Mất kết nối quá `5 giây` và hàng đợi RAM vượt ngưỡng `50%` (ghi gộp lô mỗi `5 giây`, không `fsync` từng sự kiện), hoặc
    2. Tiến trình tắt êm (`SIGTERM` / `Close()`).
  - Không bao giờ ghi gói Heartbeat hay ảnh nhị phân xuống đĩa.
- **Xả tin nhịp nhàng ưu tiên tin mới (`live_first`):** Khi kết nối lại, worker dùng token-bucket tốc độ `drain_rate_per_sec` (mặc định `10 msg/s`, `1..100 msg/s`) để xả tồn đọng song song với xen kẽ ưu tiên tin thời gian thực mới phát sinh đi trước — không gây bão broker và không làm trễ cảnh báo nóng.

### 4.2 Presence (Birth / LWT), Heartbeat & Tự Động Khám Phá Kho Camera
- **LWT & Birth (`lwt_enabled: true`):**
  - Đăng ký Last Will (`status: "offline"`, QoS `1`, `retain: true`) lên `status_topic` ngay lúc `CONNECT`.
  - Ngay khi kết nối thành công: bắn gói Birth (`{"box_id":"...","site":"...","status":"online","version":"...","ts":"..."}`, QoS `1`, `retain: true`).
  - Khi tắt êm: bắn `{"status":"offline","reason":"shutdown"}` trước khi `Disconnect(200)`.
- **Heartbeat (`heartbeat_interval_sec`, mặc định `60s`, đặt `-1` để tắt, hợp lệ `10..3600s`):**
  - Bắn gói JSON gọn `< 300B` (QoS `0`, `retain: true`) lên `<status_topic_parent>/heartbeat` gồm `box_id`, `uptime_sec`, `cameras_total`, `collectors_connected`, `collectors_total`, `rss_mb`, `events_total`, `spool_depth`, `ts`.
- **Retained Camera Inventory Discovery (`publish_inventory: true`):**
  - Bắn danh sách tóm tắt kho camera hiện tại (`id`, `name`, `vendor`, `channels`, `tags` — **tuyệt đối không kèm mật khẩu hay thông tin nhạy cảm**) lên `<prefix>/<site>/<box_id>/inventory` (QoS `0`, `retain: true`) mỗi khi kết nối hoặc khi kho camera thay đổi (`PublishInventoryNow()`).

### 4.3 Cầu Lệnh 2 Chiều Tùy Chọn — Phase 3 (`commands:`, Tắt Mặc Định)
Tính năng điều khiển ngược qua MQTT tuân thủ nguyên tắc **Opt-In nghiêm ngặt**:
- **Tắt mặc định (`commands.enabled: false`)** và chỉ đăng ký `<cmd_prefix>/+` (QoS `1`) khi bật `enabled: true` **VÀ** khai báo rõ danh sách `allowed_actions`.
- **Loại bỏ ngay mọi gói `Retained` (`msg.Retained() == true`):** Triệt tiêu hoàn toàn nguy cơ bật lại còi hú, đèn chớp hoặc quay PTZ từ lệnh cũ còn sót trên broker sau khi hộp biên khởi động lại.
- **6 hành động được hỗ trợ trong `allowed_actions`:**
  | Hành động | Tác vụ thực thi |
  |---|---|
  | `status` | Trả ngay gói ACK kèm trạng thái hộp biên và danh sách bộ thu camera. |
  | `poll_now` | Đồng bộ kho (`SyncInventory`) và kích hoạt quét tức thì cho bộ thu dạng poll. |
  | `snapshot` | Chụp ảnh JPEG tức thời và xuất ảnh lên `<cmd_prefix>/ack/snapshot/<device_id>`. |
  | `deterrence_trigger` | Kích hoạt / tắt Đèn trắng hoặc Loa hú răn đe chủ động (`TriggerDeterrence`). |
  | `defense_arm` | Bật / tắt chế độ phòng vệ chủ động / AI arming trên camera hỗ trợ. |
  | `ptz_preset` | Gọi điểm nhớ PTZ (`GotoPreset`) theo `device_id`, `channel`, `preset_id`. |
- **Lớp phòng vệ bảo mật:**
  - **Chống phát lại (Replay Guard):** Từ chối mọi lệnh có dấu thời gian lệch quá `±max_age_sec` (mặc định `60s`, giới hạn `5..600s`).
  - **Xác thực chữ ký `HMAC-SHA256`:** Khi khai báo `commands.hmac_secret` (mã hóa `enc:` tại nơi lưu), mọi gói lệnh bắt buộc có chữ ký `sig` hợp lệ.
  - **Giới hạn tài nguyên:** Semaphore tối đa **`2`** tác vụ camera đồng thời, timeout **`8 giây`**/lệnh, xuất phản hồi có cấu trúc lên `<cmd_prefix>/ack` và ghi vòng kiểm toán **`50`** lệnh gần nhất (`CommandAudit`).

---

## 5. Danh Sách Kiểm Tra Mở Rộng Đội Xe (Fleet Scale Checklist)

| Quy mô đội xe | Cấu hình hộp biên (`kspcam`) | Tầng mạng / FRPC / Bảo mật | Tầng Broker trung tâm |
|---|---|---|---|
| **1–10 hộp biên** *(Triển khai thí điểm / nhà xưởng nhỏ)* | `keepalive_sec: 25`, `write_timeout_sec: 5`, `snapshot_policy: "url_only"`, `industrial_flat` (+ `emit_scalar_state: true` nếu dùng FUXA), `spool_enabled: true`, `spool_max_kb: 2048`. | Dùng `wss://<tram>/mqtt` trên Internet hoặc `tcp://<frpc-host>:<port>` / VPN; `< 600B`/sự kiện, lưu lượng keepalive rỗi chỉ `~0.1 B/s`/hộp. | Broker nhúng iNut Go Industrial (`:1993`) xử lý nhẹ nhàng `10–30` kết nối đồng thời và `< 50 msg/s`. |
| **10–100 hộp biên** *(Đa điểm / nhà máy quy mô vừa)* | Bật `routes[]` để **loại bỏ `motion` nhiễu** ra WAN (chỉ gửi `human`, `vehicle`, `intrusion`, `line_cross`, `camera_offline`, `disk_error`); đặt `cooldown_sec: 3–5`, `drain_rate_per_sec: 10`, giữ backoff jitter `±30%`, `heartbeat_interval_sec: 60`. | Ưu tiên **`wss://`** (TLS) hoặc VPN thay cho TCP thô qua Internet; cấp `box_id` duy nhất cho từng hộp; theo dõi giới hạn cổng/conntrack trên FRPC; chỉ bật `retain` trên `status`/`heartbeat`/`/state` để giữ tổng topic retained thấp xa ngưỡng `10.000`. | Broker iNut Go Industrial chịu tải ổn định đến **`~100` hộp biên** (`~100` socket rỗi chiếm `< 5 MB` RAM; `< 500 msg/s` cao điểm) nếu tắt Base64 ảnh qua WAN và lọc `motion`. Đặt `clean_session: true`, theo dõi RAM máy chủ broker. |
| **150–500+ hộp biên** *(Đội xe doanh nghiệp)* | `heartbeat_interval_sec: 60–120`, chỉ mở luật AI trọng yếu ra WAN, `spool_ttl_sec: 900`, `drain_rate_per_sec: 5`, `snapshot_policy: "url_only"` hoặc `"none"`, `emit_scalar_state` chỉ bật cho camera gắn SCADA. | Chuyển từ FRPC đơn điểm sang đầu cuối TLS chuyên dụng (`ssl://mqtt.domain:8883` hoặc `wss://mqtt.domain/mqtt` sau HAProxy/NLB); áp dụng mTLS hoặc ACL riêng từng hộp (`publish inut/cam/<site>/<box_id>/#`). | Dùng **EMQX / Mosquitto / NanoMQ** chuyên dụng (`ulimit -n >= 8192`) kết hợp **Shared Subscriptions** (`$share/workers/inut/cam/+/+/+`) để mở rộng ngang các dịch vụ tiêu thụ; không dùng broker nhúng đơn nút ở quy mô `> 150–200` hộp. |

---

## 6. Cấu Hình `config.yaml` (`mqtt:`) & Nhãn `cameras.yaml`

```yaml
mqtt:
  enabled: true
  site: "xuong_a"
  spool_dir: "/var/lib/kspcam/mqtt-spool"
  profiles:
    - id: "local-redbida"
      name: "Local RedBida / FUXA"
      enabled: true
      preset: "local_redbida"
      broker_url: "tcp://127.0.0.1:12369"
      auth_mode: "none"
      keepalive_sec: 30
      qos: 0
      retain: false
      topic_prefix: "kspcam/events"
      topic_template: "{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}"
      payload_preset: "kspcam_v2"
      snapshot_policy: "url_only"
      spool_enabled: false

    - id: "inut-industrial-main"
      name: "iNut Go Industrial (WSS TLS)"
      enabled: true
      preset: "inut_industrial"
      broker_url: "wss://<ten-mien-tram>/mqtt"   # Hoặc tcp://<ip-vpn>:1993 / tcp://<frpc-host>:<port>
      auth_mode: "client_id_prefix"              # none | standard | client_id_prefix | dc_otp
      client_id_prefix: ""                       # Tự mã hóa "enc:..." khi lưu qua UI/API
      use_proxy: "never"                         # never | auto | global | <proxy_url>
      keepalive_sec: 25
      ping_timeout_sec: 8
      write_timeout_sec: 5
      connect_timeout_sec: 5
      qos: 1
      retain: false
      lwt_enabled: true
      status_topic: "inut/cam/{site}/{box_id}/status"
      heartbeat_interval_sec: 60                 # -1 để tắt
      publish_inventory: true
      topic_prefix: "inut/cam"
      topic_template: "{prefix}/{site}/{box_id}/{device_id}/{canonical_type}"
      payload_preset: "industrial_flat"          # kspcam_v2 | industrial_flat | custom_template
      emit_scalar_state: true                    # Bắn thêm <topic>/state = "1" / "0" (retained) cho FUXA
      snapshot_policy: "url_only"                # none | url_only | thumbnail_b64 | separate_topic
      max_snapshot_kb: 32
      ram_queue_size: 128
      spool_enabled: true
      spool_max_kb: 2048
      spool_ttl_sec: 900
      drain_rate_per_sec: 10
      routes:
        - name: "AI & Cảnh báo trọng yếu"
          enabled: true
          event_types: ["human", "vehicle", "intrusion", "line_cross", "camera_offline", "camera_online", "disk_error"]
          states: ["start", "end", "pulse"]
          vendors: []
          device_ids: []
          tags: []                               # Khớp với trường tags trong cameras.yaml
          channels: []
          cooldown_sec: 3
          max_per_min: 30
      commands:
        enabled: false                           # TẮT MẶC ĐỊNH — chỉ bật khi cần điều khiển ngược
        topic_prefix: "inut/cam/{site}/{box_id}/cmd"
        allowed_actions: ["status", "poll_now", "snapshot", "deterrence_trigger", "defense_arm", "ptz_preset"]
        hmac_secret: ""                          # Tự mã hóa "enc:..." khi lưu
        max_age_sec: 60
```

> **Mã hóa bí mật tại nơi lưu trữ (`config.SaveMQTTConfig`):** Bốn trường nhạy cảm (`password`, `client_id_prefix`, `api_secret`, `commands.hmac_secret`) được tự động mã hóa **AES-256-GCM** với tiền tố `enc:` bằng khóa `~/.kspcam.key` và lưu nguyên tử qua AST `yaml.Node`. Mọi phản hồi API/MCP không bao giờ trả bí mật dạng rõ — chỉ trả chuỗi rỗng `""` kèm cờ boolean `password_set`, `client_id_prefix_set`, `api_secret_set`, `hmac_secret_set`. Khi cập nhật profile với trường bí mật bỏ trống hoặc `"***"`, giá trị đã lưu được giữ nguyên.

---

## 7. Danh Mục REST API (`internal/server/api_mqtt.go`)

| Phương thức & Đường dẫn | Quyền truy cập | Thân yêu cầu / Phản hồi & Chức năng |
|---|---|---|
| `GET /api/mqtt/profiles` | Viewer *(rút gọn trạng thái)* / Admin *(đầy đủ, che bí mật)* | Trả về `{enabled, site, spool_dir, profiles: [{...MQTTProfile + *_set booleans, status: {state, connected, connected_since, rtt_ms, sent_total, failed_total, dropped_total, queued_ram, queued_disk, reconnects, last_pub_at, last_pub_topic, last_error, commands_executed, last_cmd_at}}]}`. |
| `POST /api/mqtt/config` | Admin | Cập nhật cấu hình chung `{enabled, site, spool_dir}`, lưu nguyên tử xuống `config.yaml` và áp dụng nóng. Trả về `{ok}`. |
| `POST /api/mqtt/profiles` | Admin | Thêm mới hoặc cập nhật một profile `{profile: {...}}` (giữ nguyên bí mật `enc:` nếu bỏ trống), hot-reload riêng profile đó. Trả về `{ok, profile, status}`. |
| `DELETE /api/mqtt/profiles?id=<id>` | Admin | Ngắt kết nối sạch và xóa profile khỏi `config.yaml`. Trả về `{ok}`. |
| `POST /api/mqtt/test` | Admin | **Kiểm thử 1-chạm đồng bộ** trên `profile_id` đã lưu hoặc bản nháp `profile` chưa lưu: `CONNECT` → `PUBLISH` (chờ `PUBACK` nếu QoS 1) → `DISCONNECT`. Trả về `{ok, connect_ms, publish_ms, resolved_client_id_masked, resolved_topic, scalar_topic, payload_preview, payload_bytes, error}`. *(Ngoài ra `POST /api/events/test-sink` cũng hỗ trợ `{"sink": "mqtt"}` để tương thích ngược.)* |
| `POST /api/mqtt/preview` | Admin | Chạy thử không I/O (`{profile, sample_event?}`): kiểm tra khớp luật `routes[]`, dựng sẵn `topic`, `scalar_topic`, `payload`, `payload_bytes` và phát cảnh báo `warning` nếu gói vượt `2048` byte qua WAN. |
| `POST /api/mqtt/profiles/reconnect` | Admin | Yêu cầu `{id}`: đóng phiên hiện tại và kết nối lại ngay lập tức (reset backoff). Trả về `{ok}`. |
| `POST /api/mqtt/profiles/flush-spool` | Admin | Yêu cầu `{id}`: xóa sạch hàng đợi tồn đọng RAM/Disk Spool của profile chỉ định. Trả về `{ok}`. |
| `GET /api/mqtt/recent?profile_id=<id>&limit=30` | Admin | Đọc vòng đệm kiểm tra nội bộ tối đa `30` tin nhắn đã phát gần nhất (`{messages: [{ts, topic, payload, bytes, qos, retain, latency_ms, ok, error}]}`) mà không cần subscribe ngược lên broker. |

---

## 8. Công Cụ MCP Cho Trạm MQTT (`internal/mcp/tools_mqtt.go`)

Các trợ lý AI kết nối qua Stdio (`kspcam --mcp`) hoặc HTTP/SSE (`/mcp`) có thể giám sát, cấu hình và chẩn đoán toàn bộ Trạm MQTT Relay (mọi bí mật luôn bị che tuyệt đối):

| Công cụ MCP | Tham số chính | Chức năng |
|---|---|---|
| `kspcam_mqtt_status` | *(không bắt buộc)* | Xem sức khỏe thời gian thực của toàn bộ profile: trạng thái kết nối, RTT (`ms`), số tin đã gửi/lỗi/bỏ, độ sâu hàng đợi RAM + Disk Spool, số lần tái kết nối, lỗi gần nhất và thống kê lệnh 2 chiều. |
| `kspcam_mqtt_profiles` | `action` (`list` / `upsert` / `delete` / `toggle`), `id`, `preset`, `profile` | Liệt kê, thêm/sửa (hỗ trợ tạo nhanh theo `preset`), bật/tắt hoặc xóa profile MQTT Broker (luôn trả `*_set`, không bao giờ lộ bí mật). |
| `kspcam_mqtt_test` | `profile_id` hoặc `profile` | Chạy kiểm thử kết nối & bắn tin đồng bộ, trả về `connect_ms`, `publish_ms`, `resolved_client_id_masked`, topic, scalar `/state` và payload thực tế (hoặc mã lỗi chính xác). |
| `kspcam_mqtt_preview` | `profile` (hoặc `profile_id`), `sample_event` | Xem trước kết quả định tuyến `routes[]`, topic và payload render mà không gửi ra mạng; cảnh báo nếu kích thước gói lớn hơn `2 KB`. |
| `kspcam_mqtt_recent` | `profile_id`, `limit` | Tra cứu danh sách `N` tin nhắn MQTT gần nhất đã gửi cùng độ trễ (`latency_ms`) và lỗi (nếu có). |
| `kspcam_mqtt_publish` | `profile_id`, `topic`, `payload`, `qos`, `retain` | Bắn một bản tin kiểm thử có kiểm soát qua profile chỉ định (giới hạn thân `64 KB`, chặn wildcard `+`/`#`, yêu cầu quyền Admin / Loopback). |

---

## 9. Tài Liệu Liên Quan

- [EVENTS-NOTIFICATIONS.md](EVENTS-NOTIFICATIONS.md) — Kiến trúc EventBus V2 (10 hãng camera), Auth-Lockout Guard và tích hợp `MQTTRelay`.
- [help/tram-mqtt-relay.md](help/tram-mqtt-relay.md) — Hướng dẫn vận hành nhanh Trạm MQTT Đa Broker trên giao diện Web UI.
- [help/mcp-server.md](help/mcp-server.md) — Danh mục đầy đủ công cụ MCP trong `kspcam`.
