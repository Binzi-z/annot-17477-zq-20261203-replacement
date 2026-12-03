// Package ledger keeps signed acceptance views frozen and performs the
// incremental recomputation required after a receipt revocation or a
// supplementary backfill: only the controls and device groups reachable
// through the dependency/evidence impact closure are re-evaluated.
package ledger

import (
	"fmt"
	"sort"

	"example.com/feedback/task-17477/internal/load"
	"example.com/feedback/task-17477/internal/model"
	"example.com/feedback/task-17477/internal/review"
)

// SignedDrift records that a frozen signed conclusion touches a unit whose
// current recomputed view changed. The signed record itself is never edited.
type SignedDrift struct {
	SignedID              string `json:"signed_id"`
	Gen                   string `json:"gen"`
	Control               string `json:"control"`
	FrozenClassification  string `json:"frozen_classification"`
	CurrentClassification string `json:"current_classification"`
}

// Delta is the auditable result of one ledger mutation.
type Delta struct {
	Kind                 string            `json:"kind"` // revocation | addition
	ReceiptID            string            `json:"receipt_id"`
	Reason               string            `json:"reason,omitempty"`
	AffectedKeys         []model.UnitKey   `json:"affected_keys"`
	AffectedGroups       []string          `json:"affected_groups"`
	RecomputedUnits      int               `json:"recomputed_units"`
	RecheckedReceipts    int               `json:"rechecked_receipts"`
	RecheckedStateBlocks int               `json:"rechecked_state_blocks"`
	RecheckedGenerations int               `json:"rechecked_generations"`
	RecheckedReceiptIDs  []string          `json:"rechecked_receipt_ids"`
	RecheckedBlockIDs    []string          `json:"rechecked_block_ids"`
	RecheckedGenIDs      []string          `json:"rechecked_gen_ids"`
	Before               map[string]string `json:"before_classification"`
	After                map[string]string `json:"after_classification"`
	SignedDrift          []SignedDrift     `json:"signed_view_drift,omitempty"`
}

// Ledger holds the mutable bundle and the last full/current review result.
type Ledger struct {
	Bundle *model.Bundle
	Result *review.Result
}

// New builds a ledger from a bundle (normalizing it) and runs the full initial
// review.
func New(b *model.Bundle) (*Ledger, error) {
	load.Normalize(b)
	res := review.Analyze(b)
	return &Ledger{Bundle: b, Result: res}, nil
}

// Revoke tombstones receiptID and incrementally recomputes only the affected
// units. Signed conclusions are preserved untouched; drift against them is
// reported in the delta.
func (l *Ledger) Revoke(receiptID, reason string) (*Delta, error) {
	r := l.Bundle.ReceiptByID(receiptID)
	if r == nil {
		return nil, fmt.Errorf("cannot revoke unknown receipt %q", receiptID)
	}
	for _, rv := range l.Bundle.Revocations {
		if rv.ReceiptID == receiptID {
			return nil, fmt.Errorf("receipt %q already revoked", receiptID)
		}
	}

	keys := review.KeysAffectedByReceipt(l.Bundle, receiptID)
	delta := l.newDelta("revocation", receiptID, reason, keys)
	l.snapshotBefore(delta, keys)

	l.Bundle.Revocations = append(l.Bundle.Revocations, model.Revocation{
		ReceiptID: receiptID,
		Reason:    reason,
	})

	sub := review.AnalyzeUnits(l.Bundle, keys)
	l.merge(sub)
	l.fillAfter(delta, keys, sub)
	l.collectStats(delta, sub)
	l.collectDrift(delta, keys)
	return delta, nil
}

// AddReceipt appends a supplementary/backfilled receipt (and optional blocks)
// and incrementally recomputes the units its evidence or the existing
// references to it affect.
func (l *Ledger) AddReceipt(r model.Receipt, blocks ...model.Block) (*Delta, error) {
	if r.ID == "" {
		return nil, fmt.Errorf("added receipt requires an id")
	}
	if l.Bundle.ReceiptByID(r.ID) != nil {
		return nil, fmt.Errorf("receipt %q already exists", r.ID)
	}
	l.Bundle.Receipts = append(l.Bundle.Receipts, r)
	l.Bundle.Blocks = append(l.Bundle.Blocks, blocks...)
	load.Normalize(l.Bundle)

	keys := review.KeysAffectedByReceipt(l.Bundle, r.ID)
	delta := l.newDelta("addition", r.ID, r.Note, keys)
	l.snapshotBefore(delta, keys)

	sub := review.AnalyzeUnits(l.Bundle, keys)
	l.merge(sub)
	l.fillAfter(delta, keys, sub)
	l.collectStats(delta, sub)
	l.collectDrift(delta, keys)
	return delta, nil
}

