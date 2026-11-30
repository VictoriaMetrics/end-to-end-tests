package install

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/gruntwork-io/terratest/modules/k8s"
	"github.com/gruntwork-io/terratest/modules/logger"
	terratesting "github.com/gruntwork-io/terratest/modules/testing"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func releaseOperatorRole(data, name string) (*rbacv1.ClusterRole, error) {
	decoder := json.NewDecoder(strings.NewReader(data))
	for {
		var role rbacv1.ClusterRole
		if err := decoder.Decode(&role); err != nil {
			if err == io.EOF {
				return nil, fmt.Errorf("operator ClusterRole missing from release")
			}
			return nil, err
		}
		if role.Kind == "ClusterRole" && role.Name == "vm-operator" {
			role.Name = name
			return &role, nil
		}
	}
}

func operatorReleaseBinding(release, namespace, serviceAccount string) rbacv1.ClusterRoleBinding {
	name := namespace + "-" + release + "-release-operator"
	return rbacv1.ClusterRoleBinding{
		TypeMeta:   metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "ClusterRoleBinding"},
		ObjectMeta: metav1.ObjectMeta{Name: name},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: namespace, Name: serviceAccount}},
	}
}

func operatorServiceAccount(values map[string]string, release string) string {
	const key = "victoria-metrics-operator.serviceAccount.name"
	if values[key] == "" {
		values[key] = release
	}
	return values[key]
}

// installOperatorRole adds release-matched permissions without Helm owning the role.
func installOperatorRole(ctx context.Context, t terratesting.TestingT, kubeOpts *k8s.KubectlOptions, tag, release, namespace, serviceAccount string) {
	if _, err := operatorCRDsURL(tag); err != nil {
		t.Fatalf("cannot install operator role: %v", err)
		return
	}
	url := fmt.Sprintf("https://github.com/VictoriaMetrics/operator/releases/download/%s/install-no-webhook.yaml", tag)
	opts := k8s.NewKubectlOptions("", "", "")
	opts.Logger = logger.Discard
	data, err := k8s.RunKubectlAndGetOutputContextE(t, ctx, opts, "create", "--dry-run=client", "-f", url, "-o", "json")
	if err != nil {
		t.Fatalf("cannot read operator role from %s: %v", url, err)
		return
	}
	binding := operatorReleaseBinding(release, namespace, serviceAccount)
	role, err := releaseOperatorRole(data, binding.RoleRef.Name)
	if err != nil {
		t.Fatalf("cannot extract operator role from %s: %v", url, err)
		return
	}
	for _, obj := range []any{role, binding} {
		data, err := json.Marshal(obj)
		if err != nil {
			t.Fatalf("cannot marshal operator RBAC: %v", err)
			return
		}
		KubectlApplyFromStringWithRetry(ctx, t, kubeOpts, string(data))
	}
}
