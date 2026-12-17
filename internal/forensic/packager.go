package forensic

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

// EvidenceRequest configures creation of a 6-part court-ready forensic evidence .zip.
type EvidenceRequest struct {
	EvidenceID              string
	CaseTitle               string
	Operator                string
	BoxID                   string
	DeviceID                string
	DeviceName              string
	Channel                 int
	StartTime               time.Time
	EndTime                 time.Time
	RawVideoPath            string
	RawVideoBytes           []byte
	Snapshots               map[string][]byte // optional pre-captured JPEGs (basename -> bytes)
	Events                  []eventstore.StoredEvent
	AllowTranscodeWatermark bool // directly mirrors cfg.Forensic.AllowTranscodeWatermark
	WantWatermark           bool
	PrivacyZones            []PrivacyBox
	MaxKeyframes            int
	FFmpegBin               string
	FontFile                string
}

// MetadataManifest is serialized into metadata.json inside every Evidence .zip.
type MetadataManifest struct {
	SchemaVersion          string    `json:"schema_version"`
	EvidenceID             string    `json:"evidence_id"`
	CaseTitle              string    `json:"case_title"`
	Operator               string    `json:"operator,omitempty"`
	BoxID                  string    `json:"box_id,omitempty"`
	DeviceID               string    `json:"device_id"`
	DeviceName             string    `json:"device_name"`
	Channel                int       `json:"channel"`
	StartTime              string    `json:"start_time,omitempty"`
	EndTime                string    `json:"end_time,omitempty"`
	GeneratedAt            string    `json:"generated_at"`
	Watermarked            bool      `json:"watermarked"`
	WatermarkMode          string    `json:"watermark_mode"`
	WatermarkSkippedReason string    `json:"watermark_skipped_reason,omitempty"`
	PrivacyZonesCount      int       `json:"privacy_zones_count"`
	EventCount             int       `json:"event_count"`
	SnapshotCount          int       `json:"snapshot_count"`
	RawVideoSHA256         string    `json:"raw_video_sha256"`
	WatermarkedVideoSHA256 string    `json:"watermarked_video_sha256,omitempty"`
	GeneratedAtTime        time.Time `json:"-"`
}

// EvidenceResult describes the generated 6-part forensic evidence .zip archive.
type EvidenceResult struct {
	EvidenceID             string            `json:"evidence_id"`
	ZipPath                string            `json:"zip_path,omitempty"`
	ZipSHA256              string            `json:"zip_sha256"`
	SizeBytes              int64             `json:"size_bytes"`
	Watermarked            bool              `json:"watermarked"`
	WatermarkSkippedReason string            `json:"watermark_skipped_reason,omitempty"`
	MemberHashes           map[string]string `json:"member_hashes"`
	Manifest               MetadataManifest  `json:"manifest"`
}

type zipMember struct {
	name string
	data []byte
}

func generateEvidenceID(now time.Time) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("EV-%s-%s", now.UTC().Format("20060102-150405"), strings.ToUpper(hex.EncodeToString(b[:])))
}

// PackageEvidence creates the 6-part Legal Forensic Evidence .zip at zipPath.
func PackageEvidence(ctx context.Context, req EvidenceRequest, zipPath string) (EvidenceResult, error) {
	data, res, err := PackageEvidenceToBytes(ctx, req)
	if err != nil {
		return EvidenceResult{}, err
	}
	if strings.TrimSpace(zipPath) == "" {
		return EvidenceResult{}, errors.New("forensic: zipPath is required")
	}
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o755); err != nil {
		return EvidenceResult{}, fmt.Errorf("forensic: mkdir zip dir: %w", err)
	}
	tmp := zipPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return EvidenceResult{}, fmt.Errorf("forensic: write zip: %w", err)
	}
	if err := os.Rename(tmp, zipPath); err != nil {
		_ = os.Remove(tmp)
		return EvidenceResult{}, fmt.Errorf("forensic: rename zip: %w", err)
	}
	res.ZipPath = zipPath
	return res, nil
}

