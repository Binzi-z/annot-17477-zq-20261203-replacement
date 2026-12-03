package ledger_test

import (
	"testing"

	"example.com/feedback/task-17477/internal/fixture"
	"example.com/feedback/task-17477/internal/ledger"
	"example.com/feedback/task-17477/internal/model"
)

func TestRevokeBeforeBackfillSequence(t *testing.T) {
	b := fixture.BackfillBundle()
	// A signed acceptance exists on the pre-revocation view.
	b.Signed = append(b.Signed, model.SignedConclusion{
		ID: "ACC-SEQ-1", Gen: "T-RB#g1", Control: model.ControlAudit,
		Classification: model.ClassAlwaysCompliant, ControlVersions: []string{"au-1.0"},
		ReceiptIDs: []string{"CP-BAD"}, BlockIDs: []string{"B-BAD-AUD"},
		SignedAt: "2026-12-01T09:00:00Z", SignedBy: "test", ViewDigest: "frozen",
	})

	led, err := ledger.New(b)
	if err != nil {
		t.Fatal(err)
	}
	rbKey := model.UnitKey{Gen: "T-RB#g1", Control: model.ControlAudit}
	otherKey := model.UnitKey{Gen: "T-OTHER#g1", Control: model.ControlDiskEncryption}

	if got := led.Result.ByKey[rbKey].Classification; got != model.ClassAlwaysCompliant {
		t.Fatalf("initial RB class = %s", got)
	}
	otherBefore := led.Result.ByKey[otherKey]

	// Step 1: revoke the erroneous checkpoint before the supplement arrives.
	d1, err := led.Revoke("CP-BAD", "erroneous checkpoint")
	if err != nil {
		t.Fatal(err)
	}
	if d1.RecomputedUnits != 1 {
		t.Errorf("revoke recomputed units = %d, want 1 (keys=%v)", d1.RecomputedUnits, d1.AffectedKeys)
	}
	if d1.RecheckedGenerations != 1 || d1.RecheckedReceipts != 0 || d1.RecheckedStateBlocks != 0 {
		t.Errorf("revoke recheck counts = recv=%d blocks=%d gens=%d",
			d1.RecheckedReceipts, d1.RecheckedStateBlocks, d1.RecheckedGenerations)
	}
	if d1.After[rbKey.String()] != model.ClassInsufficient {
		t.Errorf("after revoke RB class = %s", d1.After[rbKey.String()])
	}
	eq, mism := led.VerifyEquivalence()
	if !eq {
		t.Fatalf("incremental != full after revoke: %v", mism)
	}
	// The unrelated unit's conclusion pointer is reused, never recomputed.
	if led.Result.ByKey[otherKey] != otherBefore {
		t.Error("unaffected unit conclusion was replaced; incremental scope leaked")
	}
	if got := led.Result.ByKey[otherKey].Classification; got != model.ClassAlwaysCompliant {
		t.Errorf("unrelated unit class changed to %s", got)
	}
	// The signed conclusion keeps its frozen classification and evidence ids.
	if b.Signed[0].Classification != model.ClassAlwaysCompliant {
		t.Error("signed conclusion was mutated")
	}
	if len(d1.SignedDrift) != 1 || d1.SignedDrift[0].SignedID != "ACC-SEQ-1" {
		t.Fatalf("expected one signed drift for ACC-SEQ-1, got %+v", d1.SignedDrift)
	}
	if d1.SignedDrift[0].CurrentClassification != model.ClassInsufficient {
		t.Errorf("drift current = %s", d1.SignedDrift[0].CurrentClassification)
	}

	// Step 2: the supplementary checkpoint is recorded (backfill).
	goodR, goodBlocks := fixture.GoodCheckpoint()
	d2, err := led.AddReceipt(goodR, goodBlocks...)
	if err != nil {
		t.Fatal(err)
	}
	if d2.RecomputedUnits != 1 {
		t.Errorf("backfill recomputed units = %d", d2.RecomputedUnits)
	}
	if d2.RecheckedStateBlocks != 1 || len(d2.RecheckedBlockIDs) != 1 || d2.RecheckedBlockIDs[0] != "B-GOOD-AUD" {
		t.Errorf("backfill recheck blocks = %d ids=%v", d2.RecheckedStateBlocks, d2.RecheckedBlockIDs)
	}
	if got := led.Result.ByKey[rbKey].Classification; got != model.ClassAlwaysCompliant {
		t.Errorf("after backfill RB class = %s", got)
	}
	eq, mism = led.VerifyEquivalence()
	if !eq {
		t.Fatalf("incremental != full after backfill: %v", mism)
	}
	// Frozen signed record still says the original view.
	if b.Signed[0].Classification != model.ClassAlwaysCompliant || len(b.Signed[0].ReceiptIDs) != 1 || b.Signed[0].ReceiptIDs[0] != "CP-BAD" {
		t.Errorf("signed view not preserved: %+v", b.Signed[0])
	}
}

