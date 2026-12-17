package windowsupdate

import "testing"

func TestEvaluatePreflight_MeteredNetwork(t *testing.T) {
	f := EvaluatePreflight(PreflightInput{
		ServiceState:      "running",
		FreeDiskBytes:     10 << 30,
		RequiredDiskBytes: 1 << 30,
		MeteredNetwork:    true,
		BlockOnMetered:    true,
	})
	if f == nil || f.Code != PreflightCodeMeteredNetwork {
		t.Fatalf("expected preflight code %q, got %#v", PreflightCodeMeteredNetwork, f)
	}

	// Quando BlockOnMetered=false (ex.: comando manual do admin), não bloqueia.
	fWarnOnly := EvaluatePreflight(PreflightInput{
		ServiceState:      "running",
		FreeDiskBytes:     10 << 30,
		RequiredDiskBytes: 1 << 30,
		MeteredNetwork:    true,
		BlockOnMetered:    false,
	})
	if fWarnOnly != nil {
		t.Fatalf("expected nil failure when BlockOnMetered=false, got %#v", fWarnOnly)
	}
}
