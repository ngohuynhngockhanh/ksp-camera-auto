# GEMINI.md — Bộ Não Thứ Hai & Test Harness Context (ksp-camera-auto)

> **Mục đích tài liệu:** Đây là tài liệu tri thức trung tâm (Second Brain / Architecture & Harness Context) dành cho AI Agent (Gemini, Hermes, Claude...) và lập trình viên khi tham vấn, phát triển, gỡ lỗi, kiểm thử và mở rộng dự án `ksp-camera-auto`. Mọi quy ước, đặc tả giao thức gói tin, sơ đồ kiến trúc, gotchas thực địa và blueprint test harness đều được đối chiếu trực tiếp từ codebase thực tế.

---

## 1. Tổng quan dự án & Triết lý thiết kế

`ksp-camera-auto` (`kspcam`) là hệ thống backend & giao diện quản trị nhúng chuyên dụng cho việc **dò tìm (discovery), cấu hình hàng loạt (bulk configuration), chẩn đoán sức khỏe và xuất trích xuất ghi hình** cho hệ thống Camera IP & Đầu ghi NVR đa hãng (**Dahua / KBVision**, **Hikvision**, **Tiandy**).

### 1.1 Triết lý cốt lõi (Core Philosophy)
1. **Thuần Go & Static Binary (`CGO_ENABLED=0`)**:
   - Bản build mặc định không sử dụng cgo, không phụ thuộc vào bất kỳ thư viện C động bên ngoài nào (như glibc hay vendor dynamic SDKs).
   - Cho phép cross-compile siêu nhẹ thành một file thực thi tĩnh duy nhất cho đa kiến trúc Linux (`linux/amd64`, `linux/armv7`, `linux/arm64`), sẵn sàng triển khai trên Raspberry Pi, Orange Pi, Edge Box, thiết bị Gateway x86/ARM hoặc Router công nghiệp.
2. **An toàn thiết bị là số 1 (Safety First - Sequential Execution)**:
   - Các thao tác điều chỉnh codec, độ phân giải, framerate, GOP và bitrate sẽ làm khởi động lại bộ mã hóa phần cứng (DSP/ISP encoder) của camera, gây ngắt luồng video và tăng vọt tải CPU/bus.
   - Ứng dụng áp dụng nguyên tắc **thực thi tuần tự (sequential execution)** tuyệt đối trên từng camera trong danh sách bulk để chống sập mạng LAN, chống tràn bảng socket switch/router và tránh làm treo watchdog phần cứng của camera.
3. **Xác nhận đọc lại (Read-back Verification - Tri-State)**:
   - Firmware camera giám sát thường chấp nhận các tham số không được phần cứng hỗ trợ bằng mã trả về `200 OK` hoặc `result: true` nhưng sau đó âm thầm bỏ qua.
   - Mọi thao tác ghi (PUT/Set) bắt buộc phải có bước đọc lại (GET/Read) ngay sau đó để đối chiếu thực tế (Tri-state: Exact Match, Clamped/Degraded, Unchanged Failure).
4. **Giao diện Web nhúng (Single-file Distribution)**:
   - Toàn bộ tài nguyên Web SPA (HTML, CSS, JS, Icon, Thư viện Timeline) được đóng gói trực tiếp vào binary Go thông qua chỉ thị `go:embed static`. Không cần cài đặt Node.js hay Nginx ở môi trường production.
5. **Bảo mật dữ liệu tại chỗ (Encrypted-at-Rest)**:
   - Mật khẩu thiết bị lưu trữ trong `cameras.yaml` được mã hóa tự động bằng thuật toán AES-256-GCM với tiền tố `enc:<base64>`.

### 1.2 Chuẩn Branding & Nhận Diện Thể Loại (Billiards vs Pickleball / Sport)
- **Sân Thể Thao / Pickleball (Ví dụ node `inut_204_160`)**:
  - `logo_header`: `https://vnmap-backend.inut.vn/uploads/highlightsports_04f6233a64.png`
  - `logo_header_text`: `Highlight Sport - Tải clip và Livestream Thể thao`
  - `custom_hashtags`: `Tìm hiểu thêm tại BilliardLive.IO.VN\n#<TênSân> #cameralive #highlightsports #livestream_pickleball #INUTlive`
- **Quán Bida (Billiards - Mặc định cho hầu hết các quán khác)**:
  - `logo_header`: `https://vnmap-backend.inut.vn/uploads/bidalive_efd101c4e6.png`
  - `logo_header_text`: `Billiard Live - Tải clip bàn bida và livestream`
  - `custom_hashtags`: `Tìm hiểu thêm tại BilliardLive.IO.VN\n#<TênQuán> #BILLIARDSlive #INUTlive #highlightsports`
- **Quy tắc bảo tồn (Preservation vs Overwrite Policy)**:
  - Luôn **tôn trọng và giữ nguyên** toàn bộ thông tin branding đã có sẵn của quán/sân (`ui_title`, `logo_livestream`, `logo_header`, `logo_header_text`, `ui_bg`, `custom_hashtags`).
  - CHỈ ghi đè khi người dùng **nói rõ từ khóa "ghi đè"** (hoặc yêu cầu reset/overwrite branding).


### 1.3 Kỷ Luật An Toàn Lưu Trữ & Thẻ Nhớ (Storage Safety & Format Policy)
- **CẤM TỰ Ý FORMAT DƯỚI MỌI HÌNH THỨC (Strictly Forbidden Self-Formatting)**:
  - Tuyệt đối **KHÔNG ĐƯỢC tự ý** chạy lệnh format (`mkfs.f2fs`, `mkfs.ext4`, `mkfs.vfat`, `dd`, `fdisk`) trên bất kỳ ổ đĩa, thẻ nhớ hay phân vùng nào khi chưa có lệnh từ người dùng.
- **QUY TRÌNH HỎI XÁC NHẬN KỸ CÀNG (Two-Step Confirmation with Risk Disclosure)**:
  - Khi người dùng bảo "format" hoặc yêu cầu format thẻ nhớ, AI Agent **BẮT BUỘC PHẢI HỎI LẠI XÁC NHẬN KỸ CÀNG**, tuyệt đối không tự tiện format ngay:
    1. Nêu rõ Tên node / IP thiết bị (ví dụ: `inut_207_18` - `77.88.207.18`).
    2. Nêu rõ Thiết bị ổ đĩa và phân vùng mục tiêu (ví dụ: `/dev/mmcblk0p1` thẻ nhớ ngoài, cam kết cách ly hoàn toàn ổ boot eMMC `/dev/mmcblk2`).
    3. Nêu rõ Định dạng và Dung lượng (ví dụ: F2FS, 58 GB).
    4. Cảnh báo rõ: Toàn bộ video clip ghi hình hiện có trong `/media/usb1` sẽ bị xóa hoàn toàn.
  - **CHỈ ĐƯỢC PHÉP THỰC HIỆN** sau khi người dùng đã đọc cảnh báo và phản hồi xác nhận lần 2 đồng ý tiến hành.
- **CẤM ĐƯA THẺ NHỚ NGOÀI VÀO `/etc/fstab` (Zero External Storage in fstab)**:
  - Tuyệt đối **KHÔNG ĐƯỢC** thêm phân vùng thẻ nhớ `/dev/mmcblk0p1` vào `/etc/fstab`. Nếu thiết bị thiếu thẻ nhớ hoặc thẻ nhớ lỗi sector phân vùng, `systemd` sẽ dừng quá trình khởi động và rơi vào Emergency Mode (treo boot hoàn toàn, mất mạng/SSH, brick từ xa).
- **QUY TRÌNH AUTOMOUNT FIX `errors=continue` CHO MỌI NODE (Bắt Buộc Trong Golden Hardening)**:
  - Quản lý thẻ nhớ 100% qua udev automount, không phụ thuộc fstab:
    1. Tạo 3 file cấu hình trong `/etc/media-automount.d/`:
       - `/etc/media-automount.d/f2fs` & `/etc/media-automount.d/auto` (**CẢNH BÁO SỐNG CÒN**: `f2fs` chỉ hỗ trợ `errors=continue` từ Linux kernel `6.3+` trở lên; trên mọi box kernel `< 6.3` — bao gồm `4.4.x`, `5.15.x`, `6.1.63-current-rockchip64`, `6.1.115-vendor-rk35xx`, `6.1.155-ophub` — **BẮT BUỘC đặt `AUTOMOUNT_OPTS="noatime,users"` cho cả `f2fs` lẫn `auto`**, kèm override `/etc/systemd/system/media-automount@.service.d/override.conf` `[Service]\nType=oneshot`, nếu không khi cúp điện/reboot kernel sẽ báo `F2FS-fs: Unrecognized mount option "errors=continue"` làm mất mount `/media/usb1` và rơi về `Watch-Only`!):
         ```sh
         # Trên kernel >= 6.3 (ví dụ 6.6.x / 6.12.x sunxi64):
         AUTOMOUNT_OPTS="errors=continue,noatime,users"
         # Trên kernel < 6.3 (4.4.x, 5.15.x, 6.1.63, 6.1.115, 6.1.155-ophub):
         # AUTOMOUNT_OPTS="noatime,users"
         AUTOMOUNT_TYPE="f2fs"
         ```
       - `/etc/media-automount.d/ext4`:
         ```sh
         AUTOMOUNT_OPTS="errors=continue,noatime,users"
         AUTOMOUNT_TYPE="ext4"
         ```
       - `/etc/media-automount.d/auto`:
         ```sh
         # Dùng "errors=continue,noatime,users" trên kernel >= 6.3; dùng "noatime,users" trên kernel < 6.3
         AUTOMOUNT_OPTS="noatime,users"
         AUTOMOUNT_TYPE="auto"
         AUTOMOUNT_DIR="${mediadir}/usb${device_num:-1}"
         ```
    2. Kiểm tra và dọn sạch `/dev/mmcblk0p1` ra khỏi `/etc/fstab` (chỉ giữ lại `/` và `/tmp`).
    3. Remount nóng trực tiếp mà **KHÔNG CẦN FORMAT THẺ, KHÔNG CẦN REBOOT MÁY, BẢO TOÀN 100% VIDEO**:
       ```bash
       mount -o remount,noatime,errors=continue /media/usb1
       ```
    4. *Hiệu quả:* Gặp bad sector vật lý thì kernel tự bỏ qua và tiếp tục ghi đè không bị remount-ro; rút thẻ ra thì box vẫn boot vào Linux bình thường, mạng và SSH luôn online.
- **QUY TẮC GỠ BỎ `netwatch.service` TRONG GOLDEN HARDENING (Mandatory Netwatch Removal)**:
  - Khi kiểm tra hoặc tối ưu bất kỳ node nào trong fleet, nếu phát hiện có dịch vụ `netwatch.service` / `/usr/local/bin/netwatch_loop.sh` (kịch bản ping gateway rồi bắn `echo b > /proc/sysrq-trigger` làm sập nguồn cứng và ngắt ghi hình LAN khi rớt mạng WAN), **BẮT BUỘC phải tắt và khóa vĩnh viễn (`disable` + `mask`) dịch vụ `netwatch`**, đồng thời khóa `kernel.sysrq = 0`:
    ```bash
    systemctl stop netwatch.service 2>/dev/null || true
    systemctl disable netwatch.service 2>/dev/null || true
    systemctl mask netwatch.service 2>/dev/null || true
    pkill -9 -f netwatch_loop.sh 2>/dev/null || true
    rm -f /usr/local/bin/netwatch_loop.sh /root/netwatch_installer.sh 2>/dev/null || true
    ```
- **QUY TẮC BẮT BUỘC CHO BOX ALLWINNER (`sunxi` / `sunxi64` — X96Q / H313 / H616 / H3 / H5 / H6) — GIỚI HẠN CPU QUANH `~800 MHz` + HARDWARE WATCHDOG (Chống Treo Cứng)**:
  - **Nhận diện:** `uname -r` chứa `sunxi` / `sunxi64` hoặc `/proc/device-tree/model` là bo mạch Allwinner (đặc biệt `hechuang,x96-q DDR3L v5.1` bin `speed0` hay treo cứng khi nhảy lên `1.512 GHz @ 1.10V`).
  - **Giới hạn trần CPU quanh `~800 MHz`:** Trên H313/H616 X96Q khóa `MIN=600000`, **`MAX=792000`** (`792 MHz`), `GOVERNOR=schedutil` (trên SoC Allwinner khác chọn nấc lớn nhất `<= 816000` kHz trong `scaling_available_frequencies`). Mức `600–792 MHz` giữ điện áp `vdd-cpu` cố định `0.90V`, cắt bão ngắt I2C vào `AXP313a` về `0` và vẫn dư `~85–92%` CPU idle khi ghi hình copy stream.
  - **Không chỉ sửa `/etc/default/cpufrequtils`** (nhiều bản Armbian không bật service `cpufrequtils`) — **BẮT BUỘC** tạo script `/usr/local/sbin/inut-cpu-limit.sh` + systemd unit `/etc/systemd/system/inut-cpu-limit.service` (`After=sysinit.target`, `Before=pm2-root.service multi-user.target`, `Type=oneshot`, `RemainAfterExit=yes`) ghi trực tiếp vào `/sys/devices/system/cpu/cpufreq/policy*/{scaling_governor,scaling_min_freq,scaling_max_freq}` và `systemctl enable --now inut-cpu-limit.service`.
  - **Kích hoạt Hardware Watchdog (`sunxi-wdt`, `/dev/watchdog0`):** Tạo `/etc/systemd/system.conf.d/watchdog.conf` với `[Manager]`, **`RuntimeWatchdogSec=14s`** (bắt buộc `<= 15s` vì giới hạn phần cứng `sunxi-wdt` là `16s`), `RebootWatchdogSec=2min` → nếu kernel/SoC treo cứng sẽ tự reset trong 14s, không phải rút cắm nguồn tay.
  - **Dọn xung đột WiFi/BT SDIO (box chạy LAN `end0`/`eth0`) & F2FS `nodiscard`:** Nếu không dùng WiFi/BT, blacklist `xradio_wlan`, `xr819`, `sprdwl_ng`, `uwe5622_bsp_sdio`, `sprdbt_tty`, `hci_uart`, `bluetooth` trong `/etc/modprobe.d/blacklist-wifi-sdio.conf`, `disable + mask` `aw859a-wifi`, `aw859a-bluetooth`, `wpa_supplicant`, `ifup@wlan0`, dọn `rmmod` lỗi trong `/etc/rc.local`. Trên thẻ F2FS kernel `>= 6.3`, thêm `nodiscard` vào `/etc/media-automount.d/f2fs` (`errors=continue,noatime,nodiscard,users` — không đặt `nodiscard` cho `auto`/`exfat`, tuyệt đối không format thẻ).

### 1.4 Quy Tắc SSH Trực Tiếp Vào Edge Node (Direct SSH — TUYỆT ĐỐI KHÔNG Nhảy Qua Ansible)
- **Kết nối trực tiếp qua mạng Tinc VPN (`tun0` — `77.88.0.0/16`)**:
  - Máy trạm này đã thông tuyến trực tiếp tới toàn bộ dải Edge Box `77.88.200.* .. 77.88.207.*` và đã lưu cặp khóa chuẩn lấy từ `macbookpro@192.168.30.73` tại **`~/.ssh/id_rsa_macbook`** (public key: **`~/.ssh/id_rsa_macbook.pub`**, fingerprint `SHA256:pF1qNoPCKSdm/3TxR4vSPhb4o0ksZZPxNc5Lutzh42Y`) kèm cấu hình tự động trong `~/.ssh/config`.
  - **Khi cần kiểm tra, gỡ lỗi, đọc log hoặc cập nhật trực tiếp một Edge Node**: Bắt buộc chạy SSH/SCP **1-hop trực tiếp**:
    ```bash
    ssh root@77.88.<subnet>.<host> "<command>"
    # Hoặc chỉ định tường minh key:
    ssh -i ~/.ssh/id_rsa_macbook root@77.88.<subnet>.<host> "<command>"
    ```
  - **CẤM chạy SSH lồng 2 tầng (`ssh root@172.16.5.180 "ssh root@77.88.x.y ..."` )**: Việc nhảy trung gian qua máy chủ Ansible `172.16.5.180` vừa thừa thãi vừa dễ gây vỡ dấu nháy shell (`'` / `"` / `|`), dẫn đến chạy nhầm lệnh hệ thống ngay trên máy chủ Ansible. Chỉ kết nối vào `172.16.5.180` khi thực sự cần chạy `ansible-playbook` hàng loạt.
---

## 2. Bản đồ kiến trúc hệ thống (System Architecture)

### 2.1 Cấu trúc thư mục & Mô tả thành phần (Package Layout)

