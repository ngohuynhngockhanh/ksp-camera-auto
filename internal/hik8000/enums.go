package hik8000

import (
	"math"
	"strings"
)

// IsEZVIZModel reports whether the given model or serial string identifies an
// EZVIZ camera (model/serial prefix "CS-" or containing "EZVIZ").
func IsEZVIZModel(model, serial string) bool {
	for _, s := range []string{model, serial} {
		up := strings.ToUpper(strings.TrimSpace(s))
		if up == "" {
			continue
		}
		if strings.HasPrefix(up, "CS-") || strings.Contains(up, "EZVIZ") {
			return true
		}
	}
	return false
}

type wh struct {
	w, h int
}

// hcResolutionTable maps NET_DVR_COMPRESSION_INFO_V30.byResolution codes
// (verified verbatim from HCNetSDK v6.1.9.4 incEn/HCNetSDK.h lines 9930-9983)
// to pixel width x height.
var hcResolutionTable = map[uint8]wh{
	0:   {528, 384},   // DCIF
	1:   {352, 288},   // CIF
	2:   {176, 144},   // QCIF
	3:   {704, 576},   // 4CIF (PAL D1; EZVIZ 16:9 sub-stream maps 3 -> 768x432)
	4:   {704, 288},   // 2CIF
	6:   {320, 240},   // QVGA
	7:   {160, 120},   // QQVGA
	12:  {384, 288},   // 384x288
	13:  {576, 576},   // 576x576
	16:  {640, 480},   // VGA
	17:  {1600, 1200}, // UXGA
	18:  {800, 600},   // SVGA
	19:  {1280, 720},  // HD720p
	20:  {1280, 960},  // XVGA
	21:  {1600, 900},  // HD900p
	22:  {1360, 1024}, // 1360x1024
	23:  {1536, 1536}, // 1536x1536
	24:  {1920, 1920}, // 1920x1920
	27:  {1920, 1080}, // HD1080p/i
	28:  {2560, 1920}, // 2560x1920
	29:  {1600, 304},  // 1600x304
	30:  {2048, 1536}, // 3MP 4:3
	31:  {2448, 2048}, // 2448x2048
	32:  {2448, 1200}, // 2448x1200
	33:  {2448, 800},  // 2448x800
	34:  {1024, 768},  // XGA
	35:  {1280, 1024}, // SXGA
	36:  {960, 576},   // WD1
	37:  {1920, 1080}, // 1080i
	38:  {1440, 900},  // WSXGA
	39:  {1920, 1080}, // HD_F
	40:  {1920, 540},  // HD_H
	41:  {960, 540},   // HD_Q
	42:  {2336, 1744}, // 2336x1744
	43:  {1920, 1456}, // 1920x1456
	44:  {2592, 2048}, // 2592x2048
	45:  {3296, 2472}, // 3296x2472
	46:  {1376, 768},  // 1376x768
	47:  {1366, 768},  // 1366x768
	48:  {1360, 768},  // 1360x768
	50:  {720, 720},   // 720x720
	51:  {1280, 1280}, // 1280x1280
	52:  {2048, 768},  // 2048x768
	53:  {2048, 2048}, // 2048x2048
	54:  {2560, 2048}, // 2560x2048
	55:  {3072, 2048}, // 3072x2048
	56:  {2304, 1296}, // 3MP 16:9
	57:  {1280, 800},  // WXGA
	58:  {1600, 600},  // 1600x600
	59:  {1600, 900},  // 1600x900
	60:  {2752, 2208}, // 2752x2208
	62:  {4000, 3000}, // 12MP
	63:  {4096, 2160}, // DCI 4K
	64:  {3840, 2160}, // 4K UHD
	65:  {4000, 2250}, // 4000x2250
	66:  {3072, 1728}, // 5MP 16:9
	67:  {2592, 1944}, // 5MP 4:3
	68:  {2464, 1520}, // 2464x1520
	69:  {1280, 1920}, // 1280x1920
	70:  {2560, 1440}, // 2K / 4MP 16:9
	71:  {1024, 1024}, // 1024x1024
	72:  {160, 128},   // 160x128
	73:  {324, 240},   // 324x240
	74:  {324, 256},   // 324x256
	75:  {336, 256},   // 336x256
	76:  {640, 512},   // 640x512
	77:  {2720, 2048}, // 2720x2048
	78:  {384, 256},   // 384x256
	79:  {384, 216},   // 384x216
	80:  {320, 256},   // 320x256
	81:  {320, 180},   // 320x180
	82:  {320, 192},   // 320x192
	83:  {512, 384},   // 512x384
	84:  {325, 256},   // 325x256
	85:  {256, 192},   // 256x192
	86:  {640, 360},   // nHD 16:9
	87:  {1776, 1340}, // 1776x1340
	88:  {1936, 1092}, // 1936x1092
	89:  {2080, 784},  // 2080x784
	90:  {2144, 604},  // 2144x604
	91:  {1920, 1200}, // WUXGA
	92:  {4064, 3040}, // 4064x3040
	93:  {3040, 3040}, // 3040x3040
	94:  {3072, 2304}, // 3072x2304
	95:  {3072, 1152}, // 3072x1152
	96:  {2560, 2560}, // 2560x2560
	97:  {2688, 1536}, // 2688x1536
	98:  {2688, 1520}, // 4MP Hikvision
	99:  {3072, 3072}, // 3072x3072
	100: {3392, 2008}, // 3392x2008
	101: {4000, 3080}, // 4000x3080
	102: {960, 720},   // 960x720
	103: {1024, 1536}, // 1024x1536
	104: {704, 1056},  // 704x1056
	105: {352, 528},   // 352x528
	106: {2048, 1530}, // 2048x1530
	107: {2560, 1600}, // WQXGA
	108: {2800, 2100}, // 2800x2100
	109: {4088, 4088}, // 4088x4088
	110: {4000, 3072}, // 4000x3072
	111: {960, 1080},  // 1080p Lite
	112: {640, 720},   // half 720p
	113: {640, 960},   // 640x960
	114: {320, 480},   // 320x480
	115: {3840, 2400}, // 3840x2400
	116: {3840, 1680}, // 3840x1680
	117: {2560, 1120}, // 2560x1120
	118: {704, 320},   // 704x320
	119: {1200, 1920}, // 1200x1920
	120: {480, 768},   // 480x768
	121: {768, 480},   // 768x480
	122: {320, 512},   // 320x512
	123: {512, 320},   // 512x320
	124: {4096, 1800}, // 4096x1800
	125: {1280, 560},  // 1280x560
	126: {2400, 3840}, // 2400x3840
	127: {480, 272},   // 480x272
	128: {512, 272},   // 512x272
	129: {2592, 2592}, // 2592x2592
	130: {1792, 2880}, // 1792x2880
	131: {1600, 2560}, // 1600x2560
	132: {2720, 1192}, // 2720x1192
	133: {2048, 1536}, // 3MP
	134: {2560, 1944}, // 5MP
	135: {2560, 960},  // 2560x960
	136: {2064, 1544}, // 2064x1544
	137: {4096, 1200}, // 4096x1200
	138: {3840, 1080}, // 3840x1080
	139: {2720, 800},  // 2720x800
	140: {512, 232},   // 512x232
	141: {704, 200},   // 704x200
	142: {512, 152},   // 512x152
	143: {2048, 896},  // 2048x896
	144: {2048, 600},  // 2048x600
	145: {1280, 376},  // 1280x376
	146: {2592, 1520}, // 2592x1520
	147: {2592, 1536}, // 2592x1536
	148: {3072, 8192}, // 3072x8192
	149: {768, 2048},  // 768x2048
	150: {8208, 3072}, // 8208x3072
	151: {4096, 1536}, // 4096x1536
	152: {6912, 2800}, // 6912x2800
	153: {3456, 1400}, // 3456x1400
	154: {480, 720},   // 480x720
	155: {800, 450},   // 800x450
	156: {480, 270},   // 480x270
	157: {2560, 1536}, // 2560x1536
	160: {3264, 2448}, // 8MP 4:3
	161: {288, 320},   // 288x320
	162: {144, 176},   // 144x176
	163: {480, 640},   // 480x640
	164: {240, 320},   // 240x320
	165: {120, 160},   // 120x160
	166: {576, 720},   // 576x720
	167: {720, 1280},  // 720x1280
	168: {576, 960},   // 576x960
	169: {2944, 1656}, // 5MP 16:9 (EZVIZ 3K CS-H6c maps 169 -> 2880x1616)
	170: {432, 240},   // 432x240
	171: {2160, 3840}, // 2160x3840
	172: {1080, 1920}, // 1080x1920
	173: {7008, 1080}, // 7008x1080
	174: {3504, 540},  // 3504x540
	175: {1752, 270},  // 1752x270
	176: {876, 135},   // 876x135
	177: {4096, 1440}, // 4096x1440
	178: {4096, 1080}, // 4096x1080
	179: {1536, 864},  // 1536x864
	180: {180, 240},   // 180x240
	181: {360, 480},   // 360x480
	182: {540, 720},   // 540x720
	183: {720, 960},   // 720x960
	184: {960, 1280},  // 960x1280
	185: {1080, 1440}, // 1080x1440
	186: {3200, 1800}, // 3200x1800
	187: {1752, 272},  // 1752x272
	188: {872, 136},   // 872x136
	189: {1280, 1440}, // 1280x1440
	190: {3520, 544},  // 3520x544
	191: {1728, 256},  // 1728x256
	192: {864, 128},   // 864x128
	193: {5470, 3684}, // 5470x3684
	194: {2560, 750},  // 2560x750
	195: {1600, 480},  // 1600x480
	196: {1024, 300},  // 1024x300
	197: {848, 480},   // 848x480
	198: {8160, 3616}, // 8160x3616
	199: {8160, 2304}, // 8160x2304
	200: {4064, 2560}, // 4064x2560
	201: {1400, 1050}, // SXGA+
	202: {2688, 1512}, // 2688x1512
	203: {704, 288},   // 704x288
	204: {1560, 656},  // 1560x656
	205: {3072, 1280}, // 3072x1280
	206: {4320, 1808}, // 4320x1808
	207: {6120, 2560}, // 6120x2560
	208: {1280, 960},  // 1280x960
	209: {3000, 3000}, // 3000x3000
	210: {2032, 3616}, // 2032x3616
	211: {7680, 4320}, // 8K UHD
	212: {5760, 3240}, // 5760x3240
	213: {3264, 1836}, // 3264x1836
	214: {2712, 1536}, // 2712x1536
	217: {1440, 812},  // 1440x812
	218: {8160, 2416}, // 8160x2416
	219: {5760, 1712}, // 5760x1712
	220: {4080, 1200}, // 4080x1200
	221: {6144, 2560}, // 6144x2560
	222: {1568, 656},  // 1568x656
	223: {4096, 1808}, // 4096x1808
	224: {2720, 1200}, // 2720x1200
	225: {2896, 848},  // 2896x848
	226: {2048, 608},  // 2048x608
	227: {3840, 1120}, // 3840x1120
	228: {2720, 784},  // 2720x784
	229: {1920, 560},  // 1920x560
	230: {1360, 400},  // 1360x400
	231: {704, 208},   // 704x208
	232: {496, 144},   // 496x144
	233: {352, 128},   // 352x128
	234: {512, 240},   // 512x240
	235: {512, 160},   // 512x160
	236: {368, 128},   // 368x128
	237: {256, 128},   // 256x128
	238: {2048, 592},  // 2048x592
	239: {1456, 416},  // 1456x416
	240: {1024, 304},  // 1024x304
	241: {1280, 368},  // 1280x368
	242: {912, 256},   // 912x256
	243: {640, 192},   // 640x192
	245: {576, 704},   // 576x704
}

