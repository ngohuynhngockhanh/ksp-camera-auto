package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"
)

func TestAudioInputCfg_ParseMarshalAndWire(t *testing.T) {
	orig := [AudioInputCfgSize]byte{AudioInputMicIn, 80, 1, 0xA1, 0xB2, 0xC3, 0xD4, 0xE5}
	cfg, err := parseAudioInputCfg(orig[:])
	if err != nil {
		t.Fatalf("parseAudioInputCfg: %v", err)
	}
	if cfg.InputType != AudioInputMicIn || cfg.Volume != 80 || !cfg.NoiseFilter {
		t.Fatalf("parsed AudioInputCfg mismatch: %+v", cfg)
	}
	if !bytes.Equal(marshalAudioInputCfg(cfg), orig[:]) {
		t.Fatal("unmodified marshalAudioInputCfg differs from original")
	}

	// Clamping > 100 and preserving reserved bytes [3..7].
	cfg.Volume = 150
	cfg.NoiseFilter = false
	cfg.InputType = AudioInputLineIn
	mod := marshalAudioInputCfg(cfg)
	if mod[0] != AudioInputLineIn || mod[1] != 100 || mod[2] != 0 || !bytes.Equal(mod[3:], orig[3:]) {
		t.Fatalf("marshalAudioInputCfg clamp/RMW failed: %x", mod)
	}

	// Wire round-trip (ch=1, 8B, forceEncrypt=false even with support7=0x80).
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	buf := orig
	var getCh, setCh uint32
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetAudioInput:
			if len(payload) != 4 {
				return true, 14, nil
			}
			getCh = binary.BigEndian.Uint32(payload[0:4])
			getEnc = encrypted
			return true, 1, append([]byte(nil), buf[:]...)
		case CmdSetAudioInput:
			if len(payload) != 4+AudioInputCfgSize {
				return true, 14, nil
			}
			setCh = binary.BigEndian.Uint32(payload[0:4])
			setEnc = encrypted
			copy(buf[:], payload[4:])
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	testFixtureCred := srv.cfg.password
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: testFixtureCred})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	got, err := cli.GetAudioInputCfg(ctx, 1)
	if err != nil {
		t.Fatalf("GetAudioInputCfg: %v", err)
	}
	if getCh != 1 || getEnc || got.Volume != 80 {
		t.Fatalf("GET AudioInputCfg mismatch: ch=%d enc=%v vol=%d", getCh, getEnc, got.Volume)
	}
	got.Volume = 45
	got.NoiseFilter = true
	if err := cli.SetAudioInputCfg(ctx, 1, got); err != nil {
		t.Fatalf("SetAudioInputCfg: %v", err)
	}
	if setCh != 1 || setEnc || buf[1] != 45 || buf[2] != 1 || !bytes.Equal(buf[3:], orig[3:]) {
		t.Fatalf("SET AudioInputCfg mismatch: ch=%d enc=%v buf=%x", setCh, setEnc, buf)
	}
}

