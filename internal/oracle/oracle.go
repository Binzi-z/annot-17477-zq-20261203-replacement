// Package oracle is an independent brute-force checker for the ordering
// analysis. It enumerates FULL permutations of the active receipts (Heap's
// algorithm), keeps only dependency-valid orders, and replays the synthetic
// evidence with its own small evaluation implementation. It shares only the
// model package with the production engine; no engine code is reused.
package oracle

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"example.com/feedback/task-17477/internal/model"
)

// MaxPermutations bounds the full-permutation check. The mandated small
// scenarios have at most ~8 active receipts (40320 permutations).
const MaxPermutations = 1_000_000

// UnitOracle is the brute-force result for one unit.
type UnitOracle struct {
	Key            model.UnitKey       `json:"key"`
	Classification string              `json:"classification"`
	OutcomeCounts  map[string]int      `json:"outcome_counts"`
	ValidOrders    int                 `json:"valid_orders"`
	Witness        map[string][]string `json:"witness_order"`
}

// Result is the exhaustive oracle output for a bundle.
type Result struct {
	Units        map[model.UnitKey]*UnitOracle `json:"units"`
	Permutations int                           `json:"permutations"`
	ValidOrders  int                           `json:"valid_orders"`
	Capped       bool                          `json:"capped"`
	Receipts     int                           `json:"receipts_active"`
}

// AnalyzePermutations exhaustively checks every valid full ordering.
func AnalyzePermutations(b *model.Bundle) *Result {
	rev := b.RevokedSet()
	var rs []*model.Receipt
	for i := range b.Receipts {
		if !rev[b.Receipts[i].ID] {
			rs = append(rs, &b.Receipts[i])
		}
	}
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].ID < rs[j].ID })
	n := len(rs)

	res := &Result{Units: map[model.UnitKey]*UnitOracle{}, Receipts: n}
	for _, k := range b.UnitKeys() {
		res.Units[k] = &UnitOracle{Key: k, OutcomeCounts: map[string]int{}, Witness: map[string][]string{}}
	}

	if n == 0 {
		// Every unit sees an empty history.
		for _, u := range res.Units {
			u.OutcomeCounts[model.OutcomeInsufficient] = 1
			u.ValidOrders = 1
			u.Witness[model.OutcomeInsufficient] = nil
			u.Classification = classify(u.OutcomeCounts)
		}
		return res
	}

	genGroup := map[string]string{}
	genScope := map[string]string{}
	for _, gr := range b.AllGenerations() {
		genGroup[gr.GenID()] = gr.Gen.Group
		genScope[gr.GenID()] = gr.Gen.Scope
	}
	revoked := rev

	perms := 0
	_ = heapPerm(n, func(p []int) bool {
		perms++
		if perms > MaxPermutations {
			res.Capped = true
			return false
		}
		order := make([]*model.Receipt, n)
		pos := map[string]int{}
		for i, idx := range p {
			order[i] = rs[idx]
			pos[rs[idx].ID] = i
		}
		if !validOrder(order, pos, revoked) {
			return true
		}
		res.ValidOrders++
		traces := replayOrder(b, order, genGroup, genScope, revoked)
		for k, pts := range traces {
			u := res.Units[k]
			if u == nil {
				continue
			}
			out := aggregate(pts)
			u.OutcomeCounts[out]++
			if _, ok := u.Witness[out]; !ok {
				ids := make([]string, len(order))
				for i, r := range order {
					ids[i] = r.ID
				}
				u.Witness[out] = ids
			}
		}
		return true
	})
	res.Permutations = perms

	for _, u := range res.Units {
		u.ValidOrders = sumCounts(u.OutcomeCounts)
		u.Classification = classify(u.OutcomeCounts)
	}
	return res
}

func sumCounts(m map[string]int) int {
	t := 0
	for _, v := range m {
		t += v
	}
	return t
}

func classify(counts map[string]int) string {
	_, c := counts[model.OutcomeCompliant]
	_, bad := counts[model.OutcomeNonCompliant]
	_, ins := counts[model.OutcomeInsufficient]
	switch {
	case len(counts) == 1 && c:
		return model.ClassAlwaysCompliant
	case c && (bad || ins):
		return model.ClassOrderSensitive
	case bad:
		return model.ClassNonCompliant
	default:
		return model.ClassInsufficient
	}
}

