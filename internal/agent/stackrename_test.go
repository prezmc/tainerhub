package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

// renameRig is a deployed stack "shop" with a volume compose names after
// the project (shop_data, holding a file), one with a fixed name and an
// external one; a fake compose that resolves names per project and fails
// `up` for a project listed in the fail-up file; and fake Docker volumes.
type renameRig struct {
	r           *StackRunner
	logs        string
	docker      *fakeTransferer
	containers  []wire.Container
	projectVols map[string][]string
}

const renameCompose = "services:\n  db:\n    image: postgres\n    volumes:\n      - data:/var/lib/postgresql/data\n      - ./conf:/conf\nvolumes:\n  data: {}\n  shared:\n    name: fixed\n  ext:\n    external: true\n    name: outside\n"

func newRenameRig(t *testing.T) *renameRig {
	t.Helper()
	tmp := t.TempDir()
	logs := filepath.Join(tmp, "logs")
	if err := os.Mkdir(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
echo "$*" >> "` + logs + `/calls"
p=""; prev=""
for a in "$@"; do [ "$prev" = "--project-name" ] && p="$a"; prev="$a"; done
case "$*" in
  *"version --short"*) echo "5.8.0"; exit 0 ;;
  *"config --format json"*)
    echo '{"services":{"db":{"image":"postgres"}},"volumes":{"data":{"name":"'"$p"'_data"},"shared":{"name":"fixed"},"ext":{"name":"outside","external":true}}}'
    exit 0 ;;
  *" up "*) if grep -qx "$p" "` + logs + `/fail-up" 2>/dev/null; then echo "boom" >&2; exit 1; fi ;;
