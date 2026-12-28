package agent

import (
	"context"
	"net/url"
	"sort"
	"strings"

	"github.com/prezmc/tainerhub/internal/wire"
)

// systemBind says whether a bind source is the host's own plumbing (the
// Docker socket, clock, devices, kernel files) rather than an app's data.
func systemBind(src string) bool { return wire.SystemPath(src) }

// binds answers OpBindsList from Docker's container list (which carries
// each container's mounts), so it costs one request.
func (d *SocketDocker) binds(ctx context.Context) ([]wire.BindMount, error) {
	var cs []struct {
		Names  []string
		Image  string
		Mounts []struct {
			Type        string
			Source      string
			Destination string
		}
	}
	if err := d.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}}, &cs); err != nil {
		return nil, err
	}
	out := []wire.BindMount{}
	for _, c := range cs {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		for _, m := range c.Mounts {
			if m.Type != "bind" || systemBind(m.Source) {
				continue
			}
			out = append(out, wire.BindMount{Container: name, Image: c.Image, Source: m.Source, Target: m.Destination})
		}
		if len(out) >= 2000 {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Container != out[j].Container {
			return out[i].Container < out[j].Container
		}
		return out[i].Target < out[j].Target
	})
	return out, nil
}

// WritableBinds lists the host folders containers can write (their
// read-write bind mounts), each with one container's name, for the checks
// on power users' stacks (see wire.CheckRestricted).
func (d *SocketDocker) WritableBinds(ctx context.Context) (map[string]string, error) {
	var cs []struct {
		Names  []string
		State  string
		Mounts []struct {
			Type   string
			Source string
			RW     bool
		}
	}
	// Stopped containers too: one can be started again at any time.
	if err := d.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}}, &cs); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, c := range cs {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		if c.State == "exited" || c.State == "created" {
			name += " (stopped)"
		}
		for _, m := range c.Mounts {
			if m.Type == "bind" && m.RW {
				if _, ok := out[m.Source]; !ok {
					out[m.Source] = name
				}
			}
		}
	}
	return out, nil
}
