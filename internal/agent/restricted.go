package agent

import (
	"bytes"
	"context"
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
// still there to check, and refuses include: or extends: files that aren't
// the stack's own (see wire.RestrictedIncludes).
func (cr composeRunner) checkRestricted(ctx context.Context, c wire.StackCommand, dir string, out io.Writer) error {
	if cr.r.Resources == nil || cr.r.Writable == nil {
		return errors.New("this agent can't check a power user's stack")
	}
	fmt.Fprintln(out, "Checking what a power user's stack may do…")
	var resolved bytes.Buffer
	if err := cr.runSplit(ctx, &resolved, out, "--project-name", c.Name,
		"--file", filepath.Join(dir, composeFile),
		"--project-directory", dir,
		"--env-file", filepath.Join(dir, envFile),
		"config", "--format", "json", "--no-env-resolution"); err != nil {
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

// restrictedProblems runs wire.CheckRestricted on a resolved compose file
// for stack name in dir.
func (r *StackRunner) restrictedProblems(ctx context.Context, resolved []byte, name, dir string, files, reads []string) ([]string, error) {
	writable, err := r.Writable(ctx)
	if err != nil {
		return nil, fmt.Errorf("couldn't list the folders containers can write: %w", err)
	}
	return wire.CheckRestricted(resolved, name, dir, wire.RestrictedOptions{
		Owner:      func(kind, n string) (string, bool, error) { return r.Resources(ctx, kind, n) },
		StackFiles: files,
		Writable:   writable,
		Reads:      reads,
		ReadFile:   os.ReadFile,
		Lstat:      os.Lstat,
		Readlink:   os.Readlink,
	}), nil
}
