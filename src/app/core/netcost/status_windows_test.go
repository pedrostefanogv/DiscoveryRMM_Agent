//go:build windows

package netcost

import "testing"

func TestReadRawCostOS_Smoke(t *testing.T) {
	raw, ok := readRawCostOS()
	t.Logf("readRawCostOS: raw=0x%x ok=%v", raw, ok)
	if ok {
		st := MapRawCost(raw)
		if st.CostType == "" {
			t.Fatalf("expected non-empty CostType for known raw cost 0x%x", raw)
		}
	}
}
