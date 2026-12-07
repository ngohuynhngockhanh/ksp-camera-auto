---
id: mang-ip-tinh
title: "Mạng IP tĩnh, Cổng dịch vụ, UPnP & Đám mây EZVIZ"
section: dahua
order: 20
keywords: [mạng, IP tĩnh, đổi IP, IP, DHCP, gateway, cổng vào, DNS, subnet, subnet mask, địa chỉ IP, interface, đổi địa chỉ, cấu hình mạng, cổng RTSP, cổng HTTP, cổng SDK, MTU, UPnP, NAT, đám mây EZVIZ, Hik-Connect, tắt cloud, mạng nội bộ, hikvision, ezviz]
ui: "#cameras"
covers: ["/api/network", "/api/network-advanced", "/api/ezviz-cloud", "/api/network/traffic/interfaces", "/api/network/traffic/snapshot", "/api/network/traffic/stream"]
related: [kho-camera, wifi, bao-tri-thiet-bi, loi-thuong-gap]
---
## Mục đích

Đọc và đổi **cấu hình mạng của chính camera**: bật/tắt **DHCP**, đặt **IP
tĩnh**, **subnet mask**, **gateway**, **DNS**; đồng thời trên **Hikvision /
EZVIZ (cổng `8000`/`8443`)** hỗ trợ chỉnh **Cổng dịch vụ (RTSP/HTTP/SDK)**,
**MTU**, **UPnP/NAT** và bật/tắt **Đám mây EZVIZ / Hik-Connect** cho mô hình
mạng nội bộ (LAN-only).

> **Lưu ý:** hỗ trợ **Dahua/KBVision** (cổng DVRIP `37777`/`8888`),
> **Hikvision/EZVIZ** (HTTP ISAPI cổng `80` và giao thức cổng `8000`/`8443`,
> tự giữ nguyên cổng SDK/HTTP, MTU và địa chỉ MAC), **Tiandy**, **Raysharp**
> và **Xiongmai**. Các hãng chưa hỗ trợ (như TVT) sẽ khoá tab **Mạng**.

## Cách dùng

### Đổi IP tĩnh / DHCP

1. Mở tab [Kho camera](#cameras), bấm vào camera cần đổi để mở trang chi tiết,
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

### Quản lý Đám mây EZVIZ / Hik-Connect (Hikvision/EZVIZ)

1. Cuộn xuống khung **Đám mây EZVIZ / Hik-Connect** trong tab **Mạng**.
2. Xem trạng thái kết nối (**Online** / **Offline**), máy chủ đám mây đang dùng
   và trạng thái mã xác thực.
3. Gạt tắt **Bật Cloud** nếu bạn muốn camera chạy hoàn toàn trong mạng nội bộ
   (không gửi kết nối ra máy chủ đám mây), hoặc bật/tắt **Đồng bộ giờ Cloud**.
4. Nếu cần cập nhật mã xác thực mới, nhập vào ô ghi-một-chiều (mã cũ không bao
   giờ bị đọc ngược ra giao diện), rồi bấm **Lưu cấu hình Cloud**.

### Chỉnh cổng dịch vụ, MTU & UPnP/NAT (Hikvision/EZVIZ)

1. Cuộn xuống khung **Cổng dịch vụ, MTU & UPnP/NAT** trong tab **Mạng**.
2. Kiểm tra hoặc điều chỉnh **Cổng RTSP** (mặc định `554`), **Cổng HTTP**
   (mặc định `80`), **Cổng SDK** (mặc định `8000`), **MTU** (`500–9676`, mặc
   định `1500`) và 2 công tắc **UPnP** / **NAT**.
3. Bấm **Lưu cổng & NAT**. Nếu bạn có thay đổi số cổng, hãy **khởi động lại
   camera** trong tab **Bảo trì** và cập nhật lại số cổng trong [Kho camera](#cameras).

## Lưu ý

> **Lưu ý:** đổi IP/gateway/subnet hoặc số cổng **SAI có thể khiến camera biến
> mất khỏi mạng** — không xem hình, không cấu hình được từ xa nữa. Trước khi
> lưu, hãy chắc chắn:
> - IP mới nằm **cùng lớp mạng** với router (ví dụ router `192.168.1.1` thì IP
>   camera nên là `192.168.1.x`).
> - **Gateway** đúng bằng IP của router và **Subnet mask** hợp lệ (thường là
>   `255.255.255.0`).
> - IP mới **không trùng** với thiết bị khác đang chạy.

- Sau khi đổi IP thành công, camera **đổi địa chỉ ngay** (hoặc tự khởi động lại
  nhanh). Bạn phải vào [Kho camera](#cameras), **sửa lại host/cổng** của mục
  này thành IP mới thì mới kết nối lại được.
- Với **Hikvision/EZVIZ** kết nối cổng `8000`/`8443`, mọi thao tác mạng, cổng,
  UPnP và Cloud chạy trực tiếp qua cổng `8000`/`8443` (mã hóa AES-128 khi thiết
  bị yêu cầu), không cần mở HTTP cổng `80`.
- Đổi **Cổng RTSP / HTTP / SDK** yêu cầu **khởi động lại camera** để có hiệu
  lực; nhớ giữ nguyên hoặc cập nhật lại cổng mới trong hệ thống NVR/Shinobi.
- Với **Dahua/KBVision**, thẻ Mạng chạy qua **cổng cấu hình DVRIP** (`37777`
  hoặc `8888`).

## Sự cố thường gặp

- **Đổi IP xong mất kết nối camera** → dò lại IP mới của camera bằng
  [Quét LAN tìm camera](#help/quet-lan) (khi bạn đang cùng mạng LAN), hoặc dùng
  công cụ ConfigTool / SADP của hãng để tìm/đặt lại IP. Nếu vẫn không thấy,
  **reset cứng** camera về mặc định rồi cấu hình lại.
- **Đổi cổng SDK/RTSP xong chưa thấy nhận cổng mới** → vào tab **Bảo trì** bấm
  **Khởi động lại**, chờ 30–60 giây rồi sửa lại số cổng trong [Kho camera](#cameras).
- **Không mở được tab Mạng** → camera thuộc hãng chưa hỗ trợ (ví dụ TVT), hoặc
  khai báo sai hãng trong kho.
- **Lưu báo lỗi** → kiểm tra lại định dạng IP/Subnet mask/Gateway/DNS, giá trị
  MTU (`500–9676`), cổng cấu hình và quyền tài khoản admin.
- **DHCP bật rồi mà không biết IP mới** → dùng [Quét LAN](#help/quet-lan) hoặc
  xem danh sách thiết bị (DHCP client) trên router.
