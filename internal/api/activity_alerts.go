package api

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/prezmc/tainerhub/internal/store"
)

// Activity alerts: what people do, as the audit log records it, passed to
// the monitor as notices (stack deployed, user invited…) or as failures
// that stay open until the next try works (a deploy, a manual update).
// Automatic updates and failed moves have their own alerts (see
// alertFromAudit and the move handlers).

// activityVerbs: the audit actions that become notices, by rule, with
// what they say ("ann deployed stack app on nas").
var activityVerbs = map[string]struct{ rule, verb string }{
	"stack.created":      {"stackActivity", "created stack"},
	"stack.updated":      {"stackActivity", "edited stack"},
	"stack.forgotten":    {"stackActivity", "stopped managing stack"},
	"stack.deploy":       {"stackActivity", "deployed stack"},
	"stack.pull":         {"stackActivity", "pulled and redeployed stack"},
	"stack.start":        {"stackActivity", "started stack"},
	"stack.stop":         {"stackActivity", "stopped stack"},
	"stack.restart":      {"stackActivity", "restarted stack"},
	"stack.down":         {"stackActivity", "took down stack"},
	"stack.remove":       {"stackActivity", "removed stack"},
	"stack.rolled_back":  {"stackActivity", "rolled back stack"},
	"stack.remove_dir":   {"stackActivity", "deleted the folder of stack"},
	"stack.rename":       {"stackActivity", "renamed stack"},
	"container.start":    {"containerActivity", "started"},
	"container.stop":     {"containerActivity", "stopped"},
	"container.restart":  {"containerActivity", "restarted"},
	"container.kill":     {"containerActivity", "killed"},
	"container.pause":    {"containerActivity", "paused"},
	"container.unpause":  {"containerActivity", "unpaused"},
	"container.remove":   {"containerActivity", "removed"},
	"container.create":   {"containerActivity", "created container"},
	"container.recreate": {"containerActivity", "updated (pull & recreate)"},

	"container.remove_with_volumes": {"containerActivity", "removed, with its volumes,"},
	"container.remove_volumes":      {"containerActivity", "removed the volumes of"},
	"image.remove":                  {"containerActivity", "removed image"},
	"image.pull":                    {"containerActivity", "pulled image"},
	"volume.remove":                 {"containerActivity", "removed volume"},
	"volume.create_share":           {"containerActivity", "created network share volume"},
	"network.remove":                {"containerActivity", "removed network"},

	"stack.move_started":               {"moveActivity", "started moving stack"},
	"stack.moved":                      {"moveActivity", "moved stack"},
	"stack.move_leftovers_removed":     {"moveActivity", "deleted the old copy of stack"},
	"container.move_started":           {"moveActivity", "started moving"},
	"container.moved":                  {"moveActivity", "moved"},
	"container.move_leftovers_removed": {"moveActivity", "deleted the old copy of"},

	"host.removed":             {"hostActivity", "removed host"},
	"host.renamed":             {"hostActivity", "renamed a host to"},
	"host.update":              {"hostActivity", "updated the agent on"},
	"host.docker_upgrade":      {"hostActivity", "updated Docker Engine on"},
	"host.os_upgrade":          {"hostActivity", "updated OS packages on"},
	"host.join_token_issued":   {"hostActivity", "made a link to add a host:"},
	"host.install_share_tools": {"hostActivity", "installed network share tools on"},

	"user.invited":        {"userActivity", "invited a new user:"},
	"user.joined":         {"userActivity", "joined:"},
	"user.removed":        {"userActivity", "removed user"},
	"user.invite_revoked": {"userActivity", "revoked an invite:"},

	"user.role_changed":          {"securityChange", "changed the role of"},
	"user.hosts_changed":         {"securityChange", "changed the hosts of"},
	"passkey.added":              {"securityChange", "added a passkey"},
	"passkey.removed":            {"securityChange", "removed a passkey"},
	"recovery_codes.regenerated": {"securityChange", "made new recovery codes"},
	"password.changed":           {"securityChange", "changed their password"},
	"password.set":               {"securityChange", "set a password"},
	"token.created":              {"securityChange", "created API token"},
	"token.revoked":              {"securityChange", "revoked API token"},
	"settings.sign_in":           {"securityChange", "changed the sign-in settings"},
	"settings.https_on":          {"securityChange", "turned HTTPS on"},
	"settings.https_off":         {"securityChange", "turned HTTPS off"},
	"setup.owner_created":        {"securityChange", "set up TainerHub as its owner"},
	"sessions.signed_out_others": {"securityChange", "signed out their other sessions"},

	"alerts.rules_changed":   {"settingsActivity", "changed the alert rules"},
	"alerts.channel_added":   {"settingsActivity", "added alert channel"},
	"alerts.channel_changed": {"settingsActivity", "changed alert channel"},
	"alerts.channel_removed": {"settingsActivity", "removed alert channel"},
	"registry.added":         {"settingsActivity", "added registry login"},
	"registry.updated":       {"settingsActivity", "changed registry login"},
	"registry.removed":       {"settingsActivity", "removed registry login"},
	"settings.changed":       {"settingsActivity", "changed settings"},
	"update.auto_settings":   {"settingsActivity", "changed the automatic update settings"},
	"update.auto_enabled":    {"settingsActivity", "turned on automatic updates for"},
	"update.auto_disabled":   {"settingsActivity", "turned off automatic updates for"},
	"prune.auto_settings":    {"settingsActivity", "changed the automatic prune settings"},
}

