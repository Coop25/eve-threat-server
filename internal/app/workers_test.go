package app

import (
	"testing"
	"time"
)

func TestStaticWait(t *testing.T) {
	cases := []struct {
		name          string
		hasData       bool
		coordsMissing bool
		want          time.Duration
	}{
		{"no data yet", false, false, staticRetry},
		{"data but coords missing", true, true, staticRetry},
		{"data and coords present", true, false, staticEvery},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := staticWait(c.hasData, c.coordsMissing); got != c.want {
				t.Fatalf("staticWait(%v, %v) = %s, want %s", c.hasData, c.coordsMissing, got, c.want)
			}
		})
	}
}
