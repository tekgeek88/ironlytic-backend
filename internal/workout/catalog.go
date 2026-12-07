package workout

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
)

const exerciseJSON = `jsonb_build_object(
    'slug',e.slug, 'name',e.name, 'category',c.name, 'categoryId',c.id, 'loadLabel',e.load_label,
    'scope',CASE WHEN e.owner_id IS NULL THEN 'shared' ELSE 'private' END,
    'trackingType',e.tracking_type, 'archived',e.archived, 'supportsSide',e.supports_side,
    'measurementHint',e.measurement_hint,'movement',e.movement,'equipmentOptions',e.equipment_options)`

const categoryJSON = `jsonb_build_object(
    'id',c.id, 'name',c.name, 'scope',CASE WHEN c.owner_id IS NULL THEN 'shared' ELSE 'private' END,
    'archived',c.archived)`

const fromExercise = " FROM exercise_catalog e JOIN exercise_categories c ON c.id=e.category_id "

func registerCatalog(route func(string, string, action)) {
	route("GET", "/categories", listCategories)
	route("POST", "/categories", createCategory)
	route("PATCH", "/categories/:categoryId", updateCategory)
	route("GET", "/exercises", catalog)
	route("POST", "/exercises", createExercise)
	route("GET", "/exercises/:slug", getExercise)
	route("PATCH", "/exercises/:slug", updateExercise)
}

func catalog(c *gin.Context, r request) (any, error) {
	const sql = "SELECT " + exerciseJSON + ` || jsonb_build_object('recentAt',recent.used_at)` + fromExercise + `
        LEFT JOIN (
            SELECT x.exercise_slug, max(w.started_at) AS used_at FROM workout_exercises x
            JOIN workouts w ON (w.owner_id,w.id)=(x.owner_id,x.workout_id)
            WHERE x.owner_id=$1 AND EXISTS (
                SELECT FROM workout_sets s WHERE (s.owner_id,s.workout_id,s.exercise_slug)=(x.owner_id,x.workout_id,x.exercise_slug)
            ) GROUP BY x.exercise_slug
        ) recent ON recent.exercise_slug=e.slug
        WHERE (e.owner_id IS NULL OR e.owner_id=$1) AND ($2 OR NOT e.archived)
        AND equipment_matches(e.equipment_options,$3::text[])
        AND ($4::text='' OR (e.slug<>$4 AND e.movement=(
            SELECT src.movement FROM exercise_catalog src WHERE src.slug=$4 AND (src.owner_id IS NULL OR src.owner_id=$1))))
        ORDER BY c.name,e.name,e.slug`
	var available []string
	if value, filtered := c.Request.URL.Query()["equipment"]; filtered {
		available = []string{}
		for _, item := range value {
			if item != "" {
				available = append(available, item)
			}
		}
	}
	return r.readMany(sql, r.owner, c.Query("includeArchived") == "true", available, c.Query("substituteFor"))
}

func listCategories(c *gin.Context, r request) (any, error) {
	return r.readMany("SELECT "+categoryJSON+` FROM exercise_categories c
        WHERE (c.owner_id IS NULL OR c.owner_id=$1) AND ($2 OR NOT c.archived) ORDER BY c.name,c.id`,
		r.owner, c.Query("includeArchived") == "true")
}

func (r request) exerciseDefinition(slug string) (json.RawMessage, error) {
	var result json.RawMessage
	err := r.tx.QueryRow(r.ctx, "SELECT "+exerciseJSON+fromExercise+
		" WHERE e.slug=$1 AND (e.owner_id IS NULL OR e.owner_id=$2)", slug, r.owner).Scan(&result)
	return result, err
}

func getExercise(_ *gin.Context, r request) (any, error) { return r.exerciseDefinition(r.slug) }

func (r request) categoryDefinition(id string) (json.RawMessage, error) {
	var result json.RawMessage
	err := r.tx.QueryRow(r.ctx, "SELECT "+categoryJSON+" FROM exercise_categories c WHERE c.id=$1 AND (c.owner_id IS NULL OR c.owner_id=$2)", id, r.owner).Scan(&result)
	return result, err
}

// A client can retry a creation by sending the same requestId. Names are editable and may repeat.
func (r request) catalogID(kind, requestID string) (string, error) {
	if requestID == "" {
		id, err := uuid.NewV4()
		return "private-" + id.String(), err
	}
	id, err := uuid.FromString(requestID)
	if err != nil || id == uuid.Nil {
		return "", invalid("Invalid creation request ID.")
	}
	return "private-" + uuid.NewV5(r.owner, kind+"/"+id.String()).String(), nil
}

func catalogName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return "", invalid("Enter a name between 1 and 120 characters.")
	}
	return name, nil
}

// Serialize category archival with moves, creation and restoration of this owner's exercises.
func (r request) lockCatalog() error {
	_, err := r.tx.Exec(r.ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 17))", r.owner.String())
	return err
}

