package monitor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// MaxContainerSeries caps the containers a host's trends follow in one
// 5-minute period, so an agent reporting endless fake containers can't fill
// the hub's disk. Past it, the first by name are kept.
const MaxContainerSeries = 1000

// maxTrendName: the longest container name trends store (bytes; migration
// 0022 enforces it in the database too).
const maxTrendName = 255

// trendName reports whether a container name can have a trend: a valid
// Docker name, not "" (the host's own series).
func trendName(name string) bool {
	return len(name) <= maxTrendName && wire.ValidContainerRef(name)
}

// series is one host's (container "") or one container's trend.
type series struct {
	host      string
	container string
}

// accum adds up one series' samples for one 5-minute period.
type accum struct {
	start          time.Time
	cpuSum, cpuMax float64
	cpuN           int
	memSum         float64
	memMax         int64
	memN           int
	memTotal       int64
	disk           int64
	hasDisk        bool
	diskTotal      int64
	// network, bytes per second (the host's, or the container's)
	rxSum, txSum float64
	rxMax, txMax int64
	netN         int
	n            int
}

func (a *accum) point(s series) store.TrendPoint {
	p := store.TrendPoint{Level: store.TrendFive, HostID: s.host, Container: s.container, At: a.start, Samples: max(a.n, 1)}
	if a.cpuN > 0 {
		avg, mx := round2(a.cpuSum/float64(a.cpuN)), round2(a.cpuMax)
		p.CPU, p.CPUMax = &avg, &mx
	}
	if a.memN > 0 {
		avg, mx := int64(a.memSum/float64(a.memN)), a.memMax
		p.Mem, p.MemMax = &avg, &mx
	}
	if a.memTotal > 0 {
		v := a.memTotal
		p.MemTotal = &v
	}
	if a.hasDisk {
		v := a.disk
		p.Disk = &v
	}
	if a.diskTotal > 0 {
		v := a.diskTotal
		p.DiskTotal = &v
	}
	if a.netN > 0 {
		rx, tx, rxMax, txMax := int64(a.rxSum/float64(a.netN)+0.5), int64(a.txSum/float64(a.netN)+0.5), a.rxMax, a.txMax
		p.NetRx, p.NetTx, p.NetRxMax, p.NetTxMax = &rx, &tx, &rxMax, &txMax
	}
	return p
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

// Snapshot adds an agent's snapshot to the current 5-minute points. It runs
// on the agent connection's goroutine, so it only updates memory.
func (m *Monitor) Snapshot(hostID string, s *wire.Snapshot) {
	if s == nil {
		return
	}
	now := m.clock()
	start := now.Truncate(Bucket)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	get := func(k series) *accum {
		a := m.acc[k]
		if a != nil && !a.start.Equal(start) {
			m.closed = append(m.closed, a.point(k))
			a = nil
		}
		if a == nil {
			a = &accum{start: start}
			m.acc[k] = a
		}
		return a
	}
	memTotal := m.memTotal[hostID]
	if h := s.Host; h != nil && h.At > 0 && h.At != m.hostAt[hostID] {
		m.hostAt[hostID] = h.At
		a := get(series{hostID, ""})
		a.n++
		if h.CPU != nil {
			a.cpuSum += *h.CPU
			a.cpuMax = max(a.cpuMax, *h.CPU)
			a.cpuN++
		}
		if memTotal > 0 && h.MemAvailable > 0 {
			used := max(memTotal-h.MemAvailable, 0)
			a.memSum += float64(used)
			a.memMax = max(a.memMax, used)
			a.memN++
			a.memTotal = memTotal
		}
		if h.DiskTotal > 0 {
			a.disk, a.hasDisk, a.diskTotal = max(h.DiskTotal-h.DiskFree, 0), true, h.DiskTotal
		}
		if h.NetRx != nil && h.NetTx != nil {
			a.rxSum += float64(*h.NetRx)
			a.txSum += float64(*h.NetTx)
			a.rxMax = max(a.rxMax, *h.NetRx)
			a.txMax = max(a.txMax, *h.NetTx)
			a.netN++
		}
	}
	m.pruneSick(hostID, s)
	var cs []*wire.Container
	for i := range s.Containers {
		c := &s.Containers[i]
		_, hasSize := StorageOf(c.Size)
		if (c.State == "running" || hasSize) && trendName(c.Name) {
			cs = append(cs, c)
		}
	}
	slices.SortFunc(cs, func(a, b *wire.Container) int { return strings.Compare(a.Name, b.Name) })
	// Series this host already has in this period count against the cap,
	// so new names in every snapshot can't get past it either.
	n := 0
	for k, a := range m.acc {
		if k.host == hostID && k.container != "" && a.start.Equal(start) {
			n++
		}
	}
	dropped := 0
	for _, c := range cs {
		size, hasSize := StorageOf(c.Size)
		running := c.State == "running"
		k := series{hostID, c.Name}
		if a := m.acc[k]; a == nil || !a.start.Equal(start) {
			if n >= MaxContainerSeries {
				dropped++
				continue
			}
			n++
		}
		a := get(k)
		a.n++
		if running {
			a.cpuSum += c.CPU
			a.cpuMax = max(a.cpuMax, c.CPU)
			a.cpuN++
			a.memSum += float64(c.Mem)
			a.memMax = max(a.memMax, c.Mem)
			a.memN++
			if realLimit(c.MemLimit, memTotal) {
				a.memTotal = c.MemLimit
			}
			if c.NetRx != nil && c.NetTx != nil && *c.NetRx >= 0 && *c.NetTx >= 0 {
				a.rxSum += float64(*c.NetRx)
				a.txSum += float64(*c.NetTx)
				a.rxMax = max(a.rxMax, *c.NetRx)
				a.txMax = max(a.txMax, *c.NetTx)
				a.netN++
			}
		}
		if hasSize {
			a.disk, a.hasDisk = size, true
		}
	}
	if dropped > 0 && !m.capped[hostID] {
		if m.capped == nil {
			m.capped = map[string]bool{}
		}
		m.capped[hostID] = true
		m.Log.Warn("trends: too many containers, some not recorded", "host", hostID, "max", MaxContainerSeries, "dropped", dropped)
	}
}

// realLimit: Docker reports the host's memory as the limit of a container
// that has none.
func realLimit(limit, hostMem int64) bool {
	return limit > 0 && (hostMem <= 0 || limit < hostMem*95/100)
}

// StorageOf adds up a container's storage: what it wrote, its volumes and
// its host folders. false until it has been measured.
func StorageOf(sz *wire.ContainerSize) (int64, bool) {
	if sz == nil || sz.At == 0 {
		return 0, false
	}
	n := sz.RW + sz.Volumes
	for _, f := range sz.Folders {
		if f.Bytes != nil {
			n += *f.Bytes
		}
	}
	return n, true
}

// flush writes the finished 5-minute points (all of them when final).
func (m *Monitor) flush(ctx context.Context, final bool) {
	now := m.clock()
	m.mu.Lock()
	m.init()
	ps := m.closed
	m.closed = nil
	cur := now.Truncate(Bucket)
	for k, a := range m.acc {
		if final || a.start.Before(cur) {
			ps = append(ps, a.point(k))
			delete(m.acc, k)
		}
	}
	m.mu.Unlock()
	if len(ps) == 0 {
		return
	}
	if err := m.DB.AddTrendPoints(ctx, ps); err != nil && !errors.Is(err, context.Canceled) {
		m.Log.Warn("trends: save points", "points", len(ps), "err", err)
	}
}

// ---- reading trends ----

// Point is one point of a chart. Nil: not known for that period.
type Point struct {
	T         int64    `json:"t"` // unix seconds, the period's start
	CPU       *float64 `json:"cpu,omitempty"`
	CPUMax    *float64 `json:"cpuMax,omitempty"`
	Mem       *int64   `json:"mem,omitempty"`
	MemMax    *int64   `json:"memMax,omitempty"`
	MemTotal  *int64   `json:"memTotal,omitempty"`
	Disk      *int64   `json:"disk,omitempty"`
	DiskTotal *int64   `json:"diskTotal,omitempty"`
	// NetRx and NetTx: the host's or container's network throughput, bytes
	// per second received and sent, averaged over the period; the Max
	// fields are peaks.
	NetRx    *int64 `json:"netRx,omitempty"`
	NetRxMax *int64 `json:"netRxMax,omitempty"`
	NetTx    *int64 `json:"netTx,omitempty"`
	NetTxMax *int64 `json:"netTxMax,omitempty"`
	n        int
}

// Series is a chart's data.
type Series struct {
	Range  string  `json:"range"`
	Step   int64   `json:"step"` // seconds each point covers
	Points []Point `json:"points"`
	// Live: the last point is the current, unfinished period.
	Live bool `json:"live,omitempty"`
}

// Ranges are the periods a chart can show.
var Ranges = map[string]struct {
	Level int
	Span  time.Duration
	Step  time.Duration
}{
	"2d":  {store.TrendFive, 48 * time.Hour, Bucket},
	"30d": {store.TrendHour, 30 * 24 * time.Hour, time.Hour},
	"1y":  {store.TrendDay, 365 * 24 * time.Hour, 24 * time.Hour},
}

// MaxPoints caps a chart's points: more are merged.
const MaxPoints = 300

// Trend returns a host's (container "") or container's chart over a range.
func (m *Monitor) Trend(ctx context.Context, hostID, container, rng string) (Series, error) {
	r, ok := Ranges[rng]
	if !ok {
		return Series{}, errors.New("unknown range")
	}
	now := m.clock()
	ps, err := m.DB.TrendPoints(ctx, hostID, container, r.Level, now.Add(-r.Span))
	if err != nil {
		return Series{}, err
	}
	out := Series{Range: rng, Step: int64(r.Step / time.Second), Points: make([]Point, 0, len(ps)+1)}
	for _, p := range ps {
		out.Points = append(out.Points, toPoint(p))
	}
	if r.Level == store.TrendFive {
		m.mu.Lock()
		if a := m.acc[series{hostID, container}]; a != nil {
			out.Points = append(out.Points, toPoint(a.point(series{hostID, container})))
			out.Live = true
		}
		m.mu.Unlock()
	}
	out.Points, out.Step = Downsample(out.Points, out.Step, MaxPoints)
	return out, nil
}

// HostTrends returns every host's chart over a range, with at most points
// per host, keyed by host ID.
func (m *Monitor) HostTrends(ctx context.Context, rng string, points int) (map[string]Series, error) {
	r, ok := Ranges[rng]
	if !ok {
		return nil, errors.New("unknown range")
	}
	now := m.clock()
	ps, err := m.DB.HostTrendPoints(ctx, r.Level, now.Add(-r.Span))
	if err != nil {
		return nil, err
	}
	out := map[string]Series{}
	for _, p := range ps {
		s := out[p.HostID]
		s.Points = append(s.Points, toPoint(p))
		out[p.HostID] = s
	}
	m.mu.Lock()
	if r.Level == store.TrendFive {
		for k, a := range m.acc {
			if k.container == "" {
				s := out[k.host]
				s.Points = append(s.Points, toPoint(a.point(k)))
				s.Live = true
				out[k.host] = s
			}
		}
	}
	m.mu.Unlock()
	for id, s := range out {
		s.Range = rng
		s.Points, s.Step = Downsample(s.Points, int64(r.Step/time.Second), points)
		out[id] = s
	}
	return out, nil
}

func toPoint(p store.TrendPoint) Point {
	return Point{T: p.At.Unix(), CPU: p.CPU, CPUMax: p.CPUMax, Mem: p.Mem, MemMax: p.MemMax, MemTotal: p.MemTotal,
		Disk: p.Disk, DiskTotal: p.DiskTotal, NetRx: p.NetRx, NetRxMax: p.NetRxMax, NetTx: p.NetTx, NetTxMax: p.NetTxMax, n: max(p.Samples, 1)}
}

// Downsample merges neighbouring points so there are at most limit: each
// merged point covers a whole number of steps, averages cpu, mem and
// network (weighted by samples), keeps the peaks and the latest disk figure.
func Downsample(ps []Point, step int64, limit int) ([]Point, int64) {
	if limit <= 0 || len(ps) <= limit || len(ps) == 0 || step <= 0 {
		return ps, step
	}
	span := ps[len(ps)-1].T - ps[0].T + step
	per := (span/step + int64(limit) - 1) / int64(limit) // steps per merged point
	if per <= 1 {
		per = 2
	}
	// Slots line up on multiples of their width, which can add one.
	for (ps[len(ps)-1].T/(per*step))-(ps[0].T/(per*step))+1 > int64(limit) {
		per++
	}
	width := per * step
	var out []Point
	var cur *Point
	var cpuW, memW, netW float64
	var cpuS, memS, rxS, txS float64
	finish := func() {
		if cur == nil {
			return
		}
		if netW > 0 {
			rx, tx := int64(rxS/netW+0.5), int64(txS/netW+0.5)
			cur.NetRx, cur.NetTx = &rx, &tx
		}
		if cpuW > 0 {
			v := round2(cpuS / cpuW)
			cur.CPU = &v
		}
		if memW > 0 {
			v := int64(memS / memW)
			cur.Mem = &v
		}
		out = append(out, *cur)
	}
	for _, p := range ps {
		slot := p.T - p.T%width
		if cur == nil || cur.T != slot {
			finish()
			cur = &Point{T: slot}
			cpuW, memW, netW, cpuS, memS, rxS, txS = 0, 0, 0, 0, 0, 0, 0
		}
		w := float64(max(p.n, 1))
		if p.CPU != nil {
			cpuS += *p.CPU * w
			cpuW += w
		}
		if p.Mem != nil {
			memS += float64(*p.Mem) * w
			memW += w
		}
		if p.NetRx != nil && p.NetTx != nil {
			rxS += float64(*p.NetRx) * w
			txS += float64(*p.NetTx) * w
			netW += w
		}
		cur.NetRxMax = maxI(cur.NetRxMax, p.NetRxMax)
		cur.NetTxMax = maxI(cur.NetTxMax, p.NetTxMax)
		cur.CPUMax = maxF(cur.CPUMax, p.CPUMax)
		cur.MemMax = maxI(cur.MemMax, p.MemMax)
		if p.MemTotal != nil {
			cur.MemTotal = p.MemTotal
		}
		if p.Disk != nil {
			cur.Disk = p.Disk
		}
		if p.DiskTotal != nil {
			cur.DiskTotal = p.DiskTotal
		}
		cur.n += max(p.n, 1)
	}
	finish()
	return out, width
}

func maxF(a, b *float64) *float64 {
	if a == nil || (b != nil && *b > *a) {
		return b
	}
	return a
}

func maxI(a, b *int64) *int64 {
	if a == nil || (b != nil && *b > *a) {
		return b
	}
	return a
}
