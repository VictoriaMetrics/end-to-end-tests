package install

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/stretchr/testify/assert"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/consts"
)

func TestBuildVMK8StackValues(t *testing.T) {
	// Save original values and restore after test
	originalIngressHost := consts.IngressHost()
	defer func() {
		consts.SetIngressHost(originalIngressHost)
		consts.SetOperatorImageRegistry("")
		consts.SetOperatorImageRepository("")
		consts.SetOperatorImageTag("")
		consts.SetVMSingleDefaultImage("")
		consts.SetVMSingleDefaultVersion("")
		consts.SetVMClusterVMSelectDefaultImage("")
		consts.SetVMClusterVMSelectDefaultVersion("")
		consts.SetVMClusterVMStorageDefaultImage("")
		consts.SetVMClusterVMStorageDefaultVersion("")
		consts.SetVMClusterVMInsertDefaultImage("")
		consts.SetVMClusterVMInsertDefaultVersion("")
		consts.SetVMAgentDefaultImage("")
		consts.SetVMAgentDefaultVersion("")
		consts.SetVMAlertDefaultImage("")
		consts.SetVMAlertDefaultVersion("")
		consts.SetVMAuthDefaultImage("")
		consts.SetVMAuthDefaultVersion("")
	}()

	tests := []struct {
		name           string
		setup          func()
		namespace      string
		ingressHost    string
		expectedValues map[string]string
	}{
		{
			name: "Only ingress hosts are set by default",
			setup: func() {
				consts.SetIngressHost("1.2.3.4")
			},
			namespace: "prod",
			expectedValues: map[string]string{
				"vmsingle.ingress.hosts[0]": "vmsingle.1.2.3.4.nip.io",
			},
		},
		{
			name: "VMSingle default image and version are passed to operator",
			setup: func() {
				consts.SetVMSingleDefaultImage("repo/vmsingle")
				consts.SetVMSingleDefaultVersion("v1.100.0")
			},
			namespace: "test",
			expectedValues: map[string]string{
				"victoria-metrics-operator.env[0].name":  "VM_VMSINGLEDEFAULT_IMAGE",
				"victoria-metrics-operator.env[0].value": "repo/vmsingle",
				"victoria-metrics-operator.env[1].name":  "VM_VMSINGLEDEFAULT_VERSION",
				"victoria-metrics-operator.env[1].value": "v1.100.0",
			},
		},
		{
			name: "VMCluster defaults are passed to operator",
			setup: func() {
				consts.SetVMClusterVMSelectDefaultImage("repo/vmselect")
				consts.SetVMClusterVMSelectDefaultVersion("v1.100.0-cluster")
				consts.SetVMClusterVMStorageDefaultImage("repo/vmstorage")
				consts.SetVMClusterVMStorageDefaultVersion("v1.100.0-cluster")
				consts.SetVMClusterVMInsertDefaultImage("repo/vminsert")
				consts.SetVMClusterVMInsertDefaultVersion("v1.100.0-cluster")
			},
			namespace: "test",
			expectedValues: map[string]string{
				"victoria-metrics-operator.env[0].name":  "VM_VMCLUSTERDEFAULT_VMSELECTDEFAULT_IMAGE",
				"victoria-metrics-operator.env[0].value": "repo/vmselect",
				"victoria-metrics-operator.env[1].name":  "VM_VMCLUSTERDEFAULT_VMSELECTDEFAULT_VERSION",
				"victoria-metrics-operator.env[1].value": "v1.100.0-cluster",
				"victoria-metrics-operator.env[2].name":  "VM_VMCLUSTERDEFAULT_VMSTORAGEDEFAULT_IMAGE",
				"victoria-metrics-operator.env[2].value": "repo/vmstorage",
				"victoria-metrics-operator.env[3].name":  "VM_VMCLUSTERDEFAULT_VMSTORAGEDEFAULT_VERSION",
				"victoria-metrics-operator.env[3].value": "v1.100.0-cluster",
				"victoria-metrics-operator.env[4].name":  "VM_VMCLUSTERDEFAULT_VMINSERTDEFAULT_IMAGE",
				"victoria-metrics-operator.env[4].value": "repo/vminsert",
				"victoria-metrics-operator.env[5].name":  "VM_VMCLUSTERDEFAULT_VMINSERTDEFAULT_VERSION",
				"victoria-metrics-operator.env[5].value": "v1.100.0-cluster",
			},
		},
		{
			name: "Other components defaults are passed to operator",
			setup: func() {
				consts.SetVMAgentDefaultImage("repo/vmagent")
				consts.SetVMAgentDefaultVersion("v1.100.0")
				consts.SetVMAlertDefaultImage("repo/vmalert")
				consts.SetVMAlertDefaultVersion("v1.100.0")
				consts.SetVMAuthDefaultImage("repo/vmauth")
				consts.SetVMAuthDefaultVersion("v1.100.0")
			},
			namespace: "test",
			expectedValues: map[string]string{
				"victoria-metrics-operator.env[0].name":  "VM_VMAGENTDEFAULT_IMAGE",
				"victoria-metrics-operator.env[0].value": "repo/vmagent",
				"victoria-metrics-operator.env[1].name":  "VM_VMAGENTDEFAULT_VERSION",
				"victoria-metrics-operator.env[1].value": "v1.100.0",
				"victoria-metrics-operator.env[2].name":  "VM_VMALERTDEFAULT_IMAGE",
				"victoria-metrics-operator.env[2].value": "repo/vmalert",
				"victoria-metrics-operator.env[3].name":  "VM_VMALERTDEFAULT_VERSION",
				"victoria-metrics-operator.env[3].value": "v1.100.0",
				"victoria-metrics-operator.env[4].name":  "VM_VMAUTHDEFAULT_IMAGE",
				"victoria-metrics-operator.env[4].value": "repo/vmauth",
				"victoria-metrics-operator.env[5].name":  "VM_VMAUTHDEFAULT_VERSION",
				"victoria-metrics-operator.env[5].value": "v1.100.0",
			},
		},
		{
			name: "Operator image registry, repository and tag are passed to helm",
			setup: func() {
				consts.SetOperatorImageRegistry("my-registry")
				consts.SetOperatorImageRepository("my-repo")
				consts.SetOperatorImageTag("v1.2.3")
			},
			namespace: "test",
			expectedValues: map[string]string{
				"victoria-metrics-operator.image.registry":   "my-registry",
				"victoria-metrics-operator.image.repository": "my-repo",
				"victoria-metrics-operator.image.tag":        "v1.2.3",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Clear all defaults before each test case
			consts.SetOperatorImageRegistry("")
			consts.SetOperatorImageRepository("")
			consts.SetOperatorImageTag("")
			consts.SetVMSingleDefaultImage("")
			consts.SetVMSingleDefaultVersion("")
			consts.SetVMClusterVMSelectDefaultImage("")
			consts.SetVMClusterVMSelectDefaultVersion("")
			consts.SetVMClusterVMStorageDefaultImage("")
			consts.SetVMClusterVMStorageDefaultVersion("")
			consts.SetVMClusterVMInsertDefaultImage("")
			consts.SetVMClusterVMInsertDefaultVersion("")
			consts.SetVMAgentDefaultImage("")
			consts.SetVMAgentDefaultVersion("")
			consts.SetVMAlertDefaultImage("")
			consts.SetVMAlertDefaultVersion("")
			consts.SetVMAuthDefaultImage("")
			consts.SetVMAuthDefaultVersion("")

			tt.setup()
			setValues := buildVMK8StackValues(tt.namespace)

			for key, expectedValue := range tt.expectedValues {
				actualValue, exists := setValues[key]
				assert.True(t, exists, "Expected key '%s' to exist in setValues for test '%s'", key, tt.name)
				assert.Equal(t, expectedValue, actualValue, "Value mismatch for key '%s' in test '%s'", key, tt.name)
			}
		})
	}
}