func createCategory(c *gin.Context, r request) (any, error) {
	var in struct{ Name, RequestID string }
	if c.ShouldBindJSON(&in) != nil {
		return nil, invalid("Enter a category name.")
	}
	name, err := catalogName(in.Name)
	if err != nil {
		return nil, err
	}
	id, err := r.catalogID("category", in.RequestID)
	if err != nil {
		return nil, err
	}
	_, err = r.tx.Exec(r.ctx, `INSERT INTO exercise_categories(id,name,owner_id) VALUES ($1,$2,$3)
        ON CONFLICT (id) DO NOTHING`, id, name, r.owner)
	if err != nil {
		return nil, err
	}
	return r.categoryDefinition(id)
}

func updateCategory(c *gin.Context, r request) (any, error) {
	var in struct {
		Name     *string
		Archived *bool
	}
	if c.ShouldBindJSON(&in) != nil || (in.Name == nil && in.Archived == nil) {
		return nil, invalid("Choose a category change.")
	}
	if in.Name != nil {
		name, err := catalogName(*in.Name)
		if err != nil {
			return nil, err
		}
		in.Name = &name
	}
	if err := r.lockCatalog(); err != nil {
		return nil, err
	}
	id := c.Param("categoryId")
	if in.Archived != nil && *in.Archived {
		var inUse bool
		err := r.tx.QueryRow(r.ctx, `SELECT EXISTS(SELECT FROM exercise_catalog WHERE category_id=$1 AND owner_id=$2 AND NOT archived)`,
			id, r.owner).Scan(&inUse)
		if err != nil {
			return nil, err
		}
		if inUse {
			return nil, conflict("Move or archive this category’s exercises first.")
		}
	}
	tag, err := r.tx.Exec(r.ctx, `UPDATE exercise_categories SET name=COALESCE($3,name), archived=COALESCE($4,archived)
        WHERE id=$1 AND owner_id=$2`, id, r.owner, in.Name, in.Archived)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, pgx.ErrNoRows
	}
	return r.categoryDefinition(id)
}

func createExercise(c *gin.Context, r request) (any, error) {
	var in struct {
		Name, CategoryID, TrackingType, LoadLabel, RequestID string
		SupportsSide                                         bool
	}
	if c.ShouldBindJSON(&in) != nil {
		return nil, invalid("Enter a name, category and measurement type.")
	}
	name, err := catalogName(in.Name)
	if err != nil {
		return nil, err
	}
	switch in.TrackingType {
	case "weight_reps":
		in.LoadLabel = strings.TrimSpace(in.LoadLabel)
		if utf8.RuneCountInString(in.LoadLabel) > 40 {
			return nil, invalid("Enter a shorter weight label.")
		}
		if in.LoadLabel == "" {
			in.LoadLabel = "lb"
		}
	case "reps", "duration", "cardio":
		in.LoadLabel = ""
	default:
		return nil, invalid("Choose a supported measurement type.")
	}
	id, err := r.catalogID("exercise", in.RequestID)
	if err != nil {
		return nil, err
	}
	if err := r.lockCatalog(); err != nil {
		return nil, err
	}
	_, err = r.tx.Exec(r.ctx, `INSERT INTO exercise_catalog(slug,name,category_id,tracking_type,load_label,supports_side,owner_id)
        SELECT $1,$2,c.id,$4,$5,$6,$7 FROM exercise_categories c
        WHERE c.id=$3 AND (c.owner_id IS NULL OR c.owner_id=$7) AND NOT c.archived ON CONFLICT (slug) DO NOTHING`,
		id, name, in.CategoryID, in.TrackingType, in.LoadLabel, in.SupportsSide, r.owner)
	if err != nil {
		return nil, err
	}
	return r.exerciseDefinition(id)
}

func updateExercise(c *gin.Context, r request) (any, error) {
	var in struct {
		Name, CategoryID *string
		Archived         *bool
	}
	if c.ShouldBindJSON(&in) != nil || (in.Name == nil && in.CategoryID == nil && in.Archived == nil) {
		return nil, invalid("Choose an exercise change.")
	}
	if in.Name != nil {
		name, err := catalogName(*in.Name)
		if err != nil {
			return nil, err
		}
		in.Name = &name
	}
	if err := r.lockCatalog(); err != nil {
		return nil, err
	}
	tag, err := r.tx.Exec(r.ctx, `UPDATE exercise_catalog e SET name=COALESCE($3,e.name),
        category_id=c.id, archived=COALESCE($5,e.archived)
        FROM exercise_categories c WHERE e.slug=$1 AND e.owner_id=$2
        AND c.id=COALESCE($4,e.category_id) AND (c.owner_id IS NULL OR c.owner_id=$2)
        AND (NOT c.archived OR (c.id=e.category_id AND COALESCE($5,e.archived)))`,
		r.slug, r.owner, in.Name, in.CategoryID, in.Archived)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, pgx.ErrNoRows
	}
	return r.exerciseDefinition(r.slug)
}