// failureRules: audit actions whose failure stays open as an alert until
// the next one works, with what failed.
var failureRules = map[string]struct{ rule, what string }{
	"stack.deploy":       {"deployFailed", "Deploying stack"},
	"stack.pull":         {"deployFailed", "Pulling and redeploying stack"},
	"stack.start":        {"deployFailed", "Starting stack"},
	"stack.stop":         {"deployFailed", "Stopping stack"},
	"stack.restart":      {"deployFailed", "Restarting stack"},
	"stack.down":         {"deployFailed", "Taking down stack"},
	"stack.remove":       {"deployFailed", "Removing stack"},
	"stack.rolled_back":  {"deployFailed", "Rolling back stack"},
	"container.recreate": {"manualUpdateFailed", "Updating"},
}

// alertActivity passes one audit entry to the monitor, if it's something
// alerts cover.
func (s *Server) alertActivity(ctx context.Context, e store.AuditEntry) {
	if s.Mon == nil {
		return
	}
	if e.Action == "login.failed" {
		ctx := context.WithoutCancel(ctx)
		go func() { s.Mon.SignInFailed(ctx, s.accountName(ctx, e.Target)) }()
		return
	}
	var d map[string]any
	_ = json.Unmarshal(e.Detail, &d)
	errText, _ := d["error"].(string)
	hostID := ""
	if len(e.HostIDs) > 0 {
		hostID = e.HostIDs[0]
	}
	host, name := "", e.Target
	if h, n, ok := strings.Cut(e.Target, "/"); ok && hostID != "" {
		host, name = h, n
	} else if hostID != "" {
		host, name = e.Target, ""
	}
	where := name
	if host != "" && name != "" {
		where = name + " on " + host
	} else if host != "" {
		where = host
	}
	person := e.UserID != nil // not an automatic update
	ctx = context.WithoutCancel(ctx)

	if e.Action == "prune.auto" {
		title, detail := pruneAlert(host, d)
		go s.Mon.Activity(ctx, "containerActivity", hostID, host, "", title, detail)
		return
	}

	if e.Action == "stack.start_order" {
		title, detail := startOrderAlert(name, host, d)
		go s.Mon.Activity(ctx, "stackActivity", hostID, host, name, title, detail)
		return
	}

	if f, ok := failureRules[e.Action]; ok && person {
		go s.Mon.Outcome(ctx, f.rule, hostID, host, name, f.what+" "+where+" failed", errText)
	}
	a, ok := activityVerbs[e.Action]
	if !ok || (!person && a.rule != "hostActivity") {
		return
	}
	if errText != "" {
		if _, opened := failureRules[e.Action]; opened {
			return // the failure alert says it
		}
		if strings.HasSuffix(e.Action, ".move_failed") {
			return
		}
	}
	title := strings.TrimSpace(e.Actor + " " + a.verb + " " + where)
	detail := ""
	if errText != "" {
		title = strings.TrimSpace(e.Actor+" tried: "+a.verb+" "+where) + ", and it failed"
		detail = errText
	}
	switch e.Action {
	case "setup.owner_created":
		title = e.Actor + " " + a.verb
	case "host.renamed":
		if from, _ := d["from"].(string); from != "" {
			detail = "It was called " + from + "."
		}
	case "user.role_changed":
		from, _ := d["from"].(string)
		to, _ := d["to"].(string)
		if to != "" {
			detail = "From " + from + " to " + to + "."
		}
	case "stack.moved", "container.moved":
		to, _ := d["to"].(string)
		from, _ := d["from"].(string)
		title = strings.TrimSpace(e.Actor + " " + a.verb + " " + name + " from " + from + " to " + to)
	case "stack.move_started", "container.move_started", "stack.rename":
		if to, _ := d["to"].(string); to != "" {
			title += " to " + to
		}
	}
	go s.Mon.Activity(ctx, a.rule, hostID, host, name, title, detail)
}

// accountName is the account a failed sign-in tried, as the account is
// spelled, or "" when no account has that name. Only account names go into
// the sign-in notice: whatever else was typed (a password by mistake, or
// text made to look like a link in a chat channel) is only counted.
func (s *Server) accountName(ctx context.Context, name string) string {
	if name == "" {
		return ""
	}
	look := s.userByName
	if look == nil {
		if s.Store == nil {
			return ""
		}
		look = s.Store.UserByUsername
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u, err := look(ctx, name)
	if err != nil {
		return ""
	}
	return u.Username
}