func TestBuildVMK8StackValuesUsesReleaseCRDsForPinnedOperator(t *testing.T) {
	defer consts.SetOperatorImageTag("")

	consts.SetOperatorImageTag("v0.68.7")
	values := buildVMK8StackValues("test")
	assert.Equal(t, "false", values["victoria-metrics-operator.crds.enabled"])
	assert.Equal(t, "false", values["victoria-metrics-operator.crds.plain"])

	values = buildVMK8StackValues("test", map[string]string{
		"victoria-metrics-operator.crds.enabled": "true",
		"victoria-metrics-operator.crds.plain":   "true",
	})
	assert.Equal(t, "false", values["victoria-metrics-operator.crds.enabled"])
	assert.Equal(t, "false", values["victoria-metrics-operator.crds.plain"])

	consts.SetOperatorImageTag("")
	values = buildVMK8StackValues("test")
	_, exists := values["victoria-metrics-operator.crds.enabled"]
	assert.False(t, exists, "without an operator tag, the chart must install its own CRDs")
}

func TestOperatorReleaseRole(t *testing.T) {
	role, err := releaseOperatorRole(`{"kind":"ServiceAccount","metadata":{"name":"other"}}
{"kind":"ClusterRole","metadata":{"name":"vm-operator"},"rules":[{"apiGroups":["operator.victoriametrics.com"],"resources":["vmestimators"],"verbs":["list","watch"]}]}`, "vmks-release-operator")
	assert.NoError(t, err)
	assert.Equal(t, "vmks-release-operator", role.Name)
	assert.Equal(t, []string{"vmestimators"}, role.Rules[0].Resources)

	_, err = releaseOperatorRole(`{"kind":"ServiceAccount","metadata":{"name":"other"}}`, "role")
	assert.Error(t, err)
	_, err = releaseOperatorRole(`invalid`, "role")
	assert.Error(t, err)
}

