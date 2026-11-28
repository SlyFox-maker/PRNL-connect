package control

import (
	"bytes"
	"strings"
	"testing"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func TestRejectsInvalidAndOversizeMessages(t *testing.T) {
	if _, err := readMessage(strings.NewReader("{")); err == nil {
		t.Fatal("malformed JSON accepted")
	}
	if _, err := readMessage(bytes.NewReader(bytes.Repeat([]byte("x"), MaxMessageSize+1))); err == nil {
		t.Fatal("oversize message accepted")
	}
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	state := State{PeerID: "forged", Version: "0.3.1", Roles: []string{"peer"}, Revision: 1}
	if err := validateState(state, id); err == nil {
		t.Fatal("forged Peer ID accepted")
	}
	state.PeerID = id.String()
	state.ListenAddresses = []string{"invalid"}
	if err := validateState(state, id); err == nil {
		t.Fatal("invalid multiaddress accepted")
	}
}

func TestExchangeBoundsAndIncarnationRevisions(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{remote: make(map[peer.ID]State)}
	if !s.acceptRemote(id, State{PeerID: id.String(), Revision: 7, Incarnation: "first"}) {
		t.Fatal("initial state rejected")
	}
	if s.acceptRemote(id, State{PeerID: id.String(), Revision: 1, Incarnation: "first"}) {
		t.Fatal("stale state accepted")
	}
	if !s.acceptRemote(id, State{PeerID: id.String(), Revision: 1, Incarnation: "second"}) {
		t.Fatal("new process incarnation rejected")
	}
	hints := make([]PeerHint, MaxExchangeEntries+1)
	if validExchange(hints, nil) {
		t.Fatal("oversized exchange accepted")
	}
	otherKey, _, _ := crypto.GenerateEd25519Key(nil)
	other, _ := peer.IDFromPrivateKey(otherKey)
	bad := []PeerHint{{PeerID: id.String(), Addresses: []string{"/ip4/127.0.0.1/tcp/4001/p2p/" + other.String()}}}
	if validExchange(bad, nil) {
		t.Fatal("peer hint with mismatched address ID accepted")
	}
}

func TestLegacyStateWithoutNewOptionalFields(t *testing.T) {
	key, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	state := State{PeerID: id.String(), Version: "0.3.1", Roles: []string{"peer"}, Revision: 1}
	if err := validateState(state, id); err != nil {
		t.Fatalf("legacy state rejected: %v", err)
	}
}
