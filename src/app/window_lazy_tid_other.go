//go:build !windows

package app

func osThreadID() uint32 {
	return 0
}
