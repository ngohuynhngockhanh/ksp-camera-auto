# iNut Bida Hub (`:2090`) — Zero-Shell Gemini Compact MCP & Named Keys

> **Cập nhật:** 2026-12-15 (`v1.1.0`, commit `6f86e12`) · **Dịch vụ:** `inut-bida-hub.service` (`77.88.208.17:2090`, public `https://inut-bida.p2p.inut.io.vn`).

Tài liệu này đặc tả **Embedded Zero-Shell MCP Server**, hệ thống cấp khóa định danh **SHA-256 (`mcp_keys`)**, cơ chế **1-Click AR Admin SSO** và chuẩn vận hành Bida Hub trên `ksp-camera-auto/internal/bidahub`.

---

## 1. Kiến trúc Protocol & Transport (`internal/bidahub/mcp_server.go`)

Kiến trúc MCP của `inut-bida-hub` áp dụng chuẩn từ `inut-mcp-task` để tương thích trực tiếp với **Google Gemini Web (`gemini.google.com` Connectors & Gemini Tasks)**, **Claude Custom Connectors**, **Cursor** và **Antigravity**:

| Cơ chế | Đặc tả triển khai | Ghi chú |
|---|---|---|
| **Streamable HTTP** | `POST/GET/DELETE /mcp/<MCP_TOKEN>`, `/mcp-compact/<MCP_TOKEN>`, hoặc `/mcp` + header `Authorization: Bearer <MCP_TOKEN>` / `X-MCP-Key` / `?token=` | Hỗ trợ phiên bản `"2025-06-18"`, `"2025-03-26"` (mặc định), `"2024-11-05"`, JSON-RPC đơn & batch `[...]`. |
| **Legacy HTTP+SSE** | `GET /sse/<MCP_TOKEN>` $\to$ `POST /messages/<MCP_TOKEN>?sessionId=<sid>` | Hỗ trợ `X-Forwarded-Prefix` (`sanitizeForwardedPrefix`), `X-Accel-Buffering: no`, keepalive 20s. |
| **OAuth Discovery Guard** | `/.well-known/oauth-protected-resource`, `/.well-known/oauth-authorization-server`, `/.well-known/openid-configuration` (và subpath) | Trả `404` `application/json; charset=utf-8` + `Cache-Control: no-store` (`{"error":"not_found"}`), **trước** `authenticateRequest` để không bị redirect `303 /login`. |
| **Notifications** | `notifications/*` hoặc RPC thiếu/`null` `id` | Trả `HTTP 202 Accepted` với body rỗng `0` byte. |
| **Mcp-Session-Id** | Sinh trên `initialize`, lặp lại trên `POST`/`GET`, xóa trên `DELETE` (`204 No Content`) | `GET /mcp*` yêu cầu `Accept: text/event-stream` (`405` nếu thiếu). |
| **ToolAnnotations** | `ReadOnlyHint`, `DestructiveHint`, `IdempotentHint`, `OpenWorldHint` là **`bool` KHÔNG có `omitempty`** | Luôn serialize tường minh `"destructiveHint": false` để Gemini không hiểu nhầm thành tác vụ phá hủy. |
| **Structured Content** | Mọi tool trả `map[string]any` đều kèm cả `content` text JSON lẫn `structuredContent` | Giúp AI client parse trực tiếp có cấu trúc. |

---

## 2. Bảo mật Zero-Shell & Cách ly Đặc quyền (`internal/bidahub/mcp_keys.go`)

1. **Zero-Shell & Zero-Format (100% Pure Go In-Process)**:
   - Không có `os/exec` hay bất kỳ lệnh shell hệ thống nào trong `internal/bidahub`.
   - Mọi tham số đều đi qua `ValidateNoDiskFormat` (chặn tuyệt đối `mkfs*`, `fdisk`, `sfdisk`, `cfdisk`, `parted`, `wipefs`, `dd if=`, `format`).
   - Không truy cập được Node-RED (`:1880`), `/fleet/proxy/*`, `/fleet/api/remote-config`, hay `/fleet/api/ar-admin/sso`.
2. **Tách miền khóa (`mcp_keys` SQLite migration `202612150001`)**:
   - Bảng `mcp_keys` lưu `id` (`mcpk_<16hex>`), `name` (1..120 ký tự), `token_hash` (SHA-256 hex, đánh dấu `json:"-"` nên không bao giờ serialize ra API), `token_hint` (`bmcp_xxxx...yyyy`), `scope` (`operator` | `read_only`), `default_mode` (`compact` | `full`), `enabled`, `calls_count`, `last_used_at`, `last_used_ip`.
   - Format token: `bmcp_` + `48` hex ngẫu nhiên (`crypto/rand`, 24 byte). Khi kiểm tra dùng `subtle.ConstantTimeCompare` và phải `enabled == true`.
   - **`loadStateFromSQLite`** quét trực tiếp cột `token_hash` vào struct `MCPKey.TokenHash` (vì `payload_json` không chứa `TokenHash` do `json:"-"`).
   - **Tách biệt nghiêm ngặt**: Token `bmcp_*` bị từ chối (`401`/`303`) trên `/`, `/fleet/api/*`, `/fleet/proxy/*`, `/fleet/api/mcp/keys`; ngược lại `INUT_BIDA_API_KEY` (`X-Hub-Key`) và session cookie Web bị từ chối `401` trên `/mcp*`, `/sse/*`, `/messages/*`.
