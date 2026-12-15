package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/peer"
	p2pchat "github.com/pornaul/pornaul/internal/chat"
	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/localapi"
	"github.com/pornaul/pornaul/internal/natinspector"
	"github.com/pornaul/pornaul/internal/node"
)

type automationExitError struct {
	code    int
	err     error
	printed bool
}

func (e *automationExitError) Error() string { return e.err.Error() }
func (e *automationExitError) Unwrap() error { return e.err }

type automationOptions struct {
	profile     string
	confirmPeer string
	input       string
	output      string
	message     string
	messageSet  bool
	json        bool
	timeout     time.Duration
}

func isAutomationCommand(value string) bool {
	switch value {
	case "daemon", "status", "peers", "connections", "connect", "disconnect", "ping", "invite", "session", "wait", "diagnostics", "nat-profile", "events", "stun", "chat", "nat":
		return true
	default:
		return false
	}
}

func isAutomationInvocation(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if isAutomationCommand(args[0]) {
		return true
	}
	_, positional, err := parseAutomationOptions(args)
	return err == nil && len(positional) > 0 && isAutomationCommand(positional[0])
}

func automationHandler(core *node.Node, stop func()) localapi.Handler {
	return func(ctx context.Context, request localapi.Request) localapi.Response {
		failure := func(code string, err error) localapi.Response {
			if err == nil {
				err = errors.New("operation failed")
			}
			return localapi.Response{OK: false, Code: code, Error: err.Error()}
		}
		transportFailure := func(code string, err error) localapi.Response {
			response := failure(code, err)
			response.Data = map[string]any{"failure_category": node.TransportFailureCategory(err)}
			return response
		}
		ok := func(data any) localapi.Response { return localapi.Response{OK: true, Data: data} }
		if response, handled := labPredictiveAutomationHandler(core, ctx, request); handled {
			return response
		}
		args := request.Args
		switch request.Command {
		case "daemon.stop":
			return localapi.Response{OK: true, Data: map[string]string{"status": "stopping"}, After: func() {
				if stop != nil {
					stop()
				}
			}}
		case "status", "daemon.status":
			return ok(core.Snapshot())
		case "status.summary":
			return ok(buildAutomationStatusSummary(core))
		case "peers":
			return ok(core.Snapshot().KnownPeers)
		case "connections":
			var connected []automationConnectionSummary
			for _, peer := range core.Snapshot().KnownPeers {
				if peer.Connected {
					_, stateCached := core.CachedControlState(peer.PeerID)
					connected = append(connected, automationConnectionSummary{PeerSummary: peer, AuthenticatedControlStateCached: stateCached})
				}
			}
			return ok(connected)
		case "chat.list":
			if len(args) != 0 {
				return failure("usage", errors.New("chat list does not accept arguments"))
			}
			return ok(core.ChatConversations())
		case "chat.history":
			if len(args) != 1 {
				return failure("usage", errors.New("chat history requires one Peer ID"))
			}
			id, err := peer.Decode(args[0])
			if err != nil {
				return failure("invalid_peer_id", err)
			}
			return ok(core.ChatHistory(id))
		case "chat.send":
			if len(args) != 1 {
				return failure("usage", errors.New("chat send requires one Peer ID and --message TEXT or --input FILE|-"))
			}
			id, err := peer.Decode(args[0])
			if err != nil {
				return failure("invalid_peer_id", err)
			}
			if err := p2pchat.ValidatePayload(request.Input); err != nil {
				return failure("invalid_message", err)
			}
			message, err := core.SendChat(ctx, id, request.Input)
			if err != nil {
				response := failure("chat_send_failed", err)
				response.Data = chatMessageResult(message)
				return response
			}
			return ok(chatMessageResult(message))
		case "connect", "disconnect", "ping":
			if len(args) != 1 {
				return failure("usage", fmt.Errorf("%s requires one Peer ID", request.Command))
			}
			id, err := peer.Decode(args[0])
			if err != nil {
				return failure("invalid_peer_id", err)
			}
			switch request.Command {
			case "connect":
				if err := core.Connect(ctx, id); err != nil {
					return transportFailure("connect_failed", err)
				}
				return ok(map[string]any{"peer_id": id.String(), "connected": core.Connected(id)})
			case "disconnect":
				if err := core.Disconnect(id); err != nil {
					return failure("disconnect_failed", err)
				}
				return ok(map[string]any{"peer_id": id.String(), "connected": core.Connected(id)})
			default:
				rtt, err := core.Ping(ctx, id)
				if err != nil {
					return transportFailure("ping_failed", err)
				}
				return ok(map[string]any{"peer_id": id.String(), "rtt_ms": float64(rtt) / float64(time.Millisecond)})
			}
		case "invite.create":
			version := "v2"
			if len(args) > 1 {
				return failure("usage", errors.New("invite create accepts optional v1 or v2"))
			}
			if len(args) == 1 {
				version = strings.ToLower(args[0])
			}
			if version == "v1" {
				token, session, err := core.CreateInteractiveInviteContext(ctx)
				if err != nil {
					return failure("invite_create_failed", err)
				}
				return ok(map[string]any{"token": token, "session": session})
			}
			if version != "v2" {
				return failure("usage", errors.New("invite version must be v1 or v2"))
			}
			token, session, err := core.CreateInteractiveInviteV2(ctx)
			if err != nil {
				return failure("invite_create_failed", err)
			}
			return ok(map[string]any{"token": token, "session": session})
		case "invite.v4.create":
			if len(args) != 0 {
				return failure("usage", errors.New("invite v4 does not accept arguments"))
			}
			token, session, err := core.CreateInteractiveInviteV4(ctx)
			if err != nil {
				return failure("invite_v4_create_failed", err)
			}
			return ok(interactiveV4Result(session, map[string]any{"token": token}))
		case "invite.v5.create":
			if len(args) != 0 {
				return failure("usage", errors.New("invite v5 does not accept arguments"))
			}
			token, session, err := core.CreateInteractiveInviteV5(ctx)
			if err != nil {
				return failure("invite_v5_create_failed", err)
			}
			return ok(interactiveV5Result(session, map[string]any{"token": token}))
		case "invite.v6.create":
			if len(args) != 0 {
				return failure("usage", errors.New("invite v6 does not accept arguments"))
			}
			token, session, err := core.CreateInteractiveInviteV6(ctx)
			if err != nil {
				return failure("invite_v6_create_failed", err)
			}
			return ok(interactiveV6Result(session, map[string]any{"token": token}))
		case "invite.v7.create":
			if len(args) != 0 {
				return failure("usage", errors.New("invite v7 does not accept arguments"))
			}
			token, session, err := core.CreateInteractiveInviteV7(ctx)
			if err != nil {
				return failure("invite_v7_create_failed", err)
			}
			return ok(interactiveV7Result(session, map[string]any{"token": token}))
		case "invite.v3.create":
			if len(args) > 1 {
				return failure("usage", errors.New("invite create v3 accepts at most one expected responder Peer ID"))
			}
			expected := ""
			if len(args) == 1 {
				expected = args[0]
			}
			token, session, err := core.CreateInteractiveInviteV3(ctx, expected)
			if err != nil {
				return failure("invite_v3_create_failed", err)
			}
			return ok(interactiveV3Result(session, map[string]any{"token": token}))
		case "invite.v3.import-invite":
			if len(args) != 0 || request.Input == "" {
				return failure("usage", errors.New("invite import v3 requires one complete token through --input FILE|-"))
			}
			session, err := core.ImportInteractiveInviteV3(request.Input)
			if err != nil {
				return failure("invite_v3_import_failed", err)
			}
			return ok(interactiveV3Result(session, nil))
		case "invite.v3.accept":
			if len(args) != 1 {
				return failure("usage", errors.New("invite accept v3 requires a session ID"))
			}
			token, session, err := core.AcceptInteractiveInviteV3(ctx, args[0])
			if err != nil {
				response := failure("invite_v3_accept_failed", err)
				if token != "" {
					response.Data = interactiveV3Result(session, map[string]any{"token": token})
				}
				return response
			}
			return ok(interactiveV3Result(session, map[string]any{"token": token}))
		case "invite.v3.import-accept":
			if len(args) != 0 || request.Input == "" {
				return failure("usage", errors.New("invite import-accept v3 requires one complete token through --input FILE|-"))
			}
			session, err := core.ImportInteractiveAcceptV3(ctx, request.Input)
			if err != nil {
				return failure("invite_v3_import_accept_failed", err)
			}
			return ok(interactiveV3Result(session, nil))
		case "invite.v3.confirm-responder":
			if len(args) != 2 {
				return failure("usage", errors.New("invite confirm-responder v3 requires a session ID and exact responder Peer ID"))
			}
			responder, err := peer.Decode(args[1])
			if err != nil {
				return failure("invalid_peer_id", err)
			}
			session, err := core.ConfirmInteractiveInviteV3Responder(ctx, args[0], responder)
			if err != nil {
				return failure("invite_v3_identity_confirmation_failed", err)
			}
			return ok(interactiveV3Result(session, nil))
		case "invite.v3.decline":
			if len(args) != 1 {
				return failure("usage", errors.New("invite decline v3 requires a session ID"))
			}
			if session := findInteractiveSession(core, args[0]); session.ProtocolVersion != invite.InteractiveSessionV3Schema {
				return failure("session_not_found", errors.New("no Interactive Invite v3 session has that ID"))
			}
			if !core.CancelInteractiveSession(args[0]) {
				return failure("session_not_cancellable", errors.New("no cancellable v3 session has that ID"))
			}
			return ok(interactiveV3Result(findInteractiveSession(core, args[0]), nil))
		case "invite.v3.update-create":
			if len(args) != 1 {
				return failure("usage", errors.New("invite update v3 create requires a session ID"))
			}
			token, session, err := core.CreateInteractiveCandidateUpdateV3(ctx, args[0])
			if err != nil {
				return failure("invite_v3_update_create_failed", err)
			}
			return ok(interactiveV3Result(session, map[string]any{"candidate_update": token}))
		case "invite.v3.update-import":
			if len(args) != 0 || request.Input == "" {
				return failure("usage", errors.New("invite update v3 import requires one complete token through --input FILE|-"))
			}
			session, err := core.ImportInteractiveCandidateUpdateV3(request.Input)
			if err != nil {
				return failure("invite_v3_update_import_failed", err)
			}
			return ok(interactiveV3Result(session, nil))
		case "invite.v3.update-send":
			if len(args) != 1 {
				return failure("usage", errors.New("invite update v3 send requires a session ID"))
			}
			session, err := core.SendInteractiveCandidateUpdateV3(ctx, args[0])
			if err != nil {
				response := failure("invite_v3_update_send_failed", err)
				if session.ID != "" {
					response.Data = interactiveV3Result(session, nil)
				}
				return response
			}
			return ok(interactiveV3Result(session, nil))
		case "invite.v3.update-approve":
			if len(args) != 1 {
				return failure("usage", errors.New("invite update v3 approve requires a session ID"))
			}
			session, err := core.ApproveInteractiveCandidateUpdateV3(ctx, args[0])
			if err != nil {
				return failure("invite_v3_update_approval_failed", err)
			}
			return ok(interactiveV3Result(session, nil))
		case "invite.accept":
			if request.Input == "" {
				return failure("usage", errors.New("invite accept requires an input token"))
			}
			if invite.InteractiveV2MessageType(request.Input) == "invite" {
				token, session, err := core.AcceptInteractiveInviteV2(ctx, request.Input)
				if err != nil {
					return failure("invite_rejected", err)
				}
				return ok(map[string]any{"token": token, "session": session})
			}
			token, session, err := core.AcceptInteractiveInviteContext(ctx, request.Input)
			if err != nil {
				return failure("invite_rejected", err)
			}
			return ok(map[string]any{"token": token, "session": session})
		case "invite.confirm":
			if request.Input == "" {
				return failure("usage", errors.New("invite confirm requires an Accept token"))
			}
			token, session, err := core.ConfirmInteractiveAccept(request.Input)
			if err != nil {
				return failure("invite_confirm_failed", err)
			}
			return ok(map[string]any{"token": token, "session": session})
		case "invite.connect":
			if request.Input == "" {
				return failure("usage", errors.New("invite connect requires an Accept or Confirm token"))
			}
			if kind := invite.InteractiveV7URIType(request.Input); kind != "" {
				var confirmed peer.ID
				if kind == "invite" || kind == "accept" {
					expected, err := core.InteractiveV7ExpectedPeer(request.Input)
					if err != nil {
						return failure("invite_v7_invalid", err)
					}
					confirmed, err = confirmedPeerArgument(args)
					if err != nil {
						response := failure("identity_confirmation_required", err)
						response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV7Schema, "peer_id": expected.String(), "identity_confirmation_required": true}
						return response
					}
					if confirmed != expected {
						return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v7 participant"))
					}
				} else if len(args) != 0 {
					return failure("usage", errors.New("v7 signed follow-up messages do not take --confirm-peer"))
				}
				token, session, err := core.ProcessInteractiveInviteV7(ctx, request.Input, confirmed)
				if err != nil {
					response := transportFailure("invite_v7_connect_failed", err)
					if token != "" {
						response.Data = interactiveV7Result(session, map[string]any{"token": token})
					}
					return response
				}
				extra := map[string]any(nil)
				if token != "" {
					extra = map[string]any{"token": token}
				}
				return ok(interactiveV7Result(session, extra))
			}
			if kind := invite.InteractiveV6URIType(request.Input); kind != "" {
				switch kind {
				case "invite":
					value, err := invite.ParseInteractiveInviteV6URI(request.Input)
					if err != nil {
						return failure("invite_v6_invalid", err)
					}
					confirmed, err := confirmedPeerArgument(args)
					if err != nil {
						response := failure("identity_confirmation_required", err)
						response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV6Schema, "peer_id": value.Initiator, "identity_confirmation_required": true}
						return response
					}
					if confirmed.String() != value.Initiator {
						return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v6 Invite initiator"))
					}
					token, session, err := core.AcceptInteractiveInviteV6(ctx, request.Input, confirmed)
					if err != nil {
						response := failure("invite_v6_accept_failed", err)
						if token != "" {
							response.Data = interactiveV6Result(session, map[string]any{"token": token})
						}
						return response
					}
					return ok(interactiveV6Result(session, map[string]any{"token": token}))
				case "accept":
					value, err := invite.ParseInteractiveAcceptV6URI(request.Input)
					if err != nil {
						return failure("invite_v6_invalid", err)
					}
					confirmed, err := confirmedPeerArgument(args)
					if err != nil {
						response := failure("identity_confirmation_required", err)
						response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV6Schema, "peer_id": value.Responder, "identity_confirmation_required": true}
						return response
					}
					if confirmed.String() != value.Responder {
						return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v6 Accept responder"))
					}
					session, err := core.ConnectInteractiveInviteV6(ctx, request.Input, confirmed)
					if err != nil {
						return transportFailure("invite_v6_connect_failed", err)
					}
					return ok(interactiveV6Result(session, nil))
				}
			}
			if kind := invite.InteractiveInviteV5URIType(request.Input); kind != "" {
				switch kind {
				case "invite":
					value, err := invite.ParseInteractiveInviteV5URI(request.Input)
					if err != nil {
						return failure("invite_v5_invalid", err)
					}
					confirmed, err := confirmedPeerArgument(args)
					if err != nil {
						response := failure("identity_confirmation_required", err)
						response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV5Schema, "peer_id": value.Initiator, "identity_confirmation_required": true}
						return response
					}
					if confirmed.String() != value.Initiator {
						return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v5 Invite initiator"))
					}
					token, session, err := core.AcceptInteractiveInviteV5(ctx, request.Input, confirmed)
					if err != nil {
						response := failure("invite_v5_accept_failed", err)
						if token != "" {
							response.Data = interactiveV5Result(session, map[string]any{"token": token})
						}
						return response
					}
					return ok(interactiveV5Result(session, map[string]any{"token": token}))
				case "accept":
					value, err := invite.ParseInteractiveAcceptV5URI(request.Input)
					if err != nil {
						return failure("invite_v5_invalid", err)
					}
					confirmed, err := confirmedPeerArgument(args)
					if err != nil {
						response := failure("identity_confirmation_required", err)
						response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV5Schema, "peer_id": value.Responder, "identity_confirmation_required": true}
						return response
					}
					if confirmed.String() != value.Responder {
						return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v5 Accept responder"))
					}
					session, err := core.ConnectInteractiveInviteV5(ctx, request.Input, confirmed)
					if err != nil {
						return transportFailure("invite_v5_connect_failed", err)
					}
					return ok(interactiveV5Result(session, nil))
				}
			}
			if kind := invite.InteractiveInviteV4URIType(request.Input); kind != "" {
				switch kind {
				case "invite":
					value, err := invite.ParseInteractiveInviteV4URI(request.Input)
					if err != nil {
						return failure("invite_v4_invalid", err)
					}
					confirmed, err := confirmedPeerArgument(args)
					if err != nil {
						response := failure("identity_confirmation_required", err)
						response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV4Schema, "peer_id": value.Initiator, "identity_confirmation_required": true}
						return response
					}
					if confirmed.String() != value.Initiator {
						return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v4 Invite initiator"))
					}
					token, session, err := core.AcceptInteractiveInviteV4(ctx, request.Input, confirmed)
					if err != nil {
						response := failure("invite_v4_accept_failed", err)
						if token != "" {
							response.Data = interactiveV4Result(session, map[string]any{"token": token})
						}
						return response
					}
					return ok(interactiveV4Result(session, map[string]any{"token": token}))
				case "accept":
					value, err := invite.ParseInteractiveAcceptV4URI(request.Input)
					if err != nil {
						return failure("invite_v4_invalid", err)
					}
					confirmed, err := confirmedPeerArgument(args)
					if err != nil {
						response := failure("identity_confirmation_required", err)
						response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV4Schema, "peer_id": value.Responder, "identity_confirmation_required": true}
						return response
					}
					if confirmed.String() != value.Responder {
						return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v4 Accept responder"))
					}
					session, err := core.ConnectInteractiveInviteV4(ctx, request.Input, confirmed)
					if err != nil {
						return transportFailure("invite_v4_connect_failed", err)
					}
					return ok(interactiveV4Result(session, nil))
				}
			}
			if invite.InteractiveInviteV3URIType(request.Input) == "invite" {
				value, err := invite.ParseInteractiveInviteV3URI(request.Input)
				if err != nil {
					return failure("invite_v3_invalid", err)
				}
				confirmed, err := confirmedPeerArgument(args)
				if err != nil {
					response := failure("identity_confirmation_required", err)
					response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV3Schema, "peer_id": value.Initiator, "identity_confirmation_required": true}
					return response
				}
				if confirmed.String() != value.Initiator {
					return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v3 Invite initiator"))
				}
				session, err := core.ImportInteractiveInviteV3(request.Input)
				if err != nil {
					return failure("invite_v3_import_failed", err)
				}
				token, session, err := core.AcceptInteractiveInviteV3(ctx, session.ID)
				if err != nil {
					return failure("invite_v3_accept_failed", err)
				}
				return ok(interactiveV3Result(session, map[string]any{"token": token}))
			}
			if invite.InteractiveInviteV3URIType(request.Input) == "accept" {
				value, err := invite.ParseInteractiveAcceptV3URI(request.Input)
				if err != nil {
					return failure("invite_v3_invalid", err)
				}
				confirmed, err := confirmedPeerArgument(args)
				if err != nil {
					response := failure("identity_confirmation_required", err)
					response.Data = map[string]any{"protocol_version": invite.InteractiveSessionV3Schema, "peer_id": value.Responder, "identity_confirmation_required": true}
					return response
				}
				if confirmed.String() != value.Responder {
					return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed v3 Accept responder"))
				}
				session, err := core.ImportInteractiveAcceptV3(ctx, request.Input)
				if err != nil {
					return failure("invite_v3_import_accept_failed", err)
				}
				session, err = core.ConfirmInteractiveInviteV3Responder(ctx, session.ID, confirmed)
				if err != nil {
					return failure("invite_v3_identity_confirmation_failed", err)
				}
				return ok(interactiveV3Result(session, nil))
			}
			switch invite.InteractiveV2MessageType(request.Input) {
			case "accept":
				update, session, err := core.ImportInteractiveAcceptV2(ctx, request.Input)
				if err != nil {
					response := transportFailure("invite_connect_failed", err)
					if update != "" {
						response.Data = map[string]any{"failure_category": node.TransportFailureCategory(err), "candidate_update": update, "session": session}
					}
					return response
				}
				return ok(map[string]any{"candidate_update": update, "session": session})
			case "candidate-update":
				session, err := core.ApplyInteractiveCandidateUpdateV2(request.Input)
				if err != nil {
					return failure("candidate_update_failed", err)
				}
				return ok(map[string]any{"session": session})
			default:
				session, err := core.StartInteractiveConnection(ctx, request.Input)
				if err != nil {
					return transportFailure("invite_connect_failed", err)
				}
				return ok(map[string]any{"session": session})
			}
		case "invite.update":
			if request.Input == "" || invite.InteractiveV2MessageType(request.Input) != "candidate-update" {
				return failure("usage", errors.New("invite update requires a v2 candidate-update token"))
			}
			session, err := core.ApplyInteractiveCandidateUpdateV2(request.Input)
			if err != nil {
				return failure("candidate_update_failed", err)
			}
			return ok(session)
		case "session.status":
			return ok(core.Snapshot().InteractiveSessions)
		case "session.v3.status":
			sessions := core.Snapshot().InteractiveSessions
			result := make([]map[string]any, 0, len(sessions))
			for _, session := range sessions {
				if session.ProtocolVersion == invite.InteractiveSessionV3Schema {
					result = append(result, interactiveV3Result(session, nil))
				}
			}
			return ok(result)
		case "session.cancel":
			if len(args) != 1 {
				return failure("usage", errors.New("session cancel requires a session ID"))
			}
			if !core.CancelInteractiveSession(args[0]) {
				return failure("session_not_cancellable", errors.New("no cancellable interactive session has that ID"))
			}
			return ok(map[string]string{"session_id": args[0], "state": "cancelled"})
		case "session.v3.cancel":
			if len(args) != 1 {
				return failure("usage", errors.New("session cancel v3 requires a session ID"))
			}
			if session := findInteractiveSession(core, args[0]); session.ProtocolVersion != invite.InteractiveSessionV3Schema {
				return failure("session_not_found", errors.New("no Interactive Invite v3 session has that ID"))
			}
			if !core.CancelInteractiveSession(args[0]) {
				return failure("session_not_cancellable", errors.New("no cancellable v3 session has that ID"))
			}
			return ok(interactiveV3Result(findInteractiveSession(core, args[0]), nil))
		case "session.refresh":
			if len(args) != 1 {
				return failure("usage", errors.New("session refresh requires a v2 session ID"))
			}
			token, session, err := core.RefreshInteractiveSessionV2(ctx, args[0])
			if err != nil {
				return failure("candidate_refresh_failed", err)
			}
			return ok(map[string]any{"token": token, "session": session})
		case "diagnostics":
			return ok(buildDiagnosticExport(core))
		case "nat.test":
			full := len(args) == 1 && strings.EqualFold(args[0], "full")
			if len(args) > 1 || len(args) == 1 && !full {
				return failure("usage", errors.New("usage: nat test [full]"))
			}
			status, err := core.NATInspectorTest(ctx, full)
			if err != nil {
				return failure("nat_test_failed", err)
			}
			return ok(status)
		case "nat.status":
			if len(args) != 0 {
				return failure("usage", errors.New("usage: nat status"))
			}
			return ok(core.NATInspectorStatus())
		case "nat.cancel":
			if len(args) != 0 {
				return failure("usage", errors.New("usage: nat cancel"))
			}
			if !core.CancelNATInspector() {
				return failure("nat_not_running", errors.New("no full NAT diagnostic is running"))
			}
			return ok(map[string]string{"state": "cancel_requested"})
		case "nat.record":
			if len(args) != 1 {
				return failure("usage", errors.New("usage: nat record start|stop"))
			}
			switch strings.ToLower(args[0]) {
			case "start":
				if err := core.StartNATDiagnosticRecording(); err != nil {
					return failure("recording_failed", err)
				}
				return ok(core.NATDiagnosticRecordingStatus())
			case "stop":
				return ok(core.StopNATDiagnosticRecording())
			default:
				return failure("usage", errors.New("usage: nat record start|stop"))
			}
		case "nat.export":
			if len(args) != 1 {
				return failure("usage", errors.New("usage: nat export <new-file-path>"))
			}
			if err := core.ExportNATDiagnostics(args[0], currentBuildRevision()); err != nil {
				return failure("nat_export_failed", err)
			}
			return ok(map[string]any{"exported": true, "path": args[0], "event_count": len(core.NATDiagnosticEvents()),
				"privacy_notice": "Sanitized local NAT facts and opt-in pseudonymized events only; no private keys, Invite URLs, credentials, raw Peer IDs, or full IP endpoints."})
		case "nat-profile":
			if len(args) != 0 {
				return failure("usage", errors.New("nat-profile does not accept arguments"))
			}
			return ok(core.Snapshot().NATProfile)
		case "events":
			limit, err := parseEventLimit(args)
			if err != nil {
				if len(args) > 1 {
					return failure("usage", err)
				}
				return failure("invalid_limit", err)
			}
			return ok(core.RecentEvents(limit))
		case "stun.status":
			snapshot := core.Snapshot()
			return ok(map[string]any{"distributed": snapshot.STUN, "external": snapshot.ExternalSTUN})
		case "stun.external":
			if err := core.RequestExternalSTUN(ctx); err != nil {
				return failure("stun_failed", err)
			}
			return ok(core.Snapshot().ExternalSTUN)
		case "wait.peer-connected":
			if len(args) != 1 {
				return failure("usage", errors.New("wait peer-connected requires a Peer ID"))
			}
			id, err := peer.Decode(args[0])
			if err != nil {
				return failure("invalid_peer_id", err)
			}
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			for {
				if core.Connected(id) {
					return ok(map[string]any{"peer_id": id.String(), "connected": true})
				}
				select {
				case <-ctx.Done():
					return failure("wait_timeout", ctx.Err())
				case <-ticker.C:
				}
			}
		default:
			return failure("unknown_command", fmt.Errorf("unknown control command %q", request.Command))
		}
	}
}

