package operator_test

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/k8s"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/consts"
	"github.com/VictoriaMetrics/end-to-end-tests/pkg/install"
)

const (
	scaleLabel  = "e2e.victoriametrics.com/scale-target"
	baselineCPU = "50m"
	scaledCPU   = "250m"

	hpaScaleTimeout = 90 * time.Second
	// VPA must collect metrics, evict the old pod, and wait for its replacement.
	vpaScaleTimeout = 2 * time.Minute
)

type scaleCase struct {
	fixture    string
	minVersion string
	targets    []string // Paths relative to spec; "" targets spec itself.
}

func scaleFixture(fixture, minVersion string, targets ...string) scaleCase {
	if len(targets) == 0 {
		targets = []string{""}
	}
	return scaleCase{fixture: fixture, minVersion: minVersion, targets: targets}
}

const (
	vmClusterFixture = "vmcluster.yaml"
	vlClusterFixture = "vlcluster-cleanup.yaml"
	vtClusterFixture = "vtcluster-cleanup.yaml"
	estimatorFixture = "vmestimator-autoscaling.yaml"
	anomalyFixture   = "vmanomaly-autoscaling.yaml"
	clusterBalancer  = "requestsLoadBalancer.spec"
)

var _ = Describe("operator autoscaling", func() {
	DescribeTable("HPA increases Ready replicas", func(ctx SpecContext, test scaleCase) {
		cr, client, _ := startScaleCase(ctx, test)

		if cr.GetKind() == "VMDistributed" {
			// VMDistributed preserves the generated agent's shard count, initially zero.
			k8s.RunKubectlContext(t, ctx, kubeWatched, "scale", "vmagent", "autoscaling-zone-agent", "--replicas=1")
		}

		By("enabling HPA on the custom resource")
		setAutoscaler(ctx, cr, test.targets, "hpa", func(int) map[string]any {
			// A fixed minimum exercises the HPA controller without a CPU load generator.
			return map[string]any{"minReplicas": int64(2), "maxReplicas": int64(2)}
		})

		Eventually(ctx, func(g Gomega) {
			hpas, err := client.AutoscalingV2().HorizontalPodAutoscalers(resources.TestNamespace).List(ctx, metav1.ListOptions{})
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(hpas.Items).To(HaveLen(len(test.targets)))
			for _, hpa := range hpas.Items {
				g.Expect(hpa.Status.LastScaleTime).NotTo(BeNil(), hpa.Name)
				g.Expect(hpa.Status.DesiredReplicas).To(Equal(int32(2)), hpa.Name)
			}
			for i, target := range test.targets {
				checkScalePods(ctx, g, client, i, 2, target)
			}
		}, hpaScaleTimeout, consts.PollingInterval).Should(Succeed(),
			"HPA did not scale %s/%s to two Ready pods per target", cr.GetKind(), cr.GetName())
	},
		Entry("VMAgent", scaleFixture("vmagent.yaml", "0.69.0")),
		Entry("VMAuth", scaleFixture("vmauth.yaml", "")),
		Entry("VMCluster", scaleFixture(vmClusterFixture, "", "vminsert", "vmselect", "vmstorage")),
		Entry("VLCluster", scaleFixture(vlClusterFixture, "", "vlinsert", "vlselect", "vlstorage")),
		Entry("VTCluster", scaleFixture(vtClusterFixture, "", "insert", "select", "storage")),
		Entry("VMCluster request load balancer", scaleFixture(vmClusterFixture, "0.75.0-rc1", clusterBalancer)),
		Entry("VLCluster request load balancer", scaleFixture(vlClusterFixture, "0.75.0-rc1", clusterBalancer)),
		Entry("VTCluster request load balancer", scaleFixture(vtClusterFixture, "0.75.0-rc1", clusterBalancer)),
		Entry("VMDistributed zone agent", scaleFixture("vmdistributed-autoscaling.yaml", "0.75.0-rc1", "zoneCommon.vmagent.spec")),
		Entry("VMEstimator select", scaleFixture(estimatorFixture, "0.76.0", "select")),
	)

	Context("VPA", Ordered, ContinueOnFailure, func() {
		BeforeAll(func(ctx SpecContext) {
			installVPACtrl(ctx)
		})

		DescribeTable("changes CPU requests on replacement Ready pods", func(ctx SpecContext, test scaleCase) {
			cr, client, baseline := startScaleCase(ctx, test)
			containers := make([]string, len(baseline))
			cpu := resource.MustParse(baselineCPU)
			for i, pod := range baseline {
				for _, c := range pod.Spec.Containers {
					if c.Resources.Requests.Cpu().Equal(cpu) {
						containers[i] = c.Name
						break
					}
				}
				Expect(containers[i]).NotTo(BeEmpty(), "no container with %s CPU request in %s", cpu.String(), pod.Name)
			}

			By("enabling VPA on the custom resource")
			setAutoscaler(ctx, cr, test.targets, "vpa", func(i int) map[string]any {
				// Pin the recommendation to a value distinct from the original pod request.
				return map[string]any{
					"updatePolicy": map[string]any{"updateMode": "Recreate", "minReplicas": int64(1)},
					"resourcePolicy": map[string]any{"containerPolicies": []any{map[string]any{
						"containerName":       containers[i],
						"controlledResources": []any{"cpu"},
						"controlledValues":    "RequestsOnly",
						"minAllowed":          map[string]any{"cpu": scaledCPU},
						"maxAllowed":          map[string]any{"cpu": scaledCPU},
					}}},
				}
			})

			wantCPU := resource.MustParse(scaledCPU)
			Eventually(ctx, func(g Gomega) {
				for i, target := range test.targets {
					pod := checkScalePods(ctx, g, client, i, 1, target)[0]
					g.Expect(pod.UID).NotTo(Equal(baseline[i].UID), pod.Name)
					g.Expect(pod.Annotations["vpaUpdates"]).To(ContainSubstring(containers[i]), pod.Name)
					g.Expect(pod.Spec.Containers).To(ContainElement(HaveField("Name", containers[i])), pod.Name)
					for _, c := range pod.Spec.Containers {
						if c.Name == containers[i] {
							g.Expect(c.Resources.Requests.Cpu().Equal(wantCPU)).To(BeTrue(),
								"%s/%s: expected %s CPU, got %s", pod.Name, c.Name, scaledCPU, c.Resources.Requests.Cpu())
							break
						}
					}
				}
			}, vpaScaleTimeout, consts.PollingInterval).Should(Succeed(),
				"VPA did not replace and resize Ready pods for %s/%s", cr.GetKind(), cr.GetName())
		},
			Entry("VMAgent", scaleFixture("vmagent.yaml", "0.73.0")),
			Entry("VMAlert", scaleFixture("vmalert-cleanup.yaml", "0.73.0")),
			Entry("VMAlertmanager", scaleFixture("vmalertmanager-cleanup.yaml", "0.73.0")),
			Entry("VMAnomaly", scaleFixture(anomalyFixture, "0.76.0")),
			Entry("VMAuth", scaleFixture("vmauth.yaml", "")),
			Entry("VMCluster", scaleFixture(vmClusterFixture, "", "vminsert", "vmselect", "vmstorage")),
			Entry("VMEstimator", scaleFixture(estimatorFixture, "0.76.0", "select", "storage")),
			Entry("VMSingle", scaleFixture("vmsingle-cleanup.yaml", "0.73.0")),
			Entry("VLAgent", scaleFixture("vlagent-statefulset-cleanup.yaml", "0.73.0")),
			Entry("VLCluster", scaleFixture(vlClusterFixture, "", "vlinsert", "vlselect", "vlstorage")),
			Entry("VLDistributed zone agent", scaleFixture("vldistributed-autoscaling.yaml", "0.75.0-rc1", "zoneCommon.vlagent.spec")),
			Entry("VLSingle", scaleFixture("vlsingle-cleanup.yaml", "0.73.0")),
			Entry("VTAgent", scaleFixture("vtagent-autoscaling.yaml", "0.75.0-rc0")),
			Entry("VTCluster", scaleFixture(vtClusterFixture, "", "insert", "select", "storage")),
			Entry("VTSingle", scaleFixture("vtsingle-cleanup.yaml", "0.73.0")),
		)
	})
})

