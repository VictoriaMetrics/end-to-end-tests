package install

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/Masterminds/semver/v3"
	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/k8s"
	terratesting "github.com/gruntwork-io/terratest/modules/testing"

	. "github.com/onsi/ginkgo/v2" //nolint
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/helpers"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/consts"
)

// minOperatorVersionForPrometheusConverterDisable is the first operator release that registers
// reconcilers for the Prometheus-Operator CRDs (PodMonitor, ServiceMonitor, PrometheusRule, Probe,
// AlertmanagerConfig, ScrapeConfig). Older tags reject "--controller.disableReconcileFor=PodMonitor,..."
// as an unknown controller name and crash the manager on startup.
var minOperatorVersionForPrometheusConverterDisable = semver.MustParse("0.69.0")

// operatorSupportsPrometheusConverterDisable reports whether the given operator image tag supports the
// Prometheus-Operator CRD reconcilers. Notably the v0.68.x LTS series pinned via OPERATOR_LTS_VERSION
// predates this support.
func operatorSupportsPrometheusConverterDisable(tag string) bool {
	if tag == "" {
		return true // chart's own default operator image is used, which already supports it
	}
	v, err := semver.NewVersion(tag)
	if err != nil {
		return true // unrecognized tag format, don't guess
	}
	return v.Compare(minOperatorVersionForPrometheusConverterDisable) >= 0
}

var minVMAuthVersionForSSO = semver.MustParse("1.153.0")

// VMAuthSupportsSSO reports whether tag supports the "sso:" config section.
func VMAuthSupportsSSO(tag string) bool {
	if tag == "" {
		return true
	}
	v, err := semver.NewVersion(tag)
	if err != nil {
		return true
	}
	return v.Compare(minVMAuthVersionForSSO) >= 0
}

// minOperatorVersionForVMSingleVPA is the first operator release that added the "vpa" field to
// VMSingleSpec. Older tags (notably the v0.68.x LTS series pinned via OPERATOR_LTS_VERSION) silently
// drop the field, so the operator never creates a VerticalPodAutoscaler for VMSingle.
var minOperatorVersionForVMSingleVPA = semver.MustParse("0.73.0")

// OperatorSupportsVMSingleVPA reports whether the given operator image tag supports the "vpa" field
// on VMSingleSpec.
func OperatorSupportsVMSingleVPA(tag string) bool {
	if tag == "" {
		return true // chart's own default operator image is used, which already supports it
	}
	v, err := semver.NewVersion(tag)
	if err != nil {
		return true // unrecognized tag format, don't guess
	}
	return v.Compare(minOperatorVersionForVMSingleVPA) >= 0
}

