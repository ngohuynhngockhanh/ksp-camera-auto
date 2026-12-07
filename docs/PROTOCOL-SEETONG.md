# Đặc Tả Giao Thức Seetong / Topsee (`internal/seetong` — TCP 8091 Binary-Framed XML, UDP 3001 & RTSP)

Tài liệu kỹ thuật chi tiết cho dòng Camera IP **Seetong / Topsee (`TpseeCAM`)** được triển khai thuần Go (`CGO_ENABLED=0`, không phụ thuộc thư viện ngoài) trong package `internal/seetong`. Toàn bộ mã lệnh và cấu trúc gói tin đã được xác minh thực địa (read-only) trên hai thế hệ phần cứng phổ biến: **`TR38Y22` (Novatek NT9856x)** và **`TR38Y51` (HiSilicon Hi3516CV610)**.

Để xem tài liệu REST API, bộ công cụ MCP, ma trận khả năng `vendor: "seetong"`, tích hợp Shinobi NVR và quy trình vận hành Web UI, xem thêm [SEETONG-CONFIG-API.md](SEETONG-CONFIG-API.md). Các đặc tả giao thức hãng khác trong cùng hệ thống: [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md), [PROTOCOL-HIKVISION.md](PROTOCOL-HIKVISION.md).

---

## 1. Ma Trận Phần Cứng & Firmware (`TR38Y22` vs `TR38Y51`)

| Thuộc tính | Thế hệ A: `TR38Y22-ONVIF-P2P` | Thế hệ B: `TR38Y51-ONVIF-P2P` |
|---|---|---|
| **SoC / Kernel** | **Novatek NT9856x** (`NT9856X_TR38Y22_`, Linux `4.19.91 armv7l`) | **HiSilicon Hi3516CV610** (`HI3516CV610_TR38Y51_`, Linux `5.10.221 armv7l`) |
| **Firmware xác minh** | `V1.0.1.203 build 2024-03-04 17:59:14` | `V1.0.3.201 build 2025-09-29 19:14:30` |
| **Serial gốc (`CTRL 1019` / UDP 3001)** | 16 ký tự hex (vd. `0C02AFE9E70D3AD4`), có `DevID` P2P | 16 ký tự hex (vd. `0CCCE5AAAA853ED4`), `DevID` có thể có hoặc rỗng |
| **Cổng mở** | TCP **`80, 554, 8080, 8091`** · UDP **`3001`** (Topsee), **`3702`** (ONVIF) | Giống hệt (`80, 554, 8080, 8091` TCP; `3001, 3702` UDP) |
| **HTTP `:80` / `:8080` Banner** | `Server: TpseeCAM` (`:8080` ActiveX shell; `:80/onvif/*` là `gSOAP/2.8`) | `Server: TpseeCAM` (`:80/` & `:8080/` trả `404` do đã lược bỏ Web UI; `:80/onvif/*` vẫn phục vụ `gSOAP/2.8`) |
| **Luồng Video (`GET 501` / `CTRL 1031`)** | Main: `2560X1440`/`2304X1296` tối đa **`7–20 FPS`**, `1080P`/`960P`/`720P` tối đa **`7–30 FPS`** (`100..8000 Kbps`)<br>Sub: `D1`/`448P`/`VGA`/`640X360`/`CIF` (`7–30 FPS`, `50..2000 Kbps`) | Main: `2560X1440`/`2304X1296`/`1080P`/`960P`/`720P` tối đa **`7–25 FPS`** trên mọi độ phân giải (`100..8000 Kbps`)<br>Sub: `448P`/`VGA`/`640X360`/`CIF` (không có `D1`, `7–25 FPS`, `50..2000 Kbps`) |
| **Codec Video** | `H264`, `H265`, `H265+` (`H265plus` / `H265subplus`) | `H264`, `H265`, `H265+` |
| **Âm thanh (`GET 502` / `CTRL 1031`)** | Chỉ hỗ trợ **`G.711` (PCMU 8 kHz, mono, 64 kbps)** — không có AAC | Giống hệt (**`G.711` PCMU 8 kHz**, không có AAC) |
| **ISP nâng cao (`GET 501`)** | Có `<Capture>` + **`<LightConfig>`** + **`<AdvacedMediaConfig>`** (`AEConfig`, `ExposureConfig`, `AWBConfig`, `DRCConfig`, `DenoiseConfig`, `ColorStyle`, `LDCConfig`, `StarlightConfig`, `DefogConfig`, `DoubleLight`) | Chỉ có `<Capture>` chuẩn (`Brightness..Sharpness`, Flip/Rotation, TNF/SNF, LDC, IR-Cut, LightBoard) |
| **Lưu trữ cục bộ (SD/NVR)** | **Không hỗ trợ** (`NO_LOCAL_STOARGE`, `no_record`, `CTRL 1014` → `Msg_flag="-1"`) | **Không hỗ trợ** (`NO_LOCAL_STOARGE`, `no_record`, `CTRL 1014` → `Msg_flag="-1"`) |
| **Chụp ảnh tĩnh HTTP/8091** | **Không hỗ trợ** (`no_picture_capture`; dùng RTSP `/mpeg4cif` → `/mpeg4`) | **Không hỗ trợ** (`no_picture_capture`; dùng RTSP `/mpeg4cif` → `/mpeg4`) |

