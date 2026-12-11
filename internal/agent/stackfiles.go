package agent

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/prezmc/tainerhub/internal/wire"
)

// manifestFile lists the extra files (Dockerfile, scripts, config) the last
// deploy wrote into the stack folder, one path per line. Only files listed
// there are ever removed, so data and files someone put in the folder by
// hand are left alone.
const manifestFile = ".tainerhub-files"

// Stack files are written readable: a build copies them into an image
// (keeping their mode), and a container may read a mounted config file as
// its own user. The agent creates stack folders 0700, which keeps other
// users on the host out.
const (
	stackFileMode = 0o644
	stackExecMode = 0o755
)

// readManifest returns the paths the last deploy wrote. Anything in it that
// isn't a valid stack file path is ignored, so an edited manifest can't
// point the agent outside the stack folder.
func readManifest(dir string) []string {
	p := filepath.Join(dir, manifestFile)
	if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if line = strings.TrimSpace(line); line != "" && wire.ValidStackFilePath(line) == nil {
			out = append(out, line)
		}
	}
	return out
}

func manifestContent(files []wire.StackFile) []byte {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	sort.Strings(paths)
	var b strings.Builder
	b.WriteString("# Files TainerHub wrote for this stack. It removes them when they leave the stack; other files here are left alone.\n")
	for _, p := range paths {
		b.WriteString(p + "\n")
	}
	return []byte(b.String())
}

// writeNoFollow creates a new file without following a symlink at path.
func writeNoFollow(path string, content []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil { // the umask may have taken bits off
		f.Close()
		return err
	}
	return f.Close()
}

// stageFiles writes the stack's extra files into the (fresh) staging folder.
func stageFiles(staging string, files []wire.StackFile) error {
	for _, f := range files {
		p := filepath.Join(staging, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(stackFileMode)
		if f.Executable {
			mode = stackExecMode
		}
		if err := writeNoFollow(p, f.Content, mode); err != nil {
			return fmt.Errorf("write %s: %w", f.Path, err)
		}
	}
	return nil
}

// errSymlink is returned for a path that goes through a symbolic link: the
// agent never writes or deletes through one, since it could point anywhere
// on the host.
type errSymlink struct{ path string }

func (e errSymlink) Error() string {
	return e.path + " is a symbolic link on the host; TainerHub won't write or delete through it. Remove the link, then deploy again."
}

// walkParents checks each folder above rel inside dir: none may be a
// symlink or a file. With create, missing folders are made; without, the
// first missing one ends the walk (returns missing=true).
func walkParents(dir, rel string, create bool) (missing bool, err error) {
	parts := strings.Split(rel, "/")
	cur := dir
	for i, part := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, part)
		shown := strings.Join(parts[:i+1], "/")
		st, err := os.Lstat(cur)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if !create {
				return true, nil
			}
			if err := os.Mkdir(cur, 0o755); err != nil {
				return false, err
			}
		case err != nil:
			return false, err
		case st.Mode()&fs.ModeSymlink != 0:
			return false, errSymlink{shown}
		case !st.IsDir():
			return false, fmt.Errorf("%s is a file on the host, but %s needs it to be a folder", shown, rel)
		}
	}
	return false, nil
}

// checkTarget refuses to replace a symlink or a folder with a stack file.
func checkTarget(dir, rel string) error {
	st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case st.Mode()&fs.ModeSymlink != 0:
		return errSymlink{rel}
	case st.IsDir():
		return fmt.Errorf("%s is a folder on the host; remove or rename it to add a file by that name", rel)
	}
	return nil
}

