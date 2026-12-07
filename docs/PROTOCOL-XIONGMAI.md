# Đặc Tả Giao Thức Xiongmai / XMEye (`internal/xiongmai` — Sofia TCP `34567`, HTTP CGI/WS `80` & UDP `34569`)

Tài liệu đặc tả kỹ thuật đầy đủ cho kiến trúc thuần Go (`CGO_ENABLED=0`, không phụ thuộc thư viện C ngoài) phục vụ hệ sinh thái Camera IP và Đầu ghi DVR/HVR/NVR của **Hangzhou Xiongmai Technology (XM / XMEye / iCSee / Vitacam / JFTech / Sofia)** trong `kspcam`.

Toàn bộ mã lệnh, bảng cấu hình, mã lỗi `Ret` và các điểm dị biệt firmware trong tài liệu này đã được xác minh trực tiếp (read-only) trên 3 thế hệ phần cứng thực tế:
- **Đầu ghi NVR 32 kênh Dual-Stack**: `NBD80N32RA-KL-V3` (`V4.03.R11.H778024R.12201.140000.0000000`, hỗ trợ đồng thời Sofia TCP `:34567` và HTTP CGI `:80`).
- **Cụm 10 Camera IP độc lập 8 MB Flash**: `IPC_NT98520_50N20-4L` (`V5.00.R02.H65689J6.10000.140100.0000000`, chỉ mở Sofia TCP `:34567`).
- **Đầu ghi NVR 16 kênh RSA-Hardened**: `NBD80S16S-KL` (`V4.03.R11.C6380233.12201.140000.0000000`, từ chối `MD5_8` trên `:34567` bằng `Ret = 205` và chạy hoàn toàn qua HTTP CGI `:80` RSA-1024 + AES-128-CBC + WebSocket).

Để xem tài liệu REST API, bộ công cụ MCP, ma trận khả năng cho `vendor: "xiongmai"` và quy trình vận hành Web UI, xem thêm [XMEYE-CONFIG-API.md](XMEYE-CONFIG-API.md). Các đặc tả giao thức hãng khác trong cùng hệ thống: [PROTOCOL-DAHUA.md](PROTOCOL-DAHUA.md), [PROTOCOL-HIKVISION.md](PROTOCOL-HIKVISION.md), [PROTOCOL-SEETONG.md](PROTOCOL-SEETONG.md).

---

## 1. Kiến Trúc Hướng Đối Tượng Đa Tầng Giao Vận (`Transport` Strategy Pattern)

Thực tế hiện trường tồn tại song song ba nhóm hành vi giao vận trên phần cứng Xiongmai:
1. **Camera IP độc lập 8 MB Flash (`IPC_NT98520_50N20-4L`, Vitacam / iCSee / XMEye)**: Chỉ mở giao thức nhị phân **Sofia DVRIP trên TCP `34567`** (`MD5_8`); cổng HTTP `80` đóng hoàn toàn hoặc chỉ phục vụ trang rỗng.
2. **Đầu ghi NVR Dual-Stack (`NBD80N32RA-KL-V3`)**: Chấp nhận cả **Sofia TCP `34567` (`MD5_8`)** lẫn **HTTP CGI `:80` (`RSA-1024 + AES-128-CBC` ZeroPadding)** và RTSP `:554`.
3. **Đầu ghi HVR/NVR bật bảo mật RSA (`NBD80S16S-KL`)**: Từ chối đăng nhập `MD5_8` trần trên cổng `34567` với mã **`Ret = 205` (`ErrRSAHandshakeRequired`)**, đồng thời cung cấp đầy đủ REST CGI mã hóa **RSA-1024 + `AES-128-CBC` ZeroPadding** và WebSocket nhị phân trên cổng `80`.

Package `internal/xiongmai` tách bạch hoàn toàn tầng giao vận thông qua interface `xiongmai.Transport` (`transport.go`):

```mermaid
classDiagram
    class Transport {
        <<interface>>
        +Name() string
        +Login(ctx) (*LoginInfo, error)
        +EffectiveUsername() string
        +LoginInfo() *LoginInfo
        +GetInfo(ctx, name) (map, error)
        +GetAbility(ctx, name) (map, error)
        +GetChannelAbility(ctx, name) (map, error)
        +GetConfig(ctx, name) (map, error)
        +SetConfig(ctx, name, payload) (map, error)
        +OpDev(ctx, name, param) (map, error)
        +PTZ(ctx, param) (map, error)
        +ModifyPassword(ctx, user, oldPass, newPass) error
        +Snapshot(ctx, ch) ([]byte, error)
        +DownloadRecordFile(ctx, w, ch, file, start, end) error
        +QueryLogs(ctx, begin, end, pos, type) ([]LogEntry, error)
        +GetUsers(ctx) ([]DeviceUser, error)
        +GetGroups(ctx) ([]DeviceUserGroup, error)
        +GetAuthorityList(ctx) ([]string, error)
        +AddUser(ctx, req) error
        +DeleteUser(ctx, name) error
        +ExportConfigRaw(ctx) ([]byte, error)
        +DefaultConfig(ctx, opts) error
        +Close() error
    }
    class SofiaTCPTransport {
        +20-byte Little-Endian Header (0xFF 0x01)
        +MD5_8 Login (MsgID 1000)
        +Multi-packet Reassembly (8 MiB cap)
        +Logs 1442 / Users 1470..1488 / Export 1542 / Default 1450
        +OPPlayBack Claim/Data (1420/1422/1424/1426)
    }
    class CGITransport {
        +doRawHTTP10 (uc-httpd 1.0.0 safe)
        +GetRandomUser (admin -> admin1)
        +RSA-1024 PKCS#1 v1.5 GetSalt/Login
        +AES-128-CBC ZeroPadding (DTAK) + Plain-JSON Fallback
        +getlog.cgi / usermanager.cgi / opdev.cgi
        +RFC 6455 WebSocket HttpRealplay & HttpPlayBack
    }
    class Client {
        -transport Transport
        -sysInfo *SystemInfoData
        +ProbeAll / Encode / OSD / PrivacyMask / Motion / SMD / Exceptions
        +Picture / Audio / Deterrence / RecordSchedule / PTZPresets
        +Network / CloudP2P / Security / WiFi / ZoneDST / Capabilities
        +NVRChannelsLive / ManageNVRChannel / DiskHealth / Telemetry
        +QueryDeviceLogs / UsersGroups / ExportConfigBackup / RestoreConfigSafe
        +FindRecordings / StreamFrames / ExportMP4Faststart
    }
    class DiscoverUDP {
        +Bind UDP :34569 (SO_REUSEADDR + SO_BROADCAST)
        +Broadcast Sofia MsgID 1530 IPSearch
        +Parse MsgID 1531 NetWork.NetCommon Replies
    }
    class xiongmaiCamera {
        +Implements camera.Camera + PictureSettings
        +12 Shared iVMS/SmartPSS Interfaces
        +9 SmartPSS/NVR Superpower Interfaces
    }
    Transport <|.. SofiaTCPTransport
    Transport <|.. CGITransport
    Client *-- Transport : Auto-Negotiates 34567 <-> 80
    Client ..> DiscoverUDP : NVR LAN Discovery
    xiongmaiCamera *-- Client
```

