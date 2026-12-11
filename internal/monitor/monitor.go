// Package monitor keeps trends and raises alerts. Everything it uses is
// what agents already send the hub (snapshots, host load, Docker events)
// plus the hub's own update results: it never asks an agent for more.
//
// Trends: each snapshot adds to a 5-minute point per host and per
// container, written to Postgres in one statement every 5 minutes and
// summed up into hourly and daily points (see store/trends.go).
//
// Alerts: every TickEvery the rules look at the fleet. A problem opens an
// incident once it has lasted its rule's time, sends one message, and
// sends one more when it clears. A problem that comes back within
// ReopenWindow reopens the same incident, and at most one message about
// an incident starting goes out per Cooldown, unless it was said to be over.
package monitor

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

const (
	TickEvery    = 30 * time.Second
	Bucket       = 5 * time.Minute
	ReopenWindow = 30 * time.Minute
	Cooldown     = time.Hour
	// StartGrace: no "offline" alerts this soon after the hub starts, while
	// agents reconnect.
	StartGrace = 10 * time.Minute
	// KeepIncidents is how long ended incidents stay in the list.
	KeepIncidents = 90 * 24 * time.Hour
	// UpdateFailedFor: an update failure nobody dismissed closes by itself.
	UpdateFailedFor = 7 * 24 * time.Hour
	// SignInWindow: failed sign-ins are counted over this long.
	SignInWindow = 10 * time.Minute
)

type signIn struct {
	at  time.Time
	who string
}

// Store is what the monitor saves and reads (store.Store in the hub).
type Store interface {
	AddTrendPoints(ctx context.Context, ps []store.TrendPoint) error
	RollupTrends(ctx context.Context, now time.Time) error
	TrendPoints(ctx context.Context, hostID, container string, level int, since time.Time) ([]store.TrendPoint, error)
	HostTrendPoints(ctx context.Context, level int, since time.Time) ([]store.TrendPoint, error)
	StorageLows(ctx context.Context, since time.Time) (map[string]map[string]int64, error)
	OpenIncidents(ctx context.Context, clearedSince time.Time) ([]store.Incident, error)
	SaveIncident(ctx context.Context, i *store.Incident) error
	PurgeIncidents(ctx context.Context, before time.Time) (int64, error)
	ListHosts(ctx context.Context) ([]store.Host, error)
	ListChannels(ctx context.Context) ([]store.NotifyChannel, error)
	ChannelSent(ctx context.Context, id string, at time.Time, errText string) error
	AddDelivery(ctx context.Context, d store.Delivery) error
	Setting(ctx context.Context, key string) (string, error)
}

type Monitor struct {
	DB  Store
	Reg *registry.Registry
	Log *slog.Logger
	// Unseal opens a channel's sealed URL or token (see regcred).
	Unseal func(sealed []byte, context string) ([]byte, error)
	// Link returns the hub's address for messages, or "".
	Link func() string
	// Changed is called when open incidents change (to refresh browsers).
	Changed func()
	// Audit records incidents in the audit log.
	Audit func(store.AuditEntry)
	// Client sends webhooks; nil uses a client with a 10 s timeout that
	// doesn't follow redirects.
	Client *http.Client

	now    func() time.Time
	loadOf func(hostID string) *registry.HostLoad // test hook; nil uses Reg.Load
	heard  func(a *registry.Agent) time.Time      // test hook; nil uses the agent's last message

	mu      sync.Mutex
	started time.Time
	rules   *Rules

	// trends
	acc      map[series]*accum
	closed   []store.TrendPoint
	hostAt   map[string]int64 // last host sample recorded, per host
	memTotal map[string]int64 // each host's memory, from its hello
	capped   map[string]bool  // hosts whose container series were capped (logged once)

	// incidents
	loaded   bool
	open     map[string]*store.Incident // by key
	recent   map[string]*store.Incident // cleared within ReopenWindow
	told     map[string]bool            // the open incident's start was announced
	pending  map[string]time.Time       // condition true since (not open yet)
	clearing map[string]time.Time       // open incident's condition false since
	state    map[string]string          // host/container: last state seen
	seen     map[string]time.Time       // host: last check that found its agent connected
	dies     map[string][]time.Time     // host/container: recent "die" events
	sick     map[string]time.Time       // host/container: when its health check last turned unhealthy
	ooms     map[string]time.Time       // host/container: last "oom" event
	lows     map[string]map[string]int64
	lowsAt   time.Time
	fcast    map[string]*forecast
	fcastAt  time.Time
	hosts    []store.Host
	hostsAt  time.Time

	signIns    []signIn // failed sign-ins within SignInWindow
	signInTold time.Time

	queue chan Message
}

