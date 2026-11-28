package agent

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Sizes come from one /system/df call, are cached, and List reports them
// without asking Docker to measure again.
func TestRefreshSizes(t *testing.T) {
	dir, err := os.MkdirTemp("", "sz") // short: macOS limits socket paths to 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var dfs atomic.Int32
	var types []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /system/df", func(w http.ResponseWriter, r *http.Request) {
		dfs.Add(1)
		types = r.URL.Query()["type"]
		w.Write([]byte(`{
			"Containers":[
				{"Id":"c1","SizeRw":4096,"Mounts":[{"Type":"volume","Name":"data"},{"Type":"volume","Name":"data"},{"Type":"bind","Name":""}]},
				{"Id":"c2","SizeRw":0,"Mounts":[{"Type":"volume","Name":"data"},{"Type":"volume","Name":"nas"},{"Type":"volume","Name":"unmeasured"},{"Type":"volume","Name":"plugin"}]}
			],
			"Volumes":[
				{"Name":"data","Driver":"local","Mountpoint":"/var/lib/docker/volumes/data/_data","UsageData":{"Size":1000000,"RefCount":2}},
				{"Name":"nas","Driver":"local","Options":{"type":"nfs","o":"addr=192.0.2.1","device":":/export"},"UsageData":{"Size":99999999}},
				{"Name":"unmeasured","Driver":"local","UsageData":{"Size":-1}},
				{"Name":"plugin","Driver":"someplugin","UsageData":{"Size":5}}
			]
		}`))
	})
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("size") {
			t.Error("List must not ask Docker for sizes")
		}
		w.Write([]byte(`[
			{"Id":"c1","Names":["/app"],"Image":"nginx:1.27","State":"running"},
			{"Id":"c2","Names":["/db"],"Image":"postgres:17","State":"running"},
			{"Id":"c3","Names":["/new"],"Image":"redis:7","State":"running"}
		]`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	d := NewSocketDocker(sock)
	ctx := context.Background()

	cs, err := d.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Size != nil {
			t.Fatalf("%s has a size before any measurement: %+v", c.Name, c.Size)
		}
	}

	if ok, err := d.RefreshSizes(ctx, time.Hour); err != nil || !ok {
		t.Fatalf("first refresh: measured=%v err=%v", ok, err)
	}
	if len(types) != 2 || types[0] != "container" || types[1] != "volume" {
		t.Errorf("df asked for %v, want only containers and volumes", types)
	}
	if ok, _ := d.RefreshSizes(ctx, time.Hour); ok || dfs.Load() != 1 {
		t.Fatalf("a fresh measurement must be reused (measured=%v, df calls=%d)", ok, dfs.Load())
	}

	cs, err = d.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]int64{}
	for _, c := range cs {
		if c.Size == nil {
			if c.ID != "c3" {
				t.Errorf("%s has no size", c.Name)
			}
			continue
		}
		if c.Size.At == 0 {
			t.Errorf("%s: no measurement time", c.Name)
		}
		got[c.ID] = [2]int64{c.Size.RW, c.Size.Volumes}
	}
	// c1 mounts data twice (counted once); c2 shares it, and its NFS share,
	// unmeasured and plugin volumes don't count.
	want := map[string][2]int64{"c1": {4096, 1000000}, "c2": {0, 1000000}}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: got rw,volumes %v, want %v", id, got[id], w)
		}
	}

	// Each volume is listed, with what isn't counted marked.
	for _, c := range cs {
		if c.ID != "c2" {
			continue
		}
		got := map[string]string{}
		for _, v := range c.Size.VolumeList {
			switch {
			case v.Network:
				got[v.Name] = "network"
			case v.Bytes == nil:
				got[v.Name] = "unknown"
			default:
				got[v.Name] = fmt.Sprint(*v.Bytes)
			}
		}
		want := map[string]string{"data": "1000000", "nas": "network", "unmeasured": "unknown", "plugin": "network"}
		for _, v := range c.Size.VolumeList {
			if want := map[string]string{"data": "/var/lib/docker/volumes/data/_data"}[v.Name]; v.Path != want {
				t.Errorf("%s path %q, want %q", v.Name, v.Path, want)
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("volume list %v, want %v", got, want)
		}
	}

	// Once the measurement is older than maxAge, measure again.
	if ok, err := d.RefreshSizes(ctx, 0); err != nil || !ok || dfs.Load() != 2 {
		t.Fatalf("stale refresh: measured=%v err=%v df calls=%d", ok, err, dfs.Load())
	}
}

