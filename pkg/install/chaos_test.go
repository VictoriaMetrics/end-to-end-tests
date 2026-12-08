package install

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
)

func TestPrepareChaosManifestUsesClusterName(t *testing.T) {
	vlManifest := `
selector:
  namespaces:
    - vl
  labelSelectors:
    statefulset.kubernetes.io/pod-name: vlstorage-vl-0
`

	assert.Equal(t, `
selector:
  namespaces:
    - vl-chaos-test-abcdef
  labelSelectors:
    statefulset.kubernetes.io/pod-name: vlstorage-vl-chaos-test-0
`, prepareChaosManifest(vlManifest, "vl-chaos-test-abcdef", "vl-chaos-test"))

	vmManifest := `
selector:
  namespaces:
    - vm
  labelSelectors:
    statefulset.kubernetes.io/pod-name: vmstorage-vm-1
`
	assert.Equal(t, `
selector:
  namespaces:
    - vm-chaos-test-abcdef
  labelSelectors:
    statefulset.kubernetes.io/pod-name: vmstorage-vm-chaos-test-1
`, prepareChaosManifest(vmManifest, "vm-chaos-test-abcdef", "vm-chaos-test"))
}

func TestWorkflowCompletion(t *testing.T) {
	workflow := &unstructured.Unstructured{Object: map[string]interface{}{
		"status": map[string]interface{}{
			"conditions": []interface{}{map[string]interface{}{"type": "Accomplished", "status": "True"}},
		},
	}}
	assert.True(t, hasChaosCondition(workflow, "Accomplished"))
	assert.False(t, hasChaosCondition(workflow, "AllRecovered"))
}

func TestPodRestarted(t *testing.T) {
	before := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID("old")},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{
			{Name: "storage", RestartCount: 0},
		}},
	}
	same := before.DeepCopy()
	assert.False(t, PodRestarted(before, same))

	recreated := before.DeepCopy()
	recreated.UID = types.UID("new")
	assert.True(t, PodRestarted(before, recreated))

	restarted := before.DeepCopy()
	restarted.Status.ContainerStatuses[0].RestartCount++
	assert.True(t, PodRestarted(before, restarted))
}

func TestChaosResource(t *testing.T) {
	for kind, want := range map[string]string{
		"StressChaos": "stresschaos", "HTTPChaos": "httpchaos", "IOChaos": "iochaos", "PodChaos": "podchaos",
	} {
		got, ok := chaosResource("kind: " + kind + "\napiVersion: chaos-mesh.org/v1alpha1\n")
		assert.True(t, ok, kind)
		assert.Equal(t, want, got)
	}

	_, ok := chaosResource("kind: Workflow\n")
	assert.False(t, ok)
}