func (m *Monitor) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Monitor) init() {
	if m.acc != nil {
		return
	}
	m.acc = map[series]*accum{}
	m.hostAt = map[string]int64{}
	m.memTotal = map[string]int64{}
	m.open = map[string]*store.Incident{}
	m.recent = map[string]*store.Incident{}
	m.told = map[string]bool{}
	m.pending = map[string]time.Time{}
	m.clearing = map[string]time.Time{}
	m.state = map[string]string{}
	m.seen = map[string]time.Time{}
	m.dies = map[string][]time.Time{}
	m.sick = map[string]time.Time{}
	m.ooms = map[string]time.Time{}
	m.fcast = map[string]*forecast{}
	if m.queue == nil {
		m.queue = make(chan Message, 200)
	}
	if m.started.IsZero() {
		m.started = m.clock()
	}
}

// Run records trends and checks the rules until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	m.mu.Lock()
	m.init()
	m.mu.Unlock()
	go m.deliver(ctx)
	t := time.NewTicker(TickEvery)
	defer t.Stop()
	lastRollup := time.Time{}
	lastPurge := time.Time{}
	hosts := m.connectedHosts()
	for {
		changed := m.Reg.Changed() // subscribe before comparing, so no change is missed
		select {
		case <-ctx.Done():
			m.flush(context.WithoutCancel(ctx), true)
			return
		case <-changed:
			// A host connecting clears its "offline" alert now, not at the
			// next check. Other changes (snapshots) wait for the tick.
			if now := m.connectedHosts(); now != hosts {
				hosts = now
				m.Check(ctx)
			}
			continue
		case <-t.C:
		}
		hosts = m.connectedHosts()
		now := m.clock()
		m.flush(ctx, false)
		if now.Sub(lastRollup) >= time.Hour || (lastRollup.Hour() != now.Hour() && now.Minute() >= 2) {
			if err := m.DB.RollupTrends(ctx, now); err != nil {
				m.Log.Warn("trends: sum up", "err", err)
			} else {
				lastRollup = now
			}
		}
		if now.Sub(lastPurge) >= 24*time.Hour {
			if _, err := m.DB.PurgeIncidents(ctx, now.Add(-KeepIncidents)); err != nil {
				m.Log.Warn("alerts: delete old incidents", "err", err)
			} else {
				lastPurge = now
			}
		}
		m.Check(ctx)
	}
}

// connectedHosts lists the hosts with an agent connected, as one string to
// compare.
func (m *Monitor) connectedHosts() string {
	var b strings.Builder
	for _, a := range m.Reg.All() {
		b.WriteString(a.HostID)
		b.WriteByte(',')
	}
	return b.String()
}

// RulesNow returns the current rules (loading them the first time).
func (m *Monitor) RulesNow(ctx context.Context) Rules {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rulesLocked(ctx)
}

func (m *Monitor) rulesLocked(ctx context.Context) Rules {
	if m.rules == nil {
		raw, err := m.DB.Setting(ctx, SettingKey)
		if err != nil {
			m.Log.Warn("alerts: load the rules", "err", err)
			return DefaultRules()
		}
		r := ParseRules(raw)
		m.rules = &r
	}
	return *m.rules
}

// SetRules uses new rules from the next check (the caller saved them).
func (m *Monitor) SetRules(r Rules) {
	m.mu.Lock()
	m.rules = &r
	m.mu.Unlock()
}

// Open returns the open incidents, oldest first.
func (m *Monitor) Open() []store.Incident {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]store.Incident, 0, len(m.open))
	for _, i := range m.open {
		out = append(out, *i)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].OpenedAt.Before(out[b].OpenedAt) })
	return out
}

