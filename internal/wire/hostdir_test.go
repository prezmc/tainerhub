package wire

import "testing"

func TestValidHostDir(t *testing.T) {
	for _, p := range []string{"/opt/kivo", "/srv/media/config", "/home/me/app data"} {
		if err := ValidHostDir(p); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
	for _, p := range []string{"", "opt/kivo", "/opt/kivo/", "/opt/../etc", "/", "/etc/localtime", "/var/run/docker.sock", "/var/lib/docker/volumes", "/usr/share", "/proc/1", "/x\x00y"} {
		if ValidHostDir(p) == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestValidExcludes(t *testing.T) {
	if err := ValidExcludes([]string{"cache", "data/tmp", ".thumbs"}); err != nil {
		t.Error(err)
	}
	for _, ex := range [][]string{{""}, {"/cache"}, {"cache/"}, {".."}, {"../up"}, {"a/../b"}, {"."}} {
		if ValidExcludes(ex) == nil {
			t.Errorf("%q accepted", ex)
		}
	}
	many := make([]string, MaxExcludes+1)
	for i := range many {
		many[i] = "d"
	}
	if ValidExcludes(many) == nil {
		t.Error("too many accepted")
	}
}

func TestValidTransferHostDir(t *testing.T) {
	c := TransferCommand{ID: "0123456789abcdef0123456789abcdef", Role: TransferSend, MaxBytes: 1 << 20,
		Item: TransferItem{Kind: TransferHostDir, Name: "/opt/kivo", Exclude: []string{"cache"}}}
	if err := ValidTransferCommand(c); err != nil {
		t.Fatal(err)
	}
	c.Item.Exclude = []string{"../etc"}
	if ValidTransferCommand(c) == nil {
		t.Error("bad exclude accepted")
	}
	c.Item.Exclude, c.Item.Name = nil, "/etc"
	if ValidTransferCommand(c) == nil {
		t.Error("system folder accepted")
	}
	if ValidOperation(Operation{Kind: OpHostDirClear, Target: "/"}) == nil {
		t.Error("clearing / accepted")
	}
}

func TestNetworkFS(t *testing.T) {
	for _, n := range []string{"cifs", "smb3", "nfs", "nfs4", "NFS4", "fuse.sshfs", "fuse.rclone", "ceph", "glusterfs", "fuse.glusterfs"} {
		if !NetworkFS(n) {
			t.Errorf("%s: not network", n)
		}
	}
	for _, n := range []string{"ext4", "xfs", "btrfs", "zfs", "overlay", "tmpfs", "fuse.mergerfs", ""} {
		if NetworkFS(n) {
			t.Errorf("%s: network", n)
		}
	}
}