// The build cache's size leaves out layers an image shares, and a prune
// asks Docker to remove all unused cache and reports what it freed.
func TestBuildCache(t *testing.T) {
	dir, err := os.MkdirTemp("", "bc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var pruneAll string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /system/df", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query()["type"]; len(got) != 1 || got[0] != "build-cache" {
			t.Errorf("df asked for %v, want only the build cache", got)
		}
		w.Write([]byte(`{"BuildCache":[
			{"ID":"a","Size":1000,"InUse":false,"Shared":false},
			{"ID":"b","Size":500,"InUse":true,"Shared":false},
			{"ID":"c","Size":9999,"InUse":false,"Shared":true}
		]}`))
	})
	mux.HandleFunc("POST /build/prune", func(w http.ResponseWriter, r *http.Request) {
		pruneAll = r.URL.Query().Get("all")
		w.Write([]byte(`{"CachesDeleted":["a","x"],"SpaceReclaimed":1000}`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	d := NewSocketDocker(sock)
	ctx := context.Background()
	got, err := d.Operate(ctx, wire.Operation{Kind: wire.OpBuildCacheSize})
	if err != nil {
		t.Fatal(err)
	}
	if want := (wire.BuildCache{Size: 1500, Reclaimable: 1000, Entries: 3}); got != want {
		t.Errorf("size: got %+v, want %+v", got, want)
	}
	res, err := d.Operate(ctx, wire.Operation{Kind: wire.OpBuildCachePrune})
	if err != nil {
		t.Fatal(err)
	}
	if p := res.(wire.PruneResult); p.Deleted != 2 || p.Reclaimed != 1000 {
		t.Errorf("prune: got %+v", p)
	}
	if pruneAll != "true" {
		t.Errorf("prune all=%q, want true (unused cache, not just dangling)", pruneAll)
	}
}

// du counts allocated space, hard-linked files once, and stops early past
// its time limit.
func TestDuDir(t *testing.T) {
	dir := t.TempDir()
	big := make([]byte, 1<<20)
	if err := os.WriteFile(filepath.Join(dir, "a"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "a"), filepath.Join(dir, "sub", "a-again")); err != nil {
		t.Fatal(err)
	}
	r := duDir(dir, time.Minute)
	if r.Partial || r.Bytes < 1<<20 || r.Bytes > 1<<20+64<<10 {
		t.Errorf("got %+v, want about 1 MiB (the hard link once)", r)
	}

	// Many files and no time: partial.
	for i := 0; i < 3000; i++ {
		if err := os.WriteFile(filepath.Join(dir, "sub", fmt.Sprint(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r := duDir(dir, 0); !r.Partial {
		t.Errorf("past the limit it should be partial: %+v", r)
	}
}

// List attaches the host folders each container binds, with what's known
// of their sizes, and leaves out the host's own plumbing.
func TestListFolderSizes(t *testing.T) {
	dir, err := os.MkdirTemp("", "fs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Id":"c1","Names":["/kivo"],"Image":"kivo:1","State":"running","Mounts":[
			{"Type":"bind","Source":"/opt/kivo"},{"Type":"bind","Source":"/srv/new"},
			{"Type":"bind","Source":"/etc/localtime"},{"Type":"bind","Source":"/var/run/docker.sock"},
			{"Type":"volume","Name":"v"}]}]`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	d := NewSocketDocker(sock)
	d.sizes.set(map[string]wire.ContainerSize{"c1": {RW: 10, At: 1}}, time.Now())
	n := int64(38 << 30)
	d.folders.put(wire.FolderSize{Path: "/opt/kivo", Bytes: &n, At: 5})
	cs, err := d.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f := cs[0].Size.Folders
	if len(f) != 2 || f[0].Path != "/opt/kivo" || f[0].Bytes == nil || *f[0].Bytes != n || f[0].At != 5 ||
		f[1].Path != "/srv/new" || f[1].Bytes != nil {
		t.Errorf("folders: %+v", f)
	}
	// The cache entry is copied, not shared, so a snapshot never changes later.
	d.folders.keep(map[string]bool{})
	if len(cs[0].Size.Folders) != 2 {
		t.Error("the snapshot changed")
	}
}
