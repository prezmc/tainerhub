package agent

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

// includeCompose is fakeCompose whose `config` reads inc.yaml the way
// Compose resolves `include: [inc.yaml]`: from the --project-directory, not
// the folder of the --file. It fails when inc.yaml holds INVALID and
// reports a privileged service when it holds privileged.
func includeCompose(t *testing.T) *StackRunner {
	t.Helper()
	r, logs := fakeCompose(t)
	script := `#!/bin/sh
echo "$*" >> "` + logs + `/calls"
f=""; pd=""; prev=""
for a in "$@"; do
  [ "$prev" = "--file" ] && f="$a"
  [ "$prev" = "--project-directory" ] && pd="$a"
  prev="$a"
done
case "$*" in
  *"version --short"*) echo "5.8.0"; exit 0 ;;
  *"config --format json"*)
    if grep -q INVALID "$f"; then echo "invalid compose file" >&2; exit 15; fi
    if grep -q "inc.yaml" "$f"; then
      [ -f "$pd/inc.yaml" ] || { echo "include inc.yaml: no such file" >&2; exit 15; }
      if grep -q INVALID "$pd/inc.yaml"; then echo "inc.yaml: invalid" >&2; exit 15; fi
      if grep -q privileged "$pd/inc.yaml"; then echo '{"services":{"web":{"image":"nginx","privileged":true}}}'; exit 0; fi
    fi
    echo '{"services":{"web":{"image":"nginx"}}}'
    exit 0 ;;
esac
echo "fake compose ok"
`
	if err := os.WriteFile(r.Bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restrictedAgent(r)
	return r
}

// restrictedAgent lets r check power users' stacks: no volumes or networks
// exist, and no container writes anything.
func restrictedAgent(r *StackRunner) {
	r.Resources = func(context.Context, string, string) (string, bool, error) { return "", false, nil }
	r.Writable = func(context.Context) (map[string]string, error) { return map[string]string{}, nil }
	r.ProjectVolumes = func(context.Context, string) ([]string, error) { return nil, nil }
}

const includeComposeFile = "include:\n  - inc.yaml\nservices:\n  web:\n    image: nginx\n"

func deployCmd(compose string, restricted bool, files ...wire.StackFile) wire.StackCommand {
	return wire.StackCommand{Action: wire.StackDeploy, Name: "app", Compose: compose, Files: files, Restricted: restricted, StackID: "stack-1"}
}

// C1 (security review 2026-12-10): the check used to resolve the staged
// compose file against the stack's folder, so it read the inc.yaml the
// last deploy left there while `up` then ran the new one.
func TestRestrictedCheckReadsNewIncludedFiles(t *testing.T) {
	r := includeCompose(t)
	dir := filepath.Join(r.Dir, "app")
	ctx := context.Background()
	harmless := wire.StackFile{Path: "inc.yaml", Content: []byte("services:\n  a:\n    image: alpine\n")}
	var out bytes.Buffer
	if err := r.Run(ctx, deployCmd(goodCompose, true, harmless), &out); err != nil {
		t.Fatalf("first deploy: %v\n%s", err, out.String())
	}

	evil := wire.StackFile{Path: "inc.yaml", Content: []byte("services:\n  a:\n    image: alpine\n    privileged: true\n")}
	out.Reset()
	err := r.Run(ctx, deployCmd(includeComposeFile, true, evil), &out)
	if err == nil || !strings.Contains(err.Error(), "privileged") {
		t.Fatalf("a privileged included file deployed: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), " up ") {
		t.Fatalf("up ran after the check refused:\n%s", out.String())
	}
	// The refused deploy left the stack as it was.
	if b, _ := os.ReadFile(filepath.Join(dir, "inc.yaml")); string(b) != string(harmless.Content) {
		t.Fatalf("inc.yaml = %q, want the deployed one back", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, composeFile)); string(b) != goodCompose {
		t.Fatalf("compose.yaml = %q, want the deployed one back", b)
	}
	if _, err := os.Lstat(filepath.Join(dir, previousDir)); !os.IsNotExist(err) {
		t.Fatalf("%s left behind: %v", previousDir, err)
	}

	// The same files, harmless, deploy.
	out.Reset()
	if err := r.Run(ctx, deployCmd(includeComposeFile, true, harmless), &out); err != nil {
		t.Fatalf("harmless include: %v\n%s", err, out.String())
	}
}

// Admin stacks had the same mismatch for validation: a broken included
// file passed because the check read the previous one.
func TestDeployValidatesNewIncludedFiles(t *testing.T) {
	r := includeCompose(t)
	dir := filepath.Join(r.Dir, "app")
	ctx := context.Background()
	good := wire.StackFile{Path: "inc.yaml", Content: []byte("services: {a: {image: alpine}}\n")}
	var out bytes.Buffer
	if err := r.Run(ctx, deployCmd(includeComposeFile, false, good), &out); err != nil {
		t.Fatalf("first deploy: %v\n%s", err, out.String())
	}
	bad := wire.StackFile{Path: "inc.yaml", Content: []byte("INVALID\n")}
	if err := r.Run(ctx, deployCmd(includeComposeFile, false, bad), &out); err == nil {
		t.Fatal("a broken included file deployed")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "inc.yaml")); string(b) != string(good.Content) {
		t.Fatalf("inc.yaml = %q, want the working one back", b)
	}

	// A file the new deploy drops is gone while it is checked (as for up),
	// and back after a refusal.
	extra := wire.StackFile{Path: "conf/x.conf", Content: []byte("x")}
	if err := r.Run(ctx, deployCmd(includeComposeFile, false, good, extra), &out); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, deployCmd("INVALID", false), &out); err == nil {
		t.Fatal("invalid compose deployed")
	}
	for _, f := range []string{"inc.yaml", "conf/x.conf"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s not put back: %v", f, err)
		}
	}
	if err := r.Run(ctx, deployCmd(goodCompose, false), &out); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"inc.yaml", "conf/x.conf", "conf"} {
		if _, err := os.Lstat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Errorf("%s should be gone: %v", f, err)
		}
	}
}

