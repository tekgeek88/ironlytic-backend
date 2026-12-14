package account

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofrs/uuid/v5"
	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

// These are the rows in a schemaVersion 2 account export. Owner IDs and account
// settings are intentionally absent: every write belongs to the current session.
type exercisePreference struct {
	Slug     string   `json:"exercise_slug"`
	Favorite bool     `json:"favorite"`
	Aliases  []string `json:"aliases"`
}
type backup struct {
	mergedExercises map[string]bool              // destination-only markers, never supplied by an export
	Training        *workout.TrainingPreferences `json:"trainingPreferences,omitempty"`

	Preferences      []exercisePreference `json:"exercisePreferences"`
	Version          int                  `json:"schemaVersion"`
	Categories       []category           `json:"categories"`
	Exercises        []exercise           `json:"exercises"`
	Routines         []routine            `json:"routines"`
	RoutineExercises []routineExercise    `json:"routineExercises"`
	Workouts         []session            `json:"workouts"`
	WorkoutExercises []sessionExercise    `json:"workoutExercises"`
	PlannedSets      []plannedSet         `json:"plannedSets"`
	Sets             []loggedSet          `json:"sets"`
	CompletedTargets []completion         `json:"completedTargets"`
}
type category struct {
	ID, Name string
	Archived bool
}
type exercise struct {
	Slug, Name string
	Category   string `json:"category_id"`
	Tracking   string `json:"tracking_type"`
	Load       string `json:"load_label"`
	Side       bool   `json:"supports_side"`
	Hint       string `json:"measurement_hint"`
	Archived   bool
}
type routine struct {
	ID, Name  string
	Position  int64
	Exercises []*routineExercise `json:"-"`
}
type routineExercise struct {
	Routine  string `json:"routine_id"`
	Slug     string `json:"exercise_slug"`
	Position int32
	Targets  []json.RawMessage
}
type session struct {
	Effort    *string `json:"effort"`
	Note      string  `json:"note"`
	ID, Title string
	Started   time.Time          `json:"started_at"`
	Ended     *time.Time         `json:"ended_at"`
	Day       string             `json:"local_day"`
	Zone      string             `json:"time_zone"`
	Routine   *string            `json:"routine_id"`
	Exercises []*sessionExercise `json:"-"`
}
type sessionRef struct {
	Workout string `json:"workout_id"`
	Slug    string `json:"exercise_slug"`
}
type sessionExercise struct {
	sessionRef
	Position int64
	Targets  []*plannedSet `json:"-"`
	Sets     []*loggedSet  `json:"-"`
}
type plannedSet struct {
	sessionRef
	ID           string
	Position     int32
	Prescription json.RawMessage
}
type loggedSet struct {
	sessionRef
	ID, Kind, Note string
	Effort         *string `json:"effort"`
	Position       int64
	Revision       int32
	Weight         *float64 `json:"weight_lb"`
	Reps           *int32
	Tracking       string   `json:"tracking_type"`
	Duration       *int32   `json:"duration_sec"`
	Distance       *float64 `json:"distance_m"`
	Side           *string
	Start          *time.Time  `json:"timed_started_at"`
	Logged         *time.Time  `json:"logged_at"`
	Rest           *int32      `json:"rest_before_sec"`
	Target         *plannedSet `json:"-"`
}
type completion struct {
	sessionRef
	Target string `json:"target_id"`
	Set    string `json:"set_id"`
}
type recordRef struct {
	sessionRef
	ID string
}

var badBackup = errors.New("The backup has invalid or missing records.")

func validID(s string) bool {
	id, err := uuid.FromString(s)
	return err == nil && id != uuid.Nil && id.String() == s
}
func validPrivate(s string) bool {
	return strings.HasPrefix(s, "private-") && validID(strings.TrimPrefix(s, "private-"))
}
func validName(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= 120 && !strings.ContainsRune(s, 0)
}