> **Lưu ý ONVIF vs TCP 8091:** Dịch vụ ONVIF Media1 trên `:80/onvif/media` báo sai `<tt:Encoding>H264</tt:Encoding>` ngay cả khi camera đang phát `H265` (chỉ `/onvif/media2` báo đúng). Giao thức gốc **TCP `8091`** là mặt phẳng điều khiển chính (1 socket duy nhất, lộ đầy đủ `H265+`, Flip/Rotation, Audio volume, P2P, Auto-Reboot, MTU/Ports, nhiệt độ SoC `TSENSOR`, thời gian chạy `MAX_UPTIME`, và Serial gốc).

---

## 2. Đóng Khung Nhị Phân Trên TCP `8091` (`codec.go`)

Mọi khung điều khiển gửi/nhận trên cổng TCP **`8091`** (`comm_server`) dùng tiêu đề nhị phân cố định **8 byte**:

```text
 0      1      2      3      4      5      6      7      8 ... (8 + Length - 1)
+------+------+------+------+------+------+------+------+----------------------+
| 0x58 | 0x91 | 0x58 | 0x51 |   Length (uint32-LE)      |  XML Payload (GB2312)|
+------+------+------+------+------+------+------+------+----------------------+
```

- **Plain XML Magic (`58 91 58 51`)**: Toàn bộ khung `USER_AUTH_MESSAGE`, `SYSTEM_CONFIG_GET_MESSAGE`, `SYSTEM_CONFIG_SET_MESSAGE`, `SYSTEM_CONTROL_MESSAGE`, `PTZ_CONTROL_MESSAGE`, `ALARM_MESSAGE`, `ALARM_REPORT_MESSAGE`, `AUXPTZ_HEARTBEAT_MESSAGE`.
- **Encrypted/Compressed TPE Magic (`57 81 59 52`)**: Xuất hiện ở phản hồi tải tệp (`CTRL 1023`). `ReadFrame` phân loại và trả về lỗi định kiểu **`ErrEncryptedFrame`** (không crash, không làm lệch ranh giới khung; `Client` tự đóng/reset socket).
- **Giới hạn an toàn**: Tối đa **`4 MiB`** (`MaxFrameSize = 4 << 20`), vượt ngưỡng trả `ErrFrameTooLarge`.
- **Vỏ XML chuẩn (`<XML_TOPSEE>`)**:
  ```xml
  <XML_TOPSEE>
    <MESSAGE_HEADER Msg_type="..." Msg_code="..." Msg_channel="0" Msg_flag="0" Sessionid="..."/>
    <MESSAGE_BODY>...</MESSAGE_BODY>
  </XML_TOPSEE>
  ```
- **Tương thích `encoding="GB2312"` thuần Go**: Camera thường gắn `<?xml version="1.0" encoding="GB2312"?>`, kèm byte `0x00` cuối khung hoặc chuỗi tên/mô tả chứa byte GB2312 không phải UTF-8. `NewXMLDecoder` tự lọc NUL, thay thế chuỗi byte không hợp lệ sang `U+FFFD` và đăng ký `CharsetReader` thuần Go mà **không cần `golang.org/x/text`**.

