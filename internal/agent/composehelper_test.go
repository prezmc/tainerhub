package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	cgroupLine = "      - /sys/fs/cgroup:/host/sys/fs/cgroup:ro\n"
	netLine    = "      - /proc:/host/proc:ro\n"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWriteOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.override.yml")
	if err := writeOverride(path, "bad name: x", "cgroup"); err == nil {
		t.Fatal("accepted a service name that would break the YAML")
	}
	if err := writeOverride(path, "tainerhub-agent", "/etc:/etc"); err == nil {
		t.Fatal("accepted a mount that isn't one of ours")
	}
	if err := writeOverride(path, "tainerhub-agent", "cgroup"); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	if !strings.HasPrefix(got, overrideMarker) || !strings.Contains(got, "  tainerhub-agent:\n    volumes:\n"+cgroupLine) || strings.Contains(got, netLine) {
		t.Fatalf("override:\n%s", got)
	}
	if err := writeOverride(path, "tainerhub-agent", "cgroup"); err != nil {
		t.Fatalf("rewriting our own file: %v", err)
	}
	if again := readFile(t, path); again != got {
		t.Fatalf("adding the same mount again changed the file:\n%s", again)
	}

	// Adding the network mount keeps the cgroup one, and the other way round.
	if err := writeOverride(path, "tainerhub-agent", "net"); err != nil {
		t.Fatal(err)
	}
	both := readFile(t, path)
	if !strings.Contains(both, "    volumes:\n"+cgroupLine+netLine) {
		t.Fatalf("override with both:\n%s", both)
	}
	os.Remove(path)
	writeOverride(path, "tainerhub-agent", "net")
	writeOverride(path, "tainerhub-agent", "cgroup")
	if b := readFile(t, path); b != both {
		t.Fatalf("net then cgroup:\n%s\nwant:\n%s", b, both)
	}
}

// The file TainerHub wrote before it could add the network mount is still
// ours: adding the network mount keeps its cgroup mount.
func TestWriteOverrideUpgradesLegacyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.override.yml")
	os.WriteFile(path, []byte(legacyCgroupOverride("agent")), 0o644)
	if err := writeOverride(path, "agent", "net"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); !strings.Contains(got, "  agent:\n    volumes:\n"+cgroupLine+netLine) {
		t.Fatalf("override:\n%s", got)
	}
}

// Never replace a file the user wrote, nor one of ours they edited.
func TestWriteOverrideLeavesOthersFiles(t *testing.T) {
	dir := t.TempDir()
	ours := renderOverride("agent", map[string]bool{"cgroup": true})
	for name, content := range map[string]string{
		"theirs":          "services:\n  web:\n    image: nginx\n",
		"marker but more": ours + "      - /srv/data:/data\n",
		"other service":   strings.Replace(ours, "  agent:", "  web:", 1),
		"edited comment":  strings.Replace(ours, "Safe to delete", "Do not delete", 1),
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".yml")
		os.WriteFile(path, []byte(content), 0o644)
		err := writeOverride(path, "agent", "net")
		if err == nil || !strings.Contains(err.Error(), "/proc:/host/proc:ro") {
			t.Errorf("%s: err = %v, want a refusal naming the line to add", name, err)
		}
		if got := readFile(t, path); got != content {
			t.Errorf("%s: the file changed:\n%s", name, got)
		}
	}
}

func TestComposeHelperArgs(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"--override", "/x", "--service", "a"},
		{"--override", "/x", "--service", "a", "up"},
		{"--override", "/x", "--service", "a", "--try-mount", "net", "--project", "p", "up"},
		// The old --mount KEY (write the override, run compose without it) is gone.
		{"--override", "/x", "--service", "a", "--mount", "net", "--", "up"},
		{"--override", "/x", "--service", "a", "--mount", "net", "--try-mount", "net", "--project", "p", "--", "up"},
		{"--override", "/x", "--service", "a", "--", "up"},                       // no --try-mount
		{"--override", "/x", "--service", "a", "--try-mount", "net", "--", "up"}, // no --project
		{"--override", "/x", "--service", "a", "--project", "p", "--", "up"},     // --project without --try-mount
		{"--override", "/x", "--override", "/y", "--service", "a", "--", "up"},
		{"--override", "/x", "--service", "a", "--pull", "always", "--", "up"},
	} {
		if err := ComposeHelper(args); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("%q: %v", args, err)
		}
	}
	// A valid command line with an unknown mount runs the plain update
	// without writing anything (the update never fails over the mount).
	path := filepath.Join(t.TempDir(), "compose.override.yml")
	f := fakeHelper{path: path}
	if err := composeHelper([]string{"--override", path, "--service", "agent", "--try-mount", "disk", "--project", "tainerhub-agent", "--", "up"}, f.env()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.execed, " ") != "up" || len(f.ran) != 0 || !strings.Contains(f.log.String(), "unknown mount") {
		t.Fatalf("exec %q, ran %q, log %q", f.execed, f.ran, f.log.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("wrote an override for an unknown mount")
	}
}

// fakeHelper records what the helper ran and fails where told to.
type fakeHelper struct {
	failConfig, failUp, unsteady bool
	ran                          [][]string // compose runs, then the exec
	execed                       []string
	fileAtUp                     string // the override as compose saw it
	log                          strings.Builder
	path                         string
}