func TestAudioOutVolumeCfg_BE16HeaderAndWire(t *testing.T) {
	var orig [AudioOutVolumeCfgSize]byte
	for i := range orig {
		orig[i] = byte(0x50 ^ (i & 0x1F))
	}
	// CRITICAL: BE16(0x0044) at [0:2] + 0x00,0x00 at [2:4] (NOT BE32!).
	orig[0] = 0x00
	orig[1] = 0x44
	orig[2] = 0x00
	orig[3] = 0x00
	orig[4] = 63

	cfg, err := parseAudioOutVolumeCfg(orig[:])
	if err != nil {
		t.Fatalf("parseAudioOutVolumeCfg: %v", err)
	}
	if cfg.Volume != 63 {
		t.Fatalf("Volume = %d, want 63", cfg.Volume)
	}
	if !bytes.Equal(marshalAudioOutVolumeCfg(cfg), orig[:]) {
		t.Fatal("unmodified marshalAudioOutVolumeCfg differs from original")
	}

	// Verify BE32 header [00 00 00 44] is rejected on parse (catches accidental BE32 bug).
	badBE32 := orig
	binary.BigEndian.PutUint32(badBE32[0:4], AudioOutVolumeCfgSize)
	if _, err := parseAudioOutVolumeCfg(badBE32[:]); err == nil {
		t.Fatal("expected error for BE32 header instead of BE16 wSize")
	}

	// Verify marshal ALWAYS writes BE16 [0x00, 0x44, 0x00, 0x00], clamps >100, and preserves [5..67].
	cfg.Volume = 120
	mod := marshalAudioOutVolumeCfg(cfg)
	if !bytes.Equal(mod[0:4], []byte{0x00, 0x44, 0x00, 0x00}) {
		t.Fatalf("AudioOutVolume header = %x, want 00440000", mod[0:4])
	}
	if mod[4] != 100 || !bytes.Equal(mod[5:], orig[5:]) {
		t.Fatalf("AudioOutVolume clamp/RMW failed: vol=%d", mod[4])
	}

	// Wire round-trip (ch=1, 68B, forceEncrypt=false).
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	buf := orig
	var getCh, setCh uint32
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetAudioOutVolume:
			if len(payload) != 4 {
				return true, 14, nil
			}
			getCh = binary.BigEndian.Uint32(payload[0:4])
			getEnc = encrypted
			return true, 1, append([]byte(nil), buf[:]...)
		case CmdSetAudioOutVolume:
			if len(payload) != 4+AudioOutVolumeCfgSize {
				return true, 14, nil
			}
			// Enforce BE16 header on wire!
			if payload[4] != 0x00 || payload[5] != 0x44 || payload[6] != 0x00 || payload[7] != 0x00 {
				return true, 14, nil
			}
			setCh = binary.BigEndian.Uint32(payload[0:4])
			setEnc = encrypted
			copy(buf[:], payload[4:])
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	testFixtureCred := srv.cfg.password
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: testFixtureCred})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	got, err := cli.GetAudioOutVolume(ctx, 1)
	if err != nil {
		t.Fatalf("GetAudioOutVolume: %v", err)
	}
	if getCh != 1 || getEnc || got.Volume != 63 {
		t.Fatalf("GET AudioOutVolume mismatch: ch=%d enc=%v vol=%d", getCh, getEnc, got.Volume)
	}
	got.Volume = 75
	if err := cli.SetAudioOutVolume(ctx, 1, got); err != nil {
		t.Fatalf("SetAudioOutVolume: %v", err)
	}
	if setCh != 1 || setEnc || buf[4] != 75 || !bytes.Equal(buf[5:], orig[5:]) {
		t.Fatalf("SET AudioOutVolume mismatch: ch=%d enc=%v vol=%d", setCh, setEnc, buf[4])
	}
}

func TestAudioTalkCodecCfg_ParseMarshalAndWire(t *testing.T) {
	orig := [AudioTalkCodecCfgSize]byte{AudioEncAAC, AudioSampleRate16kHz, 3, 0x11, 0x22, 0x33, 0x44, 0x01}
	cfg, err := parseAudioTalkCodecCfg(orig[:])
	if err != nil {
		t.Fatalf("parseAudioTalkCodecCfg: %v", err)
	}
	if cfg.EncType != AudioEncAAC || cfg.SampleRate != AudioSampleRate16kHz || cfg.BitRate != 3 || cfg.Support != 1 {
		t.Fatalf("parsed AudioTalkCodecCfg mismatch: %+v", cfg)
	}
	if !bytes.Equal(marshalAudioTalkCodecCfg(cfg), orig[:]) {
		t.Fatal("unmodified marshalAudioTalkCodecCfg differs from original")
	}

	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	buf := orig
	var getLen, setLen int
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetCompressCfgAud:
			getLen = len(payload)
			getEnc = encrypted
			if len(payload) != 0 {
				return true, 14, nil
			}
			return true, 1, append([]byte(nil), buf[:]...)
		case CmdSetCompressCfgAud:
			setLen = len(payload)
			setEnc = encrypted
			if len(payload) != AudioTalkCodecCfgSize {
				return true, 14, nil
			}
			copy(buf[:], payload)
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	testFixtureCred := srv.cfg.password
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: testFixtureCred})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	got, err := cli.GetAudioTalkCodec(ctx)
	if err != nil {
		t.Fatalf("GetAudioTalkCodec: %v", err)
	}
	if getLen != 0 || getEnc || got.EncType != AudioEncAAC {
		t.Fatalf("GET AudioTalkCodec mismatch: len=%d enc=%v encType=%d", getLen, getEnc, got.EncType)
	}
	got.EncType = AudioEncG711U
	got.SampleRate = AudioSampleRate8kHz
	if err := cli.SetAudioTalkCodec(ctx, got); err != nil {
		t.Fatalf("SetAudioTalkCodec: %v", err)
	}
	if setLen != AudioTalkCodecCfgSize || setEnc || buf[0] != AudioEncG711U || buf[1] != AudioSampleRate8kHz || !bytes.Equal(buf[3:], orig[3:]) {
		t.Fatalf("SET AudioTalkCodec mismatch: len=%d enc=%v buf=%x", setLen, setEnc, buf)
	}
}

