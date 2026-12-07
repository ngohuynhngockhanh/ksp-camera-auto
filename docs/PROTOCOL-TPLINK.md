# Đặc Tả Giao Thức TP-Link VIGI & Tapo (`internal/tplink` — Dual-Plane `stok` JSON-RPC, ONVIF Fallback & UDP `20002`)

Tài liệu kỹ thuật chi tiết cho dòng camera IP **TP-Link Tapo** (`C1xx`, `C2xx`, `C3xx`, `C5xx`) cùng hệ **TP-Link VIGI IPC & NVR** (`VIGI C2xx/C3xx/C4xx/C5xx`, `NVR1004H`, `NVR1008H`, `NVR1016H`, `NVR2016H`), được triển khai **100% thuần Go (`CGO_ENABLED=0`)**, không phụ thuộc thư viện C/SDK ngoài và chỉ dùng các gói mật mã tiêu chuẩn của Go (`crypto/aes`, `crypto/cipher`, `crypto/sha256`, `crypto/md5`, `crypto/tls`, `hash/crc32`) trong package `internal/tplink`.

Xem thêm tài liệu tham chiếu REST/Interface đầy đủ cho 35 giao diện chuẩn tại [TPLINK-VIGI-TAPO-API.md](TPLINK-VIGI-TAPO-API.md). Các đặc tả hãng khác cùng hệ thống: [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md), [PROTOCOL-HIKVISION.md](PROTOCOL-HIKVISION.md), [PROTOCOL-TVT.md](PROTOCOL-TVT.md), [PROTOCOL-SEETONG.md](PROTOCOL-SEETONG.md).

---

## 1. Kiến Trúc Hai Tầng (Dual-Plane `PlaneStok` → `PlaneONVIF`)

`internal/tplink.Client` tự động thương lượng tầng điều khiển tối ưu cho từng thiết bị mà không cần cấu hình thủ công:

| Thuộc tính | Tầng 1 — Native `stok` JSON-RPC (`PlaneStok`) | Tầng 2 — ONVIF Profile S/T/G (`PlaneONVIF`) |
|---|---|---|
| **Cổng mặc định** | HTTPS **`:443`** (tự chuyển HTTP nếu cổng trả plain-HTTP, hoặc HTTP **`:80`**) | HTTP **`:2020`** (Tapo / VIGI) → tự fallback **`:80`** |
| **Phạm vi hỗ trợ** | Toàn bộ Tapo C1xx–C5xx, VIGI IPC, VIGI NVR1004H–NVR2016H | Tapo bật Camera Account (cổng `2020`), firmware cloud-locked, VIGI ONVIF-only |
| **Xác thực** | Tự thương lượng **Gen v3** (`encrypt_type: "3"`, SHA-256 + AES-128-CBC `securePassthrough`) → fallback **Gen Legacy MD5** (`hashed: true`) | `WS-UsernameToken` SHA-1 `PasswordDigest` tự đồng bộ lệch đồng hồ qua `GetSystemDateAndTime` |
| **Điều kiện kích hoạt** | Thử mặc định đầu tiên (trừ khi cấu hình trực tiếp cổng `2020`) | Tự kích hoạt khi cổng `2020`, lỗi TLS/HTTP `403`/`404`, `encrypt_type` không hỗ trợ, hoặc `-40401` (dùng Camera Account thay vì mật khẩu cloud). **KHÔNG kích hoạt khi `-40404`/`-40407` (khóa tài khoản)** |
| **Khả năng mở rộng** | Hỗ trợ đơn lệnh (`get`/`set`/`do`) và gom lô (`multipleRequest`) | Giao diện `ONVIFBackend` sạch kèm `RegisterONVIFBackendFactory(...)` + backend SOAP thuần Go tích hợp sẵn |

### 1.1 Tương Thích TLS 1.2 & Proxy Outbound

