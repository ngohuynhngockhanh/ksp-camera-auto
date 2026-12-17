//go:build !unix

package bidahub

func readAgentDiskStats(_ string) (sdTotalGB, sdUsedGB, sdUsedPct int) {
	return 0, 0, 0
}
