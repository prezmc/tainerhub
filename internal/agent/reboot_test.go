package agent

import (
	"strings"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

func TestRebootAnswer(t *testing.T) {
	for out, want := range map[string]string{
		"started\n":                     "",
		"no-systemd":                    "doesn't use systemd",
		"busy=tainerhub-os-upgrade":     "updates are being installed",
		"busy=tainerhub-docker-upgrade": "Docker is being upgraded",
		"busy=tainerhub-reboot":         "already rebooting",
		"failed":                        "couldn't start the reboot",
	} {
		err := rebootAnswer(out)
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v, want %q", out, err, want)
		}
	}
	// The script refuses while an install runs, and reboots only through systemd.
	for _, s := range []string{"systemctl is-active", osUpgradeUnit, "systemd-run --unit=" + rebootUnit, "systemctl reboot"} {
		if !strings.Contains(rebootScript, s) {
			t.Errorf("script lacks %q", s)
		}
	}
	if wire.ValidOperation(wire.Operation{Kind: wire.OpHostReboot}) == nil {
		t.Error("a reboot without the explicit OK was allowed")
	}
	if err := wire.ValidOperation(wire.Operation{Kind: wire.OpHostReboot, Arg: "reboot"}); err != nil {
		t.Error(err)
	}
}
