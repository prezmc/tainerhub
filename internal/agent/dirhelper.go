package agent

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Host folders are read and written by `tainerhub-agent dir-helper` running
// inside a helper container that mounts the folder at /th-data without the
// filesystems mounted inside it (a network share, say). Docker's own copy
// API can't be used for them: it reads and writes through the host's path,
// so it would copy a share mounted inside the folder, or write into it.

// DirHelper is `tainerhub-agent dir-helper <stat|tar [exclude...]|untar|du seconds|mounts>`.
func DirHelper(args []string, stdin io.Reader, stdout io.Writer) error {
	return dirHelper("/"+wire.TransferRoot, args, stdin, stdout)
}

func dirHelper(root string, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("dir-helper: stat, tar or untar")
	}
	switch args[0] {
	case "stat":
		dir, empty, err := statDir(root)
		if err != nil {
			return err
		}
		st := wire.HostDirStat{Exists: true, Dir: dir, Empty: empty}
		if t := rootFS(root); wire.NetworkFS(t) {
			st.Network = t
		}
		return json.NewEncoder(stdout).Encode(st)
	case "tar":
		return tarDir(root, args[1:], stdout)
	case "untar":
		return untarDir(root, stdin)
	case "du":
		limit := 2 * time.Minute
		if len(args) > 1 {
			if s, err := strconv.Atoi(args[1]); err == nil && s > 0 {
				limit = time.Duration(s) * time.Second
			}
		}
		if t := rootFS(root); wire.NetworkFS(t) {
			// Its files are on another machine: walking them would be slow
			// and say nothing about this host's disk.
			return json.NewEncoder(stdout).Encode(duResult{Network: t})
		}
		return json.NewEncoder(stdout).Encode(duDir(root, limit))
	case "mounts":
		// Run with the folder bind-mounted recursively, so the filesystems
		// mounted inside it show up in this container's mount table.
		return json.NewEncoder(stdout).Encode(innerMounts(root))
	}
	return fmt.Errorf("dir-helper: unknown command %q", args[0])
}

// statDir says whether root is a folder, and whether it holds no files
// (only folders, if anything).
func statDir(root string) (dir, empty bool, err error) {
	fi, err := os.Stat(root)
	if err != nil {
		return false, false, err
	}
	if !fi.IsDir() {
		return false, false, nil
	}
	errFound := errors.New("found a file")
	err = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return errFound
		}
		return nil
	})
	if errors.Is(err, errFound) {
		return true, false, nil
	}
	return true, err == nil, err
}

// excluded says whether rel (slash-separated, relative to the folder) is
// one of the subfolders left out, or inside one.
func excluded(rel string, exclude []string) bool {
	for _, e := range exclude {
		if rel == e || strings.HasPrefix(rel, e+"/") {
			return true
		}
	}
	return false
}

// tarDir writes root as a tar stream with every entry under th-data/,
// keeping owners, modes and times. Sockets, devices and pipes are skipped.
func tarDir(root string, exclude []string, w io.Writer) error {
	if err := wire.ValidExcludes(exclude); err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel != "." && excluded(rel, exclude) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		link := ""
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			if link, err = os.Readlink(p); err != nil {
				return err
			}
		case fi.IsDir(), fi.Mode().IsRegular():
		default:
			return nil // socket, device or pipe
		}
		h, err := tar.FileInfoHeader(fi, link)
		if err != nil {
			return err
		}
		h.Uname, h.Gname = "", ""
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			h.Uid, h.Gid = int(st.Uid), int(st.Gid)
		}
		h.Name = wire.TransferRoot
		if rel != "." {
			h.Name += "/" + rel
		}
		if fi.IsDir() {
			h.Name += "/"
		}
		h.Format = tar.FormatPAX // long names, big files, exact times
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := io.CopyN(tw, f, h.Size); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

