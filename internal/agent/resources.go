package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Operate runs one whitelisted resource operation and returns its JSON result.
func (d *SocketDocker) Operate(ctx context.Context, op wire.Operation) (any, error) {
	if err := wire.ValidOperation(op); err != nil {
		return nil, err
	}
	switch op.Kind {
	case wire.OpContainerInspect:
		return d.inspect(ctx, op.Target)
	case wire.OpImagesList:
		return d.images(ctx)
	case wire.OpImagePull:
		return d.pull(ctx, op.Arg, op.Auth)
	case wire.OpImageRemove:
		return nil, d.removeImage(ctx, op.Target, op.Arg == wire.ImageRemoveForce)
	case wire.OpImagesPrune:
		if op.Arg == "all" {
			return d.pruneAllImages(ctx)
		}
		// Only untagged images are dangling, so the images kept for stack
		// rollbacks (tagged tainerhub-rollback/…) are never pruned here.
		return d.prune(ctx, "/images/prune", map[string][]string{"dangling": {"true"}}, "ImagesDeleted")
	case wire.OpVolumesList:
		return d.volumes(ctx)
	case wire.OpVolumeRemove:
		return nil, d.remove(ctx, "/volumes/"+url.PathEscape(op.Target))
	case wire.OpVolumeCreateShare:
		return d.createShare(ctx, op.Share)
	case wire.OpHostInstallShareTools:
		return d.installShareTools(ctx, op.Arg)
	case wire.OpVolumesPrune:
		if op.Arg == "all" {
			return d.pruneAllVolumes(ctx)
		}
		return d.pruneAnonymousVolumes(ctx)
	case wire.OpNetworksList:
		return d.networks(ctx)
	case wire.OpBindsList:
		return d.binds(ctx)
	case wire.OpNetworkRemove:
		return nil, d.remove(ctx, "/networks/"+url.PathEscape(op.Target))
	case wire.OpContainerRemoveVolumes:
		names, _ := wire.RemoveVolumeNames(op.Arg) // validated above
		if err := d.guardSelf(ctx, op.Target); err != nil {
			return nil, err
		}
		return d.removeWithVolumes(ctx, op.Target, names)
	case wire.OpSelfUpdate:
		mount := map[string]string{wire.SelfUpdateAddCgroupMount: "cgroup", wire.SelfUpdateAddNetMount: "net"}[op.Arg]
		return d.selfUpdate(ctx, mount, op.Auth)
	case wire.OpDockerPlan:
		return d.dockerPlan(ctx)
	case wire.OpDockerUpgrade:
		return d.dockerUpgrade(ctx)
	case wire.OpHostOSStatus:
		return d.osStatus(ctx)
	case wire.OpHostOSUpgrade:
		return d.osUpgrade(ctx, op.Arg)
	case wire.OpHostReboot:
		return nil, d.reboot(ctx)
	case wire.OpImagesCheckUpdates:
		done := d.hubChecks.begin()
		r, err := d.checkUpdates(ctx, op.Auth)
		if err == nil {
			d.updates.set(r)
		}
		done(err == nil)
		return r, err
	case wire.OpRegistryLogin:
		return d.registryLogin(ctx, op.Auth[0])
	case wire.OpContainerRecreate:
		// Recreating stops the old container first: for the agent itself
		// that ends the operation half done, and for the hub it cuts
		// everyone off. Updates to them go through Hosts → Updates.
		if err := d.guardSelf(ctx, op.Target); err != nil {
			return nil, err
		}
		r, err := d.recreate(ctx, op.Target, op.Auth)
		if err == nil {
			_ = d.refreshUpdates(ctx, op.Auth) // the badge should go away now
		}
		return r, err
	case wire.OpHostDirStat:
		return d.StatHostDir(ctx, op.Target)
	case wire.OpHostDirClear:
		if !received.has(op.Target) {
			return nil, fmt.Errorf("%s wasn't copied to this host by TainerHub since the agent started: not clearing it", op.Target)
		}
		return nil, d.ClearHostDir(ctx, op.Target)
	case wire.OpFoldersMeasure:
		return nil, d.measureContainerFolders(ctx, op.Target)
	case wire.OpBuildCacheSize:
		return d.buildCacheSize(ctx)
	case wire.OpBuildCachePrune:
		return d.pruneBuildCache(ctx)
	case wire.OpContainersPrune:
		days, _ := wire.PruneDays(op.Arg) // checked above
		return d.pruneStoppedContainers(ctx, time.Duration(days)*24*time.Hour, time.Now())
	case wire.OpNetworksPrune:
		return d.prune(ctx, "/networks/prune", nil, "NetworksDeleted")
	case wire.OpContainerExport:
		return d.ExportContainer(ctx, op.Target)
	case wire.OpContainerCreate:
		return d.CreateContainer(ctx, op.Create)
	}
	return nil, errors.New("unknown operation")
}

