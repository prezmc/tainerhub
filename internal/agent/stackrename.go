package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Renaming a stack (wire.StackRename). A stack's name is its compose project
// name, and Docker names what compose creates after it: containers
// (<name>-web-1), the default network (<name>_default) and named volumes
// (<name>_data). Starting the same files under a new name would give the
// stack fresh, empty volumes. So a rename:
//
//  1. checks the new name is free on this host: no folder with files, no
//     containers, no volumes of that project, no record that the name's
//     leftovers belong to another stack;
//  2. stops the stack (its containers stay, for a quick undo);
//  3. copies each volume compose names after the project to the name it
//     gets under the new one (<old>_data to <new>_data), through helper
//     containers, keeping owners and permissions;
//  4. takes the old project down (containers and networks; its volumes
//     stay as a backup until someone deletes them);
//  5. renames the stack's folder, which carries its files and any data
//     bind-mounted from it (./data), and records the stack as the new
//     name's owner;
//  6. starts it under the new name.
//
// A failure at any step undoes the steps before it in reverse and starts
// the stack under its old name again. Volumes that compose doesn't name
// after the project (external ones, or ones with a fixed name:) are used
// as they are; volumes that mount storage from elsewhere (NFS, CIFS) are
// created again under the new name with the same options, so their data
// stays where it is. A stack that's rolled back (pinned) must return to
// its newest images first: its rollback override names images by the old
// name.

// renameVolume is one of the stack's volumes and what a rename does with it.
type renameVolume struct {
	Key, From, To string
	Copy          bool // From has data to copy to To
	labels        map[string]string
}

// renamePlan is what a rename will do, worked out before anything changes.
type renamePlan struct {
	newDir  string
	volumes []renameVolume
	kept    []string // volumes used as they are under the new name
	remade  []string // volumes compose creates again (storage elsewhere)
	owner   string   // the new name's owner record before the rename
}

