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
		loadFailed    bool
		want          time.Duration
	}{
		{"no data yet", false, false, true, staticRetry},
		{"data but coords missing after a failed load", true, true, true, staticRetry},
		{"coords missing though the load succeeded", true, true, false, staticEvery},
		{"data and coords present", true, false, false, staticEvery},
		{"refresh failed but coords present", true, false, true, staticEvery},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := staticWait(c.hasData, c.coordsMissing, c.loadFailed); got != c.want {
				t.Fatalf("staticWait(%v, %v, %v) = %s, want %s", c.hasData, c.coordsMissing, c.loadFailed, got, c.want)
			}
		})
	}
}