---

## 3. Xác Thực & Các Điểm Dị Biệt Quan Trọng Trên Phần Cứng Thực Tế (`client.go`)

### 3.1 Xác thực (`USER_AUTH_MESSAGE`, `Msg_code="0"`)
- **Request:**
  ```xml
  <XML_TOPSEE>
    <MESSAGE_HEADER Msg_type="USER_AUTH_MESSAGE" Msg_code="0" Msg_channel="0" Msg_flag="0" Sessionid=""/>
    <MESSAGE_BODY>
      <USER_AUTH_PARAM Username="<user>" Password="<plain>" AuthMethod="1"/>
    </MESSAGE_BODY>
  </XML_TOPSEE>
  ```
- **Response thành công:**
  ```xml
  <USER_AUTH_RESPONSE Sessionid="<session_id>" Group="Administrator"/>
  ```
- Phản hồi có `Msg_flag < 0`, `Result="fail"` hoặc `Sessionid` rỗng được ánh xạ sang `ErrAuthFailed` (và **không** kích hoạt thử lại tự động).

### 3.2 Xen kẽ khung cảnh báo không yêu cầu (`Unsolicited Alarm Interleaving`)
Trên firmware thực tế (`TR38Y51` & `TR38Y22`), camera có thể chủ động đẩy khung:
- `ALARM_REPORT_MESSAGE` (`Msg_code="CMD_REPORT_ALARM"`), ví dụ:
  ```xml
  <ALARM_INFO Alarm_code="40" Alarm_data="HumanFormAlarmOn"/>
  ```
- `AUXPTZ_HEARTBEAT_MESSAGE`

**ngay cả TRƯỚC KHI trả về `USER_AUTH_RESPONSE`!**  
Do đó mọi vòng đọc trong `Client` (bao gồm bước đăng nhập) đều đi qua `recvUntilLocked(wantType, wantCode)` để bỏ qua `AUXPTZ_HEARTBEAT_MESSAGE` và thu thập/chuyển tiếp `ALARM_REPORT_MESSAGE` tới callback `SetAlarmHandler` (gọi ngoài `sync.Mutex` để chống deadlock).

### 3.3 Hành vi đơn phiên (`Single-Session comm_server`) & Tự động kết nối lại
- Tiến trình `comm_server` trên camera giữ slot phiên ngắn hạn sau khi socket đứt đột ngột; kết nối lại quá dày có thể bị từ chối cho đến khi phiên cũ hết hạn.
- `seetong.Client` dùng **một phiên TCP 8091 bền bỉ** (khởi tạo lười khi gọi RPC đầu tiên), tuần tự hóa qua `sync.Mutex`, đóng gọn khi gọi `Close()`, và chỉ tự động kết nối lại tối đa **1 lần** khi gặp `EOF` / `EPIPE` / `ECONNRESET` trên kết nối cũ.

---

## 4. Bảng Mã Lệnh `Msg_code` Đã Xác Minh

### 4.1 Đọc cấu hình (`SYSTEM_CONFIG_GET_MESSAGE`)

