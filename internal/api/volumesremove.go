package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/prezmc/tainerhub/internal/wire"
)

const maxVolumesRemove = 2000

// POST /api/hosts/{id}/volumes/remove {"volumes": [{"name", "created"}]}:
// delete exactly these volumes, the ones the admin was shown. A prune would
// delete whatever is unused by the time it runs, which can include a volume
// nobody saw (its stack was just taken down). Each is looked at again first:
// one that's in use by now, mounts a network share, or isn't the volume that
// was listed (created again since) stays, and is listed under kept. Docker
// itself refuses one that comes into use after that.
func (s *Server) removeVolumes(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Volumes []struct {
			Name    string `json:"name"`
			Created string `json:"created"`
		} `json:"volumes"`
	}
	if !readJSONLimit(w, r, &in, 1<<20) {
		return
	}
	if len(in.Volumes) == 0 || len(in.Volumes) > maxVolumesRemove {
		jsonErr(w, http.StatusBadRequest, fmt.Sprintf("name 1 to %d volumes", maxVolumesRemove))
		return
	}
	for _, v := range in.Volumes {
		if err := wire.ValidOperation(wire.Operation{Kind: wire.OpVolumeRemove, Target: v.Name}); err != nil {
			jsonErr(w, http.StatusBadRequest, "invalid volume name")
			return
		}
	}
	a := s.Reg.Get(r.PathValue("id"))
	if a == nil {
		jsonErr(w, http.StatusServiceUnavailable, "host is offline")
		return
	}
	data, err := a.Operate(r.Context(), wire.Operation{Kind: wire.OpVolumesList})
	var vols []wire.Volume
	if err == nil {
		err = json.Unmarshal(data, &vols)
	}
	if err != nil {
		jsonErr(w, http.StatusBadGateway, "couldn't read the host's volumes, so nothing was deleted: "+err.Error())
		return
	}
	now := make(map[string]wire.Volume, len(vols))
	for _, v := range vols {
		now[v.Name] = v
	}
	var res wire.PruneResult
	var deleted []string
	keep := func(name, reason string) { res.Kept = append(res.Kept, wire.KeptItem{Name: name, Reason: reason}) }
	for _, want := range in.Volumes {
		v, ok := now[want.Name]
		switch {
		case !ok:
			keep(want.Name, "already gone")
			continue
		case len(v.UsedBy) > 0:
			keep(want.Name, "in use by "+strings.Join(v.UsedBy, ", "))
			continue
		case v.Share != nil:
			keep(want.Name, "network share: delete it on its own if you no longer need it")
			continue
		case v.Created != want.Created:
			keep(want.Name, "created again since you were shown it")
			continue
		}
		if _, err := a.Operate(r.Context(), wire.Operation{Kind: wire.OpVolumeRemove, Target: want.Name}); err != nil {
			keep(want.Name, strings.TrimPrefix(err.Error(), "docker: "))
			continue
		}
		delete(now, want.Name) // named twice: gone
		deleted = append(deleted, want.Name)
		res.Deleted++
	}
	u := userFrom(r)
	s.record(r, &u, wire.OpVolumesPrune, a.Name+"/chosen", map[string]any{"host": a.Name, "deleted": deleted, "kept": len(res.Kept)})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}
