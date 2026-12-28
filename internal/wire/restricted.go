package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// Power users (see internal/api/owner.go) may write compose files, but a
// compose file can mount the host's filesystem, the Docker socket or run
// privileged containers, which is root on the host. So a stack a power user
// saved deploys "restricted": the agent resolves it with `compose config
// --format json --no-env-resolution` and CheckRestricted refuses anything
// that reaches beyond the stack's own containers, folder, volumes and
// networks. An admin saving the stack lifts the restriction: they approved
// what it does.
//
// The check is an allowlist: a setting it doesn't know is refused, so a new
// compose option can't open a hole until someone has looked at it.

// RestrictedRule is a short summary of the rules, for error messages and docs.
const RestrictedRule = "power users' stacks can't run privileged, add capabilities, use host namespaces or devices, mount the Docker socket or folders outside the stack's own folder, or use volumes and networks of other stacks"

// ResourceOwner looks up a Docker volume or network ("volume" or
// "network") by name: exists is false if there is none; project is its
// com.docker.compose.project label.
type ResourceOwner func(kind, name string) (project string, exists bool, err error)

// dockerDefaultCaps are the capabilities Docker gives every container;
// adding one of them changes nothing.
var dockerDefaultCaps = map[string]bool{
	"CHOWN": true, "DAC_OVERRIDE": true, "FSETID": true, "FOWNER": true, "MKNOD": true,
	"NET_RAW": true, "SETGID": true, "SETUID": true, "SETFCAP": true, "SETPCAP": true,
	"NET_BIND_SERVICE": true, "SYS_CHROOT": true, "KILL": true, "AUDIT_WRITE": true,
}

// restrictedServiceKeys are the service settings a power user's stack may
// use without further checks. Settings checked below are listed in
// checkedServiceKeys.
var restrictedServiceKeys = map[string]bool{
	"annotations": true, "attach": true, "blkio_config": true, "command": true, "container_name": true,
	"cpu_count": true, "cpu_percent": true, "cpu_period": true, "cpu_quota": true, "cpu_rt_period": true,
	"cpu_rt_runtime": true, "cpu_shares": true, "cpus": true, "cpuset": true, "depends_on": true,
	"deploy": true, "develop": true, "dns": true, "dns_opt": true, "dns_search": true, "domainname": true,
	"entrypoint": true, "environment": true, "expose": true, "extra_hosts": true, "gpus": true,
	"group_add": true, "healthcheck": true, "hostname": true, "image": true, "init": true, "labels": true,
	"links": true, "mac_address": true, "mem_limit": true, "mem_reservation": true,
	"mem_swappiness": true, "memswap_limit": true, "networks": true, "pids_limit": true, "platform": true, "ports": true, "profiles": true,
	"pull_policy": true, "read_only": true, "restart": true, "scale": true, "shm_size": true,
	"stdin_open": true, "stop_grace_period": true, "stop_signal": true, "storage_opt": true,
	"sysctls": true, "tmpfs": true, "tty": true, "ulimits": true, "user": true, "working_dir": true,
	"secrets": true, "configs": true, "cap_drop": true,
}

var checkedServiceKeys = map[string]bool{
	"privileged": true, "cap_add": true, "security_opt": true, "network_mode": true, "pid": true,
	"ipc": true, "uts": true, "userns_mode": true, "cgroup": true, "cgroup_parent": true, "devices": true,
	"device_cgroup_rules": true, "volumes": true, "volumes_from": true, "env_file": true,
	"label_file": true, "build": true, "runtime": true, "use_api_socket": true, "post_start": true,
	"pre_stop": true, "isolation": true, "logging": true, "oom_kill_disable": true, "oom_score_adj": true,
}

