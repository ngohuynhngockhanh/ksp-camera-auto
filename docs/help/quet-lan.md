---
id: quet-lan
title: "Quét LAN tìm camera"
section: scan
order: 10
keywords: [quét, quét mạng, scan, tìm cam, dò mạng, dò camera, onvif, sadp, dahua discover, seetong, topsee, tpsee, tpseecam, udp 3001, 8091, TR38Y22, TR38Y51, xiongmai, xmeye, icsee, vitacam, jftech, udp 34569, 34567, tvt, secuvision, nvms, nvms-9000, reqLogin, tp-link, tplink, vigi, tapo, udp 20002, 443, 2020, tiandy, raysharp, uniview, uniarch, longse, herospeed, oem, nmap, subnet, cidr, broadcast, lan, thêm vào kho]
ui: "#scan"
covers: ["/api/scan"]
related: [gioi-thieu, thu-mat-khau, kho-camera, tvt-nvms, xiongmai-dvrip, tiandy, raysharp, uniview, tplink-vigi-tapo, onvif-da-hang]
---
## Mục đích

Tự động tìm camera đang có trong mạng LAN thay vì phải gõ tay từng IP. Tab
**Quét mạng** chạy song song nhiều giao thức dò tìm UDP — **ONVIF
WS-Discovery** (bao gồm **Tiandy**, **Raysharp**, **Uniview / Uniarch** và các
dòng **ONVIF Đa Hãng / OEM** như Longse, HeroSpeed, Vantech, Questek, Hanwha,
Axis, Bosch), **Dahua DHDiscover**, **Hikvision SADP**, **Xiongmai / XMEye (UDP
`34569`)**, **Seetong / Topsee (UDP `3001`)** và **TP-Link VIGI / Tapo (UDP
`20002`)** — cùng tùy chọn quét bằng **nmap** (kèm thăm dò các cổng `80`, `443`,
`2020`, `3001` cho **TVT**, **Xiongmai**, **Seetong**, **Tiandy**, **Raysharp**,
**Uniview** và **TP-Link**) cho subnet đã route được nhưng không cùng LAN.

## Cách dùng

