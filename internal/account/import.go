package account

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/http/middleware"
	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

const maxBackupBytes = 8 << 20

func importBackup(pool *pgxpool.Pool, preview bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		body := http.MaxBytesReader(c.Writer, c.Request.Body, maxBackupBytes)
		raw, err := io.ReadAll(body)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				fail(c, 413, "backup_too_large", "Choose a backup smaller than or equal to 8 MiB.")
				return
			}
			fail(c, 400, "invalid_backup", "Could not read the backup.")
			return
		}
		user := c.MustGet(middleware.CurrentUserKey).(*domain.User)
		opts := pgx.TxOptions{IsoLevel: pgx.Serializable}
		if preview {
			opts = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
		}
		ctx := c.Request.Context()
		// The session lock is acquired before opening the serializable transaction,
		// so its snapshot includes any create/rename that just released the same
		// owner's transaction lock. Taking it inside the transaction could leave a
		// stale snapshot after waiting. Preview is read-only and needs no lock.
		var begin interface {
			BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
		} = pool
		if !preview {
			conn, release, lockErr := lockImportCatalog(ctx, pool, user.ID)
			if lockErr != nil {
				serverError(c, lockErr)
				return
			}
			defer release()
			begin = conn
		}
		var summary importSummary
		var invalid error
		// Re-read the destination and re-plan if a concurrent write won the race.
		// Never replay inserts independently of the conflict and duplicate checks.
		for attempt := 0; attempt < 3; attempt++ {
			var src *backup
			src, invalid = decodeBackup(raw)
			if invalid != nil {
				break
			}
			err = pgx.BeginTxFunc(ctx, begin, opts, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SELECT set_config('ironlytic.owner_id',$1,true)", user.ID.String()); err != nil {
					return err
				}
				categories, exercises, err := sharedCatalog(ctx, tx)
				if err != nil {
					return err
				}
				if invalid = src.assemble(categories, exercises); invalid != nil {
					return invalid
				}
				if src.Training != nil {
					ok, err := workout.ValidTrainingEquipment(ctx, tx, src.Training.Equipment)
					if err != nil {
						return err
					}
					if !ok {
						invalid = errors.New("The backup contains unknown training equipment.")
						return invalid
					}
				}
				dest, err := destinationBackup(ctx, tx, user.ID, src)
				if err != nil {
					return err
				}
				if err = dest.assemble(categories, exercises); err != nil {
					return err
				}
				plan := makePlan(user.ID, src, dest, exercises)
				summary = plan.importSummary
				if preview || len(plan.Conflicts) > 0 {
					return nil
				}
				return plan.save(ctx, tx, user.ID)
			})
			if !transactionRace(err) {
				break
			}
		}
		switch {
		case invalid != nil:
			fail(c, 400, "invalid_backup", invalid.Error())
		case transactionRace(err):
			fail(c, 409, "account_changed", "Your data changed during import. Preview the backup again.")
		case err != nil:
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && (pgErr.Code == "23514" || pgErr.Code == "23503" || pgErr.Code == "22003" || pgErr.Code == "22021") {
				fail(c, 400, "invalid_backup", "The backup contains an invalid value or reference.")
				return
			}
			serverError(c, err)
		case !preview && len(summary.Conflicts) > 0:
			c.JSON(409, struct {
				importSummary
				Error gin.H `json:"error"`
			}{summary, gin.H{"code": "import_conflict", "message": "Resolve the listed conflicts and preview the backup again."}})
		default:
			c.JSON(200, summary)
		}
	}
}

