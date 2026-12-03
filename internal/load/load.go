// Package load reads synthetic review bundles from JSON files or directories
// and normalizes the compact task/sample.json shape into the rich model.
package load

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"example.com/feedback/task-17477/internal/model"
)

// ParseBundle decodes a bundle and normalizes it. Data-quality observations
// are returned as findings; hard decode errors are returned as error.
func ParseBundle(data []byte) (*model.Bundle, []model.Finding, error) {
	var b model.Bundle
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, nil, fmt.Errorf("parse bundle JSON: %w", err)
	}
	findings := Normalize(&b)
	return &b, findings, nil
}

// LoadPath loads a bundle from a .json file or a directory. A directory may
// contain bundle.json, or the conventional split files
// (devices.json, baselines.json|baseline.json, receipts.json, blocks.json,
// exports.json, signed.json, revocations.json) plus an exports/ subdirectory.
func LoadPath(path string) (*model.Bundle, []model.Finding, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("stat input %q: %w", path, err)
	}
	if !info.IsDir() {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		return ParseBundle(data)
	}

	if p := filepath.Join(path, "bundle.json"); fileExists(p) {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, nil, err
		}
		return ParseBundle(data)
	}

	b := &model.Bundle{}
	var findings []model.Finding
	merge := func(name string, dst any) {
		p := filepath.Join(path, name)
		if !fileExists(p) {
			return
		}
		data, err := os.ReadFile(p)
		if err != nil {
			findings = append(findings, model.Finding{Severity: "error", Code: "read_file_failed", Message: err.Error()})
			return
		}
		if err := json.Unmarshal(data, dst); err != nil {
			findings = append(findings, model.Finding{Severity: "error", Code: "parse_file_failed", Message: fmt.Sprintf("%s: %v", name, err)})
		}
	}

	var devices []model.Device
	merge("devices.json", &devices)
	b.Devices = append(b.Devices, devices...)

	var baselines []model.BaselineDoc
	merge("baselines.json", &baselines)
	b.Baselines = append(b.Baselines, baselines...)
	var compact model.CompactBaseline
	merge("baseline.json", &compact)
	if compact.Group != "" || len(compact.Required) > 0 {
		b.Baseline = &compact
	}

	var receipts []model.Receipt
	merge("receipts.json", &receipts)
	b.Receipts = append(b.Receipts, receipts...)

	var blocks []model.Block
	merge("blocks.json", &blocks)
	b.Blocks = append(b.Blocks, blocks...)

	var signed []model.SignedConclusion
	merge("signed.json", &signed)
	b.Signed = append(b.Signed, signed...)

	var revocations []model.Revocation
	merge("revocations.json", &revocations)
	b.Revocations = append(b.Revocations, revocations...)

	// exports.json may be either {"exports": {name: [blocks]}} or a raw
	// array of blocks (optionally wrapped as {"blocks": [...]}).
	if p := filepath.Join(path, "exports.json"); fileExists(p) {
		data, err := os.ReadFile(p)
		if err == nil {
			var wrapped struct {
				Exports map[string][]model.Block `json:"exports"`
				Blocks  []model.Block            `json:"blocks"`
			}
			if err := json.Unmarshal(data, &wrapped); err == nil && (len(wrapped.Exports) > 0 || len(wrapped.Blocks) > 0) {
				b.Exports = wrapped.Exports
				b.Blocks = append(b.Blocks, wrapped.Blocks...)
			} else {
				var arr []model.Block
				if err := json.Unmarshal(data, &arr); err == nil {
					b.Blocks = append(b.Blocks, arr...)
				} else {
					var mp map[string][]model.Block
					if err := json.Unmarshal(data, &mp); err == nil {
						b.Exports = mp
					} else {
						findings = append(findings, model.Finding{Severity: "error", Code: "parse_exports_failed", Message: err.Error()})
					}
				}
			}
		}
	}

	// exports/<name>.json: each file is either a block array or
	// {"export": name, "blocks": [...]}.
	exportsDir := filepath.Join(path, "exports")
	if dirInfo, err := os.Stat(exportsDir); err == nil && dirInfo.IsDir() {
		entries, _ := os.ReadDir(exportsDir)
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			data, err := os.ReadFile(filepath.Join(exportsDir, name))
			if err != nil {
				findings = append(findings, model.Finding{Severity: "error", Code: "read_file_failed", Message: err.Error()})
				continue
			}
			var wrapped struct {
				Export string        `json:"export"`
				Blocks []model.Block `json:"blocks"`
			}
			if err := json.Unmarshal(data, &wrapped); err == nil && len(wrapped.Blocks) > 0 {
				if wrapped.Export == "" {
					wrapped.Export = strings.TrimSuffix(name, filepath.Ext(name))
				}
				for i := range wrapped.Blocks {
					if wrapped.Blocks[i].Export == "" {
						wrapped.Blocks[i].Export = wrapped.Export
					}
				}
				b.Blocks = append(b.Blocks, wrapped.Blocks...)
				continue
			}
			var arr []model.Block
			if err := json.Unmarshal(data, &arr); err == nil {
				exportName := strings.TrimSuffix(name, filepath.Ext(name))
				for i := range arr {
					if arr[i].Export == "" {
						arr[i].Export = exportName
					}
				}
				b.Blocks = append(b.Blocks, arr...)
				continue
			}
			findings = append(findings, model.Finding{Severity: "error", Code: "parse_export_file_failed", Message: name})
		}
	}

	findings = append(findings, Normalize(b)...)
	return b, findings, nil
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// Normalize mutates b into canonical form and returns data-quality findings.
// It is idempotent enough for ledger use (calling twice does not duplicate
// inline blocks because IDs are deterministic).
func Normalize(b *model.Bundle) []model.Finding {
	var findings []model.Finding

	// 1. Flatten export maps into blocks.
	for exportName, rows := range b.Exports {
		for i := range rows {
			blk := rows[i]
			if blk.Export == "" {
				blk.Export = exportName
			}
			if blk.ID == "" {
				blk.ID = "EXP-" + exportName + "-" + fmt.Sprintf("%d", len(b.Blocks)+i+1)
			}
			b.Blocks = append(b.Blocks, blk)
		}
	}
	if len(b.Exports) > 0 {
		b.Exports = nil
	}

	// 2. Compact baseline -> rich BaselineDoc.
	if b.Baseline != nil && len(b.Baselines) == 0 {
		cb := b.Baseline
		tier := cb.Tier
		if tier == "" {
			tier = "group"
		}
		doc := model.BaselineDoc{
			ID:       fmt.Sprintf("bl-%s-%s", cb.Group, cb.Revision),
			Tier:     tier,
			Group:    cb.Group,
			Revision: cb.Revision,
			Scope:    cb.Scope,
		}
		for _, c := range cb.Required {
			doc.Requirements = append(doc.Requirements, model.Req{
				Control: c, Item: "enabled", Op: "truthy", Value: true,
			})
		}
		b.Baselines = append(b.Baselines, doc)
		if len(b.BaselineInitial) == 0 {
			b.BaselineInitial = append(b.BaselineInitial, model.Activation{
				Tier: tier, Group: cb.Group, Revision: cb.Revision,
			})
		}
		findings = append(findings, model.Finding{Severity: "info", Code: "compact_baseline_expanded",
			Message: fmt.Sprintf("compact baseline {group=%s revision=%s} expanded to doc %s", cb.Group, cb.Revision, doc.ID)})
	}

	// 3. Resolve generation identities on receipts and blocks; infer kinds and
	//    lift compact inline claims/blocks.
	genIndex := buildGenIndex(b)

	seenReceipt := map[string]bool{}
	for i := range b.Receipts {
		r := &b.Receipts[i]
		if r.ID == "" {
			r.ID = fmt.Sprintf("receipt-%d", i+1)
			findings = append(findings, model.Finding{Severity: "warning", Code: "missing_receipt_id", Message: "assigned " + r.ID})
		}
		if seenReceipt[r.ID] {
			findings = append(findings, model.Finding{Severity: "error", Code: "duplicate_receipt_id", Receipt: r.ID, Message: "duplicate receipt id"})
		}
		seenReceipt[r.ID] = true

		if r.Kind == "" {
			switch {
			case r.SourceCheckpoint != "":
				r.Kind = "rollback"
			case len(r.Activations) > 0:
				r.Kind = "baseline_switch"
			case r.ToGroup != "":
				r.Kind = "group_move"
			default:
				r.Kind = "change"
			}
		}

		if r.Gen == "" {
			if id, ok := resolveGenRef(genIndex, r.DeviceName, r.DeviceGeneration); ok {
				r.Gen = id
			} else if r.Kind != "baseline_switch" {
				findings = append(findings, model.Finding{Severity: "error", Code: "unresolved_generation", Receipt: r.ID,
					Message: fmt.Sprintf("receipt %q cannot resolve device generation (device=%q gen=%d)", r.ID, r.DeviceName, r.DeviceGeneration)})
			}
		}

		// Compact enabled claim -> claimed state (never promoted to evidence).
		if r.Enabled != nil {
			if r.State == nil {
				r.State = map[string]any{}
			}
			r.State["enabled"] = *r.Enabled
			if r.Control == model.ControlDiskEncryption {
				if _, ok := r.State["encryption_enabled"]; !ok {
					r.State["encryption_enabled"] = *r.Enabled
				}
			}
		}

		// Lift inline blocks into the flat block store.
		for j := range r.Blocks {
			blk := r.Blocks[j]
			if blk.ID == "" {
				blk.ID = fmt.Sprintf("%s:inline:%s:%d", r.ID, orDefault(blk.Control, "ctrl"), j+1)
			}
			if blk.AttachedReceipt == "" {
				blk.AttachedReceipt = r.ID
			}
			if blk.Gen == "" {
				blk.Gen = r.Gen
			}
			if blk.Control == "" {
				blk.Control = r.Control
			}
			if blk.Group == "" {
				blk.Group = r.Group
			}
			if blk.ControlVersion == "" {
				blk.ControlVersion = r.ControlVersion
			}
			b.Blocks = append(b.Blocks, blk)
		}
		r.Blocks = nil
	}

	seenBlock := map[string]bool{}
	for i := range b.Blocks {
		blk := &b.Blocks[i]
		if blk.ID == "" {
			blk.ID = fmt.Sprintf("block-%d", i+1)
		}
		if seenBlock[blk.ID] {
			findings = append(findings, model.Finding{Severity: "error", Code: "duplicate_block_id", Message: "duplicate block id " + blk.ID})
		}
		seenBlock[blk.ID] = true
		if blk.Control == "" {
			findings = append(findings, model.Finding{Severity: "error", Code: "block_without_control", Message: "state block " + blk.ID + " has no control"})
		}
		if blk.Gen == "" {
			if id, ok := resolveGenRef(genIndex, blk.DeviceName, blk.DeviceGeneration); ok {
				blk.Gen = id
			} else {
				findings = append(findings, model.Finding{Severity: "error", Code: "unresolved_generation", Gen: blk.Gen, Control: blk.Control,
					Message: fmt.Sprintf("block %q cannot resolve device generation", blk.ID)})
			}
		}
	}

	// 4. Baseline id uniqueness.
	seenBase := map[string]bool{}
	for _, d := range b.Baselines {
		if d.ID == "" {
			findings = append(findings, model.Finding{Severity: "error", Code: "baseline_without_id", Message: "baseline doc missing id"})
			continue
		}
		if seenBase[d.ID] {
			findings = append(findings, model.Finding{Severity: "error", Code: "duplicate_baseline_id", Message: "duplicate baseline id " + d.ID})
		}
		seenBase[d.ID] = true
	}

	// 5. Revocation targets must exist.
	for _, rv := range b.Revocations {
		if b.ReceiptByID(rv.ReceiptID) == nil {
			findings = append(findings, model.Finding{Severity: "warning", Code: "revocation_unknown_receipt", Receipt: rv.ReceiptID,
				Message: fmt.Sprintf("revocation targets unknown receipt %q", rv.ReceiptID)})
		}
	}
	return findings
}

type genIndexEntry struct {
	id     string
	device string
	seq    int
}

func buildGenIndex(b *model.Bundle) []genIndexEntry {
	var idx []genIndexEntry
	for _, gr := range b.AllGenerations() {
		idx = append(idx, genIndexEntry{id: gr.GenID(), device: gr.DeviceName, seq: gr.Gen.Seq})
	}
	return idx
}

// resolveGenRef resolves an optional device name + compact generation seq to
// a canonical GenID. With no name and no seq there is nothing to resolve.
func resolveGenRef(idx []genIndexEntry, device string, seq int) (string, bool) {
	if device == "" && seq == 0 {
		return "", false
	}
	var matches []genIndexEntry
	for _, e := range idx {
		if device != "" && e.device != device {
			continue
		}
		if seq != 0 && e.seq != seq {
			continue
		}
		matches = append(matches, e)
	}
	if len(matches) == 1 {
		return matches[0].id, true
	}
	if len(matches) > 1 {
		// Prefer an exact (device, seq) pair when the name was given.
		if device != "" && seq != 0 {
			for _, e := range matches {
				if e.device == device && e.seq == seq {
					return e.id, true
				}
			}
		}
		return "", false
	}
	return "", false
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
