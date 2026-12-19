package node

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pswarm "github.com/libp2p/go-libp2p/p2p/net/swarm"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/pornaul/pornaul/internal/iceconnectivity"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natinspector"
)

const (
	interactiveSessionLimit      = 32
	interactiveSessionsPerPeer   = 4
	interactiveTerminalRetention = 5 * time.Minute
	interactiveAttemptWindow     = 60 * time.Second
	interactiveDialTimeout       = 7 * time.Second
	interactiveDialRounds        = 6
	interactiveCandidateTTL      = 2 * time.Minute
	interactiveCandidateMinTTL   = 65 * time.Second
)

type interactiveSessionEntry struct {
	view                       invite.InteractiveSession
	connectivityStrategies     []connectivityStrategyObservation
	invite                     invite.InteractiveInvite
	accept                     *invite.InteractiveAccept
	confirm                    *invite.InteractiveConfirm
	inviteV2                   *invite.InteractiveInviteV2
	acceptV2                   *invite.InteractiveAcceptV2
	v3                         *interactiveV3Session
	v4                         *interactiveV4Session
	v5                         *interactiveV5Session
	localV2State               *invite.InteractiveCandidateState
	remoteV2State              *invite.InteractiveCandidateState
	localV2Sequence            uint64
	remoteV2Sequence           uint64
	startedV2LocalSequence     uint64
	startedV2RemoteSequence    uint64
	startedV2SequenceSet       bool
	localExpiryElapsed         time.Duration
	localExpirySet             bool
	candidateExpiryElapsed     map[string]time.Duration
	terminalRetainUntilElapsed time.Duration
	terminalRetentionSet       bool
	acceptURI                  string
	confirmURI                 string
	cancel                     context.CancelFunc
}

type connectivityStrategyObservation struct {
	name      connectivityStrategy
	planIndex int
	outcome   string
	elapsed   time.Duration
}

// interactiveV5Session owns only short-lived, volatile ICE material layered
// over the existing v4 transcript. Its timer clears credentials and closes
// the logical dispatcher endpoint independently of the longer Invite TTL.
type interactiveV5Session struct {
	inviteDigest                   string
	inviteV6Digest                 string
	inviteV6Protocol               string
	acceptV6URI                    string
	v7InviteURI                    string
	v7AcceptURI                    string
	v7UpdateURI                    string
	v7ReadinessURI                 string
	v7ReadyURI                     string
	v7ReadyAckURI                  string
	v7FastPathAcceptURI            string
	v7FastPathPeer                 peer.ID
	v7FastPathAcceptSent           bool
	v7FastPathAcceptAttempted      bool
	v7LocalRevision                uint64
	v7RemoteRevision               uint64
	v7LocalRelayFingerprint        string
	v7RelayRecoveryInFlight        bool
	v7RelayRefreshPending          bool
	v7PlannerPauseRequested        bool
	v7FallbackStarted              bool
	v7Phase                        string
	acceptDigest                   string
	acceptURI                      string
	localICE                       invite.InteractiveICEParametersV5
	remoteICE                      invite.InteractiveICEParametersV5
	iceGatherSkipReason            string
	remoteCandidateModels          map[string]string
	remotePredictionDeadlines      map[string]time.Duration
	remotePredictionOrder          []string
	engine                         *iceconnectivity.Session
	expiryTimer                    *time.Timer
	deadlineElapsed                time.Duration
	remoteDeadlineElapsed          time.Duration
	networkGeneration              uint64
	socketGeneration               uint64
	socketID                       string
	socketIndex                    int
	target                         peer.ID
	status                         string
	remoteProfile                  *invite.ConnectivityProfileV61
	remoteProfileRequired          bool
	remoteProfileDeadline          time.Duration
	remoteWebRTCCandidateDeadlines map[string]time.Duration
	v6ParentExpiresAt              time.Time
	v6ParentExpiryElapsed          time.Duration
	v6AttemptDeadline              time.Duration
	v6AttemptActive                bool
}

// interactiveV3Session stores only ephemeral, process-local protocol state.
// None of its nonces, deadlines, replay entries or candidate approvals persist.
type interactiveV3Session struct {
	invite                *invite.InteractiveInviteV3
	accept                *invite.InteractiveAcceptV3
	transcript            string
	localCandidateState   *invite.InteractiveCandidateStateV3
	responderConfirmed    bool
	remoteSequence        uint64
	localSequence         uint64
	pendingUpdate         *invite.InteractiveCandidateUpdateV3
	updateCount           uint8
	dialAttempts          int
	outgoingProofs        uint8
	manualDeadlineElapsed time.Duration
	updateDeadlineElapsed time.Duration
	proofRequests         map[string]interactiveV3ProofReplay
	seenCandidatePayloads map[string]string
	checksRunning         bool
	updateCreating        bool
	checkRunID            uint64
	identityConfirmUntil  time.Duration
}

// interactiveV4Session stores only volatile signed-transcript state and the
// bounded worker bookkeeping shared by the ordinary v4 Invite UX.
type interactiveV4Session struct {
	invite                     *invite.InteractiveInviteV4
	accept                     *invite.InteractiveAcceptV4
	responderConfirmed         bool
	proofRequests              map[string]interactiveV4ProofReplay
	proofResponseWritesPending int
	proofResponseSent          bool
	proofState                 string
	grantWake                  chan struct{}
	checksRunning              bool
	checksDone                 chan struct{}
	checkRunID                 uint64
	dialAttempts               int
	coordinatorAttempts        int
	checkDeadlineElapsed       time.Duration
	checkDeadlineSet           bool
	manualDeadlineElapsed      time.Duration
	coordinatorDeadlines       map[string]time.Duration
	webRTCCandidateOffset      int
	candidateOverrides         map[string]invite.InteractiveCandidateStateV3
	connectivityPlan           []connectivityStrategy
}

type interactiveV4ProofReplay struct {
	requestDigest string
	response      invite.InteractiveSessionProofResponseV4
}

// interactiveV3Runtime contains bounded process-wide v3 bookkeeping. It is
// separate from per-session state and is never persisted.
type interactiveV3Runtime struct {
	observationKey    [32]byte
	observationKeySet bool
	proofLast         map[peer.ID]time.Duration
	proofV4Rate       map[peer.ID]interactiveV4ProofRate
	handlerSem        chan struct{}
}

type interactiveV4ProofRate struct {
	tokens     uint8
	lastRefill time.Duration
	lastSeen   time.Duration
}

type interactiveV3ProofReplay struct {
	requestDigest string
	response      invite.InteractiveSessionProofResponseV3
}

// CreateInteractiveInvite creates a fresh signed candidate exchange using the
// existing v2 candidate collector and the host's current libp2p identity.
func (n *Node) CreateInteractiveInvite() (string, invite.InteractiveSession, error) {
	if n == nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	return n.CreateInteractiveInviteContext(n.ctx)
}

