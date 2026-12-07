package wire

import (
	"errors"
	"strings"
	"testing"
)

const dir = "/opt/tainerhub/stacks/demo"

func check(t *testing.T, resolved string, owner ResourceOwner) []string {
	t.Helper()
	return CheckRestricted([]byte(resolved), "demo", dir, owner)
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
	      "image": "nginx:alpine", "command": null, "entrypoint": null, "restart": "unless-stopped",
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
	    "side": {"image": "busybox", "network_mode": "service:web", "volumes_from": ["web:ro"], "ipc": "service:web"}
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
		"writable bind":  {`{"services":{"a":{"image":"x","volumes":[{"type":"bind","source":"/opt/tainerhub/stacks/demo/data","target":"/d"}]}}}`, "read-only"},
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
