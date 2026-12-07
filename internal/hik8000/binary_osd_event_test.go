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

func seedRealisticPicCfgFull() [PicCfgV30Size]byte {
	var b [PicCfgV30Size]byte
	// Seed all bytes with non-zero sentinels so untouched regions (struVILost, struHideAlarm,
	// extended OSD color/angle, padding) are proven lossless across RMW.
	for i := range b {
		b[i] = byte(0xA5 ^ (i & 0x3F))
	}
	binary.BigEndian.PutUint32(b[0x00:0x04], PicCfgV30Size)
	for i := 0x04; i < 0x24; i++ {
		b[i] = 0
	}
	copy(b[0x04:0x24], "FrontDoor01")
	binary.BigEndian.PutUint32(b[0x24:0x28], 2) // PAL
	binary.BigEndian.PutUint32(b[0x68:0x6C], 1) // ShowChanName = true
	binary.BigEndian.PutUint16(b[0x6C:0x6E], 608)
	binary.BigEndian.PutUint16(b[0x6E:0x70], 32)

	// Motion grid: clear 64×12 then set 22×18 full screen (396 active cells).
	for i := picMotionGridOffset; i < picMotionGridOffset+MotionGridWireRows*MotionGridRowBytes; i++ {
		b[i] = 0
	}
	for r := 0; r < MotionGridEZVIZRows; r++ {
		off := picMotionGridOffset + r*MotionGridRowBytes
		b[off+0] = 0xFF
		b[off+1] = 0xFF
		b[off+2] = 0x3F
	}
	b[picMotionSensOffset] = 3
	b[picMotionEnableOffset] = 1
	b[picMotionDisplayOffset] = 1
	binary.BigEndian.PutUint32(b[picMotionHandleOffset:picMotionHandleOffset+4], MotionHandleAudioWarning|MotionHandleNotifyCenter|MotionHandleEMap)
	for i := 0; i < 12; i++ {
		b[picMotionAlarmOutOffset+i] = 0
	}
	b[picMotionAlarmOutOffset] = 0x01
	for d := 0; d < 7; d++ {
		for s := 0; s < 8; s++ {
			off := picMotionSchedOffset + (d*8+s)*4
			if s == 0 {
				b[off+0], b[off+1], b[off+2], b[off+3] = 0, 0, 24, 0
			} else {
				b[off+0], b[off+1], b[off+2], b[off+3] = 0, 0, 0, 0
			}
		}
	}
	for i := 0; i < 8; i++ {
		b[picMotionRelRecordOffset+i] = 0
	}
	b[picMotionRelRecordOffset] = 0x01 // channel 1

	// 4-Zone Privacy Mask (0x768..0x78B).
	binary.BigEndian.PutUint32(b[picEnableHideOffset:picEnableHideOffset+4], 1)
	zones := [PrivacyMaskMaxZones]PrivacyMaskZone{
		{X: 100, Y: 80, Width: 200, Height: 120},
		{X: 400, Y: 300, Width: 150, Height: 100},
		{X: 0, Y: 0, Width: 0, Height: 0},
		{X: 0, Y: 0, Width: 0, Height: 0},
	}
	for i, z := range zones {
		off := picShelterOffset + i*8
		binary.BigEndian.PutUint16(b[off+0:off+2], z.X)
		binary.BigEndian.PutUint16(b[off+2:off+4], z.Y)
		binary.BigEndian.PutUint16(b[off+4:off+6], z.Width)
		binary.BigEndian.PutUint16(b[off+6:off+8], z.Height)
	}

	// Date/Time OSD (0x78C..0x79A).
	binary.BigEndian.PutUint32(b[0x78C:0x790], 1)
	binary.BigEndian.PutUint16(b[0x790:0x792], 16)
	binary.BigEndian.PutUint16(b[0x792:0x794], 544)
	b[0x794] = 4    // DD-MM-YYYY
	b[0x795] = 1    // DispWeek
	b[0x796] = 4    // OSDAttrib
	b[0x797] = 0    // 24h
	b[0x798] = 0xFF // Auto font size
	b[0x799] = 0    // Auto color
	b[0x79A] = 2    // Left aligned
	return b
}