func TestHTTPRecoveryNudge(t *testing.T) {
	now := time.Now().UTC()
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "chaos-mesh.org/v1alpha1",
		"kind":       "HTTPChaos",
		"metadata": map[string]any{
			"name": "delay", "namespace": "chaos-test", "resourceVersion": "1",
			"creationTimestamp": now.Add(-10 * time.Minute).Format(time.RFC3339),
		},
		"spec": map[string]any{"duration": "7m"},
		"status": map[string]any{
			"experiment": map[string]any{"desiredPhase": "Run"},
			"conditions": []any{
				map[string]any{"type": "AllInjected", "status": "True"},
				map[string]any{"type": "AllRecovered", "status": "False"},
			},
		},
	}}
	gvr := schema.GroupVersionResource{Group: "chaos-mesh.org", Version: "v1alpha1", Resource: "httpchaos"}

	t.Run("expired run gets metadata-only retry", func(t *testing.T) {
		client := fake.NewSimpleDynamicClient(runtime.NewScheme())
		require.NoError(t, client.Tracker().Create(gvr, obj.DeepCopy(), obj.GetNamespace()))
		resource := client.Resource(gvr).Namespace(obj.GetNamespace())
		var nudge httpRecoveryNudge

		attempted, err := nudge.reconcile(context.Background(), resource, obj, now)
		require.NoError(t, err)
		require.True(t, attempted)

		updated, err := resource.Get(context.Background(), obj.GetName(), metav1.GetOptions{})
		require.NoError(t, err)
		assert.NotEmpty(t, updated.GetAnnotations()[httpRecoveryAnnotation])
		assert.Equal(t, obj.Object["spec"], updated.Object["spec"])
		assert.Equal(t, obj.Object["status"], updated.Object["status"])
		assert.Equal(t, obj.GetCreationTimestamp(), updated.GetCreationTimestamp())

		attempted, err = nudge.reconcile(context.Background(), resource, obj, now)
		require.NoError(t, err)
		assert.False(t, attempted, "do not nudge every poll")
	})

	t.Run("failed patches are bounded", func(t *testing.T) {
		client := fake.NewSimpleDynamicClient(runtime.NewScheme(), obj.DeepCopy())
		patches := 0
		client.PrependReactor("patch", "httpchaos", func(k8stesting.Action) (bool, runtime.Object, error) {
			patches++
			return true, nil, errors.New("No agent available")
		})
		var nudge httpRecoveryNudge
		for i := 0; i <= httpRecoveryNudgeLimit; i++ {
			attempted, err := nudge.reconcile(context.Background(), client.Resource(gvr).Namespace(obj.GetNamespace()),
				obj, now.Add(time.Duration(i)*httpRecoveryNudgeInterval))
			assert.Equal(t, i < httpRecoveryNudgeLimit, attempted)
			assert.Equal(t, i < httpRecoveryNudgeLimit, err != nil)
		}
		assert.Equal(t, httpRecoveryNudgeLimit, patches)
	})

	for name, modify := range map[string]func(*unstructured.Unstructured){
		"active": func(o *unstructured.Unstructured) { o.SetCreationTimestamp(metav1.NewTime(now)) },
		"expiry grace": func(o *unstructured.Unstructured) {
			o.SetCreationTimestamp(metav1.NewTime(now.Add(-7 * time.Minute)))
		},
		"missing timestamp": func(o *unstructured.Unstructured) { o.SetCreationTimestamp(metav1.Time{}) },
		"missing duration":  func(o *unstructured.Unstructured) { delete(o.Object["spec"].(map[string]any), "duration") },
		"invalid duration": func(o *unstructured.Unstructured) {
			o.Object["spec"].(map[string]any)["duration"] = "invalid"
		},
		"zero duration": func(o *unstructured.Unstructured) {
			o.Object["spec"].(map[string]any)["duration"] = "0s"
		},
		"stopping": func(o *unstructured.Unstructured) {
			o.Object["status"].(map[string]any)["experiment"] = map[string]any{"desiredPhase": "Stop"}
		},
		"not injected": func(o *unstructured.Unstructured) {
			o.Object["status"].(map[string]any)["conditions"] = []any{}
		},
		"recovered": func(o *unstructured.Unstructured) {
			o.Object["status"].(map[string]any)["conditions"] = []any{
				map[string]any{"type": "AllInjected", "status": "True"},
				map[string]any{"type": "AllRecovered", "status": "True"},
			}
		},
		"workflow": func(o *unstructured.Unstructured) { o.SetKind("Workflow") },
		"deleting": func(o *unstructured.Unstructured) { ts := metav1.NewTime(now); o.SetDeletionTimestamp(&ts) },
	} {
		t.Run(name, func(t *testing.T) {
			target := obj.DeepCopy()
			modify(target)
			client := fake.NewSimpleDynamicClient(runtime.NewScheme(), target)
			var nudge httpRecoveryNudge
			attempted, err := nudge.reconcile(context.Background(), client.Resource(gvr).Namespace(obj.GetNamespace()), target, now)
			require.NoError(t, err)
			assert.False(t, attempted)
			assert.Empty(t, client.Actions())
		})
	}
}

func TestWaitForHTTPChaosRecovery(t *testing.T) {
	var gets, patches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/apis/chaos-mesh.org/v1alpha1/namespaces/chaos-test/httpchaos/delay", r.URL.Path)
		recovered := "False"
		switch r.Method {
		case http.MethodGet:
			if gets.Add(1) >= 3 {
				recovered = "True"
			}
		case http.MethodPatch:
			patches.Add(1)
			var patch map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&patch))
			assert.Len(t, patch, 1, "nudge must only patch metadata")
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": "chaos-mesh.org/v1alpha1", "kind": "HTTPChaos",
			"metadata": map[string]any{
				"name": "delay", "namespace": "chaos-test", "resourceVersion": "1",
				"creationTimestamp": time.Now().Add(-10 * time.Minute).UTC().Format(time.RFC3339),
			},
			"spec": map[string]any{"duration": "7m"},
			"status": map[string]any{
				"experiment": map[string]any{"desiredPhase": "Run"},
				"conditions": []any{
					map[string]any{"type": "AllInjected", "status": "True"},
					map[string]any{"type": "AllRecovered", "status": recovered},
				},
			},
		})
	}))
	defer server.Close()

	client, err := dynamic.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	WaitForChaosScenarioToComplete(ctx, t, client, "chaos-test", "delay", "httpchaos")

	assert.Equal(t, int32(1), patches.Load())
	assert.Equal(t, int32(3), gets.Load(), "successful nudge is not proof of recovery")
}
