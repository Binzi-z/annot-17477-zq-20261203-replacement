package review

import (
	"sort"
	"strings"

	"example.com/feedback/task-17477/internal/model"
)

// PointResult is the evaluated verdict at one sequence point (one receipt
// event or the terminal export snapshot) for one unit.
type PointResult struct {
	ReceiptID                 string     `json:"receipt_id"`
	Kind                      string     `json:"kind"`
	Control                   string     `json:"control"`
	OrderPosition             int        `json:"order_position"`
	Verdict                   string     `json:"verdict"` // ok | failed | unproven
	Reason                    string     `json:"reason,omitempty"`
	BaselineDocIDs            []string   `json:"baseline_docs,omitempty"`
	BlockIDs                  []string   `json:"block_ids,omitempty"`
	ControlVersion            string     `json:"control_version,omitempty"`
	RestoredFrom              string     `json:"restored_from,omitempty"`
	MissingCheckpointControls []string   `json:"checkpoint_missing_controls,omitempty"`
	Checks                    []ReqCheck `json:"checks,omitempty"`
}

// Branch is one distinct trace outcome reachable under valid orderings.
type Branch struct {
	Outcome        string        `json:"outcome"`
	ExtensionCount int           `json:"extension_count"`
	WitnessOrder   []string      `json:"witness_order"`
	Points         []PointResult `json:"points"`
}

// SupportSet is the independently checkable evidence closure for a conclusion.
type SupportSet struct {
	ReceiptIDs []string `json:"receipt_ids"`
	BlockIDs   []string `json:"block_ids"`
}

// UnitConclusion is the acceptance verdict for one generation × control.
type UnitConclusion struct {
	Key                  model.UnitKey `json:"key"`
	Gen                  string        `json:"gen"`
	DeviceName           string        `json:"device_name"`
	GenerationSeq        int           `json:"generation_seq"`
	InstallID            string        `json:"install_id,omitempty"`
	Group                string        `json:"group"`
	Scope                string        `json:"scope,omitempty"`
	Control              string        `json:"control"`
	Classification       string        `json:"classification"`
	ControlVersions      []string      `json:"control_versions"`
	Support              SupportSet    `json:"support"`
	Branches             []Branch      `json:"branches"`
	CanonicalOrder       []string      `json:"canonical_order"`
	ExtensionsEnumerated int           `json:"extensions_enumerated"`
	Capped               bool          `json:"capped,omitempty"`
	InspectedReceipts    []string      `json:"-"`
	InspectedBlocks      []string      `json:"-"`
}

// Stats summarizes the review workload.
type Stats struct {
	ReceiptsTotal        int `json:"receipts_total"`
	ReceiptsActive       int `json:"receipts_active"`
	ReceiptsRevoked      int `json:"receipts_revoked"`
	BlocksTotal          int `json:"blocks_total"`
	BaselineDocs         int `json:"baseline_docs"`
	Generations          int `json:"generations"`
	Units                int `json:"units"`
	ExtensionsEnumerated int `json:"extensions_enumerated"`
	UnitsCapped          int `json:"units_capped"`
}

// Result is the full review output.
type Result struct {
	Bundle      *model.Bundle                     `json:"-"`
	Conclusions []*UnitConclusion                 `json:"conclusions"`
	ByKey       map[model.UnitKey]*UnitConclusion `json:"-"`
	Findings    []model.Finding                   `json:"findings"`
	Stats       Stats                             `json:"stats"`
	Counts      map[string]int                    `json:"counts"`
}

// MaxExtensionsPerUnit bounds exhaustive linear-extension enumeration per
// unit. Synthetic fixtures stay far below it; exceeding it flags the
// conclusion as capped rather than pretending to be exhaustive.
const MaxExtensionsPerUnit = 200000

// Analyze runs the ordering-aware review over the bundle. Revoked receipts
// are excluded from the active graph; signed conclusions are not touched.
func Analyze(b *model.Bundle) *Result {
	return AnalyzeUnits(b, b.UnitKeys())
}

