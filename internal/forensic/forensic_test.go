package forensic

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

func requireFFmpegAndFFprobe(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed in PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed in PATH")
	}
}

func makeSyntheticMP4(t *testing.T, outPath string, color string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	src := "testsrc2=duration=2:size=640x360:rate=15"
	if color != "" {
		src = "color=c=" + color + ":duration=2:size=640x360:rate=15"
	}
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", src,
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-g", "15",
		outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create synthetic mp4 failed: %v (%s)", err, string(out))
	}
}

func ffprobeVideoDimensions(t *testing.T, path string) (int, int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height,codec_name",
		"-of", "json",
		path,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe %s failed: %v (%s)", path, err, string(out))
	}
	var parsed struct {
		Streams []struct {
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			CodecName string `json:"codec_name"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil || len(parsed.Streams) == 0 {
		t.Fatalf("unexpected ffprobe output: %s (err=%v)", string(out), err)
	}
	s := parsed.Streams[0]
	return s.Width, s.Height, s.CodecName
}

func TestBuildWatermarkArgsEscapingAndPrivacyZones(t *testing.T) {
	args := BuildWatermarkArgs("/tmp/in.mp4", "/tmp/out.mp4", WatermarkOptions{
		CameraName: "Cổng Trước: 'A' [1]; $(whoami) %s",
		EvidenceID: "EV-2026-001",
		Timestamp:  "2026-12-17 10:30:00 UTC",
		ExtraLine:  "Vụ việc #42, kiểm tra",
		PrivacyZones: []PrivacyBox{
			{XNorm: 0.1, YNorm: 0.2, WNorm: 0.3, HNorm: 0.25},
			{X: 10, Y: 20, W: 80, H: 40, Color: "black@1.0"},
			{X: 5, Y: 5, W: 20, H: 20, Color: "red;rm -rf /"}, // malicious color -> falls back to black@1.0
		},
	})

	vfIdx := -1
	for i, a := range args {
		if a == "-vf" && i+1 < len(args) {
			vfIdx = i + 1
			break
		}
	}
	if vfIdx < 0 {
		t.Fatalf("expected -vf flag in args: %v", args)
	}
	vf := args[vfIdx]
	if !strings.Contains(vf, "drawtext=") {
		t.Fatalf("expected real drawtext filter in -vf, got: %s", vf)
	}
	if !strings.Contains(vf, "drawbox=x=iw*0.1000:y=ih*0.2000:w=iw*0.3000:h=ih*0.2500:color=black@1.0:t=fill") {
		t.Fatalf("expected normalized privacy drawbox in -vf, got: %s", vf)
	}
	if !strings.Contains(vf, "drawbox=x=10:y=20:w=80:h=40:color=black@1.0:t=fill") {
		t.Fatalf("expected pixel privacy drawbox in -vf, got: %s", vf)
	}
	if strings.Contains(vf, "rm -rf") {
		t.Fatalf("malicious color leaked into drawbox filter: %s", vf)
	}
	if !strings.Contains(vf, `\%s`) || !strings.Contains(vf, `\'A\'`) || !strings.Contains(vf, `\;`) {
		t.Fatalf("expected escaped special characters in drawtext filter, got: %s", vf)
	}
}

