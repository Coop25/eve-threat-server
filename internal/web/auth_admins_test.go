package web

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestSuperAdminInvalidEntryWarns(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)

	a := newAuthService(AuthConfig{SuperAdminUserIDs: []string{"eve:12345678", "bogus"}}, nil)
	if !a.admins["bogus"] {
		t.Fatal("invalid entry must still be kept")
	}
	out := buf.String()
	if !strings.Contains(out, `"bogus"`) || !strings.Contains(out, "eve:<characterID>") {
		t.Fatalf("missing warning: %q", out)
	}
	if strings.Contains(out, "12345678") {
		t.Fatalf("valid entry warned: %q", out)
	}
}
