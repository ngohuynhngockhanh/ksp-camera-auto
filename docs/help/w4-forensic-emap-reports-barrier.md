---
id: w4-forensic-emap-reports-barrier
title: "Chứng cứ Pháp lý, Bản đồ E-Map, Thống kê 24h & Biển số Barrier"
section: admin
order: 45
keywords:
  - chứng cứ pháp lý
  - forensic evidence zip
  - sha256
  - watermark
  - lưới 2x2
  - bản đồ e-map
  - sơ đồ mặt bằng
  - hành trình camera
  - cây kết nối topology
  - thống kê 24 giờ
  - bản đồ nhiệt heatmap 16x9
  - báo cáo ca telegram
  - biển số barrier
  - danh sách trắng đen vip
ui: "#emap"
covers:
  - /api/forensic/evidence-zip
  - /api/forensic/grid-2x2
  - /api/emap/floors
  - /api/emap/floors/
  - /api/emap/pins
  - /api/emap/pins/
  - /api/emap/journey
  - /api/topology
  - /api/reports/summary
  - /api/reports/heatmap
  - /api/reports/export
  - /api/reports/shift-send
  - /api/barrier/plates
  - /api/barrier/plates/
related:
  - xem-lai
  - su-kien-canh-bao
  - mcp-server
---

## Mục đích

Bộ công cụ vận hành trung tâm giúp bạn trích xuất gói chứng cứ video có chữ ký toàn vẹn SHA-256, quản lý bản đồ mặt bằng E-Map cùng truy vết hành trình liên camera, theo dõi sơ đồ kết nối thiết bị, xem thống kê 24 giờ kèm bản đồ nhiệt 16×9, gửi báo cáo ca tự động qua Telegram và quản trị danh sách biển số xe cho barrier tự động.

## Cách dùng

### 1. Xuất gói chứng cứ pháp lý 6 thành phần và lưới 2×2

1. Gửi yêu cầu `POST /api/forensic/evidence-zip` (quyền Quản trị) kèm thông tin camera, khung thời gian hoặc đoạn video nguồn cùng tiêu đề vụ việc và vùng che riêng tư nếu cần.
2. Hệ thống đóng gói tệp `.zip` gồm đủ 6 thành phần:
   - `raw_evidence.mp4`: tệp video gốc nguyên vẹn từng bit.
   - `watermarked_evidence.mp4`: bản đóng dấu thông tin vụ việc và vùng che riêng tư khi cấu hình `forensic.allow_transcode_watermark` được bật; nếu đang ở chế độ bảo vệ tài nguyên thiết bị biên (`false`), hệ thống không tạo tệp giả mà ghi rõ thông báo `WATERMARK_SKIPPED_EDGE_MODE.txt` cùng `metadata.json` (`watermarked: false`).
   - Thư mục `snapshots/`: các khung hình khóa JPEG trích xuất trực tiếp từ video.
   - `events_log.json` và `events_log.csv`: nhật ký sự kiện an ninh trong cùng khung thời gian.
   - `report.html`: biên bản trích xuất chứng cứ tiếng Việt sẵn sàng in ấn.
   - `SHA256SUMS.txt`: mã băm SHA-256 của toàn bộ tệp còn lại trong gói `.zip`.
3. Khi cần ghép tối đa 4 góc camera thành một tệp MP4 chuẩn 1280×720 kèm tệp kiểm chứng `.sha256`, gọi `POST /api/forensic/grid-2x2` (chỉ hoạt động khi bật `forensic.allow_transcode_watermark`).

### 2. Bản đồ mặt bằng E-Map, hành trình liên camera và sơ đồ Topology

1. Tải ảnh sơ đồ mặt bằng PNG hoặc JPG (tối đa 5 MiB) qua `POST /api/emap/floors`, xem danh sách tại `GET /api/emap/floors`, xem ảnh tại `GET /api/emap/floors/{id}/image` và xóa tầng qua `DELETE /api/emap/floors/{id}`.
2. Đặt vị trí camera kèm góc nhìn FOV trên bản đồ qua `POST /api/emap/pins`, tra cứu tại `GET /api/emap/pins` và gỡ ghim bằng `DELETE /api/emap/pins/{id}`.
3. Truy vết hành trình di chuyển của biển số xe hoặc đối tượng theo thứ tự `#1 -> #2 -> #3` qua `GET /api/emap/journey` với bộ lọc `plate`, `person`, `track_id`, `from`, `to`, `max_gap_min`.
4. Kiểm tra cây kết nối phân cấp Địa điểm → Thiết bị biên → Đầu ghi NVR → Camera cùng trạng thái luồng và AI qua `GET /api/topology`.

