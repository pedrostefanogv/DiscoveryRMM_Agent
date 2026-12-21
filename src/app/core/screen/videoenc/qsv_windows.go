//go:build windows

package videoenc

import "fmt"

// newQSVEncoder delega diretamente ao Media Foundation HW MFT (mf-hw-qsv) sem
// carregar/descarregar libvpl.dll/libmfxhw64.dll a cada NewEncoder().
func newQSVEncoder(_ Config) (VideoEncoder, error) {
	return nil, fmt.Errorf("qsv delegado ao mf-hw-qsv")
}
