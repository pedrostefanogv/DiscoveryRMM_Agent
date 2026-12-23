//go:build windows

package videoenc

import (
	"os"
	"testing"
	"time"
)

func TestRateSweep_OpenH264Targets(t *testing.T) {
	if os.Getenv("DISCOVERY_RATE_PROBE") != "1" {
		t.Skip("sweep opt-in")
	}
	_ = downloadOpenH264ForProbe(t)
	const w, h = 1400, 1050
	frame := make([]byte, w*h*4)
	for _, target := range []int{3000, 3528, 4410, 5292, 6221, 7000, 8000, 9331} {
		enc, err := NewEncoder(Config{Codec: CodecH264, Width: w, Height: h, FPS: 30, BitrateKbps: target, LowLatency: true}, SelectOptions{Mode: "h264", HardwareEncodeEnabled: false, OpenH264FallbackEnabled: true})
		if err != nil {
			t.Fatal(err)
		}
		enc.ForceKeyframe()
		sumP, nP, keys := 0, 0, 0
		for i := 0; i < 90; i++ {
			fillRateProbeFrame(frame, w, h, i)
			pts := time.Duration(i) * 33 * time.Millisecond
			if i%3 == 0 {
				pts += 80 * time.Millisecond
			}
			s, e := enc.EncodeBGRA(frame, w*4, pts)
			if e != nil {
				t.Fatal(e)
			}
			if s == nil || len(s.Data) == 0 {
				continue
			}
			if s.IsKeyframe {
				keys++
				continue
			}
			if i >= 30 {
				sumP += len(s.Data)
				nP++
			}
		}
		_ = enc.Close()
		if nP == 0 {
			t.Fatalf("sem P frames em %d", target)
		}
		t.Logf("target=%d P_avg=%d bytes keys=%d", target, sumP/nP, keys)
	}
}
