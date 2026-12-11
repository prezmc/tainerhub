package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/prezmc/tainerhub/internal/wire"
)

// ownersDir, in the stacks folder, holds one file per stack name with the
// hub's ID of the stack that last deployed under that name. Removing a
// stack keeps its folder when it still holds data, and its named volumes
// unless asked to delete them; the record keeps those leftovers tied to the
// removed stack, so a power user who creates a new stack with the same name
// can't mount them (security review 2026-12-10, H2). Stack names can't
// start with '.', so no stack folder is called this.
const ownersDir = ".tainerhub-owners"

func (r *StackRunner) ownerPath(name string) string {
	return filepath.Join(r.Dir, ownersDir, name)
}

// stackOwner is the ID recorded for name ("" if none).
func (r *StackRunner) stackOwner(name string) (string, error) {
	p := r.ownerPath(name)
	st, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		return "", err
	case !st.Mode().IsRegular():
		return "", fmt.Errorf("%s isn't a regular file", p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (r *StackRunner) setStackOwner(name, id string) error {
	d := filepath.Join(r.Dir, ownersDir)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	if st, err := os.Lstat(d); err != nil || !st.IsDir() {
		return errSymlink{ownersDir}
	}
	tmp := r.ownerPath(name) + ".tmp"
	_ = os.Remove(tmp)
	if err := writeNoFollow(tmp, []byte(id+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.ownerPath(name))
}

// checkOwner refuses a power user's deploy of stack c.StackID under a name
// whose leftovers (folder contents, named volumes) belong to another stack:
// one recorded under the name, or, without a record, any the name holds
// while no stack is deployed there. An admin's deploy is never refused (it
// takes the name over), and neither is a move's (the hub copied this
// stack's own folder and volumes there).
func (r *StackRunner) checkOwner(ctx context.Context, c wire.StackCommand, dir string) error {
	if !c.Restricted {
		return nil
	}
	const ask = "It was removed without deleting them; an admin can delete them (Remove with volumes, and the folder on the host), or save this stack to take them over."
	owner, err := r.stackOwner(c.Name)
	if err != nil {
		return fmt.Errorf("couldn't read who owns the stack name %s: %w", c.Name, err)
	}
	if owner != "" {
		if owner == c.StackID {
			return nil
		}
		return fmt.Errorf("this stack can't deploy: it was saved by a power user, and the name %s still has the folder or volumes of another stack that was called %s on this host. %s", c.Name, c.Name, ask)
	}
	if c.Moved || fileExists(filepath.Join(dir, composeFile)) {
		return nil // a move, or deployed before owners were recorded: its own
	}
	if leftover, err := folderHasData(dir); err != nil {
		return fmt.Errorf("couldn't check the stack's folder: %w", err)
	} else if leftover != "" {
		return fmt.Errorf("this stack can't deploy: it was saved by a power user, and its folder on this host already holds %s, left by another stack that was called %s. %s", leftover, c.Name, ask)
	}
	if r.ProjectVolumes == nil {
		return errors.New("this agent can't check a power user's stack")
	}
	vols, err := r.ProjectVolumes(ctx, c.Name)
	if err != nil {
		return fmt.Errorf("couldn't list the volumes of %s: %w", c.Name, err)
	}
	if len(vols) > 0 {
		return fmt.Errorf("this stack can't deploy: it was saved by a power user, and volume %s on this host belongs to another stack that was called %s. %s", vols[0], c.Name, ask)
	}
	return nil
}

// folderHasData names something in dir that isn't TainerHub's own file
// ("" if none, or no folder).
func folderHasData(dir string) (string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, e := range ents {
		n := e.Name()
		if n == composeFile || n == envFile || strings.HasPrefix(n, wire.StackManifestPrefix) {
			continue
		}
		return "./" + n, nil
	}
	return "", nil
}

// forgetOwner drops name's record once a removed stack left nothing: no
// folder and no named volumes.
func (r *StackRunner) forgetOwner(ctx context.Context, name, dir string, out io.Writer) {
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	if r.ProjectVolumes == nil {
		return
	}
	if vols, err := r.ProjectVolumes(ctx, name); err != nil || len(vols) > 0 {
		return
	}
	if err := os.Remove(r.ownerPath(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(out, "Couldn't drop the record of who owned %s: %v\n", name, err)
	}
}
