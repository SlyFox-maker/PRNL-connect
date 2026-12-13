//go:build pornaul_lab && linux

package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/localapi"
	"github.com/pornaul/pornaul/internal/node"
)

func mapLabPredictiveAutomationCommand(command string, args []string) (string, []string, bool, error) {
	if command != "invite" || len(args) == 0 || !strings.EqualFold(args[0], "v6") || len(args) == 1 {
		return "", nil, false, nil
	}
	if len(args) != 3 {
		return "invite.v6.create", nil, true, errors.New("usage: invite v6 n_plus_1|evm|psm|none <seed>")
	}
	if !labPredictiveModelAllowed(args[1]) {
		return "invite.v6.create", nil, true, errors.New("laboratory predictor is outside the bounded model allowlist")
	}
	if _, err := strconv.ParseInt(args[2], 10, 64); err != nil {
		return "invite.v6.create", nil, true, errors.New("laboratory predictor seed must be a signed 64-bit integer")
	}
	return "invite.v6.create", []string{args[1], args[2]}, true, nil
}

func normalizeLabAutomationInvitation(raw string) (string, error) {
	if invite.InteractiveV6LabURIType(raw) != "" {
		return invite.NormalizeInteractiveV6LabText(raw)
	}
	if invite.InteractiveV6URIType(raw) != "" {
		return invite.NormalizeInteractiveV6Text(raw)
	}
	return invite.NormalizeInvitationText(raw)
}

func labPredictiveCommandReturnsToken(command string) bool { return command == "invite.v6.create" }

func isLabPredictiveProtocolVersion(value any) bool {
	version, ok := value.(int)
	return ok && version == invite.InteractiveSessionV6LabSchema
}

func labPredictiveAutomationHandler(core *node.Node, ctx context.Context, request localapi.Request) (localapi.Response, bool) {
	failure := func(code string, err error, data any) (localapi.Response, bool) {
		if err == nil {
			err = errors.New("operation failed")
		}
		return localapi.Response{OK: false, Code: code, Error: err.Error(), Data: data}, true
	}
	ok := func(data any) (localapi.Response, bool) {
		return localapi.Response{OK: true, Data: data}, true
	}
	if core == nil {
		return failure("daemon_unavailable", errors.New("laboratory Core is unavailable"), nil)
	}
	if request.Command == "invite.v6.create" && len(request.Args) == 2 {
		if len(request.Args) != 2 {
			return failure("usage", errors.New("laboratory v6 requires one model and seed"), nil)
		}
		seed, err := strconv.ParseInt(request.Args[1], 10, 64)
		if err != nil || !labPredictiveModelAllowed(request.Args[0]) {
			return failure("usage", errors.New("laboratory predictor model or seed is invalid"), nil)
		}
		token, session, prediction, err := core.CreateInteractiveInviteV6Lab(ctx, request.Args[0], seed)
		if err != nil {
			return failure("invite_v6_create_failed", err, interactiveV6LabPredictionDiagnostic(prediction))
		}
		return ok(interactiveV6LabResult(session, prediction, map[string]any{"token": token}))
	} else if request.Command == "invite.v6.create" && len(request.Args) != 0 {
		return failure("usage", errors.New("production Invite v6 does not accept arguments"), nil)
	}
	if request.Command != "invite.connect" || invite.InteractiveV6LabURIType(request.Input) == "" {
		return localapi.Response{}, false
	}
	kind := invite.InteractiveV6LabURIType(request.Input)
	var expectedText string
	switch kind {
	case "invite":
		value, err := invite.ParseInteractiveInviteV6LabURI(request.Input)
		if err != nil {
			return failure("invite_v6_invalid", err, nil)
		}
		expectedText = value.Initiator
	case "accept":
		value, err := invite.ParseInteractiveAcceptV6LabURI(request.Input)
		if err != nil {
			return failure("invite_v6_invalid", err, nil)
		}
		expectedText = value.Responder
	default:
		return failure("invite_v6_invalid", errors.New("laboratory Invite v6 message type is invalid"), nil)
	}
	confirmed, err := confirmedPeerArgument(request.Args)
	if err != nil {
		return failure("identity_confirmation_required", err,
			map[string]any{"protocol_version": invite.InteractiveSessionV6LabSchema,
				"peer_id": expectedText, "identity_confirmation_required": true})
	}
	if confirmed.String() != expectedText {
		return failure("identity_confirmation_mismatch", errors.New("confirmed Peer ID does not match the signed laboratory v6 participant"), nil)
	}
	if kind == "invite" {
		model, seed, err := labPredictiveEnvironment()
		if err != nil {
			return failure("invite_v6_predictor_config_invalid", err, nil)
		}
		token, session, prediction, err := core.AcceptInteractiveInviteV6Lab(ctx, request.Input, confirmed, model, seed)
		if err != nil {
			return failure("invite_v6_accept_failed", err, interactiveV6LabPredictionDiagnostic(prediction))
		}
		return ok(interactiveV6LabResult(session, prediction, map[string]any{"token": token}))
	}
	session, prediction, err := core.ConnectInteractiveInviteV6Lab(ctx, request.Input, confirmed)
	if err != nil {
		return failure("invite_v6_connect_failed", err, interactiveV6LabResult(session, prediction, nil))
	}
	return ok(interactiveV6LabResult(session, prediction, nil))
}

func labPredictiveEnvironment() (string, int64, error) {
	model := os.Getenv("PRNL_LAB_PREDICTOR_MODEL")
	if model == "" {
		model = "none"
	}
	if !labPredictiveModelAllowed(model) {
		return "", 0, errors.New("laboratory predictor model is outside its allowlist")
	}
	seedText := os.Getenv("PRNL_LAB_PREDICTOR_SEED")
	if seedText == "" {
		seedText = "0"
	}
	seed, err := strconv.ParseInt(seedText, 10, 64)
	if err != nil {
		return "", 0, errors.New("laboratory predictor seed is invalid")
	}
	return model, seed, nil
}

func labPredictiveModelAllowed(model string) bool {
	switch model {
	case "none", "n_plus_1", "evm", "psm":
		return true
	default:
		return false
	}
}

func interactiveV6LabResult(session invite.InteractiveSession, prediction node.LabPredictionSummary, extra map[string]any) map[string]any {
	result := interactiveV5Result(session, extra)
	result["protocol_version"] = invite.InteractiveSessionV6LabSchema
	result["prediction"] = map[string]any{
		"model": prediction.Model, "status": prediction.Status, "provenance": prediction.Provenance,
		"sample_count": prediction.SampleCount, "candidate_count": prediction.CandidateCount,
		"candidate_port": prediction.CandidatePort, "offset": prediction.Offset,
		"confidence": prediction.Confidence,
	}
	return result
}

func interactiveV6LabPredictionDiagnostic(prediction node.LabPredictionSummary) map[string]any {
	return map[string]any{"prediction": map[string]any{
		"model": prediction.Model, "status": prediction.Status, "sample_count": prediction.SampleCount,
		"signed_host_candidate_count":    prediction.SignedHostCandidateCount,
		"signed_srflx_candidate_count":   prediction.SignedSrflxCandidateCount,
		"shared_socket_port_match_count": prediction.SharedSocketPortMatchCount,
		"ipv4_shared_socket_match_count": prediction.IPv4SharedSocketMatchCount,
	}}
}
