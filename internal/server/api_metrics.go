package server

import (
	"fmt"
	"math"
	"net/http"
	"runtime"
)

// SystemMetricsResponse represents the live system & Go runtime telemetry of a kspcam node.
type SystemMetricsResponse struct {
	Online         bool    `json:"online"`
	CPUPct         float64 `json:"cpu_pct"`
	LoadAvg1m      float64 `json:"load_avg_1m"`
	CPUCores       int     `json:"cpu_cores"`
	TempC          float64 `json:"temp_c"`
	RAMTotalMB     int     `json:"ram_total_mb"`
	RAMUsedMB      int     `json:"ram_used_mb"`
	RAMAvailableMB int     `json:"ram_available_mb"`
	RAMUsedPct     int     `json:"ram_used_pct"`
	RAMPct         int     `json:"ram_pct"`
	HeapAllocMB    float64 `json:"heap_alloc_mb"`
	HeapSysMB      float64 `json:"heap_sys_mb"`
	KspcamRSSMB    float64 `json:"kspcam_rss_mb"`
	CameraRSSMB    float64 `json:"camera_rss_mb"`
	Goroutines     int     `json:"goroutines"`
	SwapTotalMB    int     `json:"swap_total_mb"`
	SwapUsedMB     int     `json:"swap_used_mb"`
	SwapFreeMB     int     `json:"swap_free_mb"`
	ZRAMTotalMB    int     `json:"zram_total_mb"`
	ZRAMUsedMB     int     `json:"zram_used_mb"`
	ZRAMPct        int     `json:"zram_pct"`
	SDTotalGB      int     `json:"sd_total_gb"`
	SDUsedGB       int     `json:"sd_used_gb"`
	SDUsedPct      int     `json:"sd_used_pct"`
	FFmpegCount    int     `json:"ffmpeg_count"`
	UptimeSec      int64   `json:"uptime_sec"`
	UptimeHuman    string  `json:"uptime_human"`
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func formatMetricsUptime(sec int64) string {
	if sec <= 0 {
		return "0m"
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	if mins <= 0 {
		return "1m"
	}
	return fmt.Sprintf("%dm", mins)
}

func (s *Server) handleSystemMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.authorizeSystemMetrics(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	cores := runtime.NumCPU()
	if cores <= 0 {
		cores = 4
	}
	cpuPct, loadAvg1m := readProcLoadAndCPU(cores)
	ramTotalMB, ramUsedMB, ramAvailMB, ramPct, swapTotalMB, swapUsedMB, swapFreeMB, zramPct := readProcMeminfo()

	heapAllocMB := round1(float64(ms.HeapAlloc) / (1024.0 * 1024.0))
	if heapAllocMB == 0 && ms.HeapAlloc > 0 {
		heapAllocMB = 0.1
	}
	heapSysMB := round1(float64(ms.HeapSys) / (1024.0 * 1024.0))
	if heapSysMB == 0 && ms.HeapSys > 0 {
		heapSysMB = 0.1
	}

	kspcamRSSMB := readProcessRSSMB("/proc/self/status")
	if kspcamRSSMB <= 0 {
		kspcamRSSMB = round1(float64(ms.Sys) / (1024.0 * 1024.0))
	}

	ffmpegCount, cameraRSSMB := scanProcessesFFmpegAndCameraRSS()
	sdTotalGB, sdUsedGB, sdUsedPct := readStorageUsageGB()
	uptimeSec := readUptimeSec()

	resp := SystemMetricsResponse{
		Online:         true,
		CPUPct:         cpuPct,
		LoadAvg1m:      loadAvg1m,
		CPUCores:       cores,
		TempC:          readThermalTempC(),
		RAMTotalMB:     ramTotalMB,
		RAMUsedMB:      ramUsedMB,
		RAMAvailableMB: ramAvailMB,
		RAMUsedPct:     ramPct,
		RAMPct:         ramPct,
		HeapAllocMB:    heapAllocMB,
		HeapSysMB:      heapSysMB,
		KspcamRSSMB:    kspcamRSSMB,
		CameraRSSMB:    cameraRSSMB,
		Goroutines:     runtime.NumGoroutine(),
		SwapTotalMB:    swapTotalMB,
		SwapUsedMB:     swapUsedMB,
		SwapFreeMB:     swapFreeMB,
		ZRAMTotalMB:    swapTotalMB,
		ZRAMUsedMB:     swapUsedMB,
		ZRAMPct:        zramPct,
		SDTotalGB:      sdTotalGB,
		SDUsedGB:       sdUsedGB,
		SDUsedPct:      sdUsedPct,
		FFmpegCount:    ffmpegCount,
		UptimeSec:      uptimeSec,
		UptimeHuman:    formatMetricsUptime(uptimeSec),
	}

	writeJSON(w, http.StatusOK, resp)
}
