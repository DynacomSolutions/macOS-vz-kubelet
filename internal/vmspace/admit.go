// Package vmspace decides whether the host has room to start another macOS VM.
//
// A VM clone disk is sparse and grows while the guest runs (about 21 GiB for one
// Unreal build). A free-space check at VM start is therefore not enough: the
// room that the VMs already running will still use must stay free as well.
package vmspace

import "math"

// Guest is the growth state of one admitted VM.
type Guest struct {
	// Reserve is the growth budget of the VM: the most bytes its clone disks may add.
	Reserve uint64
	// Grown is how many bytes the clone disks have already added since the clone.
	Grown uint64
}

// Remaining is the part of the reserve that the VM has not used yet.
func (g Guest) Remaining() uint64 {
	if g.Grown >= g.Reserve {
		return 0
	}
	return g.Reserve - g.Grown
}

// SumRemaining adds the remaining reserve of every guest. It saturates at MaxUint64.
func SumRemaining(guests []Guest) uint64 {
	var sum uint64
	for _, g := range guests {
		sum = satAdd(sum, g.Remaining())
	}
	return sum
}

// Decision is the result of one admission check.
type Decision struct {
	Admit bool
	// Free is the free space that the check used.
	Free uint64
	// Reserved is the remaining reserve of the running VMs.
	Reserved uint64
	// NewReserve is the reserve of the VM that asks to start.
	NewReserve uint64
	// MinFree is the floor that must stay free.
	MinFree uint64
	// Shortfall is how many bytes are missing. It is 0 when Admit is true.
	Shortfall uint64
}

// Check admits a new VM only when free - sum(remaining reserve of running VMs) - newReserve >= minFree.
func Check(free uint64, running []Guest, newReserve, minFree uint64) Decision {
	reserved := SumRemaining(running)
	need := satAdd(satAdd(reserved, newReserve), minFree)
	d := Decision{Free: free, Reserved: reserved, NewReserve: newReserve, MinFree: minFree}
	if free >= need {
		d.Admit = true
		return d
	}
	d.Shortfall = need - free
	return d
}

func satAdd(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}
