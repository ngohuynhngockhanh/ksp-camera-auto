---
id: kho-camera
title: "Kho camera: thêm, sửa, xóa"
section: cameras
order: 10
keywords: [kho camera, thêm cam, thêm camera, sửa camera, xóa camera, đổi tên, host, IP, cổng, port, dahua, kbvision, hikvision, tvt, secuvision, nvms, xiongmai, xmeye, icsee, 34567, seetong, topsee, tpsee, 8091, tiandy, 8081, raysharp, advantech, lorex, swann, uniview, uniarch, lapi, tp-link, tplink, vigi, tapo, 443, 2020, onvif, H.265+, tài khoản, mật khẩu, mã hóa, danh sách camera]
ui: "#cameras/list"
covers: ["/api/cameras", "/api/cameras/delete", "/api/cameras/delete-bulk", "/api/nvr/scan", "/api/nvr/link", "/api/nvr/channels"]
related: [gioi-thieu, doc-cau-hinh, anh-chup, chinh-hang-loat, outbound-proxy, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Tab **Kho camera** là danh sách toàn bộ camera bạn quản lý trong kspcam: tên,
địa chỉ, hãng, tài khoản đăng nhập. Đây là nơi bắt đầu cho mọi thao tác khác —
dò cấu hình, xem hình, chỉnh hàng loạt, đổi mật khẩu đều thao tác trên các
camera có trong kho này.

## Cách dùng

1. Mở **Camera → Danh sách**, rồi bấm **Thêm camera** để mở form.
2. Nhập thông tin:
   - **Tên** — nhãn tùy bạn đặt, chỉ hiển thị trong kspcam (không ghi xuống
     camera).
   - **Host / IP** — bắt buộc.
   - **Cổng** — cổng giao thức cấu hình của hãng (không phải cổng RTSP xem
     hình). Bỏ trống thì dùng cổng mặc định theo hãng.
   - **Hãng** — chọn đúng hãng thiết bị (bỏ trống **Cổng** để tự điền cổng mặc
     định): **Dahua / KBVision / Imou** (`37777`), **Hikvision / EZVIZ**
     (`8000` / `80`), **TVT / Secuvision** (`80`, song tầng NVMS-9000 XML +
     ONVIF 19.6), **Xiongmai / XMEye** (`34567` hoặc `80`, tự đàm phán Sofia TCP
     & HTTP CGI), **Seetong / Topsee** (`8091`), **Tiandy** (`80`; đầu ghi
     `TC-R3440` đời cũ tự chuyển `8081`, cổng cũ `554` vẫn tự nhận), **Raysharp
     / Advantech / Lorex / Swann** (`80`), **Uniview / Uniarch** (`80`, LAPI),
     **TP-Link VIGI / Tapo** (`443`, tự dự phòng ONVIF `2020`) và **ONVIF Đa
     Hãng** (`80`, cho Longse / HeroSpeed / Vantech / Questek / Hanwha / Axis /
     Bosch / OEM).
   - **Tài khoản**, **Mật khẩu** — thông tin đăng nhập của chính camera đó.
   - **Outbound Proxy (tùy chọn)** — địa chỉ proxy riêng cho camera (`http://`,
     `https://`, `socks5://`, `socks5h://`), nhập `direct` để bỏ qua proxy toàn
     cục, hoặc để trống để thừa kế cài đặt chung. Xem thêm
     [Outbound Proxy](#help/outbound-proxy).
3. Bấm **Thêm camera** trong hộp thoại để lưu vào kho. Từ tab [Quét mạng](#scan),
   nút **Thêm vào kho** lưu thẳng kết quả scan; nếu cùng IP đã có trong kho thì
   cập nhật bản ghi đó, kể cả khi port thay đổi.
4. Danh sách bên dưới hiện mỗi camera một dòng. **Bấm vào hàng** (bất kỳ đâu
   ngoài ô tick và các nút) để mở trang chi tiết của camera đó — nơi chỉnh
   tên/OSD, màu, video, âm thanh, mạng, PTZ và bảo trì.
   - Icon bút chì cạnh **Tên** — sửa nhanh tên trong kho (không đổi gì trên
     thiết bị), gõ tên mới rồi Enter để lưu, Esc để hủy.
   - **Xem hình** — chụp ảnh nhanh từ camera. Xem bài
     [Ảnh chụp nhanh](#help/anh-chup).
   - Nút **⋯** mở các thao tác còn lại:
     - **Cấu hình chi tiết** — giống bấm vào hàng.
     - **Dò cấu hình** — đọc cấu hình luồng hiện tại. Xem bài
       [Đọc cấu hình (Dò)](#help/doc-cau-hinh).
     - **Xem tất cả kênh** — với đầu ghi, mở lưới ảnh mọi kênh cùng lúc.
     - **Sửa thông tin kho** — mở hộp thoại sửa tên/tài khoản/mật khẩu.
     - **Xóa khỏi kho** — có hộp thoại xác nhận.
5. Để sửa một camera đã có: bấm **⋯ → Sửa thông tin kho**. Trong hộp thoại,
   **Host** và **Cổng** bị khoá sẵn (xem Lưu ý bên dưới); bấm **Đổi địa chỉ**
   nếu thực sự muốn sửa. Chỉnh xong bấm **Lưu thay đổi**.
6. Tick chọn ô ở đầu mỗi dòng (hoặc ô **Chọn tất cả** trên tiêu đề bảng), rồi
   chuyển sang **Chỉnh hàng loạt**. Lựa chọn được giữ khi đổi tab. Nút
   **Xóa các cam đã chọn** trong thanh công cụ sẽ gỡ nhiều camera khỏi kho sau
   khi bạn xác nhận; nếu một camera đã bị xóa ở phiên khác, camera đó được bỏ
   qua và các camera còn lại vẫn được xử lý.
7. Dùng ô **Tìm camera** và bộ lọc **Hãng** để thu gọn danh sách; mật khẩu
   được che mặc định và chỉ hiện khi bấm **Hiện**.

## Lưu ý

- **Đổi Host hoặc Cổng khi sửa sẽ tạo một mục mới** trong kho (vì kspcam dùng
  `host:cổng` làm mã định danh), chứ không ghi đè mục cũ — nhớ xóa mục cũ nếu
  không cần nữa. Vì vậy hai ô này bị khoá cho tới khi bấm **Đổi địa chỉ**.
- Để trống ô **Mật khẩu** khi sửa sẽ **giữ nguyên mật khẩu cũ đã lưu** — tiện
  khi chỉ muốn đổi tên hoặc tài khoản mà không gõ lại mật khẩu.
- Dữ liệu kho được lưu trong file `cameras.yaml` trên máy chủ; mật khẩu lưu
  **mã hóa AES-GCM** trên file, chỉ được giải mã khi hiển thị cho phiên đã
  đăng nhập.
- Xóa camera khỏi kho **không đổi gì trên chính camera** — chỉ gỡ khỏi danh
  sách quản lý của kspcam.

## Sự cố thường gặp

- Thêm camera xong bấm **Dò** báo lỗi → kiểm tra lại **Cổng** (Dahua/KBVision
  mặc định `37777` hoặc `8888`, Hikvision/EZVIZ mặc định `80` hoặc `8000`,
  **TVT / Secuvision** `80`, **Xiongmai / XMEye** `34567` hoặc `80`, **Seetong /
  Topsee** `8091`, **Tiandy** `80` hoặc `8081`, **Raysharp** `80`, **Uniview /
  Uniarch** `80`, **TP-Link VIGI / Tapo** `443` hoặc `2020`, **ONVIF Đa Hãng**
  `80`) và **Tài khoản/Mật khẩu** đúng của chính camera đó.
- Các hãng mới ([Tiandy](#help/tiandy), [Raysharp](#help/raysharp),
  [Uniview / Uniarch](#help/uniview), [TP-Link VIGI /
  Tapo](#help/tplink-vigi-tapo) và [ONVIF Đa Hãng](#help/onvif-da-hang))
  mở đầy đủ các tab chi tiết tương ứng với khả năng phần cứng; những mục model
  không hỗ trợ hoặc tài khoản không đủ quyền sẽ hiển thị thông báo nhẹ nhàng
  (**"Thiết bị không hỗ trợ"** `501` / **"không đủ quyền"** `403`) thay vì gây
  lỗi trang.
- Đầu ghi **TVT / Secuvision** mở đầy đủ cả 8 tab chi tiết (Tên & OSD, Video,
  Chỉnh màu, PTZ, Âm thanh, Chuyển động & SMD, Mạng, Bảo trì) với tài khoản
  **Web Admin**; khi dùng tài khoản **ONVIF/RTSP**, các tính năng đọc/ghi ONVIF
  vẫn hoạt động bình thường còn mục chỉ có trên XML báo giới hạn quyền (`403`)
  an toàn.
- Thiết bị **Xiongmai / XMEye** tự đàm phán giữa Sofia TCP `34567` và HTTP CGI
  `80` và mở đủ cả 8 tab chi tiết trên cả đầu ghi NVR/HVR lẫn camera IP độc lập.
- Camera **Seetong / Topsee** (`TR38Y22` / `TR38Y51`) hỗ trợ chuẩn nén
  `H.264 / H.265 / H.265+` trực tiếp qua TCP `8091` (ngay cả khi Web UI cổng
  `80` bị tắt trên `TR38Y51`), xem trực tiếp ưu tiên giao thức gốc TPS cổng
  `555` (kèm lệnh khung hình chính `CTRL 1032`) và tự dự phòng RTSP `/mpeg4cif`
  → `/mpeg4`.
- Không nhớ mật khẩu camera → dùng [Thử mật khẩu hàng loạt](#help/thu-mat-khau)
  ở tab Quét mạng trước khi thêm vào kho.
- Sửa xong không thấy thay đổi → kiểm tra có bấm nhầm **Sửa** ở dòng khác rồi
  lưu đè hay không; danh sách luôn tải lại (`loadCameras`) sau mỗi lần lưu nên
  F5 lại trang nếu nghi ngờ giao diện chưa cập nhật.
