package tests

import (
	"flag"
	"os"
	"path/filepath"

	"github.com/gruntwork-io/terratest/modules/logger"

	"github.com/VictoriaMetrics/end-to-end-tests/pkg/consts"
	"github.com/VictoriaMetrics/end-to-end-tests/pkg/helpers"
)

var (
	manifestsDir             string
	reportLocation           string
	crustGatherLocation      string
	envK8SDistro             string
	operatorRegistry         string
	operatorRepository       string
	operatorTag              string
	operatorChartVersion     string
	argocdVersion            string
	configReloaderRegistry   string
	configReloaderRepository string
	configReloaderTag        string
	vmSingleDefaultImage     string
	vmSingleDefaultVersion   string

	vmClusterVMSelectDefaultImage   string
	vmClusterVMSelectDefaultVersion string

	vmClusterVMStorageDefaultImage   string
	vmClusterVMStorageDefaultVersion string

	vmClusterVMInsertDefaultImage   string
	vmClusterVMInsertDefaultVersion string

	vmAgentDefaultImage   string
	vmAgentDefaultVersion string

	vmAlertDefaultImage   string
	vmAlertDefaultVersion string

	vmAuthDefaultImage   string
	vmAuthDefaultVersion string

	vmBackupDefaultImage   string
	vmBackupDefaultVersion string

	vmRestoreDefaultImage   string
	vmRestoreDefaultVersion string
	licenseFile             string
	distributedRegion       string
	distributedZones        string

	vmK8sStackChartPath       string
	vmK8sStackChartVersion    string
	vmDistributedChartVersion string
	vpaChartVersion           string

	vlSingleChartVersion    string
	vlCollectorChartVersion string
	vlVersion               string
	vlEnterpriseVersion     string

	ingressHost       string
	vpaAPIEnabled     string
	gatewayAPIEnabled string

	scrambleNames string
)

