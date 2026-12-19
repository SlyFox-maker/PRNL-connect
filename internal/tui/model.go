// Package tui provides the interactive terminal dashboard for Pornaul.
package tui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	ansi "github.com/charmbracelet/x/ansi"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	p2pchat "github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/connectivitylab"
	"github.com/pornaul/pornaul/internal/coordination"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/natinspector"
	"github.com/pornaul/pornaul/internal/netpolicy"
	"github.com/pornaul/pornaul/internal/node"
)

const (
	maxEventHistory  = 50
	maxOutputHistory = 24
	refreshInterval  = time.Second
	pingTimeout      = 10 * time.Second
)

var (
	ansiEscapePattern = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	colorAccent       = lipgloss.Color("#54D6C5")
	colorBlue         = lipgloss.Color("#82B7FF")
	colorText         = lipgloss.Color("#E6EDF5")
	colorMuted        = lipgloss.Color("#8796A8")
	colorGreen        = lipgloss.Color("#72D6A0")
	colorAmber        = lipgloss.Color("#F0BD73")
	colorRed          = lipgloss.Color("#F0808A")
	colorLine         = lipgloss.Color("#354253")

	brandStyle        = lipgloss.NewStyle().Bold(true).Foreground(colorAccent)
	mutedStyle        = lipgloss.NewStyle().Foreground(colorMuted)
	headingStyle      = lipgloss.NewStyle().Bold(true).Foreground(colorBlue)
	connectedStyle    = lipgloss.NewStyle().Bold(true).Foreground(colorGreen)
	disconnectedStyle = lipgloss.NewStyle().Foreground(colorMuted)
	warningStyle      = lipgloss.NewStyle().Foreground(colorAmber)
	errorStyle        = lipgloss.NewStyle().Foreground(colorRed)
	borderStyle       = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorLine).Padding(0, 1)
	inputStyle        = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), true, false, false, false).BorderForeground(colorLine).PaddingTop(1)
	activeFieldStyle  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorAccent).Padding(0, 1)
)

type core interface {
	Snapshot() node.Snapshot
	Events() <-chan node.Event
	Ping(context.Context, peer.ID) (time.Duration, error)
	Connect(context.Context, peer.ID) error
	AddEntryPoint(context.Context, string) error
	EnableRole(context.Context, string) error
	DisableRole(context.Context, string) error
	SetRelayMode(context.Context, string) error
	SetSTUNMode(context.Context, string) error
	ProbeSTUNPeer(context.Context, peer.ID) (node.STUNObservation, error)
	CoordinatePeer(context.Context, peer.ID) (coordination.Session, error)
}

type chatCore interface {
	SendChat(context.Context, peer.ID, string) (p2pchat.Message, error)
	ChatConversations() []p2pchat.Conversation
	ChatHistory(peer.ID) []p2pchat.Message
	MarkChatRead(peer.ID)
	ChatEvents() <-chan p2pchat.Event
}

type entryPointBatchAdder interface {
	AddEntryPoints([]string) error
}

type advancedInviteCreator interface {
	CreateAdvancedInvite() (config.AdvancedInvite, error)
}

type advancedInviteImporter interface {
	AddAdvancedInvite(config.AdvancedInvite) error
}

type interactiveInviteCore interface {
	CreateInteractiveInvite() (string, invite.InteractiveSession, error)
	AcceptInteractiveInvite(string) (string, invite.InteractiveSession, error)
	ConfirmInteractiveAccept(string) (string, invite.InteractiveSession, error)
	ReviewInteractiveConfirm(string) (invite.InteractiveConfirm, invite.InteractiveSession, error)
	StartInteractiveConnection(context.Context, string) (invite.InteractiveSession, error)
	StartInteractiveSession(context.Context, string) (invite.InteractiveSession, error)
	CancelInteractiveSession(string) bool
}
type interactiveCandidateUpdateApplier interface {
	ApplyInteractiveCandidateUpdateV2(string) (invite.InteractiveSession, error)
}
type interactiveCandidateUpdateCreator interface {
	RefreshInteractiveSessionV2(context.Context, string) (string, invite.InteractiveSession, error)
}
type interactiveInviteContextCore interface {
	CreateInteractiveInviteContext(context.Context) (string, invite.InteractiveSession, error)
	AcceptInteractiveInviteContext(context.Context, string) (string, invite.InteractiveSession, error)
}
type interactiveInviteV2Creator interface {
	CreateInteractiveInviteV2(context.Context) (string, invite.InteractiveSession, error)
}
type interactiveInviteV2Acceptor interface {
	AcceptInteractiveInviteV2(context.Context, string) (string, invite.InteractiveSession, error)
}
type interactiveInviteV3Core interface {
	CreateInteractiveInviteV3(context.Context, string) (string, invite.InteractiveSession, error)
	ImportInteractiveInviteV3(string) (invite.InteractiveSession, error)
	AcceptInteractiveInviteV3(context.Context, string) (string, invite.InteractiveSession, error)
	ImportInteractiveAcceptV3(context.Context, string) (invite.InteractiveSession, error)
	ConfirmInteractiveInviteV3Responder(context.Context, string, peer.ID) (invite.InteractiveSession, error)
	CreateInteractiveCandidateUpdateV3(context.Context, string) (string, invite.InteractiveSession, error)
	ImportInteractiveCandidateUpdateV3(string) (invite.InteractiveSession, error)
	SendInteractiveCandidateUpdateV3(context.Context, string) (invite.InteractiveSession, error)
	ApproveInteractiveCandidateUpdateV3(context.Context, string) (invite.InteractiveSession, error)
}
type interactiveInviteV4Core interface {
	CreateInteractiveInviteV4(context.Context) (string, invite.InteractiveSession, error)
	AcceptInteractiveInviteV4(context.Context, string, peer.ID) (string, invite.InteractiveSession, error)
	ConnectInteractiveInviteV4(context.Context, string, peer.ID) (invite.InteractiveSession, error)
}
type interactiveInviteV5Core interface {
	CreateInteractiveInviteV5(context.Context) (string, invite.InteractiveSession, error)
	AcceptInteractiveInviteV5(context.Context, string, peer.ID) (string, invite.InteractiveSession, error)
	ConnectInteractiveInviteV5(context.Context, string, peer.ID) (invite.InteractiveSession, error)
}
type interactiveInviteV6Core interface {
	CreateInteractiveInviteV6(context.Context) (string, invite.InteractiveSession, error)
	AcceptInteractiveInviteV6(context.Context, string, peer.ID) (string, invite.InteractiveSession, error)
	ConnectInteractiveInviteV6(context.Context, string, peer.ID) (invite.InteractiveSession, error)
}
type interactiveInviteV7Core interface {
	CreateInteractiveInviteV7(context.Context) (string, invite.InteractiveSession, error)
	ProcessInteractiveInviteV7(context.Context, string, peer.ID) (string, invite.InteractiveSession, error)
	InteractiveV7ExpectedPeer(string) (peer.ID, error)
}
type interactiveV7RelayRevisionProvider interface {
	PendingInteractiveV7RelayRevision(string) (string, error)
}
type interactiveAcceptV2Importer interface {
	ImportInteractiveAcceptV2(context.Context, string) (string, invite.InteractiveSession, error)
}
type advancedInviteContextCreator interface {
	CreateAdvancedInviteContext(context.Context) (config.AdvancedInvite, error)
}

type externalSTUNController interface {
	SetExternalSTUNPolicy(context.Context, node.ExternalSTUNPolicy) error
	RequestExternalSTUN(context.Context) error
}

type natInspectorController interface {
	NATInspectorTest(context.Context, bool) (node.NATInspectorStatus, error)
	NATInspectorStatus() node.NATInspectorStatus
	CancelNATInspector() bool
	StartNATDiagnosticRecording() error
	StopNATDiagnosticRecording() natinspector.RecorderStatus
	ExportNATDiagnostics(string, string) error
}

type networkEventMsg struct{ event node.Event }
type tickMsg struct{}
type pingResultMsg struct {
	peerID peer.ID
	rtt    time.Duration
	err    error
}
type stunProbeResultMsg struct {
	peerID peer.ID
	result node.STUNObservation
	err    error
}
type coordinationResultMsg struct {
	session coordination.Session
	err     error
}
type connectResultMsg struct {
	peerID peer.ID
	err    error
}
type entryResultMsg struct {
	address string
	err     error
}
type advancedInviteConnectResultMsg struct {
	peerID          peer.ID
	err             error
	candidatesSaved bool
}
type interactiveSessionResultMsg struct {
	session   invite.InteractiveSession
	operation string
	err       error
}
type interactiveV7RelayRevisionMsg struct {
	sessionID string
	uri       string
	err       error
}
type inviteExportResultMsg struct {
	path string
	err  error
}
type inviteImportResultMsg struct {
	path     string
	token    string
	protocol string
	err      error
}
type inviteCreateResultMsg struct {
	operation string
	advanced  config.AdvancedInvite
	token     string
	session   invite.InteractiveSession
	err       error
}
type externalSTUNResultMsg struct{ err error }
type connectivityLabMsg interface{}
type connectivityLabStageMsg struct{ stage connectivitylab.Stage }
type connectivityLabDoneMsg struct{ report connectivitylab.Report }
type connectivityLabExportMsg struct {
	path string
	err  error
}

type interactiveConfirmReview struct {
	raw     string
	value   invite.InteractiveConfirm
	session invite.InteractiveSession
}

type invitationReview struct {
	kind    string
	session invite.InteractiveSession
	raw     string
}
type roleResultMsg struct {
	role           string
	enabled        bool
	mode           string
	err            error
	externalPolicy *node.ExternalSTUNPolicy
}
type networkResultMsg struct {
	operation string
	path      string
	count     int
	settings  config.Config
	err       error
}
type chatEventMsg struct{ event p2pchat.Event }
type chatSendResultMsg struct {
	message p2pchat.Message
	err     error
}

func roleLabel(role string) string {
	if role == "" {
		return "Role"
	}
	return strings.ToUpper(role[:1]) + role[1:]
}

func commandHelp(topic string) []string {
	switch topic {
	case "":
		return []string{
			"Commands: status · peers · connections · ping · connect · invite · session · network · nat · help",
			"Focused help: help invite · help connect · help session · help nat",
			"Peer numbers stay stable for this process. Use `:` to enter a command.",
		}
	case "nat":
		return []string{
			"nat test uses current observations only; `nat test full` explicitly runs bounded discovery through the configured reviewed External STUN policy.",
			"nat status shows confidence and unknown limits; mapping does not classify filtering, and hairpin does not prove external reachability.",
			"Use `nat record start|stop` for opt-in sanitized in-memory events, `nat export <new-path>` to export after reviewing the privacy notice, or `nat cancel` to stop full discovery.",
			"Offline bundle analysis is available in Automation CLI: `pornaul nat analyze <bundle.zip>`. No network access is used.",
		}
	case "invite":
		return []string{
			"invite (or `invite v7`) creates the current compact signed Interactive Invite v7; `connect <URL>` detects each signed message and runs the consent-reviewed lifecycle.",
			"invite v5 — create a signed ICE-assisted unpinned Invite; the Core tries ICE on its shared QUIC socket, then preserves existing Direct/coordinator/Relay paths.",
			"invite create v1|v2 and `invite v3` remain explicit legacy formats; `invite v4`, `invite v5`, and `invite v6` remain available for protocol-specific compatibility.",
			"Both participants use `connect <URL>` and confirm the full Peer ID. ICE is connectivity evidence only; libp2p authentication and Invite proof are still required.",
			"invite v4 — create a real unpinned Interactive Invite v4 with available permitted coordinator entries.",
			"The recipient uses `connect <URL>`, reviews the full signer Peer ID, and confirms. The signed Accept is returned for delivery.",
			"The Invite creator uses the same `connect <URL>` command with that Accept, reviews the responder Peer ID, and confirms. Candidate selection, coordination, fallback, and proof run in Core.",
			"invite v3 — create a one-way signed invitation using the existing Advanced Invite v2 format.",
			"It remains timestamp-bound and does not have Interactive Invite v3's timestamp-free session guarantees.",
			"The recipient runs `connect <URI>`, reviews the signer Peer ID, then presses Y/Enter to dial. Candidate hints are not reachability proof.",
			"For legacy explicit two-party sessions, use `invite interactive-v3 [expected-peer-id]`.",
			"Send the Invite to the other participant. They run `connect <Invite-URI>` and confirm the displayed Peer ID.",
			"The generated Accept is copied/exported. The initiator runs `connect <Accept-URI>`; an unpinned responder requires exact Peer ID confirmation.",
			"Use `invite show latest`, then Y for Copy/Export/View; or `invite export latest <new-path>`.",
			"To troubleshoot: check `status`, verify candidate freshness, and ensure both Cores have a shared direct or relay path. See `help connect`.",
			"Legacy formats remain: `invite v1`, `invite v2`, `invite interactive`, `invite interactive-v2`, `accept`, `confirm`, and `connect-session`.",
		}
	case "connect":
		return []string{
			"Usage: `connect <multiaddress-or-invitation-URI>`",
			"Supported: libp2p multiaddress, Connect Link v1, signed Advanced Invite v2, Interactive Invite v1/v2/v3/v4/v5/v6, Accept, legacy Confirm, and v3 Candidate Update.",
			"For v5, `connect <URL>` detects Invite or Accept, reviews the full participant Peer ID, then runs ICE-assisted QUIC before existing fallbacks.",
			"For v4, `connect <URL>` detects Invite or Accept. It shows the full participant Peer ID and waits for explicit confirmation before any acceptance or dial.",
			"Signed Interactive Invites and Advanced Invite v2 show the full signer Peer ID before consent. Candidate Updates need approval; the Core verifies signature/transcript/freshness before dialing.",
			"For an unpinned Interactive Invite v3 Accept, verify the full responder Peer ID and press Y/Enter. Press Esc to decline.",
			"Line-wrapped recognized URI payloads may be pasted or read from a file. PRNL removes only ASCII formatting whitespace in the encoded URI component, then runs the existing parser and signature checks.",
			"One token only; extra commands, unknown URI versions, damaged signatures, and oversized input are rejected. For file import use `invite import <path>`.",
			"Connection failure: check `status`, `peers`, and `routes`; candidates are hints, not proof that the remote network accepts inbound traffic.",
		}
	case "session":
		return []string{
			"Interactive v3 session progress: `session status v3`",
			"The streamlined `connect <URI>` flow uses review panels and does not require you to type a Session ID.",
			"Advanced diagnostics: `invite accept-v3 <session-id>`, `invite confirm-v3 <session-id> <exact-peer-id>`, `invite decline-v3 <session-id>`, `invite update-v3 create|import|send|approve <session-id|URI>`.",
			"Cancel a local v3 session with `session cancel v3 <session-id>`. Refresh older v2 candidates with `session refresh [session-id]`.",
			"A Candidate Update is signed and transcript-bound; importing it alone never authorizes dialing. Without an authenticated shared path, transfer it out of band.",
		}
	default:
		return []string{errorStyle.Render("Usage: help [invite|connect|session]")}
	}
}

func diagnosticNATFact(transports []node.NATTransportDiscovery, property string) string {
	if len(transports) == 0 {
		return "UNKNOWN (insufficient fresh observations)"
	}
	values := make([]string, 0, len(transports))
	for _, transport := range transports {
		fact := transport.Mapping
		if property == "filtering" {
			fact = transport.Filtering
		}
		value := fact.Value
		if fact.Status == "unknown" || value == "" {
			value = "UNKNOWN"
		}
		values = append(values, transport.Transport+"="+value)
	}
	return strings.Join(values, ", ")
}

func diagnosticNATFactValue(fact node.NATDiscoveryFact) string {
	if fact.Status == "unknown" || fact.Value == "" {
		return "UNKNOWN"
	}
	return fact.Value + " (" + fact.Confidence + ")"
}

func addNATInspectorSummary(m *model, status node.NATInspectorStatus) {
	report := status.Report
	m.addOutput(fmt.Sprintf("NAT Inspector · %s · %s · generation %d · confidence %s · recording %t (%d events, %d dropped)",
		report.Mode, status.State, report.NetworkGeneration, report.Confidence, status.Recording.Enabled,
		status.Recording.EventCount, status.Recording.DroppedEvents))
	m.addOutput(fmt.Sprintf("IPv4 %s · AutoNAT %s · mapping/filtering %s / %s",
		diagnosticNATFactValue(report.IPv4.LocalAddressAvailability), diagnosticNATFactValue(report.IPv4.AutoNAT),
		diagnosticNATFact(report.IPv4.Transports, "mapping"), diagnosticNATFact(report.IPv4.Transports, "filtering")))
	m.addOutput(fmt.Sprintf("IPv6 %s · AutoNAT %s · mapping/filtering %s / %s",
		diagnosticNATFactValue(report.IPv6.LocalAddressAvailability), diagnosticNATFactValue(report.IPv6.AutoNAT),
		diagnosticNATFact(report.IPv6.Transports, "mapping"), diagnosticNATFact(report.IPv6.Transports, "filtering")))
	m.addOutput(fmt.Sprintf("Listeners TCP/QUIC/WSS %d/%d/%d · candidates local/remote %d/%d · expired %d · generation mismatches %d",
		report.ListenerCounts["tcp"], report.ListenerCounts["quic"], report.ListenerCounts["wss"], report.CandidateState.FreshLocal,
		report.CandidateState.FreshRemote, report.CandidateState.Expired,
		report.CandidateState.NetworkGenerationMismatch+report.CandidateState.SocketGenerationMismatch))
	m.addOutput(fmt.Sprintf("Port mapping %s (%s, %d active) · STUN internal %s/%d fresh · external %s/%d fresh",
		report.PortMapping.Mode, report.PortMapping.GatewayStatus, report.PortMapping.ActiveMappings,
		report.STUN.InternalState, report.STUN.InternalFreshCount, report.STUN.ExternalState, report.STUN.ExternalFreshCount))
	m.addOutput(fmt.Sprintf("Hairpin %s · nested NAT %s · peer dials: not run by NAT Inspector",
		diagnosticNATFactValue(report.Hairpin), diagnosticNATFactValue(report.NestedNAT)))
	var available, unknown, unavailable, disabled []string
	for _, capability := range report.Capabilities {
		availability := capability.Availability
		if availability == "" { // Preserve display for older Core snapshots.
			if capability.Available {
				availability = "available"
			} else if capability.Enabled {
				availability = "unknown"
			} else {
				availability = "disabled"
			}
		}
		switch availability {
		case "available":
			available = append(available, capability.Name)
		case "unknown":
			unknown = append(unknown, capability.Name)
		case "unavailable":
			unavailable = append(unavailable, capability.Name)
		case "disabled":
			disabled = append(disabled, capability.Name)
		default:
			unknown = append(unknown, capability.Name)
		}
	}
	m.addOutput("Available now: " + strings.Join(available, ", "))
	m.addOutput("Unknown / insufficient current evidence: " + strings.Join(unknown, ", "))
	if len(unavailable) > 0 {
		m.addOutput("Unavailable in this Core: " + strings.Join(unavailable, ", "))
	}
	if len(disabled) > 0 {
		m.addOutput("Disabled: " + strings.Join(disabled, ", "))
	}
	for _, limitation := range report.Limitations {
		m.addOutput("Limit: " + limitation)
	}
}

type tab int

const (
	tabOverview tab = iota
	tabPeers
	tabChat
	tabRoutes
	tabDHT
	tabEvents
	tabTopology
	tabSettings
	tabConnectivityLab
	tabCount
)

var tabNames = [...]string{"Overview", "Peers", "Chat", "Routes", "DHT", "Events", "Topology", "Settings", "Connectivity Lab"}

type peerRow struct {
	info  node.PeerSummary
	index int
}

type model struct {
	ctx                         context.Context
	core                        core
	chat                        chatCore
	clipboard                   clipboardService
	version                     string
	settings                    config.Config
	width                       int
	height                      int
	input                       textField
	commandMode                 bool
	pasteRequestID              uint64
	showHelp                    bool
	returnToMenu                bool
	restartPrompt               bool
	restartPrevious             config.Config
	restartCore                 bool
	activeTab                   tab
	focusTabs                   bool
	overviewScroll              int
	selectedPeer                peer.ID
	selectedChatPeer            peer.ID
	chatDialogOpen              bool
	chatComposer                bool
	chatPending                 bool
	chatInput                   textField
	chatNotice                  string
	selectedTopology            peer.ID
	selectedDHT                 peer.ID
	selectedRoute               string
	detailRoute                 string
	detailScroll                int
	selectedSetting             int
	settingsDetails             bool
	settingsScroll              int
	rolePending                 bool
	selectedEvent               int
	selectedAddress             int
	selectedAddressValue        string
	detailPeer                  peer.ID
	topologyDetails             bool
	topologyPaused              bool
	topologyPauseStarted        time.Time
	topologyAnimations          bool
	topologyShowHistory         bool
	topologyZoom                int
	topologyFrame               int
	topologyEpoch               time.Time
	topologyTickPending         bool
	topologyTransitions         map[peer.ID]topologyTransition
	topologyPositions           map[peer.ID]topologyPoint
	topologyPositionTransitions map[peer.ID]topologyPositionTransition
	topologyStates              map[peer.ID]string
	topologyInitialized         bool
	output                      []string
	events                      []string
	peerIDs                     []peer.ID
	peerNums                    map[peer.ID]int
	peers                       map[peer.ID]node.PeerSummary
	peerRecords                 map[peer.ID]node.PeerRecord
	status                      node.Snapshot
	bootstrapEverConnected      bool
	bootstrapFailed             bool
	pendingInvite               *config.AdvancedInvite
	pendingInteractiveConfirm   *interactiveConfirmReview
	pendingInvitationReview     *invitationReview
	lastInvitationToken         string
	showInvitationToken         bool
	invitationTokenOffset       int
	showClipboardActions        bool
	clipboardActionValue        string
	clipboardActionInvitation   bool
	labReport                   connectivitylab.Report
	labSelectedStage            int
	labRunning                  bool
	labCancel                   context.CancelFunc
	labWorkerDone               <-chan struct{}
	labMessages                 <-chan connectivityLabMsg
	labDetails                  bool
	labExportPrompt             bool
	labPeerPicker               bool
	labSelectedPeer             peer.ID
	labAssistedPrompt           bool
}

// ErrReturnToWizard signals that a running node was stopped and the startup wizard should reopen.
var ErrReturnToWizard = errors.New("return to startup wizard")

// ErrRestartCore signals that a confirmed startup-only Settings change should
// restart the same profile after its current Core and identity lock are closed.
var ErrRestartCore = errors.New("restart core with saved profile settings")

