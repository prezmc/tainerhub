package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Measuring disk use makes Docker walk each container's writable layer and
// each volume, which can take a while on a busy host. So the agent measures
// on its own slow timer (see sizesLoop) and List only reads the cache.

// sizeCache holds the last measured disk use per container ID.
type sizeCache struct {
	mu    sync.Mutex
	at    time.Time
	sizes map[string]wire.ContainerSize
}

func (c *sizeCache) get(id string) *wire.ContainerSize {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sizes[id]
	if !ok {
		return nil
	}
	return &s
}

func (c *sizeCache) set(sizes map[string]wire.ContainerSize, at time.Time) {
	c.mu.Lock()
	c.sizes, c.at = sizes, at
	c.mu.Unlock()
}

// fresh: measured less than maxAge ago.
func (c *sizeCache) fresh(maxAge time.Duration, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.at.IsZero() && now.Sub(c.at) < maxAge
}

// dfReport is the part of Docker's /system/df answer used for sizes.
type dfReport struct {
	Containers []struct {
		ID     string `json:"Id"`
		SizeRw int64
		Mounts []struct {
			Type string
			Name string
		}
	}
	Volumes []struct {
		Name       string
		Driver     string
		Mountpoint string
		Options    map[string]string
		UsageData  *struct {
			Size int64 // -1 when Docker didn't measure it
		}
	}
}

// dfSizes works out each container's sizes from a /system/df report.
func dfSizes(r dfReport, at time.Time) map[string]wire.ContainerSize {
	vols := map[string]wire.VolumeSize{}
	for _, v := range r.Volumes {
		vs := wire.VolumeSize{Name: v.Name}
		switch {
		case v.Driver != "local" || wire.ShareFromOptions(v.Driver, v.Options) != nil:
			// A network share's size is the remote server's business, and
			// walking it would be slow: leave it out.
			vs.Network = true
		case v.UsageData != nil && v.UsageData.Size >= 0:
			n := v.UsageData.Size
			vs.Bytes = &n
		}
		if !vs.Network {
			vs.Path = v.Mountpoint // a share's mount point says nothing useful
		}
		vols[v.Name] = vs
	}
	out := make(map[string]wire.ContainerSize, len(r.Containers))
	for _, c := range r.Containers {
		s := wire.ContainerSize{RW: max(c.SizeRw, 0), At: at.Unix()}
		seen := map[string]bool{}
		for _, m := range c.Mounts {
			if m.Type != "volume" || seen[m.Name] {
				continue
			}
			seen[m.Name] = true
			vs, ok := vols[m.Name]
			if !ok {
				vs = wire.VolumeSize{Name: m.Name}
			}
			if vs.Bytes != nil {
				s.Volumes += *vs.Bytes
			}
			s.VolumeList = append(s.VolumeList, vs)
		}
		out[c.ID] = s
	}
	return out
}

// RefreshSizes measures every container's disk use, unless the last
// measurement is younger than maxAge, and reports whether it measured.
func (d *SocketDocker) RefreshSizes(ctx context.Context, maxAge time.Duration) (bool, error) {
	if d.sizes.fresh(maxAge, time.Now()) {
		return false, nil
	}
	var r dfReport
	// type= limits the work to containers and volumes (Docker 23+; older
	// Engines ignore it and measure images too).
	if err := d.getJSON(ctx, "/system/df", url.Values{"type": {"container", "volume"}}, &r); err != nil {
		return false, err
	}
	now := time.Now()
	d.sizes.set(dfSizes(r, now), now)
	return true, nil
}

// ---------------- host folders ----------------

// folderLimit is how long measuring one folder may take before it stops and
// reports what it has.
const folderLimit = 2 * time.Minute

// folderCache holds the last measurement of each host folder containers
// bind-mount, by path.
type folderCache struct {
	mu    sync.Mutex
	at    time.Time // last scheduled round
	sizes map[string]wire.FolderSize
}

func (c *folderCache) get(p string) (wire.FolderSize, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sizes[p]
	return s, ok
}

func (c *folderCache) put(s wire.FolderSize) {
	c.mu.Lock()
	if c.sizes == nil {
		c.sizes = map[string]wire.FolderSize{}
	}
	c.sizes[s.Path] = s
	c.mu.Unlock()
}

// keep drops folders no container mounts any more.
func (c *folderCache) keep(paths map[string]bool) {
	c.mu.Lock()
	for p := range c.sizes {
		if !paths[p] {
			delete(c.sizes, p)
		}
	}
	c.mu.Unlock()
}

// measurableFolder: a bind source worth measuring (not the host's own
// plumbing such as the Docker socket or /etc/localtime, nor TainerHub's
// stacks folder).
//
// The agent mounts the whole stacks folder to run compose, so counting it
// gave the agent's own container the size of every stack's files (each
// stack's containers already count their own folders): on a host with one
// 4 GB stack, both that stack and the agent showed 4 GB. The folder holds
// the stacks' files, not the agent's, so it's left out for any container.
//
// It's found by where it's mounted: the bind whose destination is the
// stacks folder (the agent's). Its source is usually the same path, but
// Docker Desktop, for one, names it /host_mnt/<path>.
func (d *SocketDocker) measurableFolder(src string) bool {
	if wire.ValidHostDir(src) != nil {
		return false
	}
	if d.stacksDir == "" {
		return true
	}
	src = filepath.Clean(src)
	if src == d.stacksDir {
		return false
	}
	d.stacksMu.Lock()
	defer d.stacksMu.Unlock()
	return !d.stacksSrc[src]
}

