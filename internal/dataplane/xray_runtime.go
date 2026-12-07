package dataplane

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"time"
)

const (
	configDirectoryPrefix = "pornaul-dataplane-xray-"
	forceWaitTimeout      = 2 * time.Second
)

var versionPattern = regexp.MustCompile(`(?m)^Xray\s+([0-9]+\.[0-9]+\.[0-9]+)(?:\s|$)`)

// XrayAdapter owns exactly one Xray child process and its private generated
// configuration directory. It never searches for or terminates unrelated
// Xray processes.
type XrayAdapter struct {
	opMu sync.Mutex
	mu   sync.RWMutex

	options                  LocalPairOptions
	config                   xrayConfig
	readyAddress             string
	additionalReadyAddresses []string

	executable string
	tempDir    string
	configPath string
	prepared   bool

	cmd       *exec.Cmd
	waitDone  chan struct{}
	watchDone chan struct{}
	cancel    context.CancelFunc

	stdoutBytes byteCounter
	stderrBytes byteCounter
	snapshot    Snapshot
}

func newXrayAdapter(options LocalPairOptions, config xrayConfig, readyAddress string) *XrayAdapter {
	return &XrayAdapter{
		options:      options,
		config:       config,
		readyAddress: readyAddress,
		snapshot: Snapshot{
			Adapter:   "xray",
			State:     StateStopped,
			Health:    HealthUnknown,
			UpdatedAt: time.Now(),
		},
	}
}

func (a *XrayAdapter) String() string { return "XrayAdapter{credentials:redacted}" }

func (a *XrayAdapter) Name() string { return "xray" }

func (a *XrayAdapter) Capabilities() Capabilities {
	if a == nil {
		return Capabilities{}
	}
	capabilities := Capabilities{}
	for _, inbound := range a.config.Inbounds {
		capabilities.InboundProtocols = appendUnique(capabilities.InboundProtocols, inbound.Protocol)
	}
	for _, outbound := range a.config.Outbounds {
		capabilities.OutboundProtocols = appendUnique(capabilities.OutboundProtocols, outbound.Protocol)
	}
	return capabilities
}

func (a *XrayAdapter) Snapshot() Snapshot {
	if a == nil {
		return Snapshot{State: StateStopped, Health: HealthUnknown}
	}
	a.mu.RLock()
	snapshot := a.snapshot
	a.mu.RUnlock()
	snapshot.StdoutBytes = a.stdoutBytes.Load()
	snapshot.StderrBytes = a.stderrBytes.Load()
	return snapshot
}

func (a *XrayAdapter) Validate(ctx context.Context) error {
	if a == nil || ctx == nil {
		return runtimeError(ErrorCanceled, "validate")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if err := ctx.Err(); err != nil {
		return runtimeError(ErrorCanceled, "validate")
	}
	return a.prepareLocked(ctx)
}

func (a *XrayAdapter) prepareLocked(ctx context.Context) error {
	a.mu.RLock()
	prepared := a.prepared && a.configPath != ""
	a.mu.RUnlock()
	if prepared {
		return nil
	}

	executable, err := discoverExecutable(a.options.ExecutablePath)
	if err != nil {
		a.setFailure(ErrorExecutable, false, 0)
		return runtimeError(ErrorExecutable, "discover executable")
	}
	version, err := a.checkVersion(ctx, executable)
	if err != nil {
		var typed *RuntimeError
		if errors.As(err, &typed) {
			a.setFailure(typed.Kind, false, 0)
			return typed
		}
		a.setFailure(ErrorUnknown, false, 0)
		return runtimeError(ErrorUnknown, "check version")
	}
	a.mu.Lock()
	a.snapshot.Version = version
	a.mu.Unlock()
	if version != RequiredXrayVersion {
		a.setFailure(ErrorVersion, false, 0)
		return runtimeError(ErrorVersion, "check version")
	}

	configBytes, err := marshalConfig(a.config)
	if err != nil {
		a.setFailure(ErrorConfiguration, false, 0)
		return runtimeError(ErrorConfiguration, "encode configuration")
	}
	tempDir, err := os.MkdirTemp("", configDirectoryPrefix)
	if err != nil {
		a.setFailure(ErrorConfiguration, false, 0)
		return runtimeError(ErrorConfiguration, "create private runtime directory")
	}
	a.mu.Lock()
	a.tempDir = tempDir
	a.mu.Unlock()
	configPath := filepath.Join(tempDir, "config.json")
	file, err := os.OpenFile(configPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return a.failPreparationWithCleanup(ErrorConfiguration, "write private runtime configuration")
	}
	a.mu.Lock()
	a.configPath = configPath
	a.mu.Unlock()
	_, writeErr := file.Write(configBytes)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return a.failPreparationWithCleanup(ErrorConfiguration, "write private runtime configuration")
	}
	a.mu.Lock()
	a.executable = executable
	a.mu.Unlock()

	validationCtx, cancel := context.WithTimeout(ctx, a.options.ValidateTimeout)
	defer cancel()
	command := exec.CommandContext(validationCtx, executable, "run", "-test", "-c", configPath)
	command.Stdout = &a.stdoutBytes
	command.Stderr = &a.stderrBytes
	err = command.Run()
	if validationCtx.Err() != nil {
		if ctx.Err() != nil {
			return a.failPreparationWithCleanup(ErrorCanceled, "validate configuration")
		}
		return a.failPreparationWithCleanup(ErrorValidationTimeout, "validate configuration")
	}
	if err != nil {
		return a.failPreparationWithCleanup(ErrorConfiguration, "validate configuration")
	}
	a.mu.Lock()
	a.prepared = true
	a.snapshot.UpdatedAt = time.Now()
	a.mu.Unlock()
	return nil
}

