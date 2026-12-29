package payment

import (
	"bytes"
	"strings"
	"testing"
)

func TestFailureModeDemoPrintsTimelineAndReplayProofForEveryMode(t *testing.T) {
	var output bytes.Buffer
	if err := RunFailureModeDemo(&output); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	for _, mode := range []string{
		"duplicate callbacks",
		"delayed callbacks",
		"missing callbacks",
		"out-of-order callbacks",
		"spoofed callbacks",
		"1037 followed by later success",
		"timeout limbo",
	} {
		if !strings.Contains(text, "=== "+mode+" ===") {
			t.Errorf("demo output is missing mode %q", mode)
		}
	}
	if count := strings.Count(text, "replay_matches=true"); count != 8 {
		t.Fatalf("replay equality proofs = %d, want 8 (out-of-order mode has two payments)", count)
	}
	if strings.Contains(text, "254712345678") {
		t.Fatal("demo output exposed the unmasked MSISDN")
	}
}
