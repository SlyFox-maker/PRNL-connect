//go:build !windows

package dataplane

import (
	"os"
	"os/exec"
)

func configureProcess(*exec.Cmd) {}

func gracefulStopProcess(process *os.Process) error {
	return process.Signal(os.Interrupt)
}

func forceStopProcess(process *os.Process) error {
	return process.Kill()
}