func init() {
	flag.StringVar(&manifestsDir, "manifests-dir", "", "Base directory for manifest files (overrides default relative path)")
	flag.StringVar(&reportLocation, "report", "/tmp/allure-results", "Report location")
	flag.StringVar(&crustGatherLocation, "crust-gather-dir", os.Getenv("CRUST_GATHER_DIR"), "Directory crust-gather archives are written to (default /tmp/crust-gather)")
	flag.StringVar(&envK8SDistro, "env-k8s-distro", "kind", "Kube distro name")
	flag.StringVar(&operatorRegistry, "operator-registry", "", "Operator image registry")
	flag.StringVar(&operatorRepository, "operator-repository", "", "Operator image repository")
	flag.StringVar(&operatorTag, "operator-tag", "", "Operator image tag")
	flag.StringVar(&operatorChartVersion, "operator-chart-version", "0.67.2", "Operator Helm chart version")
	flag.StringVar(&configReloaderRegistry, "config-reloader-registry", os.Getenv("CONFIG_RELOADER_REGISTRY"), "Custom config-reloader image registry, overrides operator default")
	flag.StringVar(&configReloaderRepository, "config-reloader-repository", os.Getenv("CONFIG_RELOADER_REPOSITORY"), "Custom config-reloader image repository, overrides operator default")
	flag.StringVar(&configReloaderTag, "config-reloader-tag", os.Getenv("CONFIG_RELOADER_TAG"), "Custom config-reloader image tag, overrides operator default")
	flag.StringVar(&argocdVersion, "argocd-version", "v3.5.1", "Argo CD version")
	flag.StringVar(&vmSingleDefaultImage, "vm-vmsingledefault-image", os.Getenv("VM_VMSINGLEDEFAULT_IMAGE"), "Default image for VMSingle")
	flag.StringVar(&vmSingleDefaultVersion, "vm-vmsingledefault-version", os.Getenv("VM_VMSINGLEDEFAULT_VERSION"), "Default version for VMSingle")

	flag.StringVar(&vmClusterVMSelectDefaultImage, "vm-vmclusterdefault-vmselectdefault-image", os.Getenv("VM_VMCLUSTERDEFAULT_VMSELECTDEFAULT_IMAGE"), "Default image for VMCluster VMSelect")
	flag.StringVar(&vmClusterVMSelectDefaultVersion, "vm-vmclusterdefault-vmselectdefault-version", os.Getenv("VM_VMCLUSTERDEFAULT_VMSELECTDEFAULT_VERSION"), "Default version for VMCluster VMSelect")

	flag.StringVar(&vmClusterVMStorageDefaultImage, "vm-vmclusterdefault-vmstoragedefault-image", os.Getenv("VM_VMCLUSTERDEFAULT_VMSTORAGEDEFAULT_IMAGE"), "Default image for VMCluster VMStorage")
	flag.StringVar(&vmClusterVMStorageDefaultVersion, "vm-vmclusterdefault-vmstoragedefault-version", os.Getenv("VM_VMCLUSTERDEFAULT_VMSTORAGEDEFAULT_VERSION"), "Default version for VMCluster VMStorage")

	flag.StringVar(&vmClusterVMInsertDefaultImage, "vm-vmclusterdefault-vminsertdefault-image", os.Getenv("VM_VMCLUSTERDEFAULT_VMINSERTDEFAULT_IMAGE"), "Default image for VMCluster VMInsert")
	flag.StringVar(&vmClusterVMInsertDefaultVersion, "vm-vmclusterdefault-vminsertdefault-version", os.Getenv("VM_VMCLUSTERDEFAULT_VMINSERTDEFAULT_VERSION"), "Default version for VMCluster VMInsert")

	flag.StringVar(&vmAgentDefaultImage, "vm-vmagentdefault-image", os.Getenv("VM_VMAGENTDEFAULT_IMAGE"), "Default image for VMAgent")
	flag.StringVar(&vmAgentDefaultVersion, "vm-vmagentdefault-version", os.Getenv("VM_VMAGENTDEFAULT_VERSION"), "Default version for VMAgent")

	flag.StringVar(&vmAlertDefaultImage, "vm-vmalertdefault-image", os.Getenv("VM_VMALERTDEFAULT_IMAGE"), "Default image for VMAlert")
	flag.StringVar(&vmAlertDefaultVersion, "vm-vmalertdefault-version", os.Getenv("VM_VMALERTDEFAULT_VERSION"), "Default version for VMAlert")

	flag.StringVar(&vmAuthDefaultImage, "vm-vmauthdefault-image", os.Getenv("VM_VMAUTHDEFAULT_IMAGE"), "Default image for VMAuth")
	flag.StringVar(&vmAuthDefaultVersion, "vm-vmauthdefault-version", os.Getenv("VM_VMAUTHDEFAULT_VERSION"), "Default version for VMAuth")

	flag.StringVar(&vmBackupDefaultImage, "vm-vmbackupdefault-image", os.Getenv("VM_VMBACKUPDEFAULT_IMAGE"), "Default image for VMBackup")
	flag.StringVar(&vmBackupDefaultVersion, "vm-vmbackupdefault-version", os.Getenv("VM_VMBACKUPDEFAULT_VERSION"), "Default version for VMBackup")

	flag.StringVar(&vmRestoreDefaultImage, "vm-vmrestoredefault-image", os.Getenv("VM_VMRESTOREDEFAULT_IMAGE"), "Default image for VMRestore")
	flag.StringVar(&vmRestoreDefaultVersion, "vm-vmrestoredefault-version", os.Getenv("VM_VMRESTOREDEFAULT_VERSION"), "Default version for VMRestore")
	flag.StringVar(&licenseFile, "license-file", "", "Path to license file")
	flag.StringVar(&distributedRegion, "distributed-region", "europe-central2", "Region for distributed tests")
	flag.StringVar(&distributedZones, "distributed-zones", "europe-central2-a,europe-central2-b,europe-central2-c", "Zones for distributed tests")
	flag.StringVar(&vmK8sStackChartPath, "vm-k8s-stack-chart-path", os.Getenv("VM_K8S_STACK_CHART_PATH"), "Helm chart reference for victoria-metrics-k8s-stack (repo shorthand or local path); overrides the published chart")
	flag.StringVar(&vmK8sStackChartVersion, "vm-k8s-stack-chart-version", os.Getenv("VM_K8S_STACK_CHART_VERSION"), "Helm chart version for victoria-metrics-k8s-stack")
	flag.StringVar(&vmDistributedChartVersion, "vm-distributed-chart-version", os.Getenv("VM_DISTRIBUTED_CHART_VERSION"), "Helm chart version for victoria-metrics-distributed")
	flag.StringVar(&vpaChartVersion, "vpa-chart-version", os.Getenv("VPA_CHART_VERSION"), "Helm chart version for Fairwinds VPA")
	flag.StringVar(&vlSingleChartVersion, "vl-single-chart-version", os.Getenv("VL_SINGLE_CHART_VERSION"), "Helm chart version for victoria-logs-single")
	flag.StringVar(&vlCollectorChartVersion, "vl-collector-chart-version", os.Getenv("VL_COLLECTOR_CHART_VERSION"), "Helm chart version for victoria-logs-collector")
	flag.StringVar(&vlVersion, "vl-version", os.Getenv("VL_VERSION"), "VictoriaLogs image tag")
	flag.StringVar(&vlEnterpriseVersion, "vl-enterprise-version", os.Getenv("VL_ENTERPRISE_VERSION"), "VictoriaLogs enterprise image tag (required for mTLS)")
	flag.StringVar(&ingressHost, "ingress-host", "", "Pre-configured ingress IP (skips LB wait when set)")
	flag.StringVar(&scrambleNames, "scramble-names", os.Getenv("SCRAMBLE_NAMES"), "When set (non-empty), replaces chaos-scenario namespace/cluster names with a random alias instead of the real scenario name. Used by the education platform so learners querying the shared MaaS tenant can't infer the scenario from resource names.")
}

