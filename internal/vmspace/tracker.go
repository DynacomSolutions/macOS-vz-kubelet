package vmspace

import (
	"fmt"
	"os"
	"sort"
	"sync"
	"syscall"
)

// Defaults of the guard. The floor is decimal (20 GB) as the owner ordered; the reserve is binary.
const (
	DefaultMinFree      uint64 = 20_000_000_000
	DefaultReservePerVM uint64 = 40 << 30
)

// Config holds the limits of the guard.
type Config struct {
	// MinFree is the free space that must stay on the volume. 0 turns the guard off.
	MinFree uint64
	// ReservePerVM is the growth budget of one VM clone disk.
	ReservePerVM uint64
}

// DiskStat is the size of one clone file.
type DiskStat struct {
	// Allocated is the allocated size (st_blocks * 512), not the apparent size.
	Allocated uint64
	// Apparent is the virtual size (st_size): the most that the guest can fill.
	Apparent uint64
}

// StatFunc reads the size of a clone file. FreeFunc reads the free bytes of the volume.
type (
	StatFunc func(path string) (DiskStat, error)
	FreeFunc func() (uint64, error)
)

// StatFile reads the allocated and apparent size of a file.
func StatFile(path string) (DiskStat, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return DiskStat{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return DiskStat{}, fmt.Errorf("no stat_t for %s", path)
	}
	return DiskStat{Allocated: uint64(st.Blocks) * 512, Apparent: uint64(fi.Size())}, nil // nolint: gosec
}

type entry struct {
	paths     []string
	attached  bool
	baseline  uint64 // allocated bytes right after the clone
	virtual   uint64 // apparent size of the first path (the boot disk)
	lastGrown uint64
}

// Tracker admits VMs and follows the growth of the admitted ones.
// A nil Tracker admits everything. It is safe for concurrent use.
type Tracker struct {
	cfg  Config
	free FreeFunc
	stat StatFunc

	mu      sync.Mutex
	vms     map[string]*entry
	waiting map[string]struct{}

	admitted uint64
	refused  uint64
	last     Decision
}

// NewTracker returns a tracker. A zero MinFree returns nil, which disables the guard.
func NewTracker(cfg Config, free FreeFunc, stat StatFunc) *Tracker {
	if cfg.MinFree == 0 {
		return nil
	}
	if stat == nil {
		stat = StatFile
	}
	return &Tracker{cfg: cfg, free: free, stat: stat, vms: map[string]*entry{}, waiting: map[string]struct{}{}}
}

// Config returns the limits of the tracker.
func (t *Tracker) Config() Config {
	if t == nil {
		return Config{}
	}
	return t.cfg
}

// guest measures one admitted VM. The reserve is capped by the virtual size: a guest cannot write more new
// blocks than its disk holds. Callers hold t.mu.
func (t *Tracker) guest(e *entry) Guest {
	g := Guest{Reserve: t.cfg.ReservePerVM}
	if !e.attached {
		return g
	}
	var now uint64
	for _, p := range e.paths {
		if st, err := t.stat(p); err == nil {
			now = satAdd(now, st.Allocated)
		}
	}
	if now > e.baseline {
		g.Grown = now - e.baseline
	}
	// New blocks cannot be more than the virtual size of the disk. The baseline is not taken off: a guest that rewrites shared
	// clone blocks uses new space without a change of st_blocks, so the room left is the virtual size minus the growth.
	if e.virtual > 0 && e.virtual < g.Reserve {
		g.Reserve = e.virtual
	}
	e.lastGrown = g.Grown
	return g
}

func (t *Tracker) running(skip string) []Guest {
	out := make([]Guest, 0, len(t.vms))
	for k, e := range t.vms {
		if k != skip {
			out = append(out, t.guest(e))
		}
	}
	return out
}

// TryAdmit checks whether the VM with the given key may start. When it may, the VM is registered with its
// full reserve in the same step, so two VMs cannot both use the same free space. A key that is already
// admitted is admitted again without a new check.
func (t *Tracker) TryAdmit(key string) (Decision, error) {
	if t == nil {
		return Decision{Admit: true}, nil
	}
	free, err := t.free()
	if err != nil {
		return Decision{}, fmt.Errorf("read free space: %w", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.vms[key]; ok {
		return Decision{Admit: true, Free: free, MinFree: t.cfg.MinFree}, nil
	}
	d := Check(free, t.running(""), t.cfg.ReservePerVM, t.cfg.MinFree)
	t.last = d
	if !d.Admit {
		t.refused++
		t.waiting[key] = struct{}{}
		return d, nil
	}
	t.admitted++
	delete(t.waiting, key)
	t.vms[key] = &entry{}
	return d, nil
}

// Forget removes a pod from the waiting list (the pod was deleted while it waited).
func (t *Tracker) Forget(key string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.waiting, key)
}

// Attach records the clone files of an admitted VM. The first path is the boot disk. The allocated size at
// this moment is the baseline: a clone shares blocks with the cached image, so only the later growth counts.
// It returns the virtual size of the boot disk, or 0 when the VM is unknown or the file cannot be read.
func (t *Tracker) Attach(key string, paths ...string) uint64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.vms[key]
	if !ok {
		return 0
	}
	e.paths = append([]string(nil), paths...)
	e.baseline, e.virtual = 0, 0
	for i, p := range paths {
		st, err := t.stat(p)
		if err != nil {
			// No baseline means shared clone blocks would count as growth later. Stay unattached: the full reserve holds.
			e.attached = false
			e.baseline, e.virtual = 0, 0
			return 0
		}
		e.baseline = satAdd(e.baseline, st.Allocated)
		if i == 0 {
			e.virtual = st.Apparent
		}
	}
	e.attached = true
	return e.virtual
}

// Release forgets an admitted VM. Its clone disk is deleted at the end of the job.
func (t *Tracker) Release(key string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.vms, key)
	delete(t.waiting, key)
}

// VM is the measured state of one admitted VM.
type VM struct {
	Key       string
	Grown     uint64
	Virtual   uint64
	Reserve   uint64
	Remaining uint64
}

// Snapshot is the state of the guard for logs and metrics.
type Snapshot struct {
	Config   Config
	Free     uint64
	FreeOK   bool
	Reserved uint64
	Admitted uint64
	Refused  uint64
	Waiting  int
	VMs      []VM
}

// Snapshot measures every admitted VM and reads the free space.
func (t *Tracker) Snapshot() Snapshot {
	if t == nil {
		return Snapshot{}
	}
	free, err := t.free()
	t.mu.Lock()
	defer t.mu.Unlock()
	s := Snapshot{Config: t.cfg, Free: free, FreeOK: err == nil, Admitted: t.admitted, Refused: t.refused, Waiting: len(t.waiting)}
	keys := make([]string, 0, len(t.vms))
	for k := range t.vms {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e := t.vms[k]
		g := t.guest(e)
		s.Reserved = satAdd(s.Reserved, g.Remaining())
		s.VMs = append(s.VMs, VM{Key: k, Grown: g.Grown, Virtual: e.virtual, Reserve: g.Reserve, Remaining: g.Remaining()})
	}
	return s
}