func TestAlarmSoundModeCfg_BE16HeaderAndWire(t *testing.T) {
	var orig [AlarmSoundModeCfgSize]byte
	for i := 12; i < AlarmSoundModeCfgSize; i++ {
		orig[i] = byte(0xD0 ^ i)
	}
	// CRITICAL: BE16(0x0018) at [0:2] + 0x00,0x00 at [2:4] (NOT BE32!).
	orig[0] = 0x00
	orig[1] = 0x18
	orig[2] = 0x00
	orig[3] = 0x00
	binary.BigEndian.PutUint32(orig[4:8], 1)
	binary.BigEndian.PutUint32(orig[8:12], AlarmSoundModeHint)

	cfg, err := parseAlarmSoundModeCfg(orig[:])
	if err != nil {
		t.Fatalf("parseAlarmSoundModeCfg: %v", err)
	}
	if cfg.Channel != 1 || cfg.SoundMode != AlarmSoundModeHint {
		t.Fatalf("parsed AlarmSoundModeCfg mismatch: %+v", cfg)
	}
	if !bytes.Equal(marshalAlarmSoundModeCfg(cfg, 1), orig[:]) {
		t.Fatal("unmodified marshalAlarmSoundModeCfg differs from original")
	}

	// Verify BE32 [00 00 00 18] fails parse (b[3]=0x18 -> 0x18*0xFFFF is not BE16 size 0x18; test zeroed header too).
	badZero := orig
	badZero[0], badZero[1], badZero[2], badZero[3] = 0, 0, 0, 0
	if _, err := parseAlarmSoundModeCfg(badZero[:]); err == nil {
		t.Fatal("expected error for zero BE16 header")
	}

	// Wire round-trip (GET 0x120007 / SET 0x120006, ch=1, 24B BE16 wSize, forceEncrypt=false).
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	buf := orig
	var getCh, setCh uint32
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetAlarmSoundMode:
			if len(payload) != 4 {
				return true, 14, nil
			}
			getCh = binary.BigEndian.Uint32(payload[0:4])
			getEnc = encrypted
			return true, 1, append([]byte(nil), buf[:]...)
		case CmdSetAlarmSoundMode:
			if len(payload) != 4+AlarmSoundModeCfgSize {
				return true, 14, nil
			}
			if payload[4] != 0x00 || payload[5] != 0x18 || payload[6] != 0x00 || payload[7] != 0x00 {
				return true, 14, nil
			}
			setCh = binary.BigEndian.Uint32(payload[0:4])
			setEnc = encrypted
			copy(buf[:], payload[4:])
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	testFixtureCred := srv.cfg.password
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: testFixtureCred})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	got, err := cli.GetAlarmSoundMode(ctx, 1)
	if err != nil {
		t.Fatalf("GetAlarmSoundMode: %v", err)
	}
	if getCh != 1 || getEnc || got.SoundMode != AlarmSoundModeHint {
		t.Fatalf("GET AlarmSoundMode mismatch: ch=%d enc=%v mode=%d", getCh, getEnc, got.SoundMode)
	}

	got.SoundMode = AlarmSoundModeMute
	got.Channel = 0 // Verify default channel fill-in
	if err := cli.SetAlarmSoundMode(ctx, 1, got); err != nil {
		t.Fatalf("SetAlarmSoundMode: %v", err)
	}
	if setCh != 1 || setEnc || binary.BigEndian.Uint32(buf[4:8]) != 1 || binary.BigEndian.Uint32(buf[8:12]) != AlarmSoundModeMute || !bytes.Equal(buf[12:], orig[12:]) {
		t.Fatalf("SET AlarmSoundMode mismatch: ch=%d enc=%v buf=%x", setCh, setEnc, buf)
	}

	badMode := &AlarmSoundModeCfg{Channel: 1, SoundMode: 9}
	if err := cli.SetAlarmSoundMode(ctx, 1, badMode); err == nil {
		t.Fatal("expected error for invalid SoundMode 9")
	}
}

