//go:build !pornaul_lab

package main

import "testing"

func TestStandardBuildDoesNotExposeLaboratoryInviteV6(t *testing.T) {
	if _, _, handled, err := mapLabPredictiveAutomationCommand("invite", []string{"v6", "psm", "641450"}); handled || err != nil {
		t.Fatalf("standard binary exposed the lab Invite v6 mapper: handled=%t err=%v", handled, err)
	}
	if _, _, err := mapAutomationCommand("invite", []string{"v6", "psm", "641450"}); err == nil {
		t.Fatal("standard binary accepted the laboratory-only Invite v6 command")
	}
	if labPredictiveCommandReturnsToken("invite.v6.create") {
		t.Fatal("standard binary exposed laboratory Invite v6 token output")
	}
	if isLabPredictiveProtocolVersion(6) {
		t.Fatal("standard binary exposed laboratory Invite v6 response handling")
	}
	if _, err := normalizeLabAutomationInvitation("prnlconnect://session/v6/invite/QUJD"); err == nil {
		t.Fatal("standard build accepted the laboratory-only Invite v6 URI")
	}
}
