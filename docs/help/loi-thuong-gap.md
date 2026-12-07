---
id: loi-thuong-gap
title: "Lỗi thường gặp & cách xử lý"
section: admin
order: 30
keywords: [lỗi, sự cố, không kết nối, timeout, không áp dụng, không đổi, mờ, đen, snapshot chậm, mật khẩu, cổng sai, khắc phục, xử lý lỗi, config, 403, 501, không hỗ trợ, không đủ quyền, giới hạn quyền, khóa tài khoản, -40404, lệch giờ, onvif, tp-link, tiandy, raysharp, uniview]
ui: ""
covers: []
related: [chinh-hang-loat, doc-cau-hinh, anh-chup, doi-mat-khau-thiet-bi, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Bài tổng hợp các lỗi hay gặp khi dùng kspcam và cách xử lý, gom theo nhóm. Khi
gặp sự cố, tìm đúng nhóm bên dưới theo *hiện tượng → nguyên nhân → cách xử lý*.

## Sự cố thường gặp

### Kết nối

- **Cam không kết nối / Dò báo lỗi** → sai cổng cấu hình. Nhớ dùng đúng **cổng
  giao thức** của hãng, không phải cổng RTSP `554`: Dahua/KBVision **37777**
  (đôi khi `8888`), Hikvision/EZVIZ **8000** (hoặc `80`), TVT **80**, Xiongmai
  **34567** (hoặc `80`), Seetong **8091**, Tiandy **80** (đầu ghi `TC-R3440`
  đời cũ **8081**), Raysharp **80**, Uniview **80**, TP-Link VIGI/Tapo **443**
  (dự phòng ONVIF **2020**), ONVIF Đa Hãng **80**. Kiểm tra lại cổng, tài khoản
  và mật khẩu của chính cam đó.
- **Một tab hoặc mục hiện thông báo "Thiết bị không hỗ trợ" (HTTP `501`)** →
  model camera/đầu ghi đó không có phần cứng hoặc dịch vụ cho tính năng tương
  ứng (ví dụ camera IP nhỏ Raysharp trả `404`, camera cố định ONVIF không có PTZ
  hay Media2 Mask, TP-Link đang dùng dự phòng ONVIF `:2020`). Đây là thông báo
  bình thường, **không phải lỗi kết nối** — các mục khác vẫn thao tác bình
  thường.
- **Một tab hoặc mục hiện thông báo "không đủ quyền" / Giới hạn quyền (HTTP
  `403`)** → tài khoản đang lưu trong [Kho camera](#help/kho-camera) chỉ có
  quyền xem hoặc quyền ONVIF/RTSP, không đủ quyền quản trị cho thao tác đó; hãy
  đổi sang tài khoản quản trị (`admin`) của thiết bị.
- **Tài khoản bị khóa tạm thời (TP-Link `-40404`, Uniview, ONVIF, Tiandy)** →
  nhập sai mật khẩu nhiều lần khiến thiết bị khóa đăng nhập tạm thời. Công cụ
  dừng thử ngay để tránh kéo dài thời gian khóa; hãy chờ thiết bị tự mở khóa
  rồi nhập lại đúng mật khẩu (với Tapo nhớ dùng **Tài khoản camera** tạo trong
  ứng dụng Tapo, không dùng mật khẩu đám mây TP-Link).
- **Camera ONVIF báo sai mật khẩu dù mật khẩu đúng** → đồng hồ bên trong camera
  bị lệch quá xa; bấm **Dò** lại (công cụ tự đồng bộ giờ trước khi đăng nhập),
  nếu vẫn lỗi hãy chỉnh lại ngày giờ/NTP trên giao diện web của camera.
- **Quét mạng không thấy cam** → quét UDP (ONVIF/Dahua/Hik SADP) chỉ thấy cam
  **cùng mạng LAN**, không thấy cam qua NAT. Cam qua NAT thì thêm thủ công bằng
  `IP:cổng` đã NAT, hoặc quét subnet reachable bằng nmap.
- **Đầu ghi NVR nhiều kênh phản hồi chậm / timeout** → tăng **Timeout mỗi thiết bị** (nút ⚙)
  (60–120 giây, tối đa 600) và thu hẹp khoảng kênh; đặt mặc định trong
  `defaults.timeout_seconds` của [config.yaml](#help/cau-hinh-yaml).
- **Hikvision / EZVIZ qua cổng 8000 hoặc 8443** → `kspcam` hỗ trợ trực tiếp giao
  thức cổng `8000` (TCP) và `8443` (TLS) ngay trong bản tiêu chuẩn (bao gồm dòng
  EZVIZ không mở HTTP cổng 80). Nếu camera đang lưu cổng `80` nhưng tắt HTTP,
  `kspcam` sẽ tự động chuyển sang cổng `8000`/`8443`; khi lỗi sai mật khẩu (`401`),
  hãy kiểm tra lại tài khoản/mật khẩu (hoặc mã xác thực in trên thân máy EZVIZ).

### Áp dụng cấu hình

- **Camera từ chối độ phân giải** → model đó không hỗ trợ giá trị vừa chọn; bấm
  **Dò** xem giá trị hiện tại rồi chọn preset gần nhất mà cam hỗ trợ.
- **Đổi codec báo thành công nhưng giá trị không đổi** → một số model **âm thầm
  bỏ qua** codec không hỗ trợ. Công cụ luôn **đọc lại** sau khi ghi, nên log
  đọc-lại sẽ báo đúng giá trị thật trên máy — tin vào giá trị đọc lại đó.
- **Đổi GOP/bitrate ra giá trị khác mình nhập** → thiết bị **kẹp (clamp)** về
  khoảng nó hỗ trợ. Kết quả vẫn báo OK và hiện giá trị thật đã ghi; nếu tag đích
  không có trên thiết bị thì công cụ báo lỗi rõ, không âm thầm bỏ qua.
- **Đang xem thì hình rớt vài giây khi áp dụng** → đổi độ phân giải/codec (và cả
  GOP/bitrate) làm camera **khởi động lại encoder**, luồng RTSP rớt rồi tự kết
  nối lại. Nên thao tác trong khung giờ bảo trì.

### Hình ảnh / Snapshot

- **Ảnh chụp (snapshot) chậm hoặc đen trên máy yếu** → công cụ chụp ảnh qua
  RTSP + ffmpeg; máy cấu hình thấp (RAM ít) xử lý chậm. Công cụ đã **giới hạn số
  luồng ffmpeg chạy song song** và **cache ảnh ngắn hạn** để đỡ tải — hãy chờ
  hoặc chụp ít cam một lúc.
- **Ảnh chụp báo lỗi 502 / không lấy được ảnh** → cam đó chỉ NAT cổng cấu hình
  (37777), chưa mở cổng **80** hoặc **554**. Snapshot cần một trong hai cổng này
  thông; mở cổng cho cam đó hoặc thử lúc ở cùng LAN.
- Xem thêm bài [Ảnh chụp nhanh](#help/anh-chup).

### Mật khẩu

- **Đổi mật khẩu báo từ chối (weak/rejected)** → mật khẩu chưa đủ mạnh theo yêu
  cầu hãng (nhiều model Hikvision cần 8 ký tự trở lên, có chữ và số); đặt mật
  khẩu mạnh hơn rồi thử lại. Lỗi của thiết bị hiện ngay trong nhật ký.
- **Đổi mật khẩu xong hệ thống khác mất kết nối** → NVR, Shinobi, app xem hình
  đang dùng **mật khẩu cũ** sẽ rớt; cập nhật lại mật khẩu ở mọi nơi gọi tới cam.
- **Đổi mật khẩu Dahua nhưng tên tài khoản không đổi** → với Dahua/KBVision công
  cụ chỉ đổi **mật khẩu** của tài khoản đang đăng nhập; ô Tài khoản mới chỉ đổi
  tên trên Hikvision. Chi tiết ở bài [Đổi mật khẩu camera](#help/doi-mat-khau-thiet-bi).
- **Mở lại kho thấy mật khẩu camera không đọc được** → mất khóa mã hóa
  `~/.kspcam.key`; khôi phục đúng khóa cũ, xem [config.yaml](#help/cau-hinh-yaml).
