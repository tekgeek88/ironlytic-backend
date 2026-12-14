package workout

import (
	"math"
	"slices"
	"testing"
)

func TestRecommendationEvidence(t *testing.T) {
	low, high := 8, 12
	target := routineTarget{Kind: "normal", measurements: measurements{RepMin: &low, RepMax: &high}}
	base := recommendation{Side: "unspecified", targets: []routineTarget{target, target, target}}
	visit := func(reps ...int) workingVisit {
		v := workingVisit{Complete: true}
		for _, n := range reps {
			v.Sets = append(v.Sets, workingSet{WeightLb: 20, Reps: n, Effort: "easy"})
		}
		return v
	}
	top := visit(12, 12, 12)
	same := visit(12, 12, 12)
	same.Sets[2].Effort = "just_right"
	uneven := visit(12, 12, 12)
	uneven.Sets[0].WeightLb = 15
	hard := visit(10, 9, 8)
	hard.Sets[2].Effort = "hard"
	unrated := visit(12, 12, 12)
	unrated.Sets[0].Effort = ""
	incomplete := top
	incomplete.Complete = false
	for _, tc := range []struct {
		name         string
		history      []workingVisit
		conservative bool
		action       string
		reps         []int
	}{
		{"no history", nil, false, "", nil},
		{"incomplete despite extras", []workingVisit{incomplete, top}, false, "", nil},
		{"broken streak", []workingVisit{top, incomplete}, false, "hold", nil},
		{"too few sets", []workingVisit{visit(11, 10)}, false, "", nil},
		{"too many sets", []workingVisit{visit(12, 12, 12, 12)}, false, "", nil},
		{"one more on lowest", []workingVisit{visit(10, 9, 8)}, false, "reps", []int{10, 9, 9}},
		{"one extra rep total", []workingVisit{visit(11, 11, 11)}, false, "reps", []int{12, 11, 11}},
		{"do not exceed range", []workingVisit{visit(13, 10, 10)}, false, "", nil},
		{"missed minimum", []workingVisit{visit(12, 11, 7)}, false, "", nil},
		{"hard", []workingVisit{hard}, false, "hold", nil},
		{"unrated", []workingVisit{unrated}, false, "", nil},
		{"prior unrated", []workingVisit{top, unrated}, false, "hold", nil},
		{"one complete visit", []workingVisit{top}, false, "hold", nil},
		{"mixed latest weights", []workingVisit{uneven, top}, false, "", nil},
		{"mixed prior weights", []workingVisit{top, uneven}, false, "hold", nil},
		{"two consecutive", []workingVisit{same, top}, false, "weight", nil},
		{"prior shortfall", []workingVisit{same, visit(12, 12, 11)}, false, "hold", nil},
		{"prior just right", []workingVisit{top, same}, true, "hold", nil},
		{"latest just right", []workingVisit{same, top}, true, "hold", nil},
		{"conservative all easy", []workingVisit{top, top}, true, "weight", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := recommend(base, "horizontal-press", tc.conservative, tc.history)
			if ok != (tc.action != "") || (ok && (got.Action != tc.action || !slices.Equal(got.NextReps, tc.reps) || got.Reason == "")) {
				t.Fatalf("got %+v (%v)", got, ok)
			}
		})
	}
	for _, change := range []func(*routineTarget){
		func(t *routineTarget) { planned := 30.; t.WeightLb = &planned },
		func(t *routineTarget) { min := 6; t.RepMin = &min },
		func(t *routineTarget) { t.Kind = "warmup" },
		func(t *routineTarget) { t.RepMin, t.RepMax = nil, nil },
	} {
		alternate := base
		alternate.targets = slices.Clone(base.targets)
		change(&alternate.targets[1])
		if _, ok := recommend(alternate, "", false, []workingVisit{top, top}); ok {
			t.Error("suggestion would alter a different prescription")
		}
	}
}

