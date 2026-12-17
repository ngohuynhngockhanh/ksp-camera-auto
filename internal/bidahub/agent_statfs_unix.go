//go:build unix

package bidahub

import "syscall"

func readAgentDiskStats(targetMount string) (sdTotalGB, sdUsedGB, sdUsedPct int) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(targetMount, &st); err != nil || st.Blocks == 0 {
		targetMount = "/"
		_ = syscall.Statfs(targetMount, &st)
	}
	if st.Blocks > 0 {
		totalBytes := st.Blocks * uint64(st.Bsize)
		availBytes := st.Bavail * uint64(st.Bsize)
		usedBytes := totalBytes - (st.Bfree * uint64(st.Bsize))
		sdTotalGB = int(totalBytes / (1024 * 1024 * 1024))
		sdUsedGB = int(usedBytes / (1024 * 1024 * 1024))
		denom := usedBytes + availBytes
		if denom > 0 {
			sdUsedPct = int((usedBytes * 100) / denom)
		}
	}
	return
}
