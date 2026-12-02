//go:build windows

package localapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
)

func namedPipeEndpoint(profileDir string) (string, error) {
	if strings.TrimSpace(profileDir) == "" {
		return "", errors.New("profile directory is required for the local API")
	}
	dir, err := filepath.Abs(profileDir)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dir))))
	return `\\.\pipe\pornaul-` + hex.EncodeToString(sum[:16]), nil
}

func listenProfileEndpoint(profileDir string) (net.Listener, string, error) {
	endpoint, err := namedPipeEndpoint(profileDir)
	if err != nil {
		return nil, "", err
	}
	listener, err := winio.ListenPipe(endpoint, &winio.PipeConfig{
		// OWNER RIGHTS is the creating user's token owner; no other interactive
		// user receives access to this process control channel.
		SecurityDescriptor: "D:P(A;;GA;;;OW)",
		MessageMode:        false,
	})
	if err != nil {
		return nil, "", fmt.Errorf("listen on local Windows named pipe: %w", err)
	}
	return listener, endpoint, nil
}

func dialProfileEndpoint(ctx context.Context, profileDir string) (net.Conn, error) {
	endpoint, err := namedPipeEndpoint(profileDir)
	if err != nil {
		return nil, err
	}
	conn, err := winio.DialPipeContext(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("connect to Pornaul local API named pipe: %w", err)
	}
	return conn, nil
}
