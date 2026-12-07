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

func seedRealisticRecordCfgV30() [RecordCfgV30Size]byte {
	var b [RecordCfgV30Size]byte
	// Seed reserved bytes with non-zero sentinel pattern to prove lossless RMW.
	for i := range b {
		b[i] = byte(0x90 ^ (i & 0x1F))
	}
	binary.BigEndian.PutUint32(b[0x00:0x04], RecordCfgV30Size)
	binary.BigEndian.PutUint32(b[0x04:0x08], 1) // RecordEnabled = true
	for d := 0; d < 7; d++ {
		allOff := 0x08 + d*4
		binary.BigEndian.PutUint16(b[allOff:allOff+2], 0)
		b[allOff+2] = RecordSchedTypeEZVIZEvent // 13
		// b[allOff+3] stays sentinel
		for s := 0; s < 8; s++ {
			segOff := 0x24 + (d*8+s)*8
			if s == 0 {
				b[segOff+0] = 0
				b[segOff+1] = 0
				b[segOff+2] = 24
				b[segOff+3] = 0
				b[segOff+4] = RecordSchedTypeEZVIZEvent
			} else {
				b[segOff+0] = 0
				b[segOff+1] = 0
				b[segOff+2] = 0
				b[segOff+3] = 0
				b[segOff+4] = 0
			}
			// b[segOff+5..7] stays sentinel
		}
	}
	// Put wire value 0x09 (Smart) on Wednesday AllDay and Friday seg 1 to test 9 <-> 6 remap.
	binary.BigEndian.PutUint16(b[0x08+2*4:0x08+2*4+2], 1)
	b[0x08+2*4+2] = 0x09
	segFri1 := 0x24 + (4*8+1)*8
	b[segFri1+0] = 8
	b[segFri1+1] = 30
	b[segFri1+2] = 17
	b[segFri1+3] = 45
	b[segFri1+4] = 0x09

	binary.BigEndian.PutUint32(b[0x1E4:0x1E8], RecordDelay30s) // 2
	binary.BigEndian.PutUint32(b[0x1E8:0x1EC], PreRecord10s)   // 2
	binary.BigEndian.PutUint32(b[0x1EC:0x1F0], 30)             // 30 days
	b[0x1F0] = 0                                               // RedundancyRec
	b[0x1F1] = 1                                               // AudioRec
	b[0x1F2] = RecordStreamMain                                // 0
	b[0x1F3] = 1                                               // PassbackRecord
	binary.BigEndian.PutUint16(b[0x1F4:0x1F6], 7)              // LockDuration
	b[0x1F6] = 1                                               // RecordBackup
	b[0x1F7] = 2                                               // SVCLevel
	b[0x1F8] = 0                                               // RecordManage
	b[0x1F9] = 1                                               // ExtraSaveAudio
	b[0x1FA] = 1                                               // IntelligentRecord
	// b[0x1FB] stays sentinel
	return b
}

