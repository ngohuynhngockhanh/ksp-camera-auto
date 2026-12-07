package xiongmai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testMediaUser        = "admin"
	testMediaFixtureCred      = "xmMockFixture2026"
	testMediaSessionHex  = "0x00000042"
	testMediaSessionSalt = "Km9xPq2R"
)

// xmMediaMockDevice holds mutable JSON tables for testing media_events.go over
// both real SofiaTCPTransport and real CGITransport without implementing Transport.
type xmMediaMockDevice struct {
	mu          sync.Mutex
	infos       map[string]any
	abilities   map[string]any
	configs     map[string]any
	retOverride map[string]int // table/ability name -> non-100 Ret (e.g. 607 or 107)
	setLog      []string
}

func newXMMediaMockDevice() *xmMediaMockDevice {
	return &xmMediaMockDevice{
		infos:       map[string]any{},
		abilities:   map[string]any{},
		configs:     map[string]any{},
		retOverride: map[string]int{},
	}
}

func xmTestDeepClone(v any) any {
	raw, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func (d *xmMediaMockDevice) setConfigRaw(name string, val any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.configs[name] = xmTestDeepClone(val)
}

func (d *xmMediaMockDevice) getConfigRaw(name string) any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return xmTestDeepClone(d.configs[name])
}

func (d *xmMediaMockDevice) setInfoRaw(name string, val any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.infos[name] = xmTestDeepClone(val)
}

func (d *xmMediaMockDevice) setAbilityRaw(name string, val any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.abilities[name] = xmTestDeepClone(val)
}

func (d *xmMediaMockDevice) setRet(name string, ret int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.retOverride[name] = ret
}

func (d *xmMediaMockDevice) handleGetInfo(name string) map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ret, ok := d.retOverride[name]; ok {
		return map[string]any{"Name": name, "Ret": ret}
	}
	val, ok := d.infos[name]
	if !ok {
		return map[string]any{"Name": name, "Ret": xmRetConfigNotFound}
	}
	return map[string]any{"Name": name, "Ret": RetOK, name: xmTestDeepClone(val)}
}

func (d *xmMediaMockDevice) handleGetAbility(name string) map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ret, ok := d.retOverride[name]; ok {
		return map[string]any{"Name": name, "Ret": ret}
	}
	val, ok := d.abilities[name]
	if !ok {
		return map[string]any{"Name": name, "Ret": RetUnknownErr}
	}
	return map[string]any{"Name": name, "Ret": RetOK, name: xmTestDeepClone(val)}
}

func (d *xmMediaMockDevice) handleGetConfig(name string) map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ret, ok := d.retOverride[name]; ok {
		return map[string]any{"Name": name, "Ret": ret}
	}
	val, ok := d.configs[name]
	if !ok {
		return map[string]any{"Name": name, "Ret": xmRetConfigNotFound}
	}
	return map[string]any{"Name": name, "Ret": RetOK, name: xmTestDeepClone(val)}
}

func (d *xmMediaMockDevice) handleSetConfig(name string, payload any) map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ret, ok := d.retOverride[name]; ok {
		return map[string]any{"Name": name, "Ret": ret}
	}
	if _, exists := d.configs[name]; !exists {
		return map[string]any{"Name": name, "Ret": xmRetConfigNotFound}
	}
	d.configs[name] = xmTestDeepClone(payload)
	d.setLog = append(d.setLog, name)
	return map[string]any{"Name": name, "Ret": RetOK}
}

func startMockSofiaMediaClient(t *testing.T, dev *xmMediaMockDevice) *Client {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("sofia listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					hdr, err := readSofiaHeader(c)
					if err != nil {
						return
					}
					body := make([]byte, hdr.DataLength)
					if hdr.DataLength > 0 {
						if _, err := io.ReadFull(c, body); err != nil {
							return
						}
					}
					var req map[string]any
					_ = json.Unmarshal(bytes.TrimRight(body, "\x00\r\n "), &req)
					name, _ := req["Name"].(string)

					var resp map[string]any
					switch hdr.MessageID {
					case MsgLoginReq:
						if req["UserName"] == testMediaUser && req["PassWord"] == MD5_8(testMediaFixtureCred) {
							resp = map[string]any{
								"Ret":        RetOK,
								"SessionID":  testMediaSessionHex,
								"ChannelNum": 1,
								"DeviceType": "IPC",
							}
						} else {
							resp = map[string]any{"Ret": RetBadPassword}
						}
					case MsgSysInfoReq:
						resp = dev.handleGetInfo(name)
					case MsgAbilityGet:
						resp = dev.handleGetAbility(name)
					case MsgConfigGet, MsgChannelTitleGet:
						resp = dev.handleGetConfig(name)
					case MsgConfigSet, MsgChannelTitleSet:
						resp = dev.handleSetConfig(name, req[name])
					default:
						resp = map[string]any{"Ret": RetOK}
					}
					raw, _ := json.Marshal(resp)
					_, _ = c.Write(encodeSofiaPacket(0x42, hdr.SequenceNumber, hdr.MessageID+1, append(raw, '\n', 0x00)))
				}
			}(conn)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	cl := NewWithTransport(addr.IP.String(), addr.Port, testMediaUser, testMediaFixtureCred, 5*time.Second,
		NewSofiaTCPTransport(addr.IP.String(), addr.Port, testMediaUser, testMediaFixtureCred, 5*time.Second))
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

func startMockCGIMediaClient(t *testing.T, dev *xmMediaMockDevice) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(bytes.TrimRight(body, "\x00\r\n "), &req)
		name, _ := req["Name"].(string)

		var resp map[string]any
		switch {
		case strings.Contains(r.URL.Path, "resetpwd.cgi"):
			resp = map[string]any{"Ret": RetNoSupport}
		case strings.Contains(r.URL.Path, "login.cgi"):
			switch name {
			case "GetSalt":
				resp = map[string]any{
					"Ret":                 RetOK,
					"Salt":                testMediaSessionSalt,
					"LoginEncryptionType": "MD5_8",
					"DataEncryptionType":  "NONE",
				}
			case "Login":
				resp = map[string]any{
					"Ret":        RetOK,
					"SessionID":  testMediaSessionHex,
					"ChannelNum": 32,
					"DeviceType": "HVR",
				}
			default:
				resp = map[string]any{"Ret": RetOK}
			}
		case strings.Contains(r.URL.Path, "getinfo.cgi"):
			resp = dev.handleGetInfo(name)
		case strings.Contains(r.URL.Path, "getability.cgi"):
			resp = dev.handleGetAbility(name)
		case strings.Contains(r.URL.Path, "getconfig.cgi"):
			resp = dev.handleGetConfig(name)
		case strings.Contains(r.URL.Path, "setconfig.cgi"):
			resp = dev.handleSetConfig(name, req[name])
		default:
			resp = map[string]any{"Ret": RetOK}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)

	addr := srv.Listener.Addr().(*net.TCPAddr)
	cl := NewWithTransport(addr.IP.String(), addr.Port, testMediaUser, testMediaFixtureCred, 5*time.Second,
		NewCGITransport(addr.IP.String(), addr.Port, testMediaUser, testMediaFixtureCred, 5*time.Second))
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

func xmBoolPtr(v bool) *bool       { return &v }
func xmIntPtr(v int) *int          { return &v }
func xmStringPtr(v string) *string { return &v }

// ============================================================================
// Pure Math Tests: Motion Resampling & Privacy Mask 0..8192 <-> 704x576
// ============================================================================

