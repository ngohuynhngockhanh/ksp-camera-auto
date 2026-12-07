---
id: mang-ip-tinh
title: "Mạng IP tĩnh, Cổng dịch vụ, UPnP, Bảo mật & Đám mây P2P"
section: dahua
order: 20
keywords: [mạng, IP tĩnh, đổi IP, IP, DHCP, gateway, cổng vào, DNS, subnet, subnet mask, địa chỉ IP, interface, đổi địa chỉ, cấu hình mạng, cổng RTSP, cổng HTTP, cổng HTTPS, cổng SDK, cổng DVRIP, 37777, 8888, 8091, 1470, MTU, UPnP, NAT, ánh xạ cổng, đám mây EZVIZ, Hik-Connect, đám mây Dahua, DMSS, Easy4ip, Imou Cloud, Seetong P2P Cloud, seetong, topsee, P2P, tắt cloud, mạng nội bộ, ONVIF, CGI, SSH, Telnet, AccessFilter, hikvision, ezviz, dahua, kbvision, imou]
ui: "#cameras"
covers: ["/api/network", "/api/network-advanced", "/api/ezviz-cloud", "/api/cloud-p2p", "/api/network/traffic/interfaces", "/api/network/traffic/snapshot", "/api/network/traffic/stream"]
related: [kho-camera, wifi, bao-tri-thiet-bi, loi-thuong-gap]
---
## Mục đích

Đọc và đổi **cấu hình mạng của chính camera và đầu ghi**: bật/tắt **DHCP**, đặt
**IP tĩnh**, **subnet mask**, **gateway**, **DNS**; đồng thời quản lý **Cổng
dịch vụ (`DVRIP TCP`, `RTSP`, `HTTP`, `HTTPS`, `SDK`)**, **MTU**, **UPnP/NAT**
(kèm bảng ánh xạ cổng đang hoạt động), **Bảo mật dịch vụ mạng** và bật/tắt
**Đám mây / P2P (`Dahua / Imou P2P Cloud`, `EZVIZ / Hik-Connect` & `Seetong P2P
Cloud`)** cho mô hình mạng nội bộ tách biệt (air-gapped LAN) trên **Dahua /
KBVision / Imou** (cổng DVRIP `37777`/`8888`), **Hikvision / EZVIZ** (cổng
`8000`/`8443`) và **Seetong / Topsee** (cổng TCP `8091`).

> **Lưu ý:** hỗ trợ **Dahua / KBVision / Imou** (cổng DVRIP `37777`/`8888`,
> hoạt động không cần mở HTTP cổng `80`), **Hikvision / EZVIZ** (HTTP ISAPI
> cổng `80` và giao thức cổng `8000`/`8443`, tự giữ nguyên cổng SDK/HTTP, MTU
> và địa chỉ MAC), **Seetong / Topsee** (TCP `8091` — hỗ trợ LAN IPv4/DHCP,
> cổng dịch vụ `554`/`80`/`8091`, MTU `576–1500` và **Seetong P2P Cloud**, tự
> ẩn thẻ Wi-Fi và Bảo mật không có trên dòng IPC dây LAN), **Tiandy**,
> **Raysharp** và **Xiongmai**. Các hãng chưa hỗ trợ (như TVT) sẽ khóa tab
> **Mạng**.

## Cách dùng

### Đổi IP tĩnh / DHCP