| `Msg_code` | Thành phần XML chính | Phương thức `internal/seetong` | Ghi chú |
|---|---|---|---|
| `200` | Toàn bộ cấu hình hệ thống | — | Gồm Time, Users, Misc, Maintain |
| `202` | `<TimeConfig>` (`<NTPConfig>`, `<DST>`) | `GetTimeConfig` | Kết hợp `CTRL 1048` để lấy giờ thực |
| `203` | `<UserConfig><Account .../></UserConfig>` | `GetUsers` | **Bắt buộc che mật khẩu** (chỉ xuất `HasPassword`) |
| `205` | `<MiscConfig Language="en_us"/>` | — | Cấu hình ngôn ngữ |
| `206` | `<MaintainConfig Enable Day Time/>` | `GetMaintain` | Lịch tự động khởi động lại (`Day="7"` = hằng ngày); firmware có thể đệm dấu cách kiểu `Time=" 0: 0: 0"` (được chuẩn hóa sang `"00:00:00"`) |
| `207` | `MAX_UPTIME`, `TSENSOR` | `GetUptimeTemp` | Thời gian hoạt động (giây) & nhiệt độ SoC (°C) |
| `300` / `305` | `<LANConfig>` | `GetNetworkConfig` | MAC, DHCP, IP, Netmask, Gateway, DNS1/2, MTU (`1470`) |
| `315` | `<P2PConfig Enable SyncTime User Passwd/>` | `GetP2PConfig` | **Tuyệt đối không lộ `Passwd` ra JSON** |
| `316` | `<GB28181>` | — | Cấu hình GB/T 28181 (nếu bật) |
| `500` | `<Video>` + `<Audio>` | `GetMediaConfig` | Tự fallback sang `501` + `502` nếu thiếu phần |
| `501` | `<Video>`: `<Encode>`, `<Capture>`, `<Overlay>`, `<Mask>`, `<LightConfig>`, `<AdvacedMediaConfig>` | `GetMediaConfig`, `GetPicture`, `GetOSD`, `GetPrivacyMask` | Chú ý chính tả firmware `<AdvacedMediaConfig>` (thiếu chữ `n`) |
| `502` | `<Audio>`: `<Capture>`, `<Encode>`, `<Play>` | `GetAudio` | Mic volume, G.711 encode, Speaker volume |
| `600` | `<MediaStreamConfig><StreamAccess .../></MediaStreamConfig>` | `GetStreamAccess` | Auth, `VideoPort=554`, `RTPOverRTSP`, `PTZPort=8091`, `WEBPort=80`, `RTSPClientNumber`, `RTPPacketSize` |
| `700` | `<RecordConfig>` | — | Rỗng trên `TR38Y22`/`TR38Y51` (`no_record`) |
| `800` / `802` | `<MotionDetectAlarm>` (`<EnableTimeList>`, `<AlarmAction>`) | `GetMotionConfig` | Lưới phát hiện chuyển động & liên kết báo động |

### 4.2 Ghi cấu hình (`SYSTEM_CONFIG_SET_MESSAGE` — Lossless Read-Modify-Write)

Mọi thao tác ghi trong `internal/seetong` đều thực hiện **Read-Modify-Write không mất mát (lossless RMW)** trên cây phần tử XML giữ nguyên thứ tự thuộc tính và mọi phần tử/thuộc tính ẩn của firmware:

| `Msg_code` | Phần tử XML gửi đi | Phương thức `internal/seetong` | Quy tắc bảo toàn & kiểm tra hợp lệ |
|---|---|---|---|
| `222` | `<TimeConfig>...</TimeConfig>` | `SetTimeConfig` | Đi kèm `CTRL 1005`; `TimeZone = 720 + offsetMin` |
| `223` | `<UserConfig>...</UserConfig>` | `ChangePassword` | Giữ nguyên toàn bộ `<Account>` khác; không log mật khẩu |
| `228` | `<MaintainConfig .../>` | `SetMaintain` | Kiểm tra `Day ∈ [0..7]`, `Time` bắt buộc khi bật |
| `325` | `<LANConfig .../>` | `SetLANConfig` | Kiểm tra chặt IPv4 chuẩn, Netmask liên tục, `MTU ∈ [576..1500]` |
| `335` | `<P2PConfig .../>` | `SetP2PConfig` | Giữ nguyên `Passwd` hiện có trên máy nếu `Update.Passwd == nil` |
| `522` | `<Encode .../>` (Audio) | `SetAudio` | Bật/tắt & thông số mã hóa âm thanh |
| `523` | `<Encode>...</Encode>` (Video) | `SetVideoEncode` | Giữ nguyên stream còn lại & `<AdvanceEncodeConfig>`; map `H.265`+`SmartCodec` → `H265+` + `H265plus`/`H265subplus="1"` |
| `524` | `<Capture .../>` (+ `<LightConfig>`, `<AdvacedMediaConfig>`) | `SetPicture` | Kiểm tra `Brightness/Contrast/Saturation/Sharpness ∈ [0..255]`, `Rotation ∈ {0,90,180,270}` |
| `525` | `<Overlay>...</Overlay>` | `SetOSD` | Tự mã hóa hex `TitleOverlay@Title` |
| `527` | `<Capture Volume="..."/>` (+ `<Play Volume="..."/>`) | `SetAudio` | Kiểm tra âm lượng `[0..100]` |
| `529` | `<Mask>...</Mask>` | `SetPrivacyMask` | Ghi đồng bộ 4 vùng dạng thuộc tính phẳng `Area1PosX`..`Area4Height` cho cả `<MainStream/>` & `<SubStream/>` trên khung `704×576`; tắt mask sẽ đặt toàn bộ 4 vùng về `0` |
| `620` | `<MediaStreamConfig><StreamAccess .../></MediaStreamConfig>` | `SetStreamAccess` | Kiểm tra cổng `[1..65535]` |
| `822` | `<MotionDetectAlarm>...</MotionDetectAlarm>` | `SetMotionConfig` | Bảo toàn nguyên vẹn `<EnableTimeList>` và `<AlarmAction>` |

