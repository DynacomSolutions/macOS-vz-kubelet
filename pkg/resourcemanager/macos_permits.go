package resourcemanager

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	vmdata "github.com/agoda-com/macOS-vz-kubelet/internal/data/vm"

	"github.com/virtual-kubelet/virtual-kubelet/errdefs"
	"github.com/virtual-kubelet/virtual-kubelet/log"

	"k8s.io/apimachinery/pkg/types"
)

type permitGuard struct {
	client    *MacOSClient
	key       types.NamespacedName
	committed atomic.Bool
	release   sync.Once
}

func (g *permitGuard) Commit() {
	g.committed.Store(true)
}

func (g *permitGuard) Release(ctx context.Context) {
	g.release.Do(func() {
		if g.committed.Load() {
			return
		}
		if g.client != nil {
			g.client.releasePermit(ctx, g.key)
		}
	})
}

// spaceRetryInterval is how long a pod waits before the next free-space check after a refusal.
var spaceRetryInterval = 5 * time.Second

// acquirePermit blocks until a capacity permit is available and the host has room for the VM to grow,
// or the context is cancelled. A refused pod is not failed: it gives its slot back and waits, so it stays
// Pending and starts by itself when a running VM ends.
func (c *MacOSClient) acquirePermit(ctx context.Context, key types.NamespacedName) (*permitGuard, error) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	spaceKey := key.String()
	refusals := 0

	for {
		select {
		case c.vmPermits <- struct{}{}:
			admitted := c.admitSpace(ctx, spaceKey, refusals)
			if !admitted {
				<-c.vmPermits
				c.writeSpaceMetrics(ctx) // after the slot is back: the write does disk work
				refusals++
				if err := sleepCtx(ctx, spaceRetryInterval); err != nil {
					c.space.Forget(spaceKey)
					return nil, err
				}
				continue
			}
			c.writeSpaceMetrics(ctx)
			err := c.markPermitAcquired(key)
			if err != nil {
				<-c.vmPermits
				c.space.Release(spaceKey)
				log.G(ctx).WithError(err).Warn("failed to mark VM permit as acquired")
				return nil, err
			}
			// shortcut: a Delete racing between the send above and markPermitAcquired (its
			// releasePermit sees PermitAcquired=false, then Delete removes the entry) strands
			// this token, lowering capacity until restart; fixing it needs a per-guard token
			// owner shared with Delete, upgrade if pods are often deleted while still waiting.
			return &permitGuard{client: c, key: key}, nil
		case <-ticker.C:
			log.G(ctx).Debug("waiting for resources to be available")
		case <-ctx.Done():
			c.space.Forget(spaceKey)
			return nil, ctx.Err()
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *MacOSClient) markPermitAcquired(key types.NamespacedName) error {
	// permitClaimed is set inside the Compute callback, which executes synchronously,
	// so it is safe to read after Compute returns.
	permitClaimed := false
	_, found := c.vms.Update(key.Namespace, key.Name, func(info vmdata.VirtualMachineInfo) vmdata.VirtualMachineInfo {
		if !info.PermitAcquired {
			info.PermitAcquired = true
			permitClaimed = true
		}
		return info
	})

	if !found {
		return errdefs.NotFound("virtual machine info expired")
	}
	if !permitClaimed {
		return errdefs.AsInvalidInput(fmt.Errorf("virtual machine permit already acquired"))
	}
	return nil
}

func (c *MacOSClient) releasePermit(ctx context.Context, key types.NamespacedName) {
	// shouldRelease is set inside the Compute callback, which executes synchronously,
	// so it is safe to read after Compute returns.
	shouldRelease := false
	// No entry means nothing to release: whoever deleted it already released its permit, and
	// draining here would take another VM's permit.
	c.vms.Update(key.Namespace, key.Name, func(info vmdata.VirtualMachineInfo) vmdata.VirtualMachineInfo {
		if info.PermitAcquired {
			info.PermitAcquired = false
			shouldRelease = true
		}
		return info
	})

	// Drain channel OUTSIDE Compute to avoid blocking while holding lock
	if shouldRelease {
		c.space.Release(key.String())
		_, ok := <-c.vmPermits
		if !ok {
			log.G(ctx).WithField("namespace", key.Namespace).WithField("name", key.Name).
				Warn("expected to release VM permit but channel was closed")
		}
	}
}
