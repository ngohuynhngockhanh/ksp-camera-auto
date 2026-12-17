---
id: w4-fe-emap-analytics-review
title: "Bản đồ E-Map, Phân tích 24h, Barie LPR và Xem lại nâng cao"
section: cameras
order: 25
keywords: [e-map, bản đồ, mặt bằng, fov, góc nhìn, hành trình, topology, thống kê, heatmap, bản đồ nhiệt, báo cáo ca, barie, biển số, whitelist, blacklist, vip, xem lại 4 kênh, smart ff, chứng cứ, zip]
ui: "#emap"
covers: ["#emap", "#analytics"]
related: [xem-lai, su-kien-canh-bao, kho-camera]
---
## Mục đích

Ba phân hệ này giúp bạn giám sát không gian theo sơ đồ mặt bằng thực tế tại tab [Bản đồ E-Map](#emap), theo dõi hiệu suất AI cùng danh sách biển số barie tại tab [Phân tích & Barie](#analytics), và tua nhanh thông minh hoặc phát đồng bộ 4 kênh ngay trên trang [Xem lại](#review).

## Cách dùng

### 1. Bản đồ E-Map, góc nhìn FOV và Sơ đồ Topology

1. Mở tab **Bản đồ E-Map** (`#emap`) và bấm **+ Tải sơ đồ PNG/JPG** để tải ảnh mặt bằng (tối đa 5 MB).
2. Kéo từng camera từ danh sách **Kho camera** thả lên đúng vị trí trên sơ đồ, hoặc bấm **+ Đặt** trên thiết bị di động.
3. Bấm chọn một camera trên sơ đồ để xem ảnh chụp nhanh, kéo biểu tượng camera để đổi vị trí hoặc kéo chấm xanh ở đỉnh nón để xoay **Hướng nhìn (Angle)** và **Tầm phủ (Range)** trực tiếp.
4. Chuyển sang bảng **Hành trình #1→#2→#3**, nhập **Biển số (LPR)** hoặc **Mã ReID / Track ID**, chọn khoảng thời gian rồi bấm **Tìm hành trình** và **Phát lại** để xem đường di chuyển liên camera.
5. Chọn chế độ **Sơ đồ Topology** ở thanh trên để xem cây kết nối tổng thể từ trạm quản lý, đầu ghi NVR tới từng camera kèm trạng thái Online, LiveHub và AI.

### 2. Phân tích 24h, Bản đồ nhiệt 16×9, Báo cáo ca và Barie LPR

1. Mở tab **Phân tích & Barie** (`#analytics`), chọn **Khung thời gian** (`6 giờ`, `24 giờ`, `72 giờ`, `7 ngày`) và **Camera** cần xem rồi bấm **Cập nhật**.
2. Theo dõi biểu đồ cột sự kiện theo giờ, tỷ lệ **Độ chính xác AI** (xác nhận đúng so với báo giả), thống kê **Lưu lượng qua vạch Tripwire (Vào / Ra)** và **Bản đồ nhiệt 16×9** phủ trực tiếp lên ảnh camera.
3. Bấm **Tải CSV** hoặc **Tải / In HTML** để lưu báo cáo. Trong khung **Báo cáo ca hằng ngày**, bấm **Xem trước** để kiểm tra nội dung hoặc **Gửi Telegram** để gửi ngay cho nhóm vận hành.
4. Chuyển sang thẻ **Biển số Barie (LPR)** để thêm, sửa hoặc xóa biển số theo 3 nhóm `whitelist` (tự mở barie), `vip` (ưu tiên) và `blacklist` (cảnh báo chặn), kèm tên chủ xe, ghi chú và hạn sử dụng.

### 3. Nâng cấp Xem lại (Lịch 7 ngày, Smart FF, 4 kênh 2×2 và Hồ sơ chứng cứ)

1. Mở tab **Xem lại** (`#review`) và bấm trực tiếp vào một ngày trên dải **Lịch 7 ngày** (chấm xanh = có bản ghi, chấm tím = có sự kiện AI).
2. Bấm **Smart FF 1×/4×** để trình phát tự giữ tốc độ `1×` trong vùng sự kiện (`3 giây` trước đến `6 giây` sau) và tự tua nhanh `4×` ở các đoạn trống.
3. Dùng nút **-1f** / **+1f** (hoặc phím `,` và `.`) để kiểm tra từng khung hình chính xác.
4. Chọn **4 kênh đồng bộ (2×2)** để mở tối đa 4 camera cùng mốc thời gian với bộ đồng hồ trung tâm tự chỉnh lệch khi có chênh lệch vượt ngưỡng.
5. Sau khi chọn đoạn cắt, bấm **Xuất hồ sơ chứng cứ (.zip)** để đóng gói đầy đủ 6 phần kèm tệp kiểm chứng `SHA256SUMS.txt` và tùy chọn che vùng riêng tư, hoặc bấm **Xuất ghép lưới 2×2 (.mp4)** để ghép 4 góc quay vào một video duy nhất.

## Lưu ý

> **Lưu ý:** Chỉ tài khoản **Admin** mới có quyền tải hoặc xóa sơ đồ E-Map, lưu vị trí camera, gửi báo cáo ca qua Telegram, chỉnh danh sách biển số Barie và xuất hồ sơ chứng cứ. Tài khoản **Viewer** chỉ xem dữ liệu ở chế độ đọc.

- Trên các thiết bị biên ARM tiết kiệm tài nguyên ở chế độ không chuyển mã, gói hồ sơ chứng cứ `.zip` vẫn xuất đầy đủ video gốc nguyên vẹn kèm mã kiểm chứng `SHA256SUMS.txt` và ghi rõ trạng thái không đóng dấu chuyển mã để bảo đảm độ ổn định ghi hình 24/7.
- Khi rời khỏi trang **Xem lại** hoặc chuyển sang chế độ 1 kênh, toàn bộ 4 luồng phát 2×2 sẽ tự dừng ngay để giải phóng băng thông và bộ nhớ trình duyệt.

## Sự cố thường gặp

- Không thấy đường hành trình `#1 → #2 → #3` trên E-Map → kiểm tra xem các camera ghi nhận sự kiện đã được đặt vị trí pin lên sơ đồ mặt bằng và khoảng thời gian tìm kiếm có chứa sự kiện khớp biển số hoặc Track ID hay chưa.
- Bản đồ nhiệt 16×9 chưa hiện vùng màu → chọn đúng camera và kênh đang bật thu thập dữ liệu chuyển động hoặc mở rộng khung thời gian lên 24 giờ / 7 ngày.
- Biển số nhập vào không khớp khi tìm kiếm → hệ thống tự chuẩn hóa bỏ dấu gạch ngang, dấu chấm và khoảng trắng (ví dụ `30A-123.45` thành `30A12345`), bạn có thể nhập có hoặc không có ký tự phân cách đều được.
- Một ô trong lưới xem lại 2×2 báo không có bản ghi → camera ở ô đó không lưu video tại khung giờ đang chọn; các ô còn lại vẫn tiếp tục phát đồng bộ bình thường.
