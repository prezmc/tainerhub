package agent

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"
)

var serviceNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func validServiceName(s string) bool { return serviceNameRe.MatchString(s) }

// overrideMarker starts every compose.override.yml TainerHub writes, so it
// only ever replaces its own file.
const overrideMarker = "# Added by TainerHub"

// agentMount is a read-only host path the agent can be given from the
// Hosts page, by adding it to the agent's service in compose.override.yml.
type agentMount struct {
	key  string // what the hub asks for (compose-helper --mount KEY)
	spec string // the compose volume line
	why  string // a comment line in the override
}

// agentMounts are the mounts TainerHub adds, in the order the override
// lists them. The new compose files have both already.
var agentMounts = []agentMount{
	{"cgroup", "/sys/fs/cgroup:/host/sys/fs/cgroup:ro",
		"container CPU and memory from the kernel, which costs the server far less than asking Docker"},
	{"net", "/proc/1/net/dev:/host/proc/net/dev:ro",
		"the host's network byte counters, for the Hosts page's network figures"},
}

func mountByKey(key string) (agentMount, bool) {
	for _, m := range agentMounts {
		if m.key == key {
			return m, true
		}
	}
	return agentMount{}, false
}

// renderOverride is TainerHub's compose.override.yml giving the agent's
// service the mounts in keys. Compose merges a service's volumes from all
// files, so the rest of the user's compose file stays as it is.
func renderOverride(service string, keys map[string]bool) string {
	var why, vols strings.Builder
	for _, m := range agentMounts {
		if keys[m.key] {
			fmt.Fprintf(&why, "#   %s: %s.\n", strings.SplitN(m.spec, ":", 2)[0], m.why)
			fmt.Fprintf(&vols, "      - %s\n", m.spec)
		}
	}
	return overrideMarker + ` (Hosts page). Read-only mounts for the agent:
` + why.String() + `# Safe to delete: the agent then does without them. TainerHub only rewrites
# this file while its first line is as above; edit it and it's yours.
services:
  ` + service + `:
    volumes:
` + vols.String()
}

// legacyCgroupOverride is the file TainerHub wrote before it could add more
// than the cgroup mount, so adding another keeps the cgroup one.
func legacyCgroupOverride(service string) string {
	return overrideMarker + ` (Hosts page > Lighter stats).
# Lets the agent read container CPU and memory from the kernel, read-only,
# which costs the server far less than asking Docker. Safe to delete: the
# agent then asks Docker again.
services:
  ` + service + `:
    volumes:
      - /sys/fs/cgroup:/host/sys/fs/cgroup:ro
`
}

// ownOverrideMounts reads which mounts a compose.override.yml TainerHub
// wrote holds. ok is false when the file is anything else: the user's own,
// or one of ours edited by hand (whatever was added would be lost).
func ownOverrideMounts(content, service string) (keys map[string]bool, ok bool) {
	if !strings.HasPrefix(content, overrideMarker) {
		return nil, false
	}
	if content == legacyCgroupOverride(service) {
		return map[string]bool{"cgroup": true}, true
	}
	keys = map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		spec, isItem := strings.CutPrefix(line, "      - ")
		if !isItem {
			continue
		}
		for _, m := range agentMounts {
			if m.spec == spec {
				keys[m.key] = true
			}
		}
	}
	// Exactly what we'd write for those mounts, or it was changed.
	return keys, content == renderOverride(service, keys)
}

// writeOverride adds the mount named key to TainerHub's compose.override.yml
// at path, keeping the mounts it already gives. It never replaces a file
// the user wrote (or one of ours they edited).
func writeOverride(path, service, key string) error {
	if !validServiceName(service) {
		return errors.New("invalid service name")
	}
	m, known := mountByKey(key)
	if !known {
		return errors.New("unknown mount")
	}
	keys := map[string]bool{}
	if b, err := os.ReadFile(path); err == nil {
		own, ok := ownOverrideMounts(string(b), service)
		if !ok {
			return fmt.Errorf("%s already exists and wasn't written by TainerHub (or was edited); add this line under the agent's volumes yourself: - %s", path, m.spec)
		}
		keys = own
	} else if !os.IsNotExist(err) {
		return err
	}
	keys[key] = true
	return os.WriteFile(path, []byte(renderOverride(service, keys)), 0o644)
}

// ComposeHelper runs as `tainerhub-agent compose-helper --override PATH
// --service NAME [--mount cgroup|net] -- <compose args>` in the short-lived
// updater container: it writes the override, then becomes docker compose.
// Without --mount it adds the cgroup mount (what it did before there were
// others).
func ComposeHelper(args []string) error {
	const usage = "usage: compose-helper --override PATH --service NAME [--mount KEY] -- COMPOSE ARGS"
	if len(args) < 5 || args[0] != "--override" || args[2] != "--service" {
		return errors.New(usage)
	}
	path, service, key, rest := args[1], args[3], "cgroup", args[4:]
	if len(rest) >= 2 && rest[0] == "--mount" {
		key, rest = rest[1], rest[2:]
	}
	if len(rest) == 0 || rest[0] != "--" {
		return errors.New(usage)
	}
	if err := writeOverride(path, service, key); err != nil {
		return err
	}
	bin := "/usr/local/bin/docker-compose"
	return syscall.Exec(bin, append([]string{bin}, rest[1:]...), os.Environ())
}