// canonicalWHToCode maps width x height to the preferred canonical HCNetSDK
// byResolution enum code (resolving aliases such as 1920x1080 -> 27 instead of
// 37/39, and supporting EZVIZ CS-H6c live dimensions 2880x1616 -> 169 and
// 768x432 -> 3).
var canonicalWHToCode = func() map[wh]uint8 {
	m := make(map[wh]uint8, len(hcResolutionTable)+4)
	for code, dim := range hcResolutionTable {
		if _, exists := m[dim]; !exists {
			m[dim] = code
		}
	}
	// Canonical preferences where multiple codes share the same WxH.
	m[wh{1920, 1080}] = 27
	m[wh{1280, 720}] = 19
	m[wh{1280, 960}] = 20
	m[wh{1600, 900}] = 21
	m[wh{2048, 1536}] = 30
	m[wh{704, 576}] = 3
	m[wh{704, 480}] = 3
	m[wh{768, 432}] = 3
	m[wh{2944, 1656}] = 169
	m[wh{2880, 1616}] = 169
	m[wh{2560, 1440}] = 70
	m[wh{2304, 1296}] = 56
	m[wh{2688, 1520}] = 98
	m[wh{3840, 2160}] = 64
	m[wh{640, 480}] = 16
	m[wh{640, 360}] = 86
	return m
}()