func TestParseAndMarshalRecordCfgV30_OffsetsRemapAndRMW(t *testing.T) {
	orig := seedRealisticRecordCfgV30()
	cfg, err := parseRecordCfgV30(orig[:])
	if err != nil {
		t.Fatalf("parseRecordCfgV30: %v", err)
	}
	if !cfg.RecordEnabled || cfg.RecordDelay != RecordDelay30s || cfg.PreRecordTime != PreRecord10s || cfg.RecordDuration != 30 {
		t.Fatalf("scalar record fields mismatch: %+v", cfg)
	}
	if cfg.RedundancyRec || !cfg.AudioRec || cfg.StreamType != RecordStreamMain || cfg.LockDuration != 7 {
		t.Fatalf("tail fields mismatch: %+v", cfg)
	}
	if !cfg.AllDay[2].AllDayRecord || cfg.AllDay[2].RecordType != RecordSchedTypeSmart {
		t.Fatalf("AllDay[2] wire 0x09 -> host 6 remap failed: %+v", cfg.AllDay[2])
	}
	if cfg.Segments[0][0] != (RecordSchedSegment{StartHour: 0, StartMin: 0, StopHour: 24, StopMin: 0, RecordType: RecordSchedTypeEZVIZEvent}) {
		t.Fatalf("Segments[0][0] mismatch: %+v", cfg.Segments[0][0])
	}
	if cfg.Segments[4][1] != (RecordSchedSegment{StartHour: 8, StartMin: 30, StopHour: 17, StopMin: 45, RecordType: RecordSchedTypeSmart}) {
		t.Fatalf("Segments[4][1] wire 0x09 -> host 6 remap failed: %+v", cfg.Segments[4][1])
	}

	// Unmodified round-trip must be byte-for-byte identical.
	rt := marshalRecordCfgV30(cfg)
	if !bytes.Equal(rt, orig[:]) {
		t.Fatal("unmodified marshalRecordCfgV30 differs from original wire buffer")
	}

	// Mode helper transitions + lossless sentinel preservation.
	cfg.SetMode24x7Continuous()
	if got := cfg.RecordMode(); got != "continuous" {
		t.Fatalf("RecordMode after SetMode24x7Continuous = %q, want continuous", got)
	}
	contWire := marshalRecordCfgV30(cfg)
	if contWire[0x1FB] != orig[0x1FB] || contWire[0x08+3] != orig[0x08+3] || contWire[0x24+5] != orig[0x24+5] {
		t.Fatal("reserved sentinel bytes clobbered by marshalRecordCfgV30")
	}
	for d := 0; d < 7; d++ {
		if binary.BigEndian.Uint16(contWire[0x08+d*4:0x08+d*4+2]) != 1 || contWire[0x08+d*4+2] != RecordSchedTypeContinuous {
			t.Fatalf("day %d AllDay not continuous", d)
		}
		segOff := 0x24 + (d*8)*8
		if contWire[segOff+0] != 0 || contWire[segOff+2] != 24 || contWire[segOff+4] != RecordSchedTypeContinuous {
			t.Fatalf("day %d seg[0] not 00:00-24:00 continuous", d)
		}
	}

	cfg.SetModeEventOnly()
	if got := cfg.RecordMode(); got != "event" {
		t.Fatalf("RecordMode after SetModeEventOnly = %q, want event", got)
	}
	evtWire := marshalRecordCfgV30(cfg)
	for d := 0; d < 7; d++ {
		if binary.BigEndian.Uint16(evtWire[0x08+d*4:0x08+d*4+2]) != 0 {
			t.Fatalf("day %d AllDay should be false in EZVIZ event mode", d)
		}
		segOff := 0x24 + (d*8)*8
		if evtWire[segOff+2] != 24 || evtWire[segOff+4] != RecordSchedTypeEZVIZEvent {
			t.Fatalf("day %d seg[0] not 00:00-24:00 type 13", d)
		}
	}

	cfg.SetModeOff()
	if got := cfg.RecordMode(); got != "off" {
		t.Fatalf("RecordMode after SetModeOff = %q, want off", got)
	}
	offWire := marshalRecordCfgV30(cfg)
	if binary.BigEndian.Uint32(offWire[0x04:0x08]) != 0 {
		t.Fatal("dwRecord should be 0 after SetModeOff")
	}
}