func (f *fakeHelper) env() helperEnv {
	return helperEnv{
		compose: func(args []string) error {
			f.ran = append(f.ran, args)
			if args[len(args)-2] == "config" {
				if f.failConfig {
					return errors.New("exit status 15")
				}
				return nil
			}
			b, _ := os.ReadFile(f.path)
			f.fileAtUp = string(b)
			if f.failUp {
				return errors.New("exit status 1")
			}
			return nil
		},
		exec: func(args []string) error { f.execed = args; return nil },
		steady: func(project, service string) bool {
			return !f.unsteady && project == "tainerhub-agent" && service == "agent"
		},
		log: &f.log,
	}
}

func TestUpdateTriesNetMount(t *testing.T) {
	compose := []string{"--project-name", "tainerhub-agent", "--project-directory", "/opt/a", "--file", "/opt/a/compose.yml", "up", "--detach", "--pull", "always"}
	cgroupOnly := renderOverride("agent", map[string]bool{"cgroup": true})
	theirs := "services:\n  agent:\n    restart: always\n"
	for name, c := range map[string]struct {
		before   string // "" = no file
		fake     fakeHelper
		kept     bool   // the update ran with the mount, and it stays
		wantFile string // the file afterwards when not kept ("" = none)
	}{
		"added":                  {kept: true},
		"added to our cgroup":    {before: cgroupOnly, kept: true},
		"their file":             {before: theirs, wantFile: theirs},
		"config fails":           {fake: fakeHelper{failConfig: true}},
		"up fails":               {before: cgroupOnly, fake: fakeHelper{failUp: true}, wantFile: cgroupOnly},
		"agent doesn't stay up":  {fake: fakeHelper{unsteady: true}},
		"legacy file kept as is": {before: legacyCgroupOverride("agent"), fake: fakeHelper{unsteady: true}, wantFile: legacyCgroupOverride("agent")},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "compose.override.yml")
			if c.before != "" {
				os.WriteFile(path, []byte(c.before), 0o644)
			}
			f := c.fake
			f.path = path
			args := append([]string{"--override", path, "--service", "agent", "--try-mount", "net", "--project", "tainerhub-agent", "--"}, compose...)
			if err := composeHelper(args, f.env()); err != nil {
				t.Fatalf("the update failed: %v", err)
			}
			b, statErr := os.ReadFile(path)
			if c.kept {
				if f.execed != nil {
					t.Fatalf("ran compose again without the mount: %q", f.execed)
				}
				if !strings.Contains(string(b), netLine) || (c.before != "" && !strings.Contains(string(b), cgroupLine)) {
					t.Fatalf("override:\n%s", b)
				}
				up := f.ran[len(f.ran)-1]
				if strings.Join(up, " ") != strings.Join(compose[:6], " ")+" --file "+path+" up --detach --pull always" {
					t.Fatalf("up = %q", up)
				}
				return
			}
			// Without the mount: compose runs exactly as a plain update would.
			if strings.Join(f.execed, " ") != strings.Join(compose, " ") {
				t.Fatalf("exec = %q, want the plain update", f.execed)
			}
			if c.wantFile == "" {
				if !os.IsNotExist(statErr) {
					t.Fatalf("left an override behind:\n%s", b)
				}
			} else if string(b) != c.wantFile {
				t.Fatalf("override not restored:\n%s", b)
			}
			if !strings.Contains(f.log.String(), "updating without the net mount") {
				t.Fatalf("log: %q", f.log.String())
			}
			if c.before == theirs && len(f.ran) != 0 {
				t.Fatal("ran compose with the user's file changed")
			}
			if c.fake.failUp && !strings.Contains(f.fileAtUp, netLine) {
				t.Fatal("compose didn't see the mount")
			}
		})
	}
}

func TestComposeWithFile(t *testing.T) {
	with, check := composeWithFile([]string{"--project-name", "p", "--file", "/a/compose.yml", "up", "-d"}, "/a/compose.override.yml")
	if strings.Join(with, " ") != "--project-name p --file /a/compose.yml --file /a/compose.override.yml up -d" {
		t.Fatalf("with = %q", with)
	}
	if strings.Join(check, " ") != "--project-name p --file /a/compose.yml --file /a/compose.override.yml config --quiet" {
		t.Fatalf("check = %q", check)
	}
	// Already one of the project's files: not added twice.
	with, _ = composeWithFile([]string{"--file", "/a/compose.yml", "--file", "/a/compose.override.yml", "up"}, "/a/compose.override.yml")
	if strings.Join(with, " ") != "--file /a/compose.yml --file /a/compose.override.yml up" {
		t.Fatalf("with = %q", with)
	}
}

// A file TainerHub wrote with the older one-file network mount is still
// ours: adding the cgroup mount rewrites it with the current network line.
func TestWriteOverrideReplacesOldNetLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.override.yml")
	old := renderOverrideWith(oldAgentMounts, "agent", map[string]bool{"net": true})
	if !strings.Contains(old, "      - /proc/1/net/dev:/host/proc/net/dev:ro\n") {
		t.Fatalf("old file:\n%s", old)
	}
	os.WriteFile(path, []byte(old), 0o644)
	if err := writeOverride(path, "agent", "cgroup"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != renderOverride("agent", map[string]bool{"cgroup": true, "net": true}) {
		t.Fatalf("override:\n%s", got)
	}
}
