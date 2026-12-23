package dahua

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const mediaTestFixtureCred = "fixture-cred-01"

func mediaBoolPtr(v bool) *bool    { return &v }
func mediaIntPtr(v int) *int       { return &v }
func mediaStrPtr(v string) *string { return &v }

type mediaRPCReq struct {
	Method  string          `json:"method"`
	ID      int             `json:"id"`
	Session int64           `json:"session"`
	Object  int64           `json:"object"`
	Params  json.RawMessage `json:"params"`
}

type fakeMediaRPCResult struct {
	Result any
	Params any
	Error  any
}

type fakeMediaDVRIPServer struct {
	ln   net.Listener
	mu   sync.Mutex
	addr string

	// Config tables keyed by Dahua table name (e.g. "Encode", "VideoWidget").
	// Each value is JSON-marshaled/unmarshaled on GET/SET to simulate real wire semantics.
	tables         map[string]any
	rejectIndexed  bool // if true, getConfig/setConfig("Name[ch]") returns result=false
	rejectIndexSet bool // if true, getConfig("Name[ch]") works but setConfig("Name[ch]") returns result=false
	customRPC      func(req mediaRPCReq) (fakeMediaRPCResult, bool)
	dropMethods    map[string]bool
	calls          []mediaRPCReq
}

func newFakeMediaDVRIPServer(t *testing.T) *fakeMediaDVRIPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake media dvrip: %v", err)
	}
	s := &fakeMediaDVRIPServer{
		ln:     ln,
		addr:   ln.Addr().String(),
		tables: map[string]any{},
	}
	go s.serve()
	t.Cleanup(func() {
		_ = ln.Close()
	})
	return s
}

func (s *fakeMediaDVRIPServer) dialClient(t *testing.T) *Client {
	t.Helper()
	c, err := Dial(s.addr, "admin", mediaTestFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial fake media server: %v", err)
	}
	t.Cleanup(func() {
		_ = c.Close()
	})
	return c
}

func (s *fakeMediaDVRIPServer) setTableValue(name string, v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tables[name] = mediaDeepCloneJSON(v)
}

func (s *fakeMediaDVRIPServer) getTableValue(name string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mediaDeepCloneJSON(s.tables[name])
}

func (s *fakeMediaDVRIPServer) recordedCalls() []mediaRPCReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]mediaRPCReq, len(s.calls))
	copy(out, s.calls)
	return out
}

func mediaDeepCloneJSON(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *fakeMediaDVRIPServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *fakeMediaDVRIPServer) handleConn(conn net.Conn) {
	defer conn.Close()

	// Step 1: realm request (32-byte header).
	hdr := make([]byte, headerLen)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return
	}
	realmBody := []byte("Realm:Login to MEDIATEST\r\nRandom:12345678\r\n\r\n")
	realmResp := make([]byte, headerLen)
	realmResp[0] = 0xb0
	binary.LittleEndian.PutUint32(realmResp[4:8], uint32(len(realmBody)))
	if _, err := conn.Write(append(realmResp, realmBody...)); err != nil {
		return
	}

	// Step 2: login request (32-byte header + hash payload).
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return
	}
	chunk := binary.LittleEndian.Uint32(hdr[4:8])
	if chunk > 0 {
		if _, err := io.CopyN(io.Discard, conn, int64(chunk)); err != nil {
			return
		}
	}
	loginResp := make([]byte, headerLen)
	loginResp[0] = 0xb0
	loginResp[9] = 0x08 // success
	binary.LittleEndian.PutUint32(loginResp[16:20], 0x11223344)
	if _, err := conn.Write(loginResp); err != nil {
		return
	}

	// Step 3: JSON-RPC (\xf6) loop.
	for {
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		n := binary.LittleEndian.Uint32(hdr[4:8])
		body := make([]byte, n)
		if n > 0 {
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
		}
		if hdr[0] != 0xf6 {
			continue
		}
		var req mediaRPCReq
		if err := json.Unmarshal(bytesTrimNull(body), &req); err != nil {
			return
		}
		s.mu.Lock()
		drop := s.dropMethods[req.Method]
		if drop {
			s.calls = append(s.calls, req)
		}
		s.mu.Unlock()
		if drop {
			continue
		}

		res := s.dispatch(req)
		env := map[string]any{
			"id":      req.ID,
			"session": req.Session,
			"result":  res.Result,
		}
		if res.Params != nil {
			env["params"] = res.Params
		}
		if res.Error != nil {
			env["error"] = res.Error
		}
		respBytes, _ := json.Marshal(env)
		outHdr := make([]byte, headerLen)
		binary.BigEndian.PutUint32(outHdr[0:4], 0xf6000000)
		binary.LittleEndian.PutUint32(outHdr[4:8], uint32(len(respBytes)))
		binary.LittleEndian.PutUint32(outHdr[8:12], uint32(req.ID))
		binary.LittleEndian.PutUint32(outHdr[16:20], uint32(len(respBytes)))
		binary.LittleEndian.PutUint32(outHdr[24:28], uint32(req.Session))
		if _, err := conn.Write(append(outHdr, respBytes...)); err != nil {
			return
		}
	}
}