// buildVMK8StackValues creates Helm set values for VM component image tags based on the configured VM version.
// It handles the logic for setting appropriate image tags for all VictoriaMetrics components,
// including the special case of adding "-cluster" suffix for cluster components when not using "latest" tag.
func buildVMK8StackValues(namespace string, overrides ...map[string]string) map[string]string {
	setValues := map[string]string{
		"vmsingle.ingress.hosts[0]":                          consts.VMSingleHost(),
		"alertmanager.ingress.enabled":                       "true",
		"alertmanager.ingress.hosts[0]":                      consts.AlertManagerHost(namespace),
		"vmagent.spec.resources.requests.cpu":                "200m",
		"vmagent.spec.resources.limits.cpu":                  "1",
		"vmagent.spec.resources.requests.memory":             "384Mi", // observed peak ~362Mi, was under request
		"vmagent.spec.resources.limits.memory":               "1Gi",
		"victoria-metrics-operator.operator.vpa_support":     "true",
		"victoria-metrics-operator.operator.gateway_support": "true",
	}
	if operatorSupportsPrometheusConverterDisable(consts.OperatorImageTag()) {
		setValues["victoria-metrics-operator.operator.disable_prometheus_converter"] = "true"
	}

	if consts.OperatorImageRegistry() != "" {
		setValues["victoria-metrics-operator.image.registry"] = consts.OperatorImageRegistry()
	}
	if consts.OperatorImageRepository() != "" {
		setValues["victoria-metrics-operator.image.repository"] = consts.OperatorImageRepository()
	}
	if consts.OperatorImageTag() != "" {
		setValues["victoria-metrics-operator.image.tag"] = consts.OperatorImageTag()
	}

	if consts.ConfigReloaderRegistry() != "" {
		setValues["victoria-metrics-operator.configReloader.image.registry"] = consts.ConfigReloaderRegistry()
	}
	if consts.ConfigReloaderRepository() != "" {
		setValues["victoria-metrics-operator.configReloader.image.repository"] = consts.ConfigReloaderRepository()
	}
	if consts.ConfigReloaderTag() != "" {
		setValues["victoria-metrics-operator.configReloader.image.tag"] = consts.ConfigReloaderTag()
	}

	envIdx := 0
	addEnv := func(name, value string) {
		if value != "" {
			setValues[fmt.Sprintf("victoria-metrics-operator.env[%d].name", envIdx)] = name
			setValues[fmt.Sprintf("victoria-metrics-operator.env[%d].value", envIdx)] = value
			envIdx++
		}
	}

	addEnv("VM_VMSINGLEDEFAULT_IMAGE", consts.VMSingleDefaultImage())
	addEnv("VM_VMSINGLEDEFAULT_VERSION", consts.VMSingleDefaultVersion())
	addEnv("VM_VMCLUSTERDEFAULT_VMSELECTDEFAULT_IMAGE", consts.VMClusterVMSelectDefaultImage())
	addEnv("VM_VMCLUSTERDEFAULT_VMSELECTDEFAULT_VERSION", consts.VMClusterVMSelectDefaultVersion())
	addEnv("VM_VMCLUSTERDEFAULT_VMSTORAGEDEFAULT_IMAGE", consts.VMClusterVMStorageDefaultImage())
	addEnv("VM_VMCLUSTERDEFAULT_VMSTORAGEDEFAULT_VERSION", consts.VMClusterVMStorageDefaultVersion())
	addEnv("VM_VMCLUSTERDEFAULT_VMINSERTDEFAULT_IMAGE", consts.VMClusterVMInsertDefaultImage())
	addEnv("VM_VMCLUSTERDEFAULT_VMINSERTDEFAULT_VERSION", consts.VMClusterVMInsertDefaultVersion())
	addEnv("VM_VMAGENTDEFAULT_IMAGE", consts.VMAgentDefaultImage())
	addEnv("VM_VMAGENTDEFAULT_VERSION", consts.VMAgentDefaultVersion())
	addEnv("VM_VMALERTDEFAULT_IMAGE", consts.VMAlertDefaultImage())
	addEnv("VM_VMALERTDEFAULT_VERSION", consts.VMAlertDefaultVersion())
	addEnv("VM_VMAUTHDEFAULT_IMAGE", consts.VMAuthDefaultImage())
	addEnv("VM_VMAUTHDEFAULT_VERSION", consts.VMAuthDefaultVersion())

	for _, values := range overrides {
		for key, value := range values {
			setValues[key] = value
		}
	}
	if consts.OperatorImageTag() != "" {
		setValues["victoria-metrics-operator.crds.enabled"] = "false"
		setValues["victoria-metrics-operator.crds.plain"] = "false"
	}
	return setValues
}

// isLocalChartPath reports whether helmChart refers to a filesystem path rather than a
// "repo/chart" shorthand.
func isLocalChartPath(helmChart string) bool {
	return strings.HasPrefix(helmChart, "/") || strings.HasPrefix(helmChart, "./") || strings.HasPrefix(helmChart, "../")
}