// noteStacksMount records a container's bind mount if it's the stacks
// folder mounted at its own path (the agent's), under whatever name Docker
// gives its source. Mounts seen in one listing replace the last listing's.
func (d *SocketDocker) noteStacksMounts(binds [][2]string) { // {source, destination}
	if d.stacksDir == "" {
		return
	}
	srcs := map[string]bool{}
	for _, b := range binds {
		if filepath.Clean(b[1]) == d.stacksDir {
			srcs[filepath.Clean(b[0])] = true
		}
	}
	d.stacksMu.Lock()
	d.stacksSrc = srcs
	d.stacksMu.Unlock()
}

// SetStacksDir tells the agent where TainerHub's stacks folder is, so its
// size isn't counted for containers that mount it (see measurableFolder).
func (d *SocketDocker) SetStacksDir(dir string) {
	if dir != "" {
		d.stacksDir = filepath.Clean(dir)
	}
}

// folderSizes lists the host folders a container's mounts bind, with what
// is known of their sizes.
func (d *SocketDocker) folderSizes(binds []string) []wire.FolderSize {
	var out []wire.FolderSize
	seen := map[string]bool{}
	for _, b := range binds {
		if !d.measurableFolder(b) || seen[b] {
			continue
		}
		seen[b] = true
		if s, ok := d.folders.get(b); ok {
			out = append(out, s)
		} else {
			out = append(out, wire.FolderSize{Path: b})
		}
	}
	return out
}

// measureFolder measures one host folder with a helper (see duDir) and
// caches the result. A file rather than a folder is measured too.
func (d *SocketDocker) measureFolder(ctx context.Context, p string) error {
	var out strings.Builder
	err := d.runDirHelper(ctx, p, nil, &out, "du", strconv.Itoa(int(folderLimit/time.Second)))
	if errors.Is(err, errNoFolder) {
		return nil // gone since the list was taken
	}
	if err != nil {
		return fmt.Errorf("measure %s: %w", p, err)
	}
	var r duResult
	if err := json.Unmarshal([]byte(out.String()), &r); err != nil {
		return fmt.Errorf("measure %s: %w", p, err)
	}
	fs := wire.FolderSize{Path: p, At: time.Now().Unix(), Network: r.Network}
	if r.Network == "" {
		fs.Bytes, fs.Partial = &r.Bytes, r.Partial
		// What's mounted inside isn't counted: say so. Not knowing is no
		// reason to drop the size.
		if ms, err := d.InnerMounts(ctx, p); err == nil {
			fs.Mounts = ms
		}
	}
	d.folders.put(fs)
	return nil
}

// boundFolders lists the measurable host folders each container binds.
func (d *SocketDocker) boundFolders(ctx context.Context) (map[string][]string, error) {
	var raw []struct {
		ID     string `json:"Id"`
		Mounts []struct{ Type, Source, Destination string }
	}
	if err := d.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}}, &raw); err != nil {
		return nil, err
	}
	var all [][2]string
	for _, c := range raw {
		for _, m := range c.Mounts {
			if m.Type == "bind" {
				all = append(all, [2]string{m.Source, m.Destination})
			}
		}
	}
	d.noteStacksMounts(all)
	out := map[string][]string{}
	for _, c := range raw {
		for _, m := range c.Mounts {
			if m.Type == "bind" && d.measurableFolder(m.Source) {
				out[c.ID] = append(out[c.ID], m.Source)
			}
		}
	}
	return out, nil
}

// RefreshFolders measures every host folder containers bind, one at a
// time, unless the last round is younger than maxAge, and reports whether
// it measured.
func (d *SocketDocker) RefreshFolders(ctx context.Context, maxAge time.Duration) (bool, error) {
	d.folders.mu.Lock()
	fresh := !d.folders.at.IsZero() && time.Since(d.folders.at) < maxAge
	d.folders.mu.Unlock()
	if fresh {
		return false, nil
	}
	byCtr, err := d.boundFolders(ctx)
	if err != nil {
		return false, err
	}
	all := map[string]bool{}
	for _, fs := range byCtr {
		for _, f := range fs {
			all[f] = true
		}
	}
	paths := slices.Sorted(maps.Keys(all))
	var errs []error
	for _, p := range paths {
		if err := d.measureFolder(ctx, p); err != nil {
			errs = append(errs, err)
		}
	}
	d.folders.keep(all)
	d.folders.mu.Lock()
	d.folders.at = time.Now()
	d.folders.mu.Unlock()
	return true, errors.Join(errs...)
}

// measureContainerFolders answers OpFoldersMeasure.
func (d *SocketDocker) measureContainerFolders(ctx context.Context, ref string) error {
	var insp struct {
		ID     string `json:"Id"`
		Mounts []struct{ Type, Source string }
	}
	if err := d.getJSON(ctx, "/containers/"+url.PathEscape(ref)+"/json", nil, &insp); err != nil {
		return err
	}
	var errs []error
	seen := map[string]bool{}
	for _, m := range insp.Mounts {
		if m.Type == "bind" && d.measurableFolder(m.Source) && !seen[m.Source] {
			seen[m.Source] = true
			errs = append(errs, d.measureFolder(ctx, m.Source))
		}
	}
	return errors.Join(errs...)
}
