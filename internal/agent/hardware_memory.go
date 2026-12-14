package agent

import (
	"encoding/binary"
	"io"
	"os"
	"strings"

	"github.com/prezmc/tainerhub/internal/wire"
)

// Memory: the firmware's SMBIOS tables list each memory slot and what's in
// it (type 17) and the memory array (type 16: slots, ECC). The kernel shows
// them at /sys/firmware/dmi/tables/DMI, readable by root only, and Docker
// hides /sys/firmware from containers. So the agent reads them where the
// optional mount puts them (/sys/firmware:/host/sys/firmware:ro: all of
// /sys/firmware, which every Linux server has, where the tables folder alone
// would stop the agent starting on servers without one), and
// from /sys/firmware where nothing hides it. Root's read of its own file
// needs no capability.

var dmiTables = []string{"/host/sys/firmware/dmi/tables/DMI", "/sys/firmware/dmi/tables/DMI"}

// SMBIOS memory types (type 17, offset 0x12) worth naming.
var memTypes = map[byte]string{
	0x12: "DDR", 0x13: "DDR2", 0x14: "DDR2 FB-DIMM", 0x18: "DDR3", 0x1A: "DDR4",
	0x1B: "LPDDR", 0x1C: "LPDDR2", 0x1D: "LPDDR3", 0x1E: "LPDDR4", 0x1F: "Logical non-volatile",
	0x20: "HBM", 0x21: "HBM2", 0x22: "DDR5", 0x23: "LPDDR5", 0x24: "HBM3",
}

// Form factors (offset 0x0E) worth naming.
var memForms = map[byte]string{0x09: "DIMM", 0x0D: "SO-DIMM", 0x0F: "FB-DIMM", 0x10: "Die"}

func readMemory(paths []string) *wire.Memory {
	for _, p := range paths {
		if b, err := readFileLimit(p, 1<<20); err == nil && len(b) > 0 {
			return parseSMBIOSMemory(b)
		}
	}
	return nil
}

func readFileLimit(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, max))
}

// parseSMBIOSMemory sums up the installed modules: their type and speed
// (the most common, if they differ), how many, how big, and how many slots
// there are. Nil when the tables list no module of a known type (VMs list
// "RAM" or "Other").
func parseSMBIOSMemory(b []byte) *wire.Memory {
	m := &wire.Memory{}
	types := map[string]int{}
	speeds := map[int]int{}
	forms := map[string]int{}
	for i := 0; i+4 <= len(b); {
		typ, n := b[i], int(b[i+1])
		if n < 4 || i+n > len(b) {
			break
		}
		f := b[i : i+n]
		// The strings follow, ending with a double NUL.
		j := i + n
		var strs []string
		start := j
		for j+1 < len(b) && !(b[j] == 0 && b[j+1] == 0) {
			if b[j] == 0 {
				strs = append(strs, string(b[start:j]))
				start = j + 1
			}
			j++
		}
		if j > start {
			strs = append(strs, string(b[start:j]))
		}
		str := func(off int) string {
			if off >= len(f) || f[off] == 0 || int(f[off]) > len(strs) {
				return ""
			}
			return cleanDMI(strs[f[off]-1])
		}
		word := func(off int) int {
			if off+2 > len(f) {
				return 0
			}
			return int(binary.LittleEndian.Uint16(f[off:]))
		}
		switch typ {
		case 16: // Physical Memory Array
			if len(f) >= 0x0F && f[5] == 0x03 { // used as system memory
				m.Slots += word(0x0D)
				if ec := f[6]; ec == 0x05 || ec == 0x06 || ec == 0x07 {
					m.ECC = true
				}
			}
		case 17: // Memory Device
			if len(f) < 0x15 {
				break
			}
			size := int64(word(0x0C))
			switch {
			case size == 0 || size == 0xFFFF: // empty slot, unknown
				size = 0
			case size == 0x7FFF && len(f) >= 0x20:
				size = int64(binary.LittleEndian.Uint32(f[0x1C:])) << 20
			case size&0x8000 != 0:
				size = (size & 0x7FFF) << 10
			default:
				size <<= 20
			}
			if size == 0 {
				break
			}
			t, ok := memTypes[f[0x12]]
			if !ok {
				break
			}
			m.Modules++
			m.Total += size
			types[t]++
			if fm := memForms[f[0x0E]]; fm != "" {
				forms[fm]++
			}
			speed := 0
			if len(f) >= 0x22 {
				speed = word(0x20) // configured speed
			}
			if (speed == 0 || speed == 0xFFFF) && len(f) >= 0x17 {
				speed = word(0x15) // the module's own
			}
			if speed > 0 && speed != 0xFFFF {
				speeds[speed]++
			}
			if m.Manufacturer == "" {
				m.Manufacturer = str(0x17)
			}
			if m.Part == "" {
				m.Part = strings.TrimSpace(str(0x1A))
			}
		}
		if typ == 127 { // end of table
			break
		}
		i = j + 2
	}
	if m.Modules == 0 {
		return nil
	}
	m.Type = most(types)
	m.Form = most(forms)
	best, bestN := 0, 0
	for s, n := range speeds {
		if n > bestN || (n == bestN && s > best) {
			best, bestN = s, n
		}
	}
	m.Speed = best
	if m.Slots < m.Modules {
		m.Slots = 0 // the array doesn't say, or says wrong
	}
	return m
}

func most(counts map[string]int) string {
	best, bestN := "", 0
	for k, n := range counts {
		if n > bestN || (n == bestN && k < best) {
			best, bestN = k, n
		}
	}
	return best
}