### Quy tắc Đàm phán Tự động (`Client.Transport` trong `client.go`)
1. **Khi cấu hình cổng `34567` (mặc định `port: 34567` hoặc `0`)**: Thử `SofiaTCPTransport(:34567)` trước. Nếu thiết bị trả `Ret == 205` (`ErrRSAHandshakeRequired`) hoặc không kết nối được TCP `:34567` (`ErrDialUnreachable`), tự động chuyển sang `CGITransport(:80)`.
2. **Khi cấu hình cổng `80` (hoặc cổng HTTP tùy biến `!= 34567`)**: Thử `CGITransport` trước; nếu timeout / `404` / không kết nối được (như trên camera IP độc lập 8 MB Flash), tự động chuyển sang `SofiaTCPTransport(:34567)`.
3. **Bất biến chống khóa tài khoản (`Ret = 206` / `Ret = 207`)**: Nếu tầng thứ nhất trả về `ErrAuthFailed` (sai mật khẩu `Ret = 106` / `203` hoặc lỗi `107` ở pha đăng nhập) hoặc `ErrAccountLocked` (`Ret = 206` / `207`), `Client` dừng ngay lập tức và **tuyệt đối không thử lại** trên tầng thứ hai để tránh đốt gấp đôi bộ đếm đăng nhập sai.
4. **Hỗ trợ Outbound Proxy**: Cả `SofiaTCPTransport` và `CGITransport` đều hỗ trợ `SetDialContext` cho kết nối qua SOCKS5/HTTP proxy.

---

## 2. Đóng Khung Nhị Phân Sofia TCP `:34567` & Mật Mã Hai Tầng

### 2.1 Cấu Trúc Khung Nhị Phân 20 Byte (`sofia_transport.go`)

Mọi gói tin gửi/nhận qua TCP `34567` (và UDP `34569`) đều có tiêu đề nhị phân cố định **20 byte** (Little-Endian) theo sau bởi tải JSON kết thúc bằng `\n\x00` (hoặc dữ liệu nhị phân đối với `1424` Playback, `1543` ConfigExport, `1561` OPSnap):

```text
 0      1      2      3      4 .. 7         8 .. 11           12      13     14 .. 15      16 .. 19
+------+------+------+------+--------------+-----------------+-------+------+-------------+--------------+
| 0xFF | 0x01 | Res1 | Res2 |  SessionID   | SequenceNumber  | Total | Cur  |  MessageID  |  DataLength  |
|      |      | 0x00 | 0x00 |  (uint32-LE) |   (uint32-LE)   |  Pkt  | Pkt  | (uint16-LE) |  (uint32-LE) |
+------+------+------+------+--------------+-----------------+-------+------+-------------+--------------+
                                                             [ Payload: DataLength bytes ]
```

- **Ghép đa gói (`Multi-packet Reassembly`)**: Các bảng lớn (ví dụ `Record` 32 kênh ~51 KB, `OPLogQuery` 128 dòng, `ConfigExport`, `OPSnap`) được chia thành nhiều khung liên tiếp với `TotalPacket > 1` và `CurPacket = 0 .. TotalPacket-1`. `rpcLocked` đọc nối tiếp cho tới khi `TotalPacket <= 1 || int(CurPacket)+1 >= int(TotalPacket)`, đồng thời bỏ qua các gói `MsgKeepAliveRsp (1007)` chen ngang và giới hạn an toàn **`maxSofiaPayloadBytes = 8 MiB`**.
- **Tự động phục hồi phiên**: Khi socket TCP ngắt giữa hai lệnh hoặc thiết bị trả `RetNoLogin (105)`, `SofiaTCPTransport.doRPC` đăng nhập lại tối đa **1 lần** và phát lại RPC.

### 2.2 Hàm Băm Mật Khẩu Sofia `MD5_8` (`crypto.go`)

Dùng cho đăng nhập Sofia `1000`, đổi mật khẩu `1482`, thêm tài khoản `1486` và CGI chế độ legacy `MD5_8`:
- Tính `digest = MD5(password)` (16 byte).
- Với `i = 0..7`: `rem = (int(digest[2*i]) + int(digest[2*i+1])) % 62`.
- Ánh xạ `rem` sang 8 ký tự ASCII: `0..9` → `'0'..'9'`, `10..35` → `'A'..'Z'`, `36..61` → `'a'..'z'`.

### 2.3 Xác Thực HTTP CGI `:80` (`RSA-1024 + AES-128-CBC` ZeroPadding)

1. **Tự động ánh xạ `GetRandomUser` (`admin` → `admin1`)**:
   - Khi người dùng cấu hình `username: "admin"` (hoặc rỗng), trước bước `GetSalt`, `CGITransport` gọi `/cgi-bin/resetpwd.cgi` với `{"Name":"GetDevInfo"}` (lấy `SerialNo`) rồi `{"Name":"GetRandomUser"}` (lấy chuỗi Base64 `InfoUser`/`Info`).
   - Dẫn xuất khóa AES-128 từ `SerialNo` (tối thiểu 12 ký tự):
     $$\text{key}_{16} = \text{SerialNo}[5:11] \mathbin{\|} \text{SerialNo}[1:7] \mathbin{\|} \text{SerialNo}[8:12]$$
   - Giải mã `AES-128-CBC` (IV = 16 byte `0x00`, ZeroPadding) thu được `"p1:<username> p2:<pwd_or_101> t:<token>"`, cập nhật `EffectiveUsername()` mà không đốt bộ đếm sai mật khẩu.
2. **Bắt tay 2 bước `/cgi-bin/login.cgi`**:
   - **Bước 1**: `POST /cgi-bin/login.cgi?randnum=0.xxxxxx` với `{"Name":"GetSalt"}` → nhận `Salt`, `PublicKey` (`"<ModulusHex>,<ExpHex>"`, thường 1024-bit + `010001`), `OEMHeader`, `LoginEncryptionType` (`"RSA"`), `DataEncryptionType` (`"AES"`).
   - **Bước 2**: Mã hóa RSA PKCS#1 v1.5 (xuất Hex viết hoa):
     - `User = RSA_PKCS1v15_Hex(username)`
     - **`Sign = RSA_PKCS1v15_Hex(OEMHeader + Salt + HexMD5Lower(password))`** *(chú ý: dùng **MD5 32 ký tự hex viết thường**, KHÔNG phải `MD5_8`!)*
     - `VERK = RSA_PKCS1v15_Hex(randomHex96)`
     - `DTAK = RSA_PKCS1v15_Hex(aesKey16)` (16 ký tự ASCII ngẫu nhiên trong `[48..90]`, `'0'..'Z'`).
   - Mọi yêu cầu CGI sau đăng nhập đính kèm `SessionID` + `Salt`, mã hóa `AES-128-CBC` (IV = 16 byte `0x00`, ZeroPadding) rồi mã Base64 gửi dạng `Content-Type: text/plain;charset=utf-8`.
   - **Fallback JSON thuần cho tải lớn**: Với bảng cấu hình quá lớn (ví dụ `Record` 32/64 kênh), firmware CGI có thể trả thẳng JSON không mã hóa ngay cả khi `DataEncryptionType == "AES"`. `AESDecryptZeroPadB64` kiểm tra JSON hợp lệ chứa `"Ret"`/`"Name"` trước khi giải mã Base64+AES.
