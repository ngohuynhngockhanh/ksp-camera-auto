---
id: w5-live-wall-pwa
title: "Tường trực tiếp 1–35 ô, Spot Monitor & Ứng dụng PWA"
section: cameras
order: 15
keywords: [tường trực tiếp, live wall, 35 ô, lưới camera, eco mode, zoom, e-ptz, phóng to, toàn màn hình, tự động xoay, tour, spot monitor, video wall, còi cảnh báo, đọc giọng nói, tts, pwa, cài đặt điện thoại, offline]
ui: "#live-wall"
covers: ["#live-wall", "/manifest.webmanifest", "/sw.js"]
related: [kho-camera, xem-lai, su-kien-canh-bao, anh-chup]
---
## Mục đích

Trang **Tường trực tiếp** cho phép bạn giám sát đồng thời từ **1 đến 35 camera** trên một màn hình, phóng to kỹ thuật số **e-PTZ 1–8×** mượt mà, mở cửa sổ **Video Wall** cho TV phụ, bật **Spot Monitor** tự nhảy tới camera có cảnh báo khẩn cấp, phát còi cảnh báo kèm giọng đọc tiếng Việt, và cài đặt ứng dụng web độc lập (**PWA**) lên màn hình chính điện thoại.

## Cách dùng

### 1. Chọn bố cục lưới 1–35 ô và điều khiển bằng bàn phím

1. Mở mục **Tường trực tiếp** (`#live-wall`) trên thanh điều hướng.
2. Chọn số ô mong muốn trên thanh công cụ: **1, 4, 6, 8, 9, 13, 16, 25 hoặc 35 ô**, hoặc bấm phím tắt `1` đến `9`.
3. Kéo thả một ô camera sang ô khác để hoán đổi vị trí hiển thị; thứ tự mới được tự động lưu lại.
4. Với hệ thống có từ **200+ camera**, dùng thanh phân trang (phím mũi tên trái/phải hoặc ô chọn trang nhanh) và bộ lọc tên/IP/hãng để tìm ngay camera cần xem.
5. Bấm **Auto-Tour** (hoặc phím `Space`) và chọn chu kỳ (10 giây đến 2 phút) để tự động xoay vòng các trang camera.

### 2. Phóng to e-PTZ 1–8× và Toàn màn hình HD

1. Lăn chuột hoặc chụm/tách hai ngón tay trực tiếp trên bất kỳ ô camera nào để phóng to từ **1× đến 8×** và kéo để dịch chuyển vùng quan sát.
2. Khi mức phóng vượt quá **1.5×**, hệ thống tự động nâng lên luồng chính **HD** (`stream=0`) để ảnh rõ nét hơn; bản đồ thu nhỏ ở góc phải hiển thị vị trí khung nhìn và nút đặt lại **1×**.
3. Nhấp đúp vào một ô hoặc chọn ô rồi bấm phím `F` để mở **Toàn màn hình** (tự động chuyển sang luồng chính **HD**). Bấm `Esc` để thoát.

### 3. Eco Mode, Video Wall và Spot Monitor

1. Bật **Eco** (mặc định đang bật): khi chọn lưới từ **9 ô trở lên**, các ô tự động chuyển sang luồng phụ **SD** (`stream=1`) để giảm tải mạng LAN và bộ giải mã.
2. Bấm **Video Wall** để mở cửa sổ toàn màn hình (`?mode=wall`) gọn sạch cho màn hình TV phụ.
3. Bấm **Spot** để mở cửa sổ **Spot Monitor** (`?mode=spot`): khi có sự kiện khẩn cấp (cháy, khói, té ngã, xâm nhập, vượt rào, báo động I/O...), màn hình Spot sẽ tự động nhảy sang camera đang báo động ở chất lượng HD.
4. Bấm nút **Còi & TTS** (hoặc phím `M`) để bật âm thanh cảnh báo hai âm sắc và giọng đọc thông báo tiếng Việt (`vi-VN`). Bấm **Thử còi** để kiểm tra loa trình duyệt.

### 4. Cài đặt ứng dụng PWA trên điện thoại

1. Mở giao diện trên trình duyệt Chrome (Android) hoặc Safari (iOS) trong mạng nội bộ hoặc qua đường truyền bảo mật.
2. Bấm nút **Cài PWA** trên thanh công cụ (hoặc chọn **Thêm vào màn hình chính** trong trình duyệt).
3. Ứng dụng chạy ở chế độ toàn màn hình độc lập, sử dụng phiên đăng nhập cookie an toàn và không lưu bộ đệm luồng video hay thông tin xác thực trong trình duyệt.

## Lưu ý

> **Lưu ý:** Để bảo vệ băng thông mạng và tài khoản camera, hệ thống kết nối theo từng đợt tối đa 5 luồng mỗi 80ms, tự động ngắt luồng sau 20 giây khi bạn ẩn tab trình duyệt (và nối lại khi quay lại tab), đồng thời kích hoạt cầu chì ngắt tự kết nối lại nếu phiên đăng nhập hết hạn (`401`/`403`) hoặc camera báo sai mật khẩu.

- Trình duyệt yêu cầu ít nhất một thao tác chạm hoặc nhấp chuột trước khi cho phép phát còi cảnh báo và giọng đọc tiếng Việt.
- Nếu thiết bị có nhiều màn hình, bạn có thể mở song song cửa sổ **Video Wall** ở màn hình 1 và **Spot Monitor** ở màn hình 2.

## Sự cố thường gặp

- Lưới 25–35 ô bị giật hoặc trễ hình → đảm bảo đã bật **Eco** để dùng luồng phụ SD; hệ thống tự cắt trễ bộ đệm giữ độ trễ trực tiếp dưới 2 giây.
- Không nghe thấy tiếng còi hoặc giọng đọc cảnh báo → bấm nút **Còi & TTS** rồi bấm **Thử còi** để mở khóa âm thanh trình duyệt và kiểm tra âm lượng thiết bị.
- Màn hình báo **Khóa xác thực (401/403)** → bấm **Đăng nhập lại** để làm mới phiên, hoặc kiểm tra lại mật khẩu camera trong [Kho camera](#help/kho-camera).
- Spot Monitor không tự nhảy sang camera mới → kiểm tra nút khóa trên thanh tiêu đề đang ở trạng thái **Tự nhảy** (không bị khóa **Đang giữ hình**) và kiểm tra kết nối tại [Sự kiện & Cảnh báo](#help/su-kien-canh-bao).
