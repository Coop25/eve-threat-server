package scan

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseNamesMessyClipboard(t *testing.T) {
	got, err := ParseNames("Bob Hunter \r\n\r\nbob hunter\n\tO'Neil-X.\n<script>\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Bob Hunter", "O'Neil-X."}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestParseTooLarge(t *testing.T) {
	// The defaults fit any local in the game (trade hubs run past 3,000).
	if DefaultLimits != (Limits{MaxLines: 5000, MaxBytes: 256 << 10}) {
		t.Fatalf("DefaultLimits = %+v", DefaultLimits)
	}
	if _, err := ParseNames(strings.Repeat("Bob\n", 5001)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("lines: %v", err)
	}
	if _, err := ParseNames(strings.Repeat("a", 256*1024+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("bytes: %v", err)
	}
	if _, err := ParseNames(strings.Repeat("Bob\n", 5000)); err != nil {
		t.Fatalf("5000 lines should pass: %v", err)
	}
	// Custom limits.
	small := Limits{MaxLines: 3, MaxBytes: 1024}
	if _, err := ParseNamesWithin(strings.Repeat("Bob\n", 4), small); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("custom lines: %v", err)
	}
	if _, err := ParseNamesWithin(strings.Repeat("a", 1025), small); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("custom bytes: %v", err)
	}
	if _, err := ParseNamesWithin("Bob\nAlice\nCarol", small); err != nil {
		t.Fatalf("3 lines within custom limits: %v", err)
	}
}

func TestLimitsMessage(t *testing.T) {
	if got := DefaultLimits.TooLargeMessage(); got != "scan too large: at most 5000 lines and 256 KiB" {
		t.Fatalf("got %q", got)
	}
	if got := (Limits{MaxLines: 1200, MaxBytes: 1536}).TooLargeMessage(); got != "scan too large: at most 1200 lines and 1.5 KiB" {
		t.Fatalf("got %q", got)
	}
}

func TestParseNoNames(t *testing.T) {
	for _, in := range []string{"", "\n\n", "<b>\n!!", "x"} {
		if _, err := ParseNames(in); !errors.Is(err, ErrNoNames) {
			t.Fatalf("%q: %v", in, err)
		}
	}
}

func TestParseLineEndingsAndNBSP(t *testing.T) {
	got, err := ParseNames("Bob Hunter\rAl Smith\r\u00a0Cy Jones\u00a0\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Bob Hunter", "Al Smith", "Cy Jones"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}
