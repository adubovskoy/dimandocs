package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "dimandocs.json")
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

func TestGraphConfigDefaults(t *testing.T) {
	// "graph" block omitted entirely -> graph enabled with default tuning.
	cfg := writeTempConfig(t, `{"directories":[],"port":"8090","title":"t"}`)
	a := NewApp()
	if err := a.LoadConfig(cfg); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !a.Config.Graph.Enabled {
		t.Errorf("Graph.Enabled = false, want true (default)")
	}
	if a.Config.Graph.SimilarityThreshold != 0.35 {
		t.Errorf("SimilarityThreshold = %v, want 0.35", a.Config.Graph.SimilarityThreshold)
	}
	if a.Config.Graph.MaxEdgesPerNode != 5 {
		t.Errorf("MaxEdgesPerNode = %d, want 5", a.Config.Graph.MaxEdgesPerNode)
	}
}

func TestGraphConfigExplicitOverride(t *testing.T) {
	cfg := writeTempConfig(t, `{"directories":[],"port":"8090","title":"t","graph":{"enabled":false,"similarity_threshold":0.9}}`)
	a := NewApp()
	if err := a.LoadConfig(cfg); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if a.Config.Graph.Enabled {
		t.Errorf("Graph.Enabled = true, want false (explicit override)")
	}
	if a.Config.Graph.SimilarityThreshold != 0.9 {
		t.Errorf("SimilarityThreshold = %v, want 0.9", a.Config.Graph.SimilarityThreshold)
	}
	// MaxEdgesPerNode omitted in JSON -> keeps pre-set default.
	if a.Config.Graph.MaxEdgesPerNode != 5 {
		t.Errorf("MaxEdgesPerNode = %d, want 5 (default kept)", a.Config.Graph.MaxEdgesPerNode)
	}
}