func parseEventLimit(args []string) (int, error) {
	limit := 50
	if len(args) > 1 {
		return 0, errors.New("events accepts at most one limit")
	}
	if len(args) == 1 {
		parsed, err := strconv.Atoi(args[0])
		if err != nil || parsed < 1 || parsed > 200 {
			return 0, errors.New("event limit must be an integer between 1 and 200")
		}
		limit = parsed
	}
	return limit, nil
}

func findInteractiveSession(core *node.Node, id string) invite.InteractiveSession {
	if core == nil {
		return invite.InteractiveSession{}
	}
	for _, session := range core.Snapshot().InteractiveSessions {
		if session.ID == id {
			return session
		}
	}
	return invite.InteractiveSession{}
}

// interactiveV3Result adds interface-facing facts to the Core's authoritative
// session view. It does not interpret candidate reachability or create a
// second session state machine.
func interactiveV3Result(session invite.InteractiveSession, extra map[string]any) map[string]any {
	transport := session.Transport
	if transport == "" {
		transport = "unknown"
	}
	transportAuthenticated := session.Transport != ""
	action := "none"
	switch session.State {
	case "awaiting v3 accept":
		action = "deliver_invite_and_wait_for_accept"
	case "pending explicit accept":
		action = "explicitly_accept_or_cancel"
	case "awaiting responder identity confirmation":
		action = "confirm_exact_responder_peer_id_or_cancel"
	case "candidate update awaiting local consent":
		action = "approve_candidate_update_or_cancel"
	case "waiting for fresh local candidates":
		action = "create_candidate_update_or_cancel"
	}
	proof := "not_started"
	outcome := "pending"
	acceptance := "unknown"
	switch session.State {
	case "awaiting v3 accept":
		outcome = "awaiting_accept"
		acceptance = "not_received"
	case "pending explicit accept":
		outcome = "awaiting_local_accept"
		acceptance = "awaiting_local_accept"
	case "awaiting responder identity confirmation":
		outcome = "awaiting_identity_confirmation"
		acceptance = "received_identity_unconfirmed"
	case "candidate update awaiting local consent":
		outcome = "awaiting_candidate_update_consent"
		acceptance = "accepted"
	case "waiting for fresh local candidates":
		outcome = "awaiting_fresh_candidates"
		acceptance = "accepted"
	case "accepted · checking candidates", "accepted · bounded checks pending", "bounded connectivity checks", "candidate update approved · bounded checks pending":
		outcome = "accepted_connecting"
		acceptance = "accepted"
	case "authenticated transport · proof pending", "authenticated transport · awaiting initiator proof":
		outcome = "proof_pending"
		acceptance = "accepted"
	case "proof response sent · peer receipt unknown":
		outcome = "proof_response_sent_receipt_unknown"
		acceptance = "accepted"
	case "session authenticated":
		outcome = "authenticated"
		acceptance = "accepted"
	case "connectivity budget exhausted":
		outcome = "connectivity_budget_exhausted"
		acceptance = "accepted"
	case "waiting for initiator connection":
		acceptance = "accepted"
	case "unreachable", "proof failed":
		outcome = "failed"
		acceptance = "accepted"
	case "cancelled":
		outcome = "cancelled"
	case "expired":
		outcome = "expired"
	default:
		if session.Direction == "initiator" {
			acceptance = "not_received"
		} else if session.Direction == "responder" {
			acceptance = "awaiting_local_accept"
		}
	}
	if session.ProofState != "" {
		proof = interactiveProofResult(session)
	}
	switch session.State {
	case "authenticated transport · proof pending":
		proof = "pending"
	case "authenticated transport · awaiting initiator proof":
		proof = "waiting_for_initiator_proof"
	case "proof response sent · peer receipt unknown":
		proof = "response_sent_peer_receipt_unknown"
	case "session authenticated":
		proof = "completed"
	case "proof failed":
		proof = "failed"
	case "accepted · checking candidates", "accepted · bounded checks pending", "bounded connectivity checks", "connectivity budget exhausted", "unreachable", "cancelled", "expired":
		proof = "not_completed"
	}
	remaining := time.Duration(0)
	if !session.ExpiresAt.IsZero() {
		remaining = time.Until(session.ExpiresAt)
		if remaining < 0 {
			remaining = 0
		}
	}
	result := map[string]any{
		"protocol_version":             invite.InteractiveSessionV3Schema,
		"session":                      session,
		"session_state":                session.State,
		"action_required":              action,
		"transport":                    transport,
		"transport_authenticated":      transportAuthenticated,
		"proof_state":                  proof,
		"session_outcome":              outcome,
		"acceptance_state":             acceptance,
		"local_authorization_state":    session.AuthorizationState,
		"local_time_remaining_seconds": int64(remaining / time.Second),
		"remote_candidate_age":         "unknown",
		"session_failure":              session.State == "unreachable" || session.State == "proof failed" || session.State == "connectivity budget exhausted",
		"cancelled":                    session.State == "cancelled",
		"expired":                      session.State == "expired",
	}
	for key, value := range extra {
		result[key] = value
	}
	return result
}

