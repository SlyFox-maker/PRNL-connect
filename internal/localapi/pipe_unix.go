//go:build !windows

package localapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func listenProfileEndpoint(profileDir string) (net.Listener, string, error) {
	if strings.TrimSpace(profileDir) == "" {
		return nil, "", errors.New("profile directory is required for the local API")
	}
	dir, err := filepath.Abs(profileDir)
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, "", fmt.Errorf("create private local API profile directory: %w", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, "", fmt.Errorf("secure local API profile directory: %w", err)
	}
	path := filepath.Join(dir, "control.sock")
	if len(path) >= 104 {
		return nil, "", fmt.Errorf("local API socket path is too long (%d bytes); move the profile to a shorter path", len(path))
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, "", errors.New("refusing to replace a non-socket file at the local API path")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		conn, dialErr := (&net.Dialer{}).DialContext(ctx, "unix", path)
		cancel()
		if dialErr == nil {
			_ = conn.Close()
			return nil, "", errors.New("another local API listener is already active for this profile")
		}
		if err := os.Remove(path); err != nil {
			return nil, "", fmt.Errorf("remove stale local API socket: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, "", fmt.Errorf("inspect local API path: %w", err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, "", fmt.Errorf("listen on local API socket: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		_ = os.Remove(path)
		return nil, "", fmt.Errorf("secure local API socket: %w", err)
	}
	return listener, path, nil
}

func dialProfileEndpoint(ctx context.Context, profileDir string) (net.Conn, error) {
	if strings.TrimSpace(profileDir) == "" {
		return nil, errors.New("profile directory is required for the local API")
	}
	dir, err := filepath.Abs(profileDir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "control.sock")
	conn, err := (&net.Dialer{Timeout: RequestTimeout}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("connect to Pornaul local API at %s: %w", path, err)
	}
	return conn, nil
}
