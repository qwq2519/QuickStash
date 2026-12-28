package attachment

import (
	"context"
	"sync"
)

// maintenanceGate coordinates concurrent imports (shared) with exclusive orphan
// scans/cleanups while honoring ctx cancellation and never holding a mutex across I/O.
type maintenanceGate struct {
	mu            sync.Mutex
	activeImports int
	maintWaiting  int
	maintRunning  bool
	changed       chan struct{}
}

func (g *maintenanceGate) acquireImport(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.mu.Lock()
		if !g.maintRunning && g.maintWaiting == 0 {
			g.activeImports++
			g.mu.Unlock()
			return nil
		}
		ch := g.waitChanLocked()
		g.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (g *maintenanceGate) releaseImport() {
	g.mu.Lock()
	g.activeImports--
	if g.activeImports == 0 {
		g.broadcastLocked()
	}
	g.mu.Unlock()
}

func (g *maintenanceGate) acquireMaintenance(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	g.maintWaiting++
	for {
		if err := ctx.Err(); err != nil {
			g.maintWaiting--
			if g.maintWaiting == 0 && !g.maintRunning {
				g.broadcastLocked()
			}
			g.mu.Unlock()
			return err
		}
		if !g.maintRunning && g.activeImports == 0 {
			g.maintWaiting--
			g.maintRunning = true
			g.mu.Unlock()
			return nil
		}
		ch := g.waitChanLocked()
		g.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
		}
		g.mu.Lock()
	}
}

func (g *maintenanceGate) releaseMaintenance() {
	g.mu.Lock()
	g.maintRunning = false
	g.broadcastLocked()
	g.mu.Unlock()
}

func (g *maintenanceGate) waitChanLocked() <-chan struct{} {
	if g.changed == nil {
		g.changed = make(chan struct{})
	}
	return g.changed
}

func (g *maintenanceGate) broadcastLocked() {
	if g.changed != nil {
		close(g.changed)
		g.changed = nil
	}
}
