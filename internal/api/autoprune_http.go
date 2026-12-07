package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Automatic prune API. The settings and "Run now" are for admins with
// every host (like the automatic update window); changes need a recent
// sign-in and refuse API tokens (s.fresh), since the hub then removes
// things unattended. The Resources page reads one host's part.

type pruneView struct {
	Settings pruneSettings `json:"settings"`
	Zone     string        `json:"zone"`
	Next     *time.Time    `json:"next"`
	NextText string        `json:"nextText,omitempty"`
}

func (s *Server) pruneView(set pruneSettings) pruneView {
	v := pruneView{Settings: set, Zone: set.zoneName()}
	if v.Settings.Hosts == nil {
		v.Settings.Hosts = []string{}
	}
	if n := s.nextPruneWindow(set); !n.IsZero() {
		loc, err := set.location()
		if err != nil {
			loc = time.Local
		}
		n = n.In(loc)
		v.Next, v.NextText = &n, n.Format("Mon 2 Jan 15:04 MST")
	}
	return v
}

// getAutoPrune answers GET /api/auto-prune: the settings, the next window
// and the running or last run.
func (s *Server) getAutoPrune(w http.ResponseWriter, r *http.Request) {
	set, err := s.loadPruneSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"window": s.pruneView(set), "run": s.latestPruneRun(r.Context())})
}

func (s *Server) putAutoPrune(w http.ResponseWriter, r *http.Request) {
	if !s.fresh(w, r) {
		return
	}
	in := defaultPruneSettings()
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.validate(); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	b, _ := json.Marshal(in)
	if err := s.aus().SetSetting(r.Context(), settingAutoPrune, string(b)); err != nil {
		s.fail(w, err)
		return
	}
	s.usePruneSettings(in)
	u := userFrom(r)
	s.record(r, &u, "prune.auto_settings", "automatic prune", in)
	writeJSON(w, http.StatusOK, s.pruneView(in))
}

// runAutoPruneNow runs the saved choice now, even while the schedule is
// off, with the window's length as its limit.
func (s *Server) runAutoPruneNow(w http.ResponseWriter, r *http.Request) {
	if !s.fresh(w, r) {
		return
	}
	set, err := s.loadPruneSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	u := userFrom(r)
	run, err := s.startPruneRun(set, "manual", u.Username, s.autoNow().Add(set.maxDuration()))
	if errors.Is(err, errPruneBusy) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "runId": run.ID})
		return
	}
	s.record(r, &u, "prune.auto_run", "automatic prune", map[string]any{"run": run.ID, "resources": run.Resources})
	writeJSON(w, http.StatusAccepted, map[string]string{"runId": run.ID})
}

// hostAutoPrune answers GET /api/hosts/{id}/auto-prune for the Resources
// page: whether automatic prune covers the host, when it next runs, and
// how its last run went there.
func (s *Server) hostAutoPrune(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	set, err := s.loadPruneSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	included := set.AllHosts
	for _, h := range set.Hosts {
		included = included || h == id
	}
	out := map[string]any{"enabled": set.Enabled, "included": included, "resources": set.resources(), "images": set.Images, "stoppedDays": set.StoppedDays, "last": nil}
	if v := s.pruneView(set); set.Enabled && included {
		out["nextText"] = v.NextText
	}
	if run := s.latestPruneRun(r.Context()); run != nil {
		for _, o := range run.Hosts {
			if o.HostID == id {
				out["last"] = o
			}
		}
		out["running"] = run.Running
	}
	writeJSON(w, http.StatusOK, out)
}