// RestrictedOptions is what the agent knows beyond the compose file.
type RestrictedOptions struct {
	// Owner, if not nil, checks that the volumes and networks the stack
	// would use are new or already this project's.
	Owner ResourceOwner
	// StackFiles are the stack's extra files, relative to its folder.
	StackFiles []string
	// ReadFile, if set, reads a file in the stack's folder (an absolute
	// path), for the Dockerfiles builds use.
	ReadFile func(path string) ([]byte, error)
	// Lstat and Readlink, if set (os.Lstat and os.Readlink), let the check
	// follow symlinks in the stack's folder the way the host does.
	Lstat    func(path string) (fs.FileInfo, error)
	Readlink func(path string) (string, error)
	// Writable maps host folders that containers can write (their
	// read-write bind mounts, stopped containers' too) to a container's
	// name.
	Writable map[string]string
	// Reads are other files compose reads, relative to the stack's folder
	// (see RestrictedIncludes).
	Reads []string
}

// CheckRestricted checks a resolved compose project (`compose config
// --format json --no-env-resolution`) for project, whose folder is dir,
// against the rules for power users' stacks. It returns every problem found
// (nil: it may deploy).
//
// Writable bind mounts are allowed inside the stack's folder, but nothing
// the host reads by path may sit inside one: a container can replace any
// folder below its mount with a symlink, and Docker (or compose, or the
// agent) would follow it to anywhere on the host the next time it mounts or
// reads that path. Container's mount roots themselves are safe: a container
// can't replace the folder it has mounted.
//
// Symlinks already in the stack's folder are followed (see resolve): the
// rules hold for where they lead, and one that leads out is refused.
func CheckRestricted(resolved []byte, project, dir string, opt RestrictedOptions) []string {
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(resolved, &cfg); err != nil {
		return []string{"couldn't read the resolved compose file: " + err.Error()}
	}
	c := restrictedCheck{project: project, dir: filepath.Clean(dir), owner: opt.Owner, readFile: opt.ReadFile, lstat: opt.Lstat, readlink: opt.Readlink}
	for k := range cfg {
		switch {
		case k == "name", k == "services", k == "volumes", k == "networks", k == "secrets", k == "configs", strings.HasPrefix(k, "x-"):
		default:
			c.bad("top-level %s isn't allowed", k)
		}
	}
	var services map[string]map[string]json.RawMessage
	_ = json.Unmarshal(cfg["services"], &services)
	names := make([]string, 0, len(services))
	for n := range services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c.service(n, services[n], services)
	}
	c.topVolumes(cfg["volumes"])
	c.topNetworks(cfg["networks"])
	c.topFiles("secrets", cfg["secrets"])
	c.topFiles("configs", cfg["configs"])
	c.overlaps(opt)
	return c.problems
}

type restrictedCheck struct {
	project, dir string
	owner        ResourceOwner
	readFile     func(string) ([]byte, error)
	lstat        func(string) (fs.FileInfo, error)
	readlink     func(string) (string, error)
	problems     []string
	// binds and files are paths in the stack's folder that something
	// other than a container follows: bind sources (Docker, at every
	// start) and files compose or Docker read (env and label files,
	// secrets, configs, build contexts and Dockerfiles).
	binds, files []pathUse
	// zones are folders in the stack's folder that a container can write.
	zones []pathUse
}

// pathUse is an absolute path and what uses it, for messages.
type pathUse struct{ path, what string }

// abs makes a compose path absolute (relative ones are to the stack's folder).
func (c *restrictedCheck) abs(p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.dir, p)
	}
	return filepath.Clean(p)
}

// show writes a path in the stack's folder as ./rel.
func (c *restrictedCheck) show(p string) string {
	if rel, err := filepath.Rel(c.dir, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if rel == "." {
			return "the stack's folder"
		}
		return "./" + filepath.ToSlash(rel)
	}
	return p
}

// within reports whether p is strictly inside folder.
func within(p, folder string) bool {
	return strings.HasPrefix(p, folder+string(filepath.Separator))
}

// tainerHubFile reports whether rel (relative to the stack's folder) is or
// is under a file TainerHub itself writes there: the compose file, .env and
// its .tainerhub-* files. A container that can write them could change what
// the next start runs without the check seeing it.
func tainerHubFile(rel string) bool {
	first := strings.SplitN(filepath.ToSlash(rel), "/", 2)[0]
	return first == "compose.yaml" || first == ".env" || strings.HasPrefix(first, ".tainerhub")
}