### 4.3 Lệnh điều khiển (`SYSTEM_CONTROL_MESSAGE`)

| `Msg_code` | Chức năng | Phương thức `internal/seetong` | Ghi chú |
|---|---|---|---|
| `1005` | Áp dụng ngay `Time` / `TimeZone` | `SetTimeConfig` | Gọi sau `SET 222` |
| `1007` | Khởi động lại thiết bị | `Reboot` | Đóng socket ngay sau khi nhận ACK |
| `1012` | Thông tin Kernel/FS/Hardware | `GetVersionInfo` | Gửi `<REQUEST_PARAM ChannelId=""/>` |
| `1014` | Thông tin lưu trữ cục bộ (SD/HDD) | `GetStorageInfo` | Trả `[]StorageInfo{}` rỗng (không lỗi) khi `NO_LOCAL_STOARGE` / `Msg_flag="-1"`; parse `<DeviceInfo DevName Mounted Total Used Free Percent/>` trên mẫu có khe SD |
| `1019` | Đọc Serial gốc 16-hex | `GetSerialNumber` | Ổn định theo phần cứng |
| `1020` | Chuỗi cờ năng lực `SystemConfigString` | `GetCapabilities`, `GetPictureCaps` | Định dạng `" + flag1 + flag2 + ..."` (dấu `+` là ký tự phân tách); chứa `NO_LOCAL_STOARGE`, `no_record`, `no_picture_capture`, `video_defog`, `H265PLUS_ADD`, v.v. |
| `1030` | Phân loại thiết bị (`IPC_Type`, `DevType`) | `GetCapabilities` | `TR38Y22`/`TR38Y51`: `IPC_Type=101`, `DevType=4` |
| `1031` | Năng lực Media (`VideoCap`, `AudioCap`, `VideoBestParameter`) | `GetMediaCapability` | Parse CSV trong `CapList` (11 cột) / `CapListV2` (15 cột), `AudioCap@CapList`, `VideoBestParameter@CapList` |
| `1048` | Đọc đồng hồ thời gian thực trên thiết bị | `GetTimeConfig` | Trả thuộc tính tách `TimeZone`, `Year`, `Month`, `Day`, `Hour`, `Minute`, `Second` (ghép chuẩn `%04d-%02d-%02d %02d:%02d:%02d`) |

> **CẢNH BÁO AN TOÀN:** Các mã lệnh phá hủy **`CTRL 1002` (Factory Reset)** và **`CTRL 1017` (Format SD)** cố ý **KHÔNG** được triển khai hoặc mở API trong `internal/seetong`.

### 4.4 PTZ (`PTZ_CONTROL_MESSAGE` / `Msg_code="PTZ_CMD"`) & Cảnh báo (`ALARM_MESSAGE`)

- **PTZ Body:**
  ```xml
  <xml><cmd>up|down|left|right|left_up|left_down|right_up|right_down|zoomtele|zoomwide|callpreset|setpreset|clearpreset|stop</cmd><panspeed>N</panspeed><tiltspeed>N</tiltspeed></xml>
  ```
  - Tốc độ quay/quét/zoom giới hạn `[1..8]` (`stop` gửi `0/0`); lệnh preset (`callpreset`/`setpreset`/`clearpreset`) đặt chỉ số preset `[1..255]` trong `<panspeed>`.