// InstallVMK8StackWithHelm installs or upgrades a Helm chart into the specified namespace and waits for key operator
// and component deployments to become available. The function also reads version labels from deployed resources
// and stores them in package-level consts for later use by tests.
func InstallVMK8StackWithHelm(ctx context.Context, helmChart, valuesFile string, t terratesting.TestingT, namespace string, releaseName string, overrides ...map[string]string) {
	kubeOpts := k8s.NewKubectlOptions("", "", namespace)
	if tag := consts.OperatorImageTag(); tag != "" {
		InstallOperatorCRDs(ctx, t, kubeOpts, tag)
	}
	setValues := buildVMK8StackValues(namespace, overrides...)
	if tag := consts.OperatorImageTag(); tag != "" {
		serviceAccount := operatorServiceAccount(setValues, releaseName)
		installOperatorRole(ctx, t, kubeOpts, tag, releaseName, namespace, serviceAccount)
	}

	setFiles := map[string]string{}
	if consts.LicenseFile() != "" {
		setFiles["global.license.key"] = consts.LicenseFile()
	}

	upgradeArgs := []string{"--create-namespace", "--wait", "--timeout", "10m"}
	// --version is invalid for local chart paths (Helm resolves the version from Chart.yaml instead).
	if v := consts.VMK8sStackChartVersion(); v != "" && !isLocalChartPath(helmChart) {
		upgradeArgs = append(upgradeArgs, "--version", v)
	}
	helmOpts := &helm.Options{
		KubectlOptions: kubeOpts,
		ValuesFiles:    []string{valuesFile},
		SetValues:      setValues,
		SetFiles:       setFiles,
		ExtraArgs: map[string][]string{
			"upgrade": upgradeArgs,
		},
	}

	By(fmt.Sprintf("Install %s chart", helmChart))
	err := helm.UpgradeE(t, helmOpts, helmChart, releaseName)
	if err != nil {
		diagnoseHelmFailure(namespace)
		t.Fatalf("Failed to install chart %s: %v", helmChart, err)
	}

	k8s.WaitUntilDeploymentAvailableContext(t, ctx, kubeOpts, "vmks-victoria-metrics-operator", consts.Retries, consts.PollingInterval)
	vmOperator := k8s.GetDeploymentContext(t, ctx, kubeOpts, "vmks-victoria-metrics-operator")
	operatorVersion := vmOperator.Labels["app.kubernetes.io/version"]
	if operatorVersion == "" {
		helpers.Logf("WARNING: app.kubernetes.io/version label is empty/missing on vmks-victoria-metrics-operator deployment.")
		helpers.Logf("Available labels on vmks-victoria-metrics-operator: %+v", vmOperator.Labels)

		helpers.Logf("Found operator version label: %s", operatorVersion)
	}
	consts.SetOperatorVersion(operatorVersion)

	k8s.WaitUntilDeploymentAvailableContext(t, ctx, kubeOpts, "vmagent-vmks", consts.Retries, consts.PollingInterval)
	k8s.WaitUntilDeploymentAvailableContext(t, ctx, kubeOpts, "vmalert-vmks", consts.Retries, consts.PollingInterval)
	k8s.WaitUntilDeploymentAvailableContext(t, ctx, kubeOpts, "vmsingle-vmks", consts.Retries, consts.PollingInterval)
	require.Eventually(t, func() bool {
		_, err := k8s.RunKubectlAndGetOutputContextE(t, ctx, kubeOpts, "wait", "--for=condition=Ready", "pod", "-l", "app.kubernetes.io/name=vmalertmanager", "--timeout=300s")
		return err == nil
	}, consts.ResourceWaitTimeout, consts.PollingInterval)

	// Extract VM version from VMSingle CR spec (operator-managed, no app.kubernetes.io/version label on deployment)
	vmVersion := helpers.VMVersionFromCR(t, ctx, kubeOpts, releaseName)
	helpers.Logf("Found VM version: %s", vmVersion)
	consts.SetVMVersion(vmVersion)

	helmChartVersion := vmOperator.Labels["helm.sh/chart"]
	if helmChartVersion == "" {
		helpers.Logf("WARNING: helm.sh/chart label is empty/missing on vmks-victoria-metrics-operator deployment.")
		helpers.Logf("Available labels on vmks-victoria-metrics-operator: %+v", vmOperator.Labels)

		helpers.Logf("Found helm.sh/chart label: %s", helmChartVersion)
	}
	consts.SetHelmChartVersion(helmChartVersion)

	// Setup VMNodeScrape to get cadvisor metrics
	manifestPath := consts.ManifestsRoot() + "/components/node-scrape.yaml"
	KubectlApply(ctx, t, kubeOpts, manifestPath)
}

