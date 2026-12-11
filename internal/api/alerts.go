package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/prezmc/tainerhub/internal/monitor"
	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Trends and alerts (see the monitor package). Everyone sees the charts and
// incidents of the hosts they can see; admins with every host choose the
// rules and where alerts are sent, since a channel gets the whole fleet's.

// alertStore is what these handlers read and save (s.Store in the hub).
type alertStore interface {
	ListIncidents(ctx context.Context, limit int, scoped bool, hosts []string) ([]store.Incident, error)
	GetIncident(ctx context.Context, id int64) (store.Incident, error)
	ListChannels(ctx context.Context) ([]store.NotifyChannel, error)
	GetChannel(ctx context.Context, id string) (store.NotifyChannel, error)
	CreateChannel(ctx context.Context, c store.NotifyChannel, createdBy string) (store.NotifyChannel, error)
	UpdateChannel(ctx context.Context, c store.NotifyChannel, clearToken bool) (store.NotifyChannel, error)
	DeleteChannel(ctx context.Context, id string) (string, error)
	ChannelSent(ctx context.Context, id string, at time.Time, errText string) error
	IncidentDeliveries(ctx context.Context, id int64) ([]store.Delivery, error)
	SetSetting(ctx context.Context, key, value string) error
}

func (s *Server) als() alertStore {
	if s.alertDB != nil {
		return s.alertDB
	}
	return s.Store
}

// adminAlerts are the notices about sign-ins, accounts, security and
// settings. Only admins see them: a failed sign-in's notice can name the
// accounts tried, and the rest is about other people's accounts and the
// hub's settings.
var adminAlerts = map[string]bool{"signInFailures": true, "securityChange": true, "userActivity": true, "settingsActivity": true}

// seesIncident says whether u may see an incident: one about a host u can
// see, and an admin-only one only for an admin.
func seesIncident(u store.User, i store.Incident) bool {
	return u.CanSeeHost(i.HostID) && (!adminAlerts[i.Rule] || roleRank[u.Role] >= roleRank["admin"])
}

// visibleIncidents is the incidents u may see.
func visibleIncidents(u store.User, is []store.Incident) []store.Incident {
	out := make([]store.Incident, 0, len(is))
	for _, i := range is {
		if seesIncident(u, i) {
			out = append(out, i)
		}
	}
	return out
}

// openIncidents is the open incidents the fleet stream carries (for the
// bell in the menu).
func (s *Server) openIncidents() []store.Incident {
	if s.Mon == nil {
		return []store.Incident{}
	}
	return s.Mon.Open()
}

// AlertsChanged refreshes open fleet streams (the monitor calls it).
func (s *Server) AlertsChanged() { s.fleetFeed().hostsChanged() }

// ---- trends ----

func trendRange(r *http.Request) (string, bool) {
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "2d"
	}
	_, ok := monitor.Ranges[rng]
	return rng, ok
}

func (s *Server) hostTrend(w http.ResponseWriter, r *http.Request) {
	s.trend(w, r, "")
}

func (s *Server) containerTrend(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("cid") // trends follow the name: IDs change on every recreate
	if !wire.ValidContainerRef(name) {
		jsonErr(w, http.StatusBadRequest, "unknown container")
		return
	}
	s.trend(w, r, name)
}

func (s *Server) trend(w http.ResponseWriter, r *http.Request, container string) {
	rng, ok := trendRange(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "range must be 2d, 30d or 1y")
		return
	}
	if s.Mon == nil {
		writeJSON(w, http.StatusOK, monitor.Series{Range: rng, Points: []monitor.Point{}})
		return
	}
	out, err := s.Mon.Trend(r.Context(), r.PathValue("id"), container, rng)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// hostTrends: every visible host's chart, for the Hosts page.