esac
echo "fake compose ok"
`
	bin := filepath.Join(tmp, "docker-compose")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	x := &renameRig{logs: logs, docker: newFakeTransferer(), projectVols: map[string][]string{}}
	x.r = &StackRunner{Dir: filepath.Join(tmp, "stacks"), Bin: bin, Socket: "/var/run/docker.sock", WorkDir: filepath.Join(tmp, "work"),
		Transfer:       x.docker,
		Containers:     func(context.Context) ([]wire.Container, error) { return x.containers, nil },
		ProjectVolumes: func(_ context.Context, p string) ([]string, error) { return x.projectVols[p], nil },
	}
	dir := filepath.Join(x.r.Dir, "shop")
	if err := os.MkdirAll(filepath.Join(dir, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{composeFile: renameCompose, envFile: "A=1\n", "conf/app.ini": "x=1\n"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	x.docker.volumes["shop_data"] = &memVolume{
		info:  VolumeInfo{Driver: "local", Labels: map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.volume": "data", "com.docker.compose.config-hash": "abc"}},
		files: map[string]memFile{"": {dir: true, mode: 0o700, uid: 999}, "PG_VERSION": {mode: 0o600, uid: 999, data: "17\n"}},
	}
	x.docker.volumes["fixed"] = &memVolume{info: VolumeInfo{Driver: "local"}, files: map[string]memFile{}}
	x.docker.volumes["outside"] = &memVolume{info: VolumeInfo{Driver: "local"}, files: map[string]memFile{}}
	return x
}

func (x *renameRig) rename(to string) (string, error) {
	var out bytes.Buffer
	err := x.r.Run(context.Background(), wire.StackCommand{Action: wire.StackRename, Name: "shop", NewName: to, StackID: "st-1"}, &out)
	return out.String(), err
}

func (x *renameRig) calls() string {
	b, _ := os.ReadFile(filepath.Join(x.logs, "calls"))
	return string(b)
}

func TestStackRename(t *testing.T) {
	x := newRenameRig(t)
	out, err := x.rename("store")
	if err != nil {
		t.Fatalf("rename: %v\n%s", err, out)
	}
	oldDir, newDir := filepath.Join(x.r.Dir, "shop"), filepath.Join(x.r.Dir, "store")
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatal("the old folder is still there")
	}
	if b, _ := os.ReadFile(filepath.Join(newDir, "conf/app.ini")); string(b) != "x=1\n" {
		t.Fatalf("bind-mounted data didn't move with the folder: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(newDir, composeFile)); string(b) != renameCompose {
		t.Fatal("compose file didn't move")
	}
	// The volume was copied, owners kept, labels the new project's.
	nv := x.docker.volumes["store_data"]
	if nv == nil {
		t.Fatal("store_data wasn't created")
	}
	if f := nv.files["PG_VERSION"]; f.data != "17\n" || f.uid != 999 {
		t.Fatalf("copied file = %+v", f)
	}
	if l := nv.info.Labels; l["com.docker.compose.project"] != "store" || l["com.docker.compose.volume"] != "data" || l["com.docker.compose.config-hash"] != "" {
		t.Fatalf("labels = %v", l)
	}
	// The old volume stays as a backup; fixed and external ones are left alone.
	if x.docker.volumes["shop_data"] == nil || x.docker.volumes["fixed"] == nil {
		t.Fatal("a volume was removed")
	}
	if len(x.docker.volumes) != 4 {
		t.Fatalf("volumes: %v", len(x.docker.volumes))
	}
	if len(x.docker.helpers) != 0 {
		t.Fatalf("helper containers left: %v", x.docker.helpers)
	}
	calls := x.calls()
	for _, want := range []string{"--project-name shop --file " + oldDir + "/compose.yaml --project-directory " + oldDir + " --progress plain stop",
		"--project-name shop --file " + oldDir + "/compose.yaml --project-directory " + oldDir + " --progress plain down --remove-orphans",
		"--project-name store --file " + newDir + "/compose.yaml --project-directory " + newDir + " --progress plain up --detach --remove-orphans"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing call %q in\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "--volumes") {
		t.Fatal("a down removed volumes")
	}
	if id, _ := x.r.stackOwner("store"); id != "st-1" {
		t.Fatalf("owner of store = %q", id)
	}
	for _, want := range []string{"shop is now called store", "The old volumes stay on the host as a backup: shop_data", "Used as they are: outside, fixed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestStackRenameUndoesWhenStartFails(t *testing.T) {
	x := newRenameRig(t)
	if err := os.WriteFile(filepath.Join(x.logs, "fail-up"), []byte("store\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := x.rename("store")
	if err == nil || !strings.Contains(err.Error(), "runs under its old name shop again") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	oldDir := filepath.Join(x.r.Dir, "shop")
	if b, _ := os.ReadFile(filepath.Join(oldDir, "conf/app.ini")); string(b) != "x=1\n" {
		t.Fatal("the folder wasn't put back")
	}
	if _, err := os.Stat(filepath.Join(x.r.Dir, "store")); !os.IsNotExist(err) {
		t.Fatal("the new folder is still there")
	}
	if x.docker.volumes["store_data"] != nil {
		t.Fatal("the copy wasn't removed")
	}
	if f := x.docker.volumes["shop_data"].files["PG_VERSION"]; f.data != "17\n" {
		t.Fatal("the original volume changed")
	}
	if id, _ := x.r.stackOwner("store"); id != "" {
		t.Fatalf("store still owned by %q", id)
	}
	// It came back up under the old name, after taking down what started.
	calls := x.calls()
	down := strings.LastIndex(calls, "--project-name store --file")
	up := strings.LastIndex(calls, "--project-name shop --file "+oldDir+"/compose.yaml --project-directory "+oldDir+" --progress plain up --detach")
	if down < 0 || up < down {
		t.Fatalf("expected store down, then shop up:\n%s", calls)
	}
}

func TestStackRenameRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, to, want string
		setup          func(x *renameRig)
	}{
		{"folder with files", "store", "isn't empty", func(x *renameRig) {
			_ = os.MkdirAll(filepath.Join(x.r.Dir, "store"), 0o755)
			_ = os.WriteFile(filepath.Join(x.r.Dir, "store", "x"), nil, 0o600)
		}},
		{"containers", "store", "already has containers", func(x *renameRig) {
			x.containers = []wire.Container{{Name: "store-web-1", Project: "store"}}
		}},
		{"project volumes", "store", "store_old", func(x *renameRig) { x.projectVols["store"] = []string{"store_old"} }},
		{"target volume", "store", "a volume called store_data already exists", func(x *renameRig) {
			x.docker.volumes["store_data"] = &memVolume{info: VolumeInfo{Driver: "local"}, files: map[string]memFile{}}
		}},
		{"another owner", "store", "belongs to another stack", func(x *renameRig) { _ = x.r.setStackOwner("store", "st-2") }},
		{"absolute path", "store", "compose.yaml names the stack's folder", func(x *renameRig) {
			p := filepath.Join(x.r.Dir, "shop", composeFile)
			_ = os.WriteFile(p, []byte(renameCompose+"# "+filepath.Join(x.r.Dir, "shop")+"/conf\n"), 0o600)
		}},
		{"pinned", "store", "rolled back", func(x *renameRig) {
			_ = os.WriteFile(filepath.Join(x.r.Dir, "shop", wire.StackRollbackFile), []byte("services: {}\n"), 0o600)
		}},
		{"own project", "tainerhub", "TainerHub", func(x *renameRig) {
			x.r.OwnProject = func(context.Context) string { return "tainerhub" }
		}},
		{"old agent", "store", "update it", func(x *renameRig) { x.r.Transfer = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newRenameRig(t)
			tc.setup(x)
			out, err := x.rename(tc.to)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q\n%s", err, tc.want, out)
			}
			if strings.Contains(x.calls(), " stop") || strings.Contains(x.calls(), " down") {
				t.Fatalf("something ran:\n%s", x.calls())
			}
			if _, err := os.Stat(filepath.Join(x.r.Dir, "shop", composeFile)); err != nil {
				t.Fatal("the stack's folder moved")
			}
		})
	}
	// A rename the wire rules refuse.
	x := newRenameRig(t)
	if _, err := x.rename("shop"); err == nil {
		t.Fatal("rename to the same name accepted")
	}
	if _, err := x.rename("Bad Name"); err == nil {
		t.Fatal("invalid name accepted")
	}
}

func TestStackRenameRemovesCopyWhenCopyFails(t *testing.T) {
	x := newRenameRig(t)
	x.docker.putErr = errors.New("disk full")
	out, err := x.rename("store")
	if err == nil || !strings.Contains(err.Error(), "disk full") || !strings.Contains(err.Error(), "old name shop again") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if x.docker.volumes["store_data"] != nil {
		t.Fatal("the partial copy wasn't removed")
	}
	calls := x.calls()
	if strings.Contains(calls, " down") || !strings.Contains(calls, "--progress plain start") {
		t.Fatalf("want the stack started again, never taken down:\n%s", calls)
	}
}

func TestMentionsPath(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want bool
	}{
		{"- /stacks/web/data:/data", true},
		{"- /stacks/web:/x", true},
		{"/stacks/web", true},
		{"- /stacks/web2/data:/data", false},
		{"- /stacks/web.old:/x", false},
		{"- /stacks/web2 and /stacks/web\n", true},
		{"- ./data:/data", false},
	} {
		if got := mentionsPath(tc.s, "/stacks/web"); got != tc.want {
			t.Errorf("mentionsPath(%q) = %v", tc.s, got)
		}
	}
}