// Run starts the Bubble Tea dashboard and returns when the user exits or ctx is cancelled.
func Run(ctx context.Context, networkCore core, version string, settings ...config.Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	modelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newModel(modelCtx, networkCore, version, settings...)
	p := tea.NewProgram(m, tea.WithContext(modelCtx))
	final, err := p.Run()
	switch value := final.(type) {
	case model:
		value.stopConnectivityLabAndWait()
	case *model:
		value.stopConnectivityLabAndWait()
	}
	if err == nil {
		switch value := final.(type) {
		case model:
			if value.returnToMenu {
				return ErrReturnToWizard
			}
			if value.restartCore {
				return ErrRestartCore
			}
		case *model:
			if value.returnToMenu {
				return ErrReturnToWizard
			}
			if value.restartCore {
				return ErrRestartCore
			}
		}
	}
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func newModel(ctx context.Context, networkCore core, version string, settings ...config.Config) model {
	m := model{
		ctx:                         ctx,
		core:                        networkCore,
		clipboard:                   systemClipboard{},
		version:                     version,
		peerNums:                    make(map[peer.ID]int),
		peers:                       make(map[peer.ID]node.PeerSummary),
		peerRecords:                 make(map[peer.ID]node.PeerRecord),
		topologyAnimations:          true,
		topologyShowHistory:         false,
		topologyTransitions:         make(map[peer.ID]topologyTransition),
		topologyPositions:           make(map[peer.ID]topologyPoint),
		topologyPositionTransitions: make(map[peer.ID]topologyPositionTransition),
		topologyStates:              make(map[peer.ID]string),
		topologyEpoch:               time.Now(),
	}
	if len(settings) > 0 {
		m.settings = settings[0]
	}
	if chatAPI, ok := networkCore.(chatCore); ok {
		m.chat = chatAPI
	}
	m.refresh()
	return m
}

func (m model) Init() tea.Cmd {
	commands := []tea.Cmd{waitNetworkEvent(m.ctx, m.core.Events()), refreshAfter(refreshInterval)}
	if m.chat != nil {
		commands = append(commands, waitChatEvent(m.ctx, m.chat.ChatEvents()))
	}
	return tea.Batch(commands...)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		// A resize changes the entire coordinate system. Snap the graph to its
		// collision-checked layout instead of animating nodes through each other.
		m.topologyPositions = make(map[peer.ID]topologyPoint)
		m.topologyPositionTransitions = make(map[peer.ID]topologyPositionTransition)
		m.updateTopologyLayout(time.Now())
		return m, m.topologyTickCmd()
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	case tea.PasteMsg:
		if m.chatComposer {
			m.insertChatInput(msg.Content)
		} else if m.commandMode {
			m.insertCommandPaste(msg.Content)
		}
		return m, nil
	case clipboardPasteResultMsg:
		if (m.commandMode || m.chatComposer) && msg.requestID == m.pasteRequestID {
			if msg.err != nil {
				if m.chatComposer {
					m.chatNotice = "Clipboard read failed: " + msg.err.Error()
				} else {
					m.addOutput(errorStyle.Render("Application clipboard read failed: " + msg.err.Error() + ". You can paste through the terminal shortcut, use invite import <path>, or use --input - in the Automation CLI."))
				}
			} else {
				if m.chatComposer {
					m.insertChatInput(msg.text)
				} else {
					m.insertCommandPaste(msg.text)
				}
			}
		}
		return m, nil
	case clipboardCopyResultMsg:
		if msg.err != nil {
			m.clipboardActionValue = msg.address
			m.clipboardActionInvitation = msg.invitation
			m.showClipboardActions = true
			if msg.invitation {
				m.addOutput(warningStyle.Render("System clipboard copy failed: " + msg.err.Error() + ". The invitation was not printed; choose a fallback."))
			} else {
				m.addOutput(errorStyle.Render("Copy failed: " + msg.err.Error() + ". Choose a fallback or close the options."))
			}
		} else if msg.invitation && strings.HasPrefix(msg.address, config.ConnectURIScheme+"://invite/v1/") {
			m.addOutput(connectedStyle.Render("Connect Link copied and verified via " + msg.method + "."))
			m.showClipboardActions = false
		} else if msg.invitation {
			m.addOutput(connectedStyle.Render("Invitation copied and verified via " + msg.method + "."))
			m.showClipboardActions = false
		} else if strings.HasPrefix(msg.address, config.ConnectURIScheme+":") {
			m.addOutput(connectedStyle.Render("Connect Link copied to system clipboard via " + msg.method + "."))
			m.showClipboardActions = false
		} else {
			m.addOutput(connectedStyle.Render("Copied to system clipboard via " + msg.method + ": " + msg.address))
			m.showClipboardActions = false
		}
		return m, nil
	case inviteImportResultMsg:
		if msg.err != nil {
			m.addOutput(errorStyle.Render("Invitation import failed: " + msg.err.Error()))
			return m, nil
		}
		if msg.protocol == "v3" && !strings.HasPrefix(msg.token, invite.InteractiveSessionV3URIPath) {
			m.addOutput(errorStyle.Render("Invitation import failed: the selected v3 file does not contain an Interactive Invite v3 URI."))
			return m, nil
		}
		command, err := validateInvitationURI(msg.token)
		if err != nil {
			m.addOutput(errorStyle.Render("Invitation import failed: " + err.Error()))
			return m, nil
		}
		m.addOutput("Invitation loaded from " + msg.path + "; detected " + strings.TrimPrefix(command, "invite ") + " and processing through the existing workflow without changing the URI.")
		m.commandMode = false
		m.pasteRequestID++
		if strings.HasPrefix(command, "invite ") {
			return m, m.importInvitationURI(msg.token)
		}
		m.input.Set(command + " " + msg.token)
		return m, m.submit()
	case inviteExportResultMsg:
		if msg.err != nil {
			m.addOutput(errorStyle.Render("Invitation export failed: " + msg.err.Error()))
		} else {
			m.addOutput(connectedStyle.Render("Latest invitation exported to " + msg.path + "."))
		}
		return m, nil
	case networkEventMsg:
		m.handleNetworkEvent(msg.event)
		var relayUpdateCmd tea.Cmd
		if msg.event.Kind == "interactive-v7-late-relay-revision-ready" && msg.event.InteractiveSession != nil {
			if provider, ok := m.core.(interactiveV7RelayRevisionProvider); ok {
				sessionID := msg.event.InteractiveSession.ID
				relayUpdateCmd = func() tea.Msg {
					uri, err := provider.PendingInteractiveV7RelayRevision(sessionID)
					return interactiveV7RelayRevisionMsg{sessionID: sessionID, uri: uri, err: err}
				}
			}
		}
		return m, tea.Batch(waitNetworkEvent(m.ctx, m.core.Events()), m.topologyTickCmd(), relayUpdateCmd)
	case interactiveV7RelayRevisionMsg:
		if msg.err != nil || msg.uri == "" {
			m.addOutput(warningStyle.Render("Late Relay candidate update is no longer pending; check `session status`."))
			return m, nil
		}
		m.lastInvitationToken = msg.uri
		m.addOutput(connectedStyle.Render("Fresh Relay candidate revision signed for session " + msg.sessionID + "."))
		m.addOutput(warningStyle.Render("This revision has not been delivered. Send the copied value through your existing out-of-band channel; the other peer uses `connect <URL>` and returns the signed readiness message."))
		return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.uri)
	case chatEventMsg:
		if id, err := peer.Decode(msg.event.PeerID); err == nil {
			m.assignPeer(id)
		}
		if msg.event.Direction == "incoming" && msg.event.PeerID == m.selectedChatPeer.String() && m.chatDialogOpen && m.chat != nil {
			m.chat.MarkChatRead(m.selectedChatPeer)
		}
		if msg.event.PeerID == m.selectedChatPeer.String() {
			m.chatNotice = "Message " + msg.event.Status + " · " + shortID(peer.ID(msg.event.PeerID))
		}
		if m.chat != nil {
			return m, waitChatEvent(m.ctx, m.chat.ChatEvents())
		}
		return m, nil
	case chatSendResultMsg:
		m.chatPending = false
		if msg.err != nil {
			m.chatNotice = "Failed · " + msg.err.Error()
		} else {
			m.chatNotice = "Delivered · application ACK received"
		}
		return m, nil
	case tickMsg:
		m.refresh()
		return m, tea.Batch(refreshAfter(refreshInterval), m.topologyTickCmd())
	case connectivityLabStageMsg:
		m.applyConnectivityLabStage(msg.stage)
		return m, waitConnectivityLabMessage(m.ctx, m.labMessages)
	case connectivityLabDoneMsg:
		m.labReport = msg.report
		m.labRunning = false
		m.labCancel = nil
		return m, nil
	case labPeerResultMsg:
		m.labRunning = false
		m.labCancel = nil
		m.labWorkerDone = nil
		if msg.stage.ID == "remote-wan" {
			m.setLabAssistedResult(msg.stage)
		} else {
			m.setLabPeerResult(msg.stage.Status, msg.stage.Summary, msg.stage.Details)
		}
		return m, nil
	case connectivityLabCopyMsg:
		if msg.err != nil {
			m.addOutput(errorStyle.Render("Connectivity Lab copy failed: " + msg.err.Error()))
		} else {
			m.addOutput(connectedStyle.Render("Sanitized Connectivity Lab report copied via " + msg.method + "."))
		}
		return m, nil
	case connectivityLabExportMsg:
		if msg.err != nil {
			m.addOutput(errorStyle.Render("Connectivity Lab export failed: " + msg.err.Error()))
		} else {
			m.addOutput(connectedStyle.Render("Sanitized Connectivity Lab ZIP exported to " + msg.path))
		}
		return m, nil
	case topologyTickMsg:
		m.topologyTickPending = false
		if m.activeTab == tabTopology && m.topologyAnimations && !m.topologyPaused {
			m.topologyFrame++
			now := time.Now()
			m.pruneTopologyTransitions(now)
			m.pruneTopologyPositionTransitions(now)
			return m, m.topologyTickCmd()
		}
		return m, nil
	case pingResultMsg:
		m.applyPingResult(msg)
		return m, nil
	case stunProbeResultMsg:
		if msg.err != nil {
			m.addOutput(errorStyle.Render("STUN diagnostic failed: " + msg.err.Error()))
		} else {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("STUN Binding response from %s: observed UDP endpoint %s · RTT %s · unverified", msg.peerID, msg.result.Endpoint, durationString(msg.result.RTT))))
			m.refresh()
		}
		return m, nil
	case coordinationResultMsg:
		if msg.err != nil {
			label := "Coordination session failed: "
			if msg.session.ID == "" {
				label = "Coordination request rejected: "
			}
			m.addOutput(errorStyle.Render(label + msg.err.Error()))
		} else {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Coordination %s · %s · %d candidates", msg.session.State, shortID(peer.ID(msg.session.Peer)), msg.session.CandidateCount)))
		}
		m.refresh()
		return m, nil
	case connectResultMsg:
		m.applyConnectResult(msg)
		return m, nil
	case entryResultMsg:
		m.applyEntryResult(msg)
		return m, nil
	case advancedInviteConnectResultMsg:
		if msg.err != nil {
			switch {
			case errors.Is(msg.err, node.ErrSelfAdvancedInvite):
				m.addOutput(errorStyle.Render("This Advanced Invite belongs to this node's own identity. Use an Invite from another peer."))
			case !msg.candidatesSaved:
				m.addOutput(errorStyle.Render("Advanced Invite was rejected before candidates were saved: " + msg.err.Error()))
			default:
				m.addOutput(errorStyle.Render("Advanced Invite candidates were saved, but the initial connection failed; bounded Recovery will continue: " + msg.err.Error()))
			}
		} else {
			m.addOutput(connectedStyle.Render("Advanced Invite accepted · authenticated connection to " + msg.peerID.String()))
		}
		m.refresh()
		return m, nil
	case interactiveSessionResultMsg:
		if strings.HasPrefix(msg.operation, "interactive-v3") {
			if msg.err != nil {
				m.addOutput(errorStyle.Render("Interactive Invite v3 " + msg.session.State + ": " + msg.err.Error()))
			} else {
				m.displayInteractiveV3Session(msg.session)
				switch msg.operation {
				case "interactive-v3-connect-invite":
					m.pendingInvitationReview = &invitationReview{kind: "invite", session: msg.session}
					m.addOutput("Review the full signer Peer ID, then press Y to accept and create a signed response, or Esc to decline.")
				case "interactive-v3-connect-accept":
					if msg.session.State == "awaiting responder identity confirmation" {
						m.pendingInvitationReview = &invitationReview{kind: "identity", session: msg.session}
						m.addOutput("Verify the exact responder Peer ID. Press Y to authorize bounded checks or Esc to decline.")
					} else {
						m.addOutput("The signed Accept matches the pinned peer. The existing Core has started bounded connectivity checks.")
					}
				case "interactive-v3-connect-update":
					m.pendingInvitationReview = &invitationReview{kind: "update", session: msg.session}
					m.addOutput("Review this signed candidate update. Press Y to approve bounded checks, or Esc to leave it pending without approval.")
				}
			}
			m.refresh()
			return m, nil
		}
		if msg.operation == "interactive-v6-connect" {
			if msg.err != nil {
				m.addOutput(errorStyle.Render("Interactive Invite v6 " + msg.session.State + ": " + msg.err.Error()))
			} else {
				m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v6 · %s · ICE %s · %d candidate(s) · %s", msg.session.State, msg.session.ICEStatus, msg.session.CandidateCount, nonempty(msg.session.Transport))))
			}
			m.refresh()
			return m, nil
		}
		if msg.err != nil {
			m.addOutput(errorStyle.Render("Interactive session " + msg.session.State + ": " + msg.err.Error()))
		} else {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive session %s · %s · %d candidate(s) · %s", msg.session.State, shortID(peer.ID(msg.session.PeerID)), msg.session.CandidateCount, nonempty(msg.session.Transport))))
		}
		m.refresh()
		return m, nil
	case inviteCreateResultMsg:
		if msg.err != nil {
			if strings.HasPrefix(msg.operation, "interactive-v7-") && msg.token != "" {
				m.addOutput(errorStyle.Render("Interactive Invite v7 " + msg.session.State + ": " + msg.err.Error()))
				m.addOutput(warningStyle.Render("A signed v7 message was still created; deliver it with the same `connect <URL>` command."))
				m.lastInvitationToken = msg.token
				return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
			}
			if strings.HasPrefix(msg.operation, "interactive-v3") && msg.token != "" {
				m.addOutput(errorStyle.Render("Interactive Invite v3 " + msg.session.State + ": " + msg.err.Error()))
				m.addOutput(warningStyle.Render("A signed v3 token was still created; choose Copy, Export, or View to deliver it."))
				m.displayInteractiveV3Session(msg.session)
				m.lastInvitationToken = msg.token
				return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
			}
			m.addOutput(errorStyle.Render("Invite " + msg.operation + " failed: " + msg.err.Error()))
			return m, nil
		}
		if msg.operation == "v2" || msg.operation == "ordinary-v3" {
			link, err := config.FormatAdvancedInviteURI(msg.advanced)
			if err != nil {
				m.addOutput(errorStyle.Render("Cannot encode Advanced Invite: " + err.Error()))
				return m, nil
			}
			m.addOutput(strings.Join(advancedInviteSummary(msg.advanced), " · "))
			m.addOutput(fmt.Sprintf("Advanced Invite size: %d bytes", len(link)))
			if msg.operation == "ordinary-v3" {
				m.addOutput(connectedStyle.Render("One-way Invite ready · signed Advanced Invite v2 wire format. The recipient runs `connect <URI>` and confirms before dialing."))
			}
			m.addOutput(warningStyle.Render("Signed candidate claims do not prove reachability; sharing discloses the listed public endpoints."))
			m.lastInvitationToken = link
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, link)
		}
		if msg.operation == "interactive" {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite created · %d fresh candidate(s) · session %s · candidate available for up to %s", msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt), remainingDuration(msg.session.CandidateFreshUntil))))
			m.addOutput(warningStyle.Render("The recipient receives signed candidate hints only. No dial starts until the initiator creates a Confirm."))
			m.lastInvitationToken = msg.token
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
		}
		if msg.operation == "interactive-v2" {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v2 created · %d candidate(s) · session expires in %s", msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt))))
			m.addOutput(warningStyle.Render("Share this Invite; the recipient explicitly accepts it and returns a signed Accept. Import that Accept with `session connect`. No third exchange is needed unless fresh candidates require an update."))
			m.lastInvitationToken = msg.token
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
		}
		if msg.operation == "interactive-v2-accept" {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v2 accepted · %s · %d candidate(s) · session expires in %s", shortID(peer.ID(msg.session.PeerID)), msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt))))
			m.addOutput(warningStyle.Render("Deliver the signed Accept to the Invite creator. Bounded checks may start after this explicit responder acceptance."))
			m.lastInvitationToken = msg.token
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
		}
		if msg.operation == "interactive-v2-connect" {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v2 Accept imported · session %s · %s", msg.session.ID, msg.session.State)))
			m.refresh()
			if msg.token != "" {
				m.addOutput(warningStyle.Render("A signed Candidate Update was created. Deliver it through the existing out-of-band channel."))
				m.lastInvitationToken = msg.token
				return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
			}
			m.addOutput("No additional exchange is required. Check progress with `session status`.")
			return m, nil
		}
		if msg.operation == "interactive-v6-created" || msg.operation == "interactive-v6-accepted" {
			label := strings.TrimPrefix(msg.operation, "interactive-v6-")
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v6 %s · ICE %s · %d candidate(s) · session expires in %s", label, msg.session.ICEStatus, msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt))))
			if msg.operation == "interactive-v6-created" {
				m.addOutput("Share this unpinned Invite. Predicted candidates, when present, are unverified hints; the same `connect <URL>` and full Peer ID confirmation remain required.")
			} else {
				m.addOutput("Share this signed Accept with the Invite creator. They use the same `connect <URL>` and confirm the full responder Peer ID.")
			}
			m.lastInvitationToken = msg.token
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
		}
		if strings.HasPrefix(msg.operation, "interactive-v7-") {
			stage := strings.TrimPrefix(msg.operation, "interactive-v7-")
			if stage == "created" {
				m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v7 created · %d candidate(s) · session expires in %s", msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt))))
				if msg.session.SignedInviteRelayCandidateCount > 0 {
					m.addOutput(warningStyle.Render(fmt.Sprintf("Signed Invite includes %d fresh Relay reservation candidate(s); inclusion does not prove reachability.", msg.session.SignedInviteRelayCandidateCount)))
				} else {
					m.addOutput(warningStyle.Render("Signed Invite includes no fresh Relay reservation candidate. A helper's Relay role alone does not mean this Core has an active reservation."))
				}
				m.addOutput("Share this compact Invite. The recipient uses `connect <URL>`, reviews the full signer Peer ID, and explicitly accepts.")
			} else {
				m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v7 %s · session %s · %s", stage, msg.session.ID, msg.session.State)))
				switch stage {
				case "invite":
					m.addOutput("The signed Accept is sent automatically over an authenticated contact path when available. Share it with the Invite creator only if the automatic path is unavailable.")
				case "accept":
					m.addOutput("Share this signed fresh candidate revision only if automatic authenticated exchange is unavailable.")
				case "update":
					m.addOutput("Share this signed readiness message only if no authenticated contact route is available.")
				case "ready":
					if msg.token != "" {
						m.addOutput("Share the signed readiness acknowledgement only if automatic exchange was unavailable; the existing bounded Genesis planner is running.")
					} else {
						m.addOutput("Readiness acknowledgement accepted. The existing bounded Genesis planner is running; check `session status`.")
					}
				}
			}
			m.refresh()
			if msg.token != "" {
				m.lastInvitationToken = msg.token
				return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
			}
			return m, nil
		}
		if msg.operation == "interactive-v5-created" || msg.operation == "interactive-v5-accepted" {
			label := strings.TrimPrefix(msg.operation, "interactive-v5-")
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v5 %s · ICE %s · %d candidate(s) · session expires in %s", label, msg.session.ICEStatus, msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt))))
			if msg.operation == "interactive-v5-created" {
				m.addOutput("Share this unpinned Invite. The recipient uses `connect <URL>` and confirms the full signer Peer ID.")
			} else {
				m.addOutput("Share this signed Accept with the Invite creator. They use the same `connect <URL>` and confirm the full responder Peer ID.")
			}
			m.lastInvitationToken = msg.token
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
		}
		if msg.operation == "interactive-v4-created" || msg.operation == "interactive-v4-accepted" {
			label := strings.TrimPrefix(msg.operation, "interactive-v4-")
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Interactive Invite v4 %s · %d candidate(s) · session expires in %s", label, msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt))))
			if msg.operation == "interactive-v4-created" {
				m.addOutput("Share this unpinned Invite. The recipient uses `connect <URL>` and confirms the full signer Peer ID before acceptance.")
				m.addOutput(warningStyle.Render("Coordinator entries are bounded, signed for this session, and do not establish a connection or grant access by themselves."))
			} else {
				m.addOutput("Share this signed Accept with the Invite creator. They use the same `connect <URL>` command and confirm the full responder Peer ID.")
			}
			m.lastInvitationToken = msg.token
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
		}
		if msg.operation == "interactive-v3-created" || msg.operation == "interactive-v3-accepted" || msg.operation == "interactive-v3-update-created" {
			m.displayInteractiveV3Session(msg.session)
			if msg.operation == "interactive-v3-created" {
				m.addOutput("Share this Invite. Importing it does not start a connection; the recipient must explicitly accept it.")
			} else if msg.operation == "interactive-v3-accepted" {
				m.addOutput("Share this signed Accept with the Invite initiator. The existing Core has started its bounded checks.")
			} else {
				m.addOutput("Share this signed Candidate Update. Importing it does not authorize dialing; the recipient must approve it locally.")
			}
			m.lastInvitationToken = msg.token
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
		}
		if msg.operation == "candidate-update" {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Signed candidate update created · sequence %d · session %s", msg.session.CandidateSequence, msg.session.ID)))
			m.addOutput(warningStyle.Render("Deliver this update through the existing out-of-band channel; the original Invite/Accept transcript is unchanged."))
			m.lastInvitationToken = msg.token
			return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
		}
		if msg.operation == "accept" {
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Invite accepted · %s · %d signed candidates · session %s · candidate available for up to %s", shortID(peer.ID(msg.session.PeerID)), msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt), remainingDuration(msg.session.CandidateFreshUntil))))
			m.addOutput(warningStyle.Render("No network request was made. Send this Accept to the Invite initiator."))
		} else if msg.operation == "confirm" {
			m.lastInvitationToken = msg.token
			m.addOutput(connectedStyle.Render("Confirm created; initiator checks are starting in the background."))
			m.addOutput(warningStyle.Render("Deliver this Confirm to the responder. They must review it and explicitly approve connect-session."))
			return m, tea.Batch(copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token), m.interactiveSessionStartCommand(msg.session.ID))
		} else {
			m.addOutput(fmt.Sprintf("Fresh Invite created · %d current candidate(s) · session %s · candidate available for up to %s", msg.session.CandidateCount, remainingDuration(msg.session.ExpiresAt), remainingDuration(msg.session.CandidateFreshUntil)))
		}
		m.lastInvitationToken = msg.token
		return m, copyInvitationClipboardCmd(m.ctx, m.clipboard, msg.token)
	case externalSTUNResultMsg:
		if msg.err != nil {
			m.addOutput(errorStyle.Render("External STUN failed: " + msg.err.Error()))
		} else {
			m.refresh()
			count := len(m.status.ExternalSTUN.Observations)
			m.addOutput(connectedStyle.Render(fmt.Sprintf("External STUN completed · %d observed-unverified QUIC endpoint(s)", count)))
		}
		return m, nil
	case roleResultMsg:
		m.rolePending = false
		if msg.err != nil {
			m.addOutput(errorStyle.Render(roleLabel(msg.role) + " role change failed: " + msg.err.Error()))
		} else {
			if msg.role == "relay" && msg.mode != "" {
				m.settings.RelayMode = msg.mode
				m.settings.Relay = msg.mode == "enabled"
			} else if msg.role == "stun" && msg.mode != "" {
				m.settings.STUNMode = msg.mode
			} else if msg.role == "bootstrap" {
				m.settings.Bootstrap = msg.enabled
			} else if msg.role == "external-stun" && msg.externalPolicy != nil {
				m.settings.ExternalSTUNMode = msg.externalPolicy.Mode
				m.settings.ExternalSTUNAllowRussian = msg.externalPolicy.AllowRussian
				m.settings.ExternalSTUNDenyRussian = msg.externalPolicy.DenyRussian
				m.settings.ExternalSTUNProviders = slices.Clone(msg.externalPolicy.CustomServers)
			}
			if m.settings.Profile != "" {
				if err := config.SaveLastRun(m.settings); err != nil {
					m.addOutput(warningStyle.Render("Role changed for this session, but profile settings could not be saved: " + err.Error()))
				}
			}
			m.addOutput(connectedStyle.Render(roleLabel(msg.role) + " role updated."))
			m.refresh()
		}
		return m, nil
	case networkResultMsg:
		if msg.err != nil {
			m.addOutput(errorStyle.Render("Network configuration " + msg.operation + " failed: " + msg.err.Error()))
		} else {
			if msg.operation == "import" {
				m.settings = msg.settings
				m.refresh()
			}
			m.addOutput(connectedStyle.Render(fmt.Sprintf("Network configuration %s: %d entry point(s) · %s", msg.operation, msg.count, msg.path)))
		}
		return m, nil
	}
	return m, nil
}