func TestStreamAudioSettings_LosslessRMW(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	testFixtureCred := srv.cfg.password
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: testFixtureCred})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	// Seeded mockHikServer has Main: StreamType=1 (host -> wire 3 = VideoAndAudio), AudioEncType=7 (AAC), Res=27, H265;
	// Sub: StreamType=0 (host -> wire 1 = VideoOnly), AudioEncType=2 (G.711A), Res=16, H264.
	initial, err := cli.GetStreamAudioSettings(ctx, 1)
	if err != nil {
		t.Fatalf("GetStreamAudioSettings: %v", err)
	}
	if !initial.Main.AudioEnabled || initial.Main.StreamType != StreamTypeWireVideoAndAudio || initial.Main.AudioEncType != AudioEncAAC {
		t.Fatalf("initial Main mismatch: %+v", initial.Main)
	}
	if initial.Sub.AudioEnabled || initial.Sub.StreamType != StreamTypeWireVideoOnly || initial.Sub.AudioEncType != AudioEncG711A {
		t.Fatalf("initial Sub mismatch: %+v", initial.Sub)
	}

	// Disable Main audio (wire 1 = VideoOnly), switch Sub audio ON (wire 3 = VideoAndAudio) + G.711U + quality/complexity.
	mainAudioOff := false
	subWireVA := StreamTypeWireVideoAndAudio
	g711u := AudioEncG711U
	qual := uint8(1)
	cmplx := uint8(2)
	updated, err := cli.SetStreamAudioSettings(ctx, 1, StreamAudioUpdate{
		Main: &StreamAudioTrackUpdate{
			AudioEnabled: &mainAudioOff,
			PicQuality:   &qual,
			Complexity:   &cmplx,
		},
		Sub: &StreamAudioTrackUpdate{
			StreamType:   &subWireVA,
			AudioEncType: &g711u,
		},
	})
	if err != nil {
		t.Fatalf("SetStreamAudioSettings: %v", err)
	}

	// Verify exact wire bytes in mockHikServer (block 0 at 0x04, block 3 at 0x58).
	srv.mu.Lock()
	wireCopy := append([]byte(nil), srv.compressBuf...)
	srv.mu.Unlock()
	if wireCopy[0x04] != StreamTypeWireVideoOnly {
		t.Fatalf("wire Main StreamType = %d, want 1 (VideoOnly)", wireCopy[0x04])
	}
	if wireCopy[0x04+0x03] != 1 || wireCopy[0x04+0x12] != 2 {
		t.Fatalf("wire Main PicQuality/Complexity mismatch: qual=%d cmplx=%d", wireCopy[0x04+0x03], wireCopy[0x04+0x12])
	}
	if wireCopy[0x58] != StreamTypeWireVideoAndAudio || wireCopy[0x58+0x11] != AudioEncG711U {
		t.Fatalf("wire Sub StreamType/AudioEncType mismatch: st=%d aenc=%d", wireCopy[0x58], wireCopy[0x58+0x11])
	}

	// Verify video parameters + Event block were NOT clobbered!
	if updated.Main.Resolution != 27 || updated.Main.VideoBitrate != (0x80000000|2048000) ||
		updated.Main.VideoFrameRate != 17 || updated.Main.IntervalFrameI != 50 || updated.Main.VideoEncType != 10 {
		t.Fatalf("Main video settings clobbered: %+v", updated.Main)
	}
	if updated.Sub.Resolution != 16 || updated.Sub.VideoBitrate != 15 ||
		updated.Sub.VideoFrameRate != 14 || updated.Sub.IntervalFrameI != 25 || updated.Sub.VideoEncType != 1 {
		t.Fatalf("Sub video settings clobbered: %+v", updated.Sub)
	}
	if updated.Event.StreamType != 0x81 || updated.Event.Resolution != 27 {
		t.Fatalf("Event stream clobbered: %+v", updated.Event)
	}

	// Verify CodecToAudioEncType helper.
	if code, ok := CodecToAudioEncType("g.711u"); !ok || code != AudioEncG711U {
		t.Fatalf("CodecToAudioEncType(g.711u) = %d, %v", code, ok)
	}
	if code, ok := CodecToAudioEncType("AAC"); !ok || code != AudioEncAAC {
		t.Fatalf("CodecToAudioEncType(AAC) = %d, %v", code, ok)
	}
	if _, ok := CodecToAudioEncType("unknown"); ok {
		t.Fatal("expected unknown audio codec to fail")
	}

	// Verify invalid wire StreamType rejected.
	badST := uint8(2)
	if err := updated.ApplyStreamAudioUpdate(StreamAudioUpdate{Main: &StreamAudioTrackUpdate{StreamType: &badST}}); err == nil {
		t.Fatal("expected error for invalid wire StreamType 2")
	}
}