// Reject partial documents even if they happen to have a valid export version.
// A null collection is a valid empty section in older exports.
func decodeBackup(blob []byte) (*backup, error) {
	// Decode the envelope into a fixed set of raw sections. Untrusted arrays
	// are walked one row at a time so a small file of nulls or empty rows
	// cannot preallocate millions of training records.
	var envelope struct {
		TrainingPreferences, ExercisePreferences                                                                           json.RawMessage
		SchemaVersion                                                                                                      int
		Profile                                                                                                            json.RawMessage
		Categories, Exercises, Routines, RoutineExercises, Workouts, WorkoutExercises, PlannedSets, Sets, CompletedTargets json.RawMessage
	}
	if err := json.Unmarshal(blob, &envelope); err != nil {
		return nil, errors.New("Choose a valid Ironlytic JSON backup.")
	}
	if envelope.SchemaVersion != 2 {
		return nil, errors.New("Choose an Ironlytic schema version 2 backup.")
	}
	if len(envelope.Profile) == 0 || envelope.Profile[0] != '{' {
		return nil, errors.New("The backup is missing its profile.")
	}
	// Earlier schema 2 exports predate aliases and favorites.
	if len(envelope.ExercisePreferences) == 0 {
		envelope.ExercisePreferences = json.RawMessage("[]")
	}
	b := backup{Version: 2}
	// Older schema 2 files omit training defaults entirely.
	if len(envelope.TrainingPreferences) > 0 {
		prefs, _, err := workout.DecodeTrainingPreferences(envelope.TrainingPreferences)
		if err != nil {
			return nil, badBackup
		}
		if !prefs.Empty() {
			b.Training = &prefs
		}
	}
	budget := 50000
	sections := []struct {
		name   string
		raw    json.RawMessage
		target any
	}{
		{"exercisePreferences", envelope.ExercisePreferences, &b.Preferences},
		{"categories", envelope.Categories, &b.Categories}, {"exercises", envelope.Exercises, &b.Exercises},
		{"routines", envelope.Routines, &b.Routines}, {"routineExercises", envelope.RoutineExercises, &b.RoutineExercises},
		{"workouts", envelope.Workouts, &b.Workouts}, {"workoutExercises", envelope.WorkoutExercises, &b.WorkoutExercises},
		{"plannedSets", envelope.PlannedSets, &b.PlannedSets}, {"sets", envelope.Sets, &b.Sets}, {"completedTargets", envelope.CompletedTargets, &b.CompletedTargets},
	}
	for _, section := range sections {
		if len(section.raw) == 0 {
			return nil, fmt.Errorf("The backup is missing its %s section.", section.name)
		}
		if bytes.Equal(section.raw, []byte("null")) {
			continue
		}
		if err := checkRows(section.raw, &budget, section.name == "routineExercises"); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(section.raw, section.target); err != nil {
			return nil, badBackup
		}
	}
	latest := time.Now().Add(time.Minute)
	for _, w := range b.Workouts {
		if w.Started.After(latest) || w.Ended != nil && w.Ended.After(latest) {
			return nil, errors.New("A workout start or end time is in the future.")
		}
	}
	return &b, nil
}

