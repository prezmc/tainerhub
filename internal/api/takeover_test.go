package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

const tdir = "/opt/tainerhub/stacks/app"

// running is the project as it was started by hand from ~/apps/app.
func running() []wire.RunningContainer {
	return []wire.RunningContainer{
		{Name: "app-web-1", Service: "web", Mounts: []wire.DetailMount{
			{Type: "bind", Source: "/home/me/apps/app/html", Destination: "/usr/share/nginx/html"},
			{Type: "bind", Source: "/srv/media", Destination: "/media"},
		}},
		{Name: "app-db-1", Service: "db", Mounts: []wire.DetailMount{
			{Type: "volume", Name: "app_db", Source: "/var/lib/docker/volumes/app_db/_data", Destination: "/var/lib/postgresql/data"},
			{Type: "volume", Name: strings.Repeat("ab", 32), Destination: "/tmp/anon"},
		}},
		{Name: "app-worker-1", Service: "worker"},
	}
}

func issue(rep takeoverReport, prefix string) *takeoverIssue {
	for i := range rep.Issues {
		if strings.HasPrefix(rep.Issues[i].Key, prefix) {
			return &rep.Issues[i]
		}
	}
	return nil
}

func TestTakeoverReportFindsChanges(t *testing.T) {
	p := wire.StackPreview{
		Dir:      tdir,
		Services: []wire.StackService{{Name: "web"}, {Name: "db"}},
		Mounts: []wire.StackMount{
			{Service: "web", Type: "bind", Source: tdir + "/html", Target: "/usr/share/nginx/html"},
			{Service: "web", Type: "bind", Source: "/srv/media", Target: "/media"},
			{Service: "db", Type: "volume", Source: "app_pgdata", Target: "/var/lib/postgresql/data"},
		},
		Paths:       map[string]int{tdir + "/html": -1},
		Running:     running(),
		WorkingDir:  "/home/me/apps/app",
		ConfigFiles: []string{"/home/me/apps/app/compose.yaml", "/home/me/apps/app/compose.override.yml"},
		Warnings:    []string{`The "DB_PASSWORD" variable is not set. Defaulting to a blank string.`, "something else"},
	}
	rep := buildTakeoverReport(p, "")
	if rep.Blocked {
		t.Fatalf("blocked: %+v", rep.Issues)
	}
	bind := issue(rep, "bind:web:/usr/share/nginx/html")
	if bind == nil || !strings.Contains(bind.Detail, "doesn't exist yet") ||
		bind.Fix != "sudo mkdir -p /opt/tainerhub/stacks/app && sudo cp -a /home/me/apps/app/html /opt/tainerhub/stacks/app/html" {
		t.Errorf("moved bind: %+v", bind)
	}
	if issue(rep, "bind:web:/media") != nil {
		t.Error("an unchanged absolute bind was flagged")
	}
	if v := issue(rep, "volume:db:"); v == nil || !strings.Contains(v.Title, "app_pgdata instead of app_db") {
		t.Errorf("swapped volume: %+v", v)
	}
	if issue(rep, "gone:db:/tmp/anon") != nil {
		t.Error("anonymous volume flagged")
	}
	if o := issue(rep, "orphan:worker"); o == nil || !strings.Contains(o.Detail, "app-worker-1 would be removed") {
		t.Errorf("orphan: %+v", o)
	}
	if f := issue(rep, "files:"); f == nil || !strings.Contains(f.Detail, "compose.override.yml") {
		t.Errorf("override files: %+v", f)
	}
	if v := issue(rep, "vars:"); v == nil || v.Level != levelConfirm || !strings.Contains(v.Detail, "DB_PASSWORD") {
		t.Errorf("unset variables: %+v", v)
	}
	if w := issue(rep, "warnings"); w == nil || w.Level != levelInfo {
		t.Errorf("other warnings: %+v", w)
	}
	if rep.Ack == "" || rep.Issues[0].Level != levelConfirm {
		t.Errorf("ack %q, first issue %+v", rep.Ack, rep.Issues[0])
	}

	// The ack changes when the findings do, so an old confirmation doesn't carry over.
	p.Mounts[2].Source = "app_db"
	if again := buildTakeoverReport(p, ""); again.Ack == rep.Ack || issue(again, "volume:") != nil {
		t.Errorf("ack after fixing the volume: %q vs %q", again.Ack, rep.Ack)
	}
}

