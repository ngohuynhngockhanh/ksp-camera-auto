---
id: su-kien-canh-bao
title: "Sự kiện & Cảnh báo thời gian thực (10 hãng, Telegram, Webhook)"
section: admin
order: 32
keywords: [sự kiện, cảnh báo, events, eventbus, telegram, telegram bot, webhook, hmac, mqtt, mqtt relay, trạm mqtt, hub, sse, thời gian thực, thông báo, ảnh chụp sự kiện, snapshot, đăng ký webhook, provision, ingest, ai edge, camera offline, auth_error, sai mật khẩu, khóa tài khoản, phát hiện người, phát hiện xe, vượt rào, xâm nhập, seetong, dahua, hikvision, ezviz, tiandy, xiongmai, tvt, uniview, raysharp, tp-link, onvif, cooldown]
ui: "#events"
covers:
  - "#events"
  - "/api/events/status"
  - "/api/events/config"
  - "/api/events/list"
  - "/api/events/stream"
  - "/api/events/poll"
  - "/api/events/ingest"
  - "/api/events/snapshot"
  - "/api/events/provision"
  - "/api/events/test-sink"
  - "/api/events/webhook/raysharp"
  - "/api/events/webhook/hikvision"
  - "/api/events/webhook/uniview"
  - "/api/events/webhook/onvif"
related: [tram-mqtt-relay, am-thanh-chuyen-dong, raysharp-ai-events, mcp-server, cau-hinh-yaml, giao-dien]
---
## Mục đích

