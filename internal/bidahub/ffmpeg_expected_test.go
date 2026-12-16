package bidahub

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestEdgeAgentSampleShinobiMonitors_HybridAndPureZeroSD(t *testing.T) {
	var monsPayload []map[string]any
	shinobiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/MONTOK_TEST/monitor/ux0pAUigSn" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(monsPayload)
	}))
	defer shinobiSrv.Close()

	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(shinobiSrv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)

	keyDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(keyDir, "shinobi_camera_id"), []byte("ux0pAUigSn"), 0o600)
	_ = os.WriteFile(filepath.Join(keyDir, "shinobi_monitor_token"), []byte("MONTOK_TEST"), 0o600)
	_ = os.WriteFile(filepath.Join(keyDir, "camera_count"), []byte("20"), 0o644)

	agent := NewEdgeAgent(AgentConfig{
		BoxID:         "inut_204_38",
		ShinobiPort:   port,
		RedBidaKeyDir: keyDir,
	})

	// 1. Hybrid 4.38 profile: 13 NVR idle + 7 Box-SD record + 13 rescue idle + 1 legacy _old ignored
	monsPayload = nil
	for i := 1; i <= 13; i++ {
		monsPayload = append(monsPayload, map[string]any{"mid": fmt.Sprintf("camera%02d", i), "mode": "idle"})
	}
	for i := 14; i <= 20; i++ {
		monsPayload = append(monsPayload, map[string]any{"mid": fmt.Sprintf("camera%02d", i), "mode": "record"})
	}
	for i := 21; i <= 33; i++ {
		monsPayload = append(monsPayload, map[string]any{"mid": fmt.Sprintf("camera%02d", i), "mode": "idle"})
	}
	monsPayload = append(monsPayload, map[string]any{"mid": "camera05_old", "mode": "idle"})

	tot, rec, exp := agent.sampleShinobiMonitors(context.Background())
	if tot == nil || rec == nil || exp == nil {
		t.Fatalf("expected non-nil monitor metrics, got tot=%v rec=%v exp=%v", tot, rec, exp)
	}
	if *tot != 33 || *rec != 7 || *exp != 7 {
		t.Fatalf("hybrid 4.38 metrics = (total=%d, rec=%d, exp=%d), want (33, 7, 7)", *tot, *rec, *exp)
	}

	// Verify monitor token never leaks into exported RedBidaKeys
	exportedKeys := readRedBidaKeys(keyDir)
	if _, leaked := exportedKeys["shinobi_monitor_token"]; leaked {
		t.Fatalf("shinobi_monitor_token must NEVER leak into RedBidaKeys")
	}

	// 2. Pure Full-NVR Zero-SD profile: 13 idle monitors -> explicit non-nil *0
	monsPayload = nil
	for i := 1; i <= 13; i++ {
		monsPayload = append(monsPayload, map[string]any{"mid": fmt.Sprintf("camera%02d", i), "mode": "idle"})
	}
	tot, rec, exp = agent.sampleShinobiMonitors(context.Background())
	if tot == nil || rec == nil || exp == nil {
		t.Fatalf("expected non-nil metrics for pure Zero-SD, got tot=%v rec=%v exp=%v", tot, rec, exp)
	}
	if *tot != 13 || *rec != 0 || *exp != 0 {
		t.Fatalf("pure Zero-SD metrics = (total=%d, rec=%d, exp=%d), want (13, 0, 0)", *tot, *rec, *exp)
	}

	// 3. Watch-Only (mode=start) counts as 1 FFmpeg per active start monitor
	monsPayload = []map[string]any{
		{"mid": "camera01", "mode": "start"},
		{"mid": "camera02", "mode": "record"},
		{"mid": "camera03", "mode": "stop"},
	}
	tot, rec, exp = agent.sampleShinobiMonitors(context.Background())
	if tot == nil || *tot != 3 || *rec != 2 || *exp != 2 {
		t.Fatalf("start+record metrics = (%v, %v, %v), want (3, 2, 2)", tot, rec, exp)
	}

	// 4. Missing token / unreachable Shinobi -> graceful no-op (nil, nil, nil)
	agentNoTok := NewEdgeAgent(AgentConfig{BoxID: "inut_204_99", ShinobiPort: port, RedBidaKeyDir: t.TempDir()})
	if t2, r2, e2 := agentNoTok.sampleShinobiMonitors(context.Background()); t2 != nil || r2 != nil || e2 != nil {
		t.Fatalf("expected nil metrics when keys missing, got (%v, %v, %v)", t2, r2, e2)
	}
}

