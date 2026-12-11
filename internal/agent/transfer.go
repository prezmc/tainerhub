package agent

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// incomingPrefix names the folder a stack folder is received into before it
// is renamed into place, so a failed copy never leaves a half-filled stack.
const incomingPrefix = ".tainerhub-incoming-"

// transferRunner sends or receives one item. hub opens the hub side of the
// stream: a POST of the sender's data, or a GET for the receiver.
type transferRunner struct {
	docker    Transferer
	stacksDir string // "" when stacks aren't available: no stack folders then
	hub       hubStreams
	log       interface{ Warn(string, ...any) }
}

type hubStreams interface {
	Upload(ctx context.Context, id string, body io.Reader) error
	Download(ctx context.Context, id string) (io.ReadCloser, error)
}

func (t *transferRunner) run(ctx context.Context, c wire.TransferCommand) (wire.TransferResult, error) {
	if err := wire.ValidTransferCommand(c); err != nil {
		return wire.TransferResult{}, err
	}
	if c.Item.Kind == wire.TransferStackDir && t.stacksDir == "" {
		return wire.TransferResult{}, errors.New("stacks aren't set up on this host")
	}
	if _, ok := t.docker.(HostDirs); c.Item.Kind == wire.TransferHostDir && !ok {
		return wire.TransferResult{}, errors.New("this agent can't copy host folders")
	}
	if c.Role == wire.TransferSend {
		return t.send(ctx, c)
	}
	return t.receive(ctx, c)
}

// ---------------- sending ----------------

func (t *transferRunner) send(ctx context.Context, c wire.TransferCommand) (wire.TransferResult, error) {
	var m HelperMount
	switch c.Item.Kind {
	case wire.TransferVolume:
		v, ok, err := t.docker.VolumeInfo(ctx, c.Item.Name)
		if err != nil {
			return wire.TransferResult{}, err
		}
		if !ok {
			return wire.TransferResult{}, fmt.Errorf("volume %s doesn't exist on this host", c.Item.Name)
		}
		if err := copyableVolume(v); err != nil {
			return wire.TransferResult{}, fmt.Errorf("volume %s: %w", c.Item.Name, err)
		}
		m.Volume = c.Item.Name
	case wire.TransferStackDir:
		dir := filepath.Join(t.stacksDir, c.Item.Name)
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			return wire.TransferResult{}, fmt.Errorf("the stack folder %s doesn't exist on this host", dir)
		}
		m.Bind = dir
	}
	var src io.ReadCloser
	if c.Item.Kind == wire.TransferHostDir {
		hd := t.docker.(HostDirs)
		st, err := hd.StatHostDir(ctx, c.Item.Name)
		if err != nil {
			return wire.TransferResult{}, err
		}
		if !st.Exists || !st.Dir {
			return wire.TransferResult{}, fmt.Errorf("the folder %s doesn't exist on this host", c.Item.Name)
		}
		if st.Network != "" {
			return wire.TransferResult{}, fmt.Errorf("%s is on a network share (%s), not this host's disk: it isn't copied", c.Item.Name, st.Network)
		}
		if src, err = hd.ReadHostDir(ctx, c.Item.Name, c.Item.Exclude); err != nil {
			return wire.TransferResult{}, fmt.Errorf("read the data: %w", err)
		}
	} else {
		helper, cleanup, err := t.helper(ctx, m)
		if err != nil {
			return wire.TransferResult{}, err
		}
		defer cleanup()
		if src, err = t.docker.ArchiveGet(ctx, helper, "/"+wire.TransferRoot); err != nil {
			return wire.TransferResult{}, fmt.Errorf("read the data: %w", err)
		}
	}
	defer src.Close()

	// The archive is checked and re-written on its way out: entries are kept
	// under th-data/, and a stack folder's own staging folder is left out.
	pr, pw := io.Pipe()
	files := make(chan int, 1)
	go func() {
		var skip []string
		switch c.Item.Kind {
		case wire.TransferStackDir:
			skip = []string{stagingDir} // the stack folder's own staging folder
		case wire.TransferHostDir:
			skip = c.Item.Exclude
		}
		n, err := filterTar(src, pw, skip)
		files <- n
		_ = pw.CloseWithError(err)
	}()
	out := newMeter(pr, c.MaxBytes)
	err := t.hub.Upload(ctx, c.ID, out)
	_ = pr.CloseWithError(errors.New("upload ended"))
	n := <-files
	if err != nil {
		if out.err != nil {
			err = out.err
		}
		return wire.TransferResult{}, err
	}
	return wire.TransferResult{Bytes: out.n, SHA256: out.sum(), Files: n}, nil
}

