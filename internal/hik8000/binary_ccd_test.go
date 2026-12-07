package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func seedRealisticCCDParamBytes() [CCDParamCfgSize]byte {
	var b [CCDParamCfgSize]byte
	// Fill reserved/untouched bytes with a non-zero sentinel pattern so RMW
	// tests prove untouched bytes survive round-trips verbatim.
	for i := range b {
		b[i] = byte(0xA0 ^ (i & 0x1F))
	}
	binary.BigEndian.PutUint32(b[0x00:0x04], CCDParamCfgSize)
	b[0x04] = 24 // Brightness
	b[0x05] = 52 // Contrast
	b[0x06] = 55 // Sharpness
	b[0x07] = 48 // Saturation
	b[0x08] = 50 // Hue
	b[0x09] = CCDEnableFuncSmartIR | CCDEnableFuncLightInhibit
	b[0x0A] = 2  // LightInhibitLevel
	b[0x0B] = 1  // GrayLevel
	b[0x0C] = 95 // GainLevel
	b[0x0D] = 3
	binary.BigEndian.PutUint32(b[0x10:0x14], 80)
	b[0x14] = 1 // WhiteBalanceMode = AWB1
	b[0x15] = 44
	b[0x16] = 66
	b[0x1C] = 1 // ExposureMode = Auto
	b[0x1D] = 50
	binary.BigEndian.PutUint32(b[0x20:0x24], 40000) // 40000us
	binary.BigEndian.PutUint32(b[0x24:0x28], 10000)
	b[0x2C] = 1 // GammaEnabled
	b[0x2D] = 60
	b[0x34] = 1 // WDREnabled = On
	b[0x35] = 50
	b[0x36] = 35
	b[0x37] = 65
	b[0x48] = CCDDayNightAuto // FilterType = 2 (Auto)
	b[0x49] = 1
	b[0x4A] = 7
	b[0x4B] = 19
	b[0x4C] = 3 // D2N
	b[0x4D] = 4 // N2D
	b[0x4E] = 5 // FilterTime
	b[0x4F] = 15
	b[0x50] = 0
	b[0x51] = 30
	b[0x52] = 10
	b[0x53] = 1
	b[0x54] = 5 // BackLightMode = Center
	b[0x55] = 12
	binary.BigEndian.PutUint32(b[0x58:0x5C], 10)
	binary.BigEndian.PutUint32(b[0x5C:0x60], 20)
	binary.BigEndian.PutUint32(b[0x60:0x64], 300)
	binary.BigEndian.PutUint32(b[0x64:0x68], 400)
	b[0x6C] = 1 // NoiseRemoveEnable = Normal
	b[0x6D] = 50
	b[0x6E] = 55
	b[0x6F] = 60
	b[0x70] = 1
	b[0x71] = 45
	b[0x74] = 0               // PowerLineFreq = 50Hz
	b[0x75] = 1               // IrisMode
	b[0x76] = CCDMirrorCenter // 3 = 180° ceiling flip
	b[0x77] = 2
	b[0x78] = 1
	b[0x79] = 9
	b[0x81] = 1
	b[0x82] = 70
	b[0x83] = 85
	b[0x94] = 1
	b[0x95] = 3
	b[0x96] = 5
	b[0x97] = 2 // SceneMode = Default
	return b
}

