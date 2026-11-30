#!/usr/bin/env python3
"""
Generate Buildkite test steps based on PULL_REQUEST_LABELS and BUILDKITE_BRANCH.

Prints a JSON pipeline to stdout; the caller pipes it to
`buildkite-agent pipeline upload`.

A suite is included when:
  - BUILDKITE_BRANCH == "main"  (main branch — run everything), OR
  - the suite's label appears in PULL_REQUEST_LABELS
"""

import json
import os
import subprocess
import sys
import textwrap
from typing import Any

branch = os.environ.get("BUILDKITE_BRANCH", "")
build_number = os.environ.get("BUILDKITE_BUILD_NUMBER", "")
labels = os.environ.get("BUILDKITE_PULL_REQUEST_LABELS", "")


def runner_image_tag() -> str:
    commit = os.environ.get("BUILDKITE_COMMIT", "")
    if commit:
        return commit[:8]
    try:
        result = subprocess.run(
            ["git", "rev-parse", "--short=8", "HEAD"],
            capture_output=True,
            check=True,
            text=True,
        )
        return result.stdout.strip()
    except (FileNotFoundError, subprocess.CalledProcessError):
        return build_number


if not labels:
    try:
        result = subprocess.run(
            ["buildkite-agent", "meta-data", "get", "BUILDKITE_PULL_REQUEST_LABELS"],
            capture_output=True,
            text=True,
        )
        if result.returncode == 0:
            labels = result.stdout.strip()
    except FileNotFoundError:
        pass

label_list = [l.strip() for l in labels.split(",") if l.strip()]
is_vm_enterprise = "vm-enterprise" in label_list
is_vl_enterprise = "vl-enterprise" in label_list
is_rc = "rc" in label_list
is_lts_current = "lts-current" in label_list
is_lts_previous = "lts-previous" in label_list
is_vl_lts = "vl-lts" in label_list
is_operator = "operator" in label_list
is_operator_lts = "operator-lts" in label_list
is_operator_rc = "operator-rc" in label_list
runner_image = f"{os.environ.get('RUNNER_IMAGE_REPO', '')}:{runner_image_tag()}"

COMMON_ENV = [
    "GCP_REGION",
    "GCP_CREDS",
    "PROJECT_ID",
    "BUILDKITE_BUILD_NUMBER",
    "BUILDKITE_COMMIT",
]

K8S_VERSIONS = [
    "1.37",
    "1.36",
    "1.35",
    "1.34",
    "1.33",
    "1.32",
    "1.31",
    "1.30",

    # disabled until preStop Sleep handler is handled by operator (0.74+)
    #"1.29",
    #"1.28",
]

SUITES = [
    # (suite, emoji+text, procs)
    (
        "vm-load",
        ":chart_with_upwards_trend: VM Load Tests",
        3,
    ),
    (
        "vm-chaos",
        ":boom: VM Chaos Tests",
        5,
    ),
    (
        "vm-distributed",
        ":globe_with_meridians: VM Distributed Tests",
        2,
    ),
    (
        "vm-functional",
        ":white_check_mark: VM Functional Tests",
        5,
    ),
    (
        "vl-functional",
        ":page_with_curl: VL Functional Tests",
        2,
    ),
    (
        "vl-chaos",
        ":boom: VL Chaos Tests",
        5,
    ),
    (
        "vl-load",
        ":chart_with_upwards_trend: VL Load Tests",
        5,
    ),
    (
        "operator",
        ":gear: Operator Tests",
        4,
    ),
]


NO_LABEL_DEFAULT_SUITES = {
    "vm-functional",
    "vl-functional",
}


def should_run(suite: str) -> bool:
    # Enterprise specs live in the corresponding functional suites.
    if suite == "vm-functional" and (is_vm_enterprise or is_lts_current or is_lts_previous):
        return True
    if suite == "vl-functional" and is_vl_enterprise:
        return True
    # VL LTS runs every VL suite
    if is_vl_lts and suite.startswith("vl-"):
        return True
    # Run operator tests on operator updates
    if suite == "operator":
        return is_operator or is_operator_lts or is_operator_rc
    # Run all other tests on main branches
    if branch.startswith("gh-readonly-queue/main/"):
        return True
    # Run default suites on PRs without labels
    if not label_list:
        return suite in NO_LABEL_DEFAULT_SUITES
    return suite in label_list


