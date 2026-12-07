---
id: am-thanh-chuyen-dong
title: "Âm thanh, Răn đe chủ động, Chuyển động & SMD 4.0"
section: cameras
order: 45
keywords: [âm thanh, audio, mic, micro, loa, âm lượng, lọc ồn, lọc nhiễu, AAC, G.711, G.711 PCMU, 8000 Hz, acodec, đàm thoại, tiếng bíp, còi hú, tắt tiếng bíp, im lặng, ezviz, dahua, kbvision, imou, tvt, secuvision, nvms, WhiteLight, AudioAlarmOut, ObjectFilter, tripwire, vượt rào, perimeter, xâm nhập vùng, vùng cấm, vẽ vùng, đa giác 4 đỉnh, xe máy, motor, xiongmai, xmeye, icsee, 34567, fVideo.Volume, HumanDetection, Analyze, CarShape, lưới 16x12, seetong, topsee, 8091, TR38Y22, TR38Y51, HumanFormDetection, VehicleDetection, LightAudioAlarm, IotDefense, IotDriveAway, TrackEnable, tiandy, raysharp, advantech, uniview, uniarch, umd, tri-guard, tp-link, vigi, tapo, onvif, răn đe chủ động, deterrence, đèn chớp, loa hú, phát hiện âm thanh bất thường, phát hiện chuyển động, motion, lưới 22x18, lưới 18x22, lưới 4x3, ảnh nền, chụp lại ảnh nền, tỉ lệ khung hình, vùng chuyển động, SMD, SMD 4.0, phát hiện người, phát hiện xe, thú cưng, độ nhạy, cảnh báo ngoại lệ, ổ đầy, lỗi thẻ, trùng IP, sự kiện trực tiếp]
ui: "#cameras"
covers: ["/api/audio", "/api/motion", "/api/exceptions", "/api/smd", "/api/deterrence"]
related: [su-kien-canh-bao, raysharp-ai-events, hinh-anh-mau-sac, bao-tri-thiet-bi, ten-kenh-osd, kho-camera, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Quản lý toàn bộ cài đặt **Âm thanh** (luồng chính/phụ, mic, lọc nhiễu âm thanh,
ngõ vào Mic/Line-In, loa, phát hiện âm thanh bất thường, chế độ **Tiếng bíp /
Còi hú / Im lặng** của EZVIZ), **Răn đe chủ động (Active Deterrence — Đèn chớp
& Loa hú)**, **Phát hiện chuyển động (lưới `22×18`, `16×12` hoặc `4×3`)**, **SMD
/ Phát hiện thông minh (Người / Xe / Xe máy / Thú cưng, Vượt rào & Xâm nhập
vùng)** và **5 Cảnh báo ngoại lệ** trực tiếp trên camera và đầu ghi **Hikvision
/ EZVIZ** (cổng `8000`/`8443`), **Dahua / KBVision / Imou** (cổng DVRIP
`37777`/`8888`, không cần mở HTTP cổng `80`), **TVT / Secuvision** (cổng `80`),
**Xiongmai / XMEye** (cổng `34567`/`80`), **Seetong / Topsee** (TCP `8091`),
**Tiandy** (`80`/`8081`), **Raysharp / Advantech** (`80`), **Uniview / Uniarch**
(`80`), **TP-Link VIGI / Tapo** (`443`/`2020`) và **ONVIF Đa Hãng** (`80`).

## Cách dùng

### Chỉnh âm thanh, lọc nhiễu và răn đe chủ động

1. Mở trang chi tiết camera từ tab [Kho camera](#cameras), chọn tab **Âm thanh**.
2. Trong mục **Âm thanh luồng video**, bật/tắt âm thanh cho **Luồng chính** và
   **Luồng phụ**, chọn chuẩn nén **AAC** (khuyến nghị để phát tốt trên trình
   duyệt và file MP4), **G.711U** hoặc **G.711A**.
3. Trong mục **Micro & Lọc ồn**, chọn nguồn vào (**Mic tích hợp** hoặc **Line-In**),
   kéo thanh **Âm lượng Mic (0–100)** và bật **Lọc nhiễu âm thanh** để giảm
   tiếng quạt/điều hòa.
4. Trong mục **Loa & Đàm thoại**, chỉnh **Âm lượng Loa (0–100)** và chọn
   **Codec đàm thoại 2 chiều** (**AAC / G.711U / G.711A** khi model hỗ trợ).
5. Tùy theo hãng camera đang kết nối, các mục mở rộng tương ứng sẽ tự hiển thị:
   - **Với Hikvision / EZVIZ** — mục **Âm thanh cảnh báo EZVIZ** cho chọn nhanh
     1 trong 3 chế độ: **Tiếng bíp** (phát tiếng bíp nhẹ), **Còi hú** (còi báo
     động lớn) hoặc **Im lặng** (tắt hẳn tiếng bíp/còi từ loa camera).
   - **Với Dahua / KBVision / Imou** — mục **Phát hiện âm thanh bất thường**
     cho bật/tắt cảnh báo âm thanh đột biến và kéo **Độ nhạy âm thanh (0–100)**.
   - **Với TVT / Secuvision (cổng `80`)** — tài khoản Web Admin chỉnh đầy đủ
     chuẩn nén (`G.711A` / `G.711U` / `AAC`), ngõ vào (`MIC` / `LIN`), âm lượng
     Mic / Line-In / Loa ngoài, lọc nhiễu và loa phóng thanh; tài khoản chỉ có
     quyền ONVIF/RTSP vẫn đổi được chuẩn nén và bitrate âm thanh qua ONVIF
     Media2.
   - **Với Xiongmai / XMEye (cổng `34567` / `80`)** — đọc/ghi âm lượng kênh
     trái/phải (`fVideo.Volume`), định dạng ngõ vào và chuẩn nén âm thanh luồng
     (`G.711A` / `G.711U` / `AAC`).
   - **Với Seetong / Topsee (TCP `8091`)** — thiết bị chỉ hỗ trợ chuẩn âm thanh
     **`G.711` (PCMU `8000 Hz`, mono, `64 kbps`)**, không có AAC; bạn có thể
     bật/tắt âm thanh luồng và kéo thanh **Âm lượng Mic (0–100)** / **Âm lượng
     Loa (0–100)**. Các thẻ riêng của Dahua/EZVIZ (lọc ồn, phát hiện âm thanh
     bất thường) tự động ẩn gọn gàng, trong khi thẻ **Răn đe chủ động** được mở
     đầy đủ (Đèn trắng, công tắc tổng Đèn + Loa và chế độ Xua đuổi).
   - **Với Tiandy (`80`/`8081`), Raysharp (`80`), Uniview (`80`), TP-Link
     (`443`/`2020`) & ONVIF Đa Hãng (`80`)** — chỉnh chuẩn nén (`G.711U` /
     `G.711A` / `AAC`), âm lượng Mic/Loa và lọc nhiễu theo phần cứng hỗ trợ
     (ONVIF Đa Hãng chỉnh chuẩn nén/bitrate qua Media2/Media1).
6. Bấm **Lưu cấu hình âm thanh**.
7. **Răn đe chủ động (Active Deterrence — Dahua / Imou, TVT, IPC Xiongmai,
   Seetong / Topsee, Raysharp, Uniview Tri-Guard & TP-Link VIGI / Tapo có
   đèn/loa)**:
   - Cuộn xuống thẻ **Răn đe chủ động** ngay trong tab **Âm thanh** (hoặc trong
     tab **Chuyển động & SMD** với Seetong; chỉ hiển thị trên các thiết bị có
     phần cứng đèn/loa).
   - Bấm bật/tắt **Đèn chớp cảnh báo (White Light)** hoặc **Loa hú báo động
     (Speaker / Siren)** để kích hoạt hoặc dừng ngay tại chỗ:
     - Trên **Seetong / Topsee (`TR38Y22` & `TR38Y51`)**: điều khiển trực tiếp
       **Đèn trắng / Đèn trợ sáng (`LightConfig`)**, công tắc tổng **Đèn + Loa
       răn đe (`LightAudioAlarm`)**, chế độ **Xua đuổi tức thì
       (`IotDriveAway`)** và công tắc **Phòng vệ tổng (`IotDefense`)**.
     - Trên **TVT / Secuvision** (tài khoản Web Admin): điều khiển trực tiếp
       ngõ ra cảnh báo **Đèn ánh sáng trắng (`WhiteLight`)** và **Âm thanh báo
       động (`AudioAlarmOut`)**.
     - Trên **Camera IP hai đèn Xiongmai / XMEye**: điều khiển **Đèn trắng
       (`Camera.WhiteLight`)** và cảnh báo giọng nói (**Loa / Voice**); trên đầu
       ghi NVR thuần không hỗ trợ, thẻ này tự ẩn an toàn.
     - Trên **Raysharp**, **Uniview Tri-Guard** và **TP-Link VIGI / Tapo**: điều
       khiển đèn chớp (kể cả đèn đỏ-xanh trên Raysharp) và còi hú trên các model
       có loa/đèn; thiết bị không có phần cứng răn đe sẽ tự ẩn hoặc hiện thông
       báo **"Thiết bị không hỗ trợ"**.

### Thiết lập phát hiện chuyển động, SMD và cảnh báo ngoại lệ

1. Chuyển sang tab **Chuyển động & SMD** (hoặc **Chuyển động & Cảnh báo** trên
   Hikvision/EZVIZ) trên trang chi tiết camera hoặc đầu ghi.
2. Trong khung **Phát hiện chuyển động**:
   - Bật công tắc **Kích hoạt phát hiện chuyển động** và kéo **Độ nhạy**
     (`0–5` trên Hikvision/EZVIZ, `1–6` trên Xiongmai/XMEye, độ nhạy và ngưỡng
     tương ứng trên Dahua/Imou và TVT).
   - Bấm **Toàn màn hình** để quét cả khung hình, hoặc nhấn/kéo trực tiếp trên
     **Lưới 22×18** (`396` ô) để chọn riêng vùng cần theo dõi (có nút **Chọn
     hết** / **Xóa hết**). Khung vẽ tự động chụp **ảnh nền trực tiếp** từ
     camera và tự khớp đúng **tỉ lệ khung hình thực tế** của ảnh (ví dụ
     `16:9`, `4:3`, `5:4`...) phủ khít toàn bộ các ô lưới để bạn căn vùng
     chuyển động chính xác theo góc nhìn thật. Bạn có thể bấm **Chụp lại ảnh
     nền** để cập nhật khung hình mới nhất hoặc bấm **Ảnh nền** để ẩn/hiện ảnh
     nền khi muốn kiểm tra lưới thuần (nếu camera chưa trả về ảnh chụp, lưới
     vẫn vẽ và lưu bình thường). Trên **Xiongmai / XMEye**, công cụ tự động
     phát hiện lưới gốc của thiết bị (**`16×12`** trên đầu ghi NVR hoặc
     **`22×18`** trên camera IP độc lập) và quy đổi mượt hai chiều với lưới
     `22×18` trên màn hình.
   - Bật **Lịch 24/7** và chọn các liên kết mong muốn: **Ghi thẻ nhớ / ổ cứng**,
     **Đẩy về trung tâm/App**, **Còi/Tiếng bíp**, **Cảnh báo màn hình**, **Email**.
   - Bấm **Lưu phát hiện chuyển động**.
3. **Phát hiện thông minh SMD / AI (Dahua / Imou, TVT, Xiongmai, Seetong /
   Topsee, Raysharp, Uniview UMD & TP-Link)**:
   - Cuộn tới thẻ **Smart Motion Detection (SMD)** (tự ẩn trên các thiết bị
     không hỗ trợ).
   - Bật công tắc **Kích hoạt SMD**, chọn **Độ nhạy** (**Thấp / Trung bình /
     Cao** — `Low` / `Middle` / `High`), tick lọc đối tượng phù hợp theo hãng:
     - **Dahua / KBVision / Imou (SMD 4.0)**: lọc **Người (Human)**, **Phương
       tiện (Vehicle)** và **Thú cưng (Animal)** nếu firmware hỗ trợ.
     - **Seetong / Topsee (`TCP 8091`)**: hiển thị mục **AI Thông minh Seetong
       (Người / Xe)** — hỗ trợ phát hiện **Người (`HumanFormDetection`)** trên
       cả hai thế hệ `TR38Y22` và `TR38Y51`, và phát hiện **Phương tiện
       (`VehicleDetection`)** trên thế hệ `TR38Y22` (tùy chọn Xe tự động khóa
       kèm giải thích trên `TR38Y51`).
     - **TVT / Secuvision** (tài khoản Web Admin): hỗ trợ bộ lọc đối tượng
       chuyển động **`ObjectFilter`** (trên firmware `1.4.10+`: **Người / Ô tô /
       Xe máy** — Person / Car / Motor) cùng các quy tắc AI **Vượt rào
       (`Tripwire`)** và **Xâm nhập vùng (`Perimeter`)**.
     - **Xiongmai / XMEye**: tự động thích ứng theo dòng thiết bị — trên
       **Camera IP độc lập** chỉnh bảng phát hiện người (**`HumanDetection`**),
       còn trên **Đầu ghi NVR** tự động phối hợp phân tích khu vực
       (**`Analyze`**) và nhận diện xe (**`CarShape`**).
     - **Raysharp / Advantech**: hỗ trợ SMD lọc **Người / Phương tiện** (kèm
       cấu hình AI nâng cao tại [Cấu hình Luật AI Cục bộ](#help/raysharp-ai-events)).
     - **Uniview / Uniarch (UMD)**: lọc **Người / Phương tiện** qua LAPI.
     - **TP-Link VIGI / Tapo**: lọc **Người / Phương tiện / Thú cưng** (tùy
       model) khi kết nối HTTPS `443`.
   - Bấm **Lưu SMD**.
4. **Vẽ Vùng cấm (Đa giác 4 đỉnh) & Vượt rào (Đường kẻ 2 điểm) trực tiếp trên
   ảnh chụp (Seetong / Topsee & camera hỗ trợ `AIConfig`)**:
   - Cuộn tới thẻ **Vùng cấm & Vượt rào AI**, chọn quy tắc cần cấu hình: **Xâm
     nhập vùng cấm - Người**, **Vượt rào - Người** (cả hai thế hệ `TR38Y22` &
     `TR38Y51`), cùng **Vùng cấm - Xe** và **Vượt rào - Xe** (trên `TR38Y22`).
   - Kéo trực tiếp 4 điểm góc của vùng cấm hoặc 2 điểm đầu của vạch vượt rào
     ngay trên **khung ảnh chụp thực tế** từ camera (hỗ trợ cả chuột lẫn cảm ứng
     trên điện thoại, có nút cập nhật ảnh nền và đặt lại nhanh).
   - Bật công tắc kích hoạt, kéo **Độ nhạy (1–100)**, tùy chọn **Vẽ đường/vùng
     lên hình**, **Hiển thị bộ đếm AI**, **Tự động bám mục tiêu** (hiển thị khi
     thiết bị `TR38Y51` hỗ trợ), và bật liên kết **Đèn (`1–60` giây)**, **Loa hú
     (`1–10` lần)** hoặc **Email**, rồi bấm **Lưu**.
5. **Xem Sự kiện thời gian thực (Live SSE) & Đăng ký Webhook (Đủ 10 hãng)**:
   - Cuộn xuống thẻ **Sự kiện thời gian thực** ngay trong tab **Chuyển động &
     SMD** để theo dõi các cảnh báo vừa nổ của riêng camera này kèm ảnh chụp thu
     nhỏ (hoặc mở trang [Sự kiện](#events) để xem toàn bộ hệ thống và thiết lập
     Telegram/Webhook — xem [Sự kiện & Cảnh báo thời gian thực](#help/su-kien-canh-bao)).
6. Trong khung **Cảnh báo Ngoại lệ**, tick các hành động cảnh báo cho **5 sự
   kiện ngoại lệ** (**Ổ đầy**, **Lỗi ổ cứng / thẻ nhớ**, **Mất kết nối mạng**,
   **Trùng IP** và **Đăng nhập sai** — trên **TVT** ánh xạ đầy đủ các sự kiện
   bất thường `Abnormal Triggers` bao gồm cả thiếu ổ/lỗi RAID; trên **Xiongmai**
   ánh xạ đủ 5 bảng gồm Ổ sắp đầy, Lỗi ổ cứng, Không có ổ cứng, Mất mạng và
   Trùng IP), rồi bấm **Lưu ngoại lệ**.

## Lưu ý

- Để xem trực tiếp và tải clip MP4 có tiếng ổn định trên điện thoại/trình duyệt,
  nên bật **Âm thanh luồng chính** với chuẩn nén **AAC** (trên Dahua/Hikvision/EZVIZ).
- Với **TVT / Secuvision**, **Seetong / Topsee**, **Tiandy**, **Raysharp** và
  **Uniview**, luồng âm thanh mặc định thường là **G.711 (PCMU/PCMA)** nên khi
  đồng bộ ghi hình Shinobi, nên đặt **`acodec = no`** để tránh ngốn CPU
  transcode âm thanh trên hộp ghi hình ARM.
- Trên **ONVIF Đa Hãng**, **TP-Link qua dự phòng ONVIF (`:2020`)** hoặc một số
  camera IP nhỏ **Raysharp** / **Tiandy** không mở API cho SMD, Răn đe hoặc
  Cảnh báo Ngoại lệ, giao diện tự ẩn hoặc hiện thông báo **"Thiết bị không hỗ
  trợ"** (`501`) thay vì báo lỗi.
- Trên **TVT / Secuvision** đăng nhập bằng tài khoản chỉ có quyền **ONVIF/RTSP**
  (không phải Web Admin), các mục chỉ có trên XML như **Răn đe chủ động**,
  **Phát hiện chuyển động**, **SMD / Tripwire / Perimeter** và **Cảnh báo Ngoại
  lệ** sẽ hiển thị thông báo giới hạn quyền (`403`) an toàn thay vì gây lỗi; hãy
  dùng tài khoản quản trị Web của đầu ghi nếu cần cấu hình các mục này.
- Trên **Xiongmai / XMEye**:
  - Công cụ tự động bảo toàn khung thời gian và liên kết cảnh báo gốc khi lưu
    **Phát hiện chuyển động** (kể cả khi tự quy đổi lưới `16×12` ↔ `22×18` trên
    đầu ghi NVR).
  - Nếu tài khoản đăng nhập bị giới hạn quyền trên một phần các bảng ngoại lệ,
    giao diện vẫn hiển thị các mục đọc được kèm huy hiệu **Giới hạn quyền** thay
    vì báo lỗi toàn trang.
- Trên **Seetong / Topsee**, khung **Phát hiện chuyển động** hỗ trợ lưới `4×3`
  hoặc `22×18` cùng thanh độ nhạy (giữ nguyên lịch và hành động báo động gốc của
  camera khi lưu). Đồng thời Seetong hỗ trợ đầy đủ **AI Thông minh SMD** (Người
  trên cả `TR38Y22`/`TR38Y51`, Xe trên `TR38Y22`), **Vùng cấm 4 đỉnh & Vượt rào
  2 điểm** vẽ trực tiếp trên ảnh chụp, **Răn đe chủ động (Đèn trắng / Loa hú /
  Phòng vệ tổng)** và luồng sự kiện thời gian thực ghép chung phiên TCP `8091`;
  chỉ mục **5 Cảnh báo Ngoại lệ** (dành cho ổ cứng/thẻ nhớ) không có trên
  firmware không thẻ nhớ nên tự động ẩn.
- Trên một số đầu ghi NVR Dahua (như `DHI-NVR4232-4KS3`), cấu hình phát hiện
  chuyển động chi tiết nằm trên từng camera IP chứ không mở bảng cục bộ trên đầu
  ghi; giao diện sẽ tự động ẩn khung không khả dụng để tránh báo lỗi giả.
- Trên camera **Imou** đời không có loa còi, đầu ghi **NVR Xiongmai thuần**,
  hoặc camera cố định thông thường, thẻ **Răn đe chủ động** sẽ tự ẩn hoặc báo
  không hỗ trợ an toàn.
- Nếu bạn đang dùng chế độ ghi hình thẻ nhớ **Chỉ khi có sự kiện** (mặc định của
  EZVIZ), hãy đảm bảo đã bật **Phát hiện chuyển động** kèm liên kết **Ghi thẻ
  nhớ**; hoặc chuyển hẳn sang **Ghi 24/7 Liên tục** trong tab **Bảo trì** (xem
  [Thiết bị & bảo trì camera](#help/bao-tri-thiet-bi)).
- Công tắc **Âm thanh cảnh báo EZVIZ = Im lặng** chỉ tắt tiếng bíp/còi phát ra
  loa camera, không ảnh hưởng tới thu âm của micro vào video.

## Sự cố thường gặp

- **Xem trực tiếp hoặc tải clip không có tiếng** → kiểm tra mục **Âm thanh
  luồng chính** đã bật và chọn **AAC** chưa, đồng thời kiểm tra **Âm lượng Mic**
  không bị kéo về `0`.
- **Camera EZVIZ kêu bíp liên tục khi có người đi qua** → vào tab **Âm thanh**,
  chọn chế độ **Im lặng** ở mục **Âm thanh cảnh báo EZVIZ** (hoặc tắt liên kết
  **Còi/Tiếng bíp** trong **Phát hiện chuyển động**) rồi lưu lại.
- **Không thấy khung SMD hoặc Răn đe chủ động** → model camera/đầu ghi đang kết
  nối không có phần cứng AI SMD hoặc không hỗ trợ đèn chớp/loa hú chủ động (ví
  dụ đầu ghi NVR thuần Xiongmai tự ẩn thẻ Răn đe chủ động).
- **Đầu ghi TVT báo giới hạn quyền (`403`) ở tab Chuyển động & SMD hoặc Răn đe**
  → tài khoản đang dùng trong [Kho camera](#cameras) là tài khoản ONVIF/RTSP
  chỉ đọc luồng; đổi sang tài khoản quản trị Web (`admin`) của đầu ghi TVT.
- **Bật phát hiện chuyển động nhưng không thấy kích hoạt** → kiểm tra trên lưới
  22×18 đã có ít nhất một ô được tô sáng, **Độ nhạy** từ `1` trở lên và **Lịch
  24/7** đang bật.
- **Không thấy ảnh nền phía sau lưới phát hiện chuyển động** → bấm **Chụp lại
  ảnh nền** và đảm bảo nút **Ảnh nền** đang bật; nếu camera đang tạm thời không
  trả về ảnh chụp, bạn vẫn có thể nhấn/kéo chọn vùng trên lưới thuần và lưu
  bình thường.
- **Lưu Cảnh báo Ngoại lệ báo không đủ quyền** → tài khoản camera đang khai báo
  trong [Kho camera](#cameras) không phải tài khoản quản trị (`admin`); hãy cập
  nhật tài khoản có quyền quản trị rồi thử lại.
