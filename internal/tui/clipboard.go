package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

const clipboardTimeout = 4 * time.Second

// OSC 52 limits vary by terminal. Keep this path conservative and direct larger
// invitation payloads to the exact, non-overwriting file export instead.
const osc52ClipboardMaxBytes = 8 << 10

type clipboardBackend interface {
	name() string
	copy(context.Context, string) error
	paste(context.Context) (string, error)
}

type clipboardService interface {
	Copy(context.Context, string) (string, error)
	Paste(context.Context) (string, error)
}

type systemClipboard struct{}

func (systemClipboard) Copy(ctx context.Context, value string) (string, error) {
	backends := availableClipboardBackends()
	if len(backends) == 0 {
		return "", errors.New("no system clipboard backend is available")
	}
	var failures []string
	for _, backend := range backends {
		if err := backend.copy(ctx, value); err != nil {
			failures = append(failures, backend.name()+": "+err.Error())
			continue
		}
		got, err := backend.paste(ctx)
		if err == nil && got == value {
			return backend.name(), nil
		}
		if err != nil {
			failures = append(failures, backend.name()+": readback failed: "+err.Error())
		} else {
			failures = append(failures, backend.name()+": clipboard readback did not match")
		}
	}
	return "", fmt.Errorf("copy could not be verified (%s)", strings.Join(failures, "; "))
}

func (systemClipboard) Paste(ctx context.Context) (string, error) {
	backends := availableClipboardBackends()
	if len(backends) == 0 {
		return "", errors.New("no system clipboard backend is available")
	}
	var failures []string
	for _, backend := range backends {
		value, err := backend.paste(ctx)
		if err == nil {
			return value, nil
		}
		failures = append(failures, backend.name()+": "+err.Error())
	}
	return "", fmt.Errorf("cannot read system clipboard (%s)", strings.Join(failures, "; "))
}

type clipboardCopyResultMsg struct {
	address    string
	method     string
	invitation bool
	err        error
}

type clipboardPasteResultMsg struct {
	text      string
	err       error
	requestID uint64
}

func copyClipboardCmd(ctx context.Context, service clipboardService, value string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, clipboardTimeout)
		defer cancel()
		method, err := service.Copy(ctx, value)
		return clipboardCopyResultMsg{address: value, method: method, err: err}
	}
}

func copyInvitationClipboardCmd(ctx context.Context, service clipboardService, value string) tea.Cmd {
	copy := copyClipboardCmd(ctx, service, value)
	return func() tea.Msg {
		result := copy().(clipboardCopyResultMsg)
		result.invitation = true
		return result
	}
}

func pasteClipboardCmd(ctx context.Context, service clipboardService, requestID uint64) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, clipboardTimeout)
		defer cancel()
		value, err := service.Paste(ctx)
		return clipboardPasteResultMsg{text: value, err: err, requestID: requestID}
	}
}

func validateOSC52Payload(value string) error {
	if value == "" {
		return errors.New("clipboard content is empty")
	}
	if !utf8.ValidString(value) {
		return errors.New("clipboard content is not valid UTF-8")
	}
	if len(value) > osc52ClipboardMaxBytes {
		return fmt.Errorf("payload is %d bytes; OSC 52 is limited to %d bytes here, use file export", len(value), osc52ClipboardMaxBytes)
	}
	return nil
}