- Mọi kết nối HTTPS/HTTP của `Client` đi qua `proxy.HTTPTransportWithTimeout(nil, timeout)` và hỗ trợ `SetDialContext(dialFn)` (đồng bộ cả Plane 1 và Plane 2 `ONVIFBackend`).
- Cấu hình TLS sử dụng `MinVersion: tls.VersionTLS12`, `InsecureSkipVerify: true` (chứng chỉ tự ký nội bộ trên camera) và **bật đầy đủ cả bộ mật mã chuẩn lẫn các bộ RSA/AES-CBC/GCM TLS 1.2 cổ điển** (`TLS_RSA_WITH_AES_128_CBC_SHA`, `TLS_RSA_WITH_AES_256_CBC_SHA`, `TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA`, v.v.) để bắt tay mượt mà với ngăn xếp OpenSSL cũ trên Tapo C200/C310.

---

## 2. Xác Thực Tầng 1 (`stok` Gen v3 SHA-256/AES-128-CBC & Legacy MD5)

### 2.1 Thế Hệ v3 (`encrypt_type: "3"` — `internal/tplink/crypto.go`)

1. **Sinh `cnonce`**: 8 byte ngẫu nhiên từ `crypto/rand` mã hóa thành chuỗi 16 ký tự hex viết hoa (`GenerateCNonce`).
2. **Bước 1 — Xin Challenge (`POST /`)**:
   ```json
   {
     "method": "login",
     "params": {
       "cnonce": "<16-char UPPER HEX>",
       "encrypt_type": "3",
       "username": "admin"
     }
   }
   ```
   Thiết bị phản hồi `error_code: -40413` kèm `result.data.nonce` và `result.data.encrypt_type: ["3"]`.
3. **Bước 2 — Tính `digest_passwd` & Đăng Nhập (`POST /`)**:
   - `hashedPwd = UPPER(HEX(SHA256(credential)))`
   - `digest_passwd = UPPER(HEX(SHA256(hashedPwd + cnonce + nonce))) + cnonce + nonce`
   ```json
   {
     "method": "login",
     "params": {
       "cnonce": "<cnonce>",
       "digest_passwd": "<digest_passwd>",
       "encrypt_type": "3",
       "username": "admin"
     }
   }
   ```
   Thành công trả `error_code: 0`, `result.stok`, và `result.start_seq`.
4. **Sinh Khóa Phiên AES-128-CBC (`DeriveSessionKeysV3`)**:
   - `hashedKey = UPPER(HEX(SHA256(hashedPwd + cnonce + nonce)))`
   - `lsk = SHA256("lsk" + cnonce + nonce + hashedKey)[0:16]` (16 byte khóa AES-128)
   - `ivb = SHA256("ivb" + cnonce + nonce + hashedKey)[0:16]` (16 byte IV CBC)
