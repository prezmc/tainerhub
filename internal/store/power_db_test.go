package store

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestPowerUsersDB checks the power role and stack owners against a real,
// empty Postgres database (see TestHostScopeDB).
func TestPowerUsersDB(t *testing.T) {
	url := os.Getenv("TAINERHUB_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TAINERHUB_TEST_DATABASE_URL to an empty Postgres database to run")
	}
	ctx := context.Background()
	s, err := Open(ctx, url, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountUsers(ctx); n != 0 {
		t.Skip("database isn't empty")
	}
	owner, err := s.CreateFirstOwner(ctx, User{Username: "owner", DisplayName: "Owner", WebAuthnID: []byte("w0"), PasswordHash: "x"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := s.CreateHost(ctx, "alpha")

	// The role is accepted by invites, users and API tokens.
	if _, err := s.CreateInvite(ctx, []byte("ptok"), "power", "", owner.ID, time.Now().Add(time.Hour), true, []string{h.ID}); err != nil {
		t.Fatal(err)
	}
	pu, err := s.AcceptInvite(ctx, []byte("ptok"), User{Username: "pat", DisplayName: "Pat", WebAuthnID: []byte("w1")}, nil)
	if err != nil || pu.Role != "power" {
		t.Fatalf("power user: %+v %v", pu, err)
	}
	if _, err := s.CreateAPIToken(ctx, pu.ID, "ci", "thp_p", "power", []byte("ptoken"), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserRole(ctx, pu.ID, "power", true, "viewer", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserRole(ctx, pu.ID, "viewer", true, "power", nil); err != nil {
		t.Fatal(err)
	}

	// Stacks record their creator; a power user's save is restricted, an admin's isn't.
	st, err := s.CreateStack(ctx, Stack{HostID: h.ID, Name: "demo", Compose: "services: {}", UpdatedBy: "pat", OwnerID: pu.ID, Restricted: true})
	if err != nil {
		t.Fatal(err)
	}
	if st.OwnerID != pu.ID || st.OwnerName != "pat" || !st.Restricted {
		t.Fatalf("created: %+v", st)
	}
	st, err = s.UpdateStack(ctx, st.ID, "services: {}\n", "", nil, "owner", false, st.UpdatedAt)
	if err != nil || st.Restricted || st.OwnerID != pu.ID {
		t.Fatalf("admin save: %+v %v", st, err)
	}
	old, err := s.CreateStack(ctx, Stack{HostID: h.ID, Name: "old", Compose: "services: {}"})
	if err != nil || old.OwnerID != "" || old.OwnerName != "" {
		t.Fatalf("no owner: %+v %v", old, err)
	}

	// Removing the user leaves their stacks without an owner.
	if err := s.DeleteUser(ctx, pu.ID, "power", true); err != nil {
		t.Fatal(err)
	}
	st, err = s.GetStack(ctx, st.ID)
	if err != nil || st.OwnerID != "" || st.OwnerName != "" {
		t.Fatalf("after removing the owner: %+v %v", st, err)
	}
}