// load reads open and recently cleared incidents once; callers hold m.mu.
func (m *Monitor) load(ctx context.Context) bool {
	if m.loaded {
		return true
	}
	now := m.clock()
	is, err := m.DB.OpenIncidents(ctx, now.Add(-ReopenWindow))
	if err != nil {
		m.Log.Warn("alerts: load open incidents", "err", err)
		return false
	}
	for i := range is {
		inc := &is[i]
		if inc.ResolvedAt == nil {
			m.open[inc.Key] = inc
			m.told[inc.Key] = inc.NotifiedAt != nil
			m.pending[inc.Key] = inc.OpenedAt
		} else {
			m.recent[inc.Key] = inc
		}
	}
	m.loaded = true
	if len(m.open) > 0 {
		m.changed() // browsers show the open ones from the start
	}
	return true
}

func incidentKey(rule, hostID, target string) string {
	return rule + "/" + hostID + "/" + target
}

// cond is what a rule found about one thing this check.
type cond int

const (
	active cond = iota // the problem is there
	clear              // it's gone
	band               // not a problem, but not clearly over either: an open incident stays open
	hold               // no fresh data: leave everything as it is
)

// finding is one rule's verdict on one host or container.
type finding struct {
	rule    string
	hostID  string
	host    string
	target  string // container name, or "" for the host
	cond    cond
	sustain time.Duration // how long it must last before an incident opens
	clearIn time.Duration // how long it must be gone before the incident clears
	title   string
	detail  string
	// began: when the problem really began, if known better than "the
	// first check that saw it" (an event's time, the last check that found
	// a host connected). ended: likewise for when it went away.
	began time.Time
	ended time.Time
}

func (f finding) key() string { return incidentKey(f.rule, f.hostID, f.target) }

// apply acts on a finding; callers hold m.mu.
func (m *Monitor) apply(ctx context.Context, f finding, now time.Time) {
	k := f.key()
	inc := m.open[k]
	switch f.cond {
	case hold:
		return
	case active:
		delete(m.clearing, k)
		since, ok := m.pending[k]
		if !ok {
			since = now
		}
		if !f.began.IsZero() && f.began.Before(since) && !f.began.After(now) {
			since = f.began
		}
		m.pending[k] = since
		if inc != nil {
			// Keep the text current; a figure that changes every check
			// (a CPU average) is saved at most every few minutes.
			if inc.Title != f.title || inc.Host != f.host || (inc.Detail != f.detail && now.Sub(inc.UpdatedAt) >= 5*time.Minute) {
				inc.Title, inc.Detail, inc.Host, inc.UpdatedAt = f.title, f.detail, f.host, now
				m.save(ctx, inc)
				m.changed()
			}
			return
		}
		if now.Sub(since) >= f.sustain {
			m.start(ctx, f, since, now)
		}
	case clear, band:
		delete(m.pending, k)
		if inc == nil || f.cond == band {
			delete(m.clearing, k)
			return
		}
		since, ok := m.clearing[k]
		if !ok {
			since = now
			if !f.ended.IsZero() && f.ended.Before(now) && f.ended.After(inc.OpenedAt) {
				since = f.ended
			}
			m.clearing[k] = since
		}
		if now.Sub(since) >= f.clearIn {
			// It ended when it was first seen gone, not after the wait.
			m.resolveAt(ctx, inc, "", false, since, now)
		}
	}
}