func (n *Node) CreateInteractiveInviteContext(ctx context.Context) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil || n.control == nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	advanced, err := n.CreateAdvancedInviteContext(ctx)
	now := time.Now()
	var value invite.InteractiveInvite
	if err == nil {
		if !inviteCandidatesHaveMinTTL(advanced.Candidates, now, interactiveCandidateMinTTL) {
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: candidate collection did not return an endpoint fresh for the next connectivity window; retry Invite after local candidate refresh", invite.ErrCandidateStale)
		}
		// Candidate refresh may make bounded Control Protocol requests. Start the
		// interactive session lifetime after that work so it cannot exceed the
		// Advanced Invite's remaining lifetime.
		key := n.host.Peerstore().PrivKey(n.host.ID())
		value, err = invite.NewInteractiveInvite(key, advanced, n.control.LocalState().Revision, now)
	} else if n.relayDiagnostic {
		value, err = n.newDiagnosticInteractiveInvite(now)
	}
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveInviteURI(value)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	view := invite.InteractiveSession{ID: value.SessionID, PeerID: value.State.PeerID, Direction: "initiator", State: "awaiting accept",
		CandidateCount: len(value.State.Candidates), IssuedAt: time.UnixMilli(value.IssuedAt), ExpiresAt: time.UnixMilli(value.ExpiresAt),
		CandidateFreshUntil: latestCandidateFreshUntil(value.State), UpdatedAt: now}
	if err := n.storeInteractiveEntry(value.SessionID, &interactiveSessionEntry{view: view, invite: value}, now); err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.emitInteractive("interactive-invite-created", view, nil)
	return uri, view, nil
}

// AcceptInteractiveInvite validates an imported Invite, explicitly accepts it,
// and returns a signed response. This method never starts a network dial.
func (n *Node) AcceptInteractiveInvite(raw string) (string, invite.InteractiveSession, error) {
	if n == nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	return n.AcceptInteractiveInviteContext(n.ctx, raw)
}

func (n *Node) AcceptInteractiveInviteContext(ctx context.Context, raw string) (string, invite.InteractiveSession, error) {
	if n == nil || n.ctx.Err() != nil {
		return "", invite.InteractiveSession{}, errors.New("node is not running")
	}
	if ctx == nil {
		ctx = n.ctx
	}
	if err := ctx.Err(); err != nil {
		return "", invite.InteractiveSession{}, err
	}
	now := time.Now()
	value, err := invite.ParseInteractiveInviteURI(raw, now)
	if err != nil {
		return "", invite.InteractiveSession{}, n.invitationTimeError(err)
	}
	if value.State.PeerID == n.host.ID().String() {
		return "", invite.InteractiveSession{}, errors.New("cannot accept an Invite created by this node")
	}
	if value.State.Diagnostic && !n.relayDiagnostic {
		return "", invite.InteractiveSession{}, errors.New("this Invite contains loopback-only test candidates; start with -relay-diagnostic to accept a local test")
	}
	if !interactiveCandidatesHaveMinTTL(value.State, now, interactiveCandidateMinTTL) {
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: the Invite candidates are too close to expiry; request a fresh Invite before accepting", invite.ErrCandidateStale)
	}
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(now)
	if entry := n.interactiveSessions[value.SessionID]; entry != nil {
		if !sameInteractiveInvite(entry.invite, value) {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: session ID was already used by a different Invite", invite.ErrReplayDetected)
		}
		if entry.accept != nil {
			uri, view := entry.acceptURI, entry.view
			n.interactiveMu.Unlock()
			return uri, view, nil
		}
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("duplicate Invite import is already being processed")
	}
	if err := n.checkInteractiveCapacityLocked(value.State.PeerID, now); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Unlock()
	state, err := n.localInteractiveStateContext(ctx, now)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	for index := range state.Candidates {
		if state.Candidates[index].ExpiresAt > value.ExpiresAt {
			state.Candidates[index].ExpiresAt = value.ExpiresAt
		}
		if state.Candidates[index].ExpiresAt <= state.Candidates[index].ObservedAt {
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: local candidates expire before this Invite session; create a fresh Invite", invite.ErrCandidateStale)
		}
	}
	// Candidate collection can wait for bounded peer-assisted observation. Use
	// the actual signing time so the Accept envelope never starts stale.
	now = time.Now()
	if err := ctx.Err(); err != nil {
		return "", invite.InteractiveSession{}, err
	}
	if !interactiveCandidatesHaveMinTTL(value.State, now, interactiveCandidateMinTTL) {
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: the Invite candidates expired during local refresh; request a fresh Invite", invite.ErrCandidateStale)
	}
	if !interactiveCandidatesHaveMinTTL(state, now, interactiveCandidateMinTTL) {
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: local candidate refresh did not return an endpoint fresh for the next connectivity window", invite.ErrCandidateStale)
	}
	key := n.host.Peerstore().PrivKey(n.host.ID())
	answer, err := invite.NewInteractiveAccept(key, value, state, now)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveAcceptURI(answer, value)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	view := invite.InteractiveSession{ID: value.SessionID, PeerID: value.State.PeerID, Direction: "responder", State: "awaiting confirm",
		CandidateCount: len(value.State.Candidates) + len(answer.State.Candidates), IssuedAt: time.UnixMilli(value.IssuedAt), ExpiresAt: time.UnixMilli(answer.ExpiresAt),
		CandidateFreshUntil: latestCandidateFreshUntil(value.State, answer.State), UpdatedAt: now}
	entry := &interactiveSessionEntry{view: view, invite: value, accept: &answer, acceptURI: uri}
	n.interactiveMu.Lock()
	if existing := n.interactiveSessions[value.SessionID]; existing != nil {
		n.interactiveMu.Unlock()
		return n.AcceptInteractiveInviteContext(ctx, raw)
	}
	if err := n.checkInteractiveCapacityLocked(value.State.PeerID, now); err != nil {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, err
	}
	n.initializeInteractiveDeadlinesLocked(entry, now)
	n.interactiveSessions[value.SessionID] = entry
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-invite-accepted", view, nil)
	return uri, view, nil
}