1. Mở tab [Kho camera](#cameras), bấm vào thiết bị cần đổi để mở trang chi tiết,
   sau đó chọn tab **Mạng**.
2. Chờ công cụ đọc xong cấu hình hiện tại (interface, IP, subnet mask, gateway,
   DNS, MAC và MTU).
3. Nếu thiết bị có nhiều **Interface**, chọn đúng cổng mạng đang dùng.
4. Chọn cách cấp IP:
   - Tick **Dùng DHCP (tự động lấy IP)** để camera tự xin IP từ router.
   - Bỏ tick DHCP để nhập tay: **Địa chỉ IP**, **Subnet mask**, **Gateway**,
     **DNS 1**, **DNS 2**.
5. Tick ô xác nhận **"Tôi hiểu đổi IP/gateway sai có thể khiến camera mất kết
   nối, phải vào tận nơi để sửa lại."** — chỉ khi tick ô này thì nút lưu mới
   bật lên.
6. Bấm **Lưu cấu hình mạng** và xác nhận trong hộp thoại.

### Quản lý Đám mây / P2P (Dahua / Imou Cloud, EZVIZ / Hik-Connect & Seetong P2P Cloud)

1. Cuộn xuống khung **Dahua / Imou P2P Cloud** (trên thiết bị Dahua/KBVision/Imou),
   **Đám mây EZVIZ / Hik-Connect** (trên thiết bị Hikvision/EZVIZ) hoặc
   **Seetong P2P Cloud** (trên thiết bị Seetong / Topsee) trong tab **Mạng**.
2. Xem trạng thái kết nối (**Online** / **Offline**), máy chủ đám mây đang dùng
   (ví dụ `Easy4ip` / `Imou`, `EZVIZ` hoặc `Seetong P2P`).
3. Gạt tắt **Bật Cloud / P2P** nếu bạn muốn thiết bị chạy hoàn toàn trong mạng
   nội bộ (không gửi kết nối ra máy chủ đám mây), hoặc bật/tắt **Đồng bộ giờ
   Cloud** (`SyncTime`).
4. Với EZVIZ hoặc Seetong P2P, mật khẩu / mã xác thực đám mây là trường
   ghi-một-chiều — hệ thống **không bao giờ đọc ngược mật khẩu P2P** ra giao
   diện; để trống khi lưu sẽ giữ nguyên mật khẩu đang lưu trên camera.
5. Bấm **Lưu cấu hình Cloud**.

### Chỉnh Cổng dịch vụ, MTU, UPnP/NAT & Bảo mật dịch vụ mạng

1. Cuộn xuống khung **Cổng dịch vụ, MTU & UPnP/NAT** trong tab **Mạng**.
2. Kiểm tra hoặc điều chỉnh các cổng phù hợp với từng hãng:
   - **Dahua / KBVision / Imou**: **Cổng DVRIP TCP** (mặc định `37777` hoặc
     `8888`), **Cổng HTTP** (mặc định `80`, có thể đổi sang `81`/`8080` mà không
     ảnh hưởng điều khiển DVRIP), **Cổng HTTPS** (`443`), **Cổng RTSP** (`554`),
     **MTU** (`576–9000`, mặc định `1500`), công tắc **UPnP** và bảng **Ánh xạ
     cổng UPnP** đang hoạt động.
   - **Hikvision / EZVIZ**: **Cổng RTSP** (`554`), **Cổng HTTP** (`80`), **Cổng
     SDK** (`8000`), **MTU** (`500–9676`, mặc định `1500`) và 2 công tắc **UPnP**
     / **NAT**.
   - **Seetong / Topsee**: **Cổng RTSP** (`554`), **Cổng HTTP / ONVIF** (`80`),
     **Cổng điều khiển Seetong** (`8091`) và **MTU** (`576–1500`, mặc định
     `1470`). Hệ thống kiểm tra chặt định dạng IPv4 chuẩn và subnet mask liên
     tục trước khi gửi lệnh xuống camera.
3. Bấm **Lưu cổng & NAT**. Nếu bạn có thay đổi số cổng, hệ thống sẽ khuyến nghị
   **khởi động lại thiết bị** trong tab **Bảo trì** và cập nhật lại số cổng
   trong [Kho camera](#cameras).
4. Trong khung **Bảo mật dịch vụ mạng (Dahua / KBVision / Imou)**:
   - Bật/tắt các dịch vụ **ONVIF**, **CGI**, **SSH**, **Telnet** và **Bộ lọc
     truy cập (AccessFilter)** theo chính sách bảo mật của cơ sở.
   - Nếu thấy huy hiệu **Giới hạn quyền**, một số mục nhạy cảm bị khóa vì tài
     khoản đang dùng không phải nhóm quản trị (`admin`).

## Lưu ý

> **Lưu ý:** đổi IP/gateway/subnet hoặc số cổng **SAI có thể khiến camera biến
> mất khỏi mạng** — không xem hình, không cấu hình được từ xa nữa. Trước khi
> lưu, hãy chắc chắn:
> - IP mới nằm **cùng lớp mạng** với router (ví dụ router `192.168.1.1` thì IP
>   camera nên là `192.168.1.x`).
> - **Gateway** đúng bằng IP của router và **Subnet mask** hợp lệ (thường là
>   `255.255.255.0`).
> - IP mới **không trùng** với thiết bị khác đang chạy.

- Sau khi đổi IP thành công, thiết bị **đổi địa chỉ ngay** (hoặc tự khởi động
  lại nhanh). Bạn phải vào [Kho camera](#cameras), **sửa lại host/cổng** của
  mục này thành IP mới thì mới kết nối lại được.
- Với **Dahua / KBVision / Imou**, toàn bộ thẻ Mạng, Cổng dịch vụ, UPnP, Cloud
  P2P và Bảo mật chạy trực tiếp qua **cổng DVRIP** (`37777` hoặc tự động thử
  `8888` trên KBVision) — không cần mở HTTP cổng `80`.
- Với **Hikvision / EZVIZ** kết nối cổng `8000`/`8443`, mọi thao tác mạng,
  cổng, UPnP và Cloud chạy trực tiếp qua cổng `8000`/`8443` (mã hóa AES-128 khi
  thiết bị yêu cầu), không cần mở HTTP cổng `80`.
- Với **Seetong / Topsee**, mọi thao tác LAN IPv4/DHCP, Cổng dịch vụ, MTU và
  **Seetong P2P Cloud** chạy trực tiếp qua **TCP `8091`** — hoạt động ổn định
  ngay cả trên firmware `TR38Y51` đã tắt Web UI cổng `80`.
- Đổi **Cổng DVRIP / SDK / Seetong `8091` / RTSP / HTTP** yêu cầu **khởi động
  lại thiết bị** để có hiệu lực; nhớ cập nhật lại cổng mới trong [Kho camera](#cameras)
  và hệ thống NVR/Shinobi.

## Sự cố thường gặp

- **Đổi IP xong mất kết nối camera** → dò lại IP mới của camera bằng
  [Quét LAN tìm camera](#help/quet-lan) (khi bạn đang cùng mạng LAN), hoặc dùng
  công cụ ConfigTool / SADP của hãng để tìm/đặt lại IP. Nếu vẫn không thấy,
  **reset cứng** camera về mặc định rồi cấu hình lại.
- **Đổi cổng DVRIP/SDK/RTSP xong chưa thấy nhận cổng mới** → vào tab **Bảo trì**
  bấm **Khởi động lại**, chờ 30–60 giây rồi sửa lại số cổng trong
  [Kho camera](#cameras).
- **Không mở được tab Mạng** → camera thuộc hãng chưa hỗ trợ (ví dụ TVT), hoặc
  khai báo sai hãng trong kho.
- **Lưu báo lỗi hoặc báo giới hạn quyền** → kiểm tra lại định dạng IP/Subnet
  mask/Gateway/DNS, giá trị MTU hợp lệ và quyền tài khoản `admin`.
- **DHCP bật rồi mà không biết IP mới** → dùng [Quét LAN](#help/quet-lan) hoặc
  xem danh sách thiết bị (DHCP client) trên router.
