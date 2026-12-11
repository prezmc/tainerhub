package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/prezmc/tainerhub/internal/regcred"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Stack files inside each stack's folder. The folder itself may also hold the
// stack's own data (relative bind mounts such as ./data), so the agent only
// ever writes, replaces or deletes these two files and the extra files its
// manifest lists (see stackfiles.go).
const (
	composeFile = "compose.yaml"
	envFile     = ".env"
	stagingDir  = ".tainerhub-staging"
	// builtFile names the images a power user's stack builds (see
	// writeBuiltNames). Every compose command for the stack reads it.
	builtFile = ".tainerhub-built.yaml"
)

// StackRunner runs `docker compose` for stacks kept under Dir.
//
// Dir must be the same path inside the agent container and on the host
// (e.g. -v /opt/tainerhub/stacks:/opt/tainerhub/stacks). Compose resolves
// relative bind mounts against the stack folder, and the Docker daemon then
// looks those paths up on the host, so the two must agree.
type StackRunner struct {
	Dir     string // e.g. /opt/tainerhub/stacks
	Bin     string // docker compose binary, e.g. /usr/local/bin/docker-compose
	Socket  string // Docker socket path
	WorkDir string // writable folder for compose's own config and temp files

	// CheckMount, if set, verifies Dir is bind-mounted from the same host path.
	CheckMount func(ctx context.Context, dir string) error
	// OwnProject, if set, returns the compose project the agent itself runs
	// in, so no stack can take that name.
	OwnProject func(ctx context.Context) string
	// Images, if set, records and keeps the images stacks can roll back to
	// (see stackrollback.go). Without it rollbacks are refused.
	Images RollbackImages
	// Resources, if set, says which compose project a volume or network
	// belongs to, for the checks on power users' stacks (see
	// wire.CheckRestricted). Without it those stacks are refused.
	Resources func(ctx context.Context, kind, name string) (project string, exists bool, err error)
	// Writable, if set, lists the host folders running containers can
	// write (read-write bind mounts), each with a container's name. The
	// checks on power users' stacks need it too.
	Writable func(ctx context.Context) (map[string]string, error)
	// ProjectVolumes, if set, lists the volumes labelled with a compose
	// project, for the check that a power user's new stack doesn't take
	// over a removed one's (see stackowner.go).
	ProjectVolumes func(ctx context.Context, project string) ([]string, error)

	mu    sync.Mutex
	busy  map[string]bool
	probe *wire.StackSupport
}

// Probe checks the compose binary and the stacks folder. The result is sent
// to the hub in Hello so the UI can explain what is missing.
func (r *StackRunner) Probe(ctx context.Context) wire.StackSupport {
	sup := wire.StackSupport{Dir: r.Dir, Files: true, Rollback: r.Images != nil, Preflight: true, Restricted: r.Resources != nil && r.Writable != nil, Owners: r.ProjectVolumes != nil}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, r.Bin, "version", "--short")
	cmd.Env = r.env()
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		sup.Error = fmt.Sprintf("docker compose is not available (%s): %v", r.Bin, err)
		return sup
	}
	sup.ComposeVersion = strings.TrimSpace(out.String())
	if err := os.MkdirAll(r.Dir, 0o750); err != nil {
		sup.Error = "stacks folder is not writable: " + err.Error()
		return sup
	}
	probe := filepath.Join(r.Dir, ".tainerhub-write-test")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		sup.Error = "stacks folder is not writable: " + err.Error()
		return sup
	}
	_ = os.Remove(probe)
	if r.CheckMount != nil {
		if err := r.CheckMount(ctx, r.Dir); err != nil {
			sup.Error = err.Error()
		}
	}
	return sup
}

// Supported returns the cached probe result, probing on first use.
func (r *StackRunner) Supported(ctx context.Context) wire.StackSupport {
	r.mu.Lock()
	p := r.probe
	r.mu.Unlock()
	if p != nil && p.Error == "" {
		return *p
	}
	sup := r.Probe(ctx) // re-probe failures: the admin may have fixed the mount
	r.mu.Lock()
	r.probe = &sup
	r.mu.Unlock()
	return sup
}

// env is the complete environment for compose. It is built from scratch so
// the agent's own variables (e.g. TAINERHUB_JOIN_TOKEN) can never be
// interpolated into a compose file.
func (r *StackRunner) env() []string {
	return r.envWith(filepath.Join(r.WorkDir, "docker"))
}