// ResolutionToWH decodes a NET_DVR_COMPRESSION_INFO_V30.byResolution code into
// pixel width and height. When isEZVIZ is true, applies the live-verified EZVIZ
// CS-H6c 16:9 overrides (169 -> 2880x1616, 3 -> 768x432); otherwise uses the
// exact HCNetSDK.h table (169 -> 2944x1656, 3 -> 704x576).
func ResolutionToWH(code uint8, isEZVIZ bool) (width, height int, ok bool) {
	if isEZVIZ {
		switch code {
		case 169:
			return 2880, 1616, true
		case 3:
			return 768, 432, true
		}
	}
	dim, found := hcResolutionTable[code]
	if !found {
		return 0, 0, false
	}
	return dim.w, dim.h, true
}

// WHToResolution encodes pixel width and height into a canonical HCNetSDK
// byResolution code.
func WHToResolution(width, height int) (uint8, bool) {
	code, ok := canonicalWHToCode[wh{width, height}]
	return code, ok
}

// hcBitrateKbpsTable mirrors NET_DVR_COMPRESSION_INFO_V30.dwVideoBitrate
// enum indices 1..27 from HCNetSDK.h lines 10027-10028.
var hcBitrateKbpsTable = map[uint32]int{
	1:  16,
	2:  32,
	3:  48,
	4:  64,
	5:  80,
	6:  96,
	7:  128,
	8:  160,
	9:  192,
	10: 224,
	11: 256,
	12: 320,
	13: 384,
	14: 448,
	15: 512,
	16: 640,
	17: 768,
	18: 896,
	19: 1024,
	20: 1280,
	21: 1536,
	22: 1792,
	23: 2048,
	24: 3072,
	25: 4096,
	26: 8192,
	27: 16384,
}