// PackageEvidenceToBytes builds the 6-part Legal Forensic Evidence .zip in memory
// (using a temporary directory only when FFmpeg transcode/keyframe extraction runs)
// and returns the archive bytes plus metadata and member SHA-256 hashes.
//
// Archive parts:
//  1. raw_evidence.mp4 (original bit-exact clip)
//  2. watermarked_evidence.mp4 (Tier 2/3 real FFmpeg drawtext + drawbox) OR
//     honest WATERMARK_SKIPPED_EDGE_MODE.txt (Tier 1 ARM 0% encode) + metadata.json
//  3. snapshots/ (keyframe JPEGs)
//  4. events_log.json & events_log.csv
//  5. report.html (printable Vietnamese forensic report)
//  6. SHA256SUMS.txt (exact SHA-256 of every other file inside the zip)
func PackageEvidenceToBytes(ctx context.Context, req EvidenceRequest) ([]byte, EvidenceResult, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(req.EvidenceID) == "" {
		req.EvidenceID = generateEvidenceID(now)
	}
	if strings.TrimSpace(req.CaseTitle) == "" {
		req.CaseTitle = "Hồ sơ chứng cứ video " + req.EvidenceID
	}
	if strings.TrimSpace(req.DeviceName) == "" {
		req.DeviceName = req.DeviceID
	}

	workDir, err := os.MkdirTemp("", "kspcam-forensic-*")
	if err != nil {
		return nil, EvidenceResult{}, fmt.Errorf("forensic: create temp dir: %w", err)
	}
	defer os.RemoveAll(workDir)

	// Part 1: bit-exact raw_evidence.mp4
	var rawBytes []byte
	rawInputPath := strings.TrimSpace(req.RawVideoPath)
	if len(req.RawVideoBytes) > 0 {
		rawBytes = req.RawVideoBytes
		if rawInputPath == "" {
			rawInputPath = filepath.Join(workDir, "raw_input.mp4")
			if err := os.WriteFile(rawInputPath, rawBytes, 0o600); err != nil {
				return nil, EvidenceResult{}, fmt.Errorf("forensic: stage raw video: %w", err)
			}
		}
	} else if rawInputPath != "" {
		rawBytes, err = os.ReadFile(rawInputPath)
		if err != nil {
			return nil, EvidenceResult{}, fmt.Errorf("forensic: read raw video: %w", err)
		}
	} else {
		return nil, EvidenceResult{}, errors.New("forensic: raw video bytes or path required")
	}
	if len(rawBytes) == 0 {
		return nil, EvidenceResult{}, errors.New("forensic: raw video is empty")
	}
	rawHash := sha256Hex(rawBytes)

	var members []zipMember
	members = append(members, zipMember{name: "raw_evidence.mp4", data: rawBytes})

	// Part 2: Watermark (real FFmpeg drawtext on Tier 2/3, honest skip notice on Tier 1 ARM)
	watermarked := false
	watermarkMode := "edge_raw_only"
	skipReason := ""
	watermarkedHash := ""

	if req.AllowTranscodeWatermark && req.WantWatermark {
		wmOut := filepath.Join(workDir, "watermarked_evidence.mp4")
		tsText := now.Format("2006-01-02 15:04:05 UTC")
		if !req.StartTime.IsZero() {
			tsText = req.StartTime.UTC().Format("2006-01-02 15:04:05 UTC")
		}
		wmOpts := WatermarkOptions{
			CameraName:   req.DeviceName,
			EvidenceID:   req.EvidenceID,
			Timestamp:    tsText,
			ExtraLine:    req.CaseTitle,
			FontFile:     req.FontFile,
			PrivacyZones: req.PrivacyZones,
			FFmpegBin:    req.FFmpegBin,
		}
		if err := ApplyWatermark(ctx, rawInputPath, wmOut, wmOpts); err != nil {
			return nil, EvidenceResult{}, err
		}
		wmBytes, err := os.ReadFile(wmOut)
		if err != nil {
			return nil, EvidenceResult{}, fmt.Errorf("forensic: read watermarked output: %w", err)
		}
		if len(wmBytes) == 0 {
			return nil, EvidenceResult{}, errors.New("forensic: watermarked output is empty")
		}
		watermarked = true
		watermarkMode = "transcoded_drawtext"
		watermarkedHash = sha256Hex(wmBytes)
		members = append(members, zipMember{name: "watermarked_evidence.mp4", data: wmBytes})
	} else {
		if !req.AllowTranscodeWatermark {
			skipReason = "edge_mode_no_transcode"
			watermarkMode = "edge_raw_only"
		} else {
			skipReason = "watermark_not_requested"
			watermarkMode = "raw_only_requested"
		}
		notice := buildWatermarkSkippedNotice(req.EvidenceID, req.DeviceName, skipReason, now)
		members = append(members, zipMember{name: "WATERMARK_SKIPPED_EDGE_MODE.txt", data: []byte(notice)})
	}

	// Part 3: snapshots/ (pre-supplied + FFmpeg extracted keyframes)
	snapMap := make(map[string][]byte)
	for name, b := range req.Snapshots {
		clean := sanitizeZipBaseName(name)
		if clean == "" || len(b) == 0 {
			continue
		}
		snapMap[clean] = b
	}
	if len(snapMap) == 0 {
		snapDir := filepath.Join(workDir, "snapshots")
		maxKF := req.MaxKeyframes
		if maxKF <= 0 {
			maxKF = 4
		}
		if kfPaths, kfErr := ExtractKeyframes(ctx, req.FFmpegBin, rawInputPath, snapDir, maxKF); kfErr == nil {
			for _, p := range kfPaths {
				if b, rErr := os.ReadFile(p); rErr == nil && len(b) > 0 {
					snapMap[filepath.Base(p)] = b
				}
			}
		}
	}
	snapNames := make([]string, 0, len(snapMap))
	for k := range snapMap {
		snapNames = append(snapNames, k)
	}
	sort.Strings(snapNames)
	for _, name := range snapNames {
		members = append(members, zipMember{name: path.Join("snapshots", name), data: snapMap[name]})
	}
	if len(snapNames) == 0 {
		members = append(members, zipMember{
			name: "snapshots/README.txt",
			data: []byte("Không trích xuất được khung hình khóa JPEG từ tệp nguồn.\n"),
		})
	}

	// Part 4: events_log.json & events_log.csv
	events := req.Events
	if events == nil {
		events = []eventstore.StoredEvent{}
	}
	eventsJSON, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		return nil, EvidenceResult{}, fmt.Errorf("forensic: marshal events_log.json: %w", err)
	}
	eventsCSV, err := buildEventsCSV(events)
	if err != nil {
		return nil, EvidenceResult{}, fmt.Errorf("forensic: build events_log.csv: %w", err)
	}
	members = append(members,
		zipMember{name: "events_log.json", data: eventsJSON},
		zipMember{name: "events_log.csv", data: eventsCSV},
	)

	// Honest metadata.json (part of the bundle so consumers can inspect watermarked: true/false programmatically)
	manifest := MetadataManifest{
		SchemaVersion:          "kspcam-forensic/1.0",
		EvidenceID:             req.EvidenceID,
		CaseTitle:              req.CaseTitle,
		Operator:               req.Operator,
		BoxID:                  req.BoxID,
		DeviceID:               req.DeviceID,
		DeviceName:             req.DeviceName,
		Channel:                req.Channel,
		GeneratedAt:            now.Format(time.RFC3339),
		GeneratedAtTime:        now,
		Watermarked:            watermarked,
		WatermarkMode:          watermarkMode,
		WatermarkSkippedReason: skipReason,
		PrivacyZonesCount:      len(req.PrivacyZones),
		EventCount:             len(events),
		SnapshotCount:          len(snapNames),
		RawVideoSHA256:         rawHash,
		WatermarkedVideoSHA256: watermarkedHash,
	}
	if !req.StartTime.IsZero() {
		manifest.StartTime = req.StartTime.UTC().Format(time.RFC3339)
	}
	if !req.EndTime.IsZero() {
		manifest.EndTime = req.EndTime.UTC().Format(time.RFC3339)
	}
	metaJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, EvidenceResult{}, fmt.Errorf("forensic: marshal metadata.json: %w", err)
	}
	members = append(members, zipMember{name: "metadata.json", data: metaJSON})

	// Part 5: report.html (printable Vietnamese forensic report)
	reportHTML, err := renderForensicReportHTML(manifest, events, members)
	if err != nil {
		return nil, EvidenceResult{}, fmt.Errorf("forensic: render report.html: %w", err)
	}
	members = append(members, zipMember{name: "report.html", data: reportHTML})

	// Part 6: SHA256SUMS.txt covering EVERY other file in the zip (sorted deterministically)
	sort.Slice(members, func(i, j int) bool { return members[i].name < members[j].name })
	memberHashes := make(map[string]string, len(members))
	var sumsBuf strings.Builder
	for _, m := range members {
		h := sha256Hex(m.data)
		memberHashes[m.name] = h
		fmt.Fprintf(&sumsBuf, "%s  %s\n", h, m.name)
	}
	members = append(members, zipMember{name: "SHA256SUMS.txt", data: []byte(sumsBuf.String())})

	// Assemble final deterministic zip archive.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for _, m := range members {
		hdr := &zip.FileHeader{
			Name:     m.name,
			Method:   zip.Deflate,
			Modified: now,
		}
		// Keep already-compressed media stored without wasted CPU deflate cycles.
		lower := strings.ToLower(m.name)
		if strings.HasSuffix(lower, ".mp4") || strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return nil, EvidenceResult{}, fmt.Errorf("forensic: zip create %s: %w", m.name, err)
		}
		if _, err := w.Write(m.data); err != nil {
			_ = zw.Close()
			return nil, EvidenceResult{}, fmt.Errorf("forensic: zip write %s: %w", m.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, EvidenceResult{}, fmt.Errorf("forensic: zip close: %w", err)
	}

	zipBytes := zipBuf.Bytes()
	res := EvidenceResult{
		EvidenceID:             req.EvidenceID,
		ZipSHA256:              sha256Hex(zipBytes),
		SizeBytes:              int64(len(zipBytes)),
		Watermarked:            watermarked,
		WatermarkSkippedReason: skipReason,
		MemberHashes:           memberHashes,
		Manifest:               manifest,
	}
	return zipBytes, res, nil
}