func TestPicCfgFull_OffsetsClampingAndRMW(t *testing.T) {
	orig := seedRealisticPicCfgFull()
	cfg, err := parsePicCfgFull(orig[:])
	if err != nil {
		t.Fatalf("parsePicCfgFull: %v", err)
	}
	if cfg.ChanName != "FrontDoor01" || !cfg.ShowChanName || cfg.NameTopLeftX != 608 || cfg.NameTopLeftY != 32 {
		t.Fatalf("channel name fields mismatch: %+v", cfg)
	}
	if !cfg.ShowOSD || cfg.OSDTopLeftX != 16 || cfg.OSDTopLeftY != 544 || cfg.OSDType != 4 || !cfg.DispWeek || cfg.FontSize != 0xFF {
		t.Fatalf("OSD fields mismatch: %+v", cfg)
	}
	if !cfg.EnableHide || cfg.PrivacyMasks[0] != (PrivacyMaskZone{X: 100, Y: 80, Width: 200, Height: 120}) {
		t.Fatalf("PrivacyMask fields mismatch: en=%v z0=%+v", cfg.EnableHide, cfg.PrivacyMasks[0])
	}
	if cfg.Motion.Sensitivity != 3 || !cfg.Motion.Enable || !cfg.Motion.EnableDisplay || cfg.Motion.HandleType != 0x46 {
		t.Fatalf("Motion scalar fields mismatch: sens=%d en=%v disp=%v handle=0x%x",
			cfg.Motion.Sensitivity, cfg.Motion.Enable, cfg.Motion.EnableDisplay, cfg.Motion.HandleType)
	}
	if cfg.Motion.MotionCellCount() != 396 {
		t.Fatalf("MotionCellCount = %d, want 396 (22x18)", cfg.Motion.MotionCellCount())
	}
	if cfg.Motion.Schedule[6][0] != (MotionSchedTime{0, 0, 24, 0}) || !cfg.Motion.HasRelRecordChan(1) || cfg.Motion.HasRelRecordChan(2) {
		t.Fatalf("Motion schedule/relRecord mismatch: sched=%+v rec1=%v", cfg.Motion.Schedule[6][0], cfg.Motion.HasRelRecordChan(1))
	}

	// Unmodified round-trip must be byte-for-byte identical.
	if !bytes.Equal(marshalPicCfgFull(cfg), orig[:]) {
		t.Fatal("unmodified marshalPicCfgFull differs from original")
	}

	// Test coordinate + privacy mask width/height clamping (704×576) and lossless preservation of untouched regions.
	cfg.NameTopLeftX = 999
	cfg.NameTopLeftY = 888
	cfg.OSDTopLeftX = 900
	cfg.OSDTopLeftY = 700
	cfg.PrivacyMasks[2] = PrivacyMaskZone{X: 600, Y: 500, Width: 300, Height: 200}
	cfg.PrivacyMasks[3] = PrivacyMaskZone{X: 900, Y: 800, Width: 50, Height: 50}
	mod := marshalPicCfgFull(cfg)

	if binary.BigEndian.Uint16(mod[0x6C:0x6E]) != 704 || binary.BigEndian.Uint16(mod[0x6E:0x70]) != 576 {
		t.Fatal("Name coords not clamped to 704x576")
	}
	if binary.BigEndian.Uint16(mod[0x790:0x792]) != 704 || binary.BigEndian.Uint16(mod[0x792:0x794]) != 576 {
		t.Fatal("OSD coords not clamped to 704x576")
	}
	// Zone 2: X=600 -> W clamped to 704-600=104; Y=500 -> H clamped to 576-500=76.
	z2 := picShelterOffset + 2*8
	if binary.BigEndian.Uint16(mod[z2+4:z2+6]) != 104 || binary.BigEndian.Uint16(mod[z2+6:z2+8]) != 76 {
		t.Fatalf("Zone 2 W/H clamp wrong: W=%d H=%d", binary.BigEndian.Uint16(mod[z2+4:z2+6]), binary.BigEndian.Uint16(mod[z2+6:z2+8]))
	}
	// Zone 3: X=704 -> W=0; Y=576 -> H=0.
	z3 := picShelterOffset + 3*8
	if binary.BigEndian.Uint16(mod[z3:z3+2]) != 704 || binary.BigEndian.Uint16(mod[z3+4:z3+6]) != 0 ||
		binary.BigEndian.Uint16(mod[z3+2:z3+4]) != 576 || binary.BigEndian.Uint16(mod[z3+6:z3+8]) != 0 {
		t.Fatal("Zone 3 out-of-bounds clamp wrong")
	}

	// Untouched wire sections must remain byte-for-byte identical.
	if !bytes.Equal(mod[0x70:0x260], orig[0x70:0x260]) {
		t.Fatal("struVILost/struRes (0x70..0x25F) clobbered")
	}
	if !bytes.Equal(mod[0x574:0x578], orig[0x574:0x578]) {
		t.Fatal("alarmOut padding (0x574..0x577) clobbered")
	}
	if !bytes.Equal(mod[0x660:0x768], orig[0x660:0x768]) {
		t.Fatal("struHideAlarm (0x660..0x767) clobbered")
	}
	if !bytes.Equal(mod[0x79B:PicCfgV30Size], orig[0x79B:PicCfgV30Size]) {
		t.Fatal("extended OSD tail (0x79B..0x7AF) clobbered")
	}
}