func TestOperatorReleaseBinding(t *testing.T) {
	binding := operatorReleaseBinding("vmks", "monitoring", "custom-account")
	assert.Equal(t, "monitoring-vmks-release-operator", binding.RoleRef.Name)
	assert.Equal(t, "custom-account", binding.Subjects[0].Name)
	assert.Equal(t, "monitoring", binding.Subjects[0].Namespace)
	assert.Equal(t, "ServiceAccount", binding.Subjects[0].Kind)
}

func TestOperatorServiceAccount(t *testing.T) {
	values := map[string]string{}
	assert.Equal(t, "vmks", operatorServiceAccount(values, "vmks"))
	assert.Equal(t, "vmks", values["victoria-metrics-operator.serviceAccount.name"])
	values["victoria-metrics-operator.serviceAccount.name"] = "custom"
	assert.Equal(t, "custom", operatorServiceAccount(values, "vmks"))
}

func TestBuildVMK8StackValuesOverrides(t *testing.T) {
	values := buildVMK8StackValues("test", map[string]string{
		"victoria-metrics-operator.crds.enabled": "false",
		"victoria-metrics-operator.crds.plain":   "false",
	})
	assert.Equal(t, "false", values["victoria-metrics-operator.crds.enabled"])
	assert.Equal(t, "false", values["victoria-metrics-operator.crds.plain"])
}

func TestOperatorSupportsPrometheusConverterDisable(t *testing.T) {
	tests := []struct {
		tag  string
		want bool
	}{
		{"", true},         // chart's own default operator image
		{"v0.68.7", false}, // LTS series, predates PodMonitor/... reconcilers
		{"v0.68.99", false},
		{"v0.69.0", true}, // reconcilers introduced here
		{"v0.73.1", true},
		{"v1.0.0", true},        // future major, assume supported
		{"not-a-version", true}, // unrecognized format, don't guess
	}
	for _, tt := range tests {
		t.Run(tt.tag, func(t *testing.T) {
			assert.Equal(t, tt.want, operatorSupportsPrometheusConverterDisable(tt.tag))
		})
	}
}

