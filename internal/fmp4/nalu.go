package fmp4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
)

// H264SPSInfo holds parsed fields from an H.264 Sequence Parameter Set (NALU type 7).
type H264SPSInfo struct {
	ProfileIDC           uint8
	ConstraintFlags      uint8
	LevelIDC             uint8
	ChromaFormatIDC      uint8
	BitDepthLumaMinus8   uint8
	BitDepthChromaMinus8 uint8
	Width                int
	Height               int
}

// CodecString returns the RFC 6381 codec string (e.g. "avc1.640028").
func (s H264SPSInfo) CodecString() string {
	return fmt.Sprintf("avc1.%02X%02X%02X", s.ProfileIDC, s.ConstraintFlags, s.LevelIDC)
}

// H265SPSInfo holds parsed fields from an H.265/HEVC Sequence Parameter Set (NALU type 33).
type H265SPSInfo struct {
	MaxSubLayersMinus1        uint8
	TemporalIDNestingFlag     uint8
	GeneralProfileSpace       uint8
	GeneralTierFlag           uint8
	GeneralProfileIDC         uint8
	GeneralProfileCompatFlags uint32
	GeneralConstraintFlags    [6]byte
	GeneralLevelIDC           uint8
	ChromaFormatIDC           uint8
	BitDepthLumaMinus8        uint8
	BitDepthChromaMinus8      uint8
	Width                     int
	Height                    int
}

// CodecString returns the RFC 6381 / ISO 14496-15 Annex E.3 HEVC hvc1 codec
// string (e.g. "hvc1.1.6.L120.90"). Always uses "hvc1" (never "hev1") for
// Safari/iOS ManagedMediaSource compatibility.
func (s H265SPSInfo) CodecString() string {
	spacePrefix := ""
	switch s.GeneralProfileSpace {
	case 1:
		spacePrefix = "A"
	case 2:
		spacePrefix = "B"
	case 3:
		spacePrefix = "C"
	}
	tierChar := 'L'
	if s.GeneralTierFlag != 0 {
		tierChar = 'H'
	}
	// ISO/IEC 14496-15 E.3: general_profile_compatibility_flags is encoded in
	// hex with bit order reversed (MSB -> bit 0).
	compatRev := bits.Reverse32(s.GeneralProfileCompatFlags)

	// Strip trailing zero bytes from the 6-byte constraint indicator flags.
	lastNonZero := -1
	for i := len(s.GeneralConstraintFlags) - 1; i >= 0; i-- {
		if s.GeneralConstraintFlags[i] != 0 {
			lastNonZero = i
			break
		}
	}
	out := fmt.Sprintf("hvc1.%s%d.%X.%c%d", spacePrefix, s.GeneralProfileIDC, compatRev, tierChar, s.GeneralLevelIDC)
	if lastNonZero < 0 {
		out += ".0"
	} else {
		for i := 0; i <= lastNonZero; i++ {
			out += fmt.Sprintf(".%02X", s.GeneralConstraintFlags[i])
		}
	}
	return out
}

// AACInfo holds audio parameters extracted from an ADTS header or explicit config.
type AACInfo struct {
	ObjectType int // 2 = AAC-LC
	SampleRate int
	Channels   int
}

var aacSampleRates = [13]int{
	96000, 88200, 64000, 48000, 44100, 32000,
	24000, 22050, 16000, 12000, 11025, 8000, 7350,
}

// SplitAnnexB splits an Annex-B H.264/H.265 bitstream on 3-byte (00 00 01) and
// 4-byte (00 00 00 01) start codes and returns slices of the raw NALUs without
// start codes. Empty NALUs are omitted.
func SplitAnnexB(data []byte) [][]byte {
	var nalus [][]byte
	n := len(data)
	i := 0
	start := -1

	for i+2 < n {
		if data[i] == 0 && data[i+1] == 0 {
			if data[i+2] == 1 {
				start = i + 3
				i = start
				break
			}
			if i+3 < n && data[i+2] == 0 && data[i+3] == 1 {
				start = i + 4
				i = start
				break
			}
		}
		i++
	}
	if start < 0 {
		return nil
	}

	for i+2 < n {
		if data[i] == 0 && data[i+1] == 0 {
			if data[i+2] == 1 {
				end := i
				for end > start && data[end-1] == 0 {
					end--
				}
				if end > start {
					nalus = append(nalus, data[start:end])
				}
				start = i + 3
				i = start
				continue
			}
			if i+3 < n && data[i+2] == 0 && data[i+3] == 1 {
				end := i
				for end > start && data[end-1] == 0 {
					end--
				}
				if end > start {
					nalus = append(nalus, data[start:end])
				}
				start = i + 4
				i = start
				continue
			}
		}
		i++
	}

	if start < n {
		end := n
		for end > start && data[end-1] == 0 {
			end--
		}
		if end > start {
			nalus = append(nalus, data[start:end])
		}
	}
	return nalus
}