func TestGetSetRecordCfgV30_WireFraming(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{
		step1Base64: true,
		salted:      true,
		support7:    0x80, // msgEncrypt=true, yet RECORDCFG_V30 MUST use forceEncrypt=false
	})
	var mu sync.Mutex
	recBuf := seedRealisticRecordCfgV30()
	var getCh, setCh uint32
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetRecordCfgV30:
			if len(payload) != 4 {
				return true, 14, nil
			}
			getCh = binary.BigEndian.Uint32(payload[0:4])
			getEnc = encrypted
			return true, 1, append([]byte(nil), recBuf[:]...)
		case CmdSetRecordCfgV30:
			if len(payload) != 4+RecordCfgV30Size {
				return true, 14, nil
			}
			setCh = binary.BigEndian.Uint32(payload[0:4])
			setEnc = encrypted
			if binary.BigEndian.Uint32(payload[4:8]) != RecordCfgV30Size {
				return true, 14, nil
			}
			copy(recBuf[:], payload[4:])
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

	cfg, err := cli.GetRecordCfgV30(ctx, 1)
	if err != nil {
		t.Fatalf("GetRecordCfgV30: %v", err)
	}
	if getCh != 1 || getEnc {
		t.Fatalf("GET framing wrong: ch=%d enc=%v, want 1, false", getCh, getEnc)
	}

	cfg.SetMode24x7Continuous()
	cfg.PreRecordTime = PreRecord15s
	cfg.RecordDelay = RecordDelay1m
	cfg.AudioRec = true
	if err := cli.SetRecordCfgV30(ctx, 1, cfg); err != nil {
		t.Fatalf("SetRecordCfgV30: %v", err)
	}
	if setCh != 1 || setEnc {
		t.Fatalf("SET framing wrong: ch=%d enc=%v, want 1, false", setCh, setEnc)
	}

	cfg2, err := cli.GetRecordCfgV30(ctx, 1)
	if err != nil {
		t.Fatalf("GetRecordCfgV30 reload: %v", err)
	}
	if cfg2.RecordMode() != "continuous" || cfg2.PreRecordTime != PreRecord15s || cfg2.RecordDelay != RecordDelay1m {
		t.Fatalf("reloaded RecordCfgV30 mismatch: mode=%s pre=%d delay=%d", cfg2.RecordMode(), cfg2.PreRecordTime, cfg2.RecordDelay)
	}
}