// validOrder checks direct dependency precedence among active receipts.
func validOrder(order []*model.Receipt, pos map[string]int, revoked map[string]bool) bool {
	for _, r := range order {
		for _, d := range r.DependsOn {
			if revoked[d] {
				continue // tombstoned predecessor imposes no active constraint
			}
			dp, dok := pos[d]
			rp, rok := pos[r.ID]
			if dok && rok && dp > rp {
				return false
			}
		}
		if r.Kind == "rollback" && r.SourceCheckpoint != "" {
			cp := r.SourceCheckpoint
			if !revoked[cp] {
				dp, dok := pos[cp]
				rp := pos[r.ID]
				if dok && dp > rp {
					return false
				}
			}
		}
	}
	return true
}

// heapPerm enumerates permutations of [0,n) via Heap's algorithm. The
// callback returns false to stop early.
func heapPerm(n int, fn func(p []int) bool) bool {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	if !fn(p) {
		return false
	}
	c := make([]int, n)
	i := 0
	for i < n {
		if c[i] < i {
			if i%2 == 0 {
				p[0], p[i] = p[i], p[0]
			} else {
				p[c[i]], p[i] = p[i], p[c[i]]
			}
			if !fn(p) {
				return false
			}
			c[i]++
			i = 0
		} else {
			c[i] = 0
			i++
		}
	}
	return true
}

type oPoint struct {
	ReceiptID string
	Verdict   string
}

func replayOrder(b *model.Bundle, order []*model.Receipt, genGroup, genScope map[string]string, revoked map[string]bool) map[model.UnitKey][]oPoint {
	docs := map[string]*model.BaselineDoc{}
	for i := range b.Baselines {
		docs[b.Baselines[i].ID] = &b.Baselines[i]
	}
	blocksByAttach := map[string][]*model.Block{}
	blockByID := map[string]*model.Block{}
	for i := range b.Blocks {
		blk := &b.Blocks[i]
		blockByID[blk.ID] = blk
		if blk.AttachedReceipt != "" {
			blocksByAttach[blk.AttachedReceipt] = append(blocksByAttach[blk.AttachedReceipt], blk)
		}
	}

	active := map[string]model.Activation{}
	for _, a := range b.BaselineInitial {
		active[okey(a.Tier, a.Group)] = a
	}
	group := map[string]string{}
	for g, v := range genGroup {
		group[g] = v
	}

	traces := map[model.UnitKey][]oPoint{}
	add := func(k model.UnitKey, p oPoint) { traces[k] = append(traces[k], p) }

	keys := b.UnitKeys()
	keySet := map[model.UnitKey]bool{}
	for _, k := range keys {
		keySet[k] = true
	}

	for _, r := range order {
		switch r.Kind {
		case "baseline_switch":
			for _, a := range r.Activations {
				aa := a
				if aa.BaselineID != "" {
					if d := docs[aa.BaselineID]; d != nil {
						aa.Tier = d.Tier
						aa.Group = d.Group
					}
				}
				if aa.Tier == "" {
					aa.Tier = "group"
				}
				active[okey(aa.Tier, aa.Group)] = aa
			}
			continue
		case "group_move":
			if r.ToGroup != "" && r.Gen != "" {
				group[r.Gen] = r.ToGroup
			}
			continue
		}

		for _, k := range keys {
			if r.Gen != "" && r.Gen != k.Gen {
				continue
			}
			if !oCovers(r, k.Control) {
				continue
			}
			g := group[k.Gen]
			scope := genScope[k.Gen]
			dlist := oDocsFor(r, active, docs, g, scope)

			if r.Kind == "rollback" {
				cp := b.ReceiptByID(r.SourceCheckpoint)
				if cp == nil || revoked[cp.ID] || cp.Gen != k.Gen || r.SourceCheckpoint == "" {
					add(k, oPoint{r.ID, "unproven"})
					continue
				}
				if !oCPProves(cp, k.Control, g, scope, b, docs, blocksByAttach, blockByID, active) {
					add(k, oPoint{r.ID, "unproven"})
					continue
				}
				blks := oBlocks(cp, k, blocksByAttach, blockByID)
				v := oEvaluate(dlist, k.Control, blks)
				add(k, oPoint{r.ID, v})
				continue
			}

			blks := oBlocks(r, k, blocksByAttach, blockByID)
			if len(blks) == 0 && len(r.State) > 0 {
				add(k, oPoint{r.ID, "unproven"})
				continue
			}
			add(k, oPoint{r.ID, oEvaluate(dlist, k.Control, blks)})
		}
	}

	// Terminal unattached export blocks.
	for _, k := range keys {
		var blks []*model.Block
		for i := range b.Blocks {
			bl := &b.Blocks[i]
			if bl.AttachedReceipt == "" && bl.Gen == k.Gen && bl.Control == k.Control {
				blks = append(blks, bl)
			}
		}
		if len(blks) > 0 {
			dlist := oContextDocs(active, docs, group[k.Gen], genScope[k.Gen])
			traces[k] = append(traces[k], oPoint{"__terminal_export__", oEvaluate(dlist, k.Control, blks)})
		}
		if len(traces[k]) == 0 {
			traces[k] = []oPoint{{"__no_evidence__", "unproven"}}
		}
	}
	return traces
}