// placeFiles moves the staged extra files into the stack folder, then
// writes the new manifest. Every path is checked before anything moves, so
// a refused path leaves the folder as it was.
func placeFiles(staging, dir string, files []wire.StackFile) error {
	if err := checkPlacement(dir, files); err != nil {
		return err
	}
	for _, f := range files {
		if _, err := walkParents(dir, f.Path, true); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(staging, filepath.FromSlash(f.Path)), filepath.Join(dir, filepath.FromSlash(f.Path))); err != nil {
			return err
		}
	}
	tmp := filepath.Join(staging, manifestFile)
	if err := writeNoFollow(tmp, manifestContent(files), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, manifestFile))
}

// removeStale deletes files an earlier deploy wrote that are no longer part
// of the stack (old lists the manifest's paths), and then folders that only
// held them. Symlinks are never followed or removed; a file that can't be
// removed is reported, not fatal: the stack itself is deployed.
func removeStale(dir string, old []string, keep []wire.StackFile, out io.Writer) {
	kept := map[string]bool{}
	for _, f := range keep {
		kept[f.Path] = true
	}
	for _, rel := range old {
		if kept[rel] {
			continue
		}
		if err := removeManaged(dir, rel); err != nil {
			fmt.Fprintf(out, "Couldn't remove %s, which is no longer part of the stack: %v\n", rel, err)
		}
	}
}

// removeManaged removes one file TainerHub wrote, then its folders while
// they are empty.
func removeManaged(dir, rel string) error {
	missing, err := walkParents(dir, rel, false)
	if err != nil || missing {
		return err
	}
	p := filepath.Join(dir, filepath.FromSlash(rel))
	st, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case st.Mode()&fs.ModeSymlink != 0:
		return errSymlink{rel}
	case !st.Mode().IsRegular():
		return errors.New("it isn't a regular file any more; left as it is")
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	for d := filepath.Dir(rel); d != "." && d != "/"; d = filepath.Dir(d) {
		// Only succeeds while empty: a folder that also holds other files stays.
		if os.Remove(filepath.Join(dir, filepath.FromSlash(d))) != nil {
			break
		}
	}
	return nil
}

// removeAllManaged removes every file the manifest lists, and the manifest.
func removeAllManaged(dir string, out io.Writer) {
	removeStale(dir, readManifest(dir), nil, out)
	if st, err := os.Lstat(filepath.Join(dir, manifestFile)); err == nil && st.Mode().IsRegular() {
		_ = os.Remove(filepath.Join(dir, manifestFile))
	}
}

// previousDir holds, while a deploy is being checked, the files it
// replaced or took out (hard links, so nothing is copied), and placedList
// there lists what the deploy put in place. The checks then read the stack
// folder exactly as `up` will, and a refused deploy (or one the agent
// didn't finish) puts the folder back as it was.
const (
	previousDir = ".tainerhub-previous"
	placedList  = ".placed"
)

// checkPlacement checks every path placeFiles would write before anything
// moves, so a refused path leaves the folder as it was.
func checkPlacement(dir string, files []wire.StackFile) error {
	for _, f := range files {
		missing, err := walkParents(dir, f.Path, false)
		if err != nil {
			return err
		}
		if !missing {
			if err := checkTarget(dir, f.Path); err != nil {
				return err
			}
		}
	}
	for _, f := range []string{composeFile, envFile, manifestFile, builtFile} {
		if err := checkTarget(dir, f); err != nil {
			return err
		}
	}
	return nil
}