```
ksp-camera-auto/
├── cmd/
│   ├── kspcam/                 # Entrypoint chính: parse flags, nạp config/inventory, web server :2028, stdio MCP (--mcp)
│   └── nvrdiag/                # CLI tool chẩn đoán, kiểm tra nhanh kênh NVR và sức khỏe luồng
├── internal/
│   ├── config/                 # Quản lý YAML config, crypto AES-256-GCM, quản lý kho Inventory (thread-safe RWMutex)
│   ├── camera/                 # Lớp trừu tượng hóa Camera interface, factory Open(), capability interfaces
│   ├── bulk/                   # Bộ điều phối thực thi tuần tự (bulk apply), credtest brute-force kiểm tra tài khoản
│   ├── server/                 # Web server HTTP, session auth, rate limiter, snapshot cache, SSE streaming, NVR watchdog, Anti-A, Traffic & MCP routes
│   ├── shinobi/                # Pure Go client cho Shinobi NVR REST API: CRUD monitor, stream states, videos, manual trigger 2-way sync
│   ├── mcp/                    # Embedded Model Context Protocol (MCP) Server: JSON-RPC 2.0, Stdio & SSE transports, 35+ tools
│   ├── traffic/                # Pure Go AF_PACKET raw socket network sniffer (iftop-style), EWMA rate engine, on-demand streaming (0% idle CPU)
│   ├── redbida/                # Module giao tiếp MQTT / Node-RED cho hệ thống bàn bida (catalog, on-demand preset)
│   ├── dahua/                  # Protocol client Dahua/KBVision DVRIP (TCP 37777/8888): framing nhị phân, 2-step MD5, JSON-RPC
│   ├── isapi/                  # Protocol client Hikvision ISAPI: HTTP Digest Auth (RFC 2617), GET-modify-PUT XML engine
│   ├── hik/                    # Adapter Hikvision bọc isapi.Client, chuẩn hóa kênh (0-based -> 101/201), native IMKH download
│   ├── hiksdk/                 # Backend Cgo tùy chọn cho Hikvision Port 8000 HCNetSDK (NET_DVR_STDXMLConfig) qua build tag `hiksdk`
│   ├── tiandy/                 # Adapter Tiandy đa tầng (Dual-plane): RTSP media plane + ISAPI session config plane
│   ├── discovery/              # Quét mạng LAN: ONVIF (3702), Dahua UDP (37810), Hik SADP (37020), Nmap TCP scan
│   ├── importer/               # Import camera từ nguồn ngoài (Shinobi monitor JSON) với tự động nhận diện vendor
│   ├── nvrhealth/              # Thuật toán phân loại sức khỏe ghi hình NVR, tính toán khoảng trống timeline
│   ├── mediaexport/            # Bộ trích xuất video song song qua luồng RTSP (Fast MP4/MKV)
│   └── localrecorder/          # Ghi hình luồng RTSP trực tiếp lưu trữ cục bộ
├── web/                        # Giao diện Web SPA nhúng (HTML/JS/CSS, qrcode, vis-timeline, Shinobi tab) qua go:embed
├── docs/                       # Đặc tả chi tiết giao thức, tài liệu gotchas thực địa và help articles (24 bài)
├── tools/                      # Công cụ phụ trợ: docgen (kiểm tra coverage help), hik-oracle (test port 8000 C++)
└── tests/                      # Playwright E2E UI test suite & UI fixtures
```

### 2.2 Sơ đồ kiến trúc tổng thể (System Architecture Diagram)

```mermaid
graph TD
    Client[Web Browser / REST Client / Mobile] -->|HTTP / SSE / REST API| Server[internal/server]
    AIAssistant[AI Assistant: Antigravity / Claude / Cursor] -->|Stdio JSON-RPC 2.0 / CLI --mcp| MCPServer[internal/mcp: Embedded MCP Server]
    AIAssistant -->|HTTP / SSE /mcp on :2028| Server

    subgraph Web & Core Layer
        Server -->|go:embed| EmbeddedUI[web/static: HTML/JS/CSS/Vis-Timeline/Shinobi Tab]
        Server -->|Auth & Limiter| SessionEngine[sessionStore & loginLimiter]
        Server -->|Singleflight Cache| SnapCache[snapshotCache]
        Server -->|Cron Loop 15s| NVRWatchdog[nvrWatchdog Engine]
        Server -->|CRUD & Encrypted Storage| Inventory[internal/config: Inventory & AES-GCM Crypto]
        Server -->|L2/L3 Discovery| Discovery[internal/discovery]
        Server -->|Monitor JSON Import| Importer[internal/importer]
        Server -->|MCP Transport| MCPServer
        Server -->|Shinobi REST Routes| ShinobiEngine[internal/shinobi: Go Shinobi Client & Sync Engine]
    end

    subgraph Orchestration & Tool Execution Layer
        MCPServer -->|31+ Registered Tools| BulkEngine[internal/bulk: Sequential Task Orchestrator]
        MCPServer -->|Tool Handlers| CamInterface[internal/camera: Camera Interface & Capabilities]
        MCPServer -->|Tool Handlers| Inventory
        MCPServer -->|Tool Handlers| Discovery
        MCPServer -->|Shinobi Tools| ShinobiEngine
        MCPServer -->|RedBida Tools| RedbidaEngine[internal/redbida: MQTT Client & Catalog Engine]
        BulkEngine -->|Device Loop| CamInterface
    end

    subgraph Vendor Protocol Adapters & Shinobi Media Plane
        CamInterface -->|Vendor: Dahua / KBVision| DahuaAdapter[dahuaCamera]
        CamInterface -->|Vendor: Hikvision| HikAdapter[hikCamera]
        CamInterface -->|Vendor: Tiandy| TiandyAdapter[tiandyCamera]
        ShinobiEngine -->|REST API :8080 APIKey/GroupKey| ShinobiNVR[(Shinobi NVR Service on 127.0.0.1:8080)]
        ShinobiNVR -.->|Direct RTSP Ingestion| DevDahua[(Dahua / KBVision Cameras & NVRs)]
        ShinobiNVR -.->|Direct RTSP Ingestion| DevHikLAN[(Hikvision LAN Cameras & NVRs)]
        ShinobiNVR -.->|Direct RTSP Ingestion| DevTiandy[(Tiandy Cameras & NVRs)]
    end

    subgraph Transport & Wire Protocols
        DahuaAdapter -->|TCP 37777 / 8888 DVRIP| DahuaProto[internal/dahua: 32B Binary Frame + JSON-RPC]
        DahuaAdapter -->|HTTP 80 / RTSP 554| DahuaMedia[HTTP Snapshot & RTSP Playback]

        HikAdapter -->|HTTP 80 ISAPI Digest| ISAPIEngine[internal/isapi: RFC 2617 + XML Mutation]
        HikAdapter -.->|Port 8000 Cgo SDK| HikCgoSDK[internal/hiksdk: HCNetSDK NET_DVR_STDXMLConfig]
        HikAdapter -->|RTSP 554 Parallel| MediaExport[internal/mediaexport: FastMP4 Engine]

        TiandyAdapter -->|ISAPI Session CGI| ISAPIEngine
        TiandyAdapter -->|RTSP 554 Parallel| MediaExport
    end

    subgraph Physical Hardware Devices
        DahuaProto --> DevDahua
        ISAPIEngine --> DevHikLAN
        HikCgoSDK --> DevHikNAT[(Hikvision Port 8000 NAT Devices)]
        MediaExport --> DevTiandy
    end
```

### 2.3 Luồng dữ liệu Web UI / REST API / SSE / Auth & Token Matrix

#### Cơ chế Xác thực & Phân quyền (Authentication & Authorization)
- **Cookie Session**: `kspcam_session` chứa 32-byte hex cryptographically random token, thời hạn 12 giờ lưu trong bộ nhớ `sessionStore`.
- **Phân quyền Role-based**:
  - `admin`: Toàn quyền cấu hình camera, đổi mật khẩu, reboot thiết bị, định dạng ổ đĩa storage, sửa OSD, quét mạng, quản lý Shinobi NVR, cấu hình MCP.
  - `viewer`: Chỉ đọc danh sách camera, xem snapshot, xem live stream MJPEG, tra cứu playback recordings, xem danh sách monitor Shinobi và lấy playback-token.
- **Phòng chống Brute-force (`loginLimiter`)**: Khóa IP 30 phút (`login_lockout_minutes: 30`) sau 5 lần đăng nhập thất bại liên tiếp (`login_max_attempts: 5`).
- **HMAC Playback Token**:
  - `HMAC-SHA256(dlKey, id|channel|start|end|fast|download|exp)` được sinh từ `GET /api/playback-token`.
  - Cho phép người dùng quét mã QR bằng điện thoại di động để xem trực tiếp hoặc tải video ghi hình mà không cần nhập tài khoản/mật khẩu quản trị.
- **Xác thực MCP Server**:
  - Hỗ trợ xác thực qua API Key truyền trong header `X-MCP-Key`, `Authorization: Bearer <key>`, hoặc query `?key=...`.
  - Cho phép kết nối Loopback nội bộ (`127.0.0.1`, `::1`, `localhost`) không cần mật khẩu khi `allow_unauthenticated_loopback: true`.

#### Ma trận Tuyến API (REST API Route Matrix)

| Tuyến Đường (Route) | Phương Thức | Quyền Hạn | Request Payload / Params | Phản Hồi (Response) | Mục Đích Sử Dụng |
|---|---|---|---|---|---|
| `/login` | `GET`, `POST` | Public | Form: `username`, `password` | `302 Redirect` / `401 Unauthorized` | Đăng nhập hệ thống & cấp phát session cookie |
| `/logout` | `GET`, `POST` | Public | None | `302 Redirect` | Hủy session và xóa cookie |
| `/healthz` | `GET` | Public | None | `200 ok` | Liveness health check |
| `/api/config` | `GET` | Viewer/Admin | None | `{maxReviewHours, role}` | Lấy cấu hình khởi tạo cho Web UI |
| `/api/cameras` | `GET` | Viewer/Admin | None | `[]deviceView` | Lấy danh sách camera trong kho inventory |
| `/api/cameras` | `POST` | Admin | `cameraUpsertReq` (JSON) | `deviceView` | Thêm mới hoặc cập nhật camera vào kho |
| `/api/cameras/delete` | `POST` | Admin | `{id}` | `{ok: true}` | Xóa 1 camera khỏi inventory |
| `/api/cameras/delete-bulk` | `POST` | Admin | `{ids: []string}` | `{ok, deleted, skipped}` | Xóa hàng loạt camera trong 1 transaction |
| `/api/probe` | `POST` | Admin | `{id, timeoutSeconds}` | `probeView` | Thăm dò độ phân giải, FPS, codec, serial live |
| `/api/fps-capability` | `POST` | Admin | `{id, channel, stream, width, height, codec}` | `{fpsList: []int}` | Tra cứu danh sách FPS an toàn của độ phân giải |
| `/api/apply` | `POST` | Admin | `bulk.Request` (Profile) | `text/event-stream` (`bulk.Event`) | Áp dụng cấu hình hàng loạt tuần tự qua SSE |
| `/api/password` | `POST` | Admin | `passwordReq` | `text/event-stream` (`bulk.Event`) | Đổi mật khẩu hàng loạt & cập nhật inventory |
| `/api/scan` | `POST` | Admin | `{method, subnet}` | `[]discovery.Result` | Quét dò tìm thiết bị mạng (ONVIF/SADP/Dahua/Nmap) |
| `/api/scan/try-password` | `POST` | Admin | `tryPasswordReq` | `text/event-stream` (`CredTestEvent`) | Thử danh sách tài khoản lên camera đã quét |
| `/api/import` | `POST` | Admin | `importReq` (Shinobi JSON) | `{added, skipped}` | Nhập danh sách camera từ Shinobi monitor JSON |
| `/api/snapshot` | `GET` | Viewer/Admin | Query: `id, channel, stream` | `image/jpeg` | Lấy ảnh snapshot tức thời (qua singleflight cache) |
| `/api/live` | `GET` | Viewer/Admin | Query: `id, channel, fps` | `multipart/x-mixed-replace` | Xem trực tiếp luồng MJPEG độ trễ thấp |
| `/api/ptz` | `POST` | Admin | `{id, channel, code, speed, start}` | `{ok: true}` | Điều khiển xoay / quét / zoom camera PTZ |
| `/api/reboot` | `POST` | Admin | `{id, timeoutSeconds}` | `{ok, note}` | Ra lệnh khởi động lại phần cứng từ xa |
| `/api/storage` | `GET`, `POST` | Admin | GET: `id` / POST: `{id, name}` | GET: `[]StorageInfo` / POST: `{ok}` | Đọc dung lượng ổ đĩa / Format định dạng thẻ nhớ/HDD |
| `/api/recordings` | `GET` | Viewer/Admin | Query: `id, channel, start, end` | `[]RecordingSegment` | Tra cứu danh sách đoạn video ghi hình trên thẻ/NVR |
| `/api/playback` | `GET` | Auth/Token | Query: `id, channel, start, end, format, download` | `video/mp4`, `.dav`, `.mkv` | Phát trực tuyến hoặc tải đoạn ghi hình |
| `/api/playback-token` | `GET` | Viewer/Admin | Query: `id, channel, start, end` | `{token, exp}` | Tạo token ký số HMAC phục vụ quét QR tải video |
| `/api/export-progress` | `GET` | Viewer/Admin | Query: `job` | `{done, total, phase, error}` | Kiểm tra tiến độ tác vụ xuất video song song |
| `/api/channel-info` | `GET` | Admin | Query: `id, channel` | `{name, osdLines, osdEnabled}` | Lấy tên kênh và 4 dòng text OSD |
| `/api/channel-name` | `POST` | Admin | `{id, channel, name}` | `{ok: true}` | Đổi tên hiển thị của kênh camera |
| `/api/osd` | `POST` | Admin | `{id, channel, lines, enabled}` | `{applied: int, ok: true}` | Cập nhật nội dung chèn chữ OSD lên hình |
| `/api/picture` | `GET`, `POST` | Admin | GET: `id, channel` / POST: Color settings | GET: `PictureSettings` / POST: `{ok}` | Đọc / tinh chỉnh độ sáng, tương phản, Day/Night |
| `/api/network` | `GET`, `POST` | Admin | GET: `id` / POST: `{id, iface, dhcp, ip, ...}` | GET: `NetConfig` / POST: `{ok, reboot}` | Đọc / cấu hình IP tĩnh và card mạng Ethernet |
| `/api/wifi` | `GET`, `POST` | Admin | GET: `id` / POST: `{id, iface, ssid, pass}` | GET: `WiFiConfig` / POST: `{ok}` | Đọc / kết nối mạng Wi-Fi không dây |
| `/api/wifi-scan` | `POST` | Admin | `{id}` | `[]dahua.WiFiAP` | Yêu cầu camera quét danh sách Access Point Wi-Fi |
| `/api/device-time` | `GET`, `POST` | Admin | GET: `id` / POST: `{id, time, ntpEnable, ...}` | GET: `TimeConfig` / POST: `{ok}` | Đọc / đồng bộ giờ hệ thống và máy chủ NTP |
| `/api/autoreboot` | `GET`, `POST` | Admin | GET: `id` / POST: `AutoRebootSchedule` | GET: `AutoReboot` / POST: `{ok}` | Đọc / lập lịch tự động khởi động bảo trì định kỳ |
| `/api/nvr/scan` | `POST` | Admin | `nvrScanReq` | `[]nvrScanRow` | Quét danh sách camera IP con gán trên NVR |
| `/api/nvr/link` | `POST` | Admin | `nvrLinkReq` | `{ok: true}` | Lưu liên kết NVR fallback cho camera |
| `/api/nvr/health` | `GET` | Admin | Query: `id` | `nvrHealthReport` | Đọc báo cáo sức khỏe ghi hình NVR |
| `/api/nvr/health/check` | `POST` | Admin | `{id}` | `nvrHealthReport` | Ép kiểm tra sức khỏe ghi hình NVR tức thì |
| `/api/nvr/watchdog` | `POST` | Admin | `{id, enabled, syncTimeFromHost}` | `{ok: true}` | Bật / tắt chế độ tự chữa lỗi (Self-healing Watchdog) |
| `/api/v1/bridge/status` | `GET` | `X-Kspcam-Key` / Loopback | None | `{ok, spoolDir, mappings}` | Trạng thái cầu nối NVR/Cam-SD & bảng ánh xạ `mid -> NVR` |
| `/api/v1/bridge/recordings` | `GET` | `X-Kspcam-Key` / Loopback | Query: `mid, start, end` | `{ok, recordings}` | Truy vấn lịch sử ghi hình NVR/Cam-SD (cache 10s + singleflight) |
| `/api/v1/bridge/clip.mp4` | `GET` | `X-Kspcam-Key` / Loopback | Query: `mid, file` hoặc `start, end` | `video/mp4` (`HTTP 206`) | Rút & remux `0% CPU` (`-c copy +faststart`) vào `/dev/shm` |
| `/api/v1/bridge/flush-cache` | `POST` | `X-Kspcam-Key` / Loopback | None | `{ok: true}` | Làm tươi tức thì danh sách ghi hình NVR khi bấm CheckVAR |
| `/api/shinobi/status` | `GET` | Viewer/Admin | None | `shinobiStatusView` | Lấy trạng thái kết nối Shinobi, URL, Group Key |
| `/api/shinobi/monitors` | `GET` | Viewer/Admin | None | `[]shinobi.Monitor` | Lấy danh sách toàn bộ monitor trên Shinobi |
| `/api/shinobi/monitors` | `POST` | Admin | `MonitorConfig` (JSON) | `{ok: true}` | Thêm monitor mới hoặc chỉnh sửa monitor |
| `/api/shinobi/monitors/delete` | `POST` | Admin | `{mid}` | `{ok: true}` | Xóa monitor khỏi Shinobi NVR |
| `/api/shinobi/monitors/state` | `POST` | Admin | `{mid, state}` (`start`/`stop`/`record`) | `{ok: true}` | Thay đổi trạng thái luồng video monitor |
| `/api/shinobi/sync-to-shinobi` | `POST` | Admin | None | `SyncReport` | Đồng bộ thủ công: Xuất `cameras.yaml` -> Shinobi |
| `/api/shinobi/sync-from-shinobi` | `POST` | Admin | None | `SyncReport` | Đồng bộ thủ công: Kéo monitors Shinobi -> `cameras.yaml` |
| `/api/rescue/status` | `GET` | Admin | None | `{ok, primaryCameras, rescuePeers, rescuedCameras}` | Kiểm tra trạng thái Cứu hộ Box hỏng & dải kênh chạy gánh |
| `/api/rescue/activate` | `POST` | Admin | `rescueActivateReq` (`monitorsJson`, `vip`, ...) | `{ok, peer, rescuedMids}` | 1-Click Cứu hộ Box hỏng (`0%` tải nền: VIP `lan0` + `go2rtc` on-demand + NVR Bridge) |
| `/api/rescue/deactivate` | `POST` | Admin | `{peerName}` | `{ok, removedCameras, removedMonitors}` | Gỡ bỏ IP ảo & dọn sạch kênh cứu hộ khi Box hỏng đã sửa xong |
| `/api/anti-a` | `GET`, `POST` | GET: Viewer/Admin, POST: Admin | GET: None / POST: `antiAConfigReq` | `antiAStatusView` | Giám sát & cấu hình Anti-A Guardian (H.265 Auto-Lock) |
| `/api/anti-a/trigger` | `POST` | Admin | `{}` | `{ok: true, enforced: int, status}` | Kích hoạt quét & khóa toàn bộ camera về H.265/SmartCodec/AAC |
| `/api/scheduler/jobs` | `GET`, `POST` | Admin | GET: None / POST: `Job` (JSON) | GET: `[]Job` / POST: `Job` | Lấy danh sách lịch trình / Tạo mới lịch hẹn giờ thực thi API |
| `/api/scheduler/jobs/update` | `POST` | Admin | `Job` (JSON) | `Job` | Cập nhật cấu hình lịch trình hẹn giờ |
| `/api/scheduler/jobs/delete` | `POST` | Admin | `{id}` | `{ok: true}` | Xóa lịch trình khỏi bộ lập lịch |
| `/api/scheduler/jobs/toggle` | `POST` | Admin | `{id, enabled}` | `Job` | Bật / tắt nhanh một lịch trình hẹn giờ |
| `/api/scheduler/jobs/run` | `POST` | Admin | `{id}` | `ExecutionRecord` | Kích hoạt chạy ngay lập tức để kiểm thử tác vụ hẹn giờ |
| `/api/scheduler/history` | `GET` | Admin | None | `[]ExecutionRecord` | Đọc nhật ký lịch sử 50 lần thực thi gần nhất của scheduler |
| `/api/network/traffic/interfaces` | `GET` | Viewer/Admin | None | `{interfaces: []string, default: string}` | Danh sách card mạng ethernet hợp lệ (loại trừ wlan0, lo) |
| `/api/network/traffic/snapshot` | `GET` | Viewer/Admin | Query: `iface` | `traffic.Snapshot` | Lấy ảnh chụp lưu lượng mạng và socket tức thời |
| `/api/network/traffic/stream` | `GET` | Viewer/Admin | Query: `iface` | `text/event-stream` (`traffic.Snapshot`) | Luồng SSE giám sát iftop thời gian thực (0% idle CPU) |
| `/mcp` | `GET` | Auth/Loopback | Header/Query: API Key | `text/event-stream` | Mở luồng SSE nhận sự kiện JSON-RPC MCP Server |
| `/mcp` | `POST` | Auth/Loopback | `JSONRPCRequest` (JSON) | `JSONRPCResponse` | Gọi phương thức MCP trực tiếp (Stateless HTTP) |
| `/mcp/messages` | `POST` | Auth/Loopback | Query: `sessionId`, Body: JSON-RPC | `202 Accepted` / JSON | Gửi thông điệp JSON-RPC MCP qua phiên SSE |

