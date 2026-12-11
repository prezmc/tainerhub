package wire

import (
	"errors"
	"strings"
	"testing"
)

const dir = "/opt/tainerhub/stacks/demo"

func check(t *testing.T, resolved string, owner ResourceOwner) []string {
	t.Helper()
	return CheckRestricted([]byte(resolved), "demo", dir, RestrictedOptions{Owner: owner})
}

func TestRestrictedAllowsOrdinaryStack(t *testing.T) {
	ok := `{
	  "name": "demo",
	  "networks": {"default": {"name": "demo_default", "ipam": {}}},
	  "volumes": {"data": {"name": "demo_data"}},
	  "secrets": {"s1": {"name": "demo_s1", "file": "/opt/tainerhub/stacks/demo/s1.txt"}},
	  "x-note": {"anything": true},
	  "services": {
	    "web": {
	      "image": "tainerhub.local/demo/web:1", "command": null, "entrypoint": null, "restart": "unless-stopped",
	      "ports": [{"target": 80, "published": "8080", "protocol": "tcp", "mode": "ingress"}],
	      "environment": {"TZ": "UTC"},
	      "env_file": [{"path": "/opt/tainerhub/stacks/demo/app.env", "required": true}],
	      "cap_add": ["NET_BIND_SERVICE", "CAP_CHOWN"], "cap_drop": ["ALL"],
	      "security_opt": ["no-new-privileges:true"],
	      "volumes": [
	        {"type": "volume", "source": "data", "target": "/data", "volume": {}},
	        {"type": "bind", "source": "/opt/tainerhub/stacks/demo/conf", "target": "/etc/nginx/conf.d", "read_only": true, "bind": {}},
	        {"type": "tmpfs", "target": "/tmp"}
	      ],
	      "build": {"context": "/opt/tainerhub/stacks/demo", "dockerfile": "Dockerfile", "args": {"A": "1"}},
	      "networks": {"default": null},
	      "labels": {"com.example.app": "web"},
	      "deploy": {"resources": {"limits": {"memory": "268435456"}}},
	      "privileged": false,
	      "x-custom": 1
	    },
	    "side": {"image": "busybox", "network_mode": "service:web", "volumes_from": ["web:ro"], "ipc": "service:web"},
	    "tool": {"build": {"context": "/opt/tainerhub/stacks/demo/tool"}}
	  }
	}`
	owner := func(kind, name string) (string, bool, error) {
		if name == "demo_data" {
			return "demo", true, nil // its own volume from an earlier deploy
		}
		return "", false, nil
	}
	if p := check(t, ok, owner); len(p) != 0 {
		t.Fatalf("ordinary stack refused: %v", p)
	}
}