- **Đăng ký cảnh báo:** `ALARM_MESSAGE` / `Msg_code="CMD_ALARM_SUBSCRIBE"` với `<ALARM_SUBSCRIBE Enable="1"/>`.
- **Sự kiện đẩy về:** `ALARM_REPORT_MESSAGE` / `Msg_code="CMD_REPORT_ALARM"` chứa `<ALARM_INFO Alarm_code="40" Alarm_data="HumanFormAlarmOn|HumanFormAlarmOff"/>`.

---

## 5. Công Thức Quy Đổi Tham Số Đặc Thù

1. **Múi giờ (`TimeZone`):**
   $$\text{TimeZone} = 720 + \text{offsetMinutes}$$
   - UTC+0 → `720`
   - **UTC+7 (Việt Nam, `+420` phút)** → **`1140`**
   - UTC-5 (`-300` phút) → `420`
2. **Tiêu đề OSD dạng Hex (`TitleOverlay@Title` & UDP `OsdStr`):**
   - Mã hóa chuỗi UTF-8 sang chuỗi hex viết thường (`"Camera01"` → `"43616d6572613031"`).
   - `DecodeTitleHex` giải mã cả hex viết hoa/thường, tự cắt đệm byte `0x00` cuối chuỗi và fallback an toàn sang chuỗi gốc nếu firmware trả văn bản thuần.
3. **`Initquant` ↔ `GOP` & `H265+`:**
   - Thuộc tính `Initquant` trên `EncodeConfig` lưu trực tiếp chu kỳ I-frame theo số khung hình (vd. `40`, `80`).
   - Bật SmartCodec trên H.265 thiết lập đồng thời `EncodeFormat="H265+"` và `AdvanceEncodeConfig@H265plus="1"` (main) hoặc `H265subplus="1"` (sub).
4. **Lưới phát hiện chuyển động (`BlockCount`):**
   $$\text{BlockCount} = (\text{cols} \ll 16) \mid \text{rows}$$
   - Lưới mặc định `4×3`: `(4 << 16) | 3 = 0x00040003 = 262147` (`BlockConfig` dài 12 ký tự `'0'/'1'`).
   - Lưới chi tiết `22×18`: `(22 << 16) | 18 = 0x00160012 = 1441810` (`BlockConfig` dài 396 ký tự `'0'/'1'`).
5. **Vùng che riêng tư (`PrivacyMask`):**
   - Hệ tọa độ gốc PAL **`704 × 576`**, tối đa **4 vùng** (`Area1..Area4`) đồng bộ cho `<MainStream/>` và `<SubStream/>`.
   - Các hàm `NormalizeMaskZone` / `DenormalizeMaskZone` quy đổi qua lại giữa khung `704×576` và hệ chuẩn hóa `0..1000`.

---

## 5.1 Cấu Trúc Wire XML Thực Địa Đã Xác Minh (`TR38Y22` & `TR38Y51`)

Bốn cấu trúc gói tin dưới đây đã được bắt trực tiếp từ firmware thực tế (`TR38Y22` & `TR38Y51`) và là quy chuẩn bắt buộc cho parser trong `internal/seetong/`:

