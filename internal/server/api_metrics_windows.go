//go:build windows

package server

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

var (
	modKernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetTickCount64       = modKernel32.NewProc("GetTickCount64")
)

func readProcMeminfo() (ramTotalMB, ramUsedMB, ramAvailMB, ramPct, swapTotalMB, swapUsedMB, swapFreeMB, zramPct int) {
	var st memoryStatusEx
	st.Length = uint32(unsafe.Sizeof(st))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&st)))
	if r == 0 || st.TotalPhys == 0 {
		return 0, 0, 0, 0, 0, 0, 0, 0
	}
	ramTotalMB = int(st.TotalPhys / (1024 * 1024))
	ramAvailMB = int(st.AvailPhys / (1024 * 1024))
	if ramTotalMB > ramAvailMB {
		ramUsedMB = ramTotalMB - ramAvailMB
	}
	if ramTotalMB > 0 {
		ramPct = (ramUsedMB * 100) / ramTotalMB
	}
	return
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
	wd, err := os.Getwd()
	if err != nil || wd == "" {
		wd = `C:\`
	}
	vol := filepath.VolumeName(wd)
	if vol != "" {
		wd = vol + `\`
	}
	ptr, err := windows.UTF16PtrFromString(wd)
	if err != nil {
		return 0, 0, 0
	}
	var freeAvail, totalBytes, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeAvail, &totalBytes, &totalFree); err != nil || totalBytes == 0 {
		return 0, 0, 0
	}
	var usedBytes uint64
	if totalBytes > freeAvail {
		usedBytes = totalBytes - freeAvail
	}
	totalGB = int(totalBytes / (1024 * 1024 * 1024))
	usedGB = int(usedBytes / (1024 * 1024 * 1024))
	usedPct = int((usedBytes * 100) / totalBytes)
	return totalGB, usedGB, usedPct
}

func readUptimeSec() int64 {
	if procGetTickCount64.Find() != nil {
		return 0
	}
	ms, _, _ := procGetTickCount64.Call()
	return int64(uint64(ms) / 1000)
}
