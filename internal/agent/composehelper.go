package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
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
	{"net", "/proc:/host/proc:ro",
		"the host's network byte counters (in /proc/1/net/dev), for the Hosts page's network figures"},
}

// oldAgentMounts is agentMounts as TainerHub 0.1 (PR #21) wrote them, with
// the network counters bound on their own (current runc refuses that on
// most servers). A file of ours with it is still ours; rewriting it uses
// the current line.
var oldAgentMounts = []agentMount{
	agentMounts[0],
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
	return renderOverrideWith(agentMounts, service, keys)
}

func renderOverrideWith(mounts []agentMount, service string, keys map[string]bool) string {
	var why, vols strings.Builder
	for _, m := range mounts {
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
		for _, m := range append(agentMounts, oldAgentMounts...) {
			if m.spec == spec {
				keys[m.key] = true
			}
		}
	}
	// Exactly what we'd write for those mounts (now or before), or it was changed.
	ok = content == renderOverride(service, keys) || content == renderOverrideWith(oldAgentMounts, service, keys)
	return keys, ok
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

// ComposeHelper runs in the short-lived updater container, then becomes
// docker compose:
//
//	tainerhub-agent compose-helper --override PATH --service NAME [--mount KEY] -- <compose args>
//
// writes the override with mount KEY (cgroup without --mount, which is all
// it did before there were others) and fails if it can't: the admin asked
// for that mount.
//
//	tainerhub-agent compose-helper --override PATH --service NAME --try-mount KEY --project P -- <compose args>
//
// is an agent update that also tries to add mount KEY. The update never
// fails because of it: when the override can't be written (a file the user
// wrote is there), the merged files don't check out, compose fails with it,
// or the agent doesn't stay up with it, the override goes back to what it
// was and compose runs as it would have without it.
func ComposeHelper(args []string) error {
	return composeHelper(args, realHelperEnv())
}

// helperEnv is what the helper does outside itself (fakes in tests).
type helperEnv struct {
	compose func(args []string) error          // runs docker compose and waits
	exec    func(args []string) error          // becomes docker compose
	steady  func(project, service string) bool // the agent's container is up and stays up
	log     io.Writer
}

type helperArgs struct {
	override, service, mount, project string
	try                               bool
	compose                           []string
}

func parseHelperArgs(args []string) (helperArgs, error) {
	usage := errors.New("usage: compose-helper --override PATH --service NAME [--mount KEY | --try-mount KEY --project NAME] -- COMPOSE ARGS")
	h := helperArgs{mount: "cgroup"}
	seen := map[string]bool{}
	for len(args) > 0 && args[0] != "--" {
		if len(args) < 2 || seen[args[0]] {
			return h, usage
		}
		seen[args[0]] = true
		switch v := args[1]; args[0] {
		case "--override":
			h.override = v
		case "--service":
			h.service = v
		case "--mount":
			h.mount = v
		case "--try-mount":
			h.mount, h.try = v, true
		case "--project":
			h.project = v
		default:
			return h, usage
		}
		args = args[2:]
	}
	if len(args) == 0 || h.override == "" || h.service == "" || (seen["--mount"] && h.try) || h.try != (h.project != "") {
		return h, usage
	}
	h.compose = args[1:]
	return h, nil
}

func composeHelper(args []string, env helperEnv) error {
	h, err := parseHelperArgs(args)
	if err != nil {
		return err
	}
	if !h.try {
		if err := writeOverride(h.override, h.service, h.mount); err != nil {
			return err
		}
		return env.exec(h.compose)
	}
	prev, readErr := os.ReadFile(h.override)
	existed := readErr == nil
	if err := writeOverride(h.override, h.service, h.mount); err != nil {
		fmt.Fprintf(env.log, "updating without the %s mount: %v\n", h.mount, err)
		return env.exec(h.compose)
	}
	restore := func(why string) {
		fmt.Fprintf(env.log, "updating without the %s mount: %s\n", h.mount, why)
		if existed {
			_ = os.WriteFile(h.override, prev, 0o644)
		} else {
			_ = os.Remove(h.override)
		}
	}
	with, check := composeWithFile(h.compose, h.override)
	if err := env.compose(check); err != nil {
		restore(fmt.Sprintf("compose files don't check out with it: %v", err))
		return env.exec(h.compose)
	}
	if err := env.compose(with); err != nil {
		restore(fmt.Sprintf("compose failed with it: %v", err))
		return env.exec(h.compose)
	}
	if !env.steady(h.project, h.service) {
		restore("the agent didn't stay up with it")
		return env.exec(h.compose)
	}
	return nil
}

// composeWithFile adds `--file override` to compose's global flags (unless
// it's there) before the command, and gives `config --quiet` with the same
// flags, which checks the merged files.
func composeWithFile(args []string, override string) (with, check []string) {
	cmd := len(args)
	has := false
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "--") {
			cmd = i
			break
		}
		if args[i] == "--file" && i+1 < len(args) && args[i+1] == override {
			has = true
		}
		i++ // every global flag the agent passes takes a value
	}
	global := append([]string{}, args[:cmd]...)
	if !has {
		global = append(global, "--file", override)
	}
	with = append(append([]string{}, global...), args[cmd:]...)
	check = append(append([]string{}, global...), "config", "--quiet")
	return with, check
}

const composeBin = "/usr/local/bin/docker-compose"

func realHelperEnv() helperEnv {
	return helperEnv{
		compose: func(args []string) error {
			c := exec.Command(composeBin, args...)
			c.Stdout, c.Stderr = os.Stdout, os.Stderr
			return c.Run()
		},
		exec: func(args []string) error {
			return syscall.Exec(composeBin, append([]string{composeBin}, args...), os.Environ())
		},
		steady: func(project, service string) bool {
			return containerSteady(project, service, 10*time.Second, 60*time.Second)
		},
		log: os.Stderr,
	}
}

// containerSteady waits for the compose service's container to be running
// for hold in a row (not restarting, not exited), up to limit, asking the
// Docker socket the helper is given.
func containerSteady(project, service string, hold, limit time.Duration) bool {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", "/var/run/docker.sock")
		},
	}}
	filters, _ := json.Marshal(map[string][]string{"label": {
		"com.docker.compose.project=" + project, "com.docker.compose.service=" + service}})
	u := "http://docker/containers/json?all=1&filters=" + url.QueryEscape(string(filters))
	var since time.Time
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(2 * time.Second) {
		var cs []struct{ State string }
		resp, err := client.Get(u)
		if err == nil {
			err = json.NewDecoder(resp.Body).Decode(&cs)
			resp.Body.Close()
		}
		if err != nil || len(cs) == 0 || cs[0].State != "running" {
			since = time.Time{}
			continue
		}
		if since.IsZero() {
			since = time.Now()
		}
		if time.Since(since) >= hold {
			return true
		}
	}
	return false
}
