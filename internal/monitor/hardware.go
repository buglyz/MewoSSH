package monitor

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mewossh/internal/core"
)

// This suffix runs in the existing probe's SSH session on the first sample.
// Filter and deduplicate cpuinfo at source, keeping only names and MIDR pairs.
// No inventory command, elevated access or device serial number is needed.
const hardwareProbe = `; echo "---MEWO_SEC---"
if [ -r /proc/cpuinfo ]; then
	awk -F: '{
		key = $1; sub(/[[:space:]]+$/, "", key);
		val = substr($0, index($0, ":") + 1);
		sub(/^[[:space:]]+/, "", val);
		sub(/[[:space:]]+$/, "", val);
		if (key == "processor") imp = "";
		if (key == "model name" || key == "Processor") {
			if (val != "" && !models[val]++ && model_count++ < 8) print "cpu-model\t" val;
		} else if (key == "CPU implementer") {
			imp = val;
		} else if (key == "CPU part") {
			pair = imp " " val;
			if (imp != "" && val != "" && !parts[pair]++ && part_count++ < 16) print "cpu-part\t" pair;
		} else if (key == "Hardware" && !hardware++) {
			print "cpuinfo-hardware\t" val;
		}
	}' /proc/cpuinfo 2>/dev/null
else
	printf 'cpu-model\t%s\n' "$(sysctl -n machdep.cpu.brand_string 2>/dev/null)"
fi
if [ -r /sys/class/dmi/id/product_name ]; then
	product= vendor=
	IFS= read -r product < /sys/class/dmi/id/product_name
	[ ! -r /sys/class/dmi/id/sys_vendor ] || IFS= read -r vendor < /sys/class/dmi/id/sys_vendor
	printf 'system-vendor\t%s\nsystem-model\t%s\n' "$vendor" "$product"
fi
if [ -r /proc/device-tree/model ]; then
	printf 'device-model\t%s\n' "$(tr -d '\000' < /proc/device-tree/model)"
elif [ ! -r /proc/cpuinfo ]; then
	printf 'device-model\t%s\n' "$(sysctl -n hw.model 2>/dev/null)"
fi
:`

type hostHardware struct {
	model, coreModels, identifiers, system string
}

func probeCommand(st *SampleState) string {
	if st == nil || st.hardware == nil {
		return probeScript + hardwareProbe
	}
	return probeScript
}

func (hw hostHardware) apply(snap *core.HostMetricsSnapshot) {
	snap.CPUModel = hw.model
	snap.CPUCoreModels = hw.coreModels
	snap.CPUIdentifiers = hw.identifiers
	snap.SystemModel = hw.system
}

func parseHostHardware(text string) hostHardware {
	hw := hostHardware{}
	var models, coreNames, ids []string
	var vendor, product, device, board string
	for _, line := range strings.Split(text, "\n") {
		key, raw, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		val := cleanHardwareValue(raw)
		if val == "" {
			continue
		}
		switch key {
		case "cpu-model":
			if !genericARMName(val) && !slices.Contains(models, val) {
				models = append(models, val)
			}
		case "cpu-part":
			if name, id := armCoreIdentity(val); name != "" {
				if !slices.Contains(coreNames, name) {
					coreNames = append(coreNames, name)
				}
			} else if id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		case "system-vendor":
			vendor = val
		case "system-model":
			product = val
		case "device-model":
			device = val
		case "cpuinfo-hardware":
			board = val
		}
	}
	hw.model = strings.Join(models, " / ")
	hw.coreModels = strings.Join(coreNames, " / ")
	hw.identifiers = strings.Join(ids, " / ")
	switch {
	case product != "":
		hw.system = systemModel(vendor, product)
	case device != "":
		hw.system = device
	default:
		hw.system = board
	}
	return hw
}

func systemModel(vendor, product string) string {
	vendor, product = cleanHardwareValue(vendor), cleanHardwareValue(product)
	if product == "" || vendor == "" || strings.HasPrefix(strings.ToLower(product), strings.ToLower(vendor)) {
		return product
	}
	return vendor + " " + product
}

func cleanHardwareValue(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	switch strings.ToLower(s) {
	case "-", "unknown", "not applicable", "not available", "not specified", "n/a",
		"none", "default string", "system manufacturer", "system product name", "to be filled by o.e.m.":
		return ""
	}
	return s
}

func genericARMName(s string) bool {
	s = strings.ToLower(s)
	return s == "aarch64" || s == "arm" || strings.HasPrefix(s, "armv") ||
		strings.HasPrefix(s, "aarch64 processor") || strings.HasPrefix(s, "arm processor")
}

func armCoreIdentity(s string) (name, id string) {
	f := strings.Fields(s)
	if len(f) != 2 {
		return "", ""
	}
	vendor, e1 := strconv.ParseUint(f[0], 0, 8)
	part, e2 := strconv.ParseUint(f[1], 0, 12)
	if e1 != nil || e2 != nil {
		return "", ""
	}
	return armCoreNames[uint32(vendor)<<12|uint32(part)], fmt.Sprintf("0x%02x:0x%03x", vendor, part)
}

// Common Linux MIDR identities, using the implementer as well as the part.
// IDs are from Linux arch/arm64/include/asm/cputype.h; these are core names,
// never a guess at the complete SoC or cloud instance's processor SKU.
var armCoreNames = map[uint32]string{
	0x41d03: "Arm Cortex-A53",
	0x41d05: "Arm Cortex-A55",
	0x41d07: "Arm Cortex-A57",
	0x41d08: "Arm Cortex-A72",
	0x41d0b: "Arm Cortex-A76",
	0x41d0c: "Arm Neoverse-N1",
	0x41d0d: "Arm Cortex-A77",
	0x41d40: "Arm Neoverse-V1",
	0x41d41: "Arm Cortex-A78",
	0x41d44: "Arm Cortex-X1",
	0x41d46: "Arm Cortex-A510",
	0x41d47: "Arm Cortex-A710",
	0x41d49: "Arm Neoverse-N2",
	0x41d4f: "Arm Neoverse-V2",
	0x41d80: "Arm Cortex-A520",
	0x41d81: "Arm Cortex-A720",
	0x41d84: "Arm Neoverse-V3",
	0xc0ac3: "Ampere-1",
	0xc0ac4: "Ampere-1a",
	0x6dd49: "Microsoft Azure Cobalt 100",
}
