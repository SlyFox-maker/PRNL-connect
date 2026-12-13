//go:build !pornaul_lab

package main

import (
	"context"

	"github.com/pornaul/pornaul/internal/invite"
	"github.com/pornaul/pornaul/internal/localapi"
	"github.com/pornaul/pornaul/internal/node"
)

func normalizeLabAutomationInvitation(raw string) (string, error) {
	if invite.InteractiveV6URIType(raw) != "" {
		return invite.NormalizeInteractiveV6Text(raw)
	}
	return invite.NormalizeInvitationText(raw)
}

func mapLabPredictiveAutomationCommand(string, []string) (string, []string, bool, error) {
	return "", nil, false, nil
}

func labPredictiveCommandReturnsToken(string) bool { return false }

func isLabPredictiveProtocolVersion(any) bool { return false }

func labPredictiveAutomationHandler(*node.Node, context.Context, localapi.Request) (localapi.Response, bool) {
	return localapi.Response{}, false
}
