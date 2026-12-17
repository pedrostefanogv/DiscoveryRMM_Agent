//go:build !windows

package netcost

func readRawCostOS() (uint32, bool) {
	return 0, false
}