func TestPackageEvidenceTier2WatermarkedAndSHA256Verified(t *testing.T) {
	requireFFmpegAndFFprobe(t)

	dir := t.TempDir()
	rawPath := filepath.Join(dir, "sample.mp4")
	makeSyntheticMP4(t, rawPath, "")
	rawBytes, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	wantRawHash := sha256Hex(rawBytes)

	zipPath := filepath.Join(dir, "evidence_tier2.zip")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	res, err := PackageEvidence(ctx, EvidenceRequest{
		EvidenceID: "EV-TEST-TIER2",
		CaseTitle:  "Sự cố cổng chính <script>alert(1)</script>",
		Operator:   "admin",
		BoxID:      "box-01",
		DeviceID:   "cam-gate-1",
		DeviceName: "Camera Cổng Chính",
		Channel:    1,
		StartTime:  time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC),
		EndTime:    time.Date(2026, 12, 17, 9, 2, 0, 0, time.UTC),
		RawVideoPath: rawPath,
		Events: []eventstore.StoredEvent{
			{
				ID:         "ev-1",
				DeviceID:   "cam-gate-1",
				DeviceName: "Camera Cổng Chính",
				Channel:    1,
				EventType:  "lpr_barrier",
				Plate:      "30A-123.45",
				TrackID:    "trk-9",
				Confidence: 0.97,
				Direction:  "in",
				Feedback:   "confirmed",
				Summary:    "Xe qua cổng chính",
				TSUnix:     1797498000,
				TSISO:      "2026-12-17T09:00:00Z",
			},
		},
		AllowTranscodeWatermark: true,
		WantWatermark:           true,
		PrivacyZones: []PrivacyBox{
			{XNorm: 0.05, YNorm: 0.05, WNorm: 0.2, HNorm: 0.15},
		},
	}, zipPath)
	if err != nil {
		t.Fatalf("PackageEvidence Tier 2 failed: %v", err)
	}
	if !res.Watermarked {
		t.Fatalf("expected Watermarked=true on Tier 2/3")
	}

	// Verify SHA256SUMS.txt covers every single member in the archive.
	verifiedHashes, err := VerifyEvidenceZip(zipPath)
	if err != nil {
		t.Fatalf("VerifyEvidenceZip failed: %v", err)
	}
	if verifiedHashes["raw_evidence.mp4"] != wantRawHash {
		t.Fatalf("raw_evidence.mp4 hash mismatch: got %s want %s", verifiedHashes["raw_evidence.mp4"], wantRawHash)
	}
	if verifiedHashes["watermarked_evidence.mp4"] == "" {
		t.Fatalf("expected watermarked_evidence.mp4 in Tier 2 zip")
	}
	if _, skippedExists := verifiedHashes["WATERMARK_SKIPPED_EDGE_MODE.txt"]; skippedExists {
		t.Fatalf("did not expect WATERMARK_SKIPPED_EDGE_MODE.txt when watermark succeeded")
	}
	for _, must := range []string{"events_log.json", "events_log.csv", "report.html", "metadata.json"} {
		if verifiedHashes[must] == "" {
			t.Fatalf("missing required zip member %q", must)
		}
	}

	// Inspect extracted contents: watermarked MP4 with ffprobe, snapshot JPEG magic, metadata.json, XSS escaping in report.html.
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	var foundSnapJPEG bool
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(rc)
		_ = rc.Close()

		switch {
		case f.Name == "watermarked_evidence.mp4":
			wmCheck := filepath.Join(dir, "extracted_wm.mp4")
			if err := os.WriteFile(wmCheck, buf.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			w, h, codec := ffprobeVideoDimensions(t, wmCheck)
			if w != 640 || h != 360 || codec != "h264" {
				t.Fatalf("watermarked_evidence.mp4 unexpected stream: %dx%d %s", w, h, codec)
			}
		case strings.HasPrefix(f.Name, "snapshots/") && strings.HasSuffix(f.Name, ".jpg"):
			b := buf.Bytes()
			if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
				t.Fatalf("snapshot %s is not valid JPEG", f.Name)
			}
			foundSnapJPEG = true
		case f.Name == "metadata.json":
			var meta MetadataManifest
			if err := json.Unmarshal(buf.Bytes(), &meta); err != nil {
				t.Fatalf("invalid metadata.json: %v", err)
			}
			if !meta.Watermarked || meta.EvidenceID != "EV-TEST-TIER2" {
				t.Fatalf("unexpected metadata.json: %+v", meta)
			}
		case f.Name == "report.html":
			htmlStr := buf.String()
			if strings.Contains(htmlStr, "<script>alert(1)</script>") {
				t.Fatalf("report.html failed to escape HTML/XSS payload")
			}
			if !strings.Contains(htmlStr, "EV-TEST-TIER2") || !strings.Contains(htmlStr, "30A-123.45") {
				t.Fatalf("report.html missing case metadata or event table")
			}
		}
	}
	if !foundSnapJPEG {
		t.Fatalf("expected at least one extracted keyframe JPEG under snapshots/")
	}
}

