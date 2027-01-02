//go:build !windows

package winget

func listRunningProcessNames() ([]string, error) {
	return nil, nil
}