1. **`CTRL 1031` — CSV năng lực Media (`<VideoCap>`, `<AudioCap>`, `<VideoBestParameter>`):**
   ```xml
   <RESPONSE_PARAM>
     <VideoCap
       CapList="2560X1440,H265,0,3000,500,8000,20,7,20,1,1;...;D1,H265,1,500,50,2000,20,7,30,0,0;"
       CapListV2="1,2560X1440,H265,0,3000,500,8000,20,7,20,1,1,VBR,40,+20+21+22+23;...;20,D1,H265,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;" />
     <AudioCap CapList="G.711,1,16,8,64,1;" />
     <VideoBestParameter CapList="0,H265+,2560X1440,VBR,80,3000,20;1,H265+,448P,VBR,80,500,20;" />
   </RESPONSE_PARAM>
   ```
   - **`VideoCap@CapList` (11 cột, ngăn bởi `;` giữa các dòng và `,` giữa các cột):**
     `res,codec,streamIdx(0=main|1=sub),defBR,minBR,maxBR,defFPS,minFPS,maxFPS,isMain,isDefault`
   - **`VideoCap@CapListV2` (15 cột):**
     `id,res,codec,streamIdx,defBR,minBR,maxBR,defFPS,minFPS,maxFPS,isMain,isDefault,brc,initquant,compatSubIDs`
     > **Cảnh báo parser:** Chuỗi `H265+` và cột `compatSubIDs` (`+20+21+22+23`) chứa ký tự `+`; bắt buộc tách CSV theo `;` rồi `,` trước khi kiểm tra bất kỳ cú pháp ghép luồng nào khác.
   - **`AudioCap@CapList` (6 cột):**
     `codec,channels,bitWidth,sampleRateKHz,bitRateKbps,flag` (vd. `8` → `8000 Hz`, `64` → `64000 bps`, `G.711` 1 kênh).
   - **`VideoBestParameter@CapList` (7 cột):**
     `streamIdx(0=main|1=sub),codec,res,brc,initquant,bitRateKbps,fps`.

2. **`GET 501` / `SET 529` — Vùng che riêng tư `<Mask>` dạng thuộc tính phẳng:**
   ```xml
   <Mask>
     <MainStream Area1PosX="0" Area1PosY="0" Area1Width="0" Area1Height="0" Area2PosX="0" ... Area4Height="0"/>
     <SubStream  Area1PosX="0" Area1PosY="0" Area1Width="0" Area1Height="0" Area2PosX="0" ... Area4Height="0"/>
   </Mask>
   ```
   - Firmware thực tế **không** dùng thẻ con `<Area1/>` mà đặt trực tiếp 16 thuộc tính phẳng `Area{1..4}{PosX,PosY,Width,Height}` trên `<MainStream/>` và `<SubStream/>`, đồng thời **không** có thuộc tính `<Mask Enable="..."/>`.
   - Trạng thái bật (`Enabled`) được suy diễn bằng `anyZoneHasPositiveWH(MainZones) || anyZoneHasPositiveWH(SubZones)` khi thiếu `Enable` (và ưu tiên thuộc tính `Enable` nếu firmware có trả về).
   - Khi gọi `SetPrivacyMask(ctx, false, nil)`, toàn bộ 4 vùng trên cả `<MainStream/>` và `<SubStream/>` đều được ghi về `0`.

3. **`CTRL 1048` — Đồng hồ thời gian thực tách từng trường:**
   ```xml
   <RESPONSE_PARAM TimeZone="1140" Year="2026" Month="12" Day="7" Hour="11" Minute="24" Second="42" />
   ```
   - Khi không có thuộc tính ghép `Time`/`DateTime`/`CurrentTime`, `GetTimeConfig` đọc `Year`/`Month`/`Day`/`Hour`/`Minute`/`Second` và chuẩn hóa thành `%04d-%02d-%02d %02d:%02d:%02d`.

4. **`CTRL 1020` cờ `" + "` & `GET 206` giờ đệm dấu cách:**
   - `SystemConfigString` dùng dấu phân tách `" + "` (vd. `" + audio_support + no_picture_capture + ... + NO_LOCAL_STOARGE"`): `parseSystemConfigFlags` tách theo cả ký tự `+` để không sinh khóa thừa `"+"`.
   - `<MaintainConfig Enable="0" Day="0" Time=" 0: 0: 0"/>` đệm khoảng trắng trước chữ số đơn (`%2d:%2d:%2d`): `GetMaintain` / `SetMaintain` loại khoảng trắng nội bộ và chuẩn hóa thành `HH:MM:SS` (`"00:00:00"`) mà vẫn giữ nguyên các thuộc tính lạ khi RMW.
   - Trên `TR38Y51`, `<EncodeConfig EncodeFormat="H265+"/>` có thể đi kèm `<AdvanceEncodeConfig H265plus="0" H265subplus="0"/>`; `parseVideoEncodeElem` vẫn nhận diện chính xác `SmartCodec=true`.