---

## 3. Đặc tả giao thức thiết bị (Protocol Deep Dive)

### 3.1 Dahua / KBVision DVRIP (TCP Cổng 37777 / 8888)

Giao thức DVRIP là giao thức TCP nhị phân độc quyền của Dahua (cũng được sử dụng bởi các dòng OEM như KBVision, Lechange, Imou).

#### A. Cấu trúc Khung Nhị phân 32-Byte Header (Binary Framing Specification)
Mọi gói tin truyền qua phiên TCP đều bắt đầu bằng header cố định 32 byte (`dhip.go:22` `const headerLen = 32`), tiếp theo sau là payload có độ dài tương ứng:

| Byte Offset | Kiểu Dữ Liệu & Endian | Tên Trường | Ý Nghĩa Kỹ Thuật |
|---|---|---|---|
| `[0:4]` | `uint32` (Big-Endian) | `Magic / Opcode` | Xác định loại gói tin truyền thông (Bảng Opcode bên dưới) |
| `[4:8]` | `uint32` (Little-Endian) | `ChunkLength` | Độ dài dữ liệu payload của RIÊNG frame hiện tại |
| `[8:12]` | `uint32` (Little-Endian) | `ReqID / ErrorCode` | Request ID trong gói JSON-RPC `\xf6`, hoặc Mã lỗi (`ErrorCode`) trong phản hồi đăng nhập `\xb0` |
| `[12:16]` | `4 bytes` | `Reserved` | Các byte dự phòng (thường là `0x00`) |
| `[16:20]` | `uint32` (Little-Endian) | `TotalLen / SessionID` | **Tổng dung lượng payload** đối với frame JSON đa gói `0xf6`, HOẶC là `SessionID` trong phản hồi đăng nhập `\xb0` |
| `[20:24]` | `4 bytes` | `Reserved` | Các byte dự phòng |
| `[24:28]` | `uint32` (Little-Endian) | `SessionID` | Mã định danh phiên làm việc `SessionID` trong các gói JSON-RPC `\xf6` |
| `[24:32]` | `uint64` (Big-Endian) | `ProtocolMagic` | Magic cố định trong gói xác thực: `0x050201010000a1aa` (Realm Req) hoặc `0x050200080000a1aa` (Login Req) |
| `[28:32]` | `uint32` | `SnapshotMarker` | Chứa byte `0x0a` tại vị trí offset 28 trong gói yêu cầu snapshot `0x11` |

#### Bảng Giá Trị Opcode / Frame Magic (`header[0:4]`):
- `0xa0010000`: Gói yêu cầu lấy Challenge / Realm (Login Step 1).
- `0xa0050000`: Gói gửi chuỗi xác thực Login Hash (Login Step 2).
- `0xb0000000` / `0xb0...`: Phản hồi kết quả đăng nhập từ thiết bị.
- `0xf6000000`: Gói chứa payload JSON-RPC `configManager` (cấu hình, điều khiển).
- `0xf4000000`: Gói giao thức tham số tải file `.dav`.
- `0x11000000`: Gói yêu cầu chụp ảnh snapshot qua DVRIP.
- `0xbc000000` / `0xbc...`: Gói chứa dữ liệu nhị phân ảnh JPEG trả về từ lệnh snapshot.
- `0xbb000000` / `0xbb...`: Gói chứa luồng dữ liệu media `.dav` (DHAV) khi download.
- `0xa1000000` / `0xa1...`: Gói keep-alive duy trì kết nối subchannel khi tải file.

#### B. Cơ chế Ghép Khung Đa Gói JSON-RPC (Multi-Frame Reassembly)
Khi một phản hồi JSON có dung lượng lớn (ví dụ bảng `Encode` của đầu ghi 32 kênh), camera sẽ chia nhỏ phản hồi thành nhiều frame `\xf6` liên tiếp:
1. Đọc header 32 byte đầu tiên. Nếu `header[0] == 0xf6`, lấy `total = binary.LittleEndian.Uint32(header[16:20])`.
2. Đọc payload của frame đầu tiên theo độ dài `chunk = binary.LittleEndian.Uint32(header[4:8])`.
3. Nếu `len(payload) < total`, tiếp tục vòng lặp đọc header 32 byte tiếp theo và nối tiếp các chunk payload cho đến khi đủ `total` bytes trước khi giải mã JSON.
> **Lưu ý sống còn (Gotcha):** Tuyệt đối KHÔNG kiểm tra sanity check độ dài tại `header[16:20]` trên các gói `\xb0` đăng nhập, vì trên gói `\xb0`, vị trí `[16:20]` chứa `SessionID` (thường là số nguyên rất lớn), kiểm tra độ dài sẽ làm từ chối nhầm phiên đăng nhập hợp lệ.

#### C. Thuật toán Băm Xác thực 2 Bước (Two-Step Challenge/Response Formula)
1. **Bước 1 (Realm Request):**
   - Client gửi header 32 byte (`0xa0010000` + 20 byte zero + `0x050201010000a1aa`).
   - Camera trả về gói `\xb0` có payload dạng text: `Realm:Login to <REALM>\r\nRandom:<RANDOM>\r\n\r\n`.
   - Trích xuất `realm` (ví dụ: `"Login to 18038F6DBFE666A3"`) và `random` (chuỗi challenge ngẫu nhiên).
2. **Bước 2 (Tính toán Hash):**
   - **Dahua Sofia Gen1 8-char Hash (`gen1Hash`)**:
     ```go
     sum := md5.Sum([]byte(password)) // 16 bytes
     out := make([]byte, 8)
     for j := 0; j < 8; j++ {
         v := (int(sum[2*j]) + int(sum[2*j+1])) % 62
         if v < 10 {
             out[j] = byte(v + 48)        // '0'-'9'
         } else if v < 36 {
             out[j] = byte(v + 55)        // 'A'-'Z'
         } else {
             out[j] = byte(v + 61)        // 'a'-'z'
         }
     }
     ```
   - **Gen2 Double Challenge Hash (`gen2Hash`)**:
     $$\text{gen2} = \text{UPPER}\Big(\text{MD5}\big(\text{user} + \text{":"} + \text{random} + \text{":"} + \text{UPPER}(\text{MD5}(\text{user} + \text{":"} + \text{realm} + \text{":"} + \text{pass}))\big)\Big)$$
   - **Chuỗi Login Hash hoàn chỉnh**:
     $$\text{loginHash} = \text{user} + \text{"\&\&"} + \text{gen2} + \text{UPPER}\big(\text{MD5}(\text{gen1})\big)$$
3. **Bước 3 (Gửi Login & Xử lý mã lỗi):**
   - Client gửi header `0xa0050000` + `LE32(len(loginHash))` + 16 byte zero + `0x050200080000a1aa` kèm chuỗi `loginHash`.
   - Đọc mã lỗi từ `header[8:12]`:
     - `0x0008`: Đăng nhập thành công (Lấy `SessionID` tại `header[16:20]`).
     - `0x0100`: Sai thông tin xác thực (Bad username/password).
     - `0x0101`: Người dùng không tồn tại (User invalid).
     - `0x0104`: Tài khoản bị khóa do nhập sai nhiều lần (Account locked).
     - `0x0111`: Thiết bị chưa khởi tạo (Uninitialized).
     - `0x0303`: Người dùng đang được đăng nhập ở phiên khác (User logged in).

#### D. Bảng Cấu hình JSON-RPC `configManager`
Tất cả RPC đều gửi qua frame `\xf6` với cấu trúc `{"method":..., "params":..., "id":..., "session":...}`:

1. **Bảng Mảng theo Kênh (Array Tables)**:
   - `Encode`: Quản lý cấu hình luồng chính (`MainFormat[0]`) và luồng phụ (`ExtraFormat[0]`, `ExtraFormat[1]`):
     - Resolution: `Video.Width`, `Video.Height`, `Video.CustomResolutionName` (`"1920x1080"`, `"1280x720"`).
     - Codec: `Video.Compression` (`"H.264"`, `"H.264H"`, `"H.264B"`, `"H.265"`, `"MJPG"`), `Video.Profile` (`"Main"`, `"High"`, `"Baseline"`).
     - Framerate: `Video.FPS` (nguyên).
     - I-Frame Interval: `Video.GOP` (tính theo số khung hình).
     - Bitrate: `Video.BitRate` (Kbps), `Video.BitRateControl` (`"VBR"` / `"CBR"`).
     - Audio AAC: `MainFormat[0].Audio.Compression = "AAC"`, `AudioEnable = true`.
   - `SmartEncode`: `table[ch].Enable` (`false` — **BẮT BUỘC TẮT `SmartEncode = false` đối với mọi camera Dahua / Imou / KBVision** vì khi bật H.265+, thuật toán AI-GOP của firmware sẽ tự động kéo giãn khoảng cách I-Frame lên 150–200 frames = `6.67s – 10.0s`, làm phân đoạn HLS `.ts` phình to `1.4 MB – 2.2 MB` và gây trễ luồng xem trực tiếp).
   - `ChannelTitle`: `table[ch].Name` (Tên hiển thị kênh camera).
   - `VideoWidget`: `table[ch].CustomTitle[0..3].{Text, EncodeBlend}` cho 4 dòng OSD.
     > **Quy tắc OSD Mirroring:** Luôn phải ghi đồng thời slot 0 (Main) và slot 1 (Sub) cùng một nội dung text, nếu không firmware Dahua sẽ âm thầm hủy lệnh ghi.
   - `VideoColor` & `VideoInOptions`: Tinh chỉnh độ sáng, tương phản, độ bão hòa, Day/Night IR cut.
2. **Bảng Đối Tượng Card Mạng (Object Tables)**:
   - `Network`: Key theo tên interface (`"eth0"`): `DhcpEnable`, `IPAddress`, `SubnetMask`, `DefaultGateway`, `DnsServers`.
   - `WLan`: Key theo tên interface Wi-Fi (`"eth2"`): `SSID`, `Keys[0]`, `Encryption`.
   - `AutoMaintain`: `AutoRebootEnable`, `AutoRebootDay`, `AutoRebootHour`, `AutoRebootMinute`.
3. **Các Phương Thức RPC Độc Lập**:
   - `userManager.modifyPassword`: Đổi mật khẩu qua hash `UPPER(MD5(user:realm:newPass))`.
   - `magicBox.getSerialNo`: Lấy số Serial Number phần cứng.
   - `magicBox.reboot`: Khởi động lại camera ngay lập tức.
   - `netApp.scanWLanDevices`: Quét danh sách sóng Wi-Fi xung quanh thiết bị.

#### E. Tự Động Fallback Cổng KBVision 8888
- Khi kết nối tới thiết bị Dahua/KBVision qua cổng mặc định 37777 mà gặp lỗi `dahua.ErrDialUnreachable` (TCP connection refused hoặc timeout), hàm `camera.Open()` sẽ tự động thử lại trên cổng `8888`. Nếu thành công, cổng mới sẽ được tự động lưu lại vào `Inventory` cho các lần truy cập sau.

---

### 3.2 Hikvision ISAPI (HTTP Cổng 80 LAN)

Giao thức ISAPI của Hikvision hoạt động trên nền HTTP/HTTPS RESTful với tải dữ liệu XML.

#### A. Xác thực HTTP Digest Chuẩn RFC 2617 (`internal/isapi/digest.go`)
- **Phân tích Challenge**: Khi nhận `401 Unauthorized`, trích xuất `realm`, `nonce`, `qop="auth"`, `opaque`.
- **Đếm Nonce (`nc`)**: Bộ đếm 8 chữ số thập lục phân (`%08x`), tự tăng sau mỗi request thành công đối với cùng 1 host.
- **Client Nonce (`cnonce`)**: Chuỗi ngẫu nhiên 16 ký tự hex do client tự sinh.
- **Công thức tính toán Response**:
  $$HA1 = \text{MD5}(\text{username} + \text{":"} + \text{realm} + \text{":"} + \text{password})$$
  $$HA2 = \text{MD5}(\text{method} + \text{":"} + \text{uri})$$
  $$\text{Response} = \text{MD5}(HA1 + \text{":"} + \text{nonce} + \text{":"} + nc + \text{":"} + \text{cnonce} + \text{":"} + \text{"auth"} + \text{":"} + HA2)$$
- **Tối ưu hóa DigestTransport**: Lưu cache challenge theo từng host, gửi sẵn header `Authorization` (preemptive auth) để tránh tốn thêm 1 vòng roundtrip 401 cho mỗi API call. Tự động sao chép body (`GetBody()`) để có thể replay lại request khi nonce hết hạn.

#### B. Quy tắc Kênh Kép & Endpoint XML cốt lõi
- **Quy ước Mã Kênh (Compound Channel ID)**:
  $$\text{ChannelID} = \text{ChannelNo} \times 100 + \text{StreamType} + 1$$
  - `101`: Kênh 1, Luồng chính (Main Stream).
  - `102`: Kênh 1, Luồng phụ (Sub Stream).
  - `201`: Kênh 2, Luồng chính (NVR multi-channel).
- **Các Endpoint ISAPI Chính**:
  - `GET /ISAPI/Streaming/channels`: Lấy toàn bộ danh sách kênh và luồng trên thiết bị.
  - `GET /ISAPI/Streaming/channels/{id}`: Lấy XML chi tiết của 1 luồng.
  - `PUT /ISAPI/Streaming/channels/{id}`: Cập nhật cấu hình luồng.
  - `GET /ISAPI/Streaming/channels/{id}/capabilities`: Tra cứu khả năng hỗ trợ FPS/độ phân giải.
  - `GET /ISAPI/Streaming/channels/{id}/picture`: Lấy trực tiếp ảnh JPEG snapshot.
  - `GET /ISAPI/ContentMgmt/InputProxy/channels`: Lấy tên đặt cho kênh IP camera trên NVR.
  - `GET/PUT /ISAPI/System/Video/inputs/channels/{ch}/overlays`: Cấu hình chữ chèn OSD.
  - `GET/PUT /ISAPI/System/Network/interfaces/{id}/ipAddress`: Đọc / cấu hình IP tĩnh hoặc DHCP.
  - `PUT /ISAPI/Security/users/1`: Đổi mật khẩu người dùng admin.
  - `PUT /ISAPI/System/reboot`: Khởi động lại thiết bị.

#### C. Chiến lược Đột biến XML Nguyên bản (GET-Modify-PUT Mutation)
Firmware Hikvision sẽ từ chối các tài liệu XML bị thiếu trường (do unmarshal/marshal struct bị khuyết tag) với lỗi `statusCode 4 "Invalid XML Content"`. `internal/isapi` sử dụng phương pháp thay thế trực tiếp trên chuỗi byte XML nhận được từ lệnh GET:
1. **Resolution**: Thay thế thẻ `<videoResolutionWidth>` và `<videoResolutionHeight>`.
2. **Framerate**: Thay thế thẻ `<maxFrameRate>`. Giá trị lưu trong XML bằng $\text{FPS} \times 100$ (Ví dụ: 25 fps = `2500`, 20 fps = `2000`; `0` nghĩa là theo nguồn).
3. **Codec**: Thay thế thẻ `<videoCodecType>` (`"H.264"`, `"H.265"`, `"MJPEG"`).
4. **Smart Codec (H.264+ / H.265+)**:
   - Ưu tiên sửa inline thẻ `<SmartCodec><enabled>true/false</enabled></SmartCodec>` ngay trong tài liệu XML StreamingChannel chính.
   - Tránh gọi endpoint con `/channels/{id}/smartCodec` vì nhiều firmware NVR báo lỗi `Invalid Operation`.
   - *Ràng buộc:* Phải thiết lập base codec về `H.265` trước khi kích hoạt Smart Codec.
