package agent

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Transferer is what copying volumes and stack folders needs from Docker.
// SocketDocker implements it; an agent whose Docker doesn't can't transfer.
//
// The agent runs with no capabilities, so it can't read or write files that
// belong to other users (a database's data folder, say). Docker can: the
// agent creates a helper container that is never started, with the data
// mounted at /th-data, and uses Docker's copy-from/to-container API, which
// keeps owners and permissions.
type Transferer interface {
	// HelperImage is an image present on this host to create helper
	// containers from: the agent's own.
	HelperImage(ctx context.Context) (string, error)
	// CreateHelper creates (without starting) a container with the data
	// mounted at /th-data: a volume by name, or a bind mount of a host path.
	CreateHelper(ctx context.Context, image string, m HelperMount) (string, error)
	RemoveContainer(ctx context.Context, id string) error
	// ArchiveGet returns a tar stream of path inside the container.
	ArchiveGet(ctx context.Context, id, path string) (io.ReadCloser, error)
	// ArchivePut unpacks a tar stream at path inside the container, keeping
	// the owners recorded in it.
	ArchivePut(ctx context.Context, id, path string, tar io.Reader) error
	// VolumeInfo returns a volume's driver, options and labels; ok is false
	// when it doesn't exist.
	VolumeInfo(ctx context.Context, name string) (v VolumeInfo, ok bool, err error)
	CreateVolume(ctx context.Context, name string, labels map[string]string) error
	RemoveVolume(ctx context.Context, name string) error
}

// HelperMount is what a helper container mounts at /th-data.
type HelperMount struct {
	Volume string // a named volume, or
	Bind   string // a host path, or
	// HostDir is a host folder mounted without the filesystems mounted
	// inside it (a network share, say), so only its own files are seen.
	// It must exist.
	HostDir string
}

// HostDirs is what copying host folders needs besides Transferer.
type HostDirs interface {
	StatHostDir(ctx context.Context, path string) (wire.HostDirStat, error)
	// MakeHostDir creates a host folder (and its parents) owned by root.
	MakeHostDir(ctx context.Context, path string) error
	// ClearHostDir deletes what's inside a host folder, not the folder.
	ClearHostDir(ctx context.Context, path string) error
}

type VolumeInfo struct {
	Driver  string
	Options map[string]string
	Labels  map[string]string
}

const helperLabel = "tainerhub.helper"

func (d *SocketDocker) HelperImage(ctx context.Context) (string, error) {
	self, _ := os.Hostname() // Docker sets it to the container ID unless overridden
	if !wire.ValidContainerRef(self) {
		return "", errors.New("can't identify this agent's container")
	}
	var insp struct{ Image string }
	if err := d.getJSON(ctx, "/containers/"+url.PathEscape(self)+"/json", nil, &insp); err != nil {
		return "", fmt.Errorf("can't find this agent's own container (was its hostname changed?): %w", err)
	}
	if insp.Image == "" {
		return "", errors.New("can't tell this agent's image")
	}
	return insp.Image, nil
}

