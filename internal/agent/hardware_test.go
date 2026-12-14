package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prezmc/tainerhub/internal/wire"
)

const cpuinfoX86 = `processor	: 0
model name	: Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz
physical id	: 0
core id		: 0
flags		: fpu vme sse2

processor	: 1
model name	: Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz
physical id	: 0
core id		: 1
flags		: fpu vme sse2

processor	: 2
model name	: Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz
physical id	: 0
core id		: 0
flags		: fpu vme sse2
`

const cpuinfoVM = `processor	: 0
model name	: AMD EPYC 7B13
physical id	: 0
core id		: 0
flags		: fpu sse2 hypervisor

processor	: 1
model name	: AMD EPYC 7B13
physical id	: 0
core id		: 1
flags		: fpu sse2 hypervisor
`

const cpuinfoPi = `processor	: 0
BogoMIPS	: 108.00
CPU implementer	: 0x41
CPU part	: 0xd0b

processor	: 1
CPU implementer	: 0x41
CPU part	: 0xd0b

Revision	: d04170
Model		: Raspberry Pi 5 Model B Rev 1.0
`

type hwFixture struct {
	cpuinfo, hostCPUInfo, mountinfo, deviceModel string
	dmi                                          map[string]string
	vz                                           bool
}

func (f hwFixture) read(t *testing.T) *wire.Hardware {
	t.Helper()
	root := t.TempDir()
	p := hwPaths{
		proc:       filepath.Join(root, "proc"),
		hostProc:   filepath.Join(root, "host/proc"),
		sys:        filepath.Join(root, "sys"),
		mountinfo:  filepath.Join(root, "mountinfo"),
		deviceTree: filepath.Join(root, "dt"),
	}
	write := func(path, s string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(p.proc, "cpuinfo"), f.cpuinfo)
	if f.hostCPUInfo != "" {
		write(filepath.Join(p.hostProc, "cpuinfo"), f.hostCPUInfo)
	}
	write(p.mountinfo, f.mountinfo)
	for k, v := range f.dmi {
		write(filepath.Join(p.sys, "class/dmi/id", k), v+"\n")
	}
	if f.deviceModel != "" {
		write(filepath.Join(p.deviceTree, "model"), f.deviceModel+"\x00")
	}
	if f.vz {
		if err := os.MkdirAll(filepath.Join(p.proc, "vz"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return readHardwareAt(p)
}

func TestReadHardware(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    hwFixture
		want wire.Hardware
	}{
		{
			name: "physical PC",
			f:    hwFixture{cpuinfo: cpuinfoX86, dmi: map[string]string{"sys_vendor": "Dell Inc.", "product_name": "OptiPlex 3070"}},
			want: wire.Hardware{Kind: "physical", Vendor: "Dell Inc.", Product: "OptiPlex 3070", CPUModel: "Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz", Sockets: 1, Cores: 2, Threads: 3},
		},
		{
			name: "home-built PC: placeholders give way to the board",
			f: hwFixture{cpuinfo: cpuinfoX86, dmi: map[string]string{
				"sys_vendor": "To Be Filled By O.E.M.", "product_name": "System Product Name",
				"board_vendor": "ASUSTeK COMPUTER INC.", "board_name": "PRIME B450M-A",
			}},
			want: wire.Hardware{Kind: "physical", Vendor: "ASUSTeK COMPUTER INC.", Product: "PRIME B450M-A", CPUModel: "Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz", Sockets: 1, Cores: 2, Threads: 3},
		},
		{
			name: "Proxmox VM",
			f:    hwFixture{cpuinfo: cpuinfoVM, dmi: map[string]string{"sys_vendor": "QEMU", "product_name": "Standard PC (i440FX + PIIX, 1996)"}},
			want: wire.Hardware{Kind: "vm", Platform: "KVM / QEMU", Vendor: "QEMU", Product: "Standard PC (i440FX + PIIX, 1996)", CPUModel: "AMD EPYC 7B13", Sockets: 1, Cores: 2, Threads: 2},
		},
		{
			name: "Hyper-V",
			f:    hwFixture{cpuinfo: cpuinfoVM, dmi: map[string]string{"sys_vendor": "Microsoft Corporation", "product_name": "Virtual Machine"}},
			want: wire.Hardware{Kind: "vm", Platform: "Hyper-V", Vendor: "Microsoft Corporation", Product: "Virtual Machine", CPUModel: "AMD EPYC 7B13", Sockets: 1, Cores: 2, Threads: 2},
		},
		{
			name: "unknown hypervisor: the CPU flag still tells",
			f:    hwFixture{cpuinfo: cpuinfoVM},
			want: wire.Hardware{Kind: "vm", CPUModel: "AMD EPYC 7B13", Sockets: 1, Cores: 2, Threads: 2},
		},
		{
			name: "LXC on Proxmox: lxcfs's cpuinfo, the host's firmware",
			f: hwFixture{
				cpuinfo:     cpuinfoX86,
				hostCPUInfo: "processor\t: 0\nmodel name\t: Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz\nphysical id\t: 0\ncore id\t\t: 0\n",
				mountinfo:   "1234 99 0:52 /proc/cpuinfo /host/proc/cpuinfo ro - fuse.lxcfs lxcfs rw\n",
				dmi:         map[string]string{"sys_vendor": "Dell Inc.", "product_name": "OptiPlex 3070"},
			},
			want: wire.Hardware{Kind: "container", Platform: "LXC", Vendor: "Dell Inc.", Product: "OptiPlex 3070", CPUModel: "Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz", Sockets: 1, Cores: 1, Threads: 1},
		},
		{
			name: "OpenVZ",
			f:    hwFixture{cpuinfo: cpuinfoX86, vz: true},
			want: wire.Hardware{Kind: "container", Platform: "OpenVZ", CPUModel: "Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz", Sockets: 1, Cores: 2, Threads: 3},
		},
		{
			name: "Raspberry Pi: device tree, ARM part",
			f:    hwFixture{cpuinfo: cpuinfoPi, deviceModel: "Raspberry Pi 5 Model B Rev 1.0"},
			want: wire.Hardware{Kind: "physical", Product: "Raspberry Pi 5 Model B Rev 1.0", CPUModel: "ARM Cortex-A76", Threads: 2},
		},
		{
			name: "EC2 metal",
			f:    hwFixture{cpuinfo: cpuinfoX86, dmi: map[string]string{"sys_vendor": "Amazon EC2", "product_name": "m5.metal"}},
			want: wire.Hardware{Kind: "physical", Platform: "Amazon EC2", Vendor: "Amazon EC2", Product: "m5.metal", CPUModel: "Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz", Sockets: 1, Cores: 2, Threads: 3},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.f.read(t)
			if got == nil {
				t.Fatal("got nil")
			}
			if *got != tc.want {
				t.Errorf("got  %+v\nwant %+v", *got, tc.want)
			}
		})
	}
}

func TestReadHardwareNothing(t *testing.T) {
	if got := (hwFixture{}).read(t); got != nil {
		t.Errorf("got %+v, want nil", *got)
	}
}
