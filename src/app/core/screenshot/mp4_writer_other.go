//go:build !windows

package screenshot

import (
	"fmt"
	"time"
)

type mp4VideoWriter struct{}

func newMP4VideoWriter(_, _, _, _ int) (*mp4VideoWriter, error) {
	return nil, fmt.Errorf("gravacao MP4 nativa disponivel apenas no Windows")
}

func (w *mp4VideoWriter) WriteBGRA(_ []byte, _ int, _, _ time.Duration) error {
	return fmt.Errorf("mp4 writer indisponivel")
}

func (w *mp4VideoWriter) CurrentSizeBytes() int64 {
	return 0
}

func (w *mp4VideoWriter) FinalizeToFile() (string, int64, error) {
	return "", 0, fmt.Errorf("mp4 writer indisponivel")
}

func (w *mp4VideoWriter) Finalize() ([]byte, error) {
	return nil, fmt.Errorf("mp4 writer indisponivel")
}

func (w *mp4VideoWriter) Abort() {}
