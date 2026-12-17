// Package forensic builds court-ready 6-part SHA-256 forensic evidence bundles
// and Tier 2/3 2x2 synchronized grid exports using safe direct FFmpeg argv calls
// (zero shell interpolation) and honest Tier 1 ARM raw-only mode.
package forensic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// ErrTranscodeDisabled is returned when a transcoding operation (burn-in watermark
// or 2x2 xstack grid) is requested while AllowTranscodeWatermark is false.
var ErrTranscodeDisabled = errors.New("forensic: server-side transcode is disabled (forensic.allow_transcode_watermark=false)")

var safeColorRe = regexp.MustCompile(`^[a-zA-Z0-9#]+(@[0-9]+(\.[0-9]+)?)?$`)

// PrivacyBox defines a solid redaction rectangle drawn via FFmpeg drawbox.
// Either pixel coordinates (X, Y, W, H > 0) or normalized coordinates
// (XNorm, YNorm, WNorm, HNorm in [0..1], with WNorm > 0 && HNorm > 0) may be supplied.
type PrivacyBox struct {
	X     int     `json:"x,omitempty"`
	Y     int     `json:"y,omitempty"`
	W     int     `json:"w,omitempty"`
	H     int     `json:"h,omitempty"`
	XNorm float64 `json:"x_norm,omitempty"`
	YNorm float64 `json:"y_norm,omitempty"`
	WNorm float64 `json:"w_norm,omitempty"`
	HNorm float64 `json:"h_norm,omitempty"`
	Color string  `json:"color,omitempty"`
}

// WatermarkOptions controls real FFmpeg drawtext forensic burn-in and optional
// drawbox privacy-zone redaction.
type WatermarkOptions struct {
	CameraName   string       `json:"camera_name"`
	EvidenceID   string       `json:"evidence_id"`
	Timestamp    string       `json:"timestamp"`
	ExtraLine    string       `json:"extra_line,omitempty"`
	FontFile     string       `json:"font_file,omitempty"`
	FontSize     int          `json:"font_size,omitempty"`
	PrivacyZones []PrivacyBox `json:"privacy_zones,omitempty"`
	FFmpegBin    string       `json:"-"`
}

// EscapeDrawtext safely escapes arbitrary user/metadata text for FFmpeg's
// drawtext filter value without ever touching a shell. Control characters
// (newlines, tabs, NUL) are stripped or collapsed to single spaces.
func EscapeDrawtext(s string) string {
	var clean strings.Builder
	clean.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			clean.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			continue
		default:
			clean.WriteRune(r)
		}
	}
	trimmed := strings.TrimSpace(clean.String())
	// Escape filtergraph & drawtext special characters in strict order.
	// Backslash first, then colon, single quote, percent (prevents %{...} expansion),
	// comma, semicolon, and brackets.
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`:`, `\:`,
		`'`, `\'`,
		`%`, `\%`,
		`,`, `\,`,
		`;`, `\;`,
		`[`, `\[`,
		`]`, `\]`,
	)
	return replacer.Replace(trimmed)
}

func escapeFilterPath(p string) string {
	// Normalize backslashes for FFmpeg filter path parsing on Windows too.
	s := filepath.ToSlash(strings.TrimSpace(p))
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`:`, `\:`,
		`'`, `\'`,
		`,`, `\,`,
		`;`, `\;`,
		`[`, `\[`,
		`]`, `\]`,
	)
	return replacer.Replace(s)
}

