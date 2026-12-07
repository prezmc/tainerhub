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
// wire.CheckRestricted). It resolves the staged files once more without
// reading env files, so their paths are still there to check, and refuses
// bind sources that are symlinks leading out of the stack's folder.
func (cr composeRunner) checkRestricted(ctx context.Context, c wire.StackCommand, staging, dir string, out io.Writer) error {
	if cr.r.Resources == nil || cr.r.Writable == nil {
		return errors.New("this agent can't check a power user's stack")
	}
	fmt.Fprintln(out, "Checking what a power user's stack may do…")
	var resolved bytes.Buffer
	if err := cr.runSplit(ctx, &resolved, out, "--project-name", c.Name,
		"--file", filepath.Join(staging, composeFile),
		"--project-directory", dir,
		"--env-file", filepath.Join(staging, envFile),
		"config", "--format", "json", "--no-env-resolution"); err != nil {
		return fmt.Errorf("compose file is not valid: %w", err)
	}
	files := make([]string, 0, len(c.Files))
	for _, f := range c.Files {
		files = append(files, f.Path)
	}
	problems, err := cr.r.restrictedProblems(ctx, resolved.Bytes(), c.Name, dir, files)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return fmt.Errorf("this stack can't deploy yet: it was saved by a power user, and %s.\n- %s\nChange the compose file, or ask an admin to approve it by saving it",
			wire.RestrictedRule, strings.Join(problems, "\n- "))
	}
	return nil
}

// restrictedProblems runs wire.CheckRestricted and the symlink check on a
// resolved compose file for stack name in dir.
func (r *StackRunner) restrictedProblems(ctx context.Context, resolved []byte, name, dir string, files []string) ([]string, error) {
	writable, err := r.Writable(ctx)
	if err != nil {
		return nil, fmt.Errorf("couldn't list the folders containers can write: %w", err)
	}
	opt := wire.RestrictedOptions{
		Owner:      func(kind, n string) (string, bool, error) { return r.Resources(ctx, kind, n) },
		StackFiles: files,
		Writable:   writable,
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