// overlaps refuses paths the host follows that sit inside a folder a
// container can write: this stack's writable binds, and those of containers
// already on the host (an old one keeps writing until it is replaced, and a
// stopped one can be started again).
func (c *restrictedCheck) overlaps(opt RestrictedOptions) {
	zones := append([]pathUse(nil), c.zones...)
	existing := make([]string, 0, len(opt.Writable))
	for src := range opt.Writable {
		existing = append(existing, src)
	}
	sort.Strings(existing)
	for _, src := range existing {
		if p := filepath.Clean(src); c.inDir(p) {
			zones = append(zones, pathUse{p, "container " + opt.Writable[src]})
			if real, _, err := c.resolve(p); err == nil && real != p {
				zones = append(zones, pathUse{real, "container " + opt.Writable[src]})
			}
		}
	}
	for _, f := range opt.StackFiles {
		c.file(c.abs(filepath.FromSlash(f)), "stack file")
	}
	for _, f := range opt.Reads {
		c.file(c.abs(filepath.FromSlash(f)), "file compose reads")
	}
	for _, z := range zones {
		for _, b := range c.binds {
			if within(b.path, z.path) {
				c.bad("%s: bind mount %s is inside %s, which %s can write. Mount %s itself, or move it out of that folder",
					b.what, c.show(b.path), c.show(z.path), z.what, c.show(z.path))
			}
		}
		for _, f := range c.files {
			if f.path == z.path || within(f.path, z.path) {
				c.bad("%s %s is inside %s, which %s can write. Move it out of that folder",
					f.what, c.show(f.path), c.show(z.path), z.what)
			}
		}
	}
}

// resolve follows the symlinks in p below the stack's folder, one part at a
// time, as the host will. It returns where p leads and the links on the way,
// or an error when a link leads out of the folder. It never needs a link's
// target to exist: the agent sees only part of the host's files, so a link
// that looks broken from here may well lead somewhere for Docker. A part
// that doesn't exist yet is taken as it is written.
func (c *restrictedCheck) resolve(p string) (real string, links []string, err error) {
	if c.lstat == nil || c.readlink == nil || !within(p, c.dir) {
		return p, nil, nil
	}
	const sep = string(filepath.Separator)
	cur, rest := c.dir, strings.Split(strings.TrimPrefix(p, c.dir+sep), sep)
	for len(rest) > 0 {
		part := rest[0]
		rest = rest[1:]
		if part == "" || part == "." {
			continue
		}
		next := filepath.Join(cur, part) // takes ".." up from cur, which has no links left
		if !c.inDir(next) {
			return "", links, fmt.Errorf("goes through the symbolic link %s, which leads outside the stack's folder", c.show(links[len(links)-1]))
		}
		st, err := c.lstat(next)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			cur = next
			continue
		case err != nil:
			return "", links, fmt.Errorf("couldn't be checked for symbolic links: %w", err)
		case st.Mode()&fs.ModeSymlink == 0:
			cur = next
			continue
		}
		links = append(links, next)
		if len(links) > 40 { // the kernel gives up here too
			return "", links, errors.New("goes through too many symbolic links")
		}
		target, err := c.readlink(next)
		if err != nil {
			return "", links, fmt.Errorf("couldn't be checked for symbolic links: %w", err)
		}
		if filepath.IsAbs(target) {
			below, ok := strings.CutPrefix(target, c.dir+sep)
			if !ok && target != c.dir {
				return "", links, fmt.Errorf("goes through the symbolic link %s, which leads outside the stack's folder", c.show(next))
			}
			if !ok {
				below = ""
			}
			cur, target = c.dir, below
		}
		rest = append(strings.Split(target, sep), rest...)
	}
	return cur, links, nil
}

// uses lists p, the links on its way and where it leads, for overlaps:
// none of them may sit in a folder a container can write.
func uses(p, real string, links []string, what string) []pathUse {
	out := []pathUse{{p, what}}
	for _, q := range append(links, real) {
		if q != p {
			out = append(out, pathUse{q, what})
		}
	}
	return out
}

