//go:build windows

package dataplane

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func configureProcess(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func gracefulStopProcess(process *os.Process) error {
	kernel32, err := syscall.LoadDLL("kernel32.dll")
	if err != nil {
		return err
	}
	defer kernel32.Release()
	generateConsoleCtrlEvent, err := kernel32.FindProc("GenerateConsoleCtrlEvent")
	if err != nil {
		return err
	}
	result, _, callErr := generateConsoleCtrlEvent.Call(syscall.CTRL_BREAK_EVENT, uintptr(process.Pid))
	if result == 0 {
		if callErr != syscall.Errno(0) {
			return callErr
		}
		return errors.New("send console break event")
	}
	return nil
}

func forceStopProcess(process *os.Process) error {
	return process.Kill()
}