func interactiveV4Result(session invite.InteractiveSession, extra map[string]any) map[string]any {
	remaining := time.Duration(0)
	transport := session.Transport
	if transport == "" {
		transport = "unknown"
	}
	if !session.ExpiresAt.IsZero() {
		remaining = max(0, time.Until(session.ExpiresAt))
	}
	proof := interactiveProofResult(session)
	result := map[string]any{
		"protocol_version":             invite.InteractiveSessionV4Schema,
		"session":                      session,
		"session_state":                session.State,
		"peer_id":                      session.PeerID,
		"transport":                    transport,
		"transport_authenticated":      session.Transport != "",
		"proof_state":                  proof,
		"local_authorization_state":    session.AuthorizationState,
		"local_time_remaining_seconds": int64(remaining / time.Second),
	}
	for key, value := range extra {
		result[key] = value
	}
	return result
}

func interactiveProofResult(session invite.InteractiveSession) string {
	switch session.ProofState {
	case "response verified locally":
		return "completed"
	case "response sent · peer receipt unknown":
		return "response_sent_peer_receipt_unknown"
	case "request verified · response prepared for write", "response prepared for write":
		return "response_prepared"
	case "response write failed", "failed":
		return "failed"
	case "request sent · awaiting signed response":
		return "pending_response"
	case "request created", "awaiting peer proof request":
		return "pending"
	}
	switch session.State {
	case "authenticated transport · proof pending":
		return "pending"
	case "authenticated transport · awaiting initiator proof":
		return "waiting_for_initiator_proof"
	case "proof response sent · peer receipt unknown":
		return "response_sent_peer_receipt_unknown"
	case "session authenticated":
		return "completed"
	case "proof failed":
		return "failed"
	case "accepted · checking candidates", "accepted · bounded checks pending", "bounded connectivity checks", "connectivity budget exhausted", "unreachable", "cancelled", "expired":
		return "not_completed"
	default:
		return "pending"
	}
}