func (a *XrayAdapter) failPreparationWithCleanup(kind ErrorKind, operation string) error {
	if err := a.clearPreparedLocked(); err != nil {
		a.setFailure(ErrorStop, false, 0)
		return runtimeError(ErrorStop, "clean runtime resources")
	}
	a.setFailure(kind, false, 0)
	return runtimeError(kind, operation)
}

func appendUnique(values []string, value string) []string {
	if value == "" {
		return values
	}
	for _, current := range values {
		if current == value {
			return values
		}
	}
	return append(values, value)
}

func (a *XrayAdapter) checkVersion(parent context.Context, executable string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, a.options.ValidateTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "version")
	output := &cappedBuffer{limit: 4096}
	command.Stdout = output
	command.Stderr = &a.stderrBytes
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			if parent.Err() != nil {
				return "", runtimeError(ErrorCanceled, "check version")
			}
			return "", runtimeError(ErrorValidationTimeout, "check version")
		}
		return "", runtimeError(ErrorExecutable, "check version")
	}
	match := versionPattern.FindSubmatch(output.Bytes())
	if len(match) != 2 {
		return "", runtimeError(ErrorVersion, "parse version")
	}
	return string(match[1]), nil
}

func (a *XrayAdapter) Start(ctx context.Context) error {
	return a.StartWithLifetime(ctx, ctx)
}

// StartWithLifetime separates bounded setup work from the longer process
// lifetime. The process remains owned by lifetime after startup has returned.
func (a *XrayAdapter) StartWithLifetime(ctx, lifetime context.Context) error {
	if a == nil || ctx == nil {
		return runtimeError(ErrorCanceled, "start")
	}
	if lifetime == nil {
		lifetime = ctx
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if a.Snapshot().State == StateReady {
		return nil
	}
	startCtx, cancelStart := context.WithCancel(ctx)
	stopLifetime := context.AfterFunc(lifetime, cancelStart)
	defer func() {
		stopLifetime()
		cancelStart()
	}()
	if lifetime.Err() != nil {
		cancelStart()
	}
	if err := startCtx.Err(); err != nil {
		return a.failPreparationWithCleanup(ErrorCanceled, "start")
	}
	a.setState(StateStarting, HealthUnknown)
	if err := a.prepareLocked(startCtx); err != nil {
		return err
	}
	if err := startCtx.Err(); err != nil {
		return a.failPreparationWithCleanup(ErrorCanceled, "start runtime")
	}
	a.mu.RLock()
	executable, configPath := a.executable, a.configPath
	a.mu.RUnlock()
	command := exec.Command(executable, "run", "-c", configPath)
	command.Stdout = &a.stdoutBytes
	command.Stderr = &a.stderrBytes
	configureProcess(command)
	if err := command.Start(); err != nil {
		return a.failPreparationWithCleanup(ErrorStartup, "start runtime")
	}
	runtimeCtx, cancel := context.WithCancel(lifetime)
	done := make(chan struct{})
	watchDone := make(chan struct{})
	a.mu.Lock()
	a.cmd = command
	a.waitDone = done
	a.watchDone = watchDone
	a.cancel = cancel
	a.snapshot.State = StateStarting
	a.snapshot.Health = HealthUnknown
	a.snapshot.Error = ""
	a.snapshot.HasExitCode = false
	a.snapshot.ForcedStop = false
	a.snapshot.UpdatedAt = time.Now()
	a.mu.Unlock()
	go a.wait(command, done)

	if err := a.waitUntilReady(startCtx, done); err != nil {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), a.options.ShutdownTimeout+forceWaitTimeout+time.Second)
		stopErr := a.stopLocked(stopCtx)
		stopCancel()
		if stopErr != nil {
			var stopRuntimeErr *RuntimeError
			if errors.As(stopErr, &stopRuntimeErr) {
				return stopRuntimeErr
			}
			return runtimeError(ErrorStop, "stop after startup failure")
		}
		var typed *RuntimeError
		if errors.As(err, &typed) {
			a.setFailure(typed.Kind, false, 0)
			return typed
		}
		a.setFailure(ErrorStartup, false, 0)
		return runtimeError(ErrorStartup, "wait for readiness")
	}
	a.mu.Lock()
	if a.snapshot.State != StateStarting {
		a.mu.Unlock()
		return runtimeError(ErrorProcessExited, "start runtime")
	}
	a.snapshot.State = StateReady
	a.snapshot.Health = HealthHealthy
	a.snapshot.Error = ""
	a.snapshot.UpdatedAt = time.Now()
	a.mu.Unlock()
	go func() {
		defer close(watchDone)
		a.stopWhenContextEnds(runtimeCtx, done, command)
	}()
	return nil
}

