package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------- trends (see migration 0016) ----------------

// Trend levels: how long each point covers.
const (
	TrendFive  = 0 // 5 minutes, kept TrendKeepFive
	TrendHour  = 1 // 1 hour, kept TrendKeepHour
	TrendDay   = 2 // 1 day, kept TrendKeepDay
	TrendLevel = 3
)

const (
	TrendKeepFive = 48 * time.Hour
	TrendKeepHour = 30 * 24 * time.Hour
	TrendKeepDay  = 365 * 24 * time.Hour
)

// TrendPoint is one period of a host's (Container "") or a container's use.
// Nil fields weren't known in that period.
type TrendPoint struct {
	Level     int
	HostID    string
	Container string
	At        time.Time
	CPU       *float64
	CPUMax    *float64
	Mem       *int64
	MemMax    *int64
	MemTotal  *int64
	Disk      *int64
	DiskTotal *int64
	// NetRx and NetTx: a host's or container's network throughput, bytes
	// per second received and sent (see migration 0020; containers since
	// agents measure them).
	NetRx, NetRxMax *int64
	NetTx, NetTxMax *int64
	Samples         int
}

// AddTrendPoints saves points in one statement. A point that's already
// there (the same period, after a restart) is left as it is.
func (s *Store) AddTrendPoints(ctx context.Context, ps []TrendPoint) error {
	if len(ps) == 0 {
		return nil
	}
	n := len(ps)
	level := make([]int16, n)
	host := make([]string, n)
	cont := make([]string, n)
	at := make([]time.Time, n)
	cpu := make([]*float64, n)
	cpuMax := make([]*float64, n)
	mem := make([]*int64, n)
	memMax := make([]*int64, n)
	memTotal := make([]*int64, n)
	disk := make([]*int64, n)
	diskTotal := make([]*int64, n)
	netRx := make([]*int64, n)
	netRxMax := make([]*int64, n)
	netTx := make([]*int64, n)
	netTxMax := make([]*int64, n)
	samples := make([]int32, n)
	for i, p := range ps {
		netRx[i], netRxMax[i], netTx[i], netTxMax[i] = p.NetRx, p.NetRxMax, p.NetTx, p.NetTxMax
		level[i], host[i], cont[i], at[i] = int16(p.Level), p.HostID, p.Container, p.At
		cpu[i], cpuMax[i], mem[i], memMax[i], memTotal[i] = p.CPU, p.CPUMax, p.Mem, p.MemMax, p.MemTotal
		disk[i], diskTotal[i], samples[i] = p.Disk, p.DiskTotal, int32(max(p.Samples, 1))
	}
	// Points for a host deleted meanwhile are dropped by the join.
	_, err := s.db.Exec(ctx, `INSERT INTO trend_points (level, host_id, container, at, cpu, cpu_max, mem, mem_max, mem_total, disk, disk_total, samples,
			net_rx, net_rx_max, net_tx, net_tx_max)
		SELECT v.* FROM unnest($1::smallint[], $2::uuid[], $3::text[], $4::timestamptz[], $5::real[], $6::real[],
			$7::bigint[], $8::bigint[], $9::bigint[], $10::bigint[], $11::bigint[], $12::int[],
			$13::bigint[], $14::bigint[], $15::bigint[], $16::bigint[])
			AS v(level, host_id, container, at, cpu, cpu_max, mem, mem_max, mem_total, disk, disk_total, samples,
				net_rx, net_rx_max, net_tx, net_tx_max)
		JOIN hosts h ON h.id = v.host_id
		ON CONFLICT DO NOTHING`,
		level, host, cont, at, cpu, cpuMax, mem, memMax, memTotal, disk, diskTotal, samples, netRx, netRxMax, netTx, netTxMax)
	return err
}

// rollupSQL sums up one level's points into the next level's periods
// (date_trunc unit $3), for periods starting in [$1, $2). Averages (cpu,
// mem, network) are weighted by samples; disk is the period's latest figure. Running it
// again recomputes the same periods, so it's safe to repeat.
const rollupSQL = `INSERT INTO trend_points (level, host_id, container, at, cpu, cpu_max, mem, mem_max, mem_total, disk, disk_total, samples,
		net_rx, net_rx_max, net_tx, net_tx_max)
	SELECT $4::smallint, host_id, container, date_trunc($3, at, 'UTC') AS p,
		sum(cpu * samples) / NULLIF(sum(samples) FILTER (WHERE cpu IS NOT NULL), 0),
		max(cpu_max),
		(sum(mem::numeric * samples) / NULLIF(sum(samples) FILTER (WHERE mem IS NOT NULL), 0))::bigint,
		max(mem_max),
		max(mem_total),
		(array_agg(disk ORDER BY at DESC) FILTER (WHERE disk IS NOT NULL))[1],
		(array_agg(disk_total ORDER BY at DESC) FILTER (WHERE disk_total IS NOT NULL))[1],
		sum(samples),
		(sum(net_rx::numeric * samples) / NULLIF(sum(samples) FILTER (WHERE net_rx IS NOT NULL), 0))::bigint,
		max(net_rx_max),
		(sum(net_tx::numeric * samples) / NULLIF(sum(samples) FILTER (WHERE net_tx IS NOT NULL), 0))::bigint,
		max(net_tx_max)
	FROM trend_points
	WHERE level = $5 AND at >= $1 AND at < $2
	GROUP BY host_id, container, p
	ON CONFLICT (level, host_id, container, at) DO UPDATE SET
		cpu = EXCLUDED.cpu, cpu_max = EXCLUDED.cpu_max, mem = EXCLUDED.mem, mem_max = EXCLUDED.mem_max,
		mem_total = EXCLUDED.mem_total, disk = EXCLUDED.disk, disk_total = EXCLUDED.disk_total, samples = EXCLUDED.samples,
		net_rx = EXCLUDED.net_rx, net_rx_max = EXCLUDED.net_rx_max, net_tx = EXCLUDED.net_tx, net_tx_max = EXCLUDED.net_tx_max`