func TestPackageEvidenceTier1EdgeModeHonestNoFakeWatermark(t *testing.T) {
	requireFFmpegAndFFprobe(t)

	dir := t.TempDir()
	rawPath := filepath.Join(dir, "edge.mp4")
	makeSyntheticMP4(t, rawPath, "blue")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	zipBytes, res, err := PackageEvidenceToBytes(ctx, EvidenceRequest{
		EvidenceID:              "EV-EDGE-TIER1",
		DeviceID:                "cam-edge-1",
		DeviceName:              "Camera Edge ARM",
		RawVideoPath:            rawPath,
		AllowTranscodeWatermark: false, // Tier 1 ARM 0% encode!
		WantWatermark:           true,  // caller asked for watermark, must be honestly skipped
	})
	if err != nil {
		t.Fatalf("PackageEvidenceToBytes Tier 1 failed: %v", err)
	}
	if res.Watermarked {
		t.Fatalf("Tier 1 edge mode must report Watermarked=false")
	}
	if res.WatermarkSkippedReason != "edge_mode_no_transcode" {
		t.Fatalf("expected WatermarkSkippedReason=edge_mode_no_transcode, got %q", res.WatermarkSkippedReason)
	}

	verified, err := VerifyEvidenceZipBytes(zipBytes)
	if err != nil {
		t.Fatalf("VerifyEvidenceZipBytes failed: %v", err)
	}
	if _, exists := verified["watermarked_evidence.mp4"]; exists {
		t.Fatalf("Tier 1 edge mode must NEVER fabricate watermarked_evidence.mp4")
	}
	if verified["WATERMARK_SKIPPED_EDGE_MODE.txt"] == "" {
		t.Fatalf("Tier 1 edge mode must include WATERMARK_SKIPPED_EDGE_MODE.txt")
	}

	// Verify metadata.json explicitly records watermarked: false.
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "metadata.json" {
			rc, _ := f.Open()
			var meta MetadataManifest
			_ = json.NewDecoder(rc).Decode(&meta)
			_ = rc.Close()
			if meta.Watermarked {
				t.Fatalf("metadata.json must have watermarked=false in edge mode")
			}
		}
	}

	// Tamper detection test: corrupt 1 byte inside raw_evidence.mp4 in a rebuilt zip.
	var tampered bytes.Buffer
	zw := zip.NewWriter(&tampered)
	for _, f := range zr.File {
		rc, _ := f.Open()
		b := new(bytes.Buffer)
		_, _ = b.ReadFrom(rc)
		_ = rc.Close()
		data := b.Bytes()
		if f.Name == "raw_evidence.mp4" && len(data) > 10 {
			data[len(data)-1] ^= 0xFF
		}
		w, _ := zw.Create(f.Name)
		_, _ = w.Write(data)
	}
	_ = zw.Close()
	if _, err := VerifyEvidenceZipBytes(tampered.Bytes()); err == nil {
		t.Fatalf("expected VerifyEvidenceZipBytes to catch tampered raw_evidence.mp4")
	}
}

func TestBuildGrid2x2RealXstackAndSidecar(t *testing.T) {
	requireFFmpegAndFFprobe(t)

	dir := t.TempDir()
	c1 := filepath.Join(dir, "c1.mp4")
	c2 := filepath.Join(dir, "c2.mp4")
	c3 := filepath.Join(dir, "c3.mp4")
	c4 := filepath.Join(dir, "c4.mp4")
	makeSyntheticMP4(t, c1, "red")
	makeSyntheticMP4(t, c2, "green")
	makeSyntheticMP4(t, c3, "blue")
	makeSyntheticMP4(t, c4, "yellow")

	outMP4 := filepath.Join(dir, "grid2x2.mp4")

	// Guard: refuses transcode when AllowTranscode=false.
	if _, err := BuildGrid2x2(context.Background(), Grid2x2Request{
		Inputs:         []string{c1, c2, c3, c4},
		AllowTranscode: false,
		OutputPath:     outMP4,
	}); !errors.Is(err, ErrTranscodeDisabled) {
		t.Fatalf("expected ErrTranscodeDisabled when AllowTranscode=false, got %v", err)
	}

	// Verify xstack args explicitly.
	args, err := BuildGrid2x2Args(Grid2x2Request{
		Inputs:         []string{c1, c2, c3, c4},
		Labels:         []string{"Cam 1", "Cam 2", "Cam 3", "Cam 4"},
		AllowTranscode: true,
		OutputPath:     outMP4,
	})
	if err != nil {
		t.Fatalf("BuildGrid2x2Args failed: %v", err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "xstack=inputs=4") {
		t.Fatalf("expected xstack=inputs=4 in args: %s", joined)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	res, err := BuildGrid2x2(ctx, Grid2x2Request{
		Inputs:         []string{c1, c2, c3, c4},
		Labels:         []string{"Cam 1", "Cam 2", "Cam 3", "Cam 4"},
		DurationSec:    2,
		AllowTranscode: true,
		OutputPath:     outMP4,
	})
	if err != nil {
		t.Fatalf("BuildGrid2x2 failed: %v", err)
	}

	w, h, codec := ffprobeVideoDimensions(t, outMP4)
	if w != 1280 || h != 720 || codec != "h264" {
		t.Fatalf("grid-2x2 unexpected ffprobe output: %dx%d %s (want 1280x720 h264)", w, h, codec)
	}

	sidecarBytes, err := os.ReadFile(res.SidecarPath)
	if err != nil {
		t.Fatalf("read sidecar failed: %v", err)
	}
	mp4Bytes, err := os.ReadFile(outMP4)
	if err != nil {
		t.Fatalf("read output mp4 failed: %v", err)
	}
	actualSum := sha256Hex(mp4Bytes)
	if res.SHA256 != actualSum {
		t.Fatalf("result SHA256 mismatch: got %s want %s", res.SHA256, actualSum)
	}
	if !strings.HasPrefix(string(sidecarBytes), actualSum+"  grid2x2.mp4") {
		t.Fatalf("unexpected sidecar content: %q", string(sidecarBytes))
	}
}