func TestMotionGridAndRelRecordHelpers(t *testing.T) {
	cfg := &PicCfgFull{}
	cfg.SetMotionFullScreen(true)
	if cfg.Motion.MotionCellCount() != 396 {
		t.Fatalf("full screen cell count = %d, want 396", cfg.Motion.MotionCellCount())
	}
	grid := cfg.GetMotionGrid()
	for r := 0; r < MotionGridEZVIZRows; r++ {
		for c := 0; c < MotionGridEZVIZCols; c++ {
			if !grid[r][c] {
				t.Fatalf("expected cell (%d,%d) true", r, c)
			}
		}
	}

	cfg.SetMotionFullScreen(false)
	if cfg.Motion.MotionCellCount() != 0 {
		t.Fatalf("cleared cell count = %d, want 0", cfg.Motion.MotionCellCount())
	}

	// Custom sparse grid checking LSB-first byte/bit boundaries: cols 0, 7, 8, 15, 16, 21.
	var custom [MotionGridEZVIZRows][MotionGridEZVIZCols]bool
	pts := [][2]int{{0, 0}, {0, 7}, {0, 8}, {5, 15}, {10, 16}, {17, 21}}
	for _, p := range pts {
		custom[p[0]][p[1]] = true
	}
	cfg.SetMotionGrid(custom)
	if cfg.Motion.MotionCellCount() != len(pts) {
		t.Fatalf("sparse cell count = %d, want %d", cfg.Motion.MotionCellCount(), len(pts))
	}
	if cfg.Motion.Grid[0][0] != 0x81 || cfg.Motion.Grid[0][1] != 0x01 || cfg.Motion.Grid[17][2] != 0x20 {
		t.Fatalf("bit-packing mismatch: r0=%x r17=%x", cfg.Motion.Grid[0][:3], cfg.Motion.Grid[17][:3])
	}

	// Round-trip through full PICCFG wire marshal/parse.
	rt, err := parsePicCfgFull(marshalPicCfgFull(cfg))
	if err != nil {
		t.Fatalf("parsePicCfgFull: %v", err)
	}
	if rt.GetMotionGrid() != custom {
		t.Fatal("sparse 22x18 grid did not survive wire round-trip")
	}

	// RelRecordChan bitmask helpers (1..64).
	cfg.Motion.SetRelRecordChan(1, true)
	cfg.Motion.SetRelRecordChan(8, true)
	cfg.Motion.SetRelRecordChan(9, true)
	cfg.Motion.SetRelRecordChan(64, true)
	cfg.Motion.SetRelRecordChan(0, true)  // no-op
	cfg.Motion.SetRelRecordChan(65, true) // no-op
	if cfg.Motion.RelRecordChan[0] != 0x81 || cfg.Motion.RelRecordChan[1] != 0x01 || cfg.Motion.RelRecordChan[7] != 0x80 {
		t.Fatalf("RelRecordChan bitmask mismatch: %x", cfg.Motion.RelRecordChan)
	}
	if !cfg.Motion.HasRelRecordChan(1) || !cfg.Motion.HasRelRecordChan(64) || cfg.Motion.HasRelRecordChan(2) || cfg.Motion.HasRelRecordChan(0) {
		t.Fatal("HasRelRecordChan mismatch")
	}
	cfg.Motion.SetRelRecordChan(8, false)
	if cfg.Motion.HasRelRecordChan(8) || !cfg.Motion.HasRelRecordChan(1) {
		t.Fatal("clearing RelRecordChan(8) failed")
	}

	cfg.Motion.SetSchedule24x7()
	for d := 0; d < 7; d++ {
		if cfg.Motion.Schedule[d][0] != (MotionSchedTime{0, 0, 24, 0}) {
			t.Fatalf("day %d motion schedule not 24x7", d)
		}
	}
}