func (m model) View() tea.View {
	if m.width <= 0 {
		m.width = 100
	}
	if m.height <= 0 {
		m.height = 30
	}
	width := max(16, m.width-2)
	lines := make([]string, 0, m.height)
	lines = append(lines, m.renderHeader(width)...)
	lines = append(lines, m.renderTabs(width)...)
	switch {
	case m.showHelp:
		lines = append(lines, m.renderHelp(width)...)
	case m.pendingInvite != nil:
		lines = append(lines, m.renderAdvancedInviteReview(width)...)
	case m.pendingInteractiveConfirm != nil:
		lines = append(lines, m.renderInteractiveConfirmReview(width)...)
	case m.pendingInvitationReview != nil:
		lines = append(lines, m.renderInteractiveV3PendingReview(width)...)
	case m.showClipboardActions:
		lines = append(lines, m.renderClipboardActions(width)...)
	case m.showInvitationToken:
		lines = append(lines, m.renderInvitationToken(width)...)
	case m.detailPeer != "":
		lines = append(lines, visibleDetail(m.renderPeerDetails(width, m.detailPeer), m.detailScroll, max(1, m.height-10))...)
	case m.detailRoute != "":
		lines = append(lines, visibleDetail(m.renderRouteDetails(width, m.detailRoute), m.detailScroll, max(1, m.height-10))...)
	default:
		switch m.activeTab {
		case tabOverview:
			overview := m.renderOverview(width)
			overview = append(overview, m.renderAllOutput(width)...)
			lines = append(lines, visibleDetail(overview, m.overviewScroll, max(1, m.height-9))...)
		case tabPeers:
			lines = append(lines, m.renderPeerTable(width)...)
		case tabChat:
			lines = append(lines, m.renderChat(width)...)
		case tabRoutes:
			lines = append(lines, m.renderRoutes(width)...)
		case tabDHT:
			lines = append(lines, m.renderDHT(width)...)
		case tabEvents:
			lines = append(lines, m.renderEventList(width)...)
		case tabTopology:
			lines = append(lines, m.renderTopology(width)...)
		case tabSettings:
			lines = append(lines, visibleDetail(m.renderSettings(width), m.settingsScroll, max(1, m.height-10))...)
		case tabConnectivityLab:
			lines = append(lines, visibleDetail(m.renderConnectivityLab(width), 0, max(1, m.height-9))...)
		}
	}
	if !m.showInvitationToken && m.activeTab != tabOverview && m.activeTab != tabChat {
		lines = append(lines, m.renderOutput(width)...)
	}
	if m.commandMode && !m.showInvitationToken && !m.showClipboardActions {
		lines = append(lines, inputStyle.Width(width).Render(m.renderInput(width)))
	}
	lines = append(lines, m.renderFooter(width))
	content := trimView(strings.Join(lines, "\n"), m.height)
	viewLines := strings.Split(content, "\n")
	for i := range viewLines {
		if lipgloss.Width(viewLines[i]) > width {
			viewLines[i] = truncateStyled(viewLines[i], width)
		}
	}
	content = strings.Join(viewLines, "\n")
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

func (m *model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.Key()
	if m.restartPrompt {
		switch {
		case key.Code == tea.KeyEscape || strings.EqualFold(topologyKeyText(key), "n"):
			m.settings = m.restartPrevious
			m.restartPrompt = false
			m.addOutput("Restart cancelled; the running Core was not changed.")
		case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn || strings.EqualFold(topologyKeyText(key), "y"):
			if err := config.SaveLastRun(m.settings); err != nil {
				m.settings = m.restartPrevious
				m.restartPrompt = false
				m.addOutput(errorStyle.Render("Could not save profile settings; Core was not restarted: " + err.Error()))
				return *m, nil
			}
			m.restartPrompt = false
			m.restartCore = true
			return *m, tea.Quit
		}
		return *m, nil
	}
	if m.showClipboardActions {
		switch strings.ToLower(topologyKeyText(key)) {
		case "c":
			value, invitation := m.clipboardActionValue, m.clipboardActionInvitation
			m.showClipboardActions = false
			if invitation {
				return *m, copyInvitationClipboardCmd(m.ctx, m.clipboard, value)
			}
			return *m, copyClipboardCmd(m.ctx, m.clipboard, value)
		case "o":
			if err := validateOSC52Payload(m.clipboardActionValue); err != nil {
				m.addOutput(errorStyle.Render("OSC 52 is unavailable for this value: " + err.Error()))
				return *m, nil
			}
			value, invitation := m.clipboardActionValue, m.clipboardActionInvitation
			m.showClipboardActions = false
			if invitation {
				m.addOutput(warningStyle.Render("OSC 52 request queued. The terminal cannot confirm clipboard contents; paste to verify. If it fails, export the invitation to a file."))
			} else {
				m.addOutput(warningStyle.Render("OSC 52 request queued. The terminal cannot confirm clipboard contents; paste to verify."))
			}
			return *m, tea.SetClipboard(value)
		case "f":
			if m.clipboardActionInvitation && m.lastInvitationToken != "" {
				m.showClipboardActions = false
				m.commandMode = true
				m.input.Set("invite export latest ")
				m.addOutput("Enter a new destination path. Existing files will not be overwritten.")
				return *m, nil
			}
		case "v":
			if m.clipboardActionInvitation {
				m.showClipboardActions = false
				m.showInvitationToken = true
				m.invitationTokenOffset = 0
				return *m, nil
			}
		case "escape":
			m.showClipboardActions = false
			return *m, nil
		}
		if key.Code == tea.KeyEscape {
			m.showClipboardActions = false
		}
		return *m, nil
	}
	if m.showInvitationToken {
		switch key.Code {
		case tea.KeyEscape, tea.KeyEnter:
			m.showInvitationToken = false
			m.invitationTokenOffset = 0
		case tea.KeyUp:
			m.invitationTokenOffset = max(0, m.invitationTokenOffset-1)
		case tea.KeyDown:
			m.invitationTokenOffset = min(m.invitationTokenOffset+1, m.invitationTokenMaxOffset())
		case tea.KeyPgUp:
			m.invitationTokenOffset = max(0, m.invitationTokenOffset-m.invitationTokenPageSize())
		case tea.KeyPgDown:
			m.invitationTokenOffset = min(m.invitationTokenOffset+m.invitationTokenPageSize(), m.invitationTokenMaxOffset())
		}
		if strings.EqualFold(topologyKeyText(key), "y") {
			m.showInvitationToken = false
			m.openClipboardActions(m.lastInvitationToken, true)
		} else if strings.EqualFold(topologyKeyText(key), "f") {
			m.showInvitationToken = false
			m.commandMode = true
			m.input.Set("invite export latest ")
			m.addOutput("Enter a new destination path. Existing files will not be overwritten.")
		}
		return *m, nil
	}
	if m.pendingInvite != nil {
		if key.Code == tea.KeyEscape || strings.EqualFold(topologyKeyText(key), "n") {
			m.pendingInvite = nil
			m.addOutput("Advanced Invite import cancelled.")
			return *m, nil
		}
		if key.Code == tea.KeyEnter || key.Code == tea.KeyReturn || strings.EqualFold(topologyKeyText(key), "y") {
			value := *m.pendingInvite
			m.pendingInvite = nil
			return *m, m.advancedInviteConnectCmd(value)
		}
		return *m, nil
	}
	if m.pendingInteractiveConfirm != nil {
		if key.Code == tea.KeyEscape || strings.EqualFold(topologyKeyText(key), "n") {
			m.addOutput("Interactive connection cancelled; no network attempt was started.")
			m.pendingInteractiveConfirm = nil
			return *m, nil
		}
		if key.Code == tea.KeyEnter || key.Code == tea.KeyReturn || strings.EqualFold(topologyKeyText(key), "y") {
			raw := m.pendingInteractiveConfirm.raw
			m.pendingInteractiveConfirm = nil
			m.addOutput("Starting the bounded direct candidate checks. Existing Relay connections are preserved.")
			return *m, m.interactiveConnectCommand(raw)
		}
		return *m, nil
	}
	if m.pendingInvitationReview != nil {
		if key.Code == tea.KeyEscape || strings.EqualFold(topologyKeyText(key), "n") {
			action := *m.pendingInvitationReview
			m.pendingInvitationReview = nil
			if action.kind == "invite" || action.kind == "identity" {
				if canceller, ok := m.core.(interface{ CancelInteractiveSession(string) bool }); ok {
					canceller.CancelInteractiveSession(action.session.ID)
				}
				m.addOutput("Interactive Invite action declined; no new connection was authorized.")
			} else if action.kind == "legacy-v1-invite" || action.kind == "legacy-v2-invite" || action.kind == "v4-invite" || action.kind == "v4-accept" || action.kind == "v5-invite" || action.kind == "v5-accept" || action.kind == "v6-invite" || action.kind == "v6-accept" || action.kind == "v7-invite" || action.kind == "v7-accept" {
				m.addOutput("Interactive Invite declined; no signed Accept was created.")
			} else if action.kind == "legacy-v2-candidate-update" {
				m.addOutput("Candidate Update left pending; no new candidates were applied or dialed.")
			} else {
				m.addOutput("Candidate Update left pending; no new candidates were authorized for dialing.")
			}
			return *m, nil
		}
		if key.Code == tea.KeyEnter || key.Code == tea.KeyReturn || strings.EqualFold(topologyKeyText(key), "y") {
			action := *m.pendingInvitationReview
			m.pendingInvitationReview = nil
			switch action.kind {
			case "v6-invite":
				return *m, m.interactiveV6AcceptCommand(action.raw, action.session.PeerID)
			case "v6-accept":
				return *m, m.interactiveV6ConnectCommand(action.raw, action.session.PeerID)
			case "v7-invite", "v7-accept":
				return *m, m.interactiveV7ProcessCommand(action.raw, action.session.PeerID)
			case "v5-invite":
				return *m, m.interactiveV5AcceptCommand(action.raw, action.session.PeerID)
			case "v5-accept":
				return *m, m.interactiveV5ConnectCommand(action.raw, action.session.PeerID)
			case "invite":
				return *m, m.interactiveV3AcceptCommand(action.session.ID)
			case "v4-invite":
				return *m, m.interactiveV4AcceptCommand(action.raw, action.session.PeerID)
			case "v4-accept":
				return *m, m.interactiveV4ConnectCommand(action.raw, action.session.PeerID)
			case "legacy-v1-invite", "legacy-v2-invite":
				m.input.Set("accept " + action.raw)
				return *m, m.submit()
			case "legacy-v2-candidate-update":
				m.input.Set("session update " + action.raw)
				return *m, m.submit()
			case "identity":
				return *m, m.interactiveV3ConfirmResponderCommand(action.session.ID, action.session.PeerID)
			case "update":
				return *m, m.interactiveV3ApproveUpdateCommand(action.session.ID)
			}
		}
		return *m, nil
	}
	if m.showHelp {
		if key.Code == tea.KeyEscape || key.Code == tea.KeyEnter || topologyKeyText(key) == "?" {
			m.showHelp = false
		}
		return *m, nil
	}
	if m.detailPeer != "" || m.detailRoute != "" {
		if key.Code == tea.KeyEscape {
			m.detailPeer = ""
			m.detailRoute = ""
			m.detailScroll = 0
			return *m, nil
		}
		switch key.Code {
		case tea.KeyUp:
			m.detailScroll = max(0, m.detailScroll-1)
		case tea.KeyDown:
			m.detailScroll++
		case tea.KeyPgUp:
			m.detailScroll = max(0, m.detailScroll-m.pageSize())
		case tea.KeyPgDown:
			m.detailScroll += m.pageSize()
		}
		if m.detailPeer != "" {
			return m.handlePeerAction(key, m.detailPeer)
		}
		return *m, nil
	}
	if m.commandMode {
		if clipboardPasteKey(key) {
			m.pasteRequestID++
			return *m, pasteClipboardCmd(m.ctx, m.clipboard, m.pasteRequestID)
		}
		switch {
		case key.Code == tea.KeyEscape:
			m.commandMode = false
			m.labExportPrompt = false
			m.pasteRequestID++
			m.input.Set("")
		case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
			if m.labExportPrompt {
				path := strings.TrimSpace(m.input.String())
				m.commandMode = false
				m.labExportPrompt = false
				m.pasteRequestID++
				return *m, m.exportConnectivityLab(path)
			}
			cmd := m.submit()
			m.commandMode = false
			m.pasteRequestID++
			return *m, cmd
		default:
			m.input.Key(key)
		}
		return *m, nil
	}
	if m.activeTab == tabChat {
		return m.handleChatKey(key)
	}
	if m.activeTab == tabConnectivityLab {
		if handled, cmd := m.handleConnectivityLabKey(key); handled {
			return *m, cmd
		}
	}
	switch {
	case key.Mod.Contains(tea.ModCtrl) && (key.Code == 'c' || key.Code == 'd'):
		return *m, tea.Quit
	case key.Code == tea.KeyEscape:
		if m.activeTab == tabTopology && m.topologyDetails {
			m.topologyDetails = false
		} else {
			m.focusTabs = false
		}
	case key.Code == tea.KeyTab:
		m.focusTabs = !m.focusTabs
	case key.Code == tea.KeyLeft:
		m.setTab(m.activeTab - 1)
		return *m, m.topologyTickCmd()
	case key.Code == tea.KeyRight:
		m.setTab(m.activeTab + 1)
		return *m, m.topologyTickCmd()
	case key.Code == tea.KeyUp:
		if key.Mod.Contains(tea.ModShift) {
			m.focusTabs = true
		} else if m.activeTab == tabOverview && m.status.Mode != "bootstrap" {
			m.scrollOverview(-1)
		} else {
			m.moveSelection(-1)
		}
		if m.activeTab == tabTopology {
			return *m, m.topologyTickCmd()
		}
	case key.Code == tea.KeyDown:
		if key.Mod.Contains(tea.ModShift) {
			m.focusTabs = false
		} else if m.activeTab == tabOverview && m.status.Mode != "bootstrap" {
			m.scrollOverview(1)
		} else {
			m.moveSelection(1)
		}
		if m.activeTab == tabTopology {
			return *m, m.topologyTickCmd()
		}
	case key.Code == tea.KeyPgUp:
		if m.activeTab == tabOverview {
			m.scrollOverview(-m.pageSize())
		} else if m.activeTab == tabSettings && m.settingsDetails {
			m.settingsScroll = max(0, m.settingsScroll-m.pageSize())
		} else {
			m.moveSelection(-m.pageSize())
		}
	case key.Code == tea.KeyPgDown:
		if m.activeTab == tabOverview {
			m.scrollOverview(m.pageSize())
		} else if m.activeTab == tabSettings && m.settingsDetails {
			m.settingsScroll += m.pageSize()
		} else {
			m.moveSelection(m.pageSize())
		}
	case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
		if m.activeTab == tabTopology {
			m.topologyDetails = !m.topologyDetails
		} else if m.activeTab == tabPeers && m.selectedPeer != "" {
			m.detailPeer = m.selectedPeer
			m.detailScroll = 0
		} else if m.activeTab == tabRoutes && m.selectedRoute != "" {
			m.detailRoute = m.selectedRoute
			m.detailScroll = 0
		} else if m.activeTab == tabDHT && m.selectedDHT != "" {
			m.detailPeer = m.selectedDHT
			m.detailScroll = 0
		} else if m.activeTab == tabSettings {
			return *m, m.toggleSelectedRole()
		}
	case topologyKeyText(key) == "?":
		m.showHelp = true
	case m.activeTab == tabSettings && strings.EqualFold(topologyKeyText(key), "d"):
		m.settingsDetails = !m.settingsDetails
		m.settingsScroll = 0
	case topologyKeyText(key) == ":":
		m.commandMode = true
		m.pasteRequestID++
		m.input.Set("")
	case strings.EqualFold(topologyKeyText(key), "p"):
		if (m.activeTab == tabPeers || m.activeTab == tabTopology) && m.selectedPeer != "" {
			if m.activeTab == tabTopology {
				if id := m.topologyActionPeer(); id != "" {
					m.addOutput("Pinging " + id.String() + "…")
					return *m, m.pingCommand(id)
				}
				return *m, nil
			}
			m.addOutput("Pinging " + m.selectedPeer.String() + "…")
			return *m, m.pingCommand(m.selectedPeer)
		}
		if m.activeTab == tabTopology {
			if id := m.topologyActionPeer(); id != "" {
				m.addOutput("Pinging " + id.String() + "…")
				return *m, m.pingCommand(id)
			}
		}
	case strings.EqualFold(topologyKeyText(key), "a"):
		return *m, m.pingAllCommand()
	case strings.EqualFold(topologyKeyText(key), "c"):
		if m.activeTab == tabTopology {
			if id := m.topologyActionPeer(); id != "" {
				return *m, m.connectCommand(id)
			}
			m.commandMode = true
			m.pasteRequestID++
			m.input.Set("connect ")
			return *m, nil
		}
		if m.activeTab == tabPeers && m.selectedPeer != "" {
			return *m, m.connectCommand(m.selectedPeer)
		}
	case m.activeTab == tabTopology && (topologyKeyText(key) == "+" || topologyKeyText(key) == "="):
		m.topologyZoom = min(3, m.topologyZoom+1)
		m.updateTopologyLayout(time.Now())
		return *m, m.topologyTickCmd()
	case m.activeTab == tabTopology && topologyKeyText(key) == "-":
		m.topologyZoom = max(-3, m.topologyZoom-1)
		m.updateTopologyLayout(time.Now())
		return *m, m.topologyTickCmd()
	case m.activeTab == tabTopology && topologyKeyText(key) == "0":
		m.topologyZoom = 0
		m.updateTopologyLayout(time.Now())
		return *m, m.topologyTickCmd()
	case m.activeTab == tabTopology && strings.EqualFold(topologyKeyText(key), "v"):
		m.topologyAnimations = !m.topologyAnimations
		return *m, m.topologyTickCmd()
	case m.activeTab == tabTopology && strings.EqualFold(topologyKeyText(key), "h"):
		m.topologyShowHistory = !m.topologyShowHistory
		m.ensureTopologySelection()
		m.updateTopologyLayout(time.Now())
		return *m, m.topologyTickCmd()
	case m.activeTab == tabTopology && (key.Code == tea.KeySpace || key.Code == ' ' || topologyKeyText(key) == " "):
		if m.topologyPaused {
			if !m.topologyPauseStarted.IsZero() {
				pausedFor := time.Since(m.topologyPauseStarted)
				m.topologyEpoch = m.topologyEpoch.Add(pausedFor)
				for id, transition := range m.topologyTransitions {
					transition.started = transition.started.Add(pausedFor)
					m.topologyTransitions[id] = transition
				}
				for id, transition := range m.topologyPositionTransitions {
					transition.started = transition.started.Add(pausedFor)
					m.topologyPositionTransitions[id] = transition
				}
			}
			m.topologyPauseStarted = time.Time{}
			m.topologyPaused = false
		} else {
			m.topologyPauseStarted = time.Now()
			m.topologyPaused = true
		}
		return *m, m.topologyTickCmd()
	case strings.EqualFold(topologyKeyText(key), "y"):
		if m.activeTab == tabTopology {
			link, err := m.topologyConnectLink(m.selectedTopology)
			if err != nil {
				if m.selectedTopology == m.status.PeerID {
					m.addOutput(warningStyle.Render("Invite Actions need a confirmed local endpoint. Enter a public IP and available TCP/QUIC ports here to create an Unverified link."))
					m.commandMode = true
					m.pasteRequestID++
					m.input.Set("invite ")
					return *m, nil
				}
				m.addOutput(errorStyle.Render("Cannot create connect link: " + err.Error()))
				return *m, nil
			}
			m.lastInvitationToken = link
			m.addOutput("PRNL Connect link prepared; choose Copy, Export, or View.")
			m.openClipboardActions(link, true)
			return *m, nil
		}
		if m.activeTab == tabOverview && m.status.Mode == "bootstrap" && len(m.status.ListenAddresses) > 0 {
			address := m.status.ListenAddresses[clamp(m.selectedAddress, 0, len(m.status.ListenAddresses)-1)]
			m.addOutput("Copying selected address…")
			return *m, copyClipboardCmd(m.ctx, m.clipboard, address)
		}
		if m.activeTab == tabOverview && m.status.Relay.Diagnostic && m.status.Relay.ForcedAddress != "" {
			m.addOutput("Copying diagnostic relay path…")
			return *m, copyClipboardCmd(m.ctx, m.clipboard, m.status.Relay.ForcedAddress)
		}
		if m.lastInvitationToken != "" {
			m.openClipboardActions(m.lastInvitationToken, true)
		}
	case strings.EqualFold(topologyKeyText(key), "m"):
		m.returnToMenu = true
		return *m, tea.Quit
	case strings.EqualFold(topologyKeyText(key), "q"):
		return *m, tea.Quit
	}
	return *m, nil
}

func (m *model) handlePeerAction(key tea.Key, id peer.ID) (tea.Model, tea.Cmd) {
	switch {
	case strings.EqualFold(topologyKeyText(key), "p"):
		return *m, m.pingCommand(id)
	case strings.EqualFold(topologyKeyText(key), "c"):
		return *m, m.connectCommand(id)
	case strings.EqualFold(topologyKeyText(key), "y"):
		if info, ok := m.peers[id]; ok {
			address := preferredPeerAddress(info)
			if address != "address unavailable" {
				return *m, copyClipboardCmd(m.ctx, m.clipboard, address)
			}
		}
	}
	return *m, nil
}

func (m *model) handleChatKey(key tea.Key) (tea.Model, tea.Cmd) {
	if m.chatComposer {
		if clipboardPasteKey(key) {
			m.pasteRequestID++
			return *m, pasteClipboardCmd(m.ctx, m.clipboard, m.pasteRequestID)
		}
		switch {
		case key.Code == tea.KeyEscape:
			m.chatComposer = false
			m.chatInput.Set("")
			m.pasteRequestID++
			m.chatNotice = "Message composition cancelled"
		case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
			if m.chatPending {
				return *m, nil
			}
			payload := m.chatInput.String()
			if payload == "" {
				m.chatNotice = "Enter a message first"
				return *m, nil
			}
			if m.chat == nil || m.selectedChatPeer == "" {
				m.chatNotice = "Chat Protocol is unavailable"
				return *m, nil
			}
			id := m.selectedChatPeer
			m.chatInput.Set("")
			m.chatComposer = false
			m.chatPending = true
			m.chatNotice = "Sending · waiting for application ACK"
			return *m, m.sendChatCommand(id, payload)
		default:
			previous := m.chatInput.String()
			m.chatInput.Key(key)
			if len(m.chatInput.String()) > p2pchat.MaxPayloadBytes {
				m.chatInput.Set(previous)
				m.chatNotice = fmt.Sprintf("Message limit is %d UTF-8 bytes", p2pchat.MaxPayloadBytes)
			}
		}
		return *m, nil
	}
	switch {
	case key.Mod.Contains(tea.ModCtrl) && (key.Code == 'c' || key.Code == 'd'):
		return *m, tea.Quit
	case key.Code == tea.KeyEscape:
		if m.chatDialogOpen {
			m.chatDialogOpen = false
			m.chatNotice = ""
		} else {
			m.focusTabs = false
		}
	case key.Code == tea.KeyLeft:
		m.setTab(m.activeTab - 1)
		return *m, m.topologyTickCmd()
	case key.Code == tea.KeyRight:
		m.setTab(m.activeTab + 1)
		return *m, m.topologyTickCmd()
	case key.Code == tea.KeyTab:
		m.focusTabs = !m.focusTabs
	case key.Code == tea.KeyUp:
		m.moveSelection(-1)
	case key.Code == tea.KeyDown:
		m.moveSelection(1)
	case key.Code == tea.KeyEnter || key.Code == tea.KeyReturn:
		if m.chat == nil {
			m.chatNotice = "Chat Protocol is unavailable"
			return *m, nil
		}
		if m.selectedChatPeer == "" {
			m.chatNotice = "Select a participant first"
			return *m, nil
		}
		if !m.chatDialogOpen {
			m.chatDialogOpen = true
			m.chat.MarkChatRead(m.selectedChatPeer)
			m.chatNotice = "Conversation opened · messages are memory-only"
		} else {
			m.chatComposer = true
			m.chatInput.Set("")
			m.chatNotice = ""
		}
	case topologyKeyText(key) == "?":
		m.showHelp = true
	case topologyKeyText(key) == ":":
		m.commandMode = true
		m.pasteRequestID++
		m.input.Set("")
	case strings.EqualFold(topologyKeyText(key), "q"):
		return *m, tea.Quit
	case strings.EqualFold(topologyKeyText(key), "m"):
		m.returnToMenu = true
		return *m, tea.Quit
	default:
		// Chat owns printable keys on this tab; global network shortcuts must not
		// turn letters in a future composer or peer selection into actions.
	}
	return *m, nil
}

func (m *model) insertChatInput(value string) {
	previous := m.chatInput.String()
	m.chatInput.Insert(value)
	if len(m.chatInput.String()) > p2pchat.MaxPayloadBytes {
		m.chatInput.Set(previous)
		m.chatNotice = fmt.Sprintf("Message limit is %d UTF-8 bytes", p2pchat.MaxPayloadBytes)
	}
}

func (m *model) insertCommandPaste(value string) {
	normalized, err := normalizeInvitationCommandText(value)
	if err != nil {
		m.addOutput(errorStyle.Render("Paste rejected: " + err.Error()))
		return
	}
	m.input.Insert(normalized)
}

func normalizeInvitationCommandText(raw string) (string, error) {
	if len(raw) > invite.InvitationTextMaxBytes+256 {
		return "", fmt.Errorf("command paste exceeds the %d-byte limit", invite.InvitationTextMaxBytes+256)
	}
	schemeCount := strings.Count(raw, "prnlconnect://")
	if schemeCount == 0 {
		if strings.ContainsAny(raw, "\r\n") {
			return "", fmt.Errorf("command input must be one line; multiline commands are not executed")
		}
		return raw, nil
	}
	if schemeCount != 1 {
		return "", fmt.Errorf("paste exactly one invitation token at a time")
	}
	if !strings.ContainsAny(raw, "\r\n") {
		return raw, nil
	}
	marker := strings.Index(raw, "prnlconnect://")
	prefix := raw[:marker]
	if strings.ContainsAny(prefix, "\r\n") {
		return "", fmt.Errorf("only formatting line breaks inside one invitation URI can be removed")
	}
	token, err := invite.NormalizeInvitationText(raw[marker:])
	if err != nil {
		return "", err
	}
	return prefix + token, nil
}

func validateInvitationURI(value string) (string, error) {
	if value == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, " \t\r\n") {
		return "", fmt.Errorf("invitation URI must be one complete value without whitespace; signed contents are never normalized")
	}
	maxBytes := invite.InteractiveSessionMaxBytes
	if strings.HasPrefix(value, invite.InteractiveV6URIPath) {
		maxBytes = invite.InteractiveV6MaxBytes
	}
	if len(value) > maxBytes {
		return "", fmt.Errorf("invitation URI exceeds the %d-byte input limit; import it from a file", maxBytes)
	}
	return invitationCommandForToken(value)
}

func (m *model) importInvitationURI(value string) tea.Cmd {
	if _, err := validateInvitationURI(value); err != nil {
		m.addOutput(errorStyle.Render("Invitation import failed: " + err.Error()))
		return nil
	}
	// File and URI import share the universal connect dispatcher so that the
	// same peer review and consent panels apply to every supported format.
	m.input.Set("connect " + value)
	return m.submit()
}

func (m *model) sendChatCommand(id peer.ID, payload string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		defer cancel()
		message, err := m.chat.SendChat(ctx, id, payload)
		return chatSendResultMsg{message: message, err: err}
	}
}

func (m model) chatPeerIDs() []peer.ID {
	ids := append([]peer.ID(nil), m.peerIDs...)
	seen := make(map[peer.ID]struct{}, len(ids))
	for _, id := range ids {
		seen[id] = struct{}{}
	}
	if m.chat != nil {
		for _, item := range m.chat.ChatConversations() {
			id, err := peer.Decode(item.PeerID)
			if err != nil {
				continue
			}
			if _, ok := seen[id]; !ok {
				ids = append(ids, id)
				seen[id] = struct{}{}
			}
		}
	}
	return ids
}

func (m model) renderChat(width int) []string {
	lines := []string{headingStyle.Render("P2P CHAT"), mutedStyle.Render("One-to-one · authenticated libp2p stream · history stays in memory")}
	if m.chat == nil {
		return append(lines, warningStyle.Render("Chat Protocol is unavailable in this Core"))
	}
	ids := m.chatPeerIDs()
	if len(ids) == 0 {
		return append(lines, "No known participants yet. Connect to a peer to start a conversation.")
	}
	index := 0
	for i, id := range ids {
		if id == m.selectedChatPeer {
			index = i
			break
		}
	}
	listCount := min(len(ids), max(1, min(5, (m.height-15)/3)))
	start := clamp(index-listCount/2, 0, max(0, len(ids)-listCount))
	lines = append(lines, headingStyle.Render("PARTICIPANTS"))
	conversations := make(map[peer.ID]p2pchat.Conversation)
	for _, item := range m.chat.ChatConversations() {
		if id, err := peer.Decode(item.PeerID); err == nil {
			conversations[id] = item
		}
	}
	for _, id := range ids[start:min(len(ids), start+listCount)] {
		state := "offline"
		if info, ok := m.peers[id]; ok && info.Connected {
			state = info.ConnectionType
			if state == "" {
				state = "connected"
			}
		}
		badge := ""
		if item, ok := conversations[id]; ok && item.Unread > 0 {
			badge = warningStyle.Render(fmt.Sprintf(" · %d unread", item.Unread))
		}
		row := fmt.Sprintf("#%02d  %s  ·  %s%s", m.peerNums[id], shortID(id), state, badge)
		if id == m.selectedChatPeer {
			row = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + row)
		} else {
			row = "  " + row
		}
		lines = append(lines, truncateStyled(row, width))
	}
	if m.selectedChatPeer == "" {
		return append(lines, mutedStyle.Render("↑/↓ choose a peer · Enter open conversation"))
	}
	status := "offline"
	if info, ok := m.peers[m.selectedChatPeer]; ok && info.Connected {
		status = info.ConnectionType
		if status == "" {
			status = "connected"
		}
	}
	lines = append(lines, "", headingStyle.Render("CONVERSATION · "+shortID(m.selectedChatPeer))+mutedStyle.Render(" · "+status))
	history := m.chat.ChatHistory(m.selectedChatPeer)
	maxHistoryRows := max(1, m.height-listCount-12)
	var messageLines []string
	for _, item := range history {
		who := "Peer"
		if item.Direction == "outgoing" {
			who = "You"
		}
		stamp := item.Timestamp.Local().Format("15:04")
		statusText := item.Status
		if statusText == "received" {
			statusText = "received"
		}
		label := mutedStyle.Render(fmt.Sprintf("%s · %s · %s", who, stamp, statusText))
		messageLines = append(messageLines, label)
		for _, part := range wrapText(p2pchat.SanitizeDisplay(item.Payload), max(1, width-4)) {
			messageLines = append(messageLines, "  "+colorTextStyle.Render(part))
		}
	}
	if len(messageLines) > maxHistoryRows {
		messageLines = messageLines[len(messageLines)-maxHistoryRows:]
	}
	if len(messageLines) == 0 {
		lines = append(lines, mutedStyle.Render("No messages yet."))
	} else {
		lines = append(lines, messageLines...)
	}
	if m.chatNotice != "" {
		if strings.HasPrefix(m.chatNotice, "Failed") || strings.Contains(m.chatNotice, "failed") {
			lines = append(lines, errorStyle.Render(m.chatNotice))
		} else {
			lines = append(lines, mutedStyle.Render(m.chatNotice))
		}
	}
	if m.chatPending {
		lines = append(lines, warningStyle.Render("Sending…"))
	}
	if m.chatComposer {
		lines = append(lines, activeFieldStyle.Width(max(1, width-2)).Render(m.chatInput.View(max(1, width-6))))
	}
	return lines
}

func (m model) pageSize() int { return max(1, m.height-12) }

func (m *model) scrollOverview(delta int) {
	width := max(16, m.width-2)
	lines := append(m.renderOverview(width), m.renderAllOutput(width)...)
	visibleRows := max(1, m.height-9)
	maxScroll := max(0, len(lines)-visibleRows)
	m.overviewScroll = clamp(m.overviewScroll+delta, 0, maxScroll)
}

func (m *model) setTab(next tab) {
	if next < 0 {
		next = tabCount - 1
	}
	if next >= tabCount {
		next = 0
	}
	m.activeTab = next
	if next != tabTopology {
		m.topologyDetails = false
	}
	m.focusTabs = false
	m.overviewScroll = 0
}

func (m *model) moveSelection(delta int) {
	switch m.activeTab {
	case tabOverview:
		if m.status.Mode == "bootstrap" && len(m.status.ListenAddresses) > 0 {
			m.selectedAddress = clamp(m.selectedAddress+delta, 0, len(m.status.ListenAddresses)-1)
			m.selectedAddressValue = m.status.ListenAddresses[m.selectedAddress]
		}
	case tabPeers:
		if len(m.peerIDs) == 0 {
			return
		}
		index := clamp(m.peerIndex(m.selectedPeer)+delta, 0, len(m.peerIDs)-1)
		m.selectedPeer = m.peerIDs[index]
	case tabRoutes:
		if len(m.status.Routes) == 0 {
			return
		}
		index := clamp(m.routeIndex(m.selectedRoute)+delta, 0, len(m.status.Routes)-1)
		m.selectedRoute = routeKey(m.status.Routes[index].Route)
	case tabDHT:
		if len(m.status.RoutingPeers) == 0 {
			return
		}
		index := clamp(peerIndexIn(m.status.RoutingPeers, m.selectedDHT)+delta, 0, len(m.status.RoutingPeers)-1)
		m.selectedDHT = m.status.RoutingPeers[index]
	case tabEvents:
		if len(m.events) > 0 {
			m.selectedEvent = clamp(m.selectedEvent+delta, 0, len(m.events)-1)
		}
	case tabSettings:
		m.selectedSetting = clamp(m.selectedSetting+delta, 0, 8)
	case tabConnectivityLab:
		if m.labPeerPicker {
			if len(m.peerIDs) == 0 {
				return
			}
			index := m.peerIndex(m.labSelectedPeer)
			m.labSelectedPeer = m.peerIDs[clamp(index+delta, 0, len(m.peerIDs)-1)]
		} else if len(m.labReport.Stages) > 0 {
			m.labSelectedStage = clamp(m.labSelectedStage+delta, 0, len(m.labReport.Stages)-1)
		}
	case tabTopology:
		m.moveTopologySelection(delta)
	case tabChat:
		ids := m.chatPeerIDs()
		if len(ids) == 0 {
			return
		}
		index := 0
		for i, id := range ids {
			if id == m.selectedChatPeer {
				index = i
				break
			}
		}
		m.selectedChatPeer = ids[clamp(index+delta, 0, len(ids)-1)]
		m.chatDialogOpen = false
		m.chatNotice = ""
	}
}