func appendUniqueNALU(dst [][]byte, nalu []byte, limit int) ([][]byte, bool) {
	if len(nalu) == 0 || (limit > 0 && len(dst) >= limit) {
		return dst, false
	}
	for _, existing := range dst {
		if bytes.Equal(existing, nalu) {
			return dst, false
		}
	}
	return append(dst, append([]byte(nil), nalu...)), true
}

// ExtractAllH264ParamSets extracts copies of all unique SPS (type 7) and PPS
// (type 8) NALUs found in an Annex-B H.264 bitstream, preserving encounter order.
func ExtractAllH264ParamSets(annexB []byte) (spss, ppss [][]byte) {
	for _, nalu := range SplitAnnexB(annexB) {
		if len(nalu) == 0 {
			continue
		}
		switch nalu[0] & 0x1F {
		case 7:
			spss, _ = appendUniqueNALU(spss, nalu, 31)
		case 8:
			ppss, _ = appendUniqueNALU(ppss, nalu, 64)
		}
	}
	return spss, ppss
}

// ExtractAllH265ParamSets extracts copies of all unique VPS (type 32), SPS
// (type 33), and PPS (type 34) NALUs found in an Annex-B H.265/HEVC bitstream,
// preserving encounter order.
func ExtractAllH265ParamSets(annexB []byte) (vpss, spss, ppss [][]byte) {
	for _, nalu := range SplitAnnexB(annexB) {
		if len(nalu) < 2 {
			continue
		}
		switch (nalu[0] >> 1) & 0x3F {
		case 32:
			vpss, _ = appendUniqueNALU(vpss, nalu, 16)
		case 33:
			spss, _ = appendUniqueNALU(spss, nalu, 16)
		case 34:
			ppss, _ = appendUniqueNALU(ppss, nalu, 64)
		}
	}
	return vpss, spss, ppss
}

// HasLeadingNonVCL reports whether the first Annex-B NALU in data is a non-VCL
// NALU (e.g. VPS/SPS/PPS/AUD/SEI), allowing callers to skip full-frame parameter
// set scans on ordinary VCL-only P-frames in O(1).
func HasLeadingNonVCL(annexB []byte, isHEVC bool) bool {
	n := len(annexB)
	start := -1
	for i := 0; i+2 < n && i < 64; i++ {
		if annexB[i] == 0 && annexB[i+1] == 0 {
			if annexB[i+2] == 1 {
				start = i + 3
				break
			}
			if i+3 < n && annexB[i+2] == 0 && annexB[i+3] == 1 {
				start = i + 4
				break
			}
		}
	}
	if start < 0 || start >= n {
		return false
	}
	if isHEVC {
		nt := (annexB[start] >> 1) & 0x3F
		return nt >= 32
	}
	nt := annexB[start] & 0x1F
	return nt < 1 || nt > 5
}

// ExtractH264ParamSets extracts copies of the first SPS (type 7) and PPS (type 8)
// found in an Annex-B H.264 bitstream.
func ExtractH264ParamSets(annexB []byte) (sps, pps []byte) {
	for _, nalu := range SplitAnnexB(annexB) {
		if len(nalu) == 0 {
			continue
		}
		switch nalu[0] & 0x1F {
		case 7:
			if sps == nil {
				sps = append([]byte(nil), nalu...)
			}
		case 8:
			if pps == nil {
				pps = append([]byte(nil), nalu...)
			}
		}
		if sps != nil && pps != nil {
			break
		}
	}
	return sps, pps
}

// ExtractH265ParamSets extracts copies of the first VPS (type 32), SPS (type 33),
// and PPS (type 34) found in an Annex-B H.265/HEVC bitstream.
func ExtractH265ParamSets(annexB []byte) (vps, sps, pps []byte) {
	for _, nalu := range SplitAnnexB(annexB) {
		if len(nalu) < 2 {
			continue
		}
		switch (nalu[0] >> 1) & 0x3F {
		case 32:
			if vps == nil {
				vps = append([]byte(nil), nalu...)
			}
		case 33:
			if sps == nil {
				sps = append([]byte(nil), nalu...)
			}
		case 34:
			if pps == nil {
				pps = append([]byte(nil), nalu...)
			}
		}
		if vps != nil && sps != nil && pps != nil {
			break
		}
	}
	return vps, sps, pps
}

