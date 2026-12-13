package esi

import (
	"context"
	"fmt"
	"testing"
)

func TestObserveAndErrorLimit(t *testing.T) {
	f := newFakeESI(t)
	f.header = map[string]string{"X-ESI-Error-Limit-Remain": "87"}
	c := NewClient(f.srv.URL, testUA, nil)
	if _, ok := c.ErrorLimitRemain(); ok {
		t.Fatal("fresh client must not know the error limit")
	}
	var got []string
	c.Observe = func(outcome string) { got = append(got, outcome) }
	f.addChar(1, "Amy", 10, 0)
	if _, err := c.ResolveNames(context.Background(), []string{"Amy"}); err != nil {
		t.Fatal(err)
	}
	f.status = 502
	_, _ = c.ResolveNames(context.Background(), []string{"Amy"})
	if fmt.Sprint(got) != "[2xx 5xx]" {
		t.Fatalf("outcomes %v", got)
	}
	if n, ok := c.ErrorLimitRemain(); !ok || n != 87 {
		t.Fatalf("remain %d %v", n, ok)
	}
	f.srv.Close()
	_, _ = c.ResolveNames(context.Background(), []string{"Amy"})
	if got[len(got)-1] != "error" {
		t.Fatalf("outcomes %v", got)
	}
}
