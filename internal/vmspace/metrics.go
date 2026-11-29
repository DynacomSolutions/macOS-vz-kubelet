package vmspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MetricsFile is the textfile that node_exporter reads (only *.prom files).
const MetricsFile = "mac_node_vm_admission.prom"

// Render writes the snapshot in the Prometheus text format.
func Render(s Snapshot) string {
	var b strings.Builder
	g := func(name, help, typ string, v uint64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %d\n", name, help, name, typ, name, v)
	}
	g("mac_node_vm_admission_enabled", "1 while the VM free-space admission guard is on.", "gauge", 1)
	if s.FreeOK {
		g("mac_node_vm_admission_free_bytes", "Free bytes on the VM disk volume at the last read.", "gauge", s.Free)
	}
	g("mac_node_vm_admission_reserved_bytes", "Growth that the admitted VMs may still add (their remaining reserve).", "gauge", s.Reserved)
	g("mac_node_vm_admission_min_free_bytes", "Free bytes that must stay free.", "gauge", s.Config.MinFree)
	g("mac_node_vm_admission_reserve_per_vm_bytes", "Growth budget of one VM.", "gauge", s.Config.ReservePerVM)
	g("mac_node_vm_admission_waiting", "Pods that wait for room.", "gauge", uint64(s.Waiting)) // nolint: gosec
	g("mac_node_vm_admission_admitted_total", "VMs admitted since the kubelet started.", "counter", s.Admitted)
	g("mac_node_vm_admission_refused_total", "Admission checks that refused a VM since the kubelet started.", "counter", s.Refused)
	perVM := func(name, help string, val func(VM) uint64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
		for _, v := range s.VMs {
			fmt.Fprintf(&b, "%s{pod=%q} %d\n", name, v.Key, val(v))
		}
	}
	perVM("mac_node_vm_disk_grown_bytes", "Allocated bytes that the VM clone disks added since the clone.", func(v VM) uint64 { return v.Grown })
	perVM("mac_node_vm_disk_virtual_bytes", "Virtual (apparent) size of the VM boot disk.", func(v VM) uint64 { return v.Virtual })
	perVM("mac_node_vm_disk_reserve_remaining_bytes", "Reserve that the VM may still use.", func(v VM) uint64 { return v.Remaining })
	return b.String()
}

// WriteMetrics writes the snapshot into dir as MetricsFile. The write is atomic: a temporary file in dir,
// mode 0644 set on the open descriptor, then a rename.
func WriteMetrics(dir string, s Snapshot) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	f, err := os.CreateTemp(dir, ".vmadmission.")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.WriteString(Render(s)); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, MetricsFile)); err != nil {
		return err
	}
	ok = true
	return nil
}

// RemoveMetrics deletes the metrics file of a stopped or disabled guard. A missing file is not an error.
func RemoveMetrics(dir string) {
	if dir == "" {
		return
	}
	_ = os.Remove(filepath.Join(dir, MetricsFile))
}
