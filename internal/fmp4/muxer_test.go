package fmp4

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Real libx264 (320x180 High profile, non-16-aligned height with crop),
// real libx265 (320x180 Main profile, conformance-window cropped, EPB inside
// profile_tier_level), and real AAC-LC 16 kHz mono ADTS frames.
const (
	testH264KeyB64 = "AAAAAWdkAAyssgKDPz4CIAAAAwAgAAAGQeKFSQAAAAFo68PLIsAAAAABZYiEC//+21vzLKpSiq0ORvowkv1w6svdwqUDRlDO08l6mYAASTNgV/CNInRpWAJoAAA7gvIEVwWUggOz"
	testH264PB64   = "AAAAAUGaOxCv/jhAAD0g"

	testH265KeyB64 = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAPJKAkAAAAAFCAQEBYAAAAwCQAAADAAADADygCggLn3lkqSTK8BaAgAAAAwCAAAAMhAAAAAFEAcFytGJAAAAAASgBrx1lqiD3z4D/8cwfyYR9+La6+s1htePBAi3gqBeWA0xOGp7QkwAAAwAkwAAUwAAAAwAAAwAKCA=="
	testH265PExact = "AAAAAQIB0Al+EMY62nD5iTrzkhnLlK0ugA=="

	testADTS0B64 = "//FgQAOf/N4CAExhdmM2MC4zMS4xMDIAAjBADg=="
	testADTS1B64 = "//FgQAF//AEYIAc="
)

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	return b
}

type boxNode struct {
	Type     string
	Offset   int
	Size     int
	Payload  []byte
	Children []boxNode
}

var containerBoxes = map[string]bool{
	"moov": true, "trak": true, "mdia": true, "minf": true,
	"dinf": true, "stbl": true, "mvex": true, "moof": true, "traf": true,
}

func parseBoxes(t *testing.T, data []byte) []boxNode {
	t.Helper()
	var out []boxNode
	off := 0
	for off < len(data) {
		if off+8 > len(data) {
			t.Fatalf("truncated box header at offset %d (len=%d)", off, len(data))
		}
		sz := int(binary.BigEndian.Uint32(data[off : off+4]))
		typ := string(data[off+4 : off+8])
		if sz < 8 || off+sz > len(data) {
			t.Fatalf("invalid box %q size=%d at offset=%d (total=%d)", typ, sz, off, len(data))
		}
		node := boxNode{
			Type:    typ,
			Offset:  off,
			Size:    sz,
			Payload: data[off+8 : off+sz],
		}
		if containerBoxes[typ] {
			node.Children = parseBoxes(t, node.Payload)
		}
		out = append(out, node)
		off += sz
	}
	return out
}

func findBox(boxes []boxNode, typ string) *boxNode {
	for i := range boxes {
		if boxes[i].Type == typ {
			return &boxes[i]
		}
		if found := findBox(boxes[i].Children, typ); found != nil {
			return found
		}
	}
	return nil
}

func TestParseH264SPSAndAVCC(t *testing.T) {
	key := mustB64(t, testH264KeyB64)
	sps, pps := ExtractH264ParamSets(key)
	if len(sps) == 0 || len(pps) == 0 {
		t.Fatalf("expected non-empty H.264 SPS/PPS, got sps=%d pps=%d", len(sps), len(pps))
	}

	avcc, info, err := BuildAVCC(sps, pps)
	if err != nil {
		t.Fatalf("BuildAVCC: %v", err)
	}
	if info.Width != 320 || info.Height != 180 {
		t.Fatalf("expected 320x180 cropped dimensions, got %dx%d", info.Width, info.Height)
	}
	if info.ProfileIDC != 100 { // High profile
		t.Fatalf("expected ProfileIDC=100 (High), got %d", info.ProfileIDC)
	}
	if !strings.HasPrefix(info.CodecString(), "avc1.64") {
		t.Fatalf("unexpected codec string: %q", info.CodecString())
	}
	if avcc[0] != 1 || avcc[4]&0x03 != 3 {
		t.Fatalf("invalid avcC header: %x", avcc[:6])
	}

	// Verify AnnexBToAVCC strips SPS/PPS and detects IDR keyframe.
	avccSample, isKey := AnnexBToAVCC(key, false, true)
	if !isKey || len(avccSample) == 0 {
		t.Fatalf("expected non-empty keyframe AVCC sample, isKey=%v len=%d", isKey, len(avccSample))
	}
	naluLen := int(binary.BigEndian.Uint32(avccSample[:4]))
	if naluLen+4 != len(avccSample) {
		t.Fatalf("expected single IDR NALU after stripping SPS/PPS, got naluLen=%d total=%d", naluLen, len(avccSample))
	}
	if avccSample[4]&0x1F != 5 {
		t.Fatalf("expected IDR NALU type 5, got %d", avccSample[4]&0x1F)
	}
}

