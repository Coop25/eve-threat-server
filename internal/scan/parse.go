// Package scan parses pasted local lists and builds threat cards.
package scan

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Limits caps one scan's input: non-empty lines and bytes of text. They bound
// the work a scan creates (name lookups, the kill query, and the card pushed
// to every page watching the session on each re-score).
type Limits struct {
	MaxLines int
	MaxBytes int
}

// DefaultLimits fit any local in the game; trade hubs run past 3,000.
var DefaultLimits = Limits{MaxLines: 5000, MaxBytes: 256 << 10}

// TooLargeMessage is the error shown when a scan is over these limits.
func (l Limits) TooLargeMessage() string {
	kib := strconv.FormatFloat(float64(l.MaxBytes)/1024, 'f', -1, 64)
	return fmt.Sprintf("scan too large: at most %d lines and %s KiB", l.MaxLines, kib)
}

var (
	// ErrTooLarge means the input is over the scan's Limits.
	ErrTooLarge = errors.New("scan input too large")
	// ErrNoNames means no valid character names were found.
	ErrNoNames = errors.New("no character names found")
)

// lineBreak matches CRLF, a lone CR or a lone LF.
var lineBreak = regexp.MustCompile(`\r\n|\r|\n`)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 '\-.]{1,35}$`)

// ParseNames extracts character names from a pasted local list. It splits on
// line breaks, trims spaces, tabs and non-breaking spaces, drops empty and invalid lines, and
// de-duplicates case-insensitively keeping the first spelling. It uses
// DefaultLimits; see ParseNamesWithin.
func ParseNames(text string) ([]string, error) {
	return ParseNamesWithin(text, DefaultLimits)
}

// ParseNamesWithin is ParseNames with the given limits.
func ParseNamesWithin(text string, lim Limits) ([]string, error) {
	if len(text) > lim.MaxBytes {
		return nil, ErrTooLarge
	}
	lines := lineBreak.Split(text, -1)
	var names []string
	seen := map[string]bool{}
	count := 0
	for _, l := range lines {
		l = strings.Trim(l, " \t ")
		if l == "" {
			continue
		}
		count++
		if count > lim.MaxLines {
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
