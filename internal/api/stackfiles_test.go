package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

func TestStackHashUnchangedWithoutFiles(t *testing.T) {
	// Stacks deployed before extra files existed must not show as changed.
	old := sha256.Sum256([]byte("services: {}\x00A=1"))
	st := store.Stack{Compose: "services: {}", Env: "A=1"}
	if stackHash(st) != hex.EncodeToString(old[:]) {
		t.Fatal("hash of a stack without files changed")
	}
	with := st
	with.Files = []store.StackFile{{Path: "Dockerfile", Content: "FROM a"}}
	exec := st
	exec.Files = []store.StackFile{{Path: "Dockerfile", Content: "FROM a", Executable: true}}
	reordered := st
	reordered.Files = []store.StackFile{{Path: "b", Content: "2"}, {Path: "a", Content: "1"}}
	ordered := st
	ordered.Files = []store.StackFile{{Path: "a", Content: "1"}, {Path: "b", Content: "2"}}
	if stackHash(with) == stackHash(st) || stackHash(with) == stackHash(exec) {
		t.Error("file content or executable bit not in the hash")
	}
	if stackHash(reordered) != stackHash(ordered) {
		t.Error("file order changed the hash")
	}
}

func TestStackInputFiles(t *testing.T) {
	files := func(fs ...store.StackFile) *[]store.StackFile { return &fs }
	ok := stackInput{Name: "web", Compose: "services: {}", Files: files(store.StackFile{Path: "Dockerfile", Content: "FROM alpine"})}
	if err := ok.validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		in   stackInput
		want string
	}{
		{stackInput{Name: "web", Compose: "x", Files: files(store.StackFile{Path: "../evil", Content: "x"})}, `file "../evil"`},
		{stackInput{Name: "web", Compose: "x", Files: files(store.StackFile{Path: "bin", Content: "a\x00b"})}, `"bin" isn't text`},
		{stackInput{Name: "web", Compose: "x", Files: files(store.StackFile{Path: ".env", Content: ""})}, "own tab"},
		{stackInput{Name: "web", Compose: "x", Files: files(store.StackFile{Path: "big", Content: strings.Repeat("x", wire.MaxStackFileBytes+1)})}, "too large"},
	} {
		if err := tc.in.validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("err=%v, want %q", err, tc.want)
		}
	}
	// No files in an update keeps the saved ones; an empty list clears them.
	saved := []store.StackFile{{Path: "Dockerfile"}}
	if got := (&stackInput{}).files(saved); len(got) != 1 {
		t.Error("missing files dropped the saved ones")
	}
	if got := (&stackInput{Files: files()}).files(saved); len(got) != 0 {
		t.Error("an empty list should clear the files")
	}
}

func TestChangedFilesAndHiding(t *testing.T) {
	before := []store.StackFile{{Path: "Dockerfile", Content: "a"}, {Path: "run.sh", Content: "x"}, {Path: "same", Content: "s"}}
	after := []store.StackFile{{Path: "Dockerfile", Content: "b"}, {Path: "new.conf"}, {Path: "same", Content: "s"}}
	if got := changedFiles(before, after); !reflect.DeepEqual(got, []string{"Dockerfile", "new.conf", "run.sh"}) {
		t.Errorf("changed: %v", got)
	}
	if got := changedFiles(after, after); len(got) != 0 {
		t.Errorf("no changes: %v", got)
	}
	st := store.Stack{Compose: "c", Env: "e", Files: before}
	hideStackFiles(&st)
	if st.Compose != "" || st.Env != "" || st.Files == nil || len(st.Files) != 0 {
		t.Errorf("not hidden: %+v", st)
	}
}

// Writing stack files is root on the host: below admin, only stacks the
// caller created can be changed (see owner_test.go for the rest).
func TestStackWritesAdminOnly(t *testing.T) {
	x, _ := newOwnerRig(t)
	x.user = store.User{ID: "u-op", Username: "op", Role: "operator"}
	body := `{"compose":"services: {}","files":[{"path":"Dockerfile","content":"FROM alpine"}]}`
	w := x.do("PUT", "/api/stacks/"+stackMine, body)
	if w.Code != http.StatusForbidden {
		t.Errorf("PUT another's stack by an operator: %d %s", w.Code, w.Body)
	}
}