5. **GOP / I-Frame Interval**:
   - Thay thế thẻ `<GovLength>` (tính bằng số frames).
   - Nếu không có `<GovLength>`, thay thế thẻ `<keyFrameInterval>` (tính theo ms: $\text{GOP} \times 1000 / \text{FPS}$).
6. **Bitrate**: Thay thế `<constantBitRate>`, `<vbrUpperCap>`, và `<vbrAverageCap>` (đặc biệt khi bật Smart Codec, bitrate hoạt động dưới dạng Average VBR Cap).
7. **Audio AAC**: `<Audio><enabled>true</enabled><audioCompressionType>AAC</audioCompressionType></Audio>`.

---

### 3.3 Hikvision HCNetSDK (Cổng 8000 Cgo / NAT)

Sử dụng khi thiết bị Hikvision nằm sau tường lửa NAT và chỉ mở duy nhất cổng nhị phân 8000.

#### A. Kiến trúc Wrapper Cgo
- **Tách biệt Mã nguồn**: Được cô lập hoàn toàn dưới build tag `//go:build hiksdk` trong package `internal/hiksdk`. Khi build mặc định (`CGO_ENABLED=0`), Go sẽ biên dịch `stub.go` rỗng.
- **C++ Shim (`shim.h` & `shim.cpp`)**:
  - `hik_init(const char *libdir)`: Nạp thư viện động `libhcnetsdk.so` và cấu hình thư mục plugin `HCNetSDKCom/`.
  - `hik_login(ip, port, user, pass)`: Gọi `NET_DVR_Login_V30` trả về User ID `LONG uid`.
  - `hik_stdxml(...)`: Gọi `NET_DVR_STDXMLConfig` truyền trực tiếp URL và XML payload.
  - `hik_logout(uid)` & `hik_cleanup()`: Giải phóng session và dọn dẹp SDK.

#### B. Khớp Nối Giao Diện `isapi.Transport`
`internal/isapi.Transport` định nghĩa interface tối giản:
```go
type Transport interface {
    Do(ctx context.Context, method, path string, body []byte) ([]byte, error)
}
```
Cgo SDK Session hiện thực hóa interface này bằng cách chuyển mọi cuộc gọi ISAPI thành cấu trúc `NET_DVR_STDXMLConfig`. Nhờ đó, **100% logic parse và mutate XML của ISAPI được tái sử dụng nguyên vẹn qua cổng 8000** mà không phải viết lại driver.

---

### 3.4 Kiến trúc Đa Tầng Tiandy (Dual-Plane Architecture)

Thiết bị Tiandy trong dự án được điều khiển theo mô hình 2 tầng độc lập:
1. **Media Plane (RTSP Cổng 554)**: Xử lý phát trực tiếp luồng MJPEG, chụp ảnh snapshot và trích xuất video ghi hình song song theo từng đoạn chunk thông qua `tiandy.Client` và `internal/mediaexport`.
2. **Config Plane (ISAPI Session Cổng 8081 / HTTP)**: Sử dụng wrapper `hikCamera` và cơ chế xác thực session cookie CGI của Tiandy để tái sử dụng toàn bộ logic quản lý cấu hình luồng.

---

### 3.4b Raysharp NVR & AI IP Camera (`internal/raysharp` — HTTP JSON API V1.0)

Dòng đầu ghi AI NVR (`N10256N` / `RS-SM-2426`) và Camera IP AI (`VC31` / `6M019A`) của Raysharp Technology (OUI MAC `38:24:F1`) sử dụng giao thức REST JSON `POST /API/<Module>/<SubModule>/<Action>` trên cổng HTTP 80 / HTTPS 443:
1. **Xác thực 3 lớp (Digest + Session Cookie + CSRF Token)**:
   - Bước 1: `POST /API/Web/Login` với `{"data":{"remote_terminal_info":"WEB,chrome"}}` nhận `401 WWW-Authenticate: Digest`.
   - Bước 2: Gửi lại `POST /API/Web/Login` kèm Digest header (`MD5` hoặc `SHA-256`), trích xuất đồng thời `Set-Cookie: session_80=<hex>` và Response Header `X-csrftoken: <hex>`.
   - Bước 3: Mọi request `/API/*` đều đính kèm `Cookie` + `X-csrftoken` (nếu thiếu sẽ bị từ chối với lỗi `400 {"error_code":"one_IE"}`). Đóng phiên bằng `POST /API/Web/Logout`.
2. **Cấu hình Luồng, OSD, Snapshot & Kênh NVR**:
   - Luồng chính/phụ: `/API/StreamConfig/MainStream/{Range,Get,Set}` và `SubStream/{Range,Get,Set}` (`video_encode_type`: `"H.264"`, `"H.265"`, `"H.264+"`, `"H.265+"`; `resolution`: `"2880 x 1620"`).
   - Snapshot: `POST /API/Snapshot/Get` trả về JPEG Base64 trong `data.img_data`.
   - Quét kênh IP trên NVR: `POST /API/ChannelConfig/IPChannel/Get`.
   - Đường dẫn RTSP chuẩn (Port 554): `rtsp://<user>:<pass>@<host>:554/rtsp/streaming?channel=<1..256>&subtype=<0|1|2>` (luôn dùng `channel=1` 1-based cho IPC đơn lẻ để tránh lỗi RTSP `453 Not Enough Bandwidth`).
3. **Cấu hình AI & Luồng Sự Kiện MQTT / Hub (`internal/eventbus`)**:
   - Quản lý 13 thuật toán AI tại biên (`FaceDetection`, `HumanVehicle`, `LicensePlate`, `LineCrossing`, `Intrusion`...) qua `/API/Event/ChnSmart/Get`, `/API/Event/SettingConfig/{Range,Get,Set}`, `/API/Event/AlarmLinkage/{Get,Set}` và cơ sở dữ liệu AI trên NVR (`/API/AI/*`).
   - Thu thập sự kiện AI thời gian thực qua Long-Polling `POST /API/Event/Check` (`plus_eventchk: "eventAiPushPic"`) kết hợp Inbound Webhook (`/api/events/webhook/raysharp`), xuất bản lên MQTT Event Bus (`kspcam/events/<box_id>/<device_id>/<channel>/<event_type>`) và đẩy trực tiếp về `inut-bida-hub` (`/api/agent/events`).
   - Tài liệu đặc tả đầy đủ (bao gồm hồ sơ dịch ngược phần mềm PC `VMS Pro64_VANTECH(VCMS)_V2.15.1` và link tải lưu trữ Viettel MyBox): [`docs/PROTOCOL-RAYSHARP.md`](./docs/PROTOCOL-RAYSHARP.md).

---

### 3.4c Xiongmai / XMEye / iCSee / Vitacam (`internal/xiongmai` — Dual-Transport OOP Sofia 34567 & CGI 80)

Dòng Camera IP (Vitacam, iCSee, XMEye, JFTech) và Đầu ghi DVR/HVR/NVR của Hangzhou Xiongmai Technology (`vendor: "xiongmai"`, OUI MAC `00:12:43`, `00:12:17`) được điều khiển thông qua interface chiến lược hướng đối tượng `xiongmai.Transport`:
1. **Đàm phán Giao vận Tự động (`SofiaTCPTransport` `:34567` $\leftrightarrow$ `CGITransport` `:80`)**:
   - `SofiaTCPTransport`: Khung nhị phân 20-byte Little-Endian (`0xFF 0x01`) trên TCP `34567` với băm mật khẩu 8 ký tự `MD5_8`, ghép mảnh đa gói và tải luồng gốc `OPPlayBack` (`1420/1424`) cho các mắt cam độc lập 8MB Flash.
   - `CGITransport`: Giao tiếp HTTP `/cgi-bin/*.cgi` xác thực **RSA-1024 PKCS#1 v1.5** kết hợp phiên **`AES-128-CBC` ZeroPadding (`DTAK`)** và WebSocket RFC 6455 `/websocket-bin/Type=HttpPlayBack` cho các đầu ghi HVR/NVR đời mới yêu cầu bắt tay RSA (`Ret = 205` trên `:34567`).
2. **Cấu hình Luồng, Xuyên kênh `bypass@`, OSD & Mạng Hex-IP**:
   - Tự động tương thích cả hai dạng `MainFormat` / `ExtraFormat` (mảng `[{...}]` trên IPC và object `{...}` trên HVR), định tuyến `bypass@AVEnc.Encode.[nDig]` cho kênh IP trên HVR/NVR, quy đổi `GOP` theo giây (`1..12s`) $\leftrightarrow$ số khung hình, và chuyển đổi địa chỉ IP Hex Little-Endian (`0x8A4DA8C0` $\leftrightarrow$ `192.168.77.138`).
   - Đường dẫn RTSP chuẩn: `rtsp://<user>:<pass>@<host>:554/user=<user>_password=<pass>_channel=<1..N>_stream=<0|1>.sdp?real_stream`.
   - Tài liệu đặc tả đầy đủ: [`docs/PROTOCOL-XIONGMAI.md`](./docs/PROTOCOL-XIONGMAI.md).

---

### 3.4d TVT Digital / Secuvision (`internal/tvt` — Dual-Plane NVMS-9000 XML, ONVIF Profile S/G & RTSP Replay)

Dòng đầu ghi NVR và Camera IP của Shenzhen TVT Digital Technology (`vendor: "tvt"`, cổng mặc định `80`), bao gồm các dòng OEM quốc tế **Secuvision Australia** (`NVR-0804B1-4P`, `NVR-0808B2-8P`, `NVR-0816B2-16P`) và **Speco Technologies N9K**:
1. **Đàm phán Hai Tầng Điều Khiển (`NVMS-9000 XML` $\leftrightarrow$ `ONVIF Profile S + Profile G`)**:
   - Tầng Web XML `/reqLogin` + `/doLogin` xác thực thách thức `hex(SHA512(hex(MD5(password)) + "#" + nonce))` kèm `Cookie: sessionId=<guid>` và giải mã `AES-128-ECB` `sessionKey`.
   - Khi tài khoản cấu hình chỉ có quyền media/ONVIF (như tài khoản `rtsp`), `tvt.Client` tự động chuyển mạch sang SOAP `WS-UsernameToken PasswordDigest` trên `/onvif/device_service`, `/onvif/Media2` (đọc chuẩn `H265` vs `H264`, `GovLength`), `/onvif/Recording` và `/onvif/SearchRecording` (`GetRecordingInformation` + `FindEvents` lọc `RecordingHistory/Recording/State`).
2. **Đường dẫn RTSP Live & Replay `0% CPU`**:
   - Live: `rtsp://<user>:<pass>@<host>:554/chID=<1..N>&streamType=main|sub&linkType=tcp`.
   - Replay / Hybrid Export: `rtsp://<user>:<pass>@<host>:554/chID=<1..N>&date=YYYY-MM-DD&time=HH:MM:SS&timelen=<sec+5>&streamType=main&linkType=tcp` (tự động tính độ lệch múi giờ thực tế của NVR qua `GetSystemDateAndTime`). Tài liệu đầy đủ: [`docs/PROTOCOL-TVT.md`](./docs/PROTOCOL-TVT.md).

---

### 3.5 Hệ thống Dò tìm Thiết bị Mạng (Discovery Subsystem)

Package `internal/discovery` kết hợp 4 cơ chế quét song song:

```
                            ┌──────────────────────────────────────────────┐
                            │      Scan Coordinator (discovery.go)         │
                            │      sync.WaitGroup (Timeout: 3 - 10s)       │
                            └──────┬──────────────┬──────────────┬─────────┘
                                   │              │              │
                    ┌──────────────┘              │              └─────────────┐
                    ▼                             ▼                            ▼
         ┌────────────────────┐        ┌────────────────────┐       ┌────────────────────┐
         │ ONVIF WS-Discovery │        │  Dahua DHDiscover  │       │   Hikvision SADP   │
         │  UDP 3702 M-Cast   │        │ UDP 37810 B/M-Cast │       │  UDP 37020 M-Cast  │
         └─────────┬──────────┘        └──────────┬─────────┘       └──────────┬─────────┘
                   │                              │                            │
                   └──────────────────────┬───────┴────────────────────────────┘
                                          │
                                          ▼
                               ┌─────────────────────┐
                               │  L3 Nmap TCP Scan   │
                               │  (80, 8000, 37777)  │
                               └──────────┬──────────┘
                                          ▼
                               ┌─────────────────────┐
                               │ Deduplicate & Score │
                               │ Sort by IP Address  │
                               └─────────────────────┘
```

| Giao Thức Quét | Tầng Mạng | Địa Chỉ Đích | Cổng | Phạm Vi Quét | Dữ Liệu Thu Thập Được |
|---|---|---|---|---|---|
| **ONVIF WS-Discovery** | UDP Multicast | `239.255.255.250` | `3702` | L2 Broadcast LAN | IP (`XAddrs`), Cổng dịch vụ, Vendor, Model, Tên thiết bị |
| **Dahua DHDiscover** | UDP Broadcast & Multicast | `255.255.255.255` & `239.255.255.251` | `37810` | L2 Broadcast LAN | IP, Vendor (`dahua`), Model, MAC address |
| **Hikvision SADP** | UDP Multicast | `239.255.255.250` | `37020` | L2 Broadcast LAN | IP, Vendor (`hikvision`), Model, MAC, Phiên bản phần mềm |
| **Nmap TCP Scan** | TCP Connect (`-sT`) | Subnet CIDR / Dải IP | `80, 8000, 37777, 37778, 8888` | L3 Định tuyến xuyên mạng | IP, Cổng mở, Vendor suy đoán dựa trên cổng |

- **Khử trùng lặp & Chấm điểm (Deduplication & Scoring)**: Kết quả từ các nguồn quét được gộp lại theo IP. Thuật toán chấm điểm ưu tiên bản ghi có đầy đủ MAC, Model và Vendor nhất.

---

### 3.6 Bảng Tổng Hợp Tham Số Cấu Hình Camera

| Nhóm Cấu Hình | Tham Số Chi Tiết | Dahua / KBVision (DVRIP) | Hikvision (ISAPI / SDK) | Tiandy |
|---|---|---|---|---|
| **Độ Phân Giải** | Width x Height | `Video.Width`, `Video.Height`, `CustomResolutionName` | `<videoResolutionWidth>`, `<videoResolutionHeight>` | Qua ISAPI / Stream XML |
| **Tốc Độ Khung Hình** | Framerate (FPS) | `Video.FPS` (Số nguyên: 1 - 30) | `<maxFrameRate>` (Giá trị = $\text{FPS} \times 100$) | `<maxFrameRate>` |
| **Chuẩn Nén Video** | Codec Type | `Video.Compression`: `"H.264"`, `"H.264H"`, `"H.265"`, `"MJPG"` | `<videoCodecType>`: `"H.264"`, `"H.265"`, `"MJPEG"` | `"H.264"`, `"H.265"` |
| **Profile Mã Hóa** | Codec Profile | `Video.Profile`: `"Baseline"`, `"Main"`, `"High"` | `<Profile>`: `"Main"`, `"High"` | Tự động theo Codec |
| **Khoảng Cách I-Frame** | GOP Length | `Video.GOP` (Số frame giữa 2 I-frame) | `<GovLength>` (Frames) hoặc `<keyFrameInterval>` (ms) | `<GovLength>` |
| **Tốc Độ Bít** | Bitrate (Kbps) & Mode | `Video.BitRate` (Kbps), `Video.BitRateControl`: `"CBR"`/`"VBR"` | `<constantBitRate>`, `<vbrUpperCap>`, `<vbrAverageCap>` | `<constantBitRate>` |
| **Smart Codec** | H.264+ / H.265+ | Bảng `SmartEncode`: `Enable: true/false` | Thẻ inline `<SmartCodec><enabled>true/false</enabled>` | Qua ISAPI Session |
| **Chuẩn Nén Âm Thanh** | Audio Compression | `MainFormat[0].Audio.Compression = "AAC"`, `AudioEnable = true` | `<audioCompressionType>AAC</audioCompressionType>`, `<enabled>true` | Audio Stream XML |
| **Hiển Thị Text OSD** | 4 Dòng Text Overlay | Bảng `VideoWidget`: `CustomTitle[0..3]` (Ghi đồng thời slot 0 & 1) | `/ISAPI/System/Video/inputs/channels/{ch}/overlays` | Text Overlay XML |
| **Mạng & IP Tĩnh** | Static IP / DHCP | Bảng `Network["eth0"]`: `DhcpEnable`, `IPAddress`, `SubnetMask`, `DefaultGateway` | `/ISAPI/System/Network/interfaces/1/ipAddress` | Network Interface XML |
| **Đồng Bộ Giờ NTP** | Device Time & NTP | Bảng `NTP`: `Address`, `Port`, `Enable`, `TimeZone` | `/ISAPI/System/time` & `/ISAPI/System/time/ntpServers` | Time Sync XML |
| **Tự Khởi Động Lại** | Auto Reboot Schedule | Bảng `AutoMaintain`: `AutoRebootEnable`, `AutoRebootDay`, `AutoRebootHour` | `/ISAPI/System/autoReboot` (hoặc NVR Watchdog cron) | Qua Cron Quản lý |

---

### 3.7 Quản lý Shinobi NVR (Shinobi NVR Management & REST Engine)

Module `internal/shinobi` cung cấp client Go thuần kết nối trực tiếp tới REST API của Shinobi NVR, cho phép quản lý vòng đời camera, stream, video ghi hình và đồng bộ danh mục thiết bị.

#### A. Cấu trúc Client & Các Phương thức REST API
- **Khởi tạo Client**: `shinobi.NewClient(apiURL, apiKey, groupKey string) *Client`
- **Các Phương thức CRUD & Điều khiển**:
  - `ListMonitors(ctx)`: `GET /<apiKey>/monitor/<groupKey>` — Trả về danh sách toàn bộ monitors hiện có trên Shinobi.
  - `AddMonitor(ctx, mon)`: `POST /<apiKey>/configureMonitor/<groupKey>/<mid>` — Tạo monitor mới với cấu hình luồng RTSP.
  - `EditMonitor(ctx, mid, mon)`: `POST /<apiKey>/configureMonitor/<groupKey>/<mid>` — Cập nhật thông số monitor.
  - `DeleteMonitor(ctx, mid)`: `GET /<apiKey>/configureMonitor/<groupKey>/<mid>/delete` — Xóa monitor khỏi hệ thống.
  - `ChangeMonitorState(ctx, mid, state)`: `GET /<apiKey>/monitor/<groupKey>/<mid>/<state>` — Chuyển trạng thái hoạt động (`start`: xem trực tiếp, `stop`: tạm dừng, `record`: ghi hình lưu trữ).
  - `GetVideos(ctx, mid, limit)`: `GET /<apiKey>/videos/<groupKey>/<mid>` — Truy vấn danh sách video clip đã ghi hình.

