// Package identity loads or creates a persistent libp2p node identity.
package identity

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/libp2p/go-libp2p/core/crypto"
)

// ErrProfileInUse indicates that another process holds the identity lock.
var ErrProfileInUse = errors.New("identity profile is already in use")

// LoadOrCreate reads a private key from path or creates and stores a new Ed25519 key.
func LoadOrCreate(path string) (crypto.PrivKey, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		key, decodeErr := crypto.UnmarshalPrivateKey(data)
		if decodeErr != nil {
			return nil, fmt.Errorf("decode identity key %q: %w", path, decodeErr)
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read identity key %q: %w", path, err)
	}

	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		return nil, fmt.Errorf("generate identity key: %w", err)
	}
	encoded, err := crypto.MarshalPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("encode identity key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create identity directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		// Another process may have created the identity concurrently. Load that key.
		if errors.Is(err, os.ErrExist) {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil, fmt.Errorf("read concurrently created identity key %q: %w", path, readErr)
			}
			key, decodeErr := crypto.UnmarshalPrivateKey(data)
			if decodeErr != nil {
				return nil, fmt.Errorf("decode identity key %q: %w", path, decodeErr)
			}
			return key, nil
		}
		return nil, fmt.Errorf("create identity key %q: %w", path, err)
	}
	if _, err := file.Write(encoded); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("write identity key %q: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("sync identity key %q: %w", path, err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("close identity key %q: %w", path, err)
	}
	return key, nil
}

// AcquireProfileLock prevents two processes from using the same identity at once.
func AcquireProfileLock(identityPath string) (func(), error) {
	lockPath := identityPath + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return nil, fmt.Errorf("create identity directory: %w", err)
	}
	file, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, fmt.Errorf("lock identity profile: %w", err)
	}
	if err := lockFile(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%w (%s): %v", ErrProfileInUse, identityPath, err)
	}
	var once sync.Once
	return func() { once.Do(func() { _ = file.Close() }) }, nil
}