// VerifyEquivalence runs a full re-analysis and asserts every unit matches the
// incrementally maintained result. It is the independent check that the
// incremental slice recomputation is exact.
func (l *Ledger) VerifyEquivalence() (bool, []string) {
	full := review.Analyze(l.Bundle)
	var mismatches []string
	for k, want := range full.ByKey {
		got := l.Result.ByKey[k]
		if got == nil || got.Classification != want.Classification {
			mismatches = append(mismatches, fmt.Sprintf("%s/%s: incremental=%v full=%s",
				k.Gen, k.Control, classifyOrNil(got), want.Classification))
		}
	}
	sort.Strings(mismatches)
	return len(mismatches) == 0, mismatches
}

func classifyOrNil(c *review.UnitConclusion) string {
	if c == nil {
		return "<missing>"
	}
	return c.Classification
}

func (l *Ledger) newDelta(kind, id, reason string, keys []model.UnitKey) *Delta {
	return &Delta{
		Kind:           kind,
		ReceiptID:      id,
		Reason:         reason,
		AffectedKeys:   append([]model.UnitKey(nil), keys...),
		Before:         map[string]string{},
		After:          map[string]string{},
		AffectedGroups: []string{},
	}
}

func (l *Ledger) snapshotBefore(d *Delta, keys []model.UnitKey) {
	for _, k := range keys {
		if c := l.Result.ByKey[k]; c != nil {
			d.Before[k.String()] = c.Classification
		} else {
			d.Before[k.String()] = "<absent>"
		}
	}
}

func (l *Ledger) fillAfter(d *Delta, keys []model.UnitKey, sub *review.Result) {
	groups := map[string]bool{}
	for _, k := range keys {
		c := sub.ByKey[k]
		if c == nil {
			d.After[k.String()] = "<missing>"
			continue
		}
		d.After[k.String()] = c.Classification
		if c.Group != "" {
			groups[c.Group] = true
		}
	}
	d.AffectedGroups = sortedKeys(groups)
	d.RecomputedUnits = len(keys)
}

func (l *Ledger) collectStats(d *Delta, sub *review.Result) {
	cs := make([]*review.UnitConclusion, 0, len(sub.Conclusions))
	cs = append(cs, sub.Conclusions...)
	rc, bc, gc, rids, bids, gids := review.DistinctInspection(cs)
	d.RecheckedReceipts = rc
	d.RecheckedStateBlocks = bc
	d.RecheckedGenerations = gc
	d.RecheckedReceiptIDs = rids
	d.RecheckedBlockIDs = bids
	d.RecheckedGenIDs = gids
}

func (l *Ledger) collectDrift(d *Delta, keys []model.UnitKey) {
	keySet := map[model.UnitKey]bool{}
	for _, k := range keys {
		keySet[k] = true
	}
	for _, s := range l.Bundle.Signed {
		k := model.UnitKey{Gen: s.Gen, Control: s.Control}
		if !keySet[k] {
			continue
		}
		cur := l.Result.ByKey[k]
		curClass := "<missing>"
		if cur != nil {
			curClass = cur.Classification
		}
		if curClass != s.Classification {
			d.SignedDrift = append(d.SignedDrift, SignedDrift{
				SignedID:              s.ID,
				Gen:                   s.Gen,
				Control:               s.Control,
				FrozenClassification:  s.Classification,
				CurrentClassification: curClass,
			})
		}
	}
}

// merge replaces affected conclusions in the maintained result and rebuilds
// the ordered conclusion slice and counts. Unaffected conclusions are the
// exact prior pointers and are never recomputed.
func (l *Ledger) merge(sub *review.Result) {
	for k, c := range sub.ByKey {
		l.Result.ByKey[k] = c
	}
	cs := make([]*review.UnitConclusion, 0, len(l.Result.ByKey))
	for _, c := range l.Result.ByKey {
		cs = append(cs, c)
	}
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].Key.Gen != cs[j].Key.Gen {
			return cs[i].Key.Gen < cs[j].Key.Gen
		}
		return cs[i].Key.Control < cs[j].Key.Control
	})
	l.Result.Conclusions = cs
	counts := map[string]int{}
	for _, c := range cs {
		counts[c.Classification]++
	}
	l.Result.Counts = counts
	for _, f := range sub.Findings {
		l.Result.Findings = appendUniqueFinding(l.Result.Findings, f)
	}
}

func appendUniqueFinding(xs []model.Finding, f model.Finding) []model.Finding {
	for _, x := range xs {
		if x.Code == f.Code && x.Message == f.Message && x.Receipt == f.Receipt {
			return xs
		}
	}
	return append(xs, f)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