func (s *Server) hostTrends(w http.ResponseWriter, r *http.Request) {
	rng, ok := trendRange(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "range must be 2d, 30d or 1y")
		return
	}
	points := 96
	if v, err := strconv.Atoi(r.URL.Query().Get("points")); err == nil && v >= 10 && v <= monitor.MaxPoints {
		points = v
	}
	out := map[string]monitor.Series{}
	if s.Mon != nil {
		all, err := s.Mon.HostTrends(r.Context(), rng, points)
		if err != nil {
			s.fail(w, err)
			return
		}
		u := userFrom(r)
		for id, sr := range all {
			if u.CanSeeHost(id) {
				out[id] = sr
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- incidents ----

func (s *Server) listIncidents(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 1000 {
		limit = v
	}
	u := userFrom(r)
	is, err := s.als().ListIncidents(r.Context(), limit, u.Scoped, u.Hosts)
	if err != nil {
		s.fail(w, err)
		return
	}
	if is == nil {
		is = []store.Incident{}
	}
	writeJSON(w, http.StatusOK, visibleIncidents(u, is))
}

// incidentChannel is a channel as it stands now, and whether this
// incident's messages would reach it.
type incidentChannel struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Enabled  bool   `json:"enabled"`
	MinLevel string `json:"minLevel"`
	Reaches  bool   `json:"reaches"`
	Why      string `json:"why,omitempty"` // why it doesn't
}

// incidentPage is one alert with what's behind it: what became of its
// messages, the rule's current setting and, for admins with every host,
// which channels it would reach now.
type incidentPage struct {
	Incident   store.Incident    `json:"incident"`
	Deliveries []store.Delivery  `json:"deliveries"`
	Rule       *monitor.Rule     `json:"rule,omitempty"`
	Channels   []incidentChannel `json:"channels,omitempty"`
	// Recorded: any deliveries are on record. They are kept from this
	// version on, so an older incident has none.
	Recorded bool `json:"recorded"`
}

func (s *Server) getIncident(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil || id <= 0 {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	u := userFrom(r)
	inc, err := s.als().GetIncident(r.Context(), id)
	if err != nil {
		s.notFoundOr(w, err)
		return
	}
	if !seesIncident(u, inc) { // a scoped user sees no hub-wide ones, like the list
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	ds, err := s.als().IncidentDeliveries(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := incidentPage{Incident: inc, Deliveries: ds, Recorded: len(ds) > 0}
	if s.Mon != nil {
		if rule, ok := s.Mon.RulesNow(r.Context()).RuleOf(inc.Rule); ok {
			out.Rule = &rule
		}
	}
	if !u.Scoped && roleRank[u.Role] >= roleRank["admin"] {
		cs, err := s.als().ListChannels(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
		event := monitor.EventProblem
		if inc.Severity == "info" {
			event = monitor.EventInfo
		}
		for _, c := range cs {
			why := monitor.SkipReason(c, monitor.Message{Event: event, Level: inc.Level})
			out.Channels = append(out.Channels, incidentChannel{Name: c.Name, Kind: c.Kind, Enabled: c.Enabled, MinLevel: c.MinLevel, Reaches: why == "", Why: why})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// dismissIncident closes an update failure by hand: it has no way of
// clearing by itself until the next update works. Other incidents clear
// when their problem goes away.
func (s *Server) dismissIncident(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil || id <= 0 {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	u := userFrom(r)
	inc, err := s.als().GetIncident(r.Context(), id)
	if err != nil {
		s.notFoundOr(w, err)
		return
	}
	if !seesIncident(u, inc) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	accessFrom(r).add(inc.HostID)
	if inc.ResolvedAt != nil {
		writeJSON(w, http.StatusOK, inc)
		return
	}
	if !dismissable[inc.Rule] {
		jsonErr(w, http.StatusConflict, "this alert clears by itself when the problem goes away")
		return
	}
	if s.Mon == nil {
		jsonErr(w, http.StatusServiceUnavailable, "alerts aren't running")
		return
	}
	out, ok := s.Mon.Dismiss(r.Context(), id, u.Username)
	if !ok {
		jsonErr(w, http.StatusConflict, "it has already cleared")
		return
	}
	target := inc.Target
	if inc.Host != "" && target != "" {
		target = inc.Host + "/" + target
	} else if inc.Host != "" {
		target = inc.Host
	}
	s.record(r, &u, "alerts.incident_dismissed", target, map[string]any{"incident": id, "rule": inc.Rule})
	writeJSON(w, http.StatusOK, out)
}

// dismissable: alerts about something that failed, which only clear when
// it next works.
var dismissable = map[string]bool{"updateFailed": true, "moveFailed": true, "deployFailed": true, "manualUpdateFailed": true}

// alertFromAudit passes update outcomes the audit log records to the
// monitor: automatic updates, and updates of a host's agent, Docker
// Engine and OS packages.
func (s *Server) alertFromAudit(ctx context.Context, e store.AuditEntry) {
	s.alertActivity(ctx, e)
	if s.Mon == nil || len(e.HostIDs) != 1 {
		return
	}
	kind := map[string]string{
		"update.auto_applied": "auto", "update.auto_failed": "auto", "update.auto_rolled_back": "auto",
		"host.update": "agent", "host.docker_upgrade": "docker", "host.os_upgrade": "os",
	}[e.Action]
	if kind == "" {
		return
	}
	var d map[string]any
	_ = json.Unmarshal(e.Detail, &d)
	errText, _ := d["error"].(string)
	if e.Action == "update.auto_rolled_back" && errText == "" {
		errText = "the new version didn't start properly, so the old one was put back"
	} else if e.Action == "update.auto_rolled_back" {
		errText += " (the old version was put back)"
	}
	// Each kind of host update is its own alert: a working Docker update
	// mustn't clear a failed OS update.
	host, what := e.Target, map[string]string{"agent": "agent", "docker": "Docker Engine", "os": "OS packages"}[kind]
	if kind == "auto" {
		host, what, _ = strings.Cut(e.Target, "/")
	}
	detail := ""
	if from, _ := d["from"].(string); from != "" {
		to, _ := d["to"].(string)
		detail = from + " → " + to
	}
	go s.Mon.UpdateResult(context.WithoutCancel(ctx), e.HostIDs[0], host, what, kind, errText, detail)
}

// ---- rules and channels (admins with every host) ----

type channelView struct {
	store.NotifyChannel
	HasToken bool `json:"hasToken"`
}

func viewChannel(c store.NotifyChannel) channelView {
	return channelView{NotifyChannel: c, HasToken: len(c.Token) > 0}
}

func (s *Server) getNotifications(w http.ResponseWriter, r *http.Request) {
	cs, err := s.als().ListChannels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	views := make([]channelView, 0, len(cs))
	for _, c := range cs {
		views = append(views, viewChannel(c))
	}
	rules := monitor.DefaultRules()
	if s.Mon != nil {
		rules = s.Mon.RulesNow(r.Context())
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules, "channels": views, "kinds": monitor.Kinds, "levels": monitor.Levels})
}

func (s *Server) putAlertRules(w http.ResponseWriter, r *http.Request) {
	// fresh also refuses API tokens: rules can turn every alert off.
	if !s.fresh(w, r) {
		return
	}
	var in monitor.Rules
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.Validate(); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	in.Normalize()
	b, _ := json.Marshal(in)
	if err := s.als().SetSetting(r.Context(), monitor.SettingKey, string(b)); err != nil {
		s.fail(w, err)
		return
	}
	if s.Mon != nil {
		s.Mon.SetRules(in)
	}
	u := userFrom(r)
	s.record(r, &u, "alerts.rules_changed", "", in)
	writeJSON(w, http.StatusOK, in)
}

type channelIn struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	URL        string `json:"url"`   // blank on edit: keep
	Token      string `json:"token"` // blank on edit: keep (clearToken removes it)
	ClearToken bool   `json:"clearToken"`
	Recoveries *bool  `json:"recoveries"`
	Enabled    *bool  `json:"enabled"`
	MinLevel   string `json:"minLevel"` // blank: warning for a new channel, unchanged on edit
}

func checkChannelName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" || len(n) > 80 || strings.IndexFunc(n, unicode.IsControl) >= 0 {
		return "", errors.New("enter a name (up to 80 characters)")
	}
	return n, nil
}

func newChannelID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (s *Server) sealChannel(c *store.NotifyChannel, url, token string) error {
	sl, err := s.sealer()
	if err != nil {
		return err
	}
	if url != "" {
		if c.URL, err = sl.Seal([]byte(url), "channel-url:"+c.ID); err != nil {
			return err
		}
	}
	if token != "" {
		if c.Token, err = sl.Seal([]byte(token), "channel-token:"+c.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) addChannel(w http.ResponseWriter, r *http.Request) {
	// fresh also refuses API tokens: this chooses where alerts go.
	if !s.fresh(w, r) {
		return
	}
	var in channelIn
	if !readJSON(w, r, &in) {
		return
	}
	name, err := checkChannelName(in.Name)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	in.URL, in.Token = strings.TrimSpace(in.URL), strings.TrimSpace(in.Token)
	target, err := monitor.CheckChannel(in.Kind, in.URL, in.Token)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.MinLevel != "" && !monitor.ValidLevel(in.MinLevel) {
		jsonErr(w, http.StatusBadRequest, "the minimum level must be info, warning, error or critical")
		return
	}
	c := store.NotifyChannel{ID: newChannelID(), Name: name, Kind: in.Kind, Target: target, Recoveries: in.Recoveries == nil || *in.Recoveries, Enabled: in.Enabled == nil || *in.Enabled, MinLevel: in.MinLevel}
	if err := s.sealChannel(&c, in.URL, in.Token); err != nil {
		s.fail(w, err)
		return
	}
	u := userFrom(r)
	out, err := s.als().CreateChannel(r.Context(), c, u.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.record(r, &u, "alerts.channel_added", name, map[string]string{"kind": in.Kind, "target": target})
	writeJSON(w, http.StatusCreated, viewChannel(out))
}

func (s *Server) updateChannel(w http.ResponseWriter, r *http.Request) {
	if !s.fresh(w, r) {
		return
	}
	id := r.PathValue("nid")
	if !validUUID(id) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	var in channelIn
	if !readJSON(w, r, &in) {
		return
	}
	cur, err := s.als().GetChannel(r.Context(), id)
	if err != nil {
		s.notFoundOr(w, err)
		return
	}
	c := cur
	c.URL, c.Token = nil, nil
	if in.Name != "" {
		if c.Name, err = checkChannelName(in.Name); err != nil {
			jsonErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if in.Kind != "" {
		c.Kind = in.Kind
	}
	if in.MinLevel != "" {
		if !monitor.ValidLevel(in.MinLevel) {
			jsonErr(w, http.StatusBadRequest, "the minimum level must be info, warning, error or critical")
			return
		}
		c.MinLevel = in.MinLevel
	}
	in.URL, in.Token = strings.TrimSpace(in.URL), strings.TrimSpace(in.Token)
	// Check against what will be saved: the new URL and token, or the old.
	url, token := in.URL, in.Token
	if url == "" || (token == "" && !in.ClearToken && len(cur.Token) > 0) {
		old, err := s.openChannel(cur)
		if err != nil {
			jsonErr(w, http.StatusConflict, "couldn't read the saved address: enter it again")
			return
		}
		if url == "" {
			url = old.URL
		}
		if token == "" && !in.ClearToken {
			token = old.Token
		}
	}
	if c.Target, err = monitor.CheckChannel(c.Kind, url, token); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Recoveries != nil {
		c.Recoveries = *in.Recoveries
	}
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	}
	if err := s.sealChannel(&c, in.URL, in.Token); err != nil {
		s.fail(w, err)
		return
	}
	out, err := s.als().UpdateChannel(r.Context(), c, in.ClearToken && in.Token == "")
	if err != nil {
		s.notFoundOr(w, err)
		return
	}
	u := userFrom(r)
	s.record(r, &u, "alerts.channel_changed", out.Name, map[string]any{"kind": out.Kind, "target": out.Target, "enabled": out.Enabled, "minLevel": out.MinLevel})
	writeJSON(w, http.StatusOK, viewChannel(out))
}

func (s *Server) deleteChannel(w http.ResponseWriter, r *http.Request) {
	if !s.fresh(w, r) {
		return
	}
	id := r.PathValue("nid")
	if !validUUID(id) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	name, err := s.als().DeleteChannel(r.Context(), id)
	if err != nil {
		s.notFoundOr(w, err)
		return
	}
	u := userFrom(r)
	s.record(r, &u, "alerts.channel_removed", name, nil)
	w.WriteHeader(http.StatusNoContent)
}

// Unseal opens a secret sealed with the hub's key (the monitor's channels).
func (s *Server) Unseal(sealed []byte, context string) ([]byte, error) {
	sl, err := s.sealer()
	if err != nil {
		return nil, err
	}
	return sl.Open(sealed, context)
}

// openChannel unseals a saved channel's URL and token.
func (s *Server) openChannel(c store.NotifyChannel) (monitor.Channel, error) {
	sl, err := s.sealer()
	if err != nil {
		return monitor.Channel{}, err
	}
	return (&monitor.Monitor{Unseal: sl.Open}).OpenChannel(c)
}

type testResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// testChannel sends a test message to a saved channel now.
func (s *Server) testChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("nid")
	if !validUUID(id) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	c, err := s.als().GetChannel(r.Context(), id)
	if err != nil {
		s.notFoundOr(w, err)
		return
	}
	if s.Mon == nil {
		jsonErr(w, http.StatusServiceUnavailable, "alerts aren't running")
		return
	}
	ch, err := s.openChannel(c)
	if err != nil {
		writeJSON(w, http.StatusOK, testResult{Error: "couldn't read the saved address: enter it again"})
		return
	}
	u := userFrom(r)
	res := testResult{OK: true}
	if err := s.Mon.Send(r.Context(), ch, s.Mon.TestMessage(u.Username)); err != nil {
		res = testResult{Error: err.Error()}
	}
	_ = s.als().ChannelSent(context.WithoutCancel(r.Context()), c.ID, time.Now(), res.Error)
	s.record(r, &u, "alerts.channel_tested", c.Name, map[string]any{"kind": c.Kind, "target": c.Target, "ok": res.OK})
	writeJSON(w, http.StatusOK, res)
}

// testNewChannel sends a test message to a channel before it's saved.
func (s *Server) testNewChannel(w http.ResponseWriter, r *http.Request) {
	// fresh also refuses API tokens: this sends to any address entered.
	if !s.fresh(w, r) {
		return
	}
	var in channelIn
	if !readJSON(w, r, &in) {
		return
	}
	in.URL, in.Token = strings.TrimSpace(in.URL), strings.TrimSpace(in.Token)
	target, err := monitor.CheckChannel(in.Kind, in.URL, in.Token)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := checkTestTarget(r.Context(), in.URL); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.Mon == nil {
		jsonErr(w, http.StatusServiceUnavailable, "alerts aren't running")
		return
	}
	u := userFrom(r)
	res := testResult{OK: true}
	if err := s.Mon.Send(r.Context(), monitor.Channel{Name: "test", Kind: in.Kind, URL: in.URL, Token: in.Token}, s.Mon.TestMessage(u.Username)); err != nil {
		res = testResult{Error: err.Error()}
	}
	s.record(r, &u, "alerts.channel_tested", "", map[string]any{"kind": in.Kind, "target": target, "ok": res.OK})
	writeJSON(w, http.StatusOK, res)
}
