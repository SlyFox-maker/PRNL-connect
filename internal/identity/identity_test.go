package identity

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/libp2p/go-libp2p/core/peer"
)

func TestLoadOrCreatePersistsPeerID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "identity.key")
	first, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	firstID, err := peer.IDFromPrivateKey(first)
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := peer.IDFromPrivateKey(second)
	if err != nil {
		t.Fatal(err)
	}
	if firstID != secondID {
		t.Fatalf("peer ID changed: %s != %s", firstID, secondID)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("identity permissions are too broad: %v", info.Mode().Perm())
	}
}

func TestLoadOrCreateRejectsInvalidKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "identity.key")
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil {
		t.Fatal("expected invalid key to fail")
	}
}
