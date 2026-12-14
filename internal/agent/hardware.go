package agent

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/prezmc/tainerhub/internal/wire"
)

// What a server is made of, for the Hosts page: its CPU, who made the
// machine, and whether it's a physical machine, a virtual machine or a
// system container (LXC, OpenVZ). Read once at connect: none of it changes
// while the agent runs.
//
// Everything here is world-readable, so it works with the agent's dropped
// capabilities: /proc/cpuinfo, /sys/class/dmi/id (the firmware's own
// description of the machine) and the device tree on boards without one
// (Raspberry Pi). Docker's /proc and /sys inside the agent's container are
// the server's, apart from what LXC overlays: an LXC container shows
// through the host's /proc mounted at /host/proc, which brings lxcfs's
// files with it.

type hwPaths struct {
	proc       string   // the agent's /proc: the kernel's own cpuinfo
	hostProc   string   // the server's /proc mounted in (optional): lxcfs's view in an LXC container
	sys        string   // /sys
	mountinfo  string   // the agent's /proc/self/mountinfo
	deviceTree string   // /proc/device-tree (or /sys/firmware/devicetree/base)
	dmiTables  []string // the SMBIOS tables, where they may be readable (see hardware_memory.go)
}

func defaultHWPaths() hwPaths {
	return hwPaths{
		proc:       "/proc",
		hostProc:   containerProc,
		sys:        "/sys",
		mountinfo:  "/proc/self/mountinfo",
		deviceTree: "/sys/firmware/devicetree/base",
		dmiTables:  dmiTables,
	}
}

func readHardware() *wire.Hardware { return readHardwareAt(defaultHWPaths()) }

var (
	hwOnce   sync.Once
	hwDone   = make(chan struct{})
	hwResult *wire.Hardware
)

// hardwareInfo reads the hardware once per agent process, off the
// connection's path: a panic leaves it out, and a read that doesn't finish
// within a few seconds (a wedged driver) leaves it out of this connection
// without holding the agent up. It's only ever passive reads of /proc and
// /sys, but describing the machine must never cost the agent its job.
func hardwareInfo() *wire.Hardware {
	hwOnce.Do(func() {
		go func() {
			defer close(hwDone)
			defer func() { _ = recover() }()
			hwResult = readHardware()
		}()
	})
	select {
	case <-hwDone:
		return hwResult
	case <-time.After(3 * time.Second):
		return nil
	}
}

func readHardwareAt(p hwPaths) *wire.Hardware {
	hw := &wire.Hardware{}
	cpu := p.proc + "/cpuinfo"
	if fileExists(p.hostProc + "/cpuinfo") {
		cpu = p.hostProc + "/cpuinfo"
	}
	ci := parseCPUInfo(readText(cpu))
	hw.CPUModel, hw.Sockets, hw.Cores, hw.Threads = ci.model, ci.sockets, ci.cores, ci.threads

	dmi := func(f string) string { return cleanDMI(readText(filepath.Join(p.sys, "class/dmi/id", f))) }
	hw.Vendor, hw.Product = dmi("sys_vendor"), dmi("product_name")
	if hw.Product == "" {
		// Home-built PCs often leave the system fields as placeholders; the board is what's known.
		hw.Vendor, hw.Product = dmi("board_vendor"), dmi("board_name")
	}
	if hw.Product == "" {
		hw.Product = strings.TrimRight(readText(filepath.Join(p.deviceTree, "model")), "\x00\n ")
	}

	hw.Kind, hw.Platform = classify(hw.Vendor, hw.Product, ci.hypervisor, readText(p.mountinfo), pathExists(p.proc+"/vz") && !pathExists(p.proc+"/bc"))
	hw.GPUs = readGPUs(p.sys, p.proc)
	// A VM's or container's tables describe made-up or someone else's memory.
	if hw.Kind != "vm" && hw.Kind != "container" {
		hw.Memory = readMemory(p.dmiTables)
	}
	if hw.CPUModel == "" && hw.Kind == "" && hw.Product == "" && len(hw.GPUs) == 0 {
		return nil
	}
	return hw
}

type cpuInfo struct {
	model                   string
	sockets, cores, threads int
	hypervisor              bool
}

