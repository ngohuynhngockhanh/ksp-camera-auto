package hik8000

import "testing"

func TestResolutionEnums(t *testing.T) {
	// Standard HCNetSDK.h codes
	stdCases := []struct {
		code uint8
		w, h int
	}{
		{0, 528, 384},
		{1, 352, 288},
		{3, 704, 576},
		{16, 640, 480},
		{19, 1280, 720},
		{27, 1920, 1080},
		{56, 2304, 1296},
		{64, 3840, 2160},
		{70, 2560, 1440},
		{86, 640, 360},
		{98, 2688, 1520},
		{169, 2944, 1656},
	}
	for _, tc := range stdCases {
		w, h, ok := ResolutionToWH(tc.code, false)
		if !ok || w != tc.w || h != tc.h {
			t.Errorf("ResolutionToWH(%d, false) = (%d,%d,%v), want (%d,%d,true)", tc.code, w, h, ok, tc.w, tc.h)
		}
	}

	// EZVIZ CS-H6c live-verified overrides (169 -> 2880x1616, 3 -> 768x432)
	if w, h, ok := ResolutionToWH(169, true); !ok || w != 2880 || h != 1616 {
		t.Errorf("EZVIZ ResolutionToWH(169) = (%d,%d,%v), want (2880,1616,true)", w, h, ok)
	}
	if w, h, ok := ResolutionToWH(3, true); !ok || w != 768 || h != 432 {
		t.Errorf("EZVIZ ResolutionToWH(3) = (%d,%d,%v), want (768,432,true)", w, h, ok)
	}

	// Reverse canonical mapping
	revCases := []struct {
		w, h int
		want uint8
	}{
		{2880, 1616, 169},
		{2944, 1656, 169},
		{768, 432, 3},
		{704, 576, 3},
		{1280, 720, 19},
		{1920, 1080, 27},
		{2560, 1440, 70},
		{3840, 2160, 64},
	}
	for _, tc := range revCases {
		got, ok := WHToResolution(tc.w, tc.h)
		if !ok || got != tc.want {
			t.Errorf("WHToResolution(%d,%d) = (%d,%v), want (%d,true)", tc.w, tc.h, got, ok, tc.want)
		}
	}
}

func TestBitrateAndFrameRateEnums(t *testing.T) {
	// Live EZVIZ CS-H6c bitrates: 0x16 (22) = 1792 Kbps, 0x11 (17) = 768 Kbps
	if got := BitrateKbpsFromWire(0x16); got != 1792 {
		t.Errorf("BitrateKbpsFromWire(0x16) = %d, want 1792", got)
	}
	if got := BitrateKbpsFromWire(0x11); got != 768 {
		t.Errorf("BitrateKbpsFromWire(0x11) = %d, want 768", got)
	}
	if got := BitrateKbpsFromWire(0x80000000 | (1500 * 1024)); got != 1500 {
		t.Errorf("BitrateKbpsFromWire(custom 1500) = %d, want 1500", got)
	}
	if got := BitrateKbpsToWire(2048); got != 23 {
		t.Errorf("BitrateKbpsToWire(2048) = %d, want 23", got)
	}
	if got := BitrateKbpsToWire(1500); got != (0x80000000 | (1500 * 1024)) {
		t.Errorf("BitrateKbpsToWire(1500) = 0x%x, want custom", got)
	}

	// Frame rate round-trip
	fpsCases := []struct {
		code uint32
		fps  int
	}{
		{0, 0},
		{10, 10},
		{11, 12},
		{14, 15},
		{13, 20},
		{17, 25},
		{18, 30},
	}
	for _, tc := range fpsCases {
		if got := FrameRateFromWire(tc.code); got != tc.fps {
			t.Errorf("FrameRateFromWire(%d) = %d, want %d", tc.code, got, tc.fps)
		}
		if got := FrameRateToWire(tc.fps); got != tc.code {
			t.Errorf("FrameRateToWire(%d) = %d, want %d", tc.fps, got, tc.code)
		}
	}

	// Codecs & EZVIZ detection
	if VideoEncTypeToCodec(10) != "H.265" || VideoEncTypeToCodec(1) != "H.264" || VideoEncTypeToCodec(0) != "H.264" {
		t.Errorf("unexpected video enc mapping")
	}
	if AudioEncTypeToCodec(7) != "AAC" || AudioEncTypeToCodec(2) != "G.711A" || AudioEncTypeToCodec(1) != "G.711U" {
		t.Errorf("unexpected audio enc mapping")
	}
	if !IsEZVIZModel("CS-H6c-R105-1J5WF", "") || !IsEZVIZModel("", "EZVIZ12345") || IsEZVIZModel("DS-2CD2143G0-I", "DS-2CD2143G0-I2024") {
		t.Errorf("IsEZVIZModel mismatch")
	}
}
