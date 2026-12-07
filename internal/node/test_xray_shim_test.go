package node

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"testing"
	"time"
)

const (
	testXrayShimEnabled = "PORNAUL_TEST_XRAY_SHIM"
	testXrayRealPath    = "PORNAUL_TEST_XRAY_REAL"
	testXrayExitAfter   = "PORNAUL_TEST_XRAY_EXIT_AFTER"
)

// TestMain doubles as a test-only launcher so an integration test can let the
// actual Xray process exit unexpectedly without exposing a production PID API.
func TestMain(m *testing.M) {
	if os.Getenv(testXrayShimEnabled) == "1" {
		os.Exit(runTestXrayShim(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func runTestXrayShim(args []string) int {
	realExecutable := os.Getenv(testXrayRealPath)
	if realExecutable == "" {
		return 2
	}
	if len(args) == 1 && args[0] == "version" {
		_, _ = fmt.Fprintln(os.Stdout, "Xray 26.11.9 (test shim)")
		return 0
	}
	if len(args) == 4 && args[0] == "run" && args[1] == "-test" && args[2] == "-c" {
		return runXraySubcommand(realExecutable, args)
	}
	if len(args) != 3 || args[0] != "run" || args[1] != "-c" {
		return 2
	}
	command := exec.Command(realExecutable, args...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Start(); err != nil {
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	stopSignals := make(chan os.Signal, 1)
	signal.Notify(stopSignals, os.Interrupt)
	defer signal.Stop(stopSignals)
	delay, err := time.ParseDuration(os.Getenv(testXrayExitAfter))
	if err != nil || delay <= 0 {
		delay = 750 * time.Millisecond
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-done:
		return 1
	case <-stopSignals:
	case <-timer.C:
	}
	if command.Process != nil {
		_ = command.Process.Kill()
	}
	<-done
	return 0
}

func runXraySubcommand(executable string, args []string) int {
	command := exec.Command(executable, args...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		if exitError, ok := err.(*exec.ExitError); ok {
			return exitError.ExitCode()
		}
		return 1
	}
	return 0
}