// swapFiles puts the staged compose file, .env and extra files in place,
// and takes out the extra files the last deploy wrote (old) that are no
// longer part of the stack. What it replaces or takes out is kept in
// previousDir: call keepSwap once the new files are accepted, or
// restorePrevious to put the old ones back.
func swapFiles(staging, dir string, files []wire.StackFile, old []string) error {
	if err := checkPlacement(dir, files); err != nil {
		return err
	}
	keep := filepath.Join(dir, previousDir)
	if err := os.Mkdir(keep, 0o700); err != nil {
		return err
	}
	// builtFile is placed by the deploy if it needs one (writeBuiltNames):
	// the last deploy's goes, like an extra file the stack no longer has.
	placed := []string{composeFile, envFile, manifestFile, builtFile}
	isNew := map[string]bool{}
	for _, f := range files {
		placed = append(placed, f.Path)
		isNew[f.Path] = true
	}
	if err := writeNoFollow(filepath.Join(keep, placedList), []byte(strings.Join(placed, "\n")+"\n"), 0o600); err != nil {
		_ = os.RemoveAll(keep)
		return err
	}
	fail := func(err error) error {
		if rerr := restorePrevious(dir); rerr != nil {
			return fmt.Errorf("%w (and putting the previous files back failed: %v)", err, rerr)
		}
		return err
	}
	for _, rel := range append(placed, old...) {
		kept, err := keepFile(dir, keep, rel)
		if err != nil {
			return fail(err)
		}
		if kept && !isNew[rel] && rel != composeFile && rel != envFile && rel != manifestFile {
			// No longer part of the stack: out before the checks, so
			// they don't read it.
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
				return fail(err)
			}
		}
	}
	if err := placeFiles(staging, dir, files); err != nil {
		return fail(err)
	}
	for _, f := range []string{composeFile, envFile} {
		if err := os.Rename(filepath.Join(staging, f), filepath.Join(dir, f)); err != nil {
			return fail(err)
		}
	}
	return nil
}

// keepFile hard-links dir/rel into keep, if it is a regular file reached
// without symlinks. Anything else is left to placeFiles (which refuses it)
// and removeStale (which reports it).
func keepFile(dir, keep, rel string) (bool, error) {
	if missing, err := walkParents(dir, rel, false); err != nil || missing {
		return false, nil
	}
	src := filepath.Join(dir, filepath.FromSlash(rel))
	if st, err := os.Lstat(src); err != nil || !st.Mode().IsRegular() {
		return false, nil
	}
	dst := filepath.Join(keep, filepath.FromSlash(rel))
	if _, err := os.Lstat(dst); err == nil {
		return true, nil // listed twice
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false, err
	}
	return true, os.Link(src, dst)
}

// keepSwap accepts the files swapFiles put in place: it drops what it kept
// and the folders the stack's old files leave empty.
func keepSwap(dir string, old []string) {
	_ = os.RemoveAll(filepath.Join(dir, previousDir))
	for _, rel := range old {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
			continue
		}
		for d := filepath.Dir(rel); d != "." && d != "/"; d = filepath.Dir(d) {
			if os.Remove(filepath.Join(dir, filepath.FromSlash(d))) != nil {
				break
			}
		}
	}
}

// restorePrevious puts back the files a refused or interrupted deploy
// replaced, and takes out the ones it added. Without previousDir it does
// nothing.
func restorePrevious(dir string) error {
	if st, err := os.Lstat(dir); err == nil && st.Mode()&fs.ModeSymlink != 0 {
		return errSymlink{dir}
	}
	keep := filepath.Join(dir, previousDir)
	st, err := os.Lstat(keep)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !st.IsDir():
		return errSymlink{previousDir} // never made by the agent
	}
	ours := func(rel string) bool {
		return rel == composeFile || rel == envFile || rel == manifestFile || rel == builtFile || wire.ValidStackFilePath(rel) == nil
	}
	var errs []error
	b, _ := os.ReadFile(filepath.Join(keep, placedList))
	for _, rel := range strings.Split(string(b), "\n") {
		if rel = strings.TrimSpace(rel); rel == "" || !ours(rel) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(keep, filepath.FromSlash(rel))); err == nil {
			continue // put back below
		}
		if err := removeManaged(dir, rel); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
		}
	}
	err = filepath.WalkDir(keep, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(keep, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == placedList || !ours(rel) {
			return nil
		}
		if _, err := walkParents(dir, rel, true); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
			return nil
		}
		if err := checkTarget(dir, rel); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
			return nil
		}
		if err := os.Rename(p, filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
		}
		return nil
	})
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return os.RemoveAll(keep)
}
