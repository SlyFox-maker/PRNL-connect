package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

func runWithCapturedStdout(t *testing.T, args ...string) (string, error) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = writer
	runErr := run(args)
	_ = writer.Close()
	os.Stdout = previous
	output, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(output), runErr
}

func TestApplicationHelpFlagsDoNotStartCore(t *testing.T) {
	for _, argument := range []string{"-h", "-help", "--help"} {
		t.Run(argument, func(t *testing.T) {
			output, err := runWithCapturedStdout(t, argument)
			if err != nil {
				t.Fatalf("run(%q): %v", argument, err)
			}
			for _, expected := range []string{"PRNL Connect v0.5.15", "Usage:", "-port-mapping enabled|disabled", "pornaul help automation"} {
				if !strings.Contains(output, expected) {
					t.Errorf("help output does not contain %q", expected)
				}
			}
		})
	}
}

func TestAutomationHelpDoesNotRequireRunningProfile(t *testing.T) {
	for _, args := range [][]string{{"help", "automation"}, {"status", "--help"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			output, err := runWithCapturedStdout(t, args...)
			if err != nil {
				t.Fatalf("run(%q): %v", args, err)
			}
			for _, expected := range []string{"Automation CLI", "status [summary], peers, connections", "invite [create] [v7]", "invite create v1|v2", "invite v4", "invite v5", "invite v6", "invite v7", "up to four", "connect <URL>", "--confirm-peer <id>", "--output FILE"} {
				if !strings.Contains(output, expected) {
					t.Errorf("automation help does not contain %q", expected)
				}
			}
		})
	}
}