// AnalyzeUnits re-evaluates only the given units (used by incremental
// recomputation). The returned conclusions carry inspection counts so the
// ledger can report what was actually re-checked.
func AnalyzeUnits(b *model.Bundle, keys []model.UnitKey) *Result {
	e := newEngine(b)
	e.validateGraph()

	res := &Result{Bundle: b, ByKey: map[model.UnitKey]*UnitConclusion{}, Counts: map[string]int{}}
	stats := e.baseStats()
	stats.Units = len(b.UnitKeys())
	for _, k := range keys {
		c := e.analyzeUnit(k)
		res.Conclusions = append(res.Conclusions, c)
		res.ByKey[k] = c
		res.Counts[c.Classification]++
		if c.Capped {
			stats.UnitsCapped++
		}
		stats.ExtensionsEnumerated += c.ExtensionsEnumerated
	}
	sort.SliceStable(res.Conclusions, func(i, j int) bool {
		return unitKeyLess(res.Conclusions[i].Key, res.Conclusions[j].Key)
	})
	res.Findings = append(res.Findings, e.findings...)
	res.Stats = stats
	return res
}

type engine struct {
	b        *model.Bundle
	resolver *Resolver
	rev      map[string]bool
	active   []*model.Receipt
	byID     map[string]*model.Receipt
	closure  map[string]map[string]bool
	attach   map[string][]*model.Block
	blockBy  map[string]*model.Block
	findings []model.Finding
	maxExt   int
}

func newEngine(b *model.Bundle) *engine {
	e := &engine{
		b:        b,
		resolver: NewResolver(b),
		rev:      b.RevokedSet(),
		byID:     map[string]*model.Receipt{},
		closure:  map[string]map[string]bool{},
		attach:   map[string][]*model.Block{},
		blockBy:  map[string]*model.Block{},
		maxExt:   MaxExtensionsPerUnit,
	}
	for i := range b.Receipts {
		r := &b.Receipts[i]
		if !e.rev[r.ID] {
			e.active = append(e.active, r)
			e.byID[r.ID] = r
		}
	}
	for i := range b.Blocks {
		blk := &b.Blocks[i]
		e.blockBy[blk.ID] = blk
		if blk.AttachedReceipt != "" {
			e.attach[blk.AttachedReceipt] = append(e.attach[blk.AttachedReceipt], blk)
		}
	}
	e.buildClosure()
	return e
}

func (e *engine) baseStats() Stats {
	return Stats{
		ReceiptsTotal:   len(e.b.Receipts),
		ReceiptsActive:  len(e.active),
		ReceiptsRevoked: len(e.b.Revocations),
		BlocksTotal:     len(e.b.Blocks),
		BaselineDocs:    len(e.b.Baselines),
		Generations:     len(e.b.AllGenerations()),
	}
}

// addEdge records a precedence edge before -> after among active receipts.
func (e *engine) buildClosure() {
	edges := map[string]map[string]bool{}
	addEdge := func(before, after string) {
		if e.byID[before] == nil || e.byID[after] == nil {
			return
		}
		if edges[before] == nil {
			edges[before] = map[string]bool{}
		}
		edges[before][after] = true
	}
	for _, r := range e.active {
		for _, d := range r.DependsOn {
			addEdge(d, r.ID)
		}
		if r.Kind == "rollback" && r.SourceCheckpoint != "" {
			addEdge(r.SourceCheckpoint, r.ID)
		}
	}
	// Transitive closure via DFS from each node.
	for _, r := range e.active {
		seen := map[string]bool{}
		var walk func(id string)
		walk = func(id string) {
			for nxt := range edges[id] {
				if seen[nxt] {
					continue
				}
				seen[nxt] = true
				walk(nxt)
			}
		}
		walk(r.ID)
		e.closure[r.ID] = seen
	}
}