// ConfirmInteractiveAccept validates the signed response to a locally issued
// Invite and returns a transcript-bound Confirm token. It does not dial.
func (n *Node) ConfirmInteractiveAccept(raw string) (string, invite.InteractiveSession, error) {
	answer, err := invite.DecodeInteractiveAcceptURI(raw)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(time.Now())
	entry := n.interactiveSessions[answer.SessionID]
	if entry == nil || entry.view.Direction != "initiator" {
		n.interactiveMu.Unlock()
		return "", invite.InteractiveSession{}, errors.New("no live local Invite session matches this Accept; create a fresh Invite")
	}
	original := entry.invite
	if entry.confirm != nil {
		if entry.accept == nil || !sameInteractiveAccept(*entry.accept, answer, original) {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: session ID was already confirmed with a different Accept", invite.ErrReplayDetected)
		}
		if !interactiveCandidatesHaveMinTTL(original.State, time.Now(), interactiveCandidateMinTTL) || !interactiveCandidatesHaveMinTTL(answer.State, time.Now(), interactiveCandidateMinTTL) {
			n.interactiveMu.Unlock()
			return "", invite.InteractiveSession{}, fmt.Errorf("%w: signed candidates have too little time remaining; restart the Invite/Accept exchange with fresh candidates", invite.ErrCandidateStale)
		}
		uri, view := entry.confirmURI, entry.view
		n.interactiveMu.Unlock()
		return uri, view, nil
	}
	n.interactiveMu.Unlock()
	if err := invite.VerifyInteractiveAccept(answer, original, time.Now()); err != nil {
		return "", invite.InteractiveSession{}, n.invitationTimeError(err)
	}
	now := time.Now()
	if !interactiveCandidatesHaveMinTTL(original.State, now, interactiveCandidateMinTTL) || !interactiveCandidatesHaveMinTTL(answer.State, now, interactiveCandidateMinTTL) {
		return "", invite.InteractiveSession{}, fmt.Errorf("%w: signed candidates have too little time remaining; restart the Invite/Accept exchange with fresh candidates", invite.ErrCandidateStale)
	}
	key := n.host.Peerstore().PrivKey(n.host.ID())
	confirm, err := invite.NewInteractiveConfirm(key, original, answer, now)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	uri, err := invite.FormatInteractiveConfirmURI(confirm)
	if err != nil {
		return "", invite.InteractiveSession{}, err
	}
	n.interactiveMu.Lock()
	entry = n.interactiveSessions[answer.SessionID]
	if entry == nil || entry.confirm != nil {
		n.interactiveMu.Unlock()
		return n.ConfirmInteractiveAccept(raw)
	}
	entry.accept = &answer
	n.anchorInteractiveCandidatesLocked(entry, answer.State, now)
	entry.confirm = &confirm
	entry.confirmURI = uri
	entry.view.State = "ready to connect"
	entry.view.PeerID = answer.Responder
	entry.view.CandidateCount = len(original.State.Candidates) + len(answer.State.Candidates)
	entry.view.CandidateFreshUntil = latestCandidateFreshUntil(original.State, answer.State)
	entry.view.ExpiresAt = time.UnixMilli(confirm.ExpiresAt)
	entry.view.UpdatedAt = time.Now()
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-confirm-created", view, nil)
	return uri, view, nil
}

// ReviewInteractiveConfirm verifies a token and records it locally without
// network activity. TUI callers show this summary and ask the user to confirm.
func (n *Node) ReviewInteractiveConfirm(raw string) (invite.InteractiveConfirm, invite.InteractiveSession, error) {
	now := time.Now()
	value, err := invite.ParseInteractiveConfirmURI(raw, n.host.ID(), now)
	if err != nil {
		return value, invite.InteractiveSession{}, n.invitationTimeError(err)
	}
	if value.Initiator == n.host.ID().String() {
		return value, invite.InteractiveSession{}, errors.New("this node created the Confirm; use the issued local session instead")
	}
	if !interactiveCandidatesHaveMinTTL(value.Invite.State, now, interactiveCandidateMinTTL) || !interactiveCandidatesHaveMinTTL(value.Accept.State, now, interactiveCandidateMinTTL) {
		return value, invite.InteractiveSession{}, fmt.Errorf("%w: Confirm candidates have too little time remaining; request a fresh Invite/Accept exchange", invite.ErrCandidateStale)
	}
	return n.recordReviewedConfirm(value, now)
}