1. Mở tab [Quét mạng](#scan).
2. Chọn **Giao thức quét LAN** (mặc định **Tất cả** để chạy đồng thời ONVIF,
   Dahua, Hikvision SADP, **Xiongmai / XMEye UDP `34569`**, **Seetong / Topsee
   UDP `3001`** và **TP-Link VIGI / Tapo UDP `20002`**; hoặc chọn riêng từng
   hãng như **TP-Link VIGI / Tapo (UDP 20002)** — `method: "tplink"`, hay
   **Xiongmai / XMEye (UDP 34569)** — `method: "xiongmai"`), rồi bấm **Quét
   LAN**. Quá trình mất vài giây.
3. Xem bảng kết quả với các cột: **IP**, **Cổng**, **Hãng**, **Model**,
   **MAC**, **Nguồn** (phương thức tìm ra dòng này: `onvif` / `dahua` /
   `hikvision-sadp` / `xiongmai` / `seetong` / `tplink` / `nmap`), **Trạng
   thái**.
   - Các thiết bị Dahua OEM như **Lechange/LC** được chuẩn hóa thành Dahua và
     tự điền cổng DVRIP `37777`; khi thiết bị chỉ nghe `8888`, lần thử đăng nhập
     sẽ tự fallback sang cổng đó.
   - Các đầu ghi và camera **Xiongmai / XMEye / iCSee / Vitacam** được phát hiện
     trực tiếp qua giao thức **UDP `34569`** (`method: "xiongmai"`, nguồn
     `xiongmai`), tự điền hãng **Xiongmai** và cổng cấu hình mặc định
     **`34567`** (khi kết nối sẽ tự chuyển mạch sang HTTP CGI cổng `80` nếu đầu
     ghi yêu cầu bắt tay bảo mật RSA).
   - Các đầu ghi và camera **TVT / Secuvision (`NVMS-9000`)** được phát hiện qua
     ONVIF WS-Discovery hoặc bước thăm dò cổng `80` (**`POST /reqLogin`** không
     cần đăng nhập), tự động điền hãng **TVT** với cổng mặc định **`80`**.
   - Các camera **Seetong / Topsee** (như `TR38Y22-ONVIF-P2P`,
     `TR38Y51-ONVIF-P2P`, `TpseeCAM`) được phát hiện trực tiếp qua UDP **`3001`**
     (kèm mã phần cứng, Serial gốc và tên OSD) hoặc nhận diện qua ONVIF và tự
     động điền hãng **Seetong / Topsee** với cổng cấu hình mặc định **`8091`**.
   - Các camera và đầu ghi **TP-Link VIGI / Tapo** được phát hiện trực tiếp qua
     giao thức **UDP `20002`** (`method: "tplink"`, nguồn `tplink`), tự điền
     hãng **TP-Link** và cổng mặc định **`443`** (tự dự phòng ONVIF `:2020`).
   - Các thiết bị **Tiandy** (`TC-C*` / `TC-R*`), **Raysharp / Advantech /
     Lorex / Swann** và **Uniview / Uniarch** được nhận diện qua **ONVIF
     WS-Discovery** kèm thăm dò HTTP cổng `80` không cần mật khẩu, tự điền hãng
     tương ứng với cổng mặc định **`80`**.
   - Các thiết bị **OEM đa hãng** (Longse, HeroSpeed, Vantech, Questek, Hanwha,
     Axis, Bosch…) phản hồi **ONVIF WS-Discovery** nhưng không thuộc hãng riêng
     nào được tự gắn hãng **ONVIF Đa Hãng (`onvif`)**, cổng mặc định **`80`**.
4. Nếu camera ở subnet khác (route được nhưng không cùng LAN với máy chạy
   kspcam): nhập **Subnet (CIDR)**, ví dụ `192.168.1.0/24`, rồi bấm **Quét
   nmap**. Cách này dò các cổng cấu hình phổ biến (`80`, `443`, `2020`, `3001`,
   `8000`, `8091`, `34567`, `37777`, `37778`, `8888`):
   - Khi cổng **`80`** phản hồi nhận diện **NVMS-9000 (`/reqLogin`)**, công cụ
     tự gắn hãng **TVT** (cổng `80`).
   - Khi phát hiện cổng **`34567`** hoặc cổng `80` phản hồi `GetPreLoginInfo`,
     công cụ tự gắn hãng **Xiongmai** (cổng `34567` hoặc `80`).
   - Khi phát hiện cổng **`8091`** hoặc HTTP banner `Server: TpseeCAM`, công cụ
     tự gắn hãng **Seetong / Topsee** (cổng `8091`).
   - Khi phát hiện cổng **`443`** (HTTPS `stok`) hoặc **`2020`** (ONVIF
     Tapo/VIGI), công cụ tự gắn hãng **TP-Link** (cổng `443`).
   - Khi cổng **`3001`** mở cùng HTTP **`80`** (hoặc nhận diện Tiandy
     `conf.js` / `SessionCheck`), công cụ tự gắn hãng **Tiandy** (cổng `80`);
     cổng **`80`** phản hồi LAPI gắn **Uniview**, phản hồi `/API/Login/Range`
     gắn **Raysharp**.
5. Ở dòng muốn thêm, bấm **Thêm vào kho** — công cụ lưu trực tiếp IP, Cổng,
   Hãng và Model vào [Kho camera](#cameras), dùng **Tài khoản**/**Mật khẩu
   thử** đang nhập ở thẻ bên dưới. Nếu IP đã có trong kho (kể cả port cũ
   khác), bản ghi cũ được cập nhật thay vì tạo dòng trùng.
6. Có thể tick chọn nhiều dòng (checkbox đầu bảng, hoặc **Chọn tất cả**) để
   dùng cho [Thử mật khẩu hàng loạt](#help/thu-mat-khau).

## Lưu ý

- Quét LAN dùng UDP broadcast/multicast (bao gồm **Xiongmai UDP `34569`**,
  **Seetong UDP `3001`** và **TP-Link UDP `20002`**) nên chỉ thấy thiết bị
  **cùng mạng LAN/VLAN** với máy chạy kspcam — không xuyên NAT, không qua
  router. Camera ở xa (đã NAT) phải thêm thủ công ở Kho camera, hoặc dùng **Quét
  nmap** (dò TCP `80`, `443`, `2020`, `3001`, `34567`, `8091`…) nếu subnet đó
  reachable qua route.
- Quét **Xiongmai (UDP `34569`)** và **TP-Link (UDP `20002`)** cần cổng UDP
  tương ứng trên máy chạy kspcam không bị tường lửa chặn chiều nhận phản hồi.
- Quét nmap cần lệnh `nmap` có sẵn trong PATH của **máy chủ chạy kspcam**
  (không phải máy đang mở trình duyệt).
- Subnet cho nmap chỉ chấp nhận CIDR, một IP, hoặc khoảng đơn giản (ví dụ
  `192.168.1.0/24`, `10.0.0.5`, `192.168.1.1-254`) — không nhận cú pháp khác.

## Sự cố thường gặp

- Quét LAN không ra kết quả nào → camera có thể tắt tính năng discovery, hoặc
  máy chạy kspcam không cùng VLAN với camera; thử **Quét nmap** hoặc thêm cam
  thủ công ở [Kho camera](#help/kho-camera).
- Quét **Xiongmai / XMEye** bằng UDP `34569` trả về `0` thiết bị dù đầu ghi
  đang chạy → kiểm tra máy chạy kspcam có cùng VLAN với thiết bị và không có
  ứng dụng khác giữ độc quyền cổng UDP `34569`; hoặc dùng **Quét nmap** trên
  subnet (dò cổng `34567` / `80`).
- Đầu ghi **TVT / Secuvision** không hiện khi chỉ quét UDP → một số đầu ghi TVT
  tắt quảng bá ONVIF WS-Discovery; hãy dùng **Quét nmap** trên dải IP để công cụ
  tự nhận diện NVMS-9000 qua cổng `80` (`/reqLogin`).
- Camera **TP-Link VIGI / Tapo** không hiện khi quét UDP `20002` → kiểm tra máy
  chạy kspcam cùng VLAN và tường lửa không chặn UDP `20002`, hoặc dùng **Quét
  nmap** trên subnet để dò cổng `443` / `2020`.
- Quét nmap báo lỗi không tìm thấy nmap → cần cài `nmap` trên máy chủ chạy
  kspcam.
- Bấm **Quét nmap** không chạy, báo sai định dạng → subnet phải đúng dạng
  CIDR, ví dụ `192.168.1.0/24`.
- Thêm vào kho xong nhưng bấm **Dò** báo lỗi tài khoản/mật khẩu → quét chỉ
  tìm ra thiết bị chứ không biết tài khoản/mật khẩu; nhập đúng thông tin đăng
  nhập của camera đó, hoặc thử [Thử mật khẩu hàng loạt](#help/thu-mat-khau)
  trước khi thêm.
