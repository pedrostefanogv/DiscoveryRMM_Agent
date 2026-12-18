//go:build windows

package remotesession

import (
	"encoding/json"
	"math"
	"testing"
)

// TestInputEventWheelDeltaFracionario: o browser manda e.deltaY como FLOAT
// (ex.: -53.7). Com DeltaY int o Unmarshal canônico falhava a cada wheel e
// caía no parser legado. Agora decodifica no contrato tipado.
func TestInputEventWheelDeltaFracionario(t *testing.T) {
	raw := []byte(`{"version":1,"type":"wheel","x":10,"y":20,"deltaX":0,"deltaY":-53.7}`)
	var evt InputEvent
	if err := json.Unmarshal(raw, &evt); err != nil {
		t.Fatalf("wheel com deltaY fracionário deve decodificar no contrato tipado: %v", err)
	}
	if got := wheelDeltaToInt16(evt.DeltaY); got != -54 {
		t.Fatalf("wheelDeltaToInt16(-53.7) = %d, esperado -54", got)
	}
}

// TestWheelDeltaToInt16: arredonda e faz clamp — o cast direto podia dar a
// volta (ex.: 40000 → -25536) e inverter o sentido do scroll.
func TestWheelDeltaToInt16(t *testing.T) {
	cases := []struct {
		in   float64
		want int16
	}{
		{0, 0}, {1.4, 1}, {-1.4, -1}, {120, 120}, {-120, -120},
		{40000, math.MaxInt16}, {-40000, math.MinInt16},
	}
	for _, tc := range cases {
		if got := wheelDeltaToInt16(tc.in); got != tc.want {
			t.Fatalf("wheelDeltaToInt16(%v) = %d, esperado %d", tc.in, got, tc.want)
		}
	}
}
