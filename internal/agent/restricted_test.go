package agent

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A bind source inside the stack folder may still lead out of it through a
// symlink, which Docker follows: power users' stacks refuse those.
func TestBindSymlinks(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "demo")
	if err := os.MkdirAll(filepath.Join(dir, "conf"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("conf", filepath.Join(dir, "inside")); err != nil {
		t.Fatal(err)
	}
	js := `{"services":{"a":{"volumes":[
	  {"type":"bind","source":"` + dir + `/conf"},
	  {"type":"bind","source":"` + dir + `/inside"},
	  {"type":"bind","source":"` + dir + `/missing"},
	  {"type":"volume","source":"data"},
	  {"type":"bind","source":"` + dir + `/escape/etc"}
	]}}}`
	got := bindSymlinks([]byte(js), dir)
	if len(got) != 1 || !strings.Contains(got[0], "escape") {
		t.Fatalf("got %v, want only the escaping link", got)
	}
	if got := bindSymlinks([]byte(js), filepath.Join(root, "not-deployed-yet")); got != nil {
		t.Fatalf("no folder yet: %v", got)
	}
}

func TestWritableBinds(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "" {
			t.Error("stopped containers can't write: list only running ones")
		}
		_, _ = io.WriteString(w, `[
		  {"Names":["/demo-app-1"],"Mounts":[
		    {"Type":"bind","Source":"/opt/tainerhub/stacks/demo/config","Destination":"/config","Mode":"","RW":true,"Propagation":"rprivate"},
		    {"Type":"bind","Source":"/opt/tainerhub/stacks/demo/app.conf","Destination":"/etc/app.conf","Mode":"ro","RW":false,"Propagation":"rprivate"},
		    {"Type":"volume","Name":"demo_data","Source":"/var/lib/docker/volumes/demo_data/_data","Destination":"/data","Driver":"local","RW":true}
		  ]},
		  {"Names":["/other"],"Mounts":[{"Type":"bind","Source":"/opt/tainerhub/stacks/demo/config","Destination":"/c","RW":true}]}
		]`)
	})
	got, err := fakeDocker(t, mux).WritableBinds(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"/opt/tainerhub/stacks/demo/config": "demo-app-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