// file notes a file or folder compose or Docker reads. It returns where p
// leads, or "" when that isn't allowed.
func (c *restrictedCheck) file(p, what string) string {
	real, links, err := c.resolve(p)
	if err != nil {
		c.bad("%s %s %v", what, c.show(p), err)
		return ""
	}
	c.files = append(c.files, uses(p, real, links, what)...)
	return real
}

func (c *restrictedCheck) bad(format string, args ...any) {
	c.problems = append(c.problems, fmt.Sprintf(format, args...))
}

// inDir reports whether path p is the stack folder or inside it.
func (c *restrictedCheck) inDir(p string) bool {
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.dir, p)
	}
	p = filepath.Clean(p)
	return p == c.dir || strings.HasPrefix(p, c.dir+string(filepath.Separator))
}

func str(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func isTrue(raw json.RawMessage) bool {
	var b bool
	_ = json.Unmarshal(raw, &b)
	return b
}

func strList(raw json.RawMessage) []string {
	var l []string
	_ = json.Unmarshal(raw, &l)
	return l
}

func empty(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null" || s == "[]" || s == "{}" || s == `""` || s == "false" || s == "0"
}

func (c *restrictedCheck) service(name string, svc map[string]json.RawMessage, all map[string]map[string]json.RawMessage) {
	where := "service " + name
	sibling := func(ref, prefix string) bool { // "service:x" with x in this file
		x, ok := strings.CutPrefix(ref, prefix)
		_, known := all[x]
		return ok && known
	}
	keys := make([]string, 0, len(svc))
	for k := range svc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := svc[k]
		if strings.HasPrefix(k, "x-") || restrictedServiceKeys[k] {
			continue
		}
		if !checkedServiceKeys[k] {
			if !empty(v) {
				c.bad("%s: %s isn't allowed", where, k)
			}
			continue
		}
		switch k {
		case "privileged":
			if isTrue(v) {
				c.bad("%s: privileged isn't allowed", where)
			}
		case "use_api_socket":
			if isTrue(v) {
				c.bad("%s: use_api_socket (the Docker socket) isn't allowed", where)
			}
		case "cap_add":
			for _, cp := range strList(v) {
				cp = strings.TrimPrefix(strings.ToUpper(cp), "CAP_")
				if !dockerDefaultCaps[cp] {
					c.bad("%s: cap_add %s isn't allowed", where, cp)
				}
			}
		case "security_opt":
			for _, o := range strList(v) {
				switch strings.ReplaceAll(o, "=", ":") {
				case "no-new-privileges", "no-new-privileges:true":
				default:
					c.bad("%s: security_opt %s isn't allowed", where, o)
				}
			}
		case "network_mode":
			m := str(v)
			if m != "" && m != "bridge" && m != "none" && !sibling(m, "service:") {
				c.bad("%s: network_mode %s isn't allowed", where, m)
			}
		case "ipc":
			m := str(v)
			if m != "" && m != "private" && m != "shareable" && m != "none" && !sibling(m, "service:") {
				c.bad("%s: ipc %s isn't allowed", where, m)
			}
		case "cgroup":
			if m := str(v); m != "" && m != "private" {
				c.bad("%s: cgroup %s isn't allowed", where, m)
			}
		case "isolation":
			if m := str(v); m != "" && m != "default" {
				c.bad("%s: isolation %s isn't allowed", where, m)
			}
		case "runtime":
			if m := str(v); m != "" && m != "runc" && m != "nvidia" {
				c.bad("%s: runtime %s isn't allowed", where, m)
			}
		case "pid", "uts", "userns_mode", "cgroup_parent", "devices", "device_cgroup_rules":
			if !empty(v) {
				c.bad("%s: %s isn't allowed", where, k)
			}
		case "volumes_from":
			for _, f := range strList(v) {
				src := strings.SplitN(f, ":", 2)[0]
				if strings.HasPrefix(f, "container:") || all[src] == nil {
					c.bad("%s: volumes_from %s isn't allowed (only services of this stack)", where, f)
				}
			}
		case "env_file":
			var files []struct {
				Path string `json:"path"`
			}
			_ = json.Unmarshal(v, &files)
			for _, f := range files {
				if !c.inDir(f.Path) {
					c.bad("%s: env_file %s is outside the stack's folder", where, f.Path)
				} else {
					c.file(c.abs(f.Path), where+": env_file")
				}
			}
		case "label_file":
			for _, f := range strList(v) {
				if !c.inDir(f) {
					c.bad("%s: label_file %s is outside the stack's folder", where, f)
				} else {
					c.file(c.abs(f), where+": label_file")
				}
			}
		case "post_start", "pre_stop":
			var hooks []map[string]json.RawMessage
			_ = json.Unmarshal(v, &hooks)
			for _, h := range hooks {
				if isTrue(h["privileged"]) {
					c.bad("%s: a privileged %s hook isn't allowed", where, k)
				}
			}
		case "logging":
			// Docker dials syslog, gelf, fluentd and the like from the
			// host's network, not the container's.
			var l struct {
				Driver string `json:"driver"`
			}
			_ = json.Unmarshal(v, &l)
			switch l.Driver {
			case "", "json-file", "local", "none":
			default:
				c.bad("%s: logging driver %s isn't allowed (use json-file or local)", where, l.Driver)
			}
		case "oom_kill_disable":
			if isTrue(v) {
				c.bad("%s: oom_kill_disable isn't allowed", where)
			}
		case "oom_score_adj":
			var n int
			if json.Unmarshal(v, &n) == nil && n < 0 {
				c.bad("%s: a negative oom_score_adj isn't allowed (it shields the container from the out-of-memory killer)", where)
			}
		case "volumes":
			c.mounts(where, v)
		case "build":
			c.build(where, v)
			c.builtImage(where, name, str(svc["image"]))
		}
	}
	if img := str(svc["image"]); IsRollbackTag(img) {
		// TainerHub's rollback copies of other stacks' images; a container
		// running one may also show another image's name.
		c.bad("%s: image %s is TainerHub's own", where, img)
	}
	var labels map[string]string
	_ = json.Unmarshal(svc["labels"], &labels)
	for l := range labels {
		if strings.HasPrefix(l, "com.docker.compose.") || strings.HasPrefix(l, "tainerhub.") {
			c.bad("%s: label %s is reserved", where, l)
		}
	}
}

