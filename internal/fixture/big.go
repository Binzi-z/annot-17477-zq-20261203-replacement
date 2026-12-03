package fixture

import (
	"fmt"

	"example.com/feedback/task-17477/internal/model"
)

// BigResult describes the generated large fixture and the canonical
// revocation target used by the scale report.
type BigResult struct {
	Bundle       *model.Bundle
	Devices      int
	Generations  int
	Receipts     int
	Blocks       int
	RevokeTarget string
	RevokeGen    string
	RevokeGroup  string
}

var bigGroups = []string{"hall", "finance", "lab"}

// BigBundle builds a deterministic large synthetic fleet: every generation
// carries a full change -> checkpoint -> rollback -> republish chain for the
// three controls with complete export blocks; some devices are reinstalled
// under the same name (second generation) and some generations migrate
// groups. No randomness is used, so counts are stable and auditable.
func BigBundle(deviceCount int) BigResult {
	b := &model.Bundle{Meta: model.Meta{
		Name:        "big-synthetic-fleet",
		Description: "deterministic large fixture for incremental recompute counts",
	}}

	for _, g := range bigGroups {
		b.Baselines = append(b.Baselines,
			model.BaselineDoc{
				ID: "bl-" + g + "-v1", Tier: "group", Group: g, Revision: "v1", Scope: "terminal",
				Requirements: []model.Req{
					{Control: model.ControlDiskEncryption, Item: "encryption_enabled", Op: "eq", Value: true},
					{Control: model.ControlAppControl, Item: "policy_enforced", Op: "eq", Value: true},
					{Control: model.ControlAudit, Item: "enabled", Op: "eq", Value: true},
				},
			},
			model.BaselineDoc{
				ID: "bl-" + g + "-v2", Tier: "group", Group: g, Revision: "v2", Scope: "terminal",
				Requirements: []model.Req{
					{Control: model.ControlDiskEncryption, Item: "encryption_enabled", Op: "eq", Value: true},
					{Control: model.ControlDiskEncryption, Item: "cipher", Op: "eq", Value: "AES-256"},
					{Control: model.ControlAppControl, Item: "policy_enforced", Op: "eq", Value: true},
					{Control: model.ControlAppControl, Item: "mode", Op: "eq", Value: "enforce"},
					{Control: model.ControlAudit, Item: "enabled", Op: "eq", Value: true},
					{Control: model.ControlAudit, Item: "log_level", Op: "eq", Value: "full"},
				},
			},
		)
		b.BaselineInitial = append(b.BaselineInitial, model.Activation{Tier: "group", Group: g, Revision: "v1"})
		b.Receipts = append(b.Receipts, model.Receipt{
			ID: "SW-" + upper(g), Kind: "baseline_switch",
			Activations: []model.Activation{{Tier: "group", Group: g, Revision: "v2"}},
			Note:        "atomic group baseline switch v1 -> v2",
		})
	}

	ctrls := []string{model.ControlDiskEncryption, model.ControlAppControl, model.ControlAudit}
	genCount := 0
	revokeTarget := ""
	revokeGen := ""
	revokeGroup := ""

	for i := 0; i < deviceCount; i++ {
		name := fmt.Sprintf("BIG-%04d", i)
		group := bigGroups[i%len(bigGroups)]
		dev := model.Device{Name: name, Scope: "terminal", Group: group}

		// Generation 1 (original install).
		g1 := model.Generation{Seq: 1, ID: name + "#g1", InstallID: fmt.Sprintf("inst-%04d-g1", i), Group: group, Scope: "terminal"}
		migrated := i%7 == 3
		oldGroup := group
		newGroup := group
		if migrated {
			oldGroup = "hall"
			newGroup = "finance"
			g1.Group = "finance"
			g1.GroupHistory = []model.GroupSpan{{Group: "hall"}, {Group: "finance", SinceReceipt: "MOVE-" + name + "-g1"}}
		}
		dev.Generations = append(dev.Generations, g1)
		genCount++

		if migrated {
			b.Receipts = append(b.Receipts, model.Receipt{
				ID: "MOVE-" + name + "-g1", Kind: "group_move", Gen: g1.ID, ToGroup: "finance",
				Group: "hall", Note: "group migration hall -> finance",
			})
		}
		addChain(b, name+"-g1", g1.ID, newGroup, oldGroup, ctrls, migrated)
		if i == 7 {
			revokeTarget = "CP-" + name + "-g1"
			revokeGen = g1.ID
			revokeGroup = newGroup
		}

		// Same hostname, reinstalled later: a distinct generation.
		if i%10 == 9 {
			g2 := model.Generation{Seq: 2, ID: name + "#g2", InstallID: fmt.Sprintf("inst-%04d-g2", i), Group: group, Scope: "terminal"}
			dev.Generations = append(dev.Generations, g2)
			genCount++
			addChain(b, name+"-g2", g2.ID, group, group, ctrls, false)
		}
		b.Devices = append(b.Devices, dev)
	}

	return BigResult{
		Bundle:       b,
		Devices:      deviceCount,
		Generations:  genCount,
		Receipts:     len(b.Receipts),
		Blocks:       len(b.Blocks),
		RevokeTarget: revokeTarget,
		RevokeGen:    revokeGen,
		RevokeGroup:  revokeGroup,
	}
}

