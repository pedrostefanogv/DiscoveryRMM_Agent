//go:build windows

package videoenc

import "fmt"

// newAMFEncoder delega diretamente ao Media Foundation HW MFT (mf-hw-amf) sem
// carregar/descarregar amfrt64.dll a cada NewEncoder().
func newAMFEncoder(_ Config) (VideoEncoder, error) {
	return nil, fmt.Errorf("amf delegado ao mf-hw-amf")
}
