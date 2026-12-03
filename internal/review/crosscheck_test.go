package review_test

import (
	"testing"

	"example.com/feedback/task-17477/internal/fixture"
	"example.com/feedback/task-17477/internal/model"
	"example.com/feedback/task-17477/internal/oracle"
	"example.com/feedback/task-17477/internal/review"
)

// TestScenarioCrossCheck runs the production projected-linear-extension
// engine against the independent full-permutation oracle on every embedded
// small scenario. Classifications must agree for every unit.
func TestScenarioCrossCheck(t *testing.T) {
	for _, name := range fixture.ScenarioNames() {
		t.Run(name, func(t *testing.T) {
			b, findings, err := fixture.LoadScenario(name)
			if err != nil {
				t.Fatalf("load scenario: %v", err)
			}
			for _, f := range findings {
				t.Logf("load finding [%s] %s: %s", f.Severity, f.Code, f.Message)
			}
			eng := review.Analyze(b)
			ora := oracle.AnalyzePermutations(b)

			engClass := map[model.UnitKey]string{}
			for _, c := range eng.Conclusions {
				engClass[c.Key] = c.Classification
			}
			for k, u := range ora.Units {
				ec := engClass[k]
				if ec != u.Classification {
					t.Errorf("classification mismatch for %s/%s: engine=%s oracle=%s counts=%v",
						k.Gen, k.Control, ec, u.Classification, u.OutcomeCounts)
					if c := eng.ByKey[k]; c != nil {
						for _, br := range c.Branches {
							t.Logf("  engine branch %s count=%d witness=%v", br.Outcome, br.ExtensionCount, br.WitnessOrder)
							for _, p := range br.Points {
								t.Logf("    point %s kind=%s verdict=%s reason=%s docs=%v blocks=%v",
									p.ReceiptID, p.Kind, p.Verdict, p.Reason, p.BaselineDocIDs, p.BlockIDs)
							}
						}
					}
					t.Logf("  oracle witnesses: %+v", u.Witness)
				}
			}
			for k := range engClass {
				if _, ok := ora.Units[k]; !ok {
					t.Errorf("oracle missing unit %s/%s", k.Gen, k.Control)
				}
			}
			if ora.Capped {
				t.Fatalf("oracle permutation cap reached for %s", name)
			}
			t.Logf("permutations=%d validOrders=%d units=%d", ora.Permutations, ora.ValidOrders, len(ora.Units))
		})
	}
}
