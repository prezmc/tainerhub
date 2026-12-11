package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/prezmc/tainerhub/internal/wire"
)

// checkRestricted checks a power user's stack before it deploys (see
// wire.CheckRestricted), with its files already in place in dir. It
// resolves them once more without reading env files, so their paths are
// still there to check, refuses bind sources that are symlinks leading out
// of the stack's folder, and include: or extends: files that aren't the
// stack's own (see wire.RestrictedIncludes).
func (cr composeRunner) checkRestricted(ctx context.Context, c wire.StackCommand, dir string, out io.Writer) error {
	if cr.r.Resources == nil || cr.r.Writable == nil {
		return errors.New("this agent can't check a power user's stack")
	}
	fmt.Fprintln(out, "Checking what a power user's stack may do…")
	args := []string{"--project-name", c.Name, "--file", filepath.Join(dir, composeFile)}
	if fileExists(filepath.Join(dir, builtFile)) {
		args = append(args, "--file", filepath.Join(dir, builtFile)) // as `up` reads it
	}
	args = append(args, "--project-directory", dir, "--env-file", filepath.Join(dir, envFile),
		"config", "--format", "json", "--no-env-resolution")
	var resolved bytes.Buffer
	if err := cr.runSplit(ctx, &resolved, out, args...); err != nil {
		return fmt.Errorf("compose file is not valid: %w", err)
	}
	files := make([]string, 0, len(c.Files))
	contents := make(map[string][]byte, len(c.Files))
	for _, f := range c.Files {
		files = append(files, f.Path)
		contents[f.Path] = f.Content
	}
	reads, problems := wire.RestrictedIncludes([]byte(c.Compose), contents)
	more, err := cr.r.restrictedProblems(ctx, resolved.Bytes(), c.Name, dir, files, reads)
	if err != nil {
		return err
	}
	problems = append(problems, more...)
	if len(problems) > 0 {
		return fmt.Errorf("this stack can't deploy yet: it was saved by a power user, and %s.\n- %s\nChange the compose file, or ask an admin to approve it by saving it",
			wire.RestrictedRule, strings.Join(problems, "\n- "))
	}
	return nil
}

// restrictedProblems runs wire.CheckRestricted and the symlink check on a
// resolved compose file for stack name in dir.
func (r *StackRunner) restrictedProblems(ctx context.Context, resolved []byte, name, dir string, files, reads []string) ([]string, error) {
	writable, err := r.Writable(ctx)
	if err != nil {
		return nil, fmt.Errorf("couldn't list the folders containers can write: %w", err)
	}
	opt := wire.RestrictedOptions{
		Owner:      func(kind, n string) (string, bool, error) { return r.Resources(ctx, kind, n) },
		StackFiles: files,
		Writable:   writable,
		Reads:      reads,
		ReadFile:   os.ReadFile,
	}
	problems := wire.CheckRestricted(resolved, name, dir, opt)
	return append(problems, bindSymlinks(resolved, dir)...), nil
}

// bindSymlinks lists bind sources inside dir that exist and lead out of it
// through a symlink: Docker follows it when it mounts the path.
func bindSymlinks(resolved []byte, dir string) []string {
	var cfg struct {
		Services map[string]struct {
			Volumes []struct {
				Type   string `json:"type"`
				Source string `json:"source"`
			} `json:"volumes"`
		} `json:"services"`
	}
	if json.Unmarshal(resolved, &cfg) != nil {
		return nil // CheckRestricted reports it
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // first deploy: nothing there yet
		}
		return []string{"couldn't check the stack's folder: " + err.Error()}
	}
	var out []string
	for name, svc := range cfg.Services {
		for _, m := range svc.Volumes {
			clean := filepath.Clean(m.Source)
			if m.Type != "bind" || (clean != filepath.Clean(dir) && !strings.HasPrefix(clean, filepath.Clean(dir)+string(filepath.Separator))) {
				continue // outside the folder: CheckRestricted reports it
			}
			real, err := filepath.EvalSymlinks(m.Source)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || (real != root && !strings.HasPrefix(real, root+string(filepath.Separator))) {
				out = append(out, fmt.Sprintf("service %s: bind mount %s leads outside the stack's folder", name, m.Source))
			}
		}
	}
	return out
}
