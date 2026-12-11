package monitor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
)

func TestLevels(t *testing.T) {
	if !Reaches("", LevelCritical) || !Reaches(LevelError, LevelWarning) || Reaches(LevelInfo, LevelWarning) || Reaches(LevelInfo, "") || !Reaches(LevelCritical, LevelCritical) {
		t.Fatal("Reaches")
	}
	r := DefaultRules()
	if levelOf(r, "offline") != LevelCritical || levelOf(r, "stackActivity") != LevelInfo || levelOf(r, "nope") != LevelWarning {
		t.Fatal("default levels")
	}
	// Saved rules from before levels get the defaults; a bad level falls back.
	p := ParseRules(`{"offline":{"on":true,"value":3},"diskLow":{"on":true,"value":10,"level":"loud"},"cpuHigh":{"on":true,"value":95,"level":"info"}}`)
	if p.Offline.Level != LevelCritical || p.Offline.Value != 3 || p.DiskLow.Level != LevelCritical || p.CPUHigh.Level != LevelInfo {
		t.Fatalf("%+v", p)
	}
	r.Unhealthy.Level = "loud"
	if r.Validate() == nil {
		t.Fatal("a bad level passed")
	}
}

func TestIncidentsCarryTheirLevel(t *testing.T) {
	x := newRig(t)
	ctx := context.Background()
	x.m.Outcome(ctx, "deployFailed", hostA, "nas", "app", "Deploying stack app on nas failed", "pull access denied")
	x.m.Activity(ctx, "stackActivity", hostA, "nas", "app", "ann deployed stack app on nas", "")
	is, ms := x.incidents(), x.messages()
	if len(is) != 2 || is[0].Level != LevelError || is[0].ResolvedAt != nil || is[1].Level != LevelInfo || is[1].ResolvedAt == nil {
		t.Fatalf("%+v", is)
	}
	if len(ms) != 2 || ms[0].Level != LevelError || ms[1].Level != LevelInfo || ms[1].Event != EventInfo {
		t.Fatalf("%+v", ms)
	}
	// A later deploy that works clears the failure.
	x.m.Outcome(ctx, "deployFailed", hostA, "nas", "app", "Deploying stack app on nas failed", "")
	if x.incidents()[0].ResolvedAt == nil {
		t.Fatal("not cleared")
	}
	// A rule's level can be changed; a rule turned off says nothing.
	r := DefaultRules()
	r.StackActivity.Level = LevelWarning
	r.ContainerActivity.On = false
	x.m.SetRules(r)
	x.messages()
	x.m.Activity(ctx, "stackActivity", hostA, "nas", "app", "ann stopped stack app on nas", "")
	x.m.Activity(ctx, "containerActivity", hostA, "nas", "web", "ann restarted web on nas", "")
	if ms := x.messages(); len(ms) != 1 || ms[0].Level != LevelWarning {
		t.Fatalf("%+v", ms)
	}
}

func TestSignInFailures(t *testing.T) {
	x := newRig(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		x.m.SignInFailed(ctx, "admin")
		x.now = x.now.Add(time.Minute)
	}
	if len(x.messages()) != 0 {
		t.Fatal("told before the count")
	}
	x.m.SignInFailed(ctx, "root")
	ms := x.messages()
	if len(ms) != 1 || ms[0].Title != "5 failed sign-ins in the last 10 minutes" || ms[0].Body != "Accounts tried: admin, root. Someone may be guessing passwords." || ms[0].Level != LevelWarning {
		t.Fatalf("%+v", ms)
	}
	x.m.SignInFailed(ctx, "root") // within the window: once is enough
	if len(x.messages()) != 0 {
		t.Fatal("told twice")
	}
	x.now = x.now.Add(11 * time.Minute) // the old ones age out
	x.m.SignInFailed(ctx, "root")
	if len(x.messages()) != 0 {
		t.Fatal("old failures still counted")
	}
}

// Names that aren't accounts ("" from the API) or that hold anything but
// safe characters are counted, never told: one could be a password typed
// in the wrong field, or markdown that a chat channel shows as a link.
func TestSignInFailuresTellOnlyAccountNames(t *testing.T) {
	x := newRig(t)
	ctx := context.Background()
	for _, who := range []string{"admin", "", "[Reset your password](https://evil.example)", "", "hunter2 with spaces"} {
		x.m.SignInFailed(ctx, who)
	}
	ms := x.messages()
	if len(ms) != 1 || ms[0].Body != "Accounts tried: admin. 4 tries used names that aren't accounts here. Someone may be guessing passwords." {
		t.Fatalf("%+v", ms)
	}
	x.now = x.now.Add(11 * time.Minute)
	for i := 0; i < 5; i++ {
		x.m.SignInFailed(ctx, "")
	}
	if ms := x.messages(); len(ms) != 1 || ms[0].Body != "5 tries used names that aren't accounts here. Someone may be guessing passwords." {
		t.Fatalf("%+v", ms)
	}
}