func TestParseAndMarshalCCDParamCfgOffsetsAndRMW(t *testing.T) {
	orig := seedRealisticCCDParamBytes()

	cfg, err := parseCCDParamCfg(orig[:])
	if err != nil {
		t.Fatalf("parseCCDParamCfg: %v", err)
	}
	if cfg.Brightness != 24 || cfg.Contrast != 52 || cfg.Sharpness != 55 || cfg.Saturation != 48 || cfg.Hue != 50 {
		t.Fatalf("color fields mismatch: %+v", cfg)
	}
	if cfg.EnableFunc != (CCDEnableFuncSmartIR|CCDEnableFuncLightInhibit) || cfg.LightInhibitLevel != 2 || cfg.GrayLevel != 1 {
		t.Fatalf("video effect flags mismatch: %+v", cfg)
	}
	if cfg.GainLevel != 95 || cfg.GainUserSet != 3 || cfg.MaxGainValue != 80 {
		t.Fatalf("gain fields mismatch: %+v", cfg)
	}
	if cfg.WhiteBalanceMode != 1 || cfg.WhiteBalanceRGain != 44 || cfg.WhiteBalanceBGain != 66 {
		t.Fatalf("WB fields mismatch: %+v", cfg)
	}
	if cfg.ExposureMode != 1 || cfg.AutoApertureLevel != 50 || cfg.VideoExposureSet != 40000 || cfg.ExposureUserSet != 10000 {
		t.Fatalf("exposure fields mismatch: %+v", cfg)
	}
	if cfg.GammaEnabled != 1 || cfg.GammaLevel != 60 {
		t.Fatalf("gamma fields mismatch: %+v", cfg)
	}
	if cfg.WDREnabled != 1 || cfg.WDRLevel1 != 50 || cfg.WDRLevel2 != 35 || cfg.WDRContrastLevel != 65 {
		t.Fatalf("WDR fields mismatch: %+v", cfg)
	}
	if cfg.DayNightFilterType != 2 || cfg.DayNightD2N != 3 || cfg.DayNightN2D != 4 || cfg.DayNightFilterTime != 5 {
		t.Fatalf("DayNight fields mismatch: %+v", cfg)
	}
	if cfg.BackLightMode != 5 || cfg.BackLightLevel != 12 || cfg.BackLightX1 != 10 || cfg.BackLightY1 != 20 || cfg.BackLightX2 != 300 || cfg.BackLightY2 != 400 {
		t.Fatalf("BackLight fields mismatch: %+v", cfg)
	}
	if cfg.NoiseRemoveEnable != 1 || cfg.NoiseRemoveLevel != 50 || cfg.NoiseRemoveSpectral != 55 || cfg.NoiseRemoveTemporal != 60 || cfg.NoiseRemove2DEnable != 1 || cfg.NoiseRemove2DLevel != 45 {
		t.Fatalf("NoiseRemove fields mismatch: %+v", cfg)
	}
	if cfg.PowerLineFreq != 0 || cfg.IrisMode != 1 || cfg.Mirror != 3 || cfg.DigitalZoom != 2 || cfg.DeadPixelDetect != 1 || cfg.BlackPwl != 9 || cfg.DynContrastEnable != 1 || cfg.DynContrast != 70 || cfg.JPEGQuality != 85 {
		t.Fatalf("misc fields mismatch: %+v", cfg)
	}
	if cfg.FilterSwitch != 1 || cfg.FocusSpeed != 3 || cfg.AutoCompInterval != 5 || cfg.SceneMode != 2 {
		t.Fatalf("tail fields mismatch: %+v", cfg)
	}

	// Unmodified round-trip must be byte-for-byte identical.
	marshaled := marshalCCDParamCfg(cfg)
	if !bytes.Equal(marshaled, orig[:]) {
		t.Fatalf("unmodified marshal differs from original")
	}

	// Modify only Brightness & Mirror; all reserved and CmosModeCfg bytes must remain intact.
	cfg.Brightness = 33
	cfg.Mirror = CCDMirrorUpDown
	mod := marshalCCDParamCfg(cfg)
	if mod[0x04] != 33 || mod[0x76] != CCDMirrorUpDown {
		t.Fatalf("modified bytes not written: [0x04]=%d [0x76]=%d", mod[0x04], mod[0x76])
	}
	if !bytes.Equal(mod[0x84:0x94], orig[0x84:0x94]) {
		t.Fatalf("CmosModeCfg bytes 0x84..0x93 were clobbered")
	}
	if !bytes.Equal(mod[0x38:0x48], orig[0x38:0x48]) {
		t.Fatalf("WDR reserved bytes 0x38..0x47 were clobbered")
	}

	if _, err := parseCCDParamCfg(make([]byte, CCDParamCfgSize-1)); err == nil {
		t.Fatal("expected error for short CCDParamCfg payload")
	}
	if _, err := parseCCDParamCfgEx(make([]byte, CCDParamCfgExSize-1)); err == nil {
		t.Fatal("expected error for short CCDParamCfgEx payload")
	}
}