func aggregate(pts []oPoint) string {
	bad, un := false, false
	for _, p := range pts {
		switch p.Verdict {
		case "failed":
			bad = true
		case "unproven":
			un = true
		}
	}
	if bad {
		return model.OutcomeNonCompliant
	}
	if un {
		return model.OutcomeInsufficient
	}
	return model.OutcomeCompliant
}

func okey(tier, group string) string {
	if tier == "" {
		tier = "group"
	}
	return tier + "\x00" + group
}

func oCovers(r *model.Receipt, c string) bool {
	if r.Control == c {
		return true
	}
	for _, x := range r.Controls {
		if x == c {
			return true
		}
	}
	return false
}

func oDocsFor(r *model.Receipt, active map[string]model.Activation, docs map[string]*model.BaselineDoc, group, scope string) []*model.BaselineDoc {
	if r != nil && len(r.BaselineRefs) > 0 {
		var out []*model.BaselineDoc
		for _, id := range r.BaselineRefs {
			if d := docs[id]; d != nil {
				out = append(out, d)
			}
		}
		if len(out) > 0 {
			sort.SliceStable(out, func(i, j int) bool { return oTierRank(out[i].Tier) < oTierRank(out[j].Tier) })
			return out
		}
	}
	if r != nil && r.BaselineRevision != "" {
		g := r.Group
		if g == "" {
			g = group
		}
		for _, d := range docs {
			if d.Revision == r.BaselineRevision && (d.Group == g || (d.Tier == "org" && d.Group == "")) {
				return []*model.BaselineDoc{d}
			}
		}
	}
	return oContextDocs(active, docs, group, scope)
}

func oContextDocs(active map[string]model.Activation, docs map[string]*model.BaselineDoc, group, scope string) []*model.BaselineDoc {
	var out []*model.BaselineDoc
	if a, ok := active[okey("org", "")]; ok {
		if d := oResolve(a, docs); d != nil && oScope(d.Scope, scope) {
			out = append(out, d)
		}
	}
	if a, ok := active[okey("group", group)]; ok {
		if d := oResolve(a, docs); d != nil && oScope(d.Scope, scope) {
			out = append(out, d)
		}
	}
	return out
}

func oResolve(a model.Activation, docs map[string]*model.BaselineDoc) *model.BaselineDoc {
	if a.BaselineID != "" {
		return docs[a.BaselineID]
	}
	tier := a.Tier
	if tier == "" {
		tier = "group"
	}
	var cand []*model.BaselineDoc
	for _, d := range docs {
		dt := d.Tier
		if dt == "" {
			dt = "group"
		}
		if dt != tier || d.Revision != a.Revision {
			continue
		}
		if tier == "org" {
			if d.Group != "" {
				continue
			}
		} else if d.Group != a.Group {
			continue
		}
		cand = append(cand, d)
	}
	if len(cand) == 0 {
		return nil
	}
	sort.Slice(cand, func(i, j int) bool { return cand[i].ID < cand[j].ID })
	return cand[0]
}

func oScope(docScope, genScope string) bool {
	if docScope == "" || docScope == "all" || genScope == "" {
		return true
	}
	return docScope == genScope
}

func oTierRank(t string) int {
	if t == "org" {
		return 0
	}
	return 1
}

