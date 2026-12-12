// Package scan parses pasted local lists and builds threat cards.
package scan

import (
	"errors"
	"regexp"
	"strings"
)

// Input limits.
const (
	MaxLines = 1000
	MaxBytes = 64 << 10
)

var (
	// ErrTooLarge means the input has more than MaxLines lines or MaxBytes bytes.
	ErrTooLarge = errors.New("scan input too large")
	// ErrNoNames means no valid character names were found.
	ErrNoNames = errors.New("no character names found")
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 '\-.]{1,35}$`)

// ParseNames extracts character names from a pasted local list. It splits on
// line breaks, trims spaces and tabs, drops empty and invalid lines, and
// de-duplicates case-insensitively keeping the first spelling.
func ParseNames(text string) ([]string, error) {
	if len(text) > MaxBytes {
		return nil, ErrTooLarge
	}
	lines := strings.Split(text, "\n")
	var names []string
	seen := map[string]bool{}
	count := 0
	for _, l := range lines {
		l = strings.Trim(strings.TrimSuffix(l, "\r"), " \t")
		if l == "" {
			continue
		}
		count++
		if count > MaxLines {
			return nil, ErrTooLarge
		}
		if !nameRE.MatchString(l) {
			continue
		}
		k := strings.ToLower(l)
		if seen[k] {
			continue
		}
		seen[k] = true
		names = append(names, l)
	}
	if len(names) == 0 {
		return nil, ErrNoNames
	}
	return names, nil
}
