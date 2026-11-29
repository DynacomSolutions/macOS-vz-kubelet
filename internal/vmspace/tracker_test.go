package vmspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

type fakeDisks struct {
	free  uint64
	err   error
	files map[string]DiskStat
}

func (f *fakeDisks) tracker(cfg Config) *Tracker {
	return NewTracker(cfg, func() (uint64, error) { return f.free, f.err }, func(p string) (DiskStat, error) {
		st, ok := f.files[p]
		if !ok {
			return DiskStat{}, os.ErrNotExist
		}
		return st, nil
	})
}

func TestTrackerOffWhenMinFreeZero(t *testing.T) {
	require.Nil(t, NewTracker(Config{ReservePerVM: 1}, nil, nil))
	var tr *Tracker
	d, err := tr.TryAdmit("a")
	require.NoError(t, err)
	require.True(t, d.Admit)
	tr.Release("a")
	tr.Forget("a")
	require.Equal(t, uint64(0), tr.Attach("a", "x"))
	require.Equal(t, Snapshot{}, tr.Snapshot())
}

func TestTrackerAdmitsOnlyWithRoomForGrowth(t *testing.T) {
	f := &fakeDisks{free: 100 * gib, files: map[string]DiskStat{}}
	tr := f.tracker(Config{MinFree: 20_000_000_000, ReservePerVM: 40 * gib})

	d, err := tr.TryAdmit("ns/a")
	require.NoError(t, err)
	require.True(t, d.Admit, "first VM: 100 - 40 >= 20 GB")

	// Before the clone exists the VM counts with its full reserve: 100 - 40 - 40 = 20 GiB >= 20 GB.
	d, _ = tr.TryAdmit("ns/b")
	require.True(t, d.Admit)
	d, _ = tr.TryAdmit("ns/c")
	require.False(t, d.Admit, "a third VM has no room: 100 - 80 - 40 < 20 GB")
	require.Equal(t, 80*gib, d.Reserved)

	snap := tr.Snapshot()
	require.Equal(t, uint64(2), snap.Admitted)
	require.Equal(t, uint64(1), snap.Refused)
	require.Equal(t, 1, snap.Waiting)

	// A released VM makes room: the waiting pod is admitted on the next try.
	tr.Release("ns/b")
	d, _ = tr.TryAdmit("ns/c")
	require.True(t, d.Admit)
	require.Equal(t, 0, tr.Snapshot().Waiting)
}

func TestTrackerAdmitIsIdempotentAndForgetWorks(t *testing.T) {
	f := &fakeDisks{free: 30 * gib, files: map[string]DiskStat{}}
	tr := f.tracker(Config{MinFree: 20_000_000_000, ReservePerVM: 40 * gib})
	d, _ := tr.TryAdmit("a")
	require.False(t, d.Admit)
	require.Equal(t, 1, tr.Snapshot().Waiting)
	tr.Forget("a")
	require.Equal(t, 0, tr.Snapshot().Waiting)

	f.free = 100 * gib
	d, _ = tr.TryAdmit("a")
	require.True(t, d.Admit)
	d, _ = tr.TryAdmit("a")
	require.True(t, d.Admit, "a second call for an admitted VM does not reserve twice")
	require.Equal(t, uint64(1), tr.Snapshot().Admitted)
}

func TestTrackerReadError(t *testing.T) {
	f := &fakeDisks{err: errors.New("boom")}
	tr := f.tracker(Config{MinFree: 1, ReservePerVM: 1})
	_, err := tr.TryAdmit("a")
	require.Error(t, err)
	require.Equal(t, uint64(0), tr.Snapshot().Admitted)
}

