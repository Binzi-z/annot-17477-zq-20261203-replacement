package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"time"

	"example.com/feedback/task-17477/internal/fixture"
	"example.com/feedback/task-17477/internal/ledger"
	"example.com/feedback/task-17477/internal/model"
	"example.com/feedback/task-17477/internal/oracle"
	"example.com/feedback/task-17477/internal/review"
)

func runVerify(args []string) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	var cf commonFlags
	cf.bind(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	rep := &Report{
		Tool:        toolName,
		Command:     "verify",
		GeneratedAt: time.Now().Format(time.RFC3339),
	}
	allOK := true

	for _, name := range fixture.ScenarioNames() {
		b, lf, err := fixture.LoadScenario(name)
		if err != nil {
			fmt.Fprintln(os.Stderr, "load scenario", name, err)
			allOK = false
			continue
		}
		rep.LoadFindings = append(rep.LoadFindings, lf...)
		eng := review.Analyze(b)
		ora := oracle.AnalyzePermutations(b)
		vc := crossCheck(name, eng, ora)
		rep.VerifyChecks = append(rep.VerifyChecks, vc)
		if !vc.Matched {
			allOK = false
		}
	}

	steps, seqOK := runBackfillSequence()
	rep.SequenceTrace = steps
	if !seqOK {
		allOK = false
	}

	code := emit(rep, cf)
	if code != 0 {
		return code
	}
	if !allOK {
		fmt.Println("VERIFY FAILED: engine and independent exhaustive oracle disagree, or the revoke/backfill sequence broke")
		return 1
	}
	fmt.Println("VERIFY OK: all embedded scenarios match the independent full-permutation oracle; revoke-before-backfill sequence behaves as specified")
	return 0
}

func crossCheck(name string, eng *review.Result, ora *oracle.Result) VerifyCheck {
	vc := VerifyCheck{
		Scenario:      name,
		EngineClasses: map[string]string{},
		OracleClasses: map[string]string{},
		Permutations:  ora.Permutations,
		ValidOrders:   ora.ValidOrders,
	}
	for _, c := range eng.Conclusions {
		key := c.Gen + "/" + c.Control
		vc.EngineClasses[key] = c.Classification
	}
	for k, u := range ora.Units {
		vc.OracleClasses[k.Gen+"/"+k.Control] = u.Classification
	}
	keys := map[string]bool{}
	for k := range vc.EngineClasses {
		keys[k] = true
	}
	for k := range vc.OracleClasses {
		keys[k] = true
	}
	var sorted []string
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		e := vc.EngineClasses[k]
		o := vc.OracleClasses[k]
		if e == "" {
			vc.Mismatches = append(vc.Mismatches, fmt.Sprintf("%s: missing engine conclusion (oracle=%s)", k, o))
			continue
		}
		if o == "" {
			vc.Mismatches = append(vc.Mismatches, fmt.Sprintf("%s: missing oracle conclusion (engine=%s)", k, e))
			continue
		}
		if e != o {
			vc.Mismatches = append(vc.Mismatches, fmt.Sprintf("%s: engine=%s oracle=%s", k, e, o))
		}
	}
	vc.Matched = len(vc.Mismatches) == 0
	return vc
}

