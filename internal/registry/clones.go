package registry

import (
	"sort"
	"time"
)

// A host's agent certificate copied to a second machine (a cloned VM, a
// restored backup running beside the original) makes the two connect in
// turn: each new connection replaces the other, so commands land on
// either. Replacement is normal on its own (an agent reconnecting after a
// network blip), so only repeated replacement between different addresses
// is reported.
const (
	// CloneWindow is how far back replacements are counted, and how often
	// one host is reported at most.
	CloneWindow = 10 * time.Minute
	// CloneReplacements is how many replacements from a different address
	// within CloneWindow are reported.
	CloneReplacements = 3
)

// replacement is one connection replacing another from a different address.
type replacement struct {
	at       time.Time
	from, to string
}

type replHistory struct {
	recent []replacement
	told   time.Time
}

// noteReplacement records that a connection from to replaced one from
// from, and reports the host through OnCloned when that has happened
// CloneReplacements times within CloneWindow (at most once per window).
func (r *Registry) noteReplacement(hostID, name, from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	now := r.clock()
	r.replMu.Lock()
	if r.repl == nil {
		r.repl = map[string]*replHistory{}
	}
	h := r.repl[hostID]
	if h == nil {
		h = &replHistory{}
		r.repl[hostID] = h
	}
	keep := h.recent[:0]
	for _, e := range h.recent {
		if now.Sub(e.at) < CloneWindow {
			keep = append(keep, e)
		}
	}
	h.recent = append(keep, replacement{at: now, from: from, to: to})
	report := len(h.recent) >= CloneReplacements && (h.told.IsZero() || now.Sub(h.told) >= CloneWindow)
	var addrs []string
	if report {
		h.told = now
		seen := map[string]bool{}
		for _, e := range h.recent {
			for _, a := range []string{e.from, e.to} {
				if !seen[a] {
					seen[a] = true
					addrs = append(addrs, a)
				}
			}
		}
		sort.Strings(addrs)
	}
	n := len(h.recent)
	r.replMu.Unlock()
	if report && r.OnCloned != nil {
		// Off the connection's goroutine: the hook may write to the database.
		go r.OnCloned(hostID, name, addrs, n)
	}
}
