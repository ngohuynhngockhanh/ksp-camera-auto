//go:build !linux && !windows

package server

func readProcMeminfo() (ramTotalMB, ramUsedMB, ramAvailMB, ramPct, swapTotalMB, swapUsedMB, swapFreeMB, zramPct int) {
	return 0, 0, 0, 0, 0, 0, 0, 0
}

func readProcLoadAndCPU(_ int) (cpuPct, loadAvg1m float64) {
	return 0, 0
}

func readThermalTempC() float64 {
	return 0
}

func readProcessRSSMB(_ string) float64 {
	return 0
}

func scanProcessesFFmpegAndCameraRSS() (ffmpegCount int, cameraRSSMB float64) {
	return 0, 0
}

func readStorageUsageGB() (totalGB, usedGB, usedPct int) {
	return 0, 0, 0
}

func readUptimeSec() int64 {
	return 0
}