func oBlocks(r *model.Receipt, k model.UnitKey, attach map[string][]*model.Block, byID map[string]*model.Block) []*model.Block {
	var out []*model.Block
	seen := map[string]bool{}
	add := func(b *model.Block) {
		if b == nil || seen[b.ID] {
			return
		}
		if b.Gen != "" && b.Gen != k.Gen {
			return
		}
		if b.Control != "" && b.Control != k.Control {
			return
		}
		seen[b.ID] = true
		out = append(out, b)
	}
	if r != nil {
		for _, id := range r.Evidence {
			add(byID[id])
		}
		for _, b := range attach[r.ID] {
			add(b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func oCPProves(cp *model.Receipt, c, group, scope string, b *model.Bundle, docs map[string]*model.BaselineDoc, attach map[string][]*model.Block, byID map[string]*model.Block, active map[string]model.Activation) bool {
	k := model.UnitKey{Gen: cp.Gen, Control: c}
	blks := oBlocks(cp, k, attach, byID)
	if len(blks) == 0 {
		return false
	}
	dlist := oDocsFor(cp, active, docs, group, scope)
	// oEvaluate returns a point verdict ("ok"|"failed"|"unproven"); the
	// checkpoint proves the control only when every requirement checks out.
	return oEvaluate(dlist, c, blks) == "ok"
}

// oEvaluate is the oracle's own requirement checker.
func oEvaluate(docs []*model.BaselineDoc, control string, blocks []*model.Block) string {
	if len(blocks) == 0 {
		return "unproven"
	}
	items := map[string]any{}
	var cv string
	ids := make([]string, 0, len(blocks))
	byID := map[string]*model.Block{}
	for _, b := range blocks {
		ids = append(ids, b.ID)
		byID[b.ID] = b
	}
	sort.Strings(ids)
	for _, id := range ids {
		if cv == "" && byID[id].ControlVersion != "" {
			cv = byID[id].ControlVersion
		}
		for k, v := range byID[id].Items {
			items[k] = v
		}
	}

	reqs := map[string]model.Req{}
	tierOf := map[string]int{}
	var order []string
	for _, d := range docs {
		tr := oTierRank(d.Tier)
		for _, rq := range d.Requirements {
			if rq.Control != control {
				continue
			}
			if _, seen := reqs[rq.Item]; !seen {
				order = append(order, rq.Item)
			}
			if prev, ok := tierOf[rq.Item]; !ok || tr > prev {
				reqs[rq.Item] = rq
				tierOf[rq.Item] = tr
			}
		}
	}
	if len(order) == 0 {
		return "ok"
	}
	verdict := "ok"
	for _, item := range order {
		rq := reqs[item]
		actual, present := items[item]
		if !present {
			return "unproven"
		}
		if rq.MinControlVersion != "" {
			if cv == "" || oVerCmp(cv, rq.MinControlVersion) < 0 {
				return "unproven"
			}
		}
		if !oOp(rq.Op, rq.Value, actual) {
			return "failed"
		}
	}
	return verdict
}

func oOp(op string, expected, actual any) bool {
	switch op {
	case "", "eq":
		return oEqual(expected, actual)
	case "ne":
		return !oEqual(expected, actual)
	case "truthy":
		return oTruthy(actual)
	case "in":
		list, ok := expected.([]any)
		if !ok {
			return false
		}
		for _, v := range list {
			if oEqual(v, actual) {
				return true
			}
		}
		return false
	case "ge", "le":
		ea, eok := oFloat(expected)
		aa, aok := oFloat(actual)
		if !eok || !aok {
			return false
		}
		if op == "ge" {
			return aa >= ea
		}
		return aa <= ea
	default:
		return false
	}
}

func oEqual(a, b any) bool {
	if af, ok := oFloat(a); ok {
		if bf, ok := oFloat(b); ok {
			return af == bf
		}
	}
	return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
}

func oFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func oTruthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case nil:
		return false
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		return s != "" && s != "off" && s != "false" && s != "0" && s != "disabled"
	default:
		if f, ok := oFloat(v); ok {
			return f != 0
		}
		return true
	}
}

func oVersion(s string) []int {
	var segs []int
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
		if n, err := strconv.Atoi(part); err == nil {
			segs = append(segs, n)
		}
	}
	return segs
}

func oVerCmp(a, b string) int {
	pa, pb := oVersion(a), oVersion(b)
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	return 0
}
