package agent

import (
	"os"
	"path/filepath"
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