func TestRecommendationLimits(t *testing.T) {
	reps := 8
	base := recommendation{Side: "unspecified", targets: []routineTarget{{Kind: "normal", measurements: measurements{Reps: &reps}}}}
	visit := workingVisit{Complete: true, Sets: []workingSet{{WeightLb: 20, Reps: 8, Effort: "easy"}}}
	for _, tc := range []struct {
		movement string
		cautious bool
		max      float64
	}{
		{"horizontal-press", false, 22}, {"horizontal-press", true, 21},
		{"reverse-fly", false, 21}, {"reverse-fly", true, 20.5}, {"", false, 21},
	} {
		got, ok := recommend(base, tc.movement, tc.cautious, []workingVisit{visit, visit})
		if !ok || got.Action != "weight" || !got.validStep(tc.max) || got.validStep(tc.max+0.01) {
			t.Fatalf("limit for %+v: %+v", tc, got)
		}
		for _, bad := range []float64{0, -1, 19, 20, 20.001, 10001, math.NaN()} {
			if got.validStep(bad) {
				t.Errorf("accepted invalid weight %v", bad)
			}
		}
	}
	// 10 kg plus a 0.5 kg step within 5%, after both conversions to lb.
	kg := recommendation{unit: "kg", WeightLb: 22.05, MaxIncreasePercent: 5}
	if !kg.validStep(23.15) || kg.validStep(23.17) {
		t.Fatal("kg progression did not use the displayed unit")
	}
}

func TestSelectedTargets(t *testing.T) {
	left, right := "left", "right"
	minimum, maximum, rest := 8, 12, 30
	warmup := routineTarget{Kind: "warmup", measurements: measurements{Side: &left}}
	l := routineTarget{Kind: "normal", RestSec: &rest, measurements: measurements{Side: &left, RepMin: &minimum, RepMax: &maximum}}
	r := l
	r.Side = &right
	targets := []routineTarget{warmup, l, r, l, r}
	options := []recommendation{
		{ID: "L", Slug: "row", Action: "reps", Side: left, WeightLb: 15, NextReps: []int{10, 9}, targets: targets},
		{ID: "R", Slug: "row", Action: "weight", Side: right, WeightLb: 20, MaxIncreasePercent: 10, targets: targets},
		{ID: "H", Action: "hold"},
	}
	weight, excess := 22., 23.
	for _, bad := range [][]recommendationSelection{
		{{ID: "L"}, {ID: "L"}}, {{ID: "unknown"}}, {{ID: "H"}}, {{ID: "R"}},
		{{ID: "L", WeightLb: &weight}}, {{ID: "R", WeightLb: &excess}},
	} {
		if _, err := selectedTargets(options, bad); err == nil {
			t.Errorf("accepted invalid selection %+v", bad)
		}
	}
	adjusted, err := selectedTargets(options, []recommendationSelection{{ID: "L"}, {ID: "R", WeightLb: &weight}})
	if err != nil {
		t.Fatal(err)
	}
	got := adjusted["row"]
	if len(got) != 5 || got[0] != warmup || *got[1].Reps != 10 || *got[3].Reps != 9 ||
		got[1].RepMin != nil || got[1].RepMax != nil || got[1].RestSec != &rest || *got[1].WeightLb != 15 ||
		*got[2].WeightLb != weight || *got[4].WeightLb != weight || got[4].RepMax != &maximum ||
		!slices.Equal(targets, []routineTarget{warmup, l, r, l, r}) {
		t.Fatalf("targets changed unexpectedly: %+v", got)
	}
	for _, target := range got {
		if !target.validFor("weight_reps", true, false) {
			t.Errorf("invalid target %+v", target)
		}
	}
}

func TestReviewedTargetsStaySessionScopedInBackups(t *testing.T) {
	data := []byte(`{"kind":"normal","reviewed":true,"weightLb":20,"reps":12}`)
	if !ValidBackupWorkoutTarget(data, "weight_reps", false) ||
		ValidBackupSet(data, "weight_reps", false, false) ||
		ValidBackupSet(data, "weight_reps", false, true) {
		t.Fatal("reviewed targets belong only to the session snapshot")
	}
}