func TestBigFixtureRevokeScopeAndEquivalence(t *testing.T) {
	br := fixture.BigBundle(120)
	led, err := ledger.New(br.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	if led.Result.Counts[model.ClassAlwaysCompliant] != 396 {
		t.Fatalf("initial always count = %d", led.Result.Counts[model.ClassAlwaysCompliant])
	}
	if br.RevokeTarget != "CP-BIG-0007-g1" || br.RevokeGroup != "finance" {
		t.Fatalf("unexpected revoke target %s group %s", br.RevokeTarget, br.RevokeGroup)
	}

	d, err := led.Revoke(br.RevokeTarget, "synthetic erroneous checkpoint")
	if err != nil {
		t.Fatal(err)
	}
	// One checkpoint belongs to one generation and three controls; its forward
	// dependents are that gen's rollback and republish only.
	if d.RecomputedUnits != 3 {
		t.Errorf("recomputed units = %d, want 3; keys=%v", d.RecomputedUnits, d.AffectedKeys)
	}
	if d.RecheckedGenerations != 1 || d.RecheckedGenIDs[0] != br.RevokeGen {
		t.Errorf("rechecked gens = %d %v", d.RecheckedGenerations, d.RecheckedGenIDs)
	}
	if d.RecheckedReceipts != 4 {
		t.Errorf("rechecked receipts = %d (%v), want 4 (CHG/RB/RP + SW-FINANCE context)",
			d.RecheckedReceipts, d.RecheckedReceiptIDs)
	}
	if d.RecheckedStateBlocks != 6 {
		t.Errorf("rechecked blocks = %d (%v), want 6 (CHG+RP rows; revoked CP rows excluded)",
			d.RecheckedStateBlocks, d.RecheckedBlockIDs)
	}
	if len(d.AffectedGroups) != 1 || d.AffectedGroups[0] != "finance" {
		t.Errorf("affected groups = %v", d.AffectedGroups)
	}
	for _, k := range d.AffectedKeys {
		if d.After[k.String()] != model.ClassInsufficient {
			t.Errorf("affected %s after revoke = %s", k.String(), d.After[k.String()])
		}
	}
	eq, mism := led.VerifyEquivalence()
	if !eq {
		t.Fatalf("big incremental vs full mismatch: %v", mism)
	}
}

func TestRevokeSharedSwitchRecomputesWholeGroup(t *testing.T) {
	br := fixture.BigBundle(30)
	led, err := ledger.New(br.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	// SW-HALL is the upstream switch for every hall generation's change chain;
	// revoking it must reach every hall unit through the dependent closure.
	d, err := led.Revoke("SW-HALL", "revoked group switch")
	if err != nil {
		t.Fatal(err)
	}
	hallGens := map[string]bool{}
	for _, gr := range br.Bundle.AllGenerations() {
		groups := map[string]bool{gr.Gen.Group: true, gr.DeviceGroup: true}
		for _, hs := range gr.Gen.GroupHistory {
			groups[hs.Group] = true
		}
		if groups["hall"] {
			hallGens[gr.GenID()] = true
		}
	}
	wantUnits := len(hallGens) * 3
	if d.RecomputedUnits != wantUnits {
		t.Errorf("switch revoke units = %d, want %d (hall gens=%d)", d.RecomputedUnits, wantUnits, len(hallGens))
	}
	if d.RecheckedGenerations != len(hallGens) {
		t.Errorf("switch revoke gens = %d want %d", d.RecheckedGenerations, len(hallGens))
	}
	if !contains(d.AffectedGroups, "hall") {
		t.Errorf("affected groups = %v, want hall", d.AffectedGroups)
	}
	eq, mism := led.VerifyEquivalence()
	if !eq {
		t.Fatalf("switch revoke equivalence: %v", mism)
	}
}

func TestRevokeUnknownReceiptErrors(t *testing.T) {
	led, err := ledger.New(fixture.BackfillBundle())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := led.Revoke("does-not-exist", "x"); err == nil {
		t.Fatal("expected error revoking unknown receipt")
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
