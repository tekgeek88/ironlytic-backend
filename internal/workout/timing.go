package workout

import (
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
)

type setTimer struct {
	SetID     string
	Slug      string
	TargetID  string
	StartedAt time.Time
	StoppedAt *time.Time
}

// All timer mutations hold the workout lock, including conversion to a logged set.
func (r request) timer() (*setTimer, error) {
	var timer setTimer
	err := r.tx.QueryRow(r.ctx, `SELECT set_id::text,exercise_slug,coalesce(target_id::text,''),started_at,stopped_at
        FROM workout_set_timers WHERE owner_id=$1 AND workout_id=$2`, r.owner, r.id).
		Scan(&timer.SetID, &timer.Slug, &timer.TargetID, &timer.StartedAt, &timer.StoppedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &timer, err
}

func startSetTimer(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("setId"))
	var in struct {
		TargetID string
		Kind     string
	}
	if err != nil || c.ShouldBindJSON(&in) != nil || (in.Kind != "normal" && in.Kind != "warmup") {
		return nil, invalid("Choose a valid set to time.")
	}
	if in.TargetID != "" {
		if _, err := uuid.FromString(in.TargetID); err != nil {
			return nil, invalid("Invalid planned set ID.")
		}
	}
	open, err := r.lock()
	if err != nil {
		return nil, err
	}
	if !open {
		return nil, conflict("This workout is finished.")
	}
	timer, err := r.timer()
	if err != nil {
		return nil, err
	}
	if timer != nil {
		if timer.SetID == id.String() && timer.Slug == r.slug && timer.TargetID == in.TargetID {
			return gin.H{"id": id}, nil
		}
		return nil, conflict("Log or cancel the current timed set first.")
	}
	tag, err := r.tx.Exec(r.ctx, `INSERT INTO workout_set_timers(owner_id,workout_id,exercise_slug,set_id,target_id,kind)
        SELECT x.owner_id,x.workout_id,x.exercise_slug,$4,NULLIF($5,'')::uuid,$6 FROM workout_exercises x
        WHERE x.owner_id=$1 AND x.workout_id=$2 AND x.exercise_slug=$3
        AND NOT EXISTS (SELECT FROM workout_sets WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4)
        AND NOT EXISTS (SELECT FROM deleted_workout_sets WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4)
        AND ($5='' OR EXISTS (SELECT FROM workout_targets t WHERE t.owner_id=$1 AND t.workout_id=$2 AND t.exercise_slug=$3 AND t.id=NULLIF($5,'')::uuid
            AND NOT EXISTS (SELECT FROM workout_target_completions d WHERE (d.owner_id,d.workout_id,d.exercise_slug,d.target_id)=(t.owner_id,t.workout_id,t.exercise_slug,t.id))))`,
		r.owner, r.id, r.slug, id, in.TargetID, in.Kind)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, conflict("This set is unavailable. Refresh the workout.")
	}
	return gin.H{"id": id}, nil
}

func stopSetTimer(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("setId"))
	if err != nil {
		return nil, invalid("Invalid set ID.")
	}
	if _, err = r.lock(); err != nil {
		return nil, err
	}
	tag, err := r.tx.Exec(r.ctx, `UPDATE workout_set_timers SET stopped_at=coalesce(stopped_at,clock_timestamp())
        WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND set_id=$4`, r.owner, r.id, r.slug, id)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, conflict("This timer is no longer active. Refresh the workout.")
	}
	return gin.H{"id": id}, nil
}

func cancelSetTimer(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("setId"))
	if err != nil {
		return nil, invalid("Invalid set ID.")
	}
	if _, err = r.lock(); err != nil {
		return nil, err
	}
	_, err = r.tx.Exec(r.ctx, "DELETE FROM workout_set_timers WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND set_id=$4", r.owner, r.id, r.slug, id)
	return gin.H{"id": id}, err
}

func (r request) finishSetTiming(id uuid.UUID, targetID string, timed bool) error {
	timer, err := r.timer()
	if err != nil {
		return err
	}
	if timer == nil {
		if timed {
			return conflict("This timer was canceled. Refresh the workout before logging the set.")
		}
		return nil
	}
	if timer.SetID != id.String() || timer.Slug != r.slug || timer.TargetID != targetID {
		return conflict("Log or cancel the current timed set first.")
	}
	_, err = r.tx.Exec(r.ctx, `UPDATE workout_sets SET timed_started_at=$5,logged_at=coalesce($6,logged_at),
        rest_before_sec=(SELECT round(extract(epoch FROM ($5::timestamptz-max(s.logged_at))))::int FROM workout_sets s
        WHERE s.owner_id=$1 AND s.workout_id=$2 AND s.logged_at <= $5 AND (s.exercise_slug,s.id)<>($3,$4))
        WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4`, r.owner, r.id, r.slug, id, timer.StartedAt, timer.StoppedAt)
	if err != nil {
		return err
	}
	_, err = r.tx.Exec(r.ctx, "DELETE FROM workout_set_timers WHERE owner_id=$1 AND workout_id=$2", r.owner, r.id)
	return err
}