// buildVMDistributedValues creates Helm set values for VM component image tags based on the configured VM version.
// It handles the logic for setting appropriate image tags for all VictoriaMetrics components,
// including the special case of adding "-cluster" suffix for cluster components when not using "latest" tag.
func buildVMDistributedValues(namespace string) map[string]string {
	setValues := map[string]string{
		"read.global.vmauth.spec.ingress.host":  consts.VMSelectHost(namespace),
		"write.global.vmauth.spec.ingress.host": consts.VMInsertHost(namespace),
	}

	// Set region-specific ingress hosts
	setValues["zoneTpl.read.vmauth.spec.ingress.host"] = fmt.Sprintf("vmselect-{{ (.zone).name }}.%s.nip.io", consts.IngressHost())

	zones := strings.Split(consts.DistributedZones(), ",")
	for i, zone := range zones {
		if trimmedZone := strings.TrimSpace(zone); trimmedZone != "" {
			setValues[fmt.Sprintf("availabilityZones[%d].name", i)] = trimmedZone
		}
	}

	return setValues
}

func buildVMDistributedSetFiles() map[string]string {
	setFiles := map[string]string{}
	if consts.LicenseFile() == "" {
		return setFiles
	}

	setFiles["global.license.key"] = consts.LicenseFile()
	setFiles["common.vmcluster.spec.license.key"] = consts.LicenseFile()
	setFiles["common.vmsingle.spec.license.key"] = consts.LicenseFile()
	return setFiles
}

// InstallVMDistributedWithHelm installs or upgrades a Helm chart into the specified namespace and waits for key
// component deployments to become available.
func InstallVMDistributedWithHelm(ctx context.Context, helmChart, valuesFile string, t terratesting.TestingT, namespace string, releaseName string) {
	kubeOpts := k8s.NewKubectlOptions("", "", namespace)
	setValues := buildVMDistributedValues(namespace)
	setFiles := buildVMDistributedSetFiles()

	upgradeArgsDistributed := []string{"--create-namespace", "--wait", "--timeout", "10m"}
	if v := consts.VMDistributedChartVersion(); v != "" {
		upgradeArgsDistributed = append(upgradeArgsDistributed, "--version", v)
	}
	helmOpts := &helm.Options{
		KubectlOptions: kubeOpts,
		ValuesFiles:    []string{valuesFile},
		SetValues:      setValues,
		SetFiles:       setFiles,
		ExtraArgs: map[string][]string{
			"upgrade": upgradeArgsDistributed,
		},
	}

	By(fmt.Sprintf("Install %s chart", helmChart))
	err := helm.UpgradeE(t, helmOpts, helmChart, releaseName)
	if err != nil {
		t.Fatalf("Failed to install chart %s: %v", helmChart, err)
	}

	for _, vmAuthType := range []string{"read", "write"} {
		vmAuthName := fmt.Sprintf("vmauth-vmauth-global-%s-vmks-vm-distributed", vmAuthType)
		k8s.WaitUntilDeploymentAvailableContext(t, ctx, kubeOpts, vmAuthName, consts.Retries, consts.PollingInterval)
	}

	vmclient := GetVMClient(t, kubeOpts)
	WaitForVMAgentToBeOperational(ctx, t, kubeOpts, namespace, vmclient)
	WaitForVMClusterToBeOperational(ctx, t, kubeOpts, namespace, "", vmclient, consts.VMClusterWaitTimeout)
}

const helmChartFetchRetryAttempts = 3

func retryHelmChartFetch(ctx context.Context, backoff wait.Backoff, upgrade func() error) error {
	var lastErr error
	err := wait.ExponentialBackoffWithContext(ctx, backoff, func(context.Context) (bool, error) {
		lastErr = upgrade()
		if lastErr == nil {
			return true, nil
		}
		if !strings.Contains(lastErr.Error(), "failed to fetch ") || !strings.HasSuffix(strings.TrimSpace(lastErr.Error()), ": 618") {
			return false, lastErr
		}
		return false, nil
	})
	if err == wait.ErrWaitTimeout {
		return lastErr
	}
	return err
}

