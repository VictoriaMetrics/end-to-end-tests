package operator_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/k8s"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/common/model"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/version"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/consts"
	"github.com/VictoriaMetrics/end-to-end-tests/pkg/install"
)

var _ = Describe("Istio strict mesh mTLS", Serial, Ordered, ContinueOnFailure, Label("istio"), func() {
	BeforeAll(func(ctx context.Context) {
		clusterOpts := k8s.NewKubectlOptions("", "", "default")
		serverVersion := k8s.GetKubernetesClusterVersionWithOptionsContext(t, ctx, clusterOpts)
		kubernetesVersion, err := version.ParseGeneric(serverVersion)
		Expect(err).NotTo(HaveOccurred())
		if kubernetesVersion.LessThan(version.MustParseGeneric("1.33")) {
			Skip("Istio 1.32 requires Kubernetes 1.33 or newer")
		}

		By("Installing the shared Istio control plane")
		installIstio(ctx, clusterOpts)
	})

	BeforeEach(func(ctx context.Context) {
		By("Enabling strict mTLS in the test namespace")
		k8s.RunKubectlContext(t, ctx, kubeOpts, "label", "namespace", resources.TestNamespace, "istio-injection=enabled")
		install.KubectlApplyFromStringWithRetry(ctx, t, kubeWatched, mustReadOperatorManifest("istio-mesh-client.yaml"))
	})

	It("writes and queries a metric sample in VMCluster", func(ctx context.Context) {
		By("Reconciling VMCluster and checking the storage RPC protocol hints")
		install.KubectlApplyFromStringWithRetry(ctx, t, kubeWatched, namedOperatorManifest("vmcluster.yaml", "vmcluster", "istio"))
		install.WaitForVMClusterToBeOperational(ctx, t, kubeWatched, resources.TestNamespace, "istio", install.GetVMClient(t, kubeWatched), consts.VMClusterWaitTimeout)
		for _, port := range []string{"vminsert", "vmselect"} {
			path := fmt.Sprintf(`{.spec.ports[?(@.name==%q)].appProtocol}`, port)
			kubeCtlEventuallyJSONPath(kubeWatched, consts.ResourceWaitTimeout, "svc", "vmstorage-istio", path).Should(Equal("tcp"),
				"vmstorage must advertise %s RPC as TCP so Istio does not sniff the protocol", port)
		}

		waitForIstioClusterPods(ctx)

		By("Writing a sample through vminsert and reading it back through vmselect")
		series := fmt.Sprintf(`vmcluster_istio_probe{test_id=%q}`, uuid.NewString())
		insertURL := "http://vminsert-istio:8480" + fmt.Sprintf(consts.TenantImportPathFormat, 0)
		queryURL := "http://vmselect-istio:8481" + fmt.Sprintf(consts.TenantSelectPathFormat, 0) + "/api/v1/query"
		Eventually(func(g Gomega) {
			output, err := curlThroughIstio(ctx, "--data-binary", series+" 42\n", "--write-out", "%{http_code}", insertURL)
			g.Expect(err).NotTo(HaveOccurred(), "write response: %s", output)
			g.Expect(strings.TrimSpace(output)).To(Equal("204"))
		}, consts.ResourceWaitTimeout, consts.PollingInterval).Should(Succeed())

		Eventually(func(g Gomega) {
			output, err := curlThroughIstio(ctx, "--get", "--data-urlencode", "query="+series, "--data-urlencode", "deny_partial_response=1", queryURL)
			g.Expect(err).NotTo(HaveOccurred(), "query response: %s", output)
			var response struct {
				Status string
				Data   struct{ Result model.Vector }
			}
			g.Expect(json.Unmarshal([]byte(output), &response)).To(Succeed())
			g.Expect(response.Status).To(Equal("success"))
			g.Expect(response.Data.Result).To(HaveLen(1))
			g.Expect(response.Data.Result[0].Value).To(Equal(model.SampleValue(42)))
		}, consts.ResourceWaitTimeout, consts.PollingInterval).Should(Succeed())
	})

	It("writes and queries a log entry in VLCluster", func(ctx context.Context) {
		By("Reconciling VLCluster")
		install.KubectlApplyFromStringWithRetry(ctx, t, kubeWatched, mustReadOperatorManifest("vlcluster-istio.yaml"))
		install.WaitForVLClusterToBeOperational(ctx, t, kubeWatched, resources.TestNamespace, install.GetVMClient(t, kubeWatched), consts.VLClusterWaitTimeout)
		waitForIstioClusterPods(ctx)

		By("Writing a JSON log entry through vlinsert and reading it back through vlselect")
		const message = "Istio log probe"
		testID := uuid.NewString()
		now := time.Now().UTC()
		line := fmt.Sprintf(`{"_time":%q,"_msg":%q,"test_id":%q}`, now.Format(time.RFC3339Nano), message, testID)
		writeThroughIstio(ctx, "--header", "Content-Type: application/stream+json", "--data-binary", line+"\n",
			"http://vlinsert-istio:9481/insert/jsonline?_stream_fields=test_id")

		query := fmt.Sprintf(`{test_id=%q}`, testID)
		Eventually(func(g Gomega) {
			output, err := curlThroughIstio(ctx, "--get", "--data-urlencode", "query="+query,
				"--data-urlencode", "start="+now.Format(time.RFC3339), "http://vlselect-istio:9471/select/logsql/query?limit=1")
			g.Expect(err).NotTo(HaveOccurred(), "query response: %s", output)
			var entry map[string]string
			g.Expect(json.Unmarshal([]byte(output), &entry)).To(Succeed(), "query response: %s", output)
			g.Expect(entry).To(HaveKeyWithValue("test_id", testID))
			g.Expect(entry).To(HaveKeyWithValue("_msg", message))
		}, consts.ResourceWaitTimeout, consts.PollingInterval).Should(Succeed())
	})

	It("writes and queries a trace in VTCluster", func(ctx context.Context) {
		By("Reconciling VTCluster")
		install.KubectlApplyFromStringWithRetry(ctx, t, kubeWatched, mustReadOperatorManifest("vtcluster-istio.yaml"))
		kubeCtlEventuallyJSONPath(kubeWatched, consts.ResourceWaitTimeout, "vtcluster", "istio", "{.status.updateStatus}").Should(Equal("operational"))
		waitForIstioClusterPods(ctx)

		By("Writing an OTLP span through vtinsert and reading it back through vtselect's Jaeger API")
		const operation = "istio-trace-probe"
		traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
		spanID := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		end := time.Now()
		payload := fmt.Sprintf(`{"resourceSpans":[{
			"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"istio-e2e"}}]},
			"scopeSpans":[{"spans":[{
				"traceId":%q,"spanId":%q,"name":%q,"kind":1,
				"startTimeUnixNano":"%d","endTimeUnixNano":"%d"
			}]}]
		}]}`, traceID, spanID, operation, end.Add(-time.Millisecond).UnixNano(), end.UnixNano())
		writeThroughIstio(ctx, "--header", "Content-Type: application/json", "--data-binary", payload,
			"http://vtinsert-istio:10481/insert/opentelemetry/v1/traces")

		Eventually(func(g Gomega) {
			output, err := curlThroughIstio(ctx, "http://vtselect-istio:10471/select/jaeger/api/traces/"+traceID)
			g.Expect(err).NotTo(HaveOccurred(), "query response: %s", output)
			type span struct {
				SpanID        string
				OperationName string
			}
			var response struct {
				Data []struct {
					TraceID string
					Spans   []span
				}
			}
			g.Expect(json.Unmarshal([]byte(output), &response)).To(Succeed(), "query response: %s", output)
			g.Expect(response.Data).To(HaveLen(1), "query response: %s", output)
			g.Expect(response.Data[0].TraceID).To(Equal(traceID))
			g.Expect(response.Data[0].Spans).To(ContainElement(span{SpanID: spanID, OperationName: operation}))
		}, consts.ResourceWaitTimeout, consts.PollingInterval).Should(Succeed())
	})
})