func (c *restrictedCheck) mounts(where string, raw json.RawMessage) {
	// where is "service <name>"
	var ms []struct {
		Type     string `json:"type"`
		Source   string `json:"source"`
		Target   string `json:"target"`
		ReadOnly bool   `json:"read_only"`
	}
	_ = json.Unmarshal(raw, &ms)
	for _, m := range ms {
		switch m.Type {
		case "volume", "tmpfs", "image":
		case "bind":
			src := c.abs(m.Source)
			real, links, err := c.resolve(src)
			rel, _ := filepath.Rel(c.dir, real)
			switch {
			case err != nil:
				c.bad("%s: bind mount %s %v", where, c.show(src), err)
			case !c.inDir(m.Source):
				c.bad("%s: bind mount %s is outside the stack's folder. Use a folder inside it, such as ./data, or a named volume", where, m.Source)
			case m.ReadOnly:
				c.binds = append(c.binds, uses(src, real, links, where)...)
			case rel == ".":
				c.bad("%s: the whole stack folder can't be mounted writable (it holds the compose file). Mount a folder inside it, such as ./data", where)
			case tainerHubFile(rel):
				c.bad("%s: %s is TainerHub's own file and can't be mounted writable", where, c.show(src))
			default:
				c.binds = append(c.binds, uses(src, real, links, where)...)
				c.zones = append(c.zones, pathUse{real, where})
			}
		default:
			c.bad("%s: %s mounts aren't allowed", where, m.Type)
		}
	}
}