func TestGetSetPicCfgFull_WireRoundTrip(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	seed := seedRealisticPicCfgFull()
	srv.mu.Lock()
	srv.picBuf = seed
	srv.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	testFixtureCred := srv.cfg.password
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: testFixtureCred})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	cfg, err := cli.GetPicCfgFull(ctx, 1)
	if err != nil {
		t.Fatalf("GetPicCfgFull: %v", err)
	}
	cfg.ChanName = "Lobby-Cam"
	cfg.ShowOSD = true
	cfg.OSDType = 0 // YYYY-MM-DD
	cfg.EnableHide = true
	cfg.PrivacyMasks[0] = PrivacyMaskZone{X: 50, Y: 60, Width: 120, Height: 90}
	cfg.Motion.Sensitivity = 5
	cfg.Motion.HandleType = MotionHandleNotifyCenter | MotionHandleEmailJPEG
	cfg.SetMotionFullScreen(false)

	if err := cli.SetPicCfgFull(ctx, 1, cfg); err != nil {
		t.Fatalf("SetPicCfgFull: %v", err)
	}

	srv.mu.Lock()
	wasEnc := srv.lastCmdEnc
	wireAfter := srv.picBuf
	srv.mu.Unlock()
	if wasEnc {
		t.Fatal("SetPicCfgFull should use forceEncrypt=false")
	}
	if !bytes.Equal(wireAfter[0x660:0x768], seed[0x660:0x768]) {
		t.Fatal("SetPicCfgFull clobbered struHideAlarm bytes on server")
	}

	reloaded, err := cli.GetPicCfgFull(ctx, 1)
	if err != nil {
		t.Fatalf("GetPicCfgFull reload: %v", err)
	}
	if reloaded.ChanName != "Lobby-Cam" || reloaded.OSDType != 0 ||
		reloaded.PrivacyMasks[0] != (PrivacyMaskZone{X: 50, Y: 60, Width: 120, Height: 90}) ||
		reloaded.Motion.Sensitivity != 5 || reloaded.Motion.HandleType != (MotionHandleNotifyCenter|MotionHandleEmailJPEG) ||
		reloaded.Motion.MotionCellCount() != 0 {
		t.Fatalf("reloaded PicCfgFull mismatch: %+v", reloaded)
	}
}