func TestMediaMotionGridResamplingMath(t *testing.T) {
	// 1. 16x12 -> 22x18 -> 16x12 must round-trip losslessly for arbitrary patterns.
	patterns := map[string][][]bool{
		"empty": makeBoolGrid(12, 16, func(r, c int) bool { return false }),
		"full":  makeBoolGrid(12, 16, func(r, c int) bool { return true }),
		"topLeftQuadrant": makeBoolGrid(12, 16, func(r, c int) bool {
			return r < 6 && c < 8
		}),
		"bottomRightQuadrant": makeBoolGrid(12, 16, func(r, c int) bool {
			return r >= 6 && c >= 8
		}),
		"singleCell": makeBoolGrid(12, 16, func(r, c int) bool {
			return r == 3 && c == 7
		}),
		"checkerboard": makeBoolGrid(12, 16, func(r, c int) bool {
			return (r+c)%2 == 0
		}),
	}

	for name, orig := range patterns {
		t.Run("16x12_roundtrip_"+name, func(t *testing.T) {
			up := ResampleMotionGrid(orig, 16, 12, CanonicalMotionCols, CanonicalMotionRows)
			if len(up) != 18 || len(up[0]) != 22 {
				t.Fatalf("upsampled dims = %dx%d, want 22x18", len(up[0]), len(up))
			}
			if name == "empty" && CountMotionGridCells(up) != 0 {
				t.Fatalf("empty upsampled count = %d, want 0", CountMotionGridCells(up))
			}
			if name == "full" && CountMotionGridCells(up) != 22*18 {
				t.Fatalf("full upsampled count = %d, want %d", CountMotionGridCells(up), 22*18)
			}
			if name == "topLeftQuadrant" && CountMotionGridCells(up) != 11*9 {
				t.Fatalf("quadrant upsampled count = %d, want %d", CountMotionGridCells(up), 11*9)
			}

			down := ResampleMotionGrid(up, CanonicalMotionCols, CanonicalMotionRows, 16, 12)
			if !equalBoolGrid(orig, down) {
				t.Fatalf("pattern %s failed lossless 16x12->22x18->16x12 round-trip", name)
			}
		})
	}

	// 2. 22x18 -> 22x18 identity is exact.
	ipcGrid := makeBoolGrid(18, 22, func(r, c int) bool { return r == 0 || c == 21 || (r == 9 && c == 10) })
	same := ResampleMotionGrid(ipcGrid, 22, 18, 22, 18)
	if !equalBoolGrid(ipcGrid, same) {
		t.Fatalf("22x18 identity resample mismatch")
	}

	// 3. Isolated single cell in 22x18 must not vanish when downsampled to 16x12.
	tiny := makeBoolGrid(18, 22, func(r, c int) bool { return r == 1 && c == 1 })
	downTiny := ResampleMotionGrid(tiny, 22, 18, 16, 12)
	if CountMotionGridCells(downTiny) == 0 {
		t.Fatalf("single 22x18 cell vanished when downsampled to 16x12")
	}

	// 4. Decode/Encode Region bitmask check (16 cols and 22 cols, 32-slot pad).
	encoded16 := EncodeMotionRegion(patterns["topLeftQuadrant"], 16, 12, 32)
	if len(encoded16) != 32 || encoded16[0] != 0x000000FF || encoded16[5] != 0x000000FF || encoded16[6] != 0 {
		t.Fatalf("unexpected encoded16: len=%d r0=0x%X r5=0x%X r6=0x%X", len(encoded16), encoded16[0], encoded16[5], encoded16[6])
	}
	decoded16 := DecodeMotionRegion(encoded16, 16, 12)
	if !equalBoolGrid(patterns["topLeftQuadrant"], decoded16) {
		t.Fatalf("DecodeMotionRegion(16x12) mismatch")
	}
}

func TestMediaPrivacyMask8192PALRoundTrip(t *testing.T) {
	zones := []PrivacyMaskZone{
		{X: 0, Y: 0, W: 704, H: 576},
		{X: 100, Y: 100, W: 200, H: 150},
		{X: 0, Y: 0, W: 1, H: 1},
		{X: 703, Y: 575, W: 1, H: 1},
		{X: 40, Y: 55, W: 311, H: 229},
	}
	for _, z := range zones {
		raw := PrivacyMaskToXM8192(z)
		if raw[0] < 0 || raw[1] < 0 || raw[2] > XMWidgetCanvasMax || raw[3] > XMWidgetCanvasMax || raw[2] <= raw[0] || raw[3] <= raw[1] {
			t.Fatalf("invalid 8192 rect for %+v: %+v", z, raw)
		}
		back := PrivacyMaskFromXM8192(raw)
		if back.X != z.X || back.Y != z.Y || back.W != z.W || back.H != z.H {
			t.Fatalf("PAL round-trip %+v -> %v -> %+v mismatch", z, raw, back)
		}
		if back.RawPos != raw {
			t.Fatalf("RawPos = %v, want %v", back.RawPos, raw)
		}
	}
}

// ============================================================================
// 1. Picture / ISP Tests (NVR 607 Fallback, IPC Full ISP, Authority 107)
// ============================================================================

func TestMediaPictureNVRAndIPCAndAuth107(t *testing.T) {
	ctx := context.Background()

	// --- Case A: Pure NVR (CGI) with VideoColor.[0] OK and Camera.* Ret=607 ---
	nvrDev := newXMMediaMockDevice()
	nvrDev.setConfigRaw("AVEnc.VideoColor.[0]", []any{
		map[string]any{
			"Enable":      true,
			"TimeSection": "0 00:00:00-24:00:00",
			"VideoColorParam": map[string]any{
				"Acutance":     50,
				"Brightness":   48,
				"Contrast":     52,
				"Gain":         40,
				"Hue":          50,
				"Saturation":   55,
				"Whitebalance": 50,
			},
		},
		map[string]any{
			"Enable":      false,
			"TimeSection": "0 18:00:00-23:59:59",
			"VideoColorParam": map[string]any{
				"Acutance":     35,
				"Brightness":   42,
				"Contrast":     44,
				"Gain":         60,
				"Hue":          50,
				"Saturation":   46,
				"Whitebalance": 50,
			},
		},
	})
	nvrDev.setRet("Camera.Param.[0]", xmRetConfigNotFound)
	nvrDev.setRet("Camera.Param", xmRetConfigNotFound)
	nvrDev.setRet("Camera.ParamEx.[0]", xmRetConfigNotFound)
	nvrDev.setRet("Camera.ParamEx", xmRetConfigNotFound)
	nvrDev.setRet("Camera.WhiteLight.[0]", xmRetConfigNotFound)
	nvrDev.setRet("Camera.WhiteLight", xmRetConfigNotFound)
	nvrDev.setRet("Camera.ClearFog.[0]", xmRetConfigNotFound)
	nvrDev.setRet("Camera.ClearFog", xmRetConfigNotFound)

	nvrCl := startMockCGIMediaClient(t, nvrDev)

	col, opts, err := nvrCl.GetPicture(ctx, 0)
	if err != nil {
		t.Fatalf("NVR GetPicture: %v", err)
	}
	if col["Brightness"] != 48 || col["Sharpness"] != 50 || col["Acutance"] != 50 || col["Contrast"] != 52 {
		t.Fatalf("unexpected NVR color: %+v", col)
	}
	if len(opts) != 0 {
		t.Fatalf("expected empty options on pure NVR (607), got %+v", opts)
	}

	caps, err := nvrCl.GetPictureCaps(ctx, 0)
	if err != nil {
		t.Fatalf("NVR GetPictureCaps: %v", err)
	}
	if caps["colorMax"] != 100 || caps["CameraParam"] != false || caps["WDR"] != false || caps["WhiteLight"] != false {
		t.Fatalf("unexpected NVR picture caps: %+v", caps)
	}

	// Mutate Brightness + Sharpness -> must preserve seg0 sibling fields AND entire seg1.
	col2, _, err := nvrCl.SetPicture(ctx, 0, map[string]any{"Brightness": 66, "Sharpness": 74}, nil)
	if err != nil {
		t.Fatalf("NVR SetPicture color: %v", err)
	}
	if col2["Brightness"] != 66 || col2["Sharpness"] != 74 || col2["Acutance"] != 74 || col2["Contrast"] != 52 {
		t.Fatalf("NVR SetPicture read-back mismatch: %+v", col2)
	}
	rawVC := nvrDev.getConfigRaw("AVEnc.VideoColor.[0]").([]any)
	if len(rawVC) != 2 {
		t.Fatalf("expected 2 VideoColor time segments preserved, got %d", len(rawVC))
	}
	seg0 := rawVC[0].(map[string]any)
	seg1 := rawVC[1].(map[string]any)
	if seg0["TimeSection"] != "0 00:00:00-24:00:00" || seg1["TimeSection"] != "0 18:00:00-23:59:59" {
		t.Fatalf("TimeSection clobbered on VideoColor RMW: seg0=%+v seg1=%+v", seg0, seg1)
	}
	seg1Param := seg1["VideoColorParam"].(map[string]any)
	if int(seg1Param["Brightness"].(float64)) != 42 || int(seg1Param["Gain"].(float64)) != 60 {
		t.Fatalf("seg1 clobbered on VideoColor RMW: %+v", seg1Param)
	}

	// Pure NVR SetPicture targeting ONLY unsupported Camera.Param must return ErrUnsupported.
	if _, _, err := nvrCl.SetPicture(ctx, 0, nil, map[string]any{"Flip": true}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for Camera.Param write on pure NVR, got %v", err)
	}

	// --- Case B: Standalone IPC (Sofia TCP) with full Camera.* ISP tables ---
	ipcDev := newXMMediaMockDevice()
	ipcDev.setConfigRaw("AVEnc.VideoColor.[0]", []any{
		map[string]any{
			"Enable":      true,
			"TimeSection": "0 00:00:00-24:00:00",
			"VideoColorParam": map[string]any{
				"Acutance": 50, "Brightness": 50, "Contrast": 50,
				"Gain": 50, "Hue": 50, "Saturation": 50, "Whitebalance": 50,
			},
		},
		map[string]any{
			"Enable":      false,
			"TimeSection": "0 00:00:00-24:00:00",
			"VideoColorParam": map[string]any{
				"Acutance": 50, "Brightness": 50, "Contrast": 50,
				"Gain": 50, "Hue": 50, "Saturation": 50, "Whitebalance": 50,
			},
		},
	})
	ipcDev.setConfigRaw("Camera.Param.[0]", map[string]any{
		"DayNightColor": "0x00000000",
		"ExposureParam": map[string]any{"LeastTime": "0x00000100", "Level": 0, "MostTime": "0x00010000"},
		"WhiteBalance":  "0x00000000",
		"BLCMode":       "0x00000000",
		"PictureFlip":   "0x00000000",
		"PictureMirror": "0x00000000",
		"RejectFlicker": "0x00000000",
		"EsShutter":     "0x00000002",
		"GainParam":     map[string]any{"AutoGain": 1, "Gain": 50},
		"IRcutMode":     0,
	})
	ipcDev.setConfigRaw("Camera.ParamEx.[0]", map[string]any{
		"BroadTrends":        map[string]any{"AutoGain": 50, "Mode": 0},
		"CoridorMode":        0,
		"Style":              "type1",
		"ExposureTime":       "0x00000100",
		"PreventOverExpo":    0,
		"LightRestrainLevel": 0,
	})
	ipcDev.setConfigRaw("Camera.WhiteLight", map[string]any{
		"WorkMode":      "Auto",
		"MoveTrigLight": map[string]any{"Duration": 30, "Level": 3},
	})
	ipcDev.setConfigRaw("Camera.ClearFog", map[string]any{
		"enable": false,
		"level":  50,
	})

	ipcCl := startMockSofiaMediaClient(t, ipcDev)

	_, ipcOpts, err := ipcCl.SetPicture(ctx, 0,
		map[string]any{"Brightness": 58},
		map[string]any{
			"Flip":               true,
			"Mirror":             true,
			"WDREnable":          1,
			"WideDynamicRange":   65,
			"CoridorMode":        1,
			"WhiteLightWorkMode": "Intelligent",
			"ClearFogEnable":     true,
			"ClearFogLevel":      70,
		})
	if err != nil {
		t.Fatalf("IPC SetPicture: %v", err)
	}
	if ipcOpts["Flip"] != true || ipcOpts["Mirror"] != true || ipcOpts["WDREnable"] != 1 ||
		ipcOpts["WideDynamicRange"] != 65 || ipcOpts["WhiteLightWorkMode"] != "Intelligent" ||
		ipcOpts["ClearFogEnable"] != true || ipcOpts["ClearFogLevel"] != 70 {
		t.Fatalf("IPC SetPicture options mismatch: %+v", ipcOpts)
	}
	// Verify hex-string wire preservation on Camera.Param.[0] + sibling preservation.
	storedParam := ipcDev.getConfigRaw("Camera.Param.[0]").(map[string]any)
	if storedParam["PictureFlip"] != "0x00000001" || storedParam["PictureMirror"] != "0x00000001" {
		t.Fatalf("expected hex string preservation on PictureFlip/Mirror, got %+v", storedParam)
	}
	if storedParam["EsShutter"] != "0x00000002" {
		t.Fatalf("EsShutter sibling clobbered: %+v", storedParam)
	}
	storedWL := ipcDev.getConfigRaw("Camera.WhiteLight").(map[string]any)
	if storedWL["WorkMode"] != "Intelligent" || storedWL["MoveTrigLight"] == nil {
		t.Fatalf("Camera.WhiteLight MoveTrigLight sibling clobbered: %+v", storedWL)
	}

	ipcCaps, err := ipcCl.GetPictureCaps(ctx, 0)
	if err != nil {
		t.Fatalf("IPC GetPictureCaps: %v", err)
	}
	for _, flag := range []string{"CameraParam", "CameraParamEx", "Flip", "Mirror", "WDR", "CorridorMode", "WhiteLight", "ClearFog"} {
		if ipcCaps[flag] != true {
			t.Fatalf("expected IPC cap %s=true, got %+v", flag, ipcCaps)
		}
	}

	// --- Case C: Authority Denied (Ret=107) on Camera.* degrades cleanly on GET ---
	authDev := newXMMediaMockDevice()
	authDev.setConfigRaw("AVEnc.VideoColor.[0]", nvrDev.getConfigRaw("AVEnc.VideoColor.[0]"))
	authDev.setRet("Camera.Param.[0]", RetNoPower)
	authDev.setRet("Camera.ParamEx.[0]", RetNoPower)
	authDev.setRet("Camera.WhiteLight.[0]", RetNoPower)
	authDev.setRet("Camera.ClearFog.[0]", RetNoPower)

	authCl := startMockSofiaMediaClient(t, authDev)
	if _, _, err := authCl.GetPicture(ctx, 0); err != nil {
		t.Fatalf("expected GetPicture to degrade cleanly when Camera.* returns 107, got %v", err)
	}
	authCaps, err := authCl.GetPictureCaps(ctx, 0)
	if err != nil || authCaps["authorityLimited"] != true {
		t.Fatalf("expected authorityLimited=true in caps on 107, got caps=%+v err=%v", authCaps, err)
	}
	if _, _, err := authCl.SetPicture(ctx, 0, nil, map[string]any{"Flip": true}); !isXMNoPowerErr(err) {
		t.Fatalf("expected Ret=107 error when writing Camera.Param with 107, got %v", err)
	}
}