func (n *Node) recordReviewedConfirm(value invite.InteractiveConfirm, now time.Time) (invite.InteractiveConfirm, invite.InteractiveSession, error) {
	if (value.Invite.State.Diagnostic || value.Accept.State.Diagnostic) && !n.relayDiagnostic {
		return value, invite.InteractiveSession{}, errors.New("this Invite uses loopback-only diagnostic candidates; start this node with -relay-diagnostic to review them")
	}
	remoteState := value.Invite.State
	if n.host.ID().String() == value.Initiator {
		remoteState = value.Accept.State
	}
	if len(remoteState.Candidates) == 0 {
		return value, invite.InteractiveSession{}, errors.New("Confirm contains no candidates")
	}
	if !interactiveCandidatesHaveMinTTL(value.Invite.State, now, interactiveCandidateMinTTL) || !interactiveCandidatesHaveMinTTL(value.Accept.State, now, interactiveCandidateMinTTL) {
		return value, invite.InteractiveSession{}, fmt.Errorf("%w: Confirm candidates have too little time remaining; request a fresh Invite/Accept exchange", invite.ErrCandidateStale)
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	n.pruneInteractiveLocked(now)
	if entry := n.interactiveSessions[value.SessionID]; entry != nil {
		if entry.confirm != nil && !sameInteractiveConfirm(*entry.confirm, value) {
			return value, invite.InteractiveSession{}, fmt.Errorf("%w: session ID was already used by a different Confirm", invite.ErrReplayDetected)
		}
		if entry.view.PeerID != value.Initiator && entry.view.PeerID != value.Responder {
			return value, invite.InteractiveSession{}, errors.New("Confirm participants do not match the stored session")
		}
		if !sameInteractiveInvite(entry.invite, value.Invite) || entry.accept != nil && !sameInteractiveAccept(*entry.accept, value.Accept, entry.invite) {
			return value, invite.InteractiveSession{}, errors.New("Confirm transcript does not match the previously imported Invite and Accept")
		}
		if entry.confirm == nil {
			copyValue := value
			entry.confirm = &copyValue
		}
		if entry.view.Direction == "responder" {
			entry.view.State = "awaiting local confirmation"
			entry.view.UpdatedAt = now
		}
		return value, entry.view, nil
	}
	if err := n.checkInteractiveCapacityLocked(value.Initiator, now); err != nil {
		return value, invite.InteractiveSession{}, err
	}
	view := invite.InteractiveSession{ID: value.SessionID, PeerID: value.Initiator, Direction: "responder", State: "awaiting local confirmation",
		CandidateCount: len(value.Invite.State.Candidates) + len(value.Accept.State.Candidates), IssuedAt: time.UnixMilli(value.IssuedAt),
		ExpiresAt: time.UnixMilli(value.ExpiresAt), CandidateFreshUntil: latestCandidateFreshUntil(value.Invite.State, value.Accept.State), UpdatedAt: now}
	copyValue := value
	entry := &interactiveSessionEntry{view: view, invite: value.Invite, accept: &value.Accept, confirm: &copyValue}
	n.initializeInteractiveDeadlinesLocked(entry, now)
	n.interactiveSessions[value.SessionID] = entry
	return value, view, nil
}

// StartInteractiveConnection begins bounded direct checks and an optional
// signed Relay fallback only after explicit user approval. It uses the
// existing host, shared transport sockets, dial semaphore and libp2p dialer.
func (n *Node) StartInteractiveConnection(ctx context.Context, raw string) (invite.InteractiveSession, error) {
	if ctx == nil {
		return invite.InteractiveSession{}, errors.New("interactive connection context is required")
	}
	value, err := invite.ParseInteractiveConfirmURI(raw, n.host.ID(), time.Now())
	if err != nil {
		return invite.InteractiveSession{}, n.invitationTimeError(err)
	}
	var view invite.InteractiveSession
	if value.Initiator == n.host.ID().String() {
		// The inviter's own Confirm is still explicit user authorization when
		// invoked through this API; review it without treating it as an import.
		if err := n.reviewLocallyIssuedConfirm(value); err != nil {
			return invite.InteractiveSession{}, err
		}
		view = n.interactiveSession(value.SessionID)
	} else {
		_, view, err = n.recordReviewedConfirm(value, time.Now())
		if err != nil {
			return invite.InteractiveSession{}, err
		}
	}
	if (value.Invite.State.Diagnostic || value.Accept.State.Diagnostic) && !n.relayDiagnostic {
		return view, errors.New("loopback diagnostic candidates require -relay-diagnostic")
	}
	n.interactiveMu.Lock()
	n.pruneInteractiveLocked(time.Now())
	entry := n.interactiveSessions[value.SessionID]
	if entry == nil {
		n.interactiveMu.Unlock()
		return view, errors.New("interactive session state is unavailable; import the token again")
	}
	if started, ok := n.interactiveStarted[value.SessionID]; ok && started > n.monotonicElapsed() {
		current := n.sessionViewLocked(entry, time.Now())
		n.interactiveMu.Unlock()
		return current, fmt.Errorf("%w: this Confirm was already used; create a fresh Invite/Accept session before retrying", invite.ErrReplayDetected)
	}
	if entry.view.State == "checking" {
		current := entry.view
		n.interactiveMu.Unlock()
		return current, errors.New("interactive checks are already active for this session")
	}
	active := 0
	for _, current := range n.interactiveSessions {
		if current.view.State == "checking" {
			active++
			if current.view.PeerID == entry.view.PeerID {
				currentView := entry.view
				n.interactiveMu.Unlock()
				return currentView, errors.New("another interactive connectivity session for this participant is already active")
			}
		}
	}
	if active >= cap(n.dialSem) {
		current := entry.view
		n.interactiveMu.Unlock()
		return current, errors.New("interactive attempt concurrency limit reached; wait for an active session to finish")
	}
	localState := value.Invite.State
	remoteState := value.Accept.State
	if n.host.ID().String() == value.Responder {
		localState, remoteState = value.Accept.State, value.Invite.State
	}
	if localState.NetworkEpoch != 0 && n.reachability.snapshot(time.Now()).NetworkGeneration != localState.NetworkEpoch {
		entry.view.State = "waiting for fresh candidates"
		entry.view.LastError = "local network generation changed since the signed candidates were collected"
		entry.view.UpdatedAt = time.Now()
		current := entry.view
		n.interactiveMu.Unlock()
		n.emitInteractive("interactive-candidates-stale", current, errors.New(current.LastError))
		return current, errors.New("local network changed; create a fresh Invite and Accept")
	}
	if !n.sessionHasCandidateWindowLocked(entry, localState, interactiveCandidateMinTTL) || !n.sessionHasCandidateWindowLocked(entry, remoteState, interactiveCandidateMinTTL) {
		entry.view.State = "waiting for fresh candidates"
		entry.view.LastError = "signed candidates do not have enough remaining lifetime for bounded connectivity checks"
		entry.view.UpdatedAt = time.Now()
		current := n.sessionViewLocked(entry, time.Now())
		n.interactiveMu.Unlock()
		n.emitInteractive("interactive-candidates-stale", current, errors.New(current.LastError))
		return current, fmt.Errorf("%w: signed candidates are too close to expiry; restart the Invite/Accept exchange", invite.ErrCandidateStale)
	}
	if entry.cancel != nil {
		entry.cancel()
	}
	attemptCtx, cancel := context.WithTimeout(ctx, interactiveAttemptWindow)
	stopNodeCancel := context.AfterFunc(n.ctx, cancel)
	entry.cancel = cancel
	entry.view.State = "checking direct candidates"
	entry.view.Attempts = 0
	entry.view.LastError = ""
	entry.view.UpdatedAt = time.Now()
	entry.view.CandidateCount = len(value.Invite.State.Candidates) + len(value.Accept.State.Candidates)
	entry.view.CandidateFreshUntil = latestCandidateFreshUntil(value.Invite.State, value.Accept.State)
	n.initializeInteractiveDeadlinesLocked(entry, time.Now())
	n.interactiveStarted[value.SessionID] = entry.localExpiryElapsed
	current := n.sessionViewLocked(entry, time.Now())
	n.interactiveMu.Unlock()
	if target, err := peer.Decode(remoteState.PeerID); err == nil {
		n.cancelRecoveryForInteractivePeer(target)
	}
	n.emitInteractive("interactive-connectivity-started", current, nil)
	defer func() { stopNodeCancel(); cancel(); n.wakeRecovery() }()

	target, err := peer.Decode(remoteState.PeerID)
	if err != nil || target == n.host.ID() {
		return n.finishInteractive(value.SessionID, "rejected", errors.New("Confirm target identity is invalid"))
	}
	if n.host.Network().Connectedness(target) == network.Connected || n.host.Network().Connectedness(target) == network.Limited {
		if n.connectionCounts(target).direct > 0 {
			return n.finishInteractive(value.SessionID, "already connected directly", nil)
		}
	}
	directAddresses, relayAddresses := n.interactiveAddressesForSession(value.SessionID, remoteState, target)
	if len(directAddresses) == 0 && len(relayAddresses) == 0 {
		return n.finishInteractive(value.SessionID, "waiting for fresh candidates", fmt.Errorf("%w: the peer's signed candidates have expired; request a fresh Invite", invite.ErrCandidateStale))
	}
	var lastErr error
	if len(directAddresses) == 0 {
		lastErr = errors.New("no fresh direct candidates were included")
	}
	if !n.sessionCandidatesHaveMinTTL(value.SessionID, localState, 0) {
		return n.finishInteractive(value.SessionID, "waiting for fresh candidates", fmt.Errorf("%w: the local candidates shared with the peer have expired; create a fresh Invite", invite.ErrCandidateStale))
	}
	for attempt := 0; attempt < interactiveDialRounds && len(directAddresses) > 0; attempt++ {
		if err := attemptCtx.Err(); err != nil {
			break
		}
		if localState.NetworkEpoch != 0 && n.reachability.snapshot(time.Now()).NetworkGeneration != localState.NetworkEpoch {
			lastErr = errors.New("local network generation changed during the interactive session")
			return n.finishInteractive(value.SessionID, "waiting for fresh candidates", lastErr)
		}
		directAddresses, relayAddresses = n.interactiveAddressesForSession(value.SessionID, remoteState, target)
		if len(directAddresses) == 0 {
			lastErr = fmt.Errorf("%w: peer candidates expired during bounded connectivity checks; request a fresh Invite", invite.ErrCandidateStale)
			break
		}
		if n.host.Network().Connectedness(target) == network.Connected && n.connectionCounts(target).direct > 0 {
			return n.finishInteractive(value.SessionID, "connected direct", nil)
		}
		n.updateInteractiveAttempt(value.SessionID, attempt+1)
		dialCtx, cancelDial := context.WithTimeout(attemptCtx, interactiveDialTimeout)
		lastErr = n.dialInteractiveAddresses(dialCtx, target, directAddresses, true)
		cancelDial()
		if n.host.Network().Connectedness(target) == network.Connected && n.connectionCounts(target).direct > 0 {
			if err := n.verifyControlAndPing(attemptCtx, target); err != nil {
				return n.finishInteractive(value.SessionID, "connected direct", fmt.Errorf("direct connection established, post-connect validation failed: %w", err))
			}
			return n.finishInteractive(value.SessionID, "connected direct", nil)
		}
		if errors.Is(lastErr, libp2pswarm.ErrDialBackoff) {
			lastErr = fmt.Errorf("libp2p native dial backoff is active; duplicate candidate retries stopped: %w", lastErr)
			break
		}
		if lastErr == nil {
			lastErr = errors.New("libp2p dial completed without an authenticated direct connection")
		}
		if attempt+1 < interactiveDialRounds {
			delay := time.Second + time.Duration(attempt)*time.Second + time.Duration(rand.Int64N(500))*time.Millisecond
			if err := waitInteractive(attemptCtx, delay); err != nil {
				lastErr = err
				break
			}
		}
	}
	if attemptCtx.Err() != nil {
		lastErr = attemptCtx.Err()
	}
	if interactiveConnectedness(n.host.Network().Connectedness(target)) && n.connectionCounts(target).relayed > 0 {
		return n.finishInteractive(value.SessionID, "relay fallback retained", fmt.Errorf("direct candidates did not connect; existing Relay path remains active: %w", lastErr))
	}
	if len(relayAddresses) > 0 && attemptCtx.Err() == nil {
		dialCtx, cancelDial := context.WithTimeout(attemptCtx, interactiveDialTimeout)
		relayErr := n.dialInteractiveAddresses(dialCtx, target, relayAddresses, false)
		cancelDial()
		if relayErr == nil && (n.host.Network().Connectedness(target) == network.Connected || n.host.Network().Connectedness(target) == network.Limited) && n.connectionCounts(target).relayed > 0 {
			if err := n.verifyControlAndPing(attemptCtx, target); err != nil {
				return n.finishInteractive(value.SessionID, "connected via relay", fmt.Errorf("authenticated Relay connection established, post-connect validation failed: %w", err))
			}
			return n.finishInteractive(value.SessionID, "connected via relay", nil)
		}
		if relayErr != nil {
			if lastErr == nil {
				lastErr = errors.New("direct candidates were not usable")
			}
			lastErr = fmt.Errorf("direct candidates failed (%v); signed Relay candidate failed: %w", lastErr, relayErr)
		} else if n.connectionCounts(target).relayed == 0 {
			lastErr = errors.New("libp2p Relay dial returned without an authenticated Relay connection")
		}
	}
	if interactiveConnectedness(n.host.Network().Connectedness(target)) && n.connectionCounts(target).relayed > 0 {
		return n.finishInteractive(value.SessionID, "relay fallback retained", fmt.Errorf("direct candidates failed; the existing Relay path remains active: %w", lastErr))
	}
	return n.finishInteractive(value.SessionID, "unreachable", fmt.Errorf("all bounded direct candidate attempts failed: %w", lastErr))
}

func interactiveConnectedness(value network.Connectedness) bool {
	return value == network.Connected || value == network.Limited
}

// StartInteractiveSession starts a locally issued session after the Confirm
// token has been delivered out of band. The token is not logged or persisted.
func (n *Node) StartInteractiveSession(ctx context.Context, id string) (invite.InteractiveSession, error) {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[id]
	if entry == nil || entry.confirm == nil || entry.view.Direction != "initiator" {
		n.interactiveMu.Unlock()
		return invite.InteractiveSession{}, errors.New("no locally issued Confirm is available for that session")
	}
	value := *entry.confirm
	n.interactiveMu.Unlock()
	raw, err := invite.FormatInteractiveConfirmURI(value)
	if err != nil {
		return invite.InteractiveSession{}, err
	}
	return n.StartInteractiveConnection(ctx, raw)
}

func (n *Node) reviewLocallyIssuedConfirm(value invite.InteractiveConfirm) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	entry := n.interactiveSessions[value.SessionID]
	if entry == nil || entry.view.Direction != "initiator" || entry.confirm == nil || !sameInteractiveConfirm(*entry.confirm, value) {
		return errors.New("this node has no matching locally issued Confirm session")
	}
	return nil
}

