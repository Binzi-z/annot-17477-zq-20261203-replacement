package main

import (
	"fmt"
	"strings"

	"example.com/feedback/task-17477/internal/ledger"
	"example.com/feedback/task-17477/internal/model"
	"example.com/feedback/task-17477/internal/oracle"
	"example.com/feedback/task-17477/internal/review"
)

// Report is the JSON-serializable CLI output.
type Report struct {
	Tool                   string                   `json:"tool"`
	Command                string                   `json:"command"`
	Input                  string                   `json:"input,omitempty"`
	GeneratedAt            string                   `json:"generated_at"`
	LoadFindings           []model.Finding          `json:"load_findings,omitempty"`
	Review                 *review.Result           `json:"review,omitempty"`
	SignedViews            []model.SignedConclusion `json:"signed_views,omitempty"`
	RevocationDeltas       []*ledger.Delta          `json:"revocation_deltas,omitempty"`
	IncrementalEquivalence bool                     `json:"incremental_equivalence,omitempty"`
	Oracle                 *oracle.Result           `json:"oracle,omitempty"`
	VerifyChecks           []VerifyCheck            `json:"verify_checks,omitempty"`
	SequenceTrace          []SequenceStep           `json:"sequence_trace,omitempty"`
	Big                    *BigReport               `json:"big,omitempty"`
}

// VerifyCheck is one scenario's engine-vs-oracle cross-check result.
type VerifyCheck struct {
	Scenario      string            `json:"scenario"`
	Matched       bool              `json:"matched"`
	EngineClasses map[string]string `json:"engine_classes"`
	OracleClasses map[string]string `json:"oracle_classes"`
	Permutations  int               `json:"permutations"`
	ValidOrders   int               `json:"valid_orders"`
	Mismatches    []string          `json:"mismatches,omitempty"`
}

// SequenceStep records one ledger mutation in the revoke-before-backfill
// scripted sequence.
type SequenceStep struct {
	Step            string               `json:"step"`
	ReceiptID       string               `json:"receipt_id"`
	RecomputedUnits int                  `json:"recomputed_units"`
	Rechecked       RecheckCounts        `json:"rechecked"`
	Classes         map[string]string    `json:"classes"`
	Drift           []ledger.SignedDrift `json:"signed_drift,omitempty"`
}

// RecheckCounts is the actual re-examination workload.
type RecheckCounts struct {
	Receipts    int `json:"receipts"`
	StateBlocks int `json:"state_blocks"`
	Generations int `json:"generations"`
}

// BigReport is the large-fixture scale output.
type BigReport struct {
	DeviceCount      int            `json:"device_count"`
	GenerationCount  int            `json:"generation_count"`
	ReceiptsTotal    int            `json:"receipts_total"`
	BlocksTotal      int            `json:"blocks_total"`
	UnitCount        int            `json:"unit_count"`
	InitialCounts    map[string]int `json:"initial_counts"`
	RevokeTarget     string         `json:"revoke_target"`
	RevokeGeneration string         `json:"revoke_generation"`
	RevokeGroup      string         `json:"revoke_group"`
	Delta            *ledger.Delta  `json:"delta"`
	EquivalenceOK    bool           `json:"incremental_equivalence_ok"`
	EquivalenceMiss  []string       `json:"equivalence_mismatches,omitempty"`
}

