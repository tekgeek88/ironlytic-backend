package workout

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
)

// PlannerEquipmentSQL is also the allowlist for saved and imported equipment.
const PlannerEquipmentSQL = `SELECT DISTINCT item FROM exercise_catalog e
 CROSS JOIN LATERAL jsonb_array_elements(e.equipment_options) o(option)
 CROSS JOIN LATERAL jsonb_array_elements_text(o.option) i(item)
 WHERE e.owner_id IS NULL AND NOT e.archived ORDER BY item`

// TrainingPreferences stores account defaults, separately from the permission
// to use workout history. Absence of a field leaves the corresponding choice open.
type TrainingPreferences struct {
	Goal                string   `json:"goal,omitempty"`
	Experience          string   `json:"experience,omitempty"`
	DaysPerWeek         int      `json:"daysPerWeek,omitempty"`
	Minutes             int      `json:"minutes,omitempty"`
	Location            string   `json:"location,omitempty"`
	Equipment           []string `json:"equipment,omitempty"`
	DumbbellIncrementLb float64  `json:"dumbbellIncrementLb,omitempty"`
	PreferredExercises  []string `json:"preferredExercises,omitempty"`
	AvoidExercises      []string `json:"avoidExercises,omitempty"`
	Progression         string   `json:"progression,omitempty"`
}

func (p TrainingPreferences) Empty() bool {
	return p.Goal == "" && p.Experience == "" && p.DaysPerWeek == 0 &&
		p.Minutes == 0 && p.Location == "" && len(p.Equipment) == 0 &&
		p.DumbbellIncrementLb == 0 && len(p.PreferredExercises)+len(p.AvoidExercises) == 0 && p.Progression == ""
}

