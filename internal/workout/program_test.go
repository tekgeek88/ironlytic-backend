package workout

import (
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestProgramFingerprint(t *testing.T) {
	a := programRoutine{uuid.Must(uuid.NewV4()), "  Push  ", []routineExercise{{Slug: "push-up"}}}
	b := programRoutine{uuid.Must(uuid.NewV4()), "Pull", []routineExercise{{Slug: "hammer-curl"}}}
	valid := []programRoutine{a, b}
	original, err := programFingerprint(valid)
	if err != nil || valid[0].Name != "Push" {
		t.Fatalf("failed to normalize: %+v %v", valid, err)
	}
	for _, batch := range [][]programRoutine{nil, {a}, {a, a}, {a, b, a, b, a, b, a, b}, {a, {}}, {a, {ID: b.ID, Name: b.Name}}} {
		if _, err = programFingerprint(batch); err == nil {
			t.Fatalf("accepted invalid program: %+v", batch)
		}
	}
	if retry, err := programFingerprint(valid); err != nil || retry != original {
		t.Fatal("trimmed retry changed the save")
	}
	if reordered, err := programFingerprint([]programRoutine{b, a}); err != nil || reordered == original {
		t.Fatal("order missing from retry check")
	}
	valid[1].Exercises[0].Targets = []routineTarget{{Kind: "warmup"}}
	if changed, err := programFingerprint(valid); err != nil || changed == original {
		t.Fatal("set edits missing from retry check")
	}
}
