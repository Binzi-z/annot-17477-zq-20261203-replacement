package main

import "testing"

// TestBackfillSequenceCLI exercises the same scripted revoke-before-backfill
// sequence the `verify` command reports, asserting the transition invariants.
func TestBackfillSequenceCLI(t *testing.T) {
	steps, ok := runBackfillSequence()
	if !ok {
		t.Fatal("backfill sequence invariants failed")
	}
	if len(steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(steps))
	}
	if steps[0].Step != "revoke CP-BAD" || steps[0].RecomputedUnits != 1 {
		t.Errorf("step1 = %+v", steps[0])
	}
	if steps[1].Step != "backfill CP-GOOD" || steps[1].RecomputedUnits != 1 {
		t.Errorf("step2 = %+v", steps[1])
	}
	if steps[0].Classes["T-RB#g1/audit"] != "insufficient_evidence" {
		t.Errorf("step1 class = %v", steps[0].Classes)
	}
	if steps[1].Classes["T-RB#g1/audit"] != "always_compliant" {
		t.Errorf("step2 class = %v", steps[1].Classes)
	}
}
