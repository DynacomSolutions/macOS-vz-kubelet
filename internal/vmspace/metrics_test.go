package vmspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenderAndWriteMetrics(t *testing.T) {
	s := Snapshot{
		Config: Config{MinFree: 20_000_000_000, ReservePerVM: 40 * gib},
		Free:   55 * gib, FreeOK: true, Reserved: 10 * gib, Admitted: 3, Refused: 7, Waiting: 1,
		VMs: []VM{{Key: "ns/a", Grown: 30 * gib, Virtual: 80 * gib, Reserve: 40 * gib, Remaining: 10 * gib}},
	}
	out := Render(s)
	for _, want := range []string{
		"mac_node_vm_admission_free_bytes 59055800320\n",
		"mac_node_vm_admission_reserved_bytes 10737418240\n",
		"mac_node_vm_admission_min_free_bytes 20000000000\n",
		"mac_node_vm_admission_reserve_per_vm_bytes 42949672960\n",
		"mac_node_vm_admission_waiting 1\n",
		"mac_node_vm_admission_admitted_total 3\n",
		"mac_node_vm_admission_refused_total 7\n",
		`mac_node_vm_disk_grown_bytes{pod="ns/a"} 32212254720` + "\n",
		`mac_node_vm_disk_virtual_bytes{pod="ns/a"} 85899345920` + "\n",
		`mac_node_vm_disk_reserve_remaining_bytes{pod="ns/a"} 10737418240` + "\n",
	} {
		require.Contains(t, out, want)
	}

	dir := t.TempDir()
	require.NoError(t, WriteMetrics(dir, s))
	b, err := os.ReadFile(filepath.Join(dir, MetricsFile))
	require.NoError(t, err)
	require.Equal(t, out, string(b))
	fi, err := os.Stat(filepath.Join(dir, MetricsFile))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o644), fi.Mode().Perm())
	ents, _ := os.ReadDir(dir)
	require.Len(t, ents, 1, "no temporary file stays behind")

	RemoveMetrics(dir)
	_, err = os.Stat(filepath.Join(dir, MetricsFile))
	require.True(t, os.IsNotExist(err), "the file is removed when the guard stops")
	RemoveMetrics(dir) // a missing file is fine
	RemoveMetrics("")

	require.Error(t, WriteMetrics(filepath.Join(dir, "missing"), s))
	require.NotContains(t, Render(Snapshot{}), "mac_node_vm_admission_free_bytes")
}