// The byte limit applies to the HTTP upload. This separate work budget covers
// rows and embedded routine prescriptions, which can have very short encodings.
func checkRows(raw []byte, budget *int, containsTargets bool) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	first, err := dec.Token()
	if err != nil || first != json.Delim('[') {
		return badBackup
	}
	for dec.More() {
		*budget--
		if *budget < 0 {
			return errors.New("This backup exceeds the limit of 50,000 records and routine targets.")
		}
		var row json.RawMessage
		if err = dec.Decode(&row); err != nil || len(row) == 0 || row[0] != '{' {
			return badBackup
		}
		if containsTargets {
			var item struct{ Targets json.RawMessage }
			if err = json.Unmarshal(row, &item); err != nil {
				return badBackup
			}
			if err = checkRows(item.Targets, budget, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func storedInstant(t *time.Time) bool { return t == nil || t.Nanosecond()%1000 == 0 }
func storedDecimal(v *float64) bool {
	if v == nil {
		return true
	}
	return math.Round(*v*100)/100 == *v
}

func indexRows[T any, K comparable](rows []T, key func(*T) K) (map[K]*T, error) {
	m := make(map[K]*T, len(rows))
	for i := range rows {
		k := key(&rows[i])
		if _, dupe := m[k]; dupe {
			return nil, badBackup
		}
		m[k] = &rows[i]
	}
	return m, nil
}

func canonicalJSON(in json.RawMessage) (json.RawMessage, error) {
	var m map[string]any
	if err := json.Unmarshal(in, &m); err != nil || m == nil {
		return nil, badBackup
	}
	return json.Marshal(m)
}

// Connect the exported rows and validate every reference before matching or
// writing. References omitted by the exporter can only denote shared catalog entries.
func (b *backup) assemble(sharedCategories map[string]bool, sharedExercises map[string]exercise) error {
	categories, err := indexRows(b.Categories, func(c *category) string { return c.ID })
	if err != nil {
		return err
	}
	definitions := make(map[string]exercise, len(sharedExercises)+len(b.Exercises))
	for id, e := range sharedExercises {
		definitions[id] = e
	}
	for _, c := range b.Categories {
		if !validPrivate(c.ID) || !validName(c.Name) {
			return badBackup
		}
	}
	for _, e := range b.Exercises {
		if !validPrivate(e.Slug) || !validName(e.Name) || len(e.Hint) > 4000 || strings.ContainsRune(e.Hint, 0) || strings.ContainsRune(e.Load, 0) || utf8.RuneCountInString(e.Load) > 40 {
			return badBackup
		}
		if _, dup := definitions[e.Slug]; dup {
			return badBackup
		}
		if c := categories[e.Category]; c == nil && !sharedCategories[e.Category] || c != nil && c.Archived && !e.Archived {
			return errors.New("An exercise refers to an unavailable category.")
		}
		switch e.Tracking {
		case "weight_reps", "reps", "duration", "cardio":
		default:
			return badBackup
		}
		definitions[e.Slug] = e
	}
	if b.Training != nil {
		for _, slug := range slices.Concat(b.Training.PreferredExercises, b.Training.AvoidExercises) {
			if _, ok := definitions[slug]; !ok {
				return badBackup
			}
		}
	}
	if _, err := indexRows(b.Preferences, func(p *exercisePreference) string { return p.Slug }); err != nil {
		return err
	}
	for i := range b.Preferences {
		p := &b.Preferences[i]
		if _, ok := definitions[p.Slug]; !ok || p.Aliases == nil || len(p.Aliases) > 12 || (!p.Favorite && len(p.Aliases) == 0) {
			return badBackup
		}
		aliases, err := workout.CleanAliases(p.Aliases)
		if err != nil {
			return badBackup
		}
		p.Aliases = aliases
	}
	routines, err := indexRows(b.Routines, func(r *routine) string { return r.ID })
	if err != nil {
		return err
	}
	sessions, err := indexRows(b.Workouts, func(w *session) string { return w.ID })
	if err != nil {
		return err
	}
	exercises, err := indexRows(b.WorkoutExercises, func(x *sessionExercise) sessionRef { return x.sessionRef })
	if err != nil {
		return err
	}
	targets, err := indexRows(b.PlannedSets, func(t *plannedSet) recordRef { return recordRef{t.sessionRef, t.ID} })
	if err != nil {
		return err
	}
	sets, err := indexRows(b.Sets, func(s *loggedSet) recordRef { return recordRef{s.sessionRef, s.ID} })
	if err != nil {
		return err
	}
	for _, r := range b.Routines {
		if !validID(r.ID) || !validName(r.Name) || r.Position <= 0 {
			return badBackup
		}
	}
	for i := range b.RoutineExercises {
		x := &b.RoutineExercises[i]
		r := routines[x.Routine]
		e, ok := definitions[x.Slug]
		if r == nil || !ok || x.Position <= 0 || x.Targets == nil {
			return badBackup
		}
		for j, raw := range x.Targets {
			if !workout.ValidBackupSet(raw, e.Tracking, e.Side, false) {
				return errors.New("A routine contains an invalid target set.")
			}
			x.Targets[j], err = canonicalJSON(raw)
			if err != nil {
				return err
			}
		}
		r.Exercises = append(r.Exercises, x)
	}
	for _, r := range b.Routines {
		if len(r.Exercises) == 0 {
			return errors.New("A routine is missing its exercises.")
		}
		slices.SortFunc(r.Exercises, func(a, b *routineExercise) int { return cmp.Compare(a.Position, b.Position) })
		seen := map[string]bool{}
		for i, x := range r.Exercises {
			if seen[x.Slug] || i > 0 && r.Exercises[i-1].Position == x.Position {
				return badBackup
			}
			seen[x.Slug] = true
		}
	}
	locations := map[string]*time.Location{}
	active := false
	for i := range b.Workouts {
		w := &b.Workouts[i]
		if !validID(w.ID) || !validName(w.Title) || w.Started.IsZero() || w.Ended != nil && w.Ended.Before(w.Started) || w.Routine != nil && routines[*w.Routine] == nil {
			return badBackup
		}
		if !workout.ValidWorkoutReview(w.Effort, w.Note) || (w.Ended == nil && (w.Effort != nil || w.Note != "")) {
			return errors.New("A workout has invalid finish feedback.")
		}
		zone := locations[w.Zone]
		if zone == nil {
			var locationErr error
			zone, locationErr = time.LoadLocation(w.Zone)
			if locationErr != nil || w.Zone == "" {
				return errors.New("A workout has an unknown time zone.")
			}
			locations[w.Zone] = zone
		}
		if !storedInstant(&w.Started) || !storedInstant(w.Ended) || w.Started.In(zone).Format("2006-01-02") != w.Day {
			return errors.New("A workout contains an invalid local day or time zone.")
		}
		if w.Ended == nil {
			if active {
				return errors.New("The backup contains multiple active workouts.")
			}
			active = true
		}
		w.Started = w.Started.UTC()
		utc(w.Ended)
	}
	for i := range b.WorkoutExercises {
		x := &b.WorkoutExercises[i]
		w := sessions[x.Workout]
		if _, ok := definitions[x.Slug]; !ok || w == nil || x.Position <= 0 {
			return errors.New("A workout references an unavailable exercise.")
		}
		w.Exercises = append(w.Exercises, x)
	}
	for i := range b.PlannedSets {
		t := &b.PlannedSets[i]
		x := exercises[t.sessionRef]
		e := definitions[t.Slug]
		if x == nil || !validID(t.ID) || t.Position <= 0 || !workout.ValidBackupWorkoutTarget(t.Prescription, e.Tracking, e.Side) {
			return errors.New("A workout contains an invalid planned set.")
		}
		t.Prescription, err = canonicalJSON(t.Prescription)
		if err != nil {
			return err
		}
		x.Targets = append(x.Targets, t)
	}
	for i := range b.Sets {
		s := &b.Sets[i]
		e := definitions[s.Slug]
		x := exercises[s.sessionRef]
		if x == nil || !validID(s.ID) || s.Position <= 0 || s.Revision <= 0 || s.Tracking != e.Tracking || !storedDecimal(s.Weight) || !storedDecimal(s.Distance) || !storedInstant(s.Start) || !storedInstant(s.Logged) || utf8.RuneCountInString(s.Note) > 1000 || strings.ContainsRune(s.Note, 0) ||
			s.Rest != nil && *s.Rest < 0 || s.Start != nil && (s.Logged == nil || s.Logged.Before(*s.Start)) {
			return badBackup
		}
		if !workout.ValidEffort(s.Effort) {
			return errors.New("A logged set contains an invalid effort rating.")
		}
		raw, _ := json.Marshal(map[string]any{"kind": s.Kind, "weightLb": s.Weight, "reps": s.Reps, "distanceM": s.Distance, "durationSec": s.Duration, "side": s.Side})
		if !workout.ValidBackupSet(raw, e.Tracking, e.Side, true) {
			return errors.New("A logged set contains invalid measurements.")
		}
		utc(s.Start)
		utc(s.Logged)
		x.Sets = append(x.Sets, s)
	}
	used := map[*plannedSet]bool{}
	for _, c := range b.CompletedTargets {
		t, s := targets[recordRef{c.sessionRef, c.Target}], sets[recordRef{c.sessionRef, c.Set}]
		if t == nil || s == nil || used[t] || s.Target != nil {
			return errors.New("A completed set has an invalid target link.")
		}
		used[t] = true
		s.Target = t
	}
	for _, w := range b.Workouts {
		if !orderBy(w.Exercises, func(x *sessionExercise) int64 { return x.Position }) {
			return badBackup
		}
		for _, x := range w.Exercises {
			if !orderBy(x.Targets, func(t *plannedSet) int64 { return int64(t.Position) }) || !orderBy(x.Sets, func(s *loggedSet) int64 { return s.Position }) {
				return badBackup
			}
		}
	}
	if !orderBy(b.Routines, func(r routine) int64 { return r.Position }) {
		return badBackup
	}
	return nil
}

func utc(t *time.Time) {
	if t != nil {
		*t = t.UTC()
	}
}
func orderBy[T any](items []T, pos func(T) int64) bool {
	slices.SortFunc(items, func(a, b T) int { return cmp.Compare(pos(a), pos(b)) })
	for i := 1; i < len(items); i++ {
		if pos(items[i-1]) == pos(items[i]) {
			return false
		}
	}
	return true
}

// Equality uses normalized prescription JSON so PostgreSQL's object key order
// and numeric formatting do not affect matching.
func sameTargets(a, b []json.RawMessage) bool {
	return slices.EqualFunc(a, b, func(x, y json.RawMessage) bool { return bytes.Equal(x, y) })
}
