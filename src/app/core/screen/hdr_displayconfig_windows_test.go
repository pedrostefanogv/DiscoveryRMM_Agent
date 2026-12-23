//go:build windows

package screen

import (
	"testing"
	"unsafe"
)

// O layout destes structs precisa bater com o Windows SDK: os campos são
// lidos por QueryDisplayConfig/DisplayConfigGetDeviceInfo, que não validam nomes.
func TestDisplayConfigStructLayout(t *testing.T) {
	cases := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"DEVICE_INFO_HEADER", unsafe.Sizeof(displayConfigDeviceInfoHeader{}), 20},
		{"PATH_SOURCE_INFO", unsafe.Sizeof(displayConfigPathSourceInfo{}), 20},
		{"PATH_TARGET_INFO", unsafe.Sizeof(displayConfigPathTargetInfo{}), 48},
		{"PATH_INFO", unsafe.Sizeof(displayConfigPathInfo{}), 72},
		{"SOURCE_DEVICE_NAME", unsafe.Sizeof(displayConfigSourceDeviceName{}), 84},
		{"SDR_WHITE_LEVEL", unsafe.Sizeof(displayConfigSDRWhiteLevel{}), 24},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("sizeof(%s) = %d, Windows SDK espera %d", c.name, c.got, c.want)
		}
	}
	if got := unsafe.Offsetof(displayConfigPathInfo{}.TargetInfo); got != 20 {
		t.Errorf("offset TargetInfo = %d, esperado 20", got)
	}
	if got := unsafe.Offsetof(displayConfigSDRWhiteLevel{}.SDRWhiteLevel); got != 20 {
		t.Errorf("offset SDRWhiteLevel = %d, esperado 20", got)
	}
}
