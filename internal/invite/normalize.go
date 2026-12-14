package invite

import (
	"errors"
	"strings"
)

// InvitationTextMaxBytes bounds raw terminal/file/IPC framing before any
// whitespace normalization. It allows line-wrapped text without permitting an
// unbounded input allocation.
const InvitationTextMaxBytes = InteractiveV7MaxBytes

const invitationScheme = "prnlconnect://"

// NormalizeInvitationText removes only ASCII formatting whitespace inside a
// recognized encoded invitation component. It does not decode, repair, or
// reserialize the payload; callers must still pass the returned URI through
// the existing format parser and its signature/freshness checks.
func NormalizeInvitationText(raw string) (string, error) {
	if len(raw) == 0 || len(raw) > InvitationTextMaxBytes {
		return "", errors.New("invitation text is empty or exceeds the input size limit")
	}
	if strings.Trim(raw, " \t") != raw {
		return "", errors.New("invitation text has whitespace outside the URI")
	}
	if strings.HasSuffix(raw, "\r\n") {
		raw = strings.TrimSuffix(raw, "\r\n")
	} else if strings.HasSuffix(raw, "\n") {
		raw = strings.TrimSuffix(raw, "\n")
	}
	if strings.HasSuffix(raw, "\r") || strings.HasSuffix(raw, "\n") {
		return "", errors.New("invitation text contains multiple trailing line endings")
	}
	if raw == "" || strings.Count(strings.ToLower(raw), invitationScheme) != 1 {
		return "", errors.New("input must contain exactly one complete PRNL invitation URI")
	}
	if strings.ContainsAny(raw, "\v\f") {
		return "", errors.New("invitation contains unsupported whitespace")
	}

	var normalized string
	switch {
	case strings.HasPrefix(raw, "prnlconnect://invite/v1/"):
		normalized = normalizeConnectLinkV1(raw)
	case strings.HasPrefix(raw, "prnlconnect://invite/v2/"):
		normalized = normalizePayloadURI(raw, "prnlconnect://invite/v2/")
	case strings.HasPrefix(raw, interactiveURIPath):
		normalized = normalizeSessionURI(raw, interactiveURIPath, "invite", "accept", "confirm", "candidate-update")
	case strings.HasPrefix(raw, interactiveV2URIPath):
		normalized = normalizeSessionURI(raw, interactiveV2URIPath, "invite", "accept", "candidate-update")
	case strings.HasPrefix(raw, InteractiveSessionV3URIPath):
		normalized = normalizeSessionURI(raw, InteractiveSessionV3URIPath, "invite", "accept", "candidate-update")
	case strings.HasPrefix(raw, InteractiveSessionV4URIPath):
		normalized = normalizeSessionURI(raw, InteractiveSessionV4URIPath, "invite", "accept")
	case strings.HasPrefix(raw, InteractiveV7URIPath):
		normalized, _ = NormalizeInteractiveV7Text(raw)
	case strings.HasPrefix(raw, InteractiveV6URIPath):
		normalized = normalizeSessionURI(raw, InteractiveV6URIPath, "invite", "accept")
	case strings.HasPrefix(raw, InteractiveSessionV5URIPath):
		normalized = normalizeSessionURI(raw, InteractiveSessionV5URIPath, "invite", "accept")
	default:
		return "", errors.New("input is not a supported PRNL invitation URI")
	}
	if strings.ContainsAny(normalized, " \t\r\n") {
		return "", errors.New("formatting whitespace is allowed only inside supported encoded URI values")
	}
	maxURIBytes := InteractiveSessionV3MaxBytes
	if strings.HasPrefix(normalized, InteractiveV7URIPath) {
		maxURIBytes = InteractiveV7MaxBytes
	} else if strings.HasPrefix(normalized, InteractiveV6URIPath) {
		maxURIBytes = InteractiveV6MaxBytes
	} else if strings.HasPrefix(normalized, InteractiveSessionV5URIPath) {
		maxURIBytes = InteractiveSessionV5MaxBytes
	}
	if normalized == "" || len(normalized) > maxURIBytes {
		return "", errors.New("normalized invitation exceeds the URI size limit")
	}
	return normalized, nil
}

func normalizeConnectLinkV1(raw string) string {
	const prefix = "prnlconnect://invite/v1/"
	value := strings.TrimPrefix(raw, prefix)
	peerID, query, found := strings.Cut(value, "?")
	if !found || peerID == "" || strings.ContainsAny(peerID, " \t\r\n") || strings.ContainsAny(query, "?#") {
		return ""
	}
	if query == "" {
		return ""
	}
	fields := strings.Split(query, "&")
	for i, field := range fields {
		key, fieldValue, hasValue := strings.Cut(field, "=")
		if !hasValue || key == "" || fieldValue == "" {
			return ""
		}
		if key == "addr" {
			normalized, ok := stripFormattingWhitespace(fieldValue)
			if !ok || normalized == "" {
				return ""
			}
			fields[i] = key + "=" + normalized
		}
	}
	query = strings.Join(fields, "&")
	return prefix + peerID + "?" + query
}

func normalizePayloadURI(raw, prefix string) string {
	payload := strings.TrimPrefix(raw, prefix)
	if payload == "" || strings.ContainsAny(payload, "?#") {
		return ""
	}
	payload, ok := stripFormattingWhitespace(payload)
	if !ok || payload == "" {
		return ""
	}
	return prefix + payload
}

func normalizeSessionURI(raw, prefix string, kinds ...string) string {
	value := strings.TrimPrefix(raw, prefix)
	kind, payload, found := strings.Cut(value, "/")
	if !found || payload == "" || strings.ContainsAny(payload, "?#") {
		return ""
	}
	validKind := false
	for _, candidate := range kinds {
		if kind == candidate {
			validKind = true
			break
		}
	}
	if !validKind {
		return ""
	}
	payload, ok := stripFormattingWhitespace(payload)
	if !ok || payload == "" {
		return ""
	}
	return prefix + kind + "/" + payload
}

func stripFormattingWhitespace(value string) (string, bool) {
	var b strings.Builder
	b.Grow(len(value))
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case ' ', '\t', '\r', '\n':
			continue
		case 0x00, 0x0b, 0x0c, 0x7f:
			return "", false
		default:
			b.WriteByte(value[i])
		}
	}
	return b.String(), true
}
