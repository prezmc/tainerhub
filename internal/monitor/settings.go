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
	// Things people (and TainerHub) do, from the audit log.
	DeployFailed       Rule `json:"deployFailed"`       // a stack operation someone started failed
	ManualUpdateFailed Rule `json:"manualUpdateFailed"` // Pull & recreate of a container failed
	SecurityChange     Rule `json:"securityChange"`     // roles, passkeys, passwords, tokens, sign-in settings
	SignInFailures     Rule `json:"signInFailures"`     // Value: failed sign-ins within 10 minutes
	StackActivity      Rule `json:"stackActivity"`
	ContainerActivity  Rule `json:"containerActivity"`
	MoveActivity       Rule `json:"moveActivity"`
	HostActivity       Rule `json:"hostActivity"`
	UserActivity       Rule `json:"userActivity"`
	SettingsActivity   Rule `json:"settingsActivity"`
	CPUHigh            Rule `json:"cpuHigh"`  // Percent: 15-minute average above this
	MemLow             Rule `json:"memLow"`   // Percent: memory available below this
	MemLimit           Rule `json:"memLimit"` // Percent: of a container's memory limit
}

// Rule is one alert's switch, its one number (unused by some) and its
// level, which decides which channels hear about it.
type Rule struct {
	On    bool    `json:"on"`
	Value float64 `json:"value,omitempty"`
	Level string  `json:"level,omitempty"`
}

// DefaultRules are the rules until an admin changes them.
func DefaultRules() Rules {
	return Rules{
		Offline:            Rule{true, 5, LevelCritical},
		DiskLow:            Rule{true, 10, LevelCritical},
		DiskForecast:       Rule{true, 7, LevelWarning},
		StorageGrowth:      Rule{true, 10, LevelWarning},
		RestartLoop:        Rule{true, 0, LevelError},
		Unhealthy:          Rule{true, 5, LevelError},
		Stopped:            Rule{true, 0, LevelError},
		UpdateFailed:       Rule{true, 0, LevelError},
		UpdateApplied:      Rule{false, 0, LevelInfo},
		CPUHigh:            Rule{true, 90, LevelWarning},
		MemLow:             Rule{true, 10, LevelWarning},
		MemLimit:           Rule{true, 90, LevelWarning},
		MoveFailed:         Rule{true, 0, LevelError},
		DeployFailed:       Rule{true, 0, LevelError},
		ManualUpdateFailed: Rule{true, 0, LevelError},
		SecurityChange:     Rule{true, 0, LevelWarning},
		SignInFailures:     Rule{true, 5, LevelWarning},
		StackActivity:      Rule{true, 0, LevelInfo},
		ContainerActivity:  Rule{true, 0, LevelInfo},
		MoveActivity:       Rule{true, 0, LevelInfo},
		HostActivity:       Rule{true, 0, LevelInfo},
		UserActivity:       Rule{true, 0, LevelInfo},
		SettingsActivity:   Rule{true, 0, LevelInfo},
	}
}

// bounds are each number's allowed range.
var bounds = map[string][2]float64{
	"offline":        {1, 1440},
	"diskLow":        {1, 50},
	"diskForecast":   {1, 90},
	"storageGrowth":  {1, 10000},
	"unhealthy":      {1, 1440},
	"cpuHigh":        {50, 100},
	"memLow":         {1, 50},
	"memLimit":       {50, 100},
	"signInFailures": {2, 100},
}

func (r *Rules) byName() map[string]*Rule {
	return map[string]*Rule{
		"offline": &r.Offline, "diskLow": &r.DiskLow, "diskForecast": &r.DiskForecast,
		"storageGrowth": &r.StorageGrowth, "restartLoop": &r.RestartLoop, "unhealthy": &r.Unhealthy,
		"stopped": &r.Stopped, "updateFailed": &r.UpdateFailed, "updateApplied": &r.UpdateApplied, "moveFailed": &r.MoveFailed,
		"deployFailed": &r.DeployFailed, "manualUpdateFailed": &r.ManualUpdateFailed, "securityChange": &r.SecurityChange,
		"signInFailures": &r.SignInFailures, "stackActivity": &r.StackActivity, "containerActivity": &r.ContainerActivity,
		"moveActivity": &r.MoveActivity, "hostActivity": &r.HostActivity, "userActivity": &r.UserActivity,
		"settingsActivity": &r.SettingsActivity,
		"cpuHigh":          &r.CPUHigh, "memLow": &r.MemLow, "memLimit": &r.MemLimit,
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
		if !ValidLevel(v.Level) {
			v.Level = def[name].Level
		}
		*def[name] = *v
	}
	return r
}

// Validate checks rules an admin sent.
func (r Rules) Validate() error {
	for name, v := range (&r).byName() {
		if v.Level != "" && !ValidLevel(v.Level) {
			return fmt.Errorf("%s: the level must be info, warning, error or critical", ruleLabel[name])
		}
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
		if v.Level == "" {
			v.Level = def[name].Level
		}
	}
}

var ruleLabel = map[string]string{
	"offline": "Host offline", "diskLow": "Disk almost full", "diskForecast": "Disk filling up",
	"storageGrowth": "Storage growing fast", "restartLoop": "Restart loop", "unhealthy": "Unhealthy",
	"stopped": "Stopped unexpectedly", "updateFailed": "Update failed", "updateApplied": "Automatic update done", "moveFailed": "Move failed",
	"deployFailed": "Deploy failed", "manualUpdateFailed": "Manual update failed", "securityChange": "Security change",
	"signInFailures": "Failed sign-ins", "stackActivity": "Stack activity", "containerActivity": "Container activity",
	"moveActivity": "Move activity", "hostActivity": "Host changes", "userActivity": "User changes",
	"settingsActivity": "Settings changes",
	"cpuHigh":          "Host CPU busy", "memLow": "Host low on memory", "memLimit": "Near memory limit",
}

// RuleOf returns a rule by its name ("storageGrowth"), if there is one.
func (r Rules) RuleOf(name string) (Rule, bool) {
	if p := (&r).byName()[name]; p != nil {
		return *p, true
	}
	return Rule{}, false
}
