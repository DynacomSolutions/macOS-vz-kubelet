package envcfg

import (
	"os"
	"strconv"
	"strings"

	"github.com/agoda-com/macOS-vz-kubelet/internal/vmspace"
)

const (
	// EnvVMMinFreeBytes is the free space that must stay on the VM disk volume (default 20 GB; 0 turns the guard off).
	EnvVMMinFreeBytes = "VZ_VM_MIN_FREE_BYTES"
	// EnvVMReserveBytes is the growth budget of one VM clone disk (default 40 GiB).
	EnvVMReserveBytes = "VZ_VM_RESERVE_BYTES"
	// EnvVMSpaceMetricsDir is the node_exporter textfile directory for the guard metrics (empty: no metrics file).
	EnvVMSpaceMetricsDir = "VZ_VM_SPACE_METRICS_DIR"
)

// VMSpace returns the VM admission limits from the environment. An empty, blank or unparseable value gives the default.
func VMSpace() vmspace.Config {
	return ResolveVMSpace(os.Getenv(EnvVMMinFreeBytes), os.Getenv(EnvVMReserveBytes))
}

// ResolveVMSpace parses the raw values; see VMSpace.
func ResolveVMSpace(minFree, reserve string) vmspace.Config {
	return vmspace.Config{
		MinFree:      parseOrDefault(minFree, vmspace.DefaultMinFree),
		ReservePerVM: parseOrDefault(reserve, vmspace.DefaultReservePerVM),
	}
}

func parseOrDefault(raw string, def uint64) uint64 {
	v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return def
	}
	return v
}
