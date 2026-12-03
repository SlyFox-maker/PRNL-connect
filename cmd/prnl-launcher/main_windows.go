//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin, stdout, stderr *os.File) int {
	corePath, err := resolveCorePath()
	if err != nil {
		fmt.Fprintln(stderr, "PRNL launcher:", err)
		return 1
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "PRNL launcher: cannot determine the working directory:", err)
		return 1
	}
	if !shouldLaunchTerminal(args, interactiveFiles(stdin, stdout)) {
		return runCore(corePath, cwd, args, stdin, stdout, stderr)
	}

	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, "PRNL launcher: cannot locate its application directory:", err)
		return runCore(corePath, cwd, args, stdin, stdout, stderr)
	}
	candidates := terminalCandidates(filepath.Dir(executable), exec.LookPath, isRegularFile)
	var launchErr error
	for _, candidate := range candidates {
		command := exec.Command(candidate, windowsTerminalArgs(cwd, corePath)...)
		command.Dir = cwd
		command.Stdout = stdout
		command.Stderr = stderr
		if err := command.Start(); err != nil {
			launchErr = err
			continue
		}
		_ = command.Process.Release()
		return 0
	}
	if launchErr == nil {
		launchErr = errors.New("no Windows Terminal executable was found")
	}
	fmt.Fprintf(stderr, "PRNL launcher: Windows Terminal could not be started (%v); using the current console.\n", launchErr)
	return runCore(corePath, cwd, nil, stdin, stdout, stderr)
}

func resolveCorePath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot locate the launcher: %w", err)
	}
	path := filepath.Join(filepath.Dir(executable), "pornaul.exe")
	if !isRegularFile(path) {
		return "", fmt.Errorf("Pornaul Core executable is missing beside PRNL.exe: %s", path)
	}
	return path, nil
}

func interactiveFiles(stdin, stdout *os.File) bool {
	if stdin == nil || stdout == nil {
		return false
	}
	inInfo, inErr := stdin.Stat()
	outInfo, outErr := stdout.Stat()
	return inErr == nil && outErr == nil && inInfo.Mode()&os.ModeCharDevice != 0 && outInfo.Mode()&os.ModeCharDevice != 0
}

func shouldLaunchTerminal(args []string, interactive bool) bool {
	return len(args) == 0 && interactive
}

func terminalCandidates(applicationDir string, lookPath func(string) (string, error), isFile func(string) bool) []string {
	var candidates []string
	if installed, err := lookPath("wt.exe"); err == nil && isFile(installed) {
		candidates = append(candidates, installed)
	}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		alias := filepath.Join(localAppData, "Microsoft", "WindowsApps", "wt.exe")
		if isFile(alias) && !containsPath(candidates, alias) {
			candidates = append(candidates, alias)
		}
	}
	bundled := filepath.Join(applicationDir, "terminal", "wt.exe")
	if isFile(bundled) && !containsPath(candidates, bundled) {
		candidates = append(candidates, bundled)
	}
	return candidates
}

func containsPath(paths []string, candidate string) bool {
	for _, path := range paths {
		if samePath(path, candidate) {
			return true
		}
	}
	return false
}

func windowsTerminalArgs(cwd, corePath string) []string {
	return []string{"-w", "new", "nt", "-d", cwd, corePath}
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func samePath(left, right string) bool {
	leftAbs, leftErr := filepath.Abs(left)
	rightAbs, rightErr := filepath.Abs(right)
	return leftErr == nil && rightErr == nil && strings.EqualFold(filepath.Clean(leftAbs), filepath.Clean(rightAbs))
}

func runCore(corePath, cwd string, args []string, stdin, stdout, stderr *os.File) int {
	command := exec.Command(corePath, args...)
	command.Dir = cwd
	command.Stdin = stdin
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			return exitError.ExitCode()
		}
		fmt.Fprintln(stderr, "PRNL launcher: could not start Pornaul Core:", err)
		return 1
	}
	return 0
}