func waitForIstioClusterPods(ctx context.Context) {
	By("Checking that the client and all cluster components have an Istio sidecar")
	selector := "app.kubernetes.io/instance=istio"
	podWaitArgs := []string{"wait", "--for=condition=Ready", "--timeout=" + consts.ResourceWaitTimeout.String()}
	k8s.RunKubectlContext(t, ctx, kubeWatched, append(podWaitArgs, "pod", "-l", selector)...)
	k8s.RunKubectlContext(t, ctx, kubeWatched, append(podWaitArgs, "pod/istio-client")...)
	pods, err := k8s.ListPodsContextE(t, ctx, kubeWatched, metav1.ListOptions{LabelSelector: selector})
	Expect(err).NotTo(HaveOccurred())
	Expect(pods).To(HaveLen(3))
	client, err := k8s.GetPodContextE(t, ctx, kubeWatched, "istio-client")
	Expect(err).NotTo(HaveOccurred())
	for _, pod := range append(pods, *client) {
		Expect(pod.Annotations).To(HaveKey("sidecar.istio.io/status"), "pod %s was not injected", pod.Name)
	}
}

func curlThroughIstio(ctx context.Context, args ...string) (string, error) {
	return k8s.RunKubectlAndGetOutputContextE(t, ctx, kubeWatched, append([]string{
		"exec", "istio-client", "-c", "curl", "--", "curl", "--silent", "--show-error", "--fail-with-body", "--max-time", fmt.Sprint(consts.HTTPClientTimeout.Seconds()),
	}, args...)...)
}