// rename answers StackRename for the stack in dir.
func (cr composeRunner) rename(ctx context.Context, c wire.StackCommand, dir string, out io.Writer) (err error) {
	plan, err := cr.planRename(ctx, c, dir, out)
	if err != nil {
		return fmt.Errorf("%w (nothing was changed)", err)
	}
	r := cr.r
	say := func(f string, a ...any) { fmt.Fprintf(out, f+"\n", a...) }

	// undo holds the steps that put things back, run newest first.
	var undo []func(ctx context.Context) error
	var undoNames []string
	done := func(name string, f func(ctx context.Context) error) {
		undo = append(undo, f)
		undoNames = append(undoNames, name)
	}
	defer func() {
		if err == nil {
			return
		}
		// Undo even if the command's context ended: a stack left down
		// is worse.
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Minute)
		defer cancel()
		say("")
		say("The rename failed: %v", err)
		say("Undoing it…")
		var failed []string
		for i := len(undo) - 1; i >= 0; i-- {
			if uerr := undo[i](uctx); uerr != nil {
				say("Couldn't %s: %v", undoNames[i], uerr)
				failed = append(failed, fmt.Sprintf("%s: %v", undoNames[i], uerr))
			}
		}
		if len(failed) > 0 {
			err = fmt.Errorf("%w; undoing it went wrong too (%s). Check the host: the stack's folder is %s or %s", err, strings.Join(failed, "; "), dir, plan.newDir)
			return
		}
		say("%s runs under its old name again; its data is as it was before the rename.", c.Name)
		err = fmt.Errorf("%w; it runs under its old name %s again", err, c.Name)
	}()

	say("Renaming %s to %s.", c.Name, c.NewName)
	say("Stopping %s…", c.Name)
	done("start "+c.Name+" again", func(ctx context.Context) error {
		return cr.compose(ctx, c.Name, dir, out, "start")
	})
	if err := cr.compose(ctx, c.Name, dir, out, "stop"); err != nil {
		return fmt.Errorf("stop %s: %w", c.Name, err)
	}

	for _, v := range plan.volumes {
		if !v.Copy {
			continue
		}
		say("Copying volume %s to %s…", v.From, v.To)
		if err := r.Transfer.CreateVolume(ctx, v.To, v.labels); err != nil {
			return fmt.Errorf("create volume %s: %w", v.To, err)
		}
		to := v.To
		done("remove the copy "+to, func(ctx context.Context) error { return r.Transfer.RemoveVolume(ctx, to) })
		n, err := copyVolume(ctx, r.Transfer, v.From, v.To)
		if err != nil {
			return fmt.Errorf("copy volume %s: %w", v.From, err)
		}
		say("  done: %d files", n)
	}

	say("Removing %s's containers and networks (its volumes stay)…", c.Name)
	if err := cr.compose(ctx, c.Name, dir, out, "down", "--remove-orphans"); err != nil {
		// Some containers may be gone already: up puts them back.
		done("start "+c.Name+" again", func(ctx context.Context) error {
			return cr.compose(ctx, c.Name, dir, out, "up", "--detach", "--remove-orphans")
		})
		return fmt.Errorf("take %s down: %w", c.Name, err)
	}
	done("start "+c.Name+" again", func(ctx context.Context) error {
		return cr.compose(ctx, c.Name, dir, out, "up", "--detach", "--remove-orphans")
	})

	say("Renaming its folder to %s…", c.NewName)
	_ = os.Remove(plan.newDir) // an empty folder (planRename checked)
	if err := os.Rename(dir, plan.newDir); err != nil {
		return fmt.Errorf("rename the stack's folder: %w", err)
	}
	done("put the stack's folder back", func(context.Context) error { return os.Rename(plan.newDir, dir) })
	if c.StackID != "" {
		if err := r.setStackOwner(c.NewName, c.StackID); err != nil {
			return fmt.Errorf("record which stack owns %s: %w", c.NewName, err)
		}
		done("restore the record of who owns "+c.NewName, func(context.Context) error {
			if plan.owner != "" {
				return r.setStackOwner(c.NewName, plan.owner)
			}
			if err := os.Remove(r.ownerPath(c.NewName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		})
	}

	say("Starting %s…", c.NewName)
	done("remove what started as "+c.NewName, func(ctx context.Context) error {
		return cr.compose(ctx, c.NewName, plan.newDir, out, "down", "--remove-orphans")
	})
	if err := cr.compose(ctx, c.NewName, plan.newDir, out, "up", "--detach", "--remove-orphans"); err != nil {
		return fmt.Errorf("start %s: %w", c.NewName, err)
	}

	// Done: from here nothing is undone.
	r.moveRollbackImages(ctx, c.Name, c.NewName)
	say("")
	say("%s is now called %s.", c.Name, c.NewName)
	var old []string
	for _, v := range plan.volumes {
		if v.Copy {
			old = append(old, v.From)
		}
	}
	if len(old) > 0 {
		say("The old volumes stay on the host as a backup: %s. Delete them on the Resources page once you're happy (a new stack called %s would use them again).", strings.Join(old, ", "), c.Name)
	}
	if len(plan.kept) > 0 {
		say("Used as they are: %s.", strings.Join(plan.kept, ", "))
	}
	if len(plan.remade) > 0 {
		say("Created again with the same storage (its data is elsewhere): %s.", strings.Join(plan.remade, ", "))
	}
	return nil
}

// planRename checks the rename can go ahead and works out what happens to
// each volume. It changes nothing.
func (cr composeRunner) planRename(ctx context.Context, c wire.StackCommand, dir string, out io.Writer) (renamePlan, error) {
	r := cr.r
	plan := renamePlan{newDir: filepath.Join(r.Dir, c.NewName)}
	if r.Transfer == nil || r.Containers == nil || r.ProjectVolumes == nil {
		return plan, errors.New("this agent can't rename stacks; update it to the latest tainerhub-agent image")
	}
	if !fileExists(filepath.Join(dir, composeFile)) {
		return plan, errors.New("this stack has not been deployed on this host")
	}
	if st, err := os.Lstat(dir); err != nil || st.Mode()&fs.ModeSymlink != 0 || !st.IsDir() {
		return plan, errSymlink{dir}
	}
	if cr.pinned {
		return plan, errors.New("this stack is rolled back to older images: return it to the latest ones (deploy it) first, then rename it")
	}
	// The new name must be free.
	if st, err := os.Lstat(plan.newDir); err == nil {
		if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 {
			return plan, fmt.Errorf("%s already exists on this host", plan.newDir)
		}
		if ents, err := os.ReadDir(plan.newDir); err != nil || len(ents) > 0 {
			return plan, fmt.Errorf("the folder %s already exists on this host and isn't empty", plan.newDir)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return plan, err
	}
	cs, err := r.Containers(ctx)
	if err != nil {
		return plan, fmt.Errorf("list containers: %w", err)
	}
	for _, ct := range cs {
		if ct.Project == c.NewName {
			return plan, fmt.Errorf("a compose project called %s already has containers on this host (%s)", c.NewName, ct.Name)
		}
	}
	if vols, err := r.ProjectVolumes(ctx, c.NewName); err != nil {
		return plan, fmt.Errorf("list the volumes of %s: %w", c.NewName, err)
	} else if len(vols) > 0 {
		return plan, fmt.Errorf("volume %s on this host already belongs to a compose project called %s (perhaps a removed stack's)", vols[0], c.NewName)
	}
	if plan.owner, err = r.stackOwner(c.NewName); err != nil {
		return plan, fmt.Errorf("read who owns the name %s: %w", c.NewName, err)
	}
	if plan.owner != "" && plan.owner != c.StackID {
		return plan, fmt.Errorf("the name %s still belongs to another stack that was removed from this host", c.NewName)
	}
	// The stack's files mustn't name its folder by its full path: that path
	// doesn't exist after the rename.
	if f := namesFolder(dir); f != "" {
		return plan, fmt.Errorf("%s names the stack's folder by its full path (%s): change it to a relative path (./…) first", f, dir)
	}

	// Volumes: what compose calls each one under the old and the new name.
	oldVols, err := cr.configVolumes(ctx, c.Name, dir, out)
	if err != nil {
		return plan, err
	}
	newVols, err := cr.configVolumes(ctx, c.NewName, dir, out)
	if err != nil {
		return plan, err
	}
	keys := make([]string, 0, len(oldVols))
	for k := range oldVols {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ov, nv := oldVols[k], newVols[k]
		rv := renameVolume{Key: k, From: ov.Name, To: nv.Name}
		switch {
		case ov.External || ov.Name == nv.Name:
			plan.kept = append(plan.kept, ov.Name)
			continue
		case nv.Name == "":
			return plan, fmt.Errorf("volume %s: compose gives it no name under %s", k, c.NewName)
		}
		if _, exists, err := r.Transfer.VolumeInfo(ctx, rv.To); err != nil {
			return plan, err
		} else if exists {
			return plan, fmt.Errorf("a volume called %s already exists on this host", rv.To)
		}
		info, exists, err := r.Transfer.VolumeInfo(ctx, rv.From)
		if err != nil {
			return plan, err
		}
		switch {
		case !exists:
			// Declared but never created: compose creates it under the new name.
		case copyableVolume(info) != nil:
			plan.remade = append(plan.remade, rv.To)
		default:
			rv.Copy = true
			rv.labels = renamedLabels(info.Labels, c.NewName, k)
		}
		plan.volumes = append(plan.volumes, rv)
	}
	return plan, nil
}

// configVolume is a volume as `compose config` resolves it.
type configVolume struct {
	Name     string `json:"name"`
	External bool   `json:"external"`
}

// configVolumes resolves the stack's files in dir under project name and
// returns its volumes by key.
func (cr composeRunner) configVolumes(ctx context.Context, name, dir string, out io.Writer) (map[string]configVolume, error) {
	args := []string{"--project-name", name, "--file", filepath.Join(dir, composeFile), "--project-directory", dir}
	if fileExists(filepath.Join(dir, envFile)) {
		args = append(args, "--env-file", filepath.Join(dir, envFile))
	}
	// The resolved file holds .env's values: read here, never shown.
	var resolved bytes.Buffer
	if err := cr.runSplit(ctx, &resolved, out, append(args, "config", "--format", "json")...); err != nil {
		return nil, fmt.Errorf("read the compose file: %w", err)
	}
	var cfg struct {
		Volumes map[string]configVolume `json:"volumes"`
	}
	if err := json.Unmarshal(resolved.Bytes(), &cfg); err != nil {
		return nil, fmt.Errorf("unreadable compose config: %w", err)
	}
	if cfg.Volumes == nil {
		cfg.Volumes = map[string]configVolume{}
	}
	return cfg.Volumes, nil
}

// renamedLabels are a copied volume's labels: the original's, with the
// compose project and volume key of the new name. Compose's hash of the
// volume's settings is left out: it covers the volume's name, so compose
// would see it as changed and offer to recreate it (empty).
func renamedLabels(labels map[string]string, project, key string) map[string]string {
	out := maps.Clone(labels)
	if out == nil {
		out = map[string]string{}
	}
	delete(out, "com.docker.compose.config-hash")
	out["com.docker.compose.project"] = project
	out["com.docker.compose.volume"] = key
	return out
}

// namesFolder returns the first of the stack's own files in dir that
// mentions dir's full path ("" if none). Paths in a compose file resolve
// against the stack's folder when relative, so only absolute ones break.
func namesFolder(dir string) string {
	files := append([]string{composeFile, envFile}, readManifest(dir)...)
	for _, f := range files {
		p := filepath.Join(dir, f)
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 4<<20 {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if mentionsPath(string(b), dir) {
			return f
		}
	}
	return ""
}

// mentionsPath reports whether s contains path p followed by anything but
// more of a name (so /stacks/web doesn't match /stacks/web2).
func mentionsPath(s, p string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], p)
		if j < 0 {
			return false
		}
		end := i + j + len(p)
		if end == len(s) || !isNameByte(s[end]) {
			return true
		}
		i = end
	}
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
}