func TestBuildVMK8StackValuesDisablePrometheusConverterGatedByOperatorTag(t *testing.T) {
	defer consts.SetOperatorImageTag("")

	consts.SetOperatorImageTag("v0.68.7")
	setValues := buildVMK8StackValues("test")
	_, exists := setValues["victoria-metrics-operator.operator.disable_prometheus_converter"]
	assert.False(t, exists, "disable_prometheus_converter must not be set for LTS operator tag v0.68.7")

	consts.SetOperatorImageTag("")
	setValues = buildVMK8StackValues("test")
	assert.Equal(t, "true", setValues["victoria-metrics-operator.operator.disable_prometheus_converter"])

	consts.SetOperatorImageTag("v0.73.1")
	setValues = buildVMK8StackValues("test")
	assert.Equal(t, "true", setValues["victoria-metrics-operator.operator.disable_prometheus_converter"])
}

func TestBuildVMK8StackValuesConfigReloaderImage(t *testing.T) {
	defer func() {
		consts.SetConfigReloaderRegistry("")
		consts.SetConfigReloaderRepository("")
		consts.SetConfigReloaderTag("")
	}()

	setValues := buildVMK8StackValues("test")
	_, hasRepo := setValues["victoria-metrics-operator.configReloader.image.repository"]
	assert.False(t, hasRepo, "config-reloader image must not be set by default")

	consts.SetConfigReloaderRegistry("myregistry.example.com")
	consts.SetConfigReloaderRepository("victoriametrics/operator")
	consts.SetConfigReloaderTag("config-reloader-v0.75.0-rc0")
	setValues = buildVMK8StackValues("test")
	assert.Equal(t, "myregistry.example.com", setValues["victoria-metrics-operator.configReloader.image.registry"])
	assert.Equal(t, "victoriametrics/operator", setValues["victoria-metrics-operator.configReloader.image.repository"])
	assert.Equal(t, "config-reloader-v0.75.0-rc0", setValues["victoria-metrics-operator.configReloader.image.tag"])
}

func TestBuildVMK8StackValuesSetsVMAgentResources(t *testing.T) {
	setValues := buildVMK8StackValues("test")

	assert.Equal(t, "200m", setValues["vmagent.spec.resources.requests.cpu"])
	assert.Equal(t, "1", setValues["vmagent.spec.resources.limits.cpu"])
	assert.Equal(t, "384Mi", setValues["vmagent.spec.resources.requests.memory"])
	assert.Equal(t, "1Gi", setValues["vmagent.spec.resources.limits.memory"])
}

// makefileVersionScenario mirrors the version selection logic in the Makefile.
// Each scenario corresponds to a flag combination (VM_RC, VM_ENTERPRISE, VM_LTS_VERSION)
// and the exact image+version values the Makefile would produce.
type makefileVersionScenario struct {
	name           string
	singleImage    string
	singleVersion  string
	clusterImage   string
	clusterVersion string
	// suffixSingle and suffixCluster are required substrings of the respective version.
	suffixSingle  string
	suffixCluster string
}

// makefileScenarios lists the exact image/version values produced by the Makefile for each
// supported flag combination. Keep in sync with Makefile lines 20-68.
var makefileScenarios = []makefileVersionScenario{
	{
		name:           "default (no flags)",
		singleImage:    "quay.io/victoriametrics/victoria-metrics",
		singleVersion:  "v1.144.0",
		clusterImage:   "quay.io/victoriametrics/vmselect",
		clusterVersion: "v1.144.0-cluster",
		suffixSingle:   "",
		suffixCluster:  "-cluster",
	},
	{
		name:           "VM_ENTERPRISE=1",
		singleImage:    "quay.io/victoriametrics/victoria-metrics",
		singleVersion:  "v1.128.0-enterprise",
		clusterImage:   "quay.io/victoriametrics/vmselect",
		clusterVersion: "v1.128.0-enterprise-cluster",
		suffixSingle:   "-enterprise",
		suffixCluster:  "-enterprise-cluster",
	},
	{
		name:           "VM_RC=1",
		singleImage:    "quay.io/victoriametrics/victoria-metrics",
		singleVersion:  "v1.143.0-enterprise-cluster-rc0",
		clusterImage:   "quay.io/victoriametrics/vmselect",
		clusterVersion: "v1.143.0-cluster-rc0",
		suffixSingle:   "-rc",
		suffixCluster:  "-rc",
	},
	{
		name:           "VM_LTS_VERSION=current",
		singleImage:    "quay.io/victoriametrics/victoria-metrics",
		singleVersion:  "v1.136.9-enterprise",
		clusterImage:   "quay.io/victoriametrics/vmselect",
		clusterVersion: "v1.136.9-enterprise-cluster",
		suffixSingle:   "-enterprise",
		suffixCluster:  "-enterprise",
	},
	{
		name:           "VM_LTS_VERSION=previous",
		singleImage:    "quay.io/victoriametrics/victoria-metrics",
		singleVersion:  "v1.122.22-enterprise",
		clusterImage:   "quay.io/victoriametrics/vmselect",
		clusterVersion: "v1.122.22-enterprise-cluster",
		suffixSingle:   "-enterprise",
		suffixCluster:  "-enterprise",
	},
}

