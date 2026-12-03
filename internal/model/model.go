// Package model defines the synthetic inputs and review output types for the
// offline baseline-acceptance reviewer.
//
// The program only ever reads synthetic configuration exports and acceptance
// evidence; it never contacts the network or inspects real endpoints.
package model

// Classification values for a (device-generation, control) acceptance unit.
const (
	// ClassAlwaysCompliant: every valid receipt ordering yields a fully
	// evidenced, baseline-compliant trace.
	ClassAlwaysCompliant = "always_compliant"
	// ClassOrderSensitive: at least one valid ordering is fully compliant and
	// at least one is not (violation or missing proof).
	ClassOrderSensitive = "order_sensitive"
	// ClassInsufficient: no valid ordering produces a complete proof chain.
	ClassInsufficient = "insufficient_evidence"
	// ClassNonCompliant: a proven violation is reachable and no ordering gives
	// a complete compliant proof.
	ClassNonCompliant = "non_compliant"
)

// Per-order trace outcomes.
const (
	OutcomeCompliant    = "compliant"
	OutcomeNonCompliant = "non_compliant"
	OutcomeInsufficient = "insufficient"
)

// Standard protection controls covered by the three read-only exports.
const (
	ControlDiskEncryption = "disk_encryption"
	ControlAppControl     = "app_control"
	ControlAudit          = "audit"
)

// UnitKey identifies the smallest acceptance unit: one concrete device
// generation (never a hostname alone) and one protection control.
type UnitKey struct {
	Gen     string `json:"gen"`
	Control string `json:"control"`
}

func (k UnitKey) String() string { return k.Gen + "\x00" + k.Control }

// Meta carries optional provenance for a synthetic fixture bundle.
type Meta struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
}

// Bundle is the complete offline input set. Every field is optional in the
// sense that the reviewer reports missing evidence as findings/conclusions;
// the compact task/sample.json shape is accepted alongside the rich shape.
type Bundle struct {
	Meta            Meta               `json:"meta,omitempty"`
	Devices         []Device           `json:"devices"`
	Baselines       []BaselineDoc      `json:"baselines"`
	BaselineInitial []Activation       `json:"baseline_initial,omitempty"`
	Baseline        *CompactBaseline   `json:"baseline,omitempty"`
	Receipts        []Receipt          `json:"receipts"`
	Blocks          []Block            `json:"blocks"`
	Exports         map[string][]Block `json:"exports,omitempty"`
	Signed          []SignedConclusion `json:"signed,omitempty"`
	Revocations     []Revocation       `json:"revocations,omitempty"`
}

// Device is a stable terminal hostname. A reinstall creates a new Generation
// with its own identity; evidence must never be merged across generations.
type Device struct {
	Name        string       `json:"name"`
	Scope       string       `json:"scope,omitempty"`
	Group       string       `json:"group,omitempty"`
	Generation  int          `json:"generation,omitempty"` // compact single-generation form
	Generations []Generation `json:"generations,omitempty"`
}

// Generation is one installed instance of a device name. GenID is the
// globally stable identity used by receipts/blocks (default "<name>#g<seq>").
type Generation struct {
	Seq          int         `json:"seq"`
	ID           string      `json:"id,omitempty"`
	InstallID    string      `json:"install_id,omitempty"`
	Group        string      `json:"group,omitempty"`
	Scope        string      `json:"scope,omitempty"`
	GroupHistory []GroupSpan `json:"group_history,omitempty"`
}

// GroupSpan records a device-generation's membership in a device group. Group
// migration moves the generation between baselines; evidence taken under the
// old group must be judged against the old group's baseline.
type GroupSpan struct {
	Group        string `json:"group"`
	SinceReceipt string `json:"since_receipt,omitempty"`
	Note         string `json:"note,omitempty"`
}

// BaselineDoc is one versioned baseline document scoped to a tier
// ("org" for the two-tier overlay, "group" for the device-group baseline),
// a group ("" for org-wide), and an effective scope ("all", "terminal", ...).
type BaselineDoc struct {
	ID           string `json:"id"`
	Tier         string `json:"tier,omitempty"`
	Group        string `json:"group,omitempty"`
	Revision     string `json:"revision"`
	Scope        string `json:"scope,omitempty"`
	Requirements []Req  `json:"requirements"`
}

// Req is one verifiable baseline requirement on one control item.
type Req struct {
	Control           string `json:"control"`
	Item              string `json:"item"`
	Op                string `json:"op"` // eq|ne|ge|le|in|truthy
	Value             any    `json:"value"`
	MinControlVersion string `json:"min_control_version,omitempty"`
}

