package install

import (
	"context"
	"os/exec"
	"time"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/helpers"
)

const helmDiagnosticsTimeout = 30 * time.Second

func diagnoseHelmFailure(namespace string) {
	ctx, cancel := context.WithTimeout(context.Background(), helmDiagnosticsTimeout)
	defer cancel()

	err := collectHelmDiagnostics(ctx, namespace, func(ctx context.Context, args ...string) error {
		helpers.Logf("Helm failure diagnostics: kubectl %v", args)
		output, err := exec.CommandContext(ctx, "kubectl", args...).CombinedOutput()
		helpers.Logf("%s", output)
		if err != nil {
			helpers.Logf("Helm failure diagnostics command failed: %v", err)
		}
		return err
	})
	if err != nil {
		helpers.Logf("Helm failure diagnostics stopped: %v", err)
	}
}

func collectHelmDiagnostics(ctx context.Context, namespace string, run func(context.Context, ...string) error) error {
	commands := [][]string{
		{"get", "deployments,statefulsets,daemonsets,jobs,pods,pvc", "-o", "wide"},
		{"get", "pods", "-o", `jsonpath={range .items[*]}{.metadata.name}{"\t"}{.status}{"\n"}{end}`},
		{"get", "events", "--sort-by=.lastTimestamp"},
	}
	for _, command := range commands {
		if err := ctx.Err(); err != nil {
			return err
		}
		args := append([]string{"-n", namespace, "--request-timeout=5s"}, command...)
		_ = run(ctx, args...)
	}
	return ctx.Err()
}
