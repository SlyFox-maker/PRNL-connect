package dataplane

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeAdapter struct {
	mu           sync.Mutex
	validateErr  error
	startErr     error
	stopErr      error
	validateRuns int
	startRuns    int
	stopRuns     int
	snapshot     Snapshot
}

func newFakeAdapter() *fakeAdapter {
	return &fakeAdapter{snapshot: Snapshot{Adapter: "fake", State: StateStopped, Health: HealthUnknown}}
}

func (a *fakeAdapter) Name() string { return "fake" }

func (a *fakeAdapter) Capabilities() Capabilities {
	return Capabilities{InboundProtocols: []string{"test-in"}, OutboundProtocols: []string{"test-out"}}
}

func (a *fakeAdapter) Validate(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.validateRuns++
	return a.validateErr
}

func (a *fakeAdapter) Start(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.startRuns++
	if a.startErr != nil {
		return a.startErr
	}
	a.snapshot.State = StateReady
	a.snapshot.Health = HealthHealthy
	return nil
}

func (a *fakeAdapter) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopRuns++
	if a.stopErr != nil {
		return a.stopErr
	}
	a.snapshot.State = StateStopped
	a.snapshot.Health = HealthUnknown
	return nil
}

func (a *fakeAdapter) Snapshot() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snapshot
}

func TestCoreOwnsAdapterLifecycle(t *testing.T) {
	adapter := newFakeAdapter()
	core, err := NewCore(adapter)
	if err != nil {
		t.Fatal("create data plane core")
	}
	ctx := context.Background()
	if err := core.Start(ctx); err != nil {
		t.Fatalf("start adapter: %v", err)
	}
	if err := core.Start(ctx); err != nil {
		t.Fatalf("idempotent start: %v", err)
	}
	if got := core.Snapshot(); got.State != StateReady || got.Health != HealthHealthy {
		t.Fatalf("ready snapshot = %+v", got)
	}
	if got := core.Capabilities(); len(got.InboundProtocols) != 1 || got.InboundProtocols[0] != "test-in" {
		t.Fatalf("capabilities = %+v", got)
	}
	if err := core.Stop(ctx); err != nil {
		t.Fatalf("stop adapter: %v", err)
	}
	if got := core.Snapshot(); got.State != StateStopped {
		t.Fatalf("stopped snapshot = %+v", got)
	}
	adapter.mu.Lock()
	validateRuns, startRuns, stopRuns := adapter.validateRuns, adapter.startRuns, adapter.stopRuns
	adapter.mu.Unlock()
	if validateRuns != 1 || startRuns != 1 || stopRuns != 1 {
		t.Fatalf("adapter calls: validate=%d start=%d stop=%d", validateRuns, startRuns, stopRuns)
	}
}

func TestCoreReportsValidationFailureWithoutStartingAdapter(t *testing.T) {
	adapter := newFakeAdapter()
	adapter.validateErr = runtimeError(ErrorConfiguration, "validate configuration")
	core, err := NewCore(adapter)
	if err != nil {
		t.Fatal("create data plane core")
	}
	if err := core.Start(context.Background()); err == nil {
		t.Fatal("invalid configuration started")
	} else {
		var runtimeErr *RuntimeError
		if !errors.As(err, &runtimeErr) || runtimeErr.Kind != ErrorConfiguration {
			t.Fatalf("validation error = %v", err)
		}
	}
	adapter.mu.Lock()
	startRuns := adapter.startRuns
	adapter.mu.Unlock()
	if startRuns != 0 {
		t.Fatalf("adapter Start called after validation failure %d times", startRuns)
	}
}

func TestCoreSerializesConcurrentStarts(t *testing.T) {
	adapter := newFakeAdapter()
	core, err := NewCore(adapter)
	if err != nil {
		t.Fatal("create data plane core")
	}
	const callers = 12
	start := make(chan struct{})
	var group sync.WaitGroup
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			errs <- core.Start(context.Background())
		}()
	}
	close(start)
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent start: %v", err)
		}
	}
	adapter.mu.Lock()
	validateRuns, startRuns := adapter.validateRuns, adapter.startRuns
	adapter.mu.Unlock()
	if validateRuns != 1 || startRuns != 1 {
		t.Fatalf("concurrent starts ran adapter %d validations and %d starts", validateRuns, startRuns)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := core.Close(ctx); err != nil {
		t.Fatalf("close core: %v", err)
	}
}