// VerifyEvidenceZip validates SHA256SUMS.txt inside a zip file on disk against
// every single non-manifest member in the archive.
func VerifyEvidenceZip(zipPath string) (map[string]string, error) {
	b, err := os.ReadFile(zipPath)
	if err != nil {
		return nil, err
	}
	return VerifyEvidenceZipBytes(b)
}

// VerifyEvidenceZipBytes verifies that SHA256SUMS.txt exists inside data and
// that its hashes match 100% of every other member in the archive (no missing,
// extra, or tampered files).
func VerifyEvidenceZipBytes(data []byte) (map[string]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("forensic: open zip: %w", err)
	}
	actual := make(map[string]string)
	var sumsText string
	foundSums := false

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("forensic: open zip member %s: %w", f.Name, err)
		}
		content, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			return nil, fmt.Errorf("forensic: read zip member %s: %w", f.Name, readErr)
		}
		if f.Name == "SHA256SUMS.txt" {
			foundSums = true
			sumsText = string(content)
			continue
		}
		actual[f.Name] = sha256Hex(content)
	}
	if !foundSums {
		return nil, errors.New("forensic: missing SHA256SUMS.txt in evidence archive")
	}

	expected := make(map[string]string)
	for _, rawLine := range strings.Split(sumsText, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("forensic: malformed SHA256SUMS.txt line %q", line)
		}
		expected[parts[1]] = strings.ToLower(strings.TrimSpace(parts[0]))
	}
	if len(expected) != len(actual) {
		return nil, fmt.Errorf("forensic: SHA256SUMS.txt lists %d files, archive has %d files", len(expected), len(actual))
	}
	for name, expHash := range expected {
		gotHash, ok := actual[name]
		if !ok {
			return nil, fmt.Errorf("forensic: listed member %q missing from archive", name)
		}
		if gotHash != expHash {
			return nil, fmt.Errorf("forensic: SHA-256 mismatch for %q: expected %s, got %s", name, expHash, gotHash)
		}
	}
	return actual, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func sanitizeZipBaseName(name string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"))
	if base == "." || base == "/" || base == ".." {
		return ""
	}
	return base
}