5. **Bọc Lệnh `securePassthrough` (`POST /stok=<stok>/ds`)**:
   - Mã hóa JSON lệnh bằng **AES-128-CBC + PKCS#7** với `(lsk, ivb)` rồi mã hóa Base64 (`EncryptAES128CBCBase64`).
   - Thân HTTP:
     ```json
     {
       "method": "securePassthrough",
       "params": {
         "request": "<base64-ciphertext>"
       }
     }
     ```
   - Header bắt buộc:
     - `Seq: <seq++>` (tăng đơn điệu theo từng yêu cầu dưới mutex, an toàn đa luồng)
     - `Tapo_tag: UPPER(HEX(SHA256(UPPER(HEX(SHA256(hashedPwd + cnonce))) + wireBody + Seq)))`
   - Giải mã phản hồi `result.response` đối xứng bằng `DecryptAES128CBCBase64(lsk, ivb, ...)` (có kiểm tra PKCS#7 hằng thời gian và hỗ trợ giải đệm byte `\x00` trên một số firmware cũ).

### 2.2 Thế Hệ Legacy MD5 (`hashed: true`)

Khi bước 1 không trả `nonce` cho `encrypt_type: "3"` (ví dụ firmware VIGI/Tapo đời cũ trả `-40106` hoặc chỉ quảng bá `encrypt_type: ["1"]`/`["2"]`), client tự động chuyển sang đăng nhập MD5:

```json
{
  "method": "login",
  "params": {
    "hashed": true,
    "username": "admin",
    "password": "<UPPER(HEX(MD5(credential)))>"
  }
}
```

Sau khi nhận `result.stok`, mọi yêu cầu `POST /stok=<stok>/ds` gửi JSON trực tiếp không cần bọc `securePassthrough`.

### 2.3 Bảng Ánh Xạ Mã Lỗi `error_code` & Tự Động Đăng Nhập Lại

| `error_code` | Ý nghĩa | Sentinel `internal/tplink` | Hành vi trong `Client` |
|---|---|---|---|
| `0` | Thành công | `nil` | Giải mã kết quả |
| `-40401` | `stok` hết hạn hoặc sai thông tin đăng nhập | `ErrSessionExpired` / `ErrAuthFailed` | Nếu đang dùng `stok` đã lưu: tự đăng nhập lại **đúng 1 lần** (`reloginOnce`). Nếu đăng nhập mới thất bại: trả `ErrAuthFailed` (kích hoạt fallback Plane 2 ONVIF) |
| `-40413` | Yêu cầu bắt tay challenge mới | `ErrSessionExpired` / `ErrAuthFailed` | Tự đăng nhập lại **đúng 1 lần** khi xảy ra giữa phiên `/ds` |
| `-40404`, `-40407` | Tài khoản bị khóa tạm thời (quá số lần sai) | `ErrAccountLocked` | **Dừng ngay lập tức** — tuyệt đối không lặp retry, không fallback ONVIF |
| `-40402`, `-40403` | Không đủ quyền thực thi | `ErrAuthorityDenied` | Ánh xạ sang `camera.ErrAuthorityDenied` (HTTP `403`) |
| `-40101`, `-40201` | Tham số sai định dạng / ngoài biên | `ErrInvalidParam` | Ánh xạ sang `camera.ErrInvalidParam` (HTTP `400`) |
| `-40210`, `-40209`, `-40106` | Module / lệnh không được firmware hỗ trợ | `ErrUnsupported` | Ánh xạ sang `camera.ErrUnsupported` (HTTP `501`) |

---

## 3. Ma Trận Module `/stok=<token>/ds` (Tapo & VIGI IPC/NVR)

| Nhóm chức năng | Module `/ds` | Section / Action chính | Ghi chú triển khai |
|---|---|---|---|
| **Định danh & Hệ thống** | `device_info`, `system` | `basic_info`, `sys`, `do: reboot` | Tự nhận diện VIGI NVR qua tiền tố/loại `NVR` |
| **Mã hóa Video & Giới hạn** | `video`, `video_capability` | `main`, `minor` (`resolution`, `frame_rate`, `bitrate`, `bitrate_type`, `encode_type`, `smart_codec`, `gop`) | Hỗ trợ giải mã `frame_rate` dạng số nguyên `"20"` và phân số `"65536/20"` |
| **Hình ảnh / ISP** | `image` | `common` (`luma`, `contrast`, `chroma`, `sharpness`, `hue`, `wb_type`, `antiflicker`, `dnr_*`), `switch` (`flip_type`, `mirror_type`, `wdr`, `hlc`, `blc`, `day_night_mode`, `smart_ir`) | Dải màu chuẩn `0..100` |
| **OSD & Vùng che riêng tư** | `osd`, `cover` | `logo`, `date`, `week`, `font`, `label_info_1..3`; `cover.region_info` | Quy đổi hai chiều tọa độ TP-Link `0..10000` ↔ chuẩn `704×576` (tối đa 4 vùng che) |
| **Màn trập & Tự bám mục tiêu** | `lens_mask`, `target_track` | `lens_mask_info.enabled`, `target_track_info.enabled` | Ánh xạ trực tiếp sang `camera.ImouPTZExtrasManager` cho Tapo C200/C210/C520WS & VIGI C540 |
| **Âm thanh** | `audio_config` | `microphone` (`volume`, `mute`, `noise_cancelling`, `encode_type`, `sampling_rate`), `speaker` (`volume`, `mute`) | Chuẩn hóa `G711alaw` ↔ `G.711A`, `G711ulaw` ↔ `G.711U`, `AAC` |
| **Chuyển động & AI SMD** | `motion_detection`, `people_detection`, `vehicle_detection`, `pet_detection` | `motion_det` + `region_info`; `detection` | Quy đổi vùng `0..10000` ↔ lưới chuẩn `18×22`; hỗ trợ Người / Phương tiện / Thú cưng |
| **Răn đe chủ động** | `msg_alarm`, `white_lamp_config`, `led` | `chn1_msg_alarm_info`, `do: manual_msg_alarm` (`start`/`stop`), `white_lamp_config.status` | Điều khiển còi hú và đèn trợ sáng/chớp cảnh báo |
| **Mạng, Cổng, Wi-Fi, Cloud** | `network`, `wlan`, `cloud_config` | `wan`, `dhcp`, `rtsp`, `onvif`, `upnp`, `http`, `https`; `sta_info`, `ap_list`, `do: scan_ap_list`; `device_status`, `cloud_info` | Kiểm tra IPv4 nghiêm ngặt; **tuyệt đối không trả PSK Wi-Fi hay bí mật Cloud** |
| **Thời gian, NTP, DST, AutoReboot** | `system`, `auto_reboot` | `clock_status`, `basic`, `dst`; `auto_reboot.common` | Đồng bộ múi giờ UTC, NTP, quy tắc DST, hẹn giờ tự khởi động lại |
| **Lưu trữ, S.M.A.R.T., Lịch ghi & VOD** | `harddisk_manage`, `record_plan`, `playback` | `hd_info`, `smart_info`, `harddisk.loop`, `do: format_hd`; `chn<N>_channel`; `do: search_video_with_utc` | Ngưỡng cảnh báo nhiệt độ `<55°C` tốt / `55–59°C` cảnh báo / `>=60°C` nguy hiểm |
| **PTZ & Điểm đặt trước** | `motor`, `preset` | `do: move`, `lens_zoom`, `stop`; `preset`, `do: goto_preset`, `set_preset`, `remove_preset` | Đọc được cả định dạng mảng song song (`id[]`/`name[]`/`position_pan[]`) lẫn `preset_list[]` |
| **Quản lý kênh VIGI NVR** | `chmng` | `chmng_info`, `channel_list`, `do: discover_device`, `add_channel`, `edit_channel`, `delete_channel` | Danh sách kênh được làm sạch **0 mật khẩu** |
| **Tài khoản, Nhật ký, Bảo mật, Sao lưu** | `user_management`, `syslog`, `security`, `system` | `user_list`, `third_account`, `do: change_admin_password`/`add_user`/`del_user`; `get_log_list`; `login_lock`/`ip_filter`; `backup`/`soft_reset` | Sao lưu chỉ trả SHA-256 + kích thước; khôi phục chỉ cho phép `soft_reset` giữ nguyên mạng |

---

## 4. Khám Phá Thiết Bị LAN (`UDP 20002` & `ProbeStokHTTPS`) và Đường Dẫn RTSP

### 4.1 Khung Nhị Phân UDP `20002` (`internal/tplink/discovery.go`)

Tapo & VIGI phản hồi gói quảng bá UDP tới cổng **`20002`** bằng khung nhị phân đầu 16 byte big-endian theo sau là chuỗi JSON:

```
 0               4       6       8              12              16
+---------------+-------+-------+---------------+---------------+-------------------+
| Magic (4B BE) | Len   | Flags | TxID (4B BE)  | CRC32 (4B BE) | JSON Payload ...  |
| 0x02000001    | (2B)  | (2B)  |               | IEEE (salted) |                   |
+---------------+-------+-------+---------------+---------------+-------------------+
```

- **Tính CRC32**: Khi đóng gói (`BuildUDP20002Packet`), điền hằng muối `0x5A6B7C8D` vào 4 byte `[12:16]`, tính `crc32.ChecksumIEEE(packet)` rồi ghi kết quả đè vào `[12:16]`. Khi giải mã (`ParseUDP20002Packet`), chấp nhận cả biến thể muối `0x5A6B7C8D` lẫn biến thể điền `0x00000000` trên một số model VIGI.
- **Trích xuất JSON**: Đọc `device_model`, `device_type`, `ip`, `mac`, `sw_version`, `hw_version`, `device_id` và tự gán cờ `IsNVR`.

### 4.2 Nhận Diện Nhanh HTTPS `stok` (`ProbeStokHTTPS`)

Gửi yêu cầu không cần mật khẩu `POST https://<host>:443/` với thân `{"method":"login","params":{"encrypt_type":"3","username":"admin"}}`. Nếu nhận phản hồi JSON có trường `error_code` thuộc nhóm mã đặc trưng (`-40413`, `-40401`, `-40404`, `-40407`, `-40101`, `-40106`, `-40210`), xác nhận thiết bị là TP-Link Tapo/VIGI và trích xuất danh sách `encrypt_type` cùng sự hiện diện của `nonce`.

### 4.3 Quy Ước Đường Dẫn RTSP & Bảo Vệ Zero-CPU Audio

- **Tapo / VIGI IPC (độc lập)**:
  - Luồng chính (`stream=0`): `rtsp://<user>:<pass>@<host>:554/stream1`
  - Luồng phụ (`stream=1`): `rtsp://<user>:<pass>@<host>:554/stream2`
- **VIGI NVR (đa kênh `1-based`)**:
  - Luồng chính (`stream=0`): `rtsp://<user>:<pass>@<host>:554/live/<ch1>/1/avm`
  - Luồng phụ (`stream=1`): `rtsp://<user>:<pass>@<host>:554/live/<ch1>/2/avm`
  - Hỗ trợ bóc kênh tương thích ngược `/ch<N>/stream1` và `/ch<N>/stream2` khi nhập cấu hình (`ParseChannelFromRTSP`).
- **Phát lại lưu trữ VIGI NVR (`BuildRTSPPlaybackURL`)**:
  - `rtsp://<user>:<pass>@<host>:554/replay/<ch1>/<1|2>/avm?starttime=YYYYMMDDtHHMMSSz&endtime=YYYYMMDDtHHMMSSz` (UTC)
  - Xuất MP4 nhanh (`StreamPlaybackFast`) và MKV gốc (`StreamNative`) qua `internal/mediaexport` theo cơ chế copy luồng 0% CPU.
- **Chuẩn âm thanh RTSP**: Tapo/VIGI mặc định phát âm thanh `G.711A`/`G.711U` 8 kHz qua RTSP; khi đồng bộ cấu hình ghi hình cần giữ chế độ không chuyển mã âm thanh (`acodec = "no"`) để bảo toàn 0% CPU.

---

## 5. Bất Biến Bảo Mật & An Toàn Vận Hành

1. **Không rò rỉ thông tin nhạy cảm**:
   - Mật khẩu thô, mã `stok`, khóa phiên `lsk`/`ivb`, PSK Wi-Fi và thông tin xác thực Cloud **không bao giờ** xuất hiện trong log, thông báo lỗi, hay JSON trả về.
   - `Client.Close()` chủ động ghi đè byte `0` lên bộ nhớ `lsk`/`ivb` (`ZeroBytes`) và xóa sạch `stok`/`hashedPwd`.
   - Mọi thông báo lỗi mạng tự động che `stok` thành `/stok=***/ds`.
2. **Bảo vệ chống xóa dữ liệu ngoài ý muốn**:
   - `RestoreConfigSafe` chỉ gửi yêu cầu `soft_reset` kèm `preserve_network: true`. Nếu firmware không hỗ trợ khôi phục mềm giữ cấu hình mạng, trả về `ErrUnsupported` — tuyệt đối không phát lệnh xóa trắng cài đặt gốc.
   - `FormatStorage` bắt buộc nhận `diskID` tường minh, từ chối chuỗi rỗng bằng `ErrInvalidParam`.
3. **Bảo vệ chống khóa tài khoản**:
   - Khi nhận mã `-40404` hoặc `-40407` (`ErrAccountLocked`), `Client` dừng ngay lập tức, không tự retry và không kích hoạt probe ONVIF phụ gây kéo dài thời gian khóa.