func renderText(r *Report) string {
	var b strings.Builder
	b.WriteString("=== 离线基线验收审查器 (offline baseline acceptance reviewer) ===\n")
	if r.Input != "" {
		fmt.Fprintf(&b, "输入: %s\n", r.Input)
	}
	fmt.Fprintf(&b, "生成时间: %s\n", r.GeneratedAt)

	if r.Review != nil {
		s := r.Review.Stats
		fmt.Fprintf(&b, "规模: 设备代=%d 控制单元=%d 回执 active/total=%d/%d (撤销 %d) 状态块=%d 基线文档=%d\n",
			s.Generations, s.Units, s.ReceiptsActive, s.ReceiptsTotal, s.ReceiptsRevoked, s.BlocksTotal, s.BaselineDocs)
		fmt.Fprintf(&b, "结论分布: 始终符合=%d 排序敏感=%d 证据不足=%d 已证实违规=%d\n",
			r.Review.Counts[model.ClassAlwaysCompliant],
			r.Review.Counts[model.ClassOrderSensitive],
			r.Review.Counts[model.ClassInsufficient],
			r.Review.Counts[model.ClassNonCompliant])
		if s.ExtensionsEnumerated > 0 {
			cap := ""
			if s.UnitsCapped > 0 {
				cap = fmt.Sprintf(" (注意: %d 个单元触及枚举上限)", s.UnitsCapped)
			}
			fmt.Fprintf(&b, "排序枚举: 单元线性扩展合计=%d%s\n", s.ExtensionsEnumerated, cap)
		}
	}

	var findings []model.Finding
	findings = append(findings, r.LoadFindings...)
	if r.Review != nil {
		findings = append(findings, r.Review.Findings...)
	}
	if len(findings) > 0 {
		b.WriteString("\n-- 数据/证据发现 --\n")
		for _, f := range findings {
			fmt.Fprintf(&b, "[%s] %s %s\n", strings.ToUpper(f.Severity), f.Code, f.Message)
		}
	}

	if r.Review != nil {
		b.WriteString("\n-- 逐设备代 × 控制结论 --\n")
		for _, c := range r.Review.Conclusions {
			fmt.Fprintf(&b, "%s | %-18s | %-20s | cv=[%s] 回执=%d 块=%d 枚举序=%d\n",
				c.Gen, c.Control, c.Classification, strings.Join(c.ControlVersions, ","),
				len(c.Support.ReceiptIDs), len(c.Support.BlockIDs), c.ExtensionsEnumerated)
			if c.Classification == model.ClassOrderSensitive {
				for _, br := range c.Branches {
					fmt.Fprintf(&b, "    分支 %-14s  orders=%d  witness=%s\n", br.Outcome, br.ExtensionCount, strings.Join(br.WitnessOrder, " < "))
				}
			}
			if c.Classification == model.ClassNonCompliant || c.Classification == model.ClassOrderSensitive {
				for _, br := range c.Branches {
					for _, p := range br.Points {
						if p.Verdict == "failed" {
							fmt.Fprintf(&b, "    违规点 @%s(%s): %s\n", p.ReceiptID, p.Kind, p.Reason)
						}
					}
				}
			}
			if c.Classification == model.ClassInsufficient {
				for _, br := range c.Branches {
					for _, p := range br.Points {
						if p.Verdict == "unproven" && p.Reason != "" {
							fmt.Fprintf(&b, "    证据缺口 @%s(%s): %s\n", p.ReceiptID, p.Kind, p.Reason)
						}
					}
				}
			}
			if len(c.Support.ReceiptIDs) > 0 {
				fmt.Fprintf(&b, "    支撑回执: %s\n", strings.Join(c.Support.ReceiptIDs, ", "))
			}
			if len(c.Support.BlockIDs) > 0 {
				fmt.Fprintf(&b, "    支撑状态块: %s\n", strings.Join(c.Support.BlockIDs, ", "))
			}
		}
	}

	if len(r.SignedViews) > 0 {
		b.WriteString("\n-- 已签出结论（冻结当时视图，不被重算改写）--\n")
		for _, s := range r.SignedViews {
			fmt.Fprintf(&b, "%s %s/%s 冻结分类=%s 签于=%s 回执=%s\n",
				s.ID, s.Gen, s.Control, s.Classification, s.SignedAt, strings.Join(s.ReceiptIDs, ","))
		}
	}

	for _, d := range r.RevocationDeltas {
		b.WriteString("\n-- 撤销增量重算 --\n")
		fmt.Fprintf(&b, "mutation=%s receipt=%s reason=%q\n", d.Kind, d.ReceiptID, d.Reason)
		fmt.Fprintf(&b, "受影响单元=%d 受影响分组=[%s]\n", d.RecomputedUnits, strings.Join(d.AffectedGroups, ","))
		fmt.Fprintf(&b, "实际重核: 回执=%d %s 设备代=%d %s 状态块=%d %s\n",
			d.RecheckedReceipts, compactIDs(d.RecheckedReceiptIDs),
			d.RecheckedGenerations, compactIDs(d.RecheckedGenIDs),
			d.RecheckedStateBlocks, compactIDs(d.RecheckedBlockIDs))
		changed := 0
		for k, after := range d.After {
			if d.Before[k] != after {
				changed++
				fmt.Fprintf(&b, "  变化 %s: %s -> %s\n", prettyUnitKey(k), d.Before[k], after)
			}
		}
		if unchanged := len(d.After) - changed; unchanged > 0 {
			fmt.Fprintf(&b, "  其余 %d 个受影响单元分类不变\n", unchanged)
		}
		for _, drift := range d.SignedDrift {
			fmt.Fprintf(&b, "  签出漂移: %s (%s/%s) 冻结=%s 当前=%s [原结论保留]\n",
				drift.SignedID, drift.Gen, drift.Control, drift.FrozenClassification, drift.CurrentClassification)
		}
	}
	if len(r.RevocationDeltas) > 0 {
		fmt.Fprintf(&b, "增量与全量重算等价: %v\n", r.IncrementalEquivalence)
	}

	for _, vc := range r.VerifyChecks {
		status := "PASS"
		if !vc.Matched {
			status = "FAIL"
		}
		fmt.Fprintf(&b, "\n[verify %s] %s scenario=%s perms=%d valid=%d\n", status, vc.Scenario, vc.Scenario, vc.Permutations, vc.ValidOrders)
		if !vc.Matched {
			for _, m := range vc.Mismatches {
				fmt.Fprintf(&b, "    MISMATCH %s\n", m)
			}
		}
	}
	for _, st := range r.SequenceTrace {
		fmt.Fprintf(&b, "[sequence] %s %s units=%d rechecked(recv=%d blocks=%d gens=%d) classes=%v\n",
			st.Step, st.ReceiptID, st.RecomputedUnits, st.Rechecked.Receipts, st.Rechecked.StateBlocks, st.Rechecked.Generations, st.Classes)
		for _, dr := range st.Drift {
			fmt.Fprintf(&b, "    signed drift %s: frozen=%s current=%s\n", dr.SignedID, dr.FrozenClassification, dr.CurrentClassification)
		}
	}

	if r.Big != nil {
		b.WriteString("\n-- 大夹具规模与撤销重核 --\n")
		br := r.Big
		fmt.Fprintf(&b, "设备=%d 设备代=%d 回执=%d 状态块=%d 控制单元=%d\n",
			br.DeviceCount, br.GenerationCount, br.ReceiptsTotal, br.BlocksTotal, br.UnitCount)
		fmt.Fprintf(&b, "初始结论分布: %v\n", br.InitialCounts)
		fmt.Fprintf(&b, "撤销目标: %s (gen=%s group=%s)\n", br.RevokeTarget, br.RevokeGeneration, br.RevokeGroup)
		if br.Delta != nil {
			fmt.Fprintf(&b, "受影响单元=%d 分组=[%s]\n", br.Delta.RecomputedUnits, strings.Join(br.Delta.AffectedGroups, ","))
			fmt.Fprintf(&b, "实际重核回执=%d %s\n", br.Delta.RecheckedReceipts, compactIDs(br.Delta.RecheckedReceiptIDs))
			fmt.Fprintf(&b, "实际重核设备代=%d %s\n", br.Delta.RecheckedGenerations, compactIDs(br.Delta.RecheckedGenIDs))
			fmt.Fprintf(&b, "实际重核状态块=%d %s\n", br.Delta.RecheckedStateBlocks, compactIDs(br.Delta.RecheckedBlockIDs))
			changed := 0
			for k, after := range br.Delta.After {
				if br.Delta.Before[k] != after {
					changed++
					fmt.Fprintf(&b, "  变化 %s: %s -> %s\n", prettyUnitKey(k), br.Delta.Before[k], after)
				}
			}
			if unchanged := len(br.Delta.After) - changed; unchanged > 0 {
				fmt.Fprintf(&b, "  其余 %d 个受影响单元分类不变\n", unchanged)
			}
		}
		fmt.Fprintf(&b, "增量结果与全量重算等价: %v\n", br.EquivalenceOK)
		if len(br.EquivalenceMiss) > 0 {
			for _, m := range br.EquivalenceMiss {
				fmt.Fprintf(&b, "  MISMATCH %s\n", m)
			}
		}
	}

	if r.Oracle != nil {
		fmt.Fprintf(&b, "\nOracle: active receipts=%d permutations=%d validOrders=%d capped=%v units=%d\n",
			r.Oracle.Receipts, r.Oracle.Permutations, r.Oracle.ValidOrders, r.Oracle.Capped, len(r.Oracle.Units))
	}
	return b.String()
}

// compactIDs renders an id list with at most 8 entries followed by a count
// suffix; the full lists remain available in the JSON report.
func compactIDs(ids []string) string {
	if len(ids) == 0 {
		return "[]"
	}
	limit := 8
	if len(ids) <= limit {
		return "[" + strings.Join(ids, ", ") + "]"
	}
	return "[" + strings.Join(ids[:limit], ", ") + fmt.Sprintf(", ...(+%d more)]", len(ids)-limit)
}

// prettyUnitKey renders a UnitKey.String() (gen\x00control) as "gen/control".
func prettyUnitKey(k string) string {
	for i := 0; i < len(k); i++ {
		if k[i] == 0 {
			return k[:i] + "/" + k[i+1:]
		}
	}
	return k
}