func TestRestrictedRefusesEscalation(t *testing.T) {
	cases := map[string]struct{ json, want string }{
		"privileged":     {`{"services":{"a":{"image":"x","privileged":true}}}`, "privileged"},
		"socket":         {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/var/run/docker.sock","target":"/var/run/docker.sock","read_only":true}]}}}`, "outside the stack's folder"},
		"host root":      {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/","target":"/host","read_only":true}]}}}`, "outside"},
		"dotdot":         {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/opt/tainerhub/stacks/demo/../other","target":"/o","read_only":true}]}}}`, "outside"},
		"sibling prefix": {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/opt/tainerhub/stacks/demo2","target":"/o","read_only":true}]}}}`, "outside"},
		"writable root":  {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/opt/tainerhub/stacks/demo","target":"/d"}]}}}`, "whole stack folder"},
		"writable env":   {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/opt/tainerhub/stacks/demo/.env","target":"/d"}]}}}`, "TainerHub's own file"},
		"writable cfile": {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/opt/tainerhub/stacks/demo/compose.yaml","target":"/d"}]}}}`, "TainerHub's own file"},
		"writable thub":  {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/opt/tainerhub/stacks/demo/.tainerhub-staging/x","target":"/d"}]}}}`, "TainerHub's own file"},
		"writable out":   {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/srv/media","target":"/d"}]}}}`, "outside"},
		"api socket":     {`{"services":{"a":{"image":"x","use_api_socket":true}}}`, "use_api_socket"},
		"host network":   {`{"services":{"a":{"image":"x","network_mode":"host"}}}`, "network_mode host"},
		"container net":  {`{"services":{"a":{"image":"x","network_mode":"container:hub"}}}`, "network_mode container:hub"},
		"pid host":       {`{"services":{"a":{"image":"x","pid":"host"}}}`, "pid"},
		"ipc host":       {`{"services":{"a":{"image":"x","ipc":"host"}}}`, "ipc host"},
		"userns":         {`{"services":{"a":{"image":"x","userns_mode":"host"}}}`, "userns_mode"},
		"uts":            {`{"services":{"a":{"image":"x","uts":"host"}}}`, "uts"},
		"cgroup host":    {`{"services":{"a":{"image":"x","cgroup":"host"}}}`, "cgroup host"},
		"cap sys_admin":  {`{"services":{"a":{"image":"x","cap_add":["SYS_ADMIN"]}}}`, "cap_add SYS_ADMIN"},
		"cap all":        {`{"services":{"a":{"image":"x","cap_add":["ALL"]}}}`, "cap_add ALL"},
		"seccomp off":    {`{"services":{"a":{"image":"x","security_opt":["seccomp=unconfined"]}}}`, "security_opt"},
		"apparmor off":   {`{"services":{"a":{"image":"x","security_opt":["apparmor:unconfined"]}}}`, "security_opt"},
		"devices":        {`{"services":{"a":{"image":"x","devices":[{"source":"/dev/sda","target":"/dev/sda","permissions":"rwm"}]}}}`, "devices"},
		"cgroup rules":   {`{"services":{"a":{"image":"x","device_cgroup_rules":["a *:* rwm"]}}}`, "device_cgroup_rules"},
		"volumes_from":   {`{"services":{"a":{"image":"x","volumes_from":["container:db"]}}}`, "volumes_from"},
		"env_file":       {`{"services":{"a":{"image":"x","env_file":[{"path":"/opt/tainerhub/stacks/other/.env"}]}}}`, "env_file"},
		"label_file":     {`{"services":{"a":{"image":"x","label_file":["/etc/passwd"]}}}`, "label_file"},
		"build ctx":      {`{"services":{"a":{"build":{"context":"/"}}}}`, "build context"},
		"build host net": {`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","network":"host"}}}}`, "build network"},
		"build ssh":      {`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","ssh":["default"]}}}}`, "build ssh"},
		"build cache":    {`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","cache_to":["type=local,dest=/"]}}}}`, "build cache_to"},
		"build entitle":  {`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","entitlements":["security.insecure"]}}}}`, "build entitlements"},
		"build tags":     {`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","tags":["ghcr.io/prezmc/tainerhub-agent:latest"]}}}}`, "build tags"},
		"build as agent": {`{"services":{"a":{"image":"ghcr.io/prezmc/tainerhub-agent:latest","build":{"context":"/opt/tainerhub/stacks/demo"}}}}`, "can't name its image ghcr.io/prezmc/tainerhub-agent:latest"},
		"build as lib":   {`{"services":{"a":{"image":"traefik:v3","build":{"context":"/opt/tainerhub/stacks/demo"}}}}`, "can't name its image traefik:v3"},
		"build as other": {`{"services":{"a":{"image":"tainerhub.local/demo2/a","build":{"context":"/opt/tainerhub/stacks/demo"}}}}`, "can't name its image"},
		"build bare pre": {`{"services":{"a":{"image":"tainerhub.local/demo/","build":{"context":"/opt/tainerhub/stacks/demo"}}}}`, "can't name its image"},
		"build digest":   {`{"services":{"a":{"image":"tainerhub.local/demo/a@sha256:0000","build":{"context":"/opt/tainerhub/stacks/demo"}}}}`, "can't name its image"},
		"rollback image": {`{"services":{"a":{"image":"tainerhub-rollback/other:1"}}}`, "TainerHub's own"},
		"syslog":         {`{"services":{"a":{"image":"x","logging":{"driver":"syslog","options":{"syslog-address":"tcp://127.0.0.1:514"}}}}}`, "logging driver syslog"},
		"oom disable":    {`{"services":{"a":{"image":"x","oom_kill_disable":true}}}`, "oom_kill_disable"},
		"oom adj":        {`{"services":{"a":{"image":"x","oom_score_adj":-1000}}}`, "negative oom_score_adj"},
		"remote ctx":     {`{"services":{"a":{"build":{"context":"https://example.com/repo.git"}}}}`, "remote build context"},
		"git ctx":        {`{"services":{"a":{"build":{"context":"git@example.com:x/y.git"}}}}`, "remote build context"},
		"add url":        {`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","dockerfile_inline":"FROM alpine\nADD --chmod=644 http://127.0.0.1:8080/secret /s\n"}}}}`, "ADD http://127.0.0.1:8080/secret"},
		"add git":        {`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","dockerfile_inline":"FROM alpine\nadd [\"git@example.com:x/y.git\", \"/y\"]\n"}}}}`, "ADD git@example.com"},
		"frontend":       {`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","dockerfile_inline":"# syntax=example.com/evil:1\nFROM alpine\n"}}}}`, "frontend example.com/evil:1"},
		"runtime":        {`{"services":{"a":{"image":"x","runtime":"sysbox"}}}`, "runtime"},
		"cgroup_parent":  {`{"services":{"a":{"image":"x","cgroup_parent":"/"}}}`, "cgroup_parent"},
		"hook":           {`{"services":{"a":{"image":"x","post_start":[{"command":"id","privileged":true}]}}}`, "hook"},
		"unknown key":    {`{"services":{"a":{"image":"x","provider":{"type":"model"}}}}`, "provider isn't allowed"},
		"reserved label": {`{"services":{"a":{"image":"x","labels":{"com.docker.compose.project":"other"}}}}`, "reserved"},
		"top-level":      {`{"models":{"m":{}},"services":{}}`, "top-level models"},
		"ext volume":     {`{"services":{},"volumes":{"v":{"name":"other_data","external":true}}}`, "external volumes"},
		"bind volume":    {`{"services":{},"volumes":{"v":{"name":"demo_v","driver_opts":{"type":"none","o":"bind","device":"/"}}}}`, "driver_opts"},
		"named volume":   {`{"services":{},"volumes":{"v":{"name":"otherstack_data"}}}`, "custom name"},
		"vol driver":     {`{"services":{},"volumes":{"v":{"name":"demo_v","driver":"rclone"}}}`, "driver rclone"},
		"ext network":    {`{"services":{},"networks":{"n":{"name":"proxy","external":true}}}`, "external networks"},
		"macvlan":        {`{"services":{},"networks":{"n":{"name":"demo_n","driver":"macvlan"}}}`, "driver macvlan"},
		"secret file":    {`{"services":{},"secrets":{"s":{"name":"demo_s","file":"/etc/shadow"}}}`, "outside"},
		"secret env":     {`{"services":{},"secrets":{"s":{"name":"demo_s","environment":"HOME"}}}`, "environment"},
		"npipe":          {`{"services":{"a":{"image":"x","volumes":[{"type":"npipe","source":"x","target":"y"}]}}}`, "npipe"},
	}
	for name, tc := range cases {
		p := check(t, tc.json, nil)
		if len(p) == 0 || !strings.Contains(strings.Join(p, "; "), tc.want) {
			t.Errorf("%s: problems %v, want one mentioning %q", name, p, tc.want)
		}
	}
}

func TestRestrictedOtherProjectsResources(t *testing.T) {
	js := `{"services":{},"volumes":{"data":{"name":"demo_data"}},"networks":{"default":{"name":"demo_default"}}}`
	owner := func(kind, name string) (string, bool, error) {
		if kind == "volume" {
			return "demo_x", true, nil // another project's, by its label
		}
		return "", true, nil // made by hand
	}
	p := check(t, js, owner)
	if len(p) != 2 {
		t.Fatalf("problems %v, want the volume and the network refused", p)
	}
	failing := func(kind, name string) (string, bool, error) { return "", false, errors.New("docker down") }
	if p := check(t, js, failing); len(p) != 2 {
		t.Fatalf("a failed lookup must refuse: %v", p)
	}
}

func TestRestrictedBadJSON(t *testing.T) {
	if p := check(t, "not json", nil); len(p) != 1 {
		t.Fatalf("got %v", p)
	}
}

// bind is a bind mount in the stack's folder,, read-write unless ro.
func bind(src, target string, ro bool) string {
	return `{"type":"bind","source":"/opt/tainerhub/stacks/demo/` + src + `","target":"` + target + `","read_only":` + map[bool]string{true: "true", false: "false"}[ro] + `}`
}

func TestRestrictedWritableFolders(t *testing.T) {
	// The usual layout: each app writes its own folder in the stack.
	ok := `{"services":{
	  "app": {"image":"x","volumes":[` + bind("config", "/config", false) + `,` + bind("media", "/media", false) + `,` + bind("app.conf", "/etc/app.conf", true) + `]},
	  "web": {"image":"x","volumes":[` + bind("config", "/srv", true) + `,` + bind(".", "/stack", true) + `]},
	  "same": {"image":"x","volumes":[` + bind("media", "/media", false) + `]}
	}}`
	opt := RestrictedOptions{StackFiles: []string{"app.conf", "extra/nginx.conf"}, Writable: map[string]string{dir + "/config": "demo-app-1", "/srv/other": "elsewhere"}}
	if p := CheckRestricted([]byte(ok), "demo", dir, opt); len(p) != 0 {
		t.Fatalf("writable folders refused: %v", p)
	}

	cases := map[string]struct {
		json string
		opt  RestrictedOptions
		want string
	}{
		"bind inside writable": {
			`{"services":{"a":{"image":"x","volumes":[` + bind("data", "/data", false) + `]},"b":{"image":"x","volumes":[` + bind("data/x", "/x", true) + `]}}}`,
			RestrictedOptions{}, "bind mount ./data/x is inside ./data, which service a can write",
		},
		"nested writable": {
			`{"services":{"a":{"image":"x","volumes":[` + bind("data", "/data", false) + `,` + bind("data/sub", "/sub", false) + `]}}}`,
			RestrictedOptions{}, "./data/sub is inside ./data",
		},
		"inside a running container's folder": {
			// The old container still writes ./data until the new one replaces it.
			`{"services":{"a":{"image":"x","volumes":[` + bind("data/x", "/x", true) + `]}}}`,
			RestrictedOptions{Writable: map[string]string{dir + "/data": "demo-old-1"}}, "container demo-old-1 can write",
		},
		"stack file inside writable": {
			`{"services":{"a":{"image":"x","volumes":[` + bind("config", "/config", false) + `]}}}`,
			RestrictedOptions{StackFiles: []string{"config/app.yml"}}, "stack file ./config/app.yml is inside ./config",
		},
		"env_file inside writable": {
			`{"services":{"a":{"image":"x","env_file":[{"path":"/opt/tainerhub/stacks/demo/data/app.env"}],"volumes":[` + bind("data", "/data", false) + `]}}}`,
			RestrictedOptions{}, "env_file ./data/app.env is inside ./data",
		},
		"secret inside writable": {
			`{"services":{"a":{"image":"x","volumes":[` + bind("data", "/data", false) + `]}},"secrets":{"s":{"name":"demo_s","file":"/opt/tainerhub/stacks/demo/data/s"}}}`,
			RestrictedOptions{}, "secret s: file ./data/s is inside ./data",
		},
		"included file's .env inside writable": {
			`{"services":{"a":{"image":"x","volumes":[` + bind("sub/.env", "/e", false) + `]}}}`,
			RestrictedOptions{Reads: []string{"sub/.env"}}, "file compose reads ./sub/.env is inside ./sub/.env",
		},
		"dockerfile inside writable": {
			`{"services":{"a":{"build":{"context":"/opt/tainerhub/stacks/demo","dockerfile":"data/Dockerfile"},"volumes":[` + bind("data", "/data", false) + `]}}}`,
			RestrictedOptions{}, "dockerfile ./data/Dockerfile is inside ./data",
		},
	}
	for name, tc := range cases {
		p := CheckRestricted([]byte(tc.json), "demo", dir, tc.opt)
		if len(p) == 0 || !strings.Contains(strings.Join(p, "; "), tc.want) {
			t.Errorf("%s: problems %v, want one mentioning %q", name, p, tc.want)
		}
	}
}

// Builds and settings that look harmless stay allowed.
func TestRestrictedAllowsOrdinaryBuildsAndLogging(t *testing.T) {
	ok := `{"services":{
	  "a":{"image":"x","logging":{"driver":"json-file","options":{"max-size":"10m"}},"oom_score_adj":200,"oom_kill_disable":false},
	  "b":{"build":{"context":"/opt/tainerhub/stacks/demo","dockerfile_inline":"# syntax=docker/dockerfile:1\n# a comment, syntax highlighting\nFROM alpine\nADD ./local /x\nRUN echo http://example.com\n"}},
	  "c":{"build":{"context":"/opt/tainerhub/stacks/demo"}}
	}}`
	files := map[string]string{dir + "/Dockerfile": "FROM alpine\nCOPY . /app\n"}
	opt := RestrictedOptions{ReadFile: func(p string) ([]byte, error) { return []byte(files[p]), nil }}
	if p := CheckRestricted([]byte(ok), "demo", dir, opt); len(p) != 0 {
		t.Fatalf("refused: %v", p)
	}
	// The Dockerfile in the stack's folder is read too.
	files[dir+"/Dockerfile"] = "FROM alpine\nADD https://example.com/x /x\n"
	if p := CheckRestricted([]byte(ok), "demo", dir, opt); len(p) != 1 || !strings.Contains(p[0], "dockerfile: ADD https://example.com/x") {
		t.Fatalf("Dockerfile ADD of a URL: %v", p)
	}
}