func (e *engine) validateGraph() {
	for i := range e.b.Receipts {
		r := &e.b.Receipts[i]
		for _, d := range r.DependsOn {
			if e.b.ReceiptByID(d) == nil {
				e.findings = append(e.findings, model.Finding{Severity: "error", Code: "unknown_dependency", Receipt: r.ID,
					Message: "receipt depends on missing receipt " + d})
			} else if e.rev[d] {
				e.findings = append(e.findings, model.Finding{Severity: "warning", Code: "dependency_on_revoked", Receipt: r.ID,
					Message: "receipt depends on revoked receipt " + d})
			}
		}
		if r.Kind == "rollback" && r.SourceCheckpoint != "" {
			cp := e.b.ReceiptByID(r.SourceCheckpoint)
			switch {
			case cp == nil:
				e.findings = append(e.findings, model.Finding{Severity: "error", Code: "rollback_source_missing", Receipt: r.ID,
					Message: "rollback references missing checkpoint " + r.SourceCheckpoint})
			case e.rev[cp.ID]:
				e.findings = append(e.findings, model.Finding{Severity: "error", Code: "rollback_source_revoked", Receipt: r.ID,
					Gen: r.Gen, Message: "rollback source checkpoint " + cp.ID + " was revoked; nothing can be restored from it"})
			case cp.Gen != "" && r.Gen != "" && cp.Gen != r.Gen:
				e.findings = append(e.findings, model.Finding{Severity: "error", Code: "rollback_cross_generation", Receipt: r.ID,
					Gen: r.Gen, Control: firstControl(r),
					Message: "rollback " + r.ID + " (gen " + r.Gen + ") references checkpoint " + cp.ID + " (gen " + cp.Gen + "); generations must not be mixed"})
			}
		}
		for _, ref := range r.BaselineRefs {
			if e.b.BaselineByID(ref) == nil {
				e.findings = append(e.findings, model.Finding{Severity: "error", Code: "unknown_baseline_ref", Receipt: r.ID,
					Message: "receipt references unknown baseline doc " + ref})
			}
		}
		for _, a := range r.Activations {
			if _, ok := e.resolver.ResolveActivation(a); !ok && a.BaselineID == "" {
				e.findings = append(e.findings, model.Finding{Severity: "warning", Code: "baseline_activation_unresolved", Receipt: r.ID,
					Message: "switch activation cannot resolve baseline (tier=" + a.Tier + " group=" + a.Group + " revision=" + a.Revision + ")"})
			}
		}
	}
	for i := range e.b.Blocks {
		blk := &e.b.Blocks[i]
		if blk.AttachedReceipt != "" && e.b.ReceiptByID(blk.AttachedReceipt) == nil {
			e.findings = append(e.findings, model.Finding{Severity: "warning", Code: "block_attachment_unknown", Gen: blk.Gen, Control: blk.Control,
				Message: "block " + blk.ID + " attaches to unknown receipt " + blk.AttachedReceipt})
		}
	}
	for _, s := range e.b.Signed {
		if _, ok := e.b.GenByID(s.Gen); !ok {
			e.findings = append(e.findings, model.Finding{Severity: "warning", Code: "signed_unknown_generation", Receipt: s.ID, Gen: s.Gen,
				Message: "signed conclusion " + s.ID + " references unknown generation " + s.Gen})
		}
	}
}

