package install

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2" // nolint
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/consts"
	"github.com/VictoriaMetrics/end-to-end-tests/pkg/helpers"
	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/k8s"
	"github.com/gruntwork-io/terratest/modules/logger"
	terratesting "github.com/gruntwork-io/terratest/modules/testing"
)

var chaosNameSanitizer = regexp.MustCompile(`[^a-z0-9-]`)

const (
	httpRecoveryAnnotation    = "e2e.victoriametrics.com/reconcile-at"
	httpRecoveryNudgeInterval = time.Minute
	httpRecoveryNudgeLimit    = 3
)

type httpRecoveryNudge struct {
	attempts int
	next     time.Time
}

func (n *httpRecoveryNudge) reconcile(ctx context.Context, resource dynamic.ResourceInterface, obj *unstructured.Unstructured, now time.Time) (bool, error) {
	if obj.GetKind() != "HTTPChaos" || obj.GetDeletionTimestamp() != nil ||
		n.attempts >= httpRecoveryNudgeLimit || now.Before(n.next) ||
		!hasChaosCondition(obj, "AllInjected") || hasChaosCondition(obj, "AllRecovered") {
		return false, nil
	}
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "experiment", "desiredPhase")
	duration, _, _ := unstructured.NestedString(obj.Object, "spec", "duration")
	d, err := time.ParseDuration(duration)
	created := obj.GetCreationTimestamp()
	if phase != "Run" || err != nil || d <= 0 || created.IsZero() ||
		!now.After(created.Add(d).Add(httpRecoveryNudgeInterval)) {
		return false, nil
	}

	// Chaos Mesh 2.8.9 loses retries when its expiry update fails admission.
	// Metadata updates pass its watch predicate; requeue without changing the fault.
	// Keep creationTimestamp/spec/status intact so expiry and recovery remain controller-owned.
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{
		"resourceVersion": obj.GetResourceVersion(),
		"uid":             obj.GetUID(),
		"annotations":     map[string]string{httpRecoveryAnnotation: now.Format(time.RFC3339Nano)},
	}})
	if err != nil {
		return false, err
	}

	n.attempts++
	n.next = now.Add(httpRecoveryNudgeInterval)
	_, err = resource.Patch(ctx, obj.GetName(), types.MergePatchType, patch, metav1.PatchOptions{})
	return true, err
}

// InstallChaosMesh installs the Chaos Mesh Helm chart into the specified namespace.
//
// The function uses the provided Helm chart path and values file to perform a Helm upgrade
// (which will create the release if it doesn't exist). It also applies an additional
// manifest to install ebtables on the node and waits until the Chaos Mesh controller
// deployment becomes available.
func InstallChaosMesh(ctx context.Context, helmChart, valuesFile string, t terratesting.TestingT, namespace string, releaseName string) {
	kubeOpts := k8s.NewKubectlOptions("", "", namespace)
	helmOpts := &helm.Options{
		KubectlOptions: kubeOpts,
		ValuesFiles:    []string{valuesFile},
		ExtraArgs: map[string][]string{
			"upgrade": {"--create-namespace", "--wait", "--timeout", "10m"},
		},
	}

	By(fmt.Sprintf("Install %s chart", helmChart))
	err := helm.UpgradeE(t, helmOpts, helmChart, releaseName)
	if err != nil {
		t.Fatalf("Failed to install chart %s: %v", helmChart, err)
	}

	// Install ebtables on the node
	manifestPath := consts.ManifestsRoot() + "/chaos-mesh-operator/ebtables.yaml"
	KubectlApply(ctx, t, kubeOpts, manifestPath)

	k8s.WaitUntilDeploymentAvailableContext(t, ctx, kubeOpts, "chaos-controller-manager", consts.Retries, consts.PollingInterval)
}

