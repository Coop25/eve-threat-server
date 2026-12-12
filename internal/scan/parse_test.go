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
	if _, err := ParseNames(strings.Repeat("Bob\n", 1001)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("lines: %v", err)
	}
	if _, err := ParseNames(strings.Repeat("a", 64*1024+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("bytes: %v", err)
	}
	if _, err := ParseNames(strings.Repeat("Bob\n", 1000)); err != nil {
		t.Fatalf("1000 lines should pass: %v", err)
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