// parseCPUInfo counts logical CPUs, distinct sockets and distinct physical
// cores (x86 lists "physical id" and "core id"; ARM doesn't, so there
// cores are left at 0 and threads says how many).
func parseCPUInfo(s string) cpuInfo {
	var ci cpuInfo
	sockets := map[string]bool{}
	cores := map[string]bool{}
	phys := ""
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "processor":
			ci.threads++
		case "model name", "Processor", "cpu model":
			if ci.model == "" {
				ci.model = strings.Join(strings.Fields(v), " ")
			}
		case "CPU part":
			// ARM lists no model name, only the core's part number.
			if ci.model == "" {
				ci.model = armParts[strings.ToLower(v)]
			}
		case "physical id":
			phys = v
			sockets[v] = true
		case "core id":
			cores[phys+"/"+v] = true
		case "flags":
			if !ci.hypervisor {
				for _, f := range strings.Fields(v) {
					if f == "hypervisor" {
						ci.hypervisor = true
						break
					}
				}
			}
		}
	}
	ci.sockets, ci.cores = len(sockets), len(cores)
	return ci
}

// ARM cores by their "CPU part" number in cpuinfo (implementer 0x41, ARM itself).
var armParts = map[string]string{
	"0xd03": "ARM Cortex-A53", "0xd04": "ARM Cortex-A35", "0xd05": "ARM Cortex-A55", "0xd07": "ARM Cortex-A57",
	"0xd08": "ARM Cortex-A72", "0xd09": "ARM Cortex-A73", "0xd0a": "ARM Cortex-A75", "0xd0b": "ARM Cortex-A76",
	"0xd0c": "ARM Neoverse N1", "0xd0d": "ARM Cortex-A77", "0xd41": "ARM Cortex-A78", "0xd40": "ARM Neoverse V1",
	"0xd49": "ARM Neoverse N2", "0xd4f": "ARM Neoverse V2", "0xc07": "ARM Cortex-A7", "0xc0f": "ARM Cortex-A15",
}

// VM makers, matched against the firmware's vendor and product, in order.
var hypervisors = []struct{ match, name string }{
	{"qemu", "KVM / QEMU"},
	{"kvm", "KVM / QEMU"},
	{"proxmox", "KVM / QEMU"},
	{"standard pc (", "KVM / QEMU"},
	{"vmware", "VMware"},
	{"virtualbox", "VirtualBox"},
	{"innotek", "VirtualBox"},
	{"parallels", "Parallels"},
	{"bhyve", "bhyve"},
	{"xen", "Xen"},
	{"nutanix", "Nutanix AHV"},
	{"openstack", "OpenStack"},
	{"amazon ec2", "Amazon EC2"},
	{"google compute engine", "Google Cloud"},
	{"digitalocean", "DigitalOcean"},
	{"hetzner", "Hetzner Cloud"},
	{"linode", "Linode"},
	{"akamai", "Linode"},
	{"vultr", "Vultr"},
	{"oraclecloud", "Oracle Cloud"},
	{"alibaba cloud", "Alibaba Cloud"},
	{"apple virtualization", "Apple Virtualization"},
}

// classify says "container" (with the container system), "vm" (with the
// hypervisor or cloud, when known) or "physical"; "" when nothing tells.
// In an LXC container the firmware fields are the host's, so the platform
// stays LXC whatever they say.
func classify(vendor, product string, hypervisorFlag bool, mountinfo string, openvz bool) (kind, platform string) {
	if strings.Contains(mountinfo, "lxcfs") {
		return "container", "LXC"
	}
	if openvz {
		return "container", "OpenVZ"
	}
	vp := strings.ToLower(vendor + " " + product)
	// Hyper-V names itself only as Microsoft's "Virtual Machine".
	if strings.Contains(vp, "microsoft") && strings.Contains(vp, "virtual machine") {
		return "vm", "Hyper-V"
	}
	for _, h := range hypervisors {
		if strings.Contains(vp, h.match) {
			// EC2 also sells whole machines ("m5.metal"), which have no hypervisor flag.
			if h.name == "Amazon EC2" && strings.Contains(vp, "metal") {
				return "physical", h.name
			}
			return "vm", h.name
		}
	}
	if hypervisorFlag {
		return "vm", ""
	}
	if strings.TrimSpace(vp) != "" {
		return "physical", ""
	}
	return "", ""
}

// cleanDMI drops the placeholders firmware leaves in fields the maker didn't fill in.
func cleanDMI(s string) string {
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case "", "to be filled by o.e.m.", "system product name", "system manufacturer", "default string",
		"not applicable", "not specified", "none", "unknown", "o.e.m.", "oem", "invalid", "x.x", "type1productconfigid", "base board product name":
		return ""
	}
	return s
}

func readText(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var b strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		b.WriteString(sc.Text())
		b.WriteByte('\n')
		if b.Len() > 4<<20 {
			break
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