### 3. Phân tích 24 giờ, bản đồ nhiệt 16×9 và Báo cáo ca

1. Tra cứu thống kê sự kiện theo từng giờ, độ chính xác AI theo phản hồi xác nhận và tổng lưu lượng Vào/Ra từ bộ đếm qua vạch tại `GET /api/reports/summary`.
2. Đọc lưới bản đồ nhiệt 16×9 (144 ô hoạt động) theo camera và khung thời gian tại `GET /api/reports/heatmap`.
3. Xuất báo cáo thống kê ra tệp bảng tính CSV hoặc trang in HTML qua `GET /api/reports/export?format=csv` hoặc `format=html`.
4. Tạo và gửi Báo cáo ca vận hành tiếng Việt (tỷ lệ camera trực tuyến, dung lượng lưu trữ, tổng cảnh báo, lưu lượng Vào/Ra) tới nhóm Telegram đã cấu hình qua `POST /api/reports/shift-send` (hỗ trợ xem trước `preview_only: true`).

### 4. Quản trị danh sách biển số Barrier

1. Xem danh sách biển số chuẩn hóa theo nhóm `whitelist`, `blacklist` hoặc `vip` qua `GET /api/barrier/plates`.
2. Thêm mới hoặc cập nhật biển số (`plate_raw`, `plate_norm`, `list_type`, `owner_name`, `note`, `expires_at`) qua `POST /api/barrier/plates`.
3. Xóa biển số qua `DELETE /api/barrier/plates?plate=<biển_số>`. Sau mỗi thay đổi, hệ thống tự động đồng bộ nền sang bộ nhận diện AI biên mà không làm chậm phản hồi.

### 5. Công cụ MCP chỉ đọc an toàn

Hệ thống cung cấp 4 công cụ MCP chỉ đọc phục vụ trợ lý AI tra cứu nhanh: `kspcam_emap_journey`, `kspcam_topology`, `kspcam_analytics_summary` và `kspcam_barrier_list`.

## Lưu ý

> **Lưu ý:** Trên các hộp thiết bị biên cấu hình gọn, tùy chọn `forensic.allow_transcode_watermark` mặc định tắt (`false`) để tránh mã hóa lại gây quá tải CPU. Gói chứng cứ vẫn giữ nguyên video gốc bit-exact cùng đầy đủ chữ ký `SHA256SUMS.txt`.

- Ảnh bản đồ E-Map bắt buộc là tệp PNG hoặc JPG hợp lệ được kiểm tra trực tiếp theo chữ ký nhị phân (magic bytes) và không vượt quá 5 MiB.
- Tài khoản **Xem lại** (`viewer`) chỉ được phép đọc bản đồ, truy vết hành trình, xem báo cáo và danh sách biển số; mọi thao tác tải ảnh, sửa ghim, xuất chứng cứ, gửi báo cáo ca hoặc thay đổi danh sách biển số đều yêu cầu quyền **Quản trị** (`admin`).

## Sự cố thường gặp

- **Lỗi 403 khi gọi ghép lưới 2×2:** Tùy chọn `forensic.allow_transcode_watermark` đang tắt. Cần bật tùy chọn này trên máy chủ đủ năng lực mã hóa.
- **Tải ảnh bản đồ báo định dạng không hợp lệ:** Đảm bảo ảnh là PNG hoặc JPG chuẩn (không đổi đuôi từ WebP hoặc SVG) và dung lượng nhỏ hơn 5 MiB.
- **Báo cáo ca trả về `sent: false`:** Kiểm tra lại cấu hình Telegram Bot Token và Chat ID trong mục cảnh báo sự kiện, hoặc kiểm tra kết nối Internet của thiết bị.
- **Truy vết hành trình không có điểm dừng:** Kiểm tra camera đã được gắn ghim trên một tầng E-Map tương ứng và sự kiện đã có dữ liệu biển số hoặc mã đối tượng trong khung thời gian tra cứu.
