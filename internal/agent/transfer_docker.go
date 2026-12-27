package agent

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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
}

// HostDirs is what copying host folders needs besides Transferer.
type HostDirs interface {
	StatHostDir(ctx context.Context, path string) (wire.HostDirStat, error)
	// MakeHostDir creates a host folder (and its parents) owned by root.
	MakeHostDir(ctx context.Context, path string) error
	// ClearHostDir deletes what's inside a host folder, not the folder.
	ClearHostDir(ctx context.Context, path string) error
	// ReadHostDir streams a folder's own files (not those of filesystems
	// mounted inside it) as a tar archive under th-data/, leaving out the
	// subfolders in exclude.
	ReadHostDir(ctx context.Context, path string, exclude []string) (io.ReadCloser, error)
	// WriteHostDir unpacks such an archive into a folder, without writing
	// into filesystems mounted inside it.
	WriteHostDir(ctx context.Context, path string, tar io.Reader) error
}

type VolumeInfo struct {
	Driver  string
	Options map[string]string
	Labels  map[string]string
}

const (
	helperLabel    = "tainerhub.helper"
	helperKeyLabel = "tainerhub.helper-key"
)

// helperKey marks the helpers this agent process creates. Hiding a
// container because it carries helperLabel alone would let anyone who
// can set labels (an image's LABEL, say, in a power user's build) hide a
// container from TainerHub's lists and monitoring; the key is random and
// never shown. A helper left from before the agent restarted shows up as
// an ordinary container, which is harmless.
var helperKey = func() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}()

// helperLabels are the labels of a helper of kind.
func helperLabels(kind string) map[string]string {
	return map[string]string{helperLabel: kind, helperKeyLabel: helperKey}
}

// ownHelper reports whether labels are those of one of this agent's helpers.
func ownHelper(labels map[string]string) bool {
	return labels[helperLabel] != "" && labels[helperKeyLabel] == helperKey
}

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
	case m.Volume != "" && m.Bind == "":
		// NoCopy: never seed the volume with the image's own files.
		mt = helperMount{Type: "volume", Source: m.Volume, Target: "/" + wire.TransferRoot, VolumeOptions: &struct{ NoCopy bool }{true}}
	case m.Bind != "" && m.Volume == "":
		mt = helperMount{Type: "bind", Source: m.Bind, Target: "/" + wire.TransferRoot}
	default:
		return "", errors.New("helper needs exactly one mount")
	}
	body := map[string]any{
		"Image":           image,
		"Entrypoint":      []string{"/nonexistent"}, // never started
		"Labels":          helperLabels("transfer"),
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

// RemoveContainer removes a helper container, with the anonymous volume
// Docker made for it (v=1): the agent's image declares VOLUME /data, so
// every helper gets one, and without v=1 each would be left behind. Volumes
// a helper mounts by name stay, whatever their name looks like: Docker only
// deletes those it made for the container itself.
func (d *SocketDocker) RemoveContainer(ctx context.Context, id string) error {
	return d.remove(ctx, "/containers/"+url.PathEscape(id)+"?force=1&v=1")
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

// errNoFolder: the host folder doesn't exist.
var errNoFolder = errors.New("no such folder")

// runDirHelper runs `tainerhub-agent dir-helper args...` in a helper
// container that mounts host folder p at /th-data (see dirhelper.go),
// feeding it stdin if not nil and copying its output to stdout.
func (d *SocketDocker) runDirHelper(ctx context.Context, p string, stdin io.Reader, stdout io.Writer, args ...string) error {
	return d.runDirHelperWith(ctx, hostDirMount(p), stdin, stdout, args...)
}

// runDirHelperWith is runDirHelper with the given mount at /th-data.
func (d *SocketDocker) runDirHelperWith(ctx context.Context, mt helperMount, stdin io.Reader, stdout io.Writer, args ...string) error {
	image, err := d.HelperImage(ctx)
	if err != nil {
		return err
	}
	body := map[string]any{
		"Image":           image,
		"Entrypoint":      append([]string{"/tainerhub-agent", "dir-helper"}, args...),
		"Labels":          helperLabels("transfer"),
		"NetworkDisabled": true,
		"AttachStdin":     stdin != nil, "OpenStdin": stdin != nil, "StdinOnce": stdin != nil,
		"AttachStdout": true, "AttachStderr": true,
		"HostConfig": map[string]any{
			"Mounts":      []helperMount{mt},
			"NetworkMode": "none",
			"SecurityOpt": []string{"no-new-privileges:true"},
			"CpuShares":   2, // the lowest: apps come first when the CPU is busy
		},
	}
	resp, err := d.doBody(ctx, http.MethodPost, "/containers/create", nil, body)
	if notFound(err) {
		return errNoFolder
	}
	if err != nil {
		return fmt.Errorf("create helper: %w", err)
	}
	var created struct{ Id string }
	if err := jsonDecode(resp, &created); err != nil || created.Id == "" {
		return fmt.Errorf("create helper: %v", err)
	}
	id := created.Id
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = d.RemoveContainer(ctx, id)
	}()

	// Attach before starting, so no output is missed.
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", d.socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	q := "stream=1&stdout=1&stderr=1"
	if stdin != nil {
		q += "&stdin=1"
	}
	if _, err := fmt.Fprintf(conn, "POST /containers/%s/attach?%s HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: 0\r\n\r\n", url.PathEscape(id), q); err != nil {
		return err
	}
	br := bufio.NewReader(conn)
	hr, err := http.ReadResponse(br, nil)
	if err != nil {
		return fmt.Errorf("attach to helper: %w", err)
	}
	if hr.StatusCode != http.StatusSwitchingProtocols && hr.StatusCode != http.StatusOK {
		return fmt.Errorf("attach to helper: %s", hr.Status)
	}
	if resp, err := d.do(ctx, http.MethodPost, "/containers/"+id+"/start", nil); err != nil {
		return fmt.Errorf("start helper: %w", err)
	} else {
		resp.Body.Close()
	}

	inErr := make(chan error, 1)
	if stdin != nil {
		go func() {
			_, err := io.Copy(conn, stdin)
			if cw, ok := conn.(interface{ CloseWrite() error }); ok {
				_ = cw.CloseWrite() // end of stdin: the helper finishes
			}
			inErr <- err
		}()
	} else {
		inErr <- nil
	}
	var stderr strings.Builder
	outErr := demuxStreams(br, stdout, &limitedWriter{w: &stderr, n: 4096})
	if outErr != nil && !errors.Is(outErr, io.EOF) {
		conn.Close()
		<-inErr
		return outErr // the reader went away, or the connection broke
	}
	if err := <-inErr; err != nil {
		return err
	}

	resp, err = d.do(ctx, http.MethodPost, "/containers/"+id+"/wait", nil)
	if err != nil {
		return fmt.Errorf("wait for helper: %w", err)
	}
	var waited struct{ StatusCode int }
	if err := jsonDecode(resp, &waited); err != nil {
		return err
	}
	if waited.StatusCode != 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", waited.StatusCode)
		}
		return errors.New(msg)
	}
	return nil
}

