package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/prezmc/tainerhub/internal/registry"
	"github.com/prezmc/tainerhub/internal/store"
	"github.com/prezmc/tainerhub/internal/wire"
)

// Renaming a stack. Its name is its compose project name on the host, which
// Docker uses for its containers, default network and named volumes, and
// its folder in the stacks folder. The agent does the rename in one command
// (wire.StackRename, see internal/agent/stackrename.go): stop, copy each
// volume named after the project to the new name, take the old project
// down, rename the folder, start under the new name, and undo all of it if
// a step fails. The old volumes stay on the host as a backup.
//
// Everything else TainerHub keeps about a stack (auto-update, rollback
// points, owner, moves) is tied to its ID, so only its name changes in the
// database. The hub changes it before the agent starts, which reserves the
// new name, and puts it back if the stack runs under its old name after a
// failure. Who may rename is who may edit the stack: admins, and a power
// user their own stack.

// renameReport is what renaming the stack would do, shown before it starts.
type renameReport struct {
	Host     string   `json:"host"`
	Name     string   `json:"name"`
	NewName  string   `json:"newName"`
	Blockers []string `json:"blockers"`
	Warnings []string `json:"warnings"`
	// Copy are the volumes copied to the new name; Kept the ones the stack
	// uses as they are (external, or a fixed name); Remade the ones
	// created again with the same settings (their data is elsewhere).
	Copy        []moveItem `json:"copy"`
	Kept        []string   `json:"kept"`
	Remade      []string   `json:"remade"`
	TotalBytes  int64      `json:"totalBytes"`
	SizeUnknown bool       `json:"sizeUnknown,omitempty"`
	DiskFree    int64      `json:"diskFree,omitempty"`
}

// nameBlockers lists why st can't be called name on its host, from what
// TainerHub knows without asking the host.
func nameBlockers(env moveEnv, st store.Stack, name string, stacks []store.Stack) (out []string) {
	block := func(f string, a ...any) { out = append(out, fmt.Sprintf(f, a...)) }
	hostName, hello, online := env.host(st.HostID)
	switch {
	case !wire.ValidStackName(name):
		block("Stack names use lowercase letters, digits, '-' and '_', start with a letter or digit, and are at most 63 characters.")
		return out
	case name == st.Name:
		block("The stack is called %s already.", name)
		return out
	case !online:
		block("%s is offline.", hostName)
		return out
	case hello.Stacks == nil || hello.Stacks.Error != "":
		block("Stacks aren't set up on %s.", hostName)
		return out
	case !hello.Stacks.Rename:
		block("The agent on %s is too old to rename stacks. Update it to the latest tainerhub-agent image.", hostName)
		return out
	case hello.OwnProject != "" && strings.EqualFold(hello.OwnProject, name):
		block("%s is TainerHub's own compose project on %s; choose another name.", name, hostName)
		return out
	}
	for _, o := range stacks {
		if o.HostID == st.HostID && o.Name == name && o.ID != st.ID {
			block("%s already has a stack called %s.", hostName, name)
		}
	}
	for _, c := range env.containers(st.HostID) {
		if c.Project == name {
			block("A compose project called %s is already running on %s.", name, hostName)
			break
		}
	}
	if dir := hello.Stacks.Dir; dir != "" {
		full := path.Join(dir, st.Name)
		if mentionsPath(st.Compose, full) || mentionsPath(st.Env, full) {
			block("The compose file names the stack's folder by its full path (%s). Change it to a relative path (./…) first: that path won't exist after the rename.", full)
		}
	}
	return out
}