Trang [Sự kiện](#events) (**EventBus V2**) là trung tâm theo dõi và chuyển tiếp
**cảnh báo thời gian thực cho đủ 10 hãng camera và đầu ghi NVR**: **Dahua /
KBVision / Imou**, **Hikvision / EZVIZ**, **Tiandy**, **Seetong / Topsee**,
**Xiongmai / XMEye**, **Raysharp / Advantech**, **TVT / Secuvision**,
**Uniview / Uniarch**, **TP-Link VIGI / Tapo** và **ONVIF Đa Hãng**.

Hệ thống ưu tiên **kết nối chủ động chiều ra** từ `kspcam` tới camera (không cần
mở cổng tường lửa ngược hay chỉnh từng camera), tự động dự phòng qua **ONVIF
PullPoint** khi cần, hỗ trợ thêm **Webhook chiều vào có mã ký bảo mật** và cổng
nạp sự kiện AI biên (`/api/events/ingest`), sau đó chuẩn hóa về **20 loại sự
kiện thống nhất** (Người, Xe cộ, Xâm nhập, Vượt rào, Chuyển động, Khuôn mặt,
Biển số, Mất hình, Camera Offline/Online, Lỗi lưu trữ...) để hiển thị trực tiếp
và đẩy ra **Telegram Bot**, **Outbound HMAC Webhook**, **MQTT Broker** và
**Trung tâm (Hub Push)**.

## Cách dùng

### Theo dõi luồng sự kiện và trạng thái bộ thu camera

1. Mở tab [Sự kiện](#events) từ thanh điều hướng bên trái (hoặc bấm liên kết từ
   thẻ EventBus trong trang **Hệ thống**). Giao diện được chia gọn thành **3 tab
   con**:
   - **Sự kiện trực tiếp**: xem các chỉ số tổng quan, sức khỏe bộ thu từng
     camera và dòng cảnh báo SSE thời gian thực.
   - **Trạm MQTT (Relay)**: quản lý đồng thời nhiều MQTT Broker, kiểm thử 1-chạm
     và bộ đệm chống mất tin (xem hướng dẫn chi tiết tại
     [Trạm trung chuyển MQTT Đa Broker](#help/tram-mqtt-relay)).
   - **Telegram & Webhook & Lõi**: cấu hình lõi EventBus, Telegram Bot, Outbound
     HMAC Webhook và Hub Push.
2. Trong tab con **Sự kiện trực tiếp**, kiểm tra nút bật/tắt nhanh **EventBus:
   Đang BẬT / Đang TẮT** ở góc trên và 4 thẻ chỉ số tổng quan:
   - **Bộ thu Camera (Collectors)**: số camera/đầu ghi đang kết nối nhận cảnh
     báo trực tuyến trên tổng số thiết bị.
   - **Sự kiện ghi nhận / Lưu giữ**: tổng số sự kiện đã nhận và số sự kiện đang
     giữ trong bộ nhớ đệm (tối đa `200` sự kiện gần nhất).
   - **Bộ đệm ảnh chụp (LRU)**: số ảnh chụp sự kiện đang lưu sẵn trong RAM (giới
     hạn cứng `3 MB` để bảo vệ bộ nhớ hộp biên).
   - **Kênh gửi cảnh báo (Sinks)**: trạng thái bật/tắt và bộ đếm đã gửi của
     **MQTT** (bao gồm số profile đang trực tuyến `X/Y`), **Hub**, **Telegram**
     và **Webhook**.
3. Mở mục **Trạng thái kết nối Camera** để xem từng camera đang thu sự kiện theo
   chế độ nào (**Luồng trực tiếp**, **ONVIF PullPoint**, **Long-Poll**,
   **Webhook đẩy** hoặc nhãn cảnh báo **Sai mật khẩu (đã dừng)** khi cơ chế
   chống khóa tài khoản tự động ngắt thử lại), số sự kiện đã nhận và lỗi gần
   nhất (nếu có). Bấm vào tên camera để nhảy thẳng sang tab AI của camera đó.
4. Trong mục **Luồng Sự kiện Thời gian thực**, dùng các ô lọc theo **Camera**,
   **Hãng**, **Loại sự kiện** hoặc ô tìm kiếm nhanh. Khi sự kiện có ảnh chụp đi
   kèm, bấm vào **ảnh thu nhỏ** để mở ảnh kích thước lớn (hoặc tải về từ
   `/api/events/snapshot?id=...`).
5. Bấm **Quét ngay** khi muốn kích hoạt làm mới tức thì cho các thiết bị chạy
   chế độ kiểm tra định kỳ (Long-Poll).

### Cấu hình EventBus, Telegram Bot, Outbound Webhook, MQTT & Hub

1. Chuyển sang tab con **Telegram & Webhook & Lõi** trong trang
   [Sự kiện](#events) (yêu cầu tài khoản **Quản trị / Admin**). Để cấu hình đẩy
   lên nhiều MQTT Broker (iNut Go Industrial, FUXA SCADA, EMQX...), hãy chuyển
   sang tab con **Trạm MQTT (Relay)** và xem bài
   [Trạm trung chuyển MQTT Đa Broker](#help/tram-mqtt-relay).
2. Trong mục **1. Lõi EventBus & Bộ đệm ảnh**:
   - Tick **Bật EventBus (thu thập sự kiện từ toàn bộ camera)** để khởi chạy
     ngay bộ thu mà không cần khởi động lại phần mềm.
   - Tick **Tự động chụp ảnh sự kiện (lưu đệm LRU)** để hệ thống tự chụp ảnh
     hiện trường mỗi khi sự kiện phát sinh (những camera không gửi sẵn ảnh).
   - Chỉnh **Chống lặp — Cooldown (giây)** (mặc định `5` giây cho chuyển động,
     luật AI tối đa `2` giây) để tránh dội thông báo liên tục; các trạng thái
     **Kết thúc**, **Offline** và **Online lại** luôn được ghi nhận đầy đủ.
   - Chỉnh **Số ảnh lưu đệm tối đa** (mặc định `20`) và **Số sự kiện giữ trong
     bộ nhớ** (mặc định `200`).
3. Trong mục **2. MQTT Broker & Hub Push**:
   - Bật **Bật phát sự kiện lên MQTT Broker**, nhập **MQTT Host**, **MQTT
     Port**, **MQTT Topic Prefix** (mặc định `kspcam/events`) và tài khoản nếu
     broker yêu cầu.
   - Bật **Bật đẩy sự kiện về Trung tâm (Hub Push)**, nhập **Hub URL** và **Hub
     Secret** nếu đồng bộ về hệ thống quản lý tập trung.
4. Trong mục **3. Cảnh báo Telegram Bot**:
   - Tick **Bật gửi cảnh báo qua Telegram Bot**.
   - Dán **Bot Token** (lấy từ `@BotFather`) và **Chat ID (Nhóm / Cá nhân)**
     nhận tin.
   - Chỉnh **Khoảng cách gửi tối thiểu (giây)** cho mỗi camera (mặc định `10`
     giây), tick **Gửi kèm ảnh chụp sự kiện (sendPhoto)** và chọn các **Loại sự
     kiện gửi Telegram** mong muốn (bỏ trống sẽ gửi tất cả).
   - Bấm **Lưu cấu hình EventBus & Kênh cảnh báo**, sau đó bấm **Gửi thử
     Telegram** để kiểm tra ngay tin nhắn đến nhóm Telegram.
5. Trong mục **4. Outbound HMAC Webhook**:
   - Tick **Bật chuyển tiếp sự kiện tới Webhook ngoài (ký HMAC-SHA256)**.
   - Nhập **Webhook URL**, **HMAC Secret** (dùng để máy chủ nhận xác thực header
     `X-Kspcam-Signature: sha256=...`), **Timeout gửi (giây)** (mặc định `5`
     giây) và chọn **Loại sự kiện gửi Webhook**.
   - Bấm **Lưu cấu hình EventBus & Kênh cảnh báo**, rồi bấm **Gửi thử Webhook**
     để kiểm tra đầu nhận trả về HTTP `2xx`.

### Xem sự kiện trực tiếp & Đăng ký Webhook 1-chạm trên từng camera

1. Vào [Kho camera](#cameras), mở trang chi tiết của bất kỳ camera nào (hỗ trợ
   đủ **10 hãng**), rồi chuyển sang tab **Chuyển động & SMD**.
2. Cuộn xuống thẻ **Sự kiện thời gian thực (Live SSE)** để xem riêng các cảnh
   báo phát sinh từ camera đó, kèm nhãn trạng thái **Bắt đầu / Kết thúc** và nút
   xem **ảnh chụp sự kiện**.
3. Với các dòng hỗ trợ camera tự đẩy Webhook về `kspcam` (**Hikvision**,
   **Uniview**, **Raysharp** và **ONVIF** hỗ trợ `WS-BaseNotification`), bấm
   **Đăng ký Webhook đẩy về kspcam** (gọi `/api/events/provision`), nhập IP/cổng
   máy chủ `kspcam` mà camera nhìn thấy được:
   - Hệ thống tự tạo đường dẫn đích kèm mã xác thực bảo mật
     (`/api/events/webhook/<hang>?device_id=...&token=...`) và tự cấu hình vào
     camera.
   - Đường dẫn có chữ ký token hoạt động an toàn ngay cả khi camera đi qua NAT.

### Nạp sự kiện từ dịch vụ AI biên (`/api/events/ingest`)

Các dịch vụ phân tích AI chạy song song trên cùng thiết bị hoặc trong mạng tin
cậy có thể đẩy trực tiếp 1 sự kiện hoặc một lô tối đa `500` sự kiện JSON (giới
hạn thân `4 MB`) vào `POST /api/events/ingest` (xác thực bằng API Key, phiên
Admin hoặc kết nối loopback nội bộ). Sự kiện nạp vào lập tức hiển thị trên
[Sự kiện](#events) và được phát ra đủ các kênh MQTT, Hub, Telegram và Webhook.

## Lưu ý

- **Cách hoạt động theo từng hãng camera**:
  - **Dahua / KBVision / Imou**: kết nối luồng sự kiện trực tiếp qua DVRIP cổng
    `37777` (chạy tốt trên cả Imou lẫn tài khoản không phải admin; 1 kết nối đầu
    ghi NVR thu đủ cả 32 kênh).
  - **Hikvision / EZVIZ**: ưu tiên luồng ISAPI `alertStream` (có kèm ảnh gốc khi
    camera gửi), tự động dùng kênh cảnh báo cổng `8000` cho camera EZVIZ đóng
    cổng `80`, và hỗ trợ thêm đăng ký đẩy `/api/events/webhook/hikvision`.
  - **Tiandy**: thu luồng cảnh báo trực tiếp qua cổng `3001`, tự động dự phòng
    sang **ONVIF PullPoint** trên đầu ghi đời cũ.
  - **Seetong / Topsee**: chia sẻ **chung 1 phiên TCP `8091`** giữa luồng nhận
    cảnh báo và thao tác cấu hình/PTZ nên không bao giờ làm đứt phiên cấu hình,
    đồng thời phân biệt chính xác trạng thái bắt đầu (`1`) và kết thúc (`0`).
  - **Xiongmai / XMEye**: dùng phiên Sofia cổng `34567` riêng biệt (đa phiên an
    toàn; 1 phiên trên đầu ghi NVR thu đủ 32 kênh).
  - **TVT / Secuvision**: tài khoản Web Admin nhận qua WebSocket nội bộ; tài
    khoản chỉ có quyền ONVIF/RTSP tự chuyển sang **ONVIF PullPoint** mà không
    báo lỗi.
  - **Raysharp / Advantech**: duy trì phiên Long-Poll liên tục (không đăng nhập
    lại mỗi chu kỳ) và hỗ trợ Webhook `/api/events/webhook/raysharp`.
  - **Uniview / Uniarch**: hỗ trợ đồng thời **ONVIF PullPoint** (an toàn sau
    NAT) và đăng ký đẩy LAPI về `/api/events/webhook/uniview`.
  - **TP-Link VIGI / Tapo**: thu qua **ONVIF PullPoint** (tự thử cổng `2020` cho
    Tapo — nhớ bật **Camera Account** trong ứng dụng Tapo).
  - **ONVIF Đa Hãng**: tự nhận **ONVIF PullPoint**, tự gia hạn và hủy đăng ký
    sạch khi tắt; nếu thiết bị không tương thích `PullMessages`, bạn có thể dùng
    nút **Đăng ký Webhook đẩy về kspcam** về `/api/events/webhook/onvif`.
- **Bảo vệ chống khóa tài khoản camera (Auth-Lockout Guard)**: khi một camera
  trả lỗi sai mật khẩu hoặc báo tài khoản đang bị khóa, EventBus V2 lập tức
  **dừng hẳn bộ thu của riêng camera đó với `0` lần thử lại** (chuyển sang nhãn
  **Sai mật khẩu (đã dừng)** / `auth_error` và không thử chéo sang ONVIF) nhằm
  tránh làm camera bị khóa tài khoản `30` phút. Ngay khi bạn cập nhật lại đúng
  mật khẩu hoặc địa chỉ trong [Kho camera](#cameras), bộ thu tự động hoạt động
  lại.
- **An toàn bộ nhớ & bí mật**:
  - Toàn bộ **Bot Token Telegram**, **HMAC Secret**, **Hub Secret** và **MQTT
    Password** đều được **mã hóa AES-256-GCM** khi lưu xuống `config.yaml` và
    không bao giờ hiển thị ngược lại dạng rõ trên giao diện. Khi chỉnh các mục
    khác, chỉ cần **bỏ trống ô mật khẩu/token** để giữ nguyên giá trị đã lưu.
  - Mọi kênh đẩy (MQTT Relay, Hub, Telegram, Webhook) chạy bất đồng bộ có giới
    hạn hàng đợi — nếu mất mạng Internet, bộ thu camera vẫn chạy mượt và không
    tăng RAM. Nút kiểm thử `/api/events/test-sink` hỗ trợ cả `telegram`,
    `webhook` và `mqtt`.
  - Telegram tự động bỏ qua cạnh **Kết thúc (`end`)** để tránh gửi 2 tin nhắn
    cho cùng một lần báo động.

## Sự cố thường gặp

- **Bộ thu camera hiện nhãn Sai mật khẩu (đã dừng) (`auth_error`)** → camera vừa
  bị đổi mật khẩu hoặc tài khoản đang bị khóa, nên hệ thống chủ động dừng thử
  lại để bảo vệ tài khoản. Vào [Kho camera](#cameras), mở camera đó và cập nhật
  lại đúng tên đăng nhập/mật khẩu (chỉ đổi tên hiển thị hoặc nhãn `Tags` sẽ
  không kích hoạt thử lại). Sau khi lưu mật khẩu mới, bộ thu tự động kết nối lại
  ngay.
- **Đã bật EventBus nhưng không thấy sự kiện xuất hiện** → mở mục **Trạng thái
  kết nối Camera** xem bộ thu đã báo **Trực tuyến** chưa; kiểm tra trên camera
  đã bật ít nhất một quy tắc (Phát hiện chuyển động, SMD, Vượt rào hoặc Xâm nhập
  vùng) trong tab **Chuyển động & SMD** (xem
  [Âm thanh, Răn đe chủ động, Chuyển động & SMD](#help/am-thanh-chuyen-dong)).
- **Bấm Gửi thử Telegram báo lỗi** → kiểm tra **Bot Token** đúng định dạng từ
  `@BotFather`, **Chat ID** của nhóm (nhóm Telegram thường bắt đầu bằng `-100`),
  đảm bảo Bot đã được thêm vào nhóm và hộp thiết bị có kết nối ra Internet tới
  `api.telegram.org`.
- **Ảnh chụp sự kiện báo không còn trong bộ đệm** → bộ nhớ đệm LRU chỉ giữ tối
  đa `20` ảnh gần nhất (tổng tối đa `3 MB`) để bảo vệ RAM 1 GB; với sự kiện cũ
  hơn, ảnh đã được tự động giải phóng. Hãy bật **Gửi kèm ảnh chụp sự kiện** trên
  Telegram nếu muốn lưu giữ lâu dài.
- **Camera TP-Link Tapo báo chưa kết nối ở Trạng thái bộ thu** → mở ứng dụng
  Tapo trên điện thoại, vào mục cài đặt nâng cao của camera để bật **Camera
  Account** (tài khoản ONVIF cổng `2020`) và cập nhật đúng tài khoản đó trong
  [Kho camera](#cameras).
- **Đăng ký Webhook 1-chạm báo camera không gửi được sự kiện về** → đảm bảo địa
  chỉ **Callback Host / Port** bạn nhập là IP LAN hoặc địa chỉ mà chính chiếc
  camera đó có thể kết nối tới máy chủ `kspcam`, và tường lửa không chặn cổng
  dịch vụ.
- **Webhook ngoài báo sai chữ ký `X-Kspcam-Signature`** → kiểm tra máy chủ nhận
  tính **HMAC-SHA256** trên đúng toàn bộ nội dung body JSON thô bằng đúng chuỗi
  **HMAC Secret**, và so sánh kèm tiền tố `sha256=`.