func interactiveV5Result(session invite.InteractiveSession, extra map[string]any) map[string]any {
	result := interactiveV4Result(session, extra)
	result["protocol_version"] = invite.InteractiveSessionV5Schema
	result["ice_status"] = session.ICEStatus
	result["ice_candidate_count"] = session.ICECandidateCount
	result["ice_nominated"] = session.ICENominated
	result["ice_quic_path_matched"] = session.ICEQUICPathMatched
	return result
}

func interactiveV6Result(session invite.InteractiveSession, extra map[string]any) map[string]any {
	result := interactiveV5Result(session, extra)
	result["protocol_version"] = invite.InteractiveSessionV6Schema
	return result
}

func interactiveV7Result(session invite.InteractiveSession, extra map[string]any) map[string]any {
	result := interactiveV6Result(session, extra)
	result["protocol_version"] = invite.InteractiveSessionV7Schema
	return result
}

func confirmedPeerArgument(args []string) (peer.ID, error) {
	if len(args) != 1 {
		return "", errors.New("review the full participant Peer ID, then repeat the same connect command with --confirm-peer <full-peer-id>")
	}
	id, err := peer.Decode(args[0])
	if err != nil {
		return "", fmt.Errorf("invalid confirmed Peer ID: %w", err)
	}
	return id, nil
}

type candidateDiagnostic struct {
	PeerID            string    `json:"peer_id"`
	Address           string    `json:"multiaddress"`
	Transport         string    `json:"transport"`
	Family            string    `json:"family"`
	Source            string    `json:"source"`
	Verification      string    `json:"verification"`
	ObservedAt        time.Time `json:"observed_at"`
	Age               string    `json:"age"`
	RemainingTTL      string    `json:"remaining_ttl"`
	NetworkGeneration uint64    `json:"network_generation,omitempty"`
	SocketID          string    `json:"socket_id,omitempty"`
	SocketGeneration  uint64    `json:"socket_generation,omitempty"`
}

type interactiveCandidateDiagnostic struct {
	SessionID         string    `json:"session_id"`
	Direction         string    `json:"invite_direction"`
	Side              string    `json:"side"`
	PeerID            string    `json:"peer_id"`
	Address           string    `json:"multiaddress"`
	Transport         string    `json:"transport"`
	Family            string    `json:"family"`
	Source            string    `json:"source"`
	Claim             string    `json:"claim"`
	ObservedAt        time.Time `json:"observed_at"`
	ExpiresAt         time.Time `json:"expires_at"`
	Age               string    `json:"age"`
	RemainingTTL      string    `json:"remaining_ttl"`
	Sequence          uint64    `json:"sequence,omitempty"`
	NetworkGeneration uint64    `json:"network_generation,omitempty"`
	SocketGeneration  uint64    `json:"socket_generation,omitempty"`
}

