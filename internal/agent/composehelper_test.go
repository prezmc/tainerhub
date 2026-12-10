package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	cgroupLine = "      - /sys/fs/cgroup:/host/sys/fs/cgroup:ro\n"
	netLine    = "      - /proc/1/net/dev:/host/proc/net/dev:ro\n"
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
		if err == nil || !strings.Contains(err.Error(), "/proc/1/net/dev:/host/proc/net/dev:ro") {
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
		{"--override", "/x", "--service", "a", "--mount", "net", "up"},
		{"--service", "a", "--override", "/x", "--"},
	} {
		if err := ComposeHelper(args); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("%q: %v", args, err)
		}
	}
	// A valid command line gets as far as writing the file (and would then
	// run compose, which isn't here): an unknown mount stops it first.
	path := filepath.Join(t.TempDir(), "compose.override.yml")
	if err := ComposeHelper([]string{"--override", path, "--service", "a", "--mount", "disk", "--", "up"}); err == nil || err.Error() != "unknown mount" {
		t.Fatalf("unknown mount: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("wrote an override for an unknown mount")
	}
}
