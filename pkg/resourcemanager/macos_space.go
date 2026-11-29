package resourcemanager

import (
	"context"
	"os"
	"time"

	"github.com/agoda-com/macOS-vz-kubelet/internal/diskguard"
	"github.com/agoda-com/macOS-vz-kubelet/internal/envcfg"
	"github.com/agoda-com/macOS-vz-kubelet/internal/utils"
	"github.com/agoda-com/macOS-vz-kubelet/internal/vmspace"

	"github.com/virtual-kubelet/virtual-kubelet/log"
)

const (
	spaceMetricsInterval = 15 * time.Second
	// spaceLogEvery makes a waiting pod log its refusal at Warn level once per this many checks.
	spaceLogEvery = 12
)

// newSpaceTracker builds the admission guard for the volume that holds the VM clone disks.
// It returns nil (guard off) when VZ_VM_MIN_FREE_BYTES is 0.
func newSpaceTracker() *vmspace.Tracker {
	dir := os.TempDir()
	return vmspace.NewTracker(envcfg.VMSpace(), func() (uint64, error) { return diskguard.FreeBytes(dir) }, nil)
}

// admitSpace asks the guard whether the VM may start now. A false result means the pod waits.
func (c *MacOSClient) admitSpace(ctx context.Context, key string, refusals int) bool {
	if c.space == nil {
		return true
	}
	d, err := c.space.TryAdmit(key)
	logger := log.G(ctx).WithField("pod", key)
	switch {
	case err != nil:
		logger.WithError(err).Warn("VM admission: cannot read free space; the pod waits")
		return false
	case !d.Admit:
		logf := logger.Debugf
		if refusals%spaceLogEvery == 0 {
			logf = logger.Warnf
		}
		logf("VM admission refused, the pod waits: %d bytes free, %d reserved for running VMs, %d reserve for this VM, %d must stay free; %d bytes short",
			d.Free, d.Reserved, d.NewReserve, d.MinFree, d.Shortfall)
		return false
	}
	logger.Infof("VM admission granted: %d bytes free, %d reserved for running VMs, %d reserve for this VM, %d must stay free",
		d.Free, d.Reserved, d.NewReserve, d.MinFree)
	return true
}

// trackCloneDisks tells the guard where the clone disks of an admitted VM are, so it can follow their growth.
func (c *MacOSClient) trackCloneDisks(ctx context.Context, key, uid, blockPath, auxPath string) {
	if c.space == nil {
		return
	}
	fc := utils.NewFileCloner()
	virtual := c.space.Attach(key, fc.ClonedPath(blockPath, uid), fc.ClonedPath(auxPath, uid))
	log.G(ctx).WithField("pod", key).Infof("VM clone disk virtual size %d bytes; reserve per VM %d bytes", virtual, c.space.Config().ReservePerVM)
	c.writeSpaceMetrics(ctx)
}

func (c *MacOSClient) writeSpaceMetrics(ctx context.Context) {
	if c.space == nil || c.spaceMetricsDir == "" {
		return
	}
	c.spaceMetricsMu.Lock()
	defer c.spaceMetricsMu.Unlock()
	if err := vmspace.WriteMetrics(c.spaceMetricsDir, c.space.Snapshot()); err != nil {
		log.G(ctx).WithError(err).Warn("VM admission: cannot write the metrics file")
	}
}

// runSpaceMetrics refreshes the metrics file until ctx ends, so growth shows between decisions.
func (c *MacOSClient) runSpaceMetrics(ctx context.Context) {
	t := time.NewTicker(spaceMetricsInterval)
	defer t.Stop()
	for {
		c.writeSpaceMetrics(ctx)
		select {
		case <-t.C:
		case <-ctx.Done():
			// A stopped provider must not leave old values that look live.
			vmspace.RemoveMetrics(c.spaceMetricsDir)
			return
		}
	}
}
