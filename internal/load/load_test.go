package load_test

import (
	"os"
	"path/filepath"
	"testing"

	"example.com/feedback/task-17477/internal/load"
	"example.com/feedback/task-17477/internal/model"
)

// TestLoadDirectoryAssembly verifies the split-file directory input mode and
// normalization of compact generation references plus exports/ files.
func TestLoadDirectoryAssembly(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("devices.json", `[
	  {"name":"D1","group":"hall","generation":1}
	]`)
	mustWrite("baseline.json", `{"group":"hall","revision":"v1","required":["disk_encryption","audit"]}`)
	mustWrite("receipts.json", `[
	  {"id":"R1","deviceGeneration":1,"control":"disk_encryption","enabled":true}
	]`)
	mustWrite("revocations.json", `[{"receipt_id":"NOPE","reason":"x"}]`)
	if err := os.MkdirAll(filepath.Join(dir, "exports"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(filepath.Join("exports", "audit.json"), `[
	  {"id":"B-AU-1","deviceGeneration":1,"control":"audit","items":{"enabled":true}}
	]`)

	b, findings, err := load.LoadPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b == nil {
		t.Fatal("nil bundle")
	}
	if len(b.Baselines) != 1 || b.Baselines[0].ID != "bl-hall-v1" {
		t.Fatalf("compact baseline not expanded: %+v", b.Baselines)
	}
	if len(b.Devices) != 1 || b.Devices[0].Name != "D1" {
		t.Fatalf("devices = %+v", b.Devices)
	}
	r := b.ReceiptByID("R1")
	if r == nil || r.Gen != "D1#g1" || r.Kind != "change" {
		t.Fatalf("receipt normalized wrong: %+v", r)
	}
	if r.State["enabled"] != true {
		t.Errorf("compact enabled not lifted to claim state: %v", r.State)
	}
	var auditBlock *model.Block
	for i := range b.Blocks {
		if b.Blocks[i].ID == "B-AU-1" {
			auditBlock = &b.Blocks[i]
		}
	}
	if auditBlock == nil {
		t.Fatalf("exports/audit.json rows not flattened; blocks=%+v", b.Blocks)
	}
	if auditBlock.Gen != "D1#g1" || auditBlock.Export != "audit" {
		t.Errorf("audit block normalized wrong: %+v", auditBlock)
	}
	// Revocation of an unknown receipt is a warning finding, not a hard error.
	saw := false
	for _, f := range findings {
		if f.Code == "revocation_unknown_receipt" {
			saw = true
		}
	}
	if !saw {
		t.Errorf("expected revocation_unknown_receipt finding; findings=%+v", findings)
	}

	// A single bundle file path is accepted too.
	bundlePath := filepath.Join(dir, "bundle.json")
	mustWrite("bundle.json", `{"devices":[],"receipts":[]}`)
	b2, _, err := load.LoadPath(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	if b2 == nil || len(b2.Receipts) != 0 {
		t.Fatalf("bundle file load failed: %+v", b2)
	}
}

func TestParseBundleBadJSON(t *testing.T) {
	if _, _, err := load.ParseBundle([]byte("{not json")); err == nil {
		t.Fatal("expected decode error")
	}
}