#### B. Cơ chế Đồng bộ Thủ công 2 Chiều (Manual Trigger 2-Way Sync Engine)
- **Triết lý An toàn**: Tuyệt đối không chạy vòng lặp sync ngầm tự động liên tục để tránh xung đột race-condition với người dùng. Mỗi chiều đồng bộ được kích hoạt thủ công qua REST API riêng biệt hoặc nút bấm trên Web UI (`POST /api/shinobi/sync-to-shinobi` và `POST /api/shinobi/sync-from-shinobi`).
- **SyncToShinobi (Push: `cameras.yaml` -> Shinobi Monitors)**:
  - Duyệt danh sách camera trong `Inventory`.
  - Tự động sinh `mid` chuẩn hóa (ví dụ: `camera01`, `camera02`).
  - Xây dựng URL RTSP chuẩn hóa theo từng vendor:
    - *Dahua / KBVision*: `rtsp://<user>:<pass>@<host>:554/cam/realmonitor?channel=1&subtype=0`
    - *Hikvision*: `rtsp://<user>:<pass>@<host>:554/Streaming/Channels/101`
    - *Tiandy*: `rtsp://<user>:<pass>@<host>:554/live/ch0`
  - **Quy tắc Codec & Remux (Zero-transcoding)**: `type: "h264"`, `vcodec: "copy"`, `record_vcodec: "copy"` (remux trực tiếp không tốn CPU).
  - **Quy tắc Xử lý Âm thanh (Audio Codec & Probe Workflow)**:
    - *Quy trình khi cài đặt/probe*: Khi thêm camera, hệ thống thăm dò (`probe`) cấu hình âm thanh. Nếu audio đang ở codec khác AAC (`pcm_alaw`, `pcm_mulaw`, `G.711A`, `G.711U`...), hệ thống **bắt buộc phải thử chuyển đổi encoder của camera về `AAC`** (`Audio.Compression=AAC` / `SetAudioAAC: true`).
    - *Camera CÓ/CHUYỂN THÀNH CÔNG sang AAC* (`audioEnable: true` và `audioCodec == "AAC"`): Thiết lập `acodec: "copy"`, `stream_acodec: "copy"`, `record_acodec: "copy"` (Zero-transcoding 100% cả video lẫn audio).
    - *Camera KHÔNG SỬA ĐƯỢC về AAC* (firmware không hỗ trợ AAC, read-back vẫn giữ non-AAC, hoặc tắt audio): Bắt buộc tắt copy âm thanh bằng cách gán `acodec: "no"`, `stream_acodec: "no"`, `record_acodec: "no"` trên Shinobi monitor.
  - **Quy tắc FFmpeg Flags**:
    - `cust_input`: `""` (**BẮT BUỘC ĐỂ TRỐNG** — xóa bỏ mọi cờ buffer/low_delay `-fflags nobuffer...`).
    - `cust_stream`: `""` (**BẮT BUỘC ĐỂ TRỐNG** — xóa bỏ mọi cờ stream `-hls_flags...`).
    - `cust_record`: `"-tag:v hvc1 -segment_format_options movflags=+faststart"` (**BẮT BUỘC**: `-tag:v hvc1` để container MP4 H.265 phát mượt trên Apple/Web; `-segment_format_options movflags=+faststart` truyền `movflags=+faststart` vào từng segment `.mp4` con của `-f segment`, giúp ngay khi đóng segment 5 phút `moov` atom hoàn chỉnh có đầy đủ bảng index `stbl` được đặt ngay tại byte `0x1C` đầu file — trình duyệt di động chỉ cần **1 HTTP Range request (~150ms)** để phát và lưu được trực tiếp vào **iPhone Photos ("Lưu Video")**. Tuyệt đối **KHÔNG** dùng `empty_moov` vì `mvhd.duration=0` không có bảng `stbl` khiến trình duyệt phải gửi **150+ HTTP Range requests tuần tự** để dò từng `moof` qua FRPC và bị iOS Safari / Photos từ chối).
    - `wall_clock_timestamp_ignore`: `"0"` (**BẮT BUỘC** để Shinobi tự động chèn cờ `-use_wallclock_as_timestamps 1`, ngăn ngừa lỗi trượt timescale `1/12800` khiến FPS nhảy vọt 11,983 fps khi mạng LAN camera bị nghẽn gói).
    - `cutoff`: `"5"` (**BẮT BUỘC TỐI THIỂU `5` PHÚT / CLIP** (`-segment_time 300`) — tuyệt đối không đặt `cutoff < 5` như 2 phút để tránh băm nhỏ file ghi hình và quá tải I/O + bảng `Videos` trong MySQL).
  - **Quy tắc Chống Rò Rỉ Worker Khi Camera Offline (`doSnapshot: false`)**:
    - Trong `/home/Shinobi/conf.json`, bắt buộc đặt `"doSnapshot": false`, và trong `/home/Shinobi/libs/monitor.js` vá `if(snapProcess && typeof snapProcess.terminate === 'function'){snapProcess.terminate()}` trước `processKill(snapProcess)`.
    - *Lý do*: Khi có camera bị rút điện/offline, mặc định mỗi 15s Shinobi gọi `cameraSendSnapshot` tạo một `Worker` (`snapshot.js` + `ffmpeg -s 500x500`). Do `processKill` kiểm tra `proc.pid` (vốn là `undefined` trên Node.js `Worker` thread), các Worker này không bị đóng sau 5s mà treo suốt 130s (TCP SYN timeout), làm tràn RAM `camera.js` khiến PM2 kill `camera.js` liên tục và làm đứt đoạn ghi hình của các camera đang online.
- **SyncFromShinobi (Pull: Shinobi Monitors -> `cameras.yaml`)**:
  - Đọc danh sách monitor từ Shinobi NVR.
  - Phân tích cú pháp chuỗi RTSP URL để trích xuất Host, Port, Username, Password, Channel number và tự động nhận diện Vendor.
  - Upsert thiết bị vào `Inventory`, tự động mã hóa mật khẩu AES-256-GCM.
- **Quy ước Khóa Redbida & Shinobi NVR (`/root/ota-mqtt/change_ok/`)**:
  - `shinobi_camera_id`: **Bắt buộc lưu Shinobi Group Key / Group ID** (ví dụ: `kely`, `pymid463`, `AWU8wJMd2l`). Đây là Group Key mà Node-RED dùng để ghép URL API Shinobi (`/<token>/hls/<group_key>/<mid>/s.m3u8` và `/media/usb1/<group_key>/<mid>/packed.mp4`).
  - `shinobi_group_key`: Lưu Group Key của Shinobi (đồng bộ cùng giá trị với `shinobi_camera_id`).
  - `shinobi_token`: Lưu API Key quyền `0.0.0.0` chuyên biệt cho client xem luồng (`watch_stream: 1`) và xem/tải video (`watch_videos: 1`).
  - `shinobi_monitor_token`: Lưu API Key quyền `0.0.0.0` chuyên biệt cho client đọc danh sách monitors (`get_monitors: 1`).
  - **Backend Admin API Key** (trong `/opt/ksp-cam/config.yaml` `shinobi.api_key`): Lưu API Key toàn quyền quản trị (`auth_socket`, `get_monitors`, `control_monitors`, `watch_stream`, `watch_videos`, `delete_videos`), **BẮT BUỘC gán IP `127.0.0.1`** để đảm bảo bảo mật tuyệt đối, chỉ cho phép backend `kspcam` gọi nội bộ.

---

### 3.8 Máy chủ MCP Nhúng (Embedded Model Context Protocol Server)

Package `internal/mcp` nhúng trực tiếp máy chủ giao thức **Model Context Protocol (MCP)** chuẩn JSON-RPC 2.0 (đặc tả `2024-11-05`) vào binary `kspcam`, cho phép các trợ lý AI (Antigravity, Claude, Cursor, Hermes, ChatGPT) điều khiển toàn diện hệ thống camera và Shinobi NVR.

#### A. Giao thức & Các Phương thức Vận chuyển (Transports)
1. **Chế độ dòng lệnh Stdio (`kspcam --mcp`)**:
   - Giao tiếp qua `os.Stdin` và `os.Stdout` bằng các dòng newline-delimited JSON.
   - **Bảo vệ Luồng Dữ liệu**: Tự động chuyển toàn bộ log sang `os.Stderr` để đảm bảo luồng `stdout` thuần JSON-RPC 2.0 không bị hỏng cấu trúc.
2. **Chế độ HTTP / SSE (`/mcp` trên cổng Web `:2028`)**:
   - `GET /mcp`: Mở luồng Server-Sent Events nhận thông báo sự kiện và trả về session endpoint URI.
   - `POST /mcp/messages?sessionId=...`: Gửi các lệnh gọi JSON-RPC trong phiên SSE.
   - `POST /mcp`: Xử lý trực tiếp các request JSON-RPC không trạng thái (Stateless Direct HTTP).

#### B. Cơ chế Bảo mật & Phân quyền API Key
- Cấu hình trong `config.yaml` qua section `mcp`:
  ```yaml
  mcp:
    enabled: true
    api_key: "secret-token-for-ai-assistant"
    allow_unauthenticated_loopback: true
  ```
- Client từ xa truyền API Key qua header `X-MCP-Key`, `Authorization: Bearer <key>`, hoặc query `?key=<key>`.
- Mặc định cho phép kết nối nội bộ Loopback (`127.0.0.1`, `::1`, `localhost`) mà không cần API Key khi `allow_unauthenticated_loopback: true`.

#### C. Bảng Danh mục 31+ Công cụ MCP Chuẩn hóa (MCP Tool Catalog)

| Nhóm Công Cụ | Tên Công Cụ (Tool Name) | Tham Số Đầu Vào (Parameters) | Mô Tả Chức Năng |
|---|---|---|---|
| **Camera Inventory** | `kspcam_list_cameras` | Không | Lấy danh sách toàn bộ camera trong kho inventory |
| | `kspcam_upsert_camera` | `id, host, port, vendor, user, pass, ...` | Thêm mới hoặc cập nhật thông tin camera vào kho |
| | `kspcam_delete_camera` | `id` | Xóa camera khỏi kho inventory |
| | `kspcam_probe_camera` | `id, timeout_seconds` | Thăm dò trực tiếp độ phân giải, FPS, codec, serial live |
| **Config & Bulk** | `kspcam_apply_profile` | `device_ids, profile, timeout_seconds` | Áp dụng cấu hình hàng loạt tuần tự có xác nhận đọc lại |
| | `kspcam_set_channel_name` | `id, channel, name` | Đổi tên hiển thị của kênh camera trên NVR |
| | `kspcam_set_osd` | `id, channel, lines, enabled` | Cấu hình chèn chữ OSD lên hình ảnh camera |
| | `kspcam_reboot_camera` | `id, timeout_seconds` | Khởi động lại camera hoặc NVR từ xa |
| | `kspcam_change_password` | `device_ids, new_password, old_password` | Đổi mật khẩu hàng loạt và cập nhật kho mã hóa |
| **Discovery & Diagnosis** | `kspcam_scan_lan` | `method, subnet` | Quét dò tìm thiết bị mạng (ONVIF/SADP/Dahua/Nmap) |
| | `kspcam_try_password` | `targets, usernames, passwords` | Thử danh sách tài khoản lên camera đã quét |
| | `kspcam_wifi_scan` | `id` | Yêu cầu camera quét danh sách sóng Wi-Fi xung quanh |
| | `kspcam_get_network` | `id` | Đọc cấu hình card mạng và địa chỉ IP của camera |
| | `kspcam_get_nvr_health` | `id` | Đọc báo cáo chẩn đoán sức khỏe ghi hình NVR |
| | `kspcam_get_recordings` | `id, channel, start, end` | Tra cứu danh sách đoạn video ghi hình trên thiết bị |
| | `kspcam_get_snapshot` | `id, channel, stream` | Lấy ảnh snapshot tức thời dạng base64 |
| **Shinobi Management** | `shinobi_list_monitors` | Không | Lấy danh sách tất cả monitor trên Shinobi NVR |
| | `shinobi_add_monitor` | `name, host, port, vendor, user, pass, ...` | Thêm monitor mới vào Shinobi NVR |
| | `shinobi_edit_monitor` | `mid, name, host, port, vendor, ...` | Chỉnh sửa cấu hình monitor trên Shinobi |
| | `shinobi_delete_monitor` | `mid` | Xóa monitor khỏi Shinobi NVR |
| | `shinobi_sync_to_shinobi` | Không | Đẩy danh sách camera từ `cameras.yaml` sang Shinobi |
| | `shinobi_sync_from_shinobi`| Không | Kéo danh sách monitor từ Shinobi về `cameras.yaml` |
| | `shinobi_sync_inventory` | `direction` (`push`/`pull`) | Đồng bộ danh mục 2 chiều theo hướng chỉ định |
| | `shinobi_change_monitor_state` | `mid, state` (`start`/`stop`/`record`) | Điều khiển trạng thái luồng video monitor |
| | `shinobi_get_videos` | `mid, limit` | Lấy danh sách video clip đã ghi hình trên Shinobi |
| **RedBida & Onboarding** | `redbida_list_catalog` | `group, editableOnly` | Liệt kê toàn bộ metadata, nhóm, kiểu dữ liệu và rủi ro cấu hình Bida |
| | `redbida_get_keys` | `keys, all` | Đọc giá trị live các khóa từ MQTT broker (`/private/i_gets`, tự động ẩn mật khẩu) |
| | `redbida_set_keys` | `changes, confirmed` | Ghi giá trị các khóa qua MQTT (`/private/i_sets`) kèm xác nhận đọc lại |
| | `redbida_apply_onboarding_preset` | `title, cameraCount, bg, groupKey, ...` | 1-Click Onboarding: tính toán & áp dụng đồng bộ 15 tham số Golden Template |
| | `redbida_trigger_go2rtc` | Không | Gửi cờ kích hoạt Node-RED biên dịch cấu hình luồng `/root/go2rtc.yaml` |
| | `redbida_get_time_status` | Không | Đọc đồng hồ hệ thống RFC 3339 và trạng thái đồng bộ NTP (`timedatectl`) |
| **Box Rescue / Failover** | `kspcam_rescue_box` | `action, peerName, iface, vip, frpcSubdomain, monitorsJson` | Kích hoạt / hủy / kiểm tra chế độ Cứu hộ Box hỏng (`Zero-Idle Failover`) |

---

### 3.9 Tự động hóa Cấp phát Ansible (Ansible Automated Provisioning & Key Generation)

Tự động hóa triển khai và cấu hình Shinobi NVR được quản lý qua role Ansible `app_ksp_bida` trên máy chủ build `172.16.5.180` (`/build/armbian-build/ansible/playbook/roles/app_ksp_bida`).

#### A. Quy trình Cấp phát Tự động (`tasks/shinobi_provision.yml`)
1. **Kiểm tra Shinobi Service**: Thăm dò cổng 8080 trên target box (`wait_for 127.0.0.1:8080`).
2. **Thử Đăng nhập Người dùng Thường**: Gọi `POST /?json=true` với user `<SHINOBI_ADMIN_EMAIL>` / `<SHINOBI_USER_PASSWORD>`.
3. **Kích hoạt Super Admin (Khi Chưa Có User)**:
   - Đăng nhập Super Admin qua `POST /super/?json=true` (`<SHINOBI_SUPER_EMAIL>` / `<SHINOBI_SUPER_PASSWORD>`).
   - Đảm bảo `super.json` chứa token hợp lệ.
   - Đăng ký tài khoản Admin mới qua `POST /super/<super_token>/accounts/registerAdmin`.
   - Đăng nhập lại tài khoản người dùng và trích xuất `auth_token` và Group Key (`ke`).
4. **Cấp phát Dedicated 127.0.0.1 API Key**:
   - Truy vấn danh sách API Key qua `GET /<token>/api/<groupKey>/list`.
   - Nếu chưa có key gán IP `127.0.0.1`, gọi `POST /<token>/api/<groupKey>/add` tạo key mới với đầy đủ quyền hạn (`auth_socket`, `get_monitors`, `control_monitors`, `watch_stream`, `watch_videos`, `delete_videos`).
5. **Ghi Cấu hình & Khởi động Dịch vụ**:
   - Ghi cấu hình `/opt/ksp-cam/config.yaml` chứa section `shinobi` (`api_url`, `api_key`, `group_key`) và section `mcp`.
   - Cài đặt và khởi động lại systemd unit `kspcam.service`.
   - Tự động seed danh sách camera ban đầu qua `kspcam --import-shinobi`.
6. **Nguyên tắc Bảo mật Cốt lõi**: Mật khẩu Super Admin và thông tin đăng nhập cấp phát chỉ tồn tại trong Ansible task/vars, tuyệt đối không bị hardcode trong mã nguồn Go của `kspcam`.


---

### 3.10 Cầu nối NVR / Thẻ nhớ Camera Không Thẻ Nhớ (`Zero-CPU NVR/Cam-SD Fallback Bridge`)

