// Package dataplane contains transport-neutral Data Plane lifecycle contracts
// and the first managed Xray runtime adapter.
package dataplane

import (
	"context"
	"fmt"
	"time"
)

type RuntimeState string

const (
	StateStopped  RuntimeState = "stopped"
	StateStarting RuntimeState = "starting"
	StateReady    RuntimeState = "ready"
	StateStopping RuntimeState = "stopping"
	StateFailed   RuntimeState = "failed"
)

type HealthStatus string

const (
	HealthUnknown   HealthStatus = "unknown"
	HealthHealthy   HealthStatus = "healthy"
	HealthUnhealthy HealthStatus = "unhealthy"
)

type ErrorKind string

const (
	ErrorCanceled          ErrorKind = "canceled"
	ErrorExecutable        ErrorKind = "executable_unavailable"
	ErrorVersion           ErrorKind = "version_mismatch"
	ErrorConfiguration     ErrorKind = "configuration_invalid"
	ErrorValidationTimeout ErrorKind = "validation_timeout"
	ErrorStartup           ErrorKind = "startup_failed"
	ErrorStartupTimeout    ErrorKind = "startup_timeout"
	ErrorProcessExited     ErrorKind = "process_exited"
	ErrorStop              ErrorKind = "stop_failed"
	ErrorUnknown           ErrorKind = "unknown"
)

// RuntimeError carries only a stable category and operation. It deliberately
// omits subprocess output, configuration text, credentials, and file paths.
type RuntimeError struct {
	Kind      ErrorKind
	Operation string
}

func (e *RuntimeError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("data plane %s failed (%s)", e.Operation, e.Kind)
}

func runtimeError(kind ErrorKind, operation string) *RuntimeError {
	return &RuntimeError{Kind: kind, Operation: operation}
}

type Capabilities struct {
	InboundProtocols  []string `json:"inbound_protocols,omitempty"`
	OutboundProtocols []string `json:"outbound_protocols,omitempty"`
}

// Snapshot is a credential-free view of one adapter runtime.
type Snapshot struct {
	Adapter     string       `json:"adapter"`
	State       RuntimeState `json:"state"`
	Health      HealthStatus `json:"health"`
	Version     string       `json:"version,omitempty"`
	Error       ErrorKind    `json:"error,omitempty"`
	ExitCode    int          `json:"exit_code,omitempty"`
	HasExitCode bool         `json:"has_exit_code,omitempty"`
	StdoutBytes uint64       `json:"stdout_bytes,omitempty"`
	StderrBytes uint64       `json:"stderr_bytes,omitempty"`
	ForcedStop  bool         `json:"forced_stop,omitempty"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

// Adapter owns its transport runtime and all resources it creates. Start uses
// ctx to bound startup. Implementations either use ctx as the runtime lifetime
// or bind the process to a longer-lived owner context; Stop must finish within
// ctx or its own bound.
type Adapter interface {
	Name() string
	Capabilities() Capabilities
	Validate(context.Context) error
	Start(context.Context) error
	Stop(context.Context) error
	Snapshot() Snapshot
}
