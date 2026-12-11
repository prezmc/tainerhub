package api

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// startOrderNote is what an agent reports after putting a stack back in
// depends_on order when Docker started (see agent/startorder.go).
type startOrderNote struct {
	Stack     string   `json:"stack"`
	Restarted []string `json:"restarted"`
	Problems  []string `json:"problems"`
}

// AgentNote takes something an agent did on its own and records it in the
// audit log, which also raises its alert.
func (s *Server) AgentNote(hostID string, ev wire.DockerEvent) {
	if ev.Action != "start_order" {
		return
	}
	var n startOrderNote
	if json.Unmarshal([]byte(ev.Detail), &n) != nil || !n.clean() {
		return
	}
	host := hostID
	if a := s.Reg.Get(hostID); a != nil {
		host = a.Name
	}
	e := store.AuditEntry{Actor: "TainerHub", Action: "stack.start_order", Target: host + "/" + n.Stack, HostIDs: []string{hostID}}
	e.Detail, _ = json.Marshal(map[string]any{"restarted": n.Restarted, "problems": n.Problems})
	s.writeAudit(context.Background(), e)
}

// Caps on what an agent's start-order note may put in the audit log and
// the alerts it raises.
const (
	maxNoteServices = 50
	maxNoteProblems = 20
	maxProblemLen   = 300
)

// clean drops what an agent shouldn't be able to put in the audit log or
// an alert: a stack name that isn't one, service names that aren't, odd
// characters and overlong or too many entries. It reports false when the
// stack name is bad, so the note is ignored.
func (n *startOrderNote) clean() bool {
	if !wire.ValidStackName(n.Stack) {
		return false
	}
	var restarted []string
	for _, svc := range n.Restarted {
		if len(restarted) == maxNoteServices {
			break
		}
		if wire.ValidContainerRef(svc) {
			restarted = append(restarted, svc)
		}
	}
	var problems []string
	for _, p := range n.Problems {
		if len(problems) == maxNoteProblems {
			break
		}
		p = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || r == unicode.ReplacementChar {
				return ' '
			}
			return r
		}, p)
		p = strings.TrimSpace(p)
		if len(p) > maxProblemLen {
			cut := maxProblemLen
			for cut > 0 && !utf8.RuneStart(p[cut]) {
				cut--
			}
			p = p[:cut] + "…"
		}
		if p != "" {
			problems = append(problems, p)
		}
	}
	n.Restarted, n.Problems = restarted, problems
	return true
}

// startOrderAlert words a start-order note for the alerts.
func startOrderAlert(stack, host string, d map[string]any) (title, detail string) {
	list := func(k string) []string {
		var out []string
		if v, ok := d[k].([]any); ok {
			for _, x := range v {
				if s, ok := x.(string); ok {
					out = append(out, s)
				}
			}
		}
		return out
	}
	restarted, problems := list("restarted"), list("problems")
	where := stack + " on " + host
	switch {
	case len(restarted) > 0:
		title = "After Docker started, TainerHub restarted " + strings.Join(restarted, ", ") + " in " + where + " so they start after what they depend on"
	default:
		title = "After Docker started, " + where + " couldn't be started in order"
	}
	if len(problems) > 0 {
		detail = "Not done: " + strings.Join(problems, "; ") + "."
	}
	return title, detail
}
