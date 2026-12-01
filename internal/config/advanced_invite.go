package config

import (
	"time"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/pornaul/pornaul/internal/invite"
)

const (
	AdvancedInviteSchema        = invite.AdvancedInviteSchema
	AdvancedInviteMaxCandidates = invite.AdvancedInviteMaxCandidates
	AdvancedInviteLifetime      = invite.AdvancedInviteLifetime
	AdvancedCandidateMaxAge     = invite.AdvancedCandidateMaxAge
)

type AdvancedInvite = invite.AdvancedInvite
type InviteCandidate = invite.InviteCandidate

func NewAdvancedInvite(key libcrypto.PrivKey, appVersion string, protocols, transports, capabilities, proxyProtocols []string, networkEpoch uint64, candidates []InviteCandidate, now time.Time) (AdvancedInvite, error) {
	return invite.NewAdvancedInvite(key, appVersion, protocols, transports, capabilities, proxyProtocols, networkEpoch, candidates, now)
}

func VerifyAdvancedInvite(value AdvancedInvite, now time.Time) error {
	return invite.VerifyAdvancedInvite(value, now)
}

func FormatAdvancedInviteURI(value AdvancedInvite) (string, error) {
	return invite.FormatAdvancedInviteURI(value)
}

func ParseAdvancedInviteURI(raw string, now time.Time) (AdvancedInvite, error) {
	return invite.ParseAdvancedInviteURI(raw, now)
}