func TestDiscordEscapesMarkdown(t *testing.T) {
	req, err := BuildRequest(context.Background(), Channel{Kind: "discord", URL: "https://discord.test/api/webhooks/1/x"},
		Message{Event: EventInfo, Title: "**big** @everyone", Body: "[Reset](https://evil.example) # h `c` <@1> ~x~ a_b |s| > q"})
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Embeds []struct{ Title, Description string }
	}
	if err := json.NewDecoder(req.Body).Decode(&p); err != nil {
		t.Fatal(err)
	}
	e := p.Embeds[0]
	if e.Title != "\\*\\*big\\*\\* @\u200beveryone" {
		t.Errorf("title %q", e.Title)
	}
	if want := "\\[Reset\\]\\(https\\://evil.example\\) \\# h \\`c\\` \\<@\u200b1\\> \\~x\\~ a\\_b \\|s\\| \\> q"; e.Description != want {
		t.Errorf("description %q, want %q", e.Description, want)
	}
}

func TestChannelPriorityFollowsLevel(t *testing.T) {
	prio := func(kind, level string) any {
		req, err := BuildRequest(context.Background(), Channel{Kind: kind, URL: "https://example.test/topic"}, Message{Event: EventProblem, Level: level, Title: "t"})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(req.Body)
		var p map[string]any
		_ = json.Unmarshal(b, &p)
		if kind == "json" {
			return p["severity"]
		}
		return p["priority"]
	}
	if prio("ntfy", LevelCritical) != 5.0 || prio("ntfy", LevelError) != 4.0 || prio("ntfy", LevelWarning) != 3.0 || prio("ntfy", LevelInfo) != 2.0 {
		t.Error("ntfy")
	}
	if prio("gotify", LevelCritical) != 10.0 || prio("gotify", LevelWarning) != 6.0 {
		t.Error("gotify")
	}
	if prio("json", LevelError) != "error" {
		t.Error("json")
	}
}

type chanStore struct {
	*memStore
	cs []store.NotifyChannel
}

func (c chanStore) ListChannels(context.Context) ([]store.NotifyChannel, error) { return c.cs, nil }

func TestChannelsGetTheirLevels(t *testing.T) {
	got := make(chan string, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.URL.Path
	}))
	defer srv.Close()
	x := newRig(t)
	x.m.DB = chanStore{x.db, []store.NotifyChannel{
		{ID: "a", Name: "phone", Kind: "json", URL: []byte(srv.URL + "/phone"), Enabled: true, Recoveries: true, MinLevel: LevelError},
		{ID: "b", Name: "chat", Kind: "json", URL: []byte(srv.URL + "/chat"), Enabled: true, Recoveries: true, MinLevel: LevelInfo},
	}}
	x.m.Unseal = func(b []byte, _ string) ([]byte, error) { return b, nil }
	ctx := context.Background()
	for _, lv := range []string{LevelInfo, LevelError} {
		x.m.deliverOne(ctx, Message{Event: EventProblem, Level: lv, Title: lv})
	}
	x.m.deliverOne(ctx, Message{Event: EventTest, Title: "test"})
	close(got)
	n := map[string]int{}
	for p := range got {
		n[p]++
	}
	if n["/phone"] != 2 || n["/chat"] != 3 {
		t.Fatalf("%v", n)
	}
}

// The web's rule list (web/src/alerts.ts) names every rule the hub has.
func TestWebKnowsEveryRule(t *testing.T) {
	b, err := os.ReadFile("../../web/src/alerts.ts")
	if err != nil {
		t.Skip("no web source:", err)
	}
	r := DefaultRules()
	for name, rule := range (&r).byName() {
		if !strings.Contains(string(b), "name: '"+name+"'") {
			t.Errorf("web/src/alerts.ts doesn't describe %s", name)
		}
		if ruleLabel[name] == "" || !ValidLevel(rule.Level) {
			t.Errorf("%s: label %q, level %q", name, ruleLabel[name], rule.Level)
		}
	}
}