// copyableVolume refuses volumes whose data lives elsewhere.
func copyableVolume(v VolumeInfo) error {
	if v.Driver != "" && v.Driver != "local" {
		return fmt.Errorf("it uses the %s driver, which keeps its data elsewhere; it isn't copied", v.Driver)
	}
	if len(v.Options) > 0 {
		return errors.New("it mounts storage from elsewhere (NFS, CIFS or a bind); it isn't copied")
	}
	return nil
}

// ---------------- receiving ----------------

func (t *transferRunner) receive(ctx context.Context, c wire.TransferCommand) (res wire.TransferResult, err error) {
	var m HelperMount
	var undo func()
	var finish func() error
	switch c.Item.Kind {
	case wire.TransferVolume:
		_, exists, err := t.docker.VolumeInfo(ctx, c.Item.Name)
		if err != nil {
			return res, err
		}
		if exists {
			return res, fmt.Errorf("a volume called %s already exists on this host", c.Item.Name)
		}
		if err := t.docker.CreateVolume(ctx, c.Item.Name, c.Item.Labels); err != nil {
			return res, fmt.Errorf("create volume %s: %w", c.Item.Name, err)
		}
		m.Volume = c.Item.Name
		undo = func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := t.docker.RemoveVolume(ctx, c.Item.Name); err != nil {
				t.warn("couldn't remove the partly copied volume", "volume", c.Item.Name, "err", err)
			}
		}
	case wire.TransferStackDir:
		final := filepath.Join(t.stacksDir, c.Item.Name)
		if ents, err := os.ReadDir(final); err == nil && len(ents) > 0 {
			return res, fmt.Errorf("the stack folder %s already exists on this host and isn't empty", final)
		}
		incoming := filepath.Join(t.stacksDir, incomingPrefix+c.ID)
		if err := os.Mkdir(incoming, 0o755); err != nil {
			return res, err
		}
		m.Bind = incoming
		undo = func() {
			if err := os.RemoveAll(incoming); err != nil {
				// Files that belong to other users can't be removed without
				// capabilities the agent doesn't have.
				t.warn("couldn't remove a partly copied stack folder; delete it by hand", "path", incoming, "err", err)
			}
		}
		finish = func() error {
			_ = os.Remove(final) // an empty folder left from before
			return os.Rename(incoming, final)
		}
	case wire.TransferHostDir:
		hd := t.docker.(HostDirs)
		p := c.Item.Name
		st, err := hd.StatHostDir(ctx, p)
		if err != nil {
			return res, err
		}
		switch {
		case st.Network != "":
			return res, fmt.Errorf("%s is a network share (%s) on this host: copying would write into it", p, st.Network)
		case st.Exists && !st.Dir:
			return res, fmt.Errorf("%s already exists on this host and isn't a folder", p)
		case st.Exists && !st.Empty:
			return res, fmt.Errorf("the folder %s already has files on this host", p)
		case !st.Exists:
			if err := hd.MakeHostDir(ctx, p); err != nil {
				return res, fmt.Errorf("create %s: %w", p, err)
			}
		}
		received.add(p) // the hub may ask to clear it if the move fails later
		undo = func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if err := hd.ClearHostDir(ctx, p); err != nil {
				t.warn("couldn't remove a partly copied folder; delete what's in it by hand", "path", p, "err", err)
			}
		}
	}
	defer func() {
		if err != nil {
			undo()
		}
	}()

	var put func(io.Reader) error
	if c.Item.Kind == wire.TransferHostDir {
		put = func(r io.Reader) error { return t.docker.(HostDirs).WriteHostDir(ctx, c.Item.Name, r) }
	} else {
		helper, cleanup, err := t.helper(ctx, m)
		if err != nil {
			return res, err
		}
		defer cleanup()
		put = func(r io.Reader) error { return t.docker.ArchivePut(ctx, helper, "/", r) }
	}

	body, err := t.hub.Download(ctx, c.ID)
	if err != nil {
		return res, err
	}
	defer body.Close()

	in := newMeter(body, c.MaxBytes)
	pr, pw := io.Pipe()
	type checked struct {
		files int
		err   error
	}
	done := make(chan checked, 1)
	go func() {
		n, err := checkTar(in, pw, c.Item.Kind)
		if err == nil {
			// The tar reader stops at the end-of-archive marker; read the
			// padding after it too, so the checksum covers every byte sent.
			_, err = io.Copy(io.Discard, in)
		}
		done <- checked{n, err}
		_ = pw.CloseWithError(err)
	}()
	putErr := put(pr)
	_ = pr.CloseWithError(errUnpackEnded)
	chk := <-done
	switch {
	case in.err != nil:
		return res, in.err
	case chk.err != nil && !errors.Is(chk.err, errUnpackEnded):
		return res, chk.err // a bad or cut-short stream explains Docker's error too
	case putErr != nil:
		return res, fmt.Errorf("unpack the data: %w", putErr)
	case chk.err != nil:
		return res, chk.err
	}
	n := chk.files
	if finish != nil {
		if err := finish(); err != nil {
			return res, err
		}
	}
	return wire.TransferResult{Bytes: in.n, SHA256: in.sum(), Files: n}, nil
}

