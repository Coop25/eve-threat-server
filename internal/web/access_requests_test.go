package web

import (
	"encoding/json"
	"strings"
	"testing"
)

type accessRequestsBody struct {
	Requests []struct {
		UserID    string `json:"user_id"`
		Username  string `json:"username"`
		Provider  string `json:"provider"`
		Attempts  int    `json:"attempts"`
		FirstSeen string `json:"first_seen_at"`
		LastSeen  string `json:"last_seen_at"`
	} `json:"requests"`
}

func (c *client) accessRequests() accessRequestsBody {
	c.e.t.Helper()
	var v accessRequestsBody
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/admin/access-requests", "")), &v); err != nil {
		c.e.t.Fatal(err)
	}
	return v
}

func TestAccessRequestsListedForAdmins(t *testing.T) {
	e := newEnvWithEVE(t)
	// Unknown Discord user signs in twice, an unknown EVE character once.
	d := e.newClient()
	d.loginDiscord(userID)
	d.loginDiscord(userID)
	e.newClient().loginEVE("2117654321")
	// A super-admin's sign-in is not a request.
	admin := e.newClient()
	admin.loginDiscord(adminID)

	got := admin.accessRequests().Requests
	if len(got) != 2 {
		t.Fatalf("requests = %+v, want 2", got)
	}
	byID := map[string]int{}
	for i, r := range got {
		byID[r.UserID] = i
		if r.FirstSeen == "" || r.LastSeen == "" {
			t.Fatalf("request %+v lacks times", r)
		}
	}
	if r := got[byID[userID]]; r.Attempts != 2 || r.Provider != "discord" || r.Username != "Name 200" {
		t.Fatalf("discord request = %+v", r)
	}
	if r := got[byID["eve:2117654321"]]; r.Attempts != 1 || r.Provider != "eve" || r.Username != "Char 211" {
		t.Fatalf("eve request = %+v", r)
	}

	// Members without manage rights cannot see the list.
	d.mustStatus(403, "GET", "/api/admin/access-requests", "")

	// Adding the character clears its request; dismissing clears the other.
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"eve:2117654321","can_lookup":true}`)
	admin.mustStatus(204, "DELETE", "/api/admin/access-requests/"+userID, "")
	if got := admin.accessRequests().Requests; len(got) != 0 {
		t.Fatalf("after add and dismiss = %+v", got)
	}
	admin.mustStatus(400, "DELETE", "/api/admin/access-requests/not-an-id", "")
	if body := admin.mustStatus(200, "GET", "/api/admin/users", ""); !strings.Contains(body, "Char 211") {
		t.Fatalf("added character should keep the requested name: %s", body)
	}
}