// checkRename inspects the host and lists what blocks renaming st to name.
func checkRename(ctx context.Context, env moveEnv, st store.Stack, name string, stacks []store.Stack) renameReport {
	rep := renameReport{Name: st.Name, NewName: name, Blockers: []string{}, Warnings: []string{}, Copy: []moveItem{}, Kept: []string{}, Remade: []string{}}
	block := func(f string, a ...any) { rep.Blockers = append(rep.Blockers, fmt.Sprintf(f, a...)) }
	warn := func(f string, a ...any) { rep.Warnings = append(rep.Warnings, fmt.Sprintf(f, a...)) }

	hostName, hello, online := env.host(st.HostID)
	rep.Host = hostName
	rep.Blockers = append(rep.Blockers, nameBlockers(env, st, name, stacks)...)
	if !wire.ValidStackName(name) || name == st.Name || !online || hello == nil || hello.Stacks == nil {
		return rep
	}
	if st.RolledBackTo != nil {
		block("The stack is rolled back to older images. Return it to the latest ones first (Deploy), then rename it.")
	}
	if st.DeployedAt == nil {
		block("The stack hasn't been deployed yet. Deploy it first.")
	}
	if len(rep.Blockers) > 0 {
		return rep
	}

	src, err := inspectOn(ctx, env, st.HostID, st.Name)
	if err != nil {
		block("Couldn't inspect the stack on %s: %v", hostName, err)
		return rep
	}
	if !src.Deployed {
		block("The stack isn't deployed on %s. Deploy it first.", hostName)
		return rep
	}
	dst, err := inspectOn(ctx, env, st.HostID, name)
	if err != nil {
		block("Couldn't check %s: %v", hostName, err)
		return rep
	}
	if dst.Deployed || dst.DirFiles > 0 {
		block("%s already has a folder for %s with files in it (%s). Remove it first.", hostName, name, dst.Dir)
	}
	volumes := map[string]bool{}
	if raw, err := env.operate(ctx, st.HostID, wire.Operation{Kind: wire.OpVolumesList}); err == nil {
		var vols []wire.Volume
		if json.Unmarshal(raw, &vols) == nil {
			for _, v := range vols {
				volumes[v.Name] = true
			}
		}
	} else {
		block("Couldn't list the volumes on %s: %v", hostName, err)
	}

	prefix := st.Name + "_"
	fixed := fixedVolumes(st.Compose)
	for _, v := range src.Volumes {
		switch {
		case v.External || fixed[v.Key] || !strings.HasPrefix(v.Name, prefix):
			rep.Kept = append(rep.Kept, v.Name)
		case v.Options || (v.Driver != "" && v.Driver != "local"):
			rep.Remade = append(rep.Remade, name+"_"+strings.TrimPrefix(v.Name, prefix))
		case !v.Exists:
			// Declared but never created: nothing to copy.
		default:
			to := name + "_" + strings.TrimPrefix(v.Name, prefix)
			if volumes[to] {
				block("%s already has a volume called %s. Remove it first (it may be left from an earlier stack of that name).", hostName, to)
			}
			rep.Copy = append(rep.Copy, moveItem{Kind: wire.TransferVolume, Name: v.Name, Size: v.Size})
			if v.Size < 0 {
				rep.SizeUnknown = true
			} else {
				rep.TotalBytes += v.Size
			}
		}
	}
	rep.DiskFree = env.diskFree(st.HostID)
	if rep.DiskFree > 0 && rep.TotalBytes > 0 && rep.TotalBytes+rep.TotalBytes/10 > rep.DiskFree {
		block("%s doesn't have the room to copy the volumes: they hold %s and it has %s free.", hostName, humanBytes(rep.TotalBytes), humanBytes(rep.DiskFree))
	}

	for _, svc := range src.Services {
		if svc.Build && svc.Image == "" {
			warn("Service %s builds its image, which is named after the stack: it's built again under the new name, so the downtime includes the build.", svc.Name)
		}
	}
	var renamed []string
	for _, c := range env.containers(st.HostID) {
		if c.Project == st.Name && strings.HasPrefix(c.Name, st.Name+"-") {
			renamed = append(renamed, c.Name)
		}
	}
	sort.Strings(renamed)
	if len(renamed) > 0 {
		warn("Its containers get new names (%s becomes %s), and their history charts start again under those names. Anything outside the stack that reaches them by container name needs changing.",
			renamed[0], name+"-"+strings.TrimPrefix(renamed[0], st.Name+"-"))
	}
	return rep
}

// fixedVolumes are the keys of the volumes compose gives a name of their
// own, which stays the same under any project name. A file read from a
// project taken over names all of its volumes (root_data), so they look
// named after the project but aren't. Names with variables are left out:
// they may hold ${COMPOSE_PROJECT_NAME}.
func fixedVolumes(compose string) map[string]bool {
	var f struct {
		Volumes map[string]*struct {
			Name string `yaml:"name"`
		} `yaml:"volumes"`
	}
	out := map[string]bool{}
	if yaml.Unmarshal([]byte(compose), &f) != nil {
		return out
	}
	for k, v := range f.Volumes {
		if v != nil && v.Name != "" && !strings.Contains(v.Name, "$") {
			out[k] = true
		}
	}
	return out
}

// mentionsPath reports whether s contains path p followed by anything but
// more of a name (so /stacks/web doesn't match /stacks/web2).
func mentionsPath(s, p string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], p)
		if j < 0 {
			return false
		}
		end := i + j + len(p)
		if end == len(s) {
			return true
		}
		c := s[end]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return true
		}
		i = end
	}
}