// InstallVictoriaLogs installs VictoriaLogs single-node and VictoriaLogs Collector via Helm.
// The collector is configured to ship pod logs to the VictoriaLogs single instance.
func InstallVictoriaLogs(ctx context.Context, t terratesting.TestingT, namespace, releaseName, collectorReleaseName string) {
	kubeOpts := k8s.NewKubectlOptions("", "", namespace)

	// Install victoria-logs-single
	singleUpgradeArgs := []string{"--create-namespace", "--wait", "--timeout", "10m"}
	if v := consts.VLSingleChartVersion(); v != "" {
		singleUpgradeArgs = append(singleUpgradeArgs, "--version", v)
	}
	singleHelmOpts := &helm.Options{
		KubectlOptions: kubeOpts,
		ValuesFiles:    []string{consts.VictoriaLogsSingleValuesFile()},
		SetFiles:       VLSingleLicenseFiles(),
		SetValues: map[string]string{
			"server.ingress.enabled":          "true",
			"server.ingress.ingressClassName": "traefik",
			"server.ingress.hosts[0].name":    consts.VLHost(),
			"server.ingress.hosts[0].path[0]": "/",
		},
		ExtraArgs: map[string][]string{
			"upgrade": singleUpgradeArgs,
		},
	}
	if v := consts.VLVersion(); v != "" {
		singleHelmOpts.SetValues["server.image.tag"] = v
	}

	By(fmt.Sprintf("Install %s chart", consts.VictoriaLogsSingleChart))
	chartFetchBackoff := wait.Backoff{Duration: 5 * time.Second, Factor: 2, Steps: helmChartFetchRetryAttempts}
	err := retryHelmChartFetch(ctx, chartFetchBackoff, func() error {
		return helm.UpgradeE(t, singleHelmOpts, consts.VictoriaLogsSingleChart, releaseName)
	})
	if err != nil {
		t.Fatalf("Failed to install chart %s: %v", consts.VictoriaLogsSingleChart, err)
	}

	require.Eventually(t, func() bool {
		_, err := k8s.RunKubectlAndGetOutputContextE(t, ctx, kubeOpts, "wait", "--for=condition=Ready", "pod", "-l", fmt.Sprintf("app.kubernetes.io/instance=%s", releaseName), "--timeout=300s")
		return err == nil
	}, consts.ResourceWaitTimeout, consts.PollingInterval)

	// Install victoria-logs-collector pointing to the single instance
	vlSingleURL := fmt.Sprintf("http://%s", consts.GetVLSingleSvc(releaseName, namespace))
	collectorUpgradeArgs := []string{"--create-namespace", "--wait", "--timeout", "10m"}
	if v := consts.VLCollectorChartVersion(); v != "" {
		collectorUpgradeArgs = append(collectorUpgradeArgs, "--version", v)
	}
	collectorHelmOpts := &helm.Options{
		KubectlOptions: kubeOpts,
		ValuesFiles:    []string{consts.VictoriaLogsCollectorValuesFile()},
		SetValues: map[string]string{
			"remoteWrite[0].url": vlSingleURL,
		},
		ExtraArgs: map[string][]string{
			"upgrade": collectorUpgradeArgs,
		},
	}

	By(fmt.Sprintf("Install %s chart", consts.VictoriaLogsCollectorChart))
	err = retryHelmChartFetch(ctx, chartFetchBackoff, func() error {
		return helm.UpgradeE(t, collectorHelmOpts, consts.VictoriaLogsCollectorChart, collectorReleaseName)
	})
	if err != nil {
		t.Fatalf("Failed to install chart %s: %v", consts.VictoriaLogsCollectorChart, err)
	}
}

