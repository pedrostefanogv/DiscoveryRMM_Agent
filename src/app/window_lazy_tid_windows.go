//go:build windows

package app

import "golang.org/x/sys/windows"

func osThreadID() uint32 {
	return windows.GetCurrentThreadId()
}
