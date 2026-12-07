---
id: mang-ip-tinh
title: "Mạng IP tĩnh, Cổng dịch vụ, UPnP, Bảo mật & Đám mây P2P"
section: dahua
order: 20
keywords: [mạng, IP tĩnh, đổi IP, IP, DHCP, gateway, cổng vào, DNS, subnet, subnet mask, địa chỉ IP, interface, đổi địa chỉ, cấu hình mạng, cổng RTSP, cổng HTTP, cổng HTTPS, cổng SDK, cổng DVRIP, NetPort, 37777, 8888, 8091, 34567, 6036, 1470, MTU, UPnP, NAT, ánh xạ cổng, đám mây EZVIZ, Hik-Connect, đám mây Dahua, DMSS, Easy4ip, Imou Cloud, TVT P2P, NAT1, NAT2, XMEye P2P, iCSee Cloud, Seetong P2P Cloud, tvt, secuvision, nvms, xiongmai, xmeye, icsee, NetCommon, NetIPFilter, BlackWhiteList, danh sách đen trắng, chính sách mật khẩu, wifi, seetong, topsee, tiandy, raysharp, uniview, uniarch, ezcloud, tp-link, vigi, tapo, onvif, P2P, tắt cloud, mạng nội bộ, ONVIF, CGI, SSH, Telnet, AccessFilter, hikvision, ezviz, dahua, kbvision, imou]
ui: "#cameras"
covers: ["/api/network", "/api/network-advanced", "/api/ezviz-cloud", "/api/cloud-p2p", "/api/network/traffic/interfaces", "/api/network/traffic/snapshot", "/api/network/traffic/stream"]
related: [kho-camera, wifi, bao-tri-thiet-bi, loi-thuong-gap, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Đọc và đổi **cấu hình mạng của chính camera và đầu ghi**: bật/tắt **DHCP**, đặt
**IP tĩnh**, **subnet mask**, **gateway**, **DNS**; đồng thời quản lý **Cổng
dịch vụ (`DVRIP TCP`, `Sofia TCP`, `NetPort`, `RTSP`, `HTTP`, `HTTPS`, `SDK`)**,
**MTU**, **UPnP/NAT** (kèm bảng ánh xạ cổng đang hoạt động), **Bảo mật dịch vụ
mạng & Bộ lọc IP** (`AccessFilter`, `Black/WhiteList`, `NetIPFilter`, chính sách
mật khẩu), **Wi-Fi** (trên thiết bị không dây) và bật/tắt **Đám mây / P2P
(`Dahua / Imou P2P Cloud`, `EZVIZ / Hik-Connect`, `TVT P2P / NAT`, `XMEye /
iCSee P2P Cloud` & `Seetong P2P Cloud`)** cho mô hình mạng nội bộ tách biệt
(air-gapped LAN) trên **Dahua / KBVision / Imou** (cổng DVRIP `37777`/`8888`),
**Hikvision / EZVIZ** (cổng `8000`/`8443`), **TVT / Secuvision** (cổng `80`),
**Xiongmai / XMEye** (cổng `34567`/`80`), **Seetong / Topsee** (cổng TCP
`8091`), **Tiandy** (`80`/`8081`), **Raysharp** (`80`), **Uniview / Uniarch**
(`80`), **TP-Link VIGI / Tapo** (`443`/`2020`) và **ONVIF Đa Hãng** (`80`).

> **Lưu ý:** hỗ trợ **Dahua / KBVision / Imou** (cổng DVRIP `37777`/`8888`,
> hoạt động không cần mở HTTP cổng `80`), **Hikvision / EZVIZ** (HTTP ISAPI
> cổng `80` và giao thức cổng `8000`/`8443`, tự giữ nguyên cổng SDK/HTTP, MTU
> và địa chỉ MAC), **TVT / Secuvision** (cổng `80` — đầy đủ Ethernet/DNS/GW,
> cổng HTTP/HTTPS/RTSP/NetPort, UPnP, TVT P2P/NAT, Danh sách đen/trắng IP,
> ONVIF và Chính sách mật khẩu trên tài khoản Web Admin; tự động hỗ trợ
> Ethernet/DNS/GW và cổng HTTP/HTTPS/RTSP/MTU qua ONVIF trên tài khoản
> ONVIF/RTSP), **Xiongmai / XMEye** (cổng `34567`/`80` — đầy đủ `NetCommon`,
> `Upnp`, `RTSP`, XMEye/iCSee P2P Cloud, `NetIPFilter` và Wi-Fi trên camera
> không dây), **Seetong / Topsee** (TCP `8091`), **Tiandy** (`80`/`8081`),
> **Raysharp** (`80` — IP, cổng, UPnP, P2P, IPFilter), **Uniview / Uniarch**
> (`80` — IP, cổng, UPnP, EZCloud, IPFilter, Wi-Fi), **TP-Link VIGI / Tapo**
> (`443` — IP, Wi-Fi, bảo mật, Cloud; dự phòng ONVIF `2020`) và **ONVIF Đa
> Hãng** (`80` — IP/DNS/Gateway và cổng HTTP/HTTPS/RTSP/MTU).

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

### Quản lý Đám mây / P2P (Dahua, EZVIZ, TVT, XMEye, Seetong, Raysharp, Uniview EZCloud & TP-Link)

1. Cuộn xuống khung Đám mây / P2P tương ứng trong tab **Mạng** (**Dahua / Imou
   P2P Cloud**, **Đám mây EZVIZ / Hik-Connect**, **TVT P2P / NAT**, **XMEye /
   iCSee P2P Cloud**, **Seetong P2P Cloud**, **Raysharp P2P**, **Uniview
   EZCloud** hoặc **TP-Link Cloud**).
2. Xem trạng thái kết nối (**Online** / **Offline**), máy chủ đám mây đang dùng
   (ví dụ `Easy4ip` / `Imou`, `EZVIZ`, `NAT1_0` / `NAT2_0` của TVT, máy chủ NAT
   XMEye/iCSee hoặc `Seetong P2P`).
   - Trên **Xiongmai / XMEye**, công cụ hiển thị chính xác trạng thái **Online**
     kể cả trên các bản firmware trả về chuỗi trạng thái sai chính tả
     (`"Conneted"`).
3. Gạt tắt **Bật Cloud / P2P** nếu bạn muốn thiết bị chạy hoàn toàn trong mạng
   nội bộ (không gửi kết nối ra máy chủ đám mây), hoặc bật/tắt **Đồng bộ giờ
   Cloud** (`SyncTime`).
4. Với EZVIZ, **TVT P2P** hoặc Seetong P2P, mã xác thực / mật khẩu đám mây là
   trường ghi-một-chiều — hệ thống **không bao giờ đọc ngược mã bảo mật hay mật
   khẩu P2P** ra giao diện; để trống khi lưu sẽ giữ nguyên giá trị đang lưu
   trên thiết bị.
5. Bấm **Lưu cấu hình Cloud**.

### Chỉnh Cổng dịch vụ, MTU, UPnP/NAT, Wi-Fi & Bảo mật dịch vụ mạng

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
   - **TVT / Secuvision (cổng `80`)**: **Cổng HTTP** (`80`), **Cổng HTTPS**
     (`443`), **Cổng RTSP** (`554`), **NetPort / Data Port** (`6036`), **MTU**
     và công tắc **UPnP**. Với tài khoản chỉ có quyền ONVIF/RTSP, vẫn đổi được
     cổng HTTP/HTTPS/RTSP và MTU (mục UPnP/NetPort hiển thị huy hiệu **Giới hạn
     quyền**).
   - **Xiongmai / XMEye (cổng `34567` / `80`)**: **Cổng Sofia TCP** (`34567`),
     **Cổng HTTP** (`80`), **Cổng SSL**, **Cổng RTSP** (`554`), công tắc
     **UPnP** (`NetWork.Upnp`) và **MTU** (`XMeyeMTU` `576–1500`). Camera IP
     Xiongmai/iCSee có ăng-ten không dây còn hiển thị mục **Wi-Fi** (xem thêm
     [Cấu hình Wi-Fi](#help/wifi)); đầu ghi có dây TVT và Xiongmai tự ẩn mục
     Wi-Fi gọn gàng.
   - **Seetong / Topsee**: **Cổng RTSP** (`554`), **Cổng HTTP / ONVIF** (`80`),
     **Cổng điều khiển Seetong** (`8091`) và **MTU** (`576–1500`, mặc định
     `1470`). Hệ thống kiểm tra chặt định dạng IPv4 chuẩn và subnet mask liên
     tục trước khi gửi lệnh xuống camera.
   - **Tiandy (`80`/`8081`), Raysharp (`80`), Uniview (`80`), TP-Link VIGI /
     Tapo (`443`/`2020`) & ONVIF Đa Hãng (`80`)**: chỉnh cổng HTTP/HTTPS/RTSP,
     MTU và UPnP theo khả năng thiết bị (riêng **Uniview** và **TP-Link** hỗ
     trợ thêm **Wi-Fi** trên camera không dây — xem [Cấu hình
     Wi-Fi](#help/wifi); trên **ONVIF Đa Hãng**, các mục ngoài chuẩn ONVIF như
     UPnP/Cloud sẽ báo **"Thiết bị không hỗ trợ"** `501`).
3. Bấm **Lưu cổng & NAT**. Nếu bạn có thay đổi số cổng, hệ thống sẽ khuyến nghị
   **khởi động lại thiết bị** trong tab **Bảo trì** và cập nhật lại số cổng
   trong [Kho camera](#cameras).
4. Trong khung **Bảo mật dịch vụ mạng**:
   - **Dahua / KBVision / Imou**: bật/tắt **ONVIF**, **CGI**, **SSH**,
     **Telnet** và **Bộ lọc truy cập (AccessFilter)**.
   - **TVT / Secuvision**: bật/tắt **ONVIF**, chỉnh **Chính sách bảo mật mật
     khẩu (Password Security)**, **Danh sách đen / trắng IP (`Black/WhiteList`)**
     và bảo vệ ARP (tài khoản ONVIF-only chỉ xem một phần ở chế độ **Giới hạn
     quyền**; cần tài khoản Web Admin để lưu thay đổi).
   - **Xiongmai / XMEye**: quản lý tên thiết bị, tự đăng xuất và **Bộ lọc IP
     (`NetIPFilter` — Danh sách IP Tin cậy / Bị chặn)**.
   - **Raysharp, Uniview, Tiandy & TP-Link**: hỗ trợ bật/tắt dịch vụ và bộ lọc
     IP (`IPFilter`) / khóa đăng nhập sai theo model; **ONVIF Đa Hãng** đọc
     tên máy và trạng thái ONVIF ở chế độ chỉ xem (**Giới hạn quyền**).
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
- Với **TVT / Secuvision**, tài khoản Web Admin mở khóa đầy đủ mọi mục mạng,
  P2P/NAT và bảo mật trên cổng `80`; tài khoản chỉ có quyền ONVIF/RTSP vẫn đọc
  và đổi được IP/DHCP/Gateway/DNS và cổng HTTP/HTTPS/RTSP/MTU qua ONVIF, còn
  TVT P2P/NAT và lưu Bảo mật hiển thị thông báo giới hạn quyền (`403`) an toàn.
- Với **Xiongmai / XMEye**, địa chỉ IPv4 trong bảng `NetCommon` và danh sách
  `NetIPFilter` được công cụ tự động quy đổi sang định dạng hex Little-Endian
  của firmware. Trên camera Wi-Fi Xiongmai, mật khẩu Wi-Fi là trường
  ghi-một-chiều (không bao giờ trả ngược ra giao diện).
- Với **Seetong / Topsee**, mọi thao tác LAN IPv4/DHCP, Cổng dịch vụ, MTU và
  **Seetong P2P Cloud** chạy trực tiếp qua **TCP `8091`** — hoạt động ổn định
  ngay cả trên firmware `TR38Y51` đã tắt Web UI cổng `80`.
- Đổi **Cổng DVRIP / Sofia `34567` / SDK / Seetong `8091` / RTSP / HTTP** yêu
  cầu **khởi động lại thiết bị** để có hiệu lực; nhớ cập nhật lại cổng mới trong
  [Kho camera](#cameras) và hệ thống NVR/Shinobi.

## Sự cố thường gặp

- **Đổi IP xong mất kết nối camera** → dò lại IP mới của camera bằng
  [Quét LAN tìm camera](#help/quet-lan) (khi bạn đang cùng mạng LAN), hoặc dùng
  công cụ ConfigTool / SADP của hãng để tìm/đặt lại IP. Nếu vẫn không thấy,
  **reset cứng** camera về mặc định rồi cấu hình lại.
- **Đổi cổng DVRIP / Sofia / SDK / RTSP xong chưa thấy nhận cổng mới** → vào tab
  **Bảo trì** bấm **Khởi động lại**, chờ 30–60 giây rồi sửa lại số cổng trong
  [Kho camera](#cameras).
- **Mục TVT P2P/NAT hoặc Bảo mật hiện thông báo giới hạn quyền (`403`)** → đầu
  ghi TVT đang kết nối bằng tài khoản ONVIF/RTSP; đổi sang tài khoản quản trị
  Web (`admin`) trong [Kho camera](#cameras) để thao tác đầy đủ.
- **Lưu báo lỗi hoặc báo giới hạn quyền** → kiểm tra lại định dạng IP/Subnet
  mask/Gateway/DNS, giá trị MTU hợp lệ và quyền tài khoản `admin`.
- **DHCP bật rồi mà không biết IP mới** → dùng [Quét LAN](#help/quet-lan) hoặc
  xem danh sách thiết bị (DHCP client) trên router.
