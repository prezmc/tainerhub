package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// checkSettings is what a container was created with, beyond its binds.
type checkSettings struct {
	User           string
	ReadonlyRootfs bool
	CapDrop        []string
	CapAdd         []string
	SecurityOpt    []string
}

// selfUpdateRig fakes the Docker API selfUpdate uses: the agent's own
// container, the throwaway mount check, and the updater helper.
type selfUpdateRig struct {
	mu          sync.Mutex
	refuseMount bool // starting a container with a /proc bind fails, as on some LXC hosts
	// refuseReadonly refuses the /proc bind only in a read-only container,
	// like the agent's own: a check without the agent's settings would pass.
	refuseReadonly bool
	checkSec       []checkSettings // the security settings of each mount check
	checks         []string        // binds of the mount checks
	removed        []string
	helper         []string // the helper's entrypoint, when one was started
	images         []string // the image of each container created
}

func newSelfUpdateRig(t *testing.T) (*selfUpdateRig, *SocketDocker) {
	t.Helper()
	return newSelfUpdateRigImage(t, agentImageID)
}

func newSelfUpdateRigImage(t *testing.T, imageID string) (*selfUpdateRig, *SocketDocker) {
	t.Helper()
	r := &selfUpdateRig{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/{id}/json", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"Image": imageID,
			"HostConfig": map[string]any{
				"ReadonlyRootfs": true,
				"CapDrop":        []string{"ALL"},
				"CapAdd":         []string{"DAC_READ_SEARCH"},
				"SecurityOpt":    []string{"no-new-privileges:true", "apparmor=docker-default"},
			},
			"Config": map[string]any{"Image": "ghcr.io/prezmc/tainerhub-agent:latest", "User": "0:0", "Labels": map[string]string{
				"com.docker.compose.project":              "tainerhub-agent",
				"com.docker.compose.project.working_dir":  "/opt/tainerhub-agent",
				"com.docker.compose.project.config_files": "/opt/tainerhub-agent/compose.yml",
				"com.docker.compose.service":              "tainerhub-agent",
			}},
		})
	})
	created := map[string][]string{} // name -> binds
	readonly := map[string]bool{}
	var entry map[string][]string
	mux.HandleFunc("POST /containers/create", func(w http.ResponseWriter, req *http.Request) {
		var spec struct {
			Image      string
			User       string
			Entrypoint []string
			HostConfig struct {
				Binds []string
				checkSettings
			}
		}
		json.NewDecoder(req.Body).Decode(&spec)
		name := req.URL.Query().Get("name")
		r.mu.Lock()
		r.images = append(r.images, spec.Image)
		created[name] = spec.HostConfig.Binds
		readonly[name] = spec.HostConfig.ReadonlyRootfs
		if entry == nil {
			entry = map[string][]string{}
		}
		entry[name] = spec.Entrypoint
		if strings.HasPrefix(name, "tainerhub-mountcheck-") {
			r.checks = append(r.checks, strings.Join(spec.HostConfig.Binds, ","))
			sec := spec.HostConfig.checkSettings
			sec.User = spec.User
			r.checkSec = append(r.checkSec, sec)
		}
		r.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"Id": name})
	})
	mux.HandleFunc("POST /containers/{id}/start", func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, b := range created[id] {
			if (r.refuseMount || r.refuseReadonly && readonly[id]) && strings.HasPrefix(b, "/proc") {
				w.WriteHeader(http.StatusInternalServerError)
				json.NewEncoder(w).Encode(map[string]string{"message": `error mounting "/proc/1/net/dev" to rootfs at "/host/proc/net/dev": no such file or directory`})
				return
			}
		}
		if strings.HasPrefix(id, "tainerhub-updater-") {
			r.helper = entry[id]
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /containers/{id}", func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.removed = append(r.removed, req.PathValue("id"))
		r.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	d := fakeDocker(t, mux)
	oldHost, oldNet := selfHostname, seesHostNet
	selfHostname = func() (string, error) { return "0123456789ab", nil }
	seesHostNet = func() bool { return false }
	t.Cleanup(func() { selfHostname, seesHostNet = oldHost, oldNet })
	return r, d
}

// On a server whose Docker can't mount /proc/1/net/dev, "Add it" changes
// nothing (the agent would never start again) and says why.
func TestNetMountRefused(t *testing.T) {
	r, d := newSelfUpdateRig(t)
	r.refuseMount = true
	_, err := d.selfUpdate(context.Background(), "net", nil)
	if err == nil || !strings.Contains(err.Error(), "can't give the agent /proc, so nothing was changed") || !strings.Contains(err.Error(), "no such file or directory") {
		t.Fatalf("err = %v", err)
	}
	if r.helper != nil {
		t.Fatalf("started the updater anyway: %q", r.helper)
	}
	if len(r.checks) != 1 || r.checks[0] != "/proc:/host/proc:ro" {
		t.Fatalf("mount checks = %q", r.checks)
	}
	if len(r.removed) != 1 || !strings.HasPrefix(r.removed[0], "tainerhub-mountcheck-") {
		t.Fatalf("the check container wasn't removed: %q", r.removed)
	}
}

// An update on such a server goes ahead as a plain update.
func TestUpdateNoBadMount(t *testing.T) {
	r, d := newSelfUpdateRig(t)
	r.refuseMount = true
	res, err := d.selfUpdate(context.Background(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.NetMount || len(r.helper) == 0 || r.helper[0] != "/usr/local/bin/docker-compose" {
		t.Fatalf("netMount=%v helper=%q, want a plain update", res.NetMount, r.helper)
	}
}

// Where the mount works, both the button and an update go through the
// helper that puts the override back if the agent doesn't start with it.
func TestMountHelper(t *testing.T) {
	for _, mount := range []string{"net", ""} {
		r, d := newSelfUpdateRig(t)
		res, err := d.selfUpdate(context.Background(), mount, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Join(r.helper, " ")
		want := "/tainerhub-agent compose-helper --override /opt/tainerhub-agent/compose.override.yml --service tainerhub-agent --try-mount net --project tainerhub-agent --"
		if got != want {
			t.Fatalf("mount %q: helper = %q", mount, got)
		}
		if res.NetMount != (mount == "") {
			t.Fatalf("mount %q: NetMount = %v", mount, res.NetMount)
		}
		// The mount check and the helper (which has the Docker socket) run
		// the agent's image by ID, not by a tag a build could have moved.
		if len(r.images) != 2 || r.images[0] != agentImageID || r.images[1] != agentImageID {
			t.Fatalf("mount %q: created images %q, want the agent's image ID", mount, r.images)
		}
	}
	// The cgroup button too.
	r, d := newSelfUpdateRig(t)
	if _, err := d.selfUpdate(context.Background(), "cgroup", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r.helper, " "), "--try-mount cgroup --project tainerhub-agent --") || r.checks[0] != "/sys/fs/cgroup:/host/sys/fs/cgroup:ro" {
		t.Fatalf("cgroup: helper %q, checks %q", r.helper, r.checks)
	}
}

// Without the image ID (never the case with a real Docker) it refuses
// rather than fall back to the image's name.
func TestSelfUpdateNeedsImageID(t *testing.T) {
	_, d := newSelfUpdateRigImage(t, "")
	if _, err := d.selfUpdate(context.Background(), "", nil); err == nil || !strings.Contains(err.Error(), "which image") {
		t.Fatalf("err = %v", err)
	}
}

// The mount check runs with the agent's own read-only root, capabilities,
// security options and user, so it fails wherever the recreated agent
// would: here Docker refuses the bind only in a read-only container.
func TestCheckAgentSec(t *testing.T) {
	r, d := newSelfUpdateRig(t)
	r.refuseReadonly = true
	if _, err := d.selfUpdate(context.Background(), "net", nil); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v", err)
	}
	if r.helper != nil {
		t.Fatalf("started the updater anyway: %q", r.helper)
	}
	want := checkSettings{
		User:           "0:0",
		ReadonlyRootfs: true,
		CapDrop:        []string{"ALL"},
		CapAdd:         []string{"DAC_READ_SEARCH"},
		SecurityOpt:    []string{"no-new-privileges:true", "apparmor=docker-default"},
	}
	if len(r.checkSec) != 1 || !reflect.DeepEqual(r.checkSec[0], want) {
		t.Fatalf("mount check settings = %+v, want %+v", r.checkSec, want)
	}
	// A plain update on that server leaves the mount out.
	r, d = newSelfUpdateRig(t)
	r.refuseReadonly = true
	res, err := d.selfUpdate(context.Background(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.NetMount || len(r.helper) == 0 || r.helper[0] != "/usr/local/bin/docker-compose" {
		t.Fatalf("netMount=%v helper=%q, want a plain update", res.NetMount, r.helper)
	}
}

// Without no-new-privileges of its own, the check still gets it.
func TestCheckNNP(t *testing.T) {
	var got []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /containers/create", func(w http.ResponseWriter, req *http.Request) {
		var spec struct {
			HostConfig struct{ SecurityOpt []string }
		}
		json.NewDecoder(req.Body).Decode(&spec)
		got = spec.HostConfig.SecurityOpt
		json.NewEncoder(w).Encode(map[string]string{"Id": "x"})
	})
	mux.HandleFunc("POST /containers/{id}/start", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("DELETE /containers/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	d := fakeDocker(t, mux)
	if err := d.mountCheck(context.Background(), agentImageID, agentSecurity{SecurityOpt: []string{"label=disable"}}, "/proc:/host/proc:ro"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"label=disable", "no-new-privileges:true"}) {
		t.Fatalf("SecurityOpt = %q", got)
	}
}
