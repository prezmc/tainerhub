package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

// ownerRig is a runner whose Docker holds the named volumes in vols (by
// compose project).
func ownerRig(t *testing.T) (*StackRunner, map[string][]string) {
	t.Helper()
	r, _ := fakeCompose(t)
	restrictedAgent(r)
	vols := map[string][]string{}
	r.ProjectVolumes = func(_ context.Context, project string) ([]string, error) { return vols[project], nil }
	return r, vols
}

func deployAs(r *StackRunner, id string, restricted, moved bool) error {
	c := wire.StackCommand{Action: wire.StackDeploy, Name: "vault", Compose: goodCompose, Restricted: restricted, StackID: id, Moved: moved}
	return r.Run(context.Background(), c, &bytes.Buffer{})
}

// H2 (security review 2026-12-10): an admin removes stack vault, keeping its
// data; a power user creates a new stack called vault to mount it.
func TestRemovedStackLeftoversRefusedToNewStack(t *testing.T) {
	r, vols := ownerRig(t)
	ctx := context.Background()
	dir := filepath.Join(r.Dir, "vault")
	if err := deployAs(r, "admin-stack", false, false); err != nil {
		t.Fatal(err)
	}
	vols["vault"] = []string{"vault_data"}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data", "db.sqlite"), []byte("secrets"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := r.Run(ctx, wire.StackCommand{Action: wire.StackRemove, Name: "vault"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Kept") {
		t.Fatalf("expected the folder to be kept:\n%s", out.String())
	}

	err := deployAs(r, "power-stack", true, false)
	if err == nil || !strings.Contains(err.Error(), "another stack that was called vault") {
		t.Fatalf("a power user's new stack took over the removed one's data: %v", err)
	}
	if fileExists(filepath.Join(dir, composeFile)) {
		t.Fatal("the refused deploy wrote its compose file")
	}

	// The folder alone, or the volume alone, is enough.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := deployAs(r, "power-stack", true, false); err == nil {
		t.Fatal("took over the removed stack's volume")
	}

	// An admin saving the new stack takes the name over; from then on the
	// power user's later saves deploy.
	if err := deployAs(r, "power-stack", false, false); err != nil {
		t.Fatalf("admin deploy: %v", err)
	}
	if err := deployAs(r, "power-stack", true, false); err != nil {
		t.Fatalf("the taken-over stack's own redeploy: %v", err)
	}
	if err := deployAs(r, "someone-else", true, false); err == nil {
		t.Fatal("a third stack of that name deployed over it")
	}
}

// Leftovers of a stack removed before the agent recorded owners have no
// record: with no stack deployed there, they aren't anyone's to take.
func TestUnrecordedLeftoversRefused(t *testing.T) {
	r, vols := ownerRig(t)
	dir := filepath.Join(r.Dir, "vault")
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := deployAs(r, "power-stack", true, false)
	if err == nil || !strings.Contains(err.Error(), "already holds ./data") {
		t.Fatalf("leftover folder: %v", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	vols["vault"] = []string{"vault_data"}
	if err := deployAs(r, "power-stack", true, false); err == nil || !strings.Contains(err.Error(), "volume vault_data") {
		t.Fatalf("leftover volume: %v", err)
	}

	// A move brings the stack's own folder and volumes: they are its own.
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := deployAs(r, "power-stack", true, true); err != nil {
		t.Fatalf("moved stack: %v", err)
	}
	if id, _ := r.stackOwner("vault"); id != "power-stack" {
		t.Fatalf("owner = %q", id)
	}
}

// A power user's stack deployed before this agent recorded owners keeps
// deploying (its compose file is there), and is recorded from then on.
func TestDeployedStackWithoutRecordAdopted(t *testing.T) {
	r, vols := ownerRig(t)
	dir := filepath.Join(r.Dir, "vault")
	if err := deployAs(r, "", true, false); err != nil { // an older hub sends no ID
		t.Fatal(err)
	}
	if id, _ := r.stackOwner("vault"); id != "" {
		t.Fatalf("recorded %q without an ID", id)
	}
	vols["vault"] = []string{"vault_data"}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := deployAs(r, "power-stack", true, false); err != nil {
		t.Fatalf("its own redeploy: %v", err)
	}
	if id, _ := r.stackOwner("vault"); id != "power-stack" {
		t.Fatalf("owner = %q", id)
	}
}

// A stack removed with its volumes and no folder left frees the name.
func TestRemoveWithNothingLeftFreesName(t *testing.T) {
	r, vols := ownerRig(t)
	if err := deployAs(r, "first", true, false); err != nil {
		t.Fatal(err)
	}
	vols["vault"] = []string{"vault_data"}
	delete(vols, "vault") // what `down --volumes` does
	if err := r.Run(context.Background(), wire.StackCommand{Action: wire.StackRemove, Name: "vault", Volumes: true}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(r.ownerPath("vault")); !os.IsNotExist(err) {
		t.Fatalf("record kept with nothing left: %v", err)
	}
	if err := deployAs(r, "second", true, false); err != nil {
		t.Fatalf("new stack on a free name: %v", err)
	}
}

func TestStackIDValidated(t *testing.T) {
	for _, id := range []string{"x\n", "../a", strings.Repeat("a", 65)} {
		if wire.ValidStackCommand(wire.StackCommand{Action: wire.StackDeploy, Name: "a", Compose: goodCompose, StackID: id}) == nil {
			t.Errorf("stack ID %q accepted", id)
		}
	}
}

func TestProjectVolumes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /volumes", func(w http.ResponseWriter, r *http.Request) {
		var f map[string][]string
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &f)
		if !reflect.DeepEqual(f["label"], []string{"com.docker.compose.project=vault"}) {
			t.Errorf("filters = %v", f)
		}
		_, _ = io.WriteString(w, `{"Volumes":[{"Name":"vault_data"},{"Name":"vault_db"}]}`)
	})
	got, err := fakeDocker(t, mux).ProjectVolumes(context.Background(), "vault")
	if err != nil || !reflect.DeepEqual(got, []string{"vault_data", "vault_db"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}
