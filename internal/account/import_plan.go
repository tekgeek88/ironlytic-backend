package account

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/gofrs/uuid/v5"
	"github.com/tekgeek88/ironlytic-backend/internal/exercisename"
	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

type importCounts struct {
	Training    int `json:"trainingPreferences"`
	Preferences int `json:"exercisePreferences"`
	Categories  int `json:"categories"`
	Exercises   int `json:"exercises"`
	Routines    int `json:"routines"`
	Workouts    int `json:"workouts"`
	Sets        int `json:"sets"`
}
type importSummary struct {
	Added     importCounts `json:"added"`
	Skipped   importCounts `json:"skipped"`
	Conflicts []string     `json:"conflicts"`
}
type importPlan struct {
	training    *workout.TrainingPreferences
	preferences []exercisePreference
	importSummary
	categories []category
	exercises  []exercise
	routines   []routine
	workouts   []session
}

func nameKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// Prefer identity for retries after the destination has been edited or renamed.
// Only match by name when it unambiguously identifies an equivalent definition.
func matchEntity[T any](sourceID, importID, name, kind string, byID map[string]*T, byName map[string][]*T, same func(*T) bool, p *importPlan, lookupKeys ...string) (*T, bool) {
	key := nameKey(name)
	if len(lookupKeys) > 0 {
		key = lookupKeys[0]
	}
	candidates := byName[key]
	for _, id := range []string{sourceID, importID} {
		if dest := byID[id]; dest != nil {
			equal := same(dest)
			if !equal {
				p.conflict(kind, name)
			}
			return dest, equal
		}
	}
	if len(candidates) == 1 && same(candidates[0]) {
		return candidates[0], true
	}
	if len(candidates) > 0 {
		p.conflict(kind, name)
		return candidates[0], false
	}
	return nil, false
}
func (p *importPlan) conflict(kind, name string) {
	p.Conflicts = append(p.Conflicts, fmt.Sprintf("%s %q differs from an existing record or has an ambiguous match.", kind, name))
}
func (p *importPlan) ambiguous(kind, name string) {
	p.Conflicts = append(p.Conflicts, fmt.Sprintf("Multiple backup entries match the same %s %q. Give them distinct names before importing.", kind, name))
}
func byIdentity[T any](rows []T, id, name func(T) string) (map[string]*T, map[string][]*T) {
	ids, names := make(map[string]*T, len(rows)), map[string][]*T{}
	for i, row := range rows {
		ids[id(row)] = &rows[i]
		key := nameKey(name(row))
		names[key] = append(names[key], &rows[i])
	}
	return ids, names
}
func makePlan(owner uuid.UUID, src, dst *backup, shared ...map[string]exercise) *importPlan {
	p := &importPlan{importSummary: importSummary{Conflicts: []string{}}}
	mappedCategories := map[string]string{}
	usedCategories := map[string]bool{}
	cats, catNames := byIdentity(dst.Categories, func(c category) string { return c.ID }, func(c category) string { return c.Name })
	for _, c := range src.Categories {
		source := c.ID
		id := "private-" + uuid.NewV5(owner, "import/category/"+source).String()
		found, equal := matchEntity(source, id, c.Name, "Category", cats, catNames, func(d *category) bool { return c.Name == d.Name && c.Archived == d.Archived }, p)
		if found != nil {
			if usedCategories[found.ID] {
				equal = false
				p.ambiguous("category", c.Name)
			}
			usedCategories[found.ID] = true
			mappedCategories[source] = found.ID
			if equal {
				p.Skipped.Categories++
			}
			continue
		}
		c.ID = id
		mappedCategories[source] = id
		p.categories = append(p.categories, c)
		p.Added.Categories++
	}
	mappedExercises := map[string]string{}
	usedExercises := map[string]bool{}
	exs, _ := byIdentity(dst.Exercises, func(e exercise) string { return e.Slug }, func(e exercise) string { return e.Name })
	exNames := map[string][]*exercise{}
	for i := range dst.Exercises {
		e := &dst.Exercises[i]
		exNames[exercisename.Key(e.Name)] = append(exNames[exercisename.Key(e.Name)], e)
	}
	sharedNames := map[string]bool{}
	for _, catalog := range shared {
		for _, e := range catalog {
			sharedNames[exercisename.Key(e.Name)] = true
		}
	}
	newNames := map[string]bool{}
	for _, e := range src.Exercises {
		source := e.Slug
		id := "private-" + uuid.NewV5(owner, "import/exercise/"+source).String()
		if dst.mergedExercises[source] || dst.mergedExercises[id] {
			p.Conflicts = append(p.Conflicts, fmt.Sprintf("Exercise %q has already been merged. Use an export made after the merge.", e.Name))
			continue
		}
		if category, ok := mappedCategories[e.Category]; ok {
			e.Category = category
		}
		key := exercisename.Key(e.Name)
		// Identity preserves retries of legacy exports. A new definition cannot
		// recreate a shared exercise or another entry from the same backup.
		if exs[source] == nil && exs[id] == nil && (key == "" || sharedNames[key] || newNames[key]) {
			p.Conflicts = append(p.Conflicts, fmt.Sprintf("Exercise %q has a potential duplicate. Use its existing identifier or give a genuinely different variation a distinct name before importing.", e.Name))
			continue
		}
		found, equal := matchEntity(source, id, e.Name, "Exercise", exs, exNames, func(d *exercise) bool { copy := e; copy.Slug = d.Slug; return copy == *d }, p, key)
		if found != nil {
			if usedExercises[found.Slug] {
				equal = false
				p.ambiguous("exercise", e.Name)
			}
			usedExercises[found.Slug] = true
			mappedExercises[source] = found.Slug
			if equal {
				p.Skipped.Exercises++
			}
			continue
		}
		newNames[key] = true
		e.Slug = id
		mappedExercises[source] = id
		p.exercises = append(p.exercises, e)
		p.Added.Exercises++
	}
	resolveSlug := func(slug string) string {
		if s, ok := mappedExercises[slug]; ok {
			return s
		}
		return slug
	}
	if src.Training != nil {
		prefs := *src.Training
		remap := func(slugs []string) []string {
			mapped := make([]string, len(slugs))
			for i, slug := range slugs {
				mapped[i] = resolveSlug(slug)
			}
			slices.Sort(mapped)
			return mapped
		}
		prefs.PreferredExercises = remap(prefs.PreferredExercises)
		prefs.AvoidExercises = remap(prefs.AvoidExercises)
		switch {
		case dst.Training == nil:
			p.training = &prefs
			p.Added.Training++
		case dst.Training.Revision() == prefs.Revision():
			p.Skipped.Training++
		default:
			p.Conflicts = append(p.Conflicts, "Training preferences differ from your saved preferences.")
		}
	}
	preferences := make(map[string]exercisePreference, len(dst.Preferences))
	for _, pref := range dst.Preferences {
		preferences[pref.Slug] = pref
	}
	for _, pref := range src.Preferences {
		pref.Slug = resolveSlug(pref.Slug)
		if existing, ok := preferences[pref.Slug]; ok {
			if existing.Favorite != pref.Favorite || !slices.Equal(existing.Aliases, pref.Aliases) {
				p.conflict("Exercise preferences for", pref.Slug)
			} else {
				p.Skipped.Preferences++
			}
			continue
		}
		p.preferences = append(p.preferences, pref)
		p.Added.Preferences++
	}
	routines, rtNames := byIdentity(dst.Routines, func(r routine) string { return r.ID }, func(r routine) string { return r.Name })
	routineIDs := map[string]string{}
	sourceNames := map[string]bool{}
	for _, r := range src.Routines {
		if key := nameKey(r.Name); sourceNames[key] {
			p.conflict("Routine", r.Name)
		} else {
			sourceNames[key] = true
		}
		for _, x := range r.Exercises {
			x.Slug = resolveSlug(x.Slug)
		}
		found, equal := matchEntity(r.ID, r.ID, r.Name, "Routine", routines, rtNames, func(d *routine) bool {
			return d.Name == r.Name && slices.EqualFunc(d.Exercises, r.Exercises, func(a, b *routineExercise) bool { return a.Slug == b.Slug && sameTargets(a.Targets, b.Targets) })
		}, p)
		if found != nil {
			routineIDs[r.ID] = found.ID
			if equal {
				p.Skipped.Routines++
			}
			continue
		}
		routineIDs[r.ID] = r.ID
		p.routines = append(p.routines, r)
		p.Added.Routines++
	}
	workouts := map[string]*session{}
	type workoutKey struct{ name, started string }
	key := func(w session) workoutKey { return workoutKey{nameKey(w.Title), w.Started.String()} }
	byStart := map[workoutKey][]*session{}
	usedWorkouts := map[string]bool{}
	var active *session
	for i := range dst.Workouts {
		w := &dst.Workouts[i]
		workouts[w.ID] = w
		k := key(*w)
		byStart[k] = append(byStart[k], w)
		if w.Ended == nil {
			active = w
		}
	}
	for _, w := range src.Workouts {
		count := 0
		for _, x := range w.Exercises {
			x.Slug = resolveSlug(x.Slug)
			count += len(x.Sets)
		}
		if w.Routine != nil {
			mapped := routineIDs[*w.Routine]
			w.Routine = &mapped
		}
		candidates := byStart[key(w)]
		if exact := workouts[w.ID]; exact != nil {
			candidates = []*session{exact}
		}
		if len(candidates) > 0 {
			if len(candidates) != 1 || !sameSession(w, *candidates[0]) {
				p.conflict("Workout", w.Title)
			} else if usedWorkouts[candidates[0].ID] {
				p.Conflicts = append(p.Conflicts, fmt.Sprintf("Multiple workouts named %q match the same destination session at this start time.", w.Title))
			} else {
				usedWorkouts[candidates[0].ID] = true
				p.Skipped.Workouts++
				p.Skipped.Sets += count
			}
			continue
		}
		if w.Ended == nil && active != nil {
			p.Conflicts = append(p.Conflicts, "Finish or discard your current workout before importing another active workout.")
			continue
		}
		p.workouts = append(p.workouts, w)
		p.Added.Workouts++
		p.Added.Sets += count
	}
	return p
}

