package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// The fake runs the helper's own code on disk, as the helper container would.
func (f *fakeHostDirs) StatHostDir(_ context.Context, p string) (wire.HostDirStat, error) {
	var out bytes.Buffer
	if _, err := os.Stat(f.on(p)); err != nil {
		return wire.HostDirStat{}, nil
	}
	if err := dirHelper(f.on(p), []string{"stat"}, nil, &out); err != nil {
		return wire.HostDirStat{}, err
	}
	var st wire.HostDirStat
	err := json.Unmarshal(out.Bytes(), &st)
	return st, err
}

func (f *fakeHostDirs) ReadHostDir(_ context.Context, p string, exclude []string) (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	go func() { _ = pw.CloseWithError(dirHelper(f.on(p), append([]string{"tar"}, exclude...), nil, pw)) }()
	return pr, nil
}

func (f *fakeHostDirs) WriteHostDir(_ context.Context, p string, r io.Reader) error {
	if err := dirHelper(f.on(p), []string{"untar"}, r, io.Discard); err != nil {
		return err
	}
	return f.putErr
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

func TestDirHelper(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{"config/settings.json": "{}", "cache/x": "big", "notes.txt": "hi"})
	if err := os.Chmod(filepath.Join(src, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("notes.txt", filepath.Join(src, "latest")); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(src, "notes.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	var tarball bytes.Buffer
	if err := dirHelper(src, []string{"tar", "cache"}, nil, &tarball); err != nil {
		t.Fatal(err)
	}
	if err := dirHelper(dst, []string{"untar"}, &tarball, io.Discard); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "config/settings.json")); err != nil || string(b) != "{}" {
		t.Errorf("settings: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "cache")); !os.IsNotExist(err) {
		t.Errorf("cache was copied: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(dst, "config")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("config mode: %v %v", fi.Mode(), err)
	}
	if l, err := os.Readlink(filepath.Join(dst, "latest")); err != nil || l != "notes.txt" {
		t.Errorf("symlink: %q %v", l, err)
	}
	if fi, err := os.Stat(filepath.Join(dst, "notes.txt")); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("time not kept: %v %v", fi.ModTime(), err)
	}

	// An archive can't write outside the folder, even through a symlink.
	var evil bytes.Buffer
	tw := tar.NewWriter(&evil)
	_ = tw.WriteHeader(&tar.Header{Name: "th-data/out", Typeflag: tar.TypeSymlink, Linkname: "/tmp"})
	_ = tw.WriteHeader(&tar.Header{Name: "th-data/out/pwned", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644})
	_, _ = tw.Write([]byte("x"))
	_ = tw.Close()
	if err := dirHelper(t.TempDir(), []string{"untar"}, &evil, io.Discard); err == nil {
		t.Error("writing through a symlink out of the folder should fail")
	}

	// stat: only empty folders count as empty.
	empty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(empty, "media/films"), 0o755); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]bool{empty: true, dst: false} {
		var out bytes.Buffer
		if err := dirHelper(dir, []string{"stat"}, nil, &out); err != nil {
			t.Fatal(err)
		}
		var st wire.HostDirStat
		_ = json.Unmarshal(out.Bytes(), &st)
		if !st.Dir || st.Empty != want {
			t.Errorf("%s: %+v, want empty=%v", dir, st, want)
		}
	}
}

const sampleMountInfo = `22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw
40 22 0:50 / /th-data rw,relatime - ext4 /dev/sda1 rw
41 40 0:51 / /th-data/media rw,relatime shared:9 master:3 - cifs //nas/media rw,vers=3.0
42 40 0:52 / /th-data/my\040disk rw - xfs /dev/sdb1 rw
43 40 0:53 / /th-data/media rw - nfs4 nas:/export rw
44 22 0:54 / /th-dataX rw - nfs nas:/x rw
`

func TestMountInfo(t *testing.T) {
	ms := parseMountInfo(sampleMountInfo)
	if len(ms) != 6 || ms[3].point != "/th-data/my disk" || ms[2].fstype != "cifs" {
		t.Fatalf("%+v", ms)
	}
	f := filepath.Join(t.TempDir(), "mountinfo")
	if err := os.WriteFile(f, []byte(sampleMountInfo), 0o644); err != nil {
		t.Fatal(err)
	}
	old := mountInfoPath
	mountInfoPath = f
	t.Cleanup(func() { mountInfoPath = old })
	if got := rootFS("/th-data"); got != "ext4" {
		t.Errorf("rootFS = %q", got)
	}
	got := innerMounts("/th-data")
	want := []wire.InnerMount{{Path: "media", Type: "nfs4", Network: true}, {Path: "my disk", Type: "xfs"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("inner mounts %+v, want %+v", got, want)
	}
}

// A folder on a network share isn't measured or copied, and nothing is
// written into a share on the receiving side.
func TestNetworkFolder(t *testing.T) {
	src := newFakeHostDirs(t)
	writeTree(t, src.on("/mnt/media"), map[string]string{"film.mkv": "x"})
	f := filepath.Join(t.TempDir(), "mountinfo")
	if err := os.WriteFile(f, []byte("41 40 0:51 / "+src.on("/mnt/media")+" rw - cifs //nas/media rw\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := mountInfoPath
	mountInfoPath = f
	t.Cleanup(func() { mountInfoPath = old })

	var out bytes.Buffer
	if err := dirHelper(src.on("/mnt/media"), []string{"du", "60"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var r duResult
	_ = json.Unmarshal(out.Bytes(), &r)
	if r.Network != "cifs" || r.Bytes != 0 {
		t.Errorf("du: %+v", r)
	}

	hub := &memHub{}
	_, err := (&transferRunner{docker: src, hub: hub}).run(context.Background(), wire.TransferCommand{ID: strings.Repeat("9a", 16), Role: wire.TransferSend,
		Item: wire.TransferItem{Kind: wire.TransferHostDir, Name: "/mnt/media"}, MaxBytes: 1 << 20})
	if err == nil || !strings.Contains(err.Error(), "network share (cifs)") {
		t.Errorf("send: %v", err)
	}
	_, err = (&transferRunner{docker: src, hub: hub}).run(context.Background(), wire.TransferCommand{ID: strings.Repeat("9b", 16), Role: wire.TransferReceive,
		Item: wire.TransferItem{Kind: wire.TransferHostDir, Name: "/mnt/media"}, MaxBytes: 1 << 20})
	if err == nil || !strings.Contains(err.Error(), "write into it") {
		t.Errorf("receive: %v", err)
	}
}