// TestMakefileFlagCombosProduceValidImages verifies that each Makefile flag combination
// (VM_RC, VM_ENTERPRISE, VM_LTS_VERSION=current/previous) produces non-empty,
// correctly-suffixed image and version strings for VMSingle and VMCluster components
// when passed through buildVMK8StackValues.
func TestMakefileFlagCombosProduceValidImages(t *testing.T) {
	defer func() {
		consts.SetVMSingleDefaultImage("")
		consts.SetVMSingleDefaultVersion("")
		consts.SetVMClusterVMSelectDefaultImage("")
		consts.SetVMClusterVMSelectDefaultVersion("")
		consts.SetVMClusterVMStorageDefaultImage("")
		consts.SetVMClusterVMStorageDefaultVersion("")
		consts.SetVMClusterVMInsertDefaultImage("")
		consts.SetVMClusterVMInsertDefaultVersion("")
	}()

	for _, s := range makefileScenarios {
		t.Run(s.name, func(t *testing.T) {
			// Reset between subtests.
			consts.SetVMSingleDefaultImage("")
			consts.SetVMSingleDefaultVersion("")
			consts.SetVMClusterVMSelectDefaultImage("")
			consts.SetVMClusterVMSelectDefaultVersion("")
			consts.SetVMClusterVMStorageDefaultImage("")
			consts.SetVMClusterVMStorageDefaultVersion("")
			consts.SetVMClusterVMInsertDefaultImage("")
			consts.SetVMClusterVMInsertDefaultVersion("")

			// Simulate what the Makefile passes via -vm-*-image / -vm-*-version flags.
			consts.SetVMSingleDefaultImage(s.singleImage)
			consts.SetVMSingleDefaultVersion(s.singleVersion)
			consts.SetVMClusterVMSelectDefaultImage(s.clusterImage)
			consts.SetVMClusterVMSelectDefaultVersion(s.clusterVersion)
			consts.SetVMClusterVMStorageDefaultImage(s.clusterImage)
			consts.SetVMClusterVMStorageDefaultVersion(s.clusterVersion)
			consts.SetVMClusterVMInsertDefaultImage(s.clusterImage)
			consts.SetVMClusterVMInsertDefaultVersion(s.clusterVersion)

			setValues := buildVMK8StackValues("test")

			// env indices: 0=VMSingleImage, 1=VMSingleVersion,
			//              2=VMSelectImage, 3=VMSelectVersion,
			//              4=VMStorageImage, 5=VMStorageVersion,
			//              6=VMInsertImage,  7=VMInsertVersion
			singleImg := setValues["victoria-metrics-operator.env[0].value"]
			singleVer := setValues["victoria-metrics-operator.env[1].value"]
			assert.NotEmpty(t, singleImg, "VMSingle image must not be empty")
			assert.NotEmpty(t, singleVer, "VMSingle version must not be empty")
			assert.Equal(t, s.singleImage, singleImg, "VMSingle image")
			assert.Equal(t, s.singleVersion, singleVer, "VMSingle version")
			if s.suffixSingle != "" {
				assert.Contains(t, singleVer, s.suffixSingle, "VMSingle version must contain %q", s.suffixSingle)
			}

			for _, c := range []struct {
				component string
				imgKey    string
				verKey    string
			}{
				{"VMSelect", "victoria-metrics-operator.env[2].value", "victoria-metrics-operator.env[3].value"},
				{"VMStorage", "victoria-metrics-operator.env[4].value", "victoria-metrics-operator.env[5].value"},
				{"VMInsert", "victoria-metrics-operator.env[6].value", "victoria-metrics-operator.env[7].value"},
			} {
				clImg := setValues[c.imgKey]
				clVer := setValues[c.verKey]
				assert.NotEmpty(t, clImg, "%s image must not be empty", c.component)
				assert.NotEmpty(t, clVer, "%s version must not be empty", c.component)
				assert.Equal(t, s.clusterImage, clImg, "%s image", c.component)
				assert.Equal(t, s.clusterVersion, clVer, "%s version", c.component)
				if s.suffixCluster != "" {
					assert.Contains(t, clVer, s.suffixCluster, "%s version must contain %q", c.component, s.suffixCluster)
				}
			}
		})
	}
}