// Activation selects the active baseline revision for one tier/group key at
// a sequence point. A baseline_switch receipt may carry several activations
// atomically (the two-level simultaneous switch).
type Activation struct {
	Tier       string `json:"tier"`
	Group      string `json:"group,omitempty"`
	Revision   string `json:"revision,omitempty"`
	BaselineID string `json:"baseline_id,omitempty"`
}

// CompactBaseline is the tiny shape used by task/sample.json: one group, one
// revision, a list of required controls.
type CompactBaseline struct {
	Group    string   `json:"group"`
	Revision string   `json:"revision"`
	Required []string `json:"required"`
	Tier     string   `json:"tier,omitempty"`
	Scope    string   `json:"scope,omitempty"`
}

// Receipt is one change/acceptance record in the batch. Receipts have no
// trustworthy arrival order; validity is constrained only by dependencies
// and receipt conditions (e.g. a rollback's source checkpoint).
type Receipt struct {
	ID               string         `json:"id"`
	Kind             string         `json:"kind,omitempty"` // change|checkpoint|rollback|republish|baseline_switch|group_move|evidence
	Gen              string         `json:"gen,omitempty"`
	DeviceName       string         `json:"device,omitempty"`
	DeviceGeneration int            `json:"deviceGeneration,omitempty"` // compact generation seq
	Control          string         `json:"control,omitempty"`
	Controls         []string       `json:"controls,omitempty"`
	Group            string         `json:"group,omitempty"`
	Scope            string         `json:"scope,omitempty"`
	DependsOn        []string       `json:"depends_on,omitempty"`
	SourceCheckpoint string         `json:"sourceCheckpoint,omitempty"`
	Restores         []string       `json:"restores,omitempty"`
	Activations      []Activation   `json:"activations,omitempty"`
	ToGroup          string         `json:"to_group,omitempty"`
	BaselineRefs     []string       `json:"baseline_refs,omitempty"`
	BaselineRevision string         `json:"baseline_revision,omitempty"`
	ControlVersion   string         `json:"control_version,omitempty"`
	Enabled          *bool          `json:"enabled,omitempty"` // compact inline claim
	State            map[string]any `json:"state,omitempty"`   // claimed state (not read-only evidence)
	Evidence         []string       `json:"evidence,omitempty"`
	Blocks           []Block        `json:"blocks,omitempty"` // inline export rows
	ArrivalOrder     int            `json:"arrival_order,omitempty"`
	Note             string         `json:"note,omitempty"`
}

// Block is one row of a read-only export (disk encryption / application
// control / audit switches). It is state evidence, never a claim.
type Block struct {
	ID               string         `json:"id"`
	Export           string         `json:"export,omitempty"`
	Gen              string         `json:"gen,omitempty"`
	DeviceName       string         `json:"device,omitempty"`
	DeviceGeneration int            `json:"deviceGeneration,omitempty"`
	Control          string         `json:"control"`
	Group            string         `json:"group,omitempty"`
	ControlVersion   string         `json:"control_version,omitempty"`
	AttachedReceipt  string         `json:"attached_receipt,omitempty"`
	Items            map[string]any `json:"items"`
	ExportedAt       string         `json:"exported_at,omitempty"`
}

// SignedConclusion is an acceptance conclusion already signed out. It is
// retained as the frozen view at signing time and never rewritten by later
// revocations or recomputations.
type SignedConclusion struct {
	ID              string   `json:"id"`
	Gen             string   `json:"gen"`
	Control         string   `json:"control"`
	Classification  string   `json:"classification"`
	ControlVersions []string `json:"control_versions,omitempty"`
	ReceiptIDs      []string `json:"receipt_ids"`
	BlockIDs        []string `json:"block_ids,omitempty"`
	SignedAt        string   `json:"signed_at"`
	SignedBy        string   `json:"signed_by,omitempty"`
	ViewDigest      string   `json:"view_digest,omitempty"`
	Note            string   `json:"note,omitempty"`
}

