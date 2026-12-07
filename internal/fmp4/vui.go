package fmp4

import "bytes"

// addEPB re-inserts H.264/H.265 emulation prevention bytes (0x00 0x00 0x00..0x03
// -> 0x00 0x00 0x03 0x00..0x03) when converting a modified RBSP back into a NAL unit.
func addEPB(rbsp []byte) []byte {
	out := make([]byte, 0, len(rbsp)+8)
	zeros := 0
	for _, b := range rbsp {
		if zeros == 2 && b <= 0x03 {
			out = append(out, 0x03)
			zeros = 0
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

// NormalizeH264SPSTVRange clears VUI video_full_range_flag (1 -> 0) inside an
// H.264 SPS NALU (without start code) when present and set to 1. Because it
// flips a single 1-bit flag in-place within the RBSP (re-inserting emulation
// prevention bytes cleanly), it requires zero CPU transcoding and ensures
// ffprobe/libavcodec and iOS VideoToolbox render Hikvision/Dahua yuvj420p
// streams as standard TV-range yuv420p (color_range=tv) matching the colr box.
//
// If VUI is absent, video_signal_type_present_flag is 0, video_full_range_flag
// is already 0, or the SPS cannot be parsed cleanly up to that flag, sps is
// returned unmodified with changed=false.
func NormalizeH264SPSTVRange(sps []byte) ([]byte, bool) {
	if len(sps) < 4 || (sps[0]&0x1F) != 7 {
		return sps, false
	}
	rbsp := removeEPB(sps[1:])
	if len(rbsp) < 4 {
		return sps, false
	}

	profileIDC := rbsp[0]
	br := newBitReader(rbsp[3:])

	if _, ok := br.readUE(); !ok { // seq_parameter_set_id
		return sps, false
	}
	if isH264HighProfile(profileIDC) {
		cf, ok := br.readUE()
		if !ok {
			return sps, false
		}
		if cf == 3 {
			if !br.skipBits(1) { // separate_colour_plane_flag
				return sps, false
			}
		}
		if _, ok := br.readUE(); !ok { // bit_depth_luma_minus8
			return sps, false
		}
		if _, ok := br.readUE(); !ok { // bit_depth_chroma_minus8
			return sps, false
		}
		if !br.skipBits(1) { // qpprime_y_zero_transform_bypass_flag
			return sps, false
		}
		scalingPresent, ok := br.readBit()
		if !ok {
			return sps, false
		}
		if scalingPresent == 1 {
			count := 8
			if cf == 3 {
				count = 12
			}
			for i := 0; i < count; i++ {
				present, ok := br.readBit()
				if !ok {
					return sps, false
				}
				if present == 1 {
					size := 16
					if i >= 6 {
						size = 64
					}
					if !skipH264ScalingList(&br, size) {
						return sps, false
					}
				}
			}
		}
	}

	if _, ok := br.readUE(); !ok { // log2_max_frame_num_minus4
		return sps, false
	}
	pocType, ok := br.readUE()
	if !ok {
		return sps, false
	}
	switch pocType {
	case 0:
		if _, ok := br.readUE(); !ok {
			return sps, false
		}
	case 1:
		if !br.skipBits(1) {
			return sps, false
		}
		if _, ok := br.readSE(); !ok {
			return sps, false
		}
		if _, ok := br.readSE(); !ok {
			return sps, false
		}
		numRef, ok := br.readUE()
		if !ok || numRef > 256 {
			return sps, false
		}
		for i := uint64(0); i < numRef; i++ {
			if _, ok := br.readSE(); !ok {
				return sps, false
			}
		}
	}

	if _, ok := br.readUE(); !ok { // max_num_ref_frames
		return sps, false
	}
	if !br.skipBits(1) { // gaps_in_frame_num_value_allowed_flag
		return sps, false
	}
	if _, ok := br.readUE(); !ok { // pic_width_in_mbs_minus1
		return sps, false
	}
	if _, ok := br.readUE(); !ok { // pic_height_in_map_units_minus1
		return sps, false
	}
	frameMbsOnly, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if frameMbsOnly == 0 {
		if !br.skipBits(1) { // mb_adaptive_frame_field_flag
			return sps, false
		}
	}
	if !br.skipBits(1) { // direct_8x8_inference_flag
		return sps, false
	}
	cropFlag, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if cropFlag == 1 {
		for i := 0; i < 4; i++ {
			if _, ok := br.readUE(); !ok {
				return sps, false
			}
		}
	}

	// vui_parameters_present_flag (ITU-T H.264 §E.1.1)
	vuiPresent, ok := br.readBit()
	if !ok || vuiPresent == 0 {
		return sps, false
	}
	aspectPresent, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if aspectPresent == 1 {
		idc, ok := br.readBits(8)
		if !ok {
			return sps, false
		}
		if idc == 255 { // Extended_SAR
			if !br.skipBits(32) {
				return sps, false
			}
		}
	}
	overscanPresent, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if overscanPresent == 1 {
		if !br.skipBits(1) {
			return sps, false
		}
	}
	signalPresent, ok := br.readBit()
	if !ok || signalPresent == 0 {
		return sps, false
	}
	if !br.skipBits(3) { // video_format
		return sps, false
	}

	flagBitInSub := br.bit
	fullRange, ok := br.readBit()
	if !ok || fullRange == 0 {
		return sps, false
	}

	// Clear video_full_range_flag in rbsp (offset +24 bits past profile/constraint/level).
	absBit := 24 + flagBitInSub
	rbsp[absBit>>3] &^= 1 << (7 - uint(absBit&7))

	epb := addEPB(rbsp)
	out := make([]byte, 1+len(epb))
	out[0] = sps[0]
	copy(out[1:], epb)
	return out, true
}

// NormalizeH265SPSTVRange clears VUI video_full_range_flag (1 -> 0) inside an
// H.265/HEVC SPS NALU (without start code) when present and set to 1. This
// ensures Hikvision/Dahua yuvj420p (color_range=pc) recordings are decoded as
// standard TV-range yuv420p (color_range=tv) by ffprobe/libavcodec and iOS
// VideoToolbox without requiring an ffmpeg -bsf:v rewrite pass.
//
// If VUI is absent, video_signal_type_present_flag is 0, video_full_range_flag
// is already 0, or the SPS cannot be parsed cleanly up to that flag, sps is
// returned unmodified with changed=false.
func NormalizeH265SPSTVRange(sps []byte) ([]byte, bool) {
	if len(sps) < 16 || ((sps[0]>>1)&0x3F) != 33 {
		return sps, false
	}
	rbsp := removeEPB(sps[2:])
	br := newBitReader(rbsp)

	if !br.skipBits(4) { // sps_video_parameter_set_id
		return sps, false
	}
	maxSubLayers, ok := br.readBits(3)
	if !ok {
		return sps, false
	}
	if !br.skipBits(1) { // sps_temporal_id_nesting_flag
		return sps, false
	}

	// profile_tier_level(1, sps_max_sub_layers_minus1)
	if !br.skipBits(96) { // general_profile_space..general_level_idc (12 bytes)
		return sps, false
	}
	if maxSubLayers > 0 {
		var subProf, subLvl [8]uint8
		for i := uint64(0); i < maxSubLayers; i++ {
			sp, ok1 := br.readBit()
			sl, ok2 := br.readBit()
			if !ok1 || !ok2 {
				return sps, false
			}
			subProf[i] = sp
			subLvl[i] = sl
		}
		for i := maxSubLayers; i < 8; i++ {
			if !br.skipBits(2) {
				return sps, false
			}
		}
		for i := uint64(0); i < maxSubLayers; i++ {
			if subProf[i] == 1 && !br.skipBits(88) {
				return sps, false
			}
			if subLvl[i] == 1 && !br.skipBits(8) {
				return sps, false
			}
		}
	}

	if _, ok := br.readUE(); !ok { // sps_seq_parameter_set_id
		return sps, false
	}
	chroma, ok := br.readUE()
	if !ok {
		return sps, false
	}
	if chroma == 3 && !br.skipBits(1) { // separate_colour_plane_flag
		return sps, false
	}
	if _, ok := br.readUE(); !ok { // pic_width_in_luma_samples
		return sps, false
	}
	if _, ok := br.readUE(); !ok { // pic_height_in_luma_samples
		return sps, false
	}
	confWin, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if confWin == 1 {
		for i := 0; i < 4; i++ {
			if _, ok := br.readUE(); !ok {
				return sps, false
			}
		}
	}
	if _, ok := br.readUE(); !ok { // bit_depth_luma_minus8
		return sps, false
	}
	if _, ok := br.readUE(); !ok { // bit_depth_chroma_minus8
		return sps, false
	}
	log2MaxPocLsbMinus4, ok := br.readUE()
	if !ok || log2MaxPocLsbMinus4 > 12 {
		return sps, false
	}

	subLayerOrderingInfo, ok := br.readBit()
	if !ok {
		return sps, false
	}
	ordStart := maxSubLayers
	if subLayerOrderingInfo == 1 {
		ordStart = 0
	}
	for i := ordStart; i <= maxSubLayers; i++ {
		if _, ok := br.readUE(); !ok { // sps_max_dec_pic_buffering_minus1
			return sps, false
		}
		if _, ok := br.readUE(); !ok { // sps_max_num_reorder_pics
			return sps, false
		}
		if _, ok := br.readUE(); !ok { // sps_max_latency_increase_plus1
			return sps, false
		}
	}

	// Coding block / transform block / hierarchy depths (6 ue(v) fields).
	for i := 0; i < 6; i++ {
		if _, ok := br.readUE(); !ok {
			return sps, false
		}
	}

	scalingListEnabled, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if scalingListEnabled == 1 {
		scalingDataPresent, ok := br.readBit()
		if !ok {
			return sps, false
		}
		if scalingDataPresent == 1 && !skipH265ScalingListData(&br) {
			return sps, false
		}
	}

	if !br.skipBits(2) { // amp_enabled_flag + sample_adaptive_offset_enabled_flag
		return sps, false
	}
	pcmEnabled, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if pcmEnabled == 1 {
		if !br.skipBits(8) { // pcm_sample_bit_depth_luma_minus1(4) + chroma(4)
			return sps, false
		}
		if _, ok := br.readUE(); !ok {
			return sps, false
		}
		if _, ok := br.readUE(); !ok {
			return sps, false
		}
		if !br.skipBits(1) { // pcm_loop_filter_disabled_flag
			return sps, false
		}
	}

	// Short-term reference picture sets (ITU-T H.265 §7.3.7).
	numSTRPS, ok := br.readUE()
	if !ok || numSTRPS > 64 {
		return sps, false
	}
	numDeltaPocs := make([]uint64, numSTRPS)
	for stIdx := uint64(0); stIdx < numSTRPS; stIdx++ {
		predFlag := uint8(0)
		if stIdx != 0 {
			pf, ok := br.readBit()
			if !ok {
				return sps, false
			}
			predFlag = pf
		}
		if predFlag == 1 {
			if !br.skipBits(1) { // delta_rps_sign
				return sps, false
			}
			if _, ok := br.readUE(); !ok { // abs_delta_rps_minus1
				return sps, false
			}
			refCount := numDeltaPocs[stIdx-1]
			var usedCount uint64
			for j := uint64(0); j <= refCount; j++ {
				used, ok := br.readBit()
				if !ok {
					return sps, false
				}
				useDelta := uint8(1)
				if used == 0 {
					ud, ok := br.readBit()
					if !ok {
						return sps, false
					}
					useDelta = ud
				}
				if used == 1 || useDelta == 1 {
					usedCount++
				}
			}
			numDeltaPocs[stIdx] = usedCount
		} else {
			numNeg, ok1 := br.readUE()
			numPos, ok2 := br.readUE()
			if !ok1 || !ok2 || numNeg > 64 || numPos > 64 {
				return sps, false
			}
			numDeltaPocs[stIdx] = numNeg + numPos
			for i := uint64(0); i < numNeg; i++ {
				if _, ok := br.readUE(); !ok {
					return sps, false
				}
				if !br.skipBits(1) {
					return sps, false
				}
			}
			for i := uint64(0); i < numPos; i++ {
				if _, ok := br.readUE(); !ok {
					return sps, false
				}
				if !br.skipBits(1) {
					return sps, false
				}
			}
		}
	}

	ltRefPresent, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if ltRefPresent == 1 {
		numLT, ok := br.readUE()
		if !ok || numLT > 64 {
			return sps, false
		}
		pocBits := int(log2MaxPocLsbMinus4) + 4
		for i := uint64(0); i < numLT; i++ {
			if !br.skipBits(pocBits + 1) {
				return sps, false
			}
		}
	}

	if !br.skipBits(2) { // sps_temporal_mvp_enabled_flag + strong_intra_smoothing_enabled_flag
		return sps, false
	}

	// vui_parameters_present_flag (ITU-T H.265 §E.2.1)
	vuiPresent, ok := br.readBit()
	if !ok || vuiPresent == 0 {
		return sps, false
	}
	aspectPresent, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if aspectPresent == 1 {
		idc, ok := br.readBits(8)
		if !ok {
			return sps, false
		}
		if idc == 255 {
			if !br.skipBits(32) {
				return sps, false
			}
		}
	}
	overscanPresent, ok := br.readBit()
	if !ok {
		return sps, false
	}
	if overscanPresent == 1 {
		if !br.skipBits(1) {
			return sps, false
		}
	}
	signalPresent, ok := br.readBit()
	if !ok || signalPresent == 0 {
		return sps, false
	}
	if !br.skipBits(3) { // video_format
		return sps, false
	}

	flagBit := br.bit
	fullRange, ok := br.readBit()
	if !ok || fullRange == 0 {
		return sps, false
	}

	// Clear video_full_range_flag (1 -> 0) in RBSP and re-insert EPB bytes.
	rbsp[flagBit>>3] &^= 1 << (7 - uint(flagBit&7))

	epb := addEPB(rbsp)
	out := make([]byte, 2+len(epb))
	out[0] = sps[0]
	out[1] = sps[1]
	copy(out[2:], epb)
	return out, true
}

func skipH265ScalingListData(br *bitReader) bool {
	for sizeID := 0; sizeID < 4; sizeID++ {
		step := 1
		if sizeID == 3 {
			step = 3
		}
		for matrixID := 0; matrixID < 6; matrixID += step {
			predMode, ok := br.readBit()
			if !ok {
				return false
			}
			if predMode == 0 {
				if _, ok := br.readUE(); !ok {
					return false
				}
			} else {
				coefNum := 1 << uint(4+(sizeID<<1))
				if coefNum > 64 {
					coefNum = 64
				}
				if sizeID > 1 {
					if _, ok := br.readSE(); !ok { // scaling_list_dc_coef_minus8
						return false
					}
				}
				for i := 0; i < coefNum; i++ {
					if _, ok := br.readSE(); !ok { // scaling_list_delta_coef
						return false
					}
				}
			}
		}
	}
	return true
}

// SameH264SPSDecoderConfig reports whether two raw H.264 SPS NALUs (without
// start codes) have identical decoder-relevant configuration, ignoring changes
// confined to VUI timing_info / HRD metadata (such as exposure-driven VUI
// frame-rate toggles). When true, an active MSE/WebCodecs decoder can keep
// decoding subsequent GOPs seamlessly without emitting a disruptive mid-stream
// init segment reset.
func SameH264SPSDecoderConfig(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if len(a) < 4 || len(b) < 4 || a[0] != b[0] || (a[0]&0x1F) != 7 {
		return false
	}
	rbspA, tBitA, okA := h264SPSTimingBit(a)
	rbspB, tBitB, okB := h264SPSTimingBit(b)
	if !okA || !okB || tBitA != tBitB {
		return false
	}
	return equalBitsPrefix(rbspA, rbspB, tBitA)
}

// SameH265SPSDecoderConfig reports whether two raw H.265/HEVC SPS NALUs
// (without start codes) have identical decoder-relevant configuration, ignoring
// changes confined to VUI vui_timing_info / HRD metadata (observed live on
// Tiandy TC-C130N/TC-C131N cameras dynamically toggling vui_time_scale between
// 25025/1001 and 24024/1001 mid-stream).
func SameH265SPSDecoderConfig(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if len(a) < 16 || len(b) < 16 || a[0] != b[0] || a[1] != b[1] || ((a[0]>>1)&0x3F) != 33 {
		return false
	}
	rbspA, tBitA, afterA, _, okA := h265SPSTimingInfo(a)
	rbspB, tBitB, afterB, _, okB := h265SPSTimingInfo(b)
	if !okA || !okB || tBitA != tBitB {
		return false
	}
	if !equalBitsPrefix(rbspA, rbspB, tBitA) {
		return false
	}
	if afterA >= 0 && afterB >= 0 {
		remA := len(rbspA)*8 - afterA
		remB := len(rbspB)*8 - afterB
		if remA != remB {
			return false
		}
		return equalBitsSlice(rbspA, afterA, rbspB, afterB, remA)
	}
	return true
}

// ParseH265SPSFPS parses the nominal integer frame rate from an H.265/HEVC
// SPS NALU's VUI timing_info (vui_time_scale / vui_num_units_in_tick),
// returning 0 when VUI timing is absent or outside 1..120 fps.
func ParseH265SPSFPS(sps []byte) int {
	_, _, _, fps, ok := h265SPSTimingInfo(sps)
	if !ok {
		return 0
	}
	return fps
}

// ParseH264SPSFPS parses the nominal integer frame rate from an H.264 SPS
// NALU's VUI timing_info (time_scale / (2 * num_units_in_tick)), returning 0
// when VUI timing is absent or outside 1..120 fps.
func ParseH264SPSFPS(sps []byte) int {
	if len(sps) < 4 || (sps[0]&0x1F) != 7 {
		return 0
	}
	rbsp := removeEPB(sps[1:])
	if len(rbsp) < 4 {
		return 0
	}
	br, ok := advanceH264SPSToVUITiming(rbsp)
	if !ok {
		return 0
	}
	tp, ok := br.readBit()
	if !ok || tp == 0 {
		return 0
	}
	numUnits, ok1 := br.readBits(32)
	timeScale, ok2 := br.readBits(32)
	if !ok1 || !ok2 || numUnits == 0 || timeScale == 0 {
		return 0
	}
	den := numUnits * 2
	fps := int((timeScale + den/2) / den)
	if fps < 1 || fps > 120 {
		return 0
	}
	return fps
}

func h264SPSTimingBit(sps []byte) (rbsp []byte, absTimingBit int, ok bool) {
	rbsp = removeEPB(sps[1:])
	if len(rbsp) < 4 {
		return nil, 0, false
	}
	br, ok := advanceH264SPSToVUITiming(rbsp)
	if !ok {
		return nil, 0, false
	}
	return rbsp, 24 + br.bit, true
}

func advanceH264SPSToVUITiming(rbsp []byte) (bitReader, bool) {
	profileIDC := rbsp[0]
	br := newBitReader(rbsp[3:])

	if _, ok := br.readUE(); !ok {
		return br, false
	}
	if isH264HighProfile(profileIDC) {
		cf, ok := br.readUE()
		if !ok {
			return br, false
		}
		if cf == 3 && !br.skipBits(1) {
			return br, false
		}
		if _, ok := br.readUE(); !ok {
			return br, false
		}
		if _, ok := br.readUE(); !ok {
			return br, false
		}
		if !br.skipBits(1) {
			return br, false
		}
		scalingPresent, ok := br.readBit()
		if !ok {
			return br, false
		}
		if scalingPresent == 1 {
			count := 8
			if cf == 3 {
				count = 12
			}
			for i := 0; i < count; i++ {
				present, ok := br.readBit()
				if !ok {
					return br, false
				}
				if present == 1 {
					size := 16
					if i >= 6 {
						size = 64
					}
					if !skipH264ScalingList(&br, size) {
						return br, false
					}
				}
			}
		}
	}

	if _, ok := br.readUE(); !ok {
		return br, false
	}
	pocType, ok := br.readUE()
	if !ok {
		return br, false
	}
	switch pocType {
	case 0:
		if _, ok := br.readUE(); !ok {
			return br, false
		}
	case 1:
		if !br.skipBits(1) {
			return br, false
		}
		if _, ok := br.readSE(); !ok {
			return br, false
		}
		if _, ok := br.readSE(); !ok {
			return br, false
		}
		numRef, ok := br.readUE()
		if !ok || numRef > 256 {
			return br, false
		}
		for i := uint64(0); i < numRef; i++ {
			if _, ok := br.readSE(); !ok {
				return br, false
			}
		}
	}

	if _, ok := br.readUE(); !ok {
		return br, false
	}
	if !br.skipBits(1) {
		return br, false
	}
	if _, ok := br.readUE(); !ok {
		return br, false
	}
	if _, ok := br.readUE(); !ok {
		return br, false
	}
	frameMbsOnly, ok := br.readBit()
	if !ok {
		return br, false
	}
	if frameMbsOnly == 0 && !br.skipBits(1) {
		return br, false
	}
	if !br.skipBits(1) {
		return br, false
	}
	cropFlag, ok := br.readBit()
	if !ok {
		return br, false
	}
	if cropFlag == 1 {
		for i := 0; i < 4; i++ {
			if _, ok := br.readUE(); !ok {
				return br, false
			}
		}
	}

	vuiPresent, ok := br.readBit()
	if !ok || vuiPresent == 0 {
		return br, false
	}
	if aspectPresent, ok := br.readBit(); !ok {
		return br, false
	} else if aspectPresent == 1 {
		idc, ok := br.readBits(8)
		if !ok {
			return br, false
		}
		if idc == 255 && !br.skipBits(32) {
			return br, false
		}
	}
	if overscanPresent, ok := br.readBit(); !ok {
		return br, false
	} else if overscanPresent == 1 && !br.skipBits(1) {
		return br, false
	}
	if signalPresent, ok := br.readBit(); !ok {
		return br, false
	} else if signalPresent == 1 {
		if !br.skipBits(4) { // video_format(3) + video_full_range_flag(1)
			return br, false
		}
		if colourPresent, ok := br.readBit(); !ok {
			return br, false
		} else if colourPresent == 1 && !br.skipBits(24) {
			return br, false
		}
	}
	if chromaLocPresent, ok := br.readBit(); !ok {
		return br, false
	} else if chromaLocPresent == 1 {
		if _, ok := br.readUE(); !ok {
			return br, false
		}
		if _, ok := br.readUE(); !ok {
			return br, false
		}
	}
	// Positioned right at timing_info_present_flag.
	return br, true
}

func h265SPSTimingInfo(sps []byte) (rbsp []byte, timingBit int, afterTimingBit int, fps int, ok bool) {
	if len(sps) < 16 || ((sps[0]>>1)&0x3F) != 33 {
		return nil, 0, -1, 0, false
	}
	rbsp = removeEPB(sps[2:])
	br := newBitReader(rbsp)

	if !br.skipBits(4) {
		return nil, 0, -1, 0, false
	}
	maxSubLayers, ok := br.readBits(3)
	if !ok || !br.skipBits(1) || !br.skipBits(96) {
		return nil, 0, -1, 0, false
	}
	if maxSubLayers > 0 {
		var subProf, subLvl [8]uint8
		for i := uint64(0); i < maxSubLayers; i++ {
			sp, ok1 := br.readBit()
			sl, ok2 := br.readBit()
			if !ok1 || !ok2 {
				return nil, 0, -1, 0, false
			}
			subProf[i] = sp
			subLvl[i] = sl
		}
		for i := maxSubLayers; i < 8; i++ {
			if !br.skipBits(2) {
				return nil, 0, -1, 0, false
			}
		}
		for i := uint64(0); i < maxSubLayers; i++ {
			if subProf[i] == 1 && !br.skipBits(88) {
				return nil, 0, -1, 0, false
			}
			if subLvl[i] == 1 && !br.skipBits(8) {
				return nil, 0, -1, 0, false
			}
		}
	}

	if _, ok := br.readUE(); !ok {
		return nil, 0, -1, 0, false
	}
	chroma, ok := br.readUE()
	if !ok {
		return nil, 0, -1, 0, false
	}
	if chroma == 3 && !br.skipBits(1) {
		return nil, 0, -1, 0, false
	}
	if _, ok := br.readUE(); !ok {
		return nil, 0, -1, 0, false
	}
	if _, ok := br.readUE(); !ok {
		return nil, 0, -1, 0, false
	}
	confWin, ok := br.readBit()
	if !ok {
		return nil, 0, -1, 0, false
	}
	if confWin == 1 {
		for i := 0; i < 4; i++ {
			if _, ok := br.readUE(); !ok {
				return nil, 0, -1, 0, false
			}
		}
	}
	if _, ok := br.readUE(); !ok {
		return nil, 0, -1, 0, false
	}
	if _, ok := br.readUE(); !ok {
		return nil, 0, -1, 0, false
	}
	log2MaxPocLsbMinus4, ok := br.readUE()
	if !ok || log2MaxPocLsbMinus4 > 12 {
		return nil, 0, -1, 0, false
	}
	subLayerOrderingInfo, ok := br.readBit()
	if !ok {
		return nil, 0, -1, 0, false
	}
	ordStart := maxSubLayers
	if subLayerOrderingInfo == 1 {
		ordStart = 0
	}
	for i := ordStart; i <= maxSubLayers; i++ {
		if _, ok := br.readUE(); !ok {
			return nil, 0, -1, 0, false
		}
		if _, ok := br.readUE(); !ok {
			return nil, 0, -1, 0, false
		}
		if _, ok := br.readUE(); !ok {
			return nil, 0, -1, 0, false
		}
	}
	for i := 0; i < 6; i++ {
		if _, ok := br.readUE(); !ok {
			return nil, 0, -1, 0, false
		}
	}
	scalingListEnabled, ok := br.readBit()
	if !ok {
		return nil, 0, -1, 0, false
	}
	if scalingListEnabled == 1 {
		scalingDataPresent, ok := br.readBit()
		if !ok {
			return nil, 0, -1, 0, false
		}
		if scalingDataPresent == 1 && !skipH265ScalingListData(&br) {
			return nil, 0, -1, 0, false
		}
	}
	if !br.skipBits(2) {
		return nil, 0, -1, 0, false
	}
	pcmEnabled, ok := br.readBit()
	if !ok {
		return nil, 0, -1, 0, false
	}
	if pcmEnabled == 1 {
		if !br.skipBits(8) {
			return nil, 0, -1, 0, false
		}
		if _, ok := br.readUE(); !ok {
			return nil, 0, -1, 0, false
		}
		if _, ok := br.readUE(); !ok {
			return nil, 0, -1, 0, false
		}
		if !br.skipBits(1) {
			return nil, 0, -1, 0, false
		}
	}

	numSTRPS, ok := br.readUE()
	if !ok || numSTRPS > 64 {
		return nil, 0, -1, 0, false
	}
	numDeltaPocs := make([]uint64, numSTRPS)
	for stIdx := uint64(0); stIdx < numSTRPS; stIdx++ {
		predFlag := uint8(0)
		if stIdx != 0 {
			pf, ok := br.readBit()
			if !ok {
				return nil, 0, -1, 0, false
			}
			predFlag = pf
		}
		if predFlag == 1 {
			if !br.skipBits(1) {
				return nil, 0, -1, 0, false
			}
			if _, ok := br.readUE(); !ok {
				return nil, 0, -1, 0, false
			}
			refCount := numDeltaPocs[stIdx-1]
			var usedCount uint64
			for j := uint64(0); j <= refCount; j++ {
				used, ok := br.readBit()
				if !ok {
					return nil, 0, -1, 0, false
				}
				useDelta := uint8(1)
				if used == 0 {
					ud, ok := br.readBit()
					if !ok {
						return nil, 0, -1, 0, false
					}
					useDelta = ud
				}
				if used == 1 || useDelta == 1 {
					usedCount++
				}
			}
			numDeltaPocs[stIdx] = usedCount
		} else {
			numNeg, ok1 := br.readUE()
			numPos, ok2 := br.readUE()
			if !ok1 || !ok2 || numNeg > 64 || numPos > 64 {
				return nil, 0, -1, 0, false
			}
			numDeltaPocs[stIdx] = numNeg + numPos
			for i := uint64(0); i < numNeg; i++ {
				if _, ok := br.readUE(); !ok {
					return nil, 0, -1, 0, false
				}
				if !br.skipBits(1) {
					return nil, 0, -1, 0, false
				}
			}
			for i := uint64(0); i < numPos; i++ {
				if _, ok := br.readUE(); !ok {
					return nil, 0, -1, 0, false
				}
				if !br.skipBits(1) {
					return nil, 0, -1, 0, false
				}
			}
		}
	}

	ltRefPresent, ok := br.readBit()
	if !ok {
		return nil, 0, -1, 0, false
	}
	if ltRefPresent == 1 {
		numLT, ok := br.readUE()
		if !ok || numLT > 64 {
			return nil, 0, -1, 0, false
		}
		pocBits := int(log2MaxPocLsbMinus4) + 4
		for i := uint64(0); i < numLT; i++ {
			if !br.skipBits(pocBits + 1) {
				return nil, 0, -1, 0, false
			}
		}
	}

	if !br.skipBits(2) {
		return nil, 0, -1, 0, false
	}
	vuiPresent, ok := br.readBit()
	if !ok || vuiPresent == 0 {
		return nil, 0, -1, 0, false
	}
	if aspectPresent, ok := br.readBit(); !ok {
		return nil, 0, -1, 0, false
	} else if aspectPresent == 1 {
		idc, ok := br.readBits(8)
		if !ok {
			return nil, 0, -1, 0, false
		}
		if idc == 255 && !br.skipBits(32) {
			return nil, 0, -1, 0, false
		}
	}
	if overscanPresent, ok := br.readBit(); !ok {
		return nil, 0, -1, 0, false
	} else if overscanPresent == 1 && !br.skipBits(1) {
		return nil, 0, -1, 0, false
	}
	if signalPresent, ok := br.readBit(); !ok {
		return nil, 0, -1, 0, false
	} else if signalPresent == 1 {
		if !br.skipBits(4) { // video_format(3) + video_full_range_flag(1)
			return nil, 0, -1, 0, false
		}
		if colourPresent, ok := br.readBit(); !ok {
			return nil, 0, -1, 0, false
		} else if colourPresent == 1 && !br.skipBits(24) {
			return nil, 0, -1, 0, false
		}
	}
	if chromaLocPresent, ok := br.readBit(); !ok {
		return nil, 0, -1, 0, false
	} else if chromaLocPresent == 1 {
		if _, ok := br.readUE(); !ok {
			return nil, 0, -1, 0, false
		}
		if _, ok := br.readUE(); !ok {
			return nil, 0, -1, 0, false
		}
	}
	if !br.skipBits(3) { // neutral_chroma_indication + field_seq + frame_field_info
		return nil, 0, -1, 0, false
	}
	if defDispWin, ok := br.readBit(); !ok {
		return nil, 0, -1, 0, false
	} else if defDispWin == 1 {
		for i := 0; i < 4; i++ {
			if _, ok := br.readUE(); !ok {
				return nil, 0, -1, 0, false
			}
		}
	}

	timingBit = br.bit
	afterTimingBit = -1
	tp, ok := br.readBit()
	if !ok {
		return nil, 0, -1, 0, false
	}
	if tp == 0 {
		afterTimingBit = br.bit
		return rbsp, timingBit, afterTimingBit, 0, true
	}
	numUnits, ok1 := br.readBits(32)
	timeScale, ok2 := br.readBits(32)
	if !ok1 || !ok2 {
		return nil, 0, -1, 0, false
	}
	if numUnits > 0 && timeScale > 0 {
		cand := int((timeScale + numUnits/2) / numUnits)
		if cand >= 1 && cand <= 120 {
			fps = cand
		}
	}
	pocProp, ok := br.readBit()
	if !ok {
		return rbsp, timingBit, -1, fps, true
	}
	if pocProp == 1 {
		if _, ok := br.readUE(); !ok {
			return rbsp, timingBit, -1, fps, true
		}
	}
	hrdPresent, ok := br.readBit()
	if ok && hrdPresent == 0 {
		afterTimingBit = br.bit
	}
	return rbsp, timingBit, afterTimingBit, fps, true
}

func equalBitsPrefix(a, b []byte, nBits int) bool {
	return equalBitsSlice(a, 0, b, 0, nBits)
}

func equalBitsSlice(a []byte, startA int, b []byte, startB int, nBits int) bool {
	if nBits < 0 || startA < 0 || startB < 0 || startA+nBits > len(a)*8 || startB+nBits > len(b)*8 {
		return false
	}
	for i := 0; i < nBits; i++ {
		pa := startA + i
		pb := startB + i
		ba := (a[pa>>3] >> (7 - uint(pa&7))) & 1
		bb := (b[pb>>3] >> (7 - uint(pb&7))) & 1
		if ba != bb {
			return false
		}
	}
	return true
}