func (m *model) submit() tea.Cmd {
	line, normalizeErr := normalizeInvitationCommandText(m.input.String())
	m.input.Set("")
	if normalizeErr != nil {
		m.addOutput(errorStyle.Render("Command rejected: " + normalizeErr.Error()))
		return nil
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	parts := strings.Fields(line)
	command := strings.ToLower(parts[0])
	args := parts[1:]
	if command != "clear" {
		redacted := len(args) == 1 && isInvitationToken(args[0]) && (command == "connect" || command == "accept" || command == "confirm" || command == "connect-session")
		redacted = redacted || command == "session" && len(args) == 2 && (strings.EqualFold(args[0], "update") || strings.EqualFold(args[0], "connect")) && isInvitationToken(args[1])
		if command == "invite" {
			for _, arg := range args {
				if isInvitationToken(arg) {
					redacted = true
					break
				}
			}
		}
		if redacted {
			if command == "session" {
				subcommand := "update"
				if len(args) > 0 && strings.EqualFold(args[0], "connect") {
					subcommand = "connect"
				}
				m.addOutput(mutedStyle.Render("› session " + subcommand + " <invitation token redacted>"))
			} else {
				m.addOutput(mutedStyle.Render("› " + command + " <invitation token redacted>"))
			}
		} else {
			m.addOutput(mutedStyle.Render("› ") + line)
		}
	}
	switch command {
	case "help":
		if len(args) > 1 {
			m.addOutput(errorStyle.Render("Usage: help [invite|connect|session]"))
			return nil
		}
		topic := ""
		if len(args) == 1 {
			topic = strings.ToLower(args[0])
		}
		for _, helpLine := range commandHelp(topic) {
			m.addOutput(helpLine)
		}
	case "nat":
		controller, ok := m.core.(natInspectorController)
		if !ok {
			m.addOutput(errorStyle.Render("The active Core does not expose NAT Inspector controls."))
			return nil
		}
		if len(args) == 1 && strings.EqualFold(args[0], "status") {
			status := controller.NATInspectorStatus()
			addNATInspectorSummary(m, status)
			return nil
		}
		if len(args) == 1 && strings.EqualFold(args[0], "test") || len(args) == 2 && strings.EqualFold(args[0], "test") && strings.EqualFold(args[1], "full") {
			full := len(args) == 2
			if full {
				m.addOutput("Full NAT diagnostics may send bounded requests through the configured reviewed External STUN policy; no arbitrary scanning is used.")
			}
			status, err := controller.NATInspectorTest(m.ctx, full)
			if err != nil {
				m.addOutput(errorStyle.Render("NAT test failed: " + err.Error()))
				return nil
			}
			addNATInspectorSummary(m, status)
			if full {
				m.addOutput("Use `nat status` to follow progress or `nat cancel` to stop the bounded check.")
			}
			return nil
		}
		if len(args) == 1 && strings.EqualFold(args[0], "cancel") {
			if controller.CancelNATInspector() {
				m.addOutput("NAT diagnostic cancellation requested.")
			} else {
				m.addOutput("No full NAT diagnostic is running.")
			}
			return nil
		}
		if len(args) == 2 && strings.EqualFold(args[0], "record") {
			switch strings.ToLower(args[1]) {
			case "start":
				if err := controller.StartNATDiagnosticRecording(); err != nil {
					m.addOutput(errorStyle.Render("Could not start local NAT recording: " + err.Error()))
				} else {
					m.addOutput("Local sanitized NAT event recording started. It remains in memory until explicitly stopped and exported.")
				}
			case "stop":
				status := controller.StopNATDiagnosticRecording()
				m.addOutput(fmt.Sprintf("NAT event recording stopped · %d events · %d bytes · %d dropped", status.EventCount, status.ByteCount, status.DroppedEvents))
			default:
				m.addOutput(errorStyle.Render("Usage: nat record start|stop"))
			}
			return nil
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "export") {
			raw := strings.TrimSpace(line)
			if index := strings.IndexAny(raw, " \t"); index >= 0 {
				raw = strings.TrimLeft(raw[index+1:], " \t")
			} else {
				raw = ""
			}
			if index := strings.IndexAny(raw, " \t"); index >= 0 {
				raw = strings.TrimLeft(raw[index+1:], " \t")
			} else {
				raw = ""
			}
			path := strings.TrimSpace(raw)
			if len(path) >= 2 && (path[0] == '"' || path[0] == '\'') {
				if path[0] == '\'' && path[len(path)-1] == '\'' {
					path = path[1 : len(path)-1]
				} else if decoded, err := strconv.Unquote(path); err == nil {
					path = decoded
				} else {
					m.addOutput(errorStyle.Render("NAT export path quoting is invalid."))
					return nil
				}
			}
			if path == "" {
				m.addOutput(errorStyle.Render("Usage: nat export <new-file-path>"))
				return nil
			}
			m.addOutput("Privacy notice: export contains sanitized local NAT facts and opt-in pseudonymized events; no keys, Invite values, credentials, raw Peer IDs or full IP endpoints.")
			if err := controller.ExportNATDiagnostics(path, "unknown"); err != nil {
				m.addOutput(errorStyle.Render("NAT export failed: " + err.Error()))
			} else {
				m.addOutput("Sanitized NAT diagnostic bundle exported to the requested path.")
			}
			return nil
		}
		m.addOutput(errorStyle.Render("Usage: nat test [full] | nat status | nat export <path> | nat cancel | nat record start|stop"))
	case "status":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: status"))
			return nil
		}
		m.refresh()
		m.addOutput("Peer ID: " + m.status.PeerID.String())
		m.addOutput("Mode: " + m.status.Mode + " · Bootstrap: " + m.bootstrapStatus())
		m.addOutput(fmt.Sprintf("Participants: %d known · %d connected · %d DHT routes", m.participantCount(), m.connectedParticipantCount(), len(m.status.RoutingPeers)))
		m.addOutput(fmt.Sprintf("Recovery: %s · %d candidates", m.status.Recovery.State, m.status.Recovery.Candidates))
		if m.status.Recovery.LastFailureClass != "" {
			m.addOutput("Recovery reason: " + m.status.Recovery.LastFailureClass)
		}
		if m.status.Recovery.LastError != "" {
			m.addOutput("Last recovery error: " + m.status.Recovery.LastError)
		}
		for _, address := range m.status.ListenAddresses {
			m.addOutput("Listen: " + address)
		}
	case "peers":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: peers"))
			return nil
		}
		m.refresh()
		if m.participantCount() == 0 {
			m.addOutput("No participants discovered yet.")
			return nil
		}
		for _, row := range m.peerRows() {
			state := "disconnected"
			if row.info.Connected {
				state = "connected"
			}
			m.addOutput(fmt.Sprintf("%d  %s  %s  %s", row.index, shortID(row.info.PeerID), state, preferredPeerAddress(row.info)))
		}
	case "connections":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: connections"))
			return nil
		}
		m.refresh()
		connected := 0
		for _, row := range m.peerRows() {
			if !row.info.Connected {
				continue
			}
			connected++
			m.addOutput(fmt.Sprintf("%d  %s  %s", row.index, row.info.PeerID, preferredPeerAddress(row.info)))
		}
		if connected == 0 {
			m.addOutput("No active participant connections.")
		}
	case "peer":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: peer <number|peer-id>"))
			return nil
		}
		id, err := m.resolvePeer(args[0])
		if err != nil {
			m.addOutput(errorStyle.Render(err.Error()))
			return nil
		}
		info, ok := m.peers[id]
		if !ok {
			m.addOutput(errorStyle.Render("Peer is not currently known."))
			return nil
		}
		m.addOutput(fmt.Sprintf("Peer ID: %s", id))
		m.addOutput("Status: " + connectionStatus(info.Connected))
		m.addOutput("RTT: " + durationString(info.RTT))
		m.addOutput("Last activity: " + activityString(info.LastActivity))
		if len(info.AddressDetails) == 0 && len(info.Addresses) == 0 {
			m.addOutput("Known addresses: none")
		}
		if len(info.AddressDetails) > 0 {
			for _, address := range info.AddressDetails {
				m.addOutput(fmt.Sprintf("Address [%s · %s]: %s", address.Status, address.Source, address.Address))
			}
		} else {
			for _, address := range info.Addresses {
				m.addOutput("Address [unverified hint]: " + address)
			}
		}
	case "ping":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: ping <number|peer-id|all>"))
			return nil
		}
		m.refresh()
		if strings.EqualFold(args[0], "all") {
			var commands []tea.Cmd
			for _, row := range m.peerRows() {
				if row.info.Connected {
					m.addOutput("Pinging " + row.info.PeerID.String() + "…")
					commands = append(commands, m.pingCommand(row.info.PeerID))
				}
			}
			if len(commands) == 0 {
				m.addOutput("No connected participants to ping.")
			}
			return tea.Batch(commands...)
		}
		id, err := m.resolvePeer(args[0])
		if err != nil {
			m.addOutput(errorStyle.Render(err.Error()))
			return nil
		}
		m.addOutput("Pinging " + id.String() + "…")
		return m.pingCommand(id)
	case "coordinate":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: coordinate <number|peer-id>"))
			return nil
		}
		id, err := m.resolvePeer(args[0])
		if err != nil {
			m.addOutput(errorStyle.Render(err.Error()))
			return nil
		}
		if id == m.status.PeerID {
			m.addOutput(errorStyle.Render("Cannot coordinate a connection to this node."))
			return nil
		}
		m.addOutput("Requesting a bounded direct QUIC coordination attempt through connected peers…")
		return m.coordinateCommand(id)
	case "accept":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: accept <interactive-Invite-URI>"))
			return nil
		}
		if invite.InteractiveV2MessageType(args[0]) == "invite" {
			api, ok := m.core.(interactiveInviteV2Acceptor)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v2."))
				return nil
			}
			m.addOutput("Validating Interactive Invite v2 and preparing a signed Accept…")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
				defer cancel()
				token, session, err := api.AcceptInteractiveInviteV2(ctx, args[0])
				return inviteCreateResultMsg{operation: "interactive-v2-accept", token: token, session: session, err: err}
			}
		}
		api, ok := m.core.(interactiveInviteCore)
		if !ok {
			m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite."))
			return nil
		}
		m.addOutput("Refreshing local candidates and preparing Interactive Accept…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
			defer cancel()
			var token string
			var session invite.InteractiveSession
			var err error
			if contextual, ok := m.core.(interactiveInviteContextCore); ok {
				token, session, err = contextual.AcceptInteractiveInviteContext(ctx, args[0])
			} else {
				token, session, err = api.AcceptInteractiveInvite(args[0])
			}
			return inviteCreateResultMsg{operation: "accept", token: token, session: session, err: err}
		}
	case "confirm":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: confirm <interactive-Accept-URI>"))
			return nil
		}
		api, ok := m.core.(interactiveInviteCore)
		if !ok {
			m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite."))
			return nil
		}
		return func() tea.Msg {
			confirmURI, session, err := api.ConfirmInteractiveAccept(args[0])
			return inviteCreateResultMsg{operation: "confirm", token: confirmURI, session: session, err: err}
		}
	case "connect-session":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: connect-session <interactive-Confirm-URI>"))
			return nil
		}
		api, ok := m.core.(interactiveInviteCore)
		if !ok {
			m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite."))
			return nil
		}
		value, session, err := api.ReviewInteractiveConfirm(args[0])
		if err != nil {
			m.addOutput(errorStyle.Render("Interactive Confirm rejected: " + err.Error()))
			return nil
		}
		m.pendingInteractiveConfirm = &interactiveConfirmReview{raw: args[0], value: value, session: session}
		return nil
	case "session":
		if len(args) == 2 && strings.EqualFold(args[0], "status") && strings.EqualFold(args[1], "v3") {
			m.refresh()
			found := false
			for _, session := range m.status.InteractiveSessions {
				if session.ProtocolVersion != invite.InteractiveSessionV3Schema {
					continue
				}
				found = true
				m.displayInteractiveV3Session(session)
			}
			if !found {
				m.addOutput("No local Interactive Invite v3 sessions.")
			}
			return nil
		}
		if len(args) == 3 && strings.EqualFold(args[0], "cancel") && strings.EqualFold(args[1], "v3") {
			return m.interactiveV3CancelCommand(args[2])
		}
		if len(args) == 2 && strings.EqualFold(args[0], "connect") {
			if invite.InteractiveV2MessageType(args[1]) != "accept" {
				m.addOutput(errorStyle.Render("Usage: session connect <interactive-v2-Accept-URI>"))
				return nil
			}
			api, ok := m.core.(interactiveAcceptV2Importer)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v2."))
				return nil
			}
			m.addOutput("Importing the signed Interactive Invite v2 Accept and starting bounded checks…")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 70*time.Second)
				defer cancel()
				update, session, err := api.ImportInteractiveAcceptV2(ctx, args[1])
				return inviteCreateResultMsg{operation: "interactive-v2-connect", token: update, session: session, err: err}
			}
		}
		if len(args) == 2 && strings.EqualFold(args[0], "refresh") {
			api, ok := m.core.(interactiveCandidateUpdateCreator)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support signed Interactive Invite candidate refresh."))
				return nil
			}
			m.addOutput("Refreshing signed candidates for the existing Interactive Invite v2 session…")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
				defer cancel()
				token, session, err := api.RefreshInteractiveSessionV2(ctx, args[1])
				return inviteCreateResultMsg{operation: "candidate-update", token: token, session: session, err: err}
			}
		}
		if len(args) == 2 && strings.EqualFold(args[0], "update") {
			api, ok := m.core.(interactiveCandidateUpdateApplier)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite candidate updates."))
				return nil
			}
			return func() tea.Msg {
				session, err := api.ApplyInteractiveCandidateUpdateV2(args[1])
				return interactiveSessionResultMsg{session: session, err: err}
			}
		}
		if len(args) == 1 && strings.EqualFold(args[0], "status") {
			m.refresh()
			if len(m.status.InteractiveSessions) == 0 {
				m.addOutput("No local Interactive Invite sessions.")
				return nil
			}
			for _, session := range m.status.InteractiveSessions {
				line := fmt.Sprintf("%s · %s · %s · %d candidates · session %s · earliest candidate %s", session.ID, shortID(peer.ID(session.PeerID)), session.State, session.CandidateCount, remainingDuration(session.ExpiresAt), remainingDuration(session.CandidateFreshUntil))
				if session.RelayCandidateRefreshStatus != "" {
					line += " · Relay candidate " + session.RelayCandidateRefreshStatus
				}
				if session.AuthorizationState != "" {
					line += " · local authorization " + session.AuthorizationState
				}
				if session.ProofState != "" {
					line += " · proof " + session.ProofState
				}
				m.addOutput(line + sessionErrorSuffix(session.LastError))
			}
			return nil
		}
		if len(args) == 2 && strings.EqualFold(args[0], "cancel") {
			api, ok := m.core.(interactiveInviteCore)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite."))
				return nil
			}
			if api.CancelInteractiveSession(args[1]) {
				m.addOutput("Interactive session cancelled; any established connection remains open.")
			} else {
				m.addOutput(errorStyle.Render("No cancellable Interactive Invite session with that ID."))
			}
			m.refresh()
			return nil
		}
		if len(args) == 2 && strings.EqualFold(args[0], "start") {
			m.addOutput("Starting the bounded direct checks for session " + args[1] + ".")
			return m.interactiveSessionStartCommand(args[1])
		}
		if len(args) == 1 && strings.EqualFold(args[0], "refresh") {
			api, ok := m.core.(interactiveInviteCore)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite."))
				return nil
			}
			m.addOutput("Refreshing Interactive Invite candidates…")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
				defer cancel()
				var uri string
				var session invite.InteractiveSession
				var err error
				if contextual, ok := m.core.(interactiveInviteContextCore); ok {
					uri, session, err = contextual.CreateInteractiveInviteContext(ctx)
				} else {
					uri, session, err = api.CreateInteractiveInvite()
				}
				return inviteCreateResultMsg{operation: "refresh", token: uri, session: session, err: err}
			}
		}
		m.addOutput(errorStyle.Render("Usage: session status [v3] | session connect <v2-Accept> | session start <id> | session cancel [v3] <id> | session refresh [<v2-session-id>]"))
		return nil
	case "stun":
		if len(args) == 1 && strings.EqualFold(args[0], "external") {
			controller, ok := m.core.(externalSTUNController)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support external STUN."))
				return nil
			}
			if m.status.ExternalSTUN.Policy.Mode == "disabled" {
				m.addOutput(errorStyle.Render("External STUN is disabled. Enable it in Settings first."))
				return nil
			}
			m.addOutput("Sending a one-shot minimal Binding request from the shared QUIC UDP socket…")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
				defer cancel()
				return externalSTUNResultMsg{err: controller.RequestExternalSTUN(ctx)}
			}
		}
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: stun <number|peer-id> (diagnostic) | stun external"))
			return nil
		}
		id, err := m.resolvePeer(args[0])
		if err != nil {
			m.addOutput(errorStyle.Render(err.Error()))
			return nil
		}
		if !m.status.STUNDiagnostic {
			m.addOutput(errorStyle.Render("STUN diagnostic probing is disabled. Restart with -stun-diagnostic to enable this local test."))
			return nil
		}
		m.addOutput("Sending one STUN Binding request to connected peer " + id.String() + "…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
			defer cancel()
			result, err := m.core.ProbeSTUNPeer(ctx, id)
			return stunProbeResultMsg{peerID: id, result: result, err: err}
		}
	case "connect":
		if len(args) != 1 {
			m.addOutput(errorStyle.Render("Usage: connect <multiaddress-or-invitation-URI>. Run `help connect` for supported formats."))
			return nil
		}
		address := args[0]
		if strings.HasPrefix(strings.ToLower(address), config.ConnectURIScheme+"://") {
			normalized, normalizeErr := invite.NormalizeInvitationText(address)
			if normalizeErr != nil {
				m.addOutput(errorStyle.Render("Invalid connection invitation: " + normalizeErr.Error()))
				return nil
			}
			address = normalized
		}
		if kind := invite.InteractiveV7URIType(address); kind != "" {
			api, ok := m.core.(interactiveInviteV7Core)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v7."))
				return nil
			}
			switch kind {
			case "invite":
				value, parseErr := invite.ParseInteractiveInviteV7URI(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Invite v7 rejected: " + parseErr.Error()))
					return nil
				}
				peerID, parseErr := api.InteractiveV7ExpectedPeer(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Invite v7 participant identity is invalid."))
					return nil
				}
				expiresAt := time.UnixMilli(value.IssuedAtUnixMillis).Add(time.Duration(value.ParentTTLMillis) * time.Millisecond)
				state, direction := "awaiting explicit consent", "responder"
				message := "Review the full signed v7 Invite signer Peer ID. Press Y to accept; a fresh authenticated contact path will be attempted automatically when available."
				if peerID.String() != value.Core.Initiator {
					state, direction = "awaiting responder identity confirmation", "initiator"
					message = "Review the full responder Peer ID received over an authenticated contact path. Press Y to confirm; transport authentication alone does not authorize the Invite session."
				}
				m.pendingInvitationReview = &invitationReview{kind: "v7-invite", raw: address, session: invite.InteractiveSession{
					ID: value.Core.SessionID, ProtocolVersion: invite.InteractiveSessionV7Schema, PeerID: peerID.String(), Direction: direction,
					State: state, CandidateCount: len(value.Core.State.Candidates) + len(value.ICE.Candidates) + len(value.Predictions), ExpiresAt: expiresAt,
				}}
				m.addOutput(message)
				return nil
			case "accept":
				peerID, parseErr := api.InteractiveV7ExpectedPeer(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Accept v7 rejected: " + parseErr.Error()))
					return nil
				}
				sessionID, parseErr := invite.InteractiveV7MessageSessionID(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Accept v7 rejected: " + parseErr.Error()))
					return nil
				}
				m.pendingInvitationReview = &invitationReview{kind: "v7-accept", raw: address, session: invite.InteractiveSession{
					ID: sessionID, ProtocolVersion: invite.InteractiveSessionV7Schema, PeerID: peerID.String(), Direction: "initiator", State: "awaiting responder identity confirmation",
				}}
				m.addOutput("Review the full signed v7 Accept responder Peer ID. Press Y to confirm this exact participant; no checks start until candidate refresh and readiness complete.")
				return nil
			default:
				return m.interactiveV7ProcessCommand(address, "")
			}
		}
		if kind := invite.InteractiveV6URIType(address); kind != "" {
			switch kind {
			case "invite":
				value, parseErr := invite.ParseInteractiveInviteV6URI(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Invite v6 rejected: " + parseErr.Error()))
					return nil
				}
				core, parseErr := invite.ParseInteractiveInviteV5URI(value.CoreInviteURI)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Wrapped v5 Invite rejected: " + parseErr.Error()))
					return nil
				}
				predictionCount := len(value.Predictions)
				if value.Prediction != nil {
					predictionCount++
				}
				var expiresAt time.Time
				if value.Protocol == invite.InteractiveSessionV61ProtocolID {
					expiresAt, _ = invite.InteractiveV61SessionExpiry(value.Profile)
				}
				m.pendingInvitationReview = &invitationReview{kind: "v6-invite", raw: address, session: invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV6Schema, PeerID: value.Initiator, Direction: "responder", State: "awaiting explicit consent", CandidateCount: len(core.ICE.Candidates) + predictionCount, ExpiresAt: expiresAt}}
				m.addOutput("Review the full v6 Invite signer Peer ID. Any predicted endpoint remains an unverified hint; press Y to accept and start the same bounded v5 lifecycle, or Esc to decline.")
				return nil
			case "accept":
				value, parseErr := invite.ParseInteractiveAcceptV6URI(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Accept v6 rejected: " + parseErr.Error()))
					return nil
				}
				core, parseErr := invite.ParseInteractiveAcceptV5URI(value.CoreAcceptURI)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Wrapped v5 Accept rejected: " + parseErr.Error()))
					return nil
				}
				predictionCount := len(value.Predictions)
				if value.Prediction != nil {
					predictionCount++
				}
				// The Accept is not the parent Invite's issue time. The node's
				// stored v6.1 session owns the exact 30-minute deadline and will
				// reject an expired parent when identity is confirmed.
				m.pendingInvitationReview = &invitationReview{kind: "v6-accept", raw: address, session: invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV6Schema, PeerID: value.Responder, Direction: "initiator", State: "awaiting responder identity confirmation", CandidateCount: len(core.ICE.Candidates) + predictionCount}}
				m.addOutput("Review the full responder Peer ID in the signed v6 Accept. Press Y to confirm and start bounded ICE/connectivity checks, or Esc to decline.")
				return nil
			}
		}
		if kind := invite.InteractiveInviteV5URIType(address); kind != "" {
			switch kind {
			case "invite":
				value, parseErr := invite.ParseInteractiveInviteV5URI(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Invite v5 rejected: " + parseErr.Error()))
					return nil
				}
				core, parseErr := invite.ParseInteractiveInviteV4URI(value.CoreInviteURI)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Wrapped v4 Invite rejected: " + parseErr.Error()))
					return nil
				}
				m.pendingInvitationReview = &invitationReview{kind: "v5-invite", raw: address, session: invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV5Schema, PeerID: value.Initiator, Direction: "responder", State: "awaiting explicit consent", CandidateCount: len(core.State.Candidates)}}
				m.addOutput("Review the full v5 Invite signer Peer ID. Press Y to accept and start bounded ICE/connectivity checks, or Esc to decline.")
				return nil
			case "accept":
				value, parseErr := invite.ParseInteractiveAcceptV5URI(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Accept v5 rejected: " + parseErr.Error()))
					return nil
				}
				m.pendingInvitationReview = &invitationReview{kind: "v5-accept", raw: address, session: invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV5Schema, PeerID: value.Responder, Direction: "initiator", State: "awaiting responder identity confirmation", CandidateCount: len(value.ICE.Candidates), ExpiresAt: time.Now().Add(invite.InteractiveSessionV4MaxLifetime)}}
				m.addOutput("Review the full responder Peer ID in this signed v5 Accept. Press Y to confirm and connect, or Esc to decline.")
				return nil
			}
		}
		if kind := invite.InteractiveInviteV4URIType(address); kind != "" {
			switch kind {
			case "invite":
				value, parseErr := invite.ParseInteractiveInviteV4URI(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Invite v4 rejected: " + parseErr.Error()))
					return nil
				}
				m.pendingInvitationReview = &invitationReview{kind: "v4-invite", raw: address, session: invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV4Schema, PeerID: value.Initiator, Direction: "responder", State: "awaiting explicit consent", CandidateCount: len(value.State.Candidates)}}
				m.addOutput("Review the full v4 Invite signer Peer ID. Press Y to accept and start the bounded lifecycle, or Esc to decline.")
				return nil
			case "accept":
				value, parseErr := invite.ParseInteractiveAcceptV4URI(address)
				if parseErr != nil {
					m.addOutput(errorStyle.Render("Interactive Accept v4 rejected: " + parseErr.Error()))
					return nil
				}
				m.pendingInvitationReview = &invitationReview{kind: "v4-accept", raw: address, session: invite.InteractiveSession{ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV4Schema, PeerID: value.Responder, Direction: "initiator", State: "awaiting responder identity confirmation", CandidateCount: len(value.State.Candidates), ExpiresAt: time.Now().Add(invite.InteractiveSessionV4MaxLifetime)}}
				m.addOutput("Review the full responder Peer ID in this signed v4 Accept. Press Y to confirm and connect, or Esc to decline.")
				return nil
			}
		}
		if kind := invite.InteractiveInviteV3URIType(address); kind != "" {
			if kind == "invite" {
				return m.interactiveV3ImportInviteForConnect(address)
			}
			if kind == "accept" {
				return m.interactiveV3ImportAcceptForConnect(address)
			}
			if kind == "candidate-update" {
				return m.interactiveV3ImportUpdateForConnect(address)
			}
		}
		if strings.HasPrefix(address, config.ConnectURIScheme+"://session/") {
			command, err := invitationCommandForToken(address)
			if err != nil {
				m.addOutput(errorStyle.Render("Invalid connection invitation: " + err.Error()))
				return nil
			}
			switch command {
			case "invite import-v3":
				return m.interactiveV3ImportInviteForConnect(address)
			case "invite import-accept-v3":
				return m.interactiveV3ImportAcceptForConnect(address)
			case "invite update-v3 import":
				return m.interactiveV3ImportUpdateForConnect(address)
			case "session update":
				return m.reviewLegacyInteractiveCandidateUpdateForConnect(address)
			case "accept":
				return m.reviewLegacyInteractiveInviteForConnect(address)
			default:
				m.input.Set(command + " " + address)
				return m.submit()
			}
		}
		target, err := config.ParseConnectTarget(address)
		if err != nil {
			m.addOutput(errorStyle.Render("Invalid connection invitation: " + err.Error()))
			return nil
		}
		if target.PeerID == m.status.PeerID {
			m.addOutput(errorStyle.Render("Cannot connect to this node's own Peer ID."))
			return nil
		}
		if target.AdvancedInvite != nil {
			m.pendingInvite = target.AdvancedInvite
			m.addOutput(warningStyle.Render("Advanced Invite signature is valid. Candidate addresses are signed claims, not reachability proof; review and confirm before dialing."))
			return nil
		}
		m.addOutput("Adding validated address hints and dialing with automatic transport selection…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
			defer cancel()
			if !target.URI {
				return entryResultMsg{address: address, err: m.core.AddEntryPoint(ctx, address)}
			}
			if adder, ok := m.core.(entryPointBatchAdder); ok {
				if err := adder.AddEntryPoints(target.Addresses); err != nil {
					return entryResultMsg{address: address, err: err}
				}
				return entryResultMsg{address: address, err: m.core.Connect(ctx, target.PeerID)}
			}
			var failures []string
			for _, candidate := range target.Addresses {
				if err := m.core.AddEntryPoint(ctx, candidate); err == nil {
					return entryResultMsg{address: address}
				} else {
					failures = append(failures, err.Error())
				}
				if ctx.Err() != nil {
					break
				}
			}
			return entryResultMsg{address: address, err: fmt.Errorf("all invitation endpoints failed: %s", strings.Join(failures, "; "))}
		}
	case "invite":
		if len(args) >= 1 && strings.EqualFold(args[0], "import") {
			if len(args) < 2 {
				m.addOutput(errorStyle.Render("Usage: invite import <complete-URI|path>"))
				return nil
			}
			protocol, pathArgs := "", args[1:]
			if len(pathArgs) >= 1 && strings.EqualFold(pathArgs[0], "v3") {
				protocol = "v3"
				pathArgs = pathArgs[1:]
			}
			if protocol == "" && len(pathArgs) > 0 && strings.HasPrefix(strings.ToLower(pathArgs[0]), config.ConnectURIScheme+"://") {
				if len(pathArgs) != 1 {
					m.addOutput(errorStyle.Render("Invitation URI contains whitespace or extra fields. Paste the complete single-line URI unchanged, or use invite import <path>."))
					return nil
				}
				if _, err := validateInvitationURI(pathArgs[0]); err != nil {
					m.addOutput(errorStyle.Render("Invitation import failed: " + err.Error()))
					return nil
				}
				return m.importInvitationURI(pathArgs[0])
			}
			path := strings.TrimSpace(strings.Join(pathArgs, " "))
			if len(path) >= 2 && (path[0] == '"' && path[len(path)-1] == '"' || path[0] == '\'' && path[len(path)-1] == '\'') {
				path = path[1 : len(path)-1]
			}
			if path == "" {
				m.addOutput(errorStyle.Render("Usage: invite import [v3] <path>"))
				return nil
			}
			return func() tea.Msg {
				token, err := readInvitationTokenFile(path)
				return inviteImportResultMsg{path: path, token: token, protocol: protocol, err: err}
			}
		}
		if len(args) == 2 && strings.EqualFold(args[0], "show") && strings.EqualFold(args[1], "latest") {
			if m.lastInvitationToken == "" {
				m.addOutput(errorStyle.Render("No invitation token has been created in this session."))
				return nil
			}
			m.showClipboardActions = false
			m.showInvitationToken = true
			m.invitationTokenOffset = 0
			return nil
		}
		if len(args) >= 3 && strings.EqualFold(args[0], "export") && strings.EqualFold(args[1], "latest") {
			if m.lastInvitationToken == "" {
				m.addOutput(errorStyle.Render("No invitation token is available to export."))
				return nil
			}
			path := strings.TrimSpace(strings.Join(args[2:], " "))
			if len(path) >= 2 && (path[0] == '"' && path[len(path)-1] == '"' || path[0] == '\'' && path[len(path)-1] == '\'') {
				path = path[1 : len(path)-1]
			}
			if path == "" {
				m.addOutput(errorStyle.Render("Usage: invite export latest <path>"))
				return nil
			}
			token := m.lastInvitationToken
			return func() tea.Msg { return inviteExportResultMsg{path: path, err: writeInvitationToken(path, token)} }
		}
		if len(args) > 0 && strings.EqualFold(args[0], "create") {
			args = args[1:]
		}
		if len(args) == 0 {
			args = []string{"v7"}
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "v3") {
			if len(args) != 1 {
				m.addOutput(errorStyle.Render("Usage: invite v3. Use `invite interactive-v3 <expected-peer-id>` for a pinned interactive session."))
				return nil
			}
			return m.createAdvancedInviteCommand("ordinary-v3")
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "v4") {
			if len(args) != 1 {
				m.addOutput(errorStyle.Render("Usage: invite v4"))
				return nil
			}
			api, ok := m.core.(interactiveInviteV4Core)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v4."))
				return nil
			}
			m.addOutput("Preparing a real unpinned Interactive Invite v4 with current candidates and any eligible coordinator entries…")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 45*time.Second)
				defer cancel()
				token, session, err := api.CreateInteractiveInviteV4(ctx)
				return inviteCreateResultMsg{operation: "interactive-v4-created", token: token, session: session, err: err}
			}
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "v5") {
			if len(args) != 1 {
				m.addOutput(errorStyle.Render("Usage: invite v5"))
				return nil
			}
			api, ok := m.core.(interactiveInviteV5Core)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v5."))
				return nil
			}
			m.addOutput("Preparing an unpinned Interactive Invite v5 with bounded ICE gathering on the shared QUIC socket…")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 45*time.Second)
				defer cancel()
				token, session, err := api.CreateInteractiveInviteV5(ctx)
				return inviteCreateResultMsg{operation: "interactive-v5-created", token: token, session: session, err: err}
			}
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "v6") {
			if len(args) != 1 {
				m.addOutput(errorStyle.Render("Usage: invite v6"))
				return nil
			}
			api, ok := m.core.(interactiveInviteV6Core)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v6."))
				return nil
			}
			m.addOutput("Preparing signed Interactive Invite v6; the Core adds one short-lived low-priority prediction only when current same-socket evidence supports it, then preserves the bounded v5 lifecycle.")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 45*time.Second)
				defer cancel()
				token, session, err := api.CreateInteractiveInviteV6(ctx)
				return inviteCreateResultMsg{operation: "interactive-v6-created", token: token, session: session, err: err}
			}
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "v7") {
			if len(args) != 1 {
				m.addOutput(errorStyle.Render("Usage: invite v7"))
				return nil
			}
			api, ok := m.core.(interactiveInviteV7Core)
			if !ok {
				m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v7."))
				return nil
			}
			m.addOutput("Preparing the compact signed Interactive Invite v7 with fresh connectivity data; no connection attempt starts until both peers complete readiness.")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV4ActionLimit)
				defer cancel()
				token, session, err := api.CreateInteractiveInviteV7(ctx)
				return inviteCreateResultMsg{operation: "interactive-v7-created", token: token, session: session, err: err}
			}
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "interactive-v3") {
			if len(args) > 2 {
				m.addOutput(errorStyle.Render("Usage: invite interactive-v3 [expected-peer-id]"))
				return nil
			}
			expected := ""
			if len(args) == 2 {
				expected = args[1]
			}
			return m.interactiveV3CreateInviteCommand(expected)
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "import-v3") {
			if len(args) != 2 {
				m.addOutput(errorStyle.Render("Usage: invite import-v3 <complete-Invite-URI>"))
				return nil
			}
			command, err := validateInvitationURI(args[1])
			if err != nil || command != "invite import-v3" {
				if err == nil {
					err = fmt.Errorf("expected a v3 Invite URI")
				}
				m.addOutput(errorStyle.Render("Interactive Invite v3 import failed: " + err.Error()))
				return nil
			}
			return m.interactiveV3ImportInviteCommand(args[1])
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "accept-v3") {
			if len(args) != 2 {
				m.addOutput(errorStyle.Render("Usage: invite accept-v3 <session-id>"))
				return nil
			}
			return m.interactiveV3AcceptCommand(args[1])
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "import-accept-v3") {
			if len(args) != 2 {
				m.addOutput(errorStyle.Render("Usage: invite import-accept-v3 <complete-Accept-URI>"))
				return nil
			}
			command, err := validateInvitationURI(args[1])
			if err != nil || command != "invite import-accept-v3" {
				if err == nil {
					err = fmt.Errorf("expected a v3 Accept URI")
				}
				m.addOutput(errorStyle.Render("Interactive Invite v3 Accept import failed: " + err.Error()))
				return nil
			}
			return m.interactiveV3ImportAcceptCommand(args[1])
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "confirm-v3") {
			if len(args) != 3 {
				m.addOutput(errorStyle.Render("Usage: invite confirm-v3 <session-id> <exact-peer-id>"))
				return nil
			}
			return m.interactiveV3ConfirmResponderCommand(args[1], args[2])
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "decline-v3") {
			if len(args) != 2 {
				m.addOutput(errorStyle.Render("Usage: invite decline-v3 <session-id>"))
				return nil
			}
			return m.interactiveV3CancelCommand(args[1])
		}
		if len(args) >= 1 && strings.EqualFold(args[0], "update-v3") {
			if len(args) < 2 {
				m.addOutput(errorStyle.Render("Usage: invite update-v3 create|import|send|approve <session-id|URI>"))
				return nil
			}
			switch strings.ToLower(args[1]) {
			case "create":
				if len(args) != 3 {
					m.addOutput(errorStyle.Render("Usage: invite update-v3 create <session-id>"))
					return nil
				}
				return m.interactiveV3CreateUpdateCommand(args[2])
			case "import":
				if len(args) != 3 {
					m.addOutput(errorStyle.Render("Usage: invite update-v3 import <candidate-update-URI>"))
					return nil
				}
				command, err := validateInvitationURI(args[2])
				if err != nil || command != "invite update-v3 import" {
					if err == nil {
						err = fmt.Errorf("expected a v3 Candidate Update URI")
					}
					m.addOutput(errorStyle.Render("Candidate Update import failed: " + err.Error()))
					return nil
				}
				return m.interactiveV3ImportUpdateCommand(args[2])
			case "send":
				if len(args) != 3 {
					m.addOutput(errorStyle.Render("Usage: invite update-v3 send <session-id>"))
					return nil
				}
				return m.interactiveV3SendUpdateCommand(args[2])
			case "approve":
				if len(args) != 3 {
					m.addOutput(errorStyle.Render("Usage: invite update-v3 approve <session-id>"))
					return nil
				}
				return m.interactiveV3ApproveUpdateCommand(args[2])
			default:
				m.addOutput(errorStyle.Render("Usage: invite update-v3 create|import|send|approve <session-id|URI>"))
				return nil
			}
		}
		if len(args) <= 1 {
			if len(args) == 1 && strings.EqualFold(args[0], "interactive-v2") {
				creator, ok := m.core.(interactiveInviteV2Creator)
				if !ok {
					m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v2."))
					return nil
				}
				m.addOutput("Preparing signed Interactive Invite v2 candidates…")
				return func() tea.Msg {
					ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
					defer cancel()
					token, session, err := creator.CreateInteractiveInviteV2(ctx)
					return inviteCreateResultMsg{operation: "interactive-v2", token: token, session: session, err: err}
				}
			}
			if len(args) == 1 && strings.EqualFold(args[0], "interactive") {
				api, ok := m.core.(interactiveInviteCore)
				if !ok {
					m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite."))
					return nil
				}
				m.addOutput("Preparing Interactive Invite candidates…")
				return func() tea.Msg {
					ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
					defer cancel()
					var uri string
					var session invite.InteractiveSession
					var err error
					if contextual, ok := m.core.(interactiveInviteContextCore); ok {
						uri, session, err = contextual.CreateInteractiveInviteContext(ctx)
					} else {
						uri, session, err = api.CreateInteractiveInvite()
					}
					return inviteCreateResultMsg{operation: "interactive", token: uri, session: session, err: err}
				}
			}
			format := "v1"
			if len(args) == 1 {
				format = strings.ToLower(args[0])
			}
			if format != "v1" && format != "v2" {
				m.addOutput(errorStyle.Render("Unknown Invite action. Use `invite v3`, `invite import <URI|path>`, or `help` to see supported commands."))
				return nil
			}
			if format == "v2" {
				return m.createAdvancedInviteCommand("v2")
			}
			var points []string
			for _, address := range m.status.AdvertisedAddresses {
				if address.Status == "public" || address.Status == "reservation confirmed" {
					points = append(points, address.Address)
				}
			}
			if len(points) == 0 {
				m.addOutput(errorStyle.Render("No confirmed public or relay entry points are available for a standard v1 invite."))
				return nil
			}
			link, err := config.FormatConnectURI(m.status.PeerID, points[:min(len(points), config.ConnectURIMaxAddresses)])
			if err != nil {
				m.addOutput(errorStyle.Render("Cannot create v1 Connect Link: " + err.Error()))
				return nil
			}
			m.addOutput("Standard v1 Connect Link prepared from current confirmed or relay entry points.")
			m.lastInvitationToken = link
			return copyInvitationClipboardCmd(m.ctx, m.clipboard, link)
		}
		if len(args) != 3 {
			m.addOutput(errorStyle.Render("Unknown or incomplete Invite command. Type `help` for Invite v1/v2/v3/v4 commands and import syntax."))
			return nil
		}
		if net.ParseIP(args[0]) == nil {
			m.addOutput(errorStyle.Render("Unknown Invite action. Type `help` for supported commands; manual invites require a public IP followed by TCP and QUIC ports."))
			return nil
		}
		link, err := config.ManualPublicConnectURI(m.status.PeerID, args[0], args[1], args[2])
		if err != nil {
			m.addOutput(errorStyle.Render("Cannot create manual Connect Link: " + err.Error()))
			return nil
		}
		m.addOutput(warningStyle.Render("Supplied endpoint hints are Unverified until a connection authenticates this Peer ID."))
		m.addOutput("Manual Connect Link prepared. Copy or export it only after reviewing the unverified endpoint.")
		m.lastInvitationToken = link
		return copyInvitationClipboardCmd(m.ctx, m.clipboard, link)
	case "network":
		if len(args) < 1 || len(args) > 2 || (args[0] != "import" && args[0] != "export") {
			m.addOutput(errorStyle.Render("Usage: network import [path] | network export [path]"))
			return nil
		}
		operation := args[0]
		path := "network.json"
		if len(args) == 2 {
			path = args[1]
		} else if operation == "import" {
			defaultPath, err := config.NetworkConfigPathFor(m.settings.Profile)
			if err != nil {
				m.addOutput(errorStyle.Render(err.Error()))
				return nil
			}
			path = defaultPath
		}
		m.addOutput(fmt.Sprintf("Network configuration %s in progress…", operation))
		settings := m.settings
		return func() tea.Msg {
			if operation == "import" {
				invitation, err := config.ReadNetworkConfig(path)
				if err != nil {
					return networkResultMsg{operation: operation, path: path, err: err}
				}
				if settings.NetworkID != "" && settings.NetworkID != invitation.NetworkID {
					return networkResultMsg{operation: operation, path: path, err: errors.New("invitation belongs to a different network; use a separate profile")}
				}
				merged := config.MergeEntryPoints(settings, invitation.EntryPoints)
				if len(merged.EntryPoints) > 32 {
					return networkResultMsg{operation: operation, path: path, err: errors.New("profile and invitation contain more than 32 distinct entry points")}
				}
				adder, ok := m.core.(interface{ AddEntryPoints([]string) error })
				if !ok {
					return networkResultMsg{operation: operation, path: path, err: errors.New("network core does not support importing entry points")}
				}
				if err := adder.AddEntryPoints(invitation.EntryPoints); err != nil {
					return networkResultMsg{operation: operation, path: path, err: err}
				}
				settings.NetworkID = invitation.NetworkID
				settings.EntryPoints = merged.EntryPoints
				if settings.Profile != "" {
					if err := config.SaveLastRun(settings); err != nil {
						return networkResultMsg{operation: operation, path: path, err: err}
					}
				}
				return networkResultMsg{operation: operation, path: path, count: len(invitation.EntryPoints), settings: settings}
			}
			var points []string
			if !settings.RelayDiagnostic {
				points = append(points, settings.EntryPoints...)
				if settings.BootstrapPeer != "" {
					points = append(points, settings.BootstrapPeer)
				}
			}
			if exporter, ok := m.core.(interface{ ExportableEntryPoints() []string }); ok {
				points = append(points, exporter.ExportableEntryPoints()...)
			}
			points = config.FilterPortableEntryPoints(points)
			invitation := config.DefaultNetworkConfig(points)
			if err := config.WriteNetworkConfig(path, invitation); err != nil {
				return networkResultMsg{operation: operation, path: path, err: err}
			}
			return networkResultMsg{operation: operation, path: path, count: len(points)}
		}
	case "dht":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: dht"))
			return nil
		}
		m.refresh()
		m.addOutput(fmt.Sprintf("Routing table: %d peer(s)", len(m.status.RoutingPeers)))
		for _, id := range m.status.RoutingPeers {
			m.addOutput(id.String())
		}
	case "clear":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: clear"))
			return nil
		}
		m.output = nil
		m.events = nil
	case "exit", "quit":
		if len(args) != 0 {
			m.addOutput(errorStyle.Render("Usage: exit"))
			return nil
		}
		return tea.Quit
	default:
		m.addOutput(errorStyle.Render("Unknown command. Type help to see available commands."))
	}
	return nil
}