// ---------------- shared ----------------

// helper creates the helper container and returns a func that removes it.
func (t *transferRunner) helper(ctx context.Context, m HelperMount) (string, func(), error) {
	image, err := t.docker.HelperImage(ctx)
	if err != nil {
		return "", nil, err
	}
	id, err := t.docker.CreateHelper(ctx, image, m)
	if err != nil {
		return "", nil, fmt.Errorf("create helper container: %w", err)
	}
	return id, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := t.docker.RemoveContainer(ctx, id); err != nil {
			t.warn("couldn't remove a transfer helper container", "id", id, "err", err)
		}
	}, nil
}

func (t *transferRunner) warn(msg string, args ...any) {
	if t.log != nil {
		t.log.Warn(msg, args...)
	}
}

// meter counts and hashes what passes through it, failing past max bytes.
type meter struct {
	r   io.Reader
	h   hash.Hash
	n   int64
	max int64
	err error // set when max was passed
}

var (
	errTooBig      = errors.New("the data is larger than the transfer allows")
	errUnpackEnded = errors.New("docker stopped reading the data")
)

func newMeter(r io.Reader, max int64) *meter { return &meter{r: r, h: sha256.New(), max: max} }

func (m *meter) Read(p []byte) (int, error) {
	if m.err != nil {
		return 0, m.err
	}
	n, err := m.r.Read(p)
	if n > 0 {
		m.h.Write(p[:n])
		m.n += int64(n)
		if m.n > m.max {
			m.err = errTooBig
			return n, m.err
		}
	}
	return n, err
}

func (m *meter) sum() string { return hex.EncodeToString(m.h.Sum(nil)) }

// entryName checks a tar entry's name and returns it cleaned. Every entry
// must be th-data itself or inside it.
func entryName(name string) (string, error) {
	clean := path.Clean(strings.TrimPrefix(name, "./"))
	if strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") ||
		(clean != wire.TransferRoot && !strings.HasPrefix(clean, wire.TransferRoot+"/")) {
		return "", fmt.Errorf("unexpected path in archive: %q", name)
	}
	return clean, nil
}

// notSparse refuses sparse entries. The tar reader fills a sparse file's
// holes with zeros, so a few KB on the wire could declare a file of any size
// and fill the receiving host's disk, getting past the byte limit (which
// counts the stream). Neither tarDir nor Docker writes sparse entries.
func notSparse(h *tar.Header) error {
	if h.Typeflag == tar.TypeGNUSparse {
		return fmt.Errorf("sparse file in archive: %q", h.Name)
	}
	for k := range h.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return fmt.Errorf("sparse file in archive: %q", h.Name)
		}
	}
	return nil
}