// renameCheck answers GET /api/stacks/{sid}/rename?name=: what renaming the
// stack would do, and anything in the way.
func (s *Server) renameCheck(w http.ResponseWriter, r *http.Request) {
	st, ok := s.loadStack(w, r)
	if !ok {
		return
	}
	stacks, err := s.aus().ListStacks(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	writeJSON(w, http.StatusOK, checkRename(r.Context(), regEnv{s}, st, name, stacks))
}

// startRename answers POST /api/stacks/{sid}/rename {"name": ...}: it
// checks again and runs the rename as a job.
func (s *Server) startRename(w http.ResponseWriter, r *http.Request) {
	st, ok := s.loadStack(w, r)
	if !ok {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	stacks, err := s.aus().ListStacks(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	env := regEnv{s}
	rep := checkRename(r.Context(), env, st, name, stacks)
	if len(rep.Blockers) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": rep.Blockers[0], "report": rep})
		return
	}
	u := userFrom(r)
	j, started := s.jobs.start(&job{StackID: st.ID, Stack: st.Name, HostID: st.HostID, Host: rep.Host, Action: "rename", Actor: u.Username})
	if !started {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a " + j.Action + " is already running for this stack", "jobId": j.ID})
		return
	}
	// The new name is the stack's from now: no one can take it meanwhile.
	if err := s.aus().RenameStack(r.Context(), st.ID, name); err != nil {
		j.finish(err.Error())
		if errors.Is(err, store.ErrConflict) {
			jsonErr(w, http.StatusConflict, rep.Host+" already has a stack called "+name)
			return
		}
		s.notFoundOr(w, err)
		return
	}
	actor := s.requestActor(r)
	go func() {
		j.finish(s.runRename(env, st, name, rep, j, actor))
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"jobId": j.ID})
}

// runRename has the agent rename st to name, which the database already
// calls it, with the output going to j. It returns the error to show (""
// for none), after putting the old name back if the stack kept it.
func (s *Server) runRename(env moveEnv, st store.Stack, name string, rep renameReport, j *job, actor jobActor) string {
	// The rename outlives the request; the agent has its own limits.
	ctx := context.Background()
	out := jobWriter{j}
	say := func(f string, a ...any) { _, _ = fmt.Fprintf(out, f+"\n", a...) }
	err := env.stack(ctx, st.HostID, wire.StackCommand{Action: wire.StackRename, Name: st.Name, NewName: name, StackID: st.ID, Restricted: st.Restricted}, out)
	final := ""
	if err != nil {
		final = err.Error()
		if errors.Is(err, registry.ErrOffline) {
			final = "the host is offline"
		}
		if s.settleRename(ctx, env, st, name, say) == st.Name && !strings.Contains(final, "its old name") {
			final += "; the stack keeps its old name " + st.Name
		}
	} else {
		s.Reg.AddActivity(registry.Activity{Kind: "user", Action: "stack.renamed", HostID: st.HostID, Host: rep.Host, Container: name, Actor: actor.Name})
	}
	copied := make([]string, 0, len(rep.Copy))
	for _, it := range rep.Copy {
		copied = append(copied, it.Name)
	}
	detail := map[string]any{"host": rep.Host, "to": name, "volumes": copied}
	if final != "" {
		detail["error"] = final
	}
	e := store.AuditEntry{Actor: actor.Audit, UserID: actor.UserID, Action: "stack.rename", Target: rep.Host + "/" + st.Name, IP: actor.IP, HostIDs: []string{st.HostID}}
	e.Detail, _ = json.Marshal(detail)
	actx, cancel := context.WithTimeout(ctx, 10*time.Second)
	s.writeAudit(actx, e)
	cancel()
	s.HostsChanged()
	return final
}

// settleRename works out, after a rename that failed or lost touch with
// the agent, which name the stack's folder has on the host now, and gives
// the stack that name in the database. It returns the name it kept.
func (s *Server) settleRename(ctx context.Context, env moveEnv, st store.Stack, name string, say func(string, ...any)) string {
	ictx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	old, oerr := inspectOn(ictx, env, st.HostID, st.Name)
	cur, nerr := inspectOn(ictx, env, st.HostID, name)
	switch {
	case oerr == nil && nerr == nil && old.Deployed && !cur.Deployed:
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := s.aus().RenameStack(dctx, st.ID, st.Name); err != nil {
			say("The stack's folder is %s again, but TainerHub couldn't give it its old name back: %v. It's listed as %s.", st.Name, err, name)
			return name
		}
		return st.Name
	case nerr == nil && cur.Deployed:
		say("The stack's folder on the host is called %s now, so TainerHub keeps that name.", name)
	default:
		say("TainerHub couldn't tell which name the stack has on the host now; it's listed as %s. Check the host's Stacks page before doing anything else with it.", name)
	}
	return name
}
