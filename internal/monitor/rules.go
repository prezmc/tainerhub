package monitor

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Fresh: a snapshot or load sample older than this says nothing about now.
const Fresh = 15 * time.Minute

const (
	gib = 1 << 30 // memory and host disks are shown in these, like the Hosts page
	gb  = 1e9     // container storage in these, like the Disk column and docker system df
)

// eventRules open from an event, not from what a check sees, so a check
// never clears them.
var eventRules = map[string]bool{"updateFailed": true, "moveFailed": true, "deployFailed": true, "manualUpdateFailed": true}

// Check looks at the fleet and opens and clears incidents.
func (m *Monitor) Check(ctx context.Context) {
	now := m.clock()
	m.mu.Lock()
	m.init()
	if !m.load(ctx) {
		m.mu.Unlock()
		return
	}
	needHosts := m.hosts == nil || now.Sub(m.hostsAt) >= 2*time.Minute
	needLows := now.Sub(m.lowsAt) >= time.Hour
	needFcast := now.Sub(m.fcastAt) >= time.Hour
	r := m.rulesLocked(ctx)
	m.mu.Unlock()

	// Database reads happen without the lock: snapshots keep arriving.
	var hosts []store.Host
	if needHosts {
		hs, err := m.DB.ListHosts(ctx)
		if err != nil {
			m.Log.Warn("alerts: list hosts", "err", err)
			return
		}
		hosts = hs
	}
	var lows map[string]map[string]int64
	if needLows && r.StorageGrowth.On {
		l, err := m.DB.StorageLows(ctx, now.Add(-24*time.Hour))
		if err != nil {
			m.Log.Warn("alerts: storage history", "err", err)
		} else {
			lows = l
		}
	}
	var fc map[string]*forecast
	if needFcast && r.DiskForecast.On {
		fc = m.forecasts(ctx, now)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if hosts != nil {
		m.hosts, m.hostsAt = hosts, now
	}
	if lows != nil {
		m.lows, m.lowsAt = lows, now
	}
	if fc != nil {
		m.fcast, m.fcastAt = fc, now
	}

	seen := map[string]bool{}
	connected := map[string]bool{}
	fresh := map[string]bool{} // connected with a recent snapshot
	known := map[string]bool{}
	use := func(f finding) {
		seen[f.key()] = true
		m.apply(ctx, f, now)
	}
	agents := map[string]*registry.Agent{}
	for _, a := range m.Reg.All() {
		agents[a.HostID] = a
	}
	for _, h := range m.hosts {
		known[h.ID] = true
		a := agents[h.ID]
		if a == nil {
			if r.Offline.On {
				use(m.offline(h, r, now))
			}
			continue
		}
		connected[h.ID] = true
		// When the hub last heard from it (agents ping every 20 s). An
		// agent switched off without closing its connection stays
		// connected until the hub gives up on it (90 s of silence), so
		// "connected" alone would start the offline wait late.
		st := a.Status()
		heard := now
		if m.heard != nil {
			heard = m.heard(a)
		} else if t := st.LastSeen; !t.IsZero() && t.Before(now) {
			heard = t
		}
		m.seen[h.ID] = heard
		if r.Offline.On {
			// Back as soon as it reconnects.
			use(finding{rule: "offline", hostID: h.ID, host: h.Name, cond: clear, ended: a.ConnectedAt})
		}
		if st.Hello != nil && st.Hello.MemTotal > 0 {
			m.memTotal[h.ID] = st.Hello.MemTotal
		}
		for _, f := range m.hostRules(h, r, now) {
			use(f)
		}
		if st.SnapshotAt.IsZero() || now.Sub(st.SnapshotAt) > Fresh {
			continue
		}
		fresh[h.ID] = true
		for _, f := range m.containerRules(h, st.Containers, st.SnapshotAt, r, now) {
			use(f)
		}
	}

	// Open incidents no rule spoke about this time.
	for k, inc := range m.open {
		if seen[k] {
			continue
		}
		switch {
		case inc.HostID == "" || !known[inc.HostID]:
			m.resolve(ctx, inc, "host removed", true, now)
		case !ruleOn(r, inc.Rule):
			m.resolve(ctx, inc, "alert turned off", true, now)
		case eventRules[inc.Rule]:
			if now.Sub(inc.OpenedAt) >= UpdateFailedFor {
				m.resolve(ctx, inc, "expired", true, now)
			}
		case inc.Target != "" && fresh[inc.HostID]:
			// The container is gone (removed or renamed).
			m.apply(ctx, finding{rule: inc.Rule, hostID: inc.HostID, host: inc.Host, target: inc.Target, cond: clear}, now)
		}
	}
	// A problem that came back later than Cooldown after its last message
	// while it was being kept quiet gets its message now.
	for k, inc := range m.open {
		if !m.told[k] && (inc.NotifiedAt == nil || now.Sub(*inc.NotifiedAt) >= Cooldown) {
			m.announce(inc, now)
			m.save(ctx, inc)
		}
	}
	for k, inc := range m.recent {
		if inc.ResolvedAt == nil || now.Sub(*inc.ResolvedAt) > ReopenWindow {
			delete(m.recent, k)
		}
	}
	for k := range m.pending {
		if !seen[k] && m.open[k] == nil {
			delete(m.pending, k)
		}
	}
	for k := range m.state {
		host, _, _ := strings.Cut(k, "/")
		if !known[host] {
			delete(m.state, k)
		}
	}
	for k, ds := range m.dies {
		if len(ds) == 0 || now.Sub(ds[len(ds)-1]) > 15*time.Minute {
			delete(m.dies, k)
		}
	}
	for k := range m.sick {
		host, _, _ := strings.Cut(k, "/")
		if !known[host] {
			delete(m.sick, k)
		}
	}
	for k, t := range m.ooms {
		if now.Sub(t) > 15*time.Minute {
			delete(m.ooms, k)
		}
	}
}

func ruleOn(r Rules, rule string) bool {
	if p := (&r).byName()[rule]; p != nil {
		return p.On
	}
	return false
}

func (m *Monitor) offline(h store.Host, r Rules, now time.Time) finding {
	f := finding{rule: "offline", hostID: h.ID, host: h.Name}
	if h.LastSeenAt == nil || h.EnrolledAt == nil {
		f.cond = hold // never connected: nothing to miss
		return f
	}
	// The hosts table's time is written when an agent connects and after
	// it disconnects (and the list here is read every few minutes), so
	// while it was connected it's hours old: the last check that found it
	// connected is the better time.
	seen := *h.LastSeenAt
	if t := m.seen[h.ID]; t.After(seen) {
		seen = t
	}
	since := seen
	if since.Before(m.started) {
		// It may have been fine while the hub was down; count from the start.
		since = m.started
	}
	if now.Sub(m.started) < StartGrace || now.Sub(since) < minutes(r.Offline.Value) {
		f.cond = hold
		if m.open[f.key()] != nil {
			f.cond = active
		}
	} else {
		f.cond = active
	}
	f.title = h.Name + " is offline"
	f.detail = "TainerHub has lost contact with its agent."
	f.began = seen
	return f
}

// hostRules: disk, CPU and memory for a connected host.
func (m *Monitor) hostRules(h store.Host, r Rules, now time.Time) []finding {
	var out []finding
	var l *registry.HostLoad
	if m.loadOf != nil {
		l = m.loadOf(h.ID)
	} else {
		l = m.Reg.Load(h.ID)
	}
	fresh := l != nil && now.Sub(l.At) <= 5*time.Minute
	full := fresh && l.At.Sub(l.Since) >= registry.LoadWindow-time.Minute // a whole window of samples

	if r.DiskLow.On {
		f := finding{rule: "diskLow", hostID: h.ID, host: h.Name, sustain: 10 * time.Minute, cond: hold}
		if fresh && l.DiskTotal > 0 {
			free := pct(l.DiskFree, l.DiskTotal)
			switch {
			case free < r.DiskLow.Value:
				f.cond = active
			case free >= r.DiskLow.Value+2:
				f.cond = clear
			default:
				f.cond = band
			}
			f.title = "Disk almost full on " + h.Name
			f.detail = fmt.Sprintf("%.0f%% used: %s free of %s on the disk with the stacks folder.", 100-free, Bytes(l.DiskFree), Bytes(l.DiskTotal))
		}
		out = append(out, f)
	}
	if r.DiskForecast.On {
		f := finding{rule: "diskForecast", hostID: h.ID, host: h.Name, cond: hold}
		if fc := m.fcast[h.ID]; fc != nil && fresh && l.DiskTotal > 0 {
			free := l.DiskFree
			days := math.Inf(1)
			if fc.perDay < 0 {
				days = float64(free) / -fc.perDay
			}
			lowOpen := m.open[incidentKey("diskLow", h.ID, "")] != nil
			switch {
			case days < r.DiskForecast.Value && !lowOpen:
				f.cond = active
			case days >= r.DiskForecast.Value*1.5 || lowOpen:
				f.cond = clear
			default:
				f.cond = band
			}
			d := max(int(days+0.5), 1)
			f.title = fmt.Sprintf("Disk on %s may fill up in about %d day%s", h.Name, d, plural(d))
			f.detail = fmt.Sprintf("Free space fell by about %s a day over %s, and %s is left.", Bytes(int64(-fc.perDay)), human(fc.span), Bytes(free))
		}
		out = append(out, f)
	}
	if r.CPUHigh.On {
		f := finding{rule: "cpuHigh", hostID: h.ID, host: h.Name, clearIn: 5 * time.Minute, cond: hold}
		if full && l.CPU != nil {
			switch {
			case *l.CPU >= r.CPUHigh.Value:
				f.cond = active
			case *l.CPU < r.CPUHigh.Value-10:
				f.cond = clear
			default:
				f.cond = band
			}
			f.title = h.Name + " is very busy"
			f.detail = fmt.Sprintf("CPU averaged %.0f%% over 15 minutes.", *l.CPU)
		}
		out = append(out, f)
	}
	if r.MemLow.On {
		f := finding{rule: "memLow", hostID: h.ID, host: h.Name, clearIn: 5 * time.Minute, cond: hold}
		if total := m.memTotal[h.ID]; full && total > 0 && l.MemAvailable > 0 {
			avail := pct(l.MemAvailable, total)
			switch {
			case avail < r.MemLow.Value:
				f.cond = active
			case avail >= r.MemLow.Value+5:
				f.cond = clear
			default:
				f.cond = band
			}
			f.title = h.Name + " is low on memory"
			f.detail = fmt.Sprintf("Only %.0f%% of its memory was available (%s of %s), on average over 15 minutes.", avail, Bytes(l.MemAvailable), Bytes(total))
		}
		out = append(out, f)
	}
	return out
}

var exitRe = regexp.MustCompile(`^Exited \((-?\d+)\)`)

// ExitCode reads the exit code from Docker's status text ("Exited (1) 2
// minutes ago"); -1 if there is none.
func ExitCode(status string) int {
	if mm := exitRe.FindStringSubmatch(status); mm != nil {
		n, _ := strconv.Atoi(mm[1])
		return n
	}
	return -1
}

// normalStop: exit codes of a container stopped on purpose (SIGTERM, Ctrl-C).
func normalStop(code int) bool { return code == 0 || code == 143 || code == 130 }

// containerRules: restart loops, health, unexpected stops, memory limits
// and storage growth for one host's containers.
func (m *Monitor) containerRules(h store.Host, cs []wire.Container, snapAt time.Time, r Rules, now time.Time) []finding {
	var out []finding
	hostMem := m.memTotal[h.ID]
	for i := range cs {
		c := &cs[i]
		base := finding{hostID: h.ID, host: h.Name, target: c.Name}
		k := h.ID + "/" + c.Name
		who := c.Name + " on " + h.Name
		prev, hadPrev := m.state[k]
		m.state[k] = c.State

		if r.RestartLoop.On {
			f := base
			f.rule, f.clearIn = "restartLoop", 0
			n10 := 0
			for _, t := range m.dies[k] {
				if now.Sub(t) <= 10*time.Minute {
					if n10 == 0 {
						f.began = t // the first stop of the run
					}
					n10++
				}
			}
			n15 := len(m.dies[k])
			switch {
			case n10 >= 3:
				f.cond = active
			case c.State == "restarting":
				f.cond, f.sustain = active, 10*time.Minute
			case n15 == 0:
				f.cond = clear
			default:
				f.cond = band
			}
			f.title = who + " keeps restarting"
			f.detail = fmt.Sprintf("It stopped %d time%s within 10 minutes.", n10, plural(n10))
			if n10 < 3 {
				f.detail, f.began = "Docker keeps restarting it.", time.Time{}
			}
			out = append(out, f)
		}
		if r.Unhealthy.On {
			f := base
			f.rule, f.sustain, f.clearIn = "unhealthy", minutes(r.Unhealthy.Value), time.Minute
			if c.State == "running" && strings.Contains(c.Status, "(unhealthy)") {
				f.cond = active
				f.began = m.sick[k] // when Docker said so, if the hub heard
			} else if t, ok := m.sick[k]; ok && t.After(snapAt) {
				// Docker said unhealthy after this snapshot was taken: wait
				// for the next one.
				f.cond = hold
			} else {
				f.cond = clear
				delete(m.sick, k)
			}
			f.title = who + " is unhealthy"
			f.detail = "Its health check keeps failing."
			out = append(out, f)
		}
		if r.Stopped.On {
			f := base
			f.rule = "stopped"
			code := ExitCode(c.Status)
			exited := c.State == "exited" || c.State == "dead"
			switch {
			case !exited:
				f.cond = clear
			case hadPrev && (prev == "running" || prev == "restarting") && !normalStop(code) && !m.userActed(h.ID, c, now):
				f.cond = active
			default:
				f.cond = band // stays open while it's still stopped
			}
			if ds := m.dies[k]; len(ds) > 0 {
				f.began = ds[len(ds)-1] // when it exited, if the hub heard
			}
			f.title = who + " stopped unexpectedly"
			switch {
			case code == 137 && !m.ooms[k].IsZero():
				f.detail = "It ran out of memory and was killed (exit code 137)."
			case code >= 0:
				f.detail = fmt.Sprintf("It exited with code %d, and nobody stopped it through TainerHub.", code)
			default:
				f.detail = "It stopped, and nobody stopped it through TainerHub."
			}
			out = append(out, f)
		}
		if r.MemLimit.On {
			f := base
			f.rule, f.sustain, f.clearIn = "memLimit", 15*time.Minute, 5*time.Minute
			if c.State == "running" && realLimit(c.MemLimit, hostMem) {
				use := pct(c.Mem, c.MemLimit)
				switch {
				case use >= r.MemLimit.Value:
					f.cond = active
				case use < r.MemLimit.Value-10:
					f.cond = clear
				default:
					f.cond = band
				}
				f.title = who + " is near its memory limit"
				f.detail = fmt.Sprintf("It uses %s of its %s limit (%.0f%%). Near the limit it slows down, and at it the container is killed.", Bytes(c.Mem), Bytes(c.MemLimit), use)
			} else {
				f.cond = clear
			}
			out = append(out, f)
		}
		if r.StorageGrowth.On {
			f := base
			f.rule = "storageGrowth"
			f.cond = hold
			cur, ok := StorageOf(c.Size)
			low, hasLow := m.lows[h.ID][c.Name]
			if ok && hasLow {
				grew := cur - low
				limit := int64(r.StorageGrowth.Value * gb)
				doubled := low > 0 && cur >= 2*low && cur >= 5*gb
				switch {
				case grew >= limit || doubled:
					f.cond = active
				case grew < limit/2:
					f.cond = clear
				default:
					f.cond = band
				}
				f.title = fmt.Sprintf("%s grew by %s in a day", who, Size(grew))
				f.detail = fmt.Sprintf("Its storage (what it wrote, its volumes and folders) went from %s to %s within a day.", Size(low), Size(cur))
			}
			out = append(out, f)
		}
	}
	return out
}

// userActed: someone (or an automatic update) acted on the container or
// its stack in TainerHub in the last 10 minutes, so its stopping was meant.
func (m *Monitor) userActed(hostID string, c *wire.Container, now time.Time) bool {
	for _, a := range m.Reg.Activity(registry.MaxActivity) {
		if now.Sub(a.At) > 10*time.Minute {
			break
		}
		if a.Kind != "user" || a.HostID != hostID {
			continue
		}
		if a.Container == c.Name || (c.Project != "" && a.Container == c.Project) {
			return true
		}
	}
	return false
}

// forecast is how fast a host's disk is filling.
type forecast struct {
	perDay float64 // change in free bytes per day (negative: filling)
	span   time.Duration
}

// forecasts fits a line to each host's free disk space over the last 3
// days (hourly points). Hosts with less than a day of points get none.
func (m *Monitor) forecasts(ctx context.Context, now time.Time) map[string]*forecast {
	ps, err := m.DB.HostTrendPoints(ctx, store.TrendHour, now.Add(-72*time.Hour))
	if err != nil {
		m.Log.Warn("alerts: disk history", "err", err)
		return nil
	}
	by := map[string][]store.TrendPoint{}
	for _, p := range ps {
		if p.Disk != nil && p.DiskTotal != nil {
			by[p.HostID] = append(by[p.HostID], p)
		}
	}
	out := map[string]*forecast{}
	for id, ps := range by {
		if f := fitFree(ps); f != nil {
			out[id] = f
		}
	}
	return out
}

// fitFree is a least-squares line through free space over time.
func fitFree(ps []store.TrendPoint) *forecast {
	if len(ps) < 12 {
		return nil
	}
	span := ps[len(ps)-1].At.Sub(ps[0].At)
	if span < 24*time.Hour {
		return nil
	}
	t0 := ps[0].At
	var sx, sy, sxx, sxy float64
	for _, p := range ps {
		x := p.At.Sub(t0).Hours() / 24
		y := float64(*p.DiskTotal - *p.Disk)
		sx += x
		sy += y
		sxx += x * x
		sxy += x * y
	}
	n := float64(len(ps))
	d := n*sxx - sx*sx
	if d == 0 {
		return nil
	}
	return &forecast{perDay: (n*sxy - sx*sy) / d, span: span}
}

func pct(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return float64(part) * 100 / float64(whole)
}

func minutes(v float64) time.Duration { return time.Duration(v * float64(time.Minute)) }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// human says a duration in words: "45 seconds", "12 minutes", "3 hours", "2 days".
func human(d time.Duration) string {
	switch {
	case d < time.Minute:
		n := max(int(d.Seconds()), 1)
		return fmt.Sprintf("%d second%s", n, plural(n))
	case d < 2*time.Hour:
		n := int(d.Minutes())
		return fmt.Sprintf("%d minute%s", n, plural(n))
	case d < 48*time.Hour:
		n := int(d.Hours())
		return fmt.Sprintf("%d hour%s", n, plural(n))
	}
	n := int(d.Hours() / 24)
	return fmt.Sprintf("%d day%s", n, plural(n))
}

// Bytes says a size the way the web UI does (1024-based, "GB").
func Bytes(n int64) string {
	if n < 0 {
		n = 0
	}
	gb := float64(n) / gib
	switch {
	case gb >= 10:
		return fmt.Sprintf("%.0f GB", gb)
	case gb >= 1:
		return fmt.Sprintf("%.1f GB", gb)
	}
	return fmt.Sprintf("%d MB", int64(math.Round(float64(n)/(1<<20))))
}

// Size says container storage the way the Disk column does (decimal
// units, like docker system df): 999 B, 12 KB, 40 MB, 1.2 GB.
func Size(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v := float64(max(n, 0))
	i := 0
	for v >= 1000 && i < len(units)-1 {
		v /= 1000
		i++
	}
	if i > 0 && v < 10 {
		return fmt.Sprintf("%.1f %s", v, units[i])
	}
	return fmt.Sprintf("%.0f %s", math.Round(v), units[i])
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return strings.TrimSpace(s[:n]) + "…"
}

func updateFailedTitle(kind, what, host string) string {
	switch kind {
	case "auto":
		return "Automatic update of " + what + " on " + host + " failed"
	case "agent":
		return "Updating the agent on " + host + " failed"
	case "docker":
		return "Updating Docker Engine on " + host + " failed"
	case "os":
		return "Updating OS packages on " + host + " failed"
	}
	return "Updating " + what + " on " + host + " failed"
}

// MaxSickPerHost caps the containers per host the hub remembers as
// unhealthy: health events can name containers that don't exist.
const MaxSickPerHost = 1000

// sickCount is how many of a host's containers are remembered as unhealthy.
func (m *Monitor) sickCount(hostID string) int {
	n := 0
	for k := range m.sick {
		if h, _, _ := strings.Cut(k, "/"); h == hostID {
			n++
		}
	}
	return n
}

// pruneSick forgets a host's unhealthy containers that its snapshot doesn't
// list, unless Docker said so after the snapshot was taken (see
// containerRules).
func (m *Monitor) pruneSick(hostID string, s *wire.Snapshot) {
	if len(m.sick) == 0 {
		return
	}
	names := make(map[string]bool, len(s.Containers))
	for i := range s.Containers {
		names[s.Containers[i].Name] = true
	}
	snapAt := time.Unix(s.At, 0)
	for k, t := range m.sick {
		h, name, _ := strings.Cut(k, "/")
		if h == hostID && !names[name] && !t.After(snapAt) {
			delete(m.sick, k)
		}
	}
}