func buildDiagnosticExport(core *node.Node) map[string]any {
	now := time.Now()
	snapshot := core.Snapshot()
	candidates := core.CandidateSnapshot(now)
	diagnostics := make([]candidateDiagnostic, 0, len(candidates))
	for _, candidate := range candidates {
		remaining := time.Until(candidate.ExpiresAt).Round(time.Millisecond)
		if remaining < 0 {
			remaining = 0
		}
		diagnostics = append(diagnostics, candidateDiagnostic{PeerID: candidate.PeerID, Address: candidate.Address,
			Transport: candidate.Transport, Family: candidate.Family, Source: string(candidate.Source),
			Verification: candidate.Verification, ObservedAt: candidate.ObservedAt, Age: now.Sub(candidate.ObservedAt).Round(time.Millisecond).String(),
			RemainingTTL: remaining.String(), NetworkGeneration: candidate.NetworkGeneration, SocketID: candidate.SocketID, SocketGeneration: candidate.SocketGeneration})
	}
	interactiveCandidates := core.InteractiveCandidateSnapshot(now)
	interactiveDiagnostics := make([]interactiveCandidateDiagnostic, 0, len(interactiveCandidates))
	for _, candidate := range interactiveCandidates {
		remaining := candidate.ExpiresAt.Sub(now).Round(time.Millisecond)
		if remaining < 0 {
			remaining = 0
		}
		age := now.Sub(candidate.ObservedAt).Round(time.Millisecond)
		interactiveDiagnostics = append(interactiveDiagnostics, interactiveCandidateDiagnostic{SessionID: candidate.SessionID,
			Direction: candidate.Direction, Side: candidate.Side, PeerID: candidate.PeerID, Address: candidate.Address,
			Transport: candidate.Transport, Family: candidate.Family, Source: candidate.Source, Claim: candidate.Claim,
			ObservedAt: candidate.ObservedAt, ExpiresAt: candidate.ExpiresAt, Age: age.String(), RemainingTTL: remaining.String(),
			Sequence: candidate.Sequence, NetworkGeneration: candidate.NetworkGeneration, SocketGeneration: candidate.SocketGeneration})
	}
	return map[string]any{"schema_version": 1, "generated_at": now, "reachability_claims_are_not_proof": true, "snapshot": snapshot, "nat_profile": snapshot.NATProfile,
		"candidates": diagnostics, "interactive_candidates": interactiveDiagnostics, "events": core.RecentEvents(200)}
}

func runAutomationCLI(ctx context.Context, argv []string) error {
	options, args, err := parseAutomationOptions(argv)
	if err != nil {
		return &automationExitError{code: 2, err: err}
	}
	if len(args) == 0 {
		return &automationExitError{code: 2, err: errors.New("a command is required")}
	}
	command, commandArgs := args[0], args[1:]
	if command == "nat" && len(commandArgs) > 0 && strings.EqualFold(commandArgs[0], "analyze") {
		if len(commandArgs) != 2 || options.input != "" || options.output != "" || options.messageSet {
			return &automationExitError{code: 2, err: errors.New("usage: pornaul nat analyze <bundle.zip> [--json]")}
		}
		analysis, analyzeErr := analyzeNATBundleFile(commandArgs[1])
		if analyzeErr != nil {
			return &automationExitError{code: 4, err: analyzeErr}
		}
		if options.json {
			encoded, marshalErr := json.MarshalIndent(analysis, "", "  ")
			if marshalErr != nil {
				return &automationExitError{code: 4, err: marshalErr}
			}
			fmt.Fprintln(os.Stdout, string(encoded))
		} else {
			fmt.Fprintf(os.Stdout, "NAT bundle schema %d · %d events · %d sessions · %d dropped\n", analysis.SchemaVersion, analysis.EventCount, analysis.SessionCount, analysis.DroppedEvents)
			for _, session := range analysis.Sessions {
				fmt.Fprintf(os.Stdout, "%s · %d events · %s → %s\n", session.Session, session.EventCount, session.FirstBoundary, session.LastBoundary)
				if session.LastConfirmedBoundary != "" {
					fmt.Fprintln(os.Stdout, "  Last confirmed boundary:", session.LastConfirmedBoundary)
				}
				if session.LastProofState != "" || session.LastAuthorizationState != "" {
					fmt.Fprintf(os.Stdout, "  Local authorization/proof: %s / %s\n", diagnosticValueOrUnknown(session.LastAuthorizationState), diagnosticValueOrUnknown(session.LastProofState))
				}
				if len(session.Directions) > 0 || len(session.DialInitiators) > 0 || len(session.Paths) > 0 {
					fmt.Fprintf(os.Stdout, "  Observed direction/initiator/path: %s / %s / %s\n",
						strings.Join(session.Directions, ","), strings.Join(session.DialInitiators, ","), strings.Join(session.Paths, ","))
				}
			}
			for _, strategy := range analysis.Strategies {
				fmt.Fprintf(os.Stdout, "Strategy %s · %d scheduled · %d started · %d finished · %d skipped", strategy.Name, strategy.Scheduled, strategy.Started, strategy.Finished, strategy.Skipped)
				for _, outcome := range []string{"connected", "completed", "failed", "canceled"} {
					if count := strategy.Outcomes[outcome]; count > 0 {
						fmt.Fprintf(os.Stdout, " · %s=%d", outcome, count)
					}
				}
				fmt.Fprintln(os.Stdout)
			}
			for _, capability := range analysis.Capabilities {
				fmt.Fprintf(os.Stdout, "Capability %s · local supported=%t enabled=%t availability=%s eligibility=%s · remote advertised/enabled/available snapshots=%d/%d/%d · scheduled/started/attempts/ICE nominations/authenticated paths=%d/%d/%d/%d/%d\n",
					capability.Name, capability.Supported, capability.Enabled, capability.Availability, capability.Eligibility,
					capability.RemoteAdvertised, capability.RemoteEnabledSnapshots, capability.RemoteAvailableSnapshots,
					capability.Scheduled, capability.Started, capability.Attempts, capability.ICENominations, capability.AuthenticatedPaths)
			}
			if len(analysis.Capabilities) > 0 {
				fmt.Fprintln(os.Stdout, "Capability snapshot counts include signed revisions; absent events are not inferred as unsupported or ineligible.")
			}
			for _, predictor := range analysis.Predictors {
				fmt.Fprintf(os.Stdout, "Predictor %s · %d model evaluations · %d serialized candidates", predictor.Model, predictor.Evaluated, predictor.Generated)
				for _, outcome := range []string{"candidate-selected", "candidate-deduplicated", "candidate-budgeted-out", "candidate-rejected", "no-hypothesis", "not-evaluated"} {
					if count := predictor.Outcomes[outcome]; count > 0 {
						fmt.Fprintf(os.Stdout, " · %s=%d", outcome, count)
					}
				}
				fmt.Fprintln(os.Stdout, " · generated candidates remain unverified hypotheses, not connectivity or causal-success evidence")
			}
			for _, candidate := range analysis.PredictionCandidates {
				fmt.Fprintf(os.Stdout, "Prediction %s[%d] · evaluated sources=%s · serialized model=%s\n", candidate.Session, candidate.Index,
					strings.Join(candidate.EvaluatedModels, ","), strings.Join(candidate.SerializedModels, ","))
			}
			for _, reason := range []string{"capability-disabled", "missing-candidate", "insufficient-evidence", "transport-unavailable", "expired-observation", "socket-generation-mismatch", "network-generation-mismatch", "candidate-policy-rejected", "missing-coordination-grant", "relay-unavailable", "attempt-budget-exhausted", "deadline-expired", "superseded-by-authenticated-success", "canceled"} {
				if count := analysis.Reasons[reason]; count > 0 {
					fmt.Fprintf(os.Stdout, "Reason %s · %d\n", reason, count)
				}
			}
			for _, gap := range analysis.Gaps {
				fmt.Fprintln(os.Stdout, "Diagnostic gap:", gap)
			}
		}
		return nil
	}
	if command == "daemon" {
		if len(commandArgs) != 1 || (commandArgs[0] != "stop" && commandArgs[0] != "status") {
			return &automationExitError{code: 2, err: errors.New("usage: pornaul daemon stop|status [--profile name]")}
		}
		if commandArgs[0] == "stop" {
			command = "daemon.stop"
		} else {
			command = "daemon.status"
		}
		commandArgs = nil
	}
	profileDir, err := localControlProfileDir(options.profile)
	if err != nil {
		return &automationExitError{code: 2, err: err}
	}
	var requestCommand string
	var positional []string
	if command == "connect" && len(commandArgs) == 0 && options.input != "" {
		// A token supplied through --input is still a connect URL. Resolve it
		// as the Invite/Accept path before validating identity confirmation.
		requestCommand = "invite.connect"
	} else {
		requestCommand, positional, err = mapAutomationCommand(command, commandArgs)
		if err != nil {
			return &automationExitError{code: 2, err: err}
		}
	}
	request := localapi.Request{Command: requestCommand, Args: positional, TimeoutMS: int(options.timeout / time.Millisecond)}
	if requestCommand == "nat.export" {
		fmt.Fprintln(os.Stderr, "Privacy notice: the ZIP contains sanitized local NAT facts and opt-in pseudonymized event data; it excludes private keys, Invite URLs, credentials, raw Peer IDs and full IP endpoints. Review the destination before sharing.")
	}
	if options.messageSet && requestCommand != "chat.send" {
		return &automationExitError{code: 2, err: errors.New("--message is only valid for chat send")}
	}
	if options.confirmPeer != "" && requestCommand != "invite.connect" {
		return &automationExitError{code: 2, err: errors.New("--confirm-peer is only valid when connecting with an invitation URL")}
	}
	if options.confirmPeer != "" {
		if _, decodeErr := peer.Decode(options.confirmPeer); decodeErr != nil {
			return &automationExitError{code: 2, err: fmt.Errorf("invalid --confirm-peer Peer ID: %w", decodeErr)}
		}
	}
	if options.input != "" && requestCommand != "chat.send" && !strings.HasPrefix(requestCommand, "invite.") {
		return &automationExitError{code: 2, err: errors.New("--input is only valid for chat send and invitation commands")}
	}
	if options.output != "" && !strings.HasPrefix(requestCommand, "invite.") {
		return &automationExitError{code: 2, err: errors.New("--output is only valid for invitation commands")}
	}
	if options.input != "" && strings.HasPrefix(requestCommand, "invite.") && !automationCommandConsumesToken(requestCommand) {
		return &automationExitError{code: 2, err: errors.New("--input is not used by this invitation command")}
	}
	if options.output != "" && strings.HasPrefix(requestCommand, "invite.") && !automationCommandReturnsToken(requestCommand) && !labPredictiveCommandReturnsToken(requestCommand) {
		return &automationExitError{code: 2, err: errors.New("--output is not used by this invitation command")}
	}
	if requestCommand == "chat.send" {
		request.Input, err = readChatInput(options.input, options.message, options.messageSet)
		if err != nil {
			return &automationExitError{code: 2, err: err}
		}
	}
	if automationCommandConsumesToken(requestCommand) {
		request.Input, err = readAutomationInput(options.input, positional)
		if err != nil {
			return &automationExitError{code: 2, err: err}
		}
		request.Args = nil
	}
	if options.confirmPeer != "" {
		request.Args = []string{options.confirmPeer}
	}
	if requestCommand == "wait.peer-connected" {
		request.Args = positional
	}
	displayCommand := command
	if command == "chat" && len(commandArgs) > 0 {
		displayCommand += " " + commandArgs[0]
	}
	if command == "status" && len(commandArgs) > 0 {
		displayCommand += " " + commandArgs[0]
	}
	response, err := localapi.Call(ctx, profileDir, request)
	if err == nil && statusSummaryFallbackRequired(requestCommand, response) {
		response, err = localapi.Call(ctx, profileDir, localapi.Request{Command: "status.summary", TimeoutMS: request.TimeoutMS})
		if err == nil {
			displayCommand = "status summary"
		}
	}
	if err != nil {
		code := 3
		if errors.Is(err, context.DeadlineExceeded) {
			code = 5
		}
		if options.json {
			response := localapi.Response{Version: localapi.ProtocolVersion, OK: false, Code: map[int]string{3: "daemon_unavailable", 5: "timeout"}[code], Error: err.Error()}
			printAutomationResponse(response, options, displayCommand)
			return &automationExitError{code: code, err: err, printed: true}
		}
		return &automationExitError{code: code, err: err}
	}
	if err := prepareAutomationToken(&response, options); err != nil {
		return &automationExitError{code: 4, err: err}
	}
	if !response.OK {
		printAutomationResponse(response, options, displayCommand)
		code := 4
		if response.Code == "wait_timeout" {
			code = 5
		} else if response.Code == "usage" || response.Code == "invalid_peer_id" || response.Code == "invalid_limit" || response.Code == "invalid_message" {
			code = 2
		}
		return &automationExitError{code: code, err: errors.New(response.Error), printed: true}
	}
	printAutomationResponse(response, options, displayCommand)
	return nil
}

