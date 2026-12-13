package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// TestRecordedBanAlerts: with a webhook set, a ban recorded before start is
// announced once on the first check.
func TestRecordedBanAlerts(t *testing.T) {
	dbURL := testDatabase(t)
	ctx := context.Background()
	st, err := store.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.SetIngestError(ctx, "zkill: banned (HTTP 403)", true); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var bodies []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()

	fk := fakes(t)
	cfg := smokeConfig(dbURL, fk)
	cfg.AlertWebhookURL = hook.URL
	cfg.AlertStall = 15 * time.Minute
	startApp(t, cfg, fk.options(listen(t), nil))
	eventually(t, "the ban alert", 10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(bodies) > 0
	})
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 || !strings.Contains(bodies[0], "HTTP 403") || !strings.Contains(bodies[0], "http://ets.test/admin") {
		t.Fatalf("webhook got %q", bodies)
	}
}
