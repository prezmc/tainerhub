package agent

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// TestPruneAllImagesSweeps covers a Docker whose own prune removes nothing:
// every image no container uses is then removed tag by tag, and one Docker
// refuses is reported with its reason.
func TestPruneAllImagesSweeps(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	deleted := []string{}
	layers := int64(1000)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Names":["/web"],"ImageID":"sha256:aaa"}]`))
	})
	mux.HandleFunc("GET /images/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[
			{"Id":"sha256:aaa","RepoTags":["nginx:1.27"],"Size":100,"Created":5},
			{"Id":"sha256:ccc","RepoTags":["observe/enrol:dev"],"Size":100,"Created":4},
			{"Id":"sha256:ddd","RepoTags":["observe/a:dev","observe/b:dev"],"Size":100,"Created":3},
			{"Id":"sha256:eee","RepoTags":["observe/stuck:dev"],"Size":100,"Created":2},
			{"Id":"sha256:fff0123456789abcdef","RepoTags":[],"Size":100,"Created":1}]`))
	})
	mux.HandleFunc("POST /images/prune", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("filters"), `"dangling":["false"]`) {
			t.Errorf("all-unused prune should send dangling=false: %s", r.URL.RawQuery)
		}
		w.Write([]byte(`{"ImagesDeleted":null,"SpaceReclaimed":0}`))
	})
	mux.HandleFunc("DELETE /images/{ref...}", func(w http.ResponseWriter, r *http.Request) {
		ref, _ := url.PathUnescape(r.PathValue("ref"))
		if r.URL.Query().Get("force") != "" {
			t.Errorf("image removal must not force: %s", r.URL.RawQuery)
		}
		switch ref {
		case "nginx:1.27", "sha256:aaa":
			t.Errorf("removed %s, which a container uses", ref)
		case "observe/stuck:dev":
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"message":"conflict: unable to remove repository reference \"observe/stuck:dev\" (must force) - container 1a2b is using its referenced image eee"}`))
			return
		}
		mu.Lock()
		deleted = append(deleted, ref)
		layers -= 100
		mu.Unlock()
		w.Write([]byte(`[]`))
	})
	mux.HandleFunc("GET /system/df", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(w, `{"LayersSize":%d}`, layers)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	d := NewSocketDocker(sock)
	res, err := d.Operate(t.Context(), wire.Operation{Kind: wire.OpImagesPrune, Arg: "all"})
	if err != nil {
		t.Fatal(err)
	}
	pr := res.(wire.PruneResult)
	if pr.Deleted != 3 {
		t.Errorf("deleted %d images, want 3 (enrol, a+b, the untagged one)", pr.Deleted)
	}
	if want := "observe/enrol:dev|observe/a:dev|observe/b:dev|sha256:fff0123456789abcdef"; strings.Join(deleted, "|") != want {
		t.Errorf("removed %v", deleted)
	}
	if len(pr.Kept) != 1 || pr.Kept[0].Name != "observe/stuck:dev" || !strings.Contains(pr.Kept[0].Reason, "container 1a2b is using") {
		t.Errorf("kept %+v", pr.Kept)
	}
	if pr.Reclaimed != 400 {
		t.Errorf("reclaimed %d, want 400 (from Docker's disk usage before and after)", pr.Reclaimed)
	}
}