// checkTar copies a tar stream from r to w, refusing entries outside
// th-data/, hard links that point outside it, and device files. It returns
// the number of entries. Docker unpacks inside the helper container, which
// only has th-data mounted, but a stream from another host is checked anyway.
//
// For a stack folder or host folder (kind), symlinks must also stay inside
// the folder: Docker follows them on the receiving host when a compose file
// binds a path inside the folder, so a link to / from a compromised sender
// would give its containers this host's root. Volumes keep any link, since
// containers resolve those inside their own root.
func checkTar(r io.Reader, w io.Writer, kind string) (int, error) {
	var links *linkCheck
	if kind == wire.TransferStackDir || kind == wire.TransferHostDir {
		links = newLinkCheck()
	}
	keep := func(h *tar.Header) (bool, error) {
		switch h.Typeflag {
		case tar.TypeChar, tar.TypeBlock:
			return false, fmt.Errorf("device file in archive: %q", h.Name)
		case tar.TypeLink:
			if _, err := entryName(h.Linkname); err != nil {
				return false, fmt.Errorf("hard link out of the data: %q", h.Name)
			}
		}
		if links != nil {
			if err := links.add(h); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	var end func() error
	if links != nil {
		end = links.check
	}
	return copyTar(r, w, keep, end)
}

// linkCheck collects a folder's symlinks as the archive goes by and checks,
// before the end of the archive, that none of them leads out of it, alone or
// through other links in the archive.
type linkCheck struct {
	links map[string]string // path inside th-data -> link target
}

func newLinkCheck() *linkCheck { return &linkCheck{links: map[string]string{}} }

// maxLinkHops is how many links one path may go through, as Linux's limit.
const maxLinkHops = 40

func (c *linkCheck) add(h *tar.Header) error {
	rel := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSuffix(h.Name, "/"), wire.TransferRoot), "/")
	// tarDir and Docker never write an entry beneath a symlink; one that
	// did would be written wherever the link leads.
	for p := path.Dir(rel); p != "." && p != ""; p = path.Dir(p) {
		if _, ok := c.links[p]; ok {
			return fmt.Errorf("entry inside a symlink in archive: %q", h.Name)
		}
	}
	if h.Typeflag != tar.TypeSymlink {
		delete(c.links, rel) // a later entry replaces the link
		return nil
	}
	if rel == "" {
		return fmt.Errorf("the folder itself is a symlink in archive")
	}
	if path.IsAbs(h.Linkname) {
		return escapingLink(rel, h.Linkname)
	}
	c.links[rel] = h.Linkname
	_, err := c.resolve(rel) // fail early when the link alone leads out
	return err
}

// check resolves every link with all the others in place.
func (c *linkCheck) check() error {
	for rel := range c.links {
		if _, err := c.resolve(rel); err != nil {
			return err
		}
	}
	return nil
}

// resolve follows the link at rel the way the kernel would, through any
// links in the archive, and fails if that leaves the folder. A part that
// isn't in the archive is taken as a folder, as Docker would create it.
func (c *linkCheck) resolve(rel string) (string, error) {
	cur := strings.Split(path.Dir(rel), "/")
	if cur[0] == "." {
		cur = nil
	}
	todo := strings.Split(c.links[rel], "/")
	hops := 0
	for len(todo) > 0 {
		part := todo[0]
		todo = todo[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(cur) == 0 {
				return "", escapingLink(rel, c.links[rel])
			}
			cur = cur[:len(cur)-1]
			continue
		}
		next := strings.Join(append(cur[:len(cur):len(cur)], part), "/")
		target, ok := c.links[next]
		if !ok {
			cur = append(cur, part)
			continue
		}
		if hops++; hops > maxLinkHops {
			// A loop: the kernel gives up too (ELOOP) and every step so
			// far stayed inside, so it leads nowhere.
			return "", nil
		}
		if path.IsAbs(target) {
			return "", escapingLink(rel, c.links[rel])
		}
		todo = append(strings.Split(target, "/"), todo...)
	}
	return strings.Join(cur, "/"), nil
}