func statusSummaryFallbackRequired(command string, response localapi.Response) bool {
	return (command == "status" || command == "daemon.status") && !response.OK && response.Code == "response_too_large"
}

// prepareAutomationToken exports successful invite tokens as before, and also
// preserves a candidate update returned alongside a failed connectivity check.
// Error responses never print signed token material unless the caller explicitly
// requests an output destination.
func prepareAutomationToken(response *localapi.Response, options automationOptions) error {
	if response == nil {
		return nil
	}
	token, found := tokenFromData(response.Data)
	if !found {
		return nil
	}
	if options.output == "" {
		if data, ok := response.Data.(map[string]any); ok && (data["protocol_version"] == invite.InteractiveSessionV3Schema || data["protocol_version"] == invite.InteractiveSessionV4Schema || data["protocol_version"] == invite.InteractiveSessionV6Schema || data["protocol_version"] == invite.InteractiveSessionV7Schema || isLabPredictiveProtocolVersion(data["protocol_version"])) {
			hasToken := token != ""
			safe := redactAutomationToken(data)
			if hasToken {
				safe["token_output_hint"] = "repeat with --output FILE to create without overwrite, or --output - for explicit raw output"
				if !response.OK {
					response.Error += "; the signed invitation remains available with --output FILE or explicit --output -"
				}
			}
			response.Data = safe
			return nil
		}
		if !response.OK {
			data, _ := response.Data.(map[string]any)
			response.Data = redactAutomationToken(data)
			if data != nil {
				if _, hasUpdate := data["candidate_update"].(string); hasUpdate {
					sessionID := ""
					if session, ok := data["session"].(map[string]any); ok {
						sessionID, _ = session["id"].(string)
						if sessionID == "" {
							sessionID, _ = session["session_id"].(string)
						}
					}
					if sessionID != "" {
						response.Error += fmt.Sprintf("; a signed candidate update was generated; export a fresh update with `session refresh %s --output FILE`", sessionID)
					} else {
						response.Error += "; a signed candidate update was generated; use `session refresh <session-id> --output FILE` to export it for delivery"
					}
				}
			}
		}
		return nil
	}
	if options.output == "-" {
		fmt.Fprintln(os.Stdout, token)
		response.Data = map[string]any{"written_to": "stdout"}
		return nil
	}
	if err := writeTokenExclusive(options.output, token); err != nil {
		return err
	}
	data, _ := response.Data.(map[string]any)
	safeData := map[string]any{"written_to": options.output}
	if data != nil {
		if session, ok := data["session"]; ok {
			safeData["session"] = session
		}
	}
	response.Data = safeData
	return nil
}

func redactAutomationToken(data map[string]any) map[string]any {
	if data == nil {
		return nil
	}
	redacted := make(map[string]any, len(data))
	for key, value := range data {
		if key != "token" && key != "candidate_update" {
			redacted[key] = value
		}
	}
	if _, ok := data["token"].(string); ok {
		redacted["token_available"] = true
	}
	if _, ok := data["candidate_update"].(string); ok {
		redacted["candidate_update_available"] = true
	}
	return redacted
}

func parseAutomationOptions(values []string) (automationOptions, []string, error) {
	options := automationOptions{timeout: localapi.RequestTimeout}
	var positional []string
	for index := 0; index < len(values); index++ {
		value := values[index]
		if value == "--" {
			positional = append(positional, values[index+1:]...)
			break
		}
		switch {
		case value == "--json":
			options.json = true
		case value == "--human":
			options.json = false
		case value == "--profile" || value == "--input" || value == "--output" || value == "--timeout" || value == "--message" || value == "--confirm-peer":
			if index+1 >= len(values) {
				return options, nil, fmt.Errorf("%s requires a value", value)
			}
			index++
			switch value {
			case "--profile":
				options.profile = values[index]
			case "--confirm-peer":
				options.confirmPeer = values[index]
			case "--input":
				options.input = values[index]
			case "--output":
				options.output = values[index]
			case "--timeout":
				duration, err := time.ParseDuration(values[index])
				if err != nil || duration < time.Millisecond || duration > localapi.MaxRequestTimeout {
					return options, nil, fmt.Errorf("--timeout must be between 1ms and %s", localapi.MaxRequestTimeout)
				}
				options.timeout = duration
			case "--message":
				options.message = values[index]
				options.messageSet = true
			}
		case strings.HasPrefix(value, "--"):
			return options, nil, fmt.Errorf("unknown automation option %q", value)
		default:
			positional = append(positional, value)
		}
	}
	return options, positional, nil
}