// resolveFontFile finds a usable TrueType font on Linux/Windows/macOS when FontFile
// is not explicitly provided. Returns "" if none of the known candidates exist
// (allowing FFmpeg's fontconfig default to take over).
func resolveFontFile(explicit string) string {
	if p := strings.TrimSpace(explicit); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			`C:\Windows\Fonts\arial.ttf`,
			`C:\Windows\Fonts\segoeui.ttf`,
			`C:\Windows\Fonts\tahoma.ttf`,
		}
	} else {
		candidates = []string{
			"/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
			"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
			"/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf",
			"/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf",
			"/usr/share/fonts/truetype/freefont/FreeSans.ttf",
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func sanitizeDrawboxColor(raw string) string {
	c := strings.TrimSpace(raw)
	if c == "" || !safeColorRe.MatchString(c) {
		return "black@1.0"
	}
	return c
}

// BuildPrivacyDrawboxFilters constructs safe FFmpeg drawbox filter clauses for
// each valid privacy zone rectangle.
func BuildPrivacyDrawboxFilters(zones []PrivacyBox) []string {
	var out []string
	for _, z := range zones {
		color := sanitizeDrawboxColor(z.Color)
		if z.WNorm > 0 && z.HNorm > 0 {
			xn := clamp01(z.XNorm)
			yn := clamp01(z.YNorm)
			wn := clamp01(z.WNorm)
			hn := clamp01(z.HNorm)
			if wn <= 0 || hn <= 0 {
				continue
			}
			out = append(out, fmt.Sprintf(
				"drawbox=x=iw*%.4f:y=ih*%.4f:w=iw*%.4f:h=ih*%.4f:color=%s:t=fill",
				xn, yn, wn, hn, color,
			))
			continue
		}
		if z.W > 0 && z.H > 0 {
			x := z.X
			y := z.Y
			if x < 0 {
				x = 0
			}
			if y < 0 {
				y = 0
			}
			out = append(out, fmt.Sprintf(
				"drawbox=x=%d:y=%d:w=%d:h=%d:color=%s:t=fill",
				x, y, z.W, z.H, color,
			))
		}
	}
	return out
}

// BuildWatermarkFilter builds the complete -vf filterchain containing optional
// Privacy Zone drawbox filters followed by real FFmpeg drawtext overlays
// (timestamp + camera name + evidence ID).
func BuildWatermarkFilter(opts WatermarkOptions) string {
	filters := BuildPrivacyDrawboxFilters(opts.PrivacyZones)

	fontSize := opts.FontSize
	if fontSize <= 0 {
		fontSize = 20
	}
	if fontSize < 10 {
		fontSize = 10
	}
	if fontSize > 72 {
		fontSize = 72
	}

	fontPart := ""
	if ff := resolveFontFile(opts.FontFile); ff != "" {
		fontPart = "fontfile='" + escapeFilterPath(ff) + "':"
	}

	cam := strings.TrimSpace(opts.CameraName)
	if cam == "" {
		cam = "Camera"
	}
	evID := strings.TrimSpace(opts.EvidenceID)
	if evID == "" {
		evID = "EVIDENCE"
	}
	ts := strings.TrimSpace(opts.Timestamp)

	line1 := fmt.Sprintf("EVIDENCE %s | %s", evID, cam)
	if ts != "" {
		line1 = fmt.Sprintf("%s | %s | %s", ts, cam, evID)
	}

	dt1 := fmt.Sprintf(
		"drawtext=%stext='%s':x=16:y=16:fontsize=%d:fontcolor=white:box=1:boxcolor=black@0.6:boxborderw=6",
		fontPart, EscapeDrawtext(line1), fontSize,
	)
	filters = append(filters, dt1)

	if extra := strings.TrimSpace(opts.ExtraLine); extra != "" {
		subSize := fontSize - 4
		if subSize < 10 {
			subSize = 10
		}
		dt2 := fmt.Sprintf(
			"drawtext=%stext='%s':x=16:y=h-th-16:fontsize=%d:fontcolor=white@0.92:box=1:boxcolor=black@0.55:boxborderw=5",
			fontPart, EscapeDrawtext(extra), subSize,
		)
		filters = append(filters, dt2)
	}

	return strings.Join(filters, ",")
}

// BuildWatermarkArgs constructs the exact FFmpeg argv slice for burn-in forensic
// watermarking (passed directly to exec.CommandContext without a shell).
func BuildWatermarkArgs(inputPath, outputPath string, opts WatermarkOptions) []string {
	vf := BuildWatermarkFilter(opts)
	return []string{
		"-y",
		"-hide_banner",
		"-loglevel", "error",
		"-i", inputPath,
		"-vf", vf,
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "23",
		"-pix_fmt", "yuv420p",
		"-c:a", "copy",
		"-movflags", "+faststart",
		outputPath,
	}
}

func resolveFFmpegBin(override string) string {
	if b := strings.TrimSpace(override); b != "" {
		return b
	}
	return "ffmpeg"
}

// ApplyWatermark runs real FFmpeg drawtext (+ optional privacy drawbox) transcode
// from inputPath into outputPath. Never invokes a shell.
func ApplyWatermark(ctx context.Context, inputPath, outputPath string, opts WatermarkOptions) error {
	if strings.TrimSpace(inputPath) == "" || strings.TrimSpace(outputPath) == "" {
		return errors.New("forensic: inputPath and outputPath are required")
	}
	bin := resolveFFmpegBin(opts.FFmpegBin)
	args := BuildWatermarkArgs(inputPath, outputPath, opts)
	cmd := exec.CommandContext(ctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 512 {
			msg = msg[:512]
		}
		if msg != "" {
			return fmt.Errorf("forensic: ffmpeg watermark failed: %w (%s)", err, msg)
		}
		return fmt.Errorf("forensic: ffmpeg watermark failed: %w", err)
	}
	return nil
}

// ExtractKeyframes extracts up to maxFrames keyframe JPEGs from inputPath into
// outDir (named keyframe_001.jpg, keyframe_002.jpg, ...) via direct FFmpeg argv.
func ExtractKeyframes(ctx context.Context, ffmpegBin, inputPath, outDir string, maxFrames int) ([]string, error) {
	if strings.TrimSpace(inputPath) == "" || strings.TrimSpace(outDir) == "" {
		return nil, errors.New("forensic: inputPath and outDir are required")
	}
	if maxFrames <= 0 {
		maxFrames = 4
	}
	if maxFrames > 12 {
		maxFrames = 12
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	bin := resolveFFmpegBin(ffmpegBin)
	pattern := filepath.Join(outDir, "keyframe_%03d.jpg")

	run := func(args []string) error {
		cmd := exec.CommandContext(ctx, bin, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if len(msg) > 300 {
				msg = msg[:300]
			}
			return fmt.Errorf("%w (%s)", err, msg)
		}
		return nil
	}

	// Prefer I-frames (keyframes) directly using -skip_frame nokey for minimal CPU decode.
	args := []string{
		"-y",
		"-hide_banner",
		"-loglevel", "error",
		"-skip_frame", "nokey",
		"-i", inputPath,
		"-vsync", "vfr",
		"-frames:v", strconv.Itoa(maxFrames),
		"-q:v", "3",
		pattern,
	}
	_ = run(args)

	files := listJPGFiles(outDir)
	if len(files) == 0 {
		// Fallback: extract first decodable frame if stream had no flagged keyframes.
		fbArgs := []string{
			"-y",
			"-hide_banner",
			"-loglevel", "error",
			"-i", inputPath,
			"-frames:v", "1",
			"-q:v", "3",
			filepath.Join(outDir, "keyframe_001.jpg"),
		}
		if err := run(fbArgs); err != nil {
			return nil, fmt.Errorf("forensic: extract keyframes failed: %w", err)
		}
		files = listJPGFiles(outDir)
	}
	return files, nil
}

func listJPGFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(strings.ToLower(name), ".jpg") || strings.HasSuffix(strings.ToLower(name), ".jpeg") {
			out = append(out, filepath.Join(dir, name))
		}
	}
	sort.Strings(out)
	return out
}
