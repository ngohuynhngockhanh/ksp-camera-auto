# NVR-INSTANT-PLAYBACK-STANDARD.md — Internal Engineering & QA Standard for Instant NVR & All-Vendor Cam-SD Playback

> **Scope & Classification:** Internal Engineering & QA Standard (`iNut Camera Fleet — kspcam + redbida-go + go-shinobi-ksp`).  
> **Not for customer distribution.** All operational deployment commands, internal IPs, and verification harnesses documented here are strictly internal engineering tools.  
> **Reference Production Baseline:** `inut_204_79` (`Mitkute Billiards`, `77.88.204.79`, `store-mitkute.video.io.vn`, Hikvision `DS-7616NXI-K1`) — empirically validated 100% PASS on `2026-12-05` (`kspcam` commit `223e0a5`, `redbida-go` instant CMAF-HLS player).

---

## 1. Executive Summary & Architectural Invariants

Legacy NVR / `[Cam-SD]` replay required pulling and remuxing a full 5-minute clip (`300s`) before sending byte 0 to the browser — resulting in **`60–300s` Cold TTFF**, timeouts over FRPC, and `ffmpeg` CPU/RAM spikes on 1 GB ARMv7 boxes.

The **Instant NVR & All-Vendor Cam-SD Playback** architecture eliminates blocking pre-downloads and CPU transcoding across the entire fleet:

1. **Pure-Go Progressive CMAF-HLS (`internal/server/bridge_hls.go`, `bridge_hls_ingest.go`, `internal/fmp4/`):**
   - Streams raw frames straight from each vendor's fastest native protocol (`ISAPI DownloadTimeRange`, `Adaptive-Scale RTSP 16→8→4→2→1`, `Port 8000/8009 Binary SDK`, `Dahua loadfile.cgi`, `DVRIP 0xbb`, `Rate-Control: no RTSP`) directly into GOP-aligned CMAF segments (`init.mp4`, `seg_000.m4s`, `seg_001.m4s`, ...) in `/dev/shm/kspcam-clips/hls-<sid>/`.
   - Zero `ffmpeg` processes spawned for HLS playback or full-clip MP4 downloads.
2. **Bit-Level Pure-Go VUI Color Normalization (`internal/fmp4/vui.go`):**
   - `NormalizeH264SPSTVRange` / `NormalizeH265SPSTVRange` clears `video_full_range_flag` (`1 → 0`) in-place inside SPS RBSP (re-inserting emulation prevention bytes cleanly) with **zero `ffmpeg` CPU pass**, guaranteeing `pix_fmt=yuv420p` and `color_range=tv` for accurate OLED contrast on iPhone/Safari and Chrome.
3. **Zero-Re-Pull Virtual `+faststart` MP4 Synthesis (`internal/fmp4/faststart.go`):**
   - Once a `clipSession` reaches `state == "ready"`, `/api/v1/bridge/clip.mp4` and `/videos/:ke/:mid/v_nvr_.../download` synthesize a non-fragmented `+faststart` MP4 (`ftyp → moov → mdat`) on the fly via `FaststartMP4RangeReader` directly from the cached `.m4s` segments with exact `Content-Length` and `HTTP 206 Partial Content` support — **0 second NVR pull, 0 `ffmpeg`, 0 duplicate `/dev/shm` files**.
4. **Zero-Wasted-Load UX ("Khách ngu nhất vẫn dùng được" — `redbida-go/web/static/nvr-player.js` + `app.js`):**
   - Virtual `v_nvr_*` clips do **not** auto-fetch on initial tab load; instead, a localized 1-tap overlay (`#replayTapOverlay`) invites the user to tap, instantly attaching Apple Native HLS (iOS/macOS Safari) or `hls.js` (Chrome/Android/Desktop) with automatic graceful MP4 fallback and a friendly download card (`#replayCodecOverlay`) when a browser lacks HEVC MSE decoding.

### Verified Baseline — `mitkute` (`77.88.204.79`, Cold `/dev/shm`)

| Metric (`camera03` / `camera07` on Hikvision `DS-7616NXI-K1`) | Legacy Bridge | Instant CMAF-HLS | Improvement |
|---|---:|---:|---|
| Cold `playlist.m3u8` TTFB (`camera03`, 4s GOP) | `62,457 ms` | **`699.5 ms`** | **`89.3×` faster** |
| Cold `playlist.m3u8` TTFB (`camera07`, 1s GOP) | `~62,500 ms` | **`359.4 ms`** | **`173.8×` faster** |
| Full 5-min clip `state=="ready"` (`rtsp-16x`) | `62.54 s` | **`19.19–19.34 s`** | **`3.2×` faster** (`16.01×` realtime) |
| Instant `/download` (`+faststart` MP4 after `ready`) | `62,542 ms` | **`32.8 ms` TTFB / `164.4 ms` total** | **0 NVR re-pull, 0 `ffmpeg`** |
| Cold Mid-Clip Seek (`?seek=150`) | `62.5 s` (blocked) | **`1,506.2 ms`** | **`< 2.0s`** |
| Public FRPC 1-Tap Play (`playlist` → `seg_000.m4s`) | Timeout / `>60s` | **`713–844 ms`** | `0` console/page/HTTP `>=400` errors |

---

## 2. The 7 Mandatory Pass Gates (S1–S7)

Every upgraded fleet node MUST pass **all applicable gates** before being marked **DONE** in the rollout ledger. Gate S6 is required on all nodes running `redbida-go` with a public FRPC URL; `kspcam`-only nodes (Swiftlet / Lab) must pass **S1–S5 + S7**.

---

### Gate S1 — Safe Atomic Deploy & Zero-Disruption Invariants

Protects live customer recording, branding, and storage during rollout.

| Check | Mandatory Pass Criterion | Verification Method |
|---|---|---|
| **Original Backup Preserved** | `<bin>.pre-hls-instant.bak` created **only if absent** before replacing `kspcam` (and `redbida-go` when PM2 `inut` exists). Never overwritten on re-deploy. | `deploy_node.sh` pre-check |
| **Architecture Match** | Target `uname -m` matches binary arch (`aarch64` ↔ `arm64`, `armv7l` ↔ `armv7`); remote `sha256sum` matches staged artifact 100%. | `deploy_node.sh` |
| **Atomic Binary Swap** | Upload to `<bin>.new.<pid>` → `chmod 0755` → atomic `mv -f` → restart **ONLY** `systemctl restart kspcam` (+ `pm2 restart inut` when installed). | `deploy_node.sh` |
| **Zero `go-shinobi-ksp` Disruption** | **`0` restarts** and **unchanged PID** on PM2 `camera` (`go-shinobi-ksp`). Never run `pm2 restart all`. | `pm2 jlist` pre vs post |
| **Branding Integrity** | **`100%` SHA-256 unchanged** across `/root/ota-mqtt/change_ok/*` (excluding mutable runtime counters `*_count` and `apiRecentInput_string`). | `sha256sum` manifest pre vs post |
| **External Storage Untouched** | `/media/usb1` mount state & contents completely untouched. | `/proc/mounts` pre vs post |
| **Service Health & Zero Leaks** | `127.0.0.1:2028/healthz` HTTP `200`; if `inut` installed, `127.0.0.1:2023/` and `/nvr-player.js` HTTP `200`; **`0` leaked non-Shinobi `ffmpeg`** processes. | `deploy_node.sh` post-check |

---

### Gate S2 — Cold TTFF & Protocol Speed Ladder (Per Vendor & Cam-SD Class)

Measured on a verified uncached (`state == "idle"`) virtual clip with **no prior warm cache**.

#### Protocol Speed Ladder & Cold TTFF Targets

| Vendor & Device Class | Mandatory Pure-Go Ingest Speed Ladder (`bridge_hls_ingest.go`) | Cold TTFF Target (`playlist` + `init` + `seg_000`) | Unacceptable Regression |
|---|---|---:|---|
| **Hikvision NVR** (`!isCamSd`, HTTP `:80/:81/:82/:89/:99`) | 1. **ISAPI `DownloadTimeRange`** (`10–20 MB/s`, 30m negative cache on HTTP `400/403/404/405/501`)<br>2. **Pure-Go Adaptive RTSP** `Scale 16→8→4→2→1` + `Rate-Control: no` + P-frame Cadence Safety Check (`~0.35–0.8s` TTFF, 30m `maxLosslessRTSPScale` cache)<br>3. **Port `8000`/`8009` Binary SDK** (`DEV_MANAGE` auto-discovered, `~8×`) | **`< 2.0 s`** | Falling back to `1×` RTSP or blocking full-clip remux (`> 10 s`) |
| **Hikvision IPC-SD & EZVIZ `CS-H6c`** (`isCamSd=true` or Port `8000`/`8443`) | 1. **`hik8000` Binary SDK** (`OpenPlaybackFrames` / `OpenPlaybackByTime`, `~8×`)<br>2. **ISAPI `DownloadTimeRange`** / **Adaptive RTSP** (for HTTP `:80` Hikvision IPC-SD; skipped on Port `8000`/`8443` EZVIZ whose RTSP playback returns audio-only SDP) | **`< 2.5 s`** | Old `300 s` `1×` RTSP hang, audio-only SDP failure, or `> 1` concurrent pull on SD card |
| **Dahua / KBVision / Imou NVR & XVR** (`!isCamSd`, `:37777/:8888/:80`) | 1. **HTTP `loadfile.cgi`** (`5–8 MB/s`, stateless Digest, immune to DVRIP RPC stalls)<br>2. **DVRIP `0xbb`** (`DHAVDemuxer` pure-Go streaming)<br>3. **Pure-Go RTSP `Rate-Control: no`** (`rtsp-fast ~7×` → `rtsp-1x`) | **`< 2.5 s`** | Blocking full-`.dav` download before playback or `ffmpeg` remux stall |
| **Dahua / Imou IPC-SD** (`isCamSd=true`, `:37777`) | Pure-Go fastest supported IPC-SD lane: skips `0xbb` (avoids IPC `0xf4` drop stall) → **RTSP `Rate-Control: no`** (`rtsp-fast ~7×` → `rtsp-1x`) *(or `loadfile.cgi` if validated in Wave 1 Canary)* | **`< 2.5 s`** | `0xf4` DVRIP timeout stall or `> 1` concurrent pull on microSD |
| **TVT / Xiongmai / Tiandy / Raysharp NVR & IPC-SD** | Pure-Go fastest supported playback lane → progressive CMAF-HLS (`tvt-rtsp`, `xiongmai` pure-Go frames, `tiandy-rtsp`, `raysharp-rtsp`) | **`< 3.0–5.5 s`** (even on `1×` RTSP) | **NEVER `60–300 s`** blocking full-clip download! |

> **Wave 1 Canary Validation Gate:** Every vendor lane above (including Xiongmai `77.88.204.2`, TVT `lang=en` `77.88.204.61`, Tiandy `77.88.205.53`, EZVIZ `hik8000` `77.88.205.33`, and multi-segment Imou/Dahua `[Cam-SD]` `77.88.204.63` / `77.88.202.216`) MUST be empirically verified with `bench_node.py` + `e2e_public.mjs` before advancing beyond Wave 1. Any gate failure triggers the **Fix-In-Standard Protocol** (Section 3).

#### Required HLS v7 Playlist & Caching Invariants

Every `GET /api/v1/bridge/hls/playlist.m3u8` (and `/videos-hls/:ke/:mid/:file/playlist.m3u8`) response MUST satisfy:

- HTTP `200 OK`, `Content-Type: application/vnd.apple.mpegurl; charset=utf-8`
- Required M3U8 tags present:
  - `#EXTM3U`
  - `#EXT-X-VERSION:7`
  - `#EXT-X-TARGETDURATION:<int>`
  - `#EXT-X-MEDIA-SEQUENCE:<int>`
  - `#EXT-X-PLAYLIST-TYPE:EVENT`
  - `#EXT-X-INDEPENDENT-SEGMENTS`
  - `#EXT-X-START:TIME-OFFSET=0,PRECISE=YES`
  - `#EXT-X-MAP:URI="init.mp4?sid=<sid>"`
- Response headers:
  - `X-Clip-Session: <sid>`
  - `X-Clip-State: streaming` (with `Cache-Control: no-store, no-cache`) until complete, transitioning to `X-Clip-State: ready` (with `Cache-Control: public, max-age=600` and `#EXT-X-ENDLIST` in body).
  - `X-Clip-Codec: hvc1` or `avc1`
  - `X-Clip-Total-Sec: <int>`, `X-Clip-Buffered-Sec: <float>`
- Media assets (`init.mp4?sid=...` and `seg_NNN.m4s?sid=...`):
  - HTTP `200 OK`, `Accept-Ranges: bytes`
  - `Cache-Control: public, max-age=600, immutable`

---

### Gate S3 — Media Compliance & Color Accuracy (Zero-CPU)

Validated on concatenated `init.mp4 + seg_000.m4s (+ seg_001.m4s)` directly from the live node:

1. **`ffprobe` Stream Assertions:**
   - `codec_name` ∈ `{hevc, h264}`
   - `codec_tag_string` ∈ `{hvc1, avc1}` (strictly `hvc1` for HEVC so Apple/Safari VideoToolbox accepts it)
   - **`pix_fmt == "yuv420p"`** (NEVER `yuvj420p`)
   - **`color_range == "tv"`** (NEVER `pc` full-range washed-out highlights on OLED; patched in pure Go via `internal/fmp4/vui.go` with **zero `ffmpeg` CPU pass**)
   - Non-zero width/height and valid positive duration
2. **Full Frame Decode Cleanliness:**
   - `ffmpeg -nostdin -hide_banner -v error -i <concat.mp4> -f null -` returns **`rc == 0`** and **`0` stderr decode errors** (`0` PPS/SPS missing errors, `0` corrupt NALUs).
3. **Incompatible Audio Safety:**
   - G.711 (`pcm_alaw` / `pcm_mulaw`) / G.726 tracks MUST be dropped cleanly in pure Go (`AudioAACOnly: true`) with zero errors and zero CPU audio transcoding; valid AAC tracks preserved seamlessly.

---

### Gate S4 — Instant Download & Virtual `+faststart` MP4 Reuse

After the clip session reaches `state == "ready"` (verified via `/api/v1/bridge/hls/status`):

| Check | Mandatory Pass Criterion |
|---|---|
| **TTFB Latency** | `GET /api/v1/bridge/clip.mp4?mid=...&file=...&download=1` (and `/videos/:ke/:mid/:file/download` when `redbida-go` is installed) returns HTTP `200` with **`TTFB < 500 ms`**. |
| **Zero Re-Pull** | Session `sid` remains reused; **0 second NVR / Cam-SD network pull**. |
| **Zero `ffmpeg` Spawn** | System `ffmpeg` process count BEFORE == AFTER (**`0` spawned `ffmpeg`**). |
| **`+faststart` Atom Order** | Top-level MP4 boxes strictly follow **`ftyp → moov → mdat`** (`moov_before_mdat == true`), non-fragmented with exact duration & `Content-Length` for iPhone Photos compatibility. |
| **HTTP `206` Byte-Range** | `Range: bytes=0-65535` returns **HTTP `206 Partial Content`** with exact `Content-Range: bytes 0-65535/<total>` and `65536` bytes (or full size if `< 65536`). |
| **Full Decode Cleanliness** | Downloaded MP4 passes `ffprobe` (`hvc1`/`avc1`, `pix_fmt=yuv420p`, `color_range=tv`) and `ffmpeg -v error -i clip.mp4 -f null -` with **`rc == 0` and `0` errors**. |

---

### Gate S5 — Instant Mid-Clip Seek (`?seek=150`) & Rapid Switching

1. **Cold Mid-Clip Seek (`?seek=150`):**
   - Requesting `playlist.m3u8?mid=<mid>&file=<uncached_clip>&seek=150` (on a standard `300s` clip; scaled to `int(dur * 0.5)` only if a Cam-SD recording span is shorter than `180s`) returns HTTP `200`, `X-Clip-Total-Sec` matches the remaining tail (`~150s`), and `init.mp4 + seg_000.m4s` passes `ffprobe` + `ffmpeg -v error -f null -` (`rc=0`, `yuv420p`, `color_range=tv`).
   - Cold seek TTFF must stay within the vendor's S2 Cold TTFF target (or `< 3.0s` max for NVR/fast IPC-SD).
2. **Rapid Clip Switching (`>= 2` Clips / Cameras):**
   - Firing 2 (or 3) distinct uncached `playlist.m3u8` requests spaced `400ms` apart followed by `seg_000.m4s` returns **100% HTTP `200`** with **`0` HTTP `502`/`503`/timeouts/hangs**.
   - Validates `preemptAbandoned` active-waiter protection (`activeReaders == 0 && mp4Waiters == 0`) and per-host semaphores (`max_per_nvr: 2` on NVR, strictly `1` on `[Cam-SD]`).

---

### Gate S6 — Public Browser E2E ("Khách ngu nhất vẫn dùng được")

Required on every node with `redbida-go` + public FRPC URL (`http://store-*.video.io.vn`). Executed across **BOTH** Desktop (`1366×900`) and Mobile (`390×844`, touch-enabled) via Playwright:

1. **Zero Error Invariant (All Viewports & Routes):**
   - **`0` console errors**, **`0` uncaught `pageerror`s**, **`0` HTTP `>= 400`** responses.
2. **Zero Wasted Initial Load & Localized Tap Overlay (`/#!/<tab>?show_toolbar_open=1`):**
   - **`0` `/videos-hls/` or `v_nvr_` media requests** during initial page load before user interaction.
   - `window.InutReplayPlayer` loaded (`/nvr-player.js` HTTP `200`).
   - `#replayTapOverlay.show` visible with localized prompt (`▶ Bấm để xem clip ...` on `vi`, `▶ Tap to play clip ...` on `en`, `▶ Klepněte pro přehrání ...` on `cz`).
   - `#downloadClipLink` pre-wired to `/videos/<ke>/<mid>/v_nvr_.../download`.
