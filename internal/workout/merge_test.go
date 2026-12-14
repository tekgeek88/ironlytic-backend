package workout

import "testing"

func TestExerciseMergeLoadLabels(t *testing.T) {
	for _, tc := range []struct {
		source, destination string
		match               bool
	}{
		{" LB \t per  Hand", "lb per hand", true},
		{"", "", true},
		{"lb", "lb per hand", false},
		{"lb total", "lb per hand", false},
		{"kg per hand", "lb per hand", false},
		{"lb / side", "lb side", false},
	} {
		if got := sameLoadLabel(tc.source, tc.destination); got != tc.match {
			t.Errorf("labels %q and %q matched = %v", tc.source, tc.destination, got)
		}
	}
}
