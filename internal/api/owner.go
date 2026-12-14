package api

import (
	"net/http"
	"path/filepath"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Power users sit between viewers and operators. They see what viewers see
// (every container and stack on the hosts they reach, read-only), and they
// can create stacks (New container, New stack) and then run, update, edit,
// rename and remove the stacks they created and those stacks' containers,
// and nothing else.
//
// Ownership: stacks.owner_id is the user who created the stack (every
// creator is recorded, admins too). A container is a user's when it belongs
// to the compose project of a stack they own on that host, deployed from
// that stack's folder. Stacks from before owners were recorded, compose
// projects started outside TainerHub and plain containers have no owner, so
// only operators and admins manage them. When a user is removed their
// stacks lose their owner (ON DELETE SET NULL) and keep running.
//
// A route that power users may use on their own things names an ownership
// rule (route.own); need() then lets anyone of at least "power" through,
// and callers below the route's role only for what they own. TestOwnRoutes
// checks every other route still refuses power users.
//
// A stack saved by someone below admin is "restricted": its deploys go
// through the agent's checks (wire.CheckRestricted), so a compose file can't
// be used to get root on the host. Operators rank above power users, so
// they can do the same; their stacks are restricted too.

type ownRule int

const (
	mineNone      ownRule = iota
	mineCreate            // creates something the caller will own
	mineStack             // the {sid} stack must be the caller's
	mineContainer         // the {cid} container on host {id} must be in a stack of the caller's
)

// minRole is the lowest role that may use a route.
func (rt route) minRole() string {
	if rt.own != mineNone && roleRank[rt.role] > roleRank["power"] {
		return "power"
	}
	return rt.role
}

const (
	errNotYourStack     = "you can only manage stacks you created"
	errNotYourContainer = "you can only manage containers of stacks you created"
)

// checkOwner applies rule for a caller below the route's role. It answers
// the request itself and returns false when they may not go on.
func (s *Server) checkOwner(w http.ResponseWriter, r *http.Request, rule ownRule) bool {
	u := userFrom(r)
	switch rule {
	case mineCreate:
		return true
	case mineStack:
		st, err := s.aus().GetStack(r.Context(), r.PathValue("sid"))
		if err != nil {
			s.notFoundOr(w, err)
			return false
		}
		if st.OwnerID == "" || st.OwnerID != u.ID {
			jsonErr(w, http.StatusForbidden, errNotYourStack)
			return false
		}
		return true
	case mineContainer:
		id, status, msg := s.ownedContainer(r, u)
		if status != 0 {
			jsonErr(w, status, msg)
			return false
		}
		// Docker resolves a name that looks like another container's ID
		// to that container: send the ID that was checked.
		r.SetPathValue("cid", id)
		return true
	}
	jsonErr(w, http.StatusForbidden, "your role can't do that")
	return false
}

// ownedContainer finds the container named in the path on its host and
// checks it is u's. It returns the container's full ID, or an HTTP status
// and message.
func (s *Server) ownedContainer(r *http.Request, u store.User) (string, int, string) {
	hostID, cid := r.PathValue("id"), r.PathValue("cid")
	a := s.Reg.Get(hostID)
	if a == nil {
		return "", http.StatusServiceUnavailable, "host is offline"
	}
	st := a.Status()
	var found []wire.Container
	for _, c := range st.Containers {
		if c.ID == cid || c.Name == cid {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return "", http.StatusForbidden, errNotYourContainer
	}
	c := found[0]
	stacks, err := s.aus().ListStacks(r.Context())
	if err != nil {
		return "", http.StatusInternalServerError, "internal error"
	}
	if !ownsProject(u, c, stacks, hostID, st.Hello) {
		return "", http.StatusForbidden, errNotYourContainer
	}
	return c.ID, 0, ""
}

// ownsProject reports whether container c on host hostID belongs to a stack
// u owns: its compose project is that stack's, deployed from the stack's
// folder on the host (so a container merely labelled with the project's
// name doesn't count).
func ownsProject(u store.User, c wire.Container, stacks []store.Stack, hostID string, hello *wire.Hello) bool {
	if c.Project == "" || hello == nil || hello.Stacks == nil || hello.Stacks.Dir == "" {
		return false
	}
	if c.Labels["com.docker.compose.project.working_dir"] != filepath.Join(hello.Stacks.Dir, c.Project) {
		return false
	}
	for _, st := range stacks {
		if st.HostID == hostID && st.Name == c.Project {
			return st.OwnerID != "" && st.OwnerID == u.ID
		}
	}
	return false
}

// ownerOnly reports whether the request is let through only for the
// caller's own things (a power user, or an operator on an admin route).
func ownerOnly(r *http.Request) bool { return accessFrom(r).ownerOnly }
