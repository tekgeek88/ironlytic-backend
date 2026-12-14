package exercisename

import "testing"

func TestKey(t *testing.T) {
	for _, name := range []string{" Dumbbell Bench Press ", "DUMBBELL  BENCH—PRESS", "Dumbbell.Bench/Press", "Ｄｕｍｂｂｅｌｌ Bench Press"} {
		if got := Key(name); got != "dumbbellbenchpress" {
			t.Errorf("Key(%q)=%q", name, got)
		}
	}
	if Key("Dumbbell Bench Press (Incline)") == Key("Dumbbell Bench Press") {
		t.Fatal("distinct variation matched")
	}
	if Key("Élévation") != Key("E\u0301le\u0301vation") {
		t.Fatal("canonical Unicode variants differ")
	}
	if Key("ΟΣ") != "οσ" || Key("ος") != Key("οσ") {
		t.Fatal("contextual Unicode lowercase must match browser normalization")
	}
	if Key("---") != "" {
		t.Fatal("punctuation-only name is not empty")
	}
}