func (c *restrictedCheck) build(where string, raw json.RawMessage) {
	var b map[string]json.RawMessage
	if json.Unmarshal(raw, &b) != nil {
		c.bad("%s: build isn't readable", where)
		return
	}
	if ctx := str(b["context"]); ctx != "" && !remoteContext(ctx) && c.inDir(ctx) {
		realCtx := c.file(c.abs(ctx), where+": build context")
		f := str(b["dockerfile"])
		if f == "" {
			f = "Dockerfile"
		}
		if !filepath.IsAbs(f) {
			if realCtx == "" {
				realCtx = c.abs(ctx) // refused above
			}
			f = filepath.Join(realCtx, f)
		}
		f = c.file(filepath.Clean(f), where+": dockerfile")
		if f != "" && c.readFile != nil && c.inDir(f) && str(b["dockerfile_inline"]) == "" {
			if content, err := c.readFile(f); err == nil {
				c.dockerfile(where+": dockerfile", string(content))
			}
		}
	}
	if inline := str(b["dockerfile_inline"]); inline != "" {
		c.dockerfile(where+": dockerfile_inline", inline)
	}
	for k, v := range b {
		switch k {
		case "context":
			ctx := str(v)
			if remoteContext(ctx) {
				// The daemon fetches it from the host's network, which
				// reaches services only the host can.
				c.bad("%s: a remote build context (%s) isn't allowed. Add the files to the stack instead", where, ctx)
				continue
			}
			if !c.inDir(ctx) {
				c.bad("%s: build context %s is outside the stack's folder", where, ctx)
			}
		case "dockerfile":
			if f := str(v); filepath.IsAbs(f) && !c.inDir(f) {
				c.bad("%s: dockerfile %s is outside the stack's folder", where, f)
			}
		case "network":
			if m := str(v); m != "" && m != "default" && m != "bridge" && m != "none" {
				c.bad("%s: build network %s isn't allowed", where, m)
			}
		case "tags":
			if !empty(v) {
				// Extra names for the image: they would replace an
				// image other stacks (or the agent) run by that name.
				c.bad("%s: build tags aren't allowed. Name the image with image: %s", where, BuiltImagePrefix(c.project)+"…")
			}
		case "args", "dockerfile_inline", "labels", "target", "platforms", "pull", "no_cache",
			"shm_size", "ulimits", "extra_hosts", "isolation", "secrets", "provenance", "sbom":
		default:
			if !empty(v) {
				// ssh (the agent's SSH keys), entitlements, privileged,
				// additional_contexts and cache_from/cache_to (local paths).
				c.bad("%s: build %s isn't allowed", where, k)
			}
		}
	}
}

// remoteContext reports whether a build context is fetched (a URL or Git
// repository) rather than read from a folder.
func remoteContext(ctx string) bool {
	return strings.Contains(ctx, "://") || strings.HasPrefix(ctx, "git@") || strings.HasPrefix(ctx, "github.com/")
}

// dockerfile refuses what makes a build fetch from the host's network: ADD
// of a URL or Git repository (BuildKit fetches those itself, from the
// host's network namespace) and a # syntax= frontend other than Docker's
// own (a frontend can make the same fetches).
func (c *restrictedCheck) dockerfile(where, content string) {
	lines := strings.Split(strings.ReplaceAll(content, "\\\n", " "), "\n")
	directives := true // parser directives (# key=value) come before anything else
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			if directives {
				k, v, ok := strings.Cut(strings.TrimSpace(t[1:]), "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "syntax") {
					if v = strings.TrimSpace(v); !officialFrontend(v) {
						c.bad("%s: the build frontend %s isn't allowed (only docker/dockerfile)", where, v)
					}
				} else if !ok {
					directives = false
				}
			}
			continue
		}
		if t != "" {
			directives = false
		}
		fields := strings.Fields(t)
		if len(fields) < 2 || !strings.EqualFold(fields[0], "ADD") {
			continue
		}
		for _, f := range fields[1:] {
			if strings.HasPrefix(f, "--") {
				continue
			}
			f = strings.Trim(f, `"[],`)
			if strings.Contains(f, "://") || strings.HasPrefix(f, "git@") {
				c.bad("%s: ADD %s isn't allowed (the build fetches it from the host's network). Download it in a RUN step, or add the file to the stack", where, f)
			}
		}
	}
}

