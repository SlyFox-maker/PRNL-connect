//go:build pornaul_lab && linux

package main

import (
	"testing"

	"github.com/pornaul/pornaul/internal/invite"
)

func TestLaboratoryInviteV6CommandIsBoundedAndExplicit(t *testing.T) {
	for _, test := range []struct {
		args    []string
		want    []string
		wantErr bool
	}{
		{[]string{"v6", "psm", "641450"}, []string{"psm", "641450"}, false},
		{[]string{"v6", "n_plus_1", "-1"}, []string{"n_plus_1", "-1"}, false},
		{[]string{"v6", "spray", "641450"}, nil, true},
		{[]string{"v6", "psm", "9223372036854775808"}, nil, true},
		{[]string{"v6", "psm"}, nil, true},
	} {
		command, args, handled, err := mapLabPredictiveAutomationCommand("invite", test.args)
		if !handled || (err != nil) != test.wantErr {
			t.Fatalf("mapper(%v) handled=%t err=%v", test.args, handled, err)
		}
		if err == nil && (command != "invite.v6.create" || len(args) != len(test.want)) {
			t.Fatalf("mapper(%v) = %q %v", test.args, command, args)
		}
	}
	if !labPredictiveCommandReturnsToken("invite.v6.create") || labPredictiveCommandReturnsToken("invite.v5.create") {
		t.Fatal("laboratory token-output allowlist is not exact")
	}
	if !isLabPredictiveProtocolVersion(invite.InteractiveSessionV6LabSchema) || isLabPredictiveProtocolVersion(invite.InteractiveSessionV5Schema) {
		t.Fatal("laboratory response-version allowlist is not exact")
	}
}

func TestLaboratoryAutomationNormalizerSeparatesProductionAndLabV6Paths(t *testing.T) {
	uri := invite.InteractiveV6LabURIPath + "invite/QUJDREVGR0hJSktMTU5PUA"
	if got, err := normalizeLabAutomationInvitation(uri); err != nil || got != uri {
		t.Fatalf("laboratory normalizer rejected v6 URI: %q, %v", got, err)
	}
	if _, err := normalizeLabAutomationInvitation("prnlconnect://session/v6-lab/unknown/QUJD"); err == nil {
		t.Fatal("laboratory normalizer accepted an unknown v6 message kind")
	}
	if invite.InteractiveV6URIPath == invite.InteractiveV6LabURIPath {
		t.Fatal("production and laboratory v6 URI namespaces overlap")
	}
}