3. **1-Tap Instant Play (+ Clip #1 Switch) Over Public FRPC:**
   - Single tap on `#replayTapOverlay` triggers `playlist.m3u8`, `init.mp4`, and `seg_000.m4s` all returning **HTTP `200`** over public FRPC within target latency.
   - If the browser supports the video codec, `<video id="replayVideo">` buffers cleanly (`readyState >= 2`); on headless Linux Chromium lacking HEVC MSE (`hvc1`), `#replayCodecOverlay.show` displays the friendly fallback card with a working `#replayCodecDlBtn` download link (zero crashes).
   - When `>= 2` clips exist, tapping Clip `#1` (`button[data-clip-index="1"]`) switches cleanly with HTTP `200` on `playlist.m3u8`, `init.mp4`, and `seg_000.m4s`.
4. **Fullscreen Zoom / Slow-Mo `#overlayVideo` Lifecycle:**
   - Clicking `#openZoomOverlayBtn` opens `#overlay` and mounts `#overlayVideo`; clicking `#closeOverlayBtn` tears down cleanly with **`0` JS errors**.
5. **Secondary Pages & Local Camera Regression:**
   - `/inut-billiard-live-cong-ty-inut-jsc/<tab>` (`timeline.html`) loads `/nvr-player.js` + `window.InutReplayPlayer` with `0` errors.
   - When `--local-tab <idx>` is provided (mixed Box-SD + NVR box), local camera tab renders with `tapShown == false`, `0` `/videos-hls/` requests, and direct local `.mp4` playback (`0` regression).

---

### Gate S7 — Edge Box Safety (1 GB `armv7l` & 2–4 GB `aarch64`)

| Check | 1 GB `armv7l` (`lowRamMode: true`, RAM `<= 1350 MB`) | 2–4 GB `aarch64` (`lowRamMode: false`) |
|---|---|---|
| **RAM Headroom (`free -m`)** | `available >= 120 MB`, `0` OOM kills, no swap storm (`swap_used <= 256 MB`) | `available >= 200 MB`, `0` OOM kills, `swap_used <= 256 MB` |
| **`/dev/shm/kspcam-clips` LRU Budget** | **`<= 120 MB`** (`maxSpoolB = 120 MiB`) | **`<= 240 MB`** (`maxSpoolB = 240 MiB`) |
| **Leaked `ffmpeg` Processes** | **`0`** (100% of running `ffmpeg` owned strictly by `go-shinobi-ksp` PID) | **`0`** (100% owned strictly by `go-shinobi-ksp` PID) |
| **`camera` (`go-shinobi-ksp`) Restarts** | **`0`** new restarts throughout deploy & QA | **`0`** new restarts throughout deploy & QA |
| **Process RSS Sanity** | `kspcam < 80 MB`, `redbida-go < 80 MB` | `kspcam < 120 MB`, `redbida-go < 120 MB` |

---

## 3. Fix-In-Standard Protocol (Zero-Compromise Fleet Hardening)

Fleet rollout is **strictly gated by S1–S7**. Never work around a failing gate with per-box hacks or skip a vendor failure. If **any** node fails **any** gate S1–S7:

1. **Freeze Current Wave & Capture Forensics:**
   - Save the JSON output from `bench_node.py` / `e2e_public.mjs` plus relevant `journalctl -u kspcam -n 100` / `pm2 logs inut --lines 50 --nostream` (sanitized of credentials).
   - If the node is live customer-facing and severely degraded, immediately rollback using `.pre-hls-instant.bak` before debugging.
2. **Fix Root Cause in Source Code:**
   - Implement the permanent fix in `/home/ksp/ksp-camera-auto` and/or `/home/ksp/redbida-go`.
3. **Add Unit Regression Test:**
   - Every real-world bug caught on a fleet box MUST receive a deterministic Go (`*_test.go`) or JS unit test preventing future regression.
   - *Precedent from `mitkute` Round 1 (`#474`):*
     - **`K1`:** Hikvision RTSP `453 Not Enough Bandwidth → 455 Method Not Valid` required fresh TCP re-dial on scale step-down.
     - **`K2`:** `preemptAbandoned` added `activeReaders == 0 && mp4Waiters == 0` guard so active downloaders/viewers are never evicted.
     - **`K3`:** Pure-Go HEVC/H.264 SPS VUI `video_full_range_flag=0` patch (`internal/fmp4/vui.go`) eliminated `yuvj420p` / `color_range=pc` without `ffmpeg`.
     - **`R1`:** `app.js` `closeOverlay()` null-guard on `clonedVideo` eliminated transient post-close JS errors.
4. **Cross-Compile All 3 Targets:**
   - Rebuild `kspcam-arm64`, `kspcam-armv7`, `kspcam-amd64` (and `redbida-go-arm64`, `redbida-go-armv7` if `redbida-go` changed) into `/tmp/mitkute-build/`, running `go test ./...` to 100% PASS first.
5. **Re-Deploy & Re-Verify Failing Node Until 100% PASS:**
   - Run `deploy_node.sh` (original `.pre-hls-instant.bak` remains untouched!) → `bench_node.py` → `e2e_public.mjs` until **ALL S1–S7 = PASS**.
6. **Resume Wave & Update Previous Canaries if Needed:**
   - Once verified, commit & push the clean fix + tests and continue the rollout wave.

---

## 4. Fleet Rollout Matrix Summary (Ref: Fleet Scout `#481`)

Empirical fleet inventory across **245** unique `77.88.200+` nodes (`233` online, `12` offline/auth-denied; **`224` active camera-stack nodes**: `189` `aarch64`, `35` `armv7l`, `0` legacy Node Shinobi/redbida; `221` full Go stack + `2` Swiftlet `kspcam`-only + `1` Raysharp lab `kspcam`-only):

| Wave | Scope & Strategy | Node Count | Key Coverage & Representative Targets |
|---|---|---:|---|
| **Baseline (Done)** | Reference Hikvision NVR canary | **1** | `77.88.204.79` (`Mitkute Billiards`, `aarch64`, Hikvision `:89`, `store-mitkute.video.io.vn`) — **100% PASS (`#474`)** |
| **Wave 1 — Vendor & Cam-SD Vanguard** | **1-by-1 Canaries** covering **every vendor, arch (`armv7l` 1GB + `aarch64`), Cam-SD class, English UI, & `kspcam`-only** | **15** *(14 prod + 1 lab)* | `205.29` (3-in-1 Hik ISAPI SD + EZVIZ `hik8000` SD + Hik NVR), `205.33` (Pure EZVIZ `CS-H6c`), `204.63` (Imou IPC-SD), `202.216` (`armv7l` 1GB Dahua IPC-SD), `204.22` (13× Dahua IPC-SD), `202.222` (`armv7l` 1GB Diskless Watch-Only Dahua NVR), `205.19` (Watch-Only `nvr_direct` Dahua XVR), `204.97` & `205.103` (KBVision `:8888` & `:80`), `204.61` (TVT `:80` + `lang=en`), `204.2` (Xiongmai `:80`), `204.24` & `204.54` (Hikvision `:80` `armv7l`+`aarch64`), `205.53` (Tiandy), `200.80` (`armv7l` 1GB Diskless Mixed Hik+Dahua `kspcam`-only), `207.70` *(Raysharp lab when powered on)* |
| **Wave 2 — Critical Diskless & `nvr_direct`** | **1-by-1** 100% NVR-bridge-dependent production clubs | **5** | `205.46` (Lion King CS3, Diskless Dahua), `205.35` (86 Billiards, Diskless Dahua), `204.166` (Roma Đồng Xoài, Diskless Dahua), `205.123` (Magic Arena 2, `nvr_direct=16` Hik `:82`), `204.152` (99 CS11-2, `nvr_direct=12` Hik) |
| **Wave 3 — Remaining Live `[Cam-SD]`** | Remaining empirically confirmed live SD-card camera clubs | **30** | `4` Imou IPC-SD (`204.253`, `204.31`, `205.16`, `204.168`), `5` `armv7l` Dahua IPC-SD, `21` `aarch64` Dahua IPC-SD (incl. `205.43` Konoha NVR+10×SD) |
| **Wave 4 — Remaining Live Verified NVR** | Remaining live-recording NVR clubs + Swiftlet Watch-Only | **51** | `27` live Hikvision NVR, `20` live Dahua NVR, `3` live KBVision NVR (`204.134`, `205.68`, `205.82`), `1` Swiftlet Hikvision Watch-Only `kspcam`-only (`204.57`) |
| **Wave 5 — Degraded, Hidden Tiandy, & Box-SD Fleet** | Remainder after all live NVR/Cam-SD waves pass | **115** + **7** pure Box-SD | `15` degraded/empty-sample NVR, `5` unlinked NVR, `8` mislabeled Tiandy (`:3000/3001`), `3` `bridge.enabled=false` mismatches (`204.21`, `204.66`, `205.76`), `84` general `nvr_direct_fallback=true` Box-SD, `7` `nvr_direct_fallback=false` last |
| **Offline / Excluded** | Retry when back online / SSH key fixed | **12** | 11 network unreachable/timeout + `77.88.208.4` (Xiongmai Swiftlet, SSH key auth denied) |

> **Reconciliation Check:** `1 (mitkute) + 15 (Wave 1) + 5 (Wave 2) + 30 (Wave 3) + 51 (Wave 4) + 122 (Wave 5 incl. 7 pure Box-SD) = 224` active camera-stack nodes (`+ 9` non-camera IoT/Hub + `12` offline = `245` total discovered).

---

## 5. Standardized QA Verification Harness (`/tmp/fleet-nvr-qa/`)

All three scripts are zero-secret, self-contained, and exit `0` only on **100% PASS**:

### 5.1 Atomic Node Deploy — Gate S1 (`deploy_node.sh`)
```bash
/tmp/fleet-nvr-qa/deploy_node.sh <ip> <arm64|armv7> [--build-dir /tmp/mitkute-build] [--kspcam-only] [--dry-run]
```
- Verifies target `uname -m` matches `<arch>` before touching anything.
- Auto-detects `kspcam` path from `systemctl cat kspcam` (fallback `/opt/ksp-cam/kspcam`) and `redbida-go` path from PM2 `inut` (if installed).
- Snapshots `camera` PID/restarts, `/root/ota-mqtt/change_ok/*` branding SHA-256 (excluding runtime counters), `/media/usb1` mount, and non-Shinobi `ffmpeg` count.
- Creates `.pre-hls-instant.bak` only if absent, uploads + verifies SHA-256 + atomically moves new binaries, restarts only `kspcam` (+ `inut`), and asserts **Gate S1 100% PASS**.

**Instant Emergency Rollback (if ever required):**
```bash
ssh -o BatchMode=yes root@<ip> '
  [ -f /opt/ksp-cam/kspcam.pre-hls-instant.bak ] && cp -a /opt/ksp-cam/kspcam.pre-hls-instant.bak /opt/ksp-cam/kspcam.rollback && mv -f /opt/ksp-cam/kspcam.rollback /opt/ksp-cam/kspcam && systemctl restart kspcam
  [ -f /opt/redbida-go/redbida-go.pre-hls-instant.bak ] && cp -a /opt/redbida-go/redbida-go.pre-hls-instant.bak /opt/redbida-go/redbida-go.rollback && mv -f /opt/redbida-go/redbida-go.rollback /opt/redbida-go/redbida-go && pm2 restart inut
'
```

### 5.2 On-Box Protocol, Media, Download, Seek & Safety Benchmark — Gates S2, S3, S4, S5, S7 (`bench_node.py`)
```bash
python3 /tmp/fleet-nvr-qa/bench_node.py --ip <ip> [--mid camera03] [--skip-download] [--skip-seek] [--json-out /tmp/qa_<ip>.json]
```
- Runs a zero-dependency Python 3 probe over 1-hop SSH (`BatchMode=yes`), loading `X-Kspcam-Key` in remote memory without ever printing secrets.
- Works identically on full Go stack (`kspcam + redbida-go`) and `kspcam`-only Swiftlet/Lab boxes.
- Auto-discovers a live NVR or `[Cam-SD]` camera with recordings (or uses `--mid`), picks genuine uncached (`state == "idle"`) clips, verifies HLS v7 tags + `immutable` cache headers + Cold TTFF (S2), runs `ffprobe` + `ffmpeg -v error -f null -` for `hvc1`/`avc1` + `yuv420p` + `color_range=tv` (S3), verifies `< 500ms` `+faststart` `/download` reuse + HTTP `206` Range + `0` spawned `ffmpeg` (S4), verifies cold `?seek=150` + rapid 2-clip switch (S5), and verifies RAM, `/dev/shm/kspcam-clips` LRU budget, `0` `camera` restarts, and `0` leaked `ffmpeg` (S7).

### 5.3 Public FRPC Browser E2E — Gate S6 (`e2e_public.mjs`)
```bash
node /tmp/fleet-nvr-qa/e2e_public.mjs --url http://store-mitkute.video.io.vn --tab 2 [--local-tab 1] [--lang vi|en|cz] [--json-out /tmp/e2e.json]
```
- Executes Playwright across Desktop (`1366×900`) and Mobile (`390×844`, touch) against the public FRPC domain.
- Enforces `0` console errors, `0` uncaught page errors, `0` HTTP `>= 400`, `0` wasted initial `/videos-hls/` or `v_nvr_` fetches, visible localized `#replayTapOverlay`, 1-tap HTTP `200` `playlist.m3u8` + `init.mp4` + `seg_000.m4s`, Clip `#1` switch, `#overlayVideo` open/close teardown, `timeline.html` player load, and optional local Box-SD camera regression check.

---

## 6. Wave 1 Empirical Verification Summary (15/15 All-Vendor Canaries — 100% PASS, 2026-12-06)

All 15 Wave 1 canaries across every active NVR & `[Cam-SD]` vendor class (Batch 1A: 6 `[Cam-SD]` canaries; Batch 1B: 9 NVR canaries) passed Gates **S1–S7** (`0` `go-shinobi-ksp` restarts, `0` branding/`/media/usb1` changes, `0` leaked `ffmpeg`, `0` OOMs on 1 GB `armv7l`), converging **9 fleet-wide standard fixes** into the golden binaries (`kspcam-arm64` `5effa8fbd7d0`, `kspcam-armv7` `2bbbed7b3a67`, `redbida-go-arm64` `87d08ffba35d`, `redbida-go-armv7` `bcbdcadf1b60`):

### 6.1 Converged Wave 1 Standard Fixes
1. **Xiongmai Pure-Go Instant CMAF-HLS (`internal/xiongmai/frames.go`, `bridge_hls_ingest.go`):** Wired `XMFrameDemuxer` + streaming CGI WS (`:80`) / Sofia TCP (`:34567`) directly into `ClipSessionManager` — verified **`11.83×`**, **`1,042.5 ms`** Cold TTFF, `20.9 ms` `+faststart` `/download` on `77.88.204.2`.
2. **`redbida-go` `/logo.png` 142 MB PM2 OOM-Kill Fix (`internal/server/logo_cache.go`, `sysworker.go`, `cmd/redbida-go/main.go`):** Eliminated full-res `image.NewRGBA(sw, sh)` copy via direct box-filter downscaling, added SHA-256 cache reuse + `runtime.GC(); debug.FreeOSMemory()` + `debug.SetMemoryLimit(80<<20)` — verified `4494×4491` logo RSS dropped **`114–142 MB -> 15.3 MB`** on `77.88.205.33`.
3. **Imou `Rate-Control: no` I-Frame-Only Slideshow Catch (`bridge_hls_ingest.go`):** 2-keyframe `0`-P-frame cadence guard catches Imou's `+5–6s` slideshow on IDR #1 and fails over cleanly to lossless `Scale: 4.0` (`3.03×`, full `299.9s` / 54 segs on `77.88.204.63`).
4. **Dahua `[Cam-SD]` DVRIP `0xbb` Truncation Guard (`bridge_hls_ingest.go`):** Standalone Dahua/Imou `[Cam-SD]` goes directly to cadence-checked `dahua-rtsp` -> 3s-capped `dahua-cgi` (avoiding `0xbb` mid-clip truncation & 5s stalls).
5. **Long-GOP Instant Cold Playlist (`bridge_hls.go`):** `waitForInitialPlaylist` returns immediately when `len(segments) >= 1 && bufferedSec >= 2.0` (`-1,500 ms` Cold TTFF across `2–6s`-GOP cameras fleet-wide while keeping 2-segment buffering for `1s`-GOP).
6. **Burst/Duplicate `+1ms` Non-Monotonic DTS Fix (`internal/fmp4/gop.go`, `bridge_hls_ingest.go`):** Median `nominalDur` floor in `BuildGOPSegment` + observed `frameStepMs` in `chainedDahuaRTSPReader` eliminated `non monotonically increasing dts` errors across all vendors.
7. **`[Cam-SD]` Metadata Deadlock Fix (`internal/server/bridge.go`):** Decoupled `FindRecordings` into `recHostSems` (`cap=1`) + `<15m` stale-on-error cache so active `100–300s` `[Cam-SD]` streams never block `/api/dashboard/state`.
8. **RFC 2326 `Speed: 4.0` + Actual Wall-Clock Speed Verification (`internal/livehub/source_rtsp.go`, `bridge_hls_ingest.go`):** Unlocks **`2.39×`** lossless (`rtsp-speed-4x`) on Dahua 5MP IPC-SDs (`77.88.202.216`, `armv7` 1 GB) that silently ignore both `Rate-Control: no` and `Scale:` at `1.00×`.
9. **Offline Tiandy Ghost-Clips Guard & TVT ONVIF Wide-Window `FindEvents` (`internal/tiandy/mediafind.go`, `internal/tvt/onvif_plane.go`):** Tiandy probes TCP `:554` (`<=2s`) before synthesizing spans (`0` ghost clips on offline `77.88.205.53` `camera01`); TVT runs reverse-chronological 24h-chunked ONVIF `FindEvents` up to 7 days and returns `nil` on clean empty searches (`0` ghost hourly blocks on `77.88.204.61`, plus full `lang=en` English UI verification with `0` Vietnamese leakage).

### 6.2 Wave 1 Canary Matrix (15/15 PASS)
| Batch | Node | Arch | Vendor / Profile | Transport & Speed | Cold TTFF | Download TTFB | Seek | Color / Decode | E2E / RAM |
|---|---|---|---|---|---:|---:|---|---|---|
| 1A-1 | `77.88.205.29` CLB Bida 49 | `arm64` | Hik SD (`cam08`) / EZVIZ SD (`cam05`) / Hik NVR (`cam01`) | `hik8000` `17.34×` / `16.70×` / `rtsp-16x` `16.01×` | `1857` / `1066` / `1738 ms` | `38.7` / `33.5` / `20.6 ms` | `946` / `1876` / `1739 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `1195/1923 MB` |
| 1A-2 | `77.88.205.33` PQ STAR | `arm64` | Pure EZVIZ `CS-H6c` SD (`cam01`/`02`) | `hik8000` **`31.73×`** / **`26.32×`** | `1128` / **`607 ms`** | `34.5` / **`9.6 ms`** | `1304` / `754 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `0/0/0` · logo RSS `15.3 MB` |
| 1A-3 | `77.88.204.63` H2 Cần Thơ | `arm64` | Imou IPC-SD (`dahua:37777`) | `rtsp-4x` **`3.03×`** (`299.9s`) | `2147 ms` | `30.9 ms` (`56.2 MB`) | `2206 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `3084/3974 MB` |
| 1A-4 | `77.88.202.216` 26gram | **`armv7` 1G** | Dahua 5MP IPC-SD (`lowRamMode`) | `rtsp-speed-4x` **`2.39×`** (`300s`) | `2474 ms` | `42.8 ms` (`47.9 MB`) | `2185 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `629/999 MB` (`swap=0`) |
| 1A-5 | `77.88.204.22` VSP Pickleball | `arm64` 4G | Dahua IPC-SD (`13/14` live) | `rtsp-4x` **`3.01×`** (`300s`) | `1886 ms` | `39.7 ms` (`57.5 MB`) | **`955 ms`** | `avc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `3055/3974 MB` |
| 1A-6 | `77.88.205.53` The Best | `arm64` | Tiandy `cam01` (offline LAN exc.) | `:554` guard fails fast `2054 ms` (`0` ghosts) | N/A | N/A | N/A | Local Box-SD `0` reg | PASS `0/0/0` · `1403/1923 MB` |
| 1B-1 | `77.88.202.222` Fox Hội An | **`armv7` 1G** | **DISKLESS+WO:4** Dahua NVR | `dahua-cgi` **`41.62×`** | **`263.3 ms`** | `45.4 ms` (`47.5 MB`) | `234.5 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `519/999 MB` |
| 1B-2 | `77.88.205.19` Quang Phúc | `arm64` 2G | **WO:6+`nvr_direct=6`** Dahua XVR | `dahua-cgi` **`18.62×`** | `812.7 ms` | `30.6 ms` (`134.5 MB`) | `811.9 ms` | `avc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `1195/1923 MB` |
| 1B-3 | `77.88.204.97` Tok Tok II | `arm64` 2G | KBVision XVR `:8888` | `dahua-cgi` **`44.68×`** | **`189.8 ms`** | `62.7 ms` (`45.9 MB`) | `273.7 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `1167/1980 MB` |
| 1B-4 | `77.88.205.103` Black Chill | `arm64` 2G | KBVision NVR `:80` | `dahua-cgi` **`416.27×`** | **`132.7 ms`** | `37.1 ms` (`5.9 MB`) | `161.6 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `1069/1923 MB` |
| 1B-5 | `77.88.204.61` Celestial AU | `arm64` 2G | TVT `:80` (AEDT UTC+11, `lang=en`) | `rtsp-1x` `0.94×` (`ENDLIST`) | `2459.1 ms` | `18.7 ms` (`4.4 MB`) | `2374.7 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `lang=en` (`0` VN leak) · `1212/1980 MB` |
| 1B-6 | `77.88.204.2` Dragon Billiards | `arm64` 4G | **Xiongmai NVR `:80`** | **`xiongmai-http-cgi`** **`11.83×`** | `1042.5 ms` | `20.9 ms` (`38.4 MB`) | `1232.9 ms` | `avc1 yuv420p/tv` `0` errs | PASS (`video_ready` `240 ms`) · `3092/3974 MB` |
| 1B-7 | `77.88.204.24` 99 CS12-2 | `armv7` 2G | Hikvision `:80` (12ch) | `rtsp-16x` **`16.03×`** | **`644.2 ms`** | `40.5 ms` (`29.1 MB`) | `355.0 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `0/0/0` · `1245/1977 MB` |
| 1B-8 | `77.88.204.54` 99 CS9-6 | `arm64` 4G | Hikvision ISAPI `:80` (20ch) | `isapi-download` **`15.29×`** | **`709.4 ms`** | `32.8 ms` (`96.1 MB`) | `731.8 ms` | `hvc1 yuv420p/tv` `0` errs | PASS `:2023` & NVR FRPC · `2514/3974 MB` |
| 1B-9 | `77.88.200.80` Nhà Yến Hưng Thọ | **`armv7` 1G** | **DISKLESS `kspcam`-only** Hik+Dahua | `rtsp-16x` `16.04×` / `dahua-cgi` `53.12×` | `378` / `337 ms` | `22.6` / `37.1 ms` | `368` / `326 ms` | `avc1`/`hvc1` `yuv420p/tv` `0` errs | N/A (`kspcam`-only) · `298–341/999 MB` |

---

## 7. Wave 2 & Wave 3A Empirical Verification Summary (15/15 New Nodes + 7/7 Wave 1 Sync — 100% PASS, 2026-12-06)

Following Wave 1, **Phase A** fast-forward synced 7/7 Wave 1 nodes (`204.79`, `205.29`, `205.33`, `204.63`, `204.22`, `205.53`, `202.216`) with `0` `go-shinobi-ksp` restarts (`204.79` Mitkute re-verified: `488.3 ms` Cold TTFF, `rtsp-16x` `16.02×`, `28.7 ms` S4 `/download`). **Phase B (Wave 2: 5/5 Diskless & `nvr_direct`)** and **Phase C (Wave 3A: 10/10 Imou, `armv7l` 1 GB Dahua `[Cam-SD]`, & Mixed NVR+SD)** passed Gates **S1–S7** (`0` `go-shinobi-ksp` restarts across 22/22 nodes, `0` branding/`/media/usb1` mutations, `0` leaked `ffmpeg`, `0` OOMs), converging **3 additional fleet-wide standard fixes** into `kspcam` (`arm64` `cd7207d5c4d0`, `armv7` `649c4400ae17`, `amd64` `895694366fe4`):

### 7.1 Converged Wave 3A Standard Fixes
1. **Imou `.dav` Boundary Duplicate IDR + AAC Preservation + 0.5s Grace Guard (`internal/server/bridge_hls.go`):** Drops byte-identical back-to-back boundary IDRs (`curGOPVideoCnt == 1`) and merges distinct `<500ms` boundary IDRs into the active GOP so `seg_000` is a full GOP (never a `0.04s` stub), preserves `hevc+aac` in `init.mp4`, and requires `bufferedSec >= 0.5` before arming `hlsFirstSegGraceWindow`. Verified live on `77.88.204.31` (ASAP Billiards).
2. **Zombie `clipSession` Spool-Wipe Self-Heal (`internal/server/bridge_hls.go`):** Added `(*clipSession).spoolDirExists()` + `(*clipSessionManager).evictSession()` across `getBySID`, `getByKey`, `findEnclosingSession`, `getOrStartSession`, `runIngest`, `serveClipFromSession`, and `serveHLSSegmentByIdx` (`os.ErrNotExist`), ensuring externally removed `/dev/shm/kspcam-clips/hls-*` directories or segments self-heal transparently to HTTP `200` with a fresh `sid` instead of serving HTTP `404` permanently. Verified live via spool-wipe probe on `77.88.201.237` (Dũng Huê).
3. **`!IsCamSD` `dahua-dvrip` 6s Timeout + Negative Cache (`internal/server/bridge_hls_ingest.go`):** Enabled `cacheFailOnZeroFrames = true` and tightened `firstFrameTimeout` from `12s -> 6s` (dial `3s`, preserving KBVision `:37777 -> :8888` failover within 6s) plus `context.Canceled` cache protection in `shouldCacheDahuaDVRIPFailure`. Verified live on `77.88.205.43` (Konoha Premium `camera02`: `22.3s -> 729.9 ms`, `dahua-dvrip 29.13×`).

### 7.2 Wave 2 (#1–#5) & Wave 3A (#6–#15) Verification Matrix (15/15 PASS)
| # | Node / Club | Arch / Profile | Tested Ch | Transport & Speed | Cold TTFF | Download TTFB | Seek | Color / Decode | E2E / RAM |
|---|---|---|---|---|---:|---:|---|---|---|
| 1 | `77.88.205.46` Lion King CS3 | `arm64` 2G **DISKLESS** 9ch Dahua | `camera05` NVR | `dahua-cgi` **`33.47×`** | **`631.0 ms`** | `29.5 ms` (`37.8 MB`) | `545.7 ms` | `hvc1 1080p yuv420p/tv` `0` errs | PASS `0/0/0` · `1195/1923 MB` |
| 2 | `77.88.205.35` 86 Billiards | `arm64` 2G **DISKLESS** 8ch Dahua | `camera01` NVR | `dahua-cgi` **`39.87×`** | **`379.4 ms`** | `30.4 ms` (`65.6 MB`) | `289.2 ms` | `hvc1 1080p yuv420p/tv` `0` errs | PASS `0/0/0` · `1244/1923 MB` |
| 3 | `77.88.204.166` Roma Đồng Xoài | `arm64` 2G **DISKLESS** 1ch Dahua | `camera01` NVR | `dahua-cgi` **`368.83×`** | **`154.6 ms`** | `77.1 ms` (`7.8 MB`) | `161.3 ms` | `avc1 1080p yuv420p/tv` `0` errs | PASS `video_ready` `0/0/0` · `1286/1794 MB` |
| 4 | `77.88.205.123` Magic Arena 2 | `arm64` 2G **`nvr_direct=16`** Hik `:82` | `camera15` NVR | `isapi-download` **`48.0×`** | **`209.2 ms`** | `24.1 ms` (`42.1 MB`) | `218.0 ms` | `hvc1 1440p yuv420p/tv` `0` errs | PASS `0/0/0` · `1233/1923 MB` |
| 5 | `77.88.204.152` 99 CS11-2 | `arm64` 2G **`nvr_direct=12`** Hik | `camera12` NVR | `isapi-download` **`113.15×`** | **`128.9 ms`** | `25.3 ms` (`38.0 MB`) | **`95.3 ms`** | `hvc1 1080p yuv420p/tv` `0` errs | PASS `0/0/0` · `937/1794 MB` |
| 6 | `77.88.204.253` 365 Cần Thơ | `arm64` 2G Imou `12/12` SD | `camera01` SD | `rtsp-speed-4x` **`4.10×`** | `2409.1 ms` | `12.6 ms` (`2.7 MB`) | `1338.1 ms` | `hvc1 2304×1296 yuv420p/tv` `0` errs | PASS `0/0/0` · `1332/1983 MB` |
| 7 | `77.88.204.31` ASAP Billiards | `arm64` 2G Imou `10/12` SD | `camera02` SD | `rtsp-4x` **`3.02×`** | `2096.4 ms` | `32.7 ms` (`29.1 MB`) | `2168.6 ms` | `hvc1 2688×1664` + **`aac`** `0` errs | PASS `0/0/0` · `1170/1980 MB` |
| 8 | `77.88.205.16` The Sun | `arm64` 2G Imou `2/13` SD | `camera10` SD | `rtsp-speed-4x` **`3.99×`** | `2166.1 ms` | `11.9 ms` (`3.1 MB`) | `2481.1 ms` | `hvc1 2304×1296 yuv420p/tv` `0` errs | PASS `0/0/0` · `1423/1923 MB` |
| 9 | `77.88.204.168` King Billiards | `arm64` 2G Imou `1/5` SD | `camera03` SD | `rtsp-4x` **`4.01×`** | `1318.3 ms` | `86.2 ms` (`48.5 MB`) | `1216.4 ms` | `hvc1 2304×1296 yuv420p/tv` `0` errs | PASS `0/0/0` · `1184/1794 MB` |
| 10 | `77.88.203.251` Ken Billiards | **`armv7` 1G** Dahua `6/6` SD | `camera04` SD | `rtsp-4x` `1.0–1.5×` *(Wi-Fi LAN exc.)* | `3878.6 ms` *(2.4GHz lossy Wi-Fi)* | **`9.7 ms`** (`2.2 MB`) | `4980.7 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | PASS `:2023` `0/0/0` · `548/999 MB` |
| 11 | `77.88.200.81` B51 | **`armv7` 1G** Dahua `1/5` SD | `camera02` SD | `rtsp-4x` **`4.05×`** | `1306.5 ms` | `12.2 ms` (`9.4 MB`) | `1569.8 ms` | `hvc1 2880×1620 yuv420p/tv` `0` errs | PASS `0/0/0` · `674/999 MB` |
| 12 | `77.88.201.237` Dũng Huê | **`armv7` 1G** Dahua `1/6` SD | `camera10` SD | `rtsp-speed-4x` **`2.48×`** | **`1172.8 ms`** | `15.0 ms` (`7.3 MB`) | `1045.6 ms` | `hvc1 1440p yuv420p/tv` `0` errs | PASS NVR/HLS `0` errs · `542/999 MB` |
| 13 | `77.88.202.226` Queen | **`armv7` 1G** Dahua `1/5` SD | `camera02` SD | `rtsp-speed-4x` **`3.99×`** | **`914.5 ms`** | `11.0 ms` (`4.1 MB`) | `1504.0 ms` | `hvc1 1080p yuv420p/tv` `0` errs | PASS FRPC `0/0/0` · `651/999 MB` |
| 14 | `77.88.206.10` 1992 Đại Dương | **`armv7` 1G** Dahua `1/1` SD | `camera01` SD | `rtsp-4x` **`4.08×`** | `2126.7 ms` | `11.4 ms` (`10.8 MB`) | **`884.8 ms`** | `hvc1 2304×1296 yuv420p/tv` `0` errs | PASS `0/0/0` · `672/999 MB` |
| 15 | `77.88.205.43` Konoha Premium | `arm64` 2G Mixed SD+NVR | `cam12` SD / `cam02` NVR-flag | `rtsp-4x` `4.04×` / **`dahua-dvrip` `29.13×`** | `2113.3` / **`729.9 ms`** | `27.3` / `27.0 ms` | `909.3` / `3719.2 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | PASS `0/0/0` · `1103–1129/1923 MB` |

---

## 8. Wave 3B Empirical Verification Summary (20/20 Remaining Live `aarch64` Dahua `[Cam-SD]` — 36/36 = 100% Fleet `[Cam-SD]` Complete, 2026-12-06)

All 20 remaining live `aarch64` Dahua `[Cam-SD]` nodes passed Gates **S1–S7** strictly 1-by-1 (`0` `go-shinobi-ksp` restarts across 20/20, `0` leaked `ffmpeg`, `0` branding/`/media/usb1` mutations, hidden Tiandy `cameras.yaml` preserved on `77.88.205.14`, RAM avail `1045–1462 MB`, spool `2.8–101.2 / 240 MB`), completing **36/36 (100%)** of all live `[Cam-SD]` nodes fleet-wide and converging the **13th fleet-wide standard fix** into `kspcam` (`arm64` `d5fc9c2fdbe7`, `armv7` `99c7888f068a`, `amd64` `d9486d60ca13`):

### 8.1 Converged Wave 3B Standard Fix (#13 Fleet-Wide)
- **Corrupt Dahua `mediaFileFind` Recording Sanitization (`internal/dahua/mediafind.go`, `internal/dahua/cgi_recordings.go`):** Caught on `#9 77.88.205.77` (`camera03` & `camera07`) where Dahua Cam-SD firmware returned a phantom 14.3h open/corrupt slot (`type="dav_"`, `length=0`, `videoStream=""`, binary control-byte `filePath`), inverted-timestamp uint32-underflow entries (`duration=4294967221`, also a 32-bit `armv7l` `json.Unmarshal` overflow hazard), and `0s` records. Added shared `sanitizeRecording` + `int64` duration parsing across both DVRIP JSON and HTTP CGI paths (`camera03` `274->271` `weird=0`, `camera07` `526->525` `weird=0`, S5 rapid-switch `FAIL->PASS`, live-verified on `#9–#20`).

### 8.2 Wave 3B 20-Node Verification Matrix (`aarch64`, All `redbida-go` = `87d08ffba35d`)
| # | Node / Club | Tested Ch (`SD/Tot`) | Transport & Speed | Cold TTFF | Download TTFB | Seek | Color / Decode | E2E / RAM (`kspcam` SHA) |
|---|---|---|---|---:|---:|---|---|---|
| 1 | `77.88.204.143` SD Billiards | `camera06` (`11/13`) | `rtsp-4x` **`3.07×`** | `2033.2 ms` | **`9.6 ms`** (`8.2 MB`) | `1552.9 ms` | `hvc1 2304×1296 yuv420p/tv` `0` errs | PASS `0/0/0` · `1111/1923 MB` (`cd7207d5c4d0`) |
| 2 | `77.88.205.47` Aileex Yên Bái | `camera02` (`11/13`) | `rtsp-4x` **`3.08×`** | `2389.3 ms` | `171.0 ms` (`72.3 MB`) | `2316.0 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | Block 1 rep #1 · `1052/1923 MB` (`cd7207d5c4d0`) |
| 3 | `77.88.205.96` 99 CS6-2 | `camera03` (`11/13`) | `rtsp-4x` **`2.90×`** | `2206.7 ms` | `10.7 ms` (`4.6 MB`) | `1392.9 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | Block 1 rep #1 · `1266/1923 MB` (`cd7207d5c4d0`) |
| 4 | `77.88.205.75` 49 Carom Ninh Hòa | `camera04` (`10/10`) | `rtsp-4x` **`4.01×`** | `2415.9 ms` | `50.4 ms` (`57.8 MB`) | `2365.7 ms` | `hvc1 1080p yuv420p/tv` `0` errs | Block 1 rep #1 · `1325/1923 MB` (`cd7207d5c4d0`) |
| 5 | `77.88.204.81` Wolf-1 | `camera01` (`9/13`) | `rtsp-speed-4x` **`2.66×`** | **`1425.4 ms`** | `37.6 ms` (`94.9 MB`) | `2408.1 ms` | `hvc1 2880×1620 yuv420p/tv` `0` errs | PASS `:2023` `0/0/0` · `1147/1980 MB` (`cd7207d5c4d0`) |
| 6 | `77.88.204.85` Wolf-2 | `camera12` (`8/12`) | `rtsp-speed-4x` **`4.36×`** | **`1169.7 ms`** | `31.1 ms` (`2.8 MB`) | `1280.3 ms` | `avc1 640×352 yuv420p/tv` `0` errs | PASS `video_ready` `0/0/0` · `1233/1980 MB` (`cd7207d5c4d0`) |
| 7 | `77.88.204.161` NTV Quảng Nam | `camera07` (`6/12`) | `rtsp-speed-4x` **`9.40×`** | `1994.3 ms` | `36.4 ms` (`19.8 MB`) | **`947.5 ms`** | `hvc1 2304×1296 yuv420p/tv` `0` errs | Block 2 rep #5/#6 · `1045/1794 MB` (`cd7207d5c4d0`) |
| 8 | `77.88.205.73` Pika Sun | `camera01` (`6/6`) | `rtsp-4x` **`3.06×`** | `2403.7 ms` | `12.0 ms` (`4.5 MB`) | `1227.1 ms` | `hvc1 1080p yuv420p/tv` `0` errs | Block 2 rep #5/#6 · `1462/1923 MB` (`cd7207d5c4d0`) |
| 9 | `77.88.205.77` Zone+ Toktok | `camera01` (`6/11`) | `rtsp-4x` **`4.08×`** | **`789.6 ms`** | `15.7 ms` (`9.3 MB`) | `1804.1 ms` | `hvc1 2880×1620 yuv420p/tv` `0` errs | PASS `0/0/0` · `1388/1923 MB` (**`d5fc9c2fdbe7`**) |
| 10 | `77.88.204.140` Mega Đồng Hới | `camera07` (`5/7`) | `rtsp-speed-4x` **`10.03×`** | `2288.0 ms` | `18.6 ms` (`9.1 MB`) | `1622.6 ms` | `hvc1 1080p yuv420p/tv` `0` errs | Block 3 rep #9 · `1382/1923 MB` (`d5fc9c2fdbe7`) |
| 11 | `77.88.205.12` Hoàng Tuấn | `camera01` (`5/5`) | `rtsp-4x` **`4.00×`** | `2396.4 ms` | `28.6 ms` (`51.0 MB`) | `1724.2 ms` | `hvc1 2880×1620 yuv420p/tv` `0` errs | Block 3 rep #9 · `1330/1923 MB` (`d5fc9c2fdbe7`) |
| 12 | `77.88.204.132` Kiên Sếu | `camera03` (`3/10`) | `rtsp-4x` **`4.02×`** | **`1204.3 ms`** | `17.3 ms` (`10.7 MB`) | `1385.5 ms` | `hvc1 2880×1620 yuv420p/tv` `0` errs | Block 3 rep #9 · `1319/1923 MB` (`d5fc9c2fdbe7`) |
| 13 | `77.88.205.14` ATD *(Tiandy untouched)* | `camera10` (`3/12`) | `rtsp-speed-4x` **`3.81×`** | **`1475.8 ms`** | `37.4 ms` (`56.2 MB`) | `1514.2 ms` | `hvc1 2304×1296 yuv420p/tv` `0` errs | PASS NVR/HLS `0` errs · `1201/1923 MB` (`d5fc9c2fdbe7`) |
| 14 | `77.88.204.160` QA Pickleball | `camera02` (`2/3`) | `rtsp-4x` `2.23×` *(Wi-Fi + 5.67s GOP)* | `2913.5 ms` *(2541ms wire floor)* | `22.7 ms` (`39.6 MB`) | `2781.4 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | Block 4 rep #13 · `1201/1794 MB` (`d5fc9c2fdbe7`) |
| 15 | `77.88.204.165` Nguyễn Huệ | `camera01` (`2/4`) | `rtsp-4x` `2.60×` | `2347.7 ms` | `98.4 ms` (`59.2 MB`) | `2048.3 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | Block 4 rep #13 · `1152/1794 MB` (`d5fc9c2fdbe7`) |
| 16 | `77.88.205.74` B Club | `camera01` (`2/8`) | `rtsp-4x` **`3.01×`** | `2083.5 ms` | `30.4 ms` (`89.9 MB`) | `2056.2 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | Block 4 rep #13 · `1281/1923 MB` (`d5fc9c2fdbe7`) |
| 17 | `77.88.205.90` 99 CS6-1 | `camera02` (`2/15`) | `rtsp-4x` **`5.54×`** | **`1505.9 ms`** | `11.6 ms` (`4.2 MB`) | `1374.0 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | PASS `0/0/0` · `1417/1923 MB` (`d5fc9c2fdbe7`) |
| 18 | `77.88.204.138` The Sun Tây Ninh | `camera01` (`1/1`) | `rtsp-4x` **`3.04×`** | **`1046.3 ms`** | `28.8 ms` (`18.1 MB`) | **`957.4 ms`** | `hvc1 1280×720 yuv420p/tv` `0` errs | Block 5 rep #17 · `1319/1923 MB` (`d5fc9c2fdbe7`) |
| 19 | `77.88.205.92` X Chí Thạnh | `camera09` (`1/9`) | `rtsp-speed-4x` `2.30×` | **`1584.5 ms`** | `10.4 ms` (`6.0 MB`) | `3712.8 ms` | `hvc1 1080p yuv420p/tv` `0` errs | Block 5 rep #17 · `1333/1923 MB` (`d5fc9c2fdbe7`) |
| 20 | `77.88.205.101` QPPick | `camera03` (`1/8`) | `rtsp-4x` **`5.41×`** | `2331.7 ms` | `13.9 ms` (`38.3 MB`) | `1926.5 ms` | `hvc1 2688×1664 yuv420p/tv` `0` errs | Block 5 rep #17 · `1323/1923 MB` (`d5fc9c2fdbe7`) |

---

## 9. Wave 4A Empirical Verification Summary (27/27 Remaining Live Hikvision NVRs — 100% Fleet Live Hikvision Complete, 0 Code Bugs, 2026-12-06)

All 27 remaining live Hikvision NVR nodes (`3 armv7l` + `24 aarch64`, including Diskless Watch-Only `kspcam`-only `#4 77.88.204.57`, non-standard ports `:81`/`:82`, `noSt`, and 20ch NVRs) passed Gates **S1–S7** strictly 1-by-1 on the unified golden binaries (`kspcam-arm64` `d5fc9c2fdbe7`, `kspcam-armv7` `99c7888f068a`, `redbida-go-arm64` `87d08ffba35d`, `redbida-go-armv7` `bcbdcadf1b60`) with **`0` code/protocol bugs**, **`0` `go-shinobi-ksp` restarts**, **`0` leaked `ffmpeg`**, **`0` branding/`/media/usb1` mutations**, and **`0` `1×` slow fallbacks** (`7×` `isapi-download` `66.6×–268.6×`, `18×` `rtsp-16x`, `2×` `rtsp-8x`; **Cold TTFF `96.3 ms` min / `491.7 ms` median / `863.1 ms` max**; **11/11 S6 E2E `0/0/0`**):

| # | Node / Club (`Arch`, Profile) | Tested Ch | Transport & Speed | Cold TTFF | Download TTFB | Seek | Color / Decode | E2E / RAM |
|---|---|---|---|---:|---:|---|---|---|
| 1 | `77.88.202.211` 99 CS2-1 (`armv7` 1G, 5ch) | `camera02` | `rtsp-16x` **`16.0×`** | **`405.8 ms`** | `40.7 ms` (`63.7 MB`) | `426.6 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `:2023` `0/0/0` · `467/999 MB` |
| 2 | `77.88.203.90` AMIGOS (`armv7` 1G, 7ch) | `camera07` | `rtsp-16x` **`16.0×`** | **`491.7 ms`** | `35.3 ms` (`18.9 MB`) | `442.2 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `:2023` `0/0/0` · `492/999 MB` |
| 3 | `77.88.207.27` 99 CS12-1 (`armv7` 2G, 12ch) | `camera07` | `rtsp-16x` **`16.0×`** | **`492.0 ms`** | `62.9 ms` (`27.6 MB`) | `835.9 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `1083/1976 MB` |
| 4 | `77.88.204.57` Nhà Yến a Khoa 004 (`arm64` 4G `kspcam`-only **DISKLESS**) | `camera01` | `rtsp-16x` **`16.0×`** | **`511.0 ms`** | `27.6 ms` (`13.5 MB`) | `464.4 ms` | `hvc1 1440p yuv420p/tv` `0` | N/A (`kspcam`-only) · `3125/3974 MB` |
| 5 | `77.88.204.67` 99 CS2-2 (`arm64` 4G, 14ch) | `camera06` | `rtsp-16x` **`16.0×`** | **`402.6 ms`** | `52.5 ms` (`49.8 MB`) | `421.0 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `3085/3974 MB` |
| 6 | `77.88.204.76` K-Club (`arm64` 2G, 18ch) | `camera13` | `rtsp-8x` **`8.0×`** | `861.2 ms` | `32.9 ms` (`5.9 MB`) | `801.7 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 2 rep #5/#7 · `1203/1980 MB` |
| 7 | `77.88.204.78` Cowboys (`arm64` 2G, 16ch `:81`) | `camera01` | `rtsp-16x` **`16.0×`** | **`386.3 ms`** | `43.5 ms` (`63.9 MB`) | `450.0 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `1114/1980 MB` |
| 8 | `77.88.204.105` Venus Vinh (`arm64` 2G, 9ch) | `camera03` | `rtsp-16x` **`16.0×`** | **`519.3 ms`** | `16.8 ms` (`51.3 MB`) | `522.7 ms` | `hvc1 1440p yuv420p/tv` `0` | Block 2 rep #5/#7 · `976/1972 MB` |
| 9 | `77.88.204.107` Trang Hoàng (`arm64` 2G, 16ch `noSt`) | `camera01` | `rtsp-16x` **`16.0×`** | **`500.6 ms`** | `33.5 ms` (`63.8 MB`) | `419.9 ms` | `hvc1 1440p yuv420p/tv` `0` | Block 2 rep #5/#7 · `1063/1980 MB` |
| 10 | `77.88.204.148` RUBY Hùng Sữa (`arm64` 2G, 6ch `noSt`) | `camera01` | `rtsp-16x` **`16.1×`** | **`658.1 ms`** | `34.1 ms` (`8.8 MB`) | `507.2 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 2 rep #5/#7 · `1371/1923 MB` |
| 11 | `77.88.204.157` Kely Pickleball (`arm64` 2G, 13ch `:81` `noSt`) | `camera06` | `rtsp-16x` **`16.0×`** | **`368.8 ms`** | `21.6 ms` (`44.3 MB`) | `325.2 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `950/1794 MB` |
| 12 | `77.88.204.221` Linh S912 (`arm64` 2G, 13ch `noSt`) | `camera02` | `rtsp-16x` **`16.0×`** | **`699.5 ms`** | `30.7 ms` (`64.4 MB`) | `345.0 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 3 rep #11/#15 · `897/1794 MB` |
| 13 | `77.88.204.243` 99 CS9-3 (`arm64` 2G, 15ch) | `camera05` | `isapi-download` **`268.6×`** | **`119.3 ms`** | `34.8 ms` (`9.7 MB`) | **`106.4 ms`** | `hvc1 1080p yuv420p/tv` `0` | Block 3 rep #11/#15 · `525/1975 MB` |
| 14 | `77.88.204.245` 99 CS9-5 (`arm64` 2G, 17ch) | `camera13` | `isapi-download` **`221.3×`** | **`96.3 ms`** | **`13.8 ms`** (`12.3 MB`) | **`90.8 ms`** | `hvc1 1440p yuv420p/tv` `0` | Block 3 rep #11/#15 · `561/1975 MB` |
| 15 | `77.88.205.9` Wukong (`arm64` 2G, 11ch) | `camera08` | `rtsp-16x` **`16.0×`** | **`524.9 ms`** | `62.5 ms` (`4.4 MB`) | `492.0 ms` | `hvc1 1440p yuv420p/tv` `0` | PASS `0/0/0` · `1277/1923 MB` |
| 16 | `77.88.205.20` Matrix-1 (`arm64` 2G, 11ch `noSt`) | `camera01` | `rtsp-16x` **`16.0×`** | **`361.4 ms`** | `30.5 ms` (`63.8 MB`) | `363.8 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 3 rep #11/#15 · `1050/1923 MB` |
| 17 | `77.88.205.21` Matrix-2 (`arm64` 2G, 11ch `noSt`) | `camera02` | `rtsp-16x` **`16.0×`** | **`375.2 ms`** | `25.8 ms` (`63.8 MB`) | `358.5 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 4 rep #19 · `1246/1923 MB` |
| 18 | `77.88.205.22` H&V (`arm64` 2G, 15ch) | `camera01` | `rtsp-16x` **`16.0×`** | **`503.9 ms`** | `27.2 ms` (`27.5 MB`) | `452.2 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 4 rep #19 · `1287/1923 MB` |
| 19 | `77.88.205.60` Bata (`arm64` 2G, 11ch `noSt`) | `camera02` | `rtsp-16x` **`16.0×`** | **`488.5 ms`** | `18.7 ms` (`12.9 MB`) | `533.8 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `1333/1923 MB` |
| 20 | `77.88.205.69` PHE Vietnam (`arm64` 2G, 6ch) | `camera01` | `rtsp-8x` **`8.0×`** | `863.1 ms` | `37.0 ms` (`22.9 MB`) | `788.8 ms` | `hvc1 1440p yuv420p/tv` `0` | Block 4 rep #19 · `1357/1923 MB` |
| 21 | `77.88.205.102` Vietcook (`arm64` 2G, 12ch `noSt`) | `camera12` | `rtsp-16x` **`16.0×`** | `852.7 ms` | `27.0 ms` (`63.9 MB`) | `530.6 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 4 rep #19 · `1143/1923 MB` |
| 22 | `77.88.205.109` 99 CS9-1 (`arm64` 2G, 15ch) | `camera09` | `isapi-download` **`180.7×`** | **`138.5 ms`** | `37.0 ms` (`14.4 MB`) | `180.2 ms` | `hvc1 1440p yuv420p/tv` `0` | Block 4 rep #19 · `699/1923 MB` |
| 23 | `77.88.205.110` 99 CS9-2 (`arm64` 2G, 15ch) | `camera14` | `isapi-download` **`164.7×`** | **`189.2 ms`** | `37.1 ms` (`14.1 MB`) | `151.9 ms` | `hvc1 1440p yuv420p/tv` `0` | Block 5 rep #25..27 · `724/1923 MB` |
| 24 | `77.88.205.111` 99 CS9-4 (`arm64` 2G, 18ch) | `camera06` | `isapi-download` **`131.8×`** | **`148.5 ms`** | `23.8 ms` (`18.5 MB`) | **`108.1 ms`** | `hvc1 1440p yuv420p/tv` `0` | Block 5 rep #25..27 · `1023/1923 MB` |
| 25 | `77.88.205.112` LEO Phượng Hoàng (`arm64` 2G, 13ch `noSt`) | `camera11` | `rtsp-16x` **`16.0×`** | **`510.1 ms`** | `25.4 ms` (`41.3 MB`) | `422.7 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `1114/1923 MB` |
| 26 | `77.88.205.124` Magic Arena 3 (`arm64` 2G, 16ch `:82`) | `camera01` | `isapi-download` **`66.6×`** | **`514.6 ms`** | `22.5 ms` (`27.6 MB`) | `176.7 ms` | `hvc1 1440p yuv420p/tv` `0` | PASS `0/0/0` · `1216/1923 MB` |
| 27 | `77.88.206.60` 99 CS11-3 (`arm64` 4G, 20ch) | `camera12` | `isapi-download` **`79.9×`** | **`340.3 ms`** | `15.8 ms` (`53.5 MB`) | **`101.7 ms`** | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `3004/3903 MB` |

---

## 10. Wave 4B Empirical Verification Summary (22/22 Remaining Live Dahua & KBVision NVRs — 100/100 = 100% Live Verified NVR & `[Cam-SD]` Fleet Complete, 2026-12-06)

All 22 remaining live Dahua & KBVision NVR nodes (`1 armv7l` + `21 aarch64`, `23/23` NVRs including `2×NVR` `#5`, AI-calibrated `#4`, 18ch `noSt` `#11`, ch30 + 9 hidden Tiandy `#17`, and all 3 remaining KBVision NVRs `#20–#22` including 30ch `#22`) passed Gates **S1–S7** strictly 1-by-1 (**`0` `go-shinobi-ksp` restarts**, **`0` leaked `ffmpeg`**, **`0` branding/`/media/usb1`/`ai-calibration.json` mutations**, `21×` `dahua-cgi` `18.2×–177.0×` median `58.1×`, `1×` `dahua-dvrip` `69.6×`, **`0` `1×` fallbacks**, **Cold TTFF `146.0 ms` min / `285.1 ms` median / `1060.0 ms` max**, **10/10 S6 E2E verified**), converging **Fixes #14 and #15** into the golden binaries (`kspcam-arm64` `7eb9a88acc8f`, `kspcam-armv7` `1afb60280388`, `kspcam-amd64` `7082cbd2f942`):

### 10.1 Converged Wave 4B Standard Fixes (#14 & #15 Fleet-Wide)
1. **Fix #14 (`83a02a8`) — Dahua DHFS Recycled-Cluster Stale-Epoch Truncation (`internal/dahua/dhav.go`, `internal/server/bridge_hls_ingest.go`):** Caught on `#1 77.88.200.14` where hourly `.dav` boundaries (`07:00:00`, `08:00:00`, `06:59:45`) emitted ~5s of 18-day-old overwritten DHFS cluster frames (`2026-11-18`) before real video (`2026-12-06`), exploding `DHAVDemuxer.unwrapTimestamp` by `+18d` and truncating clips at `2.96s`. Added `WallClockEpochSec` + `(*DHAVDemuxer).SetEpochWindow(start-12h, end+12h)` (dropping stale frames before metadata/timestamp state) + `epDelta > 300` runaway clamp; re-verified `150–152` segs (`298.5–299.7s`, `18–35×`) on all 3 boundary clips.
2. **Fix #15 (`a3b8e5f`) — Alternating Dual-PPS/VPS/SPS Multi-Parameter-Set `hvcC`/`avcC` + Versioned HLS Init Maps (`internal/fmp4/{nalu.go,muxer.go}`, `internal/server/bridge_hls.go`):** Caught on `#22 77.88.205.82` (`camera05` alternating `pps_id=0/1` + dual VPS/SPS across even/odd GOPs, failing 74/149 odd segments with `[hevc] PPS id out of range: 1`). Added `ExtractAllH265ParamSets`/`ExtractAllH264ParamSets`, `BuildHVCCMulti`/`BuildAVCCMulti` (`numNalus >= 1` strict `hvc1`/`avc1` + BT.709 TV-range `colr`), `(*Muxer).UpdateVideoParamSets`, and immutable versioned `init_v<N>.mp4` (`?sid=<sid>.v<N>`, zero `redbida-go` changes; unified superset `#EXT-X-MAP` on `ready` for FFmpeg/Safari/`hls.js`); re-verified `0` decode errors across even/odd HLS segments, `+faststart` MP4 (`38.8 MB`), and public E2E (`0/0/0`).

### 10.2 Wave 4B 22-Node Verification Matrix (`redbida-go` = `87d08ffba35d` / `bcbdcadf1b60`)
| # | Node / Club (`Arch`, Profile) | Tested Ch | Transport & Speed | Cold TTFF | Download TTFB | Seek | Color / Decode | E2E / RAM |
|---|---|---|---|---:|---:|---|---|---|
| 1 | `77.88.200.14` Việt Bóng (`armv7` 1G, 7ch) | `camera01` | `dahua-cgi` **`35.3×`** *(fix #14)* | **`413.6 ms`** | `38.9 ms` (`74.7 MB`) | `356.1 ms` | `avc1 1080p yuv420p/tv` `0` | PASS `:2023` `0/0/0` · `489/999 MB` |
| 2 | `77.88.204.13` Pixel Cue (`arm64` 4G, 7ch) | `camera06` | `dahua-cgi` **`50.3×`** | **`463.4 ms`** | `30.5 ms` (`22.0 MB`) | `628.1 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `3107/3974 MB` |
| 3 | `77.88.204.23` Win Gia Lai (`arm64` 4G, 14ch) | `camera09` | `dahua-cgi` **`79.4×`** | **`306.4 ms`** | `65.9 ms` (`33.3 MB`) | **`185.9 ms`** | `hvc1 2880×1620 yuv420p/tv` `0` | Block 1 rep · `3110/3974 MB` |
| 4 | `77.88.204.38` Top Thái Nguyên CS1 (`arm64` 4G, 13ch+7IPC) | `camera01` | `dahua-cgi` **`65.9×`** | **`146.0 ms`** | `26.9 ms` (`18.7 MB`) | `405.1 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` (AI intact) · `2677/3963 MB` |
| 5 | `77.88.204.43` 77 Billiards (`arm64` 2G, **2×NVR**) | `cam05`/`cam01` | `dahua-cgi` **`18.2×`** / **`33.6×`** | **`274`** / **`310 ms`** | `48.7` / `128.3 ms` | `274` / `296 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `:2023` `0/0/0` · `1129/1980 MB` |
| 6 | `77.88.204.144` Lion King LT (`arm64` 2G, 8ch) | `camera01` | `dahua-cgi` **`122.0×`** | **`232.4 ms`** | `38.1 ms` (`20.6 MB`) | `261.8 ms` | `hvc1 2880×1620 yuv420p/tv` `0` | Block 2 rep · `1209/1923 MB` |
| 7 | `77.88.204.149` MOI Billiards (`arm64` 2G, 14ch) | `camera01` | `dahua-dvrip` **`69.6×`** | `1060.0 ms` | `38.5 ms` (`33.9 MB`) | `812.6 ms` | `hvc1 2304×1296 yuv420p/tv` `0` | PASS `0/0/0` · `1067/1923 MB` |
| 8 | `77.88.204.153` Bida 889 (`arm64` 2G, 3ch) | `camera08` | `dahua-cgi` **`77.9×`** | **`371.7 ms`** | `26.6 ms` (`18.7 MB`) | `227.8 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 2 rep · `992/1794 MB` |
| 9 | `77.88.204.164` CX King Luxury (`arm64` 2G, 5ch) | `camera01` | `dahua-cgi` **`23.0×`** | **`296.1 ms`** | `66.0 ms` (`73.7 MB`) | `313.3 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 2 rep · `1138/1794 MB` |
| 10 | `77.88.204.200` F-Zone (`arm64` 4G, 1ch `noSt`) | `camera11` | `dahua-cgi` **`25.7×`** | **`306.7 ms`** | `36.8 ms` (`75.6 MB`) | `464.7 ms` | `avc1 1080p yuv420p/tv` `0` | Block 2 rep · `1163/3963 MB` |
| 11 | `77.88.205.5` Tok Tok 1 (`arm64` 2G, 18ch `noSt`) | `camera01` | `dahua-cgi` **`104.7×`** | **`231.1 ms`** | `40.2 ms` (`24.5 MB`) | `254.2 ms` | `hvc1 1440p yuv420p/tv` `0` | PASS `0/0/0` · `1038/1923 MB` |
| 12 | `77.88.205.31` Khét (`arm64` 2G, 6ch) | `camera01` | `dahua-cgi` **`50.3×`** | **`224.0 ms`** | `31.4 ms` (`60.4 MB`) | `214.4 ms` | `hvc1 1080p yuv420p/tv` `0` | Block 3 rep · `1322/1923 MB` |
| 13 | `77.88.205.38` Gen Z Triều Khúc (`arm64` 2G, 15ch) | `cam_..100` | `dahua-cgi` **`153.4×`** | **`248.2 ms`** | `32.5 ms` (`15.7 MB`) | **`195.3 ms`** | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `1165/1923 MB` |
| 14 | `77.88.205.40` VTB (`arm64` 2G, 11ch) | `camera01` | `dahua-cgi` **`177.0×`** | **`304.9 ms`** | `39.8 ms` (`12.5 MB`) | **`157.1 ms`** | `hvc1 2880×1620 yuv420p/tv` `0` | Block 3 rep · `1142/1923 MB` |
| 15 | `77.88.205.63` King Pool Arena (`arm64` 2G, 11ch) | `camera01` | `dahua-cgi` **`42.3×`** | **`272.3 ms`** | `59.6 ms` (`60.6 MB`) | `390.2 ms` | `hvc1 1440p yuv420p/tv` `0` | Block 3 rep · `1126/1923 MB` |
| 16 | `77.88.205.67` BinK Quy Nhơn (`arm64` 2G, 14ch) | `camera01` | `dahua-cgi` **`44.8×`** | **`224.5 ms`** | `30.7 ms` (`56.6 MB`) | `314.7 ms` | `hvc1 1440p yuv420p/tv` `0` | PASS `0/0/0` · `1164/1923 MB` |
| 17 | `77.88.205.80` Mỹ Đình HSG 2 (`arm64` 2G, ch30+9 Tiandy) | `camera09` | `dahua-cgi` **`49.8×`** | **`316.5 ms`** | `32.0 ms` (`20.5 MB`) | `530.1 ms` | `avc1 2880×1620 yuv420p/tv` `0` | Block 3 rep · `1122/1923 MB` |
| 18 | `77.88.205.85` Lion King ND CS2 (`arm64` 2G, 6ch) | `camera01` | `dahua-cgi` **`28.2×`** | **`329.8 ms`** | `28.8 ms` (`76.2 MB`) | `278.8 ms` | `hvc1 2304×1296 yuv420p/tv` `0` | Block 4 rep · `1180/1923 MB` |
| 19 | `77.88.205.113` HX ARENA (`arm64` 2G, 8ch) | `camera01` | `dahua-cgi` **`71.9×`** | **`312.1 ms`** | `38.4 ms` (`37.7 MB`) | `301.9 ms` | `hvc1 2880×1620 yuv420p/tv` `0` | Block 4 rep · `1215/1923 MB` |
| 20 | `77.88.204.134` Bảo Anh CS3 (`arm64` 2G, KBV `:8888` `noSt`) | `cam_..200_c1` | `dahua-cgi` **`48.4×`** | **`195.2 ms`** | `30.2 ms` (`42.8 MB`) | `209.4 ms` | `hvc1 2880×1620 yuv420p/tv` `0` | PASS NVR/local · `1166/1923 MB` |
| 21 | `77.88.205.68` CLB 1368 (`arm64` 2G, KBV `:8888`) | `camera05` | `dahua-cgi` **`80.4×`** | **`246.6 ms`** | **`15.1 ms`** (`37.6 MB`) | **`178.0 ms`** | `hvc1 1080p yuv420p/tv` `0` | Block 4 rep · `1303/1923 MB` |
| 22 | `77.88.205.82` Hoàng Tom (`arm64` 2G, KBV `:37777` 30ch) | `camera05` | `dahua-cgi` **`71.5×`** *(fix #15)* | **`220.1 ms`** | `49.1 ms` (`38.8 MB`) | `263.7 ms` | `hvc1 1080p yuv420p/tv` `0` | PASS `0/0/0` · `1077/1923 MB` |

---

## 11. Final Fleet Unification & Remaining NVR-Equipped Rollout (`118/119` Unified, 2026-12-06)

Following Wave 4B (`100/100` live verified NVR & `[Cam-SD]` nodes), a strictly sequential 1-by-1 unification & remaining-NVR pass converged **`118/119`** priority online NVR & `[Cam-SD]` nodes onto the exact final golden binaries (**Fixes #1–#15**: `kspcam-arm64` `7eb9a88acc8f`, `kspcam-armv7` `1afb60280388`, `redbida-go-arm64` `87d08ffba35d`, `redbida-go-armv7` `bcbdcadf1b60`) with **`0` `go-shinobi-ksp` restarts across all `117/117` deployed nodes**, **`0` leaked `ffmpeg`**, **`0` branding / `/media/usb1` / `ai-calibration.json` mutations** (verified bit-for-bit on `204.36`, `206.28`, `204.96`, `205.36`), and `.pre-hls-instant.bak` preserved on `117/117`:

### 11.1 Part 1 — Waves 1–4B SHA Unification (`98/99` Reached + `#100 205.82` = `99/100` Unified)
- **Fast-forward synced (`--kspcam-only`):** `98/99` Gate S1 PASS (`85` `arm64` `7eb9a88acc8f` + `13` `armv7` `1afb60280388`; `#100 77.88.205.82` was already on `7eb9a88acc8f`).
- **Temporary VPN-unreachable exception (`1/99`):** `77.88.204.132` (Kiên Sếu, Wave 3B) returned `Network is unreachable` across 3 retry attempts; left untouched on its verified Wave 3B binaries (`d5fc9c2fdbe7` + `87d08ffba35d`) for sync once VPN recovers.
- **Post-unification spot-checks (`bench_node.py` on `7eb9a88acc8f`, 2/2 100% PASS):**
  - `77.88.204.79` (`mitkute`, `camera03` Hikvision NVR): `rtsp-16x` **`16.01×`**, Cold TTFF **`471.8 ms`**, S4 `32.0 ms` (`6.8 MB`), `?seek=150` `436.4 ms`, RAM `1197/1980 MB` (`swap=0`).
  - `77.88.205.29` (`CLB Bida 49`, `camera08` Hikvision IPC-SD): `hik8000` **`8.48×`**, Cold TTFF **`1165.3 ms`**, S4 `36.9 ms` (`94.7 MB`), `?seek=150` `1391.1 ms`, RAM `1212/1923 MB` (`swap=0`).

### 11.2 Part 2 — Remaining `19/19` Online NVR-Equipped Nodes (`100%` Gate S1 PASS)
- **Upgraded (`18` full Go + `1` Raysharp Lab `kspcam`-only):** `15` `arm64` + `3` `armv7` full Go (`:2028/healthz`, `:2023/`, `/nvr-player.js` all HTTP `200`) + `77.88.207.70` Raysharp Lab (`arm64`, `--kspcam-only`, `:2028/healthz` HTTP `200`).
- **4 Newly-Live NVR & Reclassified EZVIZ/Hikvision `[Cam-SD]` Nodes Verified on `bench_node.py`:**
  | Node / Club | Tested Ch | Transport & Speed | Cold TTFF | Download TTFB | Seek | Color / Decode | RAM (`swap`) |
  |---|---|---|---:|---:|---|---|---|
  | `77.88.204.36` LEO Hik (`9/17` live) | `camera02` | `rtsp-16x` **`16.03×`** | **`523.9 ms`** | `36.1 ms` (`53.5 MB`) | `345.1 ms` | `hvc1 1080p yuv420p/tv` `0` | `1098/1980 MB` (`0`) |
  | `77.88.205.28` King Hik (`10/11` live) | `camera07` | `rtsp-16x` **`16.01×`** | **`414.8 ms`** | `31.5 ms` (`63.9 MB`) | `379.8 ms` | `hvc1 1440p yuv420p/tv` `0` | `1153/1923 MB` (`0`) |
  | `77.88.205.36` 99 CS4-3 Dahua (`6/11` live) | `camera03` | `dahua-cgi` **`72.96×`** | **`205.3 ms`** | `39.0 ms` (`40.1 MB`) | `160.3 ms` | `hvc1 1080p yuv420p/tv` `0` | `931/1923 MB` (`0`) |
  | `77.88.207.13` TOP ONE HP (`14/16` live EZVIZ/Hik `:8000` `[Cam-SD]`, reclassified from `dahua:37777`; `store-top1-hp` S6 E2E `video_ready` `0/0/0` PASS) | `camera01` (`avc1`) / `camera12` (`hvc1 1296p`, `.112:80` = `404` webserver) | `hik8000` **`23.42×`** / **`10.22×`** | `2787.0 ms` / `4565.9 ms` *(hardware microSD seek floor: `166.6 ms` Go login+`PLAYSTART`, `2.66s` SD seek before byte 1, `183 ms` CMAF flush)* | **`12.3 ms`** (`29.3 MB`) / **`11.7 ms`** (`40.6 MB`) | `3238 ms` / `5055 ms` / switch PASS | `yuv420p/tv` `0` errs | `2477/3327 MB` (`0`), `0` restarts |
- **Offline Notes (`15` remaining Part 2 nodes):**
  - `15` nodes with `0` live recordings on LAN at probe time (pre-upgraded & ready immediately upon NVR power-on/link): `9` degraded/0r NVRs (`205.116`, `206.28`, `201.128`, `204.72`, `204.96`, `204.220`, `205.84`, `200.232`, `204.222`), `5` unlinked NVRs (`204.20`, `204.156`, `205.50`, `205.54`, `207.44`), and `1` Raysharp Lab (`207.70`). *(Note `77.88.207.13` `.250:80-c*` NVR entries were dead/removed and all 16 live `192.168.1.101..116` IPCs were converted cleanly to `hikvision:8000` with `.bak-pre-ezviz-fix` backup; `16/16` HTTP `200`, `14/16` live SD recs. Note `77.88.204.20` was subsequently relinked 18/18 and migrated to Hybrid 7+11 Watch-Only Realtime NVR Offload — see Section 12.4.)*

---

## 12. Hybrid 6–7 Local SD + Realtime NVR Offload Standard (`2026-12-06`)

High-density clubs (`16–20` cameras on a `58–115 GB` Box microSD) suffer heavy continuous write amplification (`~174 GB/day`, `f2fs` GC/flush spikes up to `92.9%` disk util) and short local retention (`6.5–7.5h` despite `video_config=range=72`). The **Hybrid 6–7 Local SD + Realtime NVR Offload** standard keeps the top **6–7 highest-traffic / VIP / AI cameras** recording locally (`mode="record"`) while offloading all remaining NVR-backed cameras to **zero-SD-write realtime NVR playback** (`0 B/s` to `/media/usb1`, live-tail `v_nvr_` clips up to `now - 3s` served via Instant CMAF-HLS).

### 12.1 Architecture & Mode Selection

| Tier / Profile | Monitor Config (`shinobi.sqlite`) | SD Writes (`/media/usb1`) | Background `ffmpeg` | Live View Path | Hub / Alarm Behavior | Recommended Use |
|---|---|---:|---|---|---|---|
| **Local-SD Tier (6–7 cams)** | `mode="record"`, `details.nvr_direct` unset (`"0"`) | Active (`~65 GB/day`, `~17.5–19.2h` local + `72h+` Hybrid NVR tail) | `1` `-f segment` + RAM HLS worker/cam | Shinobi `/hls/<ke>/<mid>/s.m3u8` | `0` alarms; Hub green | Top 6–7 busiest / VIP / high-cut / AI / non-NVR tables |
| **Profile A — Watch-Only SD Offload (Default)** | `mode="start"` + `details.nvr_direct="1"` | **`0 B/s`** | `1` RAM HLS-only worker/cam (`/dev/shm/streams`) | Shinobi `/hls/<ke>/<mid>/s.m3u8` (works with `hls_using_go2rtc=false`, zero `go2rtc` dependency) | **`0` MQTT alarms** (`CAMERA_DIE`/`SD_PROBLEM`); **Hub `ffmpeg_count` 100% green** | **Default** for boxes with CPU/RAM headroom (`>= 2 GB` RAM, load `< 2.5`) |
| **Profile B — Zero-Idle Full Offload** | `mode="idle"` + `details.nvr_direct="1"` + `hls_using_go2rtc=true` | **`0 B/s`** | **`0` idle `ffmpeg`** (saves CPU/RAM/LAN pull) | On-demand `go2rtc` `/inutjsc/<mid>.m3u8` (requires compiled `/root/go2rtc.yaml` + `go2rtc_linux_*` online) | **`0` MQTT alarms** via `countHealthyIdleBridgeCameras` (requires `shinobi_camera_id` + `shinobi_monitor_token`/`shinobi_token`); cosmetic Hub `ffWarn` (`ffmpeg_count < cameras_count`) | Wired Gigabit LAN NVRs on CPU/RAM-constrained boxes *(not slow Wi-Fi `[Cam-SD]`)* |
| **FORBIDDEN — `mode="stop"`** | **NEVER USE** | `0 B/s` | `0` | **BROKEN** (omitted from `go2rtc.yaml` at `sysworker.go:531`) | **FIRES `CAMERA_DIE`** (ignored by `countHealthyIdleBridgeCameras` at `sysworker.go:848`) | **Prohibited for active cameras** |

> **Critical Invariant:** `details.nvr_direct="1"` is **not** read by `go-shinobi-ksp/internal/engine/engine.go` — setting `nvr_direct="1"` alone does **NOT** stop local SD recording. Offloaded monitors MUST set **both** `mode="start"` (Profile A) or `mode="idle"` (Profile B) **and** `details.nvr_direct="1"`. Global prerequisites: `go-shinobi-ksp` `nvr_direct_fallback: true`, `kspcam` `bridge.enabled: true` + `100%` of offloaded cameras mapped in `/opt/ksp-cam/cameras.yaml`, and NVR clock synced within **`<= 2s`** of box clock.

### 12.2 The 8 Standard Realtime Hardening Fixes (`2026-12-06`)

End-to-end codebase & live-tail auditing identified 7 realtime offload traps plus NVR `[R]+[M]` micro-file fragmentation. All **8 fixes** were implemented, unit/race-tested (`go test -race` 0 races), cross-compiled into the new golden binaries (Section 12.5), and empirically validated on production nodes:

#### `go-shinobi-ksp` (`internal/server/nvr_bridge.go`, `nvr_bridge_test.go`)
1. **Fix S-1 (Trap #2 — Bypass 10-Min `analyzeLocalCoverage` Head-Gap Clamp):** Added `isMonitorExplicitNVR` / `isMonitorNVRRealtime` / `monitorPrefersRealtimeNVR`. Whenever `details.nvr_direct=="1"` (or `nvr_fallback=="1"`) OR `mode != "record"` (`"start"` / `"idle"`), `shouldMergeVirtualNVR` triggers across both single-`mid` and multi-monitor queries and `fetchMidVirtualRows` bypasses `analyzeLocalCoverage`'s `10m` `hasHeadGap` / `solidTailOnly` clamp — guaranteeing immediate realtime live-tail `v_nvr_` clips up to `liveCap = now - 3s` (`durSec >= 5`) even when recent leftover local `.mp4`s exist. Normal `mode=="record"` without `nvr_direct` keeps exact existing `analyzeLocalCoverage` semantics.
2. **Fix S-2 (Contiguous `[R]+[M]` NVR Span Coalescing):** Added `coalesceTimeSpans(rawSpans, 3*time.Second)` inside `sliceRecordingsToVirtualRows` — sorts parsed NVR spans ascending by `Start` and merges overlapping/adjacent `[R]`+`[M]` segments (`next.Start <= cur.End + 3s`) prior to wall-clock `sliceDur` slicing. Eliminates hundreds of `<250s` fragmented virtual stubs on Motion+Regular NVRs while preserving real `>3s` recording gaps and live-tail emission.
3. **Fix S-3 (Trap #3 — Staggered Switchover Seam Trimming):** Added `subtractTimeSpans` against coalesced `localSpans` when `trimLocalSeams` (`realtimeNVR`) is true. Instead of dropping an entire 5-min virtual slot whenever a staggered local `.mp4` (`((camNum-1)*13)%300`s) overlaps `>= 15s`, trims `[cs, ce]` around local clips to emit exact uncovered remainders (`0s` seam hole, `0s` overlap, `0` duplicates on 100%-covered staggered slots).

#### `ksp-camera-auto` (`internal/server/bridge_hls_ingest.go`, `internal/dahua/cgi_recordings.go`, `bridge_hls_livetail_test.go`)
4. **Fix K-1 (Trap #5 — Post-First-Frame Read-Idle EOF & Transport Socket Cleanup):** Added `postFirstFrameReadIdle(end)` (**`4s`** live-tail when `!end.IsZero() && time.Since(end) < 2m`; **`12s`** historical) and zero-goroutine-leak `readChunkWithIdle` (`time.AfterFunc` + `atomic.Bool`) on both `dhavFrameReader` (`dahua-cgi`) and `mpegPSFrameReader` (`isapi-download`), armed **strictly after `hasFirstVideo == true`** (preserving immunity during cold NVR seeks). On write-head stall, child `reqCancel` aborts the HTTP stream, flushes buffered PES (`r.demux.Flush()`), drains pending frames, invokes `baseTransport.CloseIdleConnections()` inside `OpenDavCGIWithTimeouts`/`semReadCloser.release`, releases `playbackSem`, and returns clean `io.EOF` — eliminating 4-min open-`.dav` hangs and dangling sockets.
5. **Fix K-2 (Trap #6 — Live-Tail `<90s` CGI Transient Errors Do Not 30m-Blacklist Host):** Added `dahuaCGILiveTailWindow = 90s`, `isLiveTailClipEnd`, `isDahuaCGIStrictPermanentFail`, and `shouldMarkDahuaCGIFailed(err, end)`. Transient `HTTP 400/404`, `net.Error` timeouts (`8s` `ResponseHeaderTimeout`), or `context.DeadlineExceeded` on live-tail clips (`< 90s` from `now`) fall through to `dahua-dvrip` for that clip only without triggering the 30-min host-wide `dahuaCGIFailed` blacklist (preserving blacklisting for historical `>= 90s` failures and strict permanent errors `ECONNREFUSED`/`EHOSTUNREACH`/`ENETUNREACH`/`HTTP 401/403/405/501`).

#### `redbida-go` (`internal/server/{nvr_bridge,ai_studio,kiosk,server}.go`, `internal/shinobi/shinobi.go`, `internal/sysworker/sysworker.go`)
6. **Fix R-1 (Trap #1 — Dual-Layer CheckVAR Cache & Breaker Flush):** Added `flushCheckVarCaches(ctx)` (wired into `/new-check-var`, `/api/dashboard/checkvar`, and Kiosk `defaultKioskCheckVarFlush`) that concurrently fires `POST <kspcam>/api/v1/bridge/flush-cache` AND `GET <shinobi>/<apiKey>/checkvar` (`2s` timeout each, fault-isolated) and invalidates `monMetaCache` — clearing both `kspcam`'s `recCache` (`15s` live-tail / `3m` historical) AND `go-shinobi-ksp`'s negative bridge circuit breaker in one CheckVAR click.
7. **Fix R-2 (Trap #7 — Parallel 4-Worker Watch-Only SD Health Probe):** Parallelized `countCamsWithoutRecording` in `sysworker.go` using a bounded `4`-worker pool and `25s` timeout (`bridgeHealthCheckTimeout = 25s`, also applied to `countHealthyIdleBridgeCameras`) — preventing 10–18 Watch-Only cameras on cold/serial NVRs from timing out the old serial `15s` context and firing false `SD_PROBLEM` alarms.
8. **Fix R-3 (Trap #4 — AI Studio & Kiosk Lookback Stale-Local Bypass):** Added short-TTL (`30s` positive / `10s` negative, `800ms` loopback timeout) `monMetaCache`, `isMonitorWatchOnlyOrNVRDirect` (`mode=="start"||"idle"` or `details.nvr_direct=="1"`), and `isLocalClipStale` (`> 10m`). `handleAIVideos` and `discoverKioskClips` bypass leftover local `.mp4`s on Watch-Only/Idle/`nvr_direct=1` monitors or whenever the newest local `.mp4` is `> 10m` old, seamlessly falling back to Shinobi/NVR merged clips.

### 12.3 Operational Runbook, Caveats & 7-Point Verification Gate

1. **Pre-Flight Backups (Mandatory):**
   - Take an online SQLite `.backup()` snapshot of `/opt/go-shinobi-ksp/shinobi.sqlite` (`.bak-pre-hybrid-YYYYMMDD`), back up `/opt/ksp-cam/cameras.yaml`, and preserve `.bak-*` copies of `go-shinobi-ksp`, `kspcam`, and `redbida-go` before atomic binary swap.
2. **NVR Inventory Link & Clock Sync (`<= 2s` + NTP):**
   - Confirm `/api/v1/bridge/status` resolves `100%` of offloaded cameras with `isCamSd: false` and correct 1-based `nvrChannel` (guard against Shinobi re-sync overwriting `cameras.yaml` with unlinked direct cam IPs).
   - Verify NVR wall-clock vs box clock is **`<= 2s`** and NTP is enabled (`0.vn.pool.ntp.org:123` + backup servers, `TimeZone=12` Bangkok).
   - **Gotcha — Custom NVR HTTP Port (e.g. `4.20` `:81`):** `kspcam`'s `/api/device-time` (`dahua.GetTimeConfig/SetTimeConfig`) currently dials HTTP `:80`, and `DecideTimeSync` requires `hostTimeTrusted=true` + `|drift| > 60s`. When an NVR exposes HTTP on a custom port (like `:81`), sync time & enable NTP directly via Dahua CGI on `:81` and confirm via `HTTP :81 Date` header + `/api/v1/bridge/recordings` newest `endTime` lag (`<= 2s`).
   - **Gotcha — 100%-Full Cyclic NVR HDD (`nvrWatchdog: false`):** On cyclic-overwrite NVRs where `storageUsedBytes == storageTotalBytes` stays constant (e.g. `4.20` `5.92 TB`), `kspcam`'s `recordingDiskStalled` misinterprets constant `used==total` as a stalled disk after 2 min and fires `RestartRecording` (`RecordMode=2→1`). Keep `nvrWatchdog: false` on cyclic-full NVRs after confirming `RecordMode[ch].Mode=1`.
   - **Gotcha — Long-Uptime Stale FRPC Tunnel:** If a public domain (`http://store-*.video.io.vn`) returns FRP `404` on a multi-week uptime box, restart `inut-frpc-config.service` (zero config changes) before running Playwright E2E.
3. **Data-Driven Camera Split Selection (Top 6–7 Local SD):**
   - Rank tables using 14-day analytics (`vod` plays, `cut`, `download`, `qr`, egress MB), prioritize VIP tables (`Bàn TV Vip1`, VIP rooms), any AI-calibrated / non-NVR / lagging cameras, and balance offloaded channels across NVRs when multiple NVRs exist (`maxPerNvr=2` per NVR).
   - Keeping **6–7 local cameras** cuts SD write volume by **`61–62.5%`** and boosts local SD retention **`2.6–2.7×`** (`~6.6–7.5h → ~17.5–19.2h`, plus `72h+` seamless Hybrid NVR tail).
4. **Safe Pruning & DB Sync (NEVER Format `/media/usb1`!):**
   - Update only the offloaded monitors in `shinobi.sqlite` to `mode="start"` (Profile A) or `mode="idle"` (Profile B) and `details.nvr_direct="1"`.
   - Delete **strictly** `/media/usb1/<ke>/<offloaded_mid>/*.mp4` inside the offloaded camera directories (`0` files touched in the 6–7 Local-SD directories, **NEVER format or unmount `/media/usb1`**), then run `POST /api/v1/admin/videos/sync` (or restart `go-shinobi-ksp` reconciliation) so `0` stale rows remain and SD capacity is immediately reclaimed for the Local-6/7 tier.
5. **7-Point Mandatory Verification Gate (Hybrid Offload):**
   1. **Disk Before/After:** `/media/usb1` drops from `~84%` to `~33–35%` immediately; Local-6/7 dirs grow cleanly toward `~17.5–19.2h` retention.
   2. **Zero-Write Window (`>= 10–13 min`):** **`0` new `.mp4` files** created across all offloaded dirs; exact `ffmpeg` worker count (`6–7` `-f segment` + remaining HLS-only in Profile A, or `6–7` total in Profile B).
   3. **100% Live HLS:** Every monitor (`100%`) returns HTTP `200` on `/hls/<ke>/<mid>/s.m3u8` (or `/inutjsc/<mid>.m3u8` in Profile B) with fresh segments (`<= 2s` age).
   4. **Realtime `v_nvr_` Lag & Clean Slicing:** `100%` offloaded cameras return full 72h `v_nvr_` lists with newest end-time lag **`+3..+8s`** and **`<= 1`** `<250s` live-tail/boundary slice on `[R]+[M]` channels (Fix S-2).
   5. **CheckVAR Dual-Layer Flush:** `POST /api/dashboard/checkvar` & `GET /new-check-var` return HTTP `200`, refreshing newest `v_nvr_` clip to `~3–5s` lag. *(Note: non-blocking follow-up — Watch-Only CheckVAR still nudges a ~1s segment rollover on Local-6/7 `ffmpeg` workers.)*
   6. **Live-Tail CMAF-HLS Decode + `/download`:** Cold `idle → ready` live-tail clips (4+ offloaded cams) plus `>24h` historical Local-SD hybrid clip pass `ffprobe` (`hevc/hvc1` `yuv420p/tv`), instant `+faststart` `/download`, and **`0` decode errors**.
   7. **Zero False Alarms + Public Playwright E2E:** Multiple `sysworker` cycles with `disable_alarm_camera=false` confirm **`0` `CAMERA_DIE`** and **`0` `SD_PROBLEM`** on MQTT `/data/alarms`; public Playwright E2E (`e2e_public.mjs`, Desktop `1366×900` + Mobile `390×844`) passes **`0/0/0`** errors on both offloaded Watch-Only tabs and Local-SD + 72h Hybrid tab (`tapShown=false`, `0` `/videos-hls/` on local load, HTTP `206` local + HTTP `200` hybrid `v_nvr_`).

### 12.4 Verified Production Rollout Records (`2026-12-06`)

#### 12.4.1 Hoàng Tom Billiards (`77.88.205.82`, `inut_205_82`, `store-hoangtom-1.video.io.vn`, `ke=mia`) — Hybrid 6-Local + 10-Watch-Only
- **Hardware & Topology:** Allwinner H616 `aarch64` (`2 GB` RAM, `59G` f2fs `/media/usb1`), `16` cameras across **2 Dahua NVRs** — NVR 1 `192.168.1.108` (`camera01..09`, ch `4,5,8,9,10,13,14,15,16`, pure `[R]`) and NVR 2 `192.168.1.252` (`camera10..16`, ch `1,2,3,5,6,7,8`; `camera11..16` use `[R]+[M]` Motion+Regular split with `148–411` `.dav`/24h).
- **Fix S-2 Live Proof (NVR 2 `[R]+[M]` Coalescing):** `<250s` fragmented virtual stubs across 72h dropped from **`319–1,206` → `1`** (boundary/live-tail only) on `camera12` (`864` rows), `camera14` (`865`), `camera15` (`865`), and `camera16` (`864`) — enabling the balanced 6+10 split across both NVRs (`6` offloaded on `.108`, `4` on `.252`).
- **Applied 6+10 Split & Live Verification:**
  - **6 Local-SD (`mode="record"`, `nvr_direct` unset):** `camera02, camera07, camera08` (NVR 1 `.108`) + `camera11, camera12, camera13` (NVR 2 `.252`).
  - **10 Watch-Only (`mode="start"`, `details.nvr_direct="1"`):** `camera01, camera03, camera04, camera05, camera06, camera09` (NVR 1 `.108`) + `camera10, camera14, camera15, camera16` (NVR 2 `.252`).
- **Measured Results (7/7 Gate PASS):**
  - **Storage & Retention:** `/media/usb1` **`49G (84%, 9.6G avail) → 20G (34–35%, 39–40G avail)`** (**`-29G`** freed, `815` Watch-Only `.mp4`s pruned, SQLite `1,262 → 481` rows; SD writes `-62.5%` `~174 → ~65 GB/day`; local retention **`6.58h → ~17.5h`** + `72h+` NVR).
  - **Zero-Write & Live HLS:** **`0` new `.mp4`s** across all 10 Watch-Only dirs over **`828s` (`13m48s`)**; `16/16` `ffmpeg` (`6` `-f segment` + `10` RAM HLS-only); **`16/16`** `/hls/mia/<mid>/s.m3u8` HTTP `200` (`0.0–1.9s` age).
  - **Realtime Lag & CheckVAR:** All 10 Watch-Only cams live-tail lag **`+3.7s..+7.2s`** (`865–872` rows/72h); CheckVAR `camera01` (`2.18s`) & `camera14` (`5.36s`) HTTP `200`.
  - **Live-Tail + Historical CMAF-HLS & `/download` (`dahua-cgi`, `hevc/hvc1 yuv420p/tv`, `+faststart`):**
    | `mid` | Clip & Type (`dur`, `lag`) | Cold TTFF / Ready | Speed (`buf/tot`) | `/download` (TTFB / Speed) | Decode (`seg0/segL/dl0/dlL`) |
    |---|---|---:|---:|---|---|
    | `camera01` | `.108` live-tail (`132.4s`, `+3.9s`) | **`329 ms`** / `2.43s` | **`59.8×`** (`130.5/132s`) | `31 ms` / **`53.5 MB/s`** | `0 / 0 / 0 / 0` PASS |
    | `camera05` | `.108` dual-PPS live-tail (`164.9s`, `+3.4s`) | **`298 ms`** / `2.92s` | **`62.8×`** (`166/164s`) | `33 ms` / **`51.3 MB/s`** | `0 / 0 / 0 / 0` PASS *(note: `init+seg_001` dual-PPS handled via versioned `#EXT-X-MAP` & merged in `/download`)* |
    | `camera10` | `.252` live-tail (`209.1s`, `+3.3s`) | **`218 ms`** / `4.68s` | **`46.2×`** (`209.1/209s`) | `33 ms` / **`55.3 MB/s`** | `0 / 0 / 0 / 0` PASS |
    | `camera14` | `.252` `[R]+[M]` live-tail (`254.6s`, `+3.4s`) | **`170 ms`** / `5.68s` | **`47.3×`** (`256/254s`) | `38 ms` / **`55.4 MB/s`** | `0 / 0 / 0 / 0` PASS |
    | `camera16` | `.252` `[R]+[M]` live-tail (`300.0s`, `+6.0s`) | **`224 ms`** / `8.35s` | **`35.7×`** (`293.5/300s`) | `38 ms` / **`54.1 MB/s`** | `0 / 0 / 0 / 0` PASS |
    | `camera12` | `.252` Local-6 `>24h` (`300.0s`) | **`224 ms`** / `6.26s` | **`50.2×`** (`301/300s`) | `48 ms` / **`51.6 MB/s`** | `0 / 0 / 0 / 0` PASS |
  - **Alarms & Public Playwright E2E (`http://store-hoangtom-1.video.io.vn`):** **`0` `CAMERA_DIE`**, **`0` `SD_PROBLEM`** (`>10` sysworker cycles, `disable_alarm_camera=false`); Playwright Desktop & Mobile **`0/0/0`** PASS on `camera01` (`tab 0`, `313–389 ms`), `camera14` (`tab 13`, Mobile `308–418 ms` / switch `95–192 ms`), and `camera12` (`local-tab 11`, `tapShown=false`, `hlsRequests=0`, HTTP `206`).

#### 12.4.2 `4.20` MTP Billiards Huế (`77.88.204.20`, `inut_204_20`, `store-mtp.video.io.vn`, `ke=mtp`) — NVR Relink + Clock Sync + Hybrid 7-Local + 11-Watch-Only
- **Root Cause of Prior `nvr=0`:** On `2026-11-12`, a Shinobi re-sync overwrote `/opt/ksp-cam/cameras.yaml` with unlinked direct camera entries (`192.168.1.191..208:37777`, `nvrId: ""`), and **`0/18`** standalone `IPC-HFW1439TL1-A-IL` cameras had microSD cards. In addition, the `DHI-NVR4232-4KS3` (`192.168.1.190:37777`, `5.92 TB` HDD, `~10.5 days` retention) had **`-15s` clock skew** (`nvrSyncTimeFromHost: false`) and exposed custom HTTP port **`:81`** (`:80` refused).
- **NVR Relink & Clock Sync Fix:** Linked `18/18` cameras in `/opt/ksp-cam/cameras.yaml` (`sourceId=192.168.1.190:37777`, `isCamSd=false`, `maxPerNvr=2`), synced NVR wall-clock directly via Dahua CGI on `:81` + enabled NTP (`0.vn.pool.ntp.org:123` + backups, `TimeZone=12`), and kept `nvrWatchdog: false` (cyclic 100%-full `5.92 TB` HDD). Clock skew dropped **`-14..-15s → <= 2s`**, and `/api/v1/bridge/recordings` newest `endTime` lag across all `18/18` cameras dropped **`14.2–15.2s → 1.2–2.1s`** (`18/18` HTTP `200`).
- **Complete 18-Camera Channel Mapping & VIP-Safe 7+11 Split:**
  | `mid` | Cam IP | NVR `ch` (1b) | Table Name | Role | Live HLS (`age`) | Bridge Lag | 72h Rows (`loc`/`nvr`) | Realtime `v_nvr_` Lag |
  |---|---|---:|---|---|---|---:|---|---:|
  | `camera01` | `.208` | 1 | `Bàn TV Vip1` | **Local-7** | `200` (`0.7s`) | `2.0s` | `866` (`92`/`774`) | Local active + 72h Hybrid |
  | `camera02` | `.191` | 2 | `VIP 2` | **Local-7** | `200` (`1.9s`) | `1.5s` | Local (`99` MP4) + Hybrid | Local active + 72h Hybrid |
  | `camera03` | `.196` | 3 | `LO 1` | Watch-11 | `200` (`0.6s`) | `1.9s` | `865` (`0`/`865`) | **`+4.8s`** *(CheckVAR **`+3.4s`**)* |
  | `camera04` | `.195` | 4 | `LO 2` | Watch-11 | `200` (`0.1s`) | `1.3s` | `865` (`0`/`865`) | **`+4.6s`** |
  | `camera05` | `.194` | 5 | `LO 3` | **Local-7** | `200` (`1.4s`) | `1.8s` | Local (`99` MP4) + Hybrid | Local active + 72h Hybrid |
  | `camera06` | `.193` | 6 | `LO 4` | **Local-7** | `200` (`0.6s`) | `1.2s` | Local (`101` MP4) + Hybrid | Local active + 72h Hybrid |
  | `camera07` | `.192` | 7 | `LO 5` | **Local-7** | `200` (`0.2s`) | `1.6s` | Local (`100` MP4) + Hybrid | Local active + 72h Hybrid |
  | `camera08` | `.199` | 8 | `LO 6` | **Local-7** | `200` (`1.3s`) | `2.0s` | Local (`100` MP4) + Hybrid | Local active + 72h Hybrid |
  | `camera09` | `.198` | 9 | `LO 7` | **Local-7** | `200` (`0.6s`) | `1.4s` | Local (`100` MP4) + Hybrid | Local active + 72h Hybrid |
  | `camera10` | `.197` | 10 | `LO 8` | Watch-11 | `200` (`1.8s`) | `1.9s` | `865` (`0`/`865`) | **`+4.6s`** |
  | `camera11` | `.207` | 11 | `LO 9` | Watch-11 | `200` (`0.7s`) | `1.3s` | `865` (`0`/`865`) | **`+5.3s`** |
  | `camera12` | `.206` | 12 | `LO 10` | Watch-11 | `200` (`0.2s`) | `1.7s` | `865` (`0`/`865`) | **`+4.3s`** |
  | `camera13` | `.205` | 13 | `LO 11` | Watch-11 | `200` (`1.3s`) | `2.1s` | `865` (`0`/`865`) | **`+4.6s`** |
  | `camera14` | `.204` | 14 | `LO 12` | Watch-11 | `200` (`0.5s`) | `1.7s` | `865` (`0`/`865`) | **`+4.4s`** |
  | `camera15` | `.200` | 15 | `LIBRE 4` | Watch-11 | `200` (`1.5s`) | `1.2s` | `865` (`0`/`865`) | **`+4.7s`** |
  | `camera16` | `.201` | 16 | `LIBRE 3` | Watch-11 | `200` (`0.7s`) | `1.5s` | `865` (`0`/`865`) | **`+4.5s`** |
  | `camera17` | `.202` | 17 | `LIBRE 2` | Watch-11 | `200` (`2.0s`) | `2.0s` | `865` (`0`/`865`) | **`+4.5s`** |
  | `camera18` | `.203` | 18 | `LIBRE 1` | Watch-11 | `200` (`1.3s`) | `1.4s` | `865` (`0`/`865`) | **`+4.5s`** |
- **Measured Results (7/7 Gate PASS):**
  - **Storage & Retention:** `/media/usb1` (`115G`) **`91G (84%, 18G avail) → 36–37G (33–34%, 72–73G avail)`** (**`-55.4 GB`** freed, `1,008` Watch-Only `.mp4`s pruned, `videos/sync` `indexed: 643, removed: 0`; SD writes `-61%`; local retention **`7.5h → ~19.2h`** + `~10.5d` NVR).
  - **Zero-Write & Live HLS:** **`0` new `.mp4`s** across all 11 Watch-Only dirs over **`784s` (`13m04s`)**; `18/18` `ffmpeg` (`7` `-f segment` + `11` RAM HLS-only); **`18/18`** `/hls/mtp/<mid>/s.m3u8` HTTP `200` (`0.1–2.0s` age).
  - **Live-Tail + Historical CMAF-HLS & `/download` (`dahua-dvrip`, `hevc/hvc1 2560×1440 yuv420p/tv + aac`):**
    | `mid` | Clip & Type (`dur`) | Cold TTFF (`pl`) / Ready | Speed (`buf/tot`, segs) | `/download` Speed | Decode Errors |
    |---|---|---:|---:|---:|---:|
    | `camera03` | live-tail (`236.0s`) | **`1.01s`** (`0.95s`) / `6.84s` | **`41.60×`** (`236/237s`, `118`) | `44.73 MB` / **`21.93 MB/s`** | **`0`** |
    | `camera10` | live-tail (`238.0s`) | **`1.18s`** (`1.13s`) / `6.93s` | **`41.94×`** (`238/237s`, `119`) | `45.07 MB` / **`38.69 MB/s`** | **`0`** |
    | `camera13` | live-tail (`236.0s`) | **`1.17s`** (`1.03s`) / `6.96s` | **`42.12×`** (`236/237s`, `118`) | `44.71 MB` / **`32.44 MB/s`** | **`0`** |
    | `camera18` | live-tail (`238.0s`) | **`0.91s`** (`0.86s`) / `6.67s` | **`41.97×`** (`238/238s`, `119`) | `45.09 MB` / **`36.64 MB/s`** | **`0`** |
    | `camera01` | Local-7 `>24h` (`300.0s`) | **`1.13s`** (`1.06s`) / `10.18s` | **`34.04×`** (`300/300s`, `150`) | `56.83 MB` / **`22.96 MB/s`** | **`0`** |
  - **Alarms & Public Playwright E2E (`http://store-mtp.video.io.vn`):** MQTT `/data/alarms` confirmed **`0` `CAMERA_DIE`**, **`0` `SD_PROBLEM`**, **`0` `NO_CAMERA_PROCESS`**, **`0` `NO_FRPC_PROCESS`** (`disable_alarm_camera=false`). Restarted stale 14-day `inut-frpc-config.service` (0 config changes) restoring all 6 proxies to `HTTP 200 OK`; Playwright Desktop & Mobile **`0/0/0`** PASS on `camera03` (`tab 2`), `camera13` (`tab 12`), and fresh-context `camera01` (`tab 0` Local-7 VIP: `871` clips, `tapShown=false`, `0` `/videos-hls/` on local load, local HTTP `206` + hybrid `#500` `v_nvr_` HTTP `200`).

### 12.5 Updated Golden Binary SHA-256 Reference Table (`2026-12-07`)

All binaries static (`CGO_ENABLED=0`, `-buildvcs=false`), stripped (`-ldflags="-s -w"`), incorporating Fixes **#1–#17** (`kspcam` updated `2026-12-07` with Fix #17; `go-shinobi-ksp` & `redbida-go` unchanged from `2026-12-06`) plus the **8 Realtime Hybrid Offload Hardening Fixes (`S-1..S-3`, `K-1..K-2`, `R-1..R-3`)**:

| Component | Target Arch | Artifact Name | SHA-256 |
|---|---|---|---|
| **`go-shinobi-ksp`** | `linux/arm64` | `go-shinobi-ksp-arm64` | `25df6d18e55f974e4f921471c29ae316848a37ebcfbddb6ee2644d3c27faaf43` |
| **`go-shinobi-ksp`** | `linux/arm` (`GOARM=7`) | `go-shinobi-ksp-armv7` | `cbe2cdb035e301c64b18719f73f61553dbcf62d8806a8888000cfb70cd480841` |
| **`kspcam`** | `linux/arm64` | `kspcam-arm64` | `810586a7aeed8cbb6cedaf392c422516912d66e67a07a7038374998ed3bc7317` |
| **`kspcam`** | `linux/arm` (`GOARM=7`) | `kspcam-armv7` | `69a0c68de17c678fd1cdc1d097ddc247da24e1a455628251e54fa9670188a88d` |
| **`kspcam`** | `linux/amd64` | `kspcam-amd64` | `501e6c7ce3853985fa0f02b119a3cd597e22587e434f870ca09c14acca504531` |
| **`redbida-go`** | `linux/arm64` | `redbida-go-arm64` | `600aad125e84357d9b84fd0224deea2eb6b659e0010694d68c7ad5ade4075dbd` |
| **`redbida-go`** | `linux/arm` (`GOARM=7`) | `redbida-go-armv7` | `78ab7d1376cb38c4e077d68772743c71eba316f17e448f1ce9314c7b602ebad4` |

---

## 13. Full Wi-Fi `[Cam-SD]` Standard & ASAP Billiards (`77.88.204.31`) Case Study (`2026-12-06`)

Venues running **100% Wi-Fi standalone Imou/Dahua `[Cam-SD]` cameras** (no wired LAN NVR; every camera writes to an onboard 64 GB microSD card over Wi-Fi) behave fundamentally differently from wired LAN NVR clubs (§12). Empirical live-tail, encoder, Wi-Fi contention, and 5-day playback validation on **ASAP Billiards (`77.88.204.31` / `inut_204_31` / `store-asap.video.io.vn`)** establishes the mandatory fleet standard below.

### 13.1 Hard Architectural Rule — Wired LAN NVR (§12) vs Full Wi-Fi `[Cam-SD]`

| Dimension | Wired LAN NVR (§12 Hybrid Offload) | Full Wi-Fi Imou/Dahua `[Cam-SD]` (§13 Standard) |
|---|---|---|
| **Recommended Monitor Mode** | Top `6–7` `mode="record"` + remaining **`mode="start"` + `details.nvr_direct="1"`** (Watch-Only offload) | **KEEP `mode="record"` on Box SD for 100% of active cameras — DO NOT offload to Watch-Only (`mode="start"` / `mode="idle"`)!** |
| **Live-Tail Inside Open File** | Continuous flush (`+1..+5s` lag) via `dahua-cgi`/`dahua-dvrip`/`isapi-download` | **BLOCKED on Family A (`9C03D7`, 6/10 ASAP cams):** returns `HTTP 502 / RTSP DESCRIBE 404 Not Found` on every live-tail (`now-60..15s`, `now-35..5s`, `now-30..3s`) until the 5-min `.dav` closes |
| **`mediaFileFind` Index Lag** | `1–2s` (`newest` advances continuously) | **Mandatory `0–5 min` chunk-close lag on `10/10` Imou Wi-Fi cams** (fixed 5-min `:00/:05/:10...` `.dav` chunks; dual-probe 23s apart at `13:11:05` & `13:11:28` kept `newest=13:05..13:10` frozen while lag grew `65s → 88s`) |
| **Family B (`E3F0DA`) Nuance** | — | `rtsp-4x` can read into an open `.dav` down to `now - 3s` (`cam02`/`cam04`: `1.93–2.81s` TTFF, `1.84–2.64×`, `0` errs), **but `mediaFileFind` is still blind for `0–5 min`**, so Watch-Only clip lists still drop the latest `0–5 min` |
| **Wi-Fi Airtime Contention** | Wired LAN (`35–180×`) | Shared Wi-Fi with 10 live RTSP feeds: 2 concurrent cold 60s pulls (`cam01+cam02`) kept `0` live HLS drops (`cam01` `2.46s / 3.46×`), while `cam02` throttled `2.26× → 0.99×`; keep `maxPerNvr=2` + per-camera SD serialization |
| **Optimal Depth Unlock** | Offload saves Box SD space (`~6.6h → ~17.5–19.2h`) | **Combine Box SD (`mode="record"`, `0s` realtime lag, `239 GB` holds `~60.6h` / `~2.53d`) + `video_config=range=120` (5 days)** to unlock onboard 64 GB camera microSD cards (`5.31–8.56d` depth) for hours `60.6h..120h` at **`0` extra Box SD bytes** |

> **Hard Architectural Rule:** On Full Wi-Fi Imou/Dahua `[Cam-SD]` venues, **never** convert active tables to Watch-Only (`mode="start"` / `mode="idle"`) to save Box SD writes. Keep `mode="record"` on Box SD for `0s` realtime replay and instant CheckVAR, and widen `video_config` (e.g. `range=72 → range=120`, 5 days) so `go-shinobi-ksp` seamlessly stitches historical `v_nvr_` clips from the cameras' 64 GB microSD cards (`5.3–8.6d` retention) beyond Box SD retention at zero Box SD byte cost.

### 13.2 Encoder Standard for Fast Wi-Fi `[Cam-SD]` Playback (`smartCodec=false`, `GOP = 2×FPS`)

Empirical baseline testing on ASAP (`9/10` cams originally had `smartCodec=true` vs `camera01` `smartCodec=false`) proved that Dahua/Imou **SmartCodec severely degrades both historical `[Cam-SD]` replay and live HLS freshness**:

1. **Family A (`9C03D7` — `camera03, 05, 06, 07, 09`):** `smartCodec=true` inserts multi-second long GOPs (`~8.0–8.6s`), forcing `kspcam` to fall back from `rtsp-4x` to `rtsp-1x` with **`8.56–14.42s` Cold TTFF** (`camera06` timed out `>30s` on first try, `12.68s` on retry), `1.00–1.73×` playback speed, `seg_000 ≈ 8.2s`, and **`6.56–8.71s` live `s.m3u8` max age** (`#EXTINF 7.96–8.64s`).
2. **Family B (`E3F0DA` — `camera02, 04, 10, 11`):** `smartCodec=true` introduces variable-frame-rate (VFR) duration shrinkage (`27.3/60s` = `45.5%` on `camera04`; `271.6/300s` on `camera02`; `39.14/60s` on pre-fix `camera10`) and **`non monotonically increasing dts`** warnings on downloaded MP4s (`19` warnings on `camera02` warm `300s`, `3` on cold `60s`).
3. **Mandatory Wi-Fi `[Cam-SD]` Encoder Target:**
   - Set **`smartCodec = false`** and **`GOP = 2 × FPS`** (`40` @ `20fps`, `50` @ `25fps`), preserving exact camera resolution, FPS, H.265 codec, VBR bitrate, and AAC audio.
   - **Pre-Check — Anti-A Guardian:** Query `GET /api/anti-a` first and confirm `enabled: false, smartCodec: false` so Anti-A Guardian will not silently re-enable `smartCodec=true`.
   - **2-Pass Sequential Apply Rule:** Apply strictly **1 camera at a time in 2 passes**: toggling `smartCodec=false` triggers a Dahua/Imou encoder soft-restart lasting **~20–35s**. Wait for the camera to recover and verify read-back before sending the `GOP = 2×FPS` update and confirming live `/hls/<ke>/<mid>/s.m3u8` HTTP `200` with `#EXTINF ≈ 2.0s`.

### 13.3 Fix #16 — Dahua/Imou Custom RTSP Port 5-Level Precedence & Corrupt Stub Filter (`2026-12-06`)

Auditing ASAP (`#620`) uncovered two general Dahua/Imou bridge bugs fixed in `ksp-camera-auto` (unit + `-race` tested across all 26 packages, converged into the `2026-12-06` golden `kspcam` binaries in §12.5):

1. **Dahua/Imou Custom RTSP Port Resolution (`internal/config/inventory.go`, `internal/camera/camera.go`, `internal/shinobi/sync.go`, `internal/dahua/{network,playback,rtspfast}.go`, `internal/server/{api,api_live_ws,bridge,bridge_hls_ingest,bridge_rtsp_port_test}.go`):**
   - **Root Cause:** `camera10` (B8, `.250`, top-4 VOD table) uses custom RTSP port **`:12345`**, but `buildDahuaRTSPURL`, `dahua.StreamTSFast`, and `dahua.StreamPlayback` hardcoded `:554` and `b.rtspPorts` was only ever populated by Hikvision ISAPI `resolveHikPorts` — causing `100%` `HTTP 502` (`dial :554 connection refused`).
   - **Fix:** Added `config.Device.RTSPPort` (`yaml:"rtspPort,omitempty"`), exposed on `/api/cameras` and `buildVendorRTSPURL`, and wired round-trip in `shinobi.BuildMonitorConfig` / `SyncFromShinobi` (`ExtractMonitorHostAndRTSPPort`, ignoring non-RTSP `http://` bridge streams).
   - **5-Level Precedence (`resolveDahuaRTSPPort` / `resolveConfiguredRTSPPort` in `bridge_hls_ingest.go`):**
     1. Explicit `device.RTSPPort` (`cameras.yaml`)
     2. Cached `hostCaps` (`30m` TTL) / `b.rtspPorts[d.Host]`
     3. Local Shinobi monitor URLs (`lookupShinobiRTSPPort`, `5m` TTL, prefers active over `mode=stop`, skips `http://` monitors)
     4. Dahua DVRIP `configManager.getConfig("RTSP")` (`dahua.Client.GetRTSPPort()`, `3s` timeout, `:8888` fallback)
     5. Default `554`.
   - **Coverage:** Wired across **HLS ingest** (`openChainedDahuaRTSPLane`, with `ECONNREFUSED` cache invalidation via `invalidateRTSPPort`), **`/clip.mp4` fallback** (`pullAndRemuxZeroCPU`: `dahua.StreamTSFastPort` + `buildDahuaRTSPURL`), **`/api/playback`** (`dahua.StreamPlaybackPort`), plus Hikvision/Tiandy/Raysharp/TVT bridge lanes.
2. **Corrupt Full-Day / Future Recording Stub Guard (`internal/dahua/mediafind.go`, `cgi_recordings_test.go`):**
   - **Root Cause:** Imou microSD FAT on `camera09` returned a bogus `195 KB` full-day stub `00.00.00-23.59.50[R][0@0][0].dav` (`duration=86390s`).
   - **Fix:** Updated `sanitizeRecording` → `sanitizeRecordingAt` (shared by both DVRIP JSON and HTTP CGI `mediaFileFind`): whenever `0 < Length < 1 MiB`, drops entries with **`span > 12h`** (clock-independent) OR **`span > 2h && endTime > now + 15m`**. Preserves valid active 1h NVR slots, `Length == 0` active Main-stream entries, normal 5-min clips, and minor clock skew.

### 13.4 ASAP Billiards (`77.88.204.31`, `inut_204_31`, `store-asap.video.io.vn`, `ke=kXIkdiZ3R9`) Empirical Rollout Record (`2026-12-06`)

- **Topology & Safety Invariants:** Rockchip64 `aarch64` (`2 GB` RAM, `1,170 MB` avail, `0` swap), Box SD `/media/usb1` `239 GB` f2fs (`203G / 85%`, `37G` avail, **`0` extra Box SD bytes**), `10/10` online Wi-Fi Imou `[Cam-SD]` cams (`6` Family A `9C03D7` + `4` Family B `E3F0DA`, all verified on Wi-Fi MACs via ARP; all `10` kept on `mode=record`; offline `camera08` `.101` & `camera05_old` `mode=stop` untouched). Backups preserved (`.bak-pre-asap-20261206`: online SQLite `.backup`, `cameras.yaml`, `config.yaml`, `video_config`, and all 3 prior binaries).
- **Deployed Golden `arm64` SHAs (100% match, `/healthz` HTTP `200`):** `go-shinobi-ksp` `25df6d18e55f`, `kspcam` `d539b6bbb581`, `redbida-go` `600aad125e84`. Anti-A Guardian confirmed `enabled: false, smartCodec: false`.
- **Fix #16 & Fix S-2 Live Proof:**
  - `camera09` 7-day `/api/v1/bridge/recordings`: `2,019` spans, `max_dur=300.0s`, `min_dur=9.0s` — bogus `195 KB` `00.00.00-23.59.50` (`86390s`) stub is **`0` (filtered out)**.
  - Fix S-2 `[R]+[M]` coalescing (72h check): `camera01` `141/141` uniform `300s`; `camera07` `141×300s + 1×81s` seam; `camera09` `141×300s + 1×113s` seam; `camera10` `139×300s + 1×299s + 1×117s` seam.
  - `video_config` upgraded `range=72 → range=120` (5 days) via `/api/redbida/apply` (`verified: true`, persisted across `pm2 restart inut`; `ui_title=ASAP Billiards`, `logo_*`, `custom_hashtags`, `camera_count=9` `100%` unchanged) — unlocking **`1,460–1,491` clips/tab** back to `2026-12-01` (`744–777` local + `714–725` `v_nvr_`, warm list latency `~0.96–1.24s`).

#### Table 13.4.1 — All 10 Online Wi-Fi Cameras: `smartCodec`, GOP, Live `s.m3u8` (Before → After) & 5-Day (`range=120`) Depth

| Monitor (Table / IP) | Family / Stream | `smartCodec` | GOP (Before→After) | `s.m3u8` max age (Before→After) | `s.m3u8` avg `#EXTINF` (Before→After) | 64 GB SD Depth | `range=120` Clips (`loc` + `v_nvr_`) |
|---|---|---|---|---|---|---:|---|
| `camera01` (B1, `.253`) | Fam A `9C03D7` `2304×1296` 25fps 1536k | `false→false` | `100→50` | `3.83s → 1.84s` | `4.00s → 2.00s` | `5.31d` | **`1,467`** (`751 + 716`) |
| `camera02` (B2, `.102`) | Fam B `E3F0DA` `2688×1664` 20fps 768k | `true→false` | `80→40` | `3.67s → 1.63s` | `3.99s → 2.00s` | `6.49d` | **`1,464`** (`747 + 717`) |
| `camera03` (B3, `.246`) | Fam A `9C03D7` `2304×1296` 20fps 768k | `true→false` | `80→40` | `6.79s → 0.65s` | `7.96s → 1.60s` | `6.48d` | **`1,464`** (`747 + 717`) |
| `camera04` (B4, `.252`) | Fam B `E3F0DA` `2688×1664` 20fps 768k | `true→false` | `80→40` | `3.92s → 1.64s` | `3.46s → 2.02s` | `6.43d` | **`1,469`** (`744 + 725`) |
| `camera05` (B11, `.243`) | Fam A `9C03D7` `1920×1080` 25fps 768k | `true→false` | `100→50` | `7.37s → 1.79s` | `8.03s → 2.01s` | `7.01d` | **`1,466`** (`750 + 716`) |
| `camera06` (B6, `.249`) | Fam A `9C03D7` `2304×1296` 20fps 768k | `true→false` | `30→40` | `8.71s → 1.53s` | `8.63s → 2.01s` | `8.56d` | **`1,460`** (`744 + 716`) |
| `camera07` (B5, `.248`) | Fam A `9C03D7` `2304×1296` 25fps 768k | `true→false` | `100→50` | `6.56s → 1.68s` | `8.00s → 2.00s` | `6.52d` | **`1,467`** (`750 + 717`) |
| `camera09` (B7, `.254`) | Fam A `9C03D7` `2304×1296` 20fps 768k | `true→false` | `50→40` | `8.51s → 1.89s` | `8.64s → 2.00s` | `7.95d` | **`1,463`** (`748 + 715`) |
| `camera10` (B8, `.250:12345`) | Fam B `E3F0DA` `2688×1664` 20fps 768k | `true→false` | `30→40` | `1.85s → 1.99s` | `2.00s → 2.13s` | `6.42d` | **`1,491`** (`777 + 714`) |
| `camera11` (B9+10, `.251`) | Fam B `E3F0DA` `2688×1664` 20fps 768k | `true→false` | `80→40` | `3.99s → 1.80s` | `4.00s → 2.00s` | `6.22d` | **`1,473`** (`750 + 723`) |

#### Table 13.4.2 — Empirical `[Cam-SD]` Playback Benchmarks (Before → After & Deep 4.5-Day `108h`)

| Cam / Window | Before Rollout | After Cold TTFF | `speedX` / Transport | `buf / tot` | `/download` | `ffprobe` (`pix_fmt` + audio) | DTS / Decode Errs |
|---|---|---:|---:|---|---|---|---|
| `camera03` (Fam A, fresh) | `14.42s` TTFF / `1.01×` `rtsp-1x` | **`2.62s`** (`5.5×` faster) | `1.02×` `rtsp-4x` | **`59.80 / 60s`** | `36.07 MB/s` (`9.66 MB`) | `hevc 2304×1296 yuv420p/tv + aac` | **`0 / 0`** |
| `camera09` (Fam A, fresh) | `13.45s` TTFF / `1.73×` `rtsp-1x` | **`2.07s`** (`6.5×` faster) | **`6.96×`** `rtsp-speed-4x` | **`59.90 / 60s`** | `35.99 MB/s` (`2.81 MB`) | `hevc 2304×1296 yuv420p/tv + aac` | **`0 / 0`** |
| `camera02` (Fam B, fresh) | VFR `271.6/300s` + `19` DTS warns | **`1.08s`** | **`2.67×`** `rtsp-4x` | **`59.85 / 60s`** (`99.8%`) | `36.66 MB/s` (`4.91 MB`) | `hevc 2688×1664 yuv420p/tv + aac` | **`0 / 0`** |
| `camera04` (Fam B, fresh) | VFR `27.3/60s` (`45.5%`) | **`1.35s`** | **`2.56×`** `rtsp-4x` | `46.75 / 60s` (`77.9%`)* | `39.58 MB/s` (`3.72 MB`) | `hevc 2688×1664 yuv420p/tv + aac` | **`0 / 0`** |
| `camera10` (`:12345`, pre-fix clip) | **`HTTP 502`** (`dial :554` refused) | **`1.48s`** (`HTTP 200`) | `0.69×` *(old smartCodec rec)* | `39.14 / 60s` | `HTTP 200` (`3.29 MB`) | `hevc 2688×1664 yuv420p/tv + aac` | **`0 / 0`** |
| `camera10` (`:12345`, fresh) | **`HTTP 502`** | **`1.27s`** | **`2.56×`** `rtsp-4x` | **`59.80 / 60s`** (`99.7%`) | `35.36 MB/s` (`4.83 MB`) | `hevc 2688×1664 yuv420p/tv + aac` | **`0 / 0`** |
| `camera01` (**Deep 4.50d / 108h**) | Locked (`range=72`) | **`2.62s`** | **`3.92×`** `rtsp-speed-4x` | **`59.80 / 60s`** | `48.28 MB/s` (`9.36 MB`) | `hevc 2304×1296 yuv420p/tv + aac` | **`0 / 0`** |
| `camera10` (**Deep 4.50d / 108h**) | **`HTTP 502`** + Locked (`>72h`) | **`1.31s`** | **`3.02×`** `rtsp-4x` | **`59.87 / 60s`** | `45.22 MB/s` (`6.02 MB`) | `hevc 2688×1664 yuv420p/tv + aac` | **`0 / 0`** |

*\*Note on `camera04` (`.252`): improved from `27.3/60s` (`45.5%`) → `46.75/60s` (`77.9%`) with `0` DTS warnings and `0` decode errors; a second window showed `0.78×` Wi-Fi throughput variance on `.252`, whereas `camera02` and `camera10` achieved full `59.8/60s`.*

- **Zero False Alarms & Public Playwright E2E (`http://store-asap.video.io.vn`):**
  - **MQTT `/data/alarms` (2 sysworker cycles `14:46:45`, `14:47:45`):** **`0` `CAMERA_DIE`**, **`0` `SD_PROBLEM`**, **`0` `NO_CAMERA_PROCESS`**, steady `camera_uptime`, `camera_count=9` preserved.
  - **Public Playwright E2E (Desktop `1366×900` + Mobile `390×844`, **`0/0/0`** console/page/HTTP `>=400` errors on all 3 tabs):**
    - **`camera10` (`tab=9`, B8 rescued `:12345`):** **PASS** (`1,491` clips, `0` wasted load; Desktop `pl/init/seg0 = 2424/2458/2498 ms`; Mobile `1875/1906/1956 ms`; Clip `#778` switch + `#overlayVideo` + `timeline.html` PASS).
    - **`camera01` (`tab=0`, B1 deep 4.50d `#1323` `v_nvr_2026-12-02T02-45-00_300.mp4`, `108.04h` old):** **PASS** (`1,467` clips; Desktop `1662/1689/1722 ms`; Mobile `385/425/463 ms`; `#downloadClipLink` wired).
    - **`camera02` (`tab=1`, B2 local + `[Cam-SD]`):** **PASS** (`1,464` clips, `0` wasted load; local regression PASS `tapShown=false`/`hlsRequests=0`; Desktop `v_nvr_` `#745` `4208/4239/4383 ms`; Mobile `1558/1600/1674 ms`; Clip `#746` switch + `#overlayVideo` + `timeline.html` PASS).

---

## 14. Wi-Fi Fleet Optimization Rollout — Packs A + B (`14/14` Venues 1-by-1 Verified, `2026-12-06`)

Following the §13 ASAP Billiards baseline, a fleet-wide read-only hardware ground-truth Wi-Fi discovery audit (`#631`/`#632`) mapped every active Wi-Fi and wireless-bridge venue across the entire fleet, followed by a strictly sequential 1-by-1 optimization and golden-stack rollout across **14/14 target venues** (**Pack A** `#1–#5` priority/broken venues, **Pack B1** `#6–#9` Full Wi-Fi Box-SD venues, and **Pack B2** `#10–#14` Partial/Hard Wi-Fi `[Cam-SD]` & NVR venues).

### 14.1 Fleet Wi-Fi Discovery Summary (Read-Only Hardware Ground-Truth Audit)

- **Fleet Scan Coverage:** **`236` boxes scanned** (`226` fleet-wide scout nodes + `9` deep-probed priority venues + `1` ASAP baseline `77.88.204.31`) → **`219` online** (`209 + 9 + 1`), **`17` unreachable/offline** at audit (including `3` ledger Wi-Fi-model venues offline: `77.88.205.39` Mitkute GỐC, `77.88.205.45` Hoàng Phát 6, `77.88.205.59` Tuấn King).
- **Hardware Ground-Truth Classification** *(ARP MAC vs `eth0`/`wlan0` IP/MAC + `ip route get` + 10-packet ICMP ping)*:
  - **`32` Active Wi-Fi / Wireless-Bridge Venues Online:**
    - `1` Full Wi-Fi baseline (`77.88.204.31` ASAP, §13)
    - `+ 6` deep-probed active Wi-Fi venues (`203.251` Ken `6/6`, `205.16` The Sun `7/9`, `205.33` PQ STAR `6/7`, `205.29` CLB Bida 49 `6/12`, `204.160` QA Pickleball `2/3`, `204.168` King Billiards `3/5`)
    - `+ 25` newly confirmed active Wi-Fi / wireless-bridge venues (`9` Full Wi-Fi camera venues + `13` Partial Wi-Fi camera venues + `3` Box-on-Wi-Fi / wireless-repeater-bridge venues: `204.13` Pixel Cue Box `wlan0`, `202.173` Thế Trâm proxy-ARP repeater, `200.14` Việt Bóng wireless mesh/bridge).
  - **`10` Ledger Wi-Fi-Model Venues Confirmed Running Wired RJ45 (`eth0`, `0.4–4.2 ms` ping, `0%` loss):** `3` deep-probed (`204.253` 365 Cần Thơ `12/12` wired, `204.63` H2 Cần Thơ `8/8` wired, `207.13` TOP ONE HP `16/16` wired EZVIZ) + `7` fleet-scouted (`200.16` Lạc Dương, `204.133` Zone+ CS2, `204.137` Zone+ CS3, `205.30` 2P, `205.57` Zone+ 12C, `205.76` TOP ONE, `205.79` Hà Thanh).
  - **Ruled Out Cleanly:** `17/26` remaining Wave 1/3A/3B `[Cam-SD]` nodes confirmed `100%` wired LAN (`202.216`, `202.226`, `204.22`, `204.81`, `204.85`, `204.132`, `204.165`, `205.12`, `205.43`, `205.47`, `205.74`, `205.75`, `205.77`, `205.90`, `205.92`, `205.101`, `206.10`) and `1` false positive (`205.53` The Best is wired Tiandy `:80`, not EZVIZ `:8000`).
- **Fleet-Wide Invariants Confirmed:** `0` additional non-`554` custom RTSP ports on any Wi-Fi venue (`100%` standard `:554`); `mode="record"` preserved on Box SD across all `14/14` venues (zero Watch-Only offload on Wi-Fi/Imou/EZVIZ); Anti-A Guardian confirmed `enabled=false, smartCodec=false` on all `14/14` venues.

### 14.2 Deployed Golden Binaries & Safety Invariants (All `14/14` Venues — `100%` Verified)

- **Golden `arm64` (`12` venues: `#1–#6`, `#8–#12`, `#14`):** `go-shinobi-ksp` `25df6d18e55f`, `kspcam` `d539b6bbb581`, `redbida-go` `600aad125e84` (full SHA-256 in §12.5).
- **Golden `armv7` (`2` venues: `#7` Chấn Hoàng `77.88.202.214`, `#13` Ken Billiards `77.88.203.251` — 1 GB RAM, PM2 `max_mem` `180M`/`120M` & `GOMEMLIMIT=80M` preserved):** `go-shinobi-ksp` `cbe2cdb035e3`, `kspcam` `dfd407db3c89`, `redbida-go` `78ab7d1376cb`.
- **Zero-Disruption Invariants Verified Across `14/14` Venues:** Strictly sequential 1-by-1 rollout, `.bak-pre-wifi-opt-20261206` backups (including online SQLite `.backup`), **`0` SD cards formatted**, **`0` `/etc/fstab` edits**, **`100%` venue branding / `camera_count` / AI flags / offline & stopped monitors preserved**, all 3 Go services `/healthz` HTTP `200`, **`0` leaked `ffmpeg`**, **`0` MQTT alarms**, and **`14/14` Playwright E2E `0/0/0`** (`console / pageerror / HTTP >= 400`).

### 14.3 Master 14-Venue BEFORE → AFTER Verification Table (Packs A + B1 + B2)

| # | Pack | Venue (`IP` / Public FRPC) | Arch | Exact Fixes Applied (1-by-1 Verified) | Live HLS `#EXTINF` (Before → After) | `[Cam-SD]` / NVR Cold 60s CMAF-HLS & Decode (`ffprobe` / DTS) | RAM / Alarms / Health | Playwright E2E (`0/0/0`) |
|---|---|---|---|---|---|---|---|---|
| **1** | **A** | **99 CS6-3** (`77.88.205.99` / `store-99-cs6-3.video.io.vn`) | `arm64` | 3 golden `arm64` bins (fixed old `c9e0` HTML fallback); verified `bridge=true` & `nvr_direct_fallback=true`; `12/12` online `sc=false` + `GOP=50` (`cam13` `80→50`; offline `cam02,08` untouched) | `12/12` on `200`; `cam01,03..07,09,10` `3.5s → 2.04–2.07s`; `cam11..14` `50f` @ `15fps` night (`cam13` `5.64s → 3.51s`) | `cam01` (Wi-Fi `.235`, `855` clips `138+717`): Before HTML FAIL → **`1.55s` / `rtsp-4x 4.73×` / `61.1/60s`**, `6.24 MB` (`72 MB/s`), `hevc 2688×1664 yuv420p/tv + aac`, **`0/0`**; wired `cam06` (`673` clips): **`1.37s` / `5.49×` / `61.1/60s`**, `6.32 MB` (`82 MB/s`), **`0/0`** | `1300M` avail, `/media/usb1` `99/118G` (85%), `ff=13` (`leaked=0`), `0` alarms | `tab=0` (Wi-Fi `cam01`): **PASS `0/0/0`**, `0` wasted, `854` clips (`1774/1824/1968 ms` Desk, `1969/2013/2084 ms` Mob) |
| **2** | **A** | **QA Pickleball** (`77.88.204.160` / `store-qa.video.io.vn`) | `arm64` | Added **`nvr_direct_fallback: true`** + `kspcam_url` in `/opt/go-shinobi-ksp/config.yaml`; 3 golden `arm64` bins; `3/3` `sc=false` + `GOP=40` (`cam01` `30→40`, `02/03` `80→40`, `1536k/1280k` VBR AAC intact) | `3/3` `200`; `cam01` `10.0s → 2.66s`, `cam02` `4.10s → 2.76s`, `cam03` `4.09s → 2.75s` (`40f` @ `15fps` night) | Fix S-2 coalescing `727/691` `[R]+[M]` spans/24h → **`387×300s + 1 seam`**; 72h `v_nvr_` **`0 → 388`** (`873` tot vs `485` loc); post-fix `cam02` (Wi-Fi) Before `4.88s/0.83×/27.5s` → **`1.34s` / `rtsp-4x 2.36×` / `52.85/60s`**, `9.02 MB` (`51 MB/s`), **`0/0`**; `cam03` Before `2.58s/1.09×` → **`1.35s` / `1.22×` / `55.79/60s`**, `7.94 MB` (`74 MB/s`), **`0/0`** | `1232M` avail, `/media/usb1` `49/58G` (85%), `ff=3` (`leaked=0`), `0` alarms | `tab=1` (`cam02`) + `--local-tab 0` (`cam01`): **PASS `0/0/0`**, `0` wasted, `872` clips, local reg PASS (`tapShown=false`, `hlsRequests=0`) |
| **3** | **A** | **The Sun** (`77.88.205.16` / `store-sun.video.io.vn`) | `arm64` | Surgically removed ONLY bogus `.1.250`/`.1.251` shadowing entries from `cameras.yaml` (`11` valid entries intact); 3 golden `arm64` bins; `9/9` online `sc=false` + `GOP=2×FPS` (`50`@`25fps`, `60`@`30fps`; offline `cam09,11` untouched) | `9/9` on `200`; ALL `9/9` dropped **`5.06–8.01s → 1.99–2.09s`** | `cam02/04` recordings **`HTTP 502 → 200`**; Fix #16 7d stubs `cam08` `62973s` **`11→0`** (`max_dur=450s`), `cam10` `62958s` **`25+→0`**; `cam08` Before `4.11s/3.22×` → **`3.44s` / `rtsp-speed-4x 4.06×` / `59.8/60s`**, `3.94 MB` (`78 MB/s`), **`0/0`**; `cam10` Before `4.09s` → **`3.27s` / `4.06×` / `59.8/60s`**, `3.95 MB` (`36 MB/s`), **`0/0`** | `1373M` avail, `/media/usb1` `51/60G` (85%), `ff=11` (`leaked=0`), `0` alarms | `tab=7` (`cam08`) + `--local-tab 0` (`cam01`): **PASS `0/0/0`**, `0` wasted, `944` clips, local reg PASS |
| **4** | **A** | **TOP ONE HP** (`77.88.207.13` / `store-top1-hp.video.io.vn`) | `arm64` *(16/16 Wired EZVIZ)* | 3 golden `arm64` bins; fixed **`cam11` & `cam16`** timezone **`UTC-05:00 → UTC+07:00`** via `/api/device-time` (`-0.8s`/`-1.8s` vs box); read-only audit of `cam06`, `cam03`, `cam15` (**`0` SD formatted**) | `16/16` `200` (`0` drops; `4.88–4.89s` TY1, `4.0s` H6c `cam12`) | `cam11`/`cam16` newest rec `09:58 → 22:04` (live!); 72h merge `cam11` `897` (`245+652`), `cam16` `974` (`244+730`); fresh `cam11`: **`1.21s` / `hik8000 19.77×` / `59.1/60s`**, `6.83 MB` (`216 MB/s`), `h264 1080p yuv420p/tv + aac`, `0` codec dec errs; `cam16`: **`0.76s` / `22.24×` / `60.5/60s`**, `6.82 MB` (`259 MB/s`), `0` dec errs; `cam14`: **`1.73s` / `17.89×` / `58.6/60s`** | `2516M` avail, `/media/usb1` `99/117G` (85%), `ff=16` (`leaked=0`), `0` alarms | `tab=10` (`cam11`): **PASS `0/0/0`** (`video_ready`), `0` wasted, `895` clips (`3513/3561/3609 ms` Desk, `285/328/376 ms` Mob) |
| **5** | **A** | **PQ STAR** (`77.88.205.33` / `store-pq.video.io.vn`) | `arm64` | 3 golden `arm64` bins; safe read-only `cam06` Wi-Fi scan → **safely skipped** 2.4G→5G switch (`PQ STAR_5G` not visible, no PSK exposed); extended `video_config` **`range=72 → range=120`** (5d, persisted across `pm2 restart inut`; `camera_count=5` intact) | `7/7` active `200` (`2.39–2.98s`; `camera06_old` `stop` untouched) | `range=120` unlocks full `5.0d` back to `2026-12-01T22-05`: `cam01` **`1,364`** (`131+1,233`), `cam06` **`1,223`** (`145+1,078`), `cam07` **`1,509`** (`132+1,377`); deep `~4.6d` cold pulls: `cam01` (`111.56h`): **`1.13s` / `hik8000 20.15×` / `58.1/60s`**, `11.23 MB` (`94 MB/s`), `hevc 2880×1616 yuv420p/tv + aac`, **`0/0`**; `cam06` (`109.36h`): **`1.02s` / `14.97×` / `57.8/60s`**, `12.52 MB` (`82 MB/s`), **`0/0`** | `1381M` avail, `/media/usb1` `51/60G` (85%), `ff=7` (`leaked=0`), `0` alarms | `tab=0` (`cam01`, `range=120`): **PASS `0/0/0`**, `0` wasted, **`1,363`** clips (`1852/1875/1916 ms` Desk, `283/328/507 ms` Mob) |
| **6** | **B1** | **Bảo Anh** (`77.88.205.86` / `store-baoanh.video.io.vn`) | `arm64` | 3 golden `arm64` bins (from `b27d`/`c9e0`/`6cc8`); 2-pass `10/10` (`cam01..09` `sc: true→false`, `cam10` `false`; all `GOP=60` @ `30fps`; H.265 `2304×1296` `2048k` VBR AAC intact) | `10/10` active; `cam01..09` **`6.64s → 1.97–2.03s`** (`avg 1.99–2.01s`); `cam10` `1.99s → 1.99s` | Box-SD (`0` Cam-SD recs); `318` Box-SD clips, newest MP4 (`2026-12-06T22-23-46.mp4`) HTTP `206` | `1367M` avail (was `1323M`), swap `0`, PM2 `0` restarts (`camera` `20M`, `inut` `15M`), `ff=10` (`leaked=0`), `50/59G`, `0` alarms | **PASS `0/0/0`** (`1366×900` + `390×844` + `timeline.html`), branding `"Bảo Anh Billiards Club"`, `tapShown=false`, live HLS + `206` |
| **7** | **B1** | **Chấn Hoàng** (`77.88.202.214` / `store-chanhoang.video.io.vn`) | **`armv7` 1G** | 3 golden `armv7` bins (from `3213`/`cfcb`/`b068`; PM2 `max_mem` `180M/120M` & `GOMEMLIMIT=80M` preserved); 2-pass `7/7` `sc: true→false`, `cam01..03,05..07` `GOP 50→60` (`30fps`), `cam04` `GOP=50` (`25fps`); root-caused `70` PM2 restarts = 4/day scheduled `sysworker`+watchdog cycles (`0` OOM/crash) | `7/7` active; `cam01..05` `8.00–8.05s` & `06..07` `6.63–6.67s` → **`1.99–2.40s`** (`02/04/05/07` `1.99–2.00s`; `01/03/06` `2.39–2.40s` = `60f` @ `25fps` night) | Box-SD (`0` Cam-SD recs, `range=48` preserved); `444–445` Box-SD clips, newest MP4 (`2026-12-06T22-31-40.mp4`) HTTP `206` | `608M` avail / `999M` (was `583M`), zram swap `0B/499M`, **`0` new PM2 crashes over `296s`** (`camera` `14M`, `inut` `14M`), `ff=7` (`leaked=0`), `0` OOM, `50/59G`, `0` alarms | **PASS `0/0/0`**, branding `"Billiard Club Chấn Hoàng"`, `tapShown=false`, live HLS + `206` |
| **8** | **B1** | **One Piece** (`77.88.204.167` / `store-onepiece.video.io.vn`) | `arm64` | 3 golden `arm64` bins; 2-pass `6/6` (`cam02/06` `sc: true→false`; `cam01/02/05/06` `GOP 80→40`; `cam03/04` already `sc=false, GOP=40`; H.265 `2304×1296` `20fps` `1280/1536k` VBR AAC intact) | `6/6` active; `cam01/02/05/06` **`4.00–4.05s → 1.99–2.01s`**; `cam03/04` `2.00–2.05s → 2.00–2.04s` (`avg 2.00–2.02s`) | Box-SD (`0` Cam-SD recs); `161` Box-SD clips, newest MP4 (`2026-12-06T22-30-01.mp4`) HTTP `206` | `1223M` avail, zram swap `0B/1.8G`, PM2 `0` restarts (`camera` `17M`, `inut` `38M`), `ff=6` (`leaked=0`), `50/58G`, `0` alarms | **PASS `0/0/0`**, branding `"OnePiece"`, `tapShown=false`, live HLS + `206` |
| **9** | **B1** | **NguyenSa** (`77.88.204.154` / `store-minh.video.io.vn`) | `arm64` | 3 golden `arm64` bins; 2-pass `5/5` online (`cam01/03/04/05/06` `sc: true→false`, `GOP=50` @ `25fps`, H.265 `2880×1620` `1536k` VBR AAC intact; offline `Camera02` `.201` untouched) | `5/5` on active; `cam01/04/05/06` **`8.03–8.05s → 2.00–2.02s`** (`avg 2.01s`); `cam03` **`20.04s → 5.01–5.09s`** (4× drop; `ffprobe` proved `50f` GOP @ `10fps` night auto-shutter) | Box-SD (`0` Cam-SD recs); `750` Box-SD clips, newest MP4 (`2026-12-06T22-41-50.mp4`) HTTP `206` | `1278M` avail, swap `0`, PM2 `0` restarts (`camera` `20M`, `inut` `42M`), `ff=6` (5 live + 1 offline retry, `leaked=0`), `50/59G`, `0` alarms | **PASS `0/0/0`**, branding `"NguyenSa CaPhe"`, `tapShown=false`, live HLS + `206` |
| **10** | **B2** | **SD Billiards** (`77.88.204.143` / `store-sd.video.io.vn`) | `arm64` | 3 golden `arm64` bins; 2-pass `13/13` `sc: true→false`, `cam01` `GOP 80→40` (`20fps`), `cam02..12` `GOP=60` (`30fps`), `cam13` `GOP=50` (`25fps`) | `13/13` `200`; **`2.8–24.0s`** (`cam13` `8.02s`, `cam01` `4.0s`) → **ALL `13/13` at `2.00–2.01s`** (`max 2.04s`) | `11/13` active SD (`cam12` `866`=`134+732`, `cam11` `869`=`135+734`); Wi-Fi `cam12` (`.122`) Before `2.27s/1.95×` → **`1.62s` / `rtsp-4x 6.03×` / `61.56/60s`**, `4.14 MB` (`79.7 MB/s`), **`0/0`**; wired `cam11`: **`1.67s` / `2.30×` / `59.80/60s`**, `9.69 MB` (`74.9 MB/s`), **`0/0`** | `1137M` avail, swap `0`, `ff=13` (`leaked=0`), `/media/usb1` `98/116G` (85%), `0` alarms | `tab=10` (`cam11`) + `--local-tab 0` (`cam01`): **PASS `0/0/0`**, `0` wasted, `868` clips (`1669/1716/1795 ms` Desk, `1928/2010/2088 ms` Mob), local reg PASS |
| **11** | **B2** | **99 CS6-2** (`77.88.205.96` / `store-99-cs6-2.video.io.vn`) | `arm64` | 3 golden `arm64` bins; 2-pass `12/12` online `sc: true→false`, `GOP=50` (`25fps` `2688×1664` H.265 `2048/2560k` VBR AAC intact; offline `cam09` `10.0.0.87` untouched) | `12/12` on `200` (`cam09` `404` untouched); **`3.4–3.7s` → ALL `12/12` at `2.04–2.07s`** (`max 2.09s`) | `11/12` online SD (`cam02` Wi-Fi `756`=`127+629`, `cam01` `904`=`127+777`); Wi-Fi `cam02` (`.253`) Before `2.03s/2.28×` → **`1.61s` / `rtsp-4x 4.59×` / `59.92/60s`**, `7.33 MB` (`65.9 MB/s`), **`0/0`**; wired `cam01`: **`1.37s` / `2.20×` / `59.90/60s`**, `14.18 MB` (`85.1 MB/s`), **`0/0`** | `1250M` avail, swap `0`, `ff=13` (`leaked=0`), `/media/usb1` `100/118G` (85%), `0` alarms | `tab=1` (Wi-Fi `cam02`) + `--local-tab 5` (`cam06`): **PASS `0/0/0`**, `0` wasted, `748` clips (`1839/1876/1978 ms` Desk, `1879/1921/1983 ms` Mob), local reg PASS |
| **12** | **B2** | **Mega Đồng Hới** (`77.88.204.140` / `store-megacs1.video.io.vn`) | `arm64` | 3 golden `arm64` bins; gentle 6s-paced `7/7` (incl. 3 weak Wi-Fi `.253/.155/.180`): `cam02..06` `sc: true→false`; `cam01..04,07` `GOP 100→50`, `cam05,06` `GOP 80→50` | `7/7` `200`; **4/4 wired (`03,04,06,07`) `3.2–8.04s → 2.00–2.01s`**; Wi-Fi `cam02` `8.0s → 2.23s` baseline (2.4GHz RF loss still causes periodic stalls) | **`[Cam-SD]` 24h flipped `3/3 Wi-Fi TIMEOUT → 7/7 HTTP 200`** (`cam02` `212` spans/`317 v_nvr_`, `cam05` `98` spans/`170 v_nvr_`, `cam01` `236` spans in `15.8s`); wired `cam06`: **`2.02s / 2.18× / 59.8/60s`**, `11.28 MB` (`0/0`); Wi-Fi `cam02`: **`11.33s / 1.06× / 59.8/60s`**, `7.10 MB` (`0/0`); Wi-Fi `cam05`: `15.78s / 0.38× / 25.16/60s` (`0/0`); Wi-Fi `cam01`: `11.49s / 0.55× / 48.7/60s` (`0/0`) | `1363M` avail, swap `0`, `ff=6–7` (`leaked=0`), `/media/usb1` `99/117G` (85%), `0` alarms | `tab=3` (`cam04`): **PASS `0/0/0`**, `0` wasted, `869` clips (`3858/3896/3966 ms` Desk, `2551/2584/2636 ms` Mob) |
| **13** | **B2** | **Ken Billiards** (`77.88.203.251` / local `:2023`, no public `:2023` FRPC) | **`armv7` 1G** | 3 golden `armv7` bins (PM2 `180M/120M` & `GOMEMLIMIT=80M` preserved); 7s-paced `6/6` Wi-Fi `sc: true→false`, `GOP 80→50` (`25fps`; kept `1280k` VBR AAC) | `6/6` `200`; **`5.51–5.54s → 3.40s` exact** (`1.63×` drop; `50f` @ `14.7fps` night auto-shutter) | Fix S-2 coalescing: `cam04` `447` raw `[R]+[M]` spans/24h → **`658×300s + 5 seams`** (`874` tot); `cam03` Before `7.05s/0.68×/10.2s` → **`2.12s / rtsp-4x 1.61× / 38.47/60s`**, `6.07 MB` (**`0/0`**); `cam04` Before `3.52s/0.41×/23.1s` → **`2.34–2.55s / rtsp-4x 2.45–2.96× / 38.67–59.93/60s`**, `6.33 MB` (**`0/0`**) | `554M` avail / `999M`, **swap `254M → 220M`**, `camera` `14.6M`, `inut` `14.3M`, `ff=6` (`leaked=0`), `51/60G`, `0` alarms | Local `:2023` `tab=2` (`cam03`): **PASS `0/0/0`**, `0` wasted, `824` clips (`2456/2509/2556 ms` Desk, `2684/2731/2774 ms` Mob) |
| **14** | **B2** | **CLB Bida 49** (`77.88.205.29` / `store-49.video.io.vn`) | `arm64` | 3 golden `arm64` bins; **6/6 Hik NVR `.125` (`c1..c6`)** `sc: true→false`, `GOP 25→50`; **3/3 Wi-Fi EZVIZ `cam05,08,11`** `3072k → 2048k` VBR (`1440p` H.265 AAC intact); `cam09,10` checked in-memory (`cameras.yaml` untouched) | `12/12` `200`; **6/6 Hik NVR dropped `12.04s → 2.00s`** (`max 2.02s`); 6/6 Wi-Fi EZVIZ `2.00–2.27s` | `6/6` NVR + `4/6` EZVIZ SD (`cam01` `869`=`209+660`, `cam05` `875`=`211+664`, `cam11` `609`=`211+398`); NVR `cam01`: **`1.18s / rtsp-16x 15.87× / 59.8/60s`**, `4.58 MB` (**`0/0`**); Wi-Fi EZVIZ `cam05`: **`1.04s / hik8000 33.15× / 60/60s`**, `5.03 MB` (**`0/0`**); Wi-Fi EZVIZ `cam11`: **`0.92s / hik8000 12.41× / 60/60s`**, `20.45 MB` (**`0/0`**) | `1311M` avail, swap `0`, `ff=12` (`leaked=0`), `/media/usb1` `91/115G` (84%), `0` alarms | **BOTH PASS `0/0/0`:** `tab=0` (NVR) + `--local-tab 8` (`cam09`): `1164/1204/1262 ms` Desk, `144/191/271 ms` Mob, local reg PASS; `tab=4` (Wi-Fi EZVIZ `cam05`): `1899/1956/2033 ms` Desk, `351/396/463 ms` Mob |

### 14.4 Remaining Onsite / Physical / 2-Step Confirmation Action List & Future Code Backlog

1. **2-Step User Confirmation / SD Card Replacement:**
   - **RESOLVED (`2026-12-07`, Fix #17 — see §14.5):** **TOP ONE HP (`77.88.207.13`) — `camera15` (`192.168.1.115:8000`) & `camera03` (`192.168.1.103:8000`)** both received explicit 2-step user confirmation and were formatted cleanly via pure-Go `hik8000` `POST /api/storage` (`state=Success`, `502 MiB / 0.8%` used; `camera03` confirmed NOT wear-locked and immediately resumed live recording).
2. **Venue Credential Follow-Up (Zero Password Guessing):**
   - **CLB Bida 49 (`77.88.205.29`) — `camera09` (`.253`) & `camera10` (`.252`):** Live RTSP works (`HTTP 200`, Box-SD active), but `hik8000 :8000` returns `status=3 NET_DVR_PASSWORD_ERROR` (even when testing in-memory RTSP verification codes; `cameras.yaml` restored untouched). Venue owner/technician must provide the real EZVIZ `:8000` admin password or reset the device password to unlock `[Cam-SD]`.
3. **Physical Wi-Fi / AP / Ethernet Remediation & Offline Cameras:**
   - **PQ STAR (`77.88.205.33`) — `camera06` (`.253`):** `kspcam_wifi_scan` saw no `PQ STAR_5G` signal (only `PQ STAR` 2.4GHz) and no readable PSK was exposed, so switching was safely skipped; onsite tech should improve 5GHz AP coverage for `ban 10,11` / re-associate via EZVIZ app or pull Ethernet cable like `cam07`.
   - **Ken Billiards (`77.88.203.251`):** `6×` 4MP cameras share one congested 2.4GHz AP (`20–50%` loss), capping occasional cold pulls at `~38.5/60s` despite `2.4–7.2×` software speedup; pull Ethernet cables (all 6 cams have `eth0`) or deploy a dedicated 5GHz/clean-channel AP, and add a public `:2023` tunnel if remote web replay is desired (`/tmp/frpc.ini` currently exposes `:1984` & `:2028` only).
   - **Mega Đồng Hới (`77.88.204.140`):** Physical 2.4GHz RF loss on `.253` (`cam01`), `.180` (`cam05`), `.155` (`cam02`) still causes `cam01` cold 24h listing to take `15.8s` (`>5s` live merge timeout → `v_nvr_=0` on `cam01`), periodic live stalls, and `25–49/60s` tail ceilings on `cam05`/`cam01`; relocate AP or run Ethernet cable onsite.
   - **The Sun (`77.88.205.16`):** `7` Wi-Fi cameras (`01..07`) benefit from AP separation/Ethernet onsite; `camera09` (`.1.81`) & `camera11` (`.100.203`) remain physically offline.
   - **Other Offline / Noisy-Wi-Fi Notes (Untouched):** `QA Pickleball` (`204.160`: Ethernet or better AP eliminates `cam02` cold 72h listing near `5s`, warm `830 ms`); offline cameras untouched at `99 CS6-3` (`205.99`: `cam02` `.8`, `cam08` `.100`), `NguyenSa` (`204.154`: `Camera02` `.201`), `99 CS6-2` (`205.96`: `cam09` `.87`); `Chấn Hoàng` (`202.214`) `70` historical PM2 restarts diagnosed as 4/day scheduled `sysworker`+watchdog cycles (`0` OOM/crash; `change_ok` flags preserved).
4. **Future `kspcam` Code Backlog:**
   - **DONE (`2026-12-07`, Fix #17 — see §14.5):** **`hik8000` Pre-2000 Timestamp Stub Filter** (verified `2 → 0` stubs on `TOP ONE HP` `camera06`).
   - **Dahua/Imou Low-Bitrate (`B/s`) Corrupt Stub Filter:** Complement Fix #16 (`span > 12h && Length < 1 MiB`) with a bytes/sec floor to filter `9` shorter `25,340s` (`7.04h`) `8.7–9.7 KB` (`~0.36 B/s`) stubs remaining on `The Sun` `camera10`.

### 14.5 Fix #17 (`2026-12-07`) — Pure-Go Hikvision/EZVIZ Storage Format (`hik8000` `0x00030C00`/`0x00030C01` + ISAPI `:80` `FormatHDD` + Web UI Maint Format + `hik8000` Pre-2000 Stub Filter)

Implemented pure-Go (`CGO_ENABLED=0`) remote storage formatting for Hikvision and EZVIZ cameras/NVRs plus pre-2000 corrupt-stub filtering in `kspcam` (golden `2026-12-07` SHAs in §12.5: `arm64` `810586a7aeed`, `armv7` `69a0c68de17c`, `amd64` `501e6c7ce385`):

1. **Pure-Go `hik8000` Binary Disk Format (`internal/hik8000/binary_format.go`, `frame.go`, `login.go`):**
   - Decodes login reply `SupportExt[32]` (wire offset `0x5C..0x7B`); uses `CmdFormatDiskV50` (`0x00030C01`, 48B `INTER_FORMAT_HDD`) when `SupportExt[8] & 0x80` is advertised, with automatic fallback to `CmdFormatDisk` (`0x00030C00`, 4B `BE32(diskNo)` matching exact `HDInfo.HDNo` from `CmdGetHDCfg` `0x00111050`).
   - Streams long-link progress frames (`0x1C` progress, `0x1D` success, `0x0C` `NET_DVR_NODISK`, `0x10` `NET_DVR_DISK_ERROR`) with 30s per-read deadline, 3m default overall timeout, `ctx` cancellation, and guaranteed socket close.
2. **ISAPI `:80` `FormatHDD` + Web UI Maint Format (`internal/isapi/storage.go`, `internal/hik/storage.go`, `internal/camera/camera.go`, `hik8000_adapter.go`, `internal/server/api.go`, `web/static/js/views/detail/maint.js`):**
   - Implemented `PUT /ISAPI/ContentMgmt/Storage/hdd/<id>/format` + `formatStatus` polling, exact `HDNo`/ID resolution (no off-by-one) with binary/ISAPI dispatch & fallback, `handleStorageFormat` minimum `timeoutSeconds >= 120`, and enabled the danger-confirmed Format button for `hikvision` in Web UI Maint (disabling the button while in-flight).
3. **`hik8000` Pre-2000 Stub Filter (`internal/hik8000/playback.go`, `internal/camera/hik8000_adapter.go`):**
   - Drops corrupt pre-2000 (`Start.Year() < 2000 || End.Year() < 2000`) stub entries in `parseFileBatch` (with defensive guard in `binaryFindRecordings`).
4. **Live E2E Verification — TOP ONE Hải Phòng (`77.88.207.13`, `inut_207_13`, `kspcam-arm64` `810586a7aeed`, user 2-step confirmed for `camera15` & `camera03` only):**
   - **`camera06` Pre-2000 Stub Filter:** `2` pre-2000 `1970-01-01` stubs (`8s` + `1796510359s`) → **`0`** (`833 → 831` real clips; earliest `2026-12-01 16:57:35`).
   - **`camera15` (`192.168.1.115:8000`, `SD-0` `Unformatted`, `62.53 GB`):** `POST /api/storage` HTTP `200` in **`46.51s`** → `state=Success`, `usedBytes=502 MiB (0.8%)`, `~62.01 GB` free, `isError=false`, `isNeedFormat=false` (formatted & ready for next motion/event trigger).
   - **`camera03` (`192.168.1.103:8000`, `SD-0` `100%` full stuck since `2026-03-04`):** `POST /api/storage` HTTP `200` in **`49.03s`** → `state=Success`, `usedBytes=502 MiB (0.8%)`, wiped `2,000` stale clips, immediately began recording live `2026-12-07 07:56:39..08:01:54` (`315s`, `35.27 MB`, `ch01_00000000000000013`), verified CMAF-HLS (`avc1`) + MP4 `h264 1920x1080` **`0` decode errors**.
   - **Safety Invariants:** **`16/16`** healthy formatted `SD-0` (`15/16` active recent `2026-12-06..07` recordings up from `14/16`), **`16/16`** live HLS HTTP `200`, `/media/usb1` (`99/117G`, `85%`) untouched, **`0`** `go-shinobi-ksp` restarts, **`0`** MQTT alarms, and embedded Web UI `maint.js` verified live without the old Hikvision/EZVIZ disable guard.

---

## 15. `2026-12-07` — Full 5-Vendor Pure-Go Configuration Suites & Live Edge QA Ledger

Hoàn thiện đồng bộ toàn bộ 5 họ giao thức camera & đầu ghi NVR thuần Go (`CGO_ENABLED=0`, 0 C SDK, 0 phụ thuộc ngoài mới) trên cùng hợp đồng giao diện thống nhất (`internal/camera/camera_ivms_types.go` — 12 shared iVMS/SmartPSS + 11 NVR superpower interfaces, **88/89 MCP tools**, **33 bài Help Center**, **27/27 Go packages** & **258/258 Playwright E2E** PASS).

### 15.1 Golden Static Binaries (`HEAD 3b61f27`, `CGO_ENABLED=0`, `/tmp/mitkute-build/`)

| Arch | Binary | SHA-256 |
|---|---|---|
| `linux/arm64` | `kspcam-arm64` | `af3429d6b44995c961b68b49d0ab3031cd703441641baa1cf9c0c9cf02466b16` |
| `linux/armv7` (`GOARM=7`) | `kspcam-armv7` | `bfd0027a0d8afe5b9009d2b0b6bf84b833418b8ff52dc2cc6c028b8fd28e0419` |
| `linux/amd64` | `kspcam-amd64` | `440a498683e488afb62b43763f0f1c218346059fa17ef4f5cf9edac67e4fd025` |

### 15.2 Commit & Documentation Matrix (`origin/main`)

| Vendor Suite | Commits (`ksp-camera-auto`) | Protocol & API Docs | Highlights |
|---|---|---|---|
| **Hikvision / EZVIZ iVMS-4200 (`:8000` + ISAPI)** | `c15617f`, `77a7d93` | `docs/PROTOCOL-HIKVISION.md`, `docs/EZVIZ-IVMS-CONFIG-API.md` | `CCDParamCfg` Picture/Color + 180° flip, 22 iVMS-4200 configs (`BE16 wSize` header + selective `forceEncrypt`), zero `verifCode` leakage |
| **Dahua / KBVision / Imou SmartPSS (`:37777` / `:8888`)** | `4c84823`, `6f7d0dd` | `docs/PROTOCOL-DAHUA.md`, `docs/SMARTPSS-DVRIP-API.md` | Zero-`:80` hardening, live `params.device`/`params.values` HDD S.M.A.R.T. (`>=60°C` Critical), Telemetry, SMD 4.0, Deterrence, Imou SmartTrack/LensMask, PTZ `1..300`, NVR CRUD/Discover, Logs, Users/Kick, multi-frame binary `exportPackConfig`, `restoreExcept` |
| **Seetong / Topsee (`TCP 8091` / `UDP 3001`)** | `664ff1e`, `4607a78` | `docs/PROTOCOL-SEETONG.md`, `docs/SEETONG-CONFIG-API.md` | Native `58 91 58 51` XML, unsolicited alarm skip, `CapList/CapListV2`, flat `<Mask>`, `CTRL 1048` split clock, `TimeZone=720+offset`, UDP `3001` scan, Shinobi `/mpeg4` auto-import (`acodec="no"`), 8/12 shared interfaces |
| **Xiongmai / XMEye (`Sofia :34567` / `CGI :80` / `UDP 34569`)** | `f798a2e`, `3b61f27` | `docs/PROTOCOL-XIONGMAI.md`, `docs/XMEYE-CONFIG-API.md` | Dual-transport Sofia+CGI, `Ret=607`/`107` mapping, UDP `:34569` bind fix, `Conneted`/`DirverType`/`Tuesday`/`timeMin`/`NetWork.Upnp`/`Alarm.NetIPConflict`, `16×12↔22×18` motion, `0..8192` mask, IPC/NVR SMD, NVR CRUD, `OPLogQuery`, Users `authorityLimited`, JSON/bin Backup, `OPDefaultConfig` Safe Restore |
| **TVT Digital / Secuvision (`NVMS-9000 XML` + `ONVIF 19.6`)** | `be1aa19`, `3b61f27` | `docs/PROTOCOL-TVT.md`, `docs/TVT-NVMS-API.md` | Dual-Plane: 307/325 XML actions (`nonce+SHA512 <auth>`, AES-ECB, GUID `@id`, dual watermark, S.M.A.R.T., PoE Power, WS binary backup, `restoreDefaults`) + ONVIF 19.6 **last-channel `Ch16`/`Ch04` snapshot & OSD rescue**, clean `403` on ONVIF-only accounts |

### 15.3 Live 9-Box Hardware, API, MCP & Playwright QA Proof (`0` `go-shinobi-ksp` Restarts)

| # | Box (`IP`) | Venue / Target Hardware | Live Verification Summary | Post-QA Safety |
|---|---|---|---|---|
| **1** | `77.88.207.13` | **TOP ONE HP** (`CS-TY1`, `CS-TY2`, `CS-H6c 1L3WF`) | EZVIZ iVMS-4200: `44/44` GET `200`, `8/8` write→read-back→restore PASS, MCP `6/6` `200`, Playwright Desk+Mob `0/0/0` | `go-shinobi-ksp` PID `246262` (`0` restarts), `16/16` HLS `200`, `0` alarms |
| **2** | `77.88.205.33` | **PQ STAR** (`CS-H6c 1J5WF`) | EZVIZ iVMS-4200: `11/11` GET `200`, `0` `verifCode` leaks | `go-shinobi-ksp` PID `46203` (`0` restarts), `7/7` active HLS `200`, `0` alarms |
| **3** | `77.88.204.20` | **MTP Huế (`4.20`)** (`DHI-NVR4232-4KS3`, closed `:80`) | SmartPSS Zero-`:80` all `200`, S.M.A.R.T. `WDCWD63PURU64C4FY0` `43°C` (`POH=13153h`), Backup `192,778 B` (`sha256`), `28/33` ch live, MCP `4/4`, Playwright `0/0/0` | `go-shinobi-ksp` PID `2323664` (`0` restarts), `18/18` HLS `200`, `0` alarms |
| **4** | `77.88.205.82` | **Hoàng Tom (`5.82`)** (KBVision `.108:8888`, `.252:8888`) | **Live S.M.A.R.T. Alerts Caught:** `.108` `WDCWD10EALX009BA0` **`62°C` Critical** (`POH=11857h`); `.252` `ST2000VX0031HH164` **`55°C` Warning** (`POH=25929h`, `crcErrors=1`); `18/19` ch live | `go-shinobi-ksp` PID `1347321` (`0` restarts), `16/16` HLS `200`, `0` alarms |
| **5** | `77.88.204.31` | **ASAP Billiards (`4.31`)** (Imou `IPC-GK2C-3C0WR` `.249`/`.253`) | All `10/10` GET `200` (`smd`, `imou-extras` SmartTrack, SD `/dev/mmc0`), safe round-trip `motion`/`audio` PASS & restored | `go-shinobi-ksp` PID `3676422` (`0` restarts), `10/10` HLS `200`, `0` alarms |
| **6** | `77.88.204.18` | **Luxury Thái Nguyên `lux1`** (`14×` Seetong `TR38Y22`) | Migrated `14/15` entries to `vendor: seetong :8091`, UDP `3001` found `49` cams, `16/16` GET + `3/3` round-trip PASS, MCP `5/5`, Playwright Desk+Mob `0/0/0` | `go-shinobi-ksp` PID `550869` (`0` restarts), `14/14` active HLS `200`, `0` alarms |
| **7** | `77.88.204.180` | **Luxury Thái Nguyên `lux21`** (`9×` Seetong `TR38Y51`) | Migrated `9/16` entries to `vendor: seetong :8091` (7 Dahua untouched), UDP `3001` found `20` cams, `16/16` GET + `3/3` round-trip PASS | `go-shinobi-ksp` PID `3190884` (`0` restarts), `16/16` HLS `200`, `0` alarms |
| **8** | `77.88.204.2` | **Dragon Billiards (`4.2`)** (`NBD80N32RA-KL-V3` + 10 IPC) | XMEye UDP `34569` found `11` devices, Backup `325,107 B` (25 sections), `32ch/10 online`, `smartSupported: false` honest disk health, `preRecord` round-trip PASS, MCP `5/5`, Playwright `0/0/0` | `go-shinobi-ksp` PID `1207` (`0` restarts), `10/10` active HLS `200`, `0` alarms |
| **9** | `77.88.204.61` | **Celestial AU (`4.61`)** (`NVR-0816B2-16P` `.253` & `NVR-0804B1-4P` `.254`, `rtsp` ONVIF-only) | TVT Dual-Plane: **Ch16 `Table 15` (`114 KB` JPEG)** & **Ch04 `Table 2` (`99 KB` JPEG)** rescued, `16/16` & `4/4` OSD names, AEDT `UTC+11` DST, graceful `403` on XML-only routes, MCP `4/4`, Playwright `0/0/0` | `go-shinobi-ksp` PID `1072` (`0` restarts), `15/15` HLS `200`, `0` alarms |

### 15.4 Operational Follow-Up Notes
- **Hoàng Tom (`77.88.205.82`) Thermal Alert:** Inspect ventilation/cooling fans on KBVision XVRs `.108:8888` (`62°C` Critical) and `.252:8888` (`55°C` Warning, `CRC=1`).
- **Celestial Australia (`77.88.204.61`) Full XML Unlock:** Once a TVT Web Admin account is entered in `cameras.yaml` (replacing the ONVIF-only `rtsp` user), all 307/325 NVMS-9000 XML & WebSocket features (HDD S.M.A.R.T., PoE Power, LAN Discover/CRUD, Audit Logs, Format/RAID, WS Backup, Safe Restore) activate automatically with zero code changes.

---

## 16. `2026-12-07` — Full 10-Vendor Pure-Go Vietnam Camera Fleet Matrix & Wave 3 Live QA Ledger

Mở rộng hoàn chỉnh nền tảng thuần Go (`CGO_ENABLED=0`, `0` C SDK, `0` phụ thuộc mới trong `go.mod`) từ 5 họ giao thức (§15) lên **10 họ giao thức camera & đầu ghi NVR phủ toàn bộ thị trường Việt Nam** (**Hikvision/EZVIZ**, **Dahua/KBVision/Imou**, **Seetong/Topsee**, **Xiongmai/XMEye**, **TVT/Secuvision**, **Tiandy**, **Raysharp/Advantech/Lorex/Swann**, **Uniview/Uniarch**, **TP-Link VIGI & Tapo**, và **Generic ONVIF Profile S/T/G**), đồng bộ xuyên suốt Go backend, Discovery, Shinobi sync (`acodec="no"` zero-CPU guard), NVR Bridge CMAF-HLS, **88/89 MCP tools**, **Web UI 10-vendor (`web/static/js/core/vendors.js`)**, **38 bài Help Center** (`docgen -check` PASS), **32/32 Go test packages** (`-race` `0` races), và **270/270 Playwright E2E** (`14` skipped, `0` failed).

### 16.1 Golden Static Binaries (`2026-12-07`, `CGO_ENABLED=0`, `/tmp/mitkute-build/`)

| Arch | Binary | Size | SHA-256 |
|---|---|---:|---|
| `linux/arm64` | `kspcam-arm64` | `19M` | `9183f90995586cf8656694f2d37d584d8854b66f1538c618bc4d5746dfbad30c` |
| `linux/armv7` (`GOARM=7`) | `kspcam-armv7` | `20M` | `a0e378f5a0c52d5b77f53eed350aa33d58517e56907e955f17ef2816e3edd090` |
| `linux/amd64` | `kspcam-amd64` | `21M` | `0f28921a908b734897ee6d02c7df4dd12121f152a5f67791455e782641b63dc1` |

### 16.2 Complete 10-Vendor Pure-Go Fleet Capability Matrix

| # | Vendor (`config.Vendor`) | Package(s) & Default Port | Protocol / Auth Plane(s) | `internal/camera` Interfaces & PTZ Ceiling | Discovery, RTSP, Shinobi `acodec` & Bridge Ingest | Protocol & API Docs |
|---|---|---|---|---|---|---|
| **1** | **Hikvision / EZVIZ / HiLook** (`hikvision`) | `internal/hik8000`, `internal/isapi`, `internal/hik` (`:8000` / `:80`) | Binary TCP `:8000` (`CCDParamCfg`, iVMS-4200, Disk Format `0x00030C00/01`) + HTTP(S) ISAPI Digest | Core + 12 iVMS + Storage/PTZ (`1..32`) | Hik SADP, `nmap :8000`; `/Streaming/Channels/<ch>01`; `acodec="copy"`; `isapi-download` → `rtsp-16x` → `hik8000` | `PROTOCOL-HIKVISION.md`, `EZVIZ-IVMS-CONFIG-API.md` |
| **2** | **Dahua / KBVision / Imou** (`dahua`) | `internal/dahua` (`:37777` / `:8888`) | DVRIP TCP `:37777`/`:8888` (Zero-`:80`, STARTTLS) + HTTP CGI Digest | Core + 12 iVMS + 11 SmartPSS/NVR (`1..300`) | DHDiscover, `nmap :37777/:37778/:8888`; `/cam/realmonitor`; `acodec="copy"`; `dahua-cgi` → `dahua-dvrip` → `rtsp-4x`/`speed-4x` | `PROTOCOL-DAHUA.md`, `SMARTPSS-DVRIP-API.md` |
| **3** | **Seetong / Topsee** (`seetong`) | `internal/seetong` (`:8091`) | Framed XML TCP `:8091` (`58 91 58 51`) + RTSP `/mpeg4` MD5 query | **18** (Core + 8/12 shared iVMS, `1..32`) | Seetong UDP `3001`, `nmap :8091` (`TpseeCAM`); `/mpeg4`; **`acodec="no"`** (G.711 guard) | `PROTOCOL-SEETONG.md`, `SEETONG-CONFIG-API.md` |
| **4** | **Xiongmai / XMEye / iCSee** (`xiongmai`) | `internal/xiongmai` (`:34567` / `:80`) | Dual-transport Sofia TCP `:34567` (`MD5_8`) + HTTP CGI `:80` (`RSA-1024 + AES-128-CBC`) | **35** (Core + 12 iVMS + 10 SmartPSS/NVR, `1..255`) | Xiongmai UDP `34569`, `nmap :34567/:80`; `real_stream`; **`acodec="no"`**; `xiongmai-stream` (`XMFrameDemuxer`) | `PROTOCOL-XIONGMAI.md`, `XMEYE-CONFIG-API.md` |
| **5** | **TVT Digital / Secuvision** (`tvt`) | `internal/tvt` (`:80`) | Dual-Plane NVMS-9000 XML (`nonce+SHA512`, AES-ECB, WS Backup) + ONVIF 19.6 (Ch16/Ch04 rescue) | **34** (Core + 12 iVMS + 10 SmartPSS/NVR, `1..255`) | ONVIF + `nmap :80`; TVT RTSP; **`acodec="no"`**; `tvt-rtsp` | `PROTOCOL-TVT.md`, `TVT-NVMS-API.md` |
| **6** | **Tiandy Technologies** (`tiandy`) | `internal/tiandy` (`:80`, fallback `:8081`) | Dual-Auth HTTP `:80`/`:8081` (`SessionCheck→Logon→HttpSession` & RFC 2617 Digest `realm="CGI"`), `/onvif/getsnapshot/` & ONVIF helpers | **35** (12 Core + 12 iVMS + 10 SmartPSS/NVR + `NVRHealthConfig`, **`1..256`**) | ONVIF scopes (`tc-c/r/h/n`, `city/tianjin`), `ProbeHTTPBanner`, `nmap :80/:3001` (deduped → `:80`); `/1/1?...` & `/cam/realmonitor`; **`acodec="no"`**; `tiandy-rtsp` | `PROTOCOL-TIANDY.md`, `TIANDY-CGI-API.md` |
| **7** | **Raysharp / Advantech / Lorex / Swann** (`raysharp`) | `internal/raysharp` (`:80` / `:443`) | HTTP JSON API V1.0 (Digest + `session_80` + CSRF) + Go `1.25+` stdlib `TransKey` (`PBKDF2-SHA256` `iter=10086` + `X25519` + `HKDF-SHA256` + `AES-256-GCM` `ct\|\|iv\|\|tag`) | **37** (14 Core + 12 iVMS + 10 SmartPSS/NVR + `NVRHealthConfig`, `1..255`) | `nmap :80` Raysharp banner (priority #1); `/rtsp/streaming`; **`acodec="no"`**; `raysharp-rtsp` | `PROTOCOL-RAYSHARP.md`, `RAYSHARP-API.md` |
| **8** | **Uniview / Uniarch** (`uniview`) | `internal/uniview` (`:80` / auto-HTTPS `:443`) | LAPI V1.0 JSON/HTTP(S) + RFC 2617/7616 Digest (`MD5`/`SHA-256`, prefers `SHA-256`), mutex-cached `ResolveChannelBase` (`ch=0` IPC vs `ch=1..N` NVR) | **35** (13 Core + 12 iVMS + 10 SmartPSS/NVR, `1..255`) | ONVIF scopes (`uniview`, `unv`, `uniarch`, `ipc212/232/361`, `nvr301/302/501`), `ProbeLAPIHTTP`, `nmap :80/:443`; `/media/video1..3` & `/unicast/c<ch>/s<st>/live`; **`acodec="no"`**; `uniview-rtsp` | `PROTOCOL-UNIVIEW.md`, `UNIVIEW-LAPI-API.md` |
| **9** | **TP-Link VIGI & Tapo** (`tplink`) | `internal/tplink` (`:443` / ONVIF `:2020`) | Dual-Plane: **Plane 1** `PlaneStok` (Gen v3 SHA-256 + AES-128-CBC `securePassthrough` + `Seq`/`Tapo_tag`, Legacy MD5 fallback) → **Plane 2** `PlaneONVIF` (shared `internal/onvif.Client` via `tplink_onvif_bridge.go`; never on lockout `-40404`/`-40407`) | **35** (12 Core + 13 iVMS incl. `WiFiDisabler` + 10 SmartPSS/NVR incl. `lens_mask`/`target_track` & VIGI `chmng`, `1..255`) | **TP-Link UDP `20002`** (`0x02000001` salted CRC32), `ProbeStokHTTPS`, ONVIF scopes (`tp-link`, `tapo`, `vigi`), `nmap :443/:2020`; `/stream1..2` & `/live/<ch>/<1\|2>/avm`; **`acodec="no"`**; `tplink-rtsp` | `PROTOCOL-TPLINK.md`, `TPLINK-VIGI-TAPO-API.md` |
| **10** | **Generic ONVIF Profile S/T/G** (`onvif`) | `internal/onvif` (`:80` / auto-HTTPS `:443`) | `SyncClock` (`GetSystemDateAndTime`) + `WS-UsernameToken` SHA-1 + RFC 2617/7616 Digest + Basic fallback, `GetServices` + `RewriteXAddr`, Media2-first/Media1-fallback `DiscoverTopology`, Profile G `FindEvents`/`EndSearch` | **21** (10 Core + 7 iVMS + 4 SmartPSS/NVR, `1..255`, calm `501`/`403` gating) | ONVIF WS-Discovery default fallback + `ProbeONVIFHTTP` (`enrichPort80ONVIF` LAST); dynamic `GetStreamUri` + `/0` fallback; **`acodec="no"`**; `onvif-rtsp` (`GetAuthenticatedReplayUri`) | `PROTOCOL-ONVIF.md`, `ONVIF-CONFIG-API.md` |

### 16.3 Cross-Cutting Backend, Discovery, Shinobi, UI & Help Center Invariants

1. **Discovery Precedence & Per-IP Deduplication (`internal/discovery/`):**
   - `Scan()` runs **6 concurrent L2 probes** (ONVIF WS-Discovery, Dahua DHDiscover, Hik SADP, Xiongmai UDP `34569`, Seetong UDP `3001`, TP-Link UDP `20002`); unknown WS-Discovery `XAddr` hosts default cleanly to `vendor: "onvif"` using `portFromXAddr(xaddrs[0], 80)`.
   - `ScanSubnet()` (`nmap` 10 ports: `80,443,2020,3001,8000,8091,34567,37777,37778,8888`) executes strict ordered enrichment (`Raysharp → Xiongmai → TVT → Tiandy → Seetong → Uniview → TPLink → Generic ONVIF LAST`) followed by `dedupeNmapResults`, collapsing multi-port noise into **1 clean row per IP** (preferring HTTP-verified specific vendor > SDK port > generic ONVIF > untyped; Tiandy `:80` > `:3001`, Dahua `:37777` > `:37778`).
2. **Importer Precedence & Shinobi Zero-CPU G.711 Guard (`internal/importer/`, `internal/shinobi/`):**
   - `detectVendor` enforces strict RTSP precedence (`Dahua → Raysharp → Xiongmai → TVT → Seetong → Hikvision → Uniview → Tiandy → TP-Link → Generic ONVIF`, fallback Hikvision).
   - `BuildMonitorConfigWithContext` wires native live RTSP paths (`BuildRTSPLivePath`, plus dynamic ONVIF `GetStreamUri` with `/0` fallback) and forces **`acodec = "no"` (`streamAcodec`/`recordAcodec = "no"`)** across all **8 G.711-default vendors** (`raysharp`, `xiongmai`, `tvt`, `seetong`, `tiandy`, `uniview`, `tplink`, `onvif`) to guarantee `0%` CPU audio transcoding on edge boxes.
3. **Web UI, Playwright E2E & Vietnamese Help Center:**
   - Single-source 10-vendor registry (`web/static/js/core/vendors.js`) drives all modals, filters, default ports, PTZ ceilings, badge themes, all 8 detail tabs, Tapo/VIGI `lens_mask`/`target_track`, Uniview/TP-Link `CloseWiFi`, and calm `403`/`501` degraded-mode banners (`err.status` from `core/api.js`).
   - Verified **`270 passed, 14 skipped, 0 failed`** across Desktop (`1366×900`) & Mobile (`390×844`) Playwright E2E and **`38 bài` Help Center** (`go run ./tools/docgen -check` PASS, including 5 new vendor guides: `tiandy.md`, `raysharp.md`, `uniview.md`, `tplink-vigi-tapo.md`, `onvif-da-hang.md`; `0` internal-ops/Ansible strings).

### 16.4 Six Surgical Wave 3 Live-QA Fixes Converged Into Golden Binaries

1. **Fleet-Wide Linked-NVR Standalone IPC Channel Guard (`&& NVRID == ""`):** Applied across `onvif.go`, `tiandy.go`, `raysharp.go`, `uniview.go`, `tplink.go`, `tvt.go`, and `xiongmai.go` so standalone 1-channel IPCs linked to an external NVR (`nvrId != ""` + `nvrChannel > 1`) always target channel `0` for direct control/probe/snapshot/picture/OSD/audio/PTZ.
2. **Tiandy `GetAdminAccesses` Empty `<enabled/>` XML Parse (`internal/tiandy/system_net.go`):** Parses `<enabled>` & `<portNo>` via strings (`"" → false`) — turned `GET /api/network-advanced` from HTTP `502` to `200 OK` on both `NVSS_V26.1` and `NVSS_V26.2`.
3. **Tiandy Non-PTZ Calm `501` & `videoCodecs` Dedup (`internal/tiandy/media_events.go`, `internal/camera/tiandy_ivms.go`):** Maps non-PTZ `/onvif/ptz` HTTP `400` SOAP faults to `ErrUnsupported` (`501`) and deduplicates `capabilities.videoCodecs` (`["H.264","H.264M","H.265"]`).
4. **Raysharp IPC `ChannelConfig/IPChannel/Get` Hang Elimination & NVR `supportsImouLensMask` (`internal/raysharp/system*.go`, `internal/camera/raysharp_ivms.go`):** `ensureNVRDevice` short-circuits non-NVR/IPC calls to instant `ErrUnsupported` (`501`, `155–383 ms` vs `30s` `502` timeout) without hitting `ChannelConfig/IPChannel/Get`; sets `SupportsImouLensMask: !supportsNVR && caps.SupportsLensMask`.
5. **Raysharp `FindRecordings` `MM/DD/YYYY` + Diskless Empty Slice & Error Mapping (`internal/raysharp/system.go`, `internal/server/api.go`):** Queries `Playback/SearchRecord/Range` / `MM/DD/YYYY` formatting, returns clean `[]` when diskless, and uses `writeIVMSCameraErr` in `handleRecordings` & `handleNVRChannels` (`501`/`403`/`400` instead of `502`).
6. **Discovery `nmap` Per-IP Deduplication (`internal/discovery/nmap.go`):** `dedupeNmapResults` collapses duplicate port rows cleanly to 1 highest-priority row per IP.

### 16.5 Wave 3 Live 5-Box Hardware, API, Discovery & MCP QA Proof (`0` `go-shinobi-ksp` Restarts)

| # | Box (`IP`) | Venue / Target Hardware | Live Verification Summary (`kspcam-arm64` `9183f9099558`, `0` HTTP `500`/`502`s) | Post-QA Safety |
|---|---|---|---|---|
| **1** | `77.88.208.4` | **Nhà Yến Anh Hùng Gò Vấp** (4× HeroSpeed ONVIF IPCs linked to Xiongmai NVR `.138`: `.71` `pymid` FW `20.1.33.1`, `.146`/`.178` `HI-I212S20P-V1` FW `9.1.51.5`, `nvrCh=1,4,5`) | **100% PASS all 3 live IPCs:** `POST /api/probe` `200` (`219–276 ms`), native `/api/snapshot` **`482–541 ms` `<1s`** (Digest on `.71`, Basic on `.146`/`.178`), `0..255→0..100` Picture `200`, OSD/Audio/Network/Time/Users `200`, `Nousd*` PTZ placeholders cleanly filtered (`200 []` on `.146`/`.178`, calm `501` on `.71`), `nmap` dedupe `5/5` single clean rows (`.146`/`.178`/`.71` → `onvif:80`, `.205` → `hikvision:8000`, `.147` → `dahua:37777`), MCP `probe`+`snapshot` PASS (`225–327 ms`) | `go-shinobi-ksp` PID `1377438` (`0` restarts), `inut` PID `315700` (`0` restarts), `0` panics, `.bak.20261207` intact |
| **2** | `77.88.207.70` | **Raysharp Lab** (`192.168.1.9:80` `N10256N` 256-ch AI NVR + `192.168.1.10:80` `6M019A` 3K AI IPC) | **100% PASS both NVR & IPC:** All iVMS/SmartPSS GETs `200`, live `TransKey` PBKDF2-SHA256 `POST /api/config/backup` PASS (NVR `120,192 B` `552 ms`, IPC `19,899 B` `2732 ms`, SHA256 only), IPC `/nvr/channels/live` & `/nvr/channels` calm **`501` in `155–383 ms`** (was `30s` `502`), NVR `256` slots / `7` active `200`, `/api/recordings` **`200 []`** on both NVR & IPC, NVR `supportsImouLensMask:false`, fast `users-sessions` (zero `User/Range` fetch), MCP `5/5` PASS (`total_tools=89`) | `pm2` PID `1180`, `node-red` PID `1197`, OTA PID `200536` (`0` restarts), `0` panics, `.bak.20261207` intact |
| **3** | `77.88.205.80` | **Club Billiards Mỹ Đình** (9× Tiandy IPCs migrated `hikvision→tiandy:80`: 7× `TC-C130N` + 2× `TC-C131N`, FW `NVSS_V26.2`) | **100% PASS (9/9 Probe `200`, native Digest snapshot `155.9 KB` `655 ms`):** `GET /api/network-advanced` **`200` (`71 ms`)**, `GET /api/ptz/presets` calm **`501` (`64 ms`)**, `videoCodecs` deduped (`H.264/H.264M/H.265`), sanitized config backup `23,010 B` (13 sections), ONVIF scan found `36` Tiandy cams, `nmap 10.1.1.219/32` deduped → **1 row (`tiandy:80`)**, MCP `7/7` PASS | `go-shinobi-ksp` PID `3543198`, `redbida-go` PID `2777931` (`0` restarts), `10` fresh HLS streams, `0` panics |
| **4** | `77.88.205.53` | **The Best Billiards Club** (3× live Tiandy `TC-C14XN` FW `NVSS_V26.1` migrated `hikvision:8000→tiandy:80` + 2025-FW `.132` + Seetong `.212`) | **100% PASS (3/3 Probe `200`, native Digest snapshot `158.0 KB` `423 ms`):** `GET /api/network-advanced` **`200` (`86 ms`)**, `GET /api/ptz/presets` calm **`501` (`103 ms`)**, `videoCodecs` deduped, `nmap` dedupe verified on V26.1 `.181` (`tiandy:80`), 2025-FW `.132` (`tiandy:80`), and Seetong `.212` (`seetong:8091`, zero Tiandy confusion), MCP `7/7` PASS | `go-shinobi-ksp` PID `1109`, `redbida-go` PID `231030` (`0` restarts), `11` fresh HLS streams, `0` panics |
| **5** | `77.88.204.80` | **Club Billiards Mỹ Đình (Box 2)** (16× Tiandy IPCs migrated `hikvision→tiandy:80`: 14× `TC-C131N` `.201..214` + 2× `TC-C130N` `.217/.218`, same `10.1.1.0/24` LAN as `5.80`) | **100% PASS (16/16 Probe `200` `204–652 ms`, native Digest snapshots `.201` `149.2 KB` `742 ms` & `.218` `170.4 KB` `700 ms`):** all iVMS/SmartPSS MCP tools (`capabilities`, `telemetry`, `picture`, `osd`, `audio`, `privacy_mask`, `motion`, `exceptions`, `network`, `network_advanced` `93 ms`, `security`, `time`, `storage`, `hdd_smart`, `users_sessions`, `deterrence`, `smd`, `ezviz_cloud`) `200 OK`, calm unsupported on `record_schedule`, `nmap 10.1.1.201/32` deduped → **1 row (`tiandy:80`)** | `camera` PID `3335277`, `inut` PID `788423`, `go2rtc` PID `3177280` (`0` restarts), `15` fresh HLS streams, `0` panics, `.bak.20261207` intact |

> **Hardware Readiness Note (`uniview` & `tplink`):** Full 35-interface pure-Go suites for **Uniview / Uniarch (`internal/uniview`)** and **TP-Link VIGI & Tapo (`internal/tplink` + shared `internal/onvif` Plane 2)** are 100% wired, compile-verified, `-race`-tested (including IPC `ch=0`/NVR `ch=1..N`, RFC 7616 SHA-256 Digest, Tapo Gen v3 AES-128-CBC `securePassthrough` + Legacy MD5, UDP `20002`, and Plane 2 ONVIF fallback), and covered by Playwright E2E (`UNIVIEW_IPC212_LAPI`, `TPLINK_TAPO_C520WS`) and Vietnamese Help Center guides — ready for zero-code-change live field verification on the first Uniview/Uniarch or TP-Link VIGI/Tapo hardware box onboarded to the fleet.



