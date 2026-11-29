package identity

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/libp2p/go-libp2p/core/peer"
)

func TestIndependentProfilesAndLockRelease(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a", "identity.key")
	b := filepath.Join(root, "b", "identity.key")
	release, err := AcquireProfileLock(a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireProfileLock(a); !errors.Is(err, ErrProfileInUse) {
		t.Fatal("same identity acquired twice")
	}
	first, err := LoadOrCreate(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreate(b)
	if err != nil {
		t.Fatal(err)
	}
	firstID, _ := peer.IDFromPrivateKey(first)
	secondID, _ := peer.IDFromPrivateKey(second)
	if firstID == secondID {
		t.Fatal("profiles share a Peer ID")
	}
	release()
	releaseAgain, err := AcquireProfileLock(a)
	if err != nil {
		t.Fatalf("lock did not release: %v", err)
	}
	defer releaseAgain()
	reloaded, err := LoadOrCreate(a)
	if err != nil {
		t.Fatal(err)
	}
	reloadedID, _ := peer.IDFromPrivateKey(reloaded)
	if reloadedID != firstID {
		t.Fatal("profile Peer ID changed")
	}
}