func (a *XrayAdapter) waitUntilReady(ctx context.Context, done <-chan struct{}) error {
	timer := time.NewTimer(a.options.StartupTimeout)
	defer timer.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	dialer := net.Dialer{Timeout: 150 * time.Millisecond}
	for {
		ready := true
		addresses := append([]string{a.readyAddress}, a.additionalReadyAddresses...)
		for _, address := range addresses {
			connection, err := dialer.DialContext(ctx, "tcp", address)
			if err != nil {
				ready = false
				break
			}
			_ = connection.Close()
		}
		if ready {
			return nil
		}
		select {
		case <-done:
			a.mu.RLock()
			kind := a.snapshot.Error
			a.mu.RUnlock()
			if kind == "" {
				kind = ErrorProcessExited
			}
			return runtimeError(kind, "wait for readiness")
		case <-ctx.Done():
			return runtimeError(ErrorCanceled, "wait for readiness")
		case <-timer.C:
			return runtimeError(ErrorStartupTimeout, "wait for readiness")
		case <-ticker.C:
		}
	}
}

func (a *XrayAdapter) active() bool {
	if a == nil {
		return false
	}
	a.mu.RLock()
	active := a.cmd != nil
	a.mu.RUnlock()
	return active
}

func (a *XrayAdapter) wait(command *exec.Cmd, done chan struct{}) {
	err := command.Wait()
	var code int
	hasCode := false
	if state := command.ProcessState; state != nil && state.ExitCode() >= 0 {
		code = state.ExitCode()
		hasCode = true
	}
	a.mu.Lock()
	unexpected := a.cmd == command && a.snapshot.State != StateStopping
	var cleanupDir string
	var cleanupCancel context.CancelFunc
	if a.cmd == command {
		if unexpected {
			a.snapshot.State = StateFailed
			a.snapshot.Health = HealthUnhealthy
			if err != nil || command.ProcessState != nil {
				a.snapshot.Error = ErrorProcessExited
			}
			a.snapshot.ExitCode = code
			a.snapshot.HasExitCode = hasCode
			a.snapshot.UpdatedAt = time.Now()
			cleanupDir = a.tempDir
			cleanupCancel = a.cancel
			a.cmd = nil
			a.cancel = nil
			a.waitDone = nil
		} else {
			a.snapshot.ExitCode = code
			a.snapshot.HasExitCode = hasCode
			a.snapshot.UpdatedAt = time.Now()
		}
	}
	a.mu.Unlock()
	if cleanupCancel != nil {
		cleanupCancel()
	}
	if cleanupDir != "" {
		if err := os.RemoveAll(cleanupDir); err != nil {
			a.setFailure(ErrorStop, false, 0)
		} else {
			a.mu.Lock()
			if a.tempDir == cleanupDir {
				a.tempDir = ""
				a.configPath = ""
				a.prepared = false
			}
			a.mu.Unlock()
		}
	}
	close(done)
}

func (a *XrayAdapter) stopWhenContextEnds(ctx context.Context, done <-chan struct{}, command *exec.Cmd) {
	select {
	case <-done:
		return
	default:
	}
	select {
	case <-done:
		return
	case <-ctx.Done():
		select {
		case <-done:
			return
		default:
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), a.options.ShutdownTimeout+forceWaitTimeout+time.Second)
		defer cancel()
		a.opMu.Lock()
		defer a.opMu.Unlock()
		a.mu.RLock()
		stillOwnsRuntime := a.cmd == command
		a.mu.RUnlock()
		if stillOwnsRuntime {
			_ = a.stopLocked(stopCtx)
		}
	}
}

