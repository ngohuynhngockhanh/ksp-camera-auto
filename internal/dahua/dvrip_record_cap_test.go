package dahua

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeDVRIPRPCHandler func(method string, object int64, params map[string]any) (result any, respParams any, rpcErr any)

type fakeDVRIPRPCServer struct {
	ln          net.Listener
	addr        string
	handler     fakeDVRIPRPCHandler
	snapHandler func(channel int) ([]byte, bool)
}

func startFakeDVRIPRPCServer(t *testing.T, handler fakeDVRIPRPCHandler) *fakeDVRIPRPCServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeDVRIPRPCServer{
		ln:      ln,
		addr:    ln.Addr().String(),
		handler: handler,
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handleConn(c)
		}
	}()
	return s
}

func (s *fakeDVRIPRPCServer) handleConn(c net.Conn) {
	defer c.Close()
	const sessID = uint32(0x10203040)
	hdr := make([]byte, headerLen)
	for {
		if _, err := io.ReadFull(c, hdr); err != nil {
			return
		}
		chunkLen := binary.LittleEndian.Uint32(hdr[4:8])
		payload := make([]byte, chunkLen)
		if chunkLen > 0 {
			if _, err := io.ReadFull(c, payload); err != nil {
				return
			}
		}

		switch {
		case hdr[0] == 0xa0 && hdr[1] == 0x01:
			body := []byte("Realm:Login to FAKE_DVRIP\r\nRandom:87654321\r\n\r\n")
			rh := make([]byte, headerLen)
			binary.BigEndian.PutUint32(rh[0:4], 0xb0000000)
			binary.LittleEndian.PutUint32(rh[4:8], uint32(len(body)))
			_, _ = c.Write(append(rh, body...))

		case hdr[0] == 0xa0 && hdr[1] == 0x05:
			rh := make([]byte, headerLen)
			binary.BigEndian.PutUint32(rh[0:4], 0xb0000000)
			rh[9] = 0x08
			binary.LittleEndian.PutUint32(rh[16:20], sessID)
			_, _ = c.Write(rh)

		case hdr[0] == 0x11:
			ch := 0
			if len(payload) > 0 {
				ch = int(payload[0])
			}
			if s.snapHandler == nil {
				return
			}
			jpeg, ok := s.snapHandler(ch)
			if !ok {
				return
			}
			// Send JPEG in one 0xbc data frame followed by a zero-length 0xbc terminator.
			dataHdr := make([]byte, headerLen)
			dataHdr[0] = 0xbc
			binary.LittleEndian.PutUint32(dataHdr[4:8], uint32(len(jpeg)))
			_, _ = c.Write(append(dataHdr, jpeg...))
			endHdr := make([]byte, headerLen)
			endHdr[0] = 0xbc
			_, _ = c.Write(endHdr)

		case hdr[0] == 0xf6:
			var req struct {
				ID     int            `json:"id"`
				Method string         `json:"method"`
				Object int64          `json:"object"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(bytesTrimNull(payload), &req)
			var res, rp, rerr any
			if s.handler != nil {
				res, rp, rerr = s.handler(req.Method, req.Object, req.Params)
			} else {
				res = false
			}
			env := map[string]any{
				"id":      req.ID,
				"session": sessID,
				"result":  res,
			}
			if rp != nil {
				env["params"] = rp
			}
			if rerr != nil {
				env["error"] = rerr
			}
			b, _ := json.Marshal(env)
			rh := make([]byte, headerLen)
			binary.BigEndian.PutUint32(rh[0:4], 0xf6000000)
			binary.LittleEndian.PutUint32(rh[4:8], uint32(len(b)))
			binary.LittleEndian.PutUint32(rh[8:12], uint32(req.ID))
			binary.LittleEndian.PutUint32(rh[16:20], uint32(len(b)))
			binary.LittleEndian.PutUint32(rh[24:28], sessID)
			_, _ = c.Write(append(rh, b...))
		}
	}
}

func TestRecordScheduleDVRIP_GetSetAndValidation(t *testing.T) {
	var mu sync.Mutex
	recordTbl := []any{
		map[string]any{
			"Enable": true, "Format": "dav", "PreRecord": float64(4), "MaxRecordTime": float64(300),
			"Redundancy": false, "Stream": float64(0), "HolidayEnable": true,
			"TimeSection": []any{[]any{"1 00:00:00-24:00:00"}},
		},
		map[string]any{
			"Enable": true, "Format": "dav", "PreRecord": float64(4), "MaxRecordTime": float64(300),
			"Redundancy": false, "Stream": float64(0), "HolidayEnable": true,
			"TimeSection": []any{
				[]any{"1 00:00:00-24:00:00", "0 00:00:00-24:00:00"},
				[]any{"1 00:00:00-24:00:00", "0 00:00:00-24:00:00"},
			},
		},
	}
	modeTbl := []any{
		map[string]any{"Mode": float64(1), "ModeExtra1": float64(2), "ModeExtra2": float64(2)},
		map[string]any{"Mode": float64(1), "ModeExtra1": float64(2), "ModeExtra2": float64(2)},
	}
	storageGroupTbl := []any{
		map[string]any{"Name": "ReadWrite", "OverWrite": true, "FileHoldTime": float64(0)},
		map[string]any{"Name": "Redundant", "OverWrite": false, "FileHoldTime": float64(0)},
	}
	mediaGlobalTbl := map[string]any{"PacketLength": float64(60), "PacketSize": float64(1048576), "PacketType": float64(0)}
	quotaTbl := []any{
		map[string]any{"Channel": float64(0), "Days": float64(7), "Bitrate": float64(4096), "StreamMode": float64(1)},
		map[string]any{"Channel": float64(1), "Days": float64(30), "Bitrate": float64(2048), "StreamMode": float64(1)},
	}
	var hideOptional atomic.Bool

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "configManager.getConfig":
			switch anyString(params["name"]) {
			case "Record":
				return true, map[string]any{"table": deepCopyAny(recordTbl)}, nil
			case "Record[1]":
				return true, map[string]any{"table": deepCopyAny(recordTbl[1])}, nil
			case "RecordMode":
				return true, map[string]any{"table": deepCopyAny(modeTbl)}, nil
			case "RecordMode[1]":
				return true, map[string]any{"table": deepCopyAny(modeTbl[1])}, nil
			case "StorageGroup":
				return true, map[string]any{"table": deepCopyAny(storageGroupTbl)}, nil
			case "MediaGlobal":
				return true, map[string]any{"table": deepCopyAny(mediaGlobalTbl)}, nil
			case "StorageChannelQuota":
				if hideOptional.Load() {
					return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
				}
				return true, map[string]any{"table": deepCopyAny(quotaTbl)}, nil
			}
		case "configManager.setConfig":
			switch anyString(params["name"]) {
			case "Record[1]":
				recordTbl[1] = deepCopyAny(params["table"])
				return true, nil, nil
			case "Record":
				recordTbl, _ = deepCopyAny(params["table"]).([]any)
				return true, nil, nil
			case "RecordMode[1]":
				modeTbl[1] = deepCopyAny(params["table"])
				return true, nil, nil
			case "RecordMode":
				modeTbl, _ = deepCopyAny(params["table"]).([]any)
				return true, nil, nil
			case "StorageGroup":
				storageGroupTbl, _ = deepCopyAny(params["table"]).([]any)
				return true, nil, nil
			case "MediaGlobal":
				mediaGlobalTbl, _ = deepCopyAny(params["table"]).(map[string]any)
				return true, nil, nil
			case "StorageChannelQuota":
				quotaTbl, _ = deepCopyAny(params["table"]).([]any)
				return true, nil, nil
			}
		case "recordManager.getStateAll":
			if hideOptional.Load() {
				return false, nil, map[string]any{"code": 285278249, "message": "Authority:check failure"}
			}
			return true, map[string]any{
				"states": []any{
					map[string]any{"Main": map[string]any{"State": true, "Flags": []any{"Manual"}}, "Extra1": map[string]any{"State": false}},
					map[string]any{"Main": map[string]any{"State": true, "Flags": []any{"Timing", "Event"}}, "Extra1": map[string]any{"State": true, "Flags": []any{"Timing"}}},
				},
			}, nil
		}
		return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
	})

	cl, err := Dial(srv.addr, "live", testFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()
	ctx := context.Background()

	// 1. Read complete schedule + quota + live work state for ch=1.
	got, err := cl.GetRecordScheduleDVRIP(ctx, 1)
	if err != nil {
		t.Fatalf("GetRecordScheduleDVRIP: %v", err)
	}
	if !got.Enable || got.Mode != RecordModeManual || got.PreRecord != 4 || got.MaxRecordTime != 300 || !got.OverWrite || got.PacketLength != 60 {
		t.Fatalf("unexpected schedule: %+v", got)
	}
	if !got.Quota.Supported || got.Quota.Days != 30 || got.Quota.Bitrate != 2048 {
		t.Fatalf("unexpected quota: %+v", got.Quota)
	}
	if !got.WorkState.Supported || !got.WorkState.Recording || len(got.WorkState.Flags) != 2 || got.WorkState.Flags[0] != "Timing" {
		t.Fatalf("unexpected workState: %+v", got.WorkState)
	}

	// 2. Partial update via SetRecordScheduleDVRIP (GET-modify-SET).
	modeAuto := RecordModeAuto
	overWriteOff := false
	packLen := 30
	preRec := 8
	redundancyOn := true
	qDays := 14
	newTS := [][]string{{"2 08:00:00-20:00:00", "0 00:00:00-24:00:00"}}

	after, err := cl.SetRecordScheduleDVRIP(ctx, 1, RecordScheduleDVRIPUpdate{
		Mode:         &modeAuto,
		OverWrite:    &overWriteOff,
		PacketLength: &packLen,
		PreRecord:    &preRec,
		Redundancy:   &redundancyOn,
		TimeSection:  newTS,
		QuotaDays:    &qDays,
	})
	if err != nil {
		t.Fatalf("SetRecordScheduleDVRIP: %v", err)
	}
	if after.Mode != RecordModeAuto || after.OverWrite || after.PacketLength != 30 || after.PreRecord != 8 || !after.Redundancy || after.Quota.Days != 14 {
		t.Fatalf("unexpected post-set schedule: %+v", after)
	}
	// Verify unrelated fields preserved:
	if after.Format != "dav" || after.ModeExtra1 != 2 || after.PacketSize != 1048576 || after.Quota.Bitrate != 2048 {
		t.Fatalf("GET-modify-SET lost unrelated fields: %+v", after)
	}
	if len(after.TimeSection) != 1 || after.TimeSection[0][0] != "2 08:00:00-20:00:00" {
		t.Fatalf("unexpected TimeSection: %#v", after.TimeSection)
	}

	// 3. Input validation errors.
	badPack := 61
	if _, err := cl.SetRecordScheduleDVRIP(ctx, 1, RecordScheduleDVRIPUpdate{PacketLength: &badPack}); err == nil {
		t.Fatal("expected PacketLength=61 validation error")
	}
	badPack0 := 0
	if _, err := cl.SetRecordScheduleDVRIP(ctx, 1, RecordScheduleDVRIPUpdate{PacketLength: &badPack0}); err == nil {
		t.Fatal("expected PacketLength=0 validation error")
	}
	badMode := 5
	if _, err := cl.SetRecordScheduleDVRIP(ctx, 1, RecordScheduleDVRIPUpdate{Mode: &badMode}); err == nil {
		t.Fatal("expected Mode=5 validation error")
	}
	if _, err := cl.GetRecordScheduleDVRIP(ctx, -1); err == nil {
		t.Fatal("expected negative channel error")
	}

	// 4. Graceful degradation when Quota + recordManager.getStateAll are unavailable/restricted.
	hideOptional.Store(true)
	degraded, err := cl.GetRecordScheduleDVRIP(ctx, 1)
	if err != nil {
		t.Fatalf("GetRecordScheduleDVRIP degraded should succeed: %v", err)
	}
	if degraded.Quota.Supported || degraded.WorkState.Supported {
		t.Fatalf("expected optional quota/workState unsupported, got quota=%+v ws=%+v", degraded.Quota, degraded.WorkState)
	}
}

func TestSetStorageWorkMode_PrimaryAndFallbackDestroy(t *testing.T) {
	var primaryFail atomic.Bool
	var lastPrimaryMode string
	var lastFallbackMode string
	var created, destroyed atomic.Int32
	var mu sync.Mutex

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		switch method {
		case "StorageDeviceManager.setWorkMode":
			if primaryFail.Load() {
				return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
			}
			mu.Lock()
			lastPrimaryMode = anyString(params["workMode"])
			mu.Unlock()
			return true, nil, nil
		case "devStorage.factory.instance":
			id := created.Add(1) + 100
			return id, nil, nil
		case "devStorage.setDeviceFunc":
			if object == 0 {
				return false, nil, "missing object"
			}
			mu.Lock()
			lastFallbackMode = anyString(params["type"])
			mu.Unlock()
			return true, nil, nil
		case "devStorage.destroy":
			if object > 0 {
				destroyed.Add(1)
			}
			return true, nil, nil
		}
		return false, nil, "unknown"
	})

	cl, err := Dial(srv.addr, "admin", testFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()
	ctx := context.Background()

	// Primary path via StorageDeviceManager.setWorkMode.
	if err := cl.SetStorageWorkMode(ctx, "/dev/sda", "ro"); err != nil {
		t.Fatalf("SetStorageWorkMode primary: %v", err)
	}
	mu.Lock()
	if lastPrimaryMode != StorageWorkModeReadOnly {
		t.Fatalf("primary mode = %q, want ReadOnly", lastPrimaryMode)
	}
	mu.Unlock()

	// Fallback path via devStorage.factory.instance -> setDeviceFunc -> destroy.
	primaryFail.Store(true)
	if err := cl.SetStorageWorkMode(ctx, "/dev/sda", "Redundant"); err != nil {
		t.Fatalf("SetStorageWorkMode fallback: %v", err)
	}
	mu.Lock()
	if lastFallbackMode != StorageWorkModeRedundant {
		t.Fatalf("fallback mode = %q, want Redundant", lastFallbackMode)
	}
	mu.Unlock()
	if created.Load() != 1 || destroyed.Load() != 1 {
		t.Fatalf("devStorage factory lifecycle leak: created=%d destroyed=%d", created.Load(), destroyed.Load())
	}

	// Validation errors.
	if err := cl.SetStorageWorkMode(ctx, "", "ReadWrite"); err == nil {
		t.Fatal("expected empty diskName error")
	}
	if err := cl.SetStorageWorkMode(ctx, "/dev/sda", "BogusMode"); err == nil {
		t.Fatal("expected invalid workMode error")
	}
}

func TestGetHDDHealth_NVRSMARTAndClassifications(t *testing.T) {
	var nextObj atomic.Int64
	var activeHandles sync.Map
	var created, destroyed atomic.Int32

	smartByDisk := map[string][]any{
		// 4.20 NVR healthy WD Purple (with packed 48-bit Temp raw: low byte 0x2B = 43C)
		"/dev/sda": {
			map[string]any{"ID": float64(1), "Name": "Raw_Read_Error_Rate", "Value": float64(200), "Worst": float64(200), "Threshold": float64(51), "Raw": float64(0)},
			map[string]any{"ID": float64(5), "Name": "Reallocated_Sector_Ct", "Value": float64(200), "Worst": float64(200), "Threshold": float64(140), "Raw": float64(0)},
			map[string]any{"ID": float64(9), "Name": "Power_On_Hours", "Value": float64(82), "Worst": float64(82), "Threshold": float64(0), "Raw": float64(13151)},
			map[string]any{"ID": float64(194), "Name": "Temperature_Celsius", "Value": float64(107), "Worst": float64(100), "Threshold": float64(0), "Raw": float64(0x00180037002B)},
			map[string]any{"ID": float64(197), "Name": "Current_Pending_Sector", "Value": float64(200), "Worst": float64(200), "Threshold": float64(0), "Raw": float64(0)},
			map[string]any{"ID": float64(198), "Name": "Offline_Uncorrectable", "Value": float64(200), "Worst": float64(200), "Threshold": float64(0), "Raw": float64(0)},
			map[string]any{"ID": float64(199), "Name": "UDMA_CRC_Error_Count", "Value": float64(200), "Worst": float64(200), "Threshold": float64(0), "Raw": float64(0)},
		},
		// 5.82 KBV108 live overheating alert: 62C >= 60C -> critical
		"/dev/sdb": {
			map[string]any{"ID": float64(1), "Raw": float64(6)},
			map[string]any{"ID": float64(5), "Raw": float64(0)},
			map[string]any{"ID": float64(9), "Raw": float64(11856)},
			map[string]any{"ID": float64(194), "Raw": float64(62)},
		},
		// Degrading drive: Reallocated=3, Pending=1, CRC=2 -> warning
		"/dev/sdc": {
			map[string]any{"ID": float64(5), "Raw": float64(3)},
			map[string]any{"ID": float64(9), "Raw": float64(25927)},
			map[string]any{"ID": float64(194), "Raw": float64(42)},
			map[string]any{"ID": float64(197), "Raw": float64(1)},
			map[string]any{"ID": float64(199), "Raw": float64(2)},
		},
		// Failing drive: Uncorrectable=2 -> critical
		"/dev/sdd": {
			map[string]any{"ID": float64(5), "Raw": float64(0)},
			map[string]any{"ID": float64(194), "Raw": float64(44)},
			map[string]any{"ID": float64(198), "Raw": float64(2)},
		},
	}

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		switch method {
		case "StorageDeviceManager.getDeviceInfos":
			return true, map[string]any{
				"infos": []any{
					map[string]any{"Name": "/dev/sda", "Module": "WDCWD63PURU64C4FY0", "Firmware": "8000A80", "Capacity": float64(6001175126016), "Parent": "ReadWrite", "BUS": "SATA"},
					map[string]any{"Name": "/dev/sdb", "Module": "ST2000VX0031HH164", "Firmware": "CV11", "Capacity": float64(2000398934016), "Parent": "ReadWrite", "BUS": "SATA"},
					map[string]any{"Name": "/dev/sdc", "Module": "ST2000VX0031HH164", "Firmware": "CV11", "Capacity": float64(2000398934016), "Parent": "ReadWrite", "BUS": "SATA"},
					map[string]any{"Name": "/dev/sdd", "Module": "TOSHIBA-MD04", "Firmware": "FP2A", "Capacity": float64(4000787030016), "Parent": "Redundant", "BUS": "SATA"},
				},
			}, nil
		case "storage.getDeviceAllInfo":
			return true, map[string]any{
				"info": []any{
					map[string]any{"Name": "/dev/sda", "State": "Success", "Detail": []any{map[string]any{"Type": "ReadWrite", "TotalBytes": float64(6001175126016), "UsedBytes": float64(5100000000000)}}},
				},
			}, nil
		case "devStorage.factory.instance":
			id := nextObj.Add(1) + 500
			activeHandles.Store(id, anyString(params["name"]))
			created.Add(1)
			return id, nil, nil
		case "devStorage.getSmartValue":
			dev := anyString(params["name"])
			if attrs, ok := smartByDisk[dev]; ok {
				return true, map[string]any{"list": attrs}, nil
			}
			return false, nil, "no smart"
		case "devStorage.destroy":
			if _, ok := activeHandles.LoadAndDelete(object); ok {
				destroyed.Add(1)
			}
			return true, nil, nil
		}
		return false, nil, "unknown"
	})

	cl, err := Dial(srv.addr, "live", testFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	disks, err := cl.GetHDDHealth(context.Background())
	if err != nil {
		t.Fatalf("GetHDDHealth: %v", err)
	}
	if len(disks) != 4 {
		t.Fatalf("expected 4 disks, got %d", len(disks))
	}

	// Verify /dev/sda (4.20 WD Purple)
	if disks[0].Model != "WDCWD63PURU64C4FY0" || disks[0].Firmware != "8000A80" || disks[0].CapacityBytes != 6001175126016 ||
		disks[0].TemperatureC != 43 || disks[0].PowerOnHours != 13151 || disks[0].HealthStatus != HDDHealthHealthy {
		t.Fatalf("unexpected /dev/sda health: %+v", disks[0])
	}
	// Verify /dev/sdb (5.82 KBV108 62C overheating critical + ReadErrorRate=6)
	if disks[1].TemperatureC != 62 || disks[1].PowerOnHours != 11856 || disks[1].ReadErrorRate != 6 || disks[1].HealthStatus != HDDHealthCritical {
		t.Fatalf("unexpected /dev/sdb health: %+v", disks[1])
	}
	// Verify /dev/sdc (Reallocated=3 + Pending=1 + CRC=2 -> warning)
	if disks[2].ReallocatedSectors != 3 || disks[2].PendingSectors != 1 || disks[2].CRCErrors != 2 || disks[2].HealthStatus != HDDHealthWarning {
		t.Fatalf("unexpected /dev/sdc health: %+v", disks[2])
	}
	// Verify /dev/sdd (Uncorrectable=2 -> critical)
	if disks[3].UncorrectableSectors != 2 || disks[3].HealthStatus != HDDHealthCritical {
		t.Fatalf("unexpected /dev/sdd health: %+v", disks[3])
	}

	// Strict handle-leak check: every factory.instance MUST be destroyed!
	if created.Load() != 4 || destroyed.Load() != 4 {
		t.Fatalf("devStorage factory leak: created=%d destroyed=%d", created.Load(), destroyed.Load())
	}
}

func TestGetHDDHealth_LiveWireDeviceAndValuesSchema(t *testing.T) {
	var nextObj atomic.Int64
	var activeHandles sync.Map
	var created, destroyed atomic.Int32

	// Verbatim live wire shapes captured from 4.20 DHI-NVR4232-4KS3 & 5.82 KBVision XVRs:
	// - StorageDeviceManager.getDeviceInfos uses params.device (array)
	// - devStorage.getSmartValue uses params.values (array with string Raw values)
	// - devStorage.getDeviceInfo uses params.device (object)
	smartValues := map[string][]any{
		"/dev/sda": {
			map[string]any{"Current": float64(200), "ID": float64(1), "Name": "Read Error Rate", "Predict": float64(0), "Raw": "0", "Threshold": float64(51), "Worst": float64(200)},
			map[string]any{"Current": float64(82), "ID": float64(9), "Name": "Power On Hours Count", "Predict": float64(0), "Raw": "13153", "Threshold": float64(0), "Worst": float64(82)},
			map[string]any{"Current": float64(107), "ID": float64(194), "Name": "Temperature", "Predict": float64(0), "Raw": "43", "Threshold": float64(0), "Worst": float64(96)},
		},
		"/dev/sdb": {
			map[string]any{"Current": float64(200), "ID": float64(1), "Name": "Read Error Rate", "Predict": float64(0), "Raw": "6", "Threshold": float64(51), "Worst": float64(200)},
			map[string]any{"Current": float64(84), "ID": float64(9), "Name": "Power On Hours Count", "Predict": float64(0), "Raw": "11857", "Threshold": float64(0), "Worst": float64(84)},
			map[string]any{"Current": float64(85), "ID": float64(194), "Name": "Temperature", "Predict": float64(0), "Raw": "62", "Threshold": float64(0), "Worst": float64(77)},
		},
		"/dev/sdc": {
			map[string]any{"Current": float64(71), "ID": float64(9), "Name": "Power On Hours Count", "Predict": float64(0), "Raw": "25928", "Threshold": float64(0), "Worst": float64(71)},
			map[string]any{"Current": float64(55), "ID": float64(194), "Name": "Temperature", "Predict": float64(0), "Raw": "55", "Threshold": float64(0), "Worst": float64(63)},
			map[string]any{"Current": float64(200), "ID": float64(199), "Name": "Ultra ATA CRC Error Rate", "Predict": float64(0), "Raw": "1", "Threshold": float64(0), "Worst": float64(200)},
		},
	}

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		switch method {
		case "StorageDeviceManager.getDeviceInfos":
			return true, map[string]any{
				"device": []any{
					map[string]any{"BUS": "SATA", "Capacity": float64(6001175126016), "Firmware": "8000A80", "Module": "WDCWD63PURU64C4FY0", "Name": "/dev/sda", "Parent": "ReadWrite", "SerialNo": "WD-420"},
					map[string]any{"BUS": "SATA", "Capacity": float64(1000159051776), "Firmware": "1501H15", "Module": "WDCWD10EALX009BA0", "Name": "/dev/sdb", "Parent": "ReadWrite", "SerialNo": "WDWCATR9577427"},
					map[string]any{"BUS": "SATA", "Capacity": float64(2000398934016), "Firmware": "CC32", "Module": "ST2000VX008", "Name": "/dev/sdc", "Parent": "ReadWrite", "SerialNo": "ZFL12345"},
				},
			}, nil
		case "storage.getDeviceAllInfo":
			return true, map[string]any{
				"info": []any{
					map[string]any{"Name": "/dev/sda", "State": "Success"},
					map[string]any{"Name": "/dev/sdb", "State": "Success"},
					map[string]any{"Name": "/dev/sdc", "State": "Success"},
					map[string]any{"Name": "/dev/mmc0", "State": "Success"},
				},
			}, nil
		case "devStorage.factory.instance":
			id := nextObj.Add(1) + 900
			activeHandles.Store(id, anyString(params["name"]))
			created.Add(1)
			return id, nil, nil
		case "devStorage.getSmartValue":
			dev := anyString(params["name"])
			if vals, ok := smartValues[dev]; ok {
				return true, map[string]any{"values": vals}, nil
			}
			return false, nil, "no smart"
		case "devStorage.getDeviceInfo":
			return true, map[string]any{
				"device": map[string]any{
					"BUS":        "MMC",
					"FileSystem": "FAT32",
					"Module":     "SD64G",
					"SerialNo":   "SD-SN-99",
					"Total":      float64(62898307072),
					"Remain":     float64(12000000000),
				},
			}, nil
		case "devStorage.destroy":
			if _, ok := activeHandles.LoadAndDelete(object); ok {
				destroyed.Add(1)
			}
			return true, nil, nil
		}
		return false, nil, "unknown"
	})

	cl, err := Dial(srv.addr, "live", testFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	disks, err := cl.GetHDDHealth(context.Background())
	if err != nil {
		t.Fatalf("GetHDDHealth: %v", err)
	}
	if len(disks) != 4 {
		t.Fatalf("expected 4 disks, got %d", len(disks))
	}
	if disks[0].Model != "WDCWD63PURU64C4FY0" || disks[0].TemperatureC != 43 || disks[0].PowerOnHours != 13153 || disks[0].HealthStatus != HDDHealthHealthy {
		t.Fatalf("unexpected /dev/sda: %+v", disks[0])
	}
	if disks[1].Model != "WDCWD10EALX009BA0" || disks[1].SerialNo != "WDWCATR9577427" || disks[1].TemperatureC != 62 || disks[1].PowerOnHours != 11857 || disks[1].ReadErrorRate != 6 || disks[1].HealthStatus != HDDHealthCritical {
		t.Fatalf("unexpected /dev/sdb (62C critical): %+v", disks[1])
	}
	if disks[2].TemperatureC != 55 || disks[2].PowerOnHours != 25928 || disks[2].CRCErrors != 1 || disks[2].HealthStatus != HDDHealthWarning {
		t.Fatalf("unexpected /dev/sdc (55C warning): %+v", disks[2])
	}
	if disks[3].Name != "/dev/mmc0" || disks[3].Model != "SD64G" || disks[3].SerialNo != "SD-SN-99" || disks[3].FileSystem != "FAT32" {
		t.Fatalf("unexpected /dev/mmc0 device info: %+v", disks[3])
	}
	if created.Load() != 4 || destroyed.Load() != 4 {
		t.Fatalf("devStorage factory leak: created=%d destroyed=%d", created.Load(), destroyed.Load())
	}
}

func TestGetHDDHealth_SDOnlyIPCFallbackWithCIDInfo(t *testing.T) {
	var emptySlot atomic.Bool
	var created, destroyed atomic.Int32

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		switch method {
		case "StorageDeviceManager.getDeviceInfos":
			// SD-only consumer Imou/Dahua IPCs do not expose StorageDeviceManager.
			return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
		case "storage.getDeviceAllInfo":
			if emptySlot.Load() {
				// Imou empty microSD quirk: result=false, info=[], error=null.
				return false, map[string]any{"info": []any{}}, nil
			}
			return true, map[string]any{
				"info": []any{
					map[string]any{
						"Name":  "/dev/mmc0",
						"State": "Success",
						"CIDInfo": map[string]any{
							"ProductName": "EZSD3",
							"ProductDate": "2023-12",
						},
						"Detail": []any{
							map[string]any{"Path": "/mnt/sd", "Type": "ReadWrite", "TotalBytes": float64(63864569856), "UsedBytes": float64(32864569856), "IsError": false, "IsNeedFormat": false},
						},
					},
				},
			}, nil
		case "devStorage.factory.instance":
			id := created.Add(1) + 700
			return id, nil, nil
		case "devStorage.getDeviceInfo":
			return true, map[string]any{
				"info": map[string]any{
					"FileSystem": "FAT32",
					"Total":      float64(63864569856),
					"Remain":     float64(31000000000),
					"BUS":        "MMC",
				},
			}, nil
		case "devStorage.destroy":
			if object > 0 {
				destroyed.Add(1)
			}
			return true, nil, nil
		}
		return false, nil, "unknown"
	})

	cl, err := Dial(srv.addr, "admin", testFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	disks, err := cl.GetHDDHealth(context.Background())
	if err != nil {
		t.Fatalf("GetHDDHealth SD IPC: %v", err)
	}
	if len(disks) != 1 {
		t.Fatalf("expected 1 SD device, got %d", len(disks))
	}
	sd := disks[0]
	if sd.Name != "/dev/mmc0" || sd.Model != "EZSD3" || sd.FileSystem != "FAT32" || sd.Bus != "MMC" || sd.HealthStatus != HDDHealthHealthy {
		t.Fatalf("unexpected SD health info: %+v", sd)
	}
	if sd.CIDInfo == nil || sd.CIDInfo.ProductName != "EZSD3" || sd.CIDInfo.ProductDate != "2023-12" {
		t.Fatalf("unexpected CIDInfo: %+v", sd.CIDInfo)
	}
	if created.Load() != 1 || destroyed.Load() != 1 {
		t.Fatalf("SD devStorage factory leak: created=%d destroyed=%d", created.Load(), destroyed.Load())
	}

	// Empty Imou SD slot -> empty slice, nil error.
	emptySlot.Store(true)
	empty, err := cl.GetHDDHealth(context.Background())
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty slice on empty SD slot, got (%+v, %v)", empty, err)
	}
}

func TestGetDeviceCapabilitiesDVRIP_FullAndPartial(t *testing.T) {
	var partialMode atomic.Bool

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		if partialMode.Load() {
			switch method {
			case "encode.getCaps", "devAudioEncode.getTypes", "recordManager.getCaps":
				// allow these 3
			default:
				return false, nil, map[string]any{"code": 285278249, "message": "Authority:check failure"}
			}
		}
		switch method {
		case "encode.getCaps":
			return true, map[string]any{
				"caps": map[string]any{
					"MainFormat": []any{
						map[string]any{
							"Video": map[string]any{
								"ResolutionTypes":  []any{"4M", "1080P", "720P", "2560*1440"},
								"CompressionTypes": []any{"H.264", "H.264H", "H.265"},
							},
						},
					},
				},
			}, nil
		case "encode.getSmartCaps":
			return true, map[string]any{"caps": []any{float64(1), float64(0)}}, nil
		case "devVideoInput.getCapsEx":
			return true, map[string]any{
				"caps": map[string]any{
					"VideoImageControl": map[string]any{"Flip": true, "Mirror": true, "Rotate90": false},
					"VideoInBacklight":  map[string]any{"SupportMode": []any{"WideDynamicRange", "GlareInhibition"}},
					"LightingControl":   map[string]any{"LightTypeComplex": []any{"InfraredLight", "WhiteLight", "AIMixLight"}},
				},
			}, nil
		case "devAudioEncode.getTypes":
			return true, map[string]any{"types": []any{"PCM", "G.711A", "G.711Mu", "G.726", "AAC"}}, nil
		case "devAudioInput.getCaps":
			return true, map[string]any{"caps": map[string]any{"LineIn": float64(0), "Mic": float64(1)}}, nil
		case "storage.getCaps":
			return true, map[string]any{"caps": map[string]any{"SupportQuota": true, "MaxDiskNum": float64(2)}}, nil
		case "recordManager.getCaps":
			return true, map[string]any{"caps": map[string]any{"PackLengthRange": []any{float64(1), float64(60)}}}, nil
		}
		return false, nil, "unknown"
	})

	cl, err := Dial(srv.addr, "live", testFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	// 1. Full capabilities aggregation.
	caps, err := cl.GetDeviceCapabilitiesDVRIP(context.Background(), 0)
	if err != nil {
		t.Fatalf("GetDeviceCapabilitiesDVRIP full: %v", err)
	}
	if len(caps.AvailableRPCs) != 7 {
		t.Fatalf("expected 7 available RPCs, got %v", caps.AvailableRPCs)
	}
	if !caps.SmartEncodeSupported || !caps.HasFlip || !caps.HasMirror || caps.HasRotate90 || !caps.HasWDR || !caps.HasHLC || !caps.HasSmartIR {
		t.Fatalf("unexpected capability flags: %+v", caps)
	}
	if caps.AudioMicCount != 1 || caps.AudioLineInCount != 0 || !caps.QuotaSupported || caps.PacketLengthMin != 1 || caps.PacketLengthMax != 60 {
		t.Fatalf("unexpected audio/storage/record caps: %+v", caps)
	}
	if len(caps.Resolutions) != 3 || caps.Resolutions[0] != "2560x1440" {
		t.Fatalf("unexpected deduplicated resolutions: %v", caps.Resolutions)
	}
	if len(caps.VideoCodecs) != 3 || len(caps.AudioCodecs) != 5 || len(caps.LightTypes) != 3 {
		t.Fatalf("unexpected codecs/lights: video=%v audio=%v lights=%v", caps.VideoCodecs, caps.AudioCodecs, caps.LightTypes)
	}

	// 2. Partial/authority-restricted capabilities gracefully skip unavailable RPCs.
	partialMode.Store(true)
	partial, err := cl.GetDeviceCapabilitiesDVRIP(context.Background(), 0)
	if err != nil {
		t.Fatalf("GetDeviceCapabilitiesDVRIP partial should succeed: %v", err)
	}
	if len(partial.AvailableRPCs) != 3 || len(partial.AudioCodecs) != 5 || partial.PacketLengthMax != 60 {
		t.Fatalf("unexpected partial capabilities: %+v", partial)
	}
}

func TestSnapshotAnyChannelDVRIPAndDynamicPorts(t *testing.T) {
	fakeJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xff, 0xd9}
	var gotSnapCh atomic.Int32
	gotSnapCh.Store(-1)

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		if method == "configManager.getConfig" {
			switch anyString(params["name"]) {
			case "RTSP":
				return true, map[string]any{"table": map[string]any{"Port": float64(12345)}}, nil
			case "Web":
				return true, map[string]any{"table": map[string]any{"Port": float64(81)}}, nil
			}
		}
		return false, nil, "unknown"
	})
	srv.snapHandler = func(channel int) ([]byte, bool) {
		gotSnapCh.Store(int32(channel))
		return fakeJPEG, true
	}

	host, portStr, _ := net.SplitHostPort(srv.addr)
	dvripPort, _ := strconv.Atoi(portStr)

	// 1. DVRIP 0x11 snapshot works on non-zero channel (ch=3), not gated to channel==0!
	img, err := GetSnapshot(context.Background(), host, dvripPort, "live", testFixtureCred, 3, 3*time.Second)
	if err != nil {
		t.Fatalf("GetSnapshot(ch=3) over DVRIP: %v", err)
	}
	if !bytes.Equal(img, fakeJPEG) || gotSnapCh.Load() != 3 {
		t.Fatalf("unexpected snapshot ch=%d len=%d", gotSnapCh.Load(), len(img))
	}

	// 2. Auth failure on non-zero channel (ch=5) returns immediately with strictly 1 login attempt.
	errAddr, attempts := startCountingLoginErrServer(t, 0x01, 0x00, nil)
	errHost, errPortStr, _ := net.SplitHostPort(errAddr)
	errPort, _ := strconv.Atoi(errPortStr)
	if _, err := GetSnapshot(context.Background(), errHost, errPort, "live", testFixtureCred, 5, 2*time.Second); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("GetSnapshot(ch=5, bad cred) err=%v, want ErrAuthFailed", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("expected strictly 1 login attempt for ch=5 auth failure, got %d", attempts.Load())
	}

	// 3. resolveSnapshotRTSPPort discovers RTSP.Port=12345 via GetRTSPPort() instead of hardcoding :554!
	bare, rtspPort, err := resolveSnapshotRTSPPort(context.Background(), host, dvripPort, "live", testFixtureCred, DialOptions{Timeout: 2 * time.Second})
	if err != nil || bare != host || rtspPort != 12345 {
		t.Fatalf("resolveSnapshotRTSPPort = (%q, %d, %v), want (%q, 12345, nil)", bare, rtspPort, err, host)
	}
	u := snapshotRTSPURL(bare, rtspPort, "live", testFixtureCred, 3)
	if !strings.Contains(u, ":12345/cam/realmonitor?") || !strings.Contains(u, "channel=4") {
		t.Fatalf("snapshotRTSPURL = %q, want port 12345 and channel=4", u)
	}

	// 4. Snapshot fallback discovers non-80 Web.Port when DVRIP 0x11 fails!
	var cgiCh string
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi-bin/snapshot.cgi" {
			cgiCh = r.URL.Query().Get("channel")
			_, _ = w.Write(fakeJPEG)
			return
		}
		http.NotFound(w, r)
	}))
	defer httpSrv.Close()
	_, webPortStr, _ := net.SplitHostPort(httpSrv.Listener.Addr().String())
	webPort, _ := strconv.Atoi(webPortStr)

	fbSrv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		if method == "configManager.getConfig" {
			switch anyString(params["name"]) {
			case "Web":
				return true, map[string]any{"table": map[string]any{"Port": float64(webPort)}}, nil
			case "RTSP":
				return true, map[string]any{"table": map[string]any{"Port": float64(12345)}}, nil
			}
		}
		return false, nil, "unknown"
	})
	// snapHandler nil -> 0x11 closes conn cleanly -> triggers fallback which discovers Web.Port=webPort!
	fbHost, fbPortStr, _ := net.SplitHostPort(fbSrv.addr)
	fbPort, _ := strconv.Atoi(fbPortStr)

	img2, err := GetSnapshot(context.Background(), fbHost, fbPort, "live", testFixtureCred, 2, 3*time.Second)
	if err != nil {
		t.Fatalf("GetSnapshot fallback via discovered Web.Port=%d: %v", webPort, err)
	}
	if !bytes.Equal(img2, fakeJPEG) || cgiCh != "3" {
		t.Fatalf("unexpected fallback snapshot: len=%d cgiCh=%q", len(img2), cgiCh)
	}
}

func deepCopyAny(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}