// start opens an incident for a problem that began at began, or reopens
// one that cleared a moment ago (keeping when it first began).
func (m *Monitor) start(ctx context.Context, f finding, began, now time.Time) {
	k := f.key()
	inc := m.recent[k]
	if inc != nil {
		delete(m.recent, k)
		inc.ResolvedAt, inc.ResolvedBy = nil, ""
		inc.Reopened++
		inc.Title, inc.Detail, inc.Host, inc.UpdatedAt = f.title, f.detail, f.host, now
		inc.Level = levelOf(m.rulesLocked(ctx), f.rule)
	} else {
		inc = &store.Incident{Rule: f.rule, Key: k, Severity: "problem", Level: levelOf(m.rulesLocked(ctx), f.rule), HostID: f.hostID, Host: f.host, Target: f.target,
			Title: f.title, Detail: f.detail, OpenedAt: began, UpdatedAt: now}
	}
	m.open[k] = inc
	m.told[k] = false
	delete(m.clearing, k)
	tell := inc.NotifiedAt == nil || now.Sub(*inc.NotifiedAt) >= Cooldown
	if tell {
		t := now
		inc.NotifiedAt = &t
		m.told[k] = true
	}
	m.save(ctx, inc) // first, so the message carries its ID
	if tell {
		m.sendStart(inc, now)
	}
	m.audit("alert.opened", inc)
	m.changed()
}

// announce sends the message that an incident started (again, after the
// cooldown); callers hold m.mu and save the incident.
func (m *Monitor) announce(inc *store.Incident, now time.Time) {
	t := now
	inc.NotifiedAt = &t
	m.told[inc.Key] = true
	m.sendStart(inc, now)
}

// sendStart says the incident started, and how long ago the problem began
// (details hold no times, so they never go stale or need a time zone).
func (m *Monitor) sendStart(inc *store.Incident, now time.Time) {
	body := inc.Detail
	if ago := now.Sub(inc.OpenedAt); ago >= time.Minute {
		body = strings.TrimSpace(body + " It began " + human(ago) + " ago.")
	}
	m.send(Message{Event: EventProblem, Level: inc.Level, Title: inc.Title, Body: body, Rule: inc.Rule, Host: inc.Host, Target: inc.Target, IncidentID: inc.ID, At: inc.OpenedAt})
}

// resolve ends an incident. by is who dismissed it or why it closed ("" when
// the problem went away); quiet sends no message.
func (m *Monitor) resolve(ctx context.Context, inc *store.Incident, by string, quiet bool, now time.Time) {
	m.resolveAt(ctx, inc, by, quiet, now, now)
}

// resolveAt ends an incident whose problem went away at ended.
func (m *Monitor) resolveAt(ctx context.Context, inc *store.Incident, by string, quiet bool, ended, now time.Time) {
	k := inc.Key
	if ended.Before(inc.OpenedAt) {
		ended = inc.OpenedAt
	}
	t := ended
	inc.ResolvedAt, inc.ResolvedBy, inc.UpdatedAt = &t, by, now
	delete(m.open, k)
	delete(m.clearing, k)
	delete(m.pending, k)
	if inc.Severity == "problem" && by == "" {
		m.recent[k] = inc
	}
	if m.told[k] && !quiet {
		body := "It lasted " + human(ended.Sub(inc.OpenedAt)) + "."
		if by != "" {
			body = "Dismissed by " + by + " after " + human(ended.Sub(inc.OpenedAt)) + "."
		} else if ago := now.Sub(ended); ago >= time.Minute {
			body += " It ended " + human(ago) + " ago."
		}
		// Having said it's over, say so if it comes back, however soon.
		inc.NotifiedAt = nil
		m.send(Message{Event: EventRecovery, Level: inc.Level, Title: "Resolved: " + inc.Title, Body: body, Rule: inc.Rule, Host: inc.Host, Target: inc.Target, IncidentID: inc.ID, At: ended})
	}
	delete(m.told, k)
	m.save(ctx, inc)
	m.audit("alert.resolved", inc)
	m.changed()
}

// notice records something that happened (an automatic update) and sends
// it, as an incident that's over at once.
func (m *Monitor) notice(ctx context.Context, f finding, now time.Time) {
	t := now
	inc := &store.Incident{Rule: f.rule, Key: f.key(), Severity: "info", Level: levelOf(m.rulesLocked(ctx), f.rule), HostID: f.hostID, Host: f.host, Target: f.target,
		Title: f.title, Detail: f.detail, OpenedAt: now, UpdatedAt: now, ResolvedAt: &t, NotifiedAt: &t}
	m.save(ctx, inc)
	m.send(Message{Event: EventInfo, Level: inc.Level, Title: inc.Title, Body: inc.Detail, Rule: inc.Rule, Host: inc.Host, Target: inc.Target, IncidentID: inc.ID, At: now})
}

