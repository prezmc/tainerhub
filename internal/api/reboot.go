package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Rebooting a server: the agent has the host's systemd reboot it a few
// seconds after answering. Every container stops; ones with a restart
// policy start again when Docker is back. The hub follows each reboot
// until the server's agent is back, so the page can say so.

const (
	rebootWait = 15 * time.Minute // longer than this: "not back"
	rebootKeep = 10 * time.Minute // how long "back" shows afterwards
)

// bootMark is how a server was connected before a reboot.
type bootMark struct {
	agent   *registry.Agent
	started int64 // its agent's Hello.Started (0: an older agent)
}

func (s *Server) bootMarkOf(a *registry.Agent) bootMark {
	m := bootMark{agent: a}
	if h := a.Status().Hello; h != nil {
		m.started = h.Started
	}
	return m
}

// rebootedSince: the server is connected again, by an agent process
// started after m (a reconnection of the same one is a network blip).
func (s *Server) rebootedSince(hostID string, m bootMark) (*registry.Agent, bool) {
	a := s.Reg.Get(hostID)
	if a == nil || a == m.agent {
		return nil, false
	}
	h := a.Status().Hello
	if h == nil {
		return nil, false
	}
	if m.started != 0 && h.Started == m.started {
		return nil, false
	}
	return a, true
}

// startReboot asks the server to reboot.
func (s *Server) startReboot(ctx context.Context, a *registry.Agent) error {
	if h := a.Status().Hello; h != nil && !h.Reboot {
		return errors.New("this server's agent is too old to reboot it; update it first")
	}
	rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := a.Operate(rctx, wire.Operation{Kind: wire.OpHostReboot, Arg: "reboot"})
	if err != nil && strings.Contains(err.Error(), "unknown operation") {
		err = errors.New("this server's agent is too old to reboot it; update it first")
	}
	return err
}

type rebootEntry struct {
	At     time.Time  `json:"at"`
	By     string     `json:"by"`
	State  string     `json:"state"` // rebooting, back, late (not back within rebootWait)
	BackAt *time.Time `json:"backAt,omitempty"`
	mark   bootMark
}

type rebooter struct {
	mu sync.Mutex
	m  map[string]*rebootEntry
}

// rebootOf is the server's reboot the hub is following (nil: none), as of
// now.
func (s *Server) rebootOf(hostID string) *rebootEntry {
	s.reboots.mu.Lock()
	e := s.reboots.m[hostID]
	s.reboots.mu.Unlock()
	if e == nil {
		return nil
	}
	now := time.Now()
	var back bool
	if e.State != "back" {
		_, back = s.rebootedSince(hostID, e.mark)
	}
	s.reboots.mu.Lock()
	defer s.reboots.mu.Unlock()
	switch {
	case back:
		e.State, e.BackAt = "back", &now
		// What it now needs (a reboot no more, usually).
		if a := s.Reg.Get(hostID); a != nil {
			s.askOSOnce(a)
		}
	case e.State == "back" && now.Sub(*e.BackAt) > rebootKeep:
		delete(s.reboots.m, hostID)
		return nil
	case e.State == "rebooting" && now.Sub(e.At) > rebootWait:
		e.State = "late"
	}
	c := *e
	return &c
}

// POST /api/hosts/{id}/reboot {"confirm": "<the host's exact name>"}: the
// server reboots a few seconds later. Every container on it stops.
func (s *Server) rebootHost(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	a := s.Reg.Get(id)
	if a == nil {
		jsonErr(w, http.StatusServiceUnavailable, "host is offline")
		return
	}
	if strings.TrimSpace(in.Confirm) != a.Name {
		jsonErr(w, http.StatusBadRequest, "confirm by giving the host's exact name")
		return
	}
	if s.rollRunning() {
		jsonErr(w, http.StatusConflict, errRollBusy.Error())
		return
	}
	if e := s.rebootOf(id); e != nil && e.State == "rebooting" {
		jsonErr(w, http.StatusConflict, "this server is already rebooting")
		return
	}
	mark := s.bootMarkOf(a)
	err := s.startReboot(r.Context(), a)
	u := userFrom(r)
	detail := map[string]string{"host": a.Name}
	if err != nil {
		detail["error"] = err.Error()
	}
	s.record(r, &u, "host.reboot", a.Name, detail)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	e := &rebootEntry{At: time.Now(), By: u.Username, State: "rebooting", mark: mark}
	s.reboots.mu.Lock()
	if s.reboots.m == nil {
		s.reboots.m = map[string]*rebootEntry{}
	}
	s.reboots.m[id] = e
	s.reboots.mu.Unlock()
	writeJSON(w, http.StatusAccepted, s.rebootOf(id))
}