3. **Tương thích `uc-httpd 1.0.0` (`doRawHTTP10`)**:
   - Máy chủ web nhúng `uc-httpd 1.0.0` thường xuất header sai chuẩn RFC có dấu cách đầu dòng (`" Content-type: text/plain\r\n"`), khiến `net/http` chuẩn báo lỗi phân tích phản hồi sau khi thiết bị đã thực thi xong lệnh.
   - Mọi URL `http://` đi qua `doRawHTTP10` nguyên tử (1 request `HTTP/1.0` = 1 response, `Connection: close`), loại bỏ triệt để nguy cơ gửi lặp 2 lần các lệnh có trạng thái (`GetSalt`, `Login`, `SetConfig`, `websocket.cgi`).
4. **Mã hóa mật khẩu `System.ExUserMap` (RTSP `:554`)**:
   - `base = Base64(plain)` → `fmt.Sprintf("00%02d%c%s%c", len(base)-1, base[len(base)-1], base[1:len(base)-1], base[0])`.

---

## 3. Bảng Mã Lệnh Sofia TCP `:34567`, HTTP CGI `:80` & UDP `:34569`

### 3.1 Ma Trận Mã Gói (`MsgID`) & Đường Dẫn CGI Tương Đương

| Nhóm chức năng | Sofia `MsgID` (Req / Rsp) | Đường dẫn HTTP CGI (`:80`) | Payload `Name` / Hành động | Ghi chú triển khai |
|---|---|---|---|---|
| **Đăng nhập / Đăng xuất** | `1000` / `1001`, `1002` / `1003` | `/cgi-bin/login.cgi`, `/cgi-bin/logout.cgi` | `GetPreLoginInfo`, `GetSalt`, `Login`, `Logout` | Sofia dùng `MD5_8`; CGI dùng `RSA-1024 + AES-128-CBC` |
| **Giữ kết nối (KeepAlive)** | `1006` / `1007` | — | `KeepAlive` | Gói `1007` phát tự động được lọc bỏ khi chờ phản hồi RPC |
| **Thông tin hệ thống** | **`1020`** / `1021` | `/cgi-bin/getinfo.cgi` | `SystemInfo`, `WorkState`, `StorageInfo`, `Status.NatInfo` | `DeviceRunTime` tính bằng **phút** (hex hoặc int) |
| **Đọc / Ghi cấu hình** | **`1042`** / `1043`, **`1040`** / `1041` | `/cgi-bin/getconfig.cgi`, `/cgi-bin/setconfig.cgi` | Tên bảng cấu hình (`<Table>` hoặc `<Table>.[ch]`) | Lossless Read-Modify-Write; hỗ trợ `<Table>.[ch]` trước, fallback `<Table>` |
| **Tên kênh (`ChannelTitle`)** | **`1048`** / `1049`, **`1046`** / `1047` | `/cgi-bin/getconfig.cgi`, `/cgi-bin/setconfig.cgi` | `ChannelTitle` | Sofia tự fallback sang `1042`/`1040` nếu firmware IPC không dùng `1048`/`1046` |
| **Năng lực thiết bị (Ability)** | **`1360`** / `1361` | `/cgi-bin/getability.cgi`, `/cgi-bin/getchannelability.cgi` | `SystemFunction`, `EncodeCapability`, `BlindCapability`, `MotionArea`, `TalkAudioFormat`, `PTZProtocol`, `NetAbility`, `Camera`, `DeviceDesc` | **KHÔNG có tiền tố `Ability.`** |
| **Điều khiển PTZ & Preset** | **`1400`** / `1401` | `/cgi-bin/opptz.cgi` | `OPPTZControl` (`Direction*`, `ZoomTile`, `ZoomWide`, `Focus*`, `Iris*`, `GotoPreset`, `SetPreset`, `ClearPreset`) | Di chuyển: `Step: 1..8` (dừng `0`), `Preset: 65535`; Preset: `Preset: 1..255`, `Step: 0` |
| **Truy vấn tệp ghi hình** | `1440` / `1441` | `/cgi-bin/opdev.cgi` | `OPFileQuery` | Phân trang 64 đoạn/lần; tự mở rộng lookback `-65 phút` cho cửa sổ ngắn |
| **Tải phát lại (Playback)** | `1420`/`1421`, `1422`/`1423`, `1424`, `1426` | `/websocket-bin/Type=HttpPlayBack` + `/cgi-bin/websocket.cgi` | `OPPlayBack` (`Claim`, `DownloadStart`, `Stop`) | Kênh dữ liệu nhị phân `XMHead` tách bằng `XMFrameDemuxer` / `XMStreamExtractor` |
| **Nhật ký kiểm toán (Logs)** | **`1442`** / `1443` | **`/cgi-bin/getlog.cgi`** | `OPLogQuery` (`BeginTime`, `EndTime`, `LogPosition`, `Type: "LogAll"`) | Tối đa **128 bản ghi/trang**; tự động tăng `LogPosition` (`+len(batch)` hoặc `last.Position + 1`), tối đa 32 trang |
| **Thao tác hệ thống & Khôi phục mặc định** | **`1450`** / `1451` | `/cgi-bin/opdev.cgi` | `OPMachine` (`Reboot`), `OPStorageManager` (`Clear`, `SetType`), **`OPDefaultConfig`** | `RestoreConfigSafe` luôn cưỡng bức `NetCommon: false`, `NetServer: false`, `Account: false` |
| **Đồng hồ hệ thống** | **`1452`** / `1453` | `/cgi-bin/opdev.cgi` | **`OPTimeQuery`**, `OPTimeSetting`, `OPUTCTimeSetting` | Sofia tự fallback sang `1450` cho `OPTimeSetting` trên một số IPC cũ |
| **Quyền / Tài khoản / Nhóm** | **`1470`** (`FullAuthorityList`), **`1472`** (`Users`), **`1474`** (`Groups`) | **`/cgi-bin/usermanager.cgi`** (`GetAllAuthority`, `GetAllUser`, `GetAllGroup`) | Danh sách tài khoản, nhóm quyền, danh mục quyền | **0 password hash được đọc hoặc tuần tự hóa**; trả `AuthorityLimited: true` khi gặp `Ret = 107` |
| **Đổi mật khẩu / Thêm / Xóa user** | `1482`/`1483`, **`1486`**/`1487`, **`1488`**/`1489` | **`/cgi-bin/usermanager.cgi`** (`ModifyPassword`, `AddUser`, `DeleteUser`) | Tạo user dùng `MD5_8(password)` (write-only `json:"-"`) | Xóa user gửi `Name` (Sofia `1488`) hoặc `UserName` + `User.Name` (CGI) |
| **Quét LAN UDP Broadcast** | **`1530`** / **`1531`** *(UDP `:34569`)* | *(bổ trợ `:80` `GetPreLoginInfo`)* | `IPSearch` (20-byte header rỗng → JSON `NetWork.NetCommon`) | **Bắt buộc bind UDP `:34569`** (`SO_REUSEADDR` + `SO_BROADCAST`) |
| **Xuất sao lưu cấu hình** | **`1542`** / `1543` | *(không có binary export → trả `ErrUnsupported`)* | `ConfigExport` (đa gói nhị phân) | Khi `1542` trả `Ret = 107` hoặc qua CGI: tự chuyển sang gói JSON đã lọc sạch bí mật (27 bảng đọc được + SHA-256) |
| **Chụp ảnh tĩnh (Snapshot)** | `1560` / `1561` | `/webcapture.jpg`, `/cgi-bin/snapshot.cgi`, WS `HttpRealplay` | `OPSnap` (`Channel`, `PicType: 0`) | Tìm dấu JPEG SOI `FF D8 FF`; fallback WS `HttpRealplay` (CGI) hoặc RTSP 1 khung hình |

