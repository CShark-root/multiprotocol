package warp

import "testing"

func TestValidateWARP(t *testing.T) {
	for _, v := range []string{"on", "plus", "off", "", "unknown"} {
		if ((Trace{Warp: v}).validateWARP() == nil) != (v == "on" || v == "plus") {
			t.Error(v)
		}
	}
}