// Revision detects edits across devices, including exercise merges. List order
// carries no meaning, so use the same canonical order for inputs and reads.
func (p TrainingPreferences) Revision() string {
	data, _ := json.Marshal(p)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type trainingPreferencesView struct {
	TrainingPreferences
	Revision string `json:"revision"`
}

func registerTrainingPreferences(route func(string, string, action)) {
	route("GET", "/training-preferences", func(_ *gin.Context, r request) (any, error) {
		p, err := r.trainingPreferences()
		return trainingPreferencesView{p, p.Revision()}, err
	})
	route("PUT", "/training-preferences", saveTrainingPreferences)
}

func (r request) trainingPreferences() (TrainingPreferences, error) {
	return LoadTrainingPreferences(r.ctx, r.tx, r.owner)
}

// LoadTrainingPreferences runs inside an existing owner-scoped transaction.
func LoadTrainingPreferences(ctx context.Context, tx pgx.Tx, owner uuid.UUID) (TrainingPreferences, error) {
	var p TrainingPreferences
	err := tx.QueryRow(ctx, `SELECT coalesce(goal,''),coalesce(experience,''),coalesce(days_per_week,0),coalesce(minutes,0),
        coalesce(location,''),equipment,coalesce(dumbbell_increment_lb,0),coalesce(progression,''),
        ARRAY(SELECT exercise_slug FROM training_exercise_choices WHERE owner_id=$1 AND NOT avoid ORDER BY exercise_slug COLLATE "C"),
        ARRAY(SELECT exercise_slug FROM training_exercise_choices WHERE owner_id=$1 AND avoid ORDER BY exercise_slug COLLATE "C")
        FROM training_preferences WHERE owner_id=$1`, owner).Scan(&p.Goal, &p.Experience, &p.DaysPerWeek, &p.Minutes,
		&p.Location, &p.Equipment, &p.DumbbellIncrementLb, &p.Progression, &p.PreferredExercises, &p.AvoidExercises)
	if errors.Is(err, pgx.ErrNoRows) {
		return TrainingPreferences{}, nil
	}
	return p, err
}

const maxTrainingPreferencesBytes = 64 << 10

// DecodeTrainingPreferences uses the same validation for an upload and an edit.
// A supplied zero is invalid. Clients clear an optional field by omitting it.
func DecodeTrainingPreferences(raw []byte) (TrainingPreferences, string, error) {
	var input *struct {
		trainingPreferencesView
		DaysPerWeek         *int     `json:"daysPerWeek"`
		Minutes             *int     `json:"minutes"`
		DumbbellIncrementLb *float64 `json:"dumbbellIncrementLb"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > maxTrainingPreferencesBytes || decoder.Decode(&input) != nil || input == nil || decoder.Decode(new(any)) != io.EOF {
		return TrainingPreferences{}, "", invalid("Check your training preferences.")
	}
	p := input.TrainingPreferences
	if !slices.Contains([]string{"", "strength", "muscle", "endurance", "fitness"}, p.Goal) ||
		!slices.Contains([]string{"", "beginner", "intermediate", "advanced"}, p.Experience) ||
		!slices.Contains([]string{"", "home", "gym", "both"}, p.Location) ||
		!slices.Contains([]string{"", "standard", "conservative"}, p.Progression) {
		return p, "", invalid("Choose a listed goal, experience level, location or progression.")
	}
	if input.DaysPerWeek != nil {
		p.DaysPerWeek = *input.DaysPerWeek
		if p.DaysPerWeek < 1 || p.DaysPerWeek > 7 {
			return p, "", invalid("Choose 1 to 7 training days per week.")
		}
	}
	if input.Minutes != nil {
		p.Minutes = *input.Minutes
		if p.Minutes < 5 || p.Minutes > 180 {
			return p, "", invalid("Choose 5 to 180 minutes.")
		}
	}
	if input.DumbbellIncrementLb != nil {
		p.DumbbellIncrementLb = *input.DumbbellIncrementLb
		if p.DumbbellIncrementLb < 0.01 || p.DumbbellIncrementLb > 100 {
			return p, "", invalid("Choose a dumbbell increment between 0.01 and 100 lb or the equivalent in kg.")
		}
	}
	if !validChoices(p.Equipment) || !validChoices(p.PreferredExercises) || !validChoices(p.AvoidExercises) {
		return p, "", invalid("Choose up to 100 different items per list.")
	}
	for _, slug := range p.AvoidExercises {
		if _, ok := slices.BinarySearch(p.PreferredExercises, slug); ok {
			return p, "", invalid("An exercise cannot be both preferred and avoided.")
		}
	}
	return p, input.Revision, nil
}

func validChoices(items []string) bool {
	if len(items) > 100 {
		return false
	}
	slices.Sort(items)
	for i, name := range items {
		if name == "" || len(name) > 128 || strings.ContainsRune(name, 0) || (i > 0 && name == items[i-1]) {
			return false
		}
	}
	return true
}

func ValidTrainingEquipment(ctx context.Context, tx pgx.Tx, items []string) (bool, error) {
	if len(items) == 0 {
		return true, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT $1::text[] <@ ARRAY(`+PlannerEquipmentSQL+`)`, items).Scan(&ok)
	return ok, err
}

func saveTrainingPreferences(c *gin.Context, r request) (any, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxTrainingPreferencesBytes))
	if err != nil {
		return nil, invalid("Check your training preferences.")
	}
	p, revision, err := DecodeTrainingPreferences(raw)
	if err != nil {
		return nil, err
	}
	if err = r.lockCatalog(); err != nil {
		return nil, err
	}
	if revision != "" {
		current, err := r.trainingPreferences()
		if err != nil {
			return nil, err
		}
		latest := current.Revision()
		if p.Revision() == latest {
			return trainingPreferencesView{current, latest}, nil
		}
		if revision != latest {
			return nil, problem{409, "training_preferences_changed", "Training preferences changed on another device. Reload them before saving."}
		}
	}
	if ok, err := ValidTrainingEquipment(r.ctx, r.tx, p.Equipment); err != nil {
		return nil, err
	} else if !ok {
		return nil, invalid("Choose equipment from the list.")
	}
	slugs := slices.Concat(p.PreferredExercises, p.AvoidExercises)
	if len(slugs) > 0 {
		var count int
		err = r.tx.QueryRow(r.ctx, `SELECT count(*) FROM exercise_catalog WHERE slug=ANY($2::text[])
            AND (owner_id IS NULL OR owner_id=$1) AND merged_into IS NULL`, r.owner, slugs).Scan(&count)
		if err != nil {
			return nil, err
		}
		if count != len(slugs) {
			return nil, invalid("Choose exercises from your library.")
		}
	}
	// Full replacement under the catalog lock. Deleting the parent removes
	// its choices in the same transaction. A PUT containing {} clears both.
	var batch pgx.Batch
	batch.Queue("DELETE FROM training_preferences WHERE owner_id=$1", r.owner)
	if !p.Empty() {
		p.QueueInsert(&batch, r.owner)
	}
	return trainingPreferencesView{p, p.Revision()}, r.tx.SendBatch(r.ctx, &batch).Close()
}

// QueueInsert also allows imports to add remapped choices after their private
// exercises have been inserted. A conflicting destination is never overwritten.
func (p TrainingPreferences) QueueInsert(batch *pgx.Batch, owner uuid.UUID) {
	batch.Queue(`INSERT INTO training_preferences
        (owner_id,goal,experience,days_per_week,minutes,location,equipment,dumbbell_increment_lb,progression)
        VALUES ($1,NULLIF($2,''),NULLIF($3,''),NULLIF($4::smallint,0),NULLIF($5::smallint,0),NULLIF($6,''),
        COALESCE($7::text[],'{}'),NULLIF($8::double precision,0),NULLIF($9,''))`, owner, p.Goal, p.Experience,
		p.DaysPerWeek, p.Minutes, p.Location, p.Equipment, p.DumbbellIncrementLb, p.Progression)
	if len(p.PreferredExercises)+len(p.AvoidExercises) > 0 {
		batch.Queue(`INSERT INTO training_exercise_choices(owner_id,exercise_slug,avoid)
            SELECT $1::uuid,unnest($2::text[]),false UNION ALL SELECT $1::uuid,unnest($3::text[]),true`,
			owner, p.PreferredExercises, p.AvoidExercises)
	}
}