// runBackfillSequence exercises: initial compliant view -> revoke CP-BAD
// (only the affected unit recomputes, signed-style prior pointer for the
// unrelated device is untouched) -> supplementary CP-GOOD arrives and the
// unit returns to always_compliant; every step is equivalence-checked.
func runBackfillSequence() ([]SequenceStep, bool) {
	b := fixture.BackfillBundle()
	led, err := ledger.New(b)
	if err != nil {
		return nil, false
	}
	rbKey := model.UnitKey{Gen: "T-RB#g1", Control: model.ControlAudit}
	otherKey := model.UnitKey{Gen: "T-OTHER#g1", Control: model.ControlDiskEncryption}

	initial := led.Result.ByKey[rbKey].Classification
	otherBefore := led.Result.ByKey[otherKey]

	var steps []SequenceStep
	ok := initial == model.ClassAlwaysCompliant

	d1, err := led.Revoke("CP-BAD", "erroneous checkpoint revoked before backfill")
	if err != nil {
		return steps, false
	}
	eq1, miss1 := led.VerifyEquivalence()
	otherAfter := led.Result.ByKey[otherKey]
	step1 := SequenceStep{
		Step: "revoke CP-BAD", ReceiptID: "CP-BAD",
		RecomputedUnits: d1.RecomputedUnits,
		Rechecked:       RecheckCounts{Receipts: d1.RecheckedReceipts, StateBlocks: d1.RecheckedStateBlocks, Generations: d1.RecheckedGenerations},
		Classes:         prettyClasses(d1.After),
	}
	steps = append(steps, step1)
	ok = ok && eq1 && len(miss1) == 0
	ok = ok && d1.RecomputedUnits == 1
	ok = ok && d1.After[rbKey.String()] == model.ClassInsufficient
	ok = ok && otherBefore == otherAfter // unaffected unit reused, not recomputed

	goodR, goodBlocks := fixture.GoodCheckpoint()
	d2, err := led.AddReceipt(goodR, goodBlocks...)
	if err != nil {
		return steps, false
	}
	eq2, miss2 := led.VerifyEquivalence()
	finalClass := led.Result.ByKey[rbKey].Classification
	step2 := SequenceStep{
		Step: "backfill CP-GOOD", ReceiptID: "CP-GOOD",
		RecomputedUnits: d2.RecomputedUnits,
		Rechecked:       RecheckCounts{Receipts: d2.RecheckedReceipts, StateBlocks: d2.RecheckedStateBlocks, Generations: d2.RecheckedGenerations},
		Classes:         prettyClasses(d2.After),
	}
	steps = append(steps, step2)
	ok = ok && eq2 && len(miss2) == 0
	ok = ok && d2.RecomputedUnits == 1
	ok = ok && finalClass == model.ClassAlwaysCompliant
	return steps, ok
}

func prettyClasses(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[prettyKey(k)] = v
	}
	return out
}

func prettyKey(k string) string {
	// UnitKey.String() joins with "\x00".
	for i := 0; i < len(k); i++ {
		if k[i] == 0 {
			return k[:i] + "/" + k[i+1:]
		}
	}
	return k
}

func runBig(args []string) int {
	fs := flag.NewFlagSet("big", flag.ContinueOnError)
	var cf commonFlags
	cf.bind(fs)
	devices := fs.Int("devices", 120, "number of synthetic devices")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	br := fixture.BigBundle(*devices)
	led, err := ledger.New(br.Bundle)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ledger init:", err)
		return 1
	}
	initialCounts := map[string]int{}
	for k, v := range led.Result.Counts {
		initialCounts[k] = v
	}

	d, err := led.Revoke(br.RevokeTarget, "synthetic erroneous checkpoint in large fixture")
	if err != nil {
		fmt.Fprintln(os.Stderr, "revoke in big fixture:", err)
		return 1
	}
	eq, miss := led.VerifyEquivalence()

	rep := &Report{
		Tool:        toolName,
		Command:     "big",
		GeneratedAt: time.Now().Format(time.RFC3339),
		Big: &BigReport{
			DeviceCount:      br.Devices,
			GenerationCount:  br.Generations,
			ReceiptsTotal:    br.Receipts,
			BlocksTotal:      br.Blocks,
			UnitCount:        len(br.Bundle.UnitKeys()),
			InitialCounts:    initialCounts,
			RevokeTarget:     br.RevokeTarget,
			RevokeGeneration: br.RevokeGen,
			RevokeGroup:      br.RevokeGroup,
			Delta:            d,
			EquivalenceOK:    eq,
			EquivalenceMiss:  miss,
		},
	}
	code := emit(rep, cf)
	if code != 0 {
		return code
	}
	if !eq {
		fmt.Println("BIG CHECK FAILED: incremental recomputation disagrees with full re-analysis")
		return 1
	}
	fmt.Println("BIG OK: incremental recomputation matches full re-analysis for every unit")
	return 0
}