// AnnexBToAVCC converts an Annex-B H.264 or H.265 access unit into 4-byte
// big-endian length-prefixed AVCC/HVCC sample bytes suitable for fMP4 mdat and
// WebCodecs EncodedVideoChunk. When stripParamSets is true, out-of-band parameter
// sets (SPS/PPS for H.264; VPS/SPS/PPS for H.265) and access unit delimiters
// (AUD) are stripped to comply strictly with avc1/hvc1 sample entries.
// It also reports whether an IDR/IRAP keyframe slice NALU was observed.
func AnnexBToAVCC(annexB []byte, isHEVC bool, stripParamSets bool) ([]byte, bool) {
	nalus := SplitAnnexB(annexB)
	if len(nalus) == 0 {
		return nil, false
	}

	totalLen := 0
	filtered := nalus[:0]
	hasKeyframe := false

	for _, nalu := range nalus {
		if len(nalu) == 0 {
			continue
		}
		if isHEVC {
			if len(nalu) < 2 {
				continue
			}
			nt := (nalu[0] >> 1) & 0x3F
			if nt >= 16 && nt <= 21 {
				hasKeyframe = true
			}
			if stripParamSets && (nt == 32 || nt == 33 || nt == 34 || nt == 35) {
				continue
			}
		} else {
			nt := nalu[0] & 0x1F
			if nt == 5 {
				hasKeyframe = true
			}
			if stripParamSets && (nt == 7 || nt == 8 || nt == 9) {
				continue
			}
		}
		filtered = append(filtered, nalu)
		totalLen += 4 + len(nalu)
	}

	if totalLen == 0 {
		return nil, hasKeyframe
	}

	out := make([]byte, totalLen)
	off := 0
	for _, nalu := range filtered {
		binary.BigEndian.PutUint32(out[off:off+4], uint32(len(nalu)))
		off += 4
		copy(out[off:], nalu)
		off += len(nalu)
	}
	return out, hasKeyframe
}