// demuxStreams splits Docker's multiplexed attach stream into stdout and
// stderr (see demux).
func demuxStreams(r io.Reader, stdout, stderr io.Writer) error {
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return io.EOF
			}
			return err
		}
		w := stdout
		if hdr[0] == 2 {
			w = stderr
		}
		if _, err := io.CopyN(w, r, int64(binary.BigEndian.Uint32(hdr[4:8]))); err != nil {
			return err
		}
	}
}

// limitedWriter keeps the first n bytes and drops the rest.
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}

// StatHostDir looks at a host folder through a helper container, so the
// agent needs no access to the host's files.
func (d *SocketDocker) StatHostDir(ctx context.Context, p string) (wire.HostDirStat, error) {
	var out strings.Builder
	err := d.runDirHelper(ctx, p, nil, &out, "stat")
	if errors.Is(err, errNoFolder) {
		return wire.HostDirStat{}, nil
	}
	if err != nil {
		return wire.HostDirStat{}, fmt.Errorf("look at %s: %w", p, err)
	}
	var st wire.HostDirStat
	if err := json.Unmarshal([]byte(out.String()), &st); err != nil {
		return st, fmt.Errorf("look at %s: %w", p, err)
	}
	return st, nil
}

// ReadHostDir streams a host folder as a tar archive (entries under
// th-data/), leaving out the subfolders in exclude.
func (d *SocketDocker) ReadHostDir(ctx context.Context, p string, exclude []string) (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	go func() {
		_ = pw.CloseWithError(d.runDirHelper(ctx, p, nil, pw, append([]string{"tar"}, exclude...)...))
	}()
	return pr, nil
}

// WriteHostDir unpacks a tar archive from ReadHostDir into a host folder.
func (d *SocketDocker) WriteHostDir(ctx context.Context, p string, tar io.Reader) error {
	return d.runDirHelper(ctx, p, tar, io.Discard, "untar")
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

// InnerMounts lists the filesystems mounted inside a host folder (a share,
// another disk). The helper mounts the folder recursively for this, but
// only reads its own mount table: nothing inside is walked.
func (d *SocketDocker) InnerMounts(ctx context.Context, p string) ([]wire.InnerMount, error) {
	var out strings.Builder
	mt := helperMount{Type: "bind", Source: p, Target: "/" + wire.TransferRoot, ReadOnly: true}
	if err := d.runDirHelperWith(ctx, mt, nil, &out, "mounts"); err != nil {
		return nil, err
	}
	var ms []wire.InnerMount
	err := json.Unmarshal([]byte(out.String()), &ms)
	return ms, err
}
