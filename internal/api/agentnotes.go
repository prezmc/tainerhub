package api

import (
	"context"
	"encoding/json"
	"strings"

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
	if json.Unmarshal([]byte(ev.Detail), &n) != nil || n.Stack == "" {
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