// coversControl reports whether a receipt bears on one control.
func coversControl(r *model.Receipt, c string) bool {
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

func receiptControls(r *model.Receipt, allControls []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(c string) {
		if c == "" || seen[c] {
			return
		}
		seen[c] = true
		out = append(out, c)
	}
	add(r.Control)
	for _, c := range r.Controls {
		add(c)
	}
	if len(out) == 0 {
		out = append(out, allControls...)
	}
	sort.Strings(out)
	return out
}

// switchCovers reports whether a baseline switch activation touches a gen's
// group (org-wide activations cover every group).
func (e *engine) switchCovers(r *model.Receipt, gr model.GenRef) bool {
	groups := map[string]bool{gr.Gen.Group: true, gr.DeviceGroup: true}
	for _, hs := range gr.Gen.GroupHistory {
		groups[hs.Group] = true
	}
	for _, a := range r.Activations {
		if a.Tier == "org" {
			return true
		}
		if a.BaselineID != "" {
			if d := e.resolver.docs[a.BaselineID]; d != nil {
				if d.Tier == "org" || groups[d.Group] {
					return true
				}
				continue
			}
		}
		if groups[a.Group] {
			return true
		}
	}
	return false
}

func (e *engine) relevantReceipts(k model.UnitKey, gr model.GenRef) []*model.Receipt {
	var out []*model.Receipt
	for _, r := range e.active {
		switch {
		case r.Kind == "baseline_switch":
			if e.switchCovers(r, gr) {
				out = append(out, r)
			}
		case r.Gen == k.Gen && r.Kind == "group_move":
			out = append(out, r)
		case r.Gen == k.Gen && coversControl(r, k.Control):
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

type trace struct {
	outcome string
	points  []PointResult
}

func (e *engine) analyzeUnit(k model.UnitKey) *UnitConclusion {
	c := &UnitConclusion{Key: k, Gen: k.Gen, Control: k.Control, Classification: model.ClassInsufficient}
	gr, ok := e.b.GenByID(k.Gen)
	if ok {
		c.DeviceName = gr.DeviceName
		c.GenerationSeq = gr.Gen.Seq
		c.InstallID = gr.Gen.InstallID
		c.Group = gr.Gen.Group
		c.Scope = gr.Gen.Scope
	}

	R := e.relevantReceipts(k, gr)
	c.InspectedReceipts = make([]string, 0, len(R))
	for _, r := range R {
		c.InspectedReceipts = append(c.InspectedReceipts, r.ID)
	}

	// Projected precedence constraints among R (transitive closure of the
	// global dependency graph).
	n := len(R)
	pred := make([][]int, n)
	for i, ri := range R {
		for j, rj := range R {
			if i != j && e.closure[rj.ID][ri.ID] {
				pred[i] = append(pred[i], j)
			}
		}
		sort.Ints(pred[i])
	}

	outcomes := map[string]*Branch{}
	var orderCount int
	var capped bool
	var firstOrder []string
	var firstTrace *trace
	placed := make([]bool, n)
	order := make([]*model.Receipt, 0, n)

	var dfs func()
	dfs = func() {
		if capped {
			return
		}
		if len(order) == n {
			orderCount++
			t := e.replay(order, k, gr)
			ids := make([]string, len(order))
			for i, r := range order {
				ids[i] = r.ID
			}
			if firstOrder == nil {
				firstOrder = ids
				firstTrace = t
			}
			br, exists := outcomes[t.outcome]
			if !exists {
				br = &Branch{Outcome: t.outcome, WitnessOrder: ids, Points: t.points}
				outcomes[t.outcome] = br
			}
			br.ExtensionCount++
			if orderCount > e.maxExt {
				capped = true
			}
			return
		}
		for i := 0; i < n; i++ {
			if placed[i] {
				continue
			}
			ready := true
			for _, p := range pred[i] {
				if !placed[p] {
					ready = false
					break
				}
			}
			if !ready {
				continue
			}
			placed[i] = true
			order = append(order, R[i])
			dfs()
			order = order[:len(order)-1]
			placed[i] = false
			if capped {
				return
			}
		}
	}
	dfs()

	c.ExtensionsEnumerated = orderCount
	c.Capped = capped
	c.CanonicalOrder = firstOrder
	if firstTrace != nil {
		c.Branches = append(c.Branches, outcomesOrdered(outcomes)...)
	}

	// Classification over the reachable outcome set.
	_, hasCompliant := outcomes[model.OutcomeCompliant]
	_, hasBad := outcomes[model.OutcomeNonCompliant]
	_, hasIns := outcomes[model.OutcomeInsufficient]
	switch {
	case len(outcomes) == 1 && hasCompliant:
		c.Classification = model.ClassAlwaysCompliant
	case hasCompliant && (hasBad || hasIns):
		c.Classification = model.ClassOrderSensitive
	case hasBad:
		c.Classification = model.ClassNonCompliant
	default:
		c.Classification = model.ClassInsufficient
	}
	if capped {
		c.Classification = model.ClassOrderSensitive // conservative: not proven invariant
	}

	// Evidence closure actually used by the canonical (lexicographically
	// first valid) trace, plus every candidate block linked to the unit.
	blockSet := map[string]bool{}
	versionSet := map[string]bool{}
	if firstTrace != nil {
		for _, p := range firstTrace.points {
			for _, bid := range p.BlockIDs {
				blockSet[bid] = true
			}
			if p.ControlVersion != "" {
				versionSet[p.ControlVersion] = true
			}
		}
	}
	for _, r := range R {
		for _, blk := range e.blocksForEvent(r, k) {
			blockSet[blk.ID] = true
			if blk.ControlVersion != "" {
				versionSet[blk.ControlVersion] = true
			}
		}
	}
	for _, blk := range e.unattachedBlocks(k) {
		blockSet[blk.ID] = true
		if blk.ControlVersion != "" {
			versionSet[blk.ControlVersion] = true
		}
	}
	c.Support.ReceiptIDs = append([]string(nil), c.InspectedReceipts...)
	c.Support.BlockIDs = sortedKeys(blockSet)
	c.InspectedBlocks = c.Support.BlockIDs
	c.ControlVersions = sortedKeys(versionSet)
	if c.Group == "" && gr.Gen.Group != "" {
		c.Group = gr.Gen.Group
	}
	return c
}

func outcomesOrdered(m map[string]*Branch) []Branch {
	// Stable presentation order: compliant, order-sensitive contrast branches
	// then insufficient/non-compliant.
	order := []string{model.OutcomeCompliant, model.OutcomeNonCompliant, model.OutcomeInsufficient}
	var out []Branch
	for _, oc := range order {
		if b, ok := m[oc]; ok {
			out = append(out, *b)
		}
	}
	for oc, b := range m {
		if oc != model.OutcomeCompliant && oc != model.OutcomeNonCompliant && oc != model.OutcomeInsufficient {
			out = append(out, *b)
		}
	}
	return out
}

// replay simulates one concrete ordering for one unit and returns its trace.
func (e *engine) replay(order []*model.Receipt, k model.UnitKey, gr model.GenRef) *trace {
	active := map[string]model.Activation{}
	for _, a := range e.b.BaselineInitial {
		key := ActivationKey(a.Tier, a.Group)
		if a.BaselineID != "" {
			if d := e.resolver.docs[a.BaselineID]; d != nil {
				key = ActivationKey(d.Tier, d.Group)
				if a.Tier == "" {
					a.Tier = d.Tier
				}
			}
		}
		active[key] = a
	}
	group := gr.Gen.Group
	points := []PointResult{}
	pos := 0
	addPoint := func(p PointResult) {
		p.OrderPosition = pos
		p.Control = k.Control
		points = append(points, p)
		pos++
	}

	for _, r := range order {
		switch r.Kind {
		case "baseline_switch":
			for _, a := range r.Activations {
				aa := a
				key := ActivationKey(aa.Tier, aa.Group)
				if aa.BaselineID != "" {
					if d := e.resolver.docs[aa.BaselineID]; d != nil {
						key = ActivationKey(d.Tier, d.Group)
						if aa.Tier == "" {
							aa.Tier = d.Tier
						}
						if aa.Group == "" {
							aa.Group = d.Group
						}
					}
				}
				if aa.Tier == "" {
					aa.Tier = "group"
				}
				active[key] = aa
			}
			continue
		case "group_move":
			if r.ToGroup != "" {
				group = r.ToGroup
			}
			continue
		}

		if r.Gen != k.Gen || !coversControl(r, k.Control) {
			continue
		}

		docs := e.docsForEvent(r, active, group, gr.Gen.Scope)
		p := PointResult{ReceiptID: r.ID, Kind: r.Kind, Control: k.Control}

		// Rollback gate: restoration is limited to controls proven in the
		// named preceding checkpoint.
		if r.Kind == "rollback" {
			restoreScope := r.Restores
			if len(restoreScope) == 0 {
				restoreScope = r.Controls
			}
			if len(restoreScope) == 0 {
				restoreScope = []string{k.Control}
			}
			if r.SourceCheckpoint != "" {
				cp := e.b.ReceiptByID(r.SourceCheckpoint)
				if cp == nil || e.rev[cp.ID] || cp.Gen != k.Gen {
					p.Verdict = "unproven"
					p.Reason = "rollback has no usable same-generation active checkpoint"
					addPoint(p)
					continue
				}
				cov := e.checkpointCoverage(cp, k.Control, group, gr.Gen.Scope)
				if k.Control != "" && !cov.proven {
					p.Verdict = "unproven"
					p.Reason = "rollback can only restore controls proven in its preceding checkpoint; checkpoint " + cp.ID + " did not prove " + k.Control
					p.RestoredFrom = cp.ID
					for _, c := range restoreScope {
						if c == k.Control {
							continue
						}
						oc := e.checkpointCoverage(cp, c, group, gr.Gen.Scope)
						if !oc.proven {
							p.MissingCheckpointControls = append(p.MissingCheckpointControls, c)
						}
					}
					sort.Strings(p.MissingCheckpointControls)
					addPoint(p)
					continue
				}
				// Proven checkpoint: restore its evidenced blocks.
				blocks := e.blocksByIDs(cov.blockIDs)
				p.RestoredFrom = cp.ID
				e.evaluateInto(&p, r, docs, blocks, cov.controlVersion)
				addPoint(p)
				continue
			}
			p.Verdict = "unproven"
			p.Reason = "rollback receipt names no source checkpoint"
			addPoint(p)
			continue
		}

		blocks := e.blocksForEvent(r, k)
		if len(blocks) == 0 && len(r.State) > 0 {
			p.Verdict = "unproven"
			p.Reason = "receipt carries claimed state but no read-only export block corroborates it"
			addPoint(p)
			continue
		}
		e.evaluateInto(&p, r, docs, blocks, r.ControlVersion)
		addPoint(p)
	}

	// Terminal read-only export snapshot (blocks not attached to any receipt).
	if tb := e.unattachedBlocks(k); len(tb) > 0 {
		docs := e.resolver.DocsForContext(active, group, gr.Gen.Scope)
		p := PointResult{ReceiptID: "__terminal_export__", Kind: "export_snapshot", Control: k.Control}
		e.evaluateInto(&p, nil, docs, tb, "")
		addPoint(p)
	}

	outcome := model.OutcomeCompliant
	hasUnproven := false
	for _, p := range points {
		switch p.Verdict {
		case "failed":
			outcome = model.OutcomeNonCompliant
		case "unproven":
			hasUnproven = true
		}
	}
	if outcome != model.OutcomeNonCompliant && hasUnproven {
		outcome = model.OutcomeInsufficient
	}
	if len(points) == 0 {
		points = append(points, PointResult{
			ReceiptID: "__no_evidence__", Kind: "synthetic", Control: k.Control,
			Verdict: "unproven", Reason: "no receipt or export block covers this generation/control",
		})
		outcome = model.OutcomeInsufficient
	}
	return &trace{outcome: outcome, points: points}
}

// docsForEvent resolves the baseline documents governing one event point:
// explicit pinned refs/revision first, otherwise the activation state at the
// event's position in the ordering.
func (e *engine) docsForEvent(r *model.Receipt, active map[string]model.Activation, group, scope string) []*model.BaselineDoc {
	if r != nil && len(r.BaselineRefs) > 0 {
		docs := e.resolver.DocsByRefs(r.BaselineRefs)
		if len(docs) > 0 {
			return docs
		}
	}
	if r != nil && r.BaselineRevision != "" {
		g := r.Group
		if g == "" {
			g = group
		}
		for _, d := range e.resolver.docs {
			if d.Revision == r.BaselineRevision && (d.Group == g || (d.Tier == "org" && d.Group == "")) && scopeMatches(d.Scope, scope) {
				return []*model.BaselineDoc{d}
			}
		}
	}
	return e.resolver.DocsForContext(active, group, scope)
}

type cpCoverage struct {
	proven         bool
	blockIDs       []string
	controlVersion string
}

// checkpointCoverage decides whether a checkpoint actually proved one control
// (complete export evidence satisfying the checkpoint's own baseline).
func (e *engine) checkpointCoverage(cp *model.Receipt, c, group, scope string) cpCoverage {
	k := model.UnitKey{Gen: cp.Gen, Control: c}
	blocks := e.blocksForEvent(cp, k)
	if len(blocks) == 0 {
		return cpCoverage{}
	}
	docs := e.docsForEvent(cp, e.initialActive(), group, scope)
	items := mergeBlockItems(blocks)
	cv := controlVersionOf(blocks, cp)
	reqs := MergeRequirements(docs, c)
	if len(reqs) == 0 {
		return cpCoverage{proven: true, blockIDs: blockIDsOf(blocks), controlVersion: cv}
	}
	for _, rr := range reqs {
		chk := EvaluateRequirement(rr.Req, items, cv)
		if chk.Status != "ok" {
			return cpCoverage{blockIDs: blockIDsOf(blocks), controlVersion: cv}
		}
	}
	return cpCoverage{proven: true, blockIDs: blockIDsOf(blocks), controlVersion: cv}
}

func (e *engine) initialActive() map[string]model.Activation {
	m := map[string]model.Activation{}
	for _, a := range e.b.BaselineInitial {
		aa := a
		key := ActivationKey(aa.Tier, aa.Group)
		if aa.BaselineID != "" {
			if d := e.resolver.docs[aa.BaselineID]; d != nil {
				key = ActivationKey(d.Tier, d.Group)
			}
		}
		m[key] = aa
	}
	return m
}

// evaluateInto fills a point verdict from evidence blocks and baseline reqs.
func (e *engine) evaluateInto(p *PointResult, r *model.Receipt, docs []*model.BaselineDoc, blocks []*model.Block, fallbackCV string) {
	p.BlockIDs = blockIDsOf(blocks)
	cv := controlVersionOf(blocks, r)
	if cv == "" {
		cv = fallbackCV
	}
	p.ControlVersion = cv
	if len(blocks) == 0 {
		p.Verdict = "unproven"
		p.Reason = "no read-only export state block for this point"
		return
	}
	items := mergeBlockItems(blocks)
	var docIDs []string
	for _, d := range docs {
		docIDs = append(docIDs, d.ID)
	}
	p.BaselineDocIDs = docIDs
	reqs := MergeRequirements(docs, p.Control)
	if len(reqs) == 0 {
		p.Verdict = "ok"
		p.Reason = "control not governed by resolved baseline scope; evidence present"
		return
	}
	verdict := "ok"
	var reasons []string
	for _, rr := range reqs {
		chk := EvaluateRequirement(rr.Req, items, cv)
		p.Checks = append(p.Checks, chk)
		switch chk.Status {
		case "failed":
			verdict = "failed"
			reasons = append(reasons, rr.Req.Item+": "+chk.Reason)
		case "missing", "version_missing":
			if verdict != "failed" {
				verdict = "unproven"
			}
			reasons = append(reasons, rr.Req.Item+": "+chk.Reason)
		}
	}
	p.Verdict = verdict
	p.Reason = strings.Join(reasons, "; ")
}

func (e *engine) blocksForEvent(r *model.Receipt, k model.UnitKey) []*model.Block {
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
		for _, bid := range r.Evidence {
			add(e.blockBy[bid])
		}
		for _, b := range e.attach[r.ID] {
			add(b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (e *engine) blocksByIDs(ids []string) []*model.Block {
	var out []*model.Block
	for _, id := range ids {
		if b := e.blockBy[id]; b != nil {
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (e *engine) unattachedBlocks(k model.UnitKey) []*model.Block {
	var out []*model.Block
	for i := range e.b.Blocks {
		b := &e.b.Blocks[i]
		if b.AttachedReceipt != "" {
			continue
		}
		if b.Gen == k.Gen && b.Control == k.Control {
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func mergeBlockItems(blocks []*model.Block) map[string]any {
	m := map[string]any{}
	ids := make([]string, 0, len(blocks))
	byID := map[string]*model.Block{}
	for _, b := range blocks {
		ids = append(ids, b.ID)
		byID[b.ID] = b
	}
	sort.Strings(ids)
	for _, id := range ids {
		for k, v := range byID[id].Items {
			m[k] = v
		}
	}
	return m
}

func blockIDsOf(blocks []*model.Block) []string {
	ids := make([]string, 0, len(blocks))
	for _, b := range blocks {
		ids = append(ids, b.ID)
	}
	sort.Strings(ids)
	return ids
}

func controlVersionOf(blocks []*model.Block, r *model.Receipt) string {
	ids := make([]string, 0, len(blocks))
	byID := map[string]*model.Block{}
	for _, b := range blocks {
		ids = append(ids, b.ID)
		byID[b.ID] = b
	}
	sort.Strings(ids)
	for _, id := range ids {
		if byID[id].ControlVersion != "" {
			return byID[id].ControlVersion
		}
	}
	if r != nil {
		return r.ControlVersion
	}
	return ""
}

func firstControl(r *model.Receipt) string {
	if r.Control != "" {
		return r.Control
	}
	if len(r.Controls) > 0 {
		return r.Controls[0]
	}
	return ""
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func unitKeyLess(a, b model.UnitKey) bool {
	if a.Gen != b.Gen {
		return a.Gen < b.Gen
	}
	return a.Control < b.Control
}
