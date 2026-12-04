package tui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/pornaul/pornaul/internal/config"
	"github.com/pornaul/pornaul/internal/invite"
)

const invitationFileMaxBytes = invite.InteractiveSessionMaxBytes

func readInvitationTokenFile(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("an invitation file path is required")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open invitation file: %w", err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, invitationFileMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("read invitation file: %w", err)
	}
	if len(data) > invitationFileMaxBytes {
		return "", fmt.Errorf("invitation file exceeds %d bytes", invitationFileMaxBytes)
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("invitation file is not valid UTF-8")
	}
	// The exporter writes one final line feed. Remove only that framing byte;
	// do not normalize, unwrap, or otherwise change the signed URI.
	if bytes.HasSuffix(data, []byte("\r\n")) {
		data = bytes.TrimSuffix(data, []byte("\r\n"))
	} else {
		data = bytes.TrimSuffix(data, []byte("\n"))
	}
	value := string(data)
	if value == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("invitation file must contain one complete URI on a single line")
	}
	return value, nil
}

func invitationCommandForToken(token string) (string, error) {
	if strings.HasPrefix(token, invite.InteractiveSessionV3URIPath+"invite/") {
		return "invite import-v3", nil
	}
	if strings.HasPrefix(token, invite.InteractiveSessionV3URIPath+"accept/") {
		return "invite import-accept-v3", nil
	}
	if strings.HasPrefix(token, invite.InteractiveSessionV3URIPath+"candidate-update/") {
		return "invite update-v3 import", nil
	}
	if kind := invite.InteractiveV2MessageType(token); kind != "" {
		switch kind {
		case "invite":
			return "accept", nil
		case "accept":
			return "session connect", nil
		case "confirm":
			return "connect-session", nil
		case "candidate-update":
			return "session update", nil
		default:
			return "", fmt.Errorf("unsupported Interactive Invite v2 message type %q", kind)
		}
	}
	if kind := invite.InteractiveInviteURIType(token); kind != "" {
		switch kind {
		case "invite":
			return "accept", nil
		case "accept":
			return "confirm", nil
		case "confirm":
			return "connect-session", nil
		default:
			return "", fmt.Errorf("unsupported Interactive Invite v1 message type %q", kind)
		}
	}
	if _, err := config.ParseConnectTarget(token); err != nil {
		return "", fmt.Errorf("file does not contain a supported invitation URI")
	}
	return "connect", nil
}
