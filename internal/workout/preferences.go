package workout

import (
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

type preferences struct {
	Favorite bool     `json:"favorite"`
	Aliases  []string `json:"aliases"`
}

// CleanAliases is shared by the editor and account import. Keep the spelling of
// the first occurrence, including punctuation meaningful to the user.
func CleanAliases(in []string) ([]string, error) {
	out := []string{}
	for _, raw := range in {
		value := strings.TrimSpace(raw)
		if value == "" || utf8.RuneCountInString(value) > 60 || strings.ContainsRune(value, 0) {
			return nil, invalid("Use 1 to 60 characters per alias.")
		}
		duplicate := false
		for _, prior := range out {
			if strings.EqualFold(value, prior) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			if len(out) == 12 {
				return nil, invalid("Use up to 12 aliases per exercise.")
			}
			out = append(out, value)
		}
	}
	return out, nil
}

func savePreferences(c *gin.Context, r request) (any, error) {
	var in struct {
		Favorite *bool
		Aliases  []string
	}
	if c.ShouldBindJSON(&in) != nil || in.Favorite == nil || in.Aliases == nil || len(in.Aliases) > 12 {
		return nil, invalid("Provide a favorite setting and up to 12 aliases.")
	}
	aliases, err := CleanAliases(in.Aliases)
	if err != nil {
		return nil, err
	}
	if err := r.lockCatalog(); err != nil {
		return nil, err
	}
	if _, err := r.exerciseDefinition(r.slug); err != nil {
		return nil, err
	}
	result := preferences{*in.Favorite, aliases}
	return result, r.putPreferences(r.slug, result)
}

func (r request) putPreferences(slug string, p preferences) error {
	if !p.Favorite && len(p.Aliases) == 0 {
		_, err := r.tx.Exec(r.ctx, "DELETE FROM exercise_preferences WHERE owner_id=$1 AND exercise_slug=$2", r.owner, slug)
		return err
	}
	_, err := r.tx.Exec(r.ctx, `INSERT INTO exercise_preferences(owner_id,exercise_slug,favorite,aliases)
        VALUES ($1,$2,$3,$4) ON CONFLICT(owner_id,exercise_slug) DO UPDATE
        SET favorite=excluded.favorite,aliases=excluded.aliases`, r.owner, slug, p.Favorite, p.Aliases)
	return err
}

// Confirmation holds the same catalog lock as savePreferences and import.
// Preview only checks the alias limit and never writes.
func (r request) mergePreferences(source, destination string, confirm bool) error {
	rows, err := r.tx.Query(r.ctx, `SELECT favorite,aliases FROM exercise_preferences
        WHERE owner_id=$1 AND exercise_slug IN ($2,$3) ORDER BY exercise_slug=$2`, r.owner, source, destination)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[preferences])
	if err != nil || len(all) == 0 {
		return err
	}
	var merged preferences
	for _, p := range all {
		merged.Favorite = merged.Favorite || p.Favorite
		merged.Aliases = append(merged.Aliases, p.Aliases...)
	}
	merged.Aliases, err = CleanAliases(merged.Aliases)
	if err != nil {
		return conflict("Keep at most 12 different aliases across both exercises before merging.")
	}
	if !confirm {
		return nil
	}
	if err := r.putPreferences(destination, merged); err != nil {
		return err
	}
	return r.putPreferences(source, preferences{})
}