func mapAutomationCommand(command string, args []string) (string, []string, error) {
	if mapped, mappedArgs, handled, err := mapLabPredictiveAutomationCommand(command, args); handled {
		return mapped, mappedArgs, err
	}
	if command == "nat" {
		if len(args) == 0 {
			return "", nil, errors.New("usage: nat test [full]|status|export <path>|cancel|record start|stop|analyze <bundle.zip>")
		}
		verb, rest := strings.ToLower(args[0]), args[1:]
		switch verb {
		case "test":
			if len(rest) > 1 || len(rest) == 1 && !strings.EqualFold(rest[0], "full") {
				return "", nil, errors.New("usage: nat test [full]")
			}
			return "nat.test", rest, nil
		case "status", "cancel":
			if len(rest) != 0 {
				return "", nil, fmt.Errorf("usage: nat %s", verb)
			}
			return "nat." + verb, nil, nil
		case "export":
			if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
				return "", nil, errors.New("usage: nat export <new-file-path>")
			}
			return "nat.export", rest, nil
		case "record":
			if len(rest) != 1 || !strings.EqualFold(rest[0], "start") && !strings.EqualFold(rest[0], "stop") {
				return "", nil, errors.New("usage: nat record start|stop")
			}
			return "nat.record", []string{strings.ToLower(rest[0])}, nil
		case "analyze":
			return "nat.analyze", rest, nil
		default:
			return "", nil, fmt.Errorf("unknown nat command %q", verb)
		}
	}
	if command == "invite" {
		if len(args) == 0 {
			return "invite.v7.create", nil, nil
		}
		verb, rest := args[0], args[1:]
		switch verb {
		case "create":
			if len(rest) == 0 {
				return "invite.v7.create", nil, nil
			}
			if len(rest) == 1 && strings.EqualFold(rest[0], "v5") {
				return "invite.v5.create", nil, nil
			}
			if len(rest) == 1 && strings.EqualFold(rest[0], "v6") {
				return "invite.v6.create", nil, nil
			}
			if len(rest) == 1 && strings.EqualFold(rest[0], "v7") {
				return "invite.v7.create", nil, nil
			}
			if len(rest) == 1 && strings.EqualFold(rest[0], "v4") {
				return "invite.v4.create", nil, nil
			}
			if len(rest) > 0 && strings.EqualFold(rest[0], "v3") {
				return "invite.v3.create", rest[1:], nil
			}
			return "invite.create", rest, nil
		case "v4":
			if len(rest) != 0 {
				return "", nil, errors.New("usage: invite v4")
			}
			return "invite.v4.create", nil, nil
		case "v5":
			if len(rest) != 0 {
				return "", nil, errors.New("usage: invite v5")
			}
			return "invite.v5.create", nil, nil
		case "v6":
			if len(rest) != 0 {
				return "", nil, errors.New("usage: invite v6")
			}
			return "invite.v6.create", nil, nil
		case "v7":
			if len(rest) != 0 {
				return "", nil, errors.New("usage: invite v7")
			}
			return "invite.v7.create", nil, nil
		case "import":
			if len(rest) == 1 && strings.EqualFold(rest[0], "v3") {
				return "invite.v3.import-invite", nil, nil
			}
			return "", nil, errors.New("usage: invite import v3 --input FILE|-")
		case "accept":
			if len(rest) > 0 && strings.EqualFold(rest[0], "v3") {
				return "invite.v3.accept", rest[1:], nil
			}
			return "invite.accept", rest, nil
		case "import-accept":
			if len(rest) == 1 && strings.EqualFold(rest[0], "v3") {
				return "invite.v3.import-accept", nil, nil
			}
			return "", nil, errors.New("usage: invite import-accept v3 --input FILE|-")
		case "confirm-responder":
			if len(rest) > 0 && strings.EqualFold(rest[0], "v3") {
				return "invite.v3.confirm-responder", rest[1:], nil
			}
			return "", nil, errors.New("usage: invite confirm-responder v3 <session-id> <peer-id>")
		case "decline":
			if len(rest) > 0 && strings.EqualFold(rest[0], "v3") {
				return "invite.v3.decline", rest[1:], nil
			}
			return "", nil, errors.New("usage: invite decline v3 <session-id>")
		case "confirm":
			return "invite.confirm", rest, nil
		case "connect":
			return "invite.connect", rest, nil
		case "update":
			if len(rest) > 0 && strings.EqualFold(rest[0], "v3") {
				if len(rest) < 2 {
					return "", nil, errors.New("usage: invite update v3 create|import|send|approve [session-id]")
				}
				switch strings.ToLower(rest[1]) {
				case "create":
					return "invite.v3.update-create", rest[2:], nil
				case "import":
					if len(rest) != 2 {
						return "", nil, errors.New("usage: invite update v3 import --input FILE|-")
					}
					return "invite.v3.update-import", nil, nil
				case "send":
					return "invite.v3.update-send", rest[2:], nil
				case "approve":
					return "invite.v3.update-approve", rest[2:], nil
				default:
					return "", nil, fmt.Errorf("unknown v3 candidate update operation %q", rest[1])
				}
			}
			return "invite.update", rest, nil
		default:
			return "", nil, fmt.Errorf("unknown invite command %q", verb)
		}
	}
	if command == "session" {
		if len(args) == 0 {
			return "", nil, errors.New("usage: session status [v3]|cancel [v3]|refresh")
		}
		verb, rest := args[0], args[1:]
		switch verb {
		case "status":
			if len(rest) == 1 && strings.EqualFold(rest[0], "v3") {
				return "session.v3.status", nil, nil
			}
			if len(rest) != 0 {
				return "", nil, errors.New("usage: session status [v3]")
			}
			return "session.status", nil, nil
		case "cancel":
			if len(rest) > 0 && strings.EqualFold(rest[0], "v3") {
				return "session.v3.cancel", rest[1:], nil
			}
			return "session.cancel", rest, nil
		case "refresh":
			return "session.refresh", rest, nil
		default:
			return "", nil, fmt.Errorf("unknown session command %q", verb)
		}
	}
	if command == "stun" {
		if len(args) != 1 || (args[0] != "status" && args[0] != "external") {
			return "", nil, errors.New("usage: stun status|external")
		}
		return "stun." + args[0], nil, nil
	}
	if command == "chat" {
		if len(args) == 0 {
			return "", nil, errors.New("usage: chat send|list|history")
		}
		switch args[0] {
		case "list":
			if len(args) != 1 {
				return "", nil, errors.New("usage: chat list")
			}
			return "chat.list", nil, nil
		case "history":
			if len(args) != 2 {
				return "", nil, errors.New("usage: chat history <peer-id>")
			}
			return "chat.history", args[1:], nil
		case "send":
			if len(args) != 2 {
				return "", nil, errors.New("usage: chat send <peer-id> --message TEXT|--input FILE|-")
			}
			return "chat.send", args[1:], nil
		default:
			return "", nil, fmt.Errorf("unknown chat command %q", args[0])
		}
	}
	if command == "wait" {
		if len(args) != 2 || args[0] != "peer-connected" {
			return "", nil, errors.New("usage: wait peer-connected <Peer-ID>")
		}
		return "wait.peer-connected", args[1:], nil
	}
	switch command {
	case "status", "daemon.status":
		if command == "status" && len(args) == 1 && args[0] == "summary" {
			return "status.summary", nil, nil
		}
		if len(args) != 0 {
			return "", nil, errors.New("usage: status [summary]")
		}
		return "status", nil, nil
	case "daemon.stop":
		return "daemon.stop", nil, nil
	case "peers", "connections", "diagnostics", "nat-profile", "events":
		return command, args, nil
	case "connect", "disconnect", "ping":
		if command == "connect" && len(args) == 1 && strings.HasPrefix(strings.ToLower(args[0]), config.ConnectURIScheme+"://") {
			return "invite.connect", args, nil
		}
		return command, args, nil
	default:
		return "", nil, fmt.Errorf("unknown automation command %q", command)
	}
}

type automationConnectionSummary struct {
	node.PeerSummary
	// AuthenticatedControlStateCached indicates that this live connection has
	// a validated remote Control declaration in the local process cache.
	AuthenticatedControlStateCached bool `json:"authenticated_control_state_cached"`
}

func buildAutomationStatusSummary(core *node.Node) map[string]any {
	snapshot := core.Snapshot()
	return map[string]any{
		"connected_peers":            snapshot.ConnectedPeers,
		"known_peer_count":           len(snapshot.KnownPeers),
		"roles":                      snapshot.Roles,
		"reachability":               snapshot.Reachability,
		"ipv4_reachability":          snapshot.IPv4Reachability,
		"ipv6_reachability":          snapshot.IPv6Reachability,
		"control_ready":              snapshot.ControlReady,
		"control_revision":           snapshot.ControlRevision,
		"control_remote_state_cache": snapshot.ControlRemoteStateCache,
		"network_generation":         snapshot.Network.Generation,
		"relay_mode":                 snapshot.Relay.Mode,
		"relay_service_status":       snapshot.Relay.ServiceStatus,
		"port_mapping_mode":          snapshot.PortMapping.Mode,
		"active_port_mappings":       snapshot.PortMapping.ActiveMappings,
	}
}

func printHumanStatusSummary(value map[string]any) {
	fmt.Fprintf(os.Stdout, "Connected peers: %v · known peers %v\n", value["connected_peers"], value["known_peer_count"])
	fmt.Fprintf(os.Stdout, "Control: ready=%v · revision=%v · remote states=%v\n", value["control_ready"], value["control_revision"], value["control_remote_state_cache"])
	fmt.Fprintf(os.Stdout, "Reachability: %v · IPv4 %v · IPv6 %v · network generation %v\n", value["reachability"], value["ipv4_reachability"], value["ipv6_reachability"], value["network_generation"])
	fmt.Fprintf(os.Stdout, "Relay: mode=%v · service=%v · port mapping=%v (%v active)\n", value["relay_mode"], value["relay_service_status"], value["port_mapping_mode"], value["active_port_mappings"])
}