func (d *SocketDocker) remove(ctx context.Context, path string) error {
	resp, err := d.do(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (d *SocketDocker) prune(ctx context.Context, path string, filters map[string][]string, listKey string) (wire.PruneResult, error) {
	var q url.Values
	if len(filters) > 0 {
		f, _ := json.Marshal(filters)
		q = url.Values{"filters": {string(f)}}
	}
	resp, err := d.do(ctx, http.MethodPost, path, q)
	if err != nil {
		return wire.PruneResult{}, err
	}
	defer resp.Body.Close()
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return wire.PruneResult{}, err
	}
	var res wire.PruneResult
	var deleted []json.RawMessage
	_ = json.Unmarshal(raw[listKey], &deleted)
	res.Deleted = len(deleted)
	_ = json.Unmarshal(raw["SpaceReclaimed"], &res.Reclaimed)
	return res, nil
}

// pull streams the Engine's progress messages to the end and reports the
// final status, or the first error. A login in auths for ref's registry is
// passed to Docker for this pull only.
func (d *SocketDocker) pull(ctx context.Context, ref string, auths []wire.RegistryAuth) (wire.PullResult, error) {
	resp, err := d.do(withRegistryAuth(ctx, auths, ref), http.MethodPost, "/images/create", url.Values{"fromImage": {ref}})
	if err != nil {
		return wire.PullResult{}, err
	}
	defer resp.Body.Close()
	var last string
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var m struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Error != "" {
			return wire.PullResult{}, errors.New(m.Error)
		}
		if m.Status != "" && !strings.HasPrefix(m.Status, "Downloading") && !strings.HasPrefix(m.Status, "Extracting") {
			last = m.Status
		}
	}
	if err := sc.Err(); err != nil {
		return wire.PullResult{}, err
	}
	return wire.PullResult{Status: last}, nil
}

// usage maps image IDs, volume names and network names to the containers using them.
type usage struct{ images, volumes, networks map[string][]string }

func (d *SocketDocker) usage(ctx context.Context) (usage, error) {
	var raw []struct {
		Names   []string
		ImageID string
		Mounts  []struct {
			Type string
			Name string
		}
		NetworkSettings struct {
			Networks map[string]json.RawMessage
		}
	}
	u := usage{map[string][]string{}, map[string][]string{}, map[string][]string{}}
	if err := d.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}}, &raw); err != nil {
		return u, err
	}
	for _, c := range raw {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		u.images[c.ImageID] = append(u.images[c.ImageID], name)
		for _, m := range c.Mounts {
			if m.Type == "volume" && m.Name != "" {
				u.volumes[m.Name] = append(u.volumes[m.Name], name)
			}
		}
		for n := range c.NetworkSettings.Networks {
			u.networks[n] = append(u.networks[n], name)
		}
	}
	return u, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	sort.Strings(s)
	return s
}