var hcKbpsToBitrateCode = func() map[int]uint32 {
	m := make(map[int]uint32, len(hcBitrateKbpsTable))
	for code, kbps := range hcBitrateKbpsTable {
		m[kbps] = code
	}
	return m
}()

// BitrateKbpsFromWire decodes NET_DVR_COMPRESSION_INFO_V30.dwVideoBitrate into Kbps.
// Standard enum codes 1..27 map to fixed presets; bit 31 (0x80000000) denotes a
// custom user-defined bitrate in bits/sec where 1 Kbps = 1024 bps (verified from
// HCNetSDK QtDemo cchannelparams.cpp lines 928 & 989).
func BitrateKbpsFromWire(v uint32) int {
	if (v & 0x80000000) != 0 {
		raw := v & 0x7FFFFFFF
		if raw >= 1024 {
			return int(raw / 1024)
		}
		return int(raw)
	}
	return hcBitrateKbpsTable[v]
}

// BitrateKbpsToWire encodes Kbps into a NET_DVR_COMPRESSION_INFO_V30.dwVideoBitrate value.
// Exact standard preset values use their enum code (1..27); other values use the
// custom bit-31 encoding (0x80000000 | uint32(kbps*1024)).
func BitrateKbpsToWire(kbps int) uint32 {
	if kbps <= 0 {
		return 0
	}
	if code, ok := hcKbpsToBitrateCode[kbps]; ok {
		return code
	}
	if kbps < 16 {
		kbps = 16
	}
	return 0x80000000 | uint32(kbps*1024)
}

// hcFrameRateTable mirrors NET_DVR_COMPRESSION_INFO_V30.dwVideoFrameRate
// from HCNetSDK.h lines 10030-10031.
var hcFrameRateTable = map[uint32]int{
	0:          0, // full / sensor native
	1:          1, // 1/16 fps
	2:          1, // 1/8 fps
	3:          1, // 1/4 fps
	4:          1, // 1/2 fps
	5:          1,
	6:          2,
	7:          4,
	8:          6,
	9:          8,
	10:         10,
	11:         12,
	12:         16,
	13:         20,
	14:         15,
	15:         18,
	16:         22,
	17:         25,
	18:         30,
	19:         35,
	20:         40,
	21:         45,
	22:         50,
	23:         55,
	24:         60,
	25:         3,
	26:         5,
	27:         7,
	28:         9,
	29:         100,
	30:         120,
	31:         24,
	32:         48,
	33:         8, // 8.3 fps
	0xfffffffe: 0, // auto
}