Khi Edge Box không gắn thẻ nhớ `/media/usb1` (chế độ `Diskless / NVR-Direct`) hoặc thẻ nhớ gặp sự cố vật lý giữa ca, bộ 3 dịch vụ `kspcam (:2028)` ↔ `go-shinobi-ksp (:8080)` ↔ `redbida-go (:2023)` tự động liên thông qua khóa nội bộ `X-Kspcam-Key` trên `127.0.0.1`:
1. **Bất biến `0% CPU Encode` (`100% Stream Copy`)**: Tuyệt đối cấm chạy `libx264`, `libx265` hay `-c:a aac` bằng CPU trên Box iNut. Mọi luồng rút từ đầu ghi (nhị phân `0xbb` `.dav` trên Dahua, `ISAPI IMKH` / RTSP trên Hikvision) đều đóng gói bằng `-c:v copy -c:a copy` (tự động fallback sang `-c:v copy -an` nếu âm thanh G.711 không tương thích MP4) kèm `-tag:v hvc1 -movflags +faststart` đặt `moov` tại byte `0x1C`.
2. **Kho đệm RAM `/dev/shm/kspcam-clips` & Bảo vệ đầu ghi**: Tự động giới hạn LRU `120 MB` trên box RAM 1GB (`240 MB` trên box RAM 2–4GB, TTL `10 phút`), khóa semaphore tối đa `2` luồng đồng thời / IP đầu ghi NVR và `1` luồng tuần tự đối với camera cắm thẻ nhớ lẻ (`[Cam-SD]`).
3. **Virtual 5-Minute Slicer & Cắt Clip Trực Tiếp**: `go-shinobi-ksp` tự băm lịch sử NVR thành các khung 5 phút `v_nvr_YYYY-MM-DDTHH-MM-SS_<dur>.mp4` (khung mới nhất sát `now - 3s` không cần chạy `date -s`) và hỗ trợ `Hybrid Merge` với thẻ nhớ cũ; `redbida-go` phát trực tiếp `HTTP 206 Byte-Range` và gộp khoảng cắt liên tiếp vào `/dev/shm/redbida-cuts`. Xem đặc tả chi tiết tại [`docs/PROTOCOL-NVR-BRIDGE.md`](./docs/PROTOCOL-NVR-BRIDGE.md).
4. **Sổ tay Quy trình Triển khai Thực địa (`Diskless`, `Hybrid SD+NVR 72h`, `1-Click Box Rescue` & `Failback SOP`)**: Xem hướng dẫn từng bước và kịch bản tự động hóa tại [`docs/DEPLOYMENT-NVR-HYBRID-RESCUE.md`](./docs/DEPLOYMENT-NVR-HYBRID-RESCUE.md) và [`docs/PROTOCOL-BOX-RESCUE.md`](./docs/PROTOCOL-BOX-RESCUE.md).

### 3.11 Bộ Lập Lịch & Hẹn Giờ Thực Thi API Hướng Đối Tượng (`internal/scheduler` — OOP Extensible Engine)

Hệ thống `kspcam` tích hợp bộ lập lịch tác vụ độc lập, chuẩn hướng đối tượng (OOP) phục vụ việc tự động hóa điều khiển camera theo thời gian thực (ví dụ: chuyển chế độ màu Ngày/Đêm, khởi động lại, kích hoạt profile):
1. **Kiến trúc Hướng Đối Tượng & Mở Rộng (`Action` Pattern & Registry)**:
   - Interface `Action`:
     ```go
     type Action interface {
         Type() string
         Validate() error
         Execute(ctx context.Context, inv *config.Inventory, timeout time.Duration) (string, error)
         Summary() string
     }
     ```
   - Cơ chế Action Registry (`RegisterAction`, `ParseAction`, `RegisteredActions`) cho phép cắm thêm bất kỳ hành động mới nào mà không phải sửa lõi scheduler.
   - Các Action tích hợp sẵn:
     - `PictureDayNightAction` (`picture_day_night`): Điều khiển chế độ màu (`DayNightColor`: `0` = Màu Full-Color, `1` = Tự động Auto, `2` = Trắng đen B&W) trên camera Dahua / Imou / KBVision thông qua `camera.PictureSettings.SetPicture`, tự động đồng bộ đèn trợ sáng (`syncDayNightAndSupplementLight`) và xác nhận đọc lại (`read-back verification`).
     - `RebootAction` (`reboot`): Khởi động lại thiết bị theo danh sách ID.
2. **Cơ Chế Kích Hoạt & Định Tuyến Thời Gian (`Schedule`)**:
   - Hỗ trợ định dạng giờ 24h `"HH:MM"` hàng ngày kết hợp lọc theo ngày trong tuần (`daysOfWeek: [0..6]`, 0=Chủ nhật; để trống = chạy hàng ngày).
   - Tự động tính toán thời điểm chạy tiếp theo (`NextRunAt`) và kiểm tra mỗi phút (`tickInterval`).
3. **Lưu Trữ Bền Vững & Nhật Ký Lịch Sử (`schedules.json`)**:
   - Tự động lưu cấu hình công việc ra file JSON (`schedules.json` nằm cùng thư mục `config.yaml` / `cameras.yaml`).
   - Vòng đệm nhật ký lịch sử (`circular buffer`) lưu tối đa 50 lần chạy gần nhất (`ExecutionRecord`: trigger time, duration, status, message, error).
4. **Cấu Hình Mặc Định Tự Động Gieo (Default Seeded Jobs)**:
   - `07:00` hàng ngày: Chuyển Camera 2 & 3 sang chế độ Màu Full-Color (`DayNightColor: 0`).
   - `17:00` hàng ngày: Chuyển Camera 2 & 3 về chế độ Tự động Auto (`DayNightColor: 1`).

---

## 4. Luồng xử lý cấu hình tuần tự (Sequence Diagram)

### 4.1 Sơ đồ Trình tự Áp dụng Hàng loạt (Bulk Apply Execution Sequence)

```mermaid
sequenceDiagram
    autonumber
    actor User as Quản trị viên (Web UI / API)
    participant Server as internal/server (handleApply)
    participant Bulk as internal/bulk (Apply)
    participant Cam as internal/camera (Camera Interface)
    participant HW as Camera IP / Đầu ghi NVR thực tế

    User->>Server: POST /api/apply {deviceIds, profile, timeoutSeconds}
    Note over Server: Thiết lập HTTP 200 & Header text/event-stream (SSE)
    Server->>Bulk: bulk.Apply(ctx, inv, req, timeout, emitSSE)

    loop Duyệt tuần tự từng Camera (Sequential Safety Loop)
        Bulk->>Server: emitSSE(Event: "device_start", deviceIndex, total)
        Server-->>User: SSE: data: {"type":"device_start","index":1,"total":5}\n\n

        Bulk->>Cam: camera.Open(device)
        Cam->>HW: TCP Connect & Xác thực 2 bước (Digest / DVRIP MD5)
        HW-->>Cam: Xác thực thành công (Session Ready)

        Bulk->>Cam: cam.Apply(ctx, profile, emitStep)

        loop Từng bước trong Profile (Codec, Res, FPS, GOP, Bitrate, Audio, SmartCodec, OSD)
            Note over Cam,HW: Giai đoạn 1: Đọc hiện trạng (Pre-check)
            Cam->>HW: GET Current Config (Encode Table / ISAPI XML)
            HW-->>Cam: Trả về thông số hiện tại
            
            alt Thông số đã khớp với mục tiêu
                Cam->>Bulk: emitStep(StepResult: OK, "đã đúng từ trước, bỏ qua")
            else Cần thay đổi thông số
                Note over Cam,HW: Giai đoạn 2: Ghi cấu hình mới (Mutate)
                Cam->>HW: SET / PUT New Config (SetCodec / XML PUT)
                HW-->>Cam: Trả về kết quả ghi (OK hoặc mã lỗi)
                
                Note over Cam,HW: Giai đoạn 3: Đọc lại xác nhận (Read-back Verification)
                Cam->>HW: GET Verified Config (Đọc lại thực tế)
                HW-->>Cam: Trả về thông số đang chạy trên cảm biến
                
                Note over Cam: So sánh Verified Config vs Target Config
                alt Khớp chính xác (Exact Match)
                    Cam->>Bulk: emitStep(StepResult: OK, "đổi thành công")
                else Bị ép dải (Clamped / Degraded)
                    Cam->>Bulk: emitStep(StepResult: OK, "camera tự điều chỉnh về mức gần nhất")
                else Không đổi (Unchanged / Ignored)
                    Cam->>Bulk: emitStep(StepResult: FAILED, "camera không hỗ trợ tham số này")
                end
            end

            Bulk->>Server: Chuyển tiếp StepResult
            Server-->>User: SSE: data: {"type":"step","step":"codec","ok":true,...}\n\n
        end

        Cam->>HW: Đóng kết nối phiên (Close)
        Bulk->>Server: emitSSE(Event: "device_done", deviceId, ok)
        Server-->>User: SSE: data: {"type":"device_done","deviceId":"cam-01","ok":true}\n\n
    end

    Bulk->>Server: emitSSE(Event: "done")
    Server-->>User: SSE: data: {"type":"done"}\n\n
```

### 4.2 Máy Trạng Thái Xác Nhận Đọc Lại (Tri-State Verification Logic)
Mỗi bước áp dụng tham số được phân loại nghiêm ngặt thành 3 trạng thái:
1. **Exact Match (`OK: true`)**: Giá trị đọc lại trùng khớp 100% với giá trị yêu cầu trong profile.
2. **Clamped / Adjusted Match (`OK: true` kèm cảnh báo)**: Phần cứng camera chấp nhận lệnh ghi nhưng tự động làm tròn/ép dải về mức gần nhất mà chip DSP hỗ trợ (ví dụ yêu cầu Bitrate 4096 Kbps nhưng camera tự ép về 4000 Kbps). Hệ thống ghi nhận thành công và hiển thị rõ giá trị thực tế.
3. **Unchanged Failure (`OK: false` kèm lý do chi tiết)**: Camera trả về `result: true` hoặc HTTP 200 nhưng giá trị đọc lại vẫn giữ nguyên như cũ (do chip không hỗ trợ H.265 hoặc độ phân giải vượt quá cảm biến). Hệ thống báo lỗi ngay để người dùng không bị lầm tưởng.

### 4.3 Luồng Đồng Bộ Shinobi NVR & Gọi Công Cụ MCP (Shinobi Sync & MCP Tool Flow)

```mermaid
sequenceDiagram
    autonumber
    actor AI as Trợ Lý AI / Web UI
    participant MCP as internal/mcp (MCPServer / SSE / Stdio)
    participant ShinobiClient as internal/shinobi (Client)
    participant Inv as internal/config (Inventory)
    participant ShinobiAPI as Shinobi NVR Service (:8080)

    AI->>MCP: JSON-RPC tools/call {"name":"shinobi_sync_to_shinobi"}
    MCP->>ShinobiClient: SyncToShinobi(ctx, inv)
    ShinobiClient->>Inv: List() (Đọc danh sách camera hiện có)
    Inv-->>ShinobiClient: []Device (Host, Port, User, Pass, Vendor)
    
    ShinobiClient->>ShinobiAPI: GET /<key>/monitor/<groupKey> (Lấy danh sách monitor hiện có)
    ShinobiAPI-->>ShinobiClient: []Monitor
    
    loop Duyệt từng Camera trong Inventory
        Note over ShinobiClient: Tạo RTSP stream URL chuẩn hóa & copy codec
        ShinobiClient->>ShinobiAPI: POST /<key>/configureMonitor/<groupKey>/<mid> (Upsert Monitor)
        ShinobiAPI-->>ShinobiClient: {"ok": true, "msg": "saved"}
    end
    
    ShinobiClient-->>MCP: SyncReport {Added, Updated, Unchanged, Errors}
    MCP-->>AI: JSON-RPC Response {content: [{"type":"text", "text": "Đồng bộ thành công..."}]}
```

---

## 5. Các bài học kinh nghiệm & Gotchas kỹ thuật (Hard-won Gotchas)

### 5.1 Bảng Tổng Hợp Gotchas Thực Địa

| Thành Phần / Giao Thức | Vấn Đề / Hành Vi Firmware Thực Tế | Giải Pháp Chuẩn Trong Codebase |
|---|---|---|
| **Dahua DVRIP vs DHIP** | Gửi gói tin DHIP HTTP lên cổng 37777 sẽ bị camera im lặng drop kết nối. | Cổng 37777 thuần túy là TCP DVRIP; bắt buộc dùng khung 32-byte header `\xa0`/`\xb0` cho login và `\xf6` cho JSON-RPC. |
| **Dahua Multi-Frame Header** | Byte `header[16:20]` vừa mang ý nghĩa `TotalLength` (trên gói `0xf6`), vừa mang ý nghĩa `SessionID` (trên gói `0xb0`). | Chỉ áp dụng kiểm tra sanity check độ dài đa gói khi `header[0] == 0xf6`. Tuyệt đối không kiểm tra trên gói `\xb0` để tránh văng lỗi đăng nhập. |
| **Dahua Silent Rejection** | Khi gửi Codec H.265 lên camera chỉ hỗ trợ H.264, camera trả về `result: true` nhưng không đổi cấu hình. | Bắt buộc thực hiện bước Read-Back GET để đối chiếu giá trị thực tế sau khi ghi. |
| **Dahua OSD Line Mirroring** | Ghi OSD vào bảng `VideoWidget.CustomTitle` nếu chỉ ghi slot 0 (Main stream) thì thiết bị sẽ bỏ qua. | Bắt buộc phải ghi đè đồng thời slot 0 (Main) và slot 1 (Sub) cùng một chuỗi text (`camera.go:701-724`). |
| **Dahua Snapshot NAT** | API chụp ảnh `/cgi-bin/snapshot.cgi` chạy trên HTTP cổng 80, không chạy qua cổng 37777. | Nếu camera đặt sau NAT chỉ mở cổng 37777, snapshot HTTP sẽ lỗi 502 trong khi cấu hình DVRIP vẫn chạy bình thường. Có thể fallback qua snapshot nhị phân DVRIP frame `0x11`. |
| **Hikvision Full XML** | Gửi XML bị cắt giảm trường hoặc thiếu thẻ cha lên `PUT /ISAPI/Streaming/channels/{id}` bị lỗi `statusCode 4 "Invalid XML Content"`. | Luôn giữ nguyên 100% tài liệu XML lấy từ GET, chỉ mutate trực tiếp các thẻ mục tiêu trên chuỗi byte (`replaceXMLTagInNthBlock`). |
| **Hikvision SmartCodec** | Gọi endpoint phụ `PUT /channels/{id}/smartCodec` bị nhiều dòng NVR từ chối (`Invalid Operation`). | Ưu tiên mutate trực tiếp thẻ inline `<SmartCodec><enabled>true/false</enabled>` ngay trong XML StreamingChannel chính. |
| **Hikvision Tag Absence** | Hàm `replaceXMLTag` không làm gì nếu thẻ không tồn tại trong XML ban đầu. | Sử dụng `mutateStreamChannelStrict` để kiểm tra sự tồn tại của thẻ trước khi sửa, báo lỗi rõ ràng nếu XML thiếu thẻ. |
| **Hikvision Framerate Scale** | Thẻ `<maxFrameRate>` của ISAPI quy định đơn vị là $\text{fps} \times 100$. | Luôn nhân 100 khi ghi xuống camera (ví dụ 25 fps ghi `2500`) và chia 100 khi đọc hiển thị lên Web UI. Giá trị `0` là pass-through. |
| **Hikvision Channel Names** | Thẻ `<channelName>` trong StreamingChannel chỉ là tên ID mặc định (`"Camera 01"`). | Tên kênh thật do người dùng đặt trên NVR phải đọc tại `/ISAPI/ContentMgmt/InputProxy/channels/{id}`. |
| **Tiandy / Fast MP4 RAM Tmpfs** | Việc tải video song song tạo các file chunk tạm trong thư mục `/tmp`. | Do `/tmp` trên nhiều hệ thống nhúng là RAM-backed tmpfs (~1GB), các phiên xuất video bị giới hạn tối đa 20 phút để chống tràn RAM hệ điều hành. |
| **Shinobi Zero-Transcoding** | Nếu cấu hình Shinobi monitor dùng bộ mã hóa khác codec gốc, tiến trình FFmpeg chạy ngầm sẽ ngốn 100% CPU trên các chip ARM/Gateway nhúng. | Luôn đặt `vcodec: "copy"` và `acodec: "copy"` trong JSON monitor để luồng RTSP được ghi thẳng vào file mà không tốn CPU. |
| **Shinobi Manual Sync Control** | Chạy tiến trình đồng bộ ngầm tự động liên tục có nguy cơ gây race condition ghi đè/xóa nhầm monitor tùy biến. | Tuân thủ triết lý điều khiển thủ công: chỉ đồng bộ khi người dùng bấm nút hoặc AI Agent gọi lệnh qua API/MCP. |
| **Shinobi Offline Snapshot Worker Leak** | Khi có camera rút điện/offline, `monitor.js` tạo `Worker` (`snapshot.js`) mỗi 15s nhưng `processKill(snapProcess)` kiểm tra `proc.pid` (`undefined` trên `Worker`) nên không kill được, làm rò rỉ hàng chục V8 Isolate và khiến PM2 kill `camera.js` mỗi 90s. | Đặt `"doSnapshot": false` trong `/home/Shinobi/conf.json`, `"snap": "0"` trong monitor details, vá `snapProcess.terminate()` trong `libs/monitor.js` và đặt PM2 `camera` `max_memory_restart` $\ge$ `280M–300M`. |
| **FFmpeg Segment MP4 `faststart` vs `empty_moov` trên Mobile** | Đặt `-movflags +faststart` ở cấp ngoài cùng với `-f segment` bị muxer `segment` bỏ qua (khiến `moov` nằm cuối file 60MB), còn nếu dùng `movflags=frag_keyframe+empty_moov+default_base_moof` thì `moov` rỗng (`duration=0`, 150 mảnh `moof`) khiến trình duyệt di động phải bắn **150+ HTTP Range requests tuần tự** (treo 35–60s qua 4G/FRPC) và bị iOS Safari / iPhone Photos từ chối phát/lưu. | Bắt buộc dùng `-tag:v hvc1 -segment_format_options movflags=+faststart` trong `cust_record` để truyền thẳng `movflags=+faststart` vào từng segment `.mp4` con, đặt `moov` đầy đủ ngay tại byte `0x1C` đầu file (tải phát trong **1 Range request ~150ms**, tương thích 100% iOS/Android). |
| **MCP Stdio Stdout Isolation** | Trong Stdio mode (`--mcp`), nếu bất kỳ thư viện nào in log ra `os.Stdout`, gói tin JSON-RPC 2.0 sẽ bị vỡ cấu trúc khiến client AI ngắt kết nối. | Tự động chuyển toàn bộ `log.SetOutput(os.Stderr)` và cấm in dữ liệu ngoài JSON-RPC ra stdout. |
| **MCP Loopback Auth Bypass** | Khi chạy local trên box, việc yêu cầu API Key phức tạp có thể cản trở script/daemon cục bộ. | Cho phép bypass xác thực cho IP Loopback (`127.0.0.1`, `::1`) khi cờ `allow_unauthenticated_loopback: true`, trong khi các kết nối từ xa qua HTTP/SSE vẫn bắt buộc phải có API Key. |

