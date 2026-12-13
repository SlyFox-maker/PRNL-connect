//go:build !pornaul_lab

package main

import "testing"

func TestStandardBuildExposesOnlyProductionInviteV6(t *testing.T) {
	if _, _, handled, err := mapLabPredictiveAutomationCommand("invite", []string{"v6", "psm", "641450"}); handled || err != nil {
		t.Fatalf("standard binary exposed the lab Invite v6 mapper: handled=%t err=%v", handled, err)
	}
	if command, args, err := mapAutomationCommand("invite", []string{"v6"}); err != nil || command != "invite.v6.create" || len(args) != 0 {
		t.Fatalf("standard binary did not map production Invite v6: %q %v %v", command, args, err)
	}
	if _, _, err := mapAutomationCommand("invite", []string{"v6", "psm", "641450"}); err == nil {
		t.Fatal("standard binary accepted laboratory predictor arguments")
	}
	if labPredictiveCommandReturnsToken("invite.v6.create") {
		t.Fatal("standard binary exposed laboratory Invite v6 token output")
	}
	if isLabPredictiveProtocolVersion(6) {
		t.Fatal("standard binary exposed laboratory Invite v6 response handling")
	}
	if _, err := normalizeLabAutomationInvitation("prnlconnect://session/v6-lab/invite/QUJD"); err == nil {
		t.Fatal("standard build accepted the laboratory-only Invite v6 URI")
	}
}
