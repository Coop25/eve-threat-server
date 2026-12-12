package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

const day = 24 * time.Hour

// windowNames maps the API's window names to durations ("1y" is 365 days).
var windowNames = map[string]time.Duration{
	"7d": 7 * day, "30d": 30 * day, "90d": 90 * day, "1y": 365 * day,
}

type settingsJSON struct {
	Window             string `json:"window"`
	SpaceFilter        string `json:"space_filter"`
	IncludeStructures  bool   `json:"include_structures"`
	IncludeDeployables bool   `json:"include_deployables"`
	IncludePadding     bool   `json:"include_padding"`
	HighThreatKills    int    `json:"high_threat_kills"`
	HighThreatGanks    int    `json:"high_threat_ganks"`
	NearbyJumps        int    `json:"nearby_jumps"` // 0 = proximity check off
	AlertSound         bool   `json:"alert_sound"`
}

func windowName(d time.Duration) string {
	for name, v := range windowNames {
		if v == d {
			return name
		}
	}
	return ""
}

func settingsView(u store.UserSettings) settingsJSON {
	return settingsJSON{
		Window: windowName(u.Window), SpaceFilter: u.SpaceFilter,
		IncludeStructures: u.IncludeStructures, IncludeDeployables: u.IncludeDeployables,
		IncludePadding: u.IncludePadding, HighThreatKills: u.HighThreatKills,
		HighThreatGanks: u.HighThreatGanks, NearbyJumps: u.NearbyJumps, AlertSound: u.AlertSound,
	}
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	u, err := s.deps.Sessions.GetSettings(r.Context(), sess.UserID)
	if err != nil {
		log.Printf("get settings: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load settings")
		return
	}
	writeJSON(w, http.StatusOK, settingsView(u))
}

// handlePutSettings replaces the caller's settings. Open pages keep the
// settings they subscribed with, so the page reopens its stream afterwards.
func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	var body settingsJSON
	if !decodeJSONBody(w, r, &body) {
		return
	}
	window, ok := windowNames[body.Window]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%v: window %q, want 7d, 30d, 90d or 1y", store.ErrInvalidSettings, body.Window))
		return
	}
	u := store.UserSettings{
		Settings: threat.Settings{
			Window: window, SpaceFilter: body.SpaceFilter,
			IncludeStructures: body.IncludeStructures, IncludeDeployables: body.IncludeDeployables,
			IncludePadding: body.IncludePadding, HighThreatKills: body.HighThreatKills,
			HighThreatGanks: body.HighThreatGanks, NearbyJumps: body.NearbyJumps,
		},
		AlertSound: body.AlertSound,
	}
	err := s.deps.Sessions.SaveSettings(r.Context(), sess.UserID, u)
	if errors.Is(err, store.ErrInvalidSettings) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		log.Printf("save settings: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to save settings")
		return
	}
	writeJSON(w, http.StatusOK, settingsView(u))
}