### 5.2 Mô hình An toàn & Bộ Đếm Điều Hướng (Concurrency & Safety Architecture)
- **Áp dụng Tuần Tự (Per-camera Sequential Execution)**: Toàn bộ tác vụ bulk apply được điều phối chạy tuần tự từng camera một trong `internal/bulk/bulk.go`.
- **Hệ Thống Semaphore Giới Hạn Tài Nguyên**:
  - `playbackSem = make(chan struct{}, 4)`: Giới hạn tối đa 4 luồng RTSP Playback đồng thời.
  - `liveSem = make(chan struct{}, 3)`: Giới hạn tối đa 3 luồng live MJPEG DVRIP đồng thời.
  - `ffmpegSem = make(chan struct{}, cap)`: Giới hạn số tiến trình FFmpeg snapshot chạy nền.
  - `buildSem = make(chan struct{}, 1)`: Tuần tự hóa các tác vụ đóng gói Fast MP4 để bảo vệ I/O đĩa.
  - `snapshotCache` (`server/snapshot_cache.go`): Singleflight mutex theo từng Camera ID, gộp các request snapshot trùng lặp trong thời gian ngắn thành một lần gọi phần cứng duy nhất.

---

## 6. Test Harness & Môi trường phát triển

### 6.1 Lệnh Build & Kiểm tra (Makefile Verification Commands)

```bash
# 1. Thiết lập biến môi trường Go SDK (nếu chạy trong môi trường subagent)
export PATH="/home/ksp/go-sdk/bin:$PATH"

# 2. Build binary tĩnh mặc định (Pure Go, CGO_ENABLED=0, không cgo)
make build

# 3. Chạy ứng dụng nội bộ với file config mẫu
./kspcam --addr 0.0.0.0:2028 --config config.example.yaml

# 4. Chạy toàn bộ Go Unit Tests (39 test files)
make test          # hoặc: go test -v -race ./...

# 5. Kiểm tra định dạng code & phân tích tĩnh (Static Analysis)
make fmt && make vet

# 6. Build đa kiến trúc tĩnh (AMD64, ARMv7, ARM64) xuất ra thư mục dist/
make build-all

# 7. Build phiên bản hỗ trợ Cgo Hikvision Port 8000 SDK (Yêu cầu HIKSDK path)
HIKSDK=/path/to/hpsdk make build-hiksdk

# 8. Sinh lại file chỉ mục tài liệu trợ giúp Web nhúng (docgen)
make docs

# 9. Kiểm tra độ phủ tài liệu API và UI navigation tabs
make docs-check
```

### 6.2 Test UI Tự Động (Playwright E2E Test Suite)
Bộ test E2E cho giao diện Web (`tests/ui/`) được thiết kế tách biệt hoàn toàn, khởi chạy một static server Python giả lập cổng 4173 và can thiệp toàn bộ API qua cơ chế intercept `page.route()` trong `tests/ui/fixtures.js`:

```bash
# Cài đặt Playwright test runner và browser engine
npm install

# Chạy toàn bộ 102 E2E UI test cases
npm run test:ui

# Chạy riêng 1 file test cụ thể
npx playwright test tests/ui/bulk.spec.js
```

### 6.3 Script Chẩn Đoán & Công Cụ Phụ Trợ
- `chk_samples.js` & `chk_vnmap.js`: Script Node.js tự động kiểm tra responsive layout, đo đạc bounding box và kiểm tra tràn ngang màn hình di động (`scrollWidth > innerWidth`).
- `tools/hik-oracle/`: Ứng dụng C++ độc lập dùng để đảo ngược và đối chiếu hành vi gói tin SDK Port 8000.
- `tools/docgen/`: Tool quét mã nguồn `server.go` và `app.js` để đảm bảo 100% route API đều có tài liệu hướng dẫn tương ứng.

---

### 6.4 Chiến Lược Mock Simulator (Kiểm Thử Không Cần Camera Thật)

Dưới đây là mã nguồn blueprint chuẩn Go cho Mock DVRIP TCP Server và Mock ISAPI HTTP Server, sẵn sàng nhúng vào các bộ test:

#### A. Blueprint Mock Dahua DVRIP TCP Server
```go
package testutil

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
)

type MockDVRIPServer struct {
	Listener net.Listener
	Addr     string
	Username string
	Password string
	SessionID uint32
	Channels map[int]map[string]any
}

func StartMockDVRIP(t *testing.T, user, pass string) *MockDVRIPServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind mock dvrip port: %v", err)
	}
	s := &MockDVRIPServer{
		Listener:  ln,
		Addr:      ln.Addr().String(),
		Username:  user,
		Password:  pass,
		SessionID: 12345678,
		Channels: map[int]map[string]any{
			0: {"Width": float64(1920), "Height": float64(1080), "FPS": float64(25), "Compression": "H.264"},
		},
	}
	go s.serve()
	return s
}

func (s *MockDVRIPServer) serve() {
	for {
		conn, err := s.Listener.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *MockDVRIPServer) handleConn(c net.Conn) {
	defer c.Close()
	buf := make([]byte, 32)
	for {
		if _, err := io.ReadFull(c, buf); err != nil {
			return
		}
		magic := binary.BigEndian.Uint32(buf[0:4])
		chunkLen := binary.LittleEndian.Uint32(buf[4:8])
		payload := make([]byte, chunkLen)
		if chunkLen > 0 {
			if _, err := io.ReadFull(c, payload); err != nil {
				return
			}
		}

		switch magic {
		case 0xa0010000: // Step 1: Realm Request
			realmBody := []byte("Realm:Login to MOCKDEVICE\r\nRandom:1234567890abcdef\r\n\r\n")
			respHdr := make([]byte, 32)
			binary.BigEndian.PutUint32(respHdr[0:4], 0xb0000000)
			binary.LittleEndian.PutUint32(respHdr[4:8], uint32(len(realmBody)))
			c.Write(respHdr)
			c.Write(realmBody)

		case 0xa0050000: // Step 2: Login Hash
			respHdr := make([]byte, 32)
			binary.BigEndian.PutUint32(respHdr[0:4], 0xb0000000)
			binary.LittleEndian.PutUint32(respHdr[8:12], 0x0008) // 0x0008 = Success
			binary.LittleEndian.PutUint32(respHdr[16:20], s.SessionID)
			c.Write(respHdr)

		case 0xf6000000: // JSON-RPC Request
			var req map[string]any
			json.Unmarshal(payload, &req)
			method, _ := req["method"].(string)
			reqID, _ := req["id"].(float64)

			var resPayload []byte
			if method == "configManager.getConfig" {
				res := map[string]any{
					"id": reqID, "session": s.SessionID, "result": true,
					"params": map[string]any{
						"table": []map[string]any{
							{"MainFormat": []map[string]any{{"Video": s.Channels[0]}}},
						},
					},
				}
				resPayload, _ = json.Marshal(res)
			} else if method == "configManager.setConfig" {
				resPayload, _ = json.Marshal(map[string]any{"id": reqID, "session": s.SessionID, "result": true})
			} else if method == "magicBox.getSerialNo" {
				resPayload, _ = json.Marshal(map[string]any{"id": reqID, "session": s.SessionID, "result": map[string]any{"serialNumber": "MOCK-SERIAL-8888"}})
			}

			respHdr := make([]byte, 32)
			binary.BigEndian.PutUint32(respHdr[0:4], 0xf6000000)
			binary.LittleEndian.PutUint32(respHdr[4:8], uint32(len(resPayload)))
			binary.LittleEndian.PutUint32(respHdr[16:20], uint32(len(resPayload)))
			binary.LittleEndian.PutUint32(respHdr[24:28], s.SessionID)
			c.Write(respHdr)
			c.Write(resPayload)
		}
	}
}

func (s *MockDVRIPServer) Close() {
	s.Listener.Close()
}
```

#### B. Blueprint Mock Hikvision ISAPI Server
```go
package testutil

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

type MockISAPIServer struct {
	Server    *httptest.Server
	Username  string
	Password  string
	StreamXML string
	mu        sync.Mutex
}

func StartMockISAPI(user, pass string) *MockISAPIServer {
	m := &MockISAPIServer{
		Username: user,
		Password: pass,
		StreamXML: `<?xml version="1.0" encoding="UTF-8"?>
<StreamingChannel xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">
    <id>101</id>
    <channelName>Camera 01</channelName>
    <enabled>true</enabled>
    <Video>
        <enabled>true</enabled>
        <videoCodecType>H.264</videoCodecType>
        <videoResolutionWidth>1920</videoResolutionWidth>
        <videoResolutionHeight>1080</videoResolutionHeight>
        <maxFrameRate>2500</maxFrameRate>
        <GovLength>50</GovLength>
        <SmartCodec><enabled>false</enabled></SmartCodec>
    </Video>
</StreamingChannel>`,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ISAPI/Streaming/channels/101", m.handleStream)
	mux.HandleFunc("/ISAPI/Streaming/channels", m.handleStreamList)

	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "" || !strings.Contains(auth, `Digest username="`+m.Username+`"`) {
			w.Header().Set("WWW-Authenticate", `Digest realm="IP Camera", nonce="mocknonce1234", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	return m
}

func (m *MockISAPIServer) handleStream(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(m.StreamXML))
	} else if r.Method == http.MethodPut {
		body, _ := io.ReadAll(r.Body)
		m.StreamXML = string(body)
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<ResponseStatus xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0"><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
	}
}

func (m *MockISAPIServer) handleStreamList(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	w.Write([]byte(`<StreamingChannelList xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">` + m.StreamXML + `</StreamingChannelList>`))
}

func (m *MockISAPIServer) Close() {
	m.Server.Close()
}
```

---

## 7. Quy ước & Hướng dẫn dành cho AI Agent (Hermes / Gemini / Claude)

### 7.1 Quy Tắc Lập Trình Go & Ranh Giới Kiến Trúc
1. **Kỷ Luật Phụ Thuộc (Zero Heavy Dependencies)**:
   - Ưu tiên thư viện chuẩn Go (`net/http`, `crypto`, `sync`, `encoding/xml`, `encoding/json`).
   - Duy trì duy nhất 2 thư viện bên ngoài: `gopkg.in/yaml.v3` (đọc ghi YAML) và `golang.org/x/crypto` (bcrypt, AES-GCM).
   - Tuyệt đối không đưa thêm web framework cồng kềnh (Gin, Echo, Fiber) hay ORM vào dự án.
2. **Nguyên Tắc Cô Lập Cgo (Pure Go First)**:
   - Tuyệt đối không thêm `import "C"` vào các package mặc định (`internal/dahua`, `internal/isapi`, `internal/camera`, `internal/bulk`, `internal/server`).
   - Mọi mã Cgo chỉ được phép nằm trong `internal/hiksdk` và phải có build tag `//go:build hiksdk`.
3. **Xử Lý Lỗi Rõ Ràng & Bọc Lỗi (Error Wrapping)**:
   - Luôn bọc ngữ cảnh cho lỗi: `fmt.Errorf("dahua dial %s: %w", addr, err)`.
   - Sử dụng Sentinel Errors để phân nhánh xử lý (`errors.Is(err, dahua.ErrDialUnreachable)`).
   - Không được làm dừng cả batch (`bulk.Apply`) khi 1 camera gặp sự cố. Mỗi thao tác phải trả về `StepResult` phân loại rõ ràng (`OK`, `Failed`, `Skipped`).
4. **Bảo Mật Dữ Liệu Lưu Trữ (Security at Rest)**:
   - Mật khẩu lưu trong `cameras.yaml` luôn phải đi qua hàm mã hóa AES-GCM trong `internal/config/crypto.go`.
   - Không in mật khẩu thô ra log console hoặc log stream SSE.
   - Luôn kiểm tra tính an toàn của đầu vào IP/Subnet trước khi gọi lệnh hệ thống (ví dụ `isSafeScanTarget` cho Nmap).
5. **Cập Nhật Tài Liệu Đồng Thời**:
   - Khi thêm mới route API hoặc tab UI, bắt buộc bổ sung tài liệu Markdown tương ứng trong `docs/help/` hoặc cập nhật `docs/help/coverage-ignore.txt` và chạy `make docs` để vượt qua kiểm tra `make docs-check`.

---

### 7.2 Quy Trình 5 Bước Cho AI Agent Khi Nhận Task Mới (AI Agent Quickstart)

```
┌────────────────────────────────────────────────────────────────────────────┐
│ Bước 1: Khởi Tạo Môi Trường & Toolchain                                    │
│   export PATH="/home/ksp/go-sdk/bin:$PATH"                                 │
│   go version   # Xác nhận Go 1.25+                                         │
├────────────────────────────────────────────────────────────────────────────┤
│ Bước 2: Chạy Baseline Kiểm Tra Hiện Trạng                                  │
│   go test ./...         # Toàn bộ 39 unit tests phải pass (<0.5s)          │
│   npm run test:ui       # 102 Playwright UI tests phải pass                │
│   make docs-check       # Kiểm tra tính toàn vẹn của tài liệu trợ giúp     │
├────────────────────────────────────────────────────────────────────────────┤
│ Bước 3: Triển Khai Thay Đổi (TDD & Minimal Edit)                          │
│   - Backend: Sửa đổi internal/<pkg>/ theo đúng interface abstraction.       │
│   - Tuân thủ quy ước: error wrapping (%w), sentinel errors, zero cgo.       │
│   - Frontend: Sửa web/static/ và cập nhật tương ứng tests/ui/fixtures.js.   │
├────────────────────────────────────────────────────────────────────────────┤
│ Bước 4: Viết Test Bổ Sung                                                  │
│   - Unit test: Tạo file *_test.go cạnh code sửa đổi.                       │
│   - Network/Protocol: Dùng MockDVRIP / MockISAPI loopback server.          │
│   - UI: Bổ sung test spec trong tests/ui/*.spec.js.                        │
├────────────────────────────────────────────────────────────────────────────┤
│ Bước 5: Cổng Kiểm Soát Chất Lượng Trước Khi Báo Cáo Hoàn Thành             │
│   make fmt && make vet                                                     │
│   go test -cover ./...                                                     │
│   npm run test:ui                                                          │
│   make build-all        # Đảm bảo compile tĩnh thành công amd64/armv7/arm64│
└────────────────────────────────────────────────────────────────────────────┘
```

---

### 7.3 Chuẩn Tương Thích 1:1 `Go-Shinobi-KSP` (`iNut NVR :8080`) Với RedBida `:2023`, `kspcam` `:2028` & Quy Trình Onboarding

1. **Hợp đồng JSON 1:1 cho API Videos (`GET /:apiKey/videos/:ke/:mid`) trên `:2023`**:
   - Mọi phần tử video trả về bắt buộc phải có `actionUrl` (`/<apiKey>/videos/<ke>/<mid>/<filename>`), `href`, và `links` (`deleteVideo`, `changeToUnread`, `changeToRead`) để hàm `prepare to list` trên Node-RED `:2023` (`video.inut = video.actionUrl.replace("/" + msg.shinobi_token, "")`) hoạt động 100%.
2. **Chuẩn hóa Múi Giờ Box (`GMT+7`) & Xử lý hậu tố `Z` của `modernc.org/sqlite`**:
   - Driver `modernc.org/sqlite` khi đọc cột `DATETIME` ra `string` sẽ tự gắn hậu tố `"Z"`. Hàm `parseSQLTime` bắt buộc `strings.TrimSuffix(raw, "Z")` trước khi `time.ParseInLocation(..., time.Local)` và `parseQueryTime` bắt buộc hỗ trợ `time.RFC3339Nano` + `.In(time.Local)` để danh sách clip và thanh timeline `:2023` khớp đúng giờ của Box.
3. **Bảo vệ Mount `/media/usb1` (`IsVideosDirMounted`) & Chốt Clip Đang Ghi (`CheckVAR` Flush)**:
   - Trước khi chạy `ffmpeg` ở chế độ `record`, bắt buộc kiểm tra `/media/usb1` đã được mount thật trên `/proc/mounts` (hoặc khác `st_dev` với `/`). Nếu chưa mount, tự động chạy `ffmpeg` ở chế độ **Chỉ Xem (`Watch-Only` HLS)** kèm báo động đỏ để bảo vệ bộ nhớ eMMC gốc, và tự động chuyển lại `Recording` khi `/media/usb1` được mount.
   - Trước khi Stop / Restart / Onboarding, bắt buộc gọi `date -s "$(date '+%Y-%m-%d %H:%M:%S')"` và dừng `ffmpeg` bằng `SIGINT` để chốt hoàn chỉnh file `.mp4` đang ghi với `moov` atom ở đầu file (`-tag:v hvc1 -segment_format_options moov_size=262144:movflags=+faststart`).
4. **Tương thích Import/Export JSON (`[...]`) & Onboarding Không Mất Clip (`make go-shinobi <target>`)**:
   - Xuất cấu hình Monitor ra mảng JSON trần `[...]` để import ngược vào Shinobi Node.js cũ hoặc `kspcam` OK 100%.
   - Khi triển khai node mới qua `make go-shinobi <target>` trên `172.16.5.180`, giữ nguyên 100% API keys (`shinobi_token`, `shinobi_monitor_token`), Monitors, Videos và cập nhật vào `GO_SHINOBI_DEPLOYED.md`. Chi tiết xem tại `.agents/skills/go-shinobi-compatibility/SKILL.md`.

---

