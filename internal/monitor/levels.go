package monitor

// Alert levels, lowest first. Each rule has one; each channel sends the
// incidents at or above its minimum.
const (
	LevelInfo     = "info"
	LevelWarning  = "warning"
	LevelError    = "error"
	LevelCritical = "critical"
)

// Levels lists the levels, lowest first.
var Levels = []string{LevelInfo, LevelWarning, LevelError, LevelCritical}

// ValidLevel says whether s is a level.
func ValidLevel(s string) bool { return LevelRank(s) >= 0 }

// LevelRank orders levels (info 0 … critical 3); -1 for anything else.
func LevelRank(s string) int {
	for i, l := range Levels {
		if l == s {
			return i
		}
	}
	return -1
}

// Reaches says whether a message at level goes to a channel whose minimum
// is min. A message with no level (a test) always does; a channel with no
// minimum gets warning and above.
func Reaches(level, min string) bool {
	if level == "" {
		return true
	}
	if !ValidLevel(min) {
		min = LevelWarning
	}
	return LevelRank(level) >= LevelRank(min)
}

// levelOf is a rule's level under r.
func levelOf(r Rules, rule string) string {
	if p := (&r).byName()[rule]; p != nil && ValidLevel(p.Level) {
		return p.Level
	}
	return LevelWarning
}