func TestTrackerGrowthShrinksReserve(t *testing.T) {
	f := &fakeDisks{free: 70 * gib, files: map[string]DiskStat{
		"disk": {Allocated: 16 * gib, Apparent: 80 * gib},
		"aux":  {Allocated: 1 << 20, Apparent: 33 << 20},
	}}
	tr := f.tracker(Config{MinFree: 20_000_000_000, ReservePerVM: 40 * gib})
	d, _ := tr.TryAdmit("a")
	require.True(t, d.Admit)
	require.Equal(t, 80*gib, tr.Attach("a", "disk", "aux"), "the virtual size of the boot disk is reported")

	// The guest has written 30 GiB since the clone, so the running VM may still add 10 GiB and the new VM 40 GiB.
	f.files["disk"] = DiskStat{Allocated: 46 * gib, Apparent: 80 * gib}
	f.free = 55 * gib
	d, _ = tr.TryAdmit("b")
	require.False(t, d.Admit, "55 - 10 - 40 = 5 GiB < 20 GB")
	require.Equal(t, 10*gib, d.Reserved)

	f.free = 71 * gib
	d, _ = tr.TryAdmit("b")
	require.True(t, d.Admit, "71 - 10 - 40 = 21 GiB >= 20 GB")

	snap := tr.Snapshot()
	require.Len(t, snap.VMs, 2)
	require.Equal(t, 30*gib, snap.VMs[0].Grown)
	require.Equal(t, 80*gib, snap.VMs[0].Virtual)
	require.Equal(t, 10*gib, snap.VMs[0].Remaining)
}

func TestTrackerVirtualSizeCapsReserve(t *testing.T) {
	// A guest cannot write more new blocks than the virtual size of its disk, so a 20 GiB disk reserves 20 GiB, not 40.
	// The baseline is not taken off: rewriting shared clone blocks uses new space without a change of st_blocks.
	f := &fakeDisks{free: 60 * gib, files: map[string]DiskStat{"disk": {Allocated: 12 * gib, Apparent: 20 * gib}}}
	tr := f.tracker(Config{MinFree: 20_000_000_000, ReservePerVM: 40 * gib})
	_, _ = tr.TryAdmit("a")
	tr.Attach("a", "disk")
	snap := tr.Snapshot()
	require.Equal(t, 20*gib, snap.VMs[0].Reserve)
	require.Equal(t, 20*gib, snap.Reserved)

	// A disk bigger than the budget keeps the budget.
	f.files["disk"] = DiskStat{Allocated: 12 * gib, Apparent: 80 * gib}
	require.Equal(t, 80*gib, tr.Attach("a", "disk"))
	require.Equal(t, 40*gib, tr.Snapshot().VMs[0].Reserve)
}

func TestTrackerMissingCloneCountsFullReserve(t *testing.T) {
	f := &fakeDisks{free: 100 * gib, files: map[string]DiskStat{}}
	tr := f.tracker(Config{MinFree: 20_000_000_000, ReservePerVM: 40 * gib})
	_, _ = tr.TryAdmit("a")
	require.Equal(t, uint64(0), tr.Attach("a", "gone")) // unreadable file: the entry stays unattached
	require.Equal(t, 40*gib, tr.Snapshot().Reserved)

	// A file that appears later must not make the shared clone blocks count as growth.
	f.files["gone"] = DiskStat{Allocated: 30 * gib, Apparent: 80 * gib}
	require.Equal(t, 40*gib, tr.Snapshot().Reserved)
	require.Equal(t, uint64(0), tr.Snapshot().VMs[0].Grown)
}

func TestStatFileUsesAllocatedSize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "disk.img")
	f, err := os.Create(p)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(1<<30)) // sparse: virtual 1 GiB, nothing allocated
	st, err := StatFile(p)
	require.NoError(t, err)
	require.Equal(t, uint64(1<<30), st.Apparent)
	require.Less(t, st.Allocated, uint64(1<<20), "a sparse file has almost no allocated blocks")
	_, err = f.WriteAt(make([]byte, 4<<20), 0)
	require.NoError(t, err)
	require.NoError(t, f.Sync())
	require.NoError(t, f.Close())
	st2, err := StatFile(p)
	require.NoError(t, err)
	require.GreaterOrEqual(t, st2.Allocated, uint64(4<<20))
	require.Equal(t, uint64(1<<30), st2.Apparent)
	_, err = StatFile(p + ".missing")
	require.Error(t, err)
}
