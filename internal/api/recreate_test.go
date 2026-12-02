package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

func TestComposeServiceImage(t *testing.T) {
	compose := `name: media
x-common: &common
  image: not-a-service:1
services:
  vpn:
    image: "qmcgaw/gluetun:v3"   # the gateway
    cap_add: [NET_ADMIN]
  sonarr:
    network_mode: "service:vpn"
    environment:
      image: not-this
    image: lscr.io/linuxserver/sonarr:4.0
  built:
    build: .
  varied:
    image: app:${TAG}
volumes:
  image:
    driver: local
`
	for svc, want := range map[string]string{
		"vpn":    "qmcgaw/gluetun:v3",
		"sonarr": "lscr.io/linuxserver/sonarr:4.0",
		"built":  "",
		"varied": "",
		"gone":   "",
		"":       "",
	} {
		if got := composeServiceImage(compose, svc); got != want {
			t.Errorf("%q: %q, want %q", svc, got, want)
		}
	}
	if normRef("nginx") != normRef("docker.io/library/nginx:latest") || normRef("nginx:1") == normRef("nginx:2") || normRef("localhost:5001/app") != "localhost:5001/app:latest" {
		t.Error("normRef")
	}
}

func TestPlanRecreate(t *testing.T) {
	lbl := func(svc string) map[string]string { return map[string]string{"com.docker.compose.service": svc} }
	all := []wire.Container{
		{ID: "1111111111111111", Name: "media-vpn-1", Image: "qmcgaw/gluetun:latest", Project: "media", Labels: lbl("vpn")},
		{ID: "2", Name: "media-sonarr-1", Image: "sonarr:4", Project: "media", Labels: lbl("sonarr"), NetworkOf: "1111111111111111"},
		{ID: "3", Name: "media-radarr-1", Image: "radarr:5", Project: "media", Labels: lbl("radarr"), NetworkOf: "media-vpn-1"},
		{ID: "4", Name: "web", Image: "nginx:1"},
		{ID: "5", Name: "pinned", Image: "redis@sha256:abc"},
		{ID: "6", Name: "tainerhub-agent", Image: "ghcr.io/prezmc/tainerhub-agent:1"},
	}
	// A standalone container: nothing beyond itself.
	n := planRecreate(all[3], all, nil, "tainerhub", false)
	if n.Refusal != "" || len(n.Siblings) != 0 || len(n.Dependents) != 0 || n.StackID != "" {
		t.Fatalf("standalone: %+v", n)
	}
	// The gateway of an unmanaged project: its siblings stay as they are,
	// the ones in its network (by ID or by name) are rejoined.
	n = planRecreate(all[0], all, nil, "tainerhub", false)
	if n.Refusal != "" || strings.Join(n.Siblings, ",") != "media-radarr-1,media-sonarr-1" || strings.Join(n.Dependents, ",") != "media-radarr-1,media-sonarr-1" || n.Service != "vpn" {
		t.Fatalf("gateway: %+v", n)
	}
	// Managed: the file names another tag for the service, so a redeploy
	// would put it back; the file's "latest" spelled differently is the same.
	stack := store.Stack{ID: "s1", Name: "media", Compose: "services:\n  vpn:\n    image: qmcgaw/gluetun\n  sonarr:\n    image: sonarr:3\n"}
	if n = planRecreate(all[0], all, &stack, "tainerhub", false); n.FileImage != "" || n.StackID != "s1" {
		t.Fatalf("same image spelled differently: %+v", n)
	}
	if n = planRecreate(all[1], all, &stack, "tainerhub", false); n.FileImage != "sonarr:3" || len(n.Dependents) != 0 {
		t.Fatalf("pinned in the file: %+v", n)
	}
	now := time.Now()
	stack.RolledBackTo = &now
	if n = planRecreate(all[1], all, &stack, "tainerhub", true); !n.RolledBack || !strings.Contains(n.Refusal, "job is running") {
		t.Fatalf("busy, rolled back: %+v", n)
	}
	if n = planRecreate(all[4], all, nil, "tainerhub", false); !strings.Contains(n.Refusal, "pinned") {
		t.Fatalf("pinned: %+v", n)
	}
	if n = planRecreate(all[5], all, nil, "tainerhub", false); !strings.Contains(n.Refusal, "TainerHub's own") {
		t.Fatalf("own: %+v", n)
	}
}

// Every container can be updated on its own over the API, a stack's
// included; the preview says what else it touches.
func TestRecreatePreviewHTTP(t *testing.T) {
	x := newAutoRig(t)
	x.host(autoHostA, "alpha",
		wire.Container{ID: "c1", Name: "app-web-1", Image: "app:2", Project: "app", State: "running", Labels: map[string]string{"com.docker.compose.service": "web"}},
		wire.Container{ID: "c2", Name: "app-db-1", Image: "postgres:16", Project: "app", State: "running", Labels: map[string]string{"com.docker.compose.service": "db"}},
		wire.Container{ID: "c3", Name: "hub", Image: "tainerhub:latest", Project: "tainerhub", State: "running"},
	)
	app := deployedStack("app", "services:\n  web:\n    image: app:1\n  db:\n    image: postgres:16\n")
	x.db.stacks[app.ID] = app

	w := x.do("GET", "/api/hosts/"+autoHostA+"/containers/c1/recreate", "")
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	var n recreateNotes
	_ = json.Unmarshal(w.Body.Bytes(), &n)
	if n.StackID != app.ID || n.FileImage != "app:1" || strings.Join(n.Siblings, ",") != "app-db-1" || n.Refusal != "" {
		t.Fatalf("preview: %+v", n)
	}
	if w := x.do("POST", "/api/hosts/"+autoHostA+"/containers/hub/recreate", ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "TainerHub's own") {
		t.Fatalf("own: %d %s", w.Code, w.Body)
	}
	if w := x.do("GET", "/api/hosts/"+autoHostA+"/containers/nope/recreate", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing: %d", w.Code)
	}
}