// ============================================================================
// 2. Record Schedule (Record.[ch] + General.General.OverWrite + WorkState + StorageInfo)
// ============================================================================

func TestMediaRecordScheduleRMWAndWorkState(t *testing.T) {
	ctx := context.Background()
	dev := newXMMediaMockDevice()

	mask7 := make([]any, 7)
	ts7 := make([]any, 7)
	for d := 0; d < 7; d++ {
		mask7[d] = []any{"0x00000007", "0x00000000", "0x00000000", "0x00000000", "0x00000000", "0x00000000"}
		ts7[d] = []any{"1 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00"}
	}
	dev.setConfigRaw("Record.[2]", map[string]any{
		"RecordMode":   "ConfigRecord",
		"PacketLength": 60,
		"PreRecord":    5,
		"Redundancy":   false,
		"StreamType":   0, // untouched sibling field
		"Mask":         mask7,
		"TimeSection":  ts7,
	})
	dev.setConfigRaw("General.General", map[string]any{
		"MachineName": "Dragon NVR",
		"OverWrite":   "OverWrite",
		"FontSize":    0,
		"AutoLogout":  10,
	})
	dev.setInfoRaw("WorkState", map[string]any{
		"ChannelState": []any{
			map[string]any{"Bitrate": 0, "Record": false},
			map[string]any{"Bitrate": 1024, "Record": true},
			map[string]any{"Bitrate": 1372, "Record": true},
		},
	})
	dev.setInfoRaw("StorageInfo", []any{
		map[string]any{
			"PlysicalNo": 0,
			"Partition": []any{
				map[string]any{
					"DirverType":  0,
					"Status":      0,
					"TotalSpace":  "0x001D1C11", // 1,907,729 MB
					"RemainSpace": "0x00010000", // 65,536 MB
				},
			},
		},
	})

	cl := startMockCGIMediaClient(t, dev)

	rec, err := cl.GetRecordSchedule(ctx, 2)
	if err != nil {
		t.Fatalf("GetRecordSchedule: %v", err)
	}
	if rec.RecordMode != RecordModeConfig || rec.PacketLength != 60 || rec.PreRecord != 5 || !rec.OverWrite || rec.DeviceName != "Dragon NVR" {
		t.Fatalf("unexpected RecordSchedule: %+v", rec)
	}
	if rec.Mask[0][0] != RecordMaskAll || rec.MaskHex[0][0] != "0x00000007" || rec.TimeSection[0][0] != "1 00:00:00-24:00:00" {
		t.Fatalf("unexpected Mask/TimeSection: mask=%v hex=%v ts=%v", rec.Mask[0], rec.MaskHex[0], rec.TimeSection[0])
	}
	if !rec.WorkState.Supported || !rec.WorkState.Recording || rec.WorkState.BitrateKbps != 1372 {
		t.Fatalf("unexpected WorkState: %+v", rec.WorkState)
	}
	if rec.WorkState.Storage.DiskCount != 1 || rec.WorkState.Storage.TotalMB != 1907729 || rec.WorkState.Storage.FreeMB != 65536 {
		t.Fatalf("unexpected Storage summary: %+v", rec.WorkState.Storage)
	}

	// Mutate schedule + OverWrite=false (StopRecord)
	newMask := make([][]uint32, 7)
	newTS := make([][]string, 7)
	for d := 0; d < 7; d++ {
		newMask[d] = []uint32{RecordMaskDetect | RecordMaskAlarm}
		newTS[d] = []string{"1 08:00:00-22:00:00"}
	}
	updated, err := cl.SetRecordSchedule(ctx, 2, RecordScheduleUpdate{
		RecordMode:   xmStringPtr("ManualRecord"),
		PacketLength: xmIntPtr(30),
		PreRecord:    xmIntPtr(10),
		Redundancy:   xmBoolPtr(true),
		Mask:         newMask,
		TimeSection:  newTS,
		OverWrite:    xmBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("SetRecordSchedule: %v", err)
	}
	if updated.RecordMode != RecordModeManual || updated.PacketLength != 30 || updated.PreRecord != 10 || !updated.Redundancy || updated.OverWrite || updated.OverWriteRaw != "StopRecord" {
		t.Fatalf("unexpected updated RecordSchedule: %+v", updated)
	}
	if updated.Mask[1][0] != (RecordMaskDetect|RecordMaskAlarm) || updated.MaskHex[1][0] != "0x00000006" || updated.TimeSection[1][0] != "1 08:00:00-22:00:00" {
		t.Fatalf("unexpected updated Mask/TimeSection: %v %v", updated.MaskHex[1], updated.TimeSection[1])
	}

	// Verify lossless preservation of sibling keys in Record.[2] and General.General.
	storedRec := dev.getConfigRaw("Record.[2]").(map[string]any)
	if int(storedRec["StreamType"].(float64)) != 0 {
		t.Fatalf("Record.[2] StreamType sibling lost: %+v", storedRec)
	}
	storedGen := dev.getConfigRaw("General.General").(map[string]any)
	if storedGen["MachineName"] != "Dragon NVR" || int(storedGen["AutoLogout"].(float64)) != 10 {
		t.Fatalf("General.General siblings clobbered: %+v", storedGen)
	}

	// Validation rejection checks.
	if _, err := cl.SetRecordSchedule(ctx, 2, RecordScheduleUpdate{RecordMode: xmStringPtr("InvalidMode")}); err == nil {
		t.Fatalf("expected error on invalid RecordMode")
	}
	if _, err := cl.SetRecordSchedule(ctx, 2, RecordScheduleUpdate{PacketLength: xmIntPtr(0)}); err == nil {
		t.Fatalf("expected error on PacketLength=0")
	}
}

// ============================================================================
// 3. Audio RMW & Active Deterrence (NVR 607 vs IPC WhiteLight + VoiceTips)
// ============================================================================

func TestMediaAudioRMWAndDeterrence(t *testing.T) {
	ctx := context.Background()

	// --- Case A: NVR Audio (CGI) + Pure NVR Deterrence 607 ---
	nvrDev := newXMMediaMockDevice()
	nvrDev.setInfoRaw("SystemInfo", map[string]any{"VideoInChannel": 1, "DigChannel": 0, "SerialNo": "NVR-AUDIO"})
	// Notice real Xiongmai returns a 1-element array even for fVideo.Volume.[0]!
	nvrDev.setConfigRaw("fVideo.Volume.[0]", []any{
		map[string]any{"AudioMode": "Single", "LeftVolume": 50, "RightVolume": 50},
	})
	nvrDev.setConfigRaw("fVideo.AudioInFormat.[0]", map[string]any{
		"BitRate": 128, "EncodeType": "G711_ALAW", "SampleBit": 8, "SampleRate": 44100,
	})
	nvrDev.setConfigRaw("AVEnc.Encode", []any{
		map[string]any{
			"MainFormat": map[string]any{
				"AudioEnable": false,
				"VideoEnable": true,
				"Audio":       map[string]any{"Compression": "G711_ALAW"},
				"Video":       map[string]any{"Resolution": "1080P", "FPS": 25},
			},
			"ExtraFormat": []any{
				map[string]any{
					"AudioEnable": false,
					"VideoEnable": true,
					"Audio":       map[string]any{"Compression": "G711_ALAW"},
					"Video":       map[string]any{"Resolution": "D1", "FPS": 15},
				},
			},
		},
	})
	nvrDev.setAbilityRaw("TalkAudioFormat", []any{
		map[string]any{"BitRate": 64, "EncodeType": "G711_ALAW", "SampleBit": 8, "SampleRate": 8000},
		map[string]any{"BitRate": 64, "EncodeType": "G711_ULAW", "SampleBit": 8, "SampleRate": 8000},
		map[string]any{"BitRate": 128, "EncodeType": "AAC", "SampleBit": 16, "SampleRate": 16000},
	})
	nvrDev.setAbilityRaw("SystemFunction", map[string]any{
		"OtherFunction": map[string]any{
			"SupportPCSetDoubleLight": false,
			"SupportAlarmVoiceTips":   false,
		},
	})

	nvrCl := startMockCGIMediaClient(t, nvrDev)

	ac, err := nvrCl.GetAudioConfig(ctx, 0)
	if err != nil {
		t.Fatalf("GetAudioConfig: %v", err)
	}
	if !ac.VolumeSupported || ac.LeftVolume != 50 || ac.RightVolume != 50 || ac.AudioMode != "Single" ||
		!ac.AudioInFormatSupported || ac.AudioInFormat.Codec != "G.711A" || len(ac.TalkAudioFormats) != 3 {
		t.Fatalf("unexpected AudioConfig: %+v", ac)
	}

	ac2, err := nvrCl.SetAudioConfig(ctx, 0, AudioConfigUpdate{
		LeftVolume:       xmIntPtr(82),
		RightVolume:      xmIntPtr(76),
		EncodeType:       xmStringPtr("AAC"),
		MainAudioEnable:  xmBoolPtr(true),
		MainAudioCodec:   xmStringPtr("AAC"),
		ExtraAudioEnable: xmBoolPtr(true),
		ExtraAudioCodec:  xmStringPtr("G.711U"),
	})
	if err != nil {
		t.Fatalf("SetAudioConfig: %v", err)
	}
	if ac2.LeftVolume != 82 || ac2.RightVolume != 76 || ac2.AudioInFormat.EncodeType != "AAC" ||
		!ac2.MainAudioEnable || ac2.MainAudioCodec != "AAC" || !ac2.ExtraAudioEnable || ac2.ExtraAudioCodec != "G.711U" {
		t.Fatalf("SetAudioConfig read-back mismatch: %+v", ac2)
	}
	// Verify fVideo.Volume.[0] preserved 1-element array shape & AudioMode, and AVEnc.Encode preserved Video.
	volRaw := nvrDev.getConfigRaw("fVideo.Volume.[0]").([]any)
	if len(volRaw) != 1 || volRaw[0].(map[string]any)["AudioMode"] != "Single" {
		t.Fatalf("fVideo.Volume.[0] shape or AudioMode mutated: %+v", volRaw)
	}
	encRaw := nvrDev.getConfigRaw("AVEnc.Encode").([]any)[0].(map[string]any)
	if encRaw["MainFormat"].(map[string]any)["Video"].(map[string]any)["Resolution"] != "1080P" {
		t.Fatalf("AVEnc.Encode Video sibling clobbered on audio RMW: %+v", encRaw)
	}

	// Pure NVR deterrence -> ErrUnsupported cleanly on Ret=607.
	if _, err := nvrCl.GetDeterrence(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for NVR GetDeterrence, got %v", err)
	}
	if _, err := nvrCl.TriggerDeterrence(ctx, 0, "light", true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for NVR TriggerDeterrence(light), got %v", err)
	}

	// --- Case B: IPC with Simplify.Encode fallback + Active Deterrence (Sofia TCP) ---
	ipcDev := newXMMediaMockDevice()
	ipcDev.setInfoRaw("SystemInfo", map[string]any{"VideoInChannel": 1, "DigChannel": 0})
	ipcDev.setConfigRaw("fVideo.Volume.[0]", []any{map[string]any{"AudioMode": "Single", "LeftVolume": 60, "RightVolume": 60}})
	ipcDev.setRet("AVEnc.Encode", RetNoPower)
	ipcDev.setConfigRaw("Simplify.Encode.[0]", map[string]any{
		"MainFormat": map[string]any{"AudioEnable": true, "Audio": map[string]any{"Compression": "G711_ALAW"}},
	})
	ipcDev.setAbilityRaw("SystemFunction", map[string]any{
		"OtherFunction": map[string]any{
			"SupportPCSetDoubleLight": true,
			"SupportAlarmVoiceTips":   true,
		},
	})
	ipcDev.setConfigRaw("Camera.WhiteLight", map[string]any{
		"WorkMode":      "Auto",
		"MoveTrigLight": map[string]any{"Duration": 45, "Level": 4},
	})
	ipcDev.setConfigRaw("Detect.MotionDetect.[0]", map[string]any{
		"Enable": true,
		"Level":  3,
		"EventHandler": map[string]any{
			"RecordEnable": true,
			"VoiceEnable":  false,
		},
	})

	ipcCl := startMockSofiaMediaClient(t, ipcDev)

	ipcAudio, err := ipcCl.GetAudioConfig(ctx, 0)
	if err != nil {
		t.Fatalf("IPC GetAudioConfig: %v", err)
	}
	if !ipcAudio.VolumeSupported || ipcAudio.AudioInFormatSupported || !ipcAudio.EncodeSupported || !ipcAudio.MainAudioEnable {
		t.Fatalf("unexpected IPC AudioConfig (Simplify.Encode fallback): %+v", ipcAudio)
	}

	det, err := ipcCl.GetDeterrence(ctx, 0)
	if err != nil {
		t.Fatalf("IPC GetDeterrence: %v", err)
	}
	if !det.Supported || !det.SupportedLight || !det.SupportedSpeaker || det.LightOn || det.WorkMode != "Auto" {
		t.Fatalf("unexpected IPC Deterrence: %+v", det)
	}

	detOn, err := ipcCl.TriggerDeterrence(ctx, 0, "light", true)
	if err != nil || !detOn.LightOn || detOn.WorkMode != "Open" {
		t.Fatalf("TriggerDeterrence(light, true) = %+v, err=%v", detOn, err)
	}
	if ipcDev.getConfigRaw("Camera.WhiteLight").(map[string]any)["MoveTrigLight"] == nil {
		t.Fatalf("MoveTrigLight sibling lost on TriggerDeterrence")
	}

	detOff, err := ipcCl.TriggerDeterrence(ctx, 0, "light", false)
	if err != nil || detOff.LightOn || detOff.WorkMode != "Close" {
		t.Fatalf("TriggerDeterrence(light, false) = %+v, err=%v", detOff, err)
	}

	detSpk, err := ipcCl.TriggerDeterrence(ctx, 0, "speaker", true)
	if err != nil || !detSpk.SpeakerOn {
		t.Fatalf("TriggerDeterrence(speaker, true) = %+v, err=%v", detSpk, err)
	}
	if ipcDev.getConfigRaw("Detect.MotionDetect.[0]").(map[string]any)["EventHandler"].(map[string]any)["RecordEnable"] != true {
		t.Fatalf("RecordEnable sibling clobbered by TriggerDeterrence(speaker)")
	}
}

// ============================================================================
// 4. Full OSD & Privacy Mask (0..8192 <-> 704x576 + Cross-Preservation)
// ============================================================================

func TestMediaFullOSDAndPrivacyMask(t *testing.T) {
	ctx := context.Background()
	dev := newXMMediaMockDevice()

	covers := make([]any, 8)
	for i := range covers {
		covers[i] = map[string]any{
			"BackColor":    "0x00000000",
			"EncodeBlend":  false,
			"FrontColor":   "0x00000000",
			"PreviewBlend": false,
			"RelativePos":  []any{0, 0, 0, 0},
		}
	}
	covers[0] = map[string]any{
		"BackColor":    "0x00000000",
		"EncodeBlend":  true,
		"FrontColor":   "0x00000000",
		"PreviewBlend": true,
		"RelativePos":  []any{1164, 1422, 3491, 3556}, // PAL (100,100,200,150)
	}

	dev.setConfigRaw("AVEnc.VideoWidget.[0]", map[string]any{
		"ChannelTitle": map[string]any{"Name": "BAN 5", "SerialNo": "sn0"},
		"ChannelTitleAttribute": map[string]any{
			"BackColor":    "0x00000000",
			"EncodeBlend":  true,
			"FrontColor":   "0xFFFFFFFF",
			"PreviewBlend": true,
			"RelativePos":  []any{512, 7168, 2048, 512},
		},
		"TimeTitleAttribute": map[string]any{
			"BackColor":    "0x00000000",
			"EncodeBlend":  true,
			"FrontColor":   "0xFFFFFFFF",
			"PreviewBlend": true,
			"RelativePos":  []any{4608, 512, 2560, 512},
		},
		"Covers":    covers,
		"CoversNum": 8,
	})
	dev.setConfigRaw("ChannelTitle", []any{"BAN 5", "BAN 6"})
	dev.setConfigRaw("General.Location", map[string]any{
		"DateFormat":    "YYMMDD",
		"DateSeparator": "-",
		"TimeFormat":    "24",
		"Language":      "English",
	})
	dev.setConfigRaw("General.General", map[string]any{
		"MachineName": "Dragon NVR",
		"FontSize":    0,
		"OverWrite":   "OverWrite",
	})
	dev.setAbilityRaw("BlindCapability", map[string]any{"BlindCoverNum": 4})

	cl := startMockCGIMediaClient(t, dev)

	osd, err := cl.GetFullOSD(ctx, 0)
	if err != nil {
		t.Fatalf("GetFullOSD: %v", err)
	}
	if osd.ChannelName != "BAN 5" || !osd.ChannelTitle.EncodeBlend || !osd.TimeTitle.EncodeBlend ||
		osd.DateFormat != "YYMMDD" || osd.DateSeparator != "-" || osd.TimeFormat != "24" {
		t.Fatalf("unexpected FullOSD: %+v", osd)
	}

	// Update OSD -> must preserve Covers[0], BackColor/FrontColor, and Language/OverWrite!
	osd2, err := cl.SetFullOSD(ctx, 0, FullOSDUpdate{
		ChannelName:      xmStringPtr("VIP 1"),
		ChannelTitleX:    xmIntPtr(88),
		ChannelTitleY:    xmIntPtr(504),
		ShowTimeTitle:    xmBoolPtr(false),
		DateFormat:       xmStringPtr("DDMMYY"),
		DateSeparator:    xmStringPtr("/"),
		TimeFormat:       xmStringPtr("12"),
		FontSize:         xmIntPtr(32),
	})
	if err != nil {
		t.Fatalf("SetFullOSD: %v", err)
	}
	if osd2.ChannelName != "VIP 1" || osd2.ChannelTitle.X != 88 || osd2.ChannelTitle.Y != 504 ||
		osd2.TimeTitle.EncodeBlend || osd2.TimeTitle.PreviewBlend ||
		osd2.DateFormat != "DDMMYY" || osd2.DateSeparator != "/" || osd2.TimeFormat != "12" || osd2.FontSize != 32 {
		t.Fatalf("SetFullOSD read-back mismatch: %+v", osd2)
	}
	// Verify sibling w/h inside RelativePos preserved, plus Language/OverWrite, plus Covers[0]!
	if osd2.ChannelTitle.RelativePos[2] != 2048 || osd2.ChannelTitle.RelativePos[3] != 512 {
		t.Fatalf("ChannelTitleAttribute w/h clobbered: %+v", osd2.ChannelTitle.RelativePos)
	}
	if dev.getConfigRaw("General.Location").(map[string]any)["Language"] != "English" {
		t.Fatalf("General.Location Language sibling clobbered")
	}
	if dev.getConfigRaw("General.General").(map[string]any)["OverWrite"] != "OverWrite" {
		t.Fatalf("General.General OverWrite sibling clobbered")
	}

	// Verify Covers[0] survived SetFullOSD intact.
	pm, err := cl.GetPrivacyMask(ctx, 0)
	if err != nil {
		t.Fatalf("GetPrivacyMask: %v", err)
	}
	if !pm.Enabled || pm.MaxZones != 4 || pm.CanvasW != 704 || pm.CanvasH != 576 || len(pm.Zones) != 1 {
		t.Fatalf("unexpected PrivacyMask: %+v", pm)
	}
	if pm.Zones[0].X != 100 || pm.Zones[0].Y != 100 || pm.Zones[0].W != 200 || pm.Zones[0].H != 150 {
		t.Fatalf("unexpected PrivacyMask zone 0: %+v", pm.Zones[0])
	}

	// Write 2 PAL zones -> verify 0..8192 conversion, EncodeBlend+PreviewBlend sync, and title preservation.
	newZones := []PrivacyMaskZone{
		{X: 50, Y: 60, W: 160, H: 120},
		{X: 400, Y: 240, W: 200, H: 180},
	}
	pm2, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmBoolPtr(true), Zones: &newZones})
	if err != nil {
		t.Fatalf("SetPrivacyMask: %v", err)
	}
	if !pm2.Enabled || len(pm2.Zones) != 2 {
		t.Fatalf("SetPrivacyMask read-back mismatch: %+v", pm2)
	}
	for i, want := range newZones {
		got := pm2.Zones[i]
		if got.X != want.X || got.Y != want.Y || got.W != want.W || got.H != want.H {
			t.Fatalf("zone[%d] = %+v, want %+v", i, got, want)
		}
	}
	storedWidget := dev.getConfigRaw("AVEnc.VideoWidget.[0]").(map[string]any)
	storedCovers := storedWidget["Covers"].([]any)
	if len(storedCovers) != 8 {
		t.Fatalf("expected Covers array length 8 preserved, got %d", len(storedCovers))
	}
	c0 := storedCovers[0].(map[string]any)
	c2 := storedCovers[2].(map[string]any)
	if c0["EncodeBlend"] != true || c0["PreviewBlend"] != true || c2["EncodeBlend"] != false || c2["PreviewBlend"] != false {
		t.Fatalf("EncodeBlend/PreviewBlend mismatch: c0=%+v c2=%+v", c0, c2)
	}
	// ChannelTitleAttribute & TimeTitleAttribute must remain preserved after SetPrivacyMask!
	if storedWidget["ChannelTitleAttribute"].(map[string]any)["EncodeBlend"] != true ||
		storedWidget["TimeTitleAttribute"].(map[string]any)["EncodeBlend"] != false {
		t.Fatalf("title attributes clobbered by SetPrivacyMask: %+v", storedWidget)
	}

	// Cap check: 5 zones > BlindCoverNum(4) must fail.
	tooMany := make([]PrivacyMaskZone, 5)
	for i := range tooMany {
		tooMany[i] = PrivacyMaskZone{X: i * 10, Y: 10, W: 10, H: 10}
	}
	if _, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &tooMany}); err == nil {
		t.Fatalf("expected error when exceeding BlindCoverNum=4")
	}

	// Toggle off without passing Zones preserves rectangles; toggle back on restores them!
	pmOff, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmBoolPtr(false)})
	if err != nil || pmOff.Enabled || len(pmOff.Zones) != 0 {
		t.Fatalf("toggle off failed: %+v err=%v", pmOff, err)
	}
	pmRestored, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmBoolPtr(true)})
	if err != nil || !pmRestored.Enabled || len(pmRestored.Zones) != 2 {
		t.Fatalf("toggle back on failed to restore zones: %+v err=%v", pmRestored, err)
	}

	// Explicit empty slice clears all zones and sets CoversNum = 0.
	empty := []PrivacyMaskZone{}
	pmCleared, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &empty})
	if err != nil || pmCleared.Enabled || len(pmCleared.Zones) != 0 {
		t.Fatalf("explicit clear failed: %+v err=%v", pmCleared, err)
	}
	if cn, ok := xmMediaToInt(dev.getConfigRaw("AVEnc.VideoWidget.[0]").(map[string]any)["CoversNum"]); !ok || cn != 0 {
		t.Fatalf("expected CoversNum=0 after clear, got %v (ok=%v)", cn, ok)
	}
}

