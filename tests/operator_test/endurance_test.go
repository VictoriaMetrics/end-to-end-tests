package operator_test

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gruntwork-io/terratest/modules/k8s"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/consts"
	"github.com/VictoriaMetrics/end-to-end-tests/pkg/install"
)

var _ = Describe("operator endurance", func() {
	It("stays running with synchronized caches for one minute", func(ctx context.Context) {
		const duration = time.Minute
		const probePort = 8081

		parameters := normalOperatorParameters()
		parameters[`extraArgs.controller\.cacheSyncTimeout`] = "30s"
		applyOperator(ctx, parameters)

		operatorOpts := k8s.NewKubectlOptions("", "", resources.OperatorNamespace)
		listPods := func() (corev1.PodList, error) {
			var pods corev1.PodList
			output, err := k8s.RunKubectlAndGetOutputE(t, operatorOpts, "get", "pods",
				"-l", operatorLabelSelectorFor(resources.OperatorApplication), "-o", "json")
			if err != nil {
				return pods, err
			}
			err = json.Unmarshal([]byte(output), &pods)
			return pods, err
		}

		// /ready confirms manager caches synchronized; chart readiness uses /health.
		check := func(g Gomega) {
			pods, err := listPods()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(pods.Items).To(HaveLen(1))
			pod := pods.Items[0]
			g.Expect(pod.Status.ContainerStatuses).NotTo(BeEmpty())
			for _, status := range pod.Status.ContainerStatuses {
				g.Expect(status.Ready).To(BeTrue(), status.Name)
				g.Expect(status.RestartCount).To(BeZero(), status.Name)
			}
			path := fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:%d/proxy/ready", resources.OperatorNamespace, pod.Name, probePort)
			output, err := k8s.RunKubectlAndGetOutputE(t, operatorOpts, "get", "--raw", path)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(output).To(ContainSubstring("ok"))
		}

		// Check that pod health endpoint responds and doesn't flip, restarting the pod
		Eventually(ctx, check, consts.ResourceWaitTimeout, consts.PollingInterval).Should(Succeed())
		Consistently(ctx, check, duration, consts.PollingInterval).Should(Succeed())
		check(Default)

		// Check that we can create VMAgent - workers are not stuck
		install.KubectlApplyFromString(ctx, t, kubeWatched, namedOperatorManifest("vmagent.yaml", "vmagent", "endurance"))
		kubeCtlEventuallyJSONPath(kubeWatched, consts.ResourceWaitTimeout, "vmagent", "endurance", "{.status.updateStatus}").Should(Equal("operational"))
	}, SpecTimeout(consts.PollingTimeout))
})