func officialFrontend(ref string) bool {
	ref = strings.TrimPrefix(ref, "docker.io/")
	return ref == "docker/dockerfile" || strings.HasPrefix(ref, "docker/dockerfile:") || strings.HasPrefix(ref, "docker/dockerfile@")
}

// BuiltImagePrefix is how the image a power user's stack builds may be
// named (image: next to build:). Docker keeps images by name host-wide, so
// building an image under a name something else runs (the agent's own
// image, or an admin's stack's) would replace what that runs next. The
// .local host is never a public registry, and the project name keeps
// stacks apart.
func BuiltImagePrefix(project string) string {
	return "tainerhub.local/" + project + "/"
}

// builtImage checks the image name of a service that builds: none (compose
// then names it <project>-<service>) or one under BuiltImagePrefix.
func (c *restrictedCheck) builtImage(where, service, image string) {
	if image == "" {
		return
	}
	prefix := BuiltImagePrefix(c.project)
	rest, ok := strings.CutPrefix(image, prefix)
	if !ok || rest == "" || strings.Contains(rest, "@") || strings.HasPrefix(rest, ":") {
		c.bad("%s: a service that builds can't name its image %s: leave image: out, or use a name starting with %s (such as %s%s)",
			where, image, prefix, prefix, service)
	}
}

func (c *restrictedCheck) topVolumes(raw json.RawMessage) {
	var vs map[string]map[string]json.RawMessage
	_ = json.Unmarshal(raw, &vs)
	for key, v := range vs {
		name := str(v["name"])
		where := "volume " + key
		if isTrue(v["external"]) {
			c.bad("%s: external volumes aren't allowed", where)
			continue
		}
		if d := str(v["driver"]); d != "" && d != "local" {
			c.bad("%s: driver %s isn't allowed", where, d)
		}
		if !empty(v["driver_opts"]) {
			// The local driver with o=bind mounts any host folder.
			c.bad("%s: driver_opts aren't allowed", where)
		}
		c.ownName("volume", where, key, name)
	}
}

func (c *restrictedCheck) topNetworks(raw json.RawMessage) {
	var ns map[string]map[string]json.RawMessage
	_ = json.Unmarshal(raw, &ns)
	for key, n := range ns {
		name := str(n["name"])
		where := "network " + key
		if isTrue(n["external"]) {
			c.bad("%s: external networks aren't allowed (they reach other stacks' containers)", where)
			continue
		}
		if d := str(n["driver"]); d != "" && d != "bridge" {
			c.bad("%s: driver %s isn't allowed", where, d)
		}
		if !empty(n["driver_opts"]) {
			c.bad("%s: driver_opts aren't allowed", where)
		}
		c.ownName("network", where, key, name)
	}
}

// ownName checks a volume or network carries the name compose gives it by
// default (project_key), and isn't another project's already.
func (c *restrictedCheck) ownName(kind, where, key, name string) {
	if name != "" && name != c.project+"_"+key {
		c.bad("%s: a custom name (%s) isn't allowed", where, name)
		return
	}
	if name == "" {
		name = c.project + "_" + key
	}
	if c.owner == nil {
		return
	}
	project, exists, err := c.owner(kind, name)
	switch {
	case err != nil:
		c.bad("%s: couldn't check who %s belongs to: %v", where, name, err)
	case exists && project != c.project:
		c.bad("%s: %s %s already exists and belongs to %s", where, kind, name, orNone(project))
	}
}

func orNone(p string) string {
	if p == "" {
		return "no stack"
	}
	return "another stack"
}

func (c *restrictedCheck) topFiles(kind string, raw json.RawMessage) {
	var fs map[string]map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fs)
	for key, f := range fs {
		where := strings.TrimSuffix(kind, "s") + " " + key
		switch {
		case isTrue(f["external"]):
			c.bad("%s: external %s aren't allowed", where, kind)
		case !empty(f["environment"]):
			c.bad("%s: environment isn't allowed", where)
		case !empty(f["file"]) && !c.inDir(str(f["file"])):
			c.bad("%s: file %s is outside the stack's folder", where, str(f["file"]))
		case !empty(f["file"]):
			c.file(c.abs(str(f["file"])), where+": file")
		}
	}
}