func destinationBackup(ctx context.Context, tx pgx.Tx, owner uuid.UUID, source *backup) (*backup, error) {
	ids := make([]string, 0, len(source.Workouts))
	starts := make([]time.Time, 0, len(source.Workouts))
	for _, w := range source.Workouts {
		ids = append(ids, w.ID)
		starts = append(starts, w.Started)
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM workouts WHERE owner_id=$1 AND
		(id=ANY($2::text[]::uuid[]) OR started_at=ANY($3::timestamptz[]) OR ended_at IS NULL)`, owner, ids, starts)
	if err != nil {
		return nil, err
	}
	matches, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if matches == nil {
		matches = []string{}
	}
	data, err := trainingRows(ctx, tx, owner, matches)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var dest backup
	if err = json.Unmarshal(raw, &dest); err != nil {
		return nil, err
	}
	if len(source.Exercises) > 0 {
		// A pre-merge backup must not resurrect a retired exercise or collide
		// with its retained primary key when imported for a second time.
		rows, err := tx.Query(ctx, "SELECT slug FROM exercise_catalog WHERE owner_id=$1 AND merged_into IS NOT NULL", owner)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		dest.mergedExercises = map[string]bool{}
		for rows.Next() {
			var slug string
			if err := rows.Scan(&slug); err != nil {
				return nil, err
			}
			dest.mergedExercises[slug] = true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return &dest, nil
}

func transactionRace(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && (e.Code == "40001" || e.Code == "40P01" || e.Code == "23505")
}

func sharedCatalog(ctx context.Context, tx pgx.Tx) (map[string]bool, map[string]exercise, error) {
	rows, err := tx.Query(ctx, "SELECT id FROM exercise_categories WHERE owner_id IS NULL")
	if err != nil {
		return nil, nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	categories := make(map[string]bool, len(ids))
	for _, id := range ids {
		categories[id] = true
	}
	rows, err = tx.Query(ctx, "SELECT slug,name,tracking_type,supports_side FROM exercise_catalog WHERE owner_id IS NULL")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	exercises := map[string]exercise{}
	for rows.Next() {
		var e exercise
		if err := rows.Scan(&e.Slug, &e.Name, &e.Tracking, &e.Side); err != nil {
			return nil, nil, err
		}
		exercises[e.Slug] = e
	}
	return categories, exercises, rows.Err()
}

// Insert complete roots only. Database-generated ordering for routines, workout
// exercises and sets is assigned in source order after existing destination rows.
func (p *importPlan) save(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	var batch pgx.Batch
	for _, c := range p.categories {
		batch.Queue("INSERT INTO exercise_categories(owner_id,id,name,archived) VALUES($1,$2,$3,$4)", owner, c.ID, c.Name, c.Archived)
	}
	for _, e := range p.exercises {
		batch.Queue(`INSERT INTO exercise_catalog(owner_id,slug,name,category_id,tracking_type,load_label,supports_side,measurement_hint,archived)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, owner, e.Slug, e.Name, e.Category, e.Tracking, e.Load, e.Side, e.Hint, e.Archived)
	}
	if p.training != nil {
		p.training.QueueInsert(&batch, owner)
	}
	for _, pref := range p.preferences {
		batch.Queue("INSERT INTO exercise_preferences(owner_id,exercise_slug,favorite,aliases) VALUES($1,$2,$3,$4)", owner, pref.Slug, pref.Favorite, pref.Aliases)
	}
	for _, r := range p.routines {
		batch.Queue("INSERT INTO routines(owner_id,id,name,create_fingerprint) VALUES($1,$2,$3,$4)", owner, r.ID, r.Name, routineFingerprint(r))
		for _, x := range r.Exercises {
			raw, err := json.Marshal(x.Targets)
			if err != nil {
				return err
			}
			batch.Queue("INSERT INTO routine_exercises(owner_id,routine_id,exercise_slug,position,targets) VALUES($1,$2,$3,$4,$5)", owner, r.ID, x.Slug, x.Position, raw)
		}
	}
	for _, w := range p.workouts {
		batch.Queue(`INSERT INTO workouts(owner_id,id,title,started_at,local_day,time_zone,ended_at,routine_id,effort,note)
		VALUES($1,$2,$3,$4,$5::text::date,$6,$7,$8,$9,$10)`, owner, w.ID, w.Title, w.Started, w.Day, w.Zone, w.Ended, w.Routine, w.Effort, w.Note)
		for _, x := range w.Exercises {
			batch.Queue("INSERT INTO workout_exercises(owner_id,workout_id,exercise_slug) VALUES($1,$2,$3)", owner, w.ID, x.Slug)
			for _, t := range x.Targets {
				batch.Queue("INSERT INTO workout_targets(owner_id,workout_id,exercise_slug,id,position,prescription) VALUES($1,$2,$3,$4,$5,$6)", owner, w.ID, x.Slug, t.ID, t.Position, t.Prescription)
			}
			for _, s := range x.Sets {
				batch.Queue(`INSERT INTO workout_sets(owner_id,workout_id,exercise_slug,id,kind,tracking_type,weight_lb,reps,duration_sec,
					distance_m,side,note,revision,timed_started_at,logged_at,rest_before_sec,effort)
					VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`, owner, w.ID, x.Slug, s.ID,
					s.Kind, s.Tracking, s.Weight, s.Reps, s.Duration, s.Distance, s.Side, s.Note, s.Revision, s.Start, s.Logged, s.Rest, s.Effort)
				if s.Target != nil {
					batch.Queue("INSERT INTO workout_target_completions(owner_id,workout_id,exercise_slug,target_id,set_id) VALUES($1,$2,$3,$4,$5)", owner, w.ID, x.Slug, s.Target.ID, s.ID)
				}
			}
		}
	}
	if batch.Len() == 0 {
		return nil
	}
	return tx.SendBatch(ctx, &batch).Close()
}

// Use the same owner-specific key as workout.request.lockCatalog. Never return
// a connection to the pool with a session lock still held, even on cancellation.
func lockImportCatalog(ctx context.Context, pool *pgxpool.Pool, owner uuid.UUID) (*pgxpool.Conn, func(), error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	discard := func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Hijack().Close(closeCtx)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 17))", owner.String()); err != nil {
		discard()
		return nil, nil, err
	}
	release := func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var unlocked bool
		if err := conn.QueryRow(unlockCtx, "SELECT pg_advisory_unlock(hashtextextended($1, 17))", owner.String()).Scan(&unlocked); err != nil || !unlocked {
			discard()
			return
		}
		conn.Release()
	}
	return conn, release, nil
}