func (m *model) pingCommand(id peer.ID) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
		defer cancel()
		rtt, err := m.core.Ping(ctx, id)
		return pingResultMsg{peerID: id, rtt: rtt, err: err}
	}
}

func (m *model) advancedInviteConnectCmd(value config.AdvancedInvite) tea.Cmd {
	return func() tea.Msg {
		id, err := peer.Decode(value.PeerID)
		if err != nil {
			return advancedInviteConnectResultMsg{err: err}
		}
		importer, ok := m.core.(advancedInviteImporter)
		if !ok {
			return advancedInviteConnectResultMsg{peerID: id, err: errors.New("the active network core cannot import Advanced Invite v2")}
		}
		if err := importer.AddAdvancedInvite(value); err != nil {
			return advancedInviteConnectResultMsg{peerID: id, err: err}
		}
		ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
		defer cancel()
		return advancedInviteConnectResultMsg{peerID: id, err: m.core.Connect(ctx, id), candidatesSaved: true}
	}
}

func (m *model) createAdvancedInviteCommand(operation string) tea.Cmd {
	creator, ok := m.core.(advancedInviteCreator)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core cannot create signed one-way invitations."))
		return nil
	}
	if operation == "ordinary-v3" {
		m.addOutput("Preparing a one-way Invite using the existing signed Advanced Invite v2 format…")
	} else {
		m.addOutput("Preparing Advanced Invite candidates…")
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
		defer cancel()
		var value config.AdvancedInvite
		var err error
		if contextual, ok := m.core.(advancedInviteContextCreator); ok {
			value, err = contextual.CreateAdvancedInviteContext(ctx)
		} else {
			value, err = creator.CreateAdvancedInvite()
		}
		return inviteCreateResultMsg{operation: operation, advanced: value, err: err}
	}
}

func (m *model) interactiveConnectCommand(raw string) tea.Cmd {
	return func() tea.Msg {
		api, ok := m.core.(interactiveInviteCore)
		if !ok {
			return interactiveSessionResultMsg{err: errors.New("the active network core does not support Interactive Invite")}
		}
		ctx, cancel := context.WithTimeout(m.ctx, 65*time.Second)
		defer cancel()
		session, err := api.StartInteractiveConnection(ctx, raw)
		return interactiveSessionResultMsg{session: session, err: err}
	}
}

func (m *model) interactiveSessionStartCommand(id string) tea.Cmd {
	return func() tea.Msg {
		api, ok := m.core.(interactiveInviteCore)
		if !ok {
			return interactiveSessionResultMsg{err: errors.New("the active network core does not support Interactive Invite")}
		}
		ctx, cancel := context.WithTimeout(m.ctx, 65*time.Second)
		defer cancel()
		session, err := api.StartInteractiveSession(ctx, id)
		return interactiveSessionResultMsg{session: session, err: err}
	}
}

func (m *model) interactiveV3CreateInviteCommand(expectedPeerID string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3."))
		return nil
	}
	m.addOutput("Preparing a signed Interactive Invite v3 with current local candidates…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		defer cancel()
		token, session, err := api.CreateInteractiveInviteV3(ctx, expectedPeerID)
		return inviteCreateResultMsg{operation: "interactive-v3-created", token: token, session: session, err: err}
	}
}

func (m *model) interactiveV4AcceptCommand(raw, signerText string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV4Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v4."))
		return nil
	}
	signer, err := peer.Decode(signerText)
	if err != nil {
		m.addOutput(errorStyle.Render("Invalid confirmed Invite signer Peer ID: " + err.Error()))
		return nil
	}
	m.addOutput("Accepting the signed v4 Invite after explicit identity confirmation; bounded checks start in the Core.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV4ActionLimit)
		defer cancel()
		token, session, err := api.AcceptInteractiveInviteV4(ctx, raw, signer)
		return inviteCreateResultMsg{operation: "interactive-v4-accepted", token: token, session: session, err: err}
	}
}

func (m *model) interactiveV4ConnectCommand(raw, responderText string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV4Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v4."))
		return nil
	}
	responder, err := peer.Decode(responderText)
	if err != nil {
		m.addOutput(errorStyle.Render("Invalid confirmed responder Peer ID: " + err.Error()))
		return nil
	}
	m.addOutput("Confirming the exact v4 responder identity and starting bounded connectivity checks.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV4ActionLimit)
		defer cancel()
		session, err := api.ConnectInteractiveInviteV4(ctx, raw, responder)
		return interactiveSessionResultMsg{operation: "interactive-v4-connect", session: session, err: err}
	}
}

func (m *model) interactiveV5AcceptCommand(raw, signerText string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV5Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v5."))
		return nil
	}
	signer, err := peer.Decode(signerText)
	if err != nil {
		m.addOutput(errorStyle.Render("Invalid confirmed Invite signer Peer ID: " + err.Error()))
		return nil
	}
	m.addOutput("Accepting the signed v5 Invite after explicit identity confirmation; ICE and existing fallback paths run in the Core.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV4ActionLimit)
		defer cancel()
		token, session, err := api.AcceptInteractiveInviteV5(ctx, raw, signer)
		return inviteCreateResultMsg{operation: "interactive-v5-accepted", token: token, session: session, err: err}
	}
}

func (m *model) interactiveV5ConnectCommand(raw, responderText string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV5Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v5."))
		return nil
	}
	responder, err := peer.Decode(responderText)
	if err != nil {
		m.addOutput(errorStyle.Render("Invalid confirmed responder Peer ID: " + err.Error()))
		return nil
	}
	m.addOutput("Confirming the exact v5 responder identity and starting ICE-assisted bounded connectivity checks.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV4ActionLimit)
		defer cancel()
		session, err := api.ConnectInteractiveInviteV5(ctx, raw, responder)
		return interactiveSessionResultMsg{operation: "interactive-v5-connect", session: session, err: err}
	}
}

func (m *model) interactiveV6AcceptCommand(raw, signerText string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV6Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v6."))
		return nil
	}
	signer, err := peer.Decode(signerText)
	if err != nil {
		m.addOutput(errorStyle.Render("Invalid confirmed Invite signer Peer ID: " + err.Error()))
		return nil
	}
	m.addOutput("Accepting the signed v6 Invite after explicit identity confirmation; any fresh prediction is an unverified low-priority hint and the existing v5 checks and proof remain authoritative.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV4ActionLimit)
		defer cancel()
		token, session, err := api.AcceptInteractiveInviteV6(ctx, raw, signer)
		return inviteCreateResultMsg{operation: "interactive-v6-accepted", token: token, session: session, err: err}
	}
}

func (m *model) interactiveV6ConnectCommand(raw, responderText string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV6Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v6."))
		return nil
	}
	responder, err := peer.Decode(responderText)
	if err != nil {
		m.addOutput(errorStyle.Render("Invalid confirmed responder Peer ID: " + err.Error()))
		return nil
	}
	m.addOutput("Confirming the exact v6 responder identity and starting ICE-assisted bounded checks with the existing connectivity fallbacks.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV4ActionLimit)
		defer cancel()
		session, err := api.ConnectInteractiveInviteV6(ctx, raw, responder)
		return interactiveSessionResultMsg{operation: "interactive-v6-connect", session: session, err: err}
	}
}

func (m *model) interactiveV7ProcessCommand(raw, participantText string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV7Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v7."))
		return nil
	}
	var confirmed peer.ID
	if participantText != "" {
		var err error
		confirmed, err = peer.Decode(participantText)
		if err != nil {
			m.addOutput(errorStyle.Render("Invalid reviewed v7 Peer ID: " + err.Error()))
			return nil
		}
	}
	kind := invite.InteractiveV7URIType(raw)
	m.addOutput("Processing the signed v7 session message. Freshness, consent binding, readiness, and the shared Core budgets are enforced automatically.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV4ActionLimit)
		defer cancel()
		token, session, err := api.ProcessInteractiveInviteV7(ctx, raw, confirmed)
		return inviteCreateResultMsg{operation: "interactive-v7-" + kind, token: token, session: session, err: err}
	}
}

func (m *model) interactiveV3ImportInviteCommand(raw string) tea.Cmd {
	return m.interactiveV3ImportInvite(raw, "interactive-v3-import-invite")
}

func (m *model) interactiveV3ImportInviteForConnect(raw string) tea.Cmd {
	return m.interactiveV3ImportInvite(raw, "interactive-v3-connect-invite")
}

// reviewLegacyInteractiveInviteForConnect validates an existing signed v1/v2
// Invite for display. No session or network side effect occurs until the user
// explicitly approves it and the existing Core Accept API validates it again.
func (m *model) reviewLegacyInteractiveInviteForConnect(raw string) tea.Cmd {
	var session invite.InteractiveSession
	if invite.InteractiveV2MessageType(raw) == "invite" {
		value, err := invite.ParseInteractiveInviteV2URI(raw, time.Now())
		if err != nil {
			m.addOutput(errorStyle.Render("Interactive Invite v2 rejected: " + err.Error()))
			return nil
		}
		session = invite.InteractiveSession{
			ID: value.SessionID, ProtocolVersion: invite.InteractiveSessionV2Schema,
			PeerID: value.State.PeerID, State: "awaiting local consent",
			CandidateCount: len(value.State.Candidates), ExpiresAt: time.UnixMilli(value.ExpiresAt),
		}
		m.pendingInvitationReview = &invitationReview{kind: "legacy-v2-invite", session: session, raw: raw}
	} else {
		if invite.InteractiveInviteURIType(raw) != "invite" {
			return nil
		}
		value, err := invite.ParseInteractiveInviteURI(raw, time.Now())
		if err != nil {
			m.addOutput(errorStyle.Render("Interactive Invite v1 rejected: " + err.Error()))
			return nil
		}
		session = invite.InteractiveSession{
			ID: value.SessionID, ProtocolVersion: 1,
			PeerID: value.State.PeerID, State: "awaiting local consent",
			CandidateCount: len(value.State.Candidates), ExpiresAt: time.UnixMilli(value.ExpiresAt),
		}
		m.pendingInvitationReview = &invitationReview{kind: "legacy-v1-invite", session: session, raw: raw}
	}
	m.addOutput("Review the signed Invite and full initiator Peer ID. Press Y to create the existing signed Accept, or Esc to decline.")
	return nil
}

func (m *model) reviewLegacyInteractiveCandidateUpdateForConnect(raw string) tea.Cmd {
	update, err := invite.DecodeInteractiveCandidateUpdateV2URI(raw)
	if err != nil {
		m.addOutput(errorStyle.Render("Interactive Candidate Update rejected: " + err.Error()))
		return nil
	}
	m.pendingInvitationReview = &invitationReview{
		kind: "legacy-v2-candidate-update",
		raw:  raw,
		session: invite.InteractiveSession{
			ID: update.SessionID, ProtocolVersion: invite.InteractiveSessionV2Schema,
			PeerID: update.Sender, State: "candidate update awaiting local consent",
			CandidateCount: len(update.State.Candidates), ExpiresAt: time.UnixMilli(update.ExpiresAt),
		},
	}
	m.addOutput("Review the claimed sender and session. On approval, the existing Core verifies signature, transcript, sequence, and freshness before any dial.")
	return nil
}

func (m *model) interactiveV3ImportInvite(raw, operation string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3."))
		return nil
	}
	m.addOutput("Validating and importing Interactive Invite v3. Import does not dial or trigger probes.")
	return func() tea.Msg {
		session, err := api.ImportInteractiveInviteV3(raw)
		return interactiveSessionResultMsg{operation: operation, session: session, err: err}
	}
}

func (m *model) interactiveV3AcceptCommand(sessionID string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3."))
		return nil
	}
	m.addOutput("Explicitly accepting this v3 Invite; the existing Core will run its bounded checks.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV3ActionLimit)
		defer cancel()
		token, session, err := api.AcceptInteractiveInviteV3(ctx, sessionID)
		return inviteCreateResultMsg{operation: "interactive-v3-accepted", token: token, session: session, err: err}
	}
}

func (m *model) interactiveV3ImportAcceptCommand(raw string) tea.Cmd {
	return m.interactiveV3ImportAccept(raw, "interactive-v3-import-accept")
}

func (m *model) interactiveV3ImportAcceptForConnect(raw string) tea.Cmd {
	return m.interactiveV3ImportAccept(raw, "interactive-v3-connect-accept")
}

func (m *model) interactiveV3ImportAccept(raw, operation string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3."))
		return nil
	}
	m.addOutput("Validating the signed v3 Accept against the pending Invite…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		defer cancel()
		session, err := api.ImportInteractiveAcceptV3(ctx, raw)
		return interactiveSessionResultMsg{operation: operation, session: session, err: err}
	}
}

func (m *model) interactiveV3ConfirmResponderCommand(sessionID, responderText string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3."))
		return nil
	}
	responder, err := peer.Decode(responderText)
	if err != nil {
		m.addOutput(errorStyle.Render("Invalid responder Peer ID: " + err.Error()))
		return nil
	}
	m.addOutput("Pinning the exact responder identity you confirmed; bounded checks will begin.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV3ActionLimit)
		defer cancel()
		session, err := api.ConfirmInteractiveInviteV3Responder(ctx, sessionID, responder)
		return interactiveSessionResultMsg{operation: "interactive-v3-confirm-responder", session: session, err: err}
	}
}

func (m *model) interactiveV3CreateUpdateCommand(sessionID string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3 candidate updates."))
		return nil
	}
	m.addOutput("Creating a signed Candidate Update for the existing v3 transcript…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		defer cancel()
		token, session, err := api.CreateInteractiveCandidateUpdateV3(ctx, sessionID)
		return inviteCreateResultMsg{operation: "interactive-v3-update-created", token: token, session: session, err: err}
	}
}

func (m *model) interactiveV3ImportUpdateCommand(raw string) tea.Cmd {
	return m.interactiveV3ImportUpdate(raw, "interactive-v3-update-import")
}

func (m *model) interactiveV3ImportUpdateForConnect(raw string) tea.Cmd {
	return m.interactiveV3ImportUpdate(raw, "interactive-v3-connect-update")
}

func (m *model) interactiveV3ImportUpdate(raw, operation string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3 candidate updates."))
		return nil
	}
	m.addOutput("Validating and importing the signed Candidate Update without dialing. Local approval is still required.")
	return func() tea.Msg {
		session, err := api.ImportInteractiveCandidateUpdateV3(raw)
		return interactiveSessionResultMsg{operation: operation, session: session, err: err}
	}
}

func (m *model) interactiveV3SendUpdateCommand(sessionID string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3 candidate updates."))
		return nil
	}
	m.addOutput("Sending a Candidate Update through the existing authenticated connection only…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV3ProofLimit+2*time.Second)
		defer cancel()
		session, err := api.SendInteractiveCandidateUpdateV3(ctx, sessionID)
		return interactiveSessionResultMsg{operation: "interactive-v3-update-send", session: session, err: err}
	}
}

func (m *model) interactiveV3ApproveUpdateCommand(sessionID string) tea.Cmd {
	api, ok := m.core.(interactiveInviteV3Core)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite v3 candidate updates."))
		return nil
	}
	m.addOutput("Approving this exact signed Candidate Update; the existing Core will run bounded checks.")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, invite.InteractiveSessionV3ActionLimit)
		defer cancel()
		session, err := api.ApproveInteractiveCandidateUpdateV3(ctx, sessionID)
		return interactiveSessionResultMsg{operation: "interactive-v3-update-approve", session: session, err: err}
	}
}

func (m *model) interactiveV3CancelCommand(sessionID string) tea.Cmd {
	api, ok := m.core.(interactiveInviteCore)
	if !ok {
		m.addOutput(errorStyle.Render("The active network core does not support Interactive Invite session cancellation."))
		return nil
	}
	isV3 := false
	for _, session := range m.core.Snapshot().InteractiveSessions {
		if session.ID == sessionID && session.ProtocolVersion == invite.InteractiveSessionV3Schema {
			isV3 = true
			break
		}
	}
	if !isV3 {
		m.addOutput(errorStyle.Render("No Interactive Invite v3 session with that ID."))
		return nil
	}
	if !api.CancelInteractiveSession(sessionID) {
		m.addOutput(errorStyle.Render("No cancellable Interactive Invite v3 session with that ID."))
		return nil
	}
	m.addOutput("This v3 session was cancelled. An established connection, peer registry entry, and independent Recovery remain unchanged.")
	m.refresh()
	return nil
}

func (m *model) displayInteractiveV3Session(session invite.InteractiveSession) {
	peerLabel := "unknown"
	if session.PeerID != "" {
		peerLabel = shortID(peer.ID(session.PeerID))
	}
	if session.State == "pending explicit accept" || session.State == "awaiting responder identity confirmation" {
		peerLabel = session.PeerID
	}
	transport := session.Transport
	if transport == "" {
		transport = "not authenticated"
	} else {
		transport = "authenticated · " + transport
	}
	m.addOutput(headingStyle.Render("INTERACTIVE INVITE v3") + fmt.Sprintf(" · session %s · peer %s", session.ID, peerLabel))
	m.addOutput("Core state · " + session.State)
	m.addOutput("Transport · " + transport + " · proof · " + interactiveV3ProofLabel(session.State))
	m.addOutput("Local time remaining · " + remainingDuration(session.ExpiresAt) + " · remote candidate age · unknown")
	m.addOutput("Action required · " + interactiveV3ActionLabel(session.State))
	if session.LastError != "" {
		m.addOutput(errorStyle.Render("Reason · " + session.LastError))
	}
}

func interactiveV3ActionLabel(state string) string {
	switch state {
	case "awaiting v3 accept":
		return "deliver the Invite and wait for the recipient's explicit Accept"
	case "pending explicit accept":
		return "review the initiator identity; in the connect flow press Y to accept, or use invite accept-v3 <session-id>"
	case "awaiting responder identity confirmation":
		return "verify the exact Peer ID and confirm in the review panel, or use invite confirm-v3 <session-id> <peer-id>"
	case "candidate update awaiting local consent":
		return "review the sender and approve in the connect panel, or use invite update-v3 approve <session-id>"
	case "waiting for fresh local candidates":
		return "create and share a signed update with invite update-v3 create <session-id>"
	case "proof response sent · peer receipt unknown":
		return "none; peer receipt cannot be inferred from this response"
	case "session authenticated", "proof failed", "cancelled", "expired", "unreachable", "connectivity budget exhausted":
		return "none"
	default:
		return "wait for the existing bounded Core operation or inspect session status v3"
	}
}

func interactiveV3ProofLabel(state string) string {
	switch state {
	case "authenticated transport · proof pending":
		return "pending"
	case "authenticated transport · awaiting initiator proof":
		return "waiting for initiator proof"
	case "proof response sent · peer receipt unknown":
		return "response sent; peer receipt unknown"
	case "session authenticated":
		return "completed"
	case "proof failed":
		return "failed"
	case "accepted · checking candidates", "accepted · bounded checks pending", "bounded connectivity checks", "connectivity budget exhausted", "unreachable", "cancelled", "expired":
		return "not completed"
	default:
		return "not started"
	}
}