func TestMediaPrivacyMaskCoversNumColorsAndFVideoFallback(t *testing.T) {
	ctx := context.Background()

	// --- Case A: Live Sofia IPC fixture (RC50H20_8188EU_S38: CoversNum=0, 8 slots) ---
	dev := newXMMediaMockDevice()
	covers := make([]any, 8)
	for i := range covers {
		covers[i] = map[string]any{
			"BackColor":    "0x80000000",
			"EncodeBlend":  false,
			"FrontColor":   "0xF0FFFFFF",
			"PreviewBlend": false,
			"RelativePos":  []any{0, 0, 0, 0},
		}
	}
	// Simulate stale slot 0 marked EncodeBlend=true while CoversNum=0 (encoder draws 0 covers).
	covers[0].(map[string]any)["EncodeBlend"] = true
	covers[0].(map[string]any)["PreviewBlend"] = true
	covers[0].(map[string]any)["RelativePos"] = []any{1641, 1223, 4096, 3271}
	// Slot 1 has transparent 0x00000000 colors (must be upgraded to opaque 0xFF000000 when enabled).
	covers[1].(map[string]any)["BackColor"] = "0x00000000"
	covers[1].(map[string]any)["FrontColor"] = "0x00000000"

	dev.setConfigRaw("AVEnc.VideoWidget.[0]", map[string]any{
		"ChannelTitle": map[string]any{"Name": "IPC Room", "SerialNo": "20081125"},
		"Covers":       covers,
		"CoversNum":    0,
	})
	dev.setAbilityRaw("BlindCapability", map[string]any{"BlindCoverNum": 4})

	cl := startMockCGIMediaClient(t, dev)

	// 1. GetPrivacyMask must honor CoversNum=0 and honestly report disabled/0 zones.
	pm0, err := cl.GetPrivacyMask(ctx, 0)
	if err != nil || pm0.Enabled || len(pm0.Zones) != 0 {
		t.Fatalf("GetPrivacyMask(CoversNum=0) = %+v, err=%v; want disabled/0 zones", pm0, err)
	}

	// 2. Write 2 zones -> sets CoversNum=2, preserves 8-slot length, preserves non-transparent
	// slot 0 colors, and upgrades transparent slot 1 colors to opaque black 0xFF000000.
	twoZones := []PrivacyMaskZone{
		{X: 141, Y: 86, W: 211, H: 144},
		{X: 422, Y: 346, W: 176, H: 115},
	}
	pm2, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmBoolPtr(true), Zones: &twoZones})
	if err != nil || !pm2.Enabled || len(pm2.Zones) != 2 {
		t.Fatalf("SetPrivacyMask(2 zones) = %+v, err=%v", pm2, err)
	}
	wm := dev.getConfigRaw("AVEnc.VideoWidget.[0]").(map[string]any)
	if cn, _ := xmMediaToInt(wm["CoversNum"]); cn != 2 {
		t.Fatalf("expected CoversNum=2, got %v", wm["CoversNum"])
	}
	storedCovers := wm["Covers"].([]any)
	if len(storedCovers) != 8 {
		t.Fatalf("expected 8 fixed slots preserved, got %d", len(storedCovers))
	}
	s0 := storedCovers[0].(map[string]any)
	s1 := storedCovers[1].(map[string]any)
	if s0["BackColor"] != "0x80000000" || s0["FrontColor"] != "0xF0FFFFFF" {
		t.Fatalf("expected slot 0 firmware colors preserved, got %+v", s0)
	}
	if s1["BackColor"] != "0xFF000000" || s1["FrontColor"] != "0xFF000000" {
		t.Fatalf("expected transparent slot 1 upgraded to 0xFF000000, got %+v", s1)
	}

	// 3. Shrink 2 -> 1 zone -> CoversNum=1, slot 1 zeroed & disabled, len stays 8.
	oneZone := []PrivacyMaskZone{twoZones[0]}
	pm1, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmBoolPtr(true), Zones: &oneZone})
	if err != nil || !pm1.Enabled || len(pm1.Zones) != 1 {
		t.Fatalf("SetPrivacyMask(shrink->1) = %+v, err=%v", pm1, err)
	}
	wm = dev.getConfigRaw("AVEnc.VideoWidget.[0]").(map[string]any)
	if cn, _ := xmMediaToInt(wm["CoversNum"]); cn != 1 {
		t.Fatalf("expected CoversNum=1 after shrink, got %v", wm["CoversNum"])
	}
	s1 = wm["Covers"].([]any)[1].(map[string]any)
	if s1["EncodeBlend"] != false || s1["PreviewBlend"] != false || xmMediaParseRelPos(s1["RelativePos"]) != ([4]int{0, 0, 0, 0}) {
		t.Fatalf("expected slot 1 disabled and zeroed after shrink, got %+v", s1)
	}

	// 4. Toggle off omitting Zones -> CoversNum=0, RelativePos preserved; toggle on -> CoversNum=1.
	pmOff, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmBoolPtr(false)})
	if err != nil || pmOff.Enabled || len(pmOff.Zones) != 0 {
		t.Fatalf("toggle off failed: %+v err=%v", pmOff, err)
	}
	if cn, _ := xmMediaToInt(dev.getConfigRaw("AVEnc.VideoWidget.[0]").(map[string]any)["CoversNum"]); cn != 0 {
		t.Fatalf("expected CoversNum=0 on toggle off, got %d", cn)
	}
	pmOn, err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmBoolPtr(true)})
	if err != nil || !pmOn.Enabled || len(pmOn.Zones) != 1 || pmOn.Zones[0].X != 141 || pmOn.Zones[0].Y != 86 {
		t.Fatalf("toggle on failed: %+v err=%v", pmOn, err)
	}
	if cn, _ := xmMediaToInt(dev.getConfigRaw("AVEnc.VideoWidget.[0]").(map[string]any)["CoversNum"]); cn != 1 {
		t.Fatalf("expected CoversNum=1 on toggle on, got %d", cn)
	}

	// --- Case B: Legacy fVideo.VideoWidget fallback when AVEnc.VideoWidget returns 607 ---
	legacyDev := newXMMediaMockDevice()
	legacyDev.setRet("AVEnc.VideoWidget.[0]", 607)
	legacyDev.setRet("AVEnc.VideoWidget", 607)
	legacyDev.setConfigRaw("fVideo.VideoWidget.[0]", map[string]any{
		"Covers":    []any{},
		"CoversNum": 0,
	})
	legacyDev.setAbilityRaw("BlindCapability", map[string]any{"BlindCoverNum": 4})
	legacyCl := startMockCGIMediaClient(t, legacyDev)

	legacyZones := []PrivacyMaskZone{{X: 70, Y: 58, W: 140, H: 115}}
	pmLeg, err := legacyCl.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmBoolPtr(true), Zones: &legacyZones})
	if err != nil || !pmLeg.Enabled || len(pmLeg.Zones) != 1 || pmLeg.Zones[0].X != 70 {
		t.Fatalf("fVideo.VideoWidget fallback failed: %+v err=%v", pmLeg, err)
	}
	legWM := legacyDev.getConfigRaw("fVideo.VideoWidget.[0]").(map[string]any)
	if cn, _ := xmMediaToInt(legWM["CoversNum"]); cn != 1 || len(legWM["Covers"].([]any)) != 4 {
		t.Fatalf("expected fVideo.VideoWidget padded to 4 slots with CoversNum=1, got %+v", legWM)
	}
	legC0 := legWM["Covers"].([]any)[0].(map[string]any)
	if legC0["BackColor"] != "0xFF000000" || legC0["FrontColor"] != "0xFF000000" {
		t.Fatalf("expected newly padded cover slot to use opaque 0xFF000000, got %+v", legC0)
	}
}