// Revocation tombstones an erroneous receipt. Revoked receipts leave the
// active ordering graph; signed conclusions that referenced them stay frozen.
type Revocation struct {
	ReceiptID string `json:"receipt_id"`
	RevokedAt string `json:"revoked_at,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Finding is a data/evidence quality observation. Severity is "error",
// "warning" or "info".
type Finding struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Receipt  string `json:"receipt,omitempty"`
	Gen      string `json:"gen,omitempty"`
	Control  string `json:"control,omitempty"`
}

// GenRef resolves a generation identity to its owning device and effective
// attributes.
type GenRef struct {
	DeviceName  string
	DeviceScope string
	DeviceGroup string
	Gen         *Generation
}

// GenID returns the canonical generation identity.
func (g GenRef) GenID() string {
	if g.Gen.ID != "" {
		return g.Gen.ID
	}
	return g.DeviceName + "#g" + itoa(g.Gen.Seq)
}

// AllGenerations returns every device generation with its resolved identity.
func (b *Bundle) AllGenerations() []GenRef {
	var out []GenRef
	for di := range b.Devices {
		d := &b.Devices[di]
		gens := d.Generations
		if len(gens) == 0 && d.Generation > 0 {
			gens = []Generation{{Seq: d.Generation, Group: d.Group, Scope: d.Scope}}
		}
		for gi := range gens {
			g := &gens[gi]
			if g.Group == "" {
				g.Group = d.Group
			}
			if g.Scope == "" {
				g.Scope = d.Scope
			}
			out = append(out, GenRef{DeviceName: d.Name, DeviceScope: d.Scope, DeviceGroup: d.Group, Gen: g})
		}
	}
	return out
}

// GenByID resolves a canonical generation id.
func (b *Bundle) GenByID(id string) (GenRef, bool) {
	for _, gr := range b.AllGenerations() {
		if gr.GenID() == id {
			return gr, true
		}
	}
	return GenRef{}, false
}

// ReceiptByID returns the receipt with the given id (including revoked ones,
// so callers can audit tombstones and signed views).
func (b *Bundle) ReceiptByID(id string) *Receipt {
	for i := range b.Receipts {
		if b.Receipts[i].ID == id {
			return &b.Receipts[i]
		}
	}
	return nil
}

// BlockByID returns the block with the given id.
func (b *Bundle) BlockByID(id string) *Block {
	for i := range b.Blocks {
		if b.Blocks[i].ID == id {
			return &b.Blocks[i]
		}
	}
	return nil
}

// BaselineByID returns the baseline doc with the given id.
func (b *Bundle) BaselineByID(id string) *BaselineDoc {
	for i := range b.Baselines {
		if b.Baselines[i].ID == id {
			return &b.Baselines[i]
		}
	}
	return nil
}

// RevokedSet returns the set of revoked receipt ids.
func (b *Bundle) RevokedSet() map[string]bool {
	m := make(map[string]bool, len(b.Revocations))
	for _, r := range b.Revocations {
		m[r.ReceiptID] = true
	}
	return m
}

// ActiveReceipts returns receipts that are not revoked, preserving order.
func (b *Bundle) ActiveReceipts() []*Receipt {
	rev := b.RevokedSet()
	var out []*Receipt
	for i := range b.Receipts {
		if !rev[b.Receipts[i].ID] {
			out = append(out, &b.Receipts[i])
		}
	}
	return out
}

// AllControls returns the sorted union of controls named by baseline
// requirements and by evidence/receipts.
func (b *Bundle) AllControls() []string {
	seen := map[string]bool{}
	var out []string
	add := func(c string) {
		if c == "" || seen[c] {
			return
		}
		seen[c] = true
		out = append(out, c)
	}
	for _, d := range b.Baselines {
		for _, rq := range d.Requirements {
			add(rq.Control)
		}
	}
	for i := range b.Receipts {
		r := &b.Receipts[i]
		add(r.Control)
		for _, c := range r.Controls {
			add(c)
		}
	}
	for i := range b.Blocks {
		add(b.Blocks[i].Control)
	}
	if b.Baseline != nil {
		for _, c := range b.Baseline.Required {
			add(c)
		}
	}
	sortStrings(out)
	return out
}

// UnitKeys returns the deterministic set of acceptance units. Every declared
// generation is crossed with every governed control; footprint-only controls
// are included via AllControls.
func (b *Bundle) UnitKeys() []UnitKey {
	controls := b.AllControls()
	var keys []UnitKey
	seen := map[UnitKey]bool{}
	for _, gr := range b.AllGenerations() {
		id := gr.GenID()
		for _, c := range controls {
			k := UnitKey{Gen: id, Control: c}
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	sortUnitKeys(keys)
	return keys
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1] > s[j]; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}

func sortUnitKeys(ks []UnitKey) {
	for i := 1; i < len(ks); i++ {
		for j := i; j > 0 && unitLess(ks[j], ks[j-1]); j-- {
			ks[j-1], ks[j] = ks[j], ks[j-1]
		}
	}
}

func unitLess(a, b UnitKey) bool {
	if a.Gen != b.Gen {
		return a.Gen < b.Gen
	}
	return a.Control < b.Control
}