func advancedInviteSummary(value config.AdvancedInvite) []string {
	candidates := value.UsableCandidates(time.Now())
	families, transports, sources, claims := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	observed, mapped, relay := 0, 0, 0
	for _, candidate := range candidates {
		families[candidate.Family] = true
		transports[candidate.Transport] = true
		sources[candidate.Source] = true
		claims[candidate.Claim] = true
		switch candidate.Source {
		case "identify", "peer-assisted", "distributed-stun", "external-stun":
			observed++
		case "port-mapping":
			mapped++
		case "relay-reservation":
			relay++
		}
	}
	familyList, transportList, sourceList, claimList := make([]string, 0, len(families)), make([]string, 0, len(transports)), make([]string, 0, len(sources)), make([]string, 0, len(claims))
	for value := range families {
		familyList = append(familyList, value)
	}
	for value := range transports {
		transportList = append(transportList, value)
	}
	for value := range sources {
		sourceList = append(sourceList, value)
	}
	for value := range claims {
		claimList = append(claimList, value)
	}
	slices.Sort(familyList)
	slices.Sort(transportList)
	slices.Sort(sourceList)
	slices.Sort(claimList)
	if len(familyList) == 0 {
		familyList = append(familyList, "none")
	}
	if len(transportList) == 0 {
		transportList = append(transportList, "none")
	}
	if len(sourceList) == 0 {
		sourceList = append(sourceList, "none")
	}
	if len(claimList) == 0 {
		claimList = append(claimList, "none")
	}
	return []string{
		"Peer " + value.PeerID,
		fmt.Sprintf("%d/%d fresh candidates", len(candidates), len(value.Candidates)),
		"Families " + strings.Join(familyList, ","),
		"Transports " + strings.Join(transportList, ","),
		fmt.Sprintf("Observed %d · mapped %d · Relay %d · claims unverified locally", observed, mapped, relay),
		"Sources " + strings.Join(sourceList, ","),
		"Claims " + strings.Join(claimList, ","),
		"Expires " + time.UnixMilli(value.ExpiresAt).UTC().Format(time.RFC3339),
	}
}

func isInvitationToken(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, config.ConnectURIScheme+"://invite/") || strings.HasPrefix(lower, "prnlconnect://session/v1/") || strings.HasPrefix(lower, "prnlconnect://session/v2/") || strings.HasPrefix(lower, "prnlconnect://session/v3/")
}

func sessionErrorSuffix(value string) string {
	if value == "" {
		return ""
	}
	return " · " + value
}

func remainingDuration(until time.Time) string {
	if until.IsZero() {
		return "unknown"
	}
	left := time.Until(until).Round(time.Second)
	if left <= 0 {
		return "stale"
	}
	return left.String()
}

func (m *model) renderAdvancedInviteReview(width int) []string {
	value := *m.pendingInvite
	lines := []string{headingStyle.Render("ADVANCED INVITE REVIEW"), connectedStyle.Render("Signature valid · libp2p Peer ID bound to signing key")}
	lines = append(lines, advancedInviteSummary(value)...)
	lines = append(lines, warningStyle.Render("Address claims are unverified at this node. A successful dial still requires libp2p identity authentication."))
	if len(value.UsableCandidates(time.Now())) == 0 {
		lines = append(lines, errorStyle.Render("No fresh candidate is currently usable; import will be rejected without dialing."))
	}
	lines = append(lines, "Press Y or Enter to accept and attempt a bounded connection; N or Esc to cancel.")
	for i := range lines {
		lines[i] = truncateStyled(lines[i], width)
	}
	return []string{borderStyle.Width(max(1, width-2)).Render(strings.Join(lines, "\n"))}
}

func (m *model) renderInteractiveConfirmReview(width int) []string {
	value := m.pendingInteractiveConfirm.value
	state := value.Invite.State
	if m.status.PeerID.String() == value.Initiator {
		state = value.Accept.State
	}
	transports := make(map[string]struct{})
	sources := make(map[string]struct{})
	lines := []string{headingStyle.Render("INTERACTIVE CONNECTION REVIEW"), connectedStyle.Render("Confirm signature and Invite/Accept transcript verified"),
		"Remote Peer ID  " + m.pendingInteractiveConfirm.session.PeerID,
		"Session         " + value.SessionID,
		fmt.Sprintf("Fresh candidates %d · network epoch %d · state rev %d", len(state.Candidates), state.NetworkEpoch, state.Revision),
		"Session expires " + remainingDuration(time.UnixMilli(value.ExpiresAt)),
		"Earliest candidate expiry " + remainingDuration(m.pendingInteractiveConfirm.session.CandidateFreshUntil)}
	for _, candidate := range state.Candidates {
		transports[candidate.Transport] = struct{}{}
		sources[candidate.Source] = struct{}{}
		lines = append(lines, wrapText(fmt.Sprintf("[%s · %s · %s] %s", candidate.Transport, candidate.Family, candidate.Claim, candidate.Multiaddr), width-6)...)
	}
	transportNames := make([]string, 0, len(transports))
	for value := range transports {
		transportNames = append(transportNames, value)
	}
	slices.Sort(transportNames)
	sourceNames := make([]string, 0, len(sources))
	for value := range sources {
		sourceNames = append(sourceNames, value)
	}
	slices.Sort(sourceNames)
	lines = append(lines, "Transports      "+strings.Join(transportNames, ", "), "Sources         "+strings.Join(sourceNames, ", "))
	if state.Diagnostic {
		lines = append(lines, warningStyle.Render("LOCAL DIAGNOSTIC: loopback candidates only; this is not evidence of NAT traversal."))
	} else {
		lines = append(lines, warningStyle.Render("Candidates are signed hints, not reachability proof. The connection must authenticate this Peer ID."))
	}
	lines = append(lines, "No network activity has started. Press Y or Enter to authorize bounded direct checks; N or Esc cancels.")
	for i := range lines {
		lines[i] = truncateStyled(lines[i], width)
	}
	return []string{borderStyle.Width(max(1, width-2)).Render(strings.Join(lines, "\n"))}
}

func (m *model) renderInteractiveV3PendingReview(width int) []string {
	action := m.pendingInvitationReview
	if action == nil {
		return nil
	}
	session := action.session
	title, description := "INTERACTIVE INVITE REVIEW", "This signed Invite names the participant whose Peer ID is shown below."
	switch action.kind {
	case "v6-invite":
		title = "INTERACTIVE INVITE V6 REVIEW"
		description = "This signed unpinned Invite wraps the unchanged v5 transcript. A predicted endpoint, if present, is a short-lived unverified hint and cannot replace libp2p Peer ID authentication or Invite proof."
	case "v6-accept":
		title = "INTERACTIVE ACCEPT V6 REVIEW"
		description = "This signed Accept is bound to the exact v6 Invite and the existing v5 proof transcript. Confirm the full responder identity before checks can begin."
	case "v7-invite":
		title = "INTERACTIVE INVITE V7 REVIEW"
		description = "This compact signed Invite binds the participant and current connectivity snapshot. Review the full Peer ID; accepting does not start checks until both peers exchange fresh signed revisions and readiness."
	case "v7-accept":
		title = "INTERACTIVE ACCEPT V7 REVIEW"
		description = "This signed Accept is bound to the exact v7 Invite transcript. Confirm the full responder identity before candidate refresh and bounded readiness begin."
	case "v5-invite":
		title = "INTERACTIVE INVITE V5 REVIEW"
		description = "This signed unpinned Invite contains a bounded ICE offer tied to its signed v4 transcript. ICE does not authenticate the participant or replace the existing session proof."
	case "v5-accept":
		title = "INTERACTIVE ACCEPT V5 REVIEW"
		description = "This signed Accept names the responder whose full Peer ID is shown below. Confirm that identity before ICE or fallback dials can begin."
	case "v4-invite":
		title = "INTERACTIVE INVITE V4 REVIEW"
		description = "This signed unpinned Invite names the initiator whose full Peer ID is shown below. Acceptance signs your identity; coordinator attempts remain session-bound and limited."
	case "v4-accept":
		title = "INTERACTIVE ACCEPT V4 REVIEW"
		description = "This signed Accept names the responder whose full Peer ID is shown below. Confirm that identity before the Core begins bounded connectivity checks."
	case "legacy-v1-invite":
		title = "INTERACTIVE INVITE V1 REVIEW"
		description = "This signed v1 Invite names the initiator whose Peer ID is shown below. Accepting creates the next legacy exchange message."
	case "legacy-v2-invite":
		title = "INTERACTIVE INVITE V2 REVIEW"
		description = "This signed v2 Invite names the initiator whose Peer ID is shown below. Accepting creates the existing signed v2 response."
	case "legacy-v2-candidate-update":
		title = "CANDIDATE UPDATE REVIEW"
		description = "The sender is an unverified claim until the Core checks the signature and transcript. Approval starts checks only after those validations pass."
	case "identity":
		title = "RESPONDER IDENTITY REVIEW"
		description = "This signed Accept is unpinned. Verify the exact responder Peer ID before authorizing connectivity checks."
	case "update":
		title = "CANDIDATE UPDATE REVIEW"
		description = "This signed update is bound to the existing session. New candidate hints are not dialed until you approve."
	}
	lines := []string{headingStyle.Render(title), "Peer ID  " + session.PeerID, "Session  " + session.ID, "State    " + session.State, fmt.Sprintf("Candidates %d · expires %s", session.CandidateCount, remainingDuration(session.ExpiresAt)), warningStyle.Render(description)}
	switch action.kind {
	case "v6-invite":
		lines = append(lines, "Y/Enter accepts this unpinned Invite and copies the signed Accept. Esc declines without creating a response.")
	case "v6-accept":
		lines = append(lines, "Y/Enter confirms this exact responder and starts bounded ICE checks with existing connectivity fallbacks. Esc declines without dialing.")
	case "v7-invite":
		lines = append(lines, "Y/Enter accepts this Invite and creates a signed Accept. Fresh candidate exchange and readiness use the same `connect <URL>` command.")
	case "v7-accept":
		lines = append(lines, "Y/Enter confirms this exact responder and creates a signed fresh candidate revision. No dial begins until both peers acknowledge readiness.")
	case "v5-invite":
		lines = append(lines, "Y/Enter accepts this unpinned Invite and copies the signed Accept. Esc declines without creating a response.")
	case "v5-accept":
		lines = append(lines, "Y/Enter confirms this exact responder and starts ICE-assisted checks with existing v4 fallbacks. Esc declines without dialing.")
	case "v4-invite":
		lines = append(lines, "Y/Enter accepts this unpinned Invite and copies the signed Accept. Esc declines without creating a response.")
	case "v4-accept":
		lines = append(lines, "Y/Enter confirms this exact responder and starts the bounded v4 lifecycle. Esc declines without dialing.")
	case "invite":
		lines = append(lines, "Y/Enter creates and copies the signed Accept, then starts the existing bounded checks.")
	case "legacy-v1-invite", "legacy-v2-invite":
		lines = append(lines, "Y/Enter creates the signed Accept for out-of-band delivery. Esc declines without creating a response.")
	case "legacy-v2-candidate-update":
		lines = append(lines, "Y/Enter submits this Update to the existing Core for validation and bounded checks. Esc leaves it unapplied.")
	case "identity":
		lines = append(lines, "Y/Enter confirms this exact identity and starts bounded checks. Esc declines without dialing.")
	case "update":
		lines = append(lines, "Y/Enter approves this update for bounded checks. Esc leaves it pending and unapproved.")
	}
	for i := range lines {
		lines[i] = truncateStyled(lines[i], width)
	}
	return []string{borderStyle.Width(max(1, width-2)).Render(strings.Join(lines, "\n"))}
}

func (m *model) coordinateCommand(id peer.ID) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 25*time.Second)
		defer cancel()
		session, err := m.core.CoordinatePeer(ctx, id)
		return coordinationResultMsg{session: session, err: err}
	}
}

func (m *model) pingAllCommand() tea.Cmd {
	commands := make([]tea.Cmd, 0)
	for _, id := range m.peerIDs {
		if info := m.peers[id]; info.Connected {
			m.addOutput("Pinging " + id.String() + "…")
			commands = append(commands, m.pingCommand(id))
		}
	}
	if len(commands) == 0 {
		m.addOutput("No connected participants to ping.")
	}
	return tea.Batch(commands...)
}

func (m *model) connectCommand(id peer.ID) tea.Cmd {
	if id == m.status.PeerID {
		m.addOutput(errorStyle.Render("Cannot connect to this node's own Peer ID. Choose another participant."))
		return nil
	}
	info, ok := m.peers[id]
	if !ok || len(info.Addresses) == 0 {
		m.addOutput(warningStyle.Render("Cannot connect: no known address for this participant."))
		return nil
	}
	if info.Connected {
		m.addOutput("Already connected to " + shortID(id) + ".")
		return nil
	}
	m.addOutput("Connecting to " + shortID(id) + "…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
		defer cancel()
		return connectResultMsg{peerID: id, err: m.core.Connect(ctx, id)}
	}
}

func (m *model) toggleSelectedRole() tea.Cmd {
	if m.selectedSetting == 7 || m.selectedSetting == 8 {
		m.restartPrevious = m.settings
		if m.selectedSetting == 7 {
			if m.settings.PortMappingMode == "enabled" {
				m.settings.PortMappingMode = "disabled"
			} else {
				m.settings.PortMappingMode = "enabled"
			}
		} else {
			m.settings.EnableLANDiscovery = !m.settings.EnableLANDiscovery
		}
		m.restartPrompt = true
		return nil
	}
	if m.selectedSetting == 3 {
		if m.rolePending {
			return nil
		}
		mode := m.status.STUN.Mode
		next := "enabled"
		if mode == "enabled" {
			next = "disabled"
		} else if mode == "disabled" {
			next = "auto"
		}
		m.rolePending = true
		m.addOutput("Setting Distributed STUN policy to " + next + "…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
			defer cancel()
			return roleResultMsg{role: "stun", mode: next, err: m.core.SetSTUNMode(ctx, next)}
		}
	}
	if m.selectedSetting >= 4 && m.selectedSetting <= 6 {
		controller, ok := m.core.(externalSTUNController)
		if !ok {
			m.addOutput(errorStyle.Render("External STUN settings are unavailable in this network core."))
			return nil
		}
		if m.rolePending {
			return nil
		}
		policy := m.status.ExternalSTUN.Policy
		if m.selectedSetting == 4 {
			switch policy.Mode {
			case "disabled":
				policy.Mode = "auto"
			case "auto":
				policy.Mode = "manual"
			default:
				policy.Mode = "disabled"
			}
		} else if m.selectedSetting == 5 {
			policy.AllowRussian = !policy.AllowRussian
		} else {
			policy.DenyRussian = !policy.DenyRussian
		}
		policy.CustomServers = slices.Clone(m.settings.ExternalSTUNProviders)
		m.rolePending = true
		m.addOutput("Updating External STUN policy…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
			defer cancel()
			err := controller.SetExternalSTUNPolicy(ctx, policy)
			return roleResultMsg{role: "external-stun", mode: policy.Mode, externalPolicy: &policy, err: err}
		}
	}
	if m.selectedSetting == 0 {
		m.addOutput("Peer is the required base role.")
		return nil
	}
	if m.rolePending {
		return nil
	}
	role := "bootstrap"
	if m.selectedSetting == 2 {
		role = "relay"
		mode := m.status.Relay.Mode
		if mode == "" {
			mode = "auto"
		}
		next := "enabled"
		if mode == "enabled" {
			next = "disabled"
		} else if mode == "disabled" {
			next = "auto"
		}
		m.rolePending = true
		m.addOutput("Setting Relay policy to " + next + "…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
			defer cancel()
			return roleResultMsg{role: "relay", mode: next, err: m.core.SetRelayMode(ctx, next)}
		}
	}
	enable := !slices.Contains(m.status.Roles, role)
	m.rolePending = true
	if enable {
		m.addOutput("Enabling " + roleLabel(role) + " role…")
	} else {
		m.addOutput("Disabling " + roleLabel(role) + " role…")
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, pingTimeout)
		defer cancel()
		var err error
		if enable {
			err = m.core.EnableRole(ctx, role)
		} else {
			err = m.core.DisableRole(ctx, role)
		}
		return roleResultMsg{role: role, enabled: enable, err: err}
	}
}

func (m *model) applyConnectResult(result connectResultMsg) {
	if result.err != nil {
		m.addOutput(errorStyle.Render(fmt.Sprintf("Connection failed: %s — %v", result.peerID, result.err)))
		return
	}
	m.addOutput(connectedStyle.Render("Connected to " + shortID(result.peerID) + "."))
	m.refresh()
}

func (m *model) applyEntryResult(result entryResultMsg) {
	if result.err != nil {
		m.addOutput(errorStyle.Render("Entry point connection failed: " + result.err.Error()))
	} else {
		m.addOutput(connectedStyle.Render("Connected through new entry point."))
	}
	m.refresh()
}

func (m *model) applyPingResult(result pingResultMsg) {
	info := m.peers[result.peerID]
	if result.err != nil {
		if errors.Is(result.err, context.DeadlineExceeded) {
			m.addOutput(warningStyle.Render(fmt.Sprintf("Ping timed out: %s", result.peerID)))
		} else {
			m.addOutput(errorStyle.Render(fmt.Sprintf("Ping failed: %s — %v", result.peerID, result.err)))
		}
		return
	}
	info.RTT = result.rtt
	info.LastActivity = time.Now()
	m.peers[result.peerID] = info
	m.addOutput(connectedStyle.Render(fmt.Sprintf("Ping succeeded: %s · %s", result.peerID, result.rtt)))
}

func (m *model) handleNetworkEvent(event node.Event) {
	now := time.Now()
	followLatest := len(m.events) == 0 || m.selectedEvent == len(m.events)-1
	m.events = append(m.events, formatEvent(now, event))
	if event.Kind == "interactive-v7-fast-path-identity-review" && event.InteractiveSession != nil && event.PeerID != "" {
		if parsed, err := invite.ParseInteractiveInviteV7URI(m.lastInvitationToken); err == nil && parsed.Core.SessionID == event.InteractiveSession.ID {
			m.pendingInvitationReview = &invitationReview{kind: "v7-invite", raw: m.lastInvitationToken,
				session: invite.InteractiveSession{ID: event.InteractiveSession.ID, ProtocolVersion: invite.InteractiveSessionV7Schema,
					PeerID: event.PeerID.String(), Direction: "initiator", State: "awaiting responder identity confirmation"}}
			m.addOutput(warningStyle.Render("Authenticated v7 contact established. Review the full responder Peer ID and press Y to authorize this Invite session; transport authentication alone is not session authorization."))
		}
	}
	switch event.Kind {
	case "interactive-v7-late-relay-candidate-needs-invite":
		m.addOutput(warningStyle.Render("A fresh local Relay reservation is ready, but a v7 responder cannot start a CandidateRevision. Create a new signed Invite from this Core so the recipient receives the current Relay candidate."))
	case "bootstrap-connected":
		m.bootstrapEverConnected = true
		m.bootstrapFailed = false
	case "bootstrap-disconnected", "bootstrap-connect-failed":
		m.bootstrapFailed = true
	}
	if len(m.events) > maxEventHistory {
		removed := len(m.events) - maxEventHistory
		m.events = append([]string(nil), m.events[removed:]...)
		m.selectedEvent = max(0, m.selectedEvent-removed)
	}
	if followLatest {
		m.selectedEvent = len(m.events) - 1
	}
	if event.PeerID != "" && event.PeerID != m.status.PeerID {
		m.assignPeer(event.PeerID)
		info := m.peers[event.PeerID]
		info.PeerID = event.PeerID
		if event.Kind == "connected" || event.Kind == "bootstrap-connected" {
			info.Connected = true
		}
		if event.Kind == "disconnected" || event.Kind == "bootstrap-disconnected" {
			info.Connected = false
		}
		if event.Kind == "ping-succeeded" {
			info.RTT = event.RTT
		}
		info.LastActivity = now
		m.peers[event.PeerID] = info
	}
	m.refresh()
}

func (m *model) refresh() {
	m.status = m.core.Snapshot()
	m.peerRecords = make(map[peer.ID]node.PeerRecord, len(m.status.PeerRecords))
	for _, record := range m.status.PeerRecords {
		id, err := peer.Decode(record.PeerID)
		if err == nil {
			m.peerRecords[id] = record
			m.assignPeer(id)
		}
	}
	if len(m.status.ListenAddresses) == 0 {
		m.selectedAddress = 0
		m.selectedAddressValue = ""
	} else {
		if m.selectedAddressValue == "" {
			m.selectedAddress = defaultAddressIndex(m.status.ListenAddresses)
		} else {
			for i, address := range m.status.ListenAddresses {
				if address == m.selectedAddressValue {
					m.selectedAddress = i
					break
				}
			}
		}
		m.selectedAddress = clamp(m.selectedAddress, 0, len(m.status.ListenAddresses)-1)
		m.selectedAddressValue = m.status.ListenAddresses[m.selectedAddress]
	}
	if m.status.BootstrapConnected {
		m.bootstrapEverConnected = true
		m.bootstrapFailed = false
	}
	presentPeers := make(map[peer.ID]struct{}, len(m.status.KnownPeers))
	for _, info := range m.status.KnownPeers {
		presentPeers[info.PeerID] = struct{}{}
		m.assignPeer(info.PeerID)
		if previous, ok := m.peers[info.PeerID]; ok {
			if info.RTT == 0 {
				info.RTT = previous.RTT
			}
			if info.LastActivity.IsZero() {
				info.LastActivity = previous.LastActivity
			}
		}
		m.peers[info.PeerID] = info
	}
	for id, info := range m.peers {
		if _, present := presentPeers[id]; present {
			continue
		}
		info.Connected = false
		info.ConnectionType = ""
		info.DirectConnections = 0
		info.RelayedConnections = 0
		info.ActivePaths = nil
		info.ActiveConnections = nil
		info.Recovery = node.PeerRecoveryStatus{}
		m.peers[id] = info
	}
	if m.chat != nil {
		for _, conversation := range m.chat.ChatConversations() {
			if id, err := peer.Decode(conversation.PeerID); err == nil {
				m.assignPeer(id)
			}
		}
	}
	chatPeers := m.chatPeerIDs()
	selectedChatPeerFound := false
	for _, id := range chatPeers {
		if id == m.selectedChatPeer {
			selectedChatPeerFound = true
			break
		}
	}
	if len(chatPeers) == 0 {
		m.selectedChatPeer = ""
		m.chatDialogOpen = false
	} else if !selectedChatPeerFound {
		m.selectedChatPeer = chatPeers[0]
		m.chatDialogOpen = false
	}
	if m.selectedPeer == "" && len(m.peerIDs) > 0 {
		m.selectedPeer = m.peerIDs[0]
	}
	if len(m.status.RoutingPeers) > 0 && peerIndexIn(m.status.RoutingPeers, m.selectedDHT) < 0 {
		m.selectedDHT = m.status.RoutingPeers[0]
	}
	if len(m.status.Routes) == 0 {
		m.selectedRoute = ""
	} else if m.routeIndex(m.selectedRoute) < 0 {
		m.selectedRoute = routeKey(m.status.Routes[0].Route)
	}
	if m.selectedEvent >= len(m.events) {
		m.selectedEvent = max(0, len(m.events)-1)
	}
	m.observeTopologyChanges()
	m.ensureTopologySelection()
	m.updateTopologyLayout(time.Now())
}

func (m *model) assignPeer(id peer.ID) {
	if id == "" || id == m.status.PeerID {
		return
	}
	if _, ok := m.peerNums[id]; ok {
		return
	}
	m.peerNums[id] = len(m.peerIDs) + 1
	m.peerIDs = append(m.peerIDs, id)
}

func (m model) resolvePeer(ref string) (peer.ID, error) {
	if number, err := strconv.Atoi(ref); err == nil {
		if number < 1 || number > len(m.peerIDs) {
			return "", fmt.Errorf("Unknown participant number %d.", number)
		}
		return m.peerIDs[number-1], nil
	}
	id, err := peer.Decode(ref)
	if err != nil {
		return "", fmt.Errorf("Invalid participant number or Peer ID.")
	}
	return id, nil
}

func (m model) peerRows() []peerRow {
	rows := make([]peerRow, 0, len(m.peerIDs))
	for _, id := range m.peerIDs {
		info, ok := m.peers[id]
		if !ok {
			info.PeerID = id
		}
		rows = append(rows, peerRow{info: info, index: m.peerNums[id]})
	}
	return rows
}

func (m model) peerIndex(id peer.ID) int { return peerIndexIn(m.peerIDs, id) }

func peerIndexIn(ids []peer.ID, id peer.ID) int {
	for i, candidate := range ids {
		if candidate == id {
			return i
		}
	}
	return -1
}

func routeKey(route node.RouteCandidate) string {
	return route.Destination + "|" + route.NextHop + "|" + route.Plane + "|" + route.LocalTransport
}

func (m model) routeIndex(key string) int {
	for i, entry := range m.status.Routes {
		if routeKey(entry.Route) == key {
			return i
		}
	}
	return -1
}

func visibleDetail(lines []string, scroll, pageSize int) []string {
	if len(lines) <= pageSize {
		return lines
	}
	start := clamp(scroll, 0, max(0, len(lines)-pageSize))
	end := min(len(lines), start+pageSize)
	visible := append([]string(nil), lines[start:end]...)
	if start > 0 {
		visible = append([]string{mutedStyle.Render(fmt.Sprintf("↑ %d earlier lines", start))}, visible...)
	}
	if end < len(lines) {
		visible = append(visible, mutedStyle.Render(fmt.Sprintf("↓ %d more lines", len(lines)-end)))
	}
	return visible
}

func peerClass(info node.PeerSummary, record node.PeerRecord) string {
	if info.Connected {
		return "connected"
	}
	switch record.Confidence {
	case "indirect":
		return "indirect"
	case "historical":
		return "historical"
	case "direct":
		return "known"
	default:
		return "known"
	}
}

func updatedString(at time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	return at.Local().Format("2006-01-02 15:04:05")
}

func nonempty(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}
func joined(values []string) string {
	if len(values) == 0 {
		return "none known"
	}
	return strings.Join(values, ", ")
}

func clamp(value, low, high int) int {
	return min(high, max(low, value))
}

func (m model) participantCount() int { return len(m.peerIDs) }

func (m model) connectedParticipantCount() int {
	count := 0
	for _, row := range m.peerRows() {
		if row.info.Connected {
			count++
		}
	}
	return count
}

func (m *model) addOutput(line string) {
	m.output = append(m.output, line)
	if len(m.output) > maxOutputHistory {
		m.output = append([]string(nil), m.output[len(m.output)-maxOutputHistory:]...)
	}
}

func (m model) bootstrapStatus() string {
	if m.status.BootstrapPeer == "" {
		if m.status.Mode == "bootstrap" {
			return "entry point"
		}
		return "not configured"
	}
	if m.status.BootstrapConnected {
		return "connected"
	}
	if m.bootstrapEverConnected || m.bootstrapFailed {
		if m.status.BootstrapError != "" {
			return "retrying: " + m.status.BootstrapError
		}
		return "retrying"
	}
	if m.status.BootstrapError != "" {
		return "retrying: " + m.status.BootstrapError
	}
	return "connecting"
}

func (m model) renderTabs(width int) []string {
	if width < 80 {
		label := fmt.Sprintf("←  %s  →   %d/%d", tabNames[m.activeTab], m.activeTab+1, tabCount)
		return []string{lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render(truncateText(label, width)), mutedStyle.Render(strings.Repeat("─", max(1, width-1)))}
	}
	items := make([]string, 0, len(tabNames))
	for i, name := range tabNames {
		style := mutedStyle
		if tab(i) == m.activeTab {
			style = lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Underline(true)
		}
		if m.focusTabs && tab(i) == m.activeTab {
			style = style.Reverse(true)
		}
		items = append(items, style.Render(" "+name+" "))
	}
	formatWindow := func(start, end int) string {
		visible := make([]string, 0, end-start+2)
		if start > 0 {
			visible = append(visible, mutedStyle.Render("…"))
		}
		visible = append(visible, items[start:end]...)
		if end < len(items) {
			visible = append(visible, mutedStyle.Render("…"))
		}
		return strings.Join(visible, "  ")
	}
	start, end := int(m.activeTab), int(m.activeTab)+1
	for {
		changed := false
		if start > 0 && lipgloss.Width(formatWindow(start-1, end)) <= width {
			start--
			changed = true
		}
		if end < len(items) && lipgloss.Width(formatWindow(start, end+1)) <= width {
			end++
			changed = true
		}
		if !changed {
			break
		}
	}
	return []string{truncateStyled(formatWindow(start, end), width), mutedStyle.Render(strings.Repeat("─", max(1, width-1)))}
}