// InstallOverwatch configures VMAgent to forward data to the monitoring VMSingle instance
// and reconfigures VMAlert to use it as datasource.
//
// The monitoring VMSingle is deployed as part of the k8s-stack Helm release (vmks) in vmAgentNamespace.
// This function does not install a separate overwatch VMSingle.
func InstallOverwatch(ctx context.Context, t terratesting.TestingT, namespace, vmAgentNamespace, vmAgentReleaseName string) {
	kubeOpts := k8s.NewKubectlOptions("", "", vmAgentNamespace)
	vmclient := GetVMClient(t, kubeOpts)

	By("Reconfigure VMAgent to send data to monitoring VMSingle")
	// Read vmagent.yaml content
	vmagentYamlPath := consts.OverwatchVMAgentYaml()
	vmagentYaml, err := os.ReadFile(vmagentYamlPath)
	require.NoError(t, err)

	// Replace URLs with monitoring VMSingle service address
	vmSingleSvc := consts.GetVMSingleSvc(vmAgentReleaseName, vmAgentNamespace)
	oldVMSingleURL := "http://vmsingle-overwatch.vm.svc.cluster.local.:8428/prometheus/api/v1/write"
	newVMSingleURL := fmt.Sprintf("http://%s/prometheus/api/v1/write", vmSingleSvc)
	updatedVmagentYaml := strings.ReplaceAll(string(vmagentYaml), oldVMSingleURL, newVMSingleURL)

	var vmAgent vmv1beta1.VMAgent
	unmarshalErr := yaml.Unmarshal([]byte(updatedVmagentYaml), &vmAgent)
	require.NoError(t, unmarshalErr)

	if clusterID := strings.TrimSpace(os.Getenv("CLUSTER_ID")); clusterID != "" {
		vmAgent.Spec.InlineRelabelConfig = append(vmAgent.Spec.InlineRelabelConfig, &vmv1beta1.RelabelConfig{
			TargetLabel: "cluster_id",
			Replacement: &clusterID,
		})
	}

	if mdxPasswordPath := consts.MDXPasswordFile(); mdxPasswordPath != "" {
		By("Configuring VMAgent to send data to central monitoring")

		passwordBytes, readErr := os.ReadFile(mdxPasswordPath)
		require.NoError(t, readErr)

		secret := corev1.Secret{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "v1",
				Kind:       "Secret",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      consts.MDXRemoteWriteSecretName,
				Namespace: vmAgentNamespace,
			},
			Type: corev1.SecretTypeOpaque,
			StringData: map[string]string{
				"username": consts.MDXRemoteWriteUsername,
				"password": strings.TrimSpace(string(passwordBytes)),
			},
		}
		secretYaml, marshalErr := yaml.Marshal(secret)
		require.NoError(t, marshalErr)
		KubectlApplyFromString(ctx, t, kubeOpts, string(secretYaml))

		vmAppLabel := "true"
		vmAgent.Spec.RemoteWrite = append(vmAgent.Spec.RemoteWrite, vmv1beta1.VMAgentRemoteWriteSpec{
			URL: consts.MDXRemoteWriteURL,
			BasicAuth: &vmv1beta1.BasicAuth{
				Username: corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: consts.MDXRemoteWriteSecretName},
					Key:                  "username",
				},
				Password: corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: consts.MDXRemoteWriteSecretName},
					Key:                  "password",
				},
			},
			InlineUrlRelabelConfig: []*vmv1beta1.RelabelConfig{
				{
					TargetLabel: "victoriametrics_app",
					Replacement: &vmAppLabel,
				},
			},
		})

	}

	enrichedYaml, marshalErr := yaml.Marshal(vmAgent)
	require.NoError(t, marshalErr)
	updatedVmagentYaml = string(enrichedYaml)

	// Apply the updated vmagent configuration
	KubectlApplyFromString(ctx, t, kubeOpts, updatedVmagentYaml)

	By("Wait for VMAgent to become operational")
	WaitForVMAgentToBeOperational(ctx, t, kubeOpts, vmAgentNamespace, vmclient)

	By("Reconfigure VMAlert to read data from monitoring VMSingle")
	ReconfigureVMAlert(ctx, t, vmAgentNamespace, vmAgentReleaseName, consts.GetVMSingleSvc(vmAgentReleaseName, vmAgentNamespace))
	WaitForVMAlertToBeOperational(ctx, t, kubeOpts, vmAgentNamespace, vmclient)

	By("Wait for monitoring VMSingle to become operational")
	WaitForVMSingleToBeOperational(ctx, t, kubeOpts, vmAgentNamespace, vmclient, consts.ResourceWaitTimeout)
}
