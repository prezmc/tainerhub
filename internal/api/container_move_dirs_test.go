package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/wire"
)

// dirEnv is fakeCtrEnv with host folders on each host and agents that can
// copy them.
type dirEnv struct {
	*fakeCtrEnv
	dirs   map[string]map[string]wire.HostDirStat // host -> path -> stat (missing: doesn't exist)
	copies []wire.TransferItem
}

func newDirEnv() *dirEnv {
	e := &dirEnv{fakeCtrEnv: newFakeCtrEnv()}
	for _, h := range e.hellos {
		h.HostDirTransfer = true
	}
	e.exp.Binds = []string{"/etc/localtime", "/mnt/media", "/srv/full", "/srv/nas-here", "/srv/ready", "/srv/web/conf"}
	e.dirs = map[string]map[string]wire.HostDirStat{
		hostA: {
			"/srv/web/conf": {Exists: true, Dir: true},
			"/srv/full":     {Exists: true, Dir: true},
			"/srv/ready":    {Exists: true, Dir: true},
			"/mnt/media":    {Exists: true, Dir: true, Network: "cifs"},
			"/srv/nas-here": {Exists: true, Dir: true},
		},
		hostB: {
			"/srv/full":     {Exists: true, Dir: true},              // has files
			"/srv/ready":    {Exists: true, Dir: true, Empty: true}, // a mount point made ready
			"/srv/nas-here": {Exists: true, Dir: true, Empty: true, Network: "nfs4"},
		},
	}
	return e
}

func (e *dirEnv) operate(ctx context.Context, id string, op wire.Operation) (json.RawMessage, error) {
	if op.Kind == wire.OpHostDirStat {
		return json.Marshal(e.dirs[id][op.Target])
	}
	return e.fakeCtrEnv.operate(ctx, id, op)
}

func (e *dirEnv) copy(ctx context.Context, src, dst string, item wire.TransferItem, max int64, progress func(int64)) (registry.CopyResult, error) {
	e.copies = append(e.copies, item)
	return e.fakeCtrEnv.copy(ctx, src, dst, item, max, progress)
}

func folderByPath(rep ctrMoveReport, p string) moveFolder {
	for _, f := range rep.Folders {
		if f.Path == p {
			return f
		}
	}
	return moveFolder{}
}

func TestCheckContainerMoveFolders(t *testing.T) {
	env := newDirEnv()
	rep := checkContainerMove(context.Background(), env, hostA, "web", hostB)
	if len(rep.Blockers) > 0 {
		t.Fatalf("blockers: %v", rep.Blockers)
	}
	if f := folderByPath(rep, "/srv/web/conf"); !f.Copyable || f.Ready {
		t.Errorf("missing on the target: %+v", f)
	}
	if f := folderByPath(rep, "/srv/ready"); !f.Copyable || !f.Ready {
		t.Errorf("empty on the target: %+v", f)
	}
	if f := folderByPath(rep, "/srv/full"); f.Copyable || !strings.Contains(f.Reason, "already has files") {
		t.Errorf("full on the target: %+v", f)
	}
	if f := folderByPath(rep, "/etc/localtime"); f.Copyable || !strings.Contains(f.Reason, "system") {
		t.Errorf("system path: %+v", f)
	}
	if f := folderByPath(rep, "/mnt/media"); f.Copyable || f.Network != "cifs" || !strings.Contains(f.Reason, "mount the same share on beta") {
		t.Errorf("network share on the source: %+v", f)
	}
	if f := folderByPath(rep, "/srv/nas-here"); f.Copyable || !strings.Contains(f.Reason, "write into the share") {
		t.Errorf("network share on the target: %+v", f)
	}

	// Older agents: nothing is copyable, and nobody is asked about it.
	old := newDirEnv()
	old.hellos[hostB].HostDirTransfer = false
	rep = checkContainerMove(context.Background(), old, hostA, "web", hostB)
	for _, f := range rep.Folders {
		if f.Copyable || !strings.Contains(f.Reason, "Update the agents") {
			t.Errorf("old agent: %+v", f)
		}
	}
}

func TestChosenFolders(t *testing.T) {
	rep := checkContainerMove(context.Background(), newDirEnv(), hostA, "web", hostB)
	got, msg := chosenFolders(rep, []folderCopy{{Path: "/srv/web/conf", Exclude: []string{" cache/ ", "cache", "logs/old", ""}}})
	if msg != "" || len(got) != 1 || !slices.Equal(got[0].Exclude, []string{"cache", "logs/old"}) {
		t.Errorf("got %+v, %q", got, msg)
	}
	for _, bad := range [][]folderCopy{
		{{Path: "/srv/full"}},  // has files on the target
		{{Path: "/srv/other"}}, // not one of its folders
		{{Path: "/srv/web/conf"}, {Path: "/srv/web/conf"}},
		{{Path: "/srv/web/conf", Exclude: []string{"../x"}}},
	} {
		if _, msg := chosenFolders(rep, bad); msg == "" {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func runDirMove(t *testing.T, env *dirEnv, dirs []folderCopy) (*fakeCtrRec, string, error) {
	t.Helper()
	rep := checkContainerMove(context.Background(), env, hostA, "web", hostB)
	if len(rep.Blockers) > 0 {
		t.Fatalf("blocked: %v", rep.Blockers)
	}
	rep.copyDirs = dirs
	rec := &fakeCtrRec{}
	var out strings.Builder
	m := &ctrMover{env: env, rec: rec, out: &out, rep: rep, health: 200 * time.Millisecond, stable: 0, poll: 10 * time.Millisecond}
	err := m.run(context.Background())
	return rec, out.String(), err
}

func TestContainerMoveCopiesFolders(t *testing.T) {
	env := newDirEnv()
	env.healthy = true
	rec, out, err := runDirMove(t, env, []folderCopy{{Path: "/srv/web/conf", Exclude: []string{"cache"}}})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	i := slices.IndexFunc(env.copies, func(it wire.TransferItem) bool { return it.Kind == wire.TransferHostDir })
	if i < 0 || env.copies[i].Name != "/srv/web/conf" || !slices.Equal(env.copies[i].Exclude, []string{"cache"}) {
		t.Fatalf("copies: %+v", env.copies)
	}
	if i != len(env.copies)-1 {
		t.Errorf("the folder should be copied after the volumes: %+v", env.copies)
	}
	if !strings.Contains(out, "Folder /srv/web/conf stays on alpha") {
		t.Errorf("output doesn't say the folder stays:\n%s", out)
	}
	// The old copy to delete later lists volumes only, never the folder.
	if rec.left != nil && slices.Contains(rec.left.Volumes, "/srv/web/conf") {
		t.Errorf("leftovers: %+v", rec.left)
	}
}

func TestContainerMoveFailureClearsFolder(t *testing.T) {
	env := newDirEnv()
	env.healthy = true
	env.failOn = map[string]error{"B container.create web start=true": context.DeadlineExceeded}
	_, out, err := runDirMove(t, env, []folderCopy{{Path: "/srv/web/conf"}})
	if err == nil {
		t.Fatal("the move should fail")
	}
	if !slices.Contains(env.calls, "B hostdir.clear /srv/web/conf") {
		t.Errorf("the copied folder wasn't emptied again: %v\n%s", env.calls, out)
	}
	if !slices.Contains(env.calls, "A start web-id") {
		t.Errorf("not started again on the source: %v", env.calls)
	}
}
