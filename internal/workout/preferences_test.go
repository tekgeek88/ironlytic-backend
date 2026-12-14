package workout

import (
	"slices"
	"strings"
	"testing"
)

func TestPreferenceAliases(t *testing.T) {
	clean, err := CleanAliases([]string{"  DB press ", "DB PRESS", "卧推", "卧推", "Bench (flat)"})
	if err != nil || !slices.Equal(clean, []string{"DB press", "卧推", "Bench (flat)"}) {
		t.Fatalf("cleaned aliases: %q %v", clean, err)
	}
	for _, in := range [][]string{{"  "}, {"bad\x00alias"}, {strings.Repeat("界", 61)}, strings.Fields("a b c d e f g h i j k l m")} {
		if _, err := CleanAliases(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	if _, err := CleanAliases([]string{strings.Repeat("界", 60)}); err != nil {
		t.Error(err)
	}
}

func TestWorkoutFeedback(t *testing.T) {
	rating := "just_right"
	bad := "heavy"
	if !ValidWorkoutReview(nil, "") || !ValidWorkoutReview(&rating, strings.Repeat("界", 1000)) ||
		ValidWorkoutReview(&bad, "") || ValidWorkoutReview(nil, "bad\x00note") || ValidWorkoutReview(nil, strings.Repeat("x", 1001)) {
		t.Fatal("invalid workout feedback validation")
	}
}