func (m model) renderOverview(width int) []string {
	bootstrap := m.bootstrapStatus()
	statusStyle := connectedStyle
	if strings.HasPrefix(bootstrap, "retrying") || bootstrap == "connecting" {
		statusStyle = warningStyle
	}
	if bootstrap == "not configured" || bootstrap == "entry point" {
		statusStyle = mutedStyle
	}
	controlStatus := warningStyle.Render("unavailable")
	if m.status.ControlReady {
		controlStatus = connectedStyle.Render("ready")
	}
	roles := strings.Join(m.status.Roles, ", ")
	if roles == "" {
		roles = "unknown"
	}
	recovery := fmt.Sprintf("Recovery  %s · %d candidates", nonempty(m.status.Recovery.State), m.status.Recovery.Candidates)
	if !m.status.Recovery.NextAttempt.IsZero() {
		recovery += " · next retry " + m.status.Recovery.NextAttempt.Local().Format("15:04")
	}
	lines := []string{
		headingStyle.Render("LOCAL NODE"),
		fmt.Sprintf("%s · %s", colorTextStyle.Render(nonempty(m.status.Mode)), colorTextStyle.Render(roles)),
		fmt.Sprintf("Participants  %d connected · %d known", m.connectedParticipantCount(), m.participantCount()),
		"Control  " + controlStatus + " · Bootstrap " + statusStyle.Render(bootstrap),
		"Network  " + reachabilityStyle(m.status.Reachability) + fmt.Sprintf(" · IPv4 %s · IPv6 %s", nonempty(m.status.IPv4Reachability), nonempty(m.status.IPv6Reachability)),
		recovery,
		"Relay  " + nonempty(m.status.Relay.ServiceStatus) + fmt.Sprintf(" · %d reservations · %d/%d circuits", m.status.Relay.Reservations, m.status.Relay.Circuits, m.status.Relay.Limits.MaxCircuits),
		"Inbound via Relay  " + relayClientOverview(m.status.Relay.Client),
		fmt.Sprintf("Routes  %d candidates", len(m.status.Routes)),
	}
	if m.status.Recovery.LastError != "" {
		lines = append(lines, warningStyle.Render("Recovery issue  "+truncateText(m.status.Recovery.LastError, max(12, width-18))))
	}
	return lines
}

func relayClientOverview(snapshot node.RelayClientSnapshot) string {
	switch snapshot.Status {
	case "ready":
		return fmt.Sprintf("Ready · %d active reservation(s) · %d eligible address(es)", snapshot.EligibleReservations, snapshot.CandidateAddresses)
	case "not-required":
		return "Not required · public reachability confirmed"
	case "unavailable":
		return "Unavailable · " + nonempty(snapshot.Reason)
	default:
		return "Unknown · " + nonempty(snapshot.Reason)
	}
}

func autoRelayEligibilityLabel(snapshot node.RelaySnapshot) string {
	if snapshot.Mode != "auto" {
		return "not in Auto mode"
	}
	if snapshot.PolicyEligible {
		return "eligible"
	}
	return nonempty(snapshot.PolicyReason)
}

func activeCoordinationCount(sessions []coordination.Session) int {
	count := 0
	for _, session := range sessions {
		if session.State != coordination.StateConnected && session.State != coordination.StateFailed && session.State != coordination.StateCancelled && session.State != coordination.StateExpired {
			count++
		}
	}
	return count
}

func recoveryErrorSuffix(message string) string {
	if message == "" {
		return ""
	}
	return " · " + truncateText(message, 36)
}

func coordinationSummary(sessions []coordination.Session, stats coordination.Stats) string {
	active, succeeded := 0, 0
	var latest coordination.Session
	for _, session := range sessions {
		if latest.ID == "" || session.StartedAt.After(latest.StartedAt) {
			latest = session
		}
		switch session.State {
		case coordination.StateConnected:
			succeeded++
		case coordination.StateFailed, coordination.StateCancelled, coordination.StateExpired:
		default:
			active++
		}
	}
	detail := fmt.Sprintf("%d active · %d succeeded · sessions failed %d · requests rejected %d · candidates usable %d · candidates rejected %d", active, succeeded, stats.FailedSessions, stats.RejectedRequests, stats.Candidates.Accepted, stats.Candidates.Rejected)
	if latest.ID != "" {
		transport := latest.Transport
		if transport == "" {
			transport = "pending"
		}
		detail += fmt.Sprintf(" · last %s · %s · %d candidates · coordinator %s · %d attempts", latest.State, transport, latest.CandidateCount, shortID(peer.ID(latest.Coordinator)), latest.Attempted)
		if latest.LastError != "" {
			detail += " · " + latest.LastError
		}
	}
	if stats.LastRejected != "" && time.Since(stats.LastRejectedAt) < 5*time.Minute {
		detail += " · last rejected request: " + stats.LastRejected
	}
	if len(stats.Candidates.Reasons) > 0 && stats.Candidates.Accepted == 0 {
		detail += " · candidate filter: " + strings.Join(stats.Candidates.Reasons, "; ")
	}
	return detail
}

func advertisedSource(entries []node.AddressReachability, address string) string {
	for _, entry := range entries {
		if entry.Address == address {
			if entry.Source == "stale" {
				return "stale AutoNAT v2 result"
			}
			if entry.Source == "autonat-v2" && entry.Status == "public" {
				return "AutoNAT v2 confirmed"
			}
			if strings.Contains(address, "/p2p-circuit") {
				return "relay address"
			}
			return "libp2p advertised"
		}
	}
	return "libp2p advertised"
}

func (m model) addressCheck(address string) string {
	for _, entry := range m.status.AddressReachability {
		if entry.Address == address {
			return nonempty(entry.Status)
		}
	}
	for _, entry := range m.status.AdvertisedAddresses {
		if entry.Address == address {
			return nonempty(entry.Status)
		}
	}
	return "unknown"
}

func checkedTime(at time.Time) string {
	if at.IsZero() {
		return "—"
	}
	return at.Local().Format("2006-01-02 15:04:05")
}

func enabledLabel(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

func portMappingLabel(mode string) string {
	if mode == "enabled" || mode == "disabled" {
		return mode
	}
	return config.DefaultPortMappingMode
}

func externalProviderSummary(policy node.ExternalSTUNPolicy) string {
	automatic, optional, russian := []string{}, []string{}, []string{}
	for _, provider := range node.ExternalSTUNProviderCatalog() {
		switch provider.Group {
		case node.ExternalSTUNGroupAutomatic:
			automatic = append(automatic, provider.Operator)
		case node.ExternalSTUNGroupOptional:
			optional = append(optional, provider.Operator)
		case node.ExternalSTUNGroupRussian:
			russian = append(russian, provider.Operator)
		}
	}
	providers := []string{"Auto: " + strings.Join(uniqueStrings(automatic), ", "), "optional/manual: " + strings.Join(uniqueStrings(optional), ", "), "RU: " + strings.Join(russian, ", ")}
	for _, raw := range policy.CustomServers {
		label := strings.TrimPrefix(raw, "ru@")
		if isRussianExternalProvider(raw) {
			label += " (RU)"
		}
		providers = append(providers, label)
	}
	providers = append(providers, "custom providers are manual only")
	if policy.DenyRussian {
		return strings.Join(providers, ", ") + " · Russian blocked"
	}
	if !policy.AllowRussian {
		return strings.Join(providers, ", ") + " · Russian off"
	}
	return strings.Join(providers, ", ")
}

func uniqueStrings(values []string) []string {
	if len(values) < 2 {
		return values
	}
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func isRussianExternalProvider(raw string) bool {
	if strings.HasPrefix(raw, "ru@") {
		return true
	}
	host, _, err := net.SplitHostPort(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "stun.sipnet.net", "stun.sipnet.ru", "mangosip.ru", "stun.rtc.yandex.net":
		return true
	default:
		return false
	}
}

func reachabilityStyle(status string) string {
	switch status {
	case "public":
		return connectedStyle.Render(status)
	case "private", "unreachable":
		return warningStyle.Render(status)
	default:
		return mutedStyle.Render(nonempty(status))
	}
}

func (m model) renderPeerTable(width int) []string {
	rows := m.peerRows()
	lines := []string{headingStyle.Render("PARTICIPANTS") + mutedStyle.Render(fmt.Sprintf("  %d known · %d connected", len(rows), m.connectedParticipantCount()))}
	if len(rows) == 0 {
		return append(lines, mutedStyle.Render("No participants discovered yet."))
	}
	if width < 78 {
		lines = append(lines, mutedStyle.Render("#   PEER ID        IP:PORT       STATE    RTT"))
	} else {
		idxW, idW, addressW, statusW, rttW, activeW := 3, 13, 24, 10, 7, 8
		lines = append(lines, mutedStyle.Render(tableLine("#", "PEER ID", "IP:PORT", "STATE", "RTT", "ACTIVE", idxW, idW, addressW, statusW, rttW, activeW)))
	}
	maxRows := max(1, m.height-12)
	start := visibleStart(m.peerIndex(m.selectedPeer), len(rows), maxRows)
	end := min(len(rows), start+maxRows)
	for i := start; i < end; i++ {
		row := rows[i]
		class := peerClass(row.info, m.peerRecords[row.info.PeerID])
		if row.info.Connected && row.info.DirectConnections > 0 && row.info.RelayedConnections > 0 {
			class = "mixed"
		} else if row.info.Connected && row.info.ConnectionType == "Relayed" {
			class = "relayed"
		} else if row.info.Connected {
			class = "direct"
		}
		stateStyle := disconnectedStyle
		if class == "direct" || class == "relayed" || class == "mixed" {
			stateStyle = connectedStyle
		} else if class == "indirect" {
			stateStyle = warningStyle
		}
		address := compactAddress(preferredPeerAddress(row.info))
		if !row.info.Connected && preferredPeerAddressStatus(row.info) == "candidate · unverified" {
			address += " ?"
		}
		line := fmt.Sprintf("%02d  %-13s  %-24s  %-10s  %-7s  %s", row.index, shortID(row.info.PeerID), truncateText(address, 24), class, durationString(row.info.RTT), activityString(row.info.LastActivity))
		if width < 78 {
			shortClass := class
			if class == "historical" {
				shortClass = "history"
			}
			line = fmt.Sprintf("%02d  %-13s  %-14s  %-8s  %s", row.index, shortID(row.info.PeerID), truncateText(address, 14), shortClass, durationString(row.info.RTT))
			class = shortClass
		}
		line = truncateStyled(line, width)
		line = strings.Replace(line, class, stateStyle.Render(class), 1)
		if row.info.PeerID == m.selectedPeer {
			line = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + strings.TrimSpace(line))
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	if start > 0 {
		lines = append([]string{mutedStyle.Render(fmt.Sprintf("↑ %d earlier", start))}, lines...)
	}
	if end < len(rows) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more", len(rows)-end)))
	}
	if m.selectedPeer != "" {
		lines = append(lines, mutedStyle.Render("Selected "+shortID(m.selectedPeer)+" · Enter details · Y copy address"))
	}
	return lines
}

func (m model) renderPeerDetails(width int, id peer.ID) []string {
	info := m.peers[id]
	record := m.peerRecords[id]
	if len(info.Addresses) == 0 {
		info.Addresses = record.Addresses
	}
	lines := []string{headingStyle.Render("PARTICIPANT DETAILS")}
	lines = append(lines, wrapText("Peer ID        "+id.String(), width-2)...)
	lines = append(lines, "Status         "+connectionStatusStyle(info.Connected), "Knowledge      "+peerClass(info, record), "RTT            "+durationString(info.RTT), "Last activity  "+activityString(info.LastActivity))
	lines = append(lines, "Connection     "+nonempty(info.ConnectionType))
	for _, connection := range info.ActiveConnections {
		securityProtocol := connection.SecurityProtocol
		if securityProtocol == "" {
			securityProtocol = "not reported"
			if connection.ConnectionType == "Relayed" {
				securityProtocol = "not reported (circuit)"
			}
		}
		lines = append(lines, fmt.Sprintf("Security       %s · %s %s", securityProtocol, connection.ConnectionType, connection.Transport))
	}
	for _, path := range info.ActivePaths {
		lines = append(lines, wrapText("Active path    "+path, width-2)...)
	}
	lines = append(lines, fmt.Sprintf("Links          %d direct · %d relayed", info.DirectConnections, info.RelayedConnections))
	if info.Recovery.CurrentStrategy != "" {
		lines = append(lines, "Current path   "+info.Recovery.CurrentStrategy)
	}
	if info.Recovery.SelectedTransport != "" {
		lines = append(lines, "Transport      "+info.Recovery.SelectedTransport)
	}
	if info.Recovery.LastSuccessfulStrategy != "" {
		lines = append(lines, "Last success   "+info.Recovery.LastSuccessfulStrategy)
	}
	if info.Recovery.AddressLookupStatus != "" {
		lines = append(lines, wrapText("DHT refresh    "+info.Recovery.AddressLookupStatus, width-2)...)
	}
	if !info.Recovery.LastAddressLookup.IsZero() {
		lines = append(lines, "Refresh time   "+updatedString(info.Recovery.LastAddressLookup))
	}
	if !info.Recovery.NextAddressLookup.IsZero() {
		lines = append(lines, "Next refresh   "+updatedString(info.Recovery.NextAddressLookup))
	}
	if info.Recovery.LastError != "" {
		lines = append(lines, wrapText("Last failure   "+info.Recovery.LastError, width-2)...)
	}
	if info.Recovery.LastFailureClass != "" {
		lines = append(lines, "Failure class  "+info.Recovery.LastFailureClass)
	}
	if !info.Recovery.NextAttempt.IsZero() {
		lines = append(lines, "Next attempt   "+updatedString(info.Recovery.NextAttempt))
	}
	if info.Recovery.CoordinationSession != "" {
		lines = append(lines, wrapText("Coordination   "+info.Recovery.CoordinationSession, width-2)...)
	}
	if info.UpgradeStatus != "" {
		lines = append(lines, wrapText("Last DCUtR     "+info.UpgradeStatus, width-2)...)
	}
	addressesObservedAt := record.AddressesObservedAt
	if addressesObservedAt.IsZero() {
		addressesObservedAt = record.LastSeen
	}
	for _, line := range []string{
		"Version        " + nonempty(record.Version),
		"Roles          " + joined(record.Roles),
		"Capabilities   " + joined(record.Capabilities),
		"Transports     " + joined(record.Transports),
		"Control prot.  " + joined(record.ControlProtocols),
		"Proxy prot.    " + joined(record.ProxyProtocols),
		"Source         " + nonempty(record.Source),
		fmt.Sprintf("Revision       %d", record.Revision),
		"Last update    " + updatedString(record.LastSeen),
		"Address update " + updatedString(addressesObservedAt),
	} {
		lines = append(lines, wrapText(line, width-2)...)
	}
	lines = append(lines, headingStyle.Render("KNOWN ADDRESSES"))
	if len(info.AddressDetails) > 0 {
		for _, entry := range info.AddressDetails {
			lines = append(lines, wrapText(entry.Status+" · "+entry.Source, width-4)...)
			lines = append(lines, wrapAddress(entry.Address, width-4)...)
		}
	} else if len(info.Addresses) == 0 {
		lines = append(lines, mutedStyle.Render("No known addresses."))
	} else {
		for _, address := range info.Addresses {
			lines = append(lines, wrapText("unverified hint", width-4)...)
			lines = append(lines, wrapAddress(address, width-4)...)
		}
	}
	lines = append(lines, mutedStyle.Render("P ping · C connect · Y copy first address · Esc back"))
	return lines
}

func (m model) renderRoutes(width int) []string {
	routes := m.status.Routes
	lines := []string{headingStyle.Render("ROUTE CANDIDATES") + mutedStyle.Render(fmt.Sprintf("  %d entries · no user traffic forwarding", len(routes)))}
	if len(routes) == 0 {
		return append(lines, mutedStyle.Render("No route candidates available yet."))
	}
	tiny := width < 58
	compact := width < 92
	if tiny {
		lines = append(lines, mutedStyle.Render("STATUS     DEST → NEXT"))
	} else if compact {
		lines = append(lines, mutedStyle.Render("DESTINATION  NEXT HOP     TRANSPORT     PLANE HOPS COST STATUS"))
	} else {
		lines = append(lines, mutedStyle.Render("DESTINATION    NEXT HOP       TRANSPORT          PLANE    HOPS  COST   STATUS"))
	}
	maxRows := max(1, m.height-11)
	if tiny {
		maxRows = max(1, maxRows/2)
	}
	start := visibleStart(m.routeIndex(m.selectedRoute), len(routes), maxRows)
	end := min(len(routes), start+maxRows)
	for i := start; i < end; i++ {
		entry := routes[i]
		route := entry.Route
		status := entry.Status
		if compact && status == "unavailable" {
			status = "unavail"
		}
		line := fmt.Sprintf("%-13s  %-13s  %-18s  %-7s  %4d  %5d  %-11s", shortTextID(route.Destination, 13), shortTextID(route.NextHop, 13), truncateText(nonempty(route.LocalTransport), 18), route.Plane, route.Hops, route.Cost, status)
		if compact {
			line = fmt.Sprintf("%-11s  %-11s  %-12s  %-5s %4d %4d %-9s", shortTextID(route.Destination, 11), shortTextID(route.NextHop, 11), truncateText(nonempty(route.LocalTransport), 12), route.Plane, route.Hops, route.Cost, status)
		}
		line = truncateText(line, width-2)
		style := mutedStyle
		if entry.Status == "direct" {
			style = connectedStyle
		} else if entry.Status == "candidate" {
			style = warningStyle
		} else if entry.Status == "unavailable" {
			style = errorStyle
		}
		if tiny {
			first := fmt.Sprintf("%-9s %s→%s", status, shortTextID(route.Destination, 5), shortTextID(route.NextHop, 5))
			first = strings.Replace(first, status, style.Render(status), 1)
			if routeKey(route) == m.selectedRoute {
				first = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + first)
			} else {
				first = "  " + first
			}
			second := fmt.Sprintf("    %s · %s · %dh · %d", strings.TrimPrefix(nonempty(route.LocalTransport), "libp2p-"), route.Plane, route.Hops, route.Cost)
			lines = append(lines, first, mutedStyle.Render(truncateText(second, width-2)))
			continue
		}
		line = strings.Replace(line, status, style.Render(status), 1)
		if routeKey(route) == m.selectedRoute {
			line = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + strings.TrimSpace(line))
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	if start > 0 {
		lines = append([]string{mutedStyle.Render(fmt.Sprintf("↑ %d earlier", start))}, lines...)
	}
	if end < len(routes) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more", len(routes)-end)))
	}
	lines = append(lines, mutedStyle.Render("↑/↓ select · Enter details · candidates do not forward traffic"))
	return lines
}

func (m model) renderRouteDetails(width int, key string) []string {
	index := m.routeIndex(key)
	if index < 0 {
		return []string{headingStyle.Render("ROUTE DETAILS"), mutedStyle.Render("Route no longer available. Esc to return.")}
	}
	entry := m.status.Routes[index]
	route := entry.Route
	statusLine := warningStyle.Render("Candidate only · no multi-hop traffic forwarding")
	if entry.Status == "direct" {
		statusLine = connectedStyle.Render("Verified direct Control Plane connection")
	} else if entry.Status == "stale" || entry.Status == "unavailable" {
		statusLine = errorStyle.Render("No usable route · no multi-hop traffic forwarding")
	}
	lines := []string{headingStyle.Render("ROUTE DETAILS"), statusLine}
	for _, line := range []string{
		"Destination    " + route.Destination,
		"Next hop       " + route.NextHop,
		"Local transport  " + nonempty(route.LocalTransport),
		"Plane          " + route.Plane,
		fmt.Sprintf("Hops           %d", route.Hops),
		fmt.Sprintf("Cost           %d", route.Cost),
		"Status         " + entry.Status,
		"Source         " + nonempty(route.Source),
		fmt.Sprintf("Revision       %d", route.Revision),
		"Expires        " + updatedString(route.Expires),
		"Path vector    " + joined(route.Path),
	} {
		lines = append(lines, wrapText(line, width-2)...)
	}
	lines = append(lines, mutedStyle.Render("↑/↓ scroll · Esc back"))
	return lines
}

func shortTextID(value string, width int) string { return truncateText(value, width) }

func (m model) renderDHT(width int) []string {
	peers := m.status.RoutingPeers
	lines := []string{headingStyle.Render("DHT ROUTING TABLE") + mutedStyle.Render(fmt.Sprintf("  %d peers", len(peers)))}
	if len(peers) == 0 {
		return append(lines, mutedStyle.Render("No routing peers available yet."))
	}
	maxRows := max(1, m.height-10)
	selected := peerIndexIn(peers, m.selectedDHT)
	start := visibleStart(selected, len(peers), maxRows)
	end := min(len(peers), start+maxRows)
	for i := start; i < end; i++ {
		id := peers[i]
		info := m.peers[id]
		state := "known"
		if info.Connected {
			state = "connected"
		}
		line := fmt.Sprintf("%02d  %-20s  %-24s  %s", i+1, shortID(id), compactAddress(preferredPeerAddress(info)), state)
		if id == m.selectedDHT {
			line = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + strings.TrimSpace(truncateText(line, width-2)))
		} else {
			line = "  " + truncateText(line, width-2)
		}
		lines = append(lines, line)
	}
	if end < len(peers) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d more", len(peers)-end)))
	}
	lines = append(lines, mutedStyle.Render("↑↓ navigate · Enter peer details"))
	return lines
}

func (m model) renderEventList(width int) []string {
	lines := []string{headingStyle.Render("NETWORK EVENTS") + mutedStyle.Render(fmt.Sprintf("  %d / %d", len(m.events), maxEventHistory))}
	if len(m.events) == 0 {
		return append(lines, mutedStyle.Render("No network events yet."))
	}
	maxRows := max(1, m.height-10)
	start := visibleStart(m.selectedEvent, len(m.events), maxRows)
	end := min(len(m.events), start+maxRows)
	for i := start; i < end; i++ {
		line := truncateStyled(m.events[i], width)
		if i == m.selectedEvent {
			line = lipgloss.NewStyle().Foreground(colorAccent).Render("› " + line)
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	if end < len(m.events) {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("↓ %d newer", len(m.events)-end)))
	}
	return lines
}

func (m model) renderSettings(width int) []string {
	width = max(16, width)
	bootstrap := "inactive"
	if slices.Contains(m.status.Roles, "bootstrap") {
		bootstrap = "active"
	}
	relay := "inactive"
	if slices.Contains(m.status.Roles, "relay") {
		relay = "active"
	}
	if m.rolePending {
		if m.selectedSetting == 1 {
			bootstrap = "updating…"
		} else if m.selectedSetting == 2 {
			relay = "updating…"
		}
	}
	relayMode := nonempty(m.status.Relay.Mode)
	if relayMode == "unknown" {
		relayMode = "auto"
	}
	external := m.status.ExternalSTUN.Policy
	if external.Mode == "" {
		external.Mode = m.settings.ExternalSTUNMode
	}
	if external.Mode == "" {
		external.Mode = "auto"
	}
	styleSetting := func(index int, line string) string {
		if m.selectedSetting == index {
			return lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render("› " + strings.TrimLeft(line, " ›"))
		}
		return "  " + strings.TrimLeft(line, " ")
	}
	lines := []string{
		headingStyle.Render("SETTINGS · LIVE CONTROLS"),
		"  Clock · local " + nonempty(m.status.Clock.Status) + " · peers " + nonempty(m.status.Clock.PeerState) + " · UTC unanchored",
		headingStyle.Render("ROLES"),
		styleSetting(0, "Peer · active (required)"),
		styleSetting(1, "Bootstrap · "+bootstrap+" · Enter toggle"),
		styleSetting(2, "Relay · "+relay+" · "+relayMode+" policy · Enter cycle"),
		headingStyle.Render("CONNECTIVITY"),
		styleSetting(3, "Distributed STUN · "+nonempty(m.status.STUN.Mode)+" · Enter cycle"),
		"  STUN status · " + nonempty(m.status.STUN.ServiceStatus),
		styleSetting(4, "External STUN · "+external.Mode+" · Enter cycle"),
		styleSetting(5, "Russian providers · "+enabledLabel(external.AllowRussian)+" · Enter toggle"),
		styleSetting(6, "Deny Russian · "+enabledLabel(external.DenyRussian)+" · Enter toggle"),
		styleSetting(7, "Port Mapping · "+portMappingLabel(m.settings.PortMappingMode)+" · restart required"),
		styleSetting(8, "LAN Discovery · "+enabledLabel(m.settings.EnableLANDiscovery)+" · restart required"),
		mutedStyle.Render("M switches profile · D toggles details · Enter edits selected setting"),
	}
	if m.restartPrompt {
		lines[len(lines)-1] = warningStyle.Render("Restart Core? Y/Enter confirm · N/Esc cancel")
	}
	for index := range lines {
		lines[index] = truncateStyled(lines[index], width)
	}
	if !m.settingsDetails {
		return lines
	}
	controlStatus := "unavailable"
	if m.status.ControlReady {
		controlStatus = "active"
	}
	dhtStatus := "not serving"
	if m.status.DHTServing {
		dhtStatus = "serving"
	}
	lines = append(lines,
		headingStyle.Render("CLOCK DIAGNOSTICS · LOCAL ONLY"),
		"Local clock · "+nonempty(m.status.Clock.Status),
		"Peer estimate · "+nonempty(m.status.Clock.PeerState),
		"Local wall · "+clockWallLabel(m.status.Clock.LocalWall),
		"Monotonic elapsed · "+m.status.Clock.MonotonicElapsed.Round(time.Second).String(),
		"Peer-relative offset · "+clockDurationLabel(m.status.Clock.EstimatedOffset),
		"Measurement uncertainty · "+clockDurationLabel(m.status.Clock.Uncertainty),
		fmt.Sprintf("Authenticated peer IDs · %d · independence unproven", m.status.Clock.PeerSources),
		fmt.Sprintf("Observations · %d accepted · %d rejected", m.status.Clock.AcceptedObservations, m.status.Clock.RejectedObservations),
		fmt.Sprintf("Conflicting sources · %d", m.status.Clock.ConflictingSources),
		"Last peer measurement · "+clockWallLabel(m.status.Clock.LastPeerObservation),
		"Trusted UTC anchor · "+enabledLabel(m.status.Clock.UTCAnchored),
		"Confidence · "+nonempty(m.status.Clock.Confidence),
		"Source · "+nonempty(m.status.Clock.SourceProvenance),
		"Trusted time sync · "+clockWallLabel(m.status.Clock.LastSuccessfulSync),
		fmt.Sprintf("Detected clock jumps · %d", m.status.Clock.DetectedJumps),
		"Last jump · "+clockJumpLabel(m.status.Clock.LastJumpAt, m.status.Clock.LastJumpDelta),
		mutedStyle.Render("Peer agreement is untrusted and never verifies UTC; suspect reports cannot be independently identified."),
		mutedStyle.Render("Peer offsets do not affect TLS, Invite expiry, authorization, or system time."),
		mutedStyle.Render("Network delay asymmetry contributes at least half path RTT to uncertainty."),
		headingStyle.Render("TECHNICAL DETAILS · READ ONLY"),
		"Port Mapping · "+portMappingLabel(m.settings.PortMappingMode)+" · restart required",
		"LAN Discovery · "+enabledLabel(m.settings.EnableLANDiscovery)+" · restart required",
		mutedStyle.Render("Select either item and press Enter; confirm the Core restart to apply."),
		headingStyle.Render("RELAY LIMITS · RESTART TO CHANGE"),
		fmt.Sprintf("Reservations · %d max", m.status.Relay.Limits.MaxReservations),
		fmt.Sprintf("Circuits · %d total · %d per peer", m.status.Relay.Limits.MaxCircuits, m.status.Relay.Limits.MaxCircuitsPerPeer),
		"Reservation TTL · "+m.status.Relay.Limits.ReservationTTL.String(),
		"Duration · "+m.status.Relay.Limits.CircuitDuration.String(),
		fmt.Sprintf("Data · %d bytes per direction", m.status.Relay.Limits.CircuitBytes),
		mutedStyle.Render("Limits are startup-only; existing sessions are not evicted."),
		headingStyle.Render("NETWORK STATUS"),
		"Node mode · "+m.status.Mode,
		"Bootstrap · "+m.bootstrapStatus(),
		"Control · "+controlStatus+fmt.Sprintf(" · revision %d", m.status.ControlRevision),
		"DHT · "+dhtStatus,
		"DHT protocol · "+node.DHTProtocolPrefix,
		"Discovery · "+node.DiscoveryNamespace,
		"Distributed STUN · "+nonempty(m.status.STUN.ServiceStatus),
		"External providers · "+externalProviderSummary(external),
		mutedStyle.Render("STUN results are hints, not proof of reachability."),
		mutedStyle.Render("External STUN providers receive your IP, UDP port, and request time."),
		headingStyle.Render("IDENTITY & ADDRESSES"),
		"Identity file",
	)
	lines = append(lines, wrapText(m.settings.IdentityPath, width-2)...)
	lines = append(lines, "Bootstrap peer ID")
	lines = append(lines, wrapText(peerIDOrNone(m.status.BootstrapPeer), width-2)...)
	lines = append(lines, "Listen addresses")
	for _, address := range m.settings.ListenAddresses {
		lines = append(lines, wrapAddress(address, width-2)...)
	}
	if m.settings.BootstrapPeer != "" {
		lines = append(lines, "Bootstrap multiaddress")
		lines = append(lines, wrapAddress(m.settings.BootstrapPeer, width-2)...)
	}
	for index := range lines {
		lines[index] = truncateStyled(lines[index], width)
	}
	return lines
}

func clockDurationLabel(value *time.Duration) string {
	if value == nil {
		return "unknown"
	}
	return value.String()
}