def make_step(
    label: str,
    suite: str,
    procs: int,
    k8s_version: str = "",
) -> dict[str, Any]:
    report_suite = f"{suite}-k8s-{k8s_version.replace('.', '-')}" if k8s_version else suite
    make_cmd = f"make test-gke TEST_SUITE={suite} REPORT_SUITE={report_suite} TEST_BINARY=/tests/{suite}_test.test PROCS={procs} TIMEOUT=75m BUILD_ID={build_number} REPORT_DIR=./allure-results BIN_DIR=/usr/local/bin"
    if k8s_version:
        make_cmd += f" K8S_VERSION={k8s_version}"
    # k3s provisions a fixed monitoring-node count (no autoscaler, unlike the
    # old GKE setup). Suites that co-locate each parallel Ginkgo process's own
    # VMCluster/VLCluster on an exclusive monitoring node (see
    # tests.VMClusterAffinity/VLClusterAffinity) need at least one monitoring
    # node per concurrently-running process, or later processes' pods are
    # permanently unschedulable. The "operator" suite doesn't use the
    # monitoring stack at all; the Makefile itself forces its count to 0, so
    # skip passing a value here that would override that.
    if suite != "operator":
        make_cmd += f" MONITORING_MIN_NODE_COUNT={procs}"
    # vm-functional and vl-functional carry the merged enterprise specs,
    # gated behind Label("enterprise"); without VM_ENTERPRISE the Makefile
    # applies --label-filter='!enterprise' and every enterprise spec is
    # skipped, regardless of which trigger (label/lts/main branch) started
    # the suite.
    # VL LTS patch releases are enterprise-only images, so they need the license too.
    if is_vm_enterprise or is_vl_enterprise or is_lts_current or is_lts_previous or is_vl_lts:
        make_cmd += " LICENSE_FILE=/buildkite-secrets/license.txt VM_ENTERPRISE=1"
    if is_rc:
        make_cmd += " VM_RC=1"
    if is_lts_current:
        make_cmd += " VM_LTS_VERSION=current"
    if is_lts_previous:
        make_cmd += " VM_LTS_VERSION=previous"
    if is_vl_lts and suite.startswith("vl-"):
        make_cmd += " VL_LTS_VERSION=current"
    if is_operator_lts:
        make_cmd += " OPERATOR_LTS_VERSION=current"
    if is_operator_rc:
        make_cmd += " OPERATOR_RC=1"

    if branch.startswith("gh-readonly-queue/main/"):
        # Send data to MDX when running the merge queue
        # make_cmd += " MDX_PASSWORD=/buildkite-secrets/mdx-password.txt"
        # Upload results to GCP bucket
        command = textwrap.dedent(
            f"""\
            export GOOGLE_APPLICATION_CREDENTIALS=/buildkite-secrets/gcp-creds.json
            set +e
            echo "+++ Running {suite} tests"
            {make_cmd}; test_exit_code=$?
            echo "--- Uploading results"
            make upload-results TEST_SUITE={suite} REPORT_SUITE={report_suite} BUILD_ID={build_number} REPORT_DIR=./allure-results K8S_VERSION={k8s_version}; upload_exit_code=$?
            # NOTE: $$ escapes runtime shell vars from Buildkite's own $VAR interpolation
            # (which runs on this string before the container shell ever sees it); a bare
            # $test_exit_code/$upload_exit_code here gets replaced with "" at pipeline-upload
            # time, making "exit $upload_exit_code" fail with "Illegal number".
            if [ "$${{test_exit_code:-1}}" -ne 0 ]; then
                exit "$$test_exit_code"
            fi
            exit $$upload_exit_code"""
        )
    else:
        command = textwrap.dedent(
            f"""\
            export GOOGLE_APPLICATION_CREDENTIALS=/buildkite-secrets/gcp-creds.json
            echo "+++ Running {suite} tests"
            {make_cmd}"""
        )
    step_key = f"{suite}-k8s-{k8s_version.replace('.', '-')}" if k8s_version else suite
    step: dict[str, Any] = {
        "label": label,
        "key": step_key,
        "timeout_in_minutes": 120,
        "command": command,
        "plugins": [
            {
                "docker#v5.0.0": {
                    "image": runner_image,
                    "environment": COMMON_ENV,
                    "volumes": [
                        "/tmp:/tmp",
                        "/buildkite-secrets:/buildkite-secrets",
                        "./allure-results:/tests/allure-results",
                    ],
                }
            }
        ],
    }
    if not branch.startswith("gh-readonly-queue/main/"):
        step["artifact_paths"] = [
            f"allure-results/{report_suite}/**/*",
            f"allure-results/{report_suite}/*",
        ]
    return step