func writeThroughIstio(ctx context.Context, args ...string) {
	Eventually(func(g Gomega) {
		output, err := curlThroughIstio(ctx, args...)
		g.Expect(err).NotTo(HaveOccurred(), "write response: %s", output)
	}, consts.ResourceWaitTimeout, consts.PollingInterval).Should(Succeed())
}

func installIstio(ctx context.Context, kubeOpts *k8s.KubectlOptions) {
	const (
		namespace = "istio-system"
		chartRepo = "https://blob.istio.io/istio-release/charts"
	)
	chartVersion := os.Getenv("ISTIO_CHART_VERSION")
	Expect(chartVersion).NotTo(BeEmpty(), "set ISTIO_CHART_VERSION when running outside the Makefile")
	k8s.RunKubectlContext(t, ctx, kubeOpts, "create", "namespace", namespace)
	DeferCleanup(func(ctx context.Context) {
		k8s.RunKubectlContext(t, ctx, kubeOpts, "delete", "namespace", namespace, "--ignore-not-found", "--timeout="+consts.ResourceWaitTimeout.String())
	})
	opts := &helm.Options{KubectlOptions: k8s.NewKubectlOptions(kubeOpts.ContextName, kubeOpts.ConfigPath, namespace)}
	for _, chart := range []string{"base", "istiod"} {
		release := "istio-" + chart
		DeferCleanup(func(ctx context.Context) {
			output, err := helm.RunHelmCommandAndGetOutputContextE(t, ctx, opts, "uninstall", release, "--ignore-not-found", "--wait", "--timeout", consts.ResourceWaitTimeout.String())
			Expect(err).NotTo(HaveOccurred(), "uninstalling %s: %s", release, output)
		})
		args := []string{release, chart, "--repo", chartRepo, "--version", chartVersion, "--wait", "--timeout", consts.VMClusterWaitTimeout.String()}
		if chart == "base" {
			args = append(args, "--set", "defaultRevision=default")
		}
		output, err := helm.RunHelmCommandAndGetOutputContextE(t, ctx, opts, "install", args...)
		Expect(err).NotTo(HaveOccurred(), "installing %s: %s", release, output)
	}
	install.WaitForCRDsEstablished(ctx, t, kubeOpts, "peerauthentications.security.istio.io")
}