func TestParseH265SPSAndHVCC(t *testing.T) {
	key := mustB64(t, testH265KeyB64)
	vps, sps, pps := ExtractH265ParamSets(key)
	if len(vps) == 0 || len(sps) == 0 || len(pps) == 0 {
		t.Fatalf("expected non-empty H.265 VPS/SPS/PPS, got %d/%d/%d", len(vps), len(sps), len(pps))
	}

	hvcc, info, err := BuildHVCC(vps, sps, pps)
	if err != nil {
		t.Fatalf("BuildHVCC: %v", err)
	}
	if info.Width != 320 || info.Height != 180 {
		t.Fatalf("expected 320x180 conformance-cropped dimensions, got %dx%d", info.Width, info.Height)
	}
	if info.GeneralProfileIDC != 1 {
		t.Fatalf("expected Main profile IDC 1, got %d", info.GeneralProfileIDC)
	}
	if info.GeneralProfileCompatFlags != 0x60000000 {
		t.Fatalf("expected compat flags 0x60000000, got 0x%08x", info.GeneralProfileCompatFlags)
	}
	if info.GeneralConstraintFlags[0] != 0x90 {
		t.Fatalf("expected constraint[0]=0x90, got 0x%02x", info.GeneralConstraintFlags[0])
	}
	if !strings.HasPrefix(info.CodecString(), "hvc1.1.6.L") {
		t.Fatalf("unexpected HEVC codec string: %q", info.CodecString())
	}
	// Verify fixed 23-byte hvcC header: version=1, lengthSizeMinusOne=3, numOfArrays=3
	if len(hvcc) < 23 || hvcc[0] != 1 || hvcc[21]&0x03 != 3 || hvcc[22] != 3 {
		t.Fatalf("unexpected hvcC fixed header: %x", hvcc[:23])
	}

	// Verify AnnexBToAVCC strips VPS/SPS/PPS and detects HEVC IRAP (IDR_N_LP = 20).
	hvccSample, isKey := AnnexBToAVCC(key, true, true)
	if !isKey || len(hvccSample) == 0 {
		t.Fatalf("expected non-empty HEVC keyframe sample, isKey=%v len=%d", isKey, len(hvccSample))
	}
	naluLen := int(binary.BigEndian.Uint32(hvccSample[:4]))
	if naluLen+4 != len(hvccSample) {
		t.Fatalf("expected single IDR_N_LP NALU after stripping VPS/SPS/PPS, got naluLen=%d total=%d", naluLen, len(hvccSample))
	}
	nt := (hvccSample[4] >> 1) & 0x3F
	if nt < 16 || nt > 21 {
		t.Fatalf("expected HEVC IRAP NALU 16..21, got %d", nt)
	}
}