func analyzeNATBundleFile(path string) (natinspector.Analysis, error) {
	file, err := os.Open(path)
	if err != nil {
		return natinspector.Analysis{}, errors.New("cannot open diagnostic bundle")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > natinspector.MaxBundleBytes {
		return natinspector.Analysis{}, errors.New("diagnostic bundle is empty or exceeds the size limit")
	}
	data, err := io.ReadAll(io.LimitReader(file, natinspector.MaxBundleBytes+1))
	if err != nil || len(data) > natinspector.MaxBundleBytes {
		return natinspector.Analysis{}, errors.New("cannot read bounded diagnostic bundle")
	}
	return natinspector.AnalyzeBundle(data)
}

func diagnosticValueOrUnknown(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}

func currentBuildRevision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && setting.Value != "" {
			return setting.Value
		}
	}
	return "unknown"
}

func automationCommandConsumesToken(command string) bool {
	switch command {
	case "invite.accept", "invite.confirm", "invite.connect", "invite.update",
		"invite.v3.import-invite", "invite.v3.import-accept", "invite.v3.update-import":
		return true
	default:
		return false
	}
}

func automationCommandReturnsToken(command string) bool {
	switch command {
	case "invite.create", "invite.accept", "invite.confirm", "invite.connect", "invite.update",
		"invite.v3.create", "invite.v3.accept", "invite.v3.update-create", "invite.v4.create", "invite.v5.create", "invite.v6.create", "invite.v7.create":
		return true
	default:
		return false
	}
}

func chatMessageResult(message p2pchat.Message) map[string]any {
	return map[string]any{"peer_id": message.PeerID, "message_id": message.ID, "status": message.Status, "timestamp": message.Timestamp, "delivery_ack": message.Status == "delivered"}
}

func readChatInput(input, message string, messageSet bool) (string, error) {
	if messageSet && input != "" {
		return "", errors.New("use either --message or --input, not both")
	}
	if messageSet {
		if err := p2pchat.ValidatePayload(message); err != nil {
			return "", err
		}
		return message, nil
	}
	if input == "" {
		return "", errors.New("provide chat text with --message TEXT or --input FILE|-")
	}
	var reader io.Reader
	if input == "-" {
		reader = io.LimitReader(os.Stdin, p2pchat.MaxPayloadBytes+1)
	} else {
		file, err := os.Open(input)
		if err != nil {
			return "", fmt.Errorf("open chat input: %w", err)
		}
		defer file.Close()
		reader = io.LimitReader(file, p2pchat.MaxPayloadBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return "", fmt.Errorf("read chat input: %w", err)
	}
	if err := p2pchat.ValidatePayload(string(data)); err != nil {
		return "", err
	}
	return string(data), nil
}

func readAutomationInput(input string, positional []string) (string, error) {
	if input == "" && len(positional) > 0 {
		value := strings.Join(positional, " ")
		if len(value) > invite.InvitationTextMaxBytes {
			return "", fmt.Errorf("input token exceeds %d bytes", invite.InvitationTextMaxBytes)
		}
		if strings.Contains(strings.ToLower(value), "prnlconnect://") {
			return normalizeLabAutomationInvitation(value)
		}
		return strings.TrimSpace(value), nil
	}
	if input == "" {
		return "", errors.New("provide a token directly, with --input FILE, or with --input -")
	}
	var reader io.Reader
	if input == "-" {
		reader = io.LimitReader(os.Stdin, invite.InvitationTextMaxBytes+1)
	} else {
		file, err := os.Open(input)
		if err != nil {
			return "", fmt.Errorf("open token input: %w", err)
		}
		defer file.Close()
		reader = io.LimitReader(file, invite.InvitationTextMaxBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return "", err
	}
	if len(data) > invite.InvitationTextMaxBytes {
		return "", fmt.Errorf("input token exceeds %d bytes", invite.InvitationTextMaxBytes)
	}
	if !utf8.Valid(data) {
		return "", errors.New("input token is not valid UTF-8")
	}
	value := string(data)
	if strings.Contains(strings.ToLower(value), "prnlconnect://") {
		return normalizeLabAutomationInvitation(value)
	}
	if bytes.HasSuffix(data, []byte("\r\n")) {
		data = bytes.TrimSuffix(data, []byte("\r\n"))
	} else {
		data = bytes.TrimSuffix(data, []byte("\n"))
	}
	value = string(data)
	if value == "" {
		return "", errors.New("input token is empty")
	}
	if strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n") {
		return "", errors.New("input must contain one complete token on a single line")
	}
	return value, nil
}

func tokenFromData(data any) (string, bool) {
	value, ok := data.(map[string]any)
	if !ok {
		return "", false
	}
	token, ok := value["token"].(string)
	if ok && token != "" {
		return token, true
	}
	token, ok = value["candidate_update"].(string)
	return token, ok && token != ""
}

func writeTokenExclusive(path, token string) error {
	if strings.TrimSpace(path) == "" || token == "" {
		return errors.New("token output path and token are required")
	}
	file, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create token output without overwriting an existing file: %w", err)
	}
	_, writeErr := io.WriteString(file, token+"\n")
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write token output: %w", err)
	}
	return nil
}

func printAutomationResponse(response localapi.Response, options automationOptions, command string) {
	if options.output == "-" {
		if data, ok := response.Data.(map[string]any); ok && data["written_to"] == "stdout" {
			// --output - is a raw-token channel; do not append status or JSON to it.
			if !response.OK {
				fmt.Fprintf(os.Stderr, "%s: %s\n", response.Code, response.Error)
			}
			return
		}
	}
	if options.json {
		data, err := json.MarshalIndent(response, "", "  ")
		if err == nil {
			fmt.Fprintln(os.Stdout, string(data))
		}
		return
	}
	if !response.OK {
		fmt.Fprintf(os.Stderr, "%s: %s\n", response.Code, response.Error)
		return
	}
	if command == "chat send" {
		if data, ok := response.Data.(map[string]any); ok {
			fmt.Fprintf(os.Stdout, "Chat message %v · %v · application ACK: %v\n", data["message_id"], data["status"], data["delivery_ack"])
			return
		}
	}
	if command == "chat history" {
		if values, ok := response.Data.([]any); ok {
			fmt.Fprintf(os.Stdout, "Chat history: %d message(s)\n", len(values))
			for _, value := range values {
				item, ok := value.(map[string]any)
				if !ok {
					continue
				}
				payload, _ := item["payload"].(string)
				peerID, _ := item["peer_id"].(string)
				direction, _ := item["direction"].(string)
				status, _ := item["status"].(string)
				timestamp, _ := item["timestamp"].(string)
				fmt.Fprintf(os.Stdout, "%s · %s · %s · %s\n%s\n", timestamp, direction, peerID, status, p2pchat.SanitizeDisplay(payload))
			}
			return
		}
	}
	if token, ok := tokenFromData(response.Data); ok {
		fmt.Fprintln(os.Stdout, token)
		return
	}
	if command == "status summary" {
		if value, ok := response.Data.(map[string]any); ok {
			printHumanStatusSummary(value)
			return
		}
	}
	if command == "status" || command == "daemon.status" {
		if value, ok := response.Data.(map[string]any); ok {
			printHumanStatus(value)
			return
		}
	}
	if command == "peers" || command == "connections" || command == "events" || command == "session.status" {
		if values, ok := response.Data.([]any); ok {
			fmt.Fprintf(os.Stdout, "%s: %d\n", command, len(values))
			for _, value := range values {
				data, err := json.Marshal(value)
				if err == nil {
					fmt.Fprintln(os.Stdout, string(data))
				}
			}
			return
		}
	}
	data, err := json.MarshalIndent(response.Data, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stdout, response.Data)
		return
	}
	fmt.Fprintln(os.Stdout, string(data))
}

func printHumanStatus(value map[string]any) {
	fmt.Fprintf(os.Stdout, "Peer ID: %v\n", value["PeerID"])
	fmt.Fprintf(os.Stdout, "Connected peers: %v\n", value["ConnectedPeers"])
	if peers, ok := value["KnownPeers"].([]any); ok {
		fmt.Fprintf(os.Stdout, "Known peers: %d\n", len(peers))
	}
	if roles, ok := value["Roles"].([]any); ok {
		fmt.Fprintf(os.Stdout, "Roles: %s\n", strings.Join(anyStrings(roles), ", "))
	}
	fmt.Fprintf(os.Stdout, "Reachability: %v · IPv4 %v · IPv6 %v\n", value["Reachability"], value["IPv4Reachability"], value["IPv6Reachability"])
	fmt.Fprintf(os.Stdout, "Control Protocol: ready=%v · revision=%v\n", value["ControlReady"], value["ControlRevision"])
	if addresses, ok := value["ListeningAddresses"].([]any); ok {
		fmt.Fprintln(os.Stdout, "Listening addresses:")
		for _, address := range addresses {
			fmt.Fprintf(os.Stdout, "  %v\n", address)
		}
	}
}

func anyStrings(values []any) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func localControlProfileDir(profile string) (string, error) {
	if profile == "" {
		if saved, found, err := config.LoadStartupConfig(); err != nil {
			return "", err
		} else if found {
			profile = saved.Profile
		}
	}
	if profile == "" {
		profile = "default"
	}
	return config.ProfileDir(profile)
}