---

### 3.2 Ma Trận Bảng Cấu Hình & Năng Lực Đã Xác Minh Thực Địa

*Chú giải trạng thái xác minh trên cụm thực tế:*
- **OK**: `Ret = 100` (trả về dữ liệu đầy đủ)
- **AUTH (107)**: Bảng **tồn tại** trên firmware nhưng tài khoản kết nối hiện tại không đủ quyền (`ErrAuthorityDenied`)
- **NO (607/101/103)**: Firmware không hỗ trợ bảng này (`ErrUnsupported`)

| Nhóm | Bảng cấu hình / Lệnh | NVR `NBD80N32RA-KL-V3` (Sofia / CGI) | IPC `IPC_NT98520_50N20-4L` (`nvruser`) | Lược đồ JSON thực tế & Ghi chú |
|---|---|---|---|---|
| **Hệ thống & Trạng thái** | `1020 SystemInfo`, `1020 WorkState` | **OK** / **OK** | **OK** | `SystemInfo`: `HardWare`, `DeviceModel`, `SoftWareVersion`, `BuildTime`, `SerialNo`, `VideoInChannel`, `DigChannel`, `AudioInChannel`, `DeviceRunTime` (hex phút). `WorkState`: NVR có `ChannelState[32]{Bitrate, Record}` + `AlarmState`; IPC có `AlarmState`. |
| **Ổ cứng & Sức khỏe** | `1020 StorageInfo` | **OK** / **OK** | **AUTH** (`107`) | `[{PlysicalNo, PartNumber, ModelNumber, SerialNumber, Partition:[{DirverType, IsCurrent, LogicSerialNo, Status, TotalSpace, RemainSpace, OldStartTime, OldEndTime, NewStartTime, NewEndTime}]}]`. Không có RPC S.M.A.R.T./nhiệt độ (`DiskSmart`/`SMART` → `102`/`607`). |
| **Năng lực (`1360`)** | `SystemFunction`, `EncodeCapability`, `BlindCapability`, `MotionArea`, `TalkAudioFormat`, `PTZProtocol`, `NetAbility`, `Camera`, `DeviceDesc` | **OK** (`Camera`/`DeviceDesc` = `101` trên NVR) | **OK** (`NetAbility` = `103` trên IPC) | **Không có tiền tố `Ability.`**; `BlindCapability.BlindCoverNum = 4`; `MotionArea`: NVR **`16×12`**, IPC **`22×18`**; `EncodeCapability.CompressionMask = "0x00000180"` (bit7=H.264, bit8=H.265); `TalkAudioFormat`: `G711_ALAW`; IPC `Camera.SupportIntellDoubleLight = 1`. |
| **Chung, Múi giờ & Bảo trì** | `General.General`, `General.Location`, `General.AutoMaintain`, `System.TimeZone`, `1452 OPTimeQuery` | **OK** / **OK** | `OPTimeQuery` **OK**; các bảng config **AUTH** (`107`) | `General.General`: `MachineName`, `OverWrite` (`"OverWrite"`/`"StopRecord"`), `FontSize`, `AutoLogout`. `General.Location`: `DSTRule`, `DSTStart`/`DSTEnd`, `DateFormat`, `DateSeparator`, `TimeFormat`. `System.TimeZone`: `{"FirstUserTimeZone":false,"timeMin":-420}`. `General.AutoMaintain`: `AutoRebootDay` (`"Tuesday"`/`"Never"`/`"Everyday"`), `AutoRebootHour`, `AutoDeleteFilesDays`. |
| **Lịch ghi hình** | `Record.[ch]`, `Record`, `ExtRecord.[ch]` | **OK** / **OK** | **AUTH** (`107`) | `RecordMode` (`"ConfigRecord"`/`"ManualRecord"`/`"ClosedRecord"`), `PacketLength` (phút, vd. `60`), `PreRecord` (giây, vd. `5`), `Redundancy`, `Mask[7][6]` (`"0x00000007"` = bit0 Regular \| bit1 Detect \| bit2 Alarm), `TimeSection[7][6]` (`"1 00:00:00-24:00:00"`). Đọc `Record.[ch]` tránh kéo cả 32 kênh (~51 KB). |
| **Màu sắc & ISP** | `AVEnc.VideoColor.[ch]`, `Camera.Param.[ch]`, `Camera.ParamEx.[ch]`, `Camera.WhiteLight`, `Camera.ClearFog` | `VideoColor.[ch]` **OK**; `Camera.*` **NO** (`607`) | **AUTH** (`107` — tất cả tồn tại trên IPC) | `AVEnc.VideoColor.[ch]`: `[2]{Enable, TimeSection, VideoColorParam:{Brightness, Contrast, Saturation, Hue, Acutance, Gain, Whitebalance}}` (`0..100`). IPC có thêm `Camera.Param` (`DayNightColor`, `ExposureParam`, `WhiteBalance`, `BackLight`/`BLCMode`, `PictureFlip`, `PictureMirror`, `RejectFlicker`, `IRcutMode`), `Camera.ParamEx` (`BroadTrends`, `CoridorMode`, `PreventOverExpo`, `LightRestrainLevel`), `Camera.WhiteLight` (`WorkMode`), `Camera.ClearFog`. |
| **Âm thanh & Răn đe** | `fVideo.Volume.[ch]`, `fVideo.AudioInFormat.[ch]`, `AVEnc.Encode`/`Simplify.Encode`, `Camera.WhiteLight` | `Volume`/`AudioInFormat` **OK**; `WhiteLight` **NO** (`607`) | `Volume` **OK**; `WhiteLight` **AUTH** (`107`); `AudioInFormat` **NO** (`607`) | `fVideo.Volume.[ch]`: `[{"AudioMode":"Single","LeftVolume":50,"RightVolume":50}]` (`0..100`). `fVideo.AudioInFormat.[ch]`: `{BitRate, EncodeType, SampleBit, SampleRate}`. Răn đe: `Camera.WhiteLight.WorkMode` (`Open`/`Close`/`Auto`/`Intelligent`) + `EventHandler.VoiceEnable` (khi `SupportAlarmVoiceTips` bật). |
| **OSD & Vùng che riêng tư** | `AVEnc.VideoWidget.[ch]`, `fVideo.OSDInfo`, `1048 ChannelTitle` | **OK** / **OK** | `fVideo.OSDInfo` & `1048` **OK**; `VideoWidget` **AUTH** (`107`) | `AVEnc.VideoWidget.[ch]`: `ChannelTitle{Name, SerialNo}`, `ChannelTitleAttribute`, `TimeTitleAttribute`, `Covers[0..7]{EncodeBlend, PreviewBlend, BackColor, FrontColor, RelativePos:[l,t,r,b]}` hệ `0..8192` ↔ `704×576` PAL (tối đa `BlindCoverNum = 4`). |
| **Chuyển động & AI / SMD** | `Detect.MotionDetect.[ch]`, `Detect.BlindDetect.[ch]`, `Detect.LossDetect.[ch]`, `Detect.Analyze.[ch]`, `Detect.CarShapeDetection.[ch]`, `Detect.FaceDetection.[ch]`, `Detect.HumanDetection.[ch]` | Motion/Blind/Loss/Analyze/CarShape/Face **OK**; `HumanDetection` **NO** (`607`) | `CarShapeDetection` **OK**; Motion/Blind/Loss/Analyze/**`HumanDetection`** **AUTH** (`107`); Face **NO** (`607`) | `Detect.MotionDetect.[ch]`: `Enable`, `Level` (`1..6`), `Region[32]` (hex bitmask từng hàng), `EventHandler`. SMD trên IPC dùng `Detect.HumanDetection.[ch]` (`Enable`, `Sensitivity`, `PedRule`); NVR dùng `Detect.Analyze.[ch]` (`RuleConfig.PEARule.PerimeterRule.{TypeHuman,TypeVehicle}`) + `Detect.CarShapeDetection.[ch]`. |
| **Ngoại lệ hệ thống (Exceptions)** | `Storage.StorageLowSpace`, `Storage.StorageFailure`, `Storage.StorageNotExist`, `Alarm.NetAbort`, **`Alarm.NetIPConflict`** | **OK** / **OK** (`Alarm.IPConflict` = `607`) | `Alarm.NetIPConflict` **OK**; 4 bảng còn lại **AUTH** (`107`) | Đúng tên là **`Alarm.NetIPConflict`**. Mỗi bảng gồm `{Enable, EventHandler:{TipEnable, BeepEnable, MessageEnable, AlarmOutEnable, MailEnable, LogEnable}}` (và `LowerLimit` trên `StorageLowSpace`). |
| **Mạng, P2P, Cổng, Bảo mật & Wi-Fi** | `NetWork.NetCommon`, `NetDHCP`, `NetDNS`, `NetNTP`, **`NetWork.Upnp`**, `NetWork.RTSP`, `NetWork.Nat`, **`Status.NatInfo`**, `NetWork.NetIPFilter`, `NetWork.Wifi` | **OK** / **OK** (`NetWork.UPNP` = `607`) | **AUTH** (`107` — tồn tại đủ) | Đúng chữ hoa/thường là **`NetWork.Upnp`**. `NetWork.Nat`: `{NatEnable, Addr, Port, XMeyeMTU}`; `Status.NatInfo`: `{NatStatus:"Conneted", NaInfoCode}`. `NetWork.NetIPFilter`: `{Enable, Banned[64], Trusted[64]}` (IP hex LE). `NetWork.Wifi`: không bao giờ trả ngược `Keys` trên GET. |
| **Kênh IP trên NVR** | `NetWork.RemoteDeviceV3`, `NetWork.ChnStatus`, `1020 WorkState`, `ChannelTitle` | **OK** / **OK** (`NetDigitChn` = `607`, `OPNetChnState` = timeout) | N/A | Ghép `RemoteDeviceV3` (`SingleConnId` hex `"0x00000004"` → `Decoder[3]`, bỏ qua `PassWord`), `ChnStatus` (`Status`, `CurRes`, `MaxRes`), `WorkState.ChannelState` (`Bitrate`, `Record`), `ChannelTitle`. |
| **PTZ & Preset** | `Uart.PTZ.[ch]`, `Uart.PTZPreset`, `1400 OPPTZControl` | `Uart.PTZ` **OK**; `Uart.PTZPreset` **NO** (`607`) | `Uart.PTZ` & `Uart.PTZPreset` **AUTH** (`107`) | `GetPTZPresets` trả mảng rỗng `[]` khi `Uart.PTZPreset` trả `607` trên NVR thuần và giữ nguyên `Ret = 107` khi thiếu quyền. |
| **Nhật ký, Tài khoản & Sao lưu** | `1442 OPLogQuery`, `1470`/`1472`/`1474`/`1486`/`1488`, `1542 ConfigExport`, `1450 OPDefaultConfig` | `1442` **OK** (128 dòng/trang); `1470..1474` & `1542` **AUTH** (`107`) | **AUTH** (`107`) | `Users`/`Groups` thoái lui mượt `AuthorityLimited: true`; `ExportConfigBackup` tự động chuyển sang gói JSON lọc bí mật khi `1542` trả `107`. |

---

## 4. Phân Loại Mã Lỗi `Ret` & Bất Biến Bảo Mật (`transport.go`)

Mọi mã `Ret` khác `100` (hoặc `603` — đã lưu nhưng cần khởi động lại, `110` — đã tìm đủ kết quả) đều được bọc trong `*xiongmai.RetError` và phân loại chính xác qua `errors.Is`:

| Mã `Ret` | Hằng số Go | Sentinel `internal/xiongmai` | Ánh xạ HTTP / Hành vi trong `kspcam` |
|---:|---|---|---|
| `100` | `RetOK` | *(thành công)* | `200 OK` |
| `110` | `RetFindAll` | *(thành công)* | `200 OK` (truy vấn tệp/log đã trả đủ) |
| `603` | `RetNeedReboot` | *(thành công, cần reboot)* | `200 OK` kèm cờ `rebootRecommended: true` khi đổi cổng |
| `102`, `103`, **`607`**, `609` | `RetNoSupport`, `RetInvalidReq`, **`RetConfigNotFound`**, `RetConfigNotExist` | **`ErrUnsupported`** | **`501 Not Implemented`** (hoặc thoái lui an toàn trên bảng tùy chọn). **Lưu ý:** Firmware thực tế trả **`607`** (không chỉ `609`) cho bảng không tồn tại! |
| `106`, `203` | `RetBadPassword`, `RetBadPassword2` | **`ErrAuthFailed`** | `502 Bad Gateway` — **dừng ngay, không thử lại trên tầng giao vận còn lại** |
| **`107`** *(pha đăng nhập: `login`, `CgiLogin`, `GetSalt`)* | `RetNoPower` | **`ErrAuthFailed`** | Tài khoản bị chặn đăng nhập → dừng ngay, không lặp thử mật khẩu |
| **`107`** *(sau đăng nhập: đọc/ghi bảng, `Users`, `ConfigExport`)* | `RetNoPower` | **`ErrAuthorityDenied`** | **`403 Forbidden`** (trên thao tác ghi hoặc đơn bảng) hoặc thoái lui mềm `authorityLimited: true` + `deniedTables`/`deniedMethods` (trên thao tác đọc tổng hợp). Tuyệt đối không nhầm với sai mật khẩu! |
| `205` | `RetRSARequired` | **`ErrRSAHandshakeRequired`** | Kích hoạt chuyển giao vận tự động từ Sofia `:34567` → HTTP CGI `:80` |
| `206`, `207` | `RetAccountLocked`, `RetIPBanned` | **`ErrAccountLocked`** | Dừng ngay mọi lần thử kết nối để tránh kéo dài khóa IP/tài khoản |
| `105`, `124`, `136` | `RetNoLogin`, `RetEncryptError`, `RetCGIFormatError` | **`ErrSessionExpired`** | Phiên/salt/khóa AES hết hạn → tự động đăng nhập lại tối đa 1 lần |
| `109`, `119` | `RetNotFoundFile`, `RetNoFindFile2` | **`ErrNoRecordings`** | Trả danh sách rỗng `[]` (không phải lỗi mạng) |

---

## 5. Khám Phá LAN Qua UDP `:34569` (`discover.go`)

Xiongmai sử dụng gói quảng bá Sofia `IPSearch` trên **UDP cổng `34569`**:

1. **Gói truy vấn (`MsgID = 1530`)**:
   - Đúng **20 byte** tiêu đề Sofia (`0xFF 0x01 0x00 0x00`, `SessionID = 0`, `Seq = 0`, `Total = 0`, `Cur = 0`, `MessageID = 1530` (`0xFA 0x05` LE), `DataLength = 0`), không kèm thân JSON.
   - Phát tới `255.255.255.255:34569` và đồng thời địa chỉ directed broadcast của mọi giao diện IPv4 đang bật (không phải loopback).
2. **Yêu cầu bắt buộc Bind cổng nguồn `:34569`**:
   - Trên phần cứng thực tế (`NBD80N32RA-KL-V3` + 10× `IPC_NT98520_50N20-4L`), thiết bị **phát quảng bá gói phản hồi `MsgID = 1531` tới cổng đích cố định `34569`**, KHÔNG gửi về cổng ephemeral (`:0`) của socket gửi!
   - Nếu client bind `:0`, kết quả quét trên LAN thực tế sẽ là **`0` thiết bị**.
   - `xiongmai.DiscoverUDP` bind `udp4 :34569` với `SO_REUSEADDR` (+ `SO_REUSEPORT` trên Linux/Unix) và `SO_BROADCAST` (chỉ fallback sang `:0` nếu `:34569` bị chiếm dụng), lọc bỏ gói `1530` vọng lại từ chính mình và chỉ nhận `MsgID = 1531`.
3. **Phân tích gói trả lời (`MsgID = 1531`)**:
   - Thân JSON chứa `NetWork.NetCommon` (hoặc các trường ở cấp gốc trên một số biến thể):
     - `HostIP`, `Submask`, `GateWay` (dạng Hex Little-Endian như `"0x5D01A8C0"` → `"192.168.1.93"`).
     - `MAC`, `HostName`, `TCPPort` (mặc định `34567`), `HttpPort`, `UDPPort`, `SSLPort`.
     - `SN` / `SerialNo`, `Version` / `SoftWareVersion`, `BuildDate` / `BuildTime`, `ChannelNum`, `DeviceModel` / `HardWare`.
     - `DeviceType`: `0 = IPC`, `1 = DVR`, `2 = HVR`, `3 = NVR`, `4 = HVR/NVR`.
   - Khử trùng lặp theo thứ tự ưu tiên `SerialNo` → `MAC` → `IP`, sắp xếp tăng dần theo IPv4.
4. **Bổ trợ cổng HTTP `:80`**: Khi quét subnet (nmap), `enrichPort80Xiongmai` gửi `POST /cgi-bin/login.cgi {"Name":"GetPreLoginInfo"}` không cần xác thực tới các máy mở cổng `80` chưa rõ hãng để nhận diện NVR Xiongmai và đọc `TCPPort`.

---

## 6. Các Điểm Dị Biệt Firmware & Công Thức Quy Đổi Xác Minh Thực Địa

1. **Lỗi chính tả `"Conneted"` trong `Status.NatInfo`**:
   - Firmware thực tế trả `{"Status.NatInfo": {"NaInfoCode": "2:...", "NatStatus": "Conneted"}}` (thiếu chữ `'c'`).
   - `GetCloudP2P` chuẩn hóa không phân biệt hoa/thường và xem **cả `"Conneted"` lẫn `"Connected"`** là `online: true`.
2. **Lỗi chính tả `"PlysicalNo"` và `"DirverType"` trong `StorageInfo` & Không có S.M.A.R.T.**:
   - Mỗi đĩa có `PlysicalNo` (thay vì `PhysicalNo`) và mỗi phân vùng có **`DirverType`** (thay vì `DriverType`):
     - `0` → `ReadWrite`
     - `1` → `ReadOnly`
     - `2` → `Redundant`
     - `3` → `Snapshot` *(ghi qua `OPStorageManager` `Action="SetType"` với `"Type": "SnapShot"`)*
   - `TotalSpace` / `RemainSpace` là chuỗi hex tính theo **MB** (ví dụ `"0x001D1C11"` = `1,907,729 MB` ≈ 2 TB).
   - Firmware Xiongmai/XMEye **không cung cấp RPC đọc ATA S.M.A.R.T. hoặc nhiệt độ ổ cứng** (`DiskSmart` / `SMART` / `Storage.Smart*` trả `102`/`607`). `GetDiskHealth` báo cáo trung thực **`smartSupported: false`**, đánh giá sức khỏe (`healthy` / `warning` / `critical`) từ `Status`, `DirverType`, dung lượng trống và mốc thời gian ghi hình (`OldStartTime`/`NewEndTime`).
3. **Định dạng ngày trong tuần của `General.AutoMaintain`**:
   - Đầu ghi đời mới (`NBD80N32RA-KL-V3`) trả tên thứ **dạng ngắn không có tiền tố `"Every"`**: `"AutoRebootDay": "Tuesday"` (hoặc `"Never"`, `"Everyday"`), **không có** `AutoRebootMinute`, và có thêm trường `"AutoDeleteFilesDays": 0`.
   - Firmware cũ hơn trả `"EveryTuesday"`, `"EveryMonday"`, ...
   - `GetAutoReboot` đọc được cả hai dạng; `SetAutoReboot` phát hiện quy ước gốc của thiết bị để giữ nguyên phong cách đặt tên (`"Tuesday"` vs `"EveryTuesday"`) và bảo toàn `AutoDeleteFilesDays` qua RMW không mất mát.
4. **Dấu múi giờ ngược trong `System.TimeZone.timeMin` (phút về phía Tây UTC!)**:
   - `NetWork.NetNTP.TimeZone` trên NVR chỉ là chỉ số enum (ví dụ `14`), không phản ánh trực tiếp độ lệch phút.
   - Bảng chuẩn là **`System.TimeZone`** với **`timeMin`** tính bằng **số phút về phía Tây của UTC** (phạm vi `[-840..840]`):
     $$\text{timeMin} = -\text{offsetMinutesEastOfUTC}$$
     - **UTC+07:00 (Việt Nam / Bangkok / Hà Nội)** → **`timeMin = -420`**
     - **UTC+00:00** → **`timeMin = 0`**
     - **UTC-05:00** → **`timeMin = +300`**
   - Quy tắc DST và định dạng ngày/giờ nằm ở `General.Location` (`DSTRule`: `"Off"`/`"On"`, `DSTStart`/`DSTEnd{Year,Month,Week,Day,Hour,Minute}`, `DateFormat`, `DateSeparator`, `TimeFormat`).
5. **Tên bảng phân biệt hoa/thường chính xác**:
   - **`NetWork.Upnp`** (chữ `U` hoa, `pnp` thường) — gọi `NetWork.UPNP` trả **`Ret = 607`**.
   - **`Alarm.NetIPConflict`** — gọi `Alarm.IPConflict` trả **`Ret = 607`**.
   - Các lệnh `1360` Ability dùng tên trần **không có tiền tố `Ability.`** (ví dụ `MotionArea`, `BlindCapability`, `SystemFunction`).
6. **Lưới chuyển động động (`MotionArea`: `16×12` NVR vs `22×18` IPC)**:
   - Đầu ghi `NBD80N32RA-KL-V3` báo `MotionArea`: **`16 × 12`**, trong khi `IPC_NT98520_50N20-4L` báo **`22 × 18`**.
   - `Detect.MotionDetect.[ch].Region` là mảng 32 chuỗi bitmask hex (`"0x0000FFFF"` cho 16 cột, `"0x003FFFFF"` cho 22 cột), bit `c` ứng với cột `c`.
   - `GetMotion` / `SetMotion` tự đọc `1360 MotionArea` và chạy `ResampleMotionGrid` (ánh xạ tâm ô + bảo vệ ô đơn lẻ không bị mất khi hạ độ phân giải) để chuyển đổi hai chiều không mất mát giữa lưới gốc thiết bị và lưới chuẩn `22×18` của `kspcam`.
7. **Hệ tọa độ OSD & Vùng che riêng tư (`0..8192` ↔ `704×576` PAL)**:
   - `AVEnc.VideoWidget.[ch].Covers[]`, `ChannelTitleAttribute.RelativePos` và `TimeTitleAttribute.RelativePos` dùng hệ tọa độ **`[left, top, right, bottom]` trên `0..8192`**.
   - `PrivacyMaskFromXM8192` / `PrivacyMaskToXM8192` quy đổi hai chiều sang khung `704×576` PAL, giới hạn số vùng theo `1360 BlindCapability.BlindCoverNum` (mặc định `4`), đồng bộ cả `EncodeBlend` và `PreviewBlend`, đồng thời giữ nguyên các thuộc tính tiêu đề và kích thước mảng `Covers` gốc của firmware.
8. **Hành vi `bypass@*` trên `NBD80N32RA-KL-V3`**:
   - Trên `NBD80N32RA-KL-V3` kết nối với các IPC SmartNet, các lệnh `bypass@*` trả về **`Ret = 607`**.
   - `encode.go` vẫn giữ cơ chế thử `bypass@AVEnc.Encode.[nDig]` cho các HVR hỗ trợ, sau đó tự fallback về `AVEnc.Encode` và cuối cùng `NetWork.ChnStatus` (`CurRes: "1080P/720P"`).
   - Toàn bộ nhóm lệnh Media/Events (`AVEnc.VideoColor.[ch]`, `AVEnc.VideoWidget.[ch]`, `Record.[ch]`, `Detect.*.[ch]`, `fVideo.Volume.[ch]`) ưu tiên truy cập trực tiếp bảng cục bộ có chỉ số kênh `<Base>.[ch]` (fallback `<Base>`).
9. **Phân tách bảng SMD/AI giữa IPC và NVR**:
   - Camera IP độc lập (`IPC_NT98520_50N20-4L`) dùng **`Detect.HumanDetection.[ch]`** (`Enable`, `Sensitivity`, `PedRule`).
   - Đầu ghi NVR (`NBD80N32RA-KL-V3`) trả `607` cho `Detect.HumanDetection`, thay vào đó dùng **`Detect.Analyze.[ch]`** (`RuleConfig.PEARule.PerimeterRule.{TypeHuman, TypeVehicle}`) kết hợp **`Detect.CarShapeDetection.[ch]`** (`Enable`, `Level`).
10. **Quy đổi `GOP`, Địa chỉ IP Hex Little-Endian, `MainFormat` kép & Lệnh `ZoomTile`**:
    - `Video.GOP` lưu theo **giây (`1..12s`)** → nhân `FPS` khi đọc và làm tròn `round(gopFrames / fps)` khi ghi.
    - IPv4 trong `NetWork.NetCommon`, `NetWork.NetDNS`, `NetWork.NetIPFilter`, `NetWork.Wifi` và UDP `1531` lưu dạng Hex Little-Endian (`"0x5D01A8C0"` ↔ `"192.168.1.93"`).
    - `MainFormat` / `ExtraFormat` có thể là object `{...}` hoặc mảng `[{...}]` tùy firmware → `extractFormatMap` xử lý cả hai.
    - Lệnh thu phóng PTZ trong `OPPTZControl` viết đúng theo firmware là **`"ZoomTile"`** (không phải `"ZoomTele"`). Lệnh di chuyển gửi `Preset: 65535`, còn lệnh preset (`GotoPreset` / `SetPreset` / `ClearPreset`) gửi `Preset: 1..255` và `Step: 0`.
11. **Đường dẫn RTSP & Tách vỏ khung phát lại `XMHead` (`frames.go`, `playback.go`)**:
    - RTSP chuẩn:
      ```text
      rtsp://<user>:<pass>@<host>:554/user=<user>_password=<pass>_channel=<1..N>_stream=<0|1>.sdp?real_stream
      ```
    - Khung media `XMHead` xuyên ranh giới gói Sofia `1424` / WebSocket `HttpPlayBack`:
      - `00 00 01 FC` / `FE`: Tiêu đề I-Frame **16 byte** (`fps` tại `[5]`, mốc thời gian nén 32-bit LE tại `[8:12]`, `uint32` LE độ dài tại `[12:16]`).
      - `00 00 01 FB`: Tiêu đề P-Frame mở rộng **16 byte** (`uint32` LE độ dài tại `[12:16]`).
      - `00 00 01 FD`: Tiêu đề P-Frame **8 byte** (`uint32` LE độ dài tại `[4:8]`).
      - `00 00 01 FA` / `F9`: Tiêu đề Audio/Info **8 byte** (`uint16` LE độ dài tại `[6:8]`, tự bỏ qua khi đóng gói luồng video).
    - `XMFrameDemuxer` (`frames.go`) xuất trực tiếp `dahua.MediaFrame` Annex-B H.264/H.265 với mốc thời gian đơn điệu nội suy theo giờ thực giữa các I-Frame (thuần Go, không cần tệp tạm), trong khi `XMStreamExtractor` (`playback.go`) xuất MP4 `+faststart` (`-c:v copy -an`, 0% CPU transcode) với `ObservedFPSRational()` khớp `1.000×` thời gian thực cho cả camera VFR.

---

## 7. Hồ Sơ Thiết Bị Thực Địa Đã Xác Minh

### 7.1 Hồ Sơ A — Cụm NVR Dual-Stack 32 Kênh + 10 Camera IP Sofia Độc Lập

Xác minh qua UDP `:34569` (`DiscoverUDP`), `1020 SystemInfo`, `NetWork.ChnStatus` và `NetWork.RemoteDeviceV3` trên mạng LAN `192.168.1.0/24`:

| IP LAN | Vai trò | Model phần cứng | Firmware (`SoftWareVersion`) | Ngày build | Kênh | Cổng mở | Đặc tính nổi bật |
|---|---|---|---|---|---|---|---|
| `192.168.1.93` | **NVR** | `NBD80N32RA-KL-V3` (`DeviceType: 4`) | `V4.03.R11.H778024R.12201.140000.0000000` | `2024-03-26 18:38:24` | 32 IP (`VideoIn:0, Dig:32`) | `80, 554, 34567` | Chấp nhận **cả Sofia `:34567` (`MD5_8`) lẫn HTTP CGI `:80` (RSA+AES)**; 1× HDD SATA ~2 TB (`TotalSpace: 0x001D1C11` = `1,907,729 MB`, `Status: 0`); `MotionArea 16×12`; `OPLogQuery` 128 dòng/trang; `Users`/`Groups`/`ConfigExport` trả `Ret=107` với tài khoản kiểm thử |
| `192.168.1.94` – `192.168.1.97`, `.107`, `.111`, `.112`, `.114`, `.116`, `.117` *(10 mắt)* | **IPC** | `IPC_NT98520_50N20-4L` (`DeviceType: 0`) | `V5.00.R02.H65689J6.10000.140100.0000000` | `2022-09-27 18:57:59` | 1 (`VideoIn:1, AudioIn:1`) | `34567` *(chỉ Sofia)* | Camera IP 8 MB Flash ghép vào CH02–CH11 của NVR (`1080P/720P`); `OPSnap` trả ảnh JPEG ~108 KB; `MotionArea 22×18`; `Camera.SupportIntellDoubleLight = 1`; có `Detect.HumanDetection` và `Uart.PTZPreset`; trả `Ret=107` cho bảng quản trị khi dùng tài khoản hạn chế quyền |

*(Ngoài 10 kênh SmartNet kết nối trên, NVR có CH01 cấu hình `Offline`, CH12 ONVIF `LoginFailed`, và CH13–CH32 trạng thái `NoConfig`.)*

### 7.2 Hồ Sơ B — Đầu Ghi NVR 16 Kênh RSA-Hardened (`NBD80S16S-KL`)

- **Model / Phần cứng:** `NBD80S16S-KL` (`16` kênh IP `DigChannel: 16`, `VideoInChannel: 0`, LAN `192.168.77.138`)
- **Firmware:** `V4.03.R11.C6380233.12201.140000.0000000` (Build `2023-04-14 13:11:09`)
- **Cổng:** HTTP `80`, Sofia TCP `34567` *(trả `Ret = 205` cho `MD5_8` → tự động chuyển sang HTTP CGI `:80` RSA-1024 + AES-128-CBC)*, RTSP `554`
- **Ổ cứng (`StorageInfo`):** `0x000E8E0D` ($\approx 953.8\text{ GB}$ / $1\text{ TB}$), đang ghi hình bình thường (`Status: 0`)
- **Ánh xạ tài khoản quản trị (`GetRandomUser` + `System.ExUserMap`):**

| Vai trò | Username | Password | Ghi chú |
|---|---|---|---|
| **Admin chính (`RandomUser`)** | `admin1` | `<REDACTED>` | `CGITransport` tự ánh xạ `admin` → `admin1` qua `/cgi-bin/resetpwd.cgi` (`GetDevInfo` + `GetRandomUser`) và đồng bộ `EffectiveUsername()` cho RTSP/Snapshot |
| **Admin dự phòng** | `admin2` | `<REDACTED>` | Tài khoản dự phòng đồng bộ quyền + `System.ExUserMap` cho RTSP `:554` |
| **Tài khoản HDMI cục bộ** | `pymid` | `<REDACTED>` | Tài khoản `AutoLogin` trên màn hình HDMI tại chỗ |

- **Bố trí kênh IP (`NetWork.RemoteDeviceV3`):** 10 kênh RTSP `Connected` (`1080P/D1`, `1080P/704x576`, `1080P/VGA`, `1080P/QVGA`), 2 kênh `Offline`, 5 kênh `NoConfig` (`SingleConnId = "0x00000000"`, tự động bỏ qua khi liên kết kênh).