3. **Lọc sạch 100% Bí mật & PII (`internal/bidahub/mcp_tools.go`)**:
   - `sanitizeClubForMCP`: bỏ `dl_hmac_key`.
   - `sanitizeBoxForMCP`: bỏ `ShinobiAPIKey`, che mọi dòng secret (`token`, `meta_token`, `auth.token`, `password`, `pass`, `user_pass`, `privilege_token`, `secret_key`, `sk`) trong `FRPCConfig` và `RedBidaKeys`, đồng thời chuẩn hóa `RescuePeers` (`rescue_box_json`) không chứa query/secret.
   - `sanitizeHandoverForMCP`: ẩn chuỗi SVG QR nặng trừ khi truyền `include_qr_svg: true`, không bao giờ lộ `dl_hmac_key`; kèm trường `nvr_links` (link `:2023/#!/0` Live/Cắt Cam + `:2023/?nvr` Đầu Ghi IP ảo LAN, `public_live_url`/`public_nvr_url` cổng 80/443, `auto_takeover_vip` và mảng từng camera `cameras[]` gồm `index`, `cam_id`, `name`, `tab_id` theo chuẩn `1..20 -> "0".."19"`, `21..27 -> "24".."30"`, rescue cục bộ `1..cnt -> "0".."cnt-1"`, `lan_cut_url`, `lan_tablet_url`, `lan_nvr_cam_url`, `public_cut_url` sạch bí mật, không bao giờ gắn `?nvr=<pass>`/`key`/`token`). `box_detail` / `bidahub_box_inspect` cũng trả `nvr_links` (`primary` + `rescues`), và `RedBidaReport` (`bidahub_redbida_audit` / `/fleet/api/redbida`) bổ sung `nvr_link` & `rescue_nvr_links`. `update_redbida_config` tự động làm sạch `rescue_box_json` qua `SanitizeRescueBoxJSON` (kể cả `auto_takeover_vip`) và đồng bộ `Box.RescuePeers`.
   - Dữ liệu `ar_bxh` đọc từ `/api/v1/marketing/overview` và `/api/v1/admin/proshop-analytics` (100% `0-PII`, không đọc `/api/v1/admin/orders`).

---

## 3. Chế độ Tool: Gemini Compact (2 Tools) vs Full (12 Tools)

### 3.1 Gemini Compact Mode (mặc định, `/mcp/<MCP_TOKEN>` hoặc `/mcp-compact/<MCP_TOKEN>`)
- Với key quyền `read_only`, chỉ lộ **1 tool** (`bidahub_snapshot`). Với key `operator`, lộ **2 tools**:
  1. **`bidahub_snapshot`** (`readOnlyHint: true, destructiveHint: false, idempotentHint: true`): Gom nhiều phân hệ trong 1 lần gọi với tham số `sections` (`kpi`, `clubs`, `boxes`, `box_detail`, `cameras`, `audit`, `analytics`, `ai_events`, `ar_bxh`), hỗ trợ lọc `query`, `club_id`, `box_id` (nhận cả shorthand `204.38`, `77.88.204.38`, `inut_204_38`), `branding`/`sport` (`all`|`billiards`|`pickleball`), `status` (`all`|`online`|`offline`|`issues`), `range` (`24h`|`7d`|`30d`|`90d`), `limit` (mặc định `30`, tối đa `250`).
  2. **`bidahub_operate`** (`readOnlyHint: false, destructiveHint: false, idempotentHint: false`, ẩn và chặn đối với `read_only`): Tác vụ vận hành an toàn không shell gồm 7 `action`:
     - `poll_fleet` — thăm dò tình trạng box.
     - `standardize_cameras_h265` — chuẩn hóa thông số H.265 trong store Bida Hub.
     - `remediate_hardening` — cập nhật trạng thái chuẩn hóa 8 bước (chặn format đĩa).
     - `update_redbida_config` — mặc định `preserve_branding: true`, chặn chỉnh `frpc_config`/secret.
     - `sign_clip_token` — ký token clip tải nhanh.
     - `approve_enrollment` — duyệt box đang chờ enroll.
     - `probe_edge_box_readonly` — chỉ được phép **GET** danh sách allowlist cố định trên cổng `:2028` (`/healthz`, `/api/cameras`, `/api/shinobi/status`, `/api/shinobi/monitors`, `/api/anti-a`, `/api/nvr/health`), tự lọc secret khỏi phản hồi.