// ParseH264SPS parses profile/constraint/level and cropped display dimensions
// from a raw H.264 SPS NALU (without Annex-B start code).
func ParseH264SPS(sps []byte) (H264SPSInfo, error) {
	if len(sps) < 4 {
		return H264SPSInfo{}, errors.New("fmp4: H.264 SPS too short")
	}
	if sps[0]&0x1F != 7 {
		return H264SPSInfo{}, fmt.Errorf("fmp4: expected H.264 SPS NALU type 7, got %d", sps[0]&0x1F)
	}
	rbsp := removeEPB(sps[1:])
	if len(rbsp) < 3 {
		return H264SPSInfo{}, errors.New("fmp4: H.264 SPS RBSP too short")
	}

	info := H264SPSInfo{
		ProfileIDC:      rbsp[0],
		ConstraintFlags: rbsp[1],
		LevelIDC:        rbsp[2],
		ChromaFormatIDC: 1, // default 4:2:0 when not high profile
	}

	br := newBitReader(rbsp[3:])
	if _, ok := br.readUE(); !ok { // seq_parameter_set_id
		return info, errors.New("fmp4: H.264 SPS truncated at sps_id")
	}

	separateColourPlane := uint8(0)
	if isH264HighProfile(info.ProfileIDC) {
		cf, ok := br.readUE()
		if !ok {
			return info, errors.New("fmp4: H.264 SPS truncated at chroma_format_idc")
		}
		info.ChromaFormatIDC = uint8(cf)
		if cf == 3 {
			b, ok := br.readBit()
			if !ok {
				return info, errors.New("fmp4: H.264 SPS truncated at separate_colour_plane_flag")
			}
			separateColourPlane = b
		}
		bdLuma, ok := br.readUE()
		if !ok {
			return info, errors.New("fmp4: H.264 SPS truncated at bit_depth_luma")
		}
		bdChroma, ok := br.readUE()
		if !ok {
			return info, errors.New("fmp4: H.264 SPS truncated at bit_depth_chroma")
		}
		info.BitDepthLumaMinus8 = uint8(bdLuma)
		info.BitDepthChromaMinus8 = uint8(bdChroma)

		if !br.skipBits(1) { // qpprime_y_zero_transform_bypass_flag
			return info, errors.New("fmp4: H.264 SPS truncated at qpprime")
		}
		scalingPresent, ok := br.readBit()
		if !ok {
			return info, errors.New("fmp4: H.264 SPS truncated at scaling_matrix_present")
		}
		if scalingPresent == 1 {
			count := 8
			if info.ChromaFormatIDC == 3 {
				count = 12
			}
			for i := 0; i < count; i++ {
				present, ok := br.readBit()
				if !ok {
					return info, errors.New("fmp4: H.264 SPS truncated in scaling list")
				}
				if present == 1 {
					size := 16
					if i >= 6 {
						size = 64
					}
					if !skipH264ScalingList(&br, size) {
						return info, errors.New("fmp4: H.264 SPS truncated in scaling list entries")
					}
				}
			}
		}
	}

	if _, ok := br.readUE(); !ok { // log2_max_frame_num_minus4
		return info, errors.New("fmp4: H.264 SPS truncated at log2_max_frame_num")
	}
	pocType, ok := br.readUE()
	if !ok {
		return info, errors.New("fmp4: H.264 SPS truncated at pic_order_cnt_type")
	}
	switch pocType {
	case 0:
		if _, ok := br.readUE(); !ok {
			return info, errors.New("fmp4: H.264 SPS truncated at poc_lsb")
		}
	case 1:
		if !br.skipBits(1) {
			return info, errors.New("fmp4: H.264 SPS truncated at delta_pic_order")
		}
		if _, ok := br.readSE(); !ok {
			return info, errors.New("fmp4: H.264 SPS truncated at offset_for_non_ref_pic")
		}
		if _, ok := br.readSE(); !ok {
			return info, errors.New("fmp4: H.264 SPS truncated at offset_for_top_to_bottom")
		}
		numRef, ok := br.readUE()
		if !ok || numRef > 256 {
			return info, errors.New("fmp4: H.264 SPS invalid num_ref_frames_in_pic_order_cnt_cycle")
		}
		for i := uint64(0); i < numRef; i++ {
			if _, ok := br.readSE(); !ok {
				return info, errors.New("fmp4: H.264 SPS truncated in poc cycle")
			}
		}
	}

	if _, ok := br.readUE(); !ok { // max_num_ref_frames
		return info, errors.New("fmp4: H.264 SPS truncated at max_num_ref_frames")
	}
	if !br.skipBits(1) { // gaps_in_frame_num_value_allowed_flag
		return info, errors.New("fmp4: H.264 SPS truncated at gaps_in_frame_num")
	}
	picW, ok := br.readUE()
	if !ok {
		return info, errors.New("fmp4: H.264 SPS truncated at pic_width_in_mbs")
	}
	picH, ok := br.readUE()
	if !ok {
		return info, errors.New("fmp4: H.264 SPS truncated at pic_height_in_map_units")
	}
	frameMbsOnly, ok := br.readBit()
	if !ok {
		return info, errors.New("fmp4: H.264 SPS truncated at frame_mbs_only_flag")
	}
	if frameMbsOnly == 0 {
		if !br.skipBits(1) { // mb_adaptive_frame_field_flag
			return info, errors.New("fmp4: H.264 SPS truncated at mb_adaptive")
		}
	}
	if !br.skipBits(1) { // direct_8x8_inference_flag
		return info, errors.New("fmp4: H.264 SPS truncated at direct_8x8")
	}

	width := int(picW+1) * 16
	height := int(2-frameMbsOnly) * int(picH+1) * 16

	cropFlag, ok := br.readBit()
	if !ok {
		return info, errors.New("fmp4: H.264 SPS truncated at frame_cropping_flag")
	}
	if cropFlag == 1 {
		cLeft, ok1 := br.readUE()
		cRight, ok2 := br.readUE()
		cTop, ok3 := br.readUE()
		cBottom, ok4 := br.readUE()
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return info, errors.New("fmp4: H.264 SPS truncated at crop offsets")
		}
		chromaArrayType := info.ChromaFormatIDC
		if separateColourPlane == 1 {
			chromaArrayType = 0
		}
		cropUnitX := 1
		cropUnitY := int(2 - frameMbsOnly)
		switch chromaArrayType {
		case 1:
			cropUnitX = 2
			cropUnitY = 2 * int(2-frameMbsOnly)
		case 2:
			cropUnitX = 2
			cropUnitY = int(2 - frameMbsOnly)
		}
		width -= int(cLeft+cRight) * cropUnitX
		height -= int(cTop+cBottom) * cropUnitY
	}
	if width <= 0 || height <= 0 {
		return info, fmt.Errorf("fmp4: H.264 SPS computed invalid dimensions %dx%d", width, height)
	}
	info.Width = width
	info.Height = height
	return info, nil
}

// BuildAVCC constructs the ISO/IEC 14496-15 AVCDecoderConfigurationRecord
// (payload of the avcC box) from raw H.264 SPS and PPS NALUs.
func BuildAVCC(sps, pps []byte) ([]byte, H264SPSInfo, error) {
	if len(sps) < 4 || len(pps) == 0 {
		return nil, H264SPSInfo{}, errors.New("fmp4: valid H.264 SPS and PPS required")
	}
	return BuildAVCCMulti([][]byte{sps}, [][]byte{pps})
}