// copyVolume copies everything in volume from into volume to (which
// exists and is empty), through two helper containers, keeping owners and
// permissions. The archive goes through the same checks as one received
// from another host. It returns the number of entries copied.
func copyVolume(ctx context.Context, t Transferer, from, to string) (int, error) {
	image, err := t.HelperImage(ctx)
	if err != nil {
		return 0, err
	}
	helper := func(vol string) (string, func(), error) {
		id, err := t.CreateHelper(ctx, image, HelperMount{Volume: vol})
		if err != nil {
			return "", nil, fmt.Errorf("create helper container: %w", err)
		}
		return id, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = t.RemoveContainer(ctx, id)
		}, nil
	}
	src, cleanSrc, err := helper(from)
	if err != nil {
		return 0, err
	}
	defer cleanSrc()
	dst, cleanDst, err := helper(to)
	if err != nil {
		return 0, err
	}
	defer cleanDst()
	rc, err := t.ArchiveGet(ctx, src, "/"+wire.TransferRoot)
	if err != nil {
		return 0, fmt.Errorf("read the data: %w", err)
	}
	defer rc.Close()
	pr, pw := io.Pipe()
	type checked struct {
		files int
		err   error
	}
	res := make(chan checked, 1)
	go func() {
		// Entries come as th-data/...; checkTar keeps them there.
		n, err := checkTar(rc, pw, wire.TransferVolume)
		res <- checked{n, err}
		_ = pw.CloseWithError(err)
	}()
	putErr := t.ArchivePut(ctx, dst, "/", pr)
	_ = pr.CloseWithError(errUnpackEnded)
	chk := <-res
	switch {
	case chk.err != nil && !errors.Is(chk.err, errUnpackEnded):
		return 0, chk.err
	case putErr != nil:
		return 0, fmt.Errorf("unpack the data: %w", putErr)
	case chk.err != nil:
		return 0, chk.err
	}
	return chk.files, nil
}

// moveRollbackImages gives the images kept for rolling the stack back
// (tainerhub-rollback/<old>:<service>) the new name's tags, so the next
// rollback point and a later removal find them.
func (r *StackRunner) moveRollbackImages(ctx context.Context, from, to string) {
	if r.Images == nil {
		return
	}
	tags, err := r.Images.RepoTags(ctx, wire.RollbackRepo(from))
	if err != nil {
		return
	}
	for _, t := range tags {
		_, tag := splitTag(t)
		if err := r.Images.TagImage(ctx, t, wire.RollbackRepo(to), tag); err == nil {
			_ = r.Images.Untag(ctx, t)
		}
	}
}
