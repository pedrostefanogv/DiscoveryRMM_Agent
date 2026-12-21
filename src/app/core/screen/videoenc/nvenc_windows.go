//go:build windows

package videoenc

import "fmt"

// newNVENCEncoder delega diretamente ao Media Foundation HW MFT D3D11 (mf-hw-nvenc),
// que compartilha o mesmo bloco NVENC sem carregar/descarregar nvEncodeAPI64.dll
// a cada NewEncoder().
func newNVENCEncoder(_ Config) (VideoEncoder, error) {
	return nil, fmt.Errorf("nvenc delegado ao mf-hw-nvenc")
}
