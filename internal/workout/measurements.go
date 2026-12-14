package workout

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"unicode/utf8"
)

// API measurements are canonical; unit preferences only affect display and input.
type measurements struct {
	WeightLb    *float64 `json:"weightLb,omitempty"`
	Reps        *int     `json:"reps,omitempty"`
	DurationSec *int     `json:"durationSec,omitempty"`
	DistanceM   *float64 `json:"distanceM,omitempty"`
	Side        *string  `json:"side,omitempty"`
	RepMin      *int     `json:"repMin,omitempty"`
	RepMax      *int     `json:"repMax,omitempty"`
}

func (m measurements) validFor(trackingType string, supportsSide, requireActual bool) bool {
	if m.Side != nil && (!supportsSide || (*m.Side != "left" && *m.Side != "right")) {
		return false
	}
	if m.WeightLb != nil && (*m.WeightLb < 0 || *m.WeightLb > 9999.99 || math.IsNaN(*m.WeightLb)) {
		return false
	}
	if m.Reps != nil && (*m.Reps < 1 || *m.Reps > 999) {
		return false
	}
	if m.RepMin != nil || m.RepMax != nil {
		if requireActual || m.Reps != nil || (trackingType != "weight_reps" && trackingType != "reps") {
			return false
		}
		if m.RepMin == nil || m.RepMax == nil || *m.RepMin < 1 || *m.RepMin > *m.RepMax || *m.RepMax > 999 {
			return false
		}
	}
	if m.DurationSec != nil && (*m.DurationSec < 1 || *m.DurationSec > math.MaxInt32) {
		return false
	}
	if m.DistanceM != nil && (*m.DistanceM < 0.01 || *m.DistanceM > 9999999999.99 || math.IsNaN(*m.DistanceM)) {
		return false
	}

	switch trackingType {
	case "weight_reps":
		return m.DurationSec == nil && m.DistanceM == nil && (!requireActual || (m.WeightLb != nil && m.Reps != nil))
	case "reps":
		return m.WeightLb == nil && m.DurationSec == nil && m.DistanceM == nil && (!requireActual || m.Reps != nil)
	case "duration":
		return m.WeightLb == nil && m.Reps == nil && m.DistanceM == nil && (!requireActual || m.DurationSec != nil)
	case "cardio":
		return m.WeightLb == nil && m.Reps == nil && (!requireActual || m.DurationSec != nil)
	default:
		return false
	}
}

// ValidWorkoutReview validates optional end-of-workout feedback on save and import.
func ValidWorkoutReview(effort *string, note string) bool {
	return ValidEffort(effort) && utf8.RuneCountInString(note) <= 1000 && !strings.ContainsRune(note, 0)
}

// ValidEffort accepts an unrated set or workout or one of the three ratings.
func ValidEffort(effort *string) bool {
	return effort == nil || *effort == "easy" || *effort == "just_right" || *effort == "hard"
}

// ValidBackupSet checks exported measurements against the same rules as the workout editor.
func ValidBackupSet(data []byte, tracking string, supportsSide, actual bool) bool {
	return validBackupTarget(data, tracking, supportsSide, actual, false)
}

// Only a session snapshot can contain a reviewed target.
func ValidBackupWorkoutTarget(data []byte, tracking string, supportsSide bool) bool {
	return validBackupTarget(data, tracking, supportsSide, false, true)
}

func validBackupTarget(data []byte, tracking string, supportsSide, actual, session bool) bool {
	var t routineTarget
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&t) != nil || (t.Kind != "normal" && t.Kind != "warmup") {
		return false
	}
	if t.Reviewed && (!session || t.Kind != "normal" || tracking != "weight_reps" || t.WeightLb == nil) {
		return false
	}
	return (t.RestSec == nil || (*t.RestSec >= 0 && *t.RestSec <= 3600)) && t.validFor(tracking, supportsSide, actual)
}