func TestTakeoverReportCleanAndBlocked(t *testing.T) {
	clean := wire.StackPreview{
		Dir:      tdir,
		Services: []wire.StackService{{Name: "web"}, {Name: "db"}, {Name: "worker"}},
		Mounts: []wire.StackMount{
			{Service: "web", Type: "bind", Source: "/home/me/apps/app/html", Target: "/usr/share/nginx/html"},
			{Service: "web", Type: "bind", Source: "/srv/media", Target: "/media"},
			{Service: "db", Type: "volume", Source: "app_db", Target: "/var/lib/postgresql/data"},
		},
		Running: running(),
	}
	rep := buildTakeoverReport(clean, "")
	if rep.Blocked || rep.Ack != "" || len(rep.Issues) != 0 {
		t.Errorf("clean takeover: %+v", rep)
	}

	// Empty folder already there: the fix copies into it.
	moved := clean
	moved.Mounts = append([]wire.StackMount{{Service: "web", Type: "bind", Source: tdir + "/html", Target: "/usr/share/nginx/html"}}, clean.Mounts[1:]...)
	moved.Paths = map[string]int{tdir + "/html": 0}
	if b := issue(buildTakeoverReport(moved, ""), "bind:"); b == nil || b.Fix != "sudo cp -a /home/me/apps/app/html/. /opt/tainerhub/stacks/app/html/" {
		t.Errorf("empty target: %+v", b)
	}
	moved.Paths[tdir+"/html"] = 3
	if b := issue(buildTakeoverReport(moved, ""), "bind:"); b == nil || b.Fix != "" || !strings.Contains(b.Detail, "already has files") {
		t.Errorf("filled target: %+v", b)
	}

	broken := wire.StackPreview{Dir: tdir, ConfigError: "env file /opt/tainerhub/stacks/app/app.env not found", Running: running()}
	rep = buildTakeoverReport(broken, "")
	if !rep.Blocked || issue(rep, "config") == nil || issue(rep, "orphan:") != nil {
		t.Errorf("config error: %+v", rep)
	}
	build := clean
	build.Services = append(build.Services, wire.StackService{Name: "api", Build: true})
	// Builds work now, from the stack's files: confirm, don't block.
	if rep := buildTakeoverReport(build, ""); rep.Blocked || issue(rep, "build:api") == nil || issue(rep, "build:api").Level != levelConfirm {
		t.Errorf("build: %+v", rep)
	}
}

func TestShellQuote(t *testing.T) {
	if shellQuote("/srv/a-b_c.d") != "/srv/a-b_c.d" || shellQuote("/srv/my media") != "'/srv/my media'" || shellQuote("it's") != `'it'\''s'` {
		t.Errorf("%s %s %s", shellQuote("/srv/a-b_c.d"), shellQuote("/srv/my media"), shellQuote("it's"))
	}
}

func TestTakeoverReportMergedFile(t *testing.T) {
	files := []string{"/home/me/apps/app/compose.yaml", "/home/me/apps/app/compose.override.yml"}
	p := wire.StackPreview{Dir: tdir, ConfigFiles: files}
	if issue(buildTakeoverReport(p, "services: {}\n"), "files:") == nil {
		t.Error("a pasted file should be asked about the override file")
	}
	header := "# Taken over by TainerHub from /home/me/apps/app\n# Merged from: " + strings.Join(files, ", ") + "\n"
	if issue(buildTakeoverReport(p, header+"services: {}\n"), "files:") != nil {
		t.Error("a file TainerHub merged from them shouldn't be")
	}
}

