package handler

import "testing"

func TestRemainingFreeApplies(t *testing.T) {
	for used, want := range map[int64]int{0: 3, 1: 2, 2: 1, 3: 0, 5: 0} {
		if got := remainingFreeApplies(used); got != want {
			t.Errorf("remainingFreeApplies(%d) = %d, want %d", used, got, want)
		}
	}
}

// The quota fingerprint must be stable for one caller and different across
// callers, with or without a configured salt — otherwise the /apply quota
// either never fills or collapses every anonymous visitor into one bucket.
func TestApplyVisitorHash(t *testing.T) {
	salted := applyVisitorHash("s3cr3t", "203.0.113.7", "Mozilla/5.0")
	if salted == "" {
		t.Fatal("salted hash is empty")
	}
	if got := applyVisitorHash("s3cr3t", "203.0.113.7", "Mozilla/5.0"); got != salted {
		t.Errorf("salted hash unstable: %q vs %q", got, salted)
	}
	if got := applyVisitorHash("s3cr3t", "203.0.113.8", "Mozilla/5.0"); got == salted {
		t.Error("salted hash does not tell two IPs apart")
	}
	if got := applyVisitorHash("other", "203.0.113.7", "Mozilla/5.0"); got == salted {
		t.Error("salted hash does not depend on the salt")
	}

	// No salt configured: still a stable, non-empty, per-caller hash.
	unsalted := applyVisitorHash("", "203.0.113.7", "Mozilla/5.0")
	if unsalted == "" {
		t.Fatal("unsalted hash is empty")
	}
	if got := applyVisitorHash("", "203.0.113.7", "Mozilla/5.0"); got != unsalted {
		t.Errorf("unsalted hash unstable: %q vs %q", got, unsalted)
	}
	if got := applyVisitorHash("", "203.0.113.9", "Mozilla/5.0"); got == unsalted {
		t.Error("unsalted hash does not tell two IPs apart")
	}
}