def make_cleanup_step(suite: str, k8s_version: str = "") -> dict[str, Any]:
    version_arg = f" K8S_VERSION={k8s_version}" if k8s_version else ""
    # "operator" provisions via k3s (see Makefile's test-gke/clean-gke); every
    # other suite provisions via standard GKE.
    cluster_kind = "k3s" if suite == "operator" else "GKE"
    command = textwrap.dedent(
        f"""\
        export GOOGLE_APPLICATION_CREDENTIALS=/buildkite-secrets/gcp-creds.json
        echo "--- Destroying {cluster_kind} cluster"
        make clean-gke TEST_SUITE={suite} BUILD_ID={build_number}{version_arg}"""
    )
    step_key = f"{suite}-k8s-{k8s_version.replace('.', '-')}" if k8s_version else suite
    return {
        "label": f":broom: Cleanup {suite}{' (k8s ' + k8s_version + ')' if k8s_version else ''}",
        "key": f"{step_key}-cleanup",
        "depends_on": [{"step": step_key, "allow_failure": True}],
        "cancel_on_build_failing": False,
        "timeout_in_minutes": 30,
        "retry": {"automatic": [{"exit_status": "*", "limit": 3}]},
        "command": command,
        "plugins": [
            {
                "docker#v5.0.0": {
                    "image": runner_image,
                    "environment": COMMON_ENV,
                    "volumes": [
                        "/tmp:/tmp",
                        "/buildkite-secrets:/buildkite-secrets",
                    ],
                }
            }
        ],
    }


steps: list[dict[str, Any]] = []
for suite, label, procs in SUITES:
    if should_run(suite):
        versions = K8S_VERSIONS if suite == "operator" else [""]
        for k8s_version in versions:
            version_label = f" (k8s {k8s_version})" if k8s_version else ""
            steps.append(make_step(label + version_label, suite, procs, k8s_version))
            steps.append(make_cleanup_step(suite, k8s_version))

if not steps:
    print("No test suites selected; nothing to queue.", file=sys.stderr)
    sys.exit(0)

if branch.startswith("gh-readonly-queue/main/"):
    deploy_command = textwrap.dedent(
        f"""\
        export GOOGLE_APPLICATION_CREDENTIALS=/buildkite-secrets/gcp-creds.json
        gcloud auth activate-service-account --key-file=/buildkite-secrets/gcp-creds.json
        make deploy-report BUILD_ID={build_number} CURDIR=/tests &&
        make upload-pr-report PR_REPORT_DIR=/tests/report BUILD_ID={build_number}"""
    )
    steps += [
        {"wait": None, "continue_on_failure": True},
        {
            "label": ":bar_chart: Deploy Report",
            "key": "deploy-report",
            "timeout_in_minutes": 30,
            "command": deploy_command,
            "plugins": [
                {
                    "docker#v5.0.0": {
                        "image": runner_image,
                        "environment": [
                            "GCP_CREDS",
                            "BUILDKITE_BUILD_NUMBER",
                            "BUILDKITE_BRANCH",
                            "BUILDKITE_COMMIT",
                        ],
                        "volumes": [
                            "/buildkite-secrets:/buildkite-secrets",
                            "/tmp:/tmp",
                            "$BUILDKITE_BUILD_CHECKOUT_PATH:/tests",
                        ],
                    }
                }
            ],
        },
    ]
else:
    pr_report_command = textwrap.dedent(
        """\
        export GOOGLE_APPLICATION_CREDENTIALS=/buildkite-secrets/gcp-creds.json
        gcloud auth activate-service-account --key-file=/buildkite-secrets/gcp-creds.json
        make generate-pr-report ALLURE_RESULTS_DIR=./allure-results PR_REPORT_DIR=./report
        make upload-pr-report PR_REPORT_DIR=./report BUILD_ID=$BUILDKITE_BUILD_NUMBER"""
    )
    steps += [
        {"wait": None, "continue_on_failure": True},
        {
            "label": ":bar_chart: Generate PR Report",
            "key": "pr-report",
            "timeout_in_minutes": 30,
            "command": pr_report_command,
            "artifact_paths": ["report.tar.gz"],
            "plugins": [
                {
                    "artifacts#v1.9.3": {
                        "download": "allure-results/**",
                        "ignore-missing": True,
                    }
                },
                {
                    "docker#v5.0.0": {
                        "image": runner_image,
                        "environment": [
                            "GCP_CREDS",
                            "BUILDKITE_BUILD_NUMBER",
                            "BUILDKITE_COMMIT",
                        ],
                        "volumes": [
                            "/buildkite-secrets:/buildkite-secrets",
                            "/tmp:/tmp",
                        ],
                    }
                },
            ],
        },
    ]

print(json.dumps({"steps": steps}))