func TestStartedElsewhere(t *testing.T) {
	hello := &wire.Hello{Stacks: &wire.StackSupport{Dir: "/opt/tainerhub/stacks"}}
	c := func(project, wd string) wire.Container {
		return wire.Container{Project: project, Labels: map[string]string{"com.docker.compose.project.working_dir": wd}}
	}
	for _, tc := range []struct {
		name  string
		cs    []wire.Container
		hello *wire.Hello
		want  bool
	}{
		{"nothing running", nil, hello, false},
		{"another project", []wire.Container{c("other", "/srv/other")}, hello, false},
		// a first deploy that created the containers and then failed
		{"TainerHub's own folder", []wire.Container{c("media", "/opt/tainerhub/stacks/media"), c("media", "/opt/tainerhub/stacks/media/")}, hello, false},
		{"started elsewhere", []wire.Container{c("media", "/home/me/media")}, hello, true},
		{"one container elsewhere", []wire.Container{c("media", "/opt/tainerhub/stacks/media"), c("media", "/home/me/media")}, hello, true},
		{"no label", []wire.Container{{Project: "media"}}, hello, true},
		{"stacks folder unknown", []wire.Container{c("media", "/opt/tainerhub/stacks/media")}, nil, true},
	} {
		if got := startedElsewhere(tc.cs, tc.hello, "media"); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// takeoverRootRig: host alpha runs a project started by hand from a compose
// file straight in /root, which compose therefore calls "root". It's saved
// as a stack, not deployed by TainerHub yet.
func takeoverRootRig(t *testing.T) (*autoRig, *fakeHost) {
	t.Helper()
	x := newAutoRig(t)
	h := x.host(autoHostA, "alpha",
		wire.Container{ID: "c-web", Name: "root-web-1", Image: "nginx:1", Project: "root", State: "running",
			Labels: map[string]string{"com.docker.compose.project.working_dir": "/root", "com.docker.compose.project.config_files": "/root/compose.yml"}},
		wire.Container{ID: "c-other", Name: "other-web-1", Image: "nginx:1", Project: "other", State: "running"})
	h.a.Handle(wire.AgentMessage{Hello: &wire.Hello{OwnProject: "tainerhub", Stacks: &wire.StackSupport{Dir: "/stacks", Rollback: true, Rename: true}}}, nil)
	h.anyStack = true
	h.answer = func(op wire.Operation) (any, string, bool) {
		h.mu.Lock()
		folder := ""
		for _, c := range h.stackCmds {
			switch c.Action {
			case wire.StackDeploy:
				folder = c.Name
			case wire.StackRename:
				folder = c.NewName
			}
		}
		h.mu.Unlock()
		switch op.Kind {
		case wire.OpStackPreview:
			return wire.StackPreview{Dir: "/stacks/" + op.Target, WorkingDir: "/root", Services: []wire.StackService{{Name: "web"}},
				Running: []wire.RunningContainer{{Name: "root-web-1", Service: "web"}}}, "", true
		case wire.OpStackInspect:
			if op.Target == "leftover" {
				return wire.StackInspect{Dir: "/stacks/leftover", DirFiles: 3}, "", true
			}
			// Like a file read from the project: compose wrote the volume's full name in it.
			return wire.StackInspect{Dir: "/stacks/" + op.Target, Deployed: op.Target == folder,
				Volumes: []wire.StackVolume{{Key: "data", Name: "root_data", Exists: true, Size: 1 << 20}}}, "", true
		case wire.OpVolumesList:
			return []wire.Volume{{Name: "root_data"}}, "", true
		}
		return nil, "", false
	}
	x.db.stacks[stackX] = store.Stack{ID: stackX, HostID: autoHostA, Name: "root", Compose: "services:\n  web:\n    image: nginx:1\nvolumes:\n  data:\n    name: root_data\n"}
	return x, h
}

func (h *fakeHost) commands() (out []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.stackCmds {
		s := c.Action + " " + c.Name
		if c.NewName != "" {
			s += " " + c.NewName
		}
		out = append(out, s)
	}
	return out
}

// A project compose named after the folder it was started in (/root) can be
// given its proper name as it's taken over. It's deployed under the name
// Docker knows it by first, so its containers and volumes are the ones
// taken over, then renamed in the same job.
func TestTakeoverUnderNewName(t *testing.T) {
	x, h := takeoverRootRig(t)
	w := x.do("POST", "/api/stacks/"+stackX+"/deploy", `{"newName":" demo-web "}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	waitJob(t, x, w.Body.Bytes())
	if got := strings.Join(h.commands(), ", "); got != "deploy root, rename root demo-web" {
		t.Fatalf("commands: %s", got)
	}
	if n := x.db.stacks[stackX].Name; n != "demo-web" {
		t.Fatalf("name = %q, want demo-web", n)
	}
	if e := lastAudit(t, x, "stack.rename"); e.Target != "alpha/root" || !strings.Contains(string(e.Detail), `"to":"demo-web"`) || strings.Contains(string(e.Detail), "root_data") {
		t.Fatalf("audit: %+v %s", e, e.Detail)
	}
}

// Without a new name, or with its own, a project keeps the name Docker has.
func TestTakeoverKeepsProjectName(t *testing.T) {
	for _, body := range []string{`{}`, `{"newName":"root"}`} {
		x, h := takeoverRootRig(t)
		w := x.do("POST", "/api/stacks/"+stackX+"/deploy", body)
		if w.Code != http.StatusAccepted {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		waitJob(t, x, w.Body.Bytes())
		if got := strings.Join(h.commands(), ", "); got != "deploy root" || x.db.stacks[stackX].Name != "root" {
			t.Fatalf("%s: commands %s, name %s", body, got, x.db.stacks[stackX].Name)
		}
	}
}

// A name that can't be used is refused before anything is deployed.
func TestTakeoverNewNameRefused(t *testing.T) {
	for name, want := range map[string]string{
		"Bad Name": "lowercase letters", "other": "already running", "tainerhub": "TainerHub's own", "leftover": "already has a folder",
	} {
		x, h := takeoverRootRig(t)
		w := x.do("POST", "/api/stacks/"+stackX+"/deploy", `{"newName":"`+name+`"}`)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s, want 409 with %q", name, w.Code, w.Body, want)
		}
		if got := h.commands(); len(got) > 0 {
			t.Errorf("%s: sent %v", name, got)
		}
	}
	// Only a takeover's first deploy takes a name.
	x, h := takeoverRootRig(t)
	st := deployedStack("root", "services: {}\n")
	st.ID, st.HostID = stackX, autoHostA
	x.db.stacks[stackX] = st
	if w := x.do("POST", "/api/stacks/"+stackX+"/deploy", `{"newName":"demo-web"}`); w.Code != http.StatusBadRequest || len(h.commands()) > 0 {
		t.Errorf("managed stack: %d %s, sent %v", w.Code, w.Body, h.commands())
	}
}

// If the rename fails, the job says the takeover itself went through.
func TestTakeoverRenameFails(t *testing.T) {
	x, h := takeoverRootRig(t)
	inner := h.answer
	h.answer = func(op wire.Operation) (any, string, bool) {
		if op.Kind == wire.OpVolumesList {
			return nil, "docker is busy", true
		}
		return inner(op)
	}
	w := x.do("POST", "/api/stacks/"+stackX+"/deploy", `{"newName":"demo-web"}`)
	var res struct{ JobID string }
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	j := x.s.jobs.get(res.JobID)
	if j == nil {
		t.Fatalf("no job: %d %s", w.Code, w.Body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errText, err := j.wait(ctx)
	if err != nil || !strings.Contains(errText, "taken over as root") || !strings.Contains(errText, "docker is busy") {
		t.Fatalf("job error %q (%v)", errText, err)
	}
	if st := x.db.stacks[stackX]; st.Name != "root" || x.db.deployed[stackX] == "" {
		t.Fatalf("stack: %+v", st)
	}
}
