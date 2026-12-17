//go:build connectivity_lab_external

package connectivitylab

import (
	"context"
	"strings"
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
		details := strings.Join(result.details, "\n")
		if strings.Count(details, "Temporary-Core recorder coverage:") != 2 ||
			strings.Count(details, "Temporary-Core ICE gathering ·") < 2 || strings.Contains(details, "role=unknown") {
			t.Fatalf("temporary Core ICE gathering evidence was not retained for both peers in %s / %s:\n%s",
				result.mode, result.orientation, details)
		}
		for _, line := range strings.Split(details, "\n") {
			if strings.Contains(line, "Temporary-Core ICE gathering · reason=endpoint-mismatch-rejected") && strings.Contains(line, "mismatches=0") {
				t.Fatalf("gather was labeled endpoint-mismatch without an observed mismatch in %s / %s:\n%s", result.mode, result.orientation, line)
			}
		}
		if !result.cleanupOK {
			t.Fatalf("temporary resources failed cleanup for %s / %s", result.mode, result.orientation)
		}
		if result.status == Fail {
			t.Fatalf("diagnostic invariant failed for %s / %s: %s", result.mode, result.orientation, result.summary)
		}
	}
}
