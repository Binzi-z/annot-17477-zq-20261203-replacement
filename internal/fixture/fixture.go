// Package fixture embeds the synthetic small scenarios and the demo batch
// bundle, and generates the deterministic large fixture used for the
// incremental-recompute scale report.
package fixture

import (
	"embed"
	"sort"

	"example.com/feedback/task-17477/internal/load"
	"example.com/feedback/task-17477/internal/model"
)

//go:embed testdata/scenarios/*.json
var scenarioFS embed.FS

//go:embed testdata/batch/bundle.json
var batchBundleBytes []byte

// ScenarioFS exposes the embedded scenario files (for the verify command).
func ScenarioFS() embed.FS { return scenarioFS }

// ScenarioNames returns the embedded scenario file names sorted.
func ScenarioNames() []string {
	entries, err := scenarioFS.ReadDir("testdata/scenarios")
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// LoadScenario parses and normalizes one embedded scenario by file name.
func LoadScenario(name string) (*model.Bundle, []model.Finding, error) {
	data, err := scenarioFS.ReadFile("testdata/scenarios/" + name)
	if err != nil {
		return nil, nil, err
	}
	return load.ParseBundle(data)
}

// BatchBundle parses the embedded demo batch bundle.
func BatchBundle() (*model.Bundle, []model.Finding, error) {
	return load.ParseBundle(batchBundleBytes)
}