func (d *SocketDocker) images(ctx context.Context) ([]wire.Image, error) {
	u, err := d.usage(ctx)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID       string `json:"Id"`
		RepoTags []string
		Size     int64
		Created  int64
	}
	if err := d.getJSON(ctx, "/images/json", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]wire.Image, 0, len(raw))
	for _, im := range raw {
		tags := []string{}
		for _, t := range im.RepoTags {
			if t != "<none>:<none>" {
				tags = append(tags, t)
			}
		}
		out = append(out, wire.Image{ID: im.ID, Tags: tags, Size: im.Size, Created: im.Created, UsedBy: nonNil(u.images[im.ID]), KeptFor: keptFor(tags)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out, nil
}

func (d *SocketDocker) volumes(ctx context.Context) ([]wire.Volume, error) {
	u, err := d.usage(ctx)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Volumes []struct {
			Name       string
			Driver     string
			Mountpoint string
			CreatedAt  string
			Labels     map[string]string
			Options    map[string]string // may hold a share's password: never sent on
		}
	}
	if err := d.getJSON(ctx, "/volumes", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]wire.Volume, 0, len(raw.Volumes))
	for _, v := range raw.Volumes {
		out = append(out, wire.Volume{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint, Created: v.CreatedAt,
			Project: v.Labels["com.docker.compose.project"], UsedBy: nonNil(u.volumes[v.Name]),
			Share: wire.ShareFromOptions(v.Driver, v.Options)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (d *SocketDocker) networks(ctx context.Context) ([]wire.Network, error) {
	u, err := d.usage(ctx)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID       string `json:"Id"`
		Name     string
		Driver   string
		Scope    string
		Internal bool
		Labels   map[string]string
	}
	if err := d.getJSON(ctx, "/networks", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]wire.Network, 0, len(raw))
	for _, n := range raw {
		builtin := n.Name == "bridge" || n.Name == "host" || n.Name == "none"
		out = append(out, wire.Network{ID: n.ID, Name: n.Name, Driver: n.Driver, Scope: n.Scope, Internal: n.Internal, Builtin: builtin,
			Project: n.Labels["com.docker.compose.project"], UsedBy: nonNil(u.networks[n.Name])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (d *SocketDocker) inspect(ctx context.Context, id string) (wire.ContainerDetail, error) {
	var r struct {
		ID      string `json:"Id"`
		Name    string
		Created string
		Image   string
		State   struct {
			Status     string
			StartedAt  string
			FinishedAt string
			ExitCode   int
			OOMKilled  bool
			Error      string
			Health     *struct {
				Status        string
				FailingStreak int
				Log           []struct {
					Start    string
					End      string
					ExitCode int
					Output   string
				}
			}
		}
		Config struct {
			User       string
			Env        []string
			Cmd        []string
			Entrypoint []string
			WorkingDir string
			Image      string
			Labels     map[string]string
		}
		HostConfig struct {
			RestartPolicy struct {
				Name              string
				MaximumRetryCount int
			}
			Privileged  bool
			NetworkMode string
			Memory      int64
			NanoCpus    int64
			// What it publishes when it runs: NetworkSettings.Ports is
			// empty while it's stopped.
			PortBindings map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string
			}
		}
		Mounts []struct {
			Type        string
			Name        string
			Source      string
			Destination string
			RW          bool
		}
		NetworkSettings struct {
			Ports map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string
			}
			Networks map[string]struct {
				IPAddress string
				Gateway   string
			}
		}
	}
	if err := d.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, &r); err != nil {
		return wire.ContainerDetail{}, err
	}
	out := wire.ContainerDetail{
		ID: r.ID, Name: strings.TrimPrefix(r.Name, "/"), Image: r.Config.Image, ImageID: r.Image, Created: r.Created,
		State: wire.DetailState{Status: r.State.Status, StartedAt: r.State.StartedAt, FinishedAt: r.State.FinishedAt,
			ExitCode: r.State.ExitCode, OOMKilled: r.State.OOMKilled, Error: r.State.Error},
		Cmd: r.Config.Cmd, Entrypoint: r.Config.Entrypoint, WorkingDir: r.Config.WorkingDir, User: r.Config.User,
		Env: r.Config.Env, Labels: r.Config.Labels,
		RestartPolicy: r.HostConfig.RestartPolicy.Name, MaxRetries: r.HostConfig.RestartPolicy.MaximumRetryCount,
		Privileged: r.HostConfig.Privileged, NetworkMode: r.HostConfig.NetworkMode,
		MemoryLimit: r.HostConfig.Memory, NanoCPUs: r.HostConfig.NanoCpus,
		Mounts: []wire.DetailMount{}, Networks: []wire.DetailNetwork{}, Ports: []wire.DetailPort{},
	}
	if h := r.State.Health; h != nil {
		// No probes yet right after a (re)start: an empty list, not null.
		dh := &wire.DetailHealth{Status: h.Status, FailingStreak: h.FailingStreak, Log: []wire.HealthProbe{}}
		for _, l := range h.Log {
			out := l.Output
			if len(out) > 2000 {
				out = out[len(out)-2000:]
			}
			dh.Log = append(dh.Log, wire.HealthProbe{Start: l.Start, End: l.End, ExitCode: l.ExitCode, Output: out})
		}
		out.State.Health = dh
	}
	for _, m := range r.Mounts {
		out.Mounts = append(out.Mounts, wire.DetailMount{Type: m.Type, Name: m.Name, Source: m.Source, Destination: m.Destination, RW: m.RW})
	}
	for name, n := range r.NetworkSettings.Networks {
		out.Networks = append(out.Networks, wire.DetailNetwork{Name: name, IP: n.IPAddress, Gateway: n.Gateway})
	}
	sort.Slice(out.Networks, func(i, j int) bool { return out.Networks[i].Name < out.Networks[j].Name })
	ports := r.NetworkSettings.Ports
	if len(ports) == 0 {
		ports = r.HostConfig.PortBindings
	}
	for port, binds := range ports {
		if len(binds) == 0 {
			out.Ports = append(out.Ports, wire.DetailPort{Container: port})
		}
		seen := map[string]bool{}
		for _, b := range binds {
			h := b.HostPort // "" for a random port, picked when it starts
			if h != "" && b.HostIP != "" && b.HostIP != "0.0.0.0" && b.HostIP != "::" {
				h = net.JoinHostPort(b.HostIP, h)
			}
			if !seen[h] {
				seen[h] = true
				out.Ports = append(out.Ports, wire.DetailPort{Container: port, Host: h, IP: b.HostIP})
			}
		}
	}
	sort.Slice(out.Ports, func(i, j int) bool {
		a, b := out.Ports[i], out.Ports[j]
		if a.Container != b.Container {
			return a.Container < b.Container
		}
		return a.Host < b.Host
	})
	return out, nil
}

// removeWithVolumes removes a container with its anonymous volumes, then
// deletes the requested named volumes, but only ones this container
// actually mounted and that no other container uses once it is gone.
func (d *SocketDocker) removeWithVolumes(ctx context.Context, id string, names []string) (wire.RemoveVolumesResult, error) {
	res := wire.RemoveVolumesResult{Removed: []string{}, Kept: []wire.KeptVolume{}}
	var insp struct {
		Mounts []struct{ Type, Name string }
	}
	if err := d.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, &insp); err != nil {
		return res, err
	}
	mounted := map[string]bool{}
	for _, m := range insp.Mounts {
		if m.Type != "volume" || m.Name == "" {
			continue
		}
		if isAnonymousVolume(m.Name) {
			res.Anonymous++
		} else {
			mounted[m.Name] = true
		}
	}
	// v=1 makes Docker delete the container's anonymous volumes with it.
	if err := d.remove(ctx, "/containers/"+url.PathEscape(id)+"?force=1&v=1"); err != nil {
		return res, err
	}
	for _, n := range names {
		if !mounted[n] {
			res.Kept = append(res.Kept, wire.KeptVolume{Name: n, Reason: "not used by this container"})
			continue
		}
		users, err := d.volumeUsers(ctx, n)
		if err != nil {
			res.Kept = append(res.Kept, wire.KeptVolume{Name: n, Reason: err.Error()})
			continue
		}
		if len(users) > 0 {
			res.Kept = append(res.Kept, wire.KeptVolume{Name: n, Reason: "still used by " + strings.Join(users, ", ")})
			continue
		}
		if err := d.remove(ctx, "/volumes/"+url.PathEscape(n)); err != nil {
			res.Kept = append(res.Kept, wire.KeptVolume{Name: n, Reason: err.Error()})
			continue
		}
		res.Removed = append(res.Removed, n)
	}
	return res, nil
}

// volumeUsers lists the containers (running or not) that mount a volume.
func (d *SocketDocker) volumeUsers(ctx context.Context, name string) ([]string, error) {
	f, _ := json.Marshal(map[string][]string{"volume": {name}})
	var cs []struct{ Names []string }
	if err := d.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}, "filters": {string(f)}}, &cs); err != nil {
		return nil, err
	}
	out := []string{}
	for _, c := range cs {
		if len(c.Names) > 0 {
			out = append(out, strings.TrimPrefix(c.Names[0], "/"))
		}
	}
	return out, nil
}

