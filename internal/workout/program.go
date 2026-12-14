package workout

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
)

// Programs are reviewed client-side. Save ordinary routines in the chosen
// order so the existing rotation, edits and account backups work unchanged.
type programRoutine struct {
	ID        uuid.UUID         `json:"id"`
	Name      string            `json:"name"`
	Exercises []routineExercise `json:"exercises"`
}

func programFingerprint(routines []programRoutine) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	if len(routines) < 2 || len(routines) > 7 {
		return zero, invalid("Choose between 2 and 7 routines.")
	}
	seen := make(map[uuid.UUID]bool, len(routines))
	for i := range routines {
		d := &routines[i]
		if d.ID == uuid.Nil || seen[d.ID] {
			return zero, invalid("Use a unique ID for each routine.")
		}
		seen[d.ID] = true
		d.Name = strings.TrimSpace(d.Name)
		if err := validateRoutineName(d.Name); err != nil {
			return zero, err
		}
		if len(d.Exercises) == 0 || len(d.Exercises) > 100 {
			return zero, invalid("Choose between one and 100 exercises per routine.")
		}
	}
	// The entire ordered submission is the retry key. A re-ordered or edited
	// request cannot silently combine an earlier save with new routines.
	input, err := json.Marshal(routines)
	if err != nil {
		return zero, err
	}
	return sha256.Sum256(input), nil
}

func createProgram(c *gin.Context, r request) (any, error) {
	var in struct {
		Routines []programRoutine `json:"routines"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if c.ShouldBindJSON(&in) != nil {
		return nil, invalid("Check the program and its routine IDs.")
	}
	fingerprint, err := programFingerprint(in.Routines)
	if err != nil {
		return nil, err
	}
	if err = r.lockCatalog(); err != nil {
		return nil, err
	}
	// The route's transaction commits all days or none. If a saved routine
	// has since been removed, a retry must not recreate just that day.
	ids := make([]uuid.UUID, len(in.Routines))
	var creating bool
	for i, day := range in.Routines {
		ids[i] = day.ID
		inserted, err := r.insertRoutine(day.ID, day.Name, fingerprint)
		if err != nil {
			return nil, err
		}
		if i > 0 && inserted != creating {
			return nil, conflict("Part of this program has changed. Reload Routines before saving again.")
		}
		creating = inserted
		if inserted {
			if err = r.writeRoutineExercises(day.ID, day.Exercises); err != nil {
				return nil, err
			}
		}
	}
	return gin.H{"ids": ids}, nil
}