// envWith is env with DOCKER_CONFIG set to dockerConfig.
func (r *StackRunner) envWith(dockerConfig string) []string {
	return []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + r.WorkDir,
		"TMPDIR=" + filepath.Join(r.WorkDir, "tmp"),
		"DOCKER_HOST=unix://" + r.Socket,
		"DOCKER_CONFIG=" + dockerConfig,
		"COMPOSE_ANSI=never",
	}
}

func (r *StackRunner) lock(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busy == nil {
		r.busy = map[string]bool{}
	}
	if r.busy[name] {
		return false
	}
	r.busy[name] = true
	return true
}

func (r *StackRunner) unlock(name string) {
	r.mu.Lock()
	delete(r.busy, name)
	r.mu.Unlock()
}

// Run performs one stack command, writing compose's output to out.
func (r *StackRunner) Run(ctx context.Context, c wire.StackCommand, out io.Writer) error {
	if err := wire.ValidStackCommand(c); err != nil {
		return err
	}
	// `up/down --remove-orphans` under TainerHub's own project name would
	// treat the hub, its database and this agent as orphans and remove them.
	if r.OwnProject != nil {
		if p := r.OwnProject(ctx); p != "" && strings.EqualFold(p, c.Name) {
			return errOwnProject(c.Name)
		}
	}
	if sup := r.Supported(ctx); sup.Error != "" {
		return errors.New(sup.Error)
	}
	if !r.lock(c.Name) {
		return errors.New("another operation on this stack is still running")
	}
	defer r.unlock(c.Name)
	for _, d := range []string{filepath.Join(r.WorkDir, "tmp"), filepath.Join(r.WorkDir, "docker")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}

	dir := filepath.Join(r.Dir, c.Name)
	if c.Action != wire.StackRemove {
		// A deploy the agent didn't finish checking: its files may not
		// run (see writeFiles).
		if err := restorePrevious(dir); err != nil {
			return fmt.Errorf("couldn't put back the files an interrupted deploy replaced: %w", err)
		}
	}
	deployed := fileExists(filepath.Join(dir, composeFile))
	// A rolled-back stack keeps its override for every command but a
	// deploy (which returns it to the newest images).
	run := composeRunner{r: r, dockerConfig: filepath.Join(r.WorkDir, "docker"), pinned: pinned(dir) && c.Action != wire.StackDeploy}
	if len(c.Auth) > 0 {
		// The registry logins go in a DOCKER_CONFIG of their own for this
		// command only, removed as soon as it's done: the shared one never
		// holds a password.
		cfg, cleanup, err := regcred.TempDockerConfig(filepath.Join(r.WorkDir, "auth"), c.Auth)
		if err != nil {
			return fmt.Errorf("prepare registry logins: %w", err)
		}
		defer cleanup()
		run.dockerConfig = cfg
	}
	switch c.Action {
	case wire.StackDeploy:
		build, err := run.writeFiles(ctx, c, dir, out)
		if err != nil {
			return err
		}
		for _, args := range deployCommands(c.Pull, build) {
			if err := run.compose(ctx, c.Name, dir, out, args...); err != nil {
				return err
			}
		}
		// Only after the deploy worked: until then the stack stays pinned.
		r.unpin(ctx, c.Name, dir, out)
		return nil
	case wire.StackRollback:
		if !deployed {
			return errors.New("this stack has not been deployed on this host yet" + nothingChanged)
		}
		return run.rollback(ctx, c, dir, out)
	case wire.StackStart, wire.StackStop, wire.StackRestart:
		if !deployed {
			return errors.New("this stack has not been deployed on this host yet")
		}
		return run.compose(ctx, c.Name, dir, out, c.Action)
	case wire.StackDown:
		if !deployed {
			return errors.New("this stack has not been deployed on this host yet")
		}
		return run.compose(ctx, c.Name, dir, out, downArgs(c)...)
	case wire.StackRemove:
		if deployed {
			if err := run.compose(ctx, c.Name, dir, out, downArgs(c)...); err != nil {
				return err
			}
		}
		for _, f := range []string{composeFile, envFile, wire.StackRollbackFile, builtFile} {
			if err := os.Remove(filepath.Join(dir, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		r.unpin(ctx, c.Name, dir, nil)
		r.forgetRollbackImages(ctx, c.Name)
		removeAllManaged(dir, out)
		_ = os.RemoveAll(filepath.Join(dir, stagingDir))
		_ = os.RemoveAll(filepath.Join(dir, previousDir))
		// Only removes the folder when empty: anything left is the stack's own data.
		if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(out, "Kept %s on the host because it still holds files (for example bind-mounted data).\n", dir)
		}
		// What's left (folder, volumes) stays tied to this stack.
		r.forgetOwner(ctx, c.Name, dir, out)
		return nil
	}
	return errors.New("unknown stack action")
}

func downArgs(c wire.StackCommand) []string {
	args := []string{"down", "--remove-orphans"}
	if c.Volumes {
		args = append(args, "--volumes")
	}
	return args
}

// deployCommands are the compose commands a deploy runs. With build:
// services, a plain deploy rebuilds what changed (the build cache keeps
// that quick); pull & redeploy also pulls newer base images for the builds,
// and pulls only the images that aren't built here (compose would fail
// trying to pull a name that only exists locally).
func deployCommands(pull, build bool) [][]string {
	var cmds [][]string
	switch {
	case pull && build:
		cmds = append(cmds, []string{"build", "--pull"}, []string{"pull", "--ignore-buildable"})
	case pull:
		cmds = append(cmds, []string{"pull"})
	}
	up := []string{"up", "--detach", "--remove-orphans"}
	if build && !pull {
		up = append(up, "--build")
	}
	return append(cmds, up)
}

// writeFiles puts the new compose file, .env and extra files in place,
// then validates them with `compose config` (and, for a power user's stack,
// checks what it may do) exactly as `up` will read them: relative include:
// and extends: files resolve against the stack's folder, so a check run on
// staged copies would read the files the last deploy left there. A deploy
// that fails validation or the checks puts the previous files back, so it
// never replaces a working stack. It reports whether any service builds its
// image.
func (cr composeRunner) writeFiles(ctx context.Context, c wire.StackCommand, dir string, out io.Writer) (build bool, err error) {
	// The stack folder must be a real folder: writing through a symlink
	// could put files anywhere on the host.
	if st, err := os.Lstat(dir); err == nil && st.Mode()&fs.ModeSymlink != 0 {
		return false, errSymlink{dir}
	}
	staging := filepath.Join(dir, stagingDir)
	_ = os.RemoveAll(staging) // left over from an interrupted deploy (RemoveAll doesn't follow a symlink)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	if err := restorePrevious(dir); err != nil {
		return false, fmt.Errorf("couldn't put back the files an interrupted deploy replaced: %w", err)
	}
	if err := cr.r.checkOwner(ctx, c, dir); err != nil {
		return false, err
	}
	if err := os.Mkdir(staging, 0o700); err != nil {
		return false, err
	}
	defer os.RemoveAll(staging)
	if err := writeNoFollow(filepath.Join(staging, composeFile), []byte(c.Compose), 0o600); err != nil {
		return false, err
	}
	if err := writeNoFollow(filepath.Join(staging, envFile), []byte(c.Env), 0o600); err != nil {
		return false, err
	}
	if err := stageFiles(staging, c.Files); err != nil {
		return false, err
	}
	if len(c.Files) > 0 {
		fmt.Fprintf(out, "Writing %d stack file(s)…\n", len(c.Files))
	}
	old := readManifest(dir)
	if err := swapFiles(staging, dir, c.Files, old); err != nil {
		return false, err
	}
	accepted := false
	defer func() {
		if accepted {
			return
		}
		if err := restorePrevious(dir); err != nil {
			fmt.Fprintf(out, "Couldn't put all the previous stack files back: %v\n", err)
		} else {
			fmt.Fprintln(out, "Put the previous stack files back.")
		}
	}()
	fmt.Fprintln(out, "Checking the compose file…")
	// The resolved file (stdout) holds .env's values, so it's read here
	// and never shown; errors (stderr) go to the job output.
	var resolved bytes.Buffer
	err = cr.runSplit(ctx, &resolved, out, "--project-name", c.Name,
		"--file", filepath.Join(dir, composeFile),
		"--project-directory", dir,
		"--env-file", filepath.Join(dir, envFile),
		"config", "--format", "json")
	if err != nil {
		return false, fmt.Errorf("compose file is not valid: %w", err)
	}
	build = composeBuilds(resolved.Bytes())
	if c.Restricted {
		if err := writeBuiltNames(dir, c.Name, resolved.Bytes()); err != nil {
			return false, fmt.Errorf("couldn't name the stack's built images: %w", err)
		}
		if err := cr.checkRestricted(ctx, c, dir, out); err != nil {
			return false, err
		}
	}
	if c.StackID != "" {
		// From now on the name's folder and volumes are this stack's.
		if err := cr.r.setStackOwner(c.Name, c.StackID); err != nil {
			return false, fmt.Errorf("couldn't record which stack owns %s: %w", c.Name, err)
		}
	}
	accepted = true
	keepSwap(dir, old)
	removeStale(dir, old, c.Files, out) // reports old files it couldn't take out
	return build, nil
}

// writeBuiltNames gives each service of a power user's stack that builds
// its image without naming it (image:) a name in the stack's own space,
// tainerhub.local/<stack>/<service>, in builtFile. Compose would otherwise
// name it <stack>-<service>, and Docker keeps images by name for the whole
// host: a stack called mongo with a service called express would replace
// the mongo-express image an admin's stack runs. Without such services
// there is no builtFile (swapFiles took out the last deploy's).
func writeBuiltNames(dir, project string, resolved []byte) error {
	var cfg struct {
		Services map[string]struct {
			Image string          `json:"image"`
			Build json.RawMessage `json:"build"`
		} `json:"services"`
	}
	if err := json.Unmarshal(resolved, &cfg); err != nil {
		return err
	}
	names := map[string]map[string]string{}
	for svc, s := range cfg.Services {
		if s.Image == "" && len(s.Build) > 0 && string(s.Build) != "null" {
			names[svc] = map[string]string{"image": wire.BuiltImagePrefix(project) + imagePathPart(svc)}
		}
	}
	if len(names) == 0 {
		return nil
	}
	b, err := json.Marshal(map[string]any{"services": names})
	if err != nil {
		return err
	}
	return writeNoFollow(filepath.Join(dir, builtFile), append(b, '\n'), 0o600)
}

// imagePathPart turns a compose service name into an image name part:
// lowercase letters, digits and single separators.
func imagePathPart(s string) string {
	var b strings.Builder
	sep := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			sep = false
		} else if !sep && b.Len() > 0 {
			b.WriteByte('-')
			sep = true
		}
	}
	if out := strings.TrimRight(b.String(), "-"); out != "" {
		return out
	}
	return "service"
}