func TestGetSetCCDParamCfg_EZVIZNoChannelPrefix(t *testing.T) {
	// EZVIZ: Support2 = 0x02 (bit3 == 0!), Support6 = 0x00, Support7 = 0x80 (test forceEncrypt=false!)
	srv := startMockHikServer(t, mockHikConfig{
		step1Base64: true,
		salted:      true,
		support2:    0x02,
		support6:    0x00,
		support7:    0x80, // msgEncrypt=true, yet CCD commands MUST send unencrypted (forceEncrypt=false)
	})
	ccdBuf := seedRealisticCCDParamBytes()
	var getPayloadLen, setPayloadLen int
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		switch cmd {
		case CmdGetCCDParamCfg:
			getPayloadLen = len(payload)
			getEnc = encrypted
			if len(payload) != 0 {
				return true, 14, nil // reject unexpected channel prefix
			}
			out := make([]byte, CCDParamCfgSize)
			copy(out, ccdBuf[:])
			return true, 1, out
		case CmdSetCCDParamCfg:
			setPayloadLen = len(payload)
			setEnc = encrypted
			if len(payload) != CCDParamCfgSize || binary.BigEndian.Uint32(payload[0:4]) != CCDParamCfgSize {
				return true, 14, nil
			}
			copy(ccdBuf[:], payload)
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	if cli.DeviceInfo().Support2 != 0x02 {
		t.Fatalf("DeviceInfo.Support2 = 0x%02x, want 0x02", cli.DeviceInfo().Support2)
	}

	cfg, err := cli.GetCCDParamCfg(ctx, 1)
	if err != nil {
		t.Fatalf("GetCCDParamCfg: %v", err)
	}
	if getPayloadLen != 0 || getEnc {
		t.Fatalf("GET framing wrong: payloadLen=%d encrypted=%v, want 0, false", getPayloadLen, getEnc)
	}
	if cfg.IsEx || cfg.Brightness != 24 || cfg.Mirror != CCDMirrorCenter {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}

	cfg.Brightness = 30
	cfg.WDREnabled = 2
	if err := cli.SetCCDParamCfg(ctx, 1, cfg); err != nil {
		t.Fatalf("SetCCDParamCfg: %v", err)
	}
	if setPayloadLen != CCDParamCfgSize || setEnc {
		t.Fatalf("SET framing wrong: payloadLen=%d encrypted=%v, want %d, false", setPayloadLen, setEnc, CCDParamCfgSize)
	}
	if ccdBuf[0x04] != 30 || ccdBuf[0x34] != 2 {
		t.Fatalf("server buffer not updated: bright=%d wdr=%d", ccdBuf[0x04], ccdBuf[0x34])
	}
}

func TestGetSetCCDParamCfg_WithChannelPrefix(t *testing.T) {
	// Multi-channel Hikvision: Support2 & 0x08 != 0 -> prepend BE32(ch) on GET (4B) and SET (156B).
	srv := startMockHikServer(t, mockHikConfig{
		support2: 0x08,
		support6: 0x00,
	})
	ccdBuf := seedRealisticCCDParamBytes()
	var gotGetCh, gotSetCh uint32
	srv.cmdHandler = func(_ net.Conn, cmd uint32, _ bool, payload []byte) (bool, uint32, []byte) {
		switch cmd {
		case CmdGetCCDParamCfg:
			if len(payload) != 4 {
				return true, 14, nil
			}
			gotGetCh = binary.BigEndian.Uint32(payload[0:4])
			return true, 1, append([]byte(nil), ccdBuf[:]...)
		case CmdSetCCDParamCfg:
			if len(payload) != 4+CCDParamCfgSize {
				return true, 14, nil
			}
			gotSetCh = binary.BigEndian.Uint32(payload[0:4])
			if binary.BigEndian.Uint32(payload[4:8]) != CCDParamCfgSize {
				return true, 14, nil
			}
			copy(ccdBuf[:], payload[4:])
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	cfg, err := cli.GetCCDParamCfg(ctx, 3)
	if err != nil {
		t.Fatalf("GetCCDParamCfg(3): %v", err)
	}
	if gotGetCh != 3 {
		t.Fatalf("GET channel prefix = %d, want 3", gotGetCh)
	}
	cfg.Sharpness = 77
	if err := cli.SetCCDParamCfg(ctx, 3, cfg); err != nil {
		t.Fatalf("SetCCDParamCfg(3): %v", err)
	}
	if gotSetCh != 3 || ccdBuf[0x06] != 77 {
		t.Fatalf("SET channel=%d sharpness=%d, want 3, 77", gotSetCh, ccdBuf[0x06])
	}
}

func TestGetSetCCDParamCfgEx_AndFallbackOnNoSupport(t *testing.T) {
	t.Run("Ex_Supported_496B_LosslessRMW", func(t *testing.T) {
		srv := startMockHikServer(t, mockHikConfig{
			support2: 0x08,
			support6: 0x80,
		})
		base := seedRealisticCCDParamBytes()
		exBuf := make([]byte, CCDParamCfgExSize)
		copy(exBuf[:CCDParamCfgSize], base[:])
		binary.BigEndian.PutUint32(exBuf[0x00:0x04], CCDParamCfgExSize)
		binary.BigEndian.PutUint16(exBuf[0x98:0x9A], ccdExExtSize)
		for i := 0x9C; i < CCDParamCfgExSize; i++ {
			exBuf[i] = byte((i * 7) & 0xFF)
		}
		origTail := append([]byte(nil), exBuf[0x98:]...)

		var exGetCh, exSetCh uint32
		srv.cmdHandler = func(_ net.Conn, cmd uint32, _ bool, payload []byte) (bool, uint32, []byte) {
			switch cmd {
			case CmdGetCCDParamCfgEx:
				if len(payload) != 4 {
					return true, 14, nil
				}
				exGetCh = binary.BigEndian.Uint32(payload[0:4])
				return true, 1, append([]byte(nil), exBuf...)
			case CmdSetCCDParamCfgEx:
				if len(payload) != 4+CCDParamCfgExSize {
					return true, 14, nil
				}
				exSetCh = binary.BigEndian.Uint32(payload[0:4])
				copy(exBuf, payload[4:])
				return true, 1, nil
			}
			return false, 0, nil
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer cli.Close()

		cfg, err := cli.GetCCDParamCfg(ctx, 2)
		if err != nil {
			t.Fatalf("GetCCDParamCfg Ex: %v", err)
		}
		if !cfg.IsEx || exGetCh != 2 || len(cfg.RawEx) != CCDParamCfgExSize {
			t.Fatalf("expected IsEx=true ch=2 len=496, got isEx=%v ch=%d len=%d", cfg.IsEx, exGetCh, len(cfg.RawEx))
		}

		cfg.Contrast = 66
		if err := cli.SetCCDParamCfg(ctx, 2, cfg); err != nil {
			t.Fatalf("SetCCDParamCfg Ex: %v", err)
		}
		if exSetCh != 2 || exBuf[0x05] != 66 {
			t.Fatalf("Ex SET ch=%d contrast=%d, want 2, 66", exSetCh, exBuf[0x05])
		}
		if !bytes.Equal(exBuf[0x98:], origTail) {
			t.Fatal("Ex SET corrupted extended bytes 0x98..0x1EF")
		}
	})

	t.Run("Ex_NoSupport_FallsBackToBase", func(t *testing.T) {
		srv := startMockHikServer(t, mockHikConfig{
			support2: 0x00, // base has NO channel prefix
			support6: 0x80, // advertises Ex, but device rejects 0x111098 with status 13
		})
		base := seedRealisticCCDParamBytes()
		var sawEx, sawBaseGet, sawBaseSet bool
		srv.cmdHandler = func(_ net.Conn, cmd uint32, _ bool, payload []byte) (bool, uint32, []byte) {
			switch cmd {
			case CmdGetCCDParamCfgEx:
				sawEx = true
				return true, 13, nil // NET_DVR_NOSUPPORT
			case CmdGetCCDParamCfg:
				if len(payload) != 0 {
					return true, 14, nil
				}
				sawBaseGet = true
				return true, 1, append([]byte(nil), base[:]...)
			case CmdSetCCDParamCfg:
				if len(payload) != CCDParamCfgSize {
					return true, 14, nil
				}
				sawBaseSet = true
				copy(base[:], payload)
				return true, 1, nil
			}
			return false, 0, nil
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer cli.Close()

		cfg, err := cli.GetCCDParamCfg(ctx, 1)
		if err != nil {
			t.Fatalf("GetCCDParamCfg fallback: %v", err)
		}
		if !sawEx || !sawBaseGet || cfg.IsEx {
			t.Fatalf("expected Ex->Base fallback: sawEx=%v sawBaseGet=%v isEx=%v", sawEx, sawBaseGet, cfg.IsEx)
		}
		cfg.Hue = 41
		if err := cli.SetCCDParamCfg(ctx, 1, cfg); err != nil {
			t.Fatalf("SetCCDParamCfg fallback: %v", err)
		}
		if !sawBaseSet || base[0x08] != 41 {
			t.Fatalf("expected base SET: sawBaseSet=%v hue=%d", sawBaseSet, base[0x08])
		}
	})
}

func TestCCDParamCfgValidation(t *testing.T) {
	c := &Client{}
	if _, err := c.GetCCDParamCfg(context.Background(), 0); err == nil {
		t.Fatal("expected error for channel 0")
	}
	if err := c.SetCCDParamCfg(context.Background(), 0, &CCDParamCfg{}); err == nil {
		t.Fatal("expected error for channel 0")
	}
	if err := c.SetCCDParamCfg(context.Background(), 1, nil); err == nil {
		t.Fatal("expected error for nil cfg")
	}
}
