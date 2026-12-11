package store

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestTrendsAndAlertsDB runs against a real Postgres database when
// TAINERHUB_TEST_DATABASE_URL names one (see TestHostScopeDB). It adds a
// host of its own and removes it at the end.
func TestTrendsAndAlertsDB(t *testing.T) {
	url := os.Getenv("TAINERHUB_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TAINERHUB_TEST_DATABASE_URL to an empty Postgres database to run")
	}
	ctx := context.Background()
	s, err := Open(ctx, url, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	h, err := s.CreateHost(ctx, "trends-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DeleteHost(ctx, h.ID)

	f := func(v float64) *float64 { return &v }
	i := func(v int64) *int64 { return &v }
	// Two finished hours of 5-minute points for the host and a container.
	now := time.Now().UTC().Truncate(time.Hour)
	var ps []TrendPoint
	for k := 0; k < 24; k++ {
		at := now.Add(-2*time.Hour + time.Duration(k)*5*time.Minute)
		ps = append(ps,
			TrendPoint{Level: TrendFive, HostID: h.ID, At: at, CPU: f(float64(k)), CPUMax: f(float64(k + 1)), Mem: i(int64(k) << 20), MemMax: i(int64(k+1) << 20), MemTotal: i(8 << 30), Disk: i(int64(k)), DiskTotal: i(100), Samples: 2,
				NetRx: i(int64(k) * 1000), NetRxMax: i(int64(k)*1000 + 1), NetTx: i(10), NetTxMax: i(20)},
			TrendPoint{Level: TrendFive, HostID: h.ID, Container: "web", At: at, CPU: nil, Disk: i(1000 + int64(k)), Samples: 1})
	}
	// A point for a host that doesn't exist is dropped, not an error.
	ps = append(ps, TrendPoint{Level: TrendFive, HostID: "10000000-0000-4000-8000-0000000000ff", At: now, Samples: 1})
	if err := s.AddTrendPoints(ctx, ps); err != nil {
		t.Fatal(err)
	}
	if err := s.AddTrendPoints(ctx, ps[:2]); err != nil { // again: ignored
		t.Fatal(err)
	}
	if err := s.RollupTrends(ctx, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	hours, err := s.TrendPoints(ctx, h.ID, "", TrendHour, now.Add(-3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(hours) != 2 {
		t.Fatalf("hourly points %+v", hours)
	}
	first := hours[0]
	// Hour one: cpu 0..11 averaged, peak 12, disk the last figure (11).
	if *first.CPU != 5.5 || *first.CPUMax != 12 || *first.Disk != 11 || *first.DiskTotal != 100 || first.Samples != 24 || *first.MemTotal != 8<<30 {
		t.Errorf("first hour %+v cpu %v max %v disk %v", first, *first.CPU, *first.CPUMax, *first.Disk)
	}
	// Network: 0..11000 averaged, peak 11001.
	if first.NetRx == nil || *first.NetRx != 5500 || *first.NetRxMax != 11001 || *first.NetTx != 10 || *first.NetTxMax != 20 {
		t.Errorf("first hour network rx %v max %v tx %v", first.NetRx, first.NetRxMax, first.NetTx)
	}
	web, _ := s.TrendPoints(ctx, h.ID, "web", TrendHour, now.Add(-3*time.Hour))
	if len(web) != 2 || web[0].CPU != nil || *web[1].Disk != 1023 {
		t.Errorf("container hours %+v", web)
	}
	// The database refuses container names over 255 bytes (migration 0022).
	long := TrendPoint{Level: TrendFive, HostID: h.ID, Container: strings.Repeat("x", 256), At: now, Samples: 1}
	if err := s.AddTrendPoints(ctx, []TrendPoint{long}); err == nil {
		t.Error("a 256-byte container name was stored")
	}
	long.Container = strings.Repeat("x", 255)
	if err := s.AddTrendPoints(ctx, []TrendPoint{long}); err != nil {
		t.Errorf("a 255-byte container name: %v", err)
	}
	all, _ := s.HostTrendPoints(ctx, TrendFive, now.Add(-3*time.Hour))
	n := 0
	for _, p := range all {
		if p.HostID == h.ID {
			n++
		}
	}
	if n != 24 {
		t.Errorf("host's 5-minute points: %d", n)
	}
	lows, _ := s.StorageLows(ctx, now.Add(-3*time.Hour))
	if lows[h.ID]["web"] != 1000 {
		t.Errorf("lows %v", lows)
	}
	// Old points go.
	old := TrendPoint{Level: TrendFive, HostID: h.ID, At: now.Add(-72 * time.Hour), Samples: 1}
	_ = s.AddTrendPoints(ctx, []TrendPoint{old})
	_ = s.RollupTrends(ctx, now.Add(5*time.Minute))
	if got, _ := s.TrendPoints(ctx, h.ID, "", TrendFive, now.Add(-100*time.Hour)); len(got) != 24 {
		t.Errorf("after retention: %d points", len(got))
	}

	// Incidents: insert, update, list by host, reopen key.
	inc := &Incident{Rule: "offline", Key: "offline/" + h.ID + "/", Severity: "problem", HostID: h.ID, Host: h.Name, Title: "trends-test is offline", OpenedAt: now, UpdatedAt: now}
	if err := s.SaveIncident(ctx, inc); err != nil || inc.ID == 0 {
		t.Fatal(err, inc.ID)
	}
	open, _ := s.OpenIncidents(ctx, now)
	found := false
	for _, o := range open {
		found = found || o.ID == inc.ID
	}
	if !found {
		t.Fatal("open incident not listed")
	}
	done := now.Add(time.Minute)
	inc.ResolvedAt = &done
	if err := s.SaveIncident(ctx, inc); err != nil {
		t.Fatal(err)
	}
	mine, _ := s.ListIncidents(ctx, 10, true, []string{h.ID})
	if len(mine) != 1 || mine[0].ResolvedAt == nil {
		t.Fatalf("scoped list %+v", mine)
	}
	if none, _ := s.ListIncidents(ctx, 10, true, []string{}); len(none) != 0 {
		t.Fatalf("a user with no hosts sees %+v", none)
	}

	// Channels.
	c, err := s.CreateChannel(ctx, NotifyChannel{ID: "20000000-0000-4000-8000-000000000001", Name: "phone", Kind: "ntfy", URL: []byte("sealed"), Target: "https://ntfy.sh", Recoveries: true, Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DeleteChannel(ctx, c.ID)
	if c.ID != "20000000-0000-4000-8000-000000000001" || string(c.URL) != "sealed" || c.Token != nil {
		t.Fatalf("%+v", c)
	}
	c.Name, c.Token, c.URL = "Phone", []byte("tok"), nil
	c, err = s.UpdateChannel(ctx, c, false)
	if err != nil || c.Name != "Phone" || string(c.URL) != "sealed" || string(c.Token) != "tok" {
		t.Fatalf("%+v %v", c, err)
	}
	c, _ = s.UpdateChannel(ctx, c, true)
	if c.Token != nil {
		t.Fatal("token not cleared")
	}
	// Deliveries: kept per incident, oldest first; a channel deleted later
	// stays by name.
	for _, d := range []Delivery{
		{IncidentID: inc.ID, ChannelID: c.ID, ChannelName: "Phone", ChannelKind: "ntfy", Event: "problem", At: now, Outcome: "sent"},
		{IncidentID: inc.ID, ChannelName: "pager", ChannelKind: "json", Event: "problem", At: now.Add(time.Second), Outcome: "skipped", Reason: "below its level"},
		{IncidentID: -1, ChannelName: "none", Event: "problem", At: now, Outcome: "sent"}, // no such incident: dropped
	} {
		if err := s.AddDelivery(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	ds, err := s.IncidentDeliveries(ctx, inc.ID)
	if err != nil || len(ds) != 2 || ds[0].ChannelID != c.ID || ds[1].Outcome != "skipped" || ds[1].Reason != "below its level" {
		t.Fatalf("%+v %v", ds, err)
	}
	_ = s.ChannelSent(ctx, c.ID, now, "HTTP 500")
	_ = s.ChannelSent(ctx, c.ID, now, "")
	c, _ = s.GetChannel(ctx, c.ID)
	if c.LastSentAt == nil || c.LastError != "" {
		t.Fatalf("%+v", c)
	}
}