// BuildAVCCMulti constructs an ISO/IEC 14496-15 AVCDecoderConfigurationRecord
// supporting multiple SPS (<=31) and PPS (<=255) NALUs (e.g. streams alternating
// across multiple pps_id values across GOPs).
func BuildAVCCMulti(spss, ppss [][]byte) ([]byte, H264SPSInfo, error) {
	var cleanSPS [][]byte
	for _, s := range spss {
		if len(s) >= 4 {
			cleanSPS, _ = appendUniqueNALU(cleanSPS, s, 31)
		}
	}
	var cleanPPS [][]byte
	for _, p := range ppss {
		if len(p) > 0 {
			cleanPPS, _ = appendUniqueNALU(cleanPPS, p, 255)
		}
	}
	if len(cleanSPS) == 0 || len(cleanPPS) == 0 {
		return nil, H264SPSInfo{}, errors.New("fmp4: valid H.264 SPS and PPS required")
	}
	info, err := ParseH264SPS(cleanSPS[0])
	if err != nil {
		return nil, H264SPSInfo{}, err
	}

	normSPS := make([][]byte, len(cleanSPS))
	totalBytes := 11
	for i, s := range cleanSPS {
		ns, _ := NormalizeH264SPSTVRange(s)
		normSPS[i] = ns
		totalBytes += 2 + len(ns)
	}
	for _, p := range cleanPPS {
		totalBytes += 2 + len(p)
	}

	extra := 0
	if info.ProfileIDC == 100 || info.ProfileIDC == 110 || info.ProfileIDC == 122 || info.ProfileIDC == 144 {
		extra = 4
	}
	buf := make([]byte, 0, totalBytes+extra)
	buf = append(buf,
		1,                    // configurationVersion
		info.ProfileIDC,      // AVCProfileIndication
		info.ConstraintFlags, // profile_compatibility
		info.LevelIDC,        // AVCLevelIndication
		0xFF,                 // 6 reserved 1s + lengthSizeMinusOne (3 => 4-byte lengths)
		0xE0|byte(len(normSPS)&0x1F),
	)
	for _, s := range normSPS {
		buf = append(buf, byte(len(s)>>8), byte(len(s)))
		buf = append(buf, s...)
	}
	buf = append(buf, byte(len(cleanPPS)))
	for _, p := range cleanPPS {
		buf = append(buf, byte(len(p)>>8), byte(len(p)))
		buf = append(buf, p...)
	}
	if extra == 4 {
		buf = append(buf,
			0xFC|(info.ChromaFormatIDC&0x03),
			0xF8|(info.BitDepthLumaMinus8&0x07),
			0xF8|(info.BitDepthChromaMinus8&0x07),
			0x00, // numOfSequenceParameterSetExt
		)
	}
	return buf, info, nil
}