// ApplyChaosScenario applies a Chaos Mesh scenario manifest without waiting for completion.
//
// The scenario manifest is loaded from the provided scenario folder and filename, then
// namespaced references and pod selectors are replaced with the namespace and cluster name.
// The manifest is applied and control returns immediately; the scenario runs autonomously
// via Chaos Mesh. Use RunChaosScenario if blocking until completion is required.
func ApplyChaosScenario(ctx context.Context, t terratesting.TestingT, namespace, clusterName, scenarioFolder, scenario string) {
	kubeOpts := k8s.NewKubectlOptions("", "", namespace)

	manifestPath := fmt.Sprintf("%s/chaos-tests/%s/%s.yaml", consts.ManifestsRoot(), scenarioFolder, scenario)
	manifestContent, err := os.ReadFile(manifestPath)
	require.NoError(t, err)

	updatedManifestContent := prepareChaosManifest(string(manifestContent), namespace, clusterName)

	resource, ok := chaosResource(updatedManifestContent)
	if !ok {
		// Workflows spawn their own chaos resources; nothing to verify here.
		KubectlApplyFromStringWithRetry(ctx, t, kubeOpts, updatedManifestContent)
		return
	}

	dynamicClient := helpers.GetDynamicClient(t, kubeOpts)
	gvr := schema.GroupVersionResource{Group: "chaos-mesh.org", Version: "v1alpha1", Resource: resource}
	for attempt := 1; ; attempt++ {
		KubectlApplyFromStringWithRetry(ctx, t, kubeOpts, updatedManifestContent)
		if waitChaosInjected(ctx, dynamicClient, gvr, namespace, scenario) {
			return
		}

		require.Less(t, attempt, consts.ChaosInjectAttempts,
			"chaos %s was not injected after %d attempts: %s", scenario, attempt, chaosFailureEvents(ctx, dynamicClient, gvr, namespace, scenario))
		logger.Default.Logf(t, "chaos %s was not injected (attempt %d), re-applying: %s",
			scenario, attempt, chaosFailureEvents(ctx, dynamicClient, gvr, namespace, scenario))
		recreateChaos(ctx, t, dynamicClient, gvr, kubeOpts, namespace, scenario)
	}
}

// chaosResource returns the Chaos Mesh resource name (e.g. "stresschaos") for the manifest kind.
// It reports false for Workflow manifests, which have no AllInjected condition.
func chaosResource(manifest string) (string, bool) {
	var obj struct {
		Kind string `json:"kind"`
	}
	if err := yaml.Unmarshal([]byte(manifest), &obj); err != nil || obj.Kind == "" || obj.Kind == "Workflow" {
		return "", false
	}
	return strings.ToLower(obj.Kind), true
}

// waitChaosInjected waits for the AllInjected condition. Chaos Mesh selects targets once,
// at creation: when a target pod moved or its node had no chaos-daemon yet, the resource
// stays "Not Injected" and silently expires without any effect.
func waitChaosInjected(ctx context.Context, client *dynamic.DynamicClient, gvr schema.GroupVersionResource, namespace, name string) bool {
	injectCtx, cancel := context.WithTimeout(ctx, consts.ChaosInjectTimeout)
	defer cancel()

	err := wait.PollUntilContextCancel(injectCtx, consts.PollingInterval, true, func(pollCtx context.Context) (bool, error) {
		obj, err := client.Resource(gvr).Namespace(namespace).Get(pollCtx, name, metav1.GetOptions{})
		if err != nil {
			return false, nil
		}
		return hasChaosCondition(obj, "AllInjected"), nil
	})
	return err == nil
}

// chaosFailureEvents returns the distinct failure messages recorded for the chaos targets.
func chaosFailureEvents(ctx context.Context, client *dynamic.DynamicClient, gvr schema.GroupVersionResource, namespace, name string) string {
	obj, err := client.Resource(gvr).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err.Error()
	}
	records, _, _ := unstructured.NestedSlice(obj.Object, "status", "experiment", "containerRecords")
	messages := map[string]struct{}{}
	for _, record := range records {
		events, _, _ := unstructured.NestedSlice(record.(map[string]any), "events")
		for _, event := range events {
			if msg, ok := event.(map[string]any)["message"].(string); ok {
				messages[msg] = struct{}{}
			}
		}
	}
	return strings.Join(slices.Sorted(maps.Keys(messages)), "; ")
}

// recreateChaos deletes the chaos resource so the next apply selects the current target pods.
func recreateChaos(ctx context.Context, t terratesting.TestingT, client *dynamic.DynamicClient, gvr schema.GroupVersionResource, kubeOpts *k8s.KubectlOptions, namespace, name string) {
	err := client.Resource(gvr).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	require.True(t, err == nil || k8serrors.IsNotFound(err), "delete chaos %s: %v", name, err)

	deleteCtx, cancel := context.WithTimeout(ctx, consts.ChaosInjectTimeout)
	defer cancel()
	err = wait.PollUntilContextCancel(deleteCtx, consts.PollingInterval, true, func(pollCtx context.Context) (bool, error) {
		_, err := client.Resource(gvr).Namespace(namespace).Get(pollCtx, name, metav1.GetOptions{})
		return k8serrors.IsNotFound(err), nil
	})
	if err != nil {
		// Chaos Mesh cannot recover pods that are gone, which blocks the finalizer.
		helpers.StripChaosFinalizers(ctx, t, kubeOpts, namespace)
	}
}