func startScaleCase(ctx SpecContext, test scaleCase) (*unstructured.Unstructured, kubernetes.Interface, []corev1.Pod) {
	if v, err := semver.NewVersion(consts.OperatorImageTag()); err == nil && test.minVersion != "" {
		if v.LessThan(semver.MustParse(test.minVersion)) {
			Skip(fmt.Sprintf("%s requires operator %s", test.fixture, test.minVersion))
		}
	}
	if test.fixture == anomalyFixture && consts.LicenseFile() == "" {
		Skip("VMAnomaly requires --license-file")
	}

	By("starting with one Ready pod per scaling target")
	cr := &unstructured.Unstructured{}
	require.NoError(t, yaml.Unmarshal([]byte(mustReadOperatorManifest(test.fixture)), &cr.Object))
	// Cleanup fixtures contain autoscalers and policies unrelated to this test.
	for _, path := range []string{"", "vlinsert", "vlselect", "vlstorage", "insert", "select", "storage", "vminsert", "vmselect", "vmstorage"} {
		for _, field := range []string{"hpa", "vpa", "podDisruptionBudget", "networkPolicy", "ingress", "httpRoute"} {
			unstructured.RemoveNestedField(cr.Object, scalePath(path, field)...)
		}
	}
	for i, path := range test.targets {
		if path == clusterBalancer {
			require.NoError(t, unstructured.SetNestedField(cr.Object, true, "spec", "requestsLoadBalancer", "enabled"))
			require.NoError(t, unstructured.SetNestedField(cr.Object, int64(1), scalePath(path, "replicaCount")...))
		}
		require.NoError(t, unstructured.SetNestedField(cr.Object, strconv.Itoa(i), scalePath(path, "podMetadata", "labels", scaleLabel)...))
		require.NoError(t, unstructured.SetNestedField(cr.Object, baselineCPU, scalePath(path, "resources", "requests", "cpu")...))
	}
	prepareScaleFixture(ctx, cr)
	data, err := json.Marshal(cr)
	require.NoError(t, err)
	install.KubectlApplyFromStringWithRetry(ctx, t, kubeWatched, string(data))

	client, err := k8s.GetKubernetesClientFromOptionsE(t, kubeWatched)
	require.NoError(t, err)
	baseline := make([]corev1.Pod, len(test.targets))
	Eventually(ctx, func(g Gomega) {
		for i, target := range test.targets {
			baseline[i] = checkScalePods(ctx, g, client, i, 1, target)[0]
		}
	}, consts.ResourceWaitTimeout, consts.PollingInterval).Should(Succeed(),
		"baseline pods did not become Ready for %s/%s", cr.GetKind(), cr.GetName())
	return cr, client, baseline
}

