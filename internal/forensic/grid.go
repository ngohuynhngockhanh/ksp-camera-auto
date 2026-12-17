package forensic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Grid2x2Request configures a Tier 2/3 server-side 2x2 forensic video grid export
// (1280x720 MP4 via FFmpeg xstack=inputs=4 plus .sha256 sidecar).
type Grid2x2Request struct {
	Inputs         []string // 1..4 video file paths; fewer than 4 are padded with black 640x360 tiles
	Labels         []string // optional quadrant labels (top-left of each tile)
	DurationSec    float64  // optional duration cap (seconds, clamped <= 600)
	AllowTranscode bool     // must mirror cfg.Forensic.AllowTranscodeWatermark
	OutputPath     string
	FFmpegBin      string
	FontFile       string
}

// Grid2x2Result describes the generated 1280x720 2x2 grid MP4 and its .sha256 sidecar.
type Grid2x2Result struct {
	OutputPath  string `json:"output_path"`
	SidecarPath string `json:"sidecar_path"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
}

// BuildGrid2x2Args builds the exact FFmpeg argv slice for a 1280x720 2x2 xstack
// composite video (4 tiles of 640x360 arranged as 0_0|w0_0|0_h0|w0_h0).
// Fails closed with ErrTranscodeDisabled if AllowTranscode is false.
func BuildGrid2x2Args(req Grid2x2Request) ([]string, error) {
	if !req.AllowTranscode {
		return nil, ErrTranscodeDisabled
	}
	if strings.TrimSpace(req.OutputPath) == "" {
		return nil, errors.New("forensic: output path is required for grid 2x2")
	}
	var validInputs []string
	for _, in := range req.Inputs {
		if trimmed := strings.TrimSpace(in); trimmed != "" {
			validInputs = append(validInputs, trimmed)
		}
	}
	if len(validInputs) == 0 {
		return nil, errors.New("forensic: at least 1 input clip is required for grid 2x2")
	}
	if len(validInputs) > 4 {
		validInputs = validInputs[:4]
	}

	args := []string{"-y", "-hide_banner", "-loglevel", "error"}
	for _, in := range validInputs {
		args = append(args, "-i", in)
	}
	// Pad remaining slots up to 4 with synthetic black lavfi tiles so xstack=inputs=4 always succeeds.
	for i := len(validInputs); i < 4; i++ {
		args = append(args, "-f", "lavfi", "-i", "color=c=black:s=640x360:r=15")
	}

	fontPart := ""
	if ff := resolveFontFile(req.FontFile); ff != "" {
		fontPart = "fontfile='" + escapeFilterPath(ff) + "':"
	}

	var filterParts []string
	for i := 0; i < 4; i++ {
		chain := fmt.Sprintf("[%d:v]scale=640:360:force_original_aspect_ratio=decrease,pad=640:360:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1", i)
		if i < len(req.Labels) {
			if lbl := strings.TrimSpace(req.Labels[i]); lbl != "" {
				chain += fmt.Sprintf(",drawtext=%stext='%s':x=10:y=10:fontsize=16:fontcolor=white:box=1:boxcolor=black@0.55:boxborderw=4", fontPart, EscapeDrawtext(lbl))
			}
		}
		chain += fmt.Sprintf("[v%d]", i)
		filterParts = append(filterParts, chain)
	}
	filterParts = append(filterParts, "[v0][v1][v2][v3]xstack=inputs=4:layout=0_0|w0_0|0_h0|w0_h0:shortest=1[outv]")

	args = append(args,
		"-filter_complex", strings.Join(filterParts, ";"),
		"-map", "[outv]",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "24",
		"-pix_fmt", "yuv420p",
		"-an",
		"-movflags", "+faststart",
	)
	if req.DurationSec > 0 {
		dur := req.DurationSec
		if dur > 600 {
			dur = 600
		}
		args = append(args, "-t", strconv.FormatFloat(dur, 'f', 2, 64))
	}
	args = append(args, req.OutputPath)
	return args, nil
}

// BuildGrid2x2 runs FFmpeg xstack=inputs=4 to produce a 1280x720 MP4 at
// req.OutputPath and writes a matching "<OutputPath>.sha256" sidecar file.
func BuildGrid2x2(ctx context.Context, req Grid2x2Request) (Grid2x2Result, error) {
	args, err := BuildGrid2x2Args(req)
	if err != nil {
		return Grid2x2Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(req.OutputPath), 0o755); err != nil {
		return Grid2x2Result{}, fmt.Errorf("forensic: mkdir grid output dir: %w", err)
	}

	bin := resolveFFmpegBin(req.FFmpegBin)
	cmd := exec.CommandContext(ctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 512 {
			msg = msg[:512]
		}
		if msg != "" {
			return Grid2x2Result{}, fmt.Errorf("forensic: ffmpeg grid-2x2 failed: %w (%s)", err, msg)
		}
		return Grid2x2Result{}, fmt.Errorf("forensic: ffmpeg grid-2x2 failed: %w", err)
	}

	data, err := os.ReadFile(req.OutputPath)
	if err != nil {
		return Grid2x2Result{}, fmt.Errorf("forensic: read grid output: %w", err)
	}
	if len(data) == 0 {
		return Grid2x2Result{}, errors.New("forensic: grid output MP4 is empty")
	}

	sum := sha256Hex(data)
	sidecarPath := req.OutputPath + ".sha256"
	sidecarContent := fmt.Sprintf("%s  %s\n", sum, filepath.Base(req.OutputPath))
	if err := os.WriteFile(sidecarPath, []byte(sidecarContent), 0o640); err != nil {
		return Grid2x2Result{}, fmt.Errorf("forensic: write sha256 sidecar: %w", err)
	}

	return Grid2x2Result{
		OutputPath:  req.OutputPath,
		SidecarPath: sidecarPath,
		SHA256:      sum,
		SizeBytes:   int64(len(data)),
		Width:       1280,
		Height:      720,
	}, nil
}
