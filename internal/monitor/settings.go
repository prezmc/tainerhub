package monitor

import (
	"encoding/json"
	"fmt"
)

// SettingKey is where the alert rules are saved in the settings table.
const SettingKey = "alerts"

// Rules says which alerts are on and their thresholds. Admins with every
// host change them under Settings.
type Rules struct {
	Offline       Rule `json:"offline"`       // Minutes: offline this long
	DiskLow       Rule `json:"diskLow"`       // Percent: free space below this
	DiskForecast  Rule `json:"diskForecast"`  // Days: forecast to fill within this
	StorageGrowth Rule `json:"storageGrowth"` // GB: a container grew this much in 24 hours
	RestartLoop   Rule `json:"restartLoop"`
	Unhealthy     Rule `json:"unhealthy"` // Minutes: failing its health check this long
	Stopped       Rule `json:"stopped"`
	UpdateFailed  Rule `json:"updateFailed"`
	UpdateApplied Rule `json:"updateApplied"` // a notice for each automatic update
	MoveFailed    Rule `json:"moveFailed"`
	CPUHigh       Rule `json:"cpuHigh"`  // Percent: 15-minute average above this
	MemLow        Rule `json:"memLow"`   // Percent: memory available below this
	MemLimit      Rule `json:"memLimit"` // Percent: of a container's memory limit
}

// Rule is one alert's switch and its one number (unused by some).
type Rule struct {
	On    bool    `json:"on"`
	Value float64 `json:"value,omitempty"`
}

// DefaultRules are the rules until an admin changes them.
func DefaultRules() Rules {
	return Rules{
		Offline:       Rule{true, 5},
		DiskLow:       Rule{true, 10},
		DiskForecast:  Rule{true, 7},
		StorageGrowth: Rule{true, 10},
		RestartLoop:   Rule{On: true},
		Unhealthy:     Rule{true, 5},
		Stopped:       Rule{On: true},
		UpdateFailed:  Rule{On: true},
		UpdateApplied: Rule{On: false},
		MoveFailed:    Rule{On: true},
		CPUHigh:       Rule{true, 90},
		MemLow:        Rule{true, 10},
		MemLimit:      Rule{true, 90},
	}
}

// bounds are each number's allowed range.
var bounds = map[string][2]float64{
	"offline":       {1, 1440},
	"diskLow":       {1, 50},
	"diskForecast":  {1, 90},
	"storageGrowth": {1, 10000},
	"unhealthy":     {1, 1440},
	"cpuHigh":       {50, 100},
	"memLow":        {1, 50},
	"memLimit":      {50, 100},
}

func (r *Rules) byName() map[string]*Rule {
	return map[string]*Rule{
		"offline": &r.Offline, "diskLow": &r.DiskLow, "diskForecast": &r.DiskForecast,
		"storageGrowth": &r.StorageGrowth, "restartLoop": &r.RestartLoop, "unhealthy": &r.Unhealthy,
		"stopped": &r.Stopped, "updateFailed": &r.UpdateFailed, "updateApplied": &r.UpdateApplied, "moveFailed": &r.MoveFailed,
		"cpuHigh": &r.CPUHigh, "memLow": &r.MemLow, "memLimit": &r.MemLimit,
	}
}

// ParseRules reads saved rules over the defaults, so a rule added in a
// later version starts at its default. Out-of-range numbers fall back too.
func ParseRules(raw string) Rules {
	r := DefaultRules()
	if raw == "" {
		return r
	}
	saved := DefaultRules()
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return r
	}
	def := r.byName()
	for name, v := range saved.byName() {
		if b, ok := bounds[name]; ok && (v.Value < b[0] || v.Value > b[1]) {
			v.Value = def[name].Value
		}
		*def[name] = *v
	}
	return r
}

// Validate checks rules an admin sent.
func (r Rules) Validate() error {
	for name, v := range (&r).byName() {
		if !v.On {
			continue
		}
		if b, ok := bounds[name]; ok && (v.Value < b[0] || v.Value > b[1]) {
			return fmt.Errorf("%s: enter a number from %g to %g", ruleLabel[name], b[0], b[1])
		}
	}
	return nil
}

// Normalize fills the number of a rule that's off and has none, so the
// form shows the default when it's turned on.
func (r *Rules) Normalize() {
	d := DefaultRules()
	def := d.byName()
	for name, v := range r.byName() {
		if b, ok := bounds[name]; ok && (v.Value < b[0] || v.Value > b[1]) {
			v.Value = def[name].Value
		}
	}
}

var ruleLabel = map[string]string{
	"offline": "Host offline", "diskLow": "Disk almost full", "diskForecast": "Disk filling up",
	"storageGrowth": "Storage growing fast", "restartLoop": "Restart loop", "unhealthy": "Unhealthy",
	"stopped": "Stopped unexpectedly", "updateFailed": "Update failed", "updateApplied": "Automatic update done", "moveFailed": "Move failed",
	"cpuHigh": "Host CPU busy", "memLow": "Host low on memory", "memLimit": "Near memory limit",
}
