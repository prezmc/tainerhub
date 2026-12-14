package agent

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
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
			if !reflect.DeepEqual(*got, tc.want) {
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

func TestReadGPUs(t *testing.T) {
	root := t.TempDir()
	sys, proc := filepath.Join(root, "sys"), filepath.Join(root, "proc")
	dev := func(addr, class, vendor, driver string, extra map[string]string) {
		d := filepath.Join(sys, "bus/pci/devices", addr)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{"class": class + "\n", "vendor": vendor + "\n"}
		for k, v := range extra {
			files[k] = v
		}
		for k, v := range files {
			if err := os.WriteFile(filepath.Join(d, k), []byte(v), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if driver != "" {
			if err := os.Symlink("../../../bus/pci/drivers/"+driver, filepath.Join(d, "driver")); err != nil {
				t.Fatal(err)
			}
		}
	}
	dev("0000:00:02.0", "0x030000", "0x8086", "i915", nil)
	dev("0000:01:00.0", "0x030000", "0x10de", "nvidia", nil)
	dev("0000:02:00.0", "0x030000", "0x1002", "amdgpu", map[string]string{"product_name": "AMD Radeon RX 6600\n", "mem_info_vram_total": "8573157376\n"})
	dev("0000:03:00.0", "0x030000", "0x1a03", "ast", nil)
	dev("0000:00:01.0", "0x030000", "0x1234", "bochs-drm", nil) // a VM's display: left out
	dev("0000:00:1f.0", "0x060100", "0x8086", "", nil)          // not a display
	info := filepath.Join(proc, "driver/nvidia/gpus/0000:01:00.0/information")
	if err := os.MkdirAll(filepath.Dir(info), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(info, []byte("Model: \t\t NVIDIA GeForce RTX 3060\nIRQ:   140\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := readGPUs(sys, proc)
	want := []wire.GPU{
		{Vendor: "Intel", Driver: "i915"},
		{Vendor: "NVIDIA", Model: "NVIDIA GeForce RTX 3060", Driver: "nvidia"},
		{Vendor: "AMD", Model: "AMD Radeon RX 6600", Driver: "amdgpu", VRAM: 8573157376},
		{Vendor: "ASPEED", Driver: "ast", Management: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// smbios builds a structure: its formatted bytes (header included) and its strings.
func smbios(typ byte, length int, set func(f []byte), strs ...string) []byte {
	f := make([]byte, length)
	f[0], f[1] = typ, byte(length)
	set(f)
	b := append([]byte{}, f...)
	for _, s := range strs {
		b = append(append(b, s...), 0)
	}
	if len(strs) == 0 {
		b = append(b, 0)
	}
	return append(b, 0)
}

func TestParseSMBIOSMemory(t *testing.T) {
	array := smbios(16, 0x17, func(f []byte) {
		f[5], f[6] = 0x03, 0x06 // system memory, multi-bit ECC
		binary.LittleEndian.PutUint16(f[0x0D:], 4)
	})
	module := func(sizeMB uint16, speed uint16) []byte {
		return smbios(17, 0x28, func(f []byte) {
			binary.LittleEndian.PutUint16(f[0x0C:], sizeMB)
			f[0x0E], f[0x12] = 0x09, 0x1A // DIMM, DDR4
			binary.LittleEndian.PutUint16(f[0x15:], 3200)
			binary.LittleEndian.PutUint16(f[0x20:], speed)
			f[0x17], f[0x1A] = 1, 2
		}, "Samsung", "M393A2K43DB3-CWE   ")
	}
	empty := smbios(17, 0x28, func(f []byte) { f[0x12] = 0x02 })
	end := smbios(127, 4, func([]byte) {})
	var b []byte
	for _, s := range [][]byte{array, module(16384, 2933), empty, module(16384, 2933), empty, end} {
		b = append(b, s...)
	}
	got := parseSMBIOSMemory(b)
	want := &wire.Memory{Type: "DDR4", Speed: 2933, Modules: 2, Slots: 4, Total: 32 << 30, Form: "DIMM", ECC: true, Manufacturer: "Samsung", Part: "M393A2K43DB3-CWE"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	// A VM's tables: "RAM" of unknown type.
	vm := smbios(17, 0x28, func(f []byte) {
		binary.LittleEndian.PutUint16(f[0x0C:], 8192)
		f[0x12] = 0x07
	})
	if got := parseSMBIOSMemory(append(vm, end...)); got != nil {
		t.Errorf("VM: got %+v, want nil", *got)
	}
}
