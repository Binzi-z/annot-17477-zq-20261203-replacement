package fixture

import (
	"example.com/feedback/task-17477/internal/model"
)

// BackfillBundle builds the PRE-revocation state of the "revoke before
// backfill" sequence: CP-BAD is still active and is the sole proof for
// T-RB#g1/audit (so the initial conclusion is always_compliant). A second,
// unrelated generation T-OTHER carries its own stable chain so incremental
// recomputation can prove the blast radius stays at one unit.
func BackfillBundle() *model.Bundle {
	b := &model.Bundle{Meta: model.Meta{
		Name:        "revoke-before-backfill-sequence",
		Description: "programmatic two-step ledger sequence for revocation then supplementary backfill",
	}}
	b.Devices = []model.Device{
		{Name: "T-RB", Scope: "terminal", Group: "hall",
			Generations: []model.Generation{{Seq: 1, ID: "T-RB#g1", InstallID: "inst-rb-seq", Group: "hall", Scope: "terminal"}}},
		{Name: "T-OTHER", Scope: "terminal", Group: "hall",
			Generations: []model.Generation{{Seq: 1, ID: "T-OTHER#g1", InstallID: "inst-other-seq", Group: "hall", Scope: "terminal"}}},
	}
	b.BaselineInitial = []model.Activation{{Tier: "group", Group: "hall", Revision: "v1"}}
	b.Baselines = []model.BaselineDoc{
		{ID: "bl-audit-v1", Tier: "group", Group: "hall", Revision: "v1", Scope: "terminal",
			Requirements: []model.Req{{Control: model.ControlAudit, Item: "enabled", Op: "eq", Value: true}}},
		{ID: "bl-hall-v1", Tier: "group", Group: "hall", Revision: "v1", Scope: "terminal",
			Requirements: []model.Req{
				{Control: model.ControlDiskEncryption, Item: "encryption_enabled", Op: "eq", Value: true},
				{Control: model.ControlAppControl, Item: "policy_enforced", Op: "eq", Value: true},
				{Control: model.ControlAudit, Item: "enabled", Op: "eq", Value: true},
			}},
	}
	b.Receipts = []model.Receipt{
		{ID: "CP-BAD", Kind: "checkpoint", Gen: "T-RB#g1", Control: "audit", Group: "hall",
			BaselineRefs: []string{"bl-audit-v1"}, ControlVersion: "au-1.0"},
		{ID: "OC-CHG", Kind: "change", Gen: "T-OTHER#g1", Controls: []string{model.ControlDiskEncryption},
			Group: "hall", BaselineRefs: []string{"bl-hall-v1"}, ControlVersion: "de-1.0"},
	}
	b.Blocks = []model.Block{
		{ID: "B-BAD-AUD", Export: "audit", Gen: "T-RB#g1", Control: "audit", Group: "hall",
			ControlVersion: "au-1.0", AttachedReceipt: "CP-BAD", Items: map[string]any{"enabled": true}},
		{ID: "B-OC-DE", Export: "disk_encryption", Gen: "T-OTHER#g1", Control: "disk_encryption", Group: "hall",
			ControlVersion: "de-1.0", AttachedReceipt: "OC-CHG", Items: map[string]any{"encryption_enabled": true}},
	}
	return b
}

// GoodCheckpoint is the supplementary (backfill) checkpoint receipt and its
// read-only block that restores the audit proof after CP-BAD is revoked.
func GoodCheckpoint() (model.Receipt, []model.Block) {
	r := model.Receipt{
		ID: "CP-GOOD", Kind: "checkpoint", Gen: "T-RB#g1", Control: "audit", Group: "hall",
		BaselineRefs: []string{"bl-audit-v1"}, ControlVersion: "au-2.0",
		Note: "supplementary checkpoint recorded after the revocation",
	}
	blks := []model.Block{{
		ID: "B-GOOD-AUD", Export: "audit", Gen: "T-RB#g1", Control: "audit", Group: "hall",
		ControlVersion: "au-2.0", AttachedReceipt: "CP-GOOD", Items: map[string]any{"enabled": true},
	}}
	return r, blks
}
