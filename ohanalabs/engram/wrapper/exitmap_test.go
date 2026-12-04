package wrapper

import "testing"

// The §3.2 exit-map table (P6 test "wrapper exit-map table test"): every ripwire exit code, and that nothing unknown
// is ever read as success.
func TestMapExitTable(t *testing.T) {
	cases := []struct {
		code, exit int
		effect     string
	}{
		{0, 0, "claims"},
		{1, 1, "refused"}, // owner 2026-12-04: the refusal's record must survive (exit 1 = partial, artifacts collected)
		{2, 0, "unknowns:gate"},
		{3, 1, "unknowns:truncated"},
		{4, 0, "unknowns:test-obligation"},
		{5, 1, "unknowns:memory_stop"},
		{6, 2, "failed"},
		{-1, 2, "failed"}, // a signal
		{137, 2, "failed"},
	}
	for _, c := range cases {
		got := MapExit(c.code)
		if got.WrapperExit != c.exit || got.Effect != c.effect {
			t.Errorf("ripwire exit %d: got (%d, %q), want (%d, %q)", c.code, got.WrapperExit, got.Effect, c.exit, c.effect)
		}
		if (got.Effect == "claims") != (got.Warning == "") {
			t.Errorf("ripwire exit %d: a warning iff the answer is not plain claims (got %q)", c.code, got.Warning)
		}
	}
}
