package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

// fakeHostDirs is fakeTransferer with host folders kept under root on disk:
// host path /srv/app is root/srv/app.
type fakeHostDirs struct {
	*fakeTransferer
	root    string
	cleared []string
}

func newFakeHostDirs(t *testing.T) *fakeHostDirs {
	return &fakeHostDirs{fakeTransferer: newFakeTransferer(), root: t.TempDir()}
}

func (f *fakeHostDirs) on(p string) string { return filepath.Join(f.root, p) }

func (f *fakeHostDirs) CreateHelper(ctx context.Context, image string, m HelperMount) (string, error) {
	if m.HostDir != "" {
		if _, err := os.Stat(f.on(m.HostDir)); err != nil {
			return "", errors.New("invalid mount config for type \"bind\": bind source path does not exist")
		}
		m = HelperMount{Bind: f.on(m.HostDir)}
	}
	return f.fakeTransferer.CreateHelper(ctx, image, m)
}

func (f *fakeHostDirs) StatHostDir(_ context.Context, p string) (wire.HostDirStat, error) {
	fi, err := os.Stat(f.on(p))
	if err != nil {
		return wire.HostDirStat{}, nil
	}
	st := wire.HostDirStat{Exists: true, Dir: fi.IsDir(), Empty: fi.IsDir()}
	_ = filepath.Walk(f.on(p), func(_ string, fi os.FileInfo, _ error) error {
		if fi != nil && !fi.IsDir() {
			st.Empty = false
		}
		return nil
	})
	return st, nil
}

func (f *fakeHostDirs) MakeHostDir(_ context.Context, p string) error {
	return os.MkdirAll(f.on(p), 0o755)
}

func (f *fakeHostDirs) ClearHostDir(_ context.Context, p string) error {
	f.cleared = append(f.cleared, p)
	ents, err := os.ReadDir(f.on(p))
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := os.RemoveAll(filepath.Join(f.on(p), e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o640); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTransferHostDir(t *testing.T) {
	src, dst := newFakeHostDirs(t), newFakeHostDirs(t)
	writeTree(t, src.on("/opt/app"), map[string]string{
		"config/settings.json":  "{}",
		"cache/subtitles/a.srt": "big",
		"cachefile":             "kept: only the cache folder is left out",
		"data/tmp/x":            "left out too",
		"data/keep":             "kept",
	})
	hub := &memHub{}
	from := &transferRunner{docker: src, hub: hub}
	to := &transferRunner{docker: dst, hub: hub}
	item := wire.TransferItem{Kind: wire.TransferHostDir, Name: "/opt/app", Exclude: []string{"cache", "data/tmp"}}
	sent, got, sendErr, recvErr := copyItem(t, hub, from, to, item)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("send %v, receive %v", sendErr, recvErr)
	}
	if sent != got {
		t.Errorf("sent %+v, got %+v", sent, got)
	}
	for name, want := range map[string]bool{"config/settings.json": true, "cachefile": true, "data/keep": true, "cache": false, "data/tmp": false} {
		_, err := os.Stat(filepath.Join(dst.on("/opt/app"), name))
		if (err == nil) != want {
			t.Errorf("%s copied=%v, want %v", name, err == nil, want)
		}
	}
	if !received.has("/opt/app") {
		t.Error("the receiver should remember the folder it received")
	}

	// A folder that has files on the target is never written into.
	_, err := to.run(context.Background(), wire.TransferCommand{ID: strings.Repeat("34", 16), Role: wire.TransferReceive, Item: item, MaxBytes: 1 << 20})
	if err == nil || !strings.Contains(err.Error(), "already has files") {
		t.Errorf("err = %v", err)
	}
}

// A target holding only empty folders (mount points made ready) is fine,
// and a failed copy empties it again.
func TestTransferHostDirIntoReadyFolderUndo(t *testing.T) {
	src, dst := newFakeHostDirs(t), newFakeHostDirs(t)
	writeTree(t, src.on("/srv/app"), map[string]string{"a.txt": "a"})
	if err := os.MkdirAll(dst.on("/srv/app/media"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst.putErr = errors.New("disk full")
	hub := &memHub{}
	_, _, _, recvErr := copyItem(t, hub, &transferRunner{docker: src, hub: hub}, &transferRunner{docker: dst, hub: hub},
		wire.TransferItem{Kind: wire.TransferHostDir, Name: "/srv/app"})
	if recvErr == nil {
		t.Fatal("the receive should fail")
	}
	if len(dst.cleared) != 1 || dst.cleared[0] != "/srv/app" {
		t.Errorf("cleared %v", dst.cleared)
	}
	if _, err := os.Stat(dst.on("/srv/app/a.txt")); !os.IsNotExist(err) {
		t.Errorf("partial copy left: %v", err)
	}
}

func TestTransferHostDirRefusals(t *testing.T) {
	hub := &memHub{}
	// Agents whose Docker can't copy host folders say so.
	plain := &transferRunner{docker: newFakeTransferer(), hub: hub}
	_, err := plain.run(context.Background(), wire.TransferCommand{ID: strings.Repeat("56", 16), Role: wire.TransferSend,
		Item: wire.TransferItem{Kind: wire.TransferHostDir, Name: "/srv/app"}, MaxBytes: 1 << 20})
	if err == nil || !strings.Contains(err.Error(), "can't copy host folders") {
		t.Errorf("err = %v", err)
	}
	// A missing source folder.
	src := newFakeHostDirs(t)
	_, err = (&transferRunner{docker: src, hub: hub}).run(context.Background(), wire.TransferCommand{ID: strings.Repeat("78", 16), Role: wire.TransferSend,
		Item: wire.TransferItem{Kind: wire.TransferHostDir, Name: "/srv/none"}, MaxBytes: 1 << 20})
	if err == nil || !strings.Contains(err.Error(), "doesn't exist") {
		t.Errorf("err = %v", err)
	}
}

// The hub can only clear folders this agent received.
func TestHostDirClearOnlyReceived(t *testing.T) {
	d := NewSocketDocker("/nonexistent.sock")
	_, err := d.Operate(context.Background(), wire.Operation{Kind: wire.OpHostDirClear, Target: "/srv/never-received"})
	if err == nil || !strings.Contains(err.Error(), "not clearing it") {
		t.Errorf("err = %v", err)
	}
}

func TestScanTar(t *testing.T) {
	src := newFakeHostDirs(t)
	writeTree(t, src.on("/a"), map[string]string{"f": "x"})
	if err := os.MkdirAll(src.on("/b/mnt/media"), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string][2]bool{"/a": {true, false}, "/b": {true, true}} {
		id, err := src.CreateHelper(context.Background(), "sha256:agent", HelperMount{HostDir: p})
		if err != nil {
			t.Fatal(err)
		}
		r, _ := src.ArchiveGet(context.Background(), id, "/"+wire.TransferRoot)
		dir, empty, err := scanTar(r)
		if err != nil || dir != want[0] || empty != want[1] {
			t.Errorf("%s: dir=%v empty=%v err=%v, want %v", p, dir, empty, err, want)
		}
	}
}
