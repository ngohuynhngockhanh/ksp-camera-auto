//go:build linux

package server

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

var (
	cpuStatMu    sync.Mutex
	prevCPUTotal uint64
	prevCPUIdle  uint64
)

func readProcMeminfo() (ramTotalMB, ramUsedMB, ramAvailMB, ramPct, swapTotalMB, swapUsedMB, swapFreeMB, zramPct int) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, 0, 0, 0, 0, 0, 0
	}
	var memTotalKB, memFreeKB, memAvailKB, buffersKB, cachedKB, swapTotalKB, swapFreeKB int64
	hasAvail := false
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			memTotalKB = val
		case "MemFree":
			memFreeKB = val
		case "MemAvailable":
			memAvailKB = val
			hasAvail = true
		case "Buffers":
			buffersKB = val
		case "Cached":
			cachedKB = val
		case "SwapTotal":
			swapTotalKB = val
		case "SwapFree":
			swapFreeKB = val
		}
	}
	if !hasAvail {
		memAvailKB = memFreeKB + buffersKB + cachedKB
	}
	ramTotalMB = int(memTotalKB / 1024)
	ramAvailMB = int(memAvailKB / 1024)
	if ramTotalMB > 0 {
		ramUsedMB = ramTotalMB - ramAvailMB
		if ramUsedMB < 0 {
			ramUsedMB = 0
		}
		ramPct = (ramUsedMB * 100) / ramTotalMB
	}
	swapTotalMB = int(swapTotalKB / 1024)
	swapFreeMB = int(swapFreeKB / 1024)
	if swapTotalMB > 0 {
		swapUsedMB = swapTotalMB - swapFreeMB
		if swapUsedMB < 0 {
			swapUsedMB = 0
		}
		zramPct = (swapUsedMB * 100) / swapTotalMB
	}
	return
}

func readProcLoadAndCPU(cores int) (cpuPct, loadAvg1m float64) {
	if raw, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) > 0 {
			if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
				loadAvg1m = round2(v)
			}
		}
	}
	if raw, err := os.ReadFile("/proc/stat"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "cpu ") {
				fields := strings.Fields(line)
				if len(fields) >= 5 {
					var total, idle uint64
					for i := 1; i < len(fields); i++ {
						v, _ := strconv.ParseUint(fields[i], 10, 64)
						total += v
						if i == 4 || i == 5 {
							idle += v
						}
					}
					cpuStatMu.Lock()
					dTotal := total - prevCPUTotal
					dIdle := idle - prevCPUIdle
					hasPrev := prevCPUTotal > 0 && total >= prevCPUTotal && idle >= prevCPUIdle
					prevCPUTotal = total
					prevCPUIdle = idle
					cpuStatMu.Unlock()

					if hasPrev && dTotal > 0 {
						busy := float64(dTotal-dIdle) * 100.0 / float64(dTotal)
						if busy < 0 {
							busy = 0
						}
						if busy > 100 {
							busy = 100
						}
						cpuPct = round1(busy)
						return cpuPct, loadAvg1m
					}
				}
				break
			}
		}
	}
	if cores <= 0 {
		cores = 4
	}
	if loadAvg1m > 0 {
		est := (loadAvg1m / float64(cores)) * 100.0
		if est > 100 {
			est = 100
		}
		cpuPct = round1(est)
	}
	return cpuPct, loadAvg1m
}

func readThermalTempC() float64 {
	for _, p := range []string{
		"/sys/class/thermal/thermal_zone0/temp",
		"/sys/class/hwmon/hwmon0/temp1_input",
	} {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil || v <= 0 {
			continue
		}
		if v > 200 {
			v = v / 1000.0
		}
		return round1(v)
	}
	return 0
}

func readProcessRSSMB(statusPath string) float64 {
	raw, err := os.ReadFile(statusPath)
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, err := strconv.ParseFloat(fields[1], 64); err == nil && kb > 0 {
					return round1(kb / 1024.0)
				}
			}
			break
		}
	}
	return 0
}

func scanProcessesFFmpegAndCameraRSS() (ffmpegCount int, cameraRSSMB float64) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) == 0 || name[0] < '0' || name[0] > '9' {
			continue
		}
		pidDir := filepath.Join("/proc", name)
		cmdRaw, err := os.ReadFile(filepath.Join(pidDir, "cmdline"))
		if err != nil || len(cmdRaw) == 0 {
			continue
		}
		cmd := strings.ReplaceAll(string(cmdRaw), "\x00", " ")
		arg0 := cmd
		if idx := strings.IndexByte(cmd, ' '); idx > 0 {
			arg0 = cmd[:idx]
		}
		base0 := filepath.Base(arg0)
		if base0 == "ffmpeg" || strings.HasPrefix(base0, "ffmpeg") {
			ffmpegCount++
			continue
		}
		if strings.Contains(cmd, "camera.js") || strings.Contains(cmd, "go-shinobi-ksp") {
			rss := readProcessRSSMB(filepath.Join(pidDir, "status"))
			if rss > cameraRSSMB {
				cameraRSSMB = rss
			}
		}
	}
	return ffmpegCount, cameraRSSMB
}

func readStorageUsageGB() (totalGB, usedGB, usedPct int) {
	for _, mount := range []string{"/media/usb1", "/"} {
		var st syscall.Statfs_t
		if err := syscall.Statfs(mount, &st); err == nil && st.Blocks > 0 {
			totalBytes := st.Blocks * uint64(st.Bsize)
			availBytes := st.Bavail * uint64(st.Bsize)
			usedBytes := uint64(0)
			if totalBytes > availBytes {
				usedBytes = totalBytes - availBytes
			}
			totalGB = int(totalBytes / (1024 * 1024 * 1024))
			usedGB = int(usedBytes / (1024 * 1024 * 1024))
			if totalBytes > 0 {
				usedPct = int((usedBytes * 100) / totalBytes)
			}
			if totalGB > 0 {
				return totalGB, usedGB, usedPct
			}
		}
	}
	return 0, 0, 0
}

func readUptimeSec() int64 {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || v < 0 {
		return 0
	}
	return int64(v)
}
