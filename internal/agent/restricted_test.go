package agent

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

// jsonCompose is fakeCompose whose `config` answers the JSON in the
// returned file, with DIR standing for the stack's folder.
func jsonCompose(t *testing.T) (r *StackRunner, resolved, logs string) {
	t.Helper()
	r, logs = fakeCompose(t)
	resolved = filepath.Join(t.TempDir(), "resolved.json")
	script := `#!/bin/sh
echo "$*" >> "` + logs + `/calls"
pd=""; prev=""
for a in "$@"; do [ "$prev" = "--project-directory" ] && pd="$a"; prev="$a"; done
case "$*" in
  *"version --short"*) echo "5.8.0" ;;
  *"config --format json"*) sed "s|DIR|$pd|g" "` + resolved + `" ;;
  *) echo "fake compose ok" ;;
esac
`
	if err := os.WriteFile(r.Bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restrictedAgent(r)
	return r, resolved, logs
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A power user's stack can't follow a symlink a removed container left in
// its folder, whether or not the agent can see where it leads.
func TestRestrictedDeployRefusesLeftoverLinks(t *testing.T) {
	uses := map[string]string{
		"bind":     `{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"DIR/data/link","target":"/x","read_only":true}]}}}`,
		"below":    `{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"DIR/data/link/sub","target":"/x"}]}}}`,
		"secret":   `{"services":{"a":{"image":"x"}},"secrets":{"s":{"name":"app_s","file":"DIR/data/link"}}}`,
		"config":   `{"services":{"a":{"image":"x"}},"configs":{"s":{"name":"app_s","file":"DIR/data/link"}}}`,
		"env_file": `{"services":{"a":{"image":"x","env_file":[{"path":"DIR/data/link"}]}}}`,
		"context":  `{"services":{"a":{"build":{"context":"DIR/data/link"}}}}`,
	}
	for name, js := range uses {
		for _, target := range []string{"/", "/no/such/path/here", "../../../elsewhere"} {
			t.Run(name+" to "+target, func(t *testing.T) {
				r, resolved, logs := jsonCompose(t)
				dir := filepath.Join(r.Dir, "app")
				ctx := context.Background()
				var out bytes.Buffer
				writeFile(t, resolved, `{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"DIR/data","target":"/data"}]}}}`)
				if err := r.Run(ctx, deployCmd(goodCompose, true), &out); err != nil {
					t.Fatalf("first deploy: %v", err)
				}
				if err := os.Mkdir(filepath.Join(dir, "data"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(dir, "data", "link")); err != nil {
					t.Fatal(err)
				}
				writeFile(t, resolved, js)
				before := len(calls(t, logs))
				err := r.Run(ctx, deployCmd(goodCompose+"# v2\n", true), &out)
				if err == nil || !strings.Contains(err.Error(), "symbolic link ./data/link, which leads outside") {
					t.Fatalf("err = %v", err)
				}
				for _, c := range calls(t, logs)[before:] {
					if strings.Contains(c, " up ") {
						t.Fatalf("up ran after the check refused: %s", c)
					}
				}
			})
		}
	}
}

// Ordinary use of a power user's stack isn't affected: links that stay in
// its folder, folders that don't exist yet, and every command after.
func TestRestrictedStackLifecycle(t *testing.T) {
	r, resolved, logs := jsonCompose(t)
	dir := filepath.Join(r.Dir, "app")
	ctx := context.Background()
	writeFile(t, resolved, `{"services":{"a":{"image":"x","env_file":[{"path":"DIR/app.env"}],"volumes":[
	  {"type":"bind","source":"DIR/data","target":"/data"},
	  {"type":"bind","source":"DIR/new/folder","target":"/new"},
	  {"type":"bind","source":"DIR/current","target":"/site","read_only":true},
	  {"type":"bind","source":"DIR/abs/x","target":"/abs","read_only":true},
	  {"type":"volume","source":"db","target":"/db"}]}},
	 "secrets":{"s":{"name":"app_s","file":"DIR/s.txt"}},"volumes":{"db":{"name":"app_db"}}}`)
	files := []wire.StackFile{{Path: "app.env", Content: []byte("A=1\n")}, {Path: "s.txt", Content: []byte("s")}}
	var out bytes.Buffer
	if err := r.Run(ctx, deployCmd(goodCompose, true, files...), &out); err != nil {
		t.Fatalf("first deploy: %v\n%s", err, out.String())
	}
	if err := os.MkdirAll(filepath.Join(dir, "releases", "2"), 0o700); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"current": "releases/2", "abs": filepath.Join(dir, "releases")} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Run(ctx, deployCmd(goodCompose, true, files...), &out); err != nil {
		t.Fatalf("redeploy with links inside the folder: %v\n%s", err, out.String())
	}
	for _, a := range []string{wire.StackStop, wire.StackStart, wire.StackRestart, wire.StackDown} {
		if err := r.Run(ctx, wire.StackCommand{Action: a, Name: "app", Restricted: true, StackID: "stack-1"}, &out); err != nil {
			t.Fatalf("%s: %v", a, err)
		}
		if c := calls(t, logs); !strings.Contains(c[len(c)-1], " "+a) {
			t.Fatalf("%s ran %q", a, c[len(c)-1])
		}
	}
	// An admin's stack may link anywhere, as before.
	if err := os.Symlink("/", filepath.Join(dir, "host")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, resolved, `{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"DIR/host/srv","target":"/x"}]}}}`)
	if err := r.Run(ctx, deployCmd(goodCompose, false), &out); err != nil {
		t.Fatalf("admin deploy: %v\n%s", err, out.String())
	}
}

func TestWritableBinds(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") == "" {
			t.Error("a stopped container can be started again: list those too")
		}
		_, _ = io.WriteString(w, `[
		  {"Names":["/demo-app-1"],"Mounts":[
		    {"Type":"bind","Source":"/opt/tainerhub/stacks/demo/config","Destination":"/config","Mode":"","RW":true,"Propagation":"rprivate"},
		    {"Type":"bind","Source":"/opt/tainerhub/stacks/demo/app.conf","Destination":"/etc/app.conf","Mode":"ro","RW":false,"Propagation":"rprivate"},
		    {"Type":"volume","Name":"demo_data","Source":"/var/lib/docker/volumes/demo_data/_data","Destination":"/data","Driver":"local","RW":true}
		  ]},
		  {"Names":["/demo-old-1"],"State":"exited","Mounts":[{"Type":"bind","Source":"/opt/tainerhub/stacks/demo/old","Destination":"/o","RW":true}]},
		  {"Names":["/other"],"State":"running","Mounts":[{"Type":"bind","Source":"/opt/tainerhub/stacks/demo/config","Destination":"/c","RW":true}]}
		]`)
	})
	got, err := fakeDocker(t, mux).WritableBinds(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"/opt/tainerhub/stacks/demo/config": "demo-app-1", "/opt/tainerhub/stacks/demo/old": "demo-old-1 (stopped)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