// ParseH265SPS parses profile_tier_level, chroma/bitdepth, and conformance-cropped
// display dimensions directly from a real H.265/HEVC SPS NALU (type 33).
func ParseH265SPS(sps []byte) (H265SPSInfo, error) {
	if len(sps) < 16 {
		return H265SPSInfo{}, errors.New("fmp4: H.265 SPS too short")
	}
	nt := (sps[0] >> 1) & 0x3F
	if nt != 33 {
		return H265SPSInfo{}, fmt.Errorf("fmp4: expected H.265 SPS NALU type 33, got %d", nt)
	}

	rbsp := removeEPB(sps[2:])
	br := newBitReader(rbsp)

	if !br.skipBits(4) { // sps_video_parameter_set_id
		return H265SPSInfo{}, errors.New("fmp4: H.265 SPS truncated at vps_id")
	}
	maxSubLayers, ok := br.readBits(3)
	if !ok {
		return H265SPSInfo{}, errors.New("fmp4: H.265 SPS truncated at max_sub_layers")
	}
	temporalNested, ok := br.readBit()
	if !ok {
		return H265SPSInfo{}, errors.New("fmp4: H.265 SPS truncated at temporal_id_nesting")
	}

	info := H265SPSInfo{
		MaxSubLayersMinus1:    uint8(maxSubLayers),
		TemporalIDNestingFlag: temporalNested,
	}

	// profile_tier_level(1, sps_max_sub_layers_minus1)
	pSpace, ok1 := br.readBits(2)
	tierFlag, ok2 := br.readBit()
	pIDC, ok3 := br.readBits(5)
	compat, ok4 := br.readBits(32)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return info, errors.New("fmp4: H.265 SPS truncated in profile_tier_level")
	}
	info.GeneralProfileSpace = uint8(pSpace)
	info.GeneralTierFlag = tierFlag
	info.GeneralProfileIDC = uint8(pIDC)
	info.GeneralProfileCompatFlags = uint32(compat)

	for i := 0; i < 6; i++ {
		b, ok := br.readBits(8)
		if !ok {
			return info, errors.New("fmp4: H.265 SPS truncated in constraint_indicator_flags")
		}
		info.GeneralConstraintFlags[i] = byte(b)
	}
	lvl, ok := br.readBits(8)
	if !ok {
		return info, errors.New("fmp4: H.265 SPS truncated at general_level_idc")
	}
	info.GeneralLevelIDC = uint8(lvl)

	if maxSubLayers > 0 {
		var subProf, subLvl [8]uint8
		for i := uint64(0); i < maxSubLayers; i++ {
			sp, ok1 := br.readBit()
			sl, ok2 := br.readBit()
			if !ok1 || !ok2 {
				return info, errors.New("fmp4: H.265 SPS truncated in sub_layer flags")
			}
			subProf[i] = sp
			subLvl[i] = sl
		}
		for i := maxSubLayers; i < 8; i++ {
			if !br.skipBits(2) {
				return info, errors.New("fmp4: H.265 SPS truncated in sub_layer reserved bits")
			}
		}
		for i := uint64(0); i < maxSubLayers; i++ {
			if subProf[i] == 1 && !br.skipBits(88) {
				return info, errors.New("fmp4: H.265 SPS truncated in sub_layer profile")
			}
			if subLvl[i] == 1 && !br.skipBits(8) {
				return info, errors.New("fmp4: H.265 SPS truncated in sub_layer level")
			}
		}
	}

	if _, ok := br.readUE(); !ok { // sps_seq_parameter_set_id
		return info, errors.New("fmp4: H.265 SPS truncated at sps_id")
	}
	chroma, ok := br.readUE()
	if !ok {
		return info, errors.New("fmp4: H.265 SPS truncated at chroma_format_idc")
	}
	info.ChromaFormatIDC = uint8(chroma)
	separateColourPlane := uint8(0)
	if chroma == 3 {
		b, ok := br.readBit()
		if !ok {
			return info, errors.New("fmp4: H.265 SPS truncated at separate_colour_plane")
		}
		separateColourPlane = b
	}

	picW, ok1 := br.readUE()
	picH, ok2 := br.readUE()
	if !ok1 || !ok2 {
		return info, errors.New("fmp4: H.265 SPS truncated at dimensions")
	}
	width := int(picW)
	height := int(picH)

	confWin, ok := br.readBit()
	if !ok {
		return info, errors.New("fmp4: H.265 SPS truncated at conformance_window_flag")
	}
	if confWin == 1 {
		cLeft, ok1 := br.readUE()
		cRight, ok2 := br.readUE()
		cTop, ok3 := br.readUE()
		cBottom, ok4 := br.readUE()
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return info, errors.New("fmp4: H.265 SPS truncated at conformance window")
		}
		subW, subH := 1, 1
		if separateColourPlane == 0 {
			switch info.ChromaFormatIDC {
			case 1:
				subW, subH = 2, 2
			case 2:
				subW, subH = 2, 1
			}
		}
		width -= subW * int(cLeft+cRight)
		height -= subH * int(cTop+cBottom)
	}

	bdLuma, ok1 := br.readUE()
	bdChroma, ok2 := br.readUE()
	if !ok1 || !ok2 {
		return info, errors.New("fmp4: H.265 SPS truncated at bit depths")
	}
	info.BitDepthLumaMinus8 = uint8(bdLuma)
	info.BitDepthChromaMinus8 = uint8(bdChroma)

	if width <= 0 || height <= 0 {
		return info, fmt.Errorf("fmp4: H.265 SPS computed invalid dimensions %dx%d", width, height)
	}
	info.Width = width
	info.Height = height
	return info, nil
}

// BuildHVCC constructs the ISO/IEC 14496-15 HEVCDecoderConfigurationRecord
// (payload of the hvcC box) directly from real VPS, SPS, and PPS NALUs.
func BuildHVCC(vps, sps, pps []byte) ([]byte, H265SPSInfo, error) {
	if len(vps) < 2 || len(sps) < 16 || len(pps) < 2 {
		return nil, H265SPSInfo{}, errors.New("fmp4: valid H.265 VPS, SPS, and PPS required")
	}
	return BuildHVCCMulti([][]byte{vps}, [][]byte{sps}, [][]byte{pps})
}

