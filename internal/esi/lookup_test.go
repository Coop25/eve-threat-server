package esi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLookupIDKinds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/universe/ids/" {
			http.NotFound(w, r)
			return
		}
		var names []string
		_ = json.NewDecoder(r.Body).Decode(&names)
		if len(names) != 1 || names[0] != "goons" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`{"characters":[{"id":1,"name":"Goons"}],"corporations":[{"id":2,"name":"GoonS"}],"alliances":[{"id":3,"name":"GOONS"}]}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, testUA, nil)
	for kind, want := range map[string]struct {
		id   int64
		name string
	}{"character": {1, "Goons"}, "corporation": {2, "GoonS"}, "alliance": {3, "GOONS"}} {
		id, name, found, err := c.LookupID(context.Background(), kind, "goons")
		if err != nil || !found || id != want.id || name != want.name {
			t.Fatalf("%s = %d %q %v %v, want %d %q", kind, id, name, found, err, want.id, want.name)
		}
	}
	if _, _, found, err := c.LookupID(context.Background(), "alliance", "nobody"); found || err != nil {
		t.Fatalf("unknown = %v %v, want not found", found, err)
	}
	if _, _, _, err := c.LookupID(context.Background(), "faction", "goons"); err == nil {
		t.Fatal("bad kind accepted")
	}
}

func TestLookupIDNotFound404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"none"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, testUA, nil)
	if _, _, found, err := c.LookupID(context.Background(), "character", "x"); found || err != nil {
		t.Fatalf("404 = %v %v, want not found, no error", found, err)
	}
}

func TestLookupEntitiesOneCall(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var names []string
		_ = json.NewDecoder(r.Body).Decode(&names)
		if len(names) != 1 || names[0] != "goons" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"characters":[{"id":1,"name":"Goons"}],"corporations":[{"id":2,"name":"GoonS"}],"alliances":[{"id":3,"name":"GOONS"},{"id":4,"name":"Goons Inc"}]}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, testUA, nil)
	got, err := c.LookupEntities(context.Background(), "goons")
	if err != nil || calls != 1 || len(got) != 2 || got[0] != (NamedEntity{3, "GOONS", "alliance"}) || got[1] != (NamedEntity{2, "GoonS", "corporation"}) {
		t.Fatalf("got %+v %v (calls %d)", got, err, calls)
	}
	if got, err := c.LookupEntities(context.Background(), "nobody"); err != nil || len(got) != 0 {
		t.Fatalf("unknown = %+v %v", got, err)
	}
}
