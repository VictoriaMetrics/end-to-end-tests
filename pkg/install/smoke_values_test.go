package install

import (
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestSmokeNodeExporterArgs(t *testing.T) {
	data, err := os.ReadFile("../../manifests/helm-values/smoke.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		NodeExporter struct {
			DefaultArgs []string `json:"defaultArgs"`
			ExtraArgs   []string `json:"extraArgs"`
		} `json:"prometheus-node-exporter"`
	}
	if err := yaml.Unmarshal(data, &values); err != nil {
		t.Fatal(err)
	}
	for _, arg := range values.NodeExporter.ExtraArgs {
		if strings.Contains(arg, "--collector.filesystem.ignored-") {
			t.Fatalf("deprecated filesystem flag conflicts with chart defaults: %s", arg)
		}
	}
	for _, prefix := range []string{"--collector.filesystem.mount-points-exclude=", "--collector.filesystem.fs-types-exclude="} {
		found := false
		for _, arg := range values.NodeExporter.DefaultArgs {
			found = found || strings.HasPrefix(arg, prefix)
		}
		if !found {
			t.Errorf("missing %s in defaultArgs", prefix)
		}
	}
}
