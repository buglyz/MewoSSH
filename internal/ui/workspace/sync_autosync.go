package workspace

import (
	"context"
	"errors"
	"time"

	mewosync "mewossh/internal/sync"
)

const syncEventWindow = 350 * time.Millisecond

func (c *Controller) stopSyncSSEWatcher() <-chan struct{} {
	if c.syncSSECancel != nil {
		c.syncSSECancel()
		c.syncSSECancel = nil
	}
	c.syncAutoQueued = false
	c.syncInventoryQueued = false
	return c.syncSSEDone
}

func (c *Controller) canAutoSync() bool {
	return c.syncRemote != nil && c.syncCfg.AutoSync && c.SyncSettings.SyncUnlocked &&
		c.SyncSettings.GeneratedRecoveryKey == "" && !c.Vault.IsLocked()
}

func (c *Controller) canWatchSync() bool {
	_, cloud := c.syncRemote.(*mewosync.MewoCloudProvider)
	return cloud && c.SyncSettings.SignedIn && !c.Vault.IsLocked() || c.canAutoSync()
}

func (c *Controller) startSyncSSEWatcher() {
	if c.syncSSECancel != nil || !c.canWatchSync() || !c.syncCanStart() {
		return
	}
	ctx, cancel := context.WithCancel(c.syncContext)
	done, previous := make(chan struct{}), c.syncSSEDone
	c.syncSSECancel, c.syncSSEDone = cancel, done
	cloud, isCloud := c.syncRemote.(*mewosync.MewoCloudProvider)
	interval := c.syncCfg.SyncIntervalSec
	if interval <= 0 {
		interval = syncDefaultIntervalSec
	}
	queue := func(rev int64, periodic bool) {
		if ctx.Err() == nil {
			c.PostUI(func() {
				if ctx.Err() != nil {
					return
				}
				if !periodic && isCloud {
					c.syncInventoryQueued = true
				}
				if c.canAutoSync() && (periodic || rev > c.SyncSettings.ServerRev) {
					c.syncAutoQueued = true
				}
				c.runQueuedAutoSync()
			})
		}
	}
	c.syncWorkers.Add(1)
	go func() {
		defer c.syncWorkers.Done()
		defer close(done)
		if previous != nil {
			select {
			case <-previous:
			case <-ctx.Done():
				return
			}
		}
		tick := time.NewTicker(time.Duration(interval) * time.Second)
		defer tick.Stop()
		var stream <-chan error
		if isCloud {
			result := make(chan error, 1)
			go func() { result <- watchMewoCloudEvents(ctx, cloud, func(rev int64) { queue(rev, false) }) }()
			stream = result
		}
		for {
			select {
			case <-ctx.Done():
				if stream != nil {
					<-stream
				}
				return
			case <-tick.C:
				// Local edits can still be pushed when a proxy delays the
				// SSE response headers or a subscription is reconnecting.
				queue(0, true)
			case err := <-stream:
				if errors.Is(err, mewosync.ErrUnauthorized) && ctx.Err() == nil {
					c.PostUI(func() {
						if ctx.Err() == nil {
							c.stopSyncSSEWatcher()
							c.installSyncRemote(c.syncEngine, nil)
							c.SyncSettings.SyncUnlocked = false
							c.syncFailure("", mewosync.ErrUnauthorized)
						}
					})
				}
				return
			}
		}
	}()
}

func (c *Controller) runQueuedAutoSync() {
	// Defer delta sync during review. Remote inventory can still refresh
	// without touching the compared records.
	if !c.syncCanStart() {
		return
	}
	if c.syncAutoQueued && !c.SyncConflict.Open && c.PendingCloseGuard == nil && c.canAutoSync() {
		c.syncAutoQueued = false
		c.syncInventoryQueued = false
		c.syncNow(true)
		return
	}
	if c.syncInventoryQueued && c.canWatchSync() {
		c.syncInventoryQueued = false
		c.refreshSyncInventoryAsync()
	}
}

// Read the existing session's inventory without replacing the SSE subscription
// or changing the versions currently shown in an open conflict review.
func (c *Controller) refreshSyncInventoryAsync() {
	e, remote := c.syncEngine, c.syncRemote
	rev, unlocked := c.SyncSettings.ServerRev, c.SyncSettings.SyncUnlocked
	c.runSyncJob(syncJobInventory, "", "", false, func(ctx context.Context) (func(), error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		inventory, err := c.readSyncInventory(ctx, e, remote, rev, unlocked, false)
		return func() {
			c.applySyncInventory(inventory)
			if c.canAutoSync() && inventory.statusKnown && inventory.status.HasNewerVersion {
				c.syncAutoQueued = true
			}
		}, err
	})
}

func watchMewoCloudEvents(ctx context.Context, cloud *mewosync.MewoCloudProvider, queue func(int64)) error {
	delay := time.Second
	for ctx.Err() == nil {
		events, err := cloud.SubscribeEvents(ctx)
		if errors.Is(err, mewosync.ErrUnauthorized) {
			return err
		}
		if err == nil {
			delay = time.Second
			// Check the head after subscribing to cover the interval before
			// startup or reconnect.
			queue(0)
			if err := debounceSyncEvents(ctx, events, cloud, queue); err != nil {
				return err
			}
		}
		retry := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			retry.Stop()
			return ctx.Err()
		case <-retry.C:
		}
		delay = min(2*delay, 15*time.Second)
	}
	return ctx.Err()
}

func debounceSyncEvents(ctx context.Context, events <-chan mewosync.SyncEvent, cloud *mewosync.MewoCloudProvider, queue func(int64)) error {
	timer := time.NewTimer(syncEventWindow)
	timer.Stop()
	defer timer.Stop()
	var ready <-chan time.Time
	var rev int64
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-events:
			if !ok {
				if ready != nil && ctx.Err() == nil {
					queue(rev)
				}
				return nil
			}
			if event.OriginDeviceID == cloud.Session().DeviceID {
				continue
			}
			rev = max(rev, event.ServerRev)
			if ready == nil {
				timer.Reset(syncEventWindow)
				ready = timer.C
			}
		case <-ready:
			queue(rev)
			ready, rev = nil, 0
		}
	}
}