func (n *Node) newDiagnosticInteractiveInvite(now time.Time) (invite.InteractiveInvite, error) {
	key := n.host.Peerstore().PrivKey(n.host.ID())
	if key == nil {
		return invite.InteractiveInvite{}, errors.New("the running host identity key is unavailable")
	}
	state := n.control.LocalState()
	candidates := make([]invite.InviteCandidate, 0, invite.InteractiveSessionMaxPeers)
	expires := now.Add(interactiveCandidateTTL)
	for _, address := range n.host.Network().ListenAddresses() {
		transport := inviteTransport(address)
		if transport != "tcp" && transport != "quic-v1" {
			continue
		}
		var rawIP string
		family := "ipv4"
		if rawIP, _ = address.ValueForProtocol(ma.P_IP4); rawIP == "" {
			rawIP, _ = address.ValueForProtocol(ma.P_IP6)
			family = "ipv6"
		}
		ip, err := netip.ParseAddr(rawIP)
		if err != nil || !ip.IsLoopback() {
			continue
		}
		full := address.Encapsulate(ma.StringCast("/p2p/" + n.host.ID().String()))
		candidates = append(candidates, invite.InviteCandidate{Multiaddr: full.String(), Transport: transport, Family: family,
			Source: "diagnostic", Claim: "diagnostic-loopback", ObservedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(),
			NetworkEpoch: n.reachability.snapshot(now).NetworkGeneration})
	}
	if len(candidates) == 0 {
		return invite.InteractiveInvite{}, errors.New("diagnostic mode found no loopback TCP or QUIC listener")
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Multiaddr < candidates[j].Multiaddr })
	if len(candidates) > invite.InteractiveSessionMaxPeers {
		candidates = candidates[:invite.InteractiveSessionMaxPeers]
	}
	interactiveState := invite.InteractiveCandidateState{PeerID: n.host.ID().String(), NetworkID: invite.InteractiveNetworkID, AppVersion: state.Version,
		Protocols: interactiveSortedCopy(state.ControlProtocols), Transports: interactiveSortedCopy(state.Transports),
		Capabilities: interactiveSortedCopy(state.Capabilities), ProxyProtocols: interactiveSortedCopy(state.ProxyProtocols),
		Revision: state.Revision, NetworkEpoch: n.reachability.snapshot(now).NetworkGeneration,
		Candidates: candidates, Diagnostic: true}
	sessionID, err := invite.NewInteractiveSessionID()
	if err != nil {
		return invite.InteractiveInvite{}, err
	}
	return invite.NewInteractiveInviteFromState(key, sessionID, interactiveState, now, expires)
}

func (n *Node) localInteractiveState(now time.Time) (invite.InteractiveCandidateState, error) {
	if n == nil {
		return invite.InteractiveCandidateState{}, errors.New("node is not running")
	}
	return n.localInteractiveStateContext(n.ctx, now)
}