func scalePath(target string, fields ...string) []string {
	path := []string{"spec"}
	if target != "" {
		path = append(path, strings.Split(target, ".")...)
	}
	return append(path, fields...)
}

func setAutoscaler(ctx SpecContext, cr *unstructured.Unstructured, targets []string, field string, spec func(int) map[string]any) {
	patch := map[string]any{}
	for i, target := range targets {
		require.NoError(t, unstructured.SetNestedMap(patch, spec(i), scalePath(target, field)...))
	}
	data, err := json.Marshal(patch)
	require.NoError(t, err)
	k8s.RunKubectlContext(t, ctx, kubeWatched, "patch", strings.ToLower(cr.GetKind()), cr.GetName(), "--type=merge", "-p", string(data))
}

func checkScalePods(ctx SpecContext, g Gomega, client kubernetes.Interface, i, count int, target string) []corev1.Pod {
	pods, err := client.CoreV1().Pods(resources.TestNamespace).List(ctx, metav1.ListOptions{
		LabelSelector: scaleLabel + "=" + strconv.Itoa(i),
	})
	g.Expect(err).NotTo(HaveOccurred())
	var active []corev1.Pod
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp == nil {
			active = append(active, pod)
		}
	}
	g.Expect(active).To(HaveLen(count), "scaling target %q", target)
	for _, pod := range active {
		g.Expect(pod.Status.Conditions).To(ContainElement(And(
			HaveField("Type", corev1.PodReady),
			HaveField("Status", corev1.ConditionTrue),
		)), pod.Name)
	}
	return active
}

func prepareScaleFixture(ctx SpecContext, cr *unstructured.Unstructured) {
	switch cr.GetKind() {
	case "VMAgent":
		// The HPA sees shardCount through /scale and treats zero as disabled.
		require.NoError(t, unstructured.SetNestedField(cr.Object, int64(1), "spec", "shardCount"))
	case "VMAnomaly":
		secret, err := consts.PrepareLicenseSecret(resources.TestNamespace)
		require.NoError(t, err)
		install.KubectlApplyFromStringWithRetry(ctx, t, kubeWatched, secret)
		require.NoError(t, unstructured.SetNestedStringMap(cr.Object, map[string]string{
			"name": consts.LicenseSecretName,
			"key":  consts.LicenseSecretKey,
		}, "spec", "license", "keyRef"))
	case "VMEstimator":
		k8s.RunKubectlContext(t, ctx, kubeWatched, "create", "configmap", "estimator-streams",
			"--from-literal=streams.yaml=streams: [{interval: '15m', group_by: ['__name__']}]")
	}
}

func installVPACtrl(ctx SpecContext) {
	const release = "operator-e2e-vpa"
	version := consts.VPAChartVersion()
	require.NotEmpty(t, version, "set -vpa-chart-version or VPA_CHART_VERSION")
	opts := &helm.Options{
		KubectlOptions: k8s.NewKubectlOptions("", "", "kube-system"),
		SetValues: map[string]string{
			"recommender.extraArgs.recommender-interval": "5s",
			"updater.extraArgs.updater-interval":         "5s",
		},
		ExtraArgs: map[string][]string{"upgrade": {
			"--repo", "https://charts.fairwinds.com/stable", "--version", version,
			"--skip-crds", "--wait", "--timeout", consts.VMClusterWaitTimeout.String(),
		}},
	}
	if consts.EnvK8SDistro() == "kind" {
		// kind has no built-in metrics server; kubelet serving certs are self-signed.
		apiService, err := k8s.RunKubectlAndGetOutputContextE(t, ctx, opts.KubectlOptions,
			"get", "apiservice", "v1beta1.metrics.k8s.io", "--ignore-not-found", "-o", "name")
		require.NoError(t, err)
		if apiService == "" {
			opts.SetValues["metrics-server.enabled"] = "true"
			opts.SetValues["metrics-server.args[0]"] = "--kubelet-insecure-tls"
		}
	}
	DeferCleanup(func() {
		require.NoError(t, helm.DeleteE(t, opts, release, true))
	})
	require.NoError(t, helm.UpgradeE(t, opts, "vpa", release))
}