// composeBuilds reports whether a resolved compose file (`config --format
// json`) has a service with a build: section.
func composeBuilds(resolved []byte) bool {
	var cfg struct {
		Services map[string]struct {
			Build json.RawMessage `json:"build"`
		} `json:"services"`
	}
	if json.Unmarshal(resolved, &cfg) != nil {
		return false
	}
	for _, s := range cfg.Services {
		if len(s.Build) > 0 && string(s.Build) != "null" {
			return true
		}
	}
	return false
}

// composeRunner runs compose for one stack command, with that command's
// DOCKER_CONFIG.
type composeRunner struct {
	r            *StackRunner
	dockerConfig string
	pinned       bool // also use the rollback override file
}

func (cr composeRunner) compose(ctx context.Context, name, dir string, out io.Writer, args ...string) error {
	base := []string{"--project-name", name, "--file", filepath.Join(dir, composeFile)}
	if fileExists(filepath.Join(dir, builtFile)) {
		base = append(base, "--file", filepath.Join(dir, builtFile))
	}
	if cr.pinned {
		base = append(base, "--file", rollbackOverridePath(dir))
	}
	base = append(base, "--project-directory", dir, "--progress", "plain")
	return cr.run(ctx, out, append(base, args...)...)
}

func (cr composeRunner) run(ctx context.Context, out io.Writer, args ...string) error {
	return cr.runSplit(ctx, out, out, args...)
}