// RollupTrends turns finished hours into hourly points and finished days
// into daily points (UTC), redoing the last few in case a restart missed
// one, then deletes points past their level's retention.
func (s *Store) RollupTrends(ctx context.Context, now time.Time) error {
	now = now.UTC()
	hourEnd := now.Truncate(time.Hour)
	if _, err := s.db.Exec(ctx, rollupSQL, hourEnd.Add(-6*time.Hour), hourEnd, "hour", TrendHour, TrendFive); err != nil {
		return err
	}
	dayEnd := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if _, err := s.db.Exec(ctx, rollupSQL, dayEnd.Add(-3*24*time.Hour), dayEnd, "day", TrendDay, TrendHour); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM trend_points WHERE (level = 0 AND at < $1) OR (level = 1 AND at < $2) OR (level = 2 AND at < $3)`,
		now.Add(-TrendKeepFive), now.Add(-TrendKeepHour), now.Add(-TrendKeepDay))
	return err
}

// TrendPoints returns a series' points at one level since a time, oldest
// first. container "" is the host itself.
func (s *Store) TrendPoints(ctx context.Context, hostID, container string, level int, since time.Time) ([]TrendPoint, error) {
	rows, err := s.db.Query(ctx, `SELECT level, host_id::text, container, at, cpu, cpu_max, mem, mem_max, mem_total, disk, disk_total, samples,
		net_rx, net_rx_max, net_tx, net_tx_max
		FROM trend_points WHERE level = $1 AND host_id = $2::uuid AND container = $3 AND at >= $4 ORDER BY at`, level, hostID, container, since)
	if err != nil {
		return nil, err
	}
	return scanTrendPoints(rows)
}

// HostTrendPoints returns every host's own points (not its containers')
// at one level since a time, oldest first.
func (s *Store) HostTrendPoints(ctx context.Context, level int, since time.Time) ([]TrendPoint, error) {
	rows, err := s.db.Query(ctx, `SELECT level, host_id::text, container, at, cpu, cpu_max, mem, mem_max, mem_total, disk, disk_total, samples,
		net_rx, net_rx_max, net_tx, net_tx_max
		FROM trend_points WHERE level = $1 AND container = '' AND at >= $2 ORDER BY host_id, at`, level, since)
	if err != nil {
		return nil, err
	}
	return scanTrendPoints(rows)
}

// StorageLows returns each container's smallest storage figure since a
// time (from the 5-minute points), keyed by host ID then container name:
// what "grew by" compares against.
func (s *Store) StorageLows(ctx context.Context, since time.Time) (map[string]map[string]int64, error) {
	rows, err := s.db.Query(ctx, `SELECT host_id::text, container, min(disk) FROM trend_points
		WHERE level = 0 AND container <> '' AND disk IS NOT NULL AND at >= $1 GROUP BY 1, 2`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]int64{}
	for rows.Next() {
		var h, c string
		var v int64
		if err := rows.Scan(&h, &c, &v); err != nil {
			return nil, err
		}
		if out[h] == nil {
			out[h] = map[string]int64{}
		}
		out[h][c] = v
	}
	return out, rows.Err()
}

func scanTrendPoints(rows pgx.Rows) ([]TrendPoint, error) {
	defer rows.Close()
	var out []TrendPoint
	for rows.Next() {
		var p TrendPoint
		var level int16
		var cpu, cpuMax *float32
		var samples int32
		if err := rows.Scan(&level, &p.HostID, &p.Container, &p.At, &cpu, &cpuMax, &p.Mem, &p.MemMax, &p.MemTotal, &p.Disk, &p.DiskTotal, &samples,
			&p.NetRx, &p.NetRxMax, &p.NetTx, &p.NetTxMax); err != nil {
			return nil, err
		}
		p.Level, p.Samples = int(level), int(samples)
		p.CPU, p.CPUMax = f64(cpu), f64(cpuMax)
		out = append(out, p)
	}
	return out, rows.Err()
}

func f64(v *float32) *float64 {
	if v == nil {
		return nil
	}
	f := float64(*v)
	return &f
}
