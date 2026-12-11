package invite

import (
	"strings"
	"testing"
)

func TestNormalizeInvitationTextRemovesOnlyFormattingWhitespaceInEncodedParts(t *testing.T) {
	tests := []struct {
		name string
		uri  string
	}{
		{name: "connect link v1", uri: "prnlconnect://invite/v1/12D3KooWAbc?addr=%2Fip4%2F8.8.8.8%2Ftcp%2F4001%2Fp2p%2F12D3KooWAbc&transport=auto"},
		{name: "advanced v2", uri: "prnlconnect://invite/v2/eyJzY2hlbWEiOjJ9"},
		{name: "interactive v1 invite", uri: "prnlconnect://session/v1/invite/eyJ2IjoxfQ"},
		{name: "interactive v2 accept", uri: "prnlconnect://session/v2/accept/eyJ2IjoxfQ"},
		{name: "interactive v3 update", uri: "prnlconnect://session/v3/candidate-update/eyJ2IjoxfQ"},
		{name: "interactive v5 invite", uri: "prnlconnect://session/v5/invite/eyJ2IjoxfQ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var wrapped string
			if strings.Contains(tt.uri, "invite/v1/") {
				prefix, query, _ := strings.Cut(tt.uri, "?")
				wrapped = prefix + "?" + strings.ReplaceAll(query, "%2F", "%\r\n \t2F")
			} else {
				prefix, payload, _ := strings.Cut(tt.uri, "ey")
				wrapped = prefix + "ey\n" + payload
			}
			got, err := NormalizeInvitationText(wrapped)
			if err != nil {
				t.Fatalf("NormalizeInvitationText() error = %v", err)
			}
			if got != tt.uri {
				t.Fatalf("normalized URI changed bytes outside formatting whitespace:\n got %q\nwant %q", got, tt.uri)
			}
		})
	}
}

func TestNormalizeInvitationTextRejectsAmbiguousOrUnsafeInput(t *testing.T) {
	token := "prnlconnect://session/v3/accept/eyJ2IjoxfQ"
	tests := []struct {
		name string
		text string
	}{
		{name: "two tokens", text: token + "\n" + token},
		{name: "whitespace in URI version", text: "prnlconnect://session/v3\n/accept/eyJ2IjoxfQ"},
		{name: "whitespace in Connect Link parameter name", text: "prnlconnect://invite/v1/12D3KooWAbc?ad\ndr=%2Fip4%2F8.8.8.8%2Ftcp%2F4001%2Fp2p%2F12D3KooWAbc&transport=auto"},
		{name: "whitespace in Connect Link plain transport value", text: "prnlconnect://invite/v1/12D3KooWAbc?addr=%2Fip4%2F8.8.8.8%2Ftcp%2F4001%2Fp2p%2F12D3KooWAbc&transport=au\nto"},
		{name: "unknown URI", text: "prnlconnect://session/v9/invite/eyJ2IjoxfQ"},
		{name: "multiple trailing line endings", text: token + "\n\n"},
		{name: "whitespace outside URI", text: " " + token},
		{name: "oversized before normalization", text: token + strings.Repeat(" ", InvitationTextMaxBytes)},
	}
	got, err := NormalizeInvitationText(token + "\nhelp")
	if err != nil || got != token+"help" {
		t.Fatalf("formatted trailing text should remain one altered token for the existing signature parser to reject: value=%q err=%v", got, err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := NormalizeInvitationText(tt.text); err == nil {
				t.Fatalf("NormalizeInvitationText(%q) = %q, want error", tt.text, got)
			}
		})
	}
	unicodeSpace := strings.Replace(token, "/accept/", "/accept/\u00a0", 1)
	got, err = NormalizeInvitationText(unicodeSpace)
	if err != nil || got != unicodeSpace {
		t.Fatalf("unsupported Unicode whitespace must remain untouched for the format parser to reject: %q %v", got, err)
	}
}
