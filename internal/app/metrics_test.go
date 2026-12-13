package app

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMetricsListener(t *testing.T) {
	dbURL := testDatabase(t)
	fk := fakes(t)
	pub, lan, mtr := listen(t), listen(t), listen(t)
	opts := fk.options(pub, lan)
	opts.MetricsListener = mtr
	startApp(t, smokeConfig(dbURL, fk), opts)
	base := "http://" + mtr.Addr().String()

	var body string
	eventually(t, "/metrics", 10*time.Second, func() bool {
		var code int
		code, body = get(quick, base+"/metrics")
		return code == http.StatusOK
	})
	for _, want := range []string{
		`ets_build_info{version="test"} 1`,
		"ets_zkill_banned 0\n",
		"ets_live_streams 0\n",
		"# TYPE ets_ingest_open_gaps gauge",
		"# TYPE ets_scan_duration_seconds histogram",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	if code, _ := get(quick, base+"/"); code != http.StatusNotFound {
		t.Errorf("metrics listener / = %d, want 404", code)
	}
	if _, pubBody := get(quick, "http://"+pub.Addr().String()+"/metrics"); strings.Contains(pubBody, "ets_build_info") {
		t.Error("public listener serves metrics")
	}
	if _, lanBody := get(quick, "http://"+lan.Addr().String()+"/metrics"); strings.Contains(lanBody, "ets_build_info") {
		t.Error("LAN listener serves metrics")
	}
}