func TestStripADTSAndASC(t *testing.T) {
	// 1. 7-byte ADTS header (protection_absent=1) from real ffmpeg AAC 16kHz mono
	adts0 := mustB64(t, testADTS0B64)
	raw0, info0, stripped0 := StripADTS(adts0)
	if !stripped0 {
		t.Fatal("expected 7-byte ADTS header to be stripped")
	}
	if len(raw0) != len(adts0)-7 {
		t.Fatalf("expected stripped length %d, got %d", len(adts0)-7, len(raw0))
	}
	if info0.ObjectType != 2 || info0.SampleRate != 16000 || info0.Channels != 1 {
		t.Fatalf("unexpected ADTS0 info: %+v", info0)
	}

	// 2. Synthetic 9-byte ADTS header with CRC (protection_absent=0)
	crcPayload := []byte{0x21, 0x10, 0x04, 0x60, 0x8C, 0x1C}
	totalLen := 9 + len(crcPayload)
	adtsCRC := []byte{
		0xFF, 0xF0, // syncword + MPEG-4 + layer 0 + protection_absent=0 (9-byte header!)
		(1 << 6) | (3 << 2) | 0,              // profile=1(AAC-LC), srIdx=3(48000Hz), ch high=0
		(2 << 6) | byte((totalLen>>11)&0x03), // ch=2 (stereo)
		byte((totalLen >> 3) & 0xFF),
		byte((totalLen&0x07)<<5) | 0x1F,
		0xFC,
		0xAB, 0xCD, // 2-byte CRC
	}
	adtsCRC = append(adtsCRC, crcPayload...)
	rawCRC, infoCRC, strippedCRC := StripADTS(adtsCRC)
	if !strippedCRC || !bytes.Equal(rawCRC, crcPayload) {
		t.Fatalf("9-byte ADTS CRC strip failed: stripped=%v got=%x want=%x", strippedCRC, rawCRC, crcPayload)
	}
	if infoCRC.ObjectType != 2 || infoCRC.SampleRate != 48000 || infoCRC.Channels != 2 {
		t.Fatalf("unexpected CRC ADTS info: %+v", infoCRC)
	}

	// 3. Raw AAC payload (no ADTS syncword) must pass through untouched
	rawIn := []byte{0x21, 0x00, 0x49, 0x90, 0x02, 0x19, 0x00, 0x23, 0x80}
	rawOut, _, strippedRaw := StripADTS(rawIn)
	if strippedRaw || !bytes.Equal(rawOut, rawIn) {
		t.Fatalf("raw AAC should pass through unchanged: stripped=%v out=%x", strippedRaw, rawOut)
	}

	// 4. AudioSpecificConfig bytes
	asc16, err := BuildAudioSpecificConfig(2, 16000, 1)
	if err != nil || !bytes.Equal(asc16, []byte{0x14, 0x08}) {
		t.Fatalf("16kHz mono AAC-LC ASC = %x (err=%v), want 1408", asc16, err)
	}
	asc48, err := BuildAudioSpecificConfig(2, 48000, 2)
	if err != nil || !bytes.Equal(asc48, []byte{0x11, 0x90}) {
		t.Fatalf("48kHz stereo AAC-LC ASC = %x (err=%v), want 1190", asc48, err)
	}
}