// BuildHVCCMulti constructs an ISO/IEC 14496-15 §8.3.3.1.2
// HEVCDecoderConfigurationRecord supporting multiple VPS, SPS, and PPS NALUs
// (numNalus >= 1 per array, e.g. HEVC cameras alternating pps_id=0 and pps_id=1
// across GOPs while maintaining strict hvc1 compliance).
func BuildHVCCMulti(vpss, spss, ppss [][]byte) ([]byte, H265SPSInfo, error) {
	var cleanVPS [][]byte
	for _, v := range vpss {
		if len(v) >= 2 {
			cleanVPS, _ = appendUniqueNALU(cleanVPS, v, 16)
		}
	}
	var cleanSPS [][]byte
	for _, s := range spss {
		if len(s) >= 16 {
			cleanSPS, _ = appendUniqueNALU(cleanSPS, s, 16)
		}
	}
	var cleanPPS [][]byte
	for _, p := range ppss {
		if len(p) >= 2 {
			cleanPPS, _ = appendUniqueNALU(cleanPPS, p, 64)
		}
	}
	if len(cleanVPS) == 0 || len(cleanSPS) == 0 || len(cleanPPS) == 0 {
		return nil, H265SPSInfo{}, errors.New("fmp4: valid H.265 VPS, SPS, and PPS required")
	}
	info, err := ParseH265SPS(cleanSPS[0])
	if err != nil {
		return nil, H265SPSInfo{}, err
	}

	normSPS := make([][]byte, len(cleanSPS))
	totalBytes := 23 + 9
	for _, v := range cleanVPS {
		totalBytes += 2 + len(v)
	}
	for i, s := range cleanSPS {
		ns, _ := NormalizeH265SPSTVRange(s)
		normSPS[i] = ns
		totalBytes += 2 + len(ns)
	}
	for _, p := range cleanPPS {
		totalBytes += 2 + len(p)
	}

	buf := make([]byte, 0, totalBytes)
	// 23-byte fixed HEVCDecoderConfigurationRecord header
	buf = append(buf,
		1, // configurationVersion
		((info.GeneralProfileSpace&0x03)<<6)|((info.GeneralTierFlag&0x01)<<5)|(info.GeneralProfileIDC&0x1F),
	)
	var u32 [4]byte
	binary.BigEndian.PutUint32(u32[:], info.GeneralProfileCompatFlags)
	buf = append(buf, u32[:]...)
	buf = append(buf, info.GeneralConstraintFlags[:]...)
	buf = append(buf,
		info.GeneralLevelIDC,
		0xF0, 0x00, // 4 reserved 1s + min_spatial_segmentation_idc (0)
		0xFC,                                  // 6 reserved 1s + parallelismType (0)
		0xFC|(info.ChromaFormatIDC&0x03),      // 6 reserved 1s + chromaFormat
		0xF8|(info.BitDepthLumaMinus8&0x07),   // 5 reserved 1s + bitDepthLumaMinus8
		0xF8|(info.BitDepthChromaMinus8&0x07), // 5 reserved 1s + bitDepthChromaMinus8
		0x00, 0x00, // avgFrameRate (0 = unspecified)
		((info.MaxSubLayersMinus1+1)&0x07)<<3|((info.TemporalIDNestingFlag&0x01)<<2)|0x03, // constantFrameRate=0, numTemporalLayers, temporalIdNested, lengthSizeMinusOne=3
		3, // numOfArrays (VPS, SPS, PPS)
	)

	appendArray := func(nalType uint8, nalus [][]byte) {
		buf = append(buf,
			0x80|(nalType&0x3F), // array_completeness=1 (required for hvc1) | NAL_unit_type
			byte(len(nalus)>>8), byte(len(nalus)),
		)
		for _, nalu := range nalus {
			buf = append(buf, byte(len(nalu)>>8), byte(len(nalu)))
			buf = append(buf, nalu...)
		}
	}
	appendArray(32, cleanVPS)
	appendArray(33, normSPS)
	appendArray(34, cleanPPS)

	return buf, info, nil
}

// StripADTS removes a 7-byte (protection_absent=1) or 9-byte CRC
// (protection_absent=0) ADTS header from an AAC payload if present, returning
// the raw AAC frame and parsed audio parameters. If payload does not begin with
// a valid ADTS syncword, payload is returned unchanged with stripped=false.
func StripADTS(data []byte) (raw []byte, info AACInfo, stripped bool) {
	if len(data) < 7 || data[0] != 0xFF || (data[1]&0xF0) != 0xF0 {
		return data, AACInfo{}, false
	}
	// ADTS layer bits (bits 13..14) must be 00.
	if (data[1] & 0x06) != 0 {
		return data, AACInfo{}, false
	}
	hdrLen := 7
	if (data[1] & 0x01) == 0 {
		hdrLen = 9
	}
	if len(data) <= hdrLen {
		return data, AACInfo{}, false
	}
	frameLen := (int(data[3]&0x03) << 11) | (int(data[4]) << 3) | (int(data[5]) >> 5)
	if frameLen < hdrLen || frameLen > len(data) {
		return data, AACInfo{}, false
	}

	profile := int((data[2]>>6)&0x03) + 1 // 1=Main, 2=AAC-LC, 3=SSR, 4=LTP
	srIdx := int((data[2] >> 2) & 0x0F)
	chanCfg := int(((data[2] & 0x01) << 2) | ((data[3] >> 6) & 0x03))
	sr := 0
	if srIdx < len(aacSampleRates) {
		sr = aacSampleRates[srIdx]
	}
	return data[hdrLen:frameLen], AACInfo{
		ObjectType: profile,
		SampleRate: sr,
		Channels:   chanCfg,
	}, true
}