// Init initializes test configuration by parsing flags and setting up constants.
func Init() {
	logger.Default = logger.New(helpers.FilterLogger{})

	if !flag.Parsed() {
		flag.Parse()
	}
	if manifestsDir != "" {
		consts.SetManifestsDir(manifestsDir)
	}
	if crustGatherLocation != "" {
		consts.SetCrustGatherLocation(crustGatherLocation)
	}
	absReportLocation, err := filepath.Abs(reportLocation)
	if err != nil {
		panic(err)
	}
	consts.SetReportLocation(absReportLocation)
	if err := os.Setenv("ALLURE_RESULTS_PATH", absReportLocation); err != nil {
		panic(err)
	}

	consts.SetEnvK8SDistro(envK8SDistro)
	consts.SetOperatorImageRegistry(operatorRegistry)
	consts.SetOperatorImageRepository(operatorRepository)
	consts.SetOperatorImageTag(operatorTag)
	consts.SetOperatorChartVersion(operatorChartVersion)
	consts.SetArgoCDVersion(argocdVersion)
	consts.SetConfigReloaderRegistry(configReloaderRegistry)
	consts.SetConfigReloaderRepository(configReloaderRepository)
	consts.SetConfigReloaderTag(configReloaderTag)
	consts.SetVMSingleDefaultImage(vmSingleDefaultImage)
	consts.SetVMSingleDefaultVersion(vmSingleDefaultVersion)

	consts.SetVMClusterVMSelectDefaultImage(vmClusterVMSelectDefaultImage)
	consts.SetVMClusterVMSelectDefaultVersion(vmClusterVMSelectDefaultVersion)

	consts.SetVMClusterVMStorageDefaultImage(vmClusterVMStorageDefaultImage)
	consts.SetVMClusterVMStorageDefaultVersion(vmClusterVMStorageDefaultVersion)

	consts.SetVMClusterVMInsertDefaultImage(vmClusterVMInsertDefaultImage)
	consts.SetVMClusterVMInsertDefaultVersion(vmClusterVMInsertDefaultVersion)

	consts.SetVMAgentDefaultImage(vmAgentDefaultImage)
	consts.SetVMAgentDefaultVersion(vmAgentDefaultVersion)

	consts.SetVMAlertDefaultImage(vmAlertDefaultImage)
	consts.SetVMAlertDefaultVersion(vmAlertDefaultVersion)

	consts.SetVMAuthDefaultImage(vmAuthDefaultImage)
	consts.SetVMAuthDefaultVersion(vmAuthDefaultVersion)

	consts.SetVMBackupDefaultImage(vmBackupDefaultImage)
	consts.SetVMBackupDefaultVersion(vmBackupDefaultVersion)

	consts.SetVMRestoreDefaultImage(vmRestoreDefaultImage)
	consts.SetVMRestoreDefaultVersion(vmRestoreDefaultVersion)

	consts.SetLicenseFile(licenseFile)
	consts.SetDistributedRegion(distributedRegion)
	consts.SetDistributedZones(distributedZones)
	if vmK8sStackChartPath != "" {
		consts.SetVMK8sStackChart(vmK8sStackChartPath)
	}
	consts.SetVMK8sStackChartVersion(vmK8sStackChartVersion)
	consts.SetVMDistributedChartVersion(vmDistributedChartVersion)
	consts.SetVPAChartVersion(vpaChartVersion)
	consts.SetVLSingleChartVersion(vlSingleChartVersion)
	consts.SetVLCollectorChartVersion(vlCollectorChartVersion)
	consts.SetVLVersion(vlVersion)
	consts.SetVLEnterpriseVersion(vlEnterpriseVersion)
	if ingressHost != "" {
		consts.SetIngressHost(ingressHost)
	}
	consts.SetScrambleNames(scrambleNames)
}