func clockWallLabel(value time.Time) string {
	if value.IsZero() {
		return "unknown"
	}
	return value.Local().Format("2006-01-02 15:04:05 MST")
}

func clockJumpLabel(at time.Time, delta time.Duration) string {
	if at.IsZero() {
		return "none detected"
	}
	return fmt.Sprintf("%s · %s wall/monotonic difference", clockWallLabel(at), delta)
}

func (m model) renderHelp(width int) []string {
	lines := []string{headingStyle.Render("KEYBOARD HELP"), "ARROWS      Switch tabs and move through lists", "Enter       Open selection or confirm", "Esc         Go back or close the current view", "Y           Copy address/link; on YOU offer a manual invite", "MORE COMMANDS", "PgUp/PgDn   Scroll Overview and command output by page", "Tab         Move focus to or from the tab strip", "Shift+Tab   Move focus backwards", "P           Ping selected participant", "A           Ping all connected participants", "C           Connect selected peer; on YOU enter a link", "Invite copy  C verified native · O OSC 52 (unconfirmed) · F file · V view", ":           Open manual command mode (connect or invite)", "Paste       Ctrl+Shift+V/Ctrl+V reads clipboard; terminal paste also works", "Invite       invite [create] defaults to signed Interactive Invite v7; explicit invite v4/v5/v6/v7 and invite interactive-v3 remain available; legacy v1-v3 are explicit", "Connect      connect <URL> detects Invite/Accept/update/readiness and shows required consent panels", "Legacy       v3's `connect <URI>` is the same input lifecycle as `connect <URL>`", "Sessions     help session · status v3 · update review", "Help         help invite · help connect · help session", "Invite token  invite show latest · PgUp/PgDn scroll · Esc close", "M           Stop node and return to startup menu", "Q           Stop node and quit", "?           Close this help"}
	lines = append(lines, "D           Toggle technical Settings details")
	if m.activeTab == tabTopology {
		lines = append(lines, "TOPOLOGY     + / - zoom · 0 fit · Space pause · V animation · H history · Enter details")
		lines = append(lines, "Animation    Moving dots are decorative connection indicators, not packet traffic")
	}
	for i := range lines {
		lines[i] = truncateStyled(lines[i], width)
	}
	return lines
}

func (m model) renderFooter(width int) string {
	hints := "←/→ tabs · ↑/↓ select · Enter open/confirm · Esc back · Y copy · ? Help"
	if width < 80 {
		hints = "←→ tabs · ↑↓ nav · Enter open · Esc back · Y copy · ? Help"
	}
	if width < 48 {
		hints = "↑↓ · Enter · Esc · Y copy · ?"
	}
	if m.pendingInvite != nil {
		hints = "Invite review · Y/Enter accept · Esc cancel"
		if width < 64 {
			hints = "Y/Enter accept · Esc cancel"
		}
	} else if m.pendingInteractiveConfirm != nil {
		hints = "Confirm review · Y/Enter authorize · Esc cancel"
		if width < 72 {
			hints = "Y/Enter authorize · Esc cancel"
		}
	} else if m.pendingInvitationReview != nil {
		hints = "Review · Y/Enter confirm · Esc decline"
		if width < 58 {
			hints = "Y/Enter confirm · Esc decline"
		}
	} else if m.showClipboardActions {
		if m.clipboardActionInvitation {
			hints = "C verified copy · O OSC 52 (unconfirmed) · F export · V view · Esc close"
			if width < 58 {
				hints = "C copy · O OSC · F file · V view · Esc"
			}
		} else {
			hints = "C verified copy · O OSC 52 (unconfirmed) · Esc close"
			if width < 48 {
				hints = "C copy · O OSC · Esc"
			}
		}
	} else if m.chatComposer {
		hints = "Enter send · Esc cancel · ←/→ edit · Ctrl+Shift+V or Ctrl+V paste"
		if width < 72 {
			hints = "Enter send · Esc cancel · Ctrl+V paste"
		}
	} else if m.activeTab == tabChat {
		hints = "↑/↓ participants · Enter open/write · ←/→ tabs · : commands · Q quit · ? help"
		if width < 72 {
			hints = "↑↓ select · Enter open/write · ←→ tabs · Q quit · ? help"
		}
	} else if m.activeTab == tabConnectivityLab && m.labExportPrompt {
		hints = "Enter export ZIP · Esc cancel · existing files are never overwritten"
	} else if m.activeTab == tabConnectivityLab {
		hints = "S Full Test · C cancel · Enter details · P peer · T check · I Invite · Y copy · X export · arrows navigate"
		if width < 72 {
			hints = "S start · C cancel · Enter details · I Invite · Y copy · X ZIP"
		}
	} else if m.commandMode {
		hints = "Enter run · Esc cancel · ←/→ cursor · Backspace/Delete edit · Ctrl+Shift+V or Ctrl+V paste"
		if width < 72 {
			hints = "Enter run · Esc cancel · arrows move · Ctrl+V paste"
		}
	}
	style := lipgloss.NewStyle().Foreground(colorMuted).Border(lipgloss.NormalBorder(), true, false, false, false).BorderForeground(colorLine)
	return style.Width(width).Render(truncateText(hints, width))
}

func (m model) renderHeader(width int) []string {
	title := brandStyle.Render("PRNL CONNECT") + mutedStyle.Render("  v"+m.version)
	peerIDs := append([]peer.ID{m.status.PeerID}, m.peerIDs...)
	suffix := topologySuffixes(peerIDs)[m.status.PeerID]
	peerLabel := mutedStyle.Render("LOCAL · ") + lipgloss.NewStyle().Foreground(colorText).Render(suffix)
	return []string{title, truncateStyled(peerLabel, width)}
}

func visibleStart(selected, total, pageSize int) int {
	if total <= pageSize {
		return 0
	}
	return clamp(selected-pageSize/2, 0, total-pageSize)
}

func compactAddress(address string) string {
	if address == "address unavailable" {
		return address
	}
	ma, err := multiaddr.NewMultiaddr(address)
	if err != nil {
		return address
	}
	host, err := ma.ValueForProtocol(multiaddr.P_IP4)
	if err != nil {
		host, err = ma.ValueForProtocol(multiaddr.P_IP6)
	}
	if err != nil {
		return address
	}
	port, err := ma.ValueForProtocol(multiaddr.P_TCP)
	if err != nil {
		port, err = ma.ValueForProtocol(multiaddr.P_UDP)
	}
	if err != nil {
		return host
	}
	return net.JoinHostPort(host, port)
}

func preferredListenAddress(addresses []string) string {
	for _, address := range addresses {
		ma, err := multiaddr.NewMultiaddr(address)
		if err != nil {
			continue
		}
		ipText, err := ma.ValueForProtocol(multiaddr.P_IP4)
		if err != nil {
			ipText, err = ma.ValueForProtocol(multiaddr.P_IP6)
		}
		if err != nil {
			continue
		}
		ip := net.ParseIP(ipText)
		if ip != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
			return address
		}
	}
	return addresses[0]
}

func addressKind(address string) string {
	ma, err := multiaddr.NewMultiaddr(address)
	if err != nil {
		return "Unknown"
	}
	ipText, err := ma.ValueForProtocol(multiaddr.P_IP4)
	if err != nil {
		ipText, err = ma.ValueForProtocol(multiaddr.P_IP6)
	}
	if err != nil {
		return "Unknown"
	}
	ip := net.ParseIP(ipText)
	if ip == nil {
		return "Unknown"
	}
	if ip.IsLoopback() {
		return "Loopback"
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return "Unknown"
	}
	for _, iface := range interfaces {
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, assigned := range addresses {
			var assignedIP net.IP
			switch value := assigned.(type) {
			case *net.IPNet:
				assignedIP = value.IP
			case *net.IPAddr:
				assignedIP = value.IP
			}
			if !ip.Equal(assignedIP) {
				continue
			}
			name := strings.ToLower(iface.Name)
			for _, prefix := range []string{"docker", "veth", "br-", "virbr", "podman", "vmnet", "vboxnet", "tun", "tap", "wg", "tailscale"} {
				if strings.HasPrefix(name, prefix) {
					return "Virtual Interface"
				}
			}
			if ip.IsPrivate() {
				return "LAN"
			}
			if ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast() && netpolicy.IsPublicMultiaddr(ma) {
				return "Public"
			}
			return "Unknown"
		}
	}
	return "Unknown"
}

func defaultAddressIndex(addresses []string) int {
	for _, kind := range []string{"LAN", "Public", "Loopback", "Unknown"} {
		for i, address := range addresses {
			if addressKind(address) == kind {
				return i
			}
		}
	}
	return 0
}

func wrapAddress(address string, width int) []string {
	width = max(16, width)
	if address == "" {
		return []string{"  (empty)"}
	}
	indent := "  "
	continuation := "    "
	tokens := strings.Split(strings.TrimPrefix(address, "/"), "/")
	var lines []string
	line := indent
	for _, token := range tokens {
		part := "/" + token
		if lipgloss.Width(line+part) > width && line != indent {
			lines = append(lines, line)
			line = continuation
		}
		for lipgloss.Width(part) > width-lipgloss.Width(line) {
			limit := max(1, width-lipgloss.Width(line))
			chunk := truncateText(part, limit+1)
			if chunk == part {
				break
			}
			chunk = strings.TrimSuffix(chunk, "…")
			line += chunk
			lines = append(lines, line)
			part = strings.TrimPrefix(part, chunk)
			line = continuation
		}
		line += part
	}
	if line != indent {
		lines = append(lines, line)
	}
	return lines
}

func wrapText(value string, width int) []string {
	width = max(1, width)
	var lines []string
	for lipgloss.Width(value) > width {
		chunk := truncateText(value, width+1)
		chunk = strings.TrimSuffix(chunk, "…")
		if chunk == "" {
			break
		}
		lines = append(lines, chunk)
		value = strings.TrimPrefix(value, chunk)
	}
	if value != "" {
		lines = append(lines, value)
	}
	return lines
}

func peerIDOrNone(id peer.ID) string {
	if id == "" {
		return "none"
	}
	return id.String()
}

func connectionStatusStyle(connected bool) string {
	if connected {
		return connectedStyle.Render("connected")
	}
	return disconnectedStyle.Render("disconnected")
}

func (m model) invitationTokenChunks(width int) []string {
	width = max(1, width)
	token := m.lastInvitationToken
	if token == "" {
		return nil
	}
	chunks := make([]string, 0, (len(token)+width-1)/width)
	for len(token) > width {
		chunks = append(chunks, token[:width])
		token = token[width:]
	}
	if token != "" {
		chunks = append(chunks, token)
	}
	return chunks
}

func (m model) invitationTokenPageSize() int { return max(1, m.height-11) }

func (m model) invitationTokenMaxOffset() int {
	width := max(16, m.width-2)
	pageSize := m.invitationTokenPageSize()
	return max(0, len(m.invitationTokenChunks(width))-pageSize)
}

func (m model) renderInvitationToken(width int) []string {
	chunks := m.invitationTokenChunks(width)
	if len(chunks) == 0 {
		return []string{headingStyle.Render("LATEST INVITATION"), mutedStyle.Render("No token is available.")}
	}
	pageSize := m.invitationTokenPageSize()
	start := min(max(0, m.invitationTokenOffset), max(0, len(chunks)-pageSize))
	end := min(len(chunks), start+pageSize)
	lines := []string{
		headingStyle.Render("LATEST INVITATION TOKEN"),
		warningStyle.Render("This token is shown only because you requested it. Terminal scrollback may retain visible text."),
		mutedStyle.Render(fmt.Sprintf("Lines %d–%d of %d · PgUp/PgDn or ↑/↓ to scroll · Y options · F export · Enter/Esc close", start+1, end, len(chunks))),
	}
	lines = append(lines, chunks[start:end]...)
	return lines
}

func (m *model) openClipboardActions(value string, invitation bool) {
	if value == "" {
		return
	}
	m.clipboardActionValue = value
	m.clipboardActionInvitation = invitation
	m.showClipboardActions = true
	m.commandMode = false
}

func (m model) renderClipboardActions(width int) []string {
	title := "CLIPBOARD OPTIONS"
	lines := []string{headingStyle.Render(title)}
	if m.clipboardActionInvitation {
		lines = append(lines,
			"C  Retry verified system clipboard copy",
			fmt.Sprintf("O  Send the complete value via terminal OSC 52 (unconfirmed; max %d bytes)", osc52ClipboardMaxBytes),
			"F  Export latest invitation to a new file (never overwrite)",
			"V  View full latest invitation",
			mutedStyle.Render("No invitation text is displayed or logged unless you choose View."),
		)
	} else {
		lines = append(lines,
			"C  Retry verified system clipboard copy",
			fmt.Sprintf("O  Send the complete value via terminal OSC 52 (unconfirmed; max %d bytes)", osc52ClipboardMaxBytes),
		)
	}
	lines = append(lines, mutedStyle.Render("Esc  Close options"))
	for i := range lines {
		if lipgloss.Width(lines[i]) > width {
			lines[i] = truncateStyled(lines[i], width)
		}
	}
	return lines
}

func (m model) renderOutput(width int) []string {
	if len(m.output) == 0 {
		return nil
	}
	return m.renderOutputEntries(width, m.output[max(0, len(m.output)-8):])
}

func (m model) renderAllOutput(width int) []string {
	return m.renderOutputEntries(width, m.output)
}

func (m model) renderOutputEntries(width int, entries []string) []string {
	if len(entries) == 0 {
		return nil
	}
	lines := []string{headingStyle.Render("COMMAND OUTPUT · scroll Overview")}
	for _, line := range entries {
		lines = append(lines, strings.Split(ansi.Hardwrap(line, width, true), "\n")...)
	}
	return lines
}

func (m model) renderInput(width int) string {
	promptText := "pornaul › "
	if m.activeTab == tabConnectivityLab && m.labExportPrompt {
		promptText = "Export ZIP to (new path) › "
	}
	prompt := lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render(promptText)
	return prompt + m.input.View(max(1, width-lipgloss.Width(prompt)-4))
}

func tableLine(number, peerID, address, status, rtt, active string, widths ...int) string {
	cells := []string{number, peerID, address, status, rtt, active}
	for i, width := range widths {
		cells[i] = padCell(cells[i], width)
	}
	return strings.Join(cells, "  ")
}

func padCell(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) > width {
		value = truncateText(value, width)
	}
	return value + strings.Repeat(" ", max(0, width-lipgloss.Width(value)))
}

func preferredAddress(addresses []string) string {
	if len(addresses) == 0 {
		return "address unavailable"
	}
	return addresses[0]
}

func preferredPeerAddress(info node.PeerSummary) string {
	for _, address := range info.AddressDetails {
		if address.Status == "active direct" || address.Status == "active relayed" || address.Status == "candidate · unverified" || address.Status == "relay candidate · unverified" {
			return address.Address
		}
	}
	return "address unavailable"
}

func preferredPeerAddressStatus(info node.PeerSummary) string {
	for _, address := range info.AddressDetails {
		if address.Status == "active direct" || address.Status == "active relayed" || address.Status == "candidate · unverified" || address.Status == "relay candidate · unverified" {
			return address.Status
		}
	}
	return "unknown"
}

func shortID(id peer.ID) string {
	value := id.String()
	if len(value) <= 20 {
		return value
	}
	return value[:10] + "…" + value[len(value)-6:]
}

func durationString(value time.Duration) string {
	if value <= 0 {
		return "—"
	}
	if value < time.Millisecond {
		return fmt.Sprintf("%.0fµs", float64(value)/float64(time.Microsecond))
	}
	return value.Round(time.Millisecond).String()
}

func activityString(value time.Time) string {
	if value.IsZero() {
		return "—"
	}
	delta := time.Since(value)
	switch {
	case delta < time.Second:
		return "now"
	case delta < time.Minute:
		return fmt.Sprintf("%ds", int(delta.Seconds()))
	case delta < time.Hour:
		return fmt.Sprintf("%dm", int(delta.Minutes()))
	default:
		return value.Format("15:04")
	}
}

func connectionStatus(connected bool) string {
	if connected {
		return "connected"
	}
	return "disconnected"
}

func nonemptyPortMapping(event *node.Event) string {
	if event == nil || event.PortMapping == nil {
		return "details unavailable"
	}
	mapping := event.PortMapping
	parts := []string{mapping.Protocol, mapping.Internal}
	if mapping.External != "" {
		parts = append(parts, mapping.External)
	}
	if mapping.Reason != "" {
		parts = append(parts, mapping.Reason)
	}
	return strings.Join(parts, " · ")
}

func formatEvent(at time.Time, event node.Event) string {
	label := event.Kind
	switch event.Kind {
	case "peer-discovered":
		label = "Discovered"
	case "peer-indirect":
		label = "Indirect peer learned"
	case "peer-state-received":
		label = "Peer state received"
	case "peer-state-changed":
		label = "Peer state changed"
	case "state-changed":
		label = "Local state changed"
	case "role-changed":
		label = "Local roles changed"
	case "route-added":
		label = "Route candidate added"
	case "route-withdrawn":
		label = "Route withdrawn"
	case "route-unavailable":
		label = "Route unavailable"
	case "connected":
		label = "Connected"
	case "coordination-started":
		label = "Connection coordination started"
	case "coordination-state":
		label = "Coordination state updated"
		if event.Coordination != nil {
			label += fmt.Sprintf(" · %s · %d candidate(s)", event.Coordination.State, event.Coordination.CandidateCount)
		}
	case "coordination-connected":
		label = "Coordinated direct connection established"
	case "coordination-failed":
		label = "Connection coordination failed"
	case "coordination-rejected":
		label = "Connection coordination request rejected"
	case "coordination-cancelled":
		label = "Connection coordination cancelled"
	case "interactive-invite-created":
		label = "Interactive Invite created"
	case "interactive-invite-accepted":
		label = "Interactive Invite accepted · no dial started"
	case "interactive-confirm-created":
		label = "Interactive Confirm created"
	case "interactive-connectivity-started":
		label = "Interactive direct checks started"
	case "interactive-connectivity-attempt":
		if event.InteractiveSession != nil {
			label = fmt.Sprintf("Interactive direct check %d", event.InteractiveSession.Attempts)
		}
	case "interactive-connectivity-succeeded":
		label = "Interactive authenticated connection established"
		if event.InteractiveSession != nil && event.InteractiveSession.State == "connected via relay" {
			label = "Interactive authenticated Relay connection established"
		}
	case "interactive-connectivity-failed":
		label = "Interactive direct checks failed"
	case "interactive-candidates-stale":
		label = "Interactive candidates stale · refresh Invite"
	case "interactive-relay-fallback":
		label = "Interactive direct checks failed · Relay retained"
	case "interactive-session-cancelled":
		label = "Interactive session cancelled"
	case "interactive-v3-invite-created":
		label = "Interactive Invite v3 created"
	case "interactive-v3-invite-imported":
		label = "Interactive Invite v3 imported · awaiting explicit acceptance"
	case "interactive-v3-accept-created":
		label = "Interactive Invite v3 Accept created"
	case "interactive-v3-accept-imported":
		label = "Interactive Invite v3 Accept imported"
	case "interactive-v3-responder-confirmed":
		label = "Interactive Invite v3 responder identity confirmed"
	case "interactive-v3-checks-started":
		label = "Interactive Invite v3 bounded checks started"
	case "interactive-v3-connectivity-attempt":
		label = "Interactive Invite v3 candidate check started"
	case "interactive-v3-connectivity-failed":
		label = "Interactive Invite v3 candidate check failed"
	case "interactive-v3-budget-exhausted":
		label = "Interactive Invite v3 connectivity budget exhausted"
	case "interactive-v3-transport-authenticated":
		label = "Interactive Invite v3 authenticated transport established"
	case "interactive-v3-session-authenticated":
		label = "Interactive Invite v3 session proof completed"
	case "interactive-v3-candidate-update-pending":
		label = "Interactive Invite v3 Candidate Update awaits local approval"
	case "interactive-v3-candidates-stale":
		label = "Interactive Invite v3 candidates stale"
	case "interactive-v3-state-changed":
		label = "Interactive Invite v3 state updated"
	case "disconnected":
		label = "Disconnected"
	case "bootstrap-connected":
		label = "Bootstrap connected"
	case "bootstrap-disconnected":
		label = "Bootstrap disconnected"
	case "bootstrap-connect-failed":
		label = "Bootstrap retrying"
	case "ping-succeeded":
		label = "Ping succeeded · " + event.RTT.String()
	case "ping-failed":
		label = "Ping failed"
	case "peer-connect-failed":
		label = "Connection failed"
	case "recovery-connect-failed":
		label = "Recovery connection failed"
	case "recovery-connected":
		label = "Recovery restored connection"
	case "peer-assisted-endpoint-observed":
		label = "Peer-assisted endpoint observed · unverified"
	case "external-address-observed":
		label = "Identify observation received · unverified"
	case "peer-assisted-request":
		label = "Peer-assisted observation requested"
	case "peer-assisted-response":
		label = "Peer-assisted observation response received · unverified"
	case "peer-assisted-request-failed":
		label = "Peer-assisted observation request failed"
	case "peer-assisted-response-rejected":
		label = "Peer-assisted observation response rejected"
	case "external-stun-policy-changed":
		label = "External STUN policy changed · " + event.ConnectionDetail
	case "external-stun-started":
		label = "External STUN one-shot fallback started · " + event.ConnectionDetail
	case "external-stun-succeeded":
		label = "External STUN observation received · unverified"
	case "external-stun-failed":
		label = "External STUN fallback failed"
	case "external-stun-cancelled":
		label = "External STUN fallback cancelled"
	case "invite-candidates-selected":
		label = "Invite candidates selected · " + strings.Join(event.CandidateSources, ", ")
	case "recovery-address-refreshed":
		label = "Unverified address hint added"
	case "reachability-changed":
		label = "Network reachability " + nonempty(event.Reachability) + " · IPv4 " + nonempty(event.IPv4Reachability) + " · IPv6 " + nonempty(event.IPv6Reachability)
		if event.ReachabilitySource != "" {
			label += " · source " + event.ReachabilitySource
		}
	case "clock-discontinuity-detected":
		label = "Clock discontinuity detected · " + event.ConnectionDetail
	case "clock-peer-state-changed":
		label = "Peer time estimate changed · " + event.ConnectionDetail
	case "reachability-subscription-failed":
		label = "Reachability updates unavailable"
	case "network-changed":
		label = fmt.Sprintf("Local network recheck · generation %d · %s", event.NetworkGeneration, nonempty(event.NetworkChangeReason))
		if event.NetworkChangeConfirmed {
			label = fmt.Sprintf("Local network changed · generation %d · %s", event.NetworkGeneration, nonempty(event.NetworkChangeReason))
		}
	case "port-mapping-gateway-discovered":
		label = "Port mapping gateway discovered · " + nonemptyPortMapping(&event)
	case "port-mapping-gateway-unavailable":
		label = "Port mapping gateway unavailable"
	case "port-mapping-mapping-active":
		label = "Port mapping active · unverified · " + nonemptyPortMapping(&event)
	case "port-mapping-mapping-failed":
		label = "Port mapping unavailable · " + nonemptyPortMapping(&event)
	case "port-mapping-mapping-removed":
		label = "Port mapping removed · " + nonemptyPortMapping(&event)
	case "relay-reservation-established":
		label = "Relay reservation established"
	case "relay-reservation-lost":
		label = "Relay reservation lost"
	case "relay-reservation-served":
		label = "Relay reservation served"
	case "relay-reservation-ended":
		label = "Relay reservation ended"
	case "relay-connected":
		label = "Relayed peer connected"
	case "relay-resource-rejected":
		label = "Relay resource limit reached"
	case "relay-mode-changed":
		label = "Relay policy changed"
	case "relay-draining":
		label = "Relay draining existing circuits"
	case "relay-drain-cancelled":
		label = "Relay drain cancelled"
	case "relay-policy-failed":
		label = "Automatic Relay transition failed"
	case "relay-policy-wait":
		label = "Relay Auto waiting"
	case "relay-candidate-offered":
		label = "AutoRelay candidate offered"
	case "relay-candidate-skipped":
		label = "AutoRelay candidate skipped"
	case "relay-source-empty":
		label = "AutoRelay has no eligible candidates"
	case "relay-reservation-attempt":
		label = "Forced relay reservation attempt"
	case "relay-reservation-failed":
		label = "Forced relay reservation failed"
	case "direct-dial-succeeded":
		label = "Direct dial succeeded; DCUtR not required"
	case "direct-dial-failed":
		label = "Direct dial failed; DCUtR fallback"
	case "hole-punch-coordinated":
		label = "DCUtR coordination completed"
	case "hole-punch-attempt-started":
		label = "DCUtR synchronized attempt started"
	case "hole-punch-started":
		label = "DCUtR started"
	case "hole-punch-setup-failed":
		label = "DCUtR setup failed before attempt"
	case "hole-punch-candidate-unavailable":
		label = "DCUtR candidate unavailable"
	case "hole-punch-succeeded":
		label = "DCUtR succeeded"
	case "hole-punch-failed":
		label = "DCUtR failed"
	case "direct-connected":
		label = "Direct connection established"
	case "relay-fallback":
		label = "Relay fallback available"
	case "registry-load-failed":
		label = "Registry load failed"
	case "address-subscription-failed":
		label = "Address updates unavailable"
	}
	if event.PeerID != "" {
		label += " · " + shortID(event.PeerID)
	}
	if event.NextHop != "" {
		label += " via " + shortID(event.NextHop)
	}
	if event.Kind == "disconnected" && event.ConnectionDetail != "" {
		label += " · " + event.ConnectionDetail
	}
	if event.Kind == "recovery-connected" && event.ConnectionDetail != "" {
		label += " via " + event.ConnectionDetail
	}
	if strings.HasPrefix(event.Kind, "external-stun-") && event.Err != nil {
		label += " · " + event.Err.Error()
	}
	if event.Revision > 0 && event.Kind != "route-added" {
		label += fmt.Sprintf(" · rev %d", event.Revision)
	}
	if event.Err != nil && (event.Kind == "recovery-connect-failed" || event.Kind == "bootstrap-connect-failed" || event.Kind == "relay-candidate-skipped" || event.Kind == "relay-candidate-offered" || event.Kind == "relay-source-empty" || event.Kind == "relay-reservation-failed" || event.Kind == "relay-resource-rejected" || event.Kind == "relay-policy-failed" || event.Kind == "relay-policy-wait" || strings.HasPrefix(event.Kind, "hole-punch-") || strings.HasPrefix(event.Kind, "direct-dial-") || strings.HasPrefix(event.Kind, "coordination-") || strings.HasPrefix(event.Kind, "interactive-")) {
		label += " · " + event.Err.Error()
	}
	style := mutedStyle
	if event.Kind == "connected" || event.Kind == "bootstrap-connected" || event.Kind == "ping-succeeded" || event.Kind == "peer-discovered" || event.Kind == "peer-indirect" || event.Kind == "route-added" || event.Kind == "recovery-address-refreshed" || event.Kind == "recovery-connected" || event.Kind == "peer-assisted-endpoint-observed" || event.Kind == "interactive-connectivity-succeeded" || event.Kind == "interactive-invite-accepted" {
		style = connectedStyle
	} else if strings.Contains(event.Kind, "failed") || strings.Contains(event.Kind, "unavailable") || strings.Contains(event.Kind, "rejected") || strings.Contains(event.Kind, "disconnected") || strings.Contains(event.Kind, "discontinuity") || event.Kind == "route-withdrawn" || event.Kind == "route-unavailable" || event.Kind == "relay-policy-wait" {
		style = warningStyle
	} else if strings.Contains(event.Kind, "changed") {
		style = headingStyle
	}
	return mutedStyle.Render(at.Format("15:04:05")) + "  " + style.Render(label)
}

func truncateText(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	if width == 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	for _, r := range value {
		part := string(r)
		runeWidth := lipgloss.Width(part)
		if used+runeWidth > width-1 {
			break
		}
		b.WriteRune(r)
		used += runeWidth
	}
	b.WriteRune('…')
	return b.String()
}

func truncateStyled(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	plain := ansiEscapePattern.ReplaceAllString(value, "")
	return truncateText(plain, width)
}

func trimView(content string, height int) string {
	lines := strings.Split(content, "\n")
	if len(lines) <= height {
		return content
	}
	if height <= 1 {
		return ""
	}
	tailCount := min(3, max(1, height/6))
	if tailCount >= height-1 {
		tailCount = height - 2
	}
	headCount := height - tailCount - 1
	visible := append([]string(nil), lines[:headCount]...)
	visible = append(visible, mutedStyle.Render("Resize terminal for full dashboard"))
	visible = append(visible, lines[len(lines)-tailCount:]...)
	return strings.Join(visible, "\n")
}

func waitNetworkEvent(ctx context.Context, events <-chan node.Event) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-events:
			if !ok {
				return nil
			}
			return networkEventMsg{event: event}
		}
	}
}

func waitChatEvent(ctx context.Context, events <-chan p2pchat.Event) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-events:
			if !ok {
				return nil
			}
			return chatEventMsg{event: event}
		}
	}
}

func refreshAfter(delay time.Duration) tea.Cmd {
	return tea.Tick(delay, func(time.Time) tea.Msg { return tickMsg{} })
}

var colorTextStyle = lipgloss.NewStyle().Foreground(colorText)