// BuildAudioSpecificConfig builds the MPEG-4 AudioSpecificConfig bytes
// (typically 2 bytes for standard sampling frequencies) for inclusion in esds.
func BuildAudioSpecificConfig(objectType, sampleRate, channels int) ([]byte, error) {
	if objectType <= 0 {
		objectType = 2 // AAC-LC
	}
	if sampleRate <= 0 {
		return nil, fmt.Errorf("fmp4: invalid AAC sampleRate %d", sampleRate)
	}
	if channels <= 0 || channels > 7 {
		channels = 1
	}

	srIdx := -1
	for i, r := range aacSampleRates {
		if r == sampleRate {
			srIdx = i
			break
		}
	}
	if srIdx >= 0 {
		b0 := byte(((objectType & 0x1F) << 3) | ((srIdx >> 1) & 0x07))
		b1 := byte(((srIdx & 0x01) << 7) | ((channels & 0x0F) << 3))
		return []byte{b0, b1}, nil
	}
	// Explicit 24-bit frequency (samplingFrequencyIndex = 15) -> 5 bytes.
	b0 := byte(((objectType & 0x1F) << 3) | (0x0F >> 1))
	b1 := byte(0x80 | ((sampleRate >> 17) & 0x7F))
	b2 := byte((sampleRate >> 9) & 0xFF)
	b3 := byte((sampleRate >> 1) & 0xFF)
	b4 := byte(((sampleRate & 0x01) << 7) | ((channels & 0x0F) << 3))
	return []byte{b0, b1, b2, b3, b4}, nil
}

// removeEPB strips H.264/H.265 emulation prevention bytes (0x00 0x00 0x03 -> 0x00 0x00).
func removeEPB(src []byte) []byte {
	out := make([]byte, 0, len(src))
	zeros := 0
	for _, b := range src {
		if zeros >= 2 && b == 0x03 {
			zeros = 0
			continue
		}
		out = append(out, b)
		if b == 0x00 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

func isH264HighProfile(p uint8) bool {
	switch p {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		return true
	default:
		return false
	}
}

func skipH264ScalingList(br *bitReader, size int) bool {
	lastScale := int64(8)
	nextScale := int64(8)
	for j := 0; j < size; j++ {
		if nextScale != 0 {
			delta, ok := br.readSE()
			if !ok {
				return false
			}
			nextScale = (lastScale + delta + 256) % 256
		}
		if nextScale != 0 {
			lastScale = nextScale
		}
	}
	return true
}

type bitReader struct {
	data []byte
	bit  int
}

func newBitReader(data []byte) bitReader {
	return bitReader{data: data}
}

func (r *bitReader) readBit() (uint8, bool) {
	if r.bit >= len(r.data)*8 {
		return 0, false
	}
	b := (r.data[r.bit>>3] >> (7 - uint(r.bit&7))) & 1
	r.bit++
	return b, true
}

func (r *bitReader) readBits(n int) (uint64, bool) {
	if n < 0 || n > 64 || r.bit+n > len(r.data)*8 {
		return 0, false
	}
	var v uint64
	for i := 0; i < n; i++ {
		b := (r.data[r.bit>>3] >> (7 - uint(r.bit&7))) & 1
		v = (v << 1) | uint64(b)
		r.bit++
	}
	return v, true
}

func (r *bitReader) skipBits(n int) bool {
	if n < 0 || r.bit+n > len(r.data)*8 {
		return false
	}
	r.bit += n
	return true
}

func (r *bitReader) readUE() (uint64, bool) {
	zeros := 0
	for {
		b, ok := r.readBit()
		if !ok {
			return 0, false
		}
		if b == 1 {
			break
		}
		zeros++
		if zeros > 31 {
			return 0, false
		}
	}
	if zeros == 0 {
		return 0, true
	}
	suffix, ok := r.readBits(zeros)
	if !ok {
		return 0, false
	}
	return ((uint64(1) << uint(zeros)) - 1) + suffix, true
}

func (r *bitReader) readSE() (int64, bool) {
	u, ok := r.readUE()
	if !ok {
		return 0, false
	}
	if u&1 == 1 {
		return int64((u + 1) >> 1), true
	}
	return -int64(u >> 1), true
}