func (d *SocketDocker) CreateHelper(ctx context.Context, image string, m HelperMount) (string, error) {
	var mt helperMount
	switch {
	case m.Volume != "" && m.Bind == "" && m.HostDir == "":
		// NoCopy: never seed the volume with the image's own files.
		mt = helperMount{Type: "volume", Source: m.Volume, Target: "/" + wire.TransferRoot, VolumeOptions: &struct{ NoCopy bool }{true}}
	case m.Bind != "" && m.Volume == "" && m.HostDir == "":
		mt = helperMount{Type: "bind", Source: m.Bind, Target: "/" + wire.TransferRoot}
	case m.HostDir != "" && m.Volume == "" && m.Bind == "":
		mt = hostDirMount(m.HostDir)
	default:
		return "", errors.New("helper needs exactly one mount")
	}
	body := map[string]any{
		"Image":           image,
		"Entrypoint":      []string{"/nonexistent"}, // never started
		"Labels":          map[string]string{helperLabel: "transfer"},
		"NetworkDisabled": true,
		"HostConfig":      map[string]any{"Mounts": []helperMount{mt}, "NetworkMode": "none"},
	}
	resp, err := d.doBody(ctx, http.MethodPost, "/containers/create", nil, body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct{ Id string }
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Id == "" {
		return "", fmt.Errorf("docker: no container id: %v", err)
	}
	return out.Id, nil
}

func (d *SocketDocker) RemoveContainer(ctx context.Context, id string) error {
	return d.remove(ctx, "/containers/"+url.PathEscape(id)+"?force=1")
}

func (d *SocketDocker) ArchiveGet(ctx context.Context, id, path string) (io.ReadCloser, error) {
	resp, err := d.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/archive", url.Values{"path": {path}})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (d *SocketDocker) ArchivePut(ctx context.Context, id, path string, tar io.Reader) error {
	// No copyUIDGID: Docker then keeps each entry's owner from the archive.
	// With it, Docker chowns everything to the helper container's user,
	// which for the agent's image (USER 0) makes every file root's.
	q := url.Values{"path": {path}, "noOverwriteDirNonDir": {"true"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://docker/containers/"+url.PathEscape(id)+"/archive?"+q.Encode(), tar)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := d.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return dockerError(resp)
	}
	return nil
}

func (d *SocketDocker) VolumeInfo(ctx context.Context, name string) (VolumeInfo, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/volumes/"+url.PathEscape(name), nil)
	if err != nil {
		return VolumeInfo{}, false, err
	}
	resp, err := d.c.Do(req)
	if err != nil {
		return VolumeInfo{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return VolumeInfo{}, false, nil
	}
	if resp.StatusCode >= 400 {
		return VolumeInfo{}, false, dockerError(resp)
	}
	var v VolumeInfo
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return VolumeInfo{}, false, err
	}
	return v, true, nil
}

func (d *SocketDocker) CreateVolume(ctx context.Context, name string, labels map[string]string) error {
	resp, err := d.doBody(ctx, http.MethodPost, "/volumes/create", nil, map[string]any{"Name": name, "Driver": "local", "Labels": labels})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (d *SocketDocker) RemoveVolume(ctx context.Context, name string) error {
	return d.remove(ctx, "/volumes/"+url.PathEscape(name))
}

func dockerError(resp *http.Response) error {
	var e struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
	if e.Message == "" {
		e.Message = resp.Status
	}
	return fmt.Errorf("docker: %s", e.Message)
}

type helperMount struct {
	Type          string
	Source        string
	Target        string
	ReadOnly      bool                         `json:",omitempty"`
	VolumeOptions *struct{ NoCopy bool }       `json:",omitempty"`
	BindOptions   *struct{ NonRecursive bool } `json:",omitempty"`
}

// hostDirMount binds a host folder at /th-data without the mounts inside it.
func hostDirMount(p string) helperMount {
	return helperMount{Type: "bind", Source: p, Target: "/" + wire.TransferRoot, BindOptions: &struct{ NonRecursive bool }{true}}
}

// notFound says whether Docker refused a bind mount because its source
// doesn't exist.
func notFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "does not exist")
}

// StatHostDir looks at a host folder through a helper container (never
// started) that mounts it, so the agent needs no access to the host's files.
func (d *SocketDocker) StatHostDir(ctx context.Context, p string) (wire.HostDirStat, error) {
	var st wire.HostDirStat
	image, err := d.HelperImage(ctx)
	if err != nil {
		return st, err
	}
	id, err := d.CreateHelper(ctx, image, HelperMount{HostDir: p})
	if notFound(err) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("look at %s: %w", p, err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = d.RemoveContainer(ctx, id)
	}()
	st.Exists = true
	r, err := d.ArchiveGet(ctx, id, "/"+wire.TransferRoot)
	if err != nil {
		return st, fmt.Errorf("look at %s: %w", p, err)
	}
	defer r.Close()
	st.Dir, st.Empty, err = scanTar(r)
	return st, err
}

// scanTar reads a helper's archive of th-data up to its first file: dir
// says th-data is a folder, empty that it holds nothing but folders.
func scanTar(r io.Reader) (dir, empty bool, err error) {
	tr := tar.NewReader(r)
	first := true
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return dir, dir, nil
		}
		if err != nil {
			return false, false, fmt.Errorf("read archive: %w", err)
		}
		if first {
			first = false
			if h.Typeflag != tar.TypeDir {
				return false, false, nil
			}
			dir = true
			continue
		}
		if h.Typeflag != tar.TypeDir {
			return true, false, nil
		}
	}
}

// MakeHostDir creates a host folder with a helper whose legacy -v style
// bind mount makes Docker create the missing folder (owned by root).
func (d *SocketDocker) MakeHostDir(ctx context.Context, p string) error {
	return d.runHelper(ctx, nil, []string{p + ":/" + wire.TransferRoot}, "/tainerhub-agent", "noop-helper")
}

// ClearHostDir deletes everything inside a host folder (see RunCleanup).
func (d *SocketDocker) ClearHostDir(ctx context.Context, p string) error {
	return d.RunCleanup(ctx, p)
}