func prepareChaosManifest(manifest, namespace, clusterName string) string {
	return strings.NewReplacer(
		"- vm", fmt.Sprintf("- %s", namespace),
		"- vl", fmt.Sprintf("- %s", namespace),
		"vmstorage-vm-", fmt.Sprintf("vmstorage-%s-", clusterName),
		"vlstorage-vl-", fmt.Sprintf("vlstorage-%s-", clusterName),
	).Replace(manifest)
}

// RunChaosScenario applies a Chaos Mesh scenario manifest and waits for it to complete.
//
// The scenario manifest is loaded from the provided scenario folder and filename, then
// namespaced references inside the manifest (for example "- vm") are replaced with the
// provided namespace. After applying the modified manifest, this function waits for the
// scenario resource to reach a terminal state (using WaitForChaosScenarioToComplete).
func RunChaosScenario(ctx context.Context, t terratesting.TestingT, namespace, clusterName, scenarioFolder, scenario, chaosType string) {
	kubeOpts := k8s.NewKubectlOptions("", "", namespace)

	dynamicClient := helpers.GetDynamicClient(t, kubeOpts)

	ApplyChaosScenario(ctx, t, namespace, clusterName, scenarioFolder, scenario)

	By("Waiting for chaos scenario to complete")
	WaitForChaosScenarioToComplete(ctx, t, dynamicClient, namespace, scenario, chaosType)
}

// WaitForChaosScenarioToComplete waits for a Chaos Mesh scenario resource to reach completion.
//
// This function polls the dynamic API for the given chaos resource (identified by group/version/resource)
// and checks the resource's status for recovery or workflow completion.
// It will also handle the case where the resource is deleted. An independent timeout
// (consts.ChaosTestMaxDuration) is enforced even if ctx is cancelled; ctx.Done() triggers a graceful
// return without failing, so callers can cancel and still let the chaos scenario drain.
func WaitForChaosScenarioToComplete(ctx context.Context, t terratesting.TestingT, chaosClient *dynamic.DynamicClient, namespace, scenario, chaosType string) {
	gvr := schema.GroupVersionResource{Group: "chaos-mesh.org", Version: "v1alpha1", Resource: chaosType}

	chaosTestOverCtx, cancel := context.WithTimeout(context.Background(), consts.ChaosTestMaxDuration)
	defer cancel()

	var nudge httpRecoveryNudge
	err := wait.PollUntilContextCancel(chaosTestOverCtx, consts.PollingInterval, false, func(pollCtx context.Context) (bool, error) {
		if ctx.Err() != nil {
			return true, nil
		}
		obj, err := chaosClient.Resource(gvr).Namespace(namespace).Get(pollCtx, scenario, metav1.GetOptions{})
		if err != nil {
			if k8serrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		if chaosType != "workflows" {
			if hasChaosCondition(obj, "AllRecovered") {
				return true, nil
			}
			if chaosType == "httpchaos" {
				attempted, err := nudge.reconcile(pollCtx, chaosClient.Resource(gvr).Namespace(namespace), obj, time.Now())
				if attempted {
					logger.Default.Logf(t, "Nudged expired HTTPChaos %s reconciliation (attempt %d/%d): %v",
						scenario, nudge.attempts, httpRecoveryNudgeLimit, err)
				}
			}
			return false, nil
		}

		return hasChaosCondition(obj, "Accomplished"), nil
	})
	if err != nil && ctx.Err() == nil {
		t.Fatalf("failed waiting for chaos scenario %s: %v", scenario, err)
	}
}

func hasChaosCondition(obj *unstructured.Unstructured, conditionType string) bool {
	conditions, found, err := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if err != nil || !found {
		return false
	}
	for _, condition := range conditions {
		entry, ok := condition.(map[string]interface{})
		if ok && entry["type"] == conditionType && entry["status"] == "True" {
			return true
		}
	}
	return false
}

// PodRestarted checks both pod recreation and in-place container restart.
func PodRestarted(before, after *corev1.Pod) bool {
	if before.UID != after.UID {
		return true
	}
	for _, current := range after.Status.ContainerStatuses {
		for _, previous := range before.Status.ContainerStatuses {
			if current.Name == previous.Name && current.RestartCount > previous.RestartCount {
				return true
			}
		}
	}
	return false
}
