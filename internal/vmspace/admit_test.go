package vmspace

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

const gib = uint64(1 << 30)

func TestGuestRemaining(t *testing.T) {
	require.Equal(t, 40*gib, Guest{Reserve: 40 * gib}.Remaining())
	require.Equal(t, 15*gib, Guest{Reserve: 40 * gib, Grown: 25 * gib}.Remaining())
	require.Equal(t, uint64(0), Guest{Reserve: 40 * gib, Grown: 40 * gib}.Remaining())
	require.Equal(t, uint64(0), Guest{Reserve: 40 * gib, Grown: 90 * gib}.Remaining(), "growth past the reserve never goes negative")
}

func TestSumRemainingSaturates(t *testing.T) {
	require.Equal(t, uint64(0), SumRemaining(nil))
	require.Equal(t, uint64(math.MaxUint64), SumRemaining([]Guest{{Reserve: math.MaxUint64}, {Reserve: 5}}))
}

func TestCheck(t *testing.T) {
	minFree := uint64(20_000_000_000)
	reserve := 40 * gib
	tests := []struct {
		name      string
		free      uint64
		running   []Guest
		admit     bool
		reserved  uint64
		shortfall uint64
	}{
		{"idle node, plenty of room", 200 * gib, nil, true, 0, 0},
		{"idle node, exactly at the limit", reserve + minFree, nil, true, 0, 0},
		{"idle node, one byte short", reserve + minFree - 1, nil, false, 0, 1},
		{"the 29 Nov case: 25 GiB free, no VM", 25 * gib, nil, false, 0, 0},
		{"one fresh VM running", 100 * gib, []Guest{{Reserve: reserve}}, true, reserve, 0},
		{"one fresh VM running, over the limit", 80 * gib, []Guest{{Reserve: reserve}}, false, reserve, 2*reserve + minFree - 80*gib},
		{"one VM half grown frees reserve", 80 * gib, []Guest{{Reserve: reserve, Grown: 20 * gib}}, true, 20 * gib, 0},
		{"two VMs, partly grown, under the limit", 95 * gib,
			[]Guest{{Reserve: reserve, Grown: 30 * gib}, {Reserve: reserve, Grown: 10 * gib}}, false, 40 * gib, 80*gib + minFree - 95*gib},
		{"two VMs, partly grown, over the limit", 120 * gib,
			[]Guest{{Reserve: reserve, Grown: 30 * gib}, {Reserve: reserve, Grown: 10 * gib}}, true, 40 * gib, 0},
		{"a VM past its reserve counts as 0", 70 * gib,
			[]Guest{{Reserve: reserve, Grown: 55 * gib}, {Reserve: reserve, Grown: 40 * gib}}, true, 0, 0},
		{"free below the floor already", minFree - 1, nil, false, 0, reserve + 1},
		{"two VMs partly grown just fit", 80*gib + 20_000_000_000, []Guest{{Reserve: reserve, Grown: 30 * gib}, {Reserve: reserve, Grown: 10 * gib}}, true, 40 * gib, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := Check(tc.free, tc.running, reserve, minFree)
			require.Equal(t, tc.admit, d.Admit)
			require.Equal(t, tc.reserved, d.Reserved)
			if tc.name == "the 29 Nov case: 25 GiB free, no VM" {
				tc.shortfall = reserve + minFree - 25*gib
			}
			require.Equal(t, tc.shortfall, d.Shortfall)
			if d.Admit {
				require.GreaterOrEqual(t, tc.free-d.Reserved-reserve, uint64(minFree), "admission keeps the floor")
			}
		})
	}
}

func TestCheckSaturatedNeverAdmits(t *testing.T) {
	d := Check(math.MaxUint64-1, []Guest{{Reserve: math.MaxUint64}}, math.MaxUint64, 1)
	require.False(t, d.Admit)
}