func (m *Monitor) save(ctx context.Context, inc *store.Incident) {
	// Callers hold m.mu, which snapshots wait on: never wait long.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := m.DB.SaveIncident(ctx, inc); err != nil {
		m.Log.Warn("alerts: save incident", "title", inc.Title, "err", err)
	}
}

func (m *Monitor) audit(action string, inc *store.Incident) {
	if m.Audit == nil {
		return
	}
	e := store.AuditEntry{Actor: "TainerHub", Action: action, Target: auditTarget(inc)}
	if inc.HostID != "" {
		e.HostIDs = []string{inc.HostID}
	}
	d := map[string]string{"rule": inc.Rule, "title": inc.Title, "incident": strconv.FormatInt(inc.ID, 10)}
	if inc.ResolvedBy != "" {
		d["by"] = inc.ResolvedBy
	}
	e.Detail, _ = json.Marshal(d)
	m.Audit(e)
}

func auditTarget(inc *store.Incident) string {
	if inc.Target == "" {
		return inc.Host
	}
	return inc.Host + "/" + inc.Target
}

func (m *Monitor) changed() {
	if m.Changed != nil {
		go m.Changed()
	}
}

// failureLocked opens, updates or clears an incident that comes from an
// outcome (an update or a move) rather than from a check: errText is ""
// when it worked.
func (m *Monitor) failureLocked(ctx context.Context, f finding, on bool, errText string, now time.Time) {
	k := f.key()
	if errText == "" {
		if inc := m.open[k]; inc != nil {
			m.resolve(ctx, inc, "", false, now)
		}
		return
	}
	if !on {
		return
	}
	f.detail = clip(errText, 400)
	if inc := m.open[k]; inc != nil {
		inc.Title, inc.Detail, inc.UpdatedAt = f.title, f.detail, now
		if inc.NotifiedAt == nil || now.Sub(*inc.NotifiedAt) >= Cooldown {
			m.announce(inc, now)
		}
		m.save(ctx, inc)
		m.changed()
		return
	}
	m.start(ctx, f, now, now)
}

// MoveResult takes the outcome of moving a stack or container (kind) called
// name away from host: errText is "" when it worked. A failed move is
// undone, so the alert is about the old host, where it still is.
func (m *Monitor) MoveResult(ctx context.Context, hostID, host, name, kind, errText string) {
	m.Outcome(ctx, "moveFailed", hostID, host, name, "Moving "+kind+" "+name+" from "+host+" failed", errText)
}

// Outcome takes the result of something that can fail (rule names the
// failure, one of eventRules): a failure opens an incident about target on
// the host, or updates it; success clears it.
func (m *Monitor) Outcome(ctx context.Context, rule, hostID, host, target, title, errText string) {
	now := m.clock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	if !m.load(ctx) {
		return
	}
	r := m.rulesLocked(ctx)
	f := finding{rule: rule, hostID: hostID, host: host, target: target, title: title}
	m.failureLocked(ctx, f, ruleOn(r, rule), errText, now)
}

// Activity records something that happened (a deploy, a new user) as a
// notice, if its rule is on.
func (m *Monitor) Activity(ctx context.Context, rule, hostID, host, target, title, detail string) {
	now := m.clock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	if !ruleOn(m.rulesLocked(ctx), rule) {
		return
	}
	m.notice(ctx, finding{rule: rule, hostID: hostID, host: host, target: target, title: title, detail: detail}, now)
}

