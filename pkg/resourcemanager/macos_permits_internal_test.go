package resourcemanager

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	vmdata "github.com/agoda-com/macOS-vz-kubelet/internal/data/vm"
	"github.com/agoda-com/macOS-vz-kubelet/internal/vmspace"
	"github.com/agoda-com/macOS-vz-kubelet/pkg/resource"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
)

// newPermitClient returns a client with two VMs, "a" and "b", each holding one of two permits.
func newPermitClient(t *testing.T) *MacOSClient {
	t.Helper()
	c := &MacOSClient{vms: vmdata.NewVirtualMachineData(), vmPermits: make(chan struct{}, 2)}
	for _, n := range []string{"a", "b"} {
		_, loaded := c.vms.LoadOrStore("ns", n, vmdata.VirtualMachineInfo{
			Resource:       resource.NewMacOSVirtualMachine(nil),
			PermitAcquired: true,
		})
		require.False(t, loaded)
		c.vmPermits <- struct{}{}
	}
	return c
}

// A pod deleted during its postStart hook must not make the late stopAfterPostStart take
// another VM's permit.
func TestStopAfterPostStartAfterDeleteKeepsOtherPermits(t *testing.T) {
	ctx := context.Background()
	c := newPermitClient(t)
	params := VirtualMachineParams{Namespace: "ns", Name: "a"}

	require.NoError(t, c.DeleteVirtualMachine(ctx, "ns", "a", 0))
	require.Len(t, c.vmPermits, 1)

	c.stopAfterPostStart(ctx, params, errors.New("ssh: connection closed")) // transport error after delete
	assert.Len(t, c.vmPermits, 1, "B still holds its permit")

	c.releasePermit(ctx, types.NamespacedName{Namespace: "ns", Name: "a"})
	assert.Len(t, c.vmPermits, 1, "releasing a permit for a missing entry never drains another")
}

// The hook error is stored with the stop, and the permit is released once.
func TestStopAfterPostStartRecordsErrorAndReleases(t *testing.T) {
	ctx := context.Background()
	c := newPermitClient(t)
	hookErr := errors.New("hook failed")

	c.stopAfterPostStart(ctx, VirtualMachineParams{Namespace: "ns", Name: "b"}, hookErr)

	info, ok := c.vms.Load("ns", "b")
	require.True(t, ok)
	assert.ErrorIs(t, info.Resource.Error(), hookErr)
	assert.Equal(t, resource.VirtualMachineStateFailed, info.Resource.State())
	assert.Len(t, c.vmPermits, 1, "only B's permit released")
}

func newSpaceClient(t *testing.T, free *atomic.Uint64) *MacOSClient {
	t.Helper()
	c := &MacOSClient{vms: vmdata.NewVirtualMachineData(), vmPermits: make(chan struct{}, 2)}
	c.space = vmspace.NewTracker(vmspace.Config{MinFree: 20_000_000_000, ReservePerVM: 40 << 30},
		func() (uint64, error) { return free.Load(), nil }, nil)
	_, loaded := c.vms.LoadOrStore("ns", "a", vmdata.VirtualMachineInfo{Resource: resource.NewMacOSVirtualMachine(nil)})
	require.False(t, loaded)
	return c
}

// A pod without room to grow waits, keeps no slot, and starts when space is free again.
func TestAcquirePermitWaitsForFreeSpace(t *testing.T) {
	old := spaceRetryInterval
	spaceRetryInterval = 5 * time.Millisecond
	t.Cleanup(func() { spaceRetryInterval = old })

	var free atomic.Uint64
	free.Store(30 << 30) // 30 GiB: less than 40 GiB reserve plus 20 GB floor
	c := newSpaceClient(t, &free)
	key := types.NamespacedName{Namespace: "ns", Name: "a"}

	type result struct {
		g   *permitGuard
		err error
	}
	done := make(chan result, 1)
	go func() {
		g, err := c.acquirePermit(context.Background(), key)
		done <- result{g, err}
	}()

	require.Eventually(t, func() bool { return c.space.Snapshot().Waiting == 1 }, 2*time.Second, 5*time.Millisecond)
	select {
	case <-done:
		t.Fatal("the pod started without room to grow")
	case <-time.After(50 * time.Millisecond):
	}
	// The retry loop holds the slot for a moment at each check, so look for the moment when it is free.
	require.Eventually(t, func() bool { return len(c.vmPermits) == 0 }, 2*time.Second, time.Millisecond, "a waiting pod does not keep a VM slot")

	free.Store(100 << 30)
	select {
	case r := <-done:
		require.NoError(t, r.err)
		require.NotNil(t, r.g)
	case <-time.After(2 * time.Second):
		t.Fatal("the pod did not start after space was free")
	}
	assert.Len(t, c.vmPermits, 1)
	assert.Len(t, c.space.Snapshot().VMs, 1)

	c.releasePermit(context.Background(), key)
	assert.Empty(t, c.vmPermits)
	assert.Empty(t, c.space.Snapshot().VMs, "the reserve is given back with the permit")
}

// A waiting pod that is deleted leaves nothing behind.
func TestAcquirePermitSpaceWaitCancelled(t *testing.T) {
	var free atomic.Uint64
	free.Store(1 << 30)
	c := newSpaceClient(t, &free)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.acquirePermit(ctx, types.NamespacedName{Namespace: "ns", Name: "a"})
		done <- err
	}()
	require.Eventually(t, func() bool { return c.space.Snapshot().Waiting == 1 }, 2*time.Second, 5*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("acquirePermit did not return after cancel")
	}
	assert.Equal(t, 0, c.space.Snapshot().Waiting)
	assert.Empty(t, c.vmPermits)
}