func TestMuxerBoxStructure(t *testing.T) {
	h265Key := mustB64(t, testH265KeyB64)
	h265P := mustB64(t, testH265PExact)
	adts0 := mustB64(t, testADTS0B64)

	vps, sps, pps := ExtractH265ParamSets(h265Key)
	m := NewMuxer()
	if err := m.ConfigureVideoH265(vps, sps, pps, 25); err != nil {
		t.Fatalf("ConfigureVideoH265: %v", err)
	}
	if err := m.ConfigureAudioAAC(AudioConfig{SampleRate: 16000, Channels: 1}); err != nil {
		t.Fatalf("ConfigureAudioAAC: %v", err)
	}

	initSeg, err := m.InitSegment()
	if err != nil {
		t.Fatalf("InitSegment: %v", err)
	}
	initBoxes := parseBoxes(t, initSeg)
	if len(initBoxes) != 2 || initBoxes[0].Type != "ftyp" || initBoxes[1].Type != "moov" {
		t.Fatalf("expected [ftyp, moov], got %d boxes", len(initBoxes))
	}
	if !bytes.Contains(initBoxes[0].Payload, []byte("iso5")) || !bytes.Contains(initBoxes[0].Payload, []byte("iso6")) {
		t.Fatalf("ftyp missing iso5/iso6 brands: %q", initBoxes[0].Payload)
	}
	if findBox(initBoxes, "mvhd") == nil || findBox(initBoxes, "mvex") == nil {
		t.Fatal("moov missing mvhd or mvex")
	}
	// Verify hvc1/hvcC and mp4a/esds are embedded inside stsd.
	if !bytes.Contains(initSeg, []byte("hvc1")) || !bytes.Contains(initSeg, []byte("hvcC")) {
		t.Fatal("init segment missing hvc1/hvcC")
	}
	if bytes.Contains(initSeg, []byte("hev1")) {
		t.Fatal("init segment must NOT use hev1 (breaks Safari/iOS)")
	}
	if !bytes.Contains(initSeg, []byte("mp4a")) || !bytes.Contains(initSeg, []byte("esds")) {
		t.Fatal("init segment missing mp4a/esds")
	}

	seg1, _, isKey1, err := m.VideoSegment(h265Key, 1000, 40, true)
	if err != nil || !isKey1 {
		t.Fatalf("VideoSegment(key): err=%v isKey=%v", err, isKey1)
	}
	seg2, _, isKey2, err := m.VideoSegment(h265P, 1040, 40, false)
	if err != nil || isKey2 {
		t.Fatalf("VideoSegment(P): err=%v isKey=%v", err, isKey2)
	}
	aseg, rawA, err := m.AudioSegment(adts0, 1000)
	if err != nil || len(rawA) != len(adts0)-7 {
		t.Fatalf("AudioSegment: err=%v rawLen=%d", err, len(rawA))
	}

	for idx, seg := range [][]byte{seg1, seg2, aseg} {
		boxes := parseBoxes(t, seg)
		if len(boxes) != 2 || boxes[0].Type != "moof" || boxes[1].Type != "mdat" {
			t.Fatalf("seg %d: expected [moof, mdat], got %+v", idx, boxes)
		}
		moof := boxes[0]
		mdat := boxes[1]
		mfhd := findBox(boxes, "mfhd")
		tfhd := findBox(boxes, "tfhd")
		tfdt := findBox(boxes, "tfdt")
		trun := findBox(boxes, "trun")
		if mfhd == nil || tfhd == nil || tfdt == nil || trun == nil {
			t.Fatalf("seg %d missing required fragment box", idx)
		}
		seq := binary.BigEndian.Uint32(mfhd.Payload[4:8])
		if seq != uint32(idx+1) {
			t.Fatalf("seg %d: mfhd seq=%d, want %d", idx, seq, idx+1)
		}
		// tfdt v1 check
		if tfdt.Payload[0] != 1 {
			t.Fatalf("seg %d: tfdt version=%d, want 1", idx, tfdt.Payload[0])
		}
		// trun data_offset must point exactly to start of mdat payload
		dataOff := int(binary.BigEndian.Uint32(trun.Payload[8:12]))
		if dataOff != moof.Size+8 {
			t.Fatalf("seg %d: trun data_offset=%d, want moof.Size+8=%d", idx, dataOff, moof.Size+8)
		}
		sampleSize := int(binary.BigEndian.Uint32(trun.Payload[16:20]))
		if sampleSize != len(mdat.Payload) {
			t.Fatalf("seg %d: trun sample_size=%d != mdat payload=%d", idx, sampleSize, len(mdat.Payload))
		}
		flags := binary.BigEndian.Uint32(trun.Payload[20:24])
		if idx == 1 && (flags&0x00010000) == 0 {
			t.Fatalf("P-frame must set sample_is_non_sync_sample flag, got 0x%08x", flags)
		}
		if idx == 0 && (flags&0x00010000) != 0 {
			t.Fatalf("I-frame must NOT set sample_is_non_sync_sample flag, got 0x%08x", flags)
		}
	}
}