---

## 6. Khám Phá Mạng LAN Qua UDP `3001` (`discovery.go`)

- **Cơ chế bắt buộc:** Camera Seetong không trả gói tin về cổng nguồn tạm thời (ephemeral port) của máy gửi mà **broadcast ngược `Msg_code="3"` về `255.255.255.255:3001`**.
- Do đó `DiscoverUDP` bắt buộc bind trực tiếp UDP **`:3001`** thông qua `net.ListenConfig{Control: ...}` với bộ cờ **`SO_REUSEADDR | SO_REUSEPORT | SO_BROADCAST`**.
- **Gói tin truy vấn (`Msg_code="1"`):**
  ```xml
  <XML_TOPSEE><MESSAGE_HEADER Msg_type="SYSTEM_SEARCHIPC_MESSAGE" Msg_code="1" Msg_channel="0" Msg_flag="0" Sessionid=""/><MESSAGE_BODY></MESSAGE_BODY></XML_TOPSEE>
  ```
- **Gói tin phản hồi (`Msg_code="3"`):** Không cần xác thực, trả về `DeviceType`, `DeviceModule` (`TR38Y22` / `TR38Y51`), `SerialNumber`, `DevID`, `<LANConfig>` (`IPAddress`, `MacAddress`, `Netmask`, `Gateway`), `<StreamAccess>` (`PTZPort`, `WEBPort`, `VideoPort`), `OsdStr` (hex), và `FileSystemVersion`. `ParseSearchReply` tự loại bỏ gói echo `Msg_code="1"` và chấp nhận cả dạng XML thuần lẫn khung nhị phân `58 91 58 51`.

---

## 7. RTSP `:554` & Chụp Ảnh Tĩnh (`snapshot.go`)

- **Máy chủ RTSP:** LIVE555 trên TCP **`554`**, xác thực qua query string với **MD5 chữ thường 32 ký tự** của mật khẩu (không đặt userinfo `user:pass@`):
  - **Luồng chính (Main, `stream == 0`):**
    `rtsp://<host>:554/mpeg4?username=<user>&password=<md5_lower>`
  - **Luồng phụ (Sub, `stream == 1`):**
    `rtsp://<host>:554/mpeg4cif?username=<user>&password=<md5_lower>`
- **Âm thanh G.711:** Vì cả `TR38Y22` và `TR38Y51` chỉ xuất `PCMU/8000` (không hỗ trợ AAC), cấu hình ghi hình Shinobi cần đặt `acodec="no"` (hoặc bỏ transcode âm thanh) để tránh tốn CPU trên box ARM.
- **Chụp ảnh nhanh (`Snapshot`):** Vì `no_picture_capture` chặn hoàn toàn HTTP/8091 JPEG still capture, `Client.Snapshot` dùng `ffmpeg` bắt 1 khung hình đơn (`-rtsp_transport tcp -frames:v 1 -f image2 -c:v mjpeg pipe:1`) từ luồng phụ `/mpeg4cif` trước (nhanh, nhẹ băng thông) và tự động dự phòng sang `/mpeg4` nếu luồng phụ lỗi. Mọi tham số `username=...` / `password=...` trong `stderr` đều được che (`<REDACTED>`) trước khi trả lỗi.

---

## 8. Tài Liệu Liên Quan

- [SEETONG-CONFIG-API.md](SEETONG-CONFIG-API.md) — Tài liệu REST API, MCP tools, ánh xạ `camera_ivms_types.go`, khám phá mạng, đồng bộ Shinobi (`acodec="no"`) và hướng dẫn Web UI cho `vendor: "seetong"`.
- [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md) & [SMARTPSS-DVRIP-API.md](SMARTPSS-DVRIP-API.md) — Đặc tả & API cho Dahua / KBVision / Imou.
- [PROTOCOL-HIKVISION.md](PROTOCOL-HIKVISION.md) & [EZVIZ-IVMS-CONFIG-API.md](EZVIZ-IVMS-CONFIG-API.md) — Đặc tả & API cho Hikvision / EZVIZ.