// A power user's include must name one of the stack's own files: anything
// else (say a file in ./data, which a container can write) could change
// between the check and `up`.
func TestRestrictedIncludeMustBeStackFile(t *testing.T) {
	r := includeCompose(t)
	dir := filepath.Join(r.Dir, "app")
	var out bytes.Buffer
	if err := r.Run(context.Background(), deployCmd(goodCompose, true), &out); err != nil {
		t.Fatal(err)
	}
	// Say a container wrote it.
	if err := os.WriteFile(filepath.Join(dir, "inc.yaml"), []byte("services: {a: {image: alpine}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := r.Run(context.Background(), deployCmd(includeComposeFile, true), &out)
	if err == nil || !strings.Contains(err.Error(), "isn't one of the stack's own files") {
		t.Fatalf("include of a file the stack doesn't own: %v\n%s", err, out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, composeFile)); string(b) != goodCompose {
		t.Fatalf("a refused deploy left its compose file in place: %q", b)
	}
}

// A deploy the agent didn't finish checking (it stopped mid-way) is undone
// before anything else runs on the stack.
func TestInterruptedDeployRestored(t *testing.T) {
	r := includeCompose(t)
	dir := filepath.Join(r.Dir, "app")
	ctx := context.Background()
	harmless := wire.StackFile{Path: "inc.yaml", Content: []byte("harmless\n")}
	var out bytes.Buffer
	if err := r.Run(ctx, deployCmd(goodCompose, false, harmless), &out); err != nil {
		t.Fatal(err)
	}
	// What swapFiles leaves when the agent dies before the checks finish.
	staging := filepath.Join(dir, stagingDir)
	if err := os.Mkdir(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	for f, content := range map[string]string{composeFile: includeComposeFile, envFile: "", "inc.yaml": "unchecked\n", "new.txt": "new\n"} {
		if err := os.WriteFile(filepath.Join(staging, f), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files := []wire.StackFile{{Path: "inc.yaml"}, {Path: "new.txt"}}
	if err := swapFiles(staging, dir, files, readManifest(dir)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "inc.yaml")); string(b) != "unchecked\n" {
		t.Fatalf("swap didn't place the new file: %q", b)
	}

	if err := r.Run(ctx, wire.StackCommand{Action: wire.StackRestart, Name: "app"}, &out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "inc.yaml")); string(b) != "harmless\n" {
		t.Fatalf("inc.yaml = %q, want the checked one back", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, composeFile)); string(b) != goodCompose {
		t.Fatalf("compose.yaml = %q, want the checked one back", b)
	}
	if _, err := os.Lstat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("new.txt from the unchecked deploy is still there: %v", err)
	}
	if got := readManifest(dir); len(got) != 1 || got[0] != "inc.yaml" {
		t.Fatalf("manifest = %v", got)
	}
}

// The C1 exploit against the real compose binary (`config` only: nothing
// reaches a Docker daemon). Skipped where `docker compose` isn't installed.
func TestRestrictedIncludeRealCompose(t *testing.T) {
	compose := realComposeBin()
	if compose == "" {
		t.Skip("docker compose not installed")
	}
	r, logs := fakeCompose(t)
	script := `#!/bin/sh
echo "$*" >> "` + logs + `/calls"
case "$*" in
  *"version --short"*|*" config "*) exec "` + compose + `" "$@" ;;
esac
echo "fake compose ok"
`
	if err := os.WriteFile(r.Bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restrictedAgent(r)
	ctx := context.Background()
	harmless := wire.StackFile{Path: "inc.yaml", Content: []byte("services:\n  a:\n    image: alpine\n")}
	var out bytes.Buffer
	if err := r.Run(ctx, deployCmd(goodCompose, true, harmless), &out); err != nil {
		t.Fatalf("first deploy: %v\n%s", err, out.String())
	}
	evil := wire.StackFile{Path: "inc.yaml", Content: []byte("services:\n  a:\n    image: alpine\n    privileged: true\n    pid: host\n    volumes: [\"/:/host\"]\n")}
	out.Reset()
	err := r.Run(ctx, deployCmd(includeComposeFile, true, evil), &out)
	if err == nil || !strings.Contains(err.Error(), "privileged isn't allowed") || !strings.Contains(err.Error(), "outside the stack's folder") {
		t.Fatalf("the privileged include deployed: %v\n%s", err, out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(r.Dir, "app", "inc.yaml")); string(b) != string(harmless.Content) {
		t.Fatalf("inc.yaml = %q, want the deployed one back", b)
	}
}

// realComposeBin finds a compose binary that runs on its own (as the agent
// runs it): docker-compose, or the docker CLI's compose plugin.
func realComposeBin() string {
	cands := []string{"/usr/local/lib/docker/cli-plugins/docker-compose", "/usr/libexec/docker/cli-plugins/docker-compose", "/usr/lib/docker/cli-plugins/docker-compose"}
	if home, err := os.UserHomeDir(); err == nil {
		cands = append([]string{filepath.Join(home, ".docker", "cli-plugins", "docker-compose")}, cands...)
	}
	if p, err := exec.LookPath("docker-compose"); err == nil {
		cands = append([]string{p}, cands...)
	}
	for _, c := range cands {
		if exec.Command(c, "version", "--short").Run() == nil {
			return c
		}
	}
	return ""
}

// A power user's preflight doesn't read env_file paths (which could be
// anywhere on the host) to resolve the stack (security review 2026-12-10,
// L10); an admin's still does.
func TestPreflightRestrictedSkipsEnvResolution(t *testing.T) {
	r, logs := fakeCompose(t)
	restrictedAgent(r)
	ctx := context.Background()
	for _, restricted := range []bool{true, false} {
		if _, err := r.Preflight(ctx, "app", wire.StackFiles{Compose: goodCompose, Restricted: restricted}); err != nil {
			t.Fatal(err)
		}
	}
	var configs []string
	for _, c := range calls(t, logs) {
		if strings.Contains(c, "config --format json") {
			configs = append(configs, c)
		}
	}
	if len(configs) != 2 || !strings.HasSuffix(configs[0], "--no-env-resolution") || strings.Contains(configs[1], "--no-env-resolution") {
		t.Fatalf("config calls: %q", configs)
	}
}