func sameSession(a, b session) bool {
	if a.Note != b.Note || !reflect.DeepEqual(a.Effort, b.Effort) || a.Title != b.Title || a.Day != b.Day || a.Zone != b.Zone || !a.Started.Equal(b.Started) || !reflect.DeepEqual(a.Ended, b.Ended) || !reflect.DeepEqual(a.Routine, b.Routine) {
		return false
	}
	return slices.EqualFunc(a.Exercises, b.Exercises, func(x, y *sessionExercise) bool {
		if x.Slug != y.Slug || !slices.EqualFunc(x.Targets, y.Targets, func(s, t *plannedSet) bool {
			return s.Position == t.Position && bytes.Equal(s.Prescription, t.Prescription)
		}) {
			return false
		}
		return slices.EqualFunc(x.Sets, y.Sets, func(s, t *loggedSet) bool {
			if (s.Target == nil) != (t.Target == nil) || s.Target != nil && s.Target.Position != t.Target.Position {
				return false
			}
			u, v := *s, *t
			// These values are database identities, row ordering and mutation control.
			// The ordered parent already identifies the workout and exercise.
			u.sessionRef, v.sessionRef = sessionRef{}, sessionRef{}
			u.Position, v.Position, u.ID, v.ID, u.Revision, v.Revision, u.Target, v.Target = 0, 0, "", "", 0, 0, nil, nil
			return reflect.DeepEqual(u, v)
		})
	})
}
func routineFingerprint(r routine) []byte {
	// The original creation intent is intentionally absent in v2 exports.
	// Use a stable fingerprint, namespaced apart from normal creation requests.
	b, _ := json.Marshal(r.Exercises)
	sum := sha256.Sum256(append([]byte("account-import-v2/"), b...))
	return sum[:]
}
