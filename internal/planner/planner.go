package planner

import (
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tekgeek88/ironlytic-backend/internal/config"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/http/middleware"
	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

const exampleRequest = "I have 30 minutes, dumbbells, and a bench. Build me an upper-body workout."

type constraints struct {
	Minutes   int      `json:"minutes"`
	Focus     string   `json:"focus"`
	Equipment []string `json:"equipment"`
}
type request struct {
	Prompt           string      `json:"prompt"`
	Example          bool        `json:"example"`
	Days             int         `json:"days"`
	Constraints      constraints `json:"constraints"`
	TrainingRevision string      `json:"trainingRevision"`
	preferences      workout.TrainingPreferences
}
type exercise struct {
	TrackingType string `json:"trackingType"`
	LoadLabel    string `json:"loadLabel"`
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Movement     string `json:"movement"`
	SupportsSide bool   `json:"supportsSide"`
}
type prescription struct {
	Slug   string `json:"slug"`
	Sets   int    `json:"sets"`
	RepMin int    `json:"repMin"`
	RepMax int    `json:"repMax"`
}
type draft struct {
	Name      string         `json:"name"`
	Exercises []prescription `json:"exercises"`
}

var focuses = []string{"Upper body", "Lower body", "Full body", "Chest", "Back", "Shoulders", "Arms", "Legs", "Core"}
var categories = map[string][]string{
	"Upper body": {"chest", "back", "shoulders", "biceps", "triceps"},
	"Lower body": {"legs"}, "Full body": {"legs", "chest", "back", "shoulders", "biceps", "triceps", "abs-core"},
	"Chest": {"chest"}, "Back": {"back"}, "Shoulders": {"shoulders"}, "Arms": {"biceps", "triceps"}, "Legs": {"legs"}, "Core": {"abs-core"},
}

type service struct {
	db       *pgxpool.Pool
	model    model
	examples bool
}

func Register(group *gin.RouterGroup, db *pgxpool.Pool, cfg config.Config) {
	s := service{db, newModel(cfg.PlannerAPIKey, cfg.PlannerModel), cfg.AppEnv == "staging"}
	api := group.Group("/planner", func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	api.GET("/options", s.options)
	api.POST("/interpret", s.interpret)
	api.POST("/draft", s.createDraft)
	api.POST("/program", s.createProgram)
	api.POST("/ask", s.ask)
}
func fail(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": "planner_error", "message": msg}})
}
func (s service) equipment(c *gin.Context) ([]string, error) {
	rows, err := s.db.Query(c.Request.Context(), workout.PlannerEquipmentSQL)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
func (s service) options(c *gin.Context) {
	gear, err := s.equipment(c)
	if err != nil {
		fail(c, 500, "Could not load planner equipment.")
		return
	}
	user := c.MustGet(middleware.CurrentUserKey).(*domain.User)
	prefs, err := s.preferences(c)
	if err != nil {
		fail(c, 500, "Could not load your training preferences.")
		return
	}
	options := gin.H{"plannerUseHistory": user.PlannerUseHistory, "equipment": gear, "focuses": focuses, "live": s.model.key != "", "example": s.examples, "exampleRequest": exampleRequest}
	defaults := defaultsFor(prefs)
	if c.Query("program") == "true" && prefs.DaysPerWeek >= 2 {
		if defaults == nil {
			defaults = &trainingDefaults{Revision: prefs.Revision()}
		}
		defaults.DaysPerWeek = prefs.DaysPerWeek
	}
	if defaults != nil {
		options["trainingDefaults"] = defaults
	}
	c.JSON(200, options)
}
func (s service) input(c *gin.Context) (request, bool) {
	var in request
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	if c.ShouldBindJSON(&in) != nil || utf8.RuneCountInString(in.Prompt) > 1000 || strings.TrimSpace(in.Prompt) == "" {
		fail(c, 400, "Enter a workout request of up to 1,000 characters.")
		return in, false
	}
	if in.Example {
		if !s.examples || in.Prompt != exampleRequest {
			fail(c, 400, "The staging example uses the sample request.")
			return in, false
		}
	} else if s.model.key == "" {
		fail(c, 503, "Live AI is not connected.")
		return in, false
	}

	// Consent applies only to the saved preferences shown for this request.
	if in.TrainingRevision != "" {
		prefs, err := s.preferences(c)
		if err != nil {
			fail(c, 500, "Could not load your training preferences.")
			return in, false
		}
		if prefs.Revision() != in.TrainingRevision {
			fail(c, 409, "Training preferences changed. Reopen the planner to use your latest preferences or edit your request to turn them off.")
			return in, false
		}
		in.preferences = prefs
	}
	return in, true
}
func (p constraints) valid(gear []string) bool {
	if p.Minutes < 5 || p.Minutes > 180 || !slices.Contains(focuses, p.Focus) || p.Equipment == nil {
		return false
	}
	seen := map[string]bool{}
	for _, item := range p.Equipment {
		if seen[item] || !slices.Contains(gear, item) {
			return false
		}
		seen[item] = true
	}
	return true
}
func (s service) interpret(c *gin.Context) {
	in, ok := s.input(c)
	if !ok {
		return
	}
	available, err := s.equipment(c)
	if err != nil {
		fail(c, 500, "Could not load planner equipment.")
		return
	}
	var p constraints
	if in.Example {
		p = constraints{30, "Upper body", []string{"dumbbells", "bench"}}
	} else {
		instruction := "Interpret the user's strength-workout request. Return JSON with minutes (integer 5–180), focus (one of the supplied focuses), and equipment (array of exact supplied names). Include only equipment the user has. "
		if in.TrainingRevision != "" {
			instruction += "Use null for omitted minutes or equipment. If the user explicitly asks for bodyweight only or no equipment, return an empty array for equipment."
		} else {
			instruction += "Default to 30 minutes and no equipment if unspecified."
		}
		err = s.model.generate(c.Request.Context(), instruction,
			gin.H{"request": in.Prompt, "focuses": focuses, "equipment": available}, &p)
		if in.TrainingRevision != "" {
			p.applyDefaults(in.preferences)
		}
	}
	if err != nil || !p.valid(available) {
		fail(c, 502, "Could not interpret this request. Try rephrasing it.")
		return
	}
	c.JSON(200, gin.H{"constraints": p, "simulated": in.Example})
}
func (s service) choices(c *gin.Context, p constraints) ([]exercise, error) {
	rows, err := s.db.Query(c.Request.Context(), `SELECT tracking_type,load_label,slug,name,movement,supports_side FROM exercise_catalog
 WHERE owner_id IS NULL AND NOT archived AND tracking_type IN ('reps','weight_reps') AND movement IS NOT NULL
 AND category_id=ANY($1) AND equipment_matches(equipment_options,$2) ORDER BY slug`, categories[p.Focus], p.Equipment)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[exercise])
}

// Budget two minutes per working set (lifting and rest), one minute per exercise
// change/setup, and three minutes to get started. The same estimate follows edits.
func minutes(rows []prescription) int {
	total := 3
	for _, r := range rows {
		total += 1 + 2*r.Sets
	}
	return total
}
func validate(d draft, choices []exercise, p constraints) bool {
	if strings.TrimSpace(d.Name) == "" || utf8.RuneCountInString(d.Name) > 120 || len(d.Exercises) == 0 || len(d.Exercises) > 12 {
		return false
	}
	ids := map[string]bool{}
	for _, e := range choices {
		ids[e.Slug] = true
	}
	for _, r := range d.Exercises {
		if !ids[r.Slug] || r.Sets < 1 || r.Sets > 8 || r.RepMin < 1 || r.RepMax < r.RepMin || r.RepMax > 100 {
			return false
		}
		delete(ids, r.Slug)
	}
	return minutes(d.Exercises) <= p.Minutes
}
func exampleDraft(choices []exercise, p constraints, favorites []string) draft {
	d := draft{Name: p.Focus + " workout"}
	preferred := slices.Concat(favorites, []string{"dumbbell-bench-press", "one-arm-dumbbell-row", "hammer-curl", "goblet-squat", "dumbbell-shoulder-press"})
	ranked := slices.Clone(choices)
	rank := func(slug string) int {
		if i := slices.Index(preferred, slug); i >= 0 {
			return i
		}
		return len(preferred)
	}
	slices.SortStableFunc(ranked, func(a, b exercise) int { return rank(a.Slug) - rank(b.Slug) })
	used := map[string]bool{}
	for _, e := range ranked {
		if used[e.Movement] {
			continue
		}
		sets := min(3, (p.Minutes-minutes(d.Exercises)-1)/2)
		if sets < 1 || len(d.Exercises) == 4 {
			break
		}
		used[e.Movement] = true
		d.Exercises = append(d.Exercises, prescription{e.Slug, sets, 8, 12})
	}
	return d
}
func (s service) createDraft(c *gin.Context) {
	in, ok := s.input(c)
	if !ok {
		return
	}
	gear, err := s.equipment(c)
	if err != nil {
		fail(c, 500, "Could not load planner equipment.")
		return
	}
	p := in.Constraints
	if !p.valid(gear) {
		fail(c, 400, "Check the time, focus and equipment.")
		return
	}
	choices, err := s.choices(c, p)
	if err != nil {
		fail(c, 500, "Could not load exercises.")
		return
	}
	choices, preferred := filterChoices(choices, in.preferences)
	if len(choices) == 0 || p.Minutes < 6 {
		fail(c, 422, "No strength workout fits these settings. Adjust your time, focus or equipment.")
		return
	}
	var d draft
	if in.Example {
		d = exampleDraft(choices, p, preferred)
	} else {
		err = s.model.generate(c.Request.Context(),
			"Draft one strength routine using ONLY the listed slugs and reviewed constraints (these override the original request). Return JSON {name,exercises:[{slug,sets,repMin,repMax}]}. Use unique lifts, 1–8 working sets per lift, rep bounds 1–100. Estimated minutes = 3 + number of lifts + 2 * total working sets. Stay within the time budget. Prefer a balanced range of movements. Use any supplied goal, experience and preferred lifts when consistent with the request and constraints. Never prescribe a load.",
			draftInput(in.Prompt, p, choices, preferred, in.preferences), &d)
	}
	if err != nil || !validate(d, choices, p) {
		fail(c, 502, "Could not produce a valid draft. Adjust the request or retry.")
		return
	}
	c.JSON(200, gin.H{"name": d.Name, "exercises": d.Exercises, "estimatedMinutes": minutes(d.Exercises), "choices": choices, "simulated": in.Example})
}