func (s *fakeMediaDVRIPServer) dispatch(req mediaRPCReq) fakeMediaRPCResult {
	s.mu.Lock()
	s.calls = append(s.calls, req)
	custom := s.customRPC
	s.mu.Unlock()

	if custom != nil {
		if res, handled := custom(req); handled {
			return res
		}
	}

	switch req.Method {
	case "configManager.getConfig":
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return s.handleGetConfig(p.Name)
	case "configManager.setConfig":
		var p struct {
			Name  string `json:"name"`
			Table any    `json:"table"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return s.handleSetConfig(p.Name, p.Table)
	default:
		return fakeMediaRPCResult{
			Result: false,
			Error:  map[string]any{"code": 268959743, "message": "Method not found: " + req.Method},
		}
	}
}

func parseIndexedTableName(name string) (base string, ch int, indexed bool) {
	lb := strings.IndexByte(name, '[')
	rb := strings.IndexByte(name, ']')
	if lb > 0 && rb == len(name)-1 {
		var idx int
		for i := lb + 1; i < rb; i++ {
			c := name[i]
			if c < '0' || c > '9' {
				return name, 0, false
			}
			idx = idx*10 + int(c-'0')
		}
		return name[:lb], idx, true
	}
	return name, 0, false
}

func (s *fakeMediaDVRIPServer) handleGetConfig(name string) fakeMediaRPCResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	base, ch, indexed := parseIndexedTableName(name)
	if indexed && s.rejectIndexed {
		return fakeMediaRPCResult{
			Result: false,
			Error:  map[string]any{"code": 268959743, "message": "indexed getConfig unsupported"},
		}
	}
	val, ok := s.tables[base]
	if !ok {
		return fakeMediaRPCResult{
			Result: false,
			Error:  map[string]any{"code": 268959743, "message": "table not found: " + base},
		}
	}
	if indexed {
		arr, ok := val.([]any)
		if !ok || ch < 0 || ch >= len(arr) {
			return fakeMediaRPCResult{
				Result: false,
				Error:  map[string]any{"code": 268959743, "message": "index out of range"},
			}
		}
		return fakeMediaRPCResult{
			Result: true,
			Params: map[string]any{"table": mediaDeepCloneJSON(arr[ch])},
		}
	}
	return fakeMediaRPCResult{
		Result: true,
		Params: map[string]any{"table": mediaDeepCloneJSON(val)},
	}
}

func (s *fakeMediaDVRIPServer) handleSetConfig(name string, tbl any) fakeMediaRPCResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	base, ch, indexed := parseIndexedTableName(name)
	if indexed && (s.rejectIndexed || s.rejectIndexSet) {
		return fakeMediaRPCResult{
			Result: false,
			Error:  map[string]any{"code": 268959743, "message": "indexed setConfig unsupported"},
		}
	}
	if indexed {
		cur, ok := s.tables[base]
		if !ok {
			return fakeMediaRPCResult{
				Result: false,
				Error:  map[string]any{"code": 268959743, "message": "table not found: " + base},
			}
		}
		arr, ok := cur.([]any)
		if !ok || ch < 0 || ch >= len(arr) {
			return fakeMediaRPCResult{
				Result: false,
				Error:  map[string]any{"code": 268959743, "message": "index out of range"},
			}
		}
		arr[ch] = mediaDeepCloneJSON(tbl)
		s.tables[base] = arr
		return fakeMediaRPCResult{Result: true}
	}
	if _, ok := s.tables[base]; !ok {
		return fakeMediaRPCResult{
			Result: false,
			Error:  map[string]any{"code": 268959743, "message": "table not found: " + base},
		}
	}
	s.tables[base] = mediaDeepCloneJSON(tbl)
	return fakeMediaRPCResult{Result: true}
}

func makeSampleEncodeTable() []any {
	return []any{
		map[string]any{
			"MainFormat": []any{
				map[string]any{
					"AudioEnable": true,
					"Audio": map[string]any{
						"Compression": "G.711A",
						"Frequency":   8000,
						"Bitrate":     64,
						"Depth":       16,
					},
					"Video": map[string]any{
						"Width":          2560,
						"Height":         1440,
						"FPS":            20,
						"Compression":    "H.265",
						"BitRate":        4096,
						"BitRateControl": "CBR",
						"GOP":            40,
					},
				},
				map[string]any{
					"AudioEnable": true,
					"Audio": map[string]any{
						"Compression": "G.711A",
						"Frequency":   8000,
						"Bitrate":     64,
					},
					"Video": map[string]any{
						"Width":       2560,
						"Height":      1440,
						"Compression": "H.265",
					},
				},
			},
			"ExtraFormat": []any{
				map[string]any{
					"AudioEnable": false,
					"Audio": map[string]any{
						"Compression": "G.711Mu",
						"Frequency":   8000,
						"Bitrate":     64,
					},
					"Video": map[string]any{
						"Width":       640,
						"Height":      480,
						"FPS":         15,
						"Compression": "H.264",
					},
				},
			},
		},
	}
}

func TestAudioFullDVRIP_GetAndLosslessSet(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)
	srv.rejectIndexed = true // also verifies full-table RMW fallback
	srv.setTableValue("Encode", makeSampleEncodeTable())
	srv.setTableValue("AudioInputVolume", []any{85})
	srv.setTableValue("AudioOutputVolume", []any{70})
	srv.setTableValue("AudioInDenoise", []any{map[string]any{"enable": true, "NoiseMode": "Auto"}})
	srv.setTableValue("AudioInput", []any{map[string]any{"AudioSource": "Mic", "Gain": 3}})
	srv.setTableValue("AudioDetect", []any{
		map[string]any{
			"Enable":           false,
			"AnomalyDetect":    false,
			"AnomalySensitive": 50,
			"EventHandler":     map[string]any{"RecordEnable": true, "BeepEnable": false},
		},
	})
	srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
		if req.Method == "devAudioEncode.getTypes" {
			return fakeMediaRPCResult{
				Result: true,
				Params: map[string]any{"types": []string{"PCM", "G.711A", "G.711Mu", "G.726", "AAC"}},
			}, true
		}
		return fakeMediaRPCResult{}, false
	}

	c := srv.dialClient(t)
	ctx := context.Background()

	got, err := c.GetAudioFullDVRIP(ctx, 0)
	if err != nil {
		t.Fatalf("GetAudioFullDVRIP: %v", err)
	}
	if !got.Main.Enable || got.Main.Compression != "G.711A" || got.Main.Frequency != 8000 || got.Main.Bitrate != 64 {
		t.Fatalf("unexpected Main audio: %+v", got.Main)
	}
	if !got.SubSupported || got.Sub.Enable || got.Sub.Compression != "G.711Mu" {
		t.Fatalf("unexpected Sub audio: %+v (supported=%v)", got.Sub, got.SubSupported)
	}
	if !got.InputVolumeSupported || got.InputVolume != 85 {
		t.Fatalf("InputVolume = (%v,%d), want (true,85)", got.InputVolumeSupported, got.InputVolume)
	}
	if !got.OutputVolumeSupported || got.OutputVolume != 70 {
		t.Fatalf("OutputVolume = (%v,%d), want (true,70)", got.OutputVolumeSupported, got.OutputVolume)
	}
	if !got.DenoiseSupported || !got.DenoiseEnable {
		t.Fatalf("Denoise = (%v,%v), want (true,true)", got.DenoiseSupported, got.DenoiseEnable)
	}
	if !got.AudioSourceSupported || got.AudioSource != "Mic" {
		t.Fatalf("AudioSource = (%v,%q), want (true,Mic)", got.AudioSourceSupported, got.AudioSource)
	}
	if !got.AudioDetect.Supported || got.AudioDetect.AnomalySensitive != 50 {
		t.Fatalf("AudioDetect = %+v", got.AudioDetect)
	}
	if len(got.SupportedCodecs) != 5 {
		t.Fatalf("SupportedCodecs = %v, want 5 codecs", got.SupportedCodecs)
	}

	// Update Main + Sub audio, volumes, denoise, source, and anomaly detection.
	updated, err := c.SetAudioFullDVRIP(ctx, 0, AudioFullDVRIPUpdate{
		Main: &AudioStreamDVRIPUpdate{
			Enable:      mediaBoolPtr(true),
			Compression: mediaStrPtr("AAC"),
			Frequency:   mediaIntPtr(16000),
			Bitrate:     mediaIntPtr(96),
		},
		Sub: &AudioStreamDVRIPUpdate{
			Enable:      mediaBoolPtr(true),
			Compression: mediaStrPtr("G.711U"), // alias -> G.711Mu
			Frequency:   mediaIntPtr(8000),
		},
		InputVolume:   mediaIntPtr(95),
		OutputVolume:  mediaIntPtr(60),
		DenoiseEnable: mediaBoolPtr(false),
		AudioSource:   mediaStrPtr("LineIn"),
		AudioDetect: &AudioDetectDVRIPUpdate{
			Enable:           mediaBoolPtr(true),
			AnomalyDetect:    mediaBoolPtr(true),
			AnomalySensitive: mediaIntPtr(75),
		},
	})
	if err != nil {
		t.Fatalf("SetAudioFullDVRIP: %v", err)
	}

	if updated.Main.Compression != "AAC" || updated.Main.Frequency != 16000 || updated.Main.Bitrate != 96 {
		t.Fatalf("updated Main = %+v", updated.Main)
	}
	if !updated.Sub.Enable || updated.Sub.Compression != "G.711Mu" {
		t.Fatalf("updated Sub = %+v", updated.Sub)
	}
	if updated.InputVolume != 95 || updated.OutputVolume != 60 || updated.DenoiseEnable || updated.AudioSource != "LineIn" {
		t.Fatalf("updated controls = %+v", updated)
	}
	if !updated.AudioDetect.Enable || !updated.AudioDetect.AnomalyDetect || updated.AudioDetect.AnomalySensitive != 75 {
		t.Fatalf("updated AudioDetect = %+v", updated.AudioDetect)
	}

	// Lossless RMW check: Encode Video fields, Audio.Depth, MainFormat[1], Denoise.NoiseMode,
	// AudioInput.Gain, AudioDetect.EventHandler must all survive completely intact!
	rawEnc := srv.getTableValue("Encode").([]any)[0].(map[string]any)
	mf0 := rawEnc["MainFormat"].([]any)[0].(map[string]any)
	mf1 := rawEnc["MainFormat"].([]any)[1].(map[string]any)
	vid := mf0["Video"].(map[string]any)
	if mediaInt(vid["Width"]) != 2560 || mediaInt(vid["Height"]) != 1440 || vid["Compression"] != "H.265" || mediaInt(vid["BitRate"]) != 4096 {
		t.Fatalf("Encode Video fields were clobbered: %+v", vid)
	}
	if mediaInt(mf0["Audio"].(map[string]any)["Depth"]) != 16 {
		t.Fatalf("Encode Audio.Depth was clobbered: %+v", mf0["Audio"])
	}
	if mf1["Audio"].(map[string]any)["Compression"] != "AAC" {
		t.Fatalf("MainFormat[1] schedule slot not synced: %+v", mf1["Audio"])
	}
	rawDenoise := srv.getTableValue("AudioInDenoise").([]any)[0].(map[string]any)
	if _, hasLower := rawDenoise["enable"]; !hasLower || rawDenoise["NoiseMode"] != "Auto" {
		t.Fatalf("AudioInDenoise did not preserve lowercase key or NoiseMode: %+v", rawDenoise)
	}
	rawInput := srv.getTableValue("AudioInput").([]any)[0].(map[string]any)
	if mediaInt(rawInput["Gain"]) != 3 {
		t.Fatalf("AudioInput.Gain clobbered: %+v", rawInput)
	}
	rawDetect := srv.getTableValue("AudioDetect").([]any)[0].(map[string]any)
	if eh, ok := rawDetect["EventHandler"].(map[string]any); !ok || !mediaBool(eh["RecordEnable"]) {
		t.Fatalf("AudioDetect.EventHandler clobbered: %+v", rawDetect)
	}
}

func TestAudioFullDVRIP_ValidationAndGracefulOptionalTables(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)
	srv.setTableValue("Encode", makeSampleEncodeTable())
	// Intentionally omit AudioInputVolume, AudioOutputVolume, AudioInDenoise, AudioInput, AudioDetect.

	c := srv.dialClient(t)
	ctx := context.Background()

	got, err := c.GetAudioFullDVRIP(ctx, 0)
	if err != nil {
		t.Fatalf("GetAudioFullDVRIP with missing optional tables failed: %v", err)
	}
	if got.InputVolumeSupported || got.OutputVolumeSupported || got.DenoiseSupported || got.AudioSourceSupported || got.AudioDetect.Supported {
		t.Fatalf("expected optional tables unsupported, got %+v", got)
	}

	// Out-of-range volume / invalid codec / invalid source must fail BEFORE writing.
	if _, err := c.SetAudioFullDVRIP(ctx, 0, AudioFullDVRIPUpdate{InputVolume: mediaIntPtr(101)}); err == nil {
		t.Fatal("expected error for InputVolume=101")
	}
	if _, err := c.SetAudioFullDVRIP(ctx, 0, AudioFullDVRIPUpdate{OutputVolume: mediaIntPtr(-1)}); err == nil {
		t.Fatal("expected error for OutputVolume=-1")
	}
	if _, err := c.SetAudioFullDVRIP(ctx, 0, AudioFullDVRIPUpdate{AudioSource: mediaStrPtr("Bluetooth")}); err == nil {
		t.Fatal("expected error for invalid AudioSource")
	}
	if _, err := c.SetAudioFullDVRIP(ctx, 0, AudioFullDVRIPUpdate{
		Main: &AudioStreamDVRIPUpdate{Compression: mediaStrPtr("INVALID_CODEC")},
	}); err == nil {
		t.Fatal("expected error for invalid codec")
	}
}

func TestDeterrence_SpeakerAndGracefulUnsupported(t *testing.T) {
	t.Run("supported_speaker_trigger", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		var mu sync.Mutex
		speakerState := "Off"
		lightState := "Off"
		var lastType, lastIO int

		srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
			mu.Lock()
			defer mu.Unlock()
			switch req.Method {
			case "CoaxialControlIO.getCaps":
				return fakeMediaRPCResult{
					Result: true,
					Params: map[string]any{"SupportControlSpeaker": 1, "SupportControlLight": 0},
				}, true
			case "CoaxialControlIO.getStatus":
				return fakeMediaRPCResult{
					Result: true,
					Params: map[string]any{"Speaker": speakerState, "WhiteLight": lightState},
				}, true
			case "CoaxialControlIO.control":
				var p struct {
					Info []struct {
						Type int `json:"Type"`
						IO   int `json:"IO"`
					} `json:"info"`
				}
				_ = json.Unmarshal(req.Params, &p)
				if len(p.Info) > 0 {
					lastType = p.Info[0].Type
					lastIO = p.Info[0].IO
					if lastType == 2 {
						if lastIO == 1 {
							speakerState = "On"
						} else {
							speakerState = "Off"
						}
					}
				}
				return fakeMediaRPCResult{Result: true}, true
			}
			return fakeMediaRPCResult{}, false
		}

		c := srv.dialClient(t)
		ctx := context.Background()

		st, err := c.GetDeterrenceStatus(ctx, 0)
		if err != nil {
			t.Fatalf("GetDeterrenceStatus: %v", err)
		}
		if !st.Supported || !st.SupportControlSpeaker || st.SupportControlLight || st.Speaker != "Off" {
			t.Fatalf("unexpected deterrence status: %+v", st)
		}

		// Trigger speaker ON.
		afterOn, err := c.TriggerDeterrence(ctx, 0, DeterrenceSpeaker, true)
		if err != nil {
			t.Fatalf("TriggerDeterrence Speaker ON: %v", err)
		}
		if afterOn.Speaker != "On" {
			t.Fatalf("Speaker = %q, want On", afterOn.Speaker)
		}
		mu.Lock()
		gotType, gotIO := lastType, lastIO
		mu.Unlock()
		if gotType != 2 || gotIO != 1 {
			t.Fatalf("control Type/IO = (%d,%d), want (2,1)", gotType, gotIO)
		}

		// Triggering WhiteLight when SupportControlLight==0 must fail cleanly with ErrDeterrenceUnsupported.
		if _, err := c.TriggerDeterrence(ctx, 0, DeterrenceWhiteLight, true); !errors.Is(err, ErrDeterrenceUnsupported) {
			t.Fatalf("WhiteLight trigger err = %v, want ErrDeterrenceUnsupported", err)
		}
	})

	t.Run("whitelight_flat_control_fallback", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		var mu sync.Mutex
		lightState := "Off"
		srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
			mu.Lock()
			defer mu.Unlock()
			switch req.Method {
			case "CoaxialControlIO.getCaps":
				return fakeMediaRPCResult{
					Result: true,
					Params: map[string]any{"SupportControlSpeaker": 0, "SupportControlLight": 1},
				}, true
			case "CoaxialControlIO.getStatus":
				return fakeMediaRPCResult{
					Result: true,
					Params: map[string]any{"Speaker": "Off", "WhiteLight": lightState},
				}, true
			case "CoaxialControlIO.control":
				// Reject info[] form, accept flat Type/IO fallback.
				var p struct {
					Info []any `json:"info"`
					Type int   `json:"Type"`
					IO   int   `json:"IO"`
				}
				_ = json.Unmarshal(req.Params, &p)
				if len(p.Info) > 0 {
					return fakeMediaRPCResult{Result: false, Error: map[string]any{"code": 268959743, "message": "param error"}}, true
				}
				if p.Type == 1 && p.IO == 1 {
					lightState = "On"
				} else if p.Type == 1 && p.IO == 2 {
					lightState = "Off"
				}
				return fakeMediaRPCResult{Result: true}, true
			}
			return fakeMediaRPCResult{}, false
		}

		c := srv.dialClient(t)
		after, err := c.TriggerDeterrence(context.Background(), 0, DeterrenceWhiteLight, true)
		if err != nil {
			t.Fatalf("TriggerDeterrence WhiteLight flat fallback: %v", err)
		}
		if after.WhiteLight != "On" {
			t.Fatalf("WhiteLight = %q, want On", after.WhiteLight)
		}
		afterOff, err := c.TriggerDeterrence(context.Background(), 0, DeterrenceWhiteLight, false)
		if err != nil {
			t.Fatalf("TriggerDeterrence WhiteLight OFF: %v", err)
		}
		if afterOff.WhiteLight != "Off" {
			t.Fatalf("WhiteLight = %q, want Off", afterOff.WhiteLight)
		}
	})

	t.Run("unsupported_speaker_zero", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
			switch req.Method {
			case "CoaxialControlIO.getCaps":
				return fakeMediaRPCResult{
					Result: true,
					Params: map[string]any{"caps": map[string]any{"SupportControlSpeaker": 0, "SupportControlLight": 0}},
				}, true
			case "CoaxialControlIO.getStatus":
				return fakeMediaRPCResult{
					Result: true,
					Params: map[string]any{"status": map[string]any{"Speaker": "Off", "WhiteLight": "Off"}},
				}, true
			}
			return fakeMediaRPCResult{}, false
		}

		c := srv.dialClient(t)
		st, err := c.GetDeterrenceStatus(context.Background(), 0)
		if err != nil {
			t.Fatalf("GetDeterrenceStatus: %v", err)
		}
		if st.Supported || st.SupportControlSpeaker || st.SupportControlLight {
			t.Fatalf("expected Supported=false when caps are 0, got %+v", st)
		}
		if _, err := c.TriggerDeterrence(context.Background(), 0, DeterrenceSpeaker, true); !errors.Is(err, ErrDeterrenceUnsupported) {
			t.Fatalf("Speaker trigger err = %v, want ErrDeterrenceUnsupported", err)
		}
	})
}

func makeSampleVideoWidgetTable() []any {
	return []any{
		map[string]any{
			"ChannelTitle": map[string]any{
				"EncodeBlend":  true,
				"PreviewBlend": true,
				"Rect":         []any{100, 7500, 2500, 8000},
				"FrontColor":   []any{255, 255, 255, 0},
				"BackColor":    []any{0, 0, 0, 0},
			},
			"TimeTitle": map[string]any{
				"EncodeBlend":  true,
				"PreviewBlend": true,
				"Rect":         []any{5000, 200, 8000, 700},
				"ShowWeek":     false,
				"WeekPosition": "Right",
				"FrontColor":   []any{255, 255, 255, 0},
			},
			"CustomTitle": []any{
				map[string]any{"Text": "Gate A", "EncodeBlend": true, "PreviewBlend": true, "Rect": []any{100, 1000, 2000, 1400}, "TextAlign": 0, "FrontColor": []any{255, 255, 0, 0}},
				map[string]any{"Text": "", "EncodeBlend": false, "PreviewBlend": false, "Rect": []any{100, 1500, 2000, 1900}, "TextAlign": 0},
			},
			"Covers": []any{
				map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{0, 0, 1024, 1024}, "BackColor": []any{0, 0, 0, 128}},
				map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{0, 0, 1024, 1024}, "BackColor": []any{0, 0, 0, 128}},
				map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{0, 0, 1024, 1024}, "BackColor": []any{0, 0, 0, 128}},
				map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{0, 0, 1024, 1024}, "BackColor": []any{0, 0, 0, 128}},
			},
			"FontSize":       32,
			"FontSizeExtra1": 16,
			"FontSizeScale":  1.5,
		},
	}
}

func TestOSDFullDVRIP_GetAndLosslessSet(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)
	srv.rejectIndexSet = true // verifies indexed-GET -> indexed-SET-fail -> full-table RMW fallback!
	srv.setTableValue("VideoWidget", makeSampleVideoWidgetTable())
	srv.setTableValue("ChannelTitle", []any{map[string]any{"Name": "Front Cam", "SerialNo": "SN123"}})
	srv.setTableValue("Locales", map[string]any{
		"DSTEnable":  false,
		"TimeFormat": "dd-MM-yyyy HH:mm:ss",
		"DSTStart":   map[string]any{"Month": 3, "Week": 1},
	})
	srv.setTableValue("VideoWaterMark", []any{map[string]any{"Enable": true, "String": "DigitalCCTV", "Key": "keepme"}})

	c := srv.dialClient(t)
	ctx := context.Background()

	got, err := c.GetOSDFullDVRIP(ctx, 0)
	if err != nil {
		t.Fatalf("GetOSDFullDVRIP: %v", err)
	}
	if got.ChannelName != "Front Cam" || got.TimeFormat != "dd-MM-yyyy HH:mm:ss" {
		t.Fatalf("unexpected OSD header fields: %+v", got)
	}
	if !got.ChannelTitle.EncodeBlend || got.ChannelTitle.Rect != [4]int{100, 7500, 2500, 8000} {
		t.Fatalf("unexpected ChannelTitle: %+v", got.ChannelTitle)
	}
	if !got.TimeTitle.EncodeBlend || got.TimeTitle.ShowWeek {
		t.Fatalf("unexpected TimeTitle: %+v", got.TimeTitle)
	}
	if len(got.CustomTitles) != 2 || got.CustomTitles[0].Text != "Gate A" || got.FontSize != 32 {
		t.Fatalf("unexpected CustomTitles/FontSize: %+v / %d", got.CustomTitles, got.FontSize)
	}
	if !got.WaterMark.Supported || !got.WaterMark.Enable || got.WaterMark.String != "DigitalCCTV" {
		t.Fatalf("unexpected WaterMark: %+v", got.WaterMark)
	}

	newRect := [4]int{200, 7000, 3000, 7800}
	updated, err := c.SetOSDFullDVRIP(ctx, 0, OSDFullDVRIPUpdate{
		ChannelName:      mediaStrPtr("Lobby Cam"),
		ChannelTitleShow: mediaBoolPtr(false),
		ChannelTitleRect: &newRect,
		TimeTitleShow:    mediaBoolPtr(true),
		ShowWeek:         mediaBoolPtr(true),
		CustomTitles: []OSDCustomTitleUpdate{
			{Index: 1, Text: mediaStrPtr("Line Two"), EncodeBlend: mediaBoolPtr(true)},
		},
		FontSize:        mediaIntPtr(48),
		TimeFormat:      mediaStrPtr("yyyy-MM-dd HH:mm:ss"),
		WaterMarkEnable: mediaBoolPtr(false),
		WaterMarkString: mediaStrPtr("KSP-SEC"),
	})
	if err != nil {
		t.Fatalf("SetOSDFullDVRIP: %v", err)
	}
	if updated.ChannelName != "Lobby Cam" || updated.ChannelTitle.EncodeBlend || updated.ChannelTitle.Rect != newRect {
		t.Fatalf("updated ChannelTitle mismatch: %+v", updated)
	}
	if !updated.TimeTitle.ShowWeek || updated.FontSize != 48 || updated.TimeFormat != "yyyy-MM-dd HH:mm:ss" {
		t.Fatalf("updated TimeTitle/Font/TimeFormat mismatch: %+v", updated)
	}
	if updated.CustomTitles[0].Text != "Gate A" || updated.CustomTitles[1].Text != "Line Two" || !updated.CustomTitles[1].EncodeBlend {
		t.Fatalf("updated CustomTitles mismatch: %+v", updated.CustomTitles)
	}
	if updated.WaterMark.Enable || updated.WaterMark.String != "KSP-SEC" {
		t.Fatalf("updated WaterMark mismatch: %+v", updated.WaterMark)
	}

	// Verify lossless preservation of untouched sibling keys!
	rawVW := srv.getTableValue("VideoWidget").([]any)[0].(map[string]any)
	if len(rawVW["Covers"].([]any)) != 4 {
		t.Fatalf("VideoWidget.Covers clobbered")
	}
	if rawVW["TimeTitle"].(map[string]any)["WeekPosition"] != "Right" {
		t.Fatalf("TimeTitle.WeekPosition clobbered")
	}
	rawLoc := srv.getTableValue("Locales").(map[string]any)
	if rawLoc["DSTStart"] == nil {
		t.Fatalf("Locales.DSTStart clobbered")
	}
	rawWM := srv.getTableValue("VideoWaterMark").([]any)[0].(map[string]any)
	if rawWM["Key"] != "keepme" {
		t.Fatalf("VideoWaterMark.Key clobbered")
	}
	rawCT := srv.getTableValue("ChannelTitle").([]any)[0].(map[string]any)
	if rawCT["SerialNo"] != "SN123" {
		t.Fatalf("ChannelTitle.SerialNo clobbered")
	}
}

func TestPrivacyMaskDVRIP_MappingAndLosslessRMW(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)
	srv.setTableValue("VideoWidget", makeSampleVideoWidgetTable())

	c := srv.dialClient(t)
	ctx := context.Background()

	// Initially all 4 covers disabled.
	pm0, err := c.GetPrivacyMaskDVRIP(ctx, 0)
	if err != nil {
		t.Fatalf("GetPrivacyMaskDVRIP initial: %v", err)
	}
	if pm0.Enabled || pm0.MaxZones != 4 || pm0.CanvasW != 8192 || pm0.CanvasH != 8192 || len(pm0.Zones) != 0 {
		t.Fatalf("unexpected initial privacy mask: %+v", pm0)
	}

	// Set 2 zones on 0..8192 canvas: {x,y,w,h} -> [x, y, x+w, y+h].
	zones := []PrivacyMaskRect{
		{X: 1000, Y: 2000, W: 1500, H: 1000},
		{X: 4000, Y: 500, W: 2000, H: 3000},
	}
	pm1, err := c.SetPrivacyMaskDVRIP(ctx, 0, true, zones)
	if err != nil {
		t.Fatalf("SetPrivacyMaskDVRIP set 2 zones: %v", err)
	}
	if !pm1.Enabled || !reflect.DeepEqual(pm1.Zones, zones) {
		t.Fatalf("read-back zones = %+v, want enabled=true zones=%+v", pm1, zones)
	}

	// Verify wire format in Covers[] and lossless preservation of OSD fields & BackColor.
	rawVW := srv.getTableValue("VideoWidget").([]any)[0].(map[string]any)
	covers := rawVW["Covers"].([]any)
	c0 := covers[0].(map[string]any)
	if !mediaBool(c0["EncodeBlend"]) || !mediaBool(c0["PreviewBlend"]) {
		t.Fatalf("Covers[0] blend flags not set: %+v", c0)
	}
	r0, _ := mediaParseRect(c0["Rect"])
	if r0 != [4]int{1000, 2000, 2500, 3000} {
		t.Fatalf("Covers[0].Rect = %v, want [1000 2000 2500 3000]", r0)
	}
	if c0["BackColor"] == nil {
		t.Fatalf("Covers[0].BackColor clobbered")
	}
	c2 := covers[2].(map[string]any)
	if mediaBool(c2["EncodeBlend"]) || mediaBool(c2["PreviewBlend"]) {
		t.Fatalf("Covers[2] should be disabled: %+v", c2)
	}
	if rawVW["ChannelTitle"].(map[string]any)["FrontColor"] == nil {
		t.Fatalf("VideoWidget.ChannelTitle clobbered by privacy mask write")
	}

	// Disable without erasing stored rectangles (zones == nil).
	pmOff, err := c.SetPrivacyMaskDVRIP(ctx, 0, false, nil)
	if err != nil {
		t.Fatalf("SetPrivacyMaskDVRIP disable: %v", err)
	}
	if pmOff.Enabled || len(pmOff.Zones) != 0 {
		t.Fatalf("expected disabled privacy mask, got %+v", pmOff)
	}

	// Bounds validation rejects >8192 and >4 zones.
	if _, err := c.SetPrivacyMaskDVRIP(ctx, 0, true, []PrivacyMaskRect{{X: 8000, Y: 0, W: 500, H: 100}}); err == nil {
		t.Fatal("expected error when x+w > 8192")
	}
	if _, err := c.SetPrivacyMaskDVRIP(ctx, 0, true, []PrivacyMaskRect{
		{X: 0, Y: 0, W: 100, H: 100},
		{X: 100, Y: 0, W: 100, H: 100},
		{X: 200, Y: 0, W: 100, H: 100},
		{X: 300, Y: 0, W: 100, H: 100},
		{X: 400, Y: 0, W: 100, H: 100},
	}); err == nil {
		t.Fatal("expected error for 5 zones > max 4")
	}
}

func TestPrivacyMaskDVRIP_OpaqueColorsShrinkZeroingAndToggle(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)
	// Simulate factory Dahua IPC where all 4 slots carry default [1024,1024,2048,2048]
	// and slot 0 has invisible transparent alpha=255.
	srv.setTableValue("VideoWidget", []any{
		map[string]any{
			"Covers": []any{
				map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []int{1024, 1024, 2048, 2048}, "BackColor": []int{0, 0, 0, 255}, "FrontColor": []int{0, 0, 0, 255}},
				map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []int{1024, 1024, 2048, 2048}, "BackColor": []int{0, 0, 0, 0}, "FrontColor": []int{0, 0, 0, 0}},
				map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []int{1024, 1024, 2048, 2048}, "BackColor": []int{0, 0, 0, 0}, "FrontColor": []int{0, 0, 0, 0}},
				map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []int{1024, 1024, 2048, 2048}, "BackColor": []int{0, 0, 0, 0}, "FrontColor": []int{0, 0, 0, 0}},
			},
		},
	})

	c := srv.dialClient(t)
	ctx := context.Background()

	// 1. Set 1 zone -> transparent alpha=255 must be normalized to opaque black [0,0,0,0],
	//    and unused slots 1..3 must be disabled AND zeroed to [0,0,0,0] (no factory ghosts).
	z1 := []PrivacyMaskRect{{X: 0, Y: 0, W: 4096, H: 4096}}
	pm1, err := c.SetPrivacyMaskDVRIP(ctx, 0, true, z1)
	if err != nil || !pm1.Enabled || !reflect.DeepEqual(pm1.Zones, z1) {
		t.Fatalf("set 1 zone = %+v, err=%v", pm1, err)
	}
	rawCovers := srv.getTableValue("VideoWidget").([]any)[0].(map[string]any)["Covers"].([]any)
	c0 := rawCovers[0].(map[string]any)
	for _, key := range []string{"BackColor", "FrontColor"} {
		col, ok := c0[key].([]any)
		if !ok || len(col) != 4 || mediaInt(col[3]) != 0 {
			t.Fatalf("expected opaque [0,0,0,0] for %s, got %#v", key, c0[key])
		}
	}
	for i := 1; i < 4; i++ {
		ci := rawCovers[i].(map[string]any)
		r, _ := mediaParseRect(ci["Rect"])
		if mediaBool(ci["EncodeBlend"]) || mediaBool(ci["PreviewBlend"]) || r != [4]int{0, 0, 0, 0} {
			t.Fatalf("unused Covers[%d] must be disabled with [0,0,0,0], got %+v", i, ci)
		}
	}

	// 2. Toggle OFF (zones == nil) then toggle ON (zones == nil) -> MUST restore ONLY z1,
	//    never resurrecting factory slots 1..3!
	pmOff, err := c.SetPrivacyMaskDVRIP(ctx, 0, false, nil)
	if err != nil || pmOff.Enabled || len(pmOff.Zones) != 0 {
		t.Fatalf("toggle off = %+v, err=%v", pmOff, err)
	}
	pmOn, err := c.SetPrivacyMaskDVRIP(ctx, 0, true, nil)
	if err != nil || !pmOn.Enabled || !reflect.DeepEqual(pmOn.Zones, z1) {
		t.Fatalf("toggle back on = %+v, want exact %+v (no factory ghosts)", pmOn, z1)
	}

	// 3. Shrink 1 -> 0 zones clears slot 0 Rect to [0,0,0,0] too.
	pmCleared, err := c.SetPrivacyMaskDVRIP(ctx, 0, false, []PrivacyMaskRect{})
	if err != nil || pmCleared.Enabled || len(pmCleared.Zones) != 0 {
		t.Fatalf("clear 1->0 = %+v, err=%v", pmCleared, err)
	}
	rawCoversAfterClear := srv.getTableValue("VideoWidget").([]any)[0].(map[string]any)["Covers"].([]any)
	if r, _ := mediaParseRect(rawCoversAfterClear[0].(map[string]any)["Rect"]); r != [4]int{0, 0, 0, 0} {
		t.Fatalf("cleared Covers[0].Rect = %v, want [0 0 0 0]", r)
	}
}

func TestPrivacyMaskDVRIP_AuthorityDeniedAnd8SlotAndFullTableFallback(t *testing.T) {
	t.Run("authority_denied_285278249", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
			if req.Method == "configManager.getConfig" {
				return fakeMediaRPCResult{
					Result: false,
					Error:  map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure."},
				}, true
			}
			return fakeMediaRPCResult{}, false
		}
		c := srv.dialClient(t)
		_, err := c.GetPrivacyMaskDVRIP(context.Background(), 0)
		if !errors.Is(err, ErrDVRIPAuthorityDenied) {
			t.Fatalf("expected ErrDVRIPAuthorityDenied, got %v", err)
		}
	})

	t.Run("eight_cover_slots_supported", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		covers := make([]any, 8)
		for i := range covers {
			covers[i] = map[string]any{
				"EncodeBlend": false, "PreviewBlend": false,
				"Rect": []int{0, 0, 0, 0}, "BackColor": []int{0, 0, 0, 0}, "FrontColor": []int{0, 0, 0, 0},
			}
		}
		srv.setTableValue("VideoWidget", []any{map[string]any{"Covers": covers}})
		c := srv.dialClient(t)
		six := make([]PrivacyMaskRect, 6)
		for i := range six {
			six[i] = PrivacyMaskRect{X: i * 1000, Y: 0, W: 500, H: 500}
		}
		pm, err := c.SetPrivacyMaskDVRIP(context.Background(), 0, true, six)
		if err != nil || pm.MaxZones != 8 || len(pm.Zones) != 6 {
			t.Fatalf("8-slot cover test = %+v, err=%v", pm, err)
		}
	})

	t.Run("indexed_silent_noop_falls_back_to_full_table", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		srv.setTableValue("VideoWidget", makeSampleVideoWidgetTable())
		srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
			if req.Method == "configManager.setConfig" {
				var p struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(req.Params, &p)
				if p.Name == "VideoWidget[0]" {
					// Simulate firmware returning result=true while silently discarding indexed write.
					return fakeMediaRPCResult{Result: true}, true
				}
			}
			return fakeMediaRPCResult{}, false
		}
		c := srv.dialClient(t)
		z := []PrivacyMaskRect{{X: 100, Y: 200, W: 1000, H: 800}}
		pm, err := c.SetPrivacyMaskDVRIP(context.Background(), 0, true, z)
		if err != nil || !pm.Enabled || !reflect.DeepEqual(pm.Zones, z) {
			t.Fatalf("expected full-table fallback to persist %+v, got %+v err=%v", z, pm, err)
		}
	})
}