// isAnonymousVolume recognises the 64-hex-digit names Docker gives
// volumes nobody named.
func isAnonymousVolume(name string) bool {
	if len(name) != 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !(name[i] >= '0' && name[i] <= '9' || name[i] >= 'a' && name[i] <= 'f') {
			return false
		}
	}
	return true
}

// agentSecurity is the part of the agent's own container settings that
// decides whether Docker can start it with a bind mount: a read-only root
// (the mount point has to be made before the root goes read-only),
// capabilities, security options (AppArmor, SELinux labels, seccomp) and
// the user. mountCheck copies them so the throwaway container faces what
// the recreated agent will.
type agentSecurity struct {
	ReadonlyRootfs bool
	CapDrop        []string
	CapAdd         []string
	SecurityOpt    []string
	User           string // from Config, not HostConfig
}

// mountCheck starts a throwaway container from image (an ID) with the read-only
// bind spec and the agent's own security settings, and returns Docker's
// error if it can't start. Docker checks mounts when it starts a container,
// so this is the same check the recreated agent would face, without the
// agent going down.
func (d *SocketDocker) mountCheck(ctx context.Context, image string, sec agentSecurity, spec string) error {
	name := fmt.Sprintf("tainerhub-mountcheck-%d", time.Now().UnixNano())
	secOpt := append([]string{}, sec.SecurityOpt...)
	nnp := false
	for _, o := range secOpt {
		nnp = nnp || strings.HasPrefix(o, "no-new-privileges")
	}
	if !nnp {
		secOpt = append(secOpt, "no-new-privileges:true")
	}
	host := map[string]any{
		"Binds":          []string{spec},
		"NetworkMode":    "none",
		"ReadonlyRootfs": sec.ReadonlyRootfs,
		"SecurityOpt":    secOpt,
	}
	if len(sec.CapDrop) > 0 {
		host["CapDrop"] = sec.CapDrop
	}
	if len(sec.CapAdd) > 0 {
		host["CapAdd"] = sec.CapAdd
	}
	create := map[string]any{
		"Image":      image,
		"Entrypoint": []string{"/tainerhub-agent", "compose-helper"}, // exits at once (usage)
		"Labels":     map[string]string{"tainerhub.mountcheck": "1"},
		"HostConfig": host,
	}
	if sec.User != "" {
		create["User"] = sec.User
	}
	resp, err := d.doBody(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, create)
	if err != nil {
		return err
	}
	resp.Body.Close()
	defer func() { _ = d.remove(context.WithoutCancel(ctx), "/containers/"+name+"?force=1&v=1") }()
	resp, err = d.do(ctx, http.MethodPost, "/containers/"+name+"/start", nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// seesHostNet says whether the agent can read the host's network counters
// (it has the host's /proc mounted, or shares the host's network).
var seesHostNet = func() bool {
	_, ok := readHostNet(hostNetDev(), "/proc/net/dev")
	return ok
}

// selfUpdate updates the Docker Compose project this agent runs in. A
// container can't recreate itself, so it starts a short-lived helper (its own
// image, which includes docker compose) that runs `compose up -d --pull
// always` for the project and removes itself when done. On the hub's server
// the project is the hub's, so the hub, its database and this agent are all
// brought up to date.
//
// With a mount ("cgroup" or "net", see agentMounts), it instead writes
// compose.override.yml (which docker compose also reads by default) giving
// this agent's service that read-only mount as well as any added before,
// and recreates only what that changes: the agent.
//
// A plain update of an agent that can't see the host's network also tries
// to add that mount (ComposeHelper --try-mount), and goes ahead without it
// if the mount can't be added or the agent doesn't start with it.
func (d *SocketDocker) selfUpdate(ctx context.Context, mount string, auths []wire.RegistryAuth) (wire.SelfUpdateResult, error) {
	var res wire.SelfUpdateResult
	addMount := mount != ""
	if mount == "cgroup" && d.cg != nil {
		return res, errors.New("this agent already reads stats from the kernel")
	}
	if mount == "net" && seesHostNet() {
		return res, errors.New("this agent already sees the host's network")
	}
	self, _ := selfHostname() // Docker sets it to the container ID unless overridden
	if !wire.ValidContainerRef(self) {
		return res, errors.New("can't identify this agent's container")
	}
	var insp struct {
		Image  string // the image ID this agent runs
		Config struct {
			Labels map[string]string
			User   string
		}
		HostConfig struct {
			ReadonlyRootfs               bool
			CapDrop, CapAdd, SecurityOpt []string
		}
		Mounts []struct{ Source, Destination string }
	}
	if err := d.getJSON(ctx, "/containers/"+url.PathEscape(self)+"/json", nil, &insp); err != nil {
		return res, fmt.Errorf("can't find this agent's own container (was its hostname changed?): %w", err)
	}
	// The helpers below get the Docker socket, so they run this agent's
	// image by ID: its name (Config.Image) is a tag that anything building
	// an image on this host could have moved to another image since.
	image := insp.Image
	if !strings.HasPrefix(image, "sha256:") {
		return res, errors.New("can't tell which image this agent runs")
	}
	l := insp.Config.Labels
	project, dir, files := l["com.docker.compose.project"], l["com.docker.compose.project.working_dir"], l["com.docker.compose.project.config_files"]
	if project == "" || dir == "" || files == "" {
		return res, errors.New("this agent wasn't started with docker compose, so it can't update itself; on the server run: docker compose pull && docker compose up -d")
	}
	hostSocket := "/var/run/docker.sock"
	for _, m := range insp.Mounts {
		if m.Destination == d.socket {
			hostSocket = m.Source
		}
	}
	cmd := []string{"--project-name", project, "--project-directory", dir}
	dirMode := ":ro"
	entrypoint := []string{"/usr/local/bin/docker-compose"}
	override := filepath.Join(dir, "compose.override.yml")
	service := l["com.docker.compose.service"]
	tryNet := !addMount && validServiceName(service) && !seesHostNet()
	if addMount || tryNet {
		key := mount
		if tryNet {
			key = "net"
		}
		m, _ := mountByKey(key)
		// Some Dockers can't mount it (an agent recreated with it would
		// never start, and the host would drop off TainerHub): try it on a
		// throwaway container first.
		sec := agentSecurity{
			ReadonlyRootfs: insp.HostConfig.ReadonlyRootfs,
			CapDrop:        insp.HostConfig.CapDrop,
			CapAdd:         insp.HostConfig.CapAdd,
			SecurityOpt:    insp.HostConfig.SecurityOpt,
			User:           insp.Config.User,
		}
		if err := d.mountCheck(ctx, image, sec, m.spec); err != nil {
			if addMount {
				return res, fmt.Errorf("this server's Docker can't give the agent %s, so nothing was changed: %w", strings.SplitN(m.spec, ":", 2)[0], err)
			}
			tryNet = false // update without it; the host card keeps saying it's missing
		}
	}
	if addMount {
		if !validServiceName(service) {
			return res, errors.New("can't tell this agent's compose service name")
		}
		// The helper (this image) writes the override and runs compose,
		// putting the override back if the agent doesn't start with it.
		entrypoint = []string{"/tainerhub-agent", "compose-helper", "--override", override, "--service", service, "--try-mount", mount, "--project", project, "--"}
		dirMode = "" // it writes there
	} else if tryNet {
		// An update also tries to add the network mount, and goes ahead
		// without it if it can't (see ComposeHelper --try-mount).
		entrypoint = []string{"/tainerhub-agent", "compose-helper", "--override", override, "--service", service, "--try-mount", "net", "--project", project, "--"}
		dirMode = ""
		res.NetMount = true
	}
	binds := []string{hostSocket + ":/var/run/docker.sock", dir + ":" + dir + dirMode}
	for _, f := range strings.Split(files, ",") {
		cmd = append(cmd, "--file", f)
		if fd := filepath.Dir(f); fd != dir && !strings.HasPrefix(fd, dir+"/") {
			binds = append(binds, fd+":"+fd+":ro")
		}
	}
	// The helper adds the override to the files when it writes one.
	if addMount {
		cmd = append(cmd, "up", "--detach", "--no-deps", service)
	} else {
		cmd = append(cmd, "up", "--detach", "--pull", "always")
	}

	res.Project, res.Dir = project, dir
	res.Helper = fmt.Sprintf("tainerhub-updater-%d", time.Now().Unix())
	dockerConfig := "/tmp/docker"
	if addMount {
		auths = nil // nothing is pulled
	}
	if len(auths) > 0 {
		// Logins go in a file copied into the helper before it starts (not
		// in its environment, which `docker inspect` shows). It disappears
		// with the helper, which removes itself when done.
		dockerConfig = "/" + helperAuthDir
	}
	spec := map[string]any{
		"Image":      image,
		"Entrypoint": entrypoint,
		"Cmd":        cmd,
		"Env":        []string{"DOCKER_HOST=unix:///var/run/docker.sock", "HOME=/tmp", "DOCKER_CONFIG=" + dockerConfig, "COMPOSE_ANSI=never"},
		"WorkingDir": dir,
		"Labels":     map[string]string{"tainerhub.updater": project},
		"HostConfig": map[string]any{
			"Binds":       binds,
			"AutoRemove":  true,
			"Tmpfs":       map[string]string{"/tmp": ""},
			"SecurityOpt": []string{"no-new-privileges:true"},
		},
	}
	resp, err := d.doBody(ctx, http.MethodPost, "/containers/create", url.Values{"name": {res.Helper}}, spec)
	if err != nil {
		return res, fmt.Errorf("start the updater: %w", err)
	}
	var created struct {
		ID string `json:"Id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if len(auths) > 0 {
		if err := d.putArchive(ctx, created.ID, "/", authArchive(auths)); err != nil {
			_ = d.remove(context.WithoutCancel(ctx), "/containers/"+url.PathEscape(created.ID)+"?force=1&v=1")
			return res, fmt.Errorf("give the updater its registry logins: %w", err)
		}
	}
	resp, err = d.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(created.ID)+"/start", nil)
	if err != nil {
		return res, fmt.Errorf("start the updater: %w", err)
	}
	resp.Body.Close()
	return res, nil
}

// pruneAllImages removes every image no container uses. Docker's own prune
// goes first; then each image that's still there and unused (by the same
// rule the Images list shows "unused" by) is removed one tag at a time,
// without forcing. Some Docker setups prune nothing for reasons they don't
// report; this way the result matches the list, and an image Docker refuses
// to remove is reported with Docker's reason.
//
// Images kept for a stack's rollback (tagged tainerhub-rollback/…) stay.
// Docker's own prune can't be told to spare them, so while there are any
// only the sweep runs, and it skips them.
func (d *SocketDocker) pruneAllImages(ctx context.Context) (wire.PruneResult, error) {
	before := d.imageLayersSize(ctx)
	imgs, err := d.images(ctx)
	if err != nil {
		return wire.PruneResult{}, err
	}
	var res wire.PruneResult
	if !anyKept(imgs) {
		res, err = d.prune(ctx, "/images/prune", map[string][]string{"dangling": {"false"}}, "ImagesDeleted")
		if err != nil {
			return res, err
		}
		if imgs, err = d.images(ctx); err != nil {
			return res, err
		}
	}
	pruned := res.Deleted
	swept := 0
	for _, im := range imgs {
		if len(im.UsedBy) > 0 || ctx.Err() != nil {
			continue
		}
		if len(im.KeptFor) > 0 {
			res.Kept = append(res.Kept, wire.KeptItem{Name: im.Tags[0], Reason: "kept so " + strings.Join(im.KeptFor, ", ") + " can be rolled back"})
			continue
		}
		name := shortImageID(im.ID)
		refs := im.Tags
		if len(refs) == 0 {
			refs = []string{im.ID}
		} else {
			name = im.Tags[0]
		}
		var failed error
		for _, ref := range refs {
			// Removing the last tag removes the image; Docker refuses if a
			// container uses it, so nothing in use can go.
			if err := d.remove(ctx, "/images/"+url.PathEscape(ref)); err != nil {
				failed = err
				break
			}
		}
		if failed != nil {
			res.Kept = append(res.Kept, wire.KeptItem{Name: name, Reason: strings.TrimPrefix(failed.Error(), "docker: ")})
			continue
		}
		swept++
	}
	res.Deleted = pruned + swept
	if after := d.imageLayersSize(ctx); before > 0 && after >= 0 && before > after {
		res.Reclaimed = max(res.Reclaimed, before-after)
	}
	return res, nil
}

func anyKept(imgs []wire.Image) bool {
	for _, im := range imgs {
		if len(im.KeptFor) > 0 {
			return true
		}
	}
	return false
}

// imageLayersSize is the disk space all images take (shared layers counted
// once), or -1 if Docker doesn't say.
func (d *SocketDocker) imageLayersSize(ctx context.Context) int64 {
	var df struct{ LayersSize int64 }
	if err := d.getJSON(ctx, "/system/df", url.Values{"type": {"image"}}, &df); err != nil {
		return -1
	}
	return df.LayersSize
}

func shortImageID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}

// pruneAllVolumes removes every volume no container uses, except those that
// mount a network share: they hold only the share's address and login, so
// pruning them saves no space and means typing the password again. Docker's
// prune can only skip volumes by label, and shares made by compose files
// carry none of TainerHub's, so with any unused share around the others are
// removed one by one. Docker refuses any that came into use meanwhile.
func (d *SocketDocker) pruneAllVolumes(ctx context.Context) (wire.PruneResult, error) {
	vols, err := d.volumes(ctx)
	if err != nil {
		return wire.PruneResult{}, err
	}
	var res wire.PruneResult
	var remove []string
	for _, v := range vols {
		if len(v.UsedBy) > 0 {
			continue
		}
		if v.Share != nil {
			res.Kept = append(res.Kept, wire.KeptItem{Name: v.Name, Reason: "network share (" + wire.ShareLabel(v.Share) + "): delete it on its own if you no longer need it"})
			continue
		}
		remove = append(remove, v.Name)
	}
	if len(res.Kept) == 0 {
		return d.prune(ctx, "/volumes/prune", map[string][]string{"all": {"true"}}, "VolumesDeleted")
	}
	return d.removeVolumes(ctx, remove, res), nil
}

// pruneAnonymousVolumes removes the unnamed volumes no container uses.
// Docker's own prune only takes those with its com.docker.volume.anonymous
// label, which volumes made before Docker 23, or created again under their
// old name (a moved container's), don't have: it would leave them behind
// without a word. They are told by their name instead, as in the UI.
func (d *SocketDocker) pruneAnonymousVolumes(ctx context.Context) (wire.PruneResult, error) {
	vols, err := d.volumes(ctx)
	if err != nil {
		return wire.PruneResult{}, err
	}
	var remove []string
	for _, v := range vols {
		if len(v.UsedBy) == 0 && v.Share == nil && isAnonymousVolume(v.Name) {
			remove = append(remove, v.Name)
		}
	}
	if len(remove) == 0 {
		return wire.PruneResult{}, nil
	}
	return d.removeVolumes(ctx, remove, wire.PruneResult{}), nil
}

// removeVolumes removes volumes one by one and adds how it went to res.
// Docker refuses any that came into use meanwhile: those are kept.
func (d *SocketDocker) removeVolumes(ctx context.Context, remove []string, res wire.PruneResult) wire.PruneResult {
	sizes := d.volumeSizes(ctx)
	for _, n := range remove {
		if ctx.Err() != nil {
			break
		}
		if err := d.remove(ctx, "/volumes/"+url.PathEscape(n)); err != nil {
			res.Kept = append(res.Kept, wire.KeptItem{Name: n, Reason: strings.TrimPrefix(err.Error(), "docker: ")})
			continue
		}
		res.Deleted++
		if s := sizes[n]; s > 0 {
			res.Reclaimed += s
		}
	}
	return res
}

// volumeSizes maps volume names to their size on disk, where Docker knows
// it (best effort: an empty map otherwise).
func (d *SocketDocker) volumeSizes(ctx context.Context) map[string]int64 {
	var df struct {
		Volumes []struct {
			Name      string
			UsageData *struct{ Size int64 }
		}
	}
	out := map[string]int64{}
	if err := d.getJSON(ctx, "/system/df", url.Values{"type": {"volume"}}, &df); err != nil {
		return out
	}
	for _, v := range df.Volumes {
		if v.UsageData != nil {
			out[v.Name] = v.UsageData.Size
		}
	}
	return out
}

// buildCacheEntry is one record of Docker's build cache.
type buildCacheEntry struct {
	Size   int64
	InUse  bool
	Shared bool
}

// buildCacheSize reads the build cache's size from Docker's records (it
// doesn't walk any files, unlike container and volume sizes).
func (d *SocketDocker) buildCacheSize(ctx context.Context) (wire.BuildCache, error) {
	var raw struct{ BuildCache []buildCacheEntry }
	if err := d.getJSON(ctx, "/system/df", url.Values{"type": {"build-cache"}}, &raw); err != nil {
		return wire.BuildCache{}, err
	}
	return buildCacheTotals(raw.BuildCache), nil
}

func buildCacheTotals(entries []buildCacheEntry) wire.BuildCache {
	var b wire.BuildCache
	for _, e := range entries {
		b.Entries++
		// Shared entries are layers an image also holds: counting them
		// would count that space twice, and pruning doesn't free it.
		if e.Shared {
			continue
		}
		b.Size += e.Size
		if !e.InUse {
			b.Reclaimable += e.Size
		}
	}
	return b
}

// pruneBuildCache removes all build cache no running build uses, like
// docker builder prune -a.
func (d *SocketDocker) pruneBuildCache(ctx context.Context) (wire.PruneResult, error) {
	resp, err := d.do(ctx, http.MethodPost, "/build/prune", url.Values{"all": {"true"}})
	if err != nil {
		return wire.PruneResult{}, err
	}
	defer resp.Body.Close()
	var raw struct {
		CachesDeleted  []string
		SpaceReclaimed int64
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return wire.PruneResult{}, err
	}
	return wire.PruneResult{Deleted: len(raw.CachesDeleted), Reclaimed: raw.SpaceReclaimed}, nil
}

// pruneStoppedContainers removes containers that stopped (or were created
// and never started) longer than age before now. It leaves containers of
// a compose project (their stack brings them back; take the stack down
// instead), TainerHub's own (by name, image or the agent's project) and
// anything Docker refuses. Volumes are never removed with them.
func (d *SocketDocker) pruneStoppedContainers(ctx context.Context, age time.Duration, now time.Time) (wire.PruneResult, error) {
	f, _ := json.Marshal(map[string][]string{"status": {"exited", "created", "dead"}})
	var list []struct {
		ID     string `json:"Id"`
		Names  []string
		Image  string
		Labels map[string]string
		SizeRw int64
	}
	if err := d.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}, "size": {"1"}, "filters": {string(f)}}, &list); err != nil {
		return wire.PruneResult{}, err
	}
	me := d.self(ctx)
	var res wire.PruneResult
	for _, c := range list {
		if ctx.Err() != nil {
			break
		}
		name := c.ID
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		project := c.Labels["com.docker.compose.project"]
		img := imageRepoName(c.Image)
		switch {
		case project != "":
			continue // part of a stack
		case strings.HasPrefix(name, "tainerhub"), img == "tainerhub", img == "tainerhub-agent":
			continue
		case me.id != "" && (strings.HasPrefix(c.ID, me.id) || strings.HasPrefix(me.id, c.ID)):
			continue
		}
		var insp struct {
			Created string
			State   struct{ FinishedAt string }
		}
		if err := d.getJSON(ctx, "/containers/"+url.PathEscape(c.ID)+"/json", nil, &insp); err != nil {
			continue // gone meanwhile
		}
		if !stoppedBefore(insp.State.FinishedAt, insp.Created, now.Add(-age)) {
			continue
		}
		if err := d.remove(ctx, "/containers/"+url.PathEscape(c.ID)); err != nil {
			res.Kept = append(res.Kept, wire.KeptItem{Name: name, Reason: strings.TrimPrefix(err.Error(), "docker: ")})
			continue
		}
		res.Deleted++
		res.Reclaimed += c.SizeRw
	}
	return res, nil
}

// stoppedBefore says whether a container stopped before cutoff: when it
// finished, or, never started, when it was created. An unreadable time
// keeps the container.
func stoppedBefore(finishedAt, created string, cutoff time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, finishedAt)
	if err != nil || at.Year() < 2000 { // never started: 0001-01-01
		if at, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return false
		}
	}
	return at.Before(cutoff)
}

// imageRepoName is an image reference's repository name, without registry,
// owner, tag or digest ("ghcr.io/x/tainerhub-agent:1" → "tainerhub-agent").
func imageRepoName(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	slash := strings.LastIndex(ref, "/")
	if colon := strings.LastIndex(ref, ":"); colon > slash {
		ref = ref[:colon]
	}
	return ref[slash+1:]
}