// hcIntegralFrameRates holds non-fractional (code, fps) pairs for FrameRateToWire.
var hcIntegralFrameRates = []struct {
	code uint32
	fps  int
}{
	{5, 1}, {6, 2}, {25, 3}, {7, 4}, {26, 5}, {8, 6}, {27, 7}, {9, 8}, {28, 9},
	{10, 10}, {11, 12}, {14, 15}, {12, 16}, {15, 18}, {13, 20}, {16, 22}, {31, 24},
	{17, 25}, {18, 30}, {19, 35}, {20, 40}, {21, 45}, {32, 48}, {22, 50}, {23, 55},
	{24, 60}, {29, 100}, {30, 120},
}

// FrameRateFromWire decodes NET_DVR_COMPRESSION_INFO_V30.dwVideoFrameRate into integer FPS
// (0 means full/auto sensor frame rate).
func FrameRateFromWire(v uint32) int {
	if fps, ok := hcFrameRateTable[v]; ok {
		return fps
	}
	return 0
}

// FrameRateToWire encodes an integer FPS into the exact (or nearest) HCNetSDK
// dwVideoFrameRate enum code. fps <= 0 encodes to 0 (full frame rate).
func FrameRateToWire(fps int) uint32 {
	if fps <= 0 {
		return 0
	}
	bestCode := uint32(17) // 25fps default
	bestDiff := math.MaxInt
	for _, entry := range hcIntegralFrameRates {
		if entry.fps == fps {
			return entry.code
		}
		d := entry.fps - fps
		if d < 0 {
			d = -d
		}
		if d < bestDiff {
			bestDiff = d
			bestCode = entry.code
		}
	}
	return bestCode
}

// VideoEncTypeToCodec decodes NET_DVR_COMPRESSION_INFO_V30.byVideoEncType into
// kspcam's normalized codec string ("H.264", "H.265", "MJPEG", ...).
func VideoEncTypeToCodec(code uint8) string {
	switch code {
	case 0, 1:
		return "H.264"
	case 2:
		return "MPEG4"
	case 7:
		return "MJPEG"
	case 8:
		return "MPEG2"
	case 9:
		return "SVAC"
	case 10:
		return "H.265"
	default:
		return ""
	}
}

// CodecToVideoEncType encodes a kspcam codec string into byVideoEncType.
func CodecToVideoEncType(codec string) (uint8, bool) {
	switch strings.ToUpper(strings.TrimSpace(codec)) {
	case "H.264", "H.264H", "H.264B", "H264":
		return 1, true
	case "H.265", "H265", "HEVC":
		return 10, true
	case "MJPEG", "MJPG":
		return 7, true
	default:
		return 0, false
	}
}

// AudioEncTypeToCodec decodes NET_DVR_COMPRESSION_INFO_V30.byAudioEncType into
// a display codec name.
func AudioEncTypeToCodec(code uint8) string {
	switch code {
	case 0:
		return "G.722"
	case 1:
		return "G.711U"
	case 2:
		return "G.711A"
	case 5:
		return "MP2L2"
	case 6:
		return "G.726"
	case 7, 12, 13:
		return "AAC"
	case 8:
		return "PCM"
	case 14:
		return "Opus"
	case 15:
		return "MP3"
	default:
		return ""
	}
}

// BitrateTypeToMode decodes NET_DVR_COMPRESSION_INFO_V30.byBitrateType (0=VBR, 1=CBR).
func BitrateTypeToMode(code uint8) string {
	switch code {
	case 0:
		return "VBR"
	case 1:
		return "CBR"
	default:
		return ""
	}
}

// ModeToBitrateType encodes "VBR"/"CBR" into NET_DVR_COMPRESSION_INFO_V30.byBitrateType.
func ModeToBitrateType(mode string) (uint8, bool) {
	switch strings.ToUpper(strings.TrimSpace(mode)) {
	case "VBR":
		return 0, true
	case "CBR":
		return 1, true
	default:
		return 0, false
	}
}