func (n *Node) localInteractiveStateContext(ctx context.Context, now time.Time) (invite.InteractiveCandidateState, error) {
	advanced, err := n.CreateAdvancedInviteContext(ctx)
	if err != nil {
		if n.relayDiagnostic && ctx.Err() == nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			diagnostic, diagErr := n.newDiagnosticInteractiveInvite(now)
			if diagErr == nil {
				return diagnostic.State, nil
			}
		}
		return invite.InteractiveCandidateState{}, err
	}
	state := n.control.LocalState()
	return invite.InteractiveCandidateState{PeerID: advanced.PeerID, AppVersion: advanced.AppVersion,
		NetworkID: advanced.NetworkID,
		Protocols: interactiveSortedCopy(advanced.Protocols), Transports: interactiveSortedCopy(advanced.Transports),
		Capabilities: interactiveSortedCopy(advanced.Capabilities), ProxyProtocols: interactiveSortedCopy(advanced.ProxyProtocols),
		Revision: state.Revision, NetworkEpoch: advanced.NetworkEpoch, Candidates: slices.Clone(advanced.Candidates)}, nil
}

func interactiveSortedCopy(values []string) []string {
	result := append([]string{}, values...)
	slices.Sort(result)
	return slices.Compact(result)
}

func (n *Node) storeInteractiveEntry(id string, entry *interactiveSessionEntry, now time.Time) error {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	n.pruneInteractiveLocked(now)
	if err := n.checkInteractiveCapacityLocked(entry.view.PeerID, now); err != nil {
		return err
	}
	if existing := n.interactiveSessions[id]; existing != nil {
		return errors.New("interactive session ID is already in use")
	}
	n.initializeInteractiveDeadlinesLocked(entry, now)
	n.interactiveSessions[id] = entry
	return nil
}

func (n *Node) checkInteractiveCapacityLocked(peerID string, now time.Time) error {
	if len(n.interactiveSessions) >= interactiveSessionLimit {
		return errors.New("interactive session limit reached; cancel or wait for an earlier session to expire")
	}
	count := 0
	for _, entry := range n.interactiveSessions {
		if entry.view.PeerID == peerID && !interactiveTerminal(entry.view.State) && !n.sessionExpiredLocked(entry, now) {
			count++
		}
	}
	if count >= interactiveSessionsPerPeer {
		return errors.New("interactive per-peer session limit reached")
	}
	return nil
}

func (n *Node) pruneInteractiveLocked(now time.Time) {
	elapsed := n.monotonicElapsed()
	for id, entry := range n.interactiveSessions {
		if n.sessionExpiredLocked(entry, now) && !interactiveTerminal(entry.view.State) {
			entry.view.State = "expired"
			entry.view.UpdatedAt = now
			entry.view.LastError = "signed session expired"
			if entry.cancel != nil {
				entry.cancel()
				entry.cancel = nil
			}
		}
		if interactiveTerminal(entry.view.State) {
			if !entry.terminalRetentionSet {
				entry.terminalRetainUntilElapsed = elapsed + interactiveTerminalRetention
				entry.terminalRetentionSet = true
			}
			if elapsed >= entry.terminalRetainUntilElapsed {
				delete(n.interactiveSessions, id)
			}
		}
	}
	for id, expiry := range n.interactiveStarted {
		if elapsed >= expiry {
			delete(n.interactiveStarted, id)
		}
	}
}

func (n *Node) invalidateInteractiveSessions(networkGeneration uint64) {
	if n == nil {
		return
	}
	now := time.Now()
	var invalidated []invite.InteractiveSession
	var staleV5 []string
	n.interactiveMu.Lock()
	for id, entry := range n.interactiveSessions {
		if interactiveTerminal(entry.view.State) || n.sessionExpiredLocked(entry, now) {
			continue
		}
		if entry.v5 != nil && entry.v5.networkGeneration != 0 && entry.v5.networkGeneration != networkGeneration {
			if entry.cancel != nil {
				entry.cancel()
				entry.cancel = nil
			}
			entry.view.State = "waiting for fresh candidates"
			entry.view.UpdatedAt = now
			entry.view.LastError = "local network generation changed; create a fresh v5 Invite"
			invalidated = append(invalidated, entry.view)
			staleV5 = append(staleV5, id)
			continue
		}
		if entry.v3 != nil {
			local := entry.v3.localCandidateState
			if local == nil || local.NetworkGeneration == 0 || local.NetworkGeneration == networkGeneration {
				continue
			}
			if entry.cancel != nil {
				entry.cancel()
				entry.cancel = nil
			}
			entry.view.State = "waiting for fresh local candidates"
			entry.view.UpdatedAt = now
			entry.view.LastError = "local network generation changed; v3 candidate refresh and new local consent are required"
			invalidated = append(invalidated, entry.view)
			continue
		}
		if entry.v4 != nil {
			var local invite.InteractiveCandidateStateV3
			if entry.view.Direction == "initiator" && entry.v4.invite != nil {
				local = entry.v4.invite.State
			} else if entry.view.Direction == "responder" && entry.v4.accept != nil {
				local = entry.v4.accept.State
			} else {
				continue
			}
			if local.NetworkGeneration == 0 || local.NetworkGeneration == networkGeneration {
				continue
			}
			if entry.cancel != nil {
				entry.cancel()
				entry.cancel = nil
			}
			entry.view.State = "waiting for fresh candidates"
			entry.view.UpdatedAt = now
			entry.view.LastError = "local network generation changed; create a fresh v4 Invite"
			entry.view.RelayCandidateRefreshStatus = ""
			if entry.v5 != nil {
				entry.v5.v7RelayRefreshPending = false
			}
			invalidated = append(invalidated, entry.view)
			continue
		}
		localState := entry.invite.State
		if localState.PeerID != n.host.ID().String() {
			if entry.accept == nil {
				continue
			}
			localState = entry.accept.State
		}
		if localState.NetworkEpoch == networkGeneration {
			continue
		}
		if entry.cancel != nil {
			entry.cancel()
			entry.cancel = nil
		}
		entry.view.State = "waiting for fresh candidates"
		entry.view.UpdatedAt = now
		entry.view.LastError = "local network generation changed; create a fresh Invite and Accept"
		invalidated = append(invalidated, entry.view)
	}
	n.interactiveMu.Unlock()
	for _, id := range staleV5 {
		n.expireInteractiveV5ICE(id, "network generation changed")
	}
	for _, session := range invalidated {
		n.emitInteractive("interactive-candidates-stale", session, errors.New(session.LastError))
	}
}

func interactiveTerminal(state string) bool {
	switch state {
	case "connected direct", "connected via relay", "already connected directly", "relay fallback retained", "unreachable", "expired", "cancelled", "rejected":
		return true
	case "proof failed", "connectivity budget exhausted":
		return true
	}
	return false
}

func (n *Node) interactiveSnapshot() []invite.InteractiveSession {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	now := time.Now()
	n.pruneInteractiveLocked(now)
	result := make([]invite.InteractiveSession, 0, len(n.interactiveSessions))
	for _, entry := range n.interactiveSessions {
		result = append(result, n.sessionViewLocked(entry, now))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].IssuedAt.Before(result[j].IssuedAt) })
	return result
}