func escapingLink(rel, target string) error {
	return fmt.Errorf("symlink %s -> %s leads out of the folder; only links that stay inside it can be copied", rel, target)
}

// filterTar is checkTar for the sending side. It also leaves out the
// subfolders in skip (relative to the data), with everything in them.
func filterTar(r io.Reader, w io.Writer, skip []string) (int, error) {
	return copyTar(r, w, func(h *tar.Header) (bool, error) {
		name := strings.TrimSuffix(h.Name, "/")
		for _, s := range skip {
			if s = wire.TransferRoot + "/" + s; name == s || strings.HasPrefix(name, s+"/") {
				return false, nil
			}
		}
		if h.Typeflag == tar.TypeLink {
			if _, err := entryName(h.Linkname); err != nil {
				return false, fmt.Errorf("hard link out of the data: %q", h.Name)
			}
		}
		return true, nil
	}, nil)
}

// copyTar re-writes a tar stream entry by entry. keep decides each entry
// (after its name has been checked and cleaned). end, if set, runs after the
// last entry and before the end of the archive is written, so a failing
// check breaks the stream before it is complete.
func copyTar(r io.Reader, w io.Writer, keep func(*tar.Header) (bool, error), end func() error) (int, error) {
	tr := tar.NewReader(r)
	tw := tar.NewWriter(w)
	n := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return n, fmt.Errorf("read archive: %w", err)
		}
		if h.Name, err = entryName(h.Name); err != nil {
			return n, err
		}
		if err := notSparse(h); err != nil {
			return n, err
		}
		if h.Typeflag == tar.TypeDir {
			h.Name += "/"
		}
		ok, err := keep(h)
		if err != nil {
			return n, err
		}
		if !ok {
			continue
		}
		if err := tw.WriteHeader(h); err != nil {
			return n, err
		}
		if _, err := io.Copy(tw, tr); err != nil {
			return n, err
		}
		n++
	}
	if end != nil {
		if err := end(); err != nil {
			return n, err
		}
	}
	return n, tw.Close()
}

// ---------------- the hub side ----------------

// hubClient opens transfer streams on the hub with the agent's certificate.
type hubClient struct{ a *Agent }

func (h hubClient) client() (*http.Client, error) {
	roots, err := h.a.caPool()
	if err != nil {
		return nil, err
	}
	cert := h.a.creds.Load()
	if cert == nil {
		return nil, errors.New("no client certificate")
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: h.a.hubTLS(*cert, roots), ForceAttemptHTTP2: true}}, nil
}

func (h hubClient) url(id string) string {
	return "https://" + h.a.cfg.HubAddr + wire.PathTransfer + id
}

func (h hubClient) Upload(ctx context.Context, id string, body io.Reader) error {
	c, err := h.client()
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url(id), body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("send to the hub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return hubError(resp)
	}
	var out struct{ Bytes int64 }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out)
	return nil
}

func (h hubClient) Download(ctx context.Context, id string) (io.ReadCloser, error) {
	c, err := h.client()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url(id), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("receive from the hub: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, hubError(resp)
	}
	return &closeAll{ReadCloser: resp.Body, c: c}, nil
}

type closeAll struct {
	io.ReadCloser
	c *http.Client
}

func (c *closeAll) Close() error {
	err := c.ReadCloser.Close()
	c.c.CloseIdleConnections()
	return err
}

func hubError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	msg := strings.TrimSpace(string(b))
	if msg == "" {
		msg = resp.Status
	}
	return fmt.Errorf("hub: %s", msg)
}

// received remembers the host folders this agent received in a transfer
// since it started: OpHostDirClear only clears those, so a move that fails
// after the copy can be undone, but no other folder can be emptied that way.
var received = receivedDirs{m: map[string]bool{}}

type receivedDirs struct {
	mu sync.Mutex
	m  map[string]bool
}

func (r *receivedDirs) add(p string) {
	r.mu.Lock()
	r.m[p] = true
	r.mu.Unlock()
}

func (r *receivedDirs) has(p string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[p]
}