// ============================================================================
// 5A. Motion Detection (16x12 NVR & 22x18 IPC + EventHandler Lossless RMW)
// ============================================================================

func TestMediaMotionNVR16x12AndIPC22x18(t *testing.T) {
	ctx := context.Background()

	// --- Case A: NVR 16x12 over CGI ---
	nvrDev := newXMMediaMockDevice()
	nvrDev.setAbilityRaw("MotionArea", map[string]any{"GridColumn": 16, "GridRow": 12})
	reg32 := make([]any, 32)
	for i := range reg32 {
		if i < 6 {
			reg32[i] = "0x000000FF" // top-left quadrant in 16x12
		} else {
			reg32[i] = "0x00000000"
		}
	}
	customTS := make([]any, 7)
	for d := 0; d < 7; d++ {
		customTS[d] = []any{"1 09:00:00-18:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00"}
	}
	nvrDev.setConfigRaw("Detect.MotionDetect.[0]", map[string]any{
		"Enable": true,
		"Level":  3,
		"Region": reg32,
		"EventHandler": map[string]any{
			"RecordEnable":   true,
			"BeepEnable":     false,
			"TipEnable":      true,
			"MailEnable":     false,
			"MessageEnable":  true,
			"AlarmOutEnable": false,
			"SnapEnable":     true, // untouched sibling
			"RecordMask":     "0x00000001",
			"TimeSection":    customTS,
		},
	})

	nvrCl := startMockCGIMediaClient(t, nvrDev)

	mc, err := nvrCl.GetMotion(ctx, 0)
	if err != nil {
		t.Fatalf("NVR GetMotion: %v", err)
	}
	if !mc.Enable || mc.Level != 3 || mc.NativeCols != 16 || mc.NativeRows != 12 || mc.FullScreen || mc.CellCount != 99 {
		t.Fatalf("unexpected NVR MotionConfig: enable=%v lvl=%d native=%dx%d full=%v cells=%d",
			mc.Enable, mc.Level, mc.NativeCols, mc.NativeRows, mc.FullScreen, mc.CellCount)
	}
	if mc.EventHandler.Schedule24x7 || !mc.EventHandler.RecordEnable || !mc.EventHandler.MessageEnable {
		t.Fatalf("unexpected EventHandler: %+v", mc.EventHandler)
	}

	// Write back canonical 22x18 quadrant + Level=5 + MailEnable=true -> preserves TimeSection & siblings!
	mc2, err := nvrCl.SetMotion(ctx, 0, MotionConfigUpdate{
		Level: xmIntPtr(5),
		Grid:  mc.Grid,
		EventHandler: &MotionEventHandlerUpdate{
			MailEnable: xmBoolPtr(true),
			BeepEnable: xmBoolPtr(true),
		},
	})
	if err != nil {
		t.Fatalf("NVR SetMotion: %v", err)
	}
	if mc2.Level != 5 || mc2.CellCount != 99 || !mc2.EventHandler.MailEnable || !mc2.EventHandler.BeepEnable {
		t.Fatalf("NVR SetMotion read-back mismatch: %+v", mc2)
	}
	storedMD := nvrDev.getConfigRaw("Detect.MotionDetect.[0]").(map[string]any)
	storedReg := storedMD["Region"].([]any)
	if len(storedReg) != 32 || storedReg[0] != "0x000000FF" || storedReg[5] != "0x000000FF" || storedReg[6] != "0x00000000" {
		t.Fatalf("16x12 Region not round-tripped cleanly: len=%d r0=%v r5=%v r6=%v", len(storedReg), storedReg[0], storedReg[5], storedReg[6])
	}
	storedEH := storedMD["EventHandler"].(map[string]any)
	if storedEH["SnapEnable"] != true || storedEH["RecordMask"] != "0x00000001" {
		t.Fatalf("EventHandler sibling fields clobbered: %+v", storedEH)
	}
	if storedEH["TimeSection"].([]any)[0].([]any)[0] != "1 09:00:00-18:00:00" {
		t.Fatalf("TimeSection clobbered on partial EventHandler update: %+v", storedEH["TimeSection"])
	}

	// FullScreen=true on 16x12 NVR -> rows 0..11 == 0x0000FFFF, rows 12..31 == 0x00000000.
	mcFull, err := nvrCl.SetMotion(ctx, 0, MotionConfigUpdate{FullScreen: xmBoolPtr(true)})
	if err != nil || !mcFull.FullScreen || mcFull.CellCount != 396 {
		t.Fatalf("NVR FullScreen SetMotion failed: full=%v cells=%d err=%v", mcFull.FullScreen, mcFull.CellCount, err)
	}
	fullReg := nvrDev.getConfigRaw("Detect.MotionDetect.[0]").(map[string]any)["Region"].([]any)
	if fullReg[0] != "0x0000FFFF" || fullReg[11] != "0x0000FFFF" || fullReg[12] != "0x00000000" {
		t.Fatalf("unexpected NVR 16x12 FullScreen Region: r0=%v r11=%v r12=%v", fullReg[0], fullReg[11], fullReg[12])
	}

	// --- Case B: IPC 22x18 over Sofia TCP ---
	ipcDev := newXMMediaMockDevice()
	ipcDev.setAbilityRaw("MotionArea", map[string]any{"GridColumn": 22, "GridRow": 18})
	ipcReg := make([]any, 32)
	for i := range ipcReg {
		ipcReg[i] = "0x00000000"
	}
	ipcDev.setConfigRaw("Detect.MotionDetect.[0]", map[string]any{
		"Enable":       false,
		"Level":        4,
		"Region":       ipcReg,
		"EventHandler": map[string]any{"TimeSection": customTS},
	})

	ipcCl := startMockSofiaMediaClient(t, ipcDev)
	grid22 := makeBoolGrid(18, 22, func(r, c int) bool { return r == 0 || r == 17 })
	ipcRes, err := ipcCl.SetMotion(ctx, 0, MotionConfigUpdate{
		Enable: xmBoolPtr(true),
		Level:  xmIntPtr(6),
		Grid:   grid22,
		EventHandler: &MotionEventHandlerUpdate{
			Schedule24x7: xmBoolPtr(true),
		},
	})
	if err != nil {
		t.Fatalf("IPC SetMotion: %v", err)
	}
	if !ipcRes.Enable || ipcRes.Level != 6 || ipcRes.NativeCols != 22 || ipcRes.NativeRows != 18 || ipcRes.CellCount != 44 || !ipcRes.EventHandler.Schedule24x7 {
		t.Fatalf("IPC SetMotion mismatch: %+v", ipcRes)
	}
	storedIPCReg := ipcDev.getConfigRaw("Detect.MotionDetect.[0]").(map[string]any)["Region"].([]any)
	if storedIPCReg[0] != "0x003FFFFF" || storedIPCReg[1] != "0x00000000" || storedIPCReg[17] != "0x003FFFFF" || storedIPCReg[18] != "0x00000000" {
		t.Fatalf("IPC 22x18 bitmask mismatch: r0=%v r1=%v r17=%v r18=%v", storedIPCReg[0], storedIPCReg[1], storedIPCReg[17], storedIPCReg[18])
	}
}

