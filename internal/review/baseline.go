package review

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"example.com/feedback/task-17477/internal/model"
)

// ResolvedReq is a requirement after tier/scope merging, with the doc that
// supplies it (for independently checkable evidence).
type ResolvedReq struct {
	Req   model.Req
	DocID string
	Tier  string
}

// Resolver resolves active baseline documents and evaluates requirements.
type Resolver struct {
	docs map[string]*model.BaselineDoc
}

// NewResolver builds a resolver from the bundle's declared baselines.
func NewResolver(b *model.Bundle) *Resolver {
	r := &Resolver{docs: map[string]*model.BaselineDoc{}}
	for i := range b.Baselines {
		d := &b.Baselines[i]
		r.docs[d.ID] = d
	}
	return r
}

// ActivationKey is the state key for one tier/group baseline slot.
func ActivationKey(tier, group string) string {
	if tier == "" {
		tier = "group"
	}
	return tier + "\x00" + group
}

// ResolveActivation finds the baseline doc selected by an activation.
func (r *Resolver) ResolveActivation(a model.Activation) (*model.BaselineDoc, bool) {
	if a.BaselineID != "" {
		d, ok := r.docs[a.BaselineID]
		return d, ok
	}
	tier := a.Tier
	if tier == "" {
		tier = "group"
	}
	var candidates []*model.BaselineDoc
	for _, d := range r.docs {
		if d.Tier != "" && d.Tier != tier {
			continue
		}
		// Org tier is group-less; group tier matches the exact group.
		if tier == "org" {
			if d.Group != "" {
				continue
			}
		} else if d.Group != a.Group {
			continue
		}
		if d.Revision != a.Revision {
			continue
		}
		candidates = append(candidates, d)
	}
	if len(candidates) == 0 {
		return nil, false
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
	return candidates[0], true
}

// DocsForContext returns the merged-tier docs governing a point at the
// given activation state, group and scope.
func (r *Resolver) DocsForContext(active map[string]model.Activation, group, scope string) []*model.BaselineDoc {
	var docs []*model.BaselineDoc
	if a, ok := active[ActivationKey("org", "")]; ok {
		if d, ok := r.ResolveActivation(a); ok && scopeMatches(d.Scope, scope) {
			docs = append(docs, d)
		}
	}
	if a, ok := active[ActivationKey("group", group)]; ok {
		if d, ok := r.ResolveActivation(a); ok && scopeMatches(d.Scope, scope) {
			docs = append(docs, d)
		}
	}
	return docs
}

// DocsByRefs returns pinned baseline docs, sorted org-first then group.
func (r *Resolver) DocsByRefs(refs []string) []*model.BaselineDoc {
	var docs []*model.BaselineDoc
	for _, id := range refs {
		if d, ok := r.docs[id]; ok {
			docs = append(docs, d)
		}
	}
	sort.SliceStable(docs, func(i, j int) bool {
		ti, tj := tierRank(docs[i].Tier), tierRank(docs[j].Tier)
		if ti != tj {
			return ti < tj
		}
		return docs[i].ID < docs[j].ID
	})
	return docs
}

func tierRank(tier string) int {
	if tier == "org" {
		return 0
	}
	return 1
}

func scopeMatches(docScope, genScope string) bool {
	if docScope == "" || docScope == "all" {
		return true
	}
	if genScope == "" {
		return true // scope unknown on the generation; do not exclude evidence
	}
	return docScope == genScope
}

// MergeRequirements merges docs into per-(control,item) requirements; the
// group tier overrides the org tier for the same item.
func MergeRequirements(docs []*model.BaselineDoc, control string) []ResolvedReq {
	merged := map[string]ResolvedReq{}
	var order []string
	for _, d := range docs {
		for _, rq := range d.Requirements {
			if rq.Control != control {
				continue
			}
			key := rq.Item
			existing, seen := merged[key]
			if !seen {
				order = append(order, key)
				merged[key] = ResolvedReq{Req: rq, DocID: d.ID, Tier: orDefault(d.Tier, "group")}
				continue
			}
			// Higher tier rank (group=1) wins; equal tier keeps first.
			if tierRank(orDefault(d.Tier, "group")) > tierRank(existing.Tier) {
				merged[key] = ResolvedReq{Req: rq, DocID: d.ID, Tier: orDefault(d.Tier, "group")}
			}
		}
	}
	out := make([]ResolvedReq, 0, len(order))
	for _, k := range order {
		out = append(out, merged[k])
	}
	return out
}

// ReqCheck is the evaluated result of one requirement against evidence items.
type ReqCheck struct {
	Control  string `json:"control"`
	Item     string `json:"item"`
	Op       string `json:"op"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
	DocID    string `json:"baseline_doc,omitempty"`
	Status   string `json:"status"` // ok | failed | missing | version_missing
	Reason   string `json:"reason,omitempty"`
}

// EvaluateRequirement checks one requirement against merged block items and
// the evidenced control version.
func EvaluateRequirement(rq model.Req, items map[string]any, controlVersion string) ReqCheck {
	chk := ReqCheck{Control: rq.Control, Item: rq.Item, Op: rq.Op, Expected: rq.Value}
	actual, present := items[rq.Item]
	if !present {
		chk.Status = "missing"
		chk.Reason = fmt.Sprintf("evidence lacks item %q", rq.Item)
		return chk
	}
	chk.Actual = actual

	if rq.MinControlVersion != "" {
		if controlVersion == "" {
			chk.Status = "version_missing"
			chk.Reason = fmt.Sprintf("baseline requires control_version >= %s but evidence has none", rq.MinControlVersion)
			return chk
		}
		if CompareVersions(controlVersion, rq.MinControlVersion) < 0 {
			chk.Status = "failed"
			chk.Reason = fmt.Sprintf("control_version %s below minimum %s", controlVersion, rq.MinControlVersion)
			return chk
		}
	}

	ok, reason := evalOp(rq.Op, rq.Value, actual)
	if ok {
		chk.Status = "ok"
	} else {
		chk.Status = "failed"
		chk.Reason = reason
	}
	return chk
}

func evalOp(op string, expected, actual any) (bool, string) {
	switch op {
	case "", "eq":
		if ValuesEqual(expected, actual) {
			return true, ""
		}
		return false, fmt.Sprintf("expected %v (%T), got %v (%T)", expected, expected, actual, actual)
	case "ne":
		if !ValuesEqual(expected, actual) {
			return true, ""
		}
		return false, fmt.Sprintf("expected not equal to %v", expected)
	case "truthy":
		if IsTruthy(actual) {
			return true, ""
		}
		return false, fmt.Sprintf("expected truthy, got %v", actual)
	case "in":
		list, ok := expected.([]any)
		if !ok {
			return false, "requirement 'in' expects a list"
		}
		for _, v := range list {
			if ValuesEqual(v, actual) {
				return true, ""
			}
		}
		return false, fmt.Sprintf("value %v not in %v", actual, expected)
	case "ge", "le":
		ea, eok := toFloat(expected)
		aa, aok := toFloat(actual)
		if !eok || !aok {
			return false, fmt.Sprintf("numeric comparison %s needs numbers, got %v vs %v", op, expected, actual)
		}
		if op == "ge" {
			if aa >= ea {
				return true, ""
			}
			return false, fmt.Sprintf("value %v < required %v", actual, expected)
		}
		if aa <= ea {
			return true, ""
		}
		return false, fmt.Sprintf("value %v > required %v", actual, expected)
	default:
		return false, "unknown operator " + op
	}
}

// ValuesEqual compares JSON-decoded values with numeric normalization.
func ValuesEqual(a, b any) bool {
	if an, ok := toFloat(a); ok {
		if bn, ok := toFloat(b); ok {
			return an == bn
		}
	}
	return reflect.DeepEqual(normalizeValue(a), normalizeValue(b))
}

func normalizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range t {
			out[k] = normalizeValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalizeValue(val)
		}
		return out
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	default:
		return v
	}
}

func toFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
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

// IsTruthy reports whether an evidence value is meaningfully "on".
func IsTruthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case nil:
		return false
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		return s != "" && s != "off" && s != "false" && s != "0" && s != "disabled" && s != "standard" && s != "audit"
	default:
		if f, ok := toFloat(v); ok {
			return f != 0
		}
		return true
	}
}

// CompareVersions compares dotted/numeric-run versions. "de-3.1" and "3.1"
// compare equal; "2.0" < "10.0" numerically per segment.
func CompareVersions(a, b string) int {
	pa := versionSegments(a)
	pb := versionSegments(b)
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

func versionSegments(s string) []int {
	var segs []int
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			if n, err := strconv.Atoi(cur.String()); err == nil {
				segs = append(segs, n)
			}
			cur.Reset()
		}
	}
	for _, r := range s {
		if r >= '0' && r <= '9' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return segs
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