func TestPhaseBValidation(t *testing.T) {
	c := &Client{}
	ctx := context.Background()
	if _, err := c.GetAudioInputCfg(ctx, 0); err == nil {
		t.Fatal("expected error for GetAudioInputCfg ch=0")
	}
	if err := c.SetAudioInputCfg(ctx, 0, &AudioInputCfg{}); err == nil {
		t.Fatal("expected error for SetAudioInputCfg ch=0")
	}
	if err := c.SetAudioInputCfg(ctx, 1, nil); err == nil {
		t.Fatal("expected error for SetAudioInputCfg nil")
	}
	if _, err := c.GetAudioOutVolume(ctx, 0); err == nil {
		t.Fatal("expected error for GetAudioOutVolume ch=0")
	}
	if err := c.SetAudioOutVolume(ctx, 0, &AudioOutVolumeCfg{}); err == nil {
		t.Fatal("expected error for SetAudioOutVolume ch=0")
	}
	if err := c.SetAudioOutVolume(ctx, 1, nil); err == nil {
		t.Fatal("expected error for SetAudioOutVolume nil")
	}
	if err := c.SetAudioTalkCodec(ctx, nil); err == nil {
		t.Fatal("expected error for SetAudioTalkCodec nil")
	}
	if _, err := c.GetAlarmSoundMode(ctx, 0); err == nil {
		t.Fatal("expected error for GetAlarmSoundMode ch=0")
	}
	if err := c.SetAlarmSoundMode(ctx, 0, &AlarmSoundModeCfg{}); err == nil {
		t.Fatal("expected error for SetAlarmSoundMode ch=0")
	}
	if err := c.SetAlarmSoundMode(ctx, 1, nil); err == nil {
		t.Fatal("expected error for SetAlarmSoundMode nil")
	}
	if _, err := parseAudioInputCfg(make([]byte, AudioInputCfgSize-1)); err == nil {
		t.Fatal("expected error for short AudioInputCfg")
	}
	if _, err := parseAudioOutVolumeCfg(make([]byte, AudioOutVolumeCfgSize-1)); err == nil {
		t.Fatal("expected error for short AudioOutVolumeCfg")
	}
	if _, err := parseAudioTalkCodecCfg(make([]byte, AudioTalkCodecCfgSize-1)); err == nil {
		t.Fatal("expected error for short AudioTalkCodecCfg")
	}
	if _, err := parseAlarmSoundModeCfg(make([]byte, AlarmSoundModeCfgSize-1)); err == nil {
		t.Fatal("expected error for short AlarmSoundModeCfg")
	}
}