// TestPruneAllVolumesKeepsShares: a full volume prune never removes a
// volume that mounts a network share, even when no container uses it.
func TestPruneAllVolumesKeepsShares(t *testing.T) {
	dir, err := os.MkdirTemp("", "thv") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	deleted := []string{}
	shares := true
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Names":["/app"],"Mounts":[{"Type":"volume","Name":"used"}]}]`))
	})
	mux.HandleFunc("GET /volumes", func(w http.ResponseWriter, r *http.Request) {
		share := `{"Name":"media","Driver":"local","Options":{"type":"cifs","device":"//192.0.2.10/media","o":"addr=192.0.2.10,username=u,password=pw"}},`
		if !shares {
			share = ""
		}
		w.Write([]byte(`{"Volumes":[` + share + `
			{"Name":"used","Driver":"local"},
			{"Name":"old","Driver":"local"},
			{"Name":"busy","Driver":"local"}]}`))
	})
	mux.HandleFunc("GET /system/df", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Volumes":[{"Name":"old","UsageData":{"Size":300}},{"Name":"media","UsageData":{"Size":0}}]}`))
	})
	pruned := 0
	mux.HandleFunc("POST /volumes/prune", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pruned++
		mu.Unlock()
		w.Write([]byte(`{"VolumesDeleted":["old","busy"],"SpaceReclaimed":300}`))
	})
	mux.HandleFunc("DELETE /volumes/{name}", func(w http.ResponseWriter, r *http.Request) {
		n := r.PathValue("name")
		if n == "busy" {
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"message":"remove busy: volume is in use - [abc]"}`))
			return
		}
		mu.Lock()
		deleted = append(deleted, n)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	d := NewSocketDocker(sock)
	res, err := d.Operate(t.Context(), wire.Operation{Kind: wire.OpVolumesPrune, Arg: "all"})
	if err != nil {
		t.Fatal(err)
	}
	pr := res.(wire.PruneResult)
	if strings.Join(deleted, ",") != "old" || pruned != 0 {
		t.Fatalf("deleted %v, Docker prune calls %d", deleted, pruned)
	}
	if pr.Deleted != 1 || pr.Reclaimed != 300 || len(pr.Kept) != 2 || pr.Kept[0].Name != "media" || !strings.Contains(pr.Kept[0].Reason, "SMB //192.0.2.10/media") || strings.Contains(pr.Kept[0].Reason, "pw") {
		t.Fatalf("result %+v", pr)
	}
	if pr.Kept[1].Name != "busy" || !strings.Contains(pr.Kept[1].Reason, "in use") {
		t.Fatalf("kept %+v", pr.Kept)
	}

	// Without unused shares, Docker's own prune runs as before.
	shares = false
	if _, err := d.Operate(t.Context(), wire.Operation{Kind: wire.OpVolumesPrune, Arg: "all"}); err != nil || pruned != 1 {
		t.Fatalf("err %v, prune calls %d", err, pruned)
	}
}

// TestPruneStoppedContainers: only standalone containers stopped (or never
// started) before the cutoff go; compose projects' and TainerHub's own
// stay, volumes are never removed with them, and Docker's refusals are
// reported.
func TestPruneStoppedContainers(t *testing.T) {
	dir, err := os.MkdirTemp("", "thc") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	deleted := []string{}
	inspect := map[string]string{
		"old":     `{"Created":"2026-01-01T00:00:00Z","State":{"FinishedAt":"2026-11-01T10:00:00.5Z"}}`,
		"recent":  `{"Created":"2026-01-01T00:00:00Z","State":{"FinishedAt":"2026-12-05T10:00:00Z"}}`,
		"never":   `{"Created":"2026-10-01T00:00:00Z","State":{"FinishedAt":"0001-01-01T00:00:00Z"}}`,
		"refused": `{"Created":"2026-01-01T00:00:00Z","State":{"FinishedAt":"2026-10-01T00:00:00Z"}}`,
		"garbled": `{"Created":"yesterday","State":{"FinishedAt":"soon"}}`,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("all") != "1" || !strings.Contains(q.Get("filters"), `"exited"`) || strings.Contains(q.Get("filters"), `"running"`) {
			t.Errorf("list query: %s", r.URL.RawQuery)
		}
		w.Write([]byte(`[
			{"Id":"old","Names":["/radarr-old"],"Image":"radarr:5","SizeRw":100},
			{"Id":"recent","Names":["/radarr-new"],"Image":"radarr:5","SizeRw":50},
			{"Id":"never","Names":["/gluetun-test"],"Image":"gluetun:3","SizeRw":7},
			{"Id":"refused","Names":["/stuck"],"Image":"busybox","SizeRw":1},
			{"Id":"garbled","Names":["/odd"],"Image":"busybox","SizeRw":1},
			{"Id":"stack","Names":["/media-sonarr-1"],"Image":"sonarr:4","Labels":{"com.docker.compose.project":"media"}},
			{"Id":"hub","Names":["/tainerhub-db"],"Image":"postgres:17"},
			{"Id":"agent","Names":["/edge-agent"],"Image":"ghcr.io/prezmc/tainerhub-agent:1.2"}]`))
	})
	mux.HandleFunc("GET /containers/{id}/json", func(w http.ResponseWriter, r *http.Request) {
		body, ok := inspect[r.PathValue("id")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"no such container"}`))
			return
		}
		w.Write([]byte(body))
	})
	mux.HandleFunc("DELETE /containers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if r.URL.RawQuery != "" {
			t.Errorf("removal must not force or take volumes: %s", r.URL.RawQuery)
		}
		if id == "refused" {
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"message":"removal of container stuck is already in progress"}`))
			return
		}
		mu.Lock()
		deleted = append(deleted, id)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	d := NewSocketDocker(sock)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	pr, err := d.pruneStoppedContainers(t.Context(), 30*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deleted, ",") != "old,never" {
		t.Fatalf("removed %v, want old and never", deleted)
	}
	if pr.Deleted != 2 || pr.Reclaimed != 107 || len(pr.Kept) != 1 || pr.Kept[0].Name != "stuck" {
		t.Fatalf("result %+v", pr)
	}

	// Through Operate, with the days as the argument.
	if _, err := d.Operate(t.Context(), wire.Operation{Kind: wire.OpContainersPrune, Arg: "0"}); err == nil {
		t.Fatal("0 days accepted")
	}
}

// TestPruneAnonymousVolumes: every unused unnamed volume goes, whether or
// not Docker labelled it anonymous (its own prune skips the others), and
// nothing else does.
func TestPruneAnonymousVolumes(t *testing.T) {
	dir, err := os.MkdirTemp("", "tha") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	labelled, old, used, racing := strings.Repeat("a1", 32), strings.Repeat("b2", 32), strings.Repeat("c3", 32), strings.Repeat("d4", 32)
	var mu sync.Mutex
	var deleted []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "1" {
			t.Error("stopped containers must count as using their volumes")
		}
		w.Write([]byte(`[{"Names":["/stopped"],"State":"exited","Mounts":[{"Type":"volume","Name":"` + used + `"}]}]`))
	})
	mux.HandleFunc("GET /volumes", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Volumes":[
			{"Name":"` + labelled + `","Driver":"local","Labels":{"com.docker.volume.anonymous":""}},
			{"Name":"` + old + `","Driver":"local"},
			{"Name":"` + used + `","Driver":"local"},
			{"Name":"` + racing + `","Driver":"local"},
			{"Name":"` + old[1:] + `","Driver":"local"},
			{"Name":"app_data","Driver":"local"},
			{"Name":"media","Driver":"local","Options":{"type":"nfs","device":":/media","o":"addr=192.0.2.10"}}]}`))
	})
	mux.HandleFunc("GET /system/df", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Volumes":[{"Name":"` + old + `","UsageData":{"Size":300}}]}`))
	})
	mux.HandleFunc("DELETE /volumes/{name}", func(w http.ResponseWriter, r *http.Request) {
		n := r.PathValue("name")
		if n == racing {
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"message":"volume is in use"}`))
			return
		}
		mu.Lock()
		deleted = append(deleted, n)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	res, err := NewSocketDocker(sock).Operate(t.Context(), wire.Operation{Kind: wire.OpVolumesPrune})
	if err != nil {
		t.Fatal(err)
	}
	pr := res.(wire.PruneResult)
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(deleted, ",") != labelled+","+old {
		t.Fatalf("deleted %v", deleted)
	}
	if pr.Deleted != 2 || pr.Reclaimed != 300 || len(pr.Kept) != 1 || pr.Kept[0].Name != racing {
		t.Fatalf("result %+v", pr)
	}
}