// ============================================================================
// 5B. SMD / AI (IPC HumanDetection vs NVR Analyze + CarShapeDetection)
// ============================================================================

func TestMediaSMDIPCAndNVR(t *testing.T) {
	ctx := context.Background()

	// --- Case A: IPC Detect.HumanDetection.[0] (Sofia TCP) ---
	ipcDev := newXMMediaMockDevice()
	ipcDev.setConfigRaw("Detect.HumanDetection.[0]", map[string]any{
		"Enable":      true,
		"Sensitivity": 3,
		"ShowRule":    1,
		"PedRule": []any{
			map[string]any{
				"Enable":   true,
				"RuleType": 0,
				"RuleLine": map[string]any{"Pts": []any{map[string]any{"X": 100, "Y": 200}}},
			},
		},
	})
	ipcCl := startMockSofiaMediaClient(t, ipcDev)

	ipcSMD, err := ipcCl.GetSMD(ctx, 0)
	if err != nil {
		t.Fatalf("IPC GetSMD: %v", err)
	}
	if !ipcSMD.Supported || !ipcSMD.Enabled || !ipcSMD.Human || ipcSMD.Sensitivity != "Middle" || ipcSMD.TableName != "Detect.HumanDetection" {
		t.Fatalf("unexpected IPC SMD: %+v", ipcSMD)
	}

	ipcSMD2, err := ipcCl.SetSMD(ctx, 0, SMDConfigUpdate{
		Enabled:     xmBoolPtr(true),
		Human:       xmBoolPtr(true),
		Sensitivity: xmStringPtr("High"),
	})
	if err != nil || ipcSMD2.Sensitivity != "High" || ipcSMD2.SensitivityRaw != 5 {
		t.Fatalf("IPC SetSMD mismatch: %+v err=%v", ipcSMD2, err)
	}
	// Verify ShowRule & PedRule.RuleLine preserved.
	storedHD := ipcDev.getConfigRaw("Detect.HumanDetection.[0]").(map[string]any)
	if int(storedHD["ShowRule"].(float64)) != 1 || storedHD["PedRule"].([]any)[0].(map[string]any)["RuleLine"] == nil {
		t.Fatalf("HumanDetection siblings clobbered: %+v", storedHD)
	}

	// --- Case B: NVR Detect.Analyze.[0] + Detect.CarShapeDetection.[0] (CGI, HumanDetection=607) ---
	nvrDev := newXMMediaMockDevice()
	nvrDev.setRet("Detect.HumanDetection.[0]", xmRetConfigNotFound)
	nvrDev.setRet("Detect.HumanDetection", xmRetConfigNotFound)
	nvrDev.setConfigRaw("Detect.Analyze.[0]", map[string]any{
		"Enable": true,
		"RuleConfig": map[string]any{
			"PEARule": map[string]any{
				"PerimeterRule": map[string]any{
					"TypeHuman":   true,
					"TypeVehicle": false,
					"LimitPara":   map[string]any{"Boundary": []any{map[string]any{"X": 0, "Y": 0}}},
				},
			},
		},
	})
	nvrDev.setConfigRaw("Detect.CarShapeDetection.[0]", map[string]any{
		"Enable": false,
		"Level":  3,
	})
	nvrCl := startMockCGIMediaClient(t, nvrDev)

	nvrSMD, err := nvrCl.GetSMD(ctx, 0)
	if err != nil {
		t.Fatalf("NVR GetSMD: %v", err)
	}
	if !nvrSMD.Supported || !nvrSMD.Enabled || !nvrSMD.Human || nvrSMD.Vehicle || nvrSMD.TableName != "Detect.Analyze+Detect.CarShapeDetection" {
		t.Fatalf("unexpected NVR SMD: %+v", nvrSMD)
	}

	nvrSMD2, err := nvrCl.SetSMD(ctx, 0, SMDConfigUpdate{
		Enabled:     xmBoolPtr(true),
		Human:       xmBoolPtr(true),
		Vehicle:     xmBoolPtr(true),
		Sensitivity: xmStringPtr("High"),
	})
	if err != nil {
		t.Fatalf("NVR SetSMD: %v", err)
	}
	if !nvrSMD2.Enabled || !nvrSMD2.Human || !nvrSMD2.Vehicle || nvrSMD2.Sensitivity != "High" {
		t.Fatalf("NVR SetSMD read-back mismatch: %+v", nvrSMD2)
	}
	storedAnalyze := nvrDev.getConfigRaw("Detect.Analyze.[0]").(map[string]any)
	pr := storedAnalyze["RuleConfig"].(map[string]any)["PEARule"].(map[string]any)["PerimeterRule"].(map[string]any)
	if pr["TypeHuman"] != true || pr["TypeVehicle"] != true || pr["LimitPara"] == nil {
		t.Fatalf("NVR PEARule PerimeterRule mismatch or sibling lost: %+v", pr)
	}
	storedCar := nvrDev.getConfigRaw("Detect.CarShapeDetection.[0]").(map[string]any)
	if storedCar["Enable"] != true || int(storedCar["Level"].(float64)) != 5 {
		t.Fatalf("NVR CarShapeDetection mismatch: %+v", storedCar)
	}

	// --- Case C: Unsupported (all 607) -> ErrUnsupported ---
	emptyDev := newXMMediaMockDevice()
	emptyCl := startMockCGIMediaClient(t, emptyDev)
	if _, err := emptyCl.GetSMD(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported when all SMD tables return 607, got %v", err)
	}
}