func buildWatermarkSkippedNotice(evidenceID, deviceName, reason string, now time.Time) string {
	var sb strings.Builder
	sb.WriteString("KSPCAM FORENSIC EVIDENCE — THÔNG BÁO CHẾ ĐỘ EDGE (KHÔNG MÃ HÓA LẠI)\n")
	sb.WriteString("====================================================================\n\n")
	fmt.Fprintf(&sb, "Mã chứng cứ (Evidence ID): %s\n", evidenceID)
	fmt.Fprintf(&sb, "Camera:                    %s\n", deviceName)
	fmt.Fprintf(&sb, "Thời điểm xuất (UTC):      %s\n", now.Format(time.RFC3339))
	fmt.Fprintf(&sb, "Lý do bỏ qua Watermark:    %s\n\n", reason)
	sb.WriteString("Hệ thống đang vận hành ở chế độ bảo vệ tài nguyên thiết bị biên (forensic.allow_transcode_watermark = false)\n")
	sb.WriteString("hoặc người vận hành chọn xuất bản nguyên gốc không mã hóa lại.\n")
	sb.WriteString("Tệp raw_evidence.mp4 được giữ nguyên vẹn từng bit (bit-exact) không qua bất kỳ bước re-encode nào.\n")
	sb.WriteString("Không tạo tệp watermarked_evidence.mp4 giả lập để đảm bảo tính trung thực pháp lý tuyệt đối.\n")
	sb.WriteString("Xem metadata.json (watermarked: false) và SHA256SUMS.txt để kiểm chứng toàn vẹn.\n")
	return sb.String()
}

