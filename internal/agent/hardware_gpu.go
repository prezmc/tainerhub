package agent

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/prezmc/tainerhub/internal/wire"
)

// GPUs: the display controllers on the server's PCI bus, from sysfs, which
// Docker shows read-only inside the agent's container. sysfs gives vendor
// and device numbers, not names (those live in the pci.ids database, which
// the agent doesn't carry), so the name comes from where a driver gives
// one: NVIDIA's /proc/driver/nvidia, and AMD's product_name. Otherwise it's
// the vendor and driver ("Intel graphics (i915)").

// PCI vendors of display controllers.
var gpuVendors = map[string]string{
	"0x8086": "Intel",
	"0x1002": "AMD",
	"0x1022": "AMD",
	"0x10de": "NVIDIA",
	"0x1a03": "ASPEED",
	"0x102b": "Matrox",
	"0x5143": "Qualcomm",
	"0x1ed5": "Moore Threads",
}

// Emulated displays of VMs: not a GPU anyone can use, so left out.
var virtualGPUVendors = map[string]bool{
	"0x1234": true, // QEMU's standard VGA (bochs)
	"0x1af4": true, // virtio-gpu
	"0x1b36": true, // QXL
	"0x15ad": true, // VMware SVGA
	"0x1414": true, // Hyper-V
	"0x80ee": true, // VirtualBox
	"0x1013": true, // Cirrus Logic, as QEMU emulates it
}

func readGPUs(sys, proc string) []wire.GPU {
	devs, _ := filepath.Glob(filepath.Join(sys, "bus/pci/devices/*"))
	sort.Strings(devs)
	var out []wire.GPU
	for _, d := range devs {
		class := strings.TrimSpace(readText(filepath.Join(d, "class")))
		// 0x0300 VGA, 0x0302 3D controller (compute cards), 0x0380 other display.
		if !strings.HasPrefix(class, "0x0300") && !strings.HasPrefix(class, "0x0302") && !strings.HasPrefix(class, "0x0380") {
			continue
		}
		vendorID := strings.ToLower(strings.TrimSpace(readText(filepath.Join(d, "vendor"))))
		if virtualGPUVendors[vendorID] {
			continue
		}
		g := wire.GPU{Vendor: gpuVendors[vendorID]}
		if link, err := os.Readlink(filepath.Join(d, "driver")); err == nil {
			g.Driver = filepath.Base(link)
		}
		addr := filepath.Base(d)
		switch {
		case vendorID == "0x10de":
			g.Model = nvidiaModel(proc, addr)
		case vendorID == "0x1002":
			g.Model = strings.TrimSpace(readText(filepath.Join(d, "product_name")))
		}
		if v, err := strconv.ParseInt(strings.TrimSpace(readText(filepath.Join(d, "mem_info_vram_total"))), 10, 64); err == nil && v > 0 {
			g.VRAM = v
		}
		// Servers' management controllers draw the console: a display, not a GPU to compute on.
		g.Management = vendorID == "0x1a03" || vendorID == "0x102b"
		if g.Vendor == "" {
			g.Vendor = "PCI " + vendorID
		}
		out = append(out, g)
	}
	return out
}

// nvidiaModel reads the card's name from NVIDIA's driver ("Model: NVIDIA
// GeForce RTX 3060"); "" without the proprietary driver.
func nvidiaModel(proc, addr string) string {
	for _, line := range strings.Split(readText(filepath.Join(proc, "driver/nvidia/gpus", addr, "information")), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "Model" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