// runSplit is run with compose's stdout and stderr kept apart.
func (cr composeRunner) runSplit(ctx context.Context, stdout, out io.Writer, args ...string) error {
	r := cr.r
	fmt.Fprintf(out, "$ docker compose %s\n", strings.Join(redactArgs(args, r.Dir), " "))
	cmd := exec.CommandContext(ctx, r.Bin, args...)
	cmd.Env = r.envWith(cr.dockerConfig)
	cmd.Dir = r.Dir
	cmd.Stdout, cmd.Stderr = stdout, out
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 20 * time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return fmt.Errorf("stopped: %w", ctx.Err())
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Errorf("docker compose exited with code %d", ee.ExitCode())
	}
	return err
}

// redactArgs shortens the long --file / --project-directory paths for display.
func redactArgs(args []string, root string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if rel, err := filepath.Rel(root, a); err == nil && filepath.IsAbs(a) && !strings.HasPrefix(rel, "..") {
			a = rel
		}
		out[i] = a
	}
	return out
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// safeWriter forwards to w until a write fails, then silently discards. It
// keeps a stack operation running to completion when the hub connection
// drops: compose would otherwise get a broken pipe halfway through `up`.
type safeWriter struct {
	mu     sync.Mutex
	w      io.Writer
	failed bool
}

func (s *safeWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.failed {
		if _, err := s.w.Write(p); err != nil {
			s.failed = true
		}
	}
	return len(p), nil
}
