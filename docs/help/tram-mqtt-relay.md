---
id: tram-mqtt-relay
title: "Trạm trung chuyển MQTT Đa Broker (MQTT Relay)"
section: admin
order: 33
keywords: [mqtt, mqtt relay, trạm mqtt, đa broker, broker, trung chuyển, bắn tin, inut go industrial, fuxa, scada, client_id_prefix, dc_otp, wss, tcp, frpc, store and forward, spool, chống mất tin, lwt, heartbeat, scalar state, industrial_flat, kspcam_v2, định tuyến, camera tags, cầu lệnh 2 chiều, command bridge, test mqtt, xem trước, emqx, mosquitto]
ui: "#events"
covers:
  - "/api/mqtt/profiles"
  - "/api/mqtt/config"
  - "/api/mqtt/test"
  - "/api/mqtt/preview"
  - "/api/mqtt/recent"
  - "/api/mqtt/profiles/reconnect"
  - "/api/mqtt/profiles/flush-spool"
related: [su-kien-canh-bao, cau-hinh-yaml, mcp-server, redbida, outbound-proxy]
---
## Mục đích

**Trạm MQTT (Relay)** nằm ngay trong tab [Sự kiện](#events), giúp hộp thiết bị
`kspcam` đẩy đồng thời các sự kiện & cảnh báo camera (Phát hiện người, Xe cộ,
Xâm nhập, Vượt rào, Camera Offline/Online, Lỗi ổ cứng...) lên **nhiều máy chủ
MQTT Broker cùng lúc**:

- **Local RedBida / FUXA (`127.0.0.1:12369`)**: giữ kết nối nội bộ siêu nhanh
  cho giao diện tại chỗ.
- **Trạm iNut Go Industrial (`:1993` hoặc WebSocket `/mqtt`)**: đồng bộ trực
  tiếp lên hệ thống SCADA FUXA Pro, Node-RED và kịch bản điều khiển rơ-le/còi
  qua Internet (**WSS có TLS**), cổng **TCP FRPC** hoặc **VPN**.
- **Broker ngoài (EMQX, Mosquitto, HiveMQ, Home Assistant)**: tùy biến định
  dạng topic và payload theo từng hệ thống giám sát.

Mỗi kết nối Broker (Profile) chạy trên một luồng tách biệt hoàn toàn: nếu đường
truyền Internet bị đứt, các kết nối nội bộ và kênh cấu hình RedBida vẫn chạy
mượt, còn tin nhắn mất mạng sẽ được giữ trong bộ đệm chống mất tin
(**Store-and-Forward**) để tự gửi bù khi có mạng lại.

## Cách dùng

### 1. Bật Trạm MQTT và đặt tên khu vực (Site)

1. Mở tab [Sự kiện](#events), chọn tab con **Trạm MQTT (Relay)** ở thanh chuyển
   mục phía trên (cần đăng nhập quyền **Quản trị / Admin**).
2. Ở thanh điều khiển trên cùng, gạt công tắc **MQTT Relay** sang **Bật** để
   kích hoạt trạm trung chuyển (lưu qua `/api/mqtt/config`).
3. Nhập mã khu vực vào ô **Site** (viết liền không dấu, ví dụ `xuong_a` hoặc
   `kho_bac`) — mã này được tự động chèn vào biến `{site}` trong mẫu topic công
   nghiệp.
4. Bấm **Lưu** để ghi cấu hình chung xuống máy chủ và áp dụng ngay không cần
   khởi động lại.

### 2. Thêm nhanh kết nối iNut Go Industrial hoặc Broker tùy chỉnh

Trên thanh **Thêm nhanh (Quick-Add Preset)**, chọn đúng mẫu phù hợp với hệ
thống của bạn để phần mềm tự điền sẵn các thông số an toàn:

- **iNut Go Industrial qua Internet có mã hóa (Khuyên dùng)**: bấm mẫu **iNut
  Go Industrial (WSS — Khuyên dùng)**, nhập **Broker URL** dạng
  `wss://<ten-mien-tram>/mqtt` (WebSocket chạy trên HTTPS có mã hóa TLS giúp
  giấu kín mã xác thực khi đi qua Internet), giữ nguyên **Chế độ xác thực** là
  `client_id_prefix` và dán **Tiền tố Client ID (`client_id_prefix`)** do quản
  trị trạm cấp. Hệ thống tự tạo mã thiết bị duy nhất dạng
  `<tien_to>_kspcam_<box_id>_<profile_id>` để nhiều hộp biên không bị đá phiên
  nhau.
- **iNut Go Industrial qua cổng TCP FRPC hoặc VPN**: bấm mẫu **iNut Go
  Industrial (TCP)**, nhập `tcp://<frpc-host>:<cong>` hoặc
  `tcp://<ip-vpn-hoac-lan>:1993` và giữ nguyên lược đồ `tcp://` (tuyệt đối
  **không bật TLS** lên cổng TCP thuần này). Nếu trạm cấu hình quyền giới hạn
  theo từng trạm (`/station/<ten-tram>/...`), đổi **Chế độ xác thực** sang
  `dc_otp` rồi nhập **Tên trạm (`station_name`)** và **API Secret
  (`api_secret`)**.
- **Local RedBida / FUXA nội bộ**: bấm mẫu **Local RedBida / FUXA
  (`127.0.0.1:12369`)** để điền sẵn `auth_mode: none`, `qos: 0`, định dạng
  `kspcam_v2` và tiền tố `kspcam/events`.
- **Broker chuẩn ngoài (EMQX / Mosquitto / SCADA)**: bấm **Broker tùy chỉnh**,
  nhập `ssl://<ten-mien>:8883` (hoặc `tcp://`, `wss://`), chọn chế độ xác thực
  `standard` rồi nhập **Tên đăng nhập** và **Mật khẩu**.

> **Lưu ý:** Cổng TCP `:1993` (và cổng TCP chuyển tiếp qua FRPC) của iNut Go
> Industrial chạy **TCP thuần không có TLS**. Tuyệt đối không đổi sang `ssl://`
> trên cổng TCP đó để tránh bị bộ lọc chống quét của máy chủ khóa IP tạm thời
> `30 giây`. Khi cần mã hóa trên Internet công cộng, hãy dùng địa chỉ
> `wss://<ten-mien-tram>/mqtt`.

### 3. Cấu hình Topic, Payload FUXA `/state` (1/0), Ảnh chụp & Kiểm thử 1-chạm

Trong cửa sổ chỉnh sửa Profile, thực hiện lần lượt các bước sau:

1. Ở mục **Topic, Payload & Ảnh chụp**, chọn **Khuôn Payload (`Payload
   Preset`)**: chọn **`industrial_flat`** (gói JSON phẳng dưới `350` byte có
   sẵn `value` bằng `1`/`0` và `alarm` bằng `true`/`false`, tối ưu cho iNut Go
   Industrial / FUXA / Node-RED), **`kspcam_v2`** (gói EventBus V2 chuẩn đầy
   đủ) hoặc **`custom_template`** (mẫu Go template tùy biến).
2. Bật tùy chọn **Bắn thêm sub-topic /state (1/0 cho FUXA SCADA)**
   (`emit_scalar_state`) để mỗi khi có cảnh báo, hệ thống phát thêm 1 tin
   **retained** chỉ chứa số `1` (bắt đầu) hoặc `0` (kết thúc) lên
   `<topic>/state`. Trên FUXA Pro, bạn gắn thẳng tag số (`type: number`) vào
   topic này để đổi màu cảnh báo hoặc kích hoạt kịch bản còi/rơ-le mà không cần
   viết mã tách JSON.
3. Ở mục **Chính sách ảnh chụp (`Snapshot Policy`)**, giữ mặc định
   **`url_only`** (chỉ gửi đường dẫn ảnh, gói tin dưới `600` byte, an toàn cho
   mạng WAN/FRPC; chỉ dùng `thumbnail_b64` hoặc `separate_topic` trên mạng LAN
   tốc độ cao). Bật thêm **LWT / Trạng thái online** (`lwt_enabled`), **Nhịp
   tim (Heartbeat)** (mặc định `60` giây) và **Phát danh sách camera
   (`publish_inventory`)** nếu muốn trung tâm tự theo dõi trạng thái hộp biên
   và danh sách camera (tuyệt đối không gửi mật khẩu).
4. Bấm **Xem trước** (gọi `/api/mqtt/preview`) để kiểm tra ngay topic thực tế,
   sub-topic `/state`, nội dung JSON và dung lượng gói tin trước khi lưu (cảnh
   báo màu vàng sẽ hiện nếu gói tin vượt `2 KB` qua WAN).
5. Bấm **Test cấu hình này** (gọi `/api/mqtt/test`) để chạy kiểm thử kết nối và
   bắn thử 1 bản tin thật. Màn hình sẽ hiển thị thời gian kết nối
   (`connect_ms`), thời gian gửi (`publish_ms`), mã Client ID đã che bí mật và
   topic vừa bắn — hoặc báo chính xác lỗi nếu sai thông số.
6. Bấm **Lưu Profile** (gọi `/api/mqtt/profiles`). Chỉ riêng Profile vừa sửa
   được nạp lại, các Broker khác vẫn giữ nguyên kết nối đang hoạt động.

### 4. Lọc & Định tuyến thông minh (`routes[]`) theo Sự kiện và Nhãn Camera

Nếu hộp biên đẩy dữ liệu ra mạng WAN/4G hoặc phục vụ nhiều phòng ban, hãy mở
mục **Luật định tuyến (`routes`)** trong Profile:

1. Bấm thêm luật định tuyến mới và đặt tên gợi nhớ (ví dụ `Cảnh báo AI ra WAN`).
2. Tick chọn chỉ những **Loại sự kiện** cần gửi (khuyên chọn `human`, `vehicle`,
   `intrusion`, `line_cross`, `camera_offline`, `camera_online`, `disk_error`
   và **bỏ chọn `motion`** để tránh nhiễu băng thông).
3. Tùy chọn lọc thêm theo **Trạng thái** (`start`, `end`, `pulse`), **Hãng**,
   **Mã camera (`Device IDs`)** (hỗ trợ `*`), **Kênh** hoặc **Nhãn camera
   (`Tags`)** gắn sẵn trong kho camera.
4. Đặt **Chống lặp — Cooldown (giây)** (ví dụ `3`–`5` giây) và **Giới hạn tối
   đa tin/phút** (`max_per_min`). Các sự kiện kết thúc (`end`) và
   `camera_offline`/`camera_online` luôn được thông qua để đèn báo trên SCADA
   không bị kẹt trạng thái.

### 5. Bộ đệm chống mất tin (Store-and-Forward) & Theo dõi tin đã gửi

1. Mở mục **Bộ đệm chống mất tin (Store-and-Forward)** trong Profile để chỉnh
   **Hàng đợi RAM (`ram_queue_size`)** (mặc định `128` tin; ưu tiên giữ cảnh
   báo AI và bỏ bớt `motion` khi đầy), bật **Disk Spool (`spool_enabled`)**
   (mặc định tối đa `2048 KB`, hạn giữ `900` giây — chỉ ghi gộp lô khi mất mạng
   quá `5` giây và RAM đầy trên `50%`, hoàn toàn không ghi đĩa lúc đang kết nối
   để chống mòn thẻ nhớ/eMMC) và đặt **Tốc độ xả (`drain_rate_per_sec`)** (mặc
   định `10` tin/giây, luôn ưu tiên tin mới phát sinh đi trước).
2. Trên thẻ trạng thái của từng Broker, theo dõi độ trễ **RTT (ms)** và số tin
   **Đã gửi / Đang chờ (RAM + Disk) / Bị bỏ**, đồng thời dùng nhanh các nút
   **Test & Bắn tin thử**, **Kết nối lại** (`/api/mqtt/profiles/reconnect`),
   **Xả Spool** (`/api/mqtt/profiles/flush-spool`), **Bật/Tắt**, **Sửa** hoặc
   **Xóa** (`DELETE /api/mqtt/profiles`).
3. Mở khung **Live MQTT Inspector** ở cuối trang (gọi `/api/mqtt/recent`), chọn
   Profile rồi bấm làm mới để xem ngay **30 tin nhắn gần nhất** (thời gian,
   topic, dung lượng byte, QoS, độ trễ `ms`, trạng thái thành công/lỗi và nội
   dung payload).

### 6. Cầu lệnh 2 chiều — Điều khiển ngược qua MQTT (Tùy chọn nâng cao)

Tính năng này **tắt mặc định** để bảo đảm an toàn. Chỉ bật khi hệ thống SCADA
hoặc trung tâm thực sự cần ra lệnh từ xa xuống camera:

1. Mở mục **Cầu lệnh 2 chiều (Nâng cao)** trong Profile và bật công tắc kích
   hoạt.
2. Đặt **Tiền tố topic lệnh** (mặc định `{prefix}/{site}/{box_id}/cmd`). Hệ
   thống lắng nghe trên `<cmd_prefix>/+` (tự động bỏ qua mọi gói có cờ
   `Retained` để tránh kích hoạt lại còi/PTZ cũ) và trả kết quả về
   `<cmd_prefix>/ack`.
3. Tick chọn đúng những hành động cho phép trong `allowed_actions` (xem bảng
   bên dưới).
4. Nhập **HMAC Secret** (khuyến nghị mạnh khi dùng qua Internet) để chỉ chấp
   nhận các gói lệnh có chữ ký `HMAC-SHA256` hợp lệ, và đặt **Hạn lệnh tối đa
   (`Max Age`)** (mặc định `60` giây) để chặn phát lại lệnh cũ.

| Lệnh được phép | Tác dụng |
|---|---|
| `status` | Trả về ngay trạng thái hộp biên và danh sách bộ thu camera |
| `poll_now` | Đồng bộ lại kho camera và quét sự kiện tức thì |
| `snapshot` | Chụp ảnh tức thời của camera và gửi về nhánh ACK |
| `deterrence_trigger` | Bật hoặc tắt đèn trắng / loa hú răn đe trên camera hỗ trợ |
| `defense_arm` | Bật hoặc tắt chế độ phòng vệ chủ động / AI |
| `ptz_preset` | Gọi điểm nhớ PTZ theo số preset |

> **Lưu ý:** Toàn bộ các chuỗi bí mật (**Mật khẩu Broker**, **Tiền tố Client
> ID**, **API Secret**, **HMAC Secret**) đều được mã hóa **AES-256-GCM** khi
> lưu xuống `config.yaml` và không bao giờ hiển thị lại dạng rõ. Khi sửa các
> mục khác của Profile, chỉ cần **để trống ô bí mật** để giữ nguyên giá trị đã
> lưu.

## Lưu ý

- **Tương thích hoàn toàn với RedBida**: kênh cấu hình RedBida tại
  `127.0.0.1:12369` chạy tách biệt hoàn toàn với Trạm MQTT Relay (xem
  [Quản lý Cấu hình RedBida](#help/redbida)).
- **Tự động chuyển đổi cấu hình cũ**: nếu trước đây bạn dùng mục MQTT cũ trong
  EventBus và chưa tạo Profile nào ở Trạm MQTT Relay, hệ thống tự giữ nguyên
  luồng bắn tin cũ mà không cần cấu hình lại. Khi bạn bật ít nhất 1 Profile
  trong Trạm MQTT Relay, hệ thống tự chuyển sang Trạm mới để tránh bắn trùng
  tin.
- **Định mức băng thông khuyến nghị**: giữ `keepalive_sec` ở mức `20–25` giây
  và `write_timeout_sec` ở mức `5` giây để ổn định qua NAT/FRPC; với hệ thống
  từ `10–100` hộp biên, hãy dùng `routes` lọc bỏ `motion` và giữ `url_only`.
- Trạng thái tóm tắt `MQTT Relay: X/Y ON` cũng hiển thị ngay trên thẻ EventBus
  trong trang **Hệ thống** để kiểm tra nhanh.

## Sự cố thường gặp

- **Test báo lỗi từ chối xác thực (`CONNACK 0x05` / `Not Authorized`) khi nối
  iNut Go Industrial** → kiểm tra **Chế độ xác thực** đã chọn đúng
  `client_id_prefix` (không phải `standard`) và dán chính xác chuỗi tiền tố do
  quản trị trạm cấp; nếu thử sai quá `10` lần trong `60` giây, chờ `30` giây
  hết khóa cooldown rồi bấm **Test** lại.
- **Bị ngắt kết nối ngay hoặc khóa IP tạm thời khi nối cổng TCP FRPC** → kiểm
  tra **Broker URL** đang bắt đầu bằng `tcp://` (tuyệt đối không dùng `ssl://`
  vào cổng TCP không có TLS). Nếu cần mã hóa TLS qua Internet, đổi sang địa chỉ
  `wss://<ten-mien-tram>/mqtt`.
- **Nhiều hộp biên liên tục kết nối rồi rớt luân phiên** → hai hộp đang dùng
  chung cùng một `box_id` và `profile_id` gây đụng `ClientID`. Vào tab
  **Telegram & Webhook & Lõi** đặt **Box ID** riêng biệt cho từng thiết bị.
- **FUXA Pro nhận được JSON nhưng tag số không đổi `1`/`0`** → mở Profile, bật
  tùy chọn **Bắn thêm sub-topic /state (1/0 cho FUXA SCADA)**, lưu lại rồi trỏ
  tag FUXA sang `<topic>/state`.
- **Trạng thái Broker báo Đã kết nối nhưng không thấy tin mới trong Live MQTT
  Inspector** → kiểm tra công tắc **EventBus** đã bật chưa, camera đã lên
  **Trực tuyến** ở tab **Sự kiện trực tiếp** chưa, và dùng nút **Xem trước** để
  kiểm tra xem luật định tuyến `routes` có đang lọc bỏ loại sự kiện đó không.
- **Gửi lệnh 2 chiều qua MQTT nhưng camera không phản hồi** → kiểm tra đã bật
  **Cầu lệnh 2 chiều**, hành động nằm trong `allowed_actions`, gói lệnh **không
  đặt cờ Retain**, đồng hồ NTP hai đầu không lệch quá `Max Age` (`60` giây), và
  chữ ký `HMAC-SHA256` khớp nếu đã cấu hình **HMAC Secret**.
