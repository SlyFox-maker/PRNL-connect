//go:build !pornaul_lab

package node

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStandardBuildCannotActivateLabDialTraceFromEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	t.Setenv("PRNL_LAB_DIAL_TRACE_PATH", path)
	t.Setenv("PRNL_LAB_TRACE_PROFILE", "participant-a")
	t.Setenv("PRNL_LAB_TRACE_ROLE", "invite-initiator")
	trace, err := newLabTrace()
	if err != nil || trace != nil {
		t.Fatalf("standard build activated the lab trace: trace=%v err=%v", trace, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("standard build wrote a lab trace file: stat error=%v", err)
	}
}