func TestLogoOverlayCfg_ParseMarshalAndWire(t *testing.T) {
	var orig [LogoOverlayCfgSize]byte
	binary.BigEndian.PutUint32(orig[0x00:0x04], LogoOverlayCfgSize)
	orig[0x04] = 1
	orig[0x05], orig[0x06], orig[0x07] = 0xAA, 0xBB, 0xCC // reserved sentinel
	binary.BigEndian.PutUint32(orig[0x08:0x0C], 16)
	binary.BigEndian.PutUint32(orig[0x0C:0x10], 24)
	binary.BigEndian.PutUint16(orig[0x10:0x12], 160)
	binary.BigEndian.PutUint16(orig[0x12:0x14], 60)
	copy(orig[0x14:0x24], "EZVIZ")

	cfg, err := parseLogoOverlayCfg(orig[:])
	if err != nil {
		t.Fatalf("parseLogoOverlayCfg: %v", err)
	}
	if !cfg.Enable || cfg.X != 16 || cfg.Y != 24 || cfg.Width != 160 || cfg.Height != 60 || cfg.LogoName != "EZVIZ" {
		t.Fatalf("parsed LogoOverlayCfg mismatch: %+v", cfg)
	}
	if !bytes.Equal(marshalLogoOverlayCfg(cfg), orig[:]) {
		t.Fatal("unmodified marshalLogoOverlayCfg differs from original")
	}

	// Wire round-trip (0x113023 / 0x113024, ch=1, 36B, forceEncrypt=false).
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	buf := orig
	var getCh, setCh uint32
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetLogoOverlay:
			if len(payload) != 4 {
				return true, 14, nil
			}
			getCh = binary.BigEndian.Uint32(payload[0:4])
			getEnc = encrypted
			return true, 1, append([]byte(nil), buf[:]...)
		case CmdSetLogoOverlay:
			if len(payload) != 4+LogoOverlayCfgSize || binary.BigEndian.Uint32(payload[4:8]) != LogoOverlayCfgSize {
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

	got, err := cli.GetLogoOverlayCfg(ctx, 1)
	if err != nil {
		t.Fatalf("GetLogoOverlayCfg: %v", err)
	}
	if getCh != 1 || getEnc || !got.Enable || got.Width != 160 || got.Height != 60 {
		t.Fatalf("GET LogoOverlayCfg mismatch: ch=%d enc=%v cfg=%+v", getCh, getEnc, got)
	}

	got.Enable = false
	got.X = 32
	got.Y = 48
	if err := cli.SetLogoOverlayCfg(ctx, 1, got); err != nil {
		t.Fatalf("SetLogoOverlayCfg: %v", err)
	}
	if setCh != 1 || setEnc || buf[0x04] != 0 || binary.BigEndian.Uint32(buf[0x08:0x0C]) != 32 ||
		binary.BigEndian.Uint32(buf[0x0C:0x10]) != 48 || !bytes.Equal(buf[0x05:0x08], orig[0x05:0x08]) {
		t.Fatalf("SET LogoOverlayCfg mismatch: ch=%d enc=%v buf=%x", setCh, setEnc, buf)
	}
}

func TestPhaseCValidation(t *testing.T) {
	c := &Client{}
	ctx := context.Background()
	if _, err := c.GetPicCfgFull(ctx, 0); err == nil {
		t.Fatal("expected error for GetPicCfgFull ch=0")
	}
	if err := c.SetPicCfgFull(ctx, 0, &PicCfgFull{}); err == nil {
		t.Fatal("expected error for SetPicCfgFull ch=0")
	}
	if err := c.SetPicCfgFull(ctx, 1, nil); err == nil {
		t.Fatal("expected error for SetPicCfgFull nil")
	}
	if _, err := c.GetLogoOverlayCfg(ctx, 0); err == nil {
		t.Fatal("expected error for GetLogoOverlayCfg ch=0")
	}
	if err := c.SetLogoOverlayCfg(ctx, 0, &LogoOverlayCfg{}); err == nil {
		t.Fatal("expected error for SetLogoOverlayCfg ch=0")
	}
	if err := c.SetLogoOverlayCfg(ctx, 1, nil); err == nil {
		t.Fatal("expected error for SetLogoOverlayCfg nil")
	}
	if _, err := parsePicCfgFull(make([]byte, PicCfgV30Size-1)); err == nil {
		t.Fatal("expected error for short PICCFG_V30")
	}
	if _, err := parseLogoOverlayCfg(make([]byte, LogoOverlayCfgSize-1)); err == nil {
		t.Fatal("expected error for short LOGO_OVERLAYCFG")
	}
}
