package dataplane

import (
	"context"
	"errors"
	"sync"
)

// Core serializes lifecycle operations for one selected transport adapter.
// It has no dependency on the Connectivity Core and cannot close its Host.
type Core struct {
	adapter Adapter
	opMu    sync.Mutex
}

func NewCore(adapter Adapter) (*Core, error) {
	if adapter == nil {
		return nil, errors.New("data plane adapter is required")
	}
	return &Core{adapter: adapter}, nil
}

// Start validates the adapter and starts it with ctx as its runtime lifetime.
// A caller should pass a cancellable profile/Node context, not a short request
// deadline. Adapter startup itself has a separate bounded timeout.
func (c *Core) Start(ctx context.Context) error {
	if c == nil || c.adapter == nil {
		return errors.New("data plane core is unavailable")
	}
	if ctx == nil {
		return runtimeError(ErrorCanceled, "start")
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.adapter.Snapshot().State == StateReady {
		return nil
	}
	if err := c.adapter.Validate(ctx); err != nil {
		return err
	}
	return c.adapter.Start(ctx)
}

func (c *Core) Stop(ctx context.Context) error {
	if c == nil || c.adapter == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	return c.adapter.Stop(ctx)
}

func (c *Core) Close(ctx context.Context) error { return c.Stop(ctx) }

func (c *Core) Snapshot() Snapshot {
	if c == nil || c.adapter == nil {
		return Snapshot{State: StateStopped, Health: HealthUnknown}
	}
	return c.adapter.Snapshot()
}

func (c *Core) Capabilities() Capabilities {
	if c == nil || c.adapter == nil {
		return Capabilities{}
	}
	capabilities := c.adapter.Capabilities()
	capabilities.InboundProtocols = append([]string(nil), capabilities.InboundProtocols...)
	capabilities.OutboundProtocols = append([]string(nil), capabilities.OutboundProtocols...)
	return capabilities
}
