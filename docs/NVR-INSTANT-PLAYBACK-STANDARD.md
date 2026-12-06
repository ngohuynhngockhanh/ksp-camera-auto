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

### 12.5 Updated Golden Binary SHA-256 Reference Table (`2026-12-06`)

All binaries static (`CGO_ENABLED=0`), stripped (`-ldflags="-s -w"`), incorporating Fixes **#1–#15** plus the **8 Realtime Hybrid Offload Hardening Fixes (`S-1..S-3`, `K-1..K-2`, `R-1..R-3`)**:

| Component | Target Arch | Artifact Name | SHA-256 |
|---|---|---|---|
| **`go-shinobi-ksp`** | `linux/arm64` | `go-shinobi-ksp-arm64` | `25df6d18e55f974e4f921471c29ae316848a37ebcfbddb6ee2644d3c27faaf43` |
| **`go-shinobi-ksp`** | `linux/arm` (`GOARM=7`) | `go-shinobi-ksp-armv7` | `cbe2cdb035e301c64b18719f73f61553dbcf62d8806a8888000cfb70cd480841` |
| **`kspcam`** | `linux/arm64` | `kspcam-arm64` | `a2276d08cb81800838e1bb17f7bd4746777888b5ecb677514776b8392fc89330` |
| **`kspcam`** | `linux/arm` (`GOARM=7`) | `kspcam-armv7` | `618d90d9f090c89400b305d332406d7b4a46428e277c1de6ba87e570641dffa5` |
| **`kspcam`** | `linux/amd64` | `kspcam-amd64` | `6b46ca867790d7ffc3a19bd00a05c6811cfd34507be3d22613b76cfca812604e` |
| **`redbida-go`** | `linux/arm64` | `redbida-go-arm64` | `600aad125e84357d9b84fd0224deea2eb6b659e0010694d68c7ad5ade4075dbd` |
| **`redbida-go`** | `linux/arm` (`GOARM=7`) | `redbida-go-armv7` | `78ab7d1376cb38c4e077d68772743c71eba316f17e448f1ce9314c7b602ebad4` |