// addChain appends the four-receipt lifecycle chain and nine state blocks for
// one generation. group is the group whose v2 baseline governs the change and
// republish; oldGroup is the group whose v1 checkpoint/rollback state is used.
func addChain(b *model.Bundle, tag, genID, group, oldGroup string, ctrls []string, migrated bool) {
	swID := "SW-" + upper(group)
	chgID := "CHG-" + tag
	cpID := "CP-" + tag
	rbID := "RB-" + tag
	rpID := "RP-" + tag

	chgDeps := []string{swID}
	if migrated {
		// tag is "<device-name>-g1"; the move receipt is "MOVE-<tag>".
		chgDeps = append(chgDeps, "MOVE-"+tag)
	}
	b.Receipts = append(b.Receipts,
		model.Receipt{
			ID: chgID, Kind: "change", Gen: genID, Controls: ctrls, Group: group,
			DependsOn: chgDeps, BaselineRefs: []string{"bl-" + group + "-v2"},
			ControlVersion: "policy-v2",
		},
		model.Receipt{
			ID: cpID, Kind: "checkpoint", Gen: genID, Controls: ctrls, Group: oldGroup,
			DependsOn: []string{chgID}, BaselineRefs: []string{"bl-" + oldGroup + "-v1"},
			ControlVersion: "policy-v1",
		},
		model.Receipt{
			ID: rbID, Kind: "rollback", Gen: genID, Controls: ctrls, Group: oldGroup,
			DependsOn: []string{cpID}, SourceCheckpoint: cpID,
			BaselineRefs: []string{"bl-" + oldGroup + "-v1"},
		},
		model.Receipt{
			ID: rpID, Kind: "republish", Gen: genID, Controls: ctrls, Group: group,
			DependsOn: []string{rbID}, BaselineRefs: []string{"bl-" + group + "-v2"},
			ControlVersion: "policy-v2",
		},
	)

	for _, c := range ctrls {
		// Post-change / post-republish state under the v2 baseline.
		b.Blocks = append(b.Blocks,
			model.Block{
				ID: "B-" + tag + "-" + c + "-CHG", Export: exportOf(c), Gen: genID, Control: c,
				Group: group, ControlVersion: cvOf(c, "v2"), AttachedReceipt: chgID,
				Items: v2Items(c),
			},
			model.Block{
				ID: "B-" + tag + "-" + c + "-CP", Export: exportOf(c), Gen: genID, Control: c,
				Group: oldGroup, ControlVersion: cvOf(c, "v1"), AttachedReceipt: cpID,
				Items: v1Items(c),
			},
			model.Block{
				ID: "B-" + tag + "-" + c + "-RP", Export: exportOf(c), Gen: genID, Control: c,
				Group: group, ControlVersion: cvOf(c, "v2"), AttachedReceipt: rpID,
				Items: v2Items(c),
			},
		)
	}
}

func v1Items(c string) map[string]any {
	switch c {
	case model.ControlDiskEncryption:
		return map[string]any{"encryption_enabled": true}
	case model.ControlAppControl:
		return map[string]any{"policy_enforced": true}
	default:
		return map[string]any{"enabled": true}
	}
}

func v2Items(c string) map[string]any {
	switch c {
	case model.ControlDiskEncryption:
		return map[string]any{"encryption_enabled": true, "cipher": "AES-256"}
	case model.ControlAppControl:
		return map[string]any{"policy_enforced": true, "mode": "enforce"}
	default:
		return map[string]any{"enabled": true, "log_level": "full"}
	}
}

func exportOf(c string) string {
	switch c {
	case model.ControlDiskEncryption:
		return "disk_encryption"
	case model.ControlAppControl:
		return "app_control"
	default:
		return "audit"
	}
}

func cvOf(c, rev string) string {
	prefix := map[string]string{
		model.ControlDiskEncryption: "de",
		model.ControlAppControl:     "ac",
		model.ControlAudit:          "au",
	}[c]
	return prefix + "-" + rev
}

func upper(s string) string {
	if s == "" {
		return s
	}
	out := make([]byte, len(s))
	for i := range s {
		ch := s[i]
		if ch >= 'a' && ch <= 'z' {
			ch -= 32
		}
		out[i] = ch
	}
	return string(out)
}
