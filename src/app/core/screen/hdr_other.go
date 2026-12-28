//go:build !windows

package screen

import "fmt"

// AdvancedColorInfo descreve o estado de HDR/Advanced Color (stub não-Windows).
type AdvancedColorInfo struct {
	Supported             bool
	IsHDR                 bool
	ColorSpace            uint32
	ColorSpaceName        string
	BitsPerColor          uint32
	MaxLuminance          float64
	MinLuminance          float64
	MaxFullFrameLuminance float64
	SDRWhiteLevel         uint32
}

// DetectAdvancedColor não é suportado fora do Windows.
func DetectAdvancedColor(_ int) (*AdvancedColorInfo, error) {
	return &AdvancedColorInfo{Supported: false, IsHDR: false}, fmt.Errorf("HDR detection não suportado nesta plataforma")
}