func (a *XrayAdapter) Stop(ctx context.Context) error {
	if a == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	return a.stopLocked(ctx)
}

func (a *XrayAdapter) stopLocked(ctx context.Context) error {
	a.mu.Lock()
	command, done, cancel := a.cmd, a.waitDone, a.cancel
	if command == nil {
		dir := a.tempDir
		a.mu.Unlock()
		if dir != "" {
			if err := os.RemoveAll(dir); err != nil {
				a.setFailure(ErrorStop, false, 0)
				return runtimeError(ErrorStop, "remove runtime resources")
			}
		}
		a.mu.Lock()
		a.tempDir = ""
		a.configPath = ""
		a.prepared = false
		a.snapshot.State = StateStopped
		a.snapshot.Health = HealthUnknown
		a.snapshot.Error = ""
		a.snapshot.UpdatedAt = time.Now()
		a.mu.Unlock()
		return nil
	}
	a.snapshot.State = StateStopping
	a.snapshot.Health = HealthUnknown
	a.snapshot.UpdatedAt = time.Now()
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	forced := false
	if command.Process != nil {
		if err := gracefulStopProcess(command.Process); err != nil && !errors.Is(err, os.ErrProcessDone) {
			forced = true
			_ = forceStopProcess(command.Process)
		}
	}
	grace := time.NewTimer(a.options.ShutdownTimeout)
	select {
	case <-done:
		grace.Stop()
	case <-ctx.Done():
		grace.Stop()
		forced = true
		_ = forceStopProcess(command.Process)
	case <-grace.C:
		forced = true
		_ = forceStopProcess(command.Process)
	}
	if !channelClosed(done) {
		wait := time.NewTimer(forceWaitTimeout)
		select {
		case <-done:
			wait.Stop()
		case <-wait.C:
			a.setFailure(ErrorStop, false, 0)
			return runtimeError(ErrorStop, "reap runtime process")
		}
	}
	a.mu.Lock()
	if a.cmd == command {
		a.cmd = nil
		a.waitDone = nil
		a.cancel = nil
	}
	dir := a.tempDir
	a.mu.Unlock()
	if dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			a.setFailure(ErrorStop, false, 0)
			return runtimeError(ErrorStop, "remove runtime resources")
		}
	}
	a.mu.Lock()
	a.tempDir = ""
	a.configPath = ""
	a.prepared = false
	a.snapshot.State = StateStopped
	a.snapshot.Health = HealthUnknown
	a.snapshot.Error = ""
	a.snapshot.ForcedStop = forced
	a.snapshot.UpdatedAt = time.Now()
	a.mu.Unlock()
	return nil
}

func channelClosed(channel <-chan struct{}) bool {
	select {
	case <-channel:
		return true
	default:
		return false
	}
}

func (a *XrayAdapter) setState(state RuntimeState, health HealthStatus) {
	a.mu.Lock()
	a.snapshot.State = state
	a.snapshot.Health = health
	a.snapshot.UpdatedAt = time.Now()
	a.mu.Unlock()
}

func (a *XrayAdapter) setFailure(kind ErrorKind, hasCode bool, code int) {
	a.mu.Lock()
	a.snapshot.State = StateFailed
	a.snapshot.Health = HealthUnhealthy
	a.snapshot.Error = kind
	a.snapshot.ExitCode = code
	a.snapshot.HasExitCode = hasCode
	a.snapshot.UpdatedAt = time.Now()
	a.mu.Unlock()
}

func (a *XrayAdapter) clearPreparedLocked() error {
	a.mu.RLock()
	dir := a.tempDir
	a.mu.RUnlock()
	if dir == "" {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	a.mu.Lock()
	if a.tempDir == dir {
		a.tempDir = ""
		a.configPath = ""
		a.prepared = false
	}
	a.mu.Unlock()
	return nil
}

func discoverExecutable(explicitPath string) (string, error) {
	name := explicitPath
	if name == "" {
		name = "xray"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular executable")
	}
	return path, nil
}

type byteCounter struct{ value atomic.Uint64 }

func (c *byteCounter) Write(data []byte) (int, error) {
	c.value.Add(uint64(len(data)))
	return len(data), nil
}

func (c *byteCounter) Load() uint64 { return c.value.Load() }

type cappedBuffer struct {
	mu    sync.Mutex
	limit int
	data  bytes.Buffer
}

func (b *cappedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.data.Len()
	if remaining > 0 {
		if len(data) > remaining {
			_, _ = b.data.Write(data[:remaining])
		} else {
			_, _ = b.data.Write(data)
		}
	}
	return len(data), nil
}

func (b *cappedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.data.Bytes()...)
}

var _ io.Writer = (*byteCounter)(nil)
var _ io.Writer = (*cappedBuffer)(nil)
