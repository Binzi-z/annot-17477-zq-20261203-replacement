package review_test

import (
	"os"
	"path/filepath"
	"testing"

	"example.com/feedback/task-17477/internal/fixture"
	"example.com/feedback/task-17477/internal/load"
	"example.com/feedback/task-17477/internal/model"
	"example.com/feedback/task-17477/internal/oracle"
	"example.com/feedback/task-17477/internal/review"
)

func classOf(t *testing.T, res *review.Result, gen, control string) string {
	t.Helper()
	c := res.ByKey[model.UnitKey{Gen: gen, Control: control}]
	if c == nil {
		t.Fatalf("missing conclusion for %s/%s", gen, control)
	}
	return c.Classification
}

func conclusionOf(t *testing.T, res *review.Result, gen, control string) *review.UnitConclusion {
	t.Helper()
	c := res.ByKey[model.UnitKey{Gen: gen, Control: control}]
	if c == nil {
		t.Fatalf("missing conclusion for %s/%s", gen, control)
	}
	return c
}

func TestReinstallAndMigrationIdentity(t *testing.T) {
	b, _, err := fixture.LoadScenario("reinstall-migration.json")
	if err != nil {
		t.Fatal(err)
	}
	res := review.Analyze(b)

	// Same hostname, two generations: each is independently accepted under
	// its own baseline version with disjoint supporting evidence.
	g1 := conclusionOf(t, res, "T-REINSTALL#g1", model.ControlDiskEncryption)
	g2 := conclusionOf(t, res, "T-REINSTALL#g2", model.ControlDiskEncryption)
	if g1.Classification != model.ClassAlwaysCompliant || g2.Classification != model.ClassAlwaysCompliant {
		t.Fatalf("reinstall generations: g1=%s g2=%s", g1.Classification, g2.Classification)
	}
	if len(g1.Support.ReceiptIDs) != 1 || g1.Support.ReceiptIDs[0] != "G1-CHG" {
		t.Fatalf("g1 support receipts = %v", g1.Support.ReceiptIDs)
	}
	if len(g2.Support.ReceiptIDs) != 1 || g2.Support.ReceiptIDs[0] != "G2-CHG" {
		t.Fatalf("g2 support receipts = %v", g2.Support.ReceiptIDs)
	}
	if len(g1.Support.BlockIDs) != 1 || g1.Support.BlockIDs[0] != "B-G1-DE" {
		t.Fatalf("g1 blocks = %v", g1.Support.BlockIDs)
	}
	if len(g2.Support.BlockIDs) != 1 || g2.Support.BlockIDs[0] != "B-G2-DE" {
		t.Fatalf("g2 blocks = %v", g2.Support.BlockIDs)
	}
	if got := joinStrings(g1.ControlVersions); got != "de-1.0" {
		t.Fatalf("g1 control versions = %v", g1.ControlVersions)
	}
	if got := joinStrings(g2.ControlVersions); got != "de-2.0" {
		t.Fatalf("g2 control versions = %v", g2.ControlVersions)
	}

	// Group migration: hall evidence judged under bl-hall-v1, post-move finance
	// evidence under bl-fin-v1, and the move receipt is part of the chain.
	mv := conclusionOf(t, res, "T-MIGRATE#g1", model.ControlDiskEncryption)
	if mv.Classification != model.ClassAlwaysCompliant {
		t.Fatalf("migration unit = %s", mv.Classification)
	}
	hasReceipt := func(ids []string, want string) bool {
		for _, id := range ids {
			if id == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"MOVE-MIG", "M1-CHG", "M2-CHG"} {
		if !hasReceipt(mv.Support.ReceiptIDs, want) {
			t.Errorf("migration support missing receipt %s: %v", want, mv.Support.ReceiptIDs)
		}
	}
	if !hasReceipt(mv.Support.BlockIDs, "B-M1-DE") || !hasReceipt(mv.Support.BlockIDs, "B-M2-DE") {
		t.Errorf("migration blocks = %v", mv.Support.BlockIDs)
	}
	docsByPoint := map[string][]string{}
	for _, br := range mv.Branches {
		for _, p := range br.Points {
			docsByPoint[p.ReceiptID] = p.BaselineDocIDs
		}
	}
	if !containsID(docsByPoint["M1-CHG"], "bl-hall-v1") {
		t.Errorf("pre-move point docs = %v", docsByPoint["M1-CHG"])
	}
	if !containsID(docsByPoint["M2-CHG"], "bl-fin-v1") {
		t.Errorf("post-move point docs = %v", docsByPoint["M2-CHG"])
	}
}

func TestCrossGenerationRollbackRejected(t *testing.T) {
	// A rollback on g2 pointing at g1's checkpoint must be flagged and must
	// never reuse g1's evidence for g2.
	data := []byte(`{
  "devices": [{"name": "X", "generations": [
    {"seq": 1, "id": "X#g1", "group": "hall"},
    {"seq": 2, "id": "X#g2", "group": "hall"}
  ]}],
  "baseline_initial": [{"tier": "group", "group": "hall", "revision": "v1"}],
  "baselines": [{"id": "b1", "tier": "group", "group": "hall", "revision": "v1",
    "requirements": [{"control": "audit", "item": "enabled", "op": "eq", "value": true}]}],
  "receipts": [
    {"id": "CP1", "kind": "checkpoint", "gen": "X#g1", "control": "audit", "baseline_refs": ["b1"]},
    {"id": "RB2", "kind": "rollback", "gen": "X#g2", "control": "audit",
     "sourceCheckpoint": "CP1", "depends_on": ["CP1"], "baseline_refs": ["b1"]}
  ],
  "blocks": [
    {"id": "B1", "gen": "X#g1", "control": "audit", "attached_receipt": "CP1", "items": {"enabled": true}}
  ]
}`)
	b, findings, err := load.ParseBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	_ = findings
	res := review.Analyze(b)
	if classOf(t, res, "X#g1", model.ControlAudit) != model.ClassAlwaysCompliant {
		t.Errorf("g1 should be compliant on its own checkpoint")
	}
	if classOf(t, res, "X#g2", model.ControlAudit) != model.ClassInsufficient {
		t.Errorf("cross-gen rollback must not restore g2; got %s", classOf(t, res, "X#g2", model.ControlAudit))
	}
	found := false
	for _, f := range res.Findings {
		if f.Code == "rollback_cross_generation" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected rollback_cross_generation finding, got %+v", res.Findings)
	}
	// The independent oracle must reach the same classification.
	ora := oracle.AnalyzePermutations(b)
	if u := ora.Units[model.UnitKey{Gen: "X#g2", Control: model.ControlAudit}]; u.Classification != model.ClassInsufficient {
		t.Errorf("oracle g2 = %s counts=%v", u.Classification, u.OutcomeCounts)
	}
}

func TestHalfRollbackOnlyRestoresProvenControls(t *testing.T) {
	b, _, err := fixture.LoadScenario("half-rollback.json")
	if err != nil {
		t.Fatal(err)
	}
	res := review.Analyze(b)

	if classOf(t, res, "T-HR#g1", model.ControlDiskEncryption) != model.ClassAlwaysCompliant {
		t.Errorf("HR disk should be always compliant")
	}
	if classOf(t, res, "T-HR#g1", model.ControlAppControl) != model.ClassAlwaysCompliant {
		t.Errorf("HR app control should be always compliant")
	}
	if got := classOf(t, res, "T-HR#g1", model.ControlAudit); got != model.ClassInsufficient {
		t.Errorf("HR audit half-rollback must be insufficient, got %s", got)
	}
	for _, c := range []string{model.ControlDiskEncryption, model.ControlAppControl, model.ControlAudit} {
		if got := classOf(t, res, "T-HR2#g1", c); got != model.ClassAlwaysCompliant {
			t.Errorf("HR2/%s complete checkpoint should be always compliant, got %s", c, got)
		}
	}

	// The successful rollback points restore the checkpoint's own blocks.
	disk := conclusionOf(t, res, "T-HR#g1", model.ControlDiskEncryption)
	var rbPoint *review.PointResult
	for _, br := range disk.Branches {
		for i := range br.Points {
			if br.Points[i].ReceiptID == "HR-RB" {
				rbPoint = &br.Points[i]
			}
		}
	}
	if rbPoint == nil || rbPoint.RestoredFrom != "HR-CP" {
		t.Fatalf("disk rollback point missing restore link: %+v", rbPoint)
	}
	if !containsID(rbPoint.BlockIDs, "B-HR-DE-CP") {
		t.Errorf("disk rollback should reuse CP block B-HR-DE-CP, got %v", rbPoint.BlockIDs)
	}

	// The audit rollback is rejected specifically because HR-CP never proved
	// audit; the reason must be independently visible in the trace.
	audit := conclusionOf(t, res, "T-HR#g1", model.ControlAudit)
	sawGate := false
	for _, br := range audit.Branches {
		for _, p := range br.Points {
			if p.ReceiptID == "HR-RB" && p.Verdict == "unproven" &&
				containsString(p.Reason, "did not prove audit") {
				sawGate = true
			}
		}
	}
	if !sawGate {
		t.Errorf("audit rollback gate reason not found in branches: %+v", audit.Branches)
	}
}

func TestDualTierAtomicSwitch(t *testing.T) {
	b, _, err := fixture.LoadScenario("dual-baseline-switch.json")
	if err != nil {
		t.Fatal(err)
	}
	res := review.Analyze(b)
	for _, c := range []string{model.ControlDiskEncryption, model.ControlAppControl, model.ControlAudit} {
		if got := classOf(t, res, "T-BL#g1", c); got != model.ClassAlwaysCompliant {
			t.Errorf("dual-baseline %s = %s", c, got)
		}
	}

	ac := conclusionOf(t, res, "T-BL#g1", model.ControlAppControl)
	var newChg, oldCp *review.PointResult
	for _, br := range ac.Branches {
		for i := range br.Points {
			switch br.Points[i].ReceiptID {
			case "NEW-CHG":
				newChg = &br.Points[i]
			case "OLD-CP":
				oldCp = &br.Points[i]
			}
		}
	}
	if newChg == nil || oldCp == nil {
		t.Fatal("missing NEW-CHG/OLD-CP points")
	}
	if !containsID(newChg.BaselineDocIDs, "bl-org-v2") || !containsID(newChg.BaselineDocIDs, "bl-hall-v2") {
		t.Errorf("new point must merge both v2 tiers: %v", newChg.BaselineDocIDs)
	}
	if !containsID(oldCp.BaselineDocIDs, "bl-org-v1") || !containsID(oldCp.BaselineDocIDs, "bl-hall-v1") {
		t.Errorf("old point must merge both v1 tiers: %v", oldCp.BaselineDocIDs)
	}
	// Atomicity: no evaluated point may mix old org tier with new group tier.
	for _, c := range []string{model.ControlDiskEncryption, model.ControlAppControl, model.ControlAudit} {
		cn := conclusionOf(t, res, "T-BL#g1", c)
		for _, br := range cn.Branches {
			for _, p := range br.Points {
				hasOrgV1 := containsID(p.BaselineDocIDs, "bl-org-v1")
				hasHallV2 := containsID(p.BaselineDocIDs, "bl-hall-v2")
				hasOrgV2 := containsID(p.BaselineDocIDs, "bl-org-v2")
				hasHallV1 := containsID(p.BaselineDocIDs, "bl-hall-v1")
				if (hasOrgV1 && hasHallV2) || (hasOrgV2 && hasHallV1) {
					t.Errorf("mixed-tier baseline context at %s/%s point %s: %v", c, cn.Gen, p.ReceiptID, p.BaselineDocIDs)
				}
			}
		}
	}

	// If the new group-tier requirement (app mode=enforce) is violated by the
	// export, the merged two-tier evaluation must catch it as non_compliant.
	for i := range b.Blocks {
		if b.Blocks[i].ID == "B-NEW-AC" {
			b.Blocks[i].Items["mode"] = "audit"
		}
	}
	mut := review.Analyze(b)
	if got := classOf(t, mut, "T-BL#g1", model.ControlAppControl); got != model.ClassNonCompliant {
		t.Errorf("violated group-tier mode should be non_compliant, got %s", got)
	}
	ora := oracle.AnalyzePermutations(b)
	if u := ora.Units[model.UnitKey{Gen: "T-BL#g1", Control: model.ControlAppControl}]; u.Classification != model.ClassNonCompliant {
		t.Errorf("oracle on mutated dual-tier bundle = %s counts=%v", u.Classification, u.OutcomeCounts)
	}
}

func TestOrderSensitiveBranches(t *testing.T) {
	b, _, err := fixture.LoadScenario("order-sensitive.json")
	if err != nil {
		t.Fatal(err)
	}
	res := review.Analyze(b)
	c := conclusionOf(t, res, "T-ORD#g1", model.ControlAudit)
	if c.Classification != model.ClassOrderSensitive {
		t.Fatalf("expected order_sensitive, got %s", c.Classification)
	}
	var compliantOrders, badOrders int
	var badPoint *review.PointResult
	for _, br := range c.Branches {
		switch br.Outcome {
		case model.OutcomeCompliant:
			compliantOrders += br.ExtensionCount
		case model.OutcomeNonCompliant:
			badOrders += br.ExtensionCount
			for i := range br.Points {
				if br.Points[i].ReceiptID == "RB-OS" && br.Points[i].Verdict == "failed" {
					badPoint = &br.Points[i]
				}
			}
		}
	}
	if compliantOrders == 0 || badOrders == 0 {
		t.Fatalf("expected both outcome branches, compliant=%d bad=%d", compliantOrders, badOrders)
	}
	if badPoint == nil || !containsString(badPoint.Reason, "log_level") {
		t.Fatalf("expected failed RB-OS log_level point, got %+v", badPoint)
	}
	// The decisive ordering condition is RB-OS vs SW-OS relative position.
	foundSeparation := false
	for _, br := range c.Branches {
		order := br.WitnessOrder
		rbPos, swPos := indexOf(order, "RB-OS"), indexOf(order, "SW-OS")
		if rbPos >= 0 && swPos >= 0 {
			if br.Outcome == model.OutcomeCompliant && rbPos < swPos {
				foundSeparation = true
			}
			if br.Outcome == model.OutcomeNonCompliant && swPos < rbPos {
				foundSeparation = true
			}
		}
	}
	if !foundSeparation {
		t.Error("branches do not demonstrate the RB-OS/SW-OS ordering condition")
	}

	// The independent oracle must likewise see both outcomes.
	ora := oracle.AnalyzePermutations(b)
	u := ora.Units[model.UnitKey{Gen: "T-ORD#g1", Control: model.ControlAudit}]
	if u.OutcomeCounts[model.OutcomeCompliant] == 0 || u.OutcomeCounts[model.OutcomeNonCompliant] == 0 {
		t.Fatalf("oracle outcome counts = %v", u.OutcomeCounts)
	}
}

func TestBatchDemoClassificationSpectrum(t *testing.T) {
	b, _, err := fixture.BatchBundle()
	if err != nil {
		t.Fatal(err)
	}
	res := review.Analyze(b)
	want := map[string]int{
		model.ClassAlwaysCompliant: 15,
		model.ClassOrderSensitive:  1,
		model.ClassInsufficient:    10,
		model.ClassNonCompliant:    1,
	}
	for class, n := range want {
		if got := res.Counts[class]; got != n {
			t.Errorf("count[%s] = %d, want %d (full counts=%v)", class, got, n, res.Counts)
		}
	}
	if classOf(t, res, "WIN-ORD#g1", model.ControlAudit) != model.ClassOrderSensitive {
		t.Error("WIN-ORD audit should be order_sensitive")
	}
	if classOf(t, res, "WIN-BAD#g1", model.ControlAudit) != model.ClassNonCompliant {
		t.Error("WIN-BAD audit should be non_compliant")
	}
	if classOf(t, res, "WIN-HALF#g1", model.ControlAudit) != model.ClassInsufficient {
		t.Error("WIN-HALF audit should be insufficient")
	}
	if classOf(t, res, "WIN-GAP#g1", model.ControlDiskEncryption) != model.ClassAlwaysCompliant {
		t.Error("WIN-GAP disk (only covered item) should be always compliant")
	}
	if classOf(t, res, "WIN-GAP#g1", model.ControlAppControl) != model.ClassInsufficient {
		t.Error("WIN-GAP app control has no evidence")
	}
	if classOf(t, res, "WIN-REV#g1", model.ControlAudit) != model.ClassInsufficient {
		t.Error("WIN-REV audit after REV-CP revocation should be insufficient")
	}
	// Signed views are input records and must remain the frozen original view.
	if len(b.Signed) != 2 {
		t.Fatalf("signed count = %d", len(b.Signed))
	}
	for _, s := range b.Signed {
		if s.Classification != model.ClassAlwaysCompliant {
			t.Errorf("signed %s was mutated: %s", s.ID, s.Classification)
		}
	}
}

func TestCompactSampleFromTaskDir(t *testing.T) {
	// The tiny sample shipped with the task prompt uses the compact shape.
	path := filepath.Join("..", "..", "task", "sample.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("task sample not available at %s: %v", path, err)
	}
	b, loadFindings, err := load.ParseBundle(data)
	if err != nil {
		t.Fatal(err)
	}
	if b.Baseline == nil || len(b.Baselines) != 1 || b.Baselines[0].ID != "bl-hall-v2" {
		t.Fatalf("compact baseline not expanded: %+v", b.Baselines)
	}
	sawCompactInfo := false
	for _, f := range loadFindings {
		if f.Code == "compact_baseline_expanded" {
			sawCompactInfo = true
		}
	}
	if !sawCompactInfo {
		t.Error("expected compact_baseline_expanded load finding")
	}
	res := review.Analyze(b)
	// No read-only export blocks exist in the sample and the rollback points
	// at the nonexistent checkpoint "definite"; nothing can be proven.
	for _, c := range res.Conclusions {
		if c.Classification != model.ClassInsufficient {
			t.Errorf("%s/%s = %s, want insufficient_evidence (no export evidence)", c.Gen, c.Control, c.Classification)
		}
	}
	sawMissingCheckpoint := false
	for _, f := range res.Findings {
		if f.Code == "rollback_source_missing" && f.Receipt == "rollback" {
			sawMissingCheckpoint = true
		}
	}
	if !sawMissingCheckpoint {
		t.Errorf("expected rollback_source_missing for the sample rollback; findings=%+v", res.Findings)
	}
}

func joinStrings(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += ","
		}
		out += x
	}
	return out
}

func containsID(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func containsString(s, sub string) bool {
	return len(s) >= len(sub) && (indexOfString(s, sub) >= 0)
}

func indexOfString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func indexOf(xs []string, want string) int {
	for i, x := range xs {
		if x == want {
			return i
		}
	}
	return -1
}