### 3.2 Full Mode (`?mode=full`, 12 Tools — 11 tools với `read_only`)
`bidahub_snapshot`, `bidahub_fleet_overview`, `bidahub_box_inspect`, `bidahub_cameras_list`, `bidahub_hardening_audit`, `bidahub_redbida_audit`, `bidahub_usage_analytics`, `bidahub_ai_events`, `bidahub_ar_bxh_proshop`, `bidahub_handover_pack`, `bidahub_edge_readonly_probe`, `bidahub_operate`.

---

## 4. API & UI Quản trị MCP Keys + Khóa Đã Cấp

- **Admin REST API** (yêu cầu đăng nhập admin hoặc `X-Hub-Key` trên `/fleet/api/mcp/keys*` và `/api/mcp/keys*`):
  - `GET /fleet/api/mcp/keys` — metadata server, chính sách bảo mật `0-Shell`, danh sách key đã che (`token_hint`), thống kê `calls`/`errors`/`sessions` và `recent_activity` (tối đa 50 dòng).
  - `POST /fleet/api/mcp/keys` (`{"name", "scope", "default_mode"}`) — trả `201 Created` kèm `token` hiển thị **1 lần duy nhất** và các URL `mcp_url`, `mcp_compact_url`, `mcp_full_url`, `sse_url`.
  - `PATCH /fleet/api/mcp/keys/{id}` (hoặc `POST /fleet/api/mcp/keys/update`) — bật/tắt `enabled`, đổi `scope` (`operator` ↔ `read_only`), đổi `default_mode` (`compact` ↔ `full`), đổi tên.
  - `DELETE /fleet/api/mcp/keys/{id}` (hoặc `POST /fleet/api/mcp/keys/delete`) — thu hồi vĩnh viễn.
- **Admin UI (`internal/bidahub/static/{index.html,app.js,style.css}`)**: Nút **`MCP AI`** (`#btnMcpKeys`, `data-admin-only="1"`) trên thanh topbar + mục trong `Ctrl+K` Command Palette mở modal `#mcpKeysModal` (hỗ trợ cả Desktop `1440×900` & Mobile `390×844`, Dark & Light theme).

### Danh sách Named MCP Keys đang hoạt động trên `77.88.208.17` (chỉ ghi `token_hint`)
| Tên / Tài khoản | Key ID | Token Hint | Mode · Scope | Ngày cấp |
|---|---|---|---|---|
| `mysmarthome@gmail.com` | `mcpk_477df730db913ed2` | `bmcp_ac0c...a423` | `compact` · `operator` (0-Shell) | `2026-12-15` |
| `tennauco@gmail.com` | `mcpk_c80c423ad6f6e618` | `bmcp_03fd...77c5` | `compact` · `operator` (0-Shell) | `2026-12-15` |

---

## 5. 1-Click AR Admin SSO & Ghi chú Hạ tầng Liên quan

- **1-Click AR Admin SSO (`internal/bidahub/ar_sso.go`)**:
  - Tuyến `GET /fleet/api/ar-admin/sso?tab=proshop|fleet` (chỉ role `admin`/`superadmin` từ Bida Hub) đọc shared secret từ `INUT_AR_ADMIN_TOKEN_FILE` (mặc định `/opt/inut-ar-billiard/admin.token`) và ký vé `sso1.<payloadB64>.<sigB64>` HMAC-SHA256 sống `60s`, dùng 1 lần, chuyển hướng sang `https://ar.a.inut.io.vn/admin/sso?ticket=...` để vào thẳng `/admin/stats?tab=proshop` hoặc `fleet`.
- **Dahua NVR (`192.168.1.73`) trên `inut_204_38` (`77.88.204.38`)**:
  - Cập nhật `frpc_config` qua MQTT cục bộ `mqtt://127.0.0.1:12369` (`/private/i_sets`): mở Web UI `http://nvr-toptn1.video.io.vn/` (`192.168.1.73:80`) và DVRIP TCP `video.io.vn:43877` (`192.168.1.73:37777`, cho SmartPSS/DMSS); cổng TCP trực tiếp `43880` (`[nvr-toptn1-web-tcp]`) đã được **tắt** theo yêu cầu vận hành (`2026-12-15`).
- **Telemetry FFmpeg cho Box Hybrid & Full-NVR Zero-SD (`inut-bida-agent` → `/fleet/api/heartbeat`)**:
  - Agent đọc cục bộ `go-shinobi-ksp` (`:8080`, giữ token hoàn toàn trong RAM, không gửi ra ngoài) để báo cáo `shinobi_monitors_total`, `shinobi_monitors_recording` (các monitor ở chế độ `record`/`start`) và `ffmpeg_expected` (`1×` monitor đang ghi hình; `0` trên box Full-NVR Zero-SD thuần, `7` trên box Hybrid `inut_204_38` có `20` bàn = `13` NVR Zero-SD `idle` + `7` Box-SD `record`).
  - Bước 4 Hardening (`camera_watchdog`) và lọc cảnh báo `ffmpeg-warn` (UI & `bidahub_snapshot`) đối chiếu `ffmpeg_count` theo `ffmpeg_expected` thay vì `cameras_count * 2`, giữ nguyên `cameras_count` thực tế của quán mà không báo ảo.