### 7.4 Quy Trình "Nâng Cấp Full Go (`full go`)" Cho 1 Node ID & Checklist Chủ Động Kiểm Thử Từng Tính Năng

Khi người dùng yêu cầu **"nâng cấp full go cho `<node_id>`"** (ví dụ: `nâng cấp 5.67 lên full go` hoặc `full go 6.10`), AI Agent tự động hiểu và thực thi đầy đủ quy trình chuẩn sau:

1. **Quy Ước Ánh Xạ Mã Node (`<subnet>.<host>` $\to$ Ansible Host & IP)**:
   - `4.X` $\to$ `inut_204_X` (`77.88.204.X`)
   - `5.X` $\to$ `inut_205_X` (`77.88.205.X`) (ví dụ: `5.67` $\to$ `inut_205_67` / `77.88.205.67`; `5.98` $\to$ `inut_205_98` / `77.88.205.98`)
   - `6.X` $\to$ `inut_206_X` (`77.88.206.X`) (ví dụ: `6.10` $\to$ `inut_206_10` / `77.88.206.10`; `6.14` $\to$ `inut_206_14` / `77.88.206.14`)
   - `7.X` $\to$ `inut_207_X` (`77.88.207.X`)
2. **Các Bước Thực Thi Bắt Buộc Khi Nâng Cấp Full Go**:
   - **Bước 1 (Golden Hardening & Bảo toàn 100% Branding/Video)**:
     - Kiểm tra kiến trúc (`uname -m`: `aarch64` dùng bản `arm64`, `armv7l` dùng bản `armv7`), RAM, dung lượng `/media/usb1`.
     - Cấu hình `/etc/media-automount.d/{f2fs,ext4,auto}` (với `ext4` dùng `errors=continue,noatime,users`; với `f2fs` và `auto`, chỉ dùng `errors=continue,noatime,users` trên kernel `>= 6.3`, còn trên mọi kernel `< 6.3` như `4.4.x`, `5.15.x`, `6.1.63`, `6.1.115`, `6.1.155-ophub` **bắt buộc dùng `noatime,users` kèm `Type=oneshot` override** cho `media-automount@.service` vì F2FS chưa nhận cờ `errors=continue`), chuẩn hóa `AUTOMOUNT_DIR="${mediadir}/usb${device_num:-1}"`, dọn sạch thẻ nhớ ngoài khỏi `/etc/fstab`, remount nóng `/media/usb1` (tuyệt đối không format thẻ nhớ).
     - Tắt, `disable`, `mask` và xóa `netwatch.service` / `/usr/local/bin/netwatch_loop.sh`; đặt `kernel.sysrq = 0`.
     - Bảo toàn nguyên vẹn 100% các khóa branding trong `/root/ota-mqtt/change_ok/` (`ui_title`, `ui_bg`, `logo_header`, `logo_livestream`, `logo_header_text`, `custom_hashtags`, `shinobi_camera_id`, `shinobi_token`, `shinobi_monitor_token`).
     - **Dọn sạch 100% Script & Daemon Legacy (BẮT BUỘC — Chống tự restart ngầm mỗi 60s)**:
       - Kiểm tra và thay thế ngay `/usr/local/bin/shinobi-camera-watchdog.sh` sang bản thuần C `pgrep -f "/opt/go-shinobi-ksp/go-shinobi-ksp"` (tuyệt đối không để sót script cũ `SMART_PING_GUARD_V2` tìm `camera.js`, vốn sẽ gọi `pm2 restart camera` mỗi 60s làm đứt luồng HLS và hỏng `moov` của MP4!).
       - Xóa bỏ các cronjob cũ `/etc/cron.d/shinobi-disk-cleaner`, `/etc/cron.d/shinobi-storage-guard`, `/usr/local/bin/shinobi-disk-cleaner.sh`, `/usr/local/bin/shinobi-storage-guard.sh`.
       - Sau khi `--migrate-legacy` xong, bắt buộc `systemctl stop mariadb mysql && systemctl disable mariadb mysql`.
   - **Bước 2 (Triển khai Bộ 3 Dịch vụ Go — Ưu tiên SCP/SSH trực tiếp qua `~/.ssh/id_rsa_macbook`, không nhảy lồng qua `172.16.5.180`)**:
     - Kết nối trực tiếp `ssh -i ~/.ssh/id_rsa_macbook root@77.88.<subnet>.<host>` (hoặc `scp` trực tiếp binary từ `dist/` lên Box) để kiểm tra và cập nhật; chỉ dùng `make go-shinobi` / `make redbida-go` trên `172.16.5.180` khi chạy playbook hàng loạt.
     - **`go-shinobi-ksp` (`:8080`, PM2 `camera`)**: Chốt clip đang ghi, backup MySQL `ccio`, migrate 100% `Users`/`API`/`Monitors`/`Videos` sang SQLite `/opt/go-shinobi-ksp/shinobi.sqlite`, tắt/disable MariaDB, và ép cờ `-tag:v hvc1 -segment_format_options moov_size=524288 -segment_time 300`.
     - **`redbida-go` (`:2023`, PM2 `inut`)**: Chuyển PM2 `inut` từ Node-RED sang `redbida-go`.
     - **`kspcam` (`:2028`) & `inut-bida-agent` (BẮT BUỘC trên mọi box)**: Cập nhật binary mới nhất theo kiến trúc (`arm64` / `armv7`), đảm bảo `systemctl is-active kspcam inut-bida-agent` đều `active`. `inut-bida-agent` được cài tự động bởi `make go-shinobi`, `make redbida-go` và `make ksp-bida` (task dùng chung `roles/app_ksp_bida/tasks/bida_agent.yml`); cài riêng hoặc cập nhật bằng `make bida-agent <host[,host2]>`. Binary đẩy lên Ansible bằng `make sync-ansible` (`files/inut-bida-agent-linux-{arm64,armv7,amd64}`). Mỗi heartbeat, agent gửi kèm LAN IP và các khóa RedBida trong `/root/ota-mqtt/change_ok` (`ui_title`, `shinobi_camera_id`, `camera_count`, logo, `frpc_config` đã che token; không bao giờ gửi `shinobi_token`/mật khẩu). Hub `inut-bida-hub` tự nhận box khi box gửi đúng key fleet và có `ui_title` (CLB đặt theo `ui_title`), và luôn ghi đè dữ liệu RedBida trên hub bằng dữ liệu thật của box. Box gửi sai key vẫn vào hàng chờ duyệt (`/fleet/api/enrollments`).
   - **Bước 3 (Ghi nhận vào Sổ cái Triển khai)**:
     - Cập nhật thông tin node vào cả `GO_SHINOBI_DEPLOYED.md` và `REDBIDA_GO_DEPLOYED.md` (lưu ý: tuyệt đối viết `<REDACTED_TOKEN>` thay vì paste chuỗi token thật vào file markdown để không kích hoạt cảnh báo GitGuardian).
3. **Checklist Chủ Động Kiểm Thử Từng Tính Năng Sau Khi Lên Full Go**:
   - **Check 1 — Sức khỏe tiến trình & Ghi hình 5 phút/clip (`:8080`, `:2023`, `:2028`)**:
     - `pm2 list`: `camera` (`go-shinobi-ksp`), `inut` (`redbida-go`), `ota-mqtt` đều `online` với `↺ = 0`.
     - `curl -s http://127.0.0.1:8080/healthz`, `curl -s http://127.0.0.1:2023/healthz`, `curl -s http://127.0.0.1:2028/healthz` đều trả về `ok`.
     - `ps -ef | grep ffmpeg`: chạy `/usr/bin/ffmpeg` với `-tag:v hvc1 -segment_format_options moov_size=262144:movflags=+faststart` và `-segment_time 300`.
     - Theo dõi sau `>= 90 giây`: xác nhận `camera` (`go-shinobi-ksp`) vẫn giữ `↺ = 0` (`restarts = 0`, không có timer/cron legacy nào kill ngầm) và luồng HLS `fMP4` (`init.mp4` + `sN.m4s`, `hls_list_size >= 5`) tăng `MEDIA-SEQUENCE` liên tục.
   - **Check 2 — Cấu trúc MQTT `/data/alarms` trên `vnmap.inut.vn/device/86`**:
     - Trong payload `/data/alarms`, trường `usb` bắt buộc là mảng JSON `[]` (không được là `{}`), `p2p` chứa trạng thái các proxy FRPC, và `info` có đầy đủ tiền tố `"Camera uptime: ..."`, `"P2P uptime: ..."`, `"API req: ..."`, `"View: ..."`, tốc độ mạng `"eth0/end0  (U↑): ... Mbps  (D↓): ... Mbps"` và danh sách thiết bị kết nối.
     - Mở `https://vnmap.inut.vn/device/86`, tìm theo mã node (ví dụ `5.98`, `5.67`, `6.14`, `6.10`) $\to$ xác nhận `0 pageerror` và hiển thị đầy đủ nút `[P2P]`, `[SỐ USB: 0]` cùng các dòng thông số.
   - **Check 3 — Giao diện Trang Chủ `:2023` & Menu `?show_toolbar_open=1`**:
     - Mở `/#!/0`: thanh `#mainToolbar` ẩn mặc định (`display: none`), chỉ hiển thị khi URL có `?show_toolbar_open=1` (menu góc trái chỉ hiển thị các bàn camera, không hiển thị mục `20..23`).
   - **Check 4 — Chế độ Tua Chậm (`0.05x..8x`) & Zoom/Pan iOS Safari (`#overlay`)**:
     - Mở `#overlay`: bảng điều khiển nhỏ gọn, nền trong suốt `rgba(15, 23, 42, 0.38)`, chọn `0.05x..8x` không văng `DOMException`, tua `-1s/-3s/-5s/+1s/+3s/+5s/+10s` phản hồi tức thì nhờ HTTP `206 Partial Content`, pinch 2 ngón và nhấc 1 ngón trên `#zoomStage` không bị nhảy khung hình.
   - **Check 5 — Trang Cắt Clip & QR Pro Player Highlight (`?from_app=1`)**:
     - Các nút `5 phút trước`..`4 giờ trước` lùi cộng dồn liên tiếp mỗi lần bấm; nút `Mới nhất` nhảy về đoạn 3 phút mới nhất; khi có `?from_app=1`, cắt xong hiển thị thẻ `PRO PLAYER HIGHLIGHT` kèm ảnh cầu thủ `/pro-player-qr.png`, thời lượng clip và mã QR tải về.
   - **Check 6 — Khóa Bảo Vệ Ansible (`make bida-update` & `make shinobi-update`)**:
     - Chạy `make bida-update <node>` hoặc `make shinobi-update <node>` trên `172.16.5.180` phải tự động nhận diện node đã lên Go và bỏ qua (`changed=0`).
   - **Check 7 — Tương Thích App Bảng Điểm `Camera Live` (`com.loc4atnt.cameralive` HotCodePush) & Kiểm Tra `valid_license`**:
     - **Quy trình tải & debug gói HotCodePush mới nhất của `com.loc4atnt.cameralive`**:
       1. Đọc `SERVER_URL` (`https://codepush-iotanhdiep.mysystemservice.com/`) và `ANDROID_DEPLOY_KEY` / `IOS_DEPLOY_KEY` từ `assets/capacitor.config.json` bên trong `/home/ksp/inut-apphub/server/apks/com.loc4atnt.cameralive-86.apk`:
          ```bash
          python3 -c '
          import zipfile, json, urllib.request
          with zipfile.ZipFile("/home/ksp/inut-apphub/server/apks/com.loc4atnt.cameralive-86.apk") as z:
              cfg = json.loads(z.read("assets/capacitor.config.json"))["plugins"]["CodePush"]
          url = f"{cfg[\"SERVER_URL\"].rstrip(\"/\")}/v0.1/public/codepush/update_check?deployment_key={cfg[\"ANDROID_DEPLOY_KEY\"]}&app_version=1.2.26"
          info = json.loads(urllib.request.urlopen(url, timeout=10).read())["update_info"]
          print("Latest CodePush label:", info["label"], "download_url:", info["download_url"])
          '
          ```
       2. **Lưu trữ bundle bền vững trên đĩa (`/home/ksp/.cache/cameralive/`)**: Tuyệt đối **KHÔNG dùng `/tmp/`** vì `/tmp` nằm trên tmpfs/bị xóa sạch khi máy chủ reboot! Tải và giải nén bundle CodePush trực tiếp vào `/home/ksp/.cache/cameralive/public/assets/index-*.js`.
       3. **Công cụ tự động hóa 1-lệnh (`tools/cameralive/check_compat.js`)**:
          ```bash
          # Kiểm tra tương thích URL bàn, license, HLS fMP4 Go-Shinobi & sinh lệnh FFmpeg RTMP:
          node tools/cameralive/check_compat.js 77.88.204.36 0
          # Thử nghiệm đẩy trực tiếp luồng RTMP socket 4 giây vào loopback receiver:
          node tools/cameralive/check_compat.js 77.88.204.36 0 --test-rtmp
          ```
     - **Quy trình luồng dữ liệu Livestream & Custom RTMP của Camera Live**:
       - **Nhập bàn (`/landing`):** Người dùng nhập `http://<ip>:2023/#!/0` (hoặc `<ip>:2023/#!/0`). Hàm `TC()` bóc tách `ip`, `port=2023`, `table=0`, gọi `GET /api/v1/0?not_device_info=true`.
       - **Lấy luồng HLS:** Hàm `kg()` dựng URL luồng `http://<ip>:2023/hls/<ke>/<mid>/s.m3u8?app=live`. `redbida-go` `:2023` trả về `303 See Other` sang `http://<ip>:8080/<token>/hls/<ke>/<mid>/s.m3u8`. `go-shinobi-ksp` `:8080` cấp phát ngay m3u8 fMP4 (`#EXT-X-VERSION:7`, target duration `2s`, `init.mp4` + `sN.m4s`).
       - **Khởi chạy Custom RTMP (`mWe` -> `cordova-plugin-ffmpeg` / `ffmpeg-kit`):** Khi người dùng bấm *"Bắt đầu phát trực tiếp"*, FFmpeg trên thiết bị di động/tablet tự động đọc HLS Go-Shinobi, chèn âm thanh câm `anullsrc=channel_layout=mono:sample_rate=44100` (nếu camera không có mic), scale & overlay logo + bảng điểm tỉ số, transcode `libx264` ultrafast zerolatency CBR 4000k + AAC 96k và đẩy thẳng lên RTMP đích (`rtmp://...`). Box iNut chỉ gánh **0% CPU Encode** vì việc transcode hoàn toàn do điện thoại/tablet thực hiện.
     - **Quy tắc sống còn cho `/api/v1/:id` và `valid_license` (Bảng điểm `rk3566_r`, `D01`, `HSD-215`)**:
       - Ứng dụng `com.loc4atnt.cameralive` chạy trong Capacitor WebView với **`Origin: http://localhost`** và gọi cross-origin `fetch("http://<ip>:2023/api/v1/<id>?id=<device_id>&model=<model>&manufacturer=...")`.
       - Server `:2023` (`redbida-go`) **BẮT BUỘC phải trả về `Access-Control-Allow-Origin: *`** trên mọi phản hồi HTTP (bao gồm `OPTIONS`). Nếu thiếu `Access-Control-Allow-Origin: *`, WebView chặn `fetch()` do lỗi CORS khiến hàm `TC()` trả về `null` $\to$ `source.type` rơi về `"url"` thay vì `"dict"` $\to$ app hiểu nhầm là không có license và văng thông báo `landing.invalidLicense`!
       - Trong hàm `E3(deviceInfo, valid_license)` của `Cameralive`: chuỗi `valid_license` được tách theo `\n` (`split('\n').map(s => s.trim()).filter(Boolean)`). **Nếu `valid_license` rỗng (`""`), `lines.length === 0` trả về `true` — nghĩa là màn hình nào cũng dùng được bảng điểm**. Nếu `valid_license` khác rỗng, dòng cấu hình phải khớp `id` và `model` của màn hình (`resolveScoreboardValidLicense` trong `redbida-go` tự động chuẩn hóa cả hai trường hợp).

---

## 13. Bida Hub (`:2090`) — Zero-Shell Gemini Compact MCP, Named Keys & AR Admin SSO

- **MCP Server (`v1.1.0`, chi tiết xem [docs/BIDAHUB-MCP.md](docs/BIDAHUB-MCP.md))**:
  - `inut-bida-hub` tích hợp Streamable HTTP (`2025-06-18`/`2025-03-26`/`2024-11-05`) tại `/mcp/<MCP_TOKEN>` & `/mcp-compact/<MCP_TOKEN>`, Legacy SSE tại `/sse/<MCP_TOKEN>` + `/messages/<MCP_TOKEN>`, `202 Accepted` body rỗng cho `notifications/*`, và guard `/.well-known/*` trả `404 application/json` (tránh redirect `/login` làm hỏng Gemini Connectors).
  - **Zero-Shell & Tách miền SHA-256 (`mcp_keys`)**: Bảng SQLite `mcp_keys` (migration `202612150001`) lưu SHA-256 hash + `token_hint`; token `bmcp_*` **không thể** gọi `/fleet/api/*` hay `/fleet/proxy/*`, và `INUT_BIDA_API_KEY` bị từ chối trên `/mcp*`. `0%` `os/exec`, `0%` format đĩa, `0-PII`, lọc sạch mọi `DLHMACKey`/`ShinobiAPIKey`/`FRPCConfig` secret.
  - **Gemini Compact (2 Tools) vs Full (`?mode=full`, 12 Tools)**: Compact mặc định lộ `bidahub_snapshot` + `bidahub_operate` (ẩn với `read_only`); quản lý khóa trên UI qua nút **`MCP AI`** (`#btnMcpKeys` → `#mcpKeysModal`) hoặc `/fleet/api/mcp/keys*`.
- **1-Click AR Admin SSO (`internal/bidahub/ar_sso.go`)**: `GET /fleet/api/ar-admin/sso?tab=proshop|fleet` ký vé `sso1.` HMAC-SHA256 sống `60s` bằng `/opt/inut-ar-billiard/admin.token` để đăng nhập thẳng sang `https://ar.a.inut.io.vn/admin/sso`.
