package tui

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

type commandClipboard struct {
	label     string
	copyArgs  []string
	pasteArgs []string
}

func (b commandClipboard) name() string { return b.label }

func (b commandClipboard) copy(ctx context.Context, value string) error {
	cmd := exec.CommandContext(ctx, b.copyArgs[0], b.copyArgs[1:]...)
	cmd.Stdin = strings.NewReader(value)
	// Clipboard tools may fork an owner process. Do not attach output pipes: a
	// forked child can keep them open after the command itself exits.
	if err := cmd.Run(); err != nil {
		return err
	}
	return nil
}

func (b commandClipboard) paste(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, b.pasteArgs[0], b.pasteArgs[1:]...)
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(output), nil
}

func availableClipboardBackends() []clipboardBackend {
	var result []clipboardBackend
	if os.Getenv("WAYLAND_DISPLAY") != "" && commandsExist("wl-copy", "wl-paste") {
		result = append(result, commandClipboard{
			label:     "Wayland (wl-copy)",
			copyArgs:  []string{"wl-copy", "--type", "text/plain;charset=utf-8"},
			pasteArgs: []string{"wl-paste", "--no-newline"},
		})
	}
	if os.Getenv("DISPLAY") != "" && commandsExist("xclip") {
		result = append(result, commandClipboard{
			label:     "X11 (xclip)",
			copyArgs:  []string{"xclip", "-selection", "clipboard", "-in"},
			pasteArgs: []string{"xclip", "-selection", "clipboard", "-out"},
		})
	}
	if os.Getenv("DISPLAY") != "" && commandsExist("xsel") {
		result = append(result, commandClipboard{
			label:     "X11 (xsel)",
			copyArgs:  []string{"xsel", "--clipboard", "--input"},
			pasteArgs: []string{"xsel", "--clipboard", "--output"},
		})
	}
	return result
}

func commandsExist(names ...string) bool {
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			return false
		}
	}
	return true
}