func buildEventsCSV(events []eventstore.StoredEvent) ([]byte, error) {
	var buf bytes.Buffer
	// Write UTF-8 BOM so Vietnamese characters open cleanly in Microsoft Excel.
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(&buf)
	header := []string{
		"id", "ts_iso", "device_id", "device_name", "channel",
		"event_type", "plate", "track_id", "confidence", "direction",
		"feedback", "summary",
	}
	if err := cw.Write(header); err != nil {
		return nil, err
	}
	for _, ev := range events {
		row := []string{
			ev.ID,
			ev.TSISO,
			ev.DeviceID,
			ev.DeviceName,
			strconv.Itoa(ev.Channel),
			ev.EventType,
			ev.Plate,
			ev.TrackID,
			strconv.FormatFloat(ev.Confidence, 'f', 3, 64),
			ev.Direction,
			ev.Feedback,
			ev.Summary,
		}
		if err := cw.Write(row); err != nil {
			return nil, err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type reportFileRow struct {
	Name   string
	Size   int
	SHA256 string
}

type reportTemplateData struct {
	Manifest MetadataManifest
	Events   []eventstore.StoredEvent
	Files    []reportFileRow
}

var forensicReportTmpl = template.Must(template.New("forensic_report").Parse(`<!DOCTYPE html>
<html lang="vi">
<head>
<meta charset="utf-8">
<title>Báo cáo Chứng cứ Pháp lý — {{.Manifest.EvidenceID}}</title>
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; color: #111827; margin: 28px; line-height: 1.5; }
  h1 { font-size: 20px; border-bottom: 2px solid #0f172a; padding-bottom: 8px; margin-bottom: 16px; }
  h2 { font-size: 15px; margin-top: 22px; color: #0f172a; }
  table { width: 100%; border-collapse: collapse; margin-top: 8px; font-size: 12.5px; }
  th, td { border: 1px solid #cbd5e1; padding: 6px 8px; text-align: left; vertical-align: top; }
  th { background: #f1f5f9; font-weight: 600; }
  code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 11.5px; word-break: break-all; }
  .badge { display: inline-block; padding: 2px 8px; border-radius: 4px; font-weight: 600; font-size: 12px; }
  .badge-ok { background: #dcfce7; color: #166534; }
  .badge-edge { background: #fef3c7; color: #92400e; }
  .note { background: #f8fafc; border-left: 4px solid #0284c7; padding: 10px 14px; margin: 14px 0; font-size: 13px; }
  @media print { body { margin: 12mm; } }
</style>
</head>
<body>
  <h1>BIÊN BẢN TRÍCH XUẤT CHỨNG CỨ VIDEO (FORENSIC EVIDENCE REPORT)</h1>
  <table>
    <tr><th style="width:28%">Mã hồ sơ chứng cứ</th><td><code>{{.Manifest.EvidenceID}}</code></td></tr>
    <tr><th>Tiêu đề vụ việc</th><td>{{.Manifest.CaseTitle}}</td></tr>
    <tr><th>Người trích xuất</th><td>{{if .Manifest.Operator}}{{.Manifest.Operator}}{{else}}Quản trị viên hệ thống{{end}}</td></tr>
    <tr><th>Thiết bị / Camera</th><td>{{.Manifest.DeviceName}} (<code>{{.Manifest.DeviceID}}</code> — Kênh {{.Manifest.Channel}})</td></tr>
    <tr><th>Khung thời gian sự kiện</th><td>{{if .Manifest.StartTime}}{{.Manifest.StartTime}} → {{.Manifest.EndTime}}{{else}}Theo tệp nguồn{{end}}</td></tr>
    <tr><th>Thời điểm đóng gói (UTC)</th><td>{{.Manifest.GeneratedAt}}</td></tr>
    <tr><th>Trạng thái Watermark</th><td>
      {{if .Manifest.Watermarked}}
        <span class="badge badge-ok">ĐÃ ĐÓNG DẤU DRAWTEXT (watermarked_evidence.mp4)</span>
      {{else}}
        <span class="badge badge-edge">CHẾ ĐỘ EDGE NGUYÊN BẢN — KHÔNG MÃ HÓA LẠI ({{.Manifest.WatermarkSkippedReason}})</span>
      {{end}}
    </td></tr>
    <tr><th>Mã băm SHA-256 tệp gốc</th><td><code>{{.Manifest.RawVideoSHA256}}</code></td></tr>
    {{if .Manifest.WatermarkedVideoSHA256}}
    <tr><th>Mã băm SHA-256 bản Watermark</th><td><code>{{.Manifest.WatermarkedVideoSHA256}}</code></td></tr>
    {{end}}
  </table>

  <h2>1. Danh mục thành phần &amp; Mã băm SHA-256</h2>
  <table>
    <thead><tr><th>Tệp thành phần</th><th>Kích thước (bytes)</th><th>SHA-256</th></tr></thead>
    <tbody>
      {{range .Files}}
      <tr><td><code>{{.Name}}</code></td><td>{{.Size}}</td><td><code>{{.SHA256}}</code></td></tr>
      {{end}}
    </tbody>
  </table>

  <h2>2. Hướng dẫn xác minh toàn vẹn pháp lý</h2>
  <div class="note">
    Giải nén toàn bộ gói <code>.zip</code> vào một thư mục riêng và chạy lệnh kiểm tra mã băm SHA-256 đối chiếu với tệp <code>SHA256SUMS.txt</code> (tệp này bao phủ cả biên bản <code>report.html</code> này):
    <ul>
      <li><strong>Linux / macOS:</strong> <code>sha256sum -c SHA256SUMS.txt</code> (mọi dòng phải trả về <code>OK</code>).</li>
      <li><strong>Windows PowerShell:</strong> <code>Get-FileHash raw_evidence.mp4 -Algorithm SHA256</code> và so khớp từng ký tự với <code>SHA256SUMS.txt</code>.</li>
    </ul>
  </div>

  <h2>3. Nhật ký sự kiện an ninh liên quan ({{.Manifest.EventCount}} sự kiện)</h2>
  {{if .Events}}
  <table>
    <thead><tr><th>Thời gian</th><th>Loại sự kiện</th><th>Biển số / Track</th><th>Đánh giá</th><th>Tóm tắt</th></tr></thead>
    <tbody>
      {{range .Events}}
      <tr>
        <td><code>{{.TSISO}}</code></td>
        <td>{{.EventType}}</td>
        <td>{{.Plate}}{{if .TrackID}} / {{.TrackID}}{{end}}</td>
        <td>{{.Feedback}}</td>
        <td>{{.Summary}}</td>
      </tr>
      {{end}}
    </tbody>
  </table>
  {{else}}
  <p>Không có sự kiện AI/báo động nào được ghi nhận trong khung thời gian trích xuất.</p>
  {{end}}
</body>
</html>
`))

func renderForensicReportHTML(manifest MetadataManifest, events []eventstore.StoredEvent, existing []zipMember) ([]byte, error) {
	rows := make([]reportFileRow, 0, len(existing))
	for _, m := range existing {
		rows = append(rows, reportFileRow{
			Name:   m.name,
			Size:   len(m.data),
			SHA256: sha256Hex(m.data),
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })

	var buf bytes.Buffer
	if err := forensicReportTmpl.Execute(&buf, reportTemplateData{
		Manifest: manifest,
		Events:   events,
		Files:    rows,
	}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