func TestHeartbeatAndHardening_Hybrid438AndPureZeroSD(t *testing.T) {
	srv, _ := newTestHubServer(t)

	// 1. Seeded inut_204_38: CamerasCount=20, FFmpegExpected=7, FFmpegCount=7 -> 8/8 PASS, no issues
	b438 := storeGetBox(srv, "inut_204_38")
	if b438 == nil {
		t.Fatal("missing seeded inut_204_38")
	}
	if b438.CamerasCount != 20 || b438.FFmpegExpected != 7 || b438.FFmpegCount != 7 {
		t.Fatalf("seeded inut_204_38 = (cams=%d, ff=%d, exp=%d), want (20, 7, 7)", b438.CamerasCount, b438.FFmpegCount, b438.FFmpegExpected)
	}
	rep438 := Build8StepHardening(b438)
	if rep438.Score != 8 || !rep438.Pillars[3].Passed {
		t.Fatalf("expected inut_204_38 hardening 8/8 PASS, got score=%d step4=%+v", rep438.Score, rep438.Pillars[3])
	}
	if boxHasIssues(b438) {
		t.Fatalf("expected boxHasIssues(inut_204_38) = false when 7/7 FFmpeg active")
	}

	// 2. Heartbeat updates Hybrid 4.38 with live 33 total / 7 rec / 7 expected + 6 active ffmpeg -> Step 4 FAILS & boxHasIssues=true
	recFail, _ := doHubRequest(t, srv, http.MethodPost, "/fleet/api/heartbeat", map[string]any{
		"box_id":                     "inut_204_38",
		"online":                     true,
		"ffmpeg_count":               6,
		"ffmpeg_expected":            7,
		"shinobi_monitors_total":     33,
		"shinobi_monitors_recording": 7,
		"redbida_keys": map[string]string{
			"camera_count": "20",
		},
	}, map[string]string{"NO_AUTH": "1"})
	if recFail.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d: %s", recFail.Code, recFail.Body.String())
	}
	b438 = storeGetBox(srv, "inut_204_38")
	if b438.CamerasCount != 20 || b438.ShinobiMonitorsTotal != 33 || b438.ShinobiMonitorsRecording != 7 || b438.FFmpegExpected != 7 || !b438.FFmpegExpectedKnown {
		t.Fatalf("unexpected updated 4.38 state: cams=%d tot=%d rec=%d exp=%d known=%v",
			b438.CamerasCount, b438.ShinobiMonitorsTotal, b438.ShinobiMonitorsRecording, b438.FFmpegExpected, b438.FFmpegExpectedKnown)
	}
	repFail := Build8StepHardening(b438)
	if repFail.Pillars[3].Passed || repFail.Score != 7 {
		t.Fatalf("expected Step 4 FAIL when 6/7 FFmpeg active, got score=%d step4=%+v", repFail.Score, repFail.Pillars[3])
	}
	if !boxHasIssues(b438) {
		t.Fatalf("expected boxHasIssues=true when 6/7 FFmpeg active")
	}

	// 3. Older agent omitting ffmpeg_expected (nil) must NOT clobber FFmpegExpected=7
	recLegacy, _ := doHubRequest(t, srv, http.MethodPost, "/fleet/api/heartbeat", map[string]any{
		"box_id":       "inut_204_38",
		"online":       true,
		"ffmpeg_count": 7,
	}, map[string]string{"NO_AUTH": "1"})
	if recLegacy.Code != http.StatusOK {
		t.Fatalf("legacy heartbeat status=%d", recLegacy.Code)
	}
	b438 = storeGetBox(srv, "inut_204_38")
	if b438.FFmpegExpected != 7 || b438.FFmpegCount != 7 {
		t.Fatalf("legacy nil ffmpeg_expected clobbered FFmpegExpected: got ff=%d exp=%d", b438.FFmpegCount, b438.FFmpegExpected)
	}
	if repOK := Build8StepHardening(b438); repOK.Score != 8 || !repOK.Pillars[3].Passed {
		t.Fatalf("expected 8/8 PASS when 7/7 restored, got score=%d step4=%+v", repOK.Score, repOK.Pillars[3])
	}

	// 4. Pure Full-NVR Zero-SD box: explicit ffmpeg_expected=0, ffmpeg_count=0, cameras_count=13 -> 8/8 PASS & no false issue
	recZero, _ := doHubRequest(t, srv, http.MethodPost, "/fleet/api/heartbeat", map[string]any{
		"box_id":                     "inut_204_83",
		"online":                     true,
		"ffmpeg_count":               0,
		"ffmpeg_expected":            0,
		"shinobi_monitors_total":     13,
		"shinobi_monitors_recording": 0,
		"redbida_keys": map[string]string{
			"camera_count": "13",
		},
	}, map[string]string{"NO_AUTH": "1"})
	if recZero.Code != http.StatusOK {
		t.Fatalf("zero-sd heartbeat status=%d", recZero.Code)
	}
	b83 := storeGetBox(srv, "inut_204_83")
	if b83.CamerasCount != 13 || b83.FFmpegExpected != 0 || !b83.FFmpegExpectedKnown || b83.FFmpegCount != 0 {
		t.Fatalf("pure Zero-SD box state unexpected: cams=%d exp=%d known=%v ff=%d", b83.CamerasCount, b83.FFmpegExpected, b83.FFmpegExpectedKnown, b83.FFmpegCount)
	}
	repZero := Build8StepHardening(b83)
	if repZero.Score != 8 || !repZero.Pillars[3].Passed {
		t.Fatalf("expected pure Zero-SD box 8/8 PASS, got score=%d step4=%+v", repZero.Score, repZero.Pillars[3])
	}
	if boxHasIssues(b83) {
		t.Fatalf("expected boxHasIssues=false for pure Zero-SD box (0/0 FFmpeg)")
	}
	// Remediating Step 4 on pure Zero-SD must NOT overwrite FFmpegExpected=0
	remZero, err := RemediateBoxHardening(b83, []int{4}, "")
	if err != nil || !remZero.Pillars[3].Passed || b83.FFmpegExpected != 0 {
		t.Fatalf("RemediateBoxHardening clobbered pure Zero-SD: err=%v exp=%d step4=%+v", err, b83.FFmpegExpected, remZero.Pillars[3])
	}

	// 5. Legacy box without monitor telemetry (FFmpegExpected=0, !FFmpegExpectedKnown, ShinobiMonitorsTotal=0, CamerasCount=10, FFmpegCount=0) MUST fail Step 4
	legacyBox := &Box{
		ID:                   "legacy_unknown",
		ZRAMTotalMB:          2048,
		Swappiness:           80,
		PM2CameraLimitMB:     220,
		PM2InutLimitMB:       280,
		PM2OtaLimitMB:        120,
		PM2LogsDevNull:       true,
		SysrqEnabled:         0,
		SysrqHooksRemoved:    true,
		CameraWatchdogActive: true,
		StorageGuardActive:   true,
		SDUsedPct:            40,
		UdevAutomount:        true,
		SDMountOpts:          "rw,noatime,errors=continue",
		CleanFstab:           true,
		ShinobiWorkerFix:     true,
		ShinobiFragMP4:       true,
		CamerasCount:         10,
		FFmpegCount:          0,
		FFmpegExpected:       0,
		FFmpegExpectedKnown:  false,
		ShinobiMonitorsTotal: 0,
	}
	repLegacy := Build8StepHardening(legacyBox)
	if repLegacy.Pillars[3].Passed {
		t.Fatalf("expected legacy box with 0 FFmpeg and unknown expected to FAIL Step 4, got %+v", repLegacy.Pillars[3])
	}
	if !boxHasIssues(legacyBox) {
		t.Fatalf("expected boxHasIssues=true for legacy box with 0/10 FFmpeg")
	}

	// 6. Store ComputeKPI parity: expectedFFmpegForBox matches Hybrid (7), pure Zero-SD (0, known=true),
	//    and legacy unknown box (0, known=false, CamerasCount=10 -> contributes 10 to KPI FFmpegExpected).
	baseKPI := srv.Store().ComputeKPI()
	if err := srv.Store().UpdateBox("inut_204_83", func(b *Box) error {
		b.CamerasCount = 10
		b.FFmpegCount = 0
		b.FFmpegExpected = 0
		b.FFmpegExpectedKnown = false
		b.ShinobiMonitorsTotal = 0
		b.ShinobiMonitorsRecording = 0
		return nil
	}); err != nil {
		t.Fatalf("UpdateBox inut_204_83 legacy: %v", err)
	}
	kpiAfterLegacy := srv.Store().ComputeKPI()
	if gotDelta := kpiAfterLegacy.FFmpegExpected - baseKPI.FFmpegExpected; gotDelta != 10 {
		t.Fatalf("KPI FFmpegExpected delta for legacy unknown box (CamerasCount=10) = %d, want +10 (base=%d after=%d)",
			gotDelta, baseKPI.FFmpegExpected, kpiAfterLegacy.FFmpegExpected)
	}
	if err := srv.Store().UpdateBox("inut_204_83", func(b *Box) error {
		b.CamerasCount = 13
		b.FFmpegCount = 0
		b.FFmpegExpected = 0
		b.FFmpegExpectedKnown = true
		b.ShinobiMonitorsTotal = 13
		b.ShinobiMonitorsRecording = 0
		return nil
	}); err != nil {
		t.Fatalf("UpdateBox inut_204_83 zero-sd: %v", err)
	}
	kpiAfterZeroSD := srv.Store().ComputeKPI()
	if kpiAfterZeroSD.FFmpegExpected != baseKPI.FFmpegExpected {
		t.Fatalf("KPI FFmpegExpected for pure Zero-SD box (0, known=true) = %d, want %d (0 contribution)",
			kpiAfterZeroSD.FFmpegExpected, baseKPI.FFmpegExpected)
	}
}