func TestSetDeviceCfgV40_LosslessRMW(t *testing.T) {
	// Direct parse/marshal sentinel test.
	var orig [DeviceCfgV40Size]byte
	for i := range orig {
		orig[i] = byte(0xB0 ^ (i & 0x0F))
	}
	binary.BigEndian.PutUint32(orig[0x00:0x04], DeviceCfgV40Size)
	for i := 0x04; i < 0x24; i++ {
		orig[i] = 0
	}
	copy(orig[0x04:0x24], "EZVIZ TY1")
	binary.BigEndian.PutUint32(orig[0x24:0x28], 88) // DVRID
	binary.BigEndian.PutUint32(orig[0x28:0x2C], 1)  // RecycleRecord = 1

	full, err := parseDeviceCfgV40Full(orig[:])
	if err != nil {
		t.Fatalf("parseDeviceCfgV40Full: %v", err)
	}
	if full.DeviceName != "EZVIZ TY1" || full.RecycleRecord != 1 || full.DVRID != 88 {
		t.Fatalf("parsed DeviceCfgV40Full mismatch: %+v", full)
	}
	if !bytes.Equal(marshalDeviceCfgV40Full(full), orig[:]) {
		t.Fatal("unmodified marshalDeviceCfgV40Full differs from original")
	}

	full.DeviceName = "Front Gate Camera 0123456789ABCDEF-EXTRA"
	full.RecycleRecord = 0
	mod := marshalDeviceCfgV40Full(full)
	if got := string(trimAtNUL(mod[0x04:0x24])); len(got) != 32 || got != "Front Gate Camera 0123456789ABCD" {
		t.Fatalf("truncated DeviceName = %q (len=%d)", got, len(got))
	}
	if binary.BigEndian.Uint32(mod[0x28:0x2C]) != 0 {
		t.Fatal("RecycleRecord not updated to 0")
	}
	if !bytes.Equal(mod[0x24:0x28], orig[0x24:0x28]) || !bytes.Equal(mod[0x2C:], orig[0x2C:]) {
		t.Fatal("read-only/reserved bytes in DEVICECFG_V40 were clobbered")
	}

	// End-to-end mock server RMW test (GET 0x1110c2 -> SET 0x1110c3, ch=0, 180B, forceEncrypt=false).
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	var gotSetBody []byte
	var gotSetEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd == CmdSetDeviceCfgV40 {
			mu.Lock()
			gotSetBody = append([]byte(nil), payload...)
			gotSetEnc = encrypted
			mu.Unlock()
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

	newName := "Warehouse-Cam-01"
	overwrite := true
	if err := cli.SetDeviceCfgV40(ctx, DeviceCfgV40Update{
		DeviceName:    &newName,
		RecycleRecord: &overwrite,
	}); err != nil {
		t.Fatalf("SetDeviceCfgV40: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotSetEnc || len(gotSetBody) != DeviceCfgV40Size {
		t.Fatalf("SET DEVICECFG_V40 framing wrong: enc=%v len=%d", gotSetEnc, len(gotSetBody))
	}
	if binary.BigEndian.Uint32(gotSetBody[0x00:0x04]) != DeviceCfgV40Size {
		t.Fatalf("dwSize = 0x%x, want 0x%x", binary.BigEndian.Uint32(gotSetBody[0x00:0x04]), DeviceCfgV40Size)
	}
	if got := string(trimAtNUL(gotSetBody[0x04:0x24])); got != newName {
		t.Fatalf("DeviceName = %q, want %q", got, newName)
	}
	if binary.BigEndian.Uint32(gotSetBody[0x28:0x2C]) != 1 {
		t.Fatalf("RecycleRecord = %d, want 1", binary.BigEndian.Uint32(gotSetBody[0x28:0x2C]))
	}
	if got := string(trimAtNUL(gotSetBody[0x8C:0xA4])); got != "CS-H6c-R105-1J5WF" {
		t.Fatalf("DevTypeName clobbered: %q", got)
	}
}

func TestSetHDCfg_LosslessRMW(t *testing.T) {
	// Direct parse/marshal lossless sentinel test.
	var orig [HDCfgSize]byte
	for i := range orig {
		orig[i] = byte(0x70 ^ (i & 0x1F))
	}
	binary.BigEndian.PutUint32(orig[0:4], HDCfgSize)
	binary.BigEndian.PutUint32(orig[4:8], 2)
	e0 := orig[8 : 8+hdEntrySize]
	binary.BigEndian.PutUint32(e0[0x00:0x04], 0)
	binary.BigEndian.PutUint32(e0[0x04:0x08], 60906)
	binary.BigEndian.PutUint32(e0[0x08:0x0C], 2048)
	binary.BigEndian.PutUint32(e0[0x0C:0x10], 0)
	e0[0x10] = HDAttrReadWrite
	e0[0x11] = 5
	binary.BigEndian.PutUint32(e0[0x14:0x18], 1)
	e0[0x18] = 1
	e0[0x1A] = 1

	e1 := orig[8+hdEntrySize : 8+2*hdEntrySize]
	binary.BigEndian.PutUint32(e1[0x00:0x04], 1)
	e1[0x10] = HDAttrReadOnly
	binary.BigEndian.PutUint32(e1[0x14:0x18], 1)
	e1[0x18] = 0

	full, err := parseHDCfgFull(orig[:])
	if err != nil {
		t.Fatalf("parseHDCfgFull: %v", err)
	}
	if !bytes.Equal(marshalHDCfgFull(full), orig[:]) {
		t.Fatal("unmodified marshalHDCfgFull differs from original")
	}

	full.Disks[0].Attr = HDAttrReadOnly
	full.Disks[0].Recycling = 0
	mod := marshalHDCfgFull(full)
	if mod[8+0x10] != HDAttrReadOnly || mod[8+0x18] != 0 {
		t.Fatalf("disk 0 attr/recycling not updated: attr=%d recyc=%d", mod[8+0x10], mod[8+0x18])
	}
	// Reserved bytes and disk 1 / unused slots 2..32 must stay byte-identical.
	if !bytes.Equal(mod[8+0x28:8+hdEntrySize], orig[8+0x28:8+hdEntrySize]) {
		t.Fatal("disk 0 byRes3 bytes clobbered")
	}
	if !bytes.Equal(mod[8+hdEntrySize:], orig[8+hdEntrySize:]) {
		t.Fatal("disk 1+ bytes clobbered")
	}

	// Wire test over mockHikServer (mockHikServer CmdGetHDCfg returns 1 disk with HDNo=1).
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	var gotSetBody []byte
	var gotSetEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd == CmdSetHDCfg {
			mu.Lock()
			gotSetBody = append([]byte(nil), payload...)
			gotSetEnc = encrypted
			mu.Unlock()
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

	attrRO := HDAttrReadOnly
	recycOn := true
	if err := cli.SetHDCfg(ctx, HDCfgUpdate{HDNo: 1, Attr: &attrRO, Recycling: &recycOn}); err != nil {
		t.Fatalf("SetHDCfg(hdNo=1): %v", err)
	}
	mu.Lock()
	if gotSetEnc || len(gotSetBody) != HDCfgSize {
		mu.Unlock()
		t.Fatalf("SET HDCFG framing wrong: enc=%v len=%d", gotSetEnc, len(gotSetBody))
	}
	if gotSetBody[8+0x10] != HDAttrReadOnly || gotSetBody[8+0x18] != 1 || binary.BigEndian.Uint32(gotSetBody[8+0x04:8+0x08]) != 60906 {
		mu.Unlock()
		t.Fatalf("SET HDCFG payload mismatch: attr=%d recyc=%d cap=%d", gotSetBody[8+0x10], gotSetBody[8+0x18], binary.BigEndian.Uint32(gotSetBody[8+0x04:8+0x08]))
	}
	mu.Unlock()

	if err := cli.SetHDCfg(ctx, HDCfgUpdate{HDNo: 99, Attr: &attrRO}); err == nil {
		t.Fatal("expected error for nonexistent HDNo 99")
	}
	badAttr := uint8(9)
	if err := cli.SetHDCfg(ctx, HDCfgUpdate{HDNo: 1, Attr: &badAttr}); err == nil {
		t.Fatal("expected error for invalid HDAttr 9")
	}
}

func TestDiskQuotaCfg_ParseMarshalAndWire(t *testing.T) {
	var orig [DiskQuotaCfgSize]byte
	for i := range orig {
		orig[i] = byte(0xC0 ^ (i & 0x0F))
	}
	binary.BigEndian.PutUint32(orig[0x00:0x04], DiskQuotaCfgSize)
	// PicQuota at 0x04
	orig[0x04+0x00] = DiskQuotaByRatio
	binary.BigEndian.PutUint16(orig[0x04+0x06:0x04+0x08], 7)
	binary.BigEndian.PutUint32(orig[0x04+0x08:0x04+0x0C], 0)
	binary.BigEndian.PutUint32(orig[0x04+0x0C:0x04+0x10], 1200)
	binary.BigEndian.PutUint32(orig[0x04+0x10:0x04+0x14], 0)
	binary.BigEndian.PutUint32(orig[0x04+0x14:0x04+0x18], 100)
	orig[0x04+0x18] = 2
	// RecordQuota at 0x34
	orig[0x34+0x00] = DiskQuotaByRatio
	binary.BigEndian.PutUint16(orig[0x34+0x06:0x34+0x08], 30)
	binary.BigEndian.PutUint32(orig[0x34+0x08:0x34+0x0C], 1)
	binary.BigEndian.PutUint32(orig[0x34+0x0C:0x34+0x10], 500)
	binary.BigEndian.PutUint32(orig[0x34+0x10:0x34+0x14], 0)
	binary.BigEndian.PutUint32(orig[0x34+0x14:0x34+0x18], 40000)
	orig[0x34+0x18] = 98

	cfg, err := parseDiskQuotaCfg(orig[:])
	if err != nil {
		t.Fatalf("parseDiskQuotaCfg: %v", err)
	}
	if cfg.QuotaType() != DiskQuotaByRatio || cfg.PicQuotaRatio() != 2 || cfg.RecordQuotaRatio() != 98 {
		t.Fatalf("quota accessors mismatch: type=%d pic=%d rec=%d", cfg.QuotaType(), cfg.PicQuotaRatio(), cfg.RecordQuotaRatio())
	}
	if cfg.PicQuota.CapacityMB() != 1200 || cfg.PicQuota.UsedSpaceMB() != 100 {
		t.Fatalf("pic capacity/used mismatch: %d/%d", cfg.PicQuota.CapacityMB(), cfg.PicQuota.UsedSpaceMB())
	}
	if wantCap := (uint64(1) << 32) | 500; cfg.RecordQuota.CapacityMB() != wantCap {
		t.Fatalf("64-bit RecordQuota.CapacityMB = %d, want %d", cfg.RecordQuota.CapacityMB(), wantCap)
	}
	if !bytes.Equal(marshalDiskQuotaCfg(cfg), orig[:]) {
		t.Fatal("unmodified marshalDiskQuotaCfg differs from original")
	}

	if err := cfg.SetQuotaRatio(55, 50); err == nil {
		t.Fatal("expected error for quota ratio sum > 100")
	}
	if err := cfg.SetQuotaRatio(10, 90); err != nil {
		t.Fatalf("SetQuotaRatio(10,90): %v", err)
	}
	mod := marshalDiskQuotaCfg(cfg)
	if mod[0x04+0x18] != 10 || mod[0x34+0x18] != 90 || !bytes.Equal(mod[0x94:0xA0], orig[0x94:0xA0]) {
		t.Fatal("DiskQuotaCfg RMW failed or clobbered tail reserved bytes")
	}

	// Wire round-trip.
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	quotaBuf := orig
	var getCh, setCh uint32
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetDiskQuotaCfg:
			if len(payload) != 4 {
				return true, 14, nil
			}
			getCh = binary.BigEndian.Uint32(payload[0:4])
			getEnc = encrypted
			return true, 1, append([]byte(nil), quotaBuf[:]...)
		case CmdSetDiskQuotaCfg:
			if len(payload) != 4+DiskQuotaCfgSize {
				return true, 14, nil
			}
			setCh = binary.BigEndian.Uint32(payload[0:4])
			setEnc = encrypted
			copy(quotaBuf[:], payload[4:])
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

	got, err := cli.GetDiskQuotaCfg(ctx, 1)
	if err != nil {
		t.Fatalf("GetDiskQuotaCfg: %v", err)
	}
	if getCh != 1 || getEnc || got.PicQuotaRatio() != 2 || got.RecordQuotaRatio() != 98 {
		t.Fatalf("GET DiskQuotaCfg mismatch: ch=%d enc=%v pic=%d rec=%d", getCh, getEnc, got.PicQuotaRatio(), got.RecordQuotaRatio())
	}
	if err := got.SetQuotaRatio(5, 95); err != nil {
		t.Fatalf("SetQuotaRatio: %v", err)
	}
	if err := cli.SetDiskQuotaCfg(ctx, 1, got); err != nil {
		t.Fatalf("SetDiskQuotaCfg: %v", err)
	}
	if setCh != 1 || setEnc || quotaBuf[0x04+0x18] != 5 || quotaBuf[0x34+0x18] != 95 {
		t.Fatalf("SET DiskQuotaCfg mismatch: ch=%d enc=%v", setCh, setEnc)
	}
}

func TestWorkStateV30_ParseAndWire(t *testing.T) {
	wire := make([]byte, WorkStateV30Size)
	binary.BigEndian.PutUint32(wire[0x00:0x04], 0) // DeviceStatic = Normal
	// HDStatic[0] at 0x04
	binary.BigEndian.PutUint32(wire[0x04:0x08], 60906)
	binary.BigEndian.PutUint32(wire[0x08:0x0C], 1536)
	binary.BigEndian.PutUint32(wire[0x0C:0x10], 0)
	// Channel 1 (index 0) at 0x190
	ch0 := wire[workStateChanOffset : workStateChanOffset+workStateChanEntrySize]
	ch0[0x00] = 1                                       // Recording
	ch0[0x01] = 0                                       // Signal OK
	ch0[0x02] = 0                                       // Hardware OK
	binary.BigEndian.PutUint32(ch0[0x04:0x08], 1850000) // 1.85 Mbps
	binary.BigEndian.PutUint32(ch0[0x08:0x0C], 2)       // 2 links
	copy(ch0[0x0C:0x10], []byte{102, 1, 168, 192})      // reversed-octet 192.168.1.102
	copy(ch0[0x0C+0x18+4:0x0C+0x18+20], net.ParseIP("2001:db8::1").To16())
	binary.BigEndian.PutUint32(ch0[0x9C:0xA0], 1)
	ch0[0xA0] = 0
	binary.BigEndian.PutUint32(ch0[0xA4:0xA8], 2100000)
	binary.BigEndian.PutUint32(ch0[0xA8:0xAC], 1)
	// LocalDisplay + bit-packed AudioChanStatus
	binary.BigEndian.PutUint32(wire[0x2D90:0x2D94], 0)
	wire[0x2D94] = 0x02 // audio ch0=0, ch1=1

	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var gotReqLen int
	var gotEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd == CmdGetWorkStateV30 {
			gotReqLen = len(payload)
			gotEnc = encrypted
			return true, 1, append([]byte(nil), wire...)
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

	ws, err := cli.GetWorkStateV30(ctx)
	if err != nil {
		t.Fatalf("GetWorkStateV30: %v", err)
	}
	if gotReqLen != 0 || gotEnc {
		t.Fatalf("WORKSTATE_V30 framing wrong: reqLen=%d enc=%v", gotReqLen, gotEnc)
	}
	if ws.DeviceStatic != 0 || ws.PrimaryDisk() != (DiskWorkState{VolumeMB: 60906, FreeSpaceMB: 1536, Status: 0}) {
		t.Fatalf("DeviceStatic/PrimaryDisk mismatch: %+v", ws.PrimaryDisk())
	}
	ch1, ok := ws.ChannelState(1)
	if !ok || !ch1.Recording() || ch1.SignalStatic != 0 || ch1.BitRate != 1850000 || ch1.ClientLinks != 2 {
		t.Fatalf("ChannelState(1) mismatch: %+v", ch1)
	}
	if len(ch1.ClientIPs) != 2 || ch1.ClientIPs[0] != "192.168.1.102" || ch1.ClientIPs[1] != "2001:db8::1" {
		t.Fatalf("ClientIPs mismatch: %+v", ch1.ClientIPs)
	}
	if ws.AudioChanStatus != [2]uint8{0, 1} {
		t.Fatalf("AudioChanStatus = %v, want [0 1]", ws.AudioChanStatus)
	}
	if _, ok := ws.ChannelState(0); ok {
		t.Fatal("ChannelState(0) should return false")
	}
}

func TestPhaseAValidation(t *testing.T) {
	c := &Client{}
	ctx := context.Background()
	if _, err := c.GetRecordCfgV30(ctx, 0); err == nil {
		t.Fatal("expected error for GetRecordCfgV30 ch=0")
	}
	if err := c.SetRecordCfgV30(ctx, 0, &RecordCfgV30{}); err == nil {
		t.Fatal("expected error for SetRecordCfgV30 ch=0")
	}
	if err := c.SetRecordCfgV30(ctx, 1, nil); err == nil {
		t.Fatal("expected error for SetRecordCfgV30 nil")
	}
	if err := c.SetDeviceCfgV40Full(ctx, nil); err == nil {
		t.Fatal("expected error for SetDeviceCfgV40Full nil")
	}
	if err := c.SetHDCfgFull(ctx, nil); err == nil {
		t.Fatal("expected error for SetHDCfgFull nil")
	}
	if _, err := c.GetDiskQuotaCfg(ctx, 0); err == nil {
		t.Fatal("expected error for GetDiskQuotaCfg ch=0")
	}
	if err := c.SetDiskQuotaCfg(ctx, 0, &DiskQuotaCfg{}); err == nil {
		t.Fatal("expected error for SetDiskQuotaCfg ch=0")
	}
	if err := c.SetDiskQuotaCfg(ctx, 1, nil); err == nil {
		t.Fatal("expected error for SetDiskQuotaCfg nil")
	}
	if _, err := parseRecordCfgV30(make([]byte, RecordCfgV30Size-1)); err == nil {
		t.Fatal("expected error for short RECORDCFG_V30")
	}
	if _, err := parseDeviceCfgV40Full(make([]byte, DeviceCfgV40Size-1)); err == nil {
		t.Fatal("expected error for short DEVICECFG_V40")
	}
	if _, err := parseHDCfgFull(make([]byte, HDCfgSize-1)); err == nil {
		t.Fatal("expected error for short HDCFG")
	}
	if _, err := parseDiskQuotaCfg(make([]byte, DiskQuotaCfgSize-1)); err == nil {
		t.Fatal("expected error for short DISK_QUOTA_CFG")
	}
	if _, err := parseWorkStateV30(make([]byte, WorkStateV30Size-1)); err == nil {
		t.Fatal("expected error for short WORKSTATE_V30")
	}
}
