---
id: raysharp-ai-events
title: "Cấu hình Luật AI Cục bộ (Raysharp & Seetong) & API AI"
section: admin
order: 35
keywords: [raysharp, advantech, seetong, topsee, ai, face detection, human vehicle, human_form, vehicle_detect, region_detection, cross_boundary, iot_defense, license plate, vùng cấm, vượt rào, tripwire, perimeter, mqtt, eventbus, webhook, longpoll, nvr, n10256n]
ui: "#cameras"
covers: ["/api/ai/capabilities", "/api/ai/setting", "/api/ai/linkage", "/api/ai/event-push", "/api/raysharp/raw"]
related: [su-kien-canh-bao, am-thanh-chuyen-dong, mcp-server, kho-camera, chinh-hang-loat, shinobi-nvr]
---
## Mục đích

Quản trị tập trung bộ API cấu hình **thuật toán AI cục bộ (`/api/ai/*`)** cho
các dòng camera/đầu ghi có AI biên như **Raysharp Technology / Advantech** (đầu
ghi AI NVR `N10256N` / `RS-SM-2426`, camera IP AI `VC31` / `6M019A`) và
**Seetong / Topsee (`TR38Y22` & `TR38Y51`, TCP `8091`)**, đồng thời liên kết
chặt với hệ thống [Sự kiện & Cảnh báo thời gian thực](#help/su-kien-canh-bao)
cho đủ 10 hãng camera.

## Cách dùng

### Cấu hình luật AI cục bộ trên giao diện hoặc qua API `/api/ai/*`

1. Mở [Kho camera](#cameras), chọn camera **Raysharp** hoặc **Seetong / Topsee**
   rồi chuyển sang tab **Chuyển động & SMD** (xem thêm hướng dẫn trực quan tại
   [Âm thanh, Răn đe chủ động, Chuyển động & SMD](#help/am-thanh-chuyen-dong)).
2. **Xem danh sách khả năng AI (`GET /api/ai/capabilities`)**:
   - Trên **Raysharp**: kiểm tra trạng thái Bật/Tắt (`On`/`Off`) và ràng buộc
     loại trừ (`mutual_ability`) của 13 thuật toán AI (`FaceDetection`,
     `HumanVehicle`, `LicensePlate`, `LineCrossing`, `Intrusion`,
     `CrossCounting`, `HeatMap`, `CrowdDensity`, `QueueLength`...).
   - Trên **Seetong / Topsee (`TCP 8091`)**: tự động dò tối đa 7 luật AI theo
     đúng thế hệ phần cứng — **Phát hiện người (`human_form`)**, **Xâm nhập vùng
     cấm người (`region_detection`, đa giác 4 đỉnh)**, **Vượt rào người
     (`cross_boundary`, đường kẻ 2 điểm)**, **Phòng vệ tổng (`iot_defense`)**
     trên cả hai thế hệ, cùng **Phát hiện xe (`vehicle_detect`)**, **Vùng cấm xe
     (`vehicle_region`)** và **Vượt rào xe (`vehicle_cross_boundary`)** trên thế
     hệ `TR38Y22`.
3. **Đọc/Ghi tham số luật AI (`GET/POST /api/ai/setting`)**:
   - Chỉnh công tắc bật/tắt, độ nhạy (`1–100`), đối tượng phát hiện, vẽ vùng đa
     giác hoặc đường vượt rào trên hệ tọa độ chuẩn hóa `0–1000` (trên Seetong hệ
     thống tự quy đổi chính xác sang khung ảo `1600×900` của camera), bật/tắt
     hiển thị đường/bộ đếm AI trên hình và **Tự động bám mục tiêu
     (`TrackEnable`)** trên `TR38Y51`.
4. **Đọc/Ghi liên kết báo động (`GET/POST /api/ai/linkage`)**:
   - Bật/tắt đèn chớp cảnh báo (thời lượng `1–60` giây trên Seetong), loa hú
     (`1–10` lần), Email, lịch đẩy thông báo, ghi hình sự kiện hoặc đẩy HTTP.
5. **Tính năng chuyên sâu riêng của Raysharp**:
   - Cấu hình đẩy sự kiện HTTP (`POST /api/ai/event-push`) hoặc bấm nút **Đăng
     ký Webhook đẩy về kspcam** trong trang chi tiết camera.
   - Gọi trực tiếp các API gốc (`POST /api/raysharp/raw`) để thao tác thư viện
     khuôn mặt (`AI/FDGroup/*`, `AI/AddedFaces/*`), biển số xe
     (`AI/PlateGroup/*`) và tra cứu ảnh chụp AI (`AI/SnapedFaces/Search`,
     `AI/SnapedObjects/Search`).

## Lưu ý

- Toàn bộ luồng thu nhận, lọc, xem ảnh chụp và gửi cảnh báo thời gian thực (SSE,
  MQTT, Hub, Telegram Bot, Outbound HMAC Webhook) cho cả Raysharp, Seetong và 8
  hãng còn lại hiện tập trung tại trang [Sự kiện](#events) — xem hướng dẫn đầy
  đủ tại [Sự kiện & Cảnh báo thời gian thực](#help/su-kien-canh-bao).
- Trên **Seetong `TR38Y51`**, các luật nhận diện xe (`vehicle_detect`,
  `vehicle_region`, `vehicle_cross_boundary`) không có trên firmware nên sẽ tự
  ẩn an toàn và trả thông báo không hỗ trợ nếu gọi qua API.
- Trên **Raysharp**, một số thuật toán dùng chung tài nguyên xử lý
  (`mutual_ability`) không thể bật đồng thời trên cùng một kênh; hãy kiểm tra
  kết quả từ `GET /api/ai/capabilities` trước khi bật hàng loạt.

## Sự cố thường gặp

- **Gọi `/api/ai/setting` trên Seetong báo lỗi không hỗ trợ cho luật xe** →
  camera đang dùng phần cứng thế hệ `TR38Y51` chỉ hỗ trợ phát hiện người; hãy
  dùng `human_form`, `region_detection` hoặc `cross_boundary`.
- **Đã bật luật AI nhưng chưa thấy sự kiện bắn về Telegram / màn hình Sự kiện**
  → kiểm tra EventBus đang ở trạng thái **Đang BẬT** trong tab
  [Sự kiện](#events) và trạng thái bộ thu của camera đang là **Trực tuyến**.
