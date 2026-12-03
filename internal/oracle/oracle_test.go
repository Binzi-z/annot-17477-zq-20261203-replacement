package oracle_test

import (
	"testing"

	"example.com/feedback/task-17477/internal/fixture"
	"example.com/feedback/task-17477/internal/model"
	"example.com/feedback/task-17477/internal/oracle"
)

// TestOracleOrderSensitiveOutcomes locks the independent brute-force result
// for the ordering scenario: both compliant and non-compliant full orders
// exist under dependency-valid permutations.
func TestOracleOrderSensitiveOutcomes(t *testing.T) {
	b, _, err := fixture.LoadScenario("order-sensitive.json")
	if err != nil {
		t.Fatal(err)
	}
	r := oracle.AnalyzePermutations(b)
	if r.Capped {
		t.Fatal("oracle capped")
	}
	u := r.Units[model.UnitKey{Gen: "T-ORD#g1", Control: model.ControlAudit}]
	if u == nil {
		t.Fatal("missing unit")
	}
	if u.Classification != model.ClassOrderSensitive {
		t.Fatalf("classification = %s counts=%v", u.Classification, u.OutcomeCounts)
	}
	if u.OutcomeCounts[model.OutcomeCompliant] == 0 || u.OutcomeCounts[model.OutcomeNonCompliant] == 0 {
		t.Fatalf("expected both outcomes, counts=%v", u.OutcomeCounts)
	}
	if r.ValidOrders != 30 {
		t.Errorf("valid orders = %d, want 30", r.ValidOrders)
	}
}

// TestOracleHalfRollbackGap confirms the exhaustive oracle independently
// reaches the insufficient verdict for the control the checkpoint never
// proved.
func TestOracleHalfRollbackGap(t *testing.T) {
	b, _, err := fixture.LoadScenario("half-rollback.json")
	if err != nil {
		t.Fatal(err)
	}
	r := oracle.AnalyzePermutations(b)
	u := r.Units[model.UnitKey{Gen: "T-HR#g1", Control: model.ControlAudit}]
	if u == nil || u.Classification != model.ClassInsufficient {
		t.Fatalf("HR audit oracle = %+v", u)
	}
	for _, c := range []string{model.ControlDiskEncryption, model.ControlAppControl} {
		u := r.Units[model.UnitKey{Gen: "T-HR#g1", Control: c}]
		if u == nil || u.Classification != model.ClassAlwaysCompliant {
			t.Errorf("HR %s oracle = %+v", c, u)
		}
	}
}