// SignInFailed counts a failed sign-in. When as many as the rule's number
// fail within SignInWindow, a notice goes out, at most once per window.
//
// who is the account tried, or "" when the name isn't an account: anyone
// can type anything there (a password by mistake, or markdown that would
// show as a link in a chat channel), so only account names are told, and
// only ones made of safe characters.
func (m *Monitor) SignInFailed(ctx context.Context, who string) {
	now := m.clock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	r := m.rulesLocked(ctx)
	if !r.SignInFailures.On {
		return
	}
	if !safeName.MatchString(who) {
		who = ""
	}
	keep := m.signIns[:0]
	for _, f := range m.signIns {
		if now.Sub(f.at) < SignInWindow {
			keep = append(keep, f)
		}
	}
	m.signIns = append(keep, signIn{at: now, who: who})
	if len(m.signIns) < int(r.SignInFailures.Value) || now.Sub(m.signInTold) < SignInWindow {
		return
	}
	m.signInTold = now
	names := map[string]bool{}
	var list []string
	unknown := 0
	for _, f := range m.signIns {
		switch {
		case f.who == "":
			unknown++
		case !names[f.who] && len(list) < 5:
			names[f.who] = true
			list = append(list, f.who)
		}
	}
	detail := "Someone may be guessing passwords."
	switch unknown {
	case 0:
	case 1:
		detail = "1 try used a name that isn't an account here. " + detail
	default:
		detail = strconv.Itoa(unknown) + " tries used names that aren't accounts here. " + detail
	}
	if len(list) > 0 {
		detail = "Accounts tried: " + strings.Join(list, ", ") + ". " + detail
	}
	m.notice(ctx, finding{rule: "signInFailures", title: strconv.Itoa(len(m.signIns)) + " failed sign-ins in the last 10 minutes", detail: detail}, now)
}

// safeName is what an account name told in a sign-in notice may hold
// (usernames are 2-32 letters, digits, dots, dashes and underscores).
var safeName = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)

// MoveDismissed closes a move's alert when its note is dismissed.
func (m *Monitor) MoveDismissed(ctx context.Context, hostID, name, by string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	if !m.load(ctx) {
		return
	}
	if inc := m.open[(finding{rule: "moveFailed", hostID: hostID, target: name}).key()]; inc != nil {
		m.resolve(ctx, inc, by, false, m.clock())
	}
}

// Dismiss closes an open incident by hand (update failures, which have no
// way of clearing by themselves until the next update).
func (m *Monitor) Dismiss(ctx context.Context, id int64, by string) (store.Incident, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, inc := range m.open {
		if inc.ID == id {
			m.resolve(ctx, inc, by, false, m.clock())
			return *inc, true
		}
	}
	return store.Incident{}, false
}

// Event takes a Docker event an agent reported.
func (m *Monitor) Event(hostID string, ev wire.DockerEvent) {
	if ev.Name == "" || (ev.Type != "" && ev.Type != "container") {
		return
	}
	switch ev.Action {
	case "die", "oom", "health_status: unhealthy", "health_status: healthy":
	default:
		return
	}
	now := m.clock()
	k := hostID + "/" + ev.Name
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	// Times are when the hub got the event (agents send them at once), so
	// an agent's clock being off doesn't matter.
	switch ev.Action {
	case "oom":
		m.ooms[k] = now
		return
	case "health_status: unhealthy":
		if _, ok := m.sick[k]; !ok && m.sickCount(hostID) < MaxSickPerHost {
			m.sick[k] = now
		}
		return
	case "health_status: healthy":
		delete(m.sick, k)
		return
	}
	ds := append(m.dies[k], now)
	for len(ds) > 0 && now.Sub(ds[0]) > 15*time.Minute {
		ds = ds[1:]
	}
	if len(ds) > 20 {
		ds = ds[len(ds)-20:]
	}
	m.dies[k] = ds
}

// UpdateResult takes the outcome of an update: an automatic one of a
// container or stack (what is its name), or of a host's agent, Docker
// Engine or OS packages. errText is "" when it worked.
func (m *Monitor) UpdateResult(ctx context.Context, hostID, host, what, kind string, errText, detail string) {
	now := m.clock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	if !m.load(ctx) {
		return
	}
	r := m.rulesLocked(ctx)
	f := finding{rule: "updateFailed", hostID: hostID, host: host, target: what, title: updateFailedTitle(kind, what, host)}
	m.failureLocked(ctx, f, r.UpdateFailed.On, errText, now)
	if errText != "" {
		return
	}
	if kind == "auto" && r.UpdateApplied.On {
		f.rule = "updateApplied"
		f.title = what + " on " + host + " was updated automatically"
		f.detail = detail
		m.notice(ctx, f, now)
	}
}
