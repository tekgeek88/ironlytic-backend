// Package exercisename defines the name comparison used by creation and import.
// A match is a warning/conflict, never evidence that two exercise histories may
// be merged. Variations must have a descriptive, distinct name.
package exercisename

import (
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

func Key(name string) string {
	return strings.Map(func(r rune) rune {
		if r == 'ς' {
			return 'σ'
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return -1
	}, cases.Lower(language.Und).String(norm.NFKC.String(name)))
}
