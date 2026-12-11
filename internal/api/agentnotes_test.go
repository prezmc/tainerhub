package api

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/prezmc/tainerhub/internal/wire"
)

func TestAgentNoteDropsBadNames(t *testing.T) {
	x := newAutoRig(t)
	note := func(v any) wire.DockerEvent {
		b, _ := json.Marshal(v)
		return wire.DockerEvent{Action: "start_order", Detail: string(b)}
	}
	// A stack name that isn't one: no audit row at all.
	for _, stack := range []string{"", "../etc", "Web App", "a\nb", strings.Repeat("a", 64)} {
		x.s.AgentNote(autoHostA, note(map[string]any{"stack": stack, "restarted": []string{"web"}}))
	}
	if len(x.audit) != 0 {
		t.Fatalf("bad stack names were recorded: %+v", x.audit)
	}

	restarted := []string{"web", "bad name", "-x", "db\n", strings.Repeat("s", 129)}
	for i := 0; i < 80; i++ {
		restarted = append(restarted, "svc"+strings.Repeat("x", i%5))
	}
	problems := []string{"db: never \x1b[31mready\u0007", strings.Repeat("é", 400), "  "}
	for i := 0; i < 40; i++ {
		problems = append(problems, "p")
	}
	x.s.AgentNote(autoHostA, note(map[string]any{"stack": "shop", "restarted": restarted, "problems": problems}))
	if len(x.audit) != 1 {
		t.Fatalf("want one audit row, got %d", len(x.audit))
	}
	e := x.audit[0]
	if !strings.HasSuffix(e.Target, "/shop") {
		t.Errorf("target %q", e.Target)
	}
	var d struct{ Restarted, Problems []string }
	if err := json.Unmarshal(e.Detail, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Restarted) != maxNoteServices || d.Restarted[0] != "web" {
		t.Errorf("restarted: %d entries, first %q", len(d.Restarted), d.Restarted[0])
	}
	for _, s := range d.Restarted {
		if !wire.ValidContainerRef(s) {
			t.Errorf("kept bad service name %q", s)
		}
	}
	if len(d.Problems) != maxNoteProblems {
		t.Errorf("problems: %d entries", len(d.Problems))
	}
	for _, p := range d.Problems {
		if strings.ContainsAny(p, "\x1b\u0007\n") || len(p) > maxProblemLen+len("…") || strings.TrimSpace(p) == "" {
			t.Errorf("problem not cleaned: %q", p)
		}
	}
	if !strings.HasSuffix(d.Problems[1], "…") || !utf8.ValidString(d.Problems[1]) {
		t.Errorf("long problem not cut at a character: %q", d.Problems[1])
	}
}
