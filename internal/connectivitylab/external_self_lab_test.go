//go:build connectivity_lab_external

package connectivitylab

import (
	"context"
	"testing"

	"github.com/pornaul/pornaul/internal/node"
)

// This bounded opt-in test uses only the reviewed non-Russian automatic
// External STUN catalog and disposable Cores. Same-device success is never
// reported as independent WAN reachability.
func TestExternalSelfPublicAndSTUNOnlyModesBothInviteOrientations(t *testing.T) {
	policy := node.ExternalSTUNPolicy{Mode: "auto", DenyRussian: true}
	evidence := runExternalSelfTest(context.Background(), node.Snapshot{
		ExternalSTUN: node.ExternalSTUNSnapshot{Policy: policy},
	}, func(stage Stage) {
		if stage.Status == Running {
			t.Logf("progress: %s; %d/%d", stage.Summary, stage.ProgressDone, stage.ProgressTotal)
		}
	})
	if len(evidence.orientations) != 4 {
		t.Fatalf("completed %d of 4 mode/orientation runs", len(evidence.orientations))
	}
	for _, result := range evidence.orientations {
		t.Logf("%s / %s: %s — %s; cleanup=%t", result.mode, result.orientation, result.status, result.summary, result.cleanupOK)
		for _, detail := range result.details {
			t.Logf("evidence: %s", detail)
		}
		if !result.cleanupOK {
			t.Fatalf("temporary resources failed cleanup for %s / %s", result.mode, result.orientation)
		}
		if result.status == Fail {
			t.Fatalf("diagnostic invariant failed for %s / %s: %s", result.mode, result.orientation, result.summary)
		}
	}
}