func (n *Node) interactiveSession(id string) invite.InteractiveSession {
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	if entry := n.interactiveSessions[id]; entry != nil {
		return n.sessionViewLocked(entry, time.Now())
	}
	return invite.InteractiveSession{}
}

func (n *Node) interactivePeerChecking(id peer.ID) bool {
	if n == nil || id == "" {
		return false
	}
	n.interactiveMu.Lock()
	defer n.interactiveMu.Unlock()
	for _, entry := range n.interactiveSessions {
		// v3 owns its dial worker independently of the displayed session text.
		if entry.view.PeerID == id.String() && entry.v3 != nil && entry.v3.checksRunning {
			return true
		}
		if entry.view.PeerID == id.String() && entry.v4 != nil && entry.v4.checksRunning {
			return true
		}
		if entry.view.PeerID == id.String() && entry.view.State == "checking direct candidates" {
			return true
		}
	}
	return false
}

func (n *Node) cancelRecoveryForInteractivePeer(id peer.ID) {
	if n == nil || id == "" {
		return
	}
	n.recoveryMu.Lock()
	cancel := n.recoveryCancels[id]
	n.recoveryMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (n *Node) updateInteractiveAttempt(id string, attempt int) {
	n.interactiveMu.Lock()
	if entry := n.interactiveSessions[id]; entry != nil {
		entry.view.Attempts = attempt
		entry.view.UpdatedAt = time.Now()
	}
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-connectivity-attempt", n.interactiveSession(id), nil)
}

func (n *Node) finishInteractive(id, state string, err error) (invite.InteractiveSession, error) {
	n.interactiveMu.Lock()
	var view invite.InteractiveSession
	if entry := n.interactiveSessions[id]; entry != nil {
		if entry.view.State == "cancelled" {
			view = entry.view
			n.interactiveMu.Unlock()
			return view, context.Canceled
		}
		if entry.view.State == "waiting for fresh candidates" {
			view = entry.view
			n.interactiveMu.Unlock()
			if err == nil {
				err = errors.New(view.LastError)
			}
			return view, err
		}
		entry.view.State = state
		entry.view.UpdatedAt = time.Now()
		entry.view.LastError = ""
		entry.view.FailureStage = ""
		entry.view.NativeDialBackoff = false
		if err != nil {
			entry.view.LastError = err.Error()
			switch state {
			case "relay fallback retained":
				entry.view.FailureStage = "direct_upgrade"
			case "connected direct", "connected via relay", "already connected directly":
				entry.view.FailureStage = "post_connect_validation"
			case "unreachable":
				entry.view.FailureStage = "connectivity_check"
			default:
				entry.view.FailureStage = "session"
			}
			entry.view.NativeDialBackoff = strings.Contains(strings.ToLower(err.Error()), "native dial backoff")
		}
		if state == "connected direct" || state == "connected via relay" {
			entry.view.Transport = interactiveConnectedTransport(n, entry.view.PeerID)
		}
		if entry.cancel != nil {
			entry.cancel()
			entry.cancel = nil
		}
		view = entry.view
	}
	n.interactiveMu.Unlock()
	kind := interactiveResultEventKind(state, err)
	n.emitInteractive(kind, view, err)
	return view, err
}

func interactiveResultEventKind(state string, err error) string {
	if state == "relay fallback retained" {
		return "interactive-relay-fallback"
	}
	if err == nil && (state == "connected direct" || state == "connected via relay" || state == "already connected directly") {
		return "interactive-connectivity-succeeded"
	}
	return "interactive-connectivity-failed"
}

func interactiveConnectedTransport(n *Node, peerID string) string {
	id, err := peer.Decode(peerID)
	if err != nil {
		return "unknown"
	}
	for _, conn := range n.host.Network().ConnsToPeer(id) {
		if connectionTransport(conn) != "libp2p-relay-v2" {
			return connectionTransport(conn)
		}
	}
	return "unknown"
}

func (n *Node) emitInteractive(kind string, view invite.InteractiveSession, err error) {
	if n != nil && view.ID != "" {
		// The transition snapshot may omit fields derived from the local proof
		// state. Enrich those fields from the authoritative local session while
		// retaining the event's original transition state.
		if current := n.interactiveSession(view.ID); current.ID != "" {
			view.ProtocolVersion = current.ProtocolVersion
			view.AuthorizationState = current.AuthorizationState
			view.ProofState = current.ProofState
		}
	}
	var id peer.ID
	if view.PeerID != "" {
		id, _ = peer.Decode(view.PeerID)
	}
	copyView := view
	n.emit(Event{Kind: kind, PeerID: id, Connections: n.ConnectionCount(), InteractiveSession: &copyView, Err: err,
		inspectorSessionID: view.ID, NetworkGeneration: n.currentNetworkGeneration(time.Now()),
		inspectorSocketGeneration: n.interactiveSocketGenerationForSession(view.ID)})
	if id != "" && n.host != nil && n.natInspector != nil && n.natInspector.recorder.Status(time.Now()).Enabled {
		for _, connection := range n.host.Network().ConnsToPeer(id) {
			direction := localConnectionDirection(connection)
			n.natInspector.recorder.Record(natinspector.Observation{SessionID: view.ID, PeerID: id.String(),
				Component: "transport", Type: "connection-path-observed", InviteRole: diagnosticInviteRole(view.Direction),
				ConnectivityPhase: n.interactiveDiagnosticPhase(view),
				Actor:             "local", Direction: direction, DialInitiator: "unknown", Path: localConnectionPath(connection),
				Transport: diagnosticTransport(connectionTransport(connection)), Outcome: "observed",
				ProofState: diagnosticState(view.ProofState), Authorization: diagnosticState(view.AuthorizationState),
				NetworkGeneration: n.currentNetworkGeneration(time.Now()), SocketGeneration: connectionSocketGeneration(n, connection),
				Attempts: max(0, view.Attempts), Candidates: max(0, view.CandidateCount),
				Confidence: "libp2p-peer-authenticated"}, time.Now())
		}
	}
}

func sameInteractiveInvite(a, b invite.InteractiveInvite) bool {
	left, errA := invite.FormatInteractiveInviteURI(a)
	right, errB := invite.FormatInteractiveInviteURI(b)
	return errA == nil && errB == nil && left == right
}
func sameInteractiveConfirm(a, b invite.InteractiveConfirm) bool {
	left, errA := invite.FormatInteractiveConfirmURI(a)
	right, errB := invite.FormatInteractiveConfirmURI(b)
	return errA == nil && errB == nil && left == right
}

func sameInteractiveAccept(a, b invite.InteractiveAccept, original invite.InteractiveInvite) bool {
	left, errA := invite.FormatInteractiveAcceptURI(a, original)
	right, errB := invite.FormatInteractiveAcceptURI(b, original)
	return errA == nil && errB == nil && left == right
}

func interactiveAddresses(state invite.InteractiveCandidateState, target peer.ID, now time.Time) (direct, relay []ma.Multiaddr) {
	filtered := state
	filtered.Candidates = make([]invite.InviteCandidate, 0, len(state.Candidates))
	for _, candidate := range state.Candidates {
		if candidate.ExpiresAt > now.UnixMilli() {
			filtered.Candidates = append(filtered.Candidates, candidate)
		}
	}
	return interactiveAddressesUnexpired(filtered, target)
}

func interactiveAddressesUnexpired(state invite.InteractiveCandidateState, target peer.ID) (direct, relay []ma.Multiaddr) {
	var quic, tcp, relayed []ma.Multiaddr
	seen := make(map[string]struct{})
	for _, candidate := range state.Candidates {
		address, err := ma.NewMultiaddr(candidate.Multiaddr)
		if err != nil {
			continue
		}
		info, err := peer.AddrInfoFromP2pAddr(address)
		if err != nil || info.ID != target || len(info.Addrs) != 1 {
			continue
		}
		if _, ok := seen[info.Addrs[0].String()]; ok {
			continue
		}
		seen[info.Addrs[0].String()] = struct{}{}
		if candidate.Transport == "quic-v1" {
			quic = append(quic, info.Addrs[0])
		} else if candidate.Transport == "tcp" {
			tcp = append(tcp, info.Addrs[0])
		} else if candidate.Transport == "relay-v2" {
			relayed = append(relayed, info.Addrs[0])
		}
	}
	return append(quic, tcp...), relayed
}

func interactiveCandidatesFresh(state invite.InteractiveCandidateState, now time.Time) bool {
	for _, candidate := range state.Candidates {
		if candidate.ExpiresAt > now.UnixMilli() {
			return true
		}
	}
	return false
}

func interactiveCandidatesHaveMinTTL(state invite.InteractiveCandidateState, now time.Time, minimum time.Duration) bool {
	return inviteCandidatesHaveMinTTL(state.Candidates, now, minimum)
}

func inviteCandidatesHaveMinTTL(candidates []invite.InviteCandidate, now time.Time, minimum time.Duration) bool {
	if now.IsZero() {
		now = time.Now()
	}
	for _, candidate := range candidates {
		if time.UnixMilli(candidate.ExpiresAt).Sub(now) >= minimum {
			return true
		}
	}
	return false
}

func interactiveCandidateFreshUntil(state invite.InteractiveCandidateState) time.Time {
	var latest time.Time
	for _, candidate := range state.Candidates {
		expires := time.UnixMilli(candidate.ExpiresAt)
		if latest.IsZero() || expires.After(latest) {
			latest = expires
		}
	}
	return latest
}

func latestCandidateFreshUntil(states ...invite.InteractiveCandidateState) time.Time {
	var latest time.Time
	for _, state := range states {
		candidateExpiry := interactiveCandidateFreshUntil(state)
		if !candidateExpiry.IsZero() && (latest.IsZero() || candidateExpiry.After(latest)) {
			latest = candidateExpiry
		}
	}
	return latest
}

func (n *Node) dialInteractiveAddresses(ctx context.Context, target peer.ID, addresses []ma.Multiaddr, forceDirect bool) error {
	return n.dialInteractiveAddressesMode(ctx, target, addresses, forceDirect, true)
}

func (n *Node) dialInteractiveAddressesMode(ctx context.Context, target peer.ID, addresses []ma.Multiaddr, forceDirect, simultaneous bool) error {
	if len(addresses) == 0 {
		return errors.New("no fresh approved direct candidates")
	}
	select {
	case n.dialSem <- struct{}{}:
		defer func() { <-n.dialSem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if forceDirect {
		client := n.host.ID().String() < target.String()
		ctx = network.WithForceDirectDial(ctx, "pornaul interactive invite")
		if simultaneous {
			ctx = network.WithSimultaneousConnect(ctx, client, "pornaul interactive invite")
		}
	}
	if n.relayDiagnostic && n.testGate != nil && n.testGate.blocked == target && n.testGate.only == "" {
		n.testGate.setCoordination(target, true)
		defer n.testGate.setCoordination(target, false)
	}
	connect := n.connectHost
	if forceDirect {
		connect = n.connectInteractiveDirectHost
	}
	if err := connect(ctx, peer.AddrInfo{ID: target, Addrs: addresses}, "interactive-v3"); err != nil {
		return fmt.Errorf("libp2p direct candidate dial: %w", err)
	}
	return nil
}

func (n *Node) verifyControlAndPing(ctx context.Context, target peer.ID) error {
	deadline := time.NewTimer(4 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for {
		if _, ok := n.control.RemoteState(target); ok {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("authenticated connection is up but Control Protocol state was not received")
		case <-ticker.C:
		}
	}
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rtt, err := n.Ping(pingCtx, target)
	if err != nil {
		return fmt.Errorf("libp2p Ping after connection: %w", err)
	}
	n.recordInteractiveValidation(target, rtt)
	return nil
}

func (n *Node) recordInteractiveValidation(target peer.ID, rtt time.Duration) {
	n.interactiveMu.Lock()
	var updated []invite.InteractiveSession
	for _, entry := range n.interactiveSessions {
		if entry.view.PeerID != target.String() || entry.view.State != "checking direct candidates" {
			continue
		}
		entry.view.ControlValidated = true
		entry.view.PingRTTMillis = rtt.Milliseconds()
		entry.view.UpdatedAt = time.Now()
		updated = append(updated, entry.view)
	}
	n.interactiveMu.Unlock()
	for _, view := range updated {
		n.emitInteractive("interactive-post-connect-validated", view, nil)
	}
}

func waitInteractive(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// CancelInteractiveSession cancels an in-progress dial and marks the local
// session terminal. It does not close an already established peer connection.
func (n *Node) CancelInteractiveSession(id string) bool {
	n.interactiveMu.Lock()
	entry := n.interactiveSessions[id]
	if entry == nil || interactiveTerminal(entry.view.State) || (entry.v4 != nil && interactiveV4SessionTerminal(entry.view.State)) {
		n.interactiveMu.Unlock()
		return false
	}
	if entry.cancel != nil {
		entry.cancel()
		entry.cancel = nil
	}
	entry.view.State = "cancelled"
	entry.view.UpdatedAt = time.Now()
	entry.view.LastError = "cancelled by user"
	entry.view.RelayCandidateRefreshStatus = ""
	if entry.v5 != nil {
		entry.v5.v7RelayRefreshPending = false
	}
	view := entry.view
	n.interactiveMu.Unlock()
	n.emitInteractive("interactive-session-cancelled", view, context.Canceled)
	return true
}

func (n *Node) CancelInteractivePeer(id peer.ID) int {
	if id == "" {
		return 0
	}
	count := 0
	for _, session := range n.interactiveSnapshot() {
		if session.PeerID == id.String() && n.CancelInteractiveSession(session.ID) {
			count++
		}
	}
	return count
}

// RefreshInteractiveInvite is an explicit convenience alias for generating a
// new session with freshly collected candidates.
func (n *Node) RefreshInteractiveInvite() (string, invite.InteractiveSession, error) {
	return n.CreateInteractiveInvite()
}