// ============================================================================
// 5C & 5D. Exceptions (All 5 Tables incl. Alarm.NetIPConflict) & PTZ Presets
// ============================================================================

func TestMediaExceptionsAllFiveTablesAndPTZPresets(t *testing.T) {
	ctx := context.Background()

	// --- Case A: All 5 exception tables over CGI ---
	dev := newXMMediaMockDevice()
	makeExc := func(enable, tip, beep bool) map[string]any {
		return map[string]any{
			"Enable": enable,
			"EventHandler": map[string]any{
				"TipEnable":      tip,
				"BeepEnable":     beep,
				"MessageEnable":  false,
				"AlarmOutEnable": false,
				"MailEnable":     false,
				"LogEnable":      true,
				"RebootEnable":   false, // untouched sibling
			},
		}
	}
	lowSpace := makeExc(true, true, true)
	lowSpace["LowerLimit"] = 10
	dev.setConfigRaw(TableStorageLowSpace, lowSpace)
	dev.setConfigRaw(TableStorageFailure, makeExc(true, true, false))
	dev.setConfigRaw(TableStorageNotExist, makeExc(true, true, false))
	dev.setConfigRaw(TableAlarmNetAbort, makeExc(true, false, false))
	dev.setConfigRaw(TableAlarmIPConflict, makeExc(false, false, false))

	cl := startMockCGIMediaClient(t, dev)

	ex, err := cl.GetExceptions(ctx)
	if err != nil {
		t.Fatalf("GetExceptions: %v", err)
	}
	if len(ex.Items) != 5 || ex.AuthorityLimited {
		t.Fatalf("expected 5 exception items, got %+v", ex)
	}
	if ex.Items[0].TableName != TableStorageLowSpace || ex.Items[0].LowerLimit != 10 ||
		ex.Items[4].TableName != TableAlarmIPConflict || ex.Items[4].Key != "ipConflict" {
		t.Fatalf("unexpected exception table mapping: %+v", ex.Items)
	}

	// Update ipConflict (Alarm.NetIPConflict) + diskError (must sync BOTH StorageFailure & StorageNotExist!).
	ex2, err := cl.SetExceptions(ctx, ExceptionsUpdate{
		Items: []ExceptionItemUpdate{
			{
				Key:            "ipConflict",
				Enable:         xmBoolPtr(true),
				TipEnable:      xmBoolPtr(true),
				BeepEnable:     xmBoolPtr(true),
				MessageEnable:  xmBoolPtr(true),
				AlarmOutEnable: xmBoolPtr(true),
				MailEnable:     xmBoolPtr(true),
				LogEnable:      xmBoolPtr(true),
			},
			{
				Key:        "diskError",
				Enable:     xmBoolPtr(true),
				BeepEnable: xmBoolPtr(true),
				MailEnable: xmBoolPtr(true),
			},
		},
	})
	if err != nil {
		t.Fatalf("SetExceptions: %v", err)
	}
	byKey := map[string]ExceptionItem{}
	for _, it := range ex2.Items {
		byKey[it.Key] = it
	}
	ipItem := byKey["ipConflict"]
	if !ipItem.Enable || !ipItem.TipEnable || !ipItem.BeepEnable || !ipItem.MessageEnable || !ipItem.AlarmOutEnable || !ipItem.MailEnable || !ipItem.LogEnable {
		t.Fatalf("Alarm.NetIPConflict update mismatch: %+v", ipItem)
	}
	if !byKey["diskError"].BeepEnable || !byKey["diskError"].MailEnable || !byKey["diskNotExist"].BeepEnable || !byKey["diskNotExist"].MailEnable {
		t.Fatalf("diskError did not sync StorageFailure + StorageNotExist: err=%+v notExist=%+v", byKey["diskError"], byKey["diskNotExist"])
	}
	// Verify sibling RebootEnable preserved on Alarm.NetIPConflict.
	if dev.getConfigRaw(TableAlarmIPConflict).(map[string]any)["EventHandler"].(map[string]any)["RebootEnable"] != false {
		t.Fatalf("RebootEnable sibling lost on Alarm.NetIPConflict")
	}

	// --- Case B: Partial Ret=107 on IPC (Alarm.NetIPConflict OK, others 107) ---
	partDev := newXMMediaMockDevice()
	partDev.setRet(TableStorageLowSpace, RetNoPower)
	partDev.setRet(TableStorageFailure, RetNoPower)
	partDev.setRet(TableStorageNotExist, RetNoPower)
	partDev.setRet(TableAlarmNetAbort, RetNoPower)
	partDev.setConfigRaw(TableAlarmIPConflict, makeExc(true, true, false))

	partCl := startMockSofiaMediaClient(t, partDev)
	partEx, err := partCl.GetExceptions(ctx)
	if err != nil {
		t.Fatalf("partial GetExceptions: %v", err)
	}
	if !partEx.AuthorityLimited || len(partEx.DeniedTables) != 4 || len(partEx.Items) != 1 || partEx.Items[0].TableName != TableAlarmIPConflict {
		t.Fatalf("unexpected partial Exceptions: %+v", partEx)
	}

	// --- Case C: PTZ Presets (IPC OK, NVR 607 -> clean empty slice, IPC 107 -> RetError) ---
	ipcPresetDev := newXMMediaMockDevice()
	ipcPresetDev.setConfigRaw("Uart.PTZPreset.[0]", []any{
		map[string]any{"Id": 5, "PresetName": "Gate", "Enable": true, "Speed": 4, "StayTime": 10},
		map[string]any{"Id": 1, "PresetName": "Lobby", "Enable": true, "Speed": 6},
		map[string]any{"Id": 2, "PresetName": "", "Enable": false},
	})
	ipcPresetCl := startMockSofiaMediaClient(t, ipcPresetDev)
	presets, err := ipcPresetCl.GetPTZPresets(ctx, 0)
	if err != nil {
		t.Fatalf("IPC GetPTZPresets: %v", err)
	}
	if len(presets) != 2 || presets[0].Index != 1 || presets[0].Name != "Lobby" || presets[1].Index != 5 || presets[1].Name != "Gate" || presets[1].StayTime != 10 {
		t.Fatalf("unexpected IPC PTZ presets: %+v", presets)
	}

	// Pure NVR returns Ret=607 -> clean empty slice, nil error.
	nvrPresets, err := cl.GetPTZPresets(ctx, 0)
	if err != nil || len(nvrPresets) != 0 {
		t.Fatalf("NVR GetPTZPresets on 607 = %+v, err=%v (want empty slice, nil)", nvrPresets, err)
	}

	// Authority denied (107) on Uart.PTZPreset.[0] -> surfaces RetError(107).
	partDev.setRet("Uart.PTZPreset.[0]", RetNoPower)
	if _, err := partCl.GetPTZPresets(ctx, 0); !isXMNoPowerErr(err) {
		t.Fatalf("expected Ret=107 on GetPTZPresets, got %v", err)
	}
}

func makeBoolGrid(rows, cols int, fn func(r, c int) bool) [][]bool {
	g := make([][]bool, rows)
	for r := 0; r < rows; r++ {
		g[r] = make([]bool, cols)
		for c := 0; c < cols; c++ {
			g[r][c] = fn(r, c)
		}
	}
	return g
}

func equalBoolGrid(a, b [][]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for r := range a {
		if len(a[r]) != len(b[r]) {
			return false
		}
		for c := range a[r] {
			if a[r][c] != b[r][c] {
				return false
			}
		}
	}
	return true
}
