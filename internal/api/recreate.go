package api

import (
	"net/http"
	"sort"
	"strings"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// recreateNotes says what updating one container on its own (Pull &
// recreate) means beyond that container, so the confirmation can say so.
// Any container can be updated on its own; these are the side effects.
type recreateNotes struct {
	Project string `json:"project,omitempty"`
	Service string `json:"service,omitempty"`
	// StackID is set when TainerHub manages the project as a stack.
	StackID string `json:"stackId,omitempty"`
	// Siblings are the project's other containers, which keep running on
	// their current images.
	Siblings []string `json:"siblings,omitempty"`
	// Dependents run in this container's network (network_mode
	// container:/service:): the agent recreates them to join the new one.
	Dependents []string `json:"dependents,omitempty"`
	// FileImage is the image the stack's compose file names for this
	// service when it isn't the one the container runs: redeploying the
	// stack puts that one back.
	FileImage string `json:"fileImage,omitempty"`
	// RolledBack: the stack runs a rollback, which a redeploy as it is
	// keeps on the older images.
	RolledBack bool `json:"rolledBack,omitempty"`
	// Refusal is why it can't run now ("" if it can).
	Refusal string `json:"refusal,omitempty"`
}

// planRecreate works out the notes for container c, given the host's other
// containers, the stack that manages its project (nil if none) and whether
// a job is running for that stack.
func planRecreate(c wire.Container, all []wire.Container, stack *store.Stack, ownProject string, jobRunning bool) recreateNotes {
	n := recreateNotes{Project: c.Project, Service: c.Labels["com.docker.compose.service"], Dependents: wire.NetworkUsers(c, all)}
	if n.Dependents == nil {
		n.Dependents = []string{}
	}
	if ownContainer(c, ownProject) {
		n.Refusal = "TainerHub's own containers are updated from Hosts → Updates"
		return n
	}
	if !updateableRef(c.Image) {
		n.Refusal = c.Name + " uses a pinned image (by digest or ID), so there's never a newer one to pull"
		return n
	}
	if c.Project != "" {
		for _, x := range all {
			if x.Project == c.Project && x.ID != c.ID {
				n.Siblings = append(n.Siblings, x.Name)
			}
		}
		sort.Strings(n.Siblings)
	}
	if stack != nil {
		n.StackID = stack.ID
		n.RolledBack = stack.RolledBackTo != nil
		if jobRunning {
			n.Refusal = "a job is running for the " + stack.Name + " stack: wait for it to finish"
		}
		if img := composeServiceImage(stack.Compose, n.Service); img != "" && normRef(img) != normRef(c.Image) {
			n.FileImage = img
		}
	}
	return n
}

// managedStackOf is the stack TainerHub manages for c's compose project on
// the host, if any.
func managedStackOf(stacks []store.Stack, hostID string, c wire.Container) *store.Stack {
	if c.Project == "" {
		return nil
	}
	for i := range stacks {
		if stacks[i].HostID == hostID && strings.EqualFold(stacks[i].Name, c.Project) {
			return &stacks[i]
		}
	}
	return nil
}

// recreateCheck finds container cid on the host and plans updating it on
// its own (ok false: the response was written).
func (s *Server) recreateCheck(w http.ResponseWriter, r *http.Request) (recreateNotes, bool) {
	hostID := r.PathValue("id")
	a := s.Reg.Get(hostID)
	if a == nil {
		jsonErr(w, http.StatusServiceUnavailable, "host is offline")
		return recreateNotes{}, false
	}
	c, ok := s.findContainer(hostID, r.PathValue("cid"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "no such container on this host")
		return recreateNotes{}, false
	}
	stacks, err := s.aus().ListStacks(r.Context())
	if err != nil {
		s.fail(w, err)
		return recreateNotes{}, false
	}
	stack := managedStackOf(stacks, hostID, c)
	busy := false
	if stack != nil {
		_, busy = s.jobs.running()[stack.ID]
	}
	st := a.Status()
	return planRecreate(c, st.Containers, stack, ownProjectOf(st), busy), true
}

// recreatePreview: GET /api/hosts/{id}/containers/{cid}/recreate.
func (s *Server) recreatePreview(w http.ResponseWriter, r *http.Request) {
	if n, ok := s.recreateCheck(w, r); ok {
		writeJSON(w, http.StatusOK, n)
	}
}

// recreate: POST /api/hosts/{id}/containers/{cid}/recreate, pull the
// container's image and replace it with one on the new image, on its own.
func (s *Server) recreate(w http.ResponseWriter, r *http.Request) {
	cid := r.PathValue("cid")
	if _, ok := s.findContainer(r.PathValue("id"), cid); ok {
		n, ok := s.recreateCheck(w, r)
		if !ok {
			return
		}
		if n.Refusal != "" {
			jsonErr(w, http.StatusConflict, n.Refusal)
			return
		}
	}
	// A container the hub hasn't seen yet goes to the agent, which makes
	// its own checks.
	s.runOp(w, r, wire.Operation{Kind: wire.OpContainerRecreate, Target: cid}, s.containerName(r.PathValue("id"), cid))
}

// composeServiceImage is the image: a compose file gives service, "" when
// it gives none (it builds), uses a variable, or the file can't be read
// this way. Best effort, without a YAML parser (the hub has none): block
// style, as compose files are written.
func composeServiceImage(compose, service string) string {
	if service == "" {
		return ""
	}
	inServices, svcIndent, propIndent, cur := false, -1, -1, ""
	for _, line := range strings.Split(compose, "\n") {
		line = strings.TrimRight(line, " \t\r")
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(trimmed)
		if indent == 0 {
			inServices, svcIndent, cur = strings.HasPrefix(trimmed, "services:"), -1, ""
			continue
		}
		if !inServices {
			continue
		}
		if svcIndent < 0 {
			svcIndent = indent
		}
		key, val, _ := strings.Cut(trimmed, ":")
		key = strings.Trim(key, `"'`)
		switch {
		case indent == svcIndent:
			cur, propIndent = key, -1
		case cur == service:
			if propIndent < 0 {
				propIndent = indent
			}
			if indent == propIndent && key == "image" {
				val, _, _ = strings.Cut(val, " #")
				val = strings.Trim(strings.TrimSpace(val), `"'`)
				if strings.Contains(val, "$") {
					return ""
				}
				return val
			}
		}
	}
	return ""
}

// normRef writes an image reference the way Docker reads it, so "nginx"
// and "docker.io/library/nginx:latest" compare equal.
func normRef(ref string) string {
	ref = strings.TrimPrefix(ref, "docker.io/")
	ref = strings.TrimPrefix(ref, "index.docker.io/")
	ref = strings.TrimPrefix(ref, "library/")
	if !strings.Contains(ref, "@") && strings.LastIndex(ref, ":") <= strings.LastIndex(ref, "/") {
		ref += ":latest"
	}
	return ref
}
