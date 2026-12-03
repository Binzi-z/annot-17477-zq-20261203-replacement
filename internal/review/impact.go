package review

import (
	"sort"

	"example.com/feedback/task-17477/internal/model"
)

// DependentsClosure returns the seed receipt plus every receipt that
// transitively depends on it through dependency or rollback-source edges
// (forward reachability along before -> after edges). This is the impact set
// for revoking a receipt: e.g. revoking a checkpoint reaches its rollback and
// the republish chained after that rollback, but never the upstream change or
// shared switch that the checkpoint itself depended on. The graph is built
// over ALL receipts present (including tombstones) so the impact of revoking a
// receipt is computed before/after the tombstone alike.
func DependentsClosure(b *model.Bundle, seedID string) []string {
	forward := map[string][]string{}
	addEdge := func(before, after string) {
		if before == "" || after == "" {
			return
		}
		forward[before] = append(forward[before], after)
	}
	for i := range b.Receipts {
		r := &b.Receipts[i]
		for _, d := range r.DependsOn {
			addEdge(d, r.ID)
		}
		if r.Kind == "rollback" && r.SourceCheckpoint != "" {
			addEdge(r.SourceCheckpoint, r.ID)
		}
	}
	seen := map[string]bool{seedID: true}
	var out []string
	stack := []string{seedID}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		out = append(out, id)
		for _, nxt := range forward[id] {
			if !seen[nxt] {
				seen[nxt] = true
				stack = append(stack, nxt)
			}
		}
	}
	sort.Strings(out)
	return out
}

// KeysAffectedByReceipt returns the deterministic set of acceptance units
// whose evaluation can change when receipt id is revoked or added: the
// receipt's own units plus the units of every transitive dependent, with
// baseline switches expanding to every control of every covered group.
func KeysAffectedByReceipt(b *model.Bundle, id string) []model.UnitKey {
	e := newEngine(b)
	genRefs := map[string]model.GenRef{}
	for _, gr := range b.AllGenerations() {
		genRefs[gr.GenID()] = gr
	}
	allControls := b.AllControls()
	keySet := map[model.UnitKey]bool{}

	for _, rid := range DependentsClosure(b, id) {
		r := b.ReceiptByID(rid)
		if r == nil {
			continue
		}
		switch {
		case r.Kind == "baseline_switch":
			for _, k := range b.UnitKeys() {
				if gr, ok := genRefs[k.Gen]; ok && e.switchCovers(r, gr) {
					keySet[k] = true
				}
			}
		case r.Gen != "" && r.Kind == "group_move":
			for _, c := range allControls {
				keySet[model.UnitKey{Gen: r.Gen, Control: c}] = true
			}
		case r.Gen != "":
			for _, c := range receiptControls(r, allControls) {
				keySet[model.UnitKey{Gen: r.Gen, Control: c}] = true
			}
		}
	}

	keys := make([]model.UnitKey, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return unitKeyLess(keys[i], keys[j]) })
	return keys
}

// DistinctInspection aggregates the actual receipts/blocks touched while
// re-evaluating the given conclusions (deduplicated across units).
func DistinctInspection(cs []*UnitConclusion) (receipts, blocks, gens int, receiptIDs, blockIDs, genIDs []string) {
	rs := map[string]bool{}
	bs := map[string]bool{}
	gs := map[string]bool{}
	for _, c := range cs {
		for _, id := range c.InspectedReceipts {
			rs[id] = true
		}
		for _, id := range c.InspectedBlocks {
			bs[id] = true
		}
		gs[c.Gen] = true
	}
	receiptIDs = sortedKeys(rs)
	blockIDs = sortedKeys(bs)
	genIDs = sortedKeys(gs)
	return len(receiptIDs), len(blockIDs), len(genIDs), receiptIDs, blockIDs, genIDs
}