func TestBuildVMDistributedValues(t *testing.T) {
	originalIngressHost := consts.IngressHost()
	defer func() {
		consts.SetIngressHost(originalIngressHost)
	}()

	consts.SetIngressHost("cluster.local")
	namespace := "distributed-test"
	setValues := buildVMDistributedValues(namespace)

	assert.Equal(t, fmt.Sprintf("vmselect-%s.cluster.local.nip.io", namespace), setValues["read.global.vmauth.spec.ingress.host"])
	assert.Equal(t, fmt.Sprintf("vminsert-%s.cluster.local.nip.io", namespace), setValues["write.global.vmauth.spec.ingress.host"])
	assert.Equal(t, "vmselect-{{ (.zone).name }}.cluster.local.nip.io", setValues["zoneTpl.read.vmauth.spec.ingress.host"])
}

func TestRetryHelmChartFetch(t *testing.T) {
	backoff := wait.Backoff{Duration: time.Millisecond, Factor: 1, Steps: 3}
	fetchErr := errors.New("error while running command: exit status 1; Error: failed to fetch https://github.com/VictoriaMetrics/helm-charts/releases/download/victoria-logs-single-0.13.14/victoria-logs-single-0.13.14.tgz : 618")

	t.Run("retry fetch error 618", func(t *testing.T) {
		attempts := 0
		err := retryHelmChartFetch(context.Background(), backoff, func() error {
			attempts++
			if attempts < 3 {
				return fetchErr
			}
			return nil
		})
		assert.NoError(t, err)
		assert.Equal(t, 3, attempts)
	})

	t.Run("do not retry other errors", func(t *testing.T) {
		attempts := 0
		otherErr := errors.New("Error: failed to fetch chart: 404")
		err := retryHelmChartFetch(context.Background(), backoff, func() error {
			attempts++
			return otherErr
		})
		assert.ErrorIs(t, err, otherErr)
		assert.Equal(t, 1, attempts)
	})

	t.Run("return last error after retries", func(t *testing.T) {
		attempts := 0
		err := retryHelmChartFetch(context.Background(), backoff, func() error {
			attempts++
			return fetchErr
		})
		assert.ErrorIs(t, err, fetchErr)
		assert.Equal(t, 3, attempts)
	})
}

func TestBuildVMDistributedSetFiles(t *testing.T) {
	originalLicenseFile := consts.LicenseFile()
	defer consts.SetLicenseFile(originalLicenseFile)

	consts.SetLicenseFile("")
	assert.Empty(t, buildVMDistributedSetFiles())

	consts.SetLicenseFile("/tmp/vm-license")
	assert.Equal(t, map[string]string{
		"global.license.key":                "/tmp/vm-license",
		"common.vmcluster.spec.license.key": "/tmp/vm-license",
		"common.vmsingle.spec.license.key":  "/tmp/vm-license",
	}, buildVMDistributedSetFiles())
}