// untarDir unpacks a stream from tarDir into root, keeping owners, modes
// and times. Everything is written through an os.Root, so no entry (or
// symlink in the archive) can reach outside the folder.
func untarDir(root string, r io.Reader) error {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer rt.Close()
	type dirMeta struct {
		rel  string
		h    *tar.Header
		mode fs.FileMode
	}
	var dirs []dirMeta // set last: writing inside a folder changes its time
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		name, err := entryName(h.Name)
		if err != nil {
			return err
		}
		if err := notSparse(h); err != nil {
			return err
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(name, wire.TransferRoot), "/")
		if rel == "" {
			rel = "."
		}
		mode := h.FileInfo().Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
		if parent := path.Dir(rel); parent != "." {
			if err := rt.MkdirAll(parent, 0o755); err != nil {
				return err
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if rel != "." {
				if err := rt.Mkdir(rel, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
					return err
				}
			}
			dirs = append(dirs, dirMeta{rel, h, mode})
			continue
		case tar.TypeReg:
			f, err := rt.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			if err := rt.Chmod(rel, mode); err != nil {
				return err
			}
		case tar.TypeSymlink:
			_ = rt.Remove(rel)
			if err := rt.Symlink(h.Linkname, rel); err != nil {
				return err
			}
		case tar.TypeLink:
			target, err := entryName(h.Linkname)
			if err != nil {
				return fmt.Errorf("hard link out of the data: %q", h.Name)
			}
			_ = rt.Remove(rel)
			if err := rt.Link(strings.TrimPrefix(target, wire.TransferRoot+"/"), rel); err != nil {
				return err
			}
			continue
		default:
			continue // devices and the like never come from tarDir
		}
		if err := ownAndTime(rt, rel, h); err != nil {
			return err
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- { // deepest first
		d := dirs[i]
		if err := rt.Chmod(d.rel, d.mode); err != nil {
			return err
		}
		if err := ownAndTime(rt, d.rel, d.h); err != nil {
			return err
		}
	}
	return nil
}

// ownAndTime gives an unpacked entry its owner and modification time. Not
// being allowed to change the owner (when not run as root, as in tests) is
// not an error.
func ownAndTime(rt *os.Root, rel string, h *tar.Header) error {
	if err := rt.Lchown(rel, h.Uid, h.Gid); err != nil && !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if h.Typeflag == tar.TypeSymlink {
		return nil // os.Root has no Lchtimes; a link's own time doesn't matter
	}
	return rt.Chtimes(rel, time.Time{}, h.ModTime)
}

// duResult is what `dir-helper du` reports.
type duResult struct {
	Bytes   int64  `json:"bytes"`
	Partial bool   `json:"partial,omitempty"`
	Network string `json:"network,omitempty"` // not measured: on a network share of this type
}

// duDir adds up the disk space used under root, like du: allocated blocks,
// each hard-linked file once. It reads only file metadata, never contents.
// Past limit it stops and reports what it has as partial; so do unreadable
// parts.
func duDir(root string, limit time.Duration) duResult {
	var res duResult
	deadline := time.Now().Add(limit)
	type inode struct{ dev, ino uint64 }
	seen := map[inode]bool{}
	errStop := errors.New("time is up")
	n := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			res.Partial = true
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if n++; n%1024 == 0 && time.Now().After(deadline) {
			return errStop
		}
		fi, err := d.Info()
		if err != nil {
			res.Partial = true
			return nil
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			res.Bytes += fi.Size()
			return nil
		}
		if st.Nlink > 1 && !fi.IsDir() {
			k := inode{uint64(st.Dev), uint64(st.Ino)}
			if seen[k] {
				return nil
			}
			seen[k] = true
		}
		res.Bytes += int64(st.Blocks) * 512
		return nil
	})
	if err != nil {
		res.Partial = true
	}
	return res
}

// mountEntry is one line of /proc/self/mountinfo.
type mountEntry struct{ point, fstype string }

// mountInfoPath is read for the mount table (a variable for tests).
var mountInfoPath = "/proc/self/mountinfo"

// readMounts parses the mount table, or returns nil where there's none.
func readMounts() []mountEntry {
	b, err := os.ReadFile(mountInfoPath)
	if err != nil {
		return nil
	}
	return parseMountInfo(string(b))
}

// parseMountInfo reads mountinfo lines: "id parent maj:min root point opts
// [optional fields] - fstype source superopts". Spaces and other bytes in
// paths are written as octal escapes (\040).
func parseMountInfo(s string) []mountEntry {
	var out []mountEntry
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		sep := slices.Index(f, "-")
		if len(f) < 5 || sep < 0 || sep+1 >= len(f) {
			continue
		}
		out = append(out, mountEntry{point: unescapeMount(f[4]), fstype: f[sep+1]})
	}
	return out
}

func unescapeMount(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// rootFS is the filesystem type of root's own mount (the last one mounted
// there wins), or "" if unknown.
func rootFS(root string) string {
	t := ""
	for _, m := range readMounts() {
		if m.point == root {
			t = m.fstype
		}
	}
	return t
}

// innerMounts lists the filesystems mounted below root, relative to it.
func innerMounts(root string) []wire.InnerMount {
	out := []wire.InnerMount{}
	seen := map[string]int{}
	for _, m := range readMounts() {
		rel, ok := strings.CutPrefix(m.point, root+"/")
		if !ok || rel == "" {
			continue
		}
		im := wire.InnerMount{Path: rel, Type: m.fstype, Network: wire.NetworkFS(m.fstype)}
		if i, dup := seen[rel]; dup {
			out[i] = im // mounted over: the last one is what's seen
			continue
		}
		seen[rel] = len(out)
		out = append(out, im)
	}
	return out
}