func TestMuxerFFProbeValidation(t *testing.T) {
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed on PATH; skipping external container validation")
	}
	ffmpegPath, _ := exec.LookPath("ffmpeg")

	h264Key := mustB64(t, testH264KeyB64)
	h264P := mustB64(t, testH264PB64)
	h265Key := mustB64(t, testH265KeyB64)
	h265P := mustB64(t, testH265PExact)
	adts0 := mustB64(t, testADTS0B64)
	adts1 := mustB64(t, testADTS1B64)
	rawAAC0, _, _ := StripADTS(adts0)
	rawAAC1, _, _ := StripADTS(adts1)

	type probeStream struct {
		CodecType  string `json:"codec_type"`
		CodecName  string `json:"codec_name"`
		CodecTag   string `json:"codec_tag_string"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
		SampleRate string `json:"sample_rate"`
		Channels   int    `json:"channels"`
	}
	type probeResult struct {
		Streams []probeStream `json:"streams"`
	}

	cases := []struct {
		name         string
		build        func() []byte
		wantVCodec   string
		wantVTag     string
		wantW, wantH int
		wantAudio    bool
		wantSR       string
		wantCh       int
	}{
		{
			name: "H264_video_only",
			build: func() []byte {
				sps, pps := ExtractH264ParamSets(h264Key)
				m := NewMuxer()
				if err := m.ConfigureVideoH264(sps, pps, 25); err != nil {
					t.Fatalf("ConfigureVideoH264: %v", err)
				}
				initSeg, err := m.InitSegment()
				if err != nil {
					t.Fatalf("InitSegment: %v", err)
				}
				kSeg, _, _, err := m.VideoSegment(h264Key, 0, 40, true)
				if err != nil {
					t.Fatalf("VideoSegment key: %v", err)
				}
				pSeg, _, _, err := m.VideoSegment(h264P, 40, 40, false)
				if err != nil {
					t.Fatalf("VideoSegment p: %v", err)
				}
				return bytes.Join([][]byte{initSeg, kSeg, pSeg}, nil)
			},
			wantVCodec: "h264", wantVTag: "avc1", wantW: 320, wantH: 180,
		},
		{
			name: "H265_video_only",
			build: func() []byte {
				vps, sps, pps := ExtractH265ParamSets(h265Key)
				m := NewMuxer()
				if err := m.ConfigureVideoH265(vps, sps, pps, 25); err != nil {
					t.Fatalf("ConfigureVideoH265: %v", err)
				}
				initSeg, err := m.InitSegment()
				if err != nil {
					t.Fatalf("InitSegment: %v", err)
				}
				kSeg, _, _, err := m.VideoSegment(h265Key, 100, 40, true)
				if err != nil {
					t.Fatalf("VideoSegment key: %v", err)
				}
				pSeg, _, _, err := m.VideoSegment(h265P, 140, 40, false)
				if err != nil {
					t.Fatalf("VideoSegment p: %v", err)
				}
				return bytes.Join([][]byte{initSeg, kSeg, pSeg}, nil)
			},
			wantVCodec: "hevc", wantVTag: "hvc1", wantW: 320, wantH: 180,
		},
		{
			name: "H265_plus_ADTS_AAC",
			build: func() []byte {
				vps, sps, pps := ExtractH265ParamSets(h265Key)
				m := NewMuxer()
				if err := m.ConfigureVideoH265(vps, sps, pps, 25); err != nil {
					t.Fatalf("ConfigureVideoH265: %v", err)
				}
				if err := m.ConfigureAudioAAC(AudioConfig{SampleRate: 16000, Channels: 1}); err != nil {
					t.Fatalf("ConfigureAudioAAC: %v", err)
				}
				initSeg, err := m.InitSegment()
				if err != nil {
					t.Fatalf("InitSegment: %v", err)
				}
				kSeg, _, _, err := m.VideoSegment(h265Key, 0, 40, true)
				if err != nil {
					t.Fatalf("VideoSegment key: %v", err)
				}
				a0, _, err := m.AudioSegment(adts0, 0)
				if err != nil {
					t.Fatalf("AudioSegment 0: %v", err)
				}
				pSeg, _, _, err := m.VideoSegment(h265P, 40, 40, false)
				if err != nil {
					t.Fatalf("VideoSegment p: %v", err)
				}
				a1, _, err := m.AudioSegment(adts1, 64)
				if err != nil {
					t.Fatalf("AudioSegment 1: %v", err)
				}
				return bytes.Join([][]byte{initSeg, kSeg, a0, pSeg, a1}, nil)
			},
			wantVCodec: "hevc", wantVTag: "hvc1", wantW: 320, wantH: 180,
			wantAudio: true, wantSR: "16000", wantCh: 1,
		},
		{
			name: "H265_plus_raw_AAC",
			build: func() []byte {
				vps, sps, pps := ExtractH265ParamSets(h265Key)
				m := NewMuxer()
				if err := m.ConfigureVideoH265(vps, sps, pps, 25); err != nil {
					t.Fatalf("ConfigureVideoH265: %v", err)
				}
				if err := m.ConfigureAudioAAC(AudioConfig{SampleRate: 16000, Channels: 1}); err != nil {
					t.Fatalf("ConfigureAudioAAC: %v", err)
				}
				initSeg, err := m.InitSegment()
				if err != nil {
					t.Fatalf("InitSegment: %v", err)
				}
				kSeg, _, _, err := m.VideoSegment(h265Key, 0, 40, true)
				if err != nil {
					t.Fatalf("VideoSegment key: %v", err)
				}
				a0, _, err := m.AudioSegment(rawAAC0, 0)
				if err != nil {
					t.Fatalf("AudioSegment raw 0: %v", err)
				}
				pSeg, _, _, err := m.VideoSegment(h265P, 40, 40, false)
				if err != nil {
					t.Fatalf("VideoSegment p: %v", err)
				}
				a1, _, err := m.AudioSegment(rawAAC1, 64)
				if err != nil {
					t.Fatalf("AudioSegment raw 1: %v", err)
				}
				return bytes.Join([][]byte{initSeg, kSeg, a0, pSeg, a1}, nil)
			},
			wantVCodec: "hevc", wantVTag: "hvc1", wantW: 320, wantH: 180,
			wantAudio: true, wantSR: "16000", wantCh: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mp4Path := filepath.Join(t.TempDir(), tc.name+".mp4")
			if err := os.WriteFile(mp4Path, tc.build(), 0o600); err != nil {
				t.Fatalf("write temp mp4: %v", err)
			}

			cmd := exec.Command(ffprobePath, "-v", "error", "-show_streams", "-show_format", "-of", "json", mp4Path)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("ffprobe failed: %v\nstderr=%s\nstdout=%s", err, stderr.String(), stdout.String())
			}
			if stderr.Len() > 0 {
				t.Fatalf("ffprobe emitted errors/warnings: %s", stderr.String())
			}

			var res probeResult
			if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
				t.Fatalf("decode ffprobe json: %v\nraw=%s", err, stdout.String())
			}

			wantStreams := 1
			if tc.wantAudio {
				wantStreams = 2
			}
			if len(res.Streams) != wantStreams {
				t.Fatalf("expected %d streams, got %d: %+v", wantStreams, len(res.Streams), res.Streams)
			}

			vs := res.Streams[0]
			if vs.CodecType != "video" || vs.CodecName != tc.wantVCodec || vs.CodecTag != tc.wantVTag {
				t.Fatalf("unexpected video stream: %+v", vs)
			}
			if vs.Width != tc.wantW || vs.Height != tc.wantH {
				t.Fatalf("expected video %dx%d, got %dx%d", tc.wantW, tc.wantH, vs.Width, vs.Height)
			}

			if tc.wantAudio {
				as := res.Streams[1]
				if as.CodecType != "audio" || as.CodecName != "aac" || as.SampleRate != tc.wantSR || as.Channels != tc.wantCh {
					t.Fatalf("unexpected audio stream: %+v", as)
				}
			}

			// Also verify full frame decode via ffmpeg with zero decode errors.
			if ffmpegPath != "" {
				dec := exec.Command(ffmpegPath, "-v", "error", "-i", mp4Path, "-f", "null", "-")
				var decErr bytes.Buffer
				dec.Stderr = &decErr
				if err := dec.Run(); err != nil || decErr.Len() > 0 {
					t.Fatalf("ffmpeg decode failed: err=%v stderr=%s", err, decErr.String())
				}
			}
		})
	}
}

func TestSameH265SPSDecoderConfigAndParseFPS(t *testing.T) {
	mustHex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatalf("hex decode: %v", err)
		}
		return b
	}
	// Live-captured Tiandy TC-C130N (V26.2) 704x576 HEVC SPS toggling ONLY
	// VUI vui_time_scale mid-stream between 25025/1001 (25fps) and 24024/1001 (24fps).
	sps25 := mustHex("42010101600000030000030000030000030096a00582009058dae49326b96700800001f4800030e084")
	sps24 := mustHex("42010101600000030000030000030000030096a00582009058dae49326b96700800001f480002eec04")
	// Live-captured Tiandy TC-C14XN (V26.1) 640x360 HEVC SPS (20fps: nu=2, ts=40).
	vps20 := mustHex("40010c01ffff016000000300b0000003000003003fac0c000003000800000300a2a8")
	sps20 := mustHex("420101016000000300b0000003000003003fa005020169636bb932fcd4040404100000030020000003028a10")
	pps20 := mustHex("4401c0f2b03b34")

	if !SameH265SPSDecoderConfig(sps25, sps24) {
		t.Fatal("expected SameH265SPSDecoderConfig(sps25, sps24) == true for VUI time_scale-only toggle")
	}
	if SameH265SPSDecoderConfig(sps25, sps20) {
		t.Fatal("expected SameH265SPSDecoderConfig(sps25, sps20) == false for different resolution/profile")
	}
	mut := append([]byte(nil), sps25...)
	mut[18] ^= 0x01 // mutate level/profile byte before VUI
	if SameH265SPSDecoderConfig(sps25, mut) {
		t.Fatal("expected SameH265SPSDecoderConfig == false when decoder-config bytes differ")
	}

	if got := ParseH265SPSFPS(sps25); got != 25 {
		t.Fatalf("ParseH265SPSFPS(sps25) = %d, want 25", got)
	}
	if got := ParseH265SPSFPS(sps24); got != 24 {
		t.Fatalf("ParseH265SPSFPS(sps24) = %d, want 24", got)
	}
	if got := ParseH265SPSFPS(sps20); got != 20 {
		t.Fatalf("ParseH265SPSFPS(sps20) = %d, want 20", got)
	}

	// ConfigureVideoH265 with fps=0 must seed FPS from SPS VUI (20fps, not hardcoded 25fps).
	m := NewMuxer()
	if err := m.ConfigureVideoH265(vps20, sps20, pps20, 0); err != nil {
		t.Fatalf("ConfigureVideoH265: %v", err)
	}
	if got := m.TrackInfo().FPS; got != 20 {
		t.Fatalf("TrackInfo().FPS = %d, want 20 from VUI timing_info", got)
	}
}

func TestVideoSegmentContiguousNoGapsOrOverlapsUnderJitter(t *testing.T) {
	h265Key := mustB64(t, testH265KeyB64)
	h265P := mustB64(t, testH265PExact)
	vps, sps, pps := ExtractH265ParamSets(h265Key)

	m := NewMuxer()
	if err := m.ConfigureVideoH265(vps, sps, pps, 25); err != nil {
		t.Fatalf("ConfigureVideoH265: %v", err)
	}
	initSeg, err := m.InitSegment()
	if err != nil {
		t.Fatalf("InitSegment: %v", err)
	}

	// Reproduce exact live Tiandy 24.92fps cadence (periodic +41ms ticks every 17 frames),
	// an 80ms burst jitter, a backwards/duplicate timestamp glitch, and a genuine >500ms pause.
	var (
		stream   = append([]byte(nil), initSeg...)
		tsMs     int64
		prevEnd  uint64
		hasPrev  bool
		lastTsMs int64
	)
	for i := 0; i < 120; i++ {
		if i > 0 {
			switch {
			case i == 35:
				tsMs += 80 // 80ms jitter burst
			case i == 60:
				// duplicate timestamp (+0ms)
			case i == 75:
				tsMs -= 15 // brief backwards clock glitch
			case i == 100:
				tsMs += 800 // genuine >500ms stream pause (allowed to snap forward)
			case i%17 == 0:
				tsMs += 41 // Tiandy 24.92fps +1ms jitter tick
			default:
				tsMs += 40
			}
		}
		var durMs int64
		if i > 0 {
			if d := tsMs - lastTsMs; d >= 10 && d <= 500 {
				durMs = d
			}
		}
		lastTsMs = tsMs

		payload := h265P
		isKey := false
		if i%2 == 0 {
			// Alternate IDR (POC=0) + P (POC=1) matching testH265KeyB64/testH265PExact
			// so real ffmpeg HEVC decode validates all 120 jittered frames with 0 errors.
			payload = h265Key
			isKey = true
		}
		seg, _, _, err := m.VideoSegment(payload, tsMs, durMs, isKey)
		if err != nil {
			t.Fatalf("frame %d VideoSegment: %v", i, err)
		}
		stream = append(stream, seg...)

		boxes := parseBoxes(t, seg)
		tfdt := findBox(boxes, "tfdt")
		trun := findBox(boxes, "trun")
		if tfdt == nil || trun == nil {
			t.Fatalf("frame %d missing tfdt/trun", i)
		}
		curDT := binary.BigEndian.Uint64(tfdt.Payload[4:12])
		curDur := binary.BigEndian.Uint32(trun.Payload[12:16])
		if curDur == 0 {
			t.Fatalf("frame %d zero sample duration", i)
		}
		if hasPrev {
			if curDT < prevEnd {
				t.Fatalf("frame %d NEGATIVE OVERLAP: tfdt=%d < prevEnd=%d", i, curDT, prevEnd)
			}
			if i != 100 && curDT != prevEnd {
				t.Fatalf("frame %d GAP: tfdt=%d != prevEnd=%d (diff=%d)", i, curDT, prevEnd, curDT-prevEnd)
			}
			if i == 100 && curDT <= prevEnd {
				t.Fatalf("frame %d expected forward snap on 800ms pause: tfdt=%d prevEnd=%d", i, curDT, prevEnd)
			}
		}
		prevEnd = curDT + uint64(curDur)
		hasPrev = true
	}

	// Verify ffmpeg decodes the full jittered fMP4 with ZERO stderr warnings/errors.
	if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
		mp4Path := filepath.Join(t.TempDir(), "jitter_contiguous.mp4")
		if err := os.WriteFile(mp4Path, stream, 0o600); err != nil {
			t.Fatalf("write mp4: %v", err)
		}
		cmd := exec.Command(ffmpegPath, "-v", "error", "-i", mp4Path, "-f", "null", "-")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil || stderr.Len() > 0 {
			t.Fatalf("ffmpeg decode failed: err=%v stderr=%s", err, stderr.String())
		}
	}
}
