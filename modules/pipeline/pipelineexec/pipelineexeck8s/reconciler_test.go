package pipelineexeck8s

import (
	"context"
	"testing"
	"time"

	"github.com/go-pnp/go-pnp/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synclet-io/synclet/modules/pipeline/pipelineexec"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// mockResourceChecker records calls for verification.
type mockResourceChecker struct {
	activeJobs  map[string]bool
	activeTasks map[string]bool
	completions []pipelineexec.ReportCompletionParams
}

func (m *mockResourceChecker) IsJobActive(_ context.Context, jobID string) (bool, error) {
	if m.activeJobs != nil {
		return m.activeJobs[jobID], nil
	}

	return false, nil
}

func (m *mockResourceChecker) IsTaskActive(_ context.Context, taskID string) (bool, error) {
	if m.activeTasks != nil {
		return m.activeTasks[taskID], nil
	}

	return false, nil
}

func (m *mockResourceChecker) ReportCompletion(_ context.Context, params pipelineexec.ReportCompletionParams) error {
	m.completions = append(m.completions, params)

	return nil
}

// noopDelegate is a no-op logging delegate for tests.
type noopDelegate struct{}

func (noopDelegate) Info(context.Context, string, ...interface{})         {}
func (noopDelegate) Warn(context.Context, string, ...interface{})         {}
func (noopDelegate) Debug(context.Context, string, ...interface{})        {}
func (noopDelegate) Error(context.Context, string, ...interface{})        {}
func (d noopDelegate) WithFields(map[string]interface{}) logging.Delegate { return d }
func (d noopDelegate) WithField(string, interface{}) logging.Delegate     { return d }
func (d noopDelegate) WithError(error) logging.Delegate                   { return d }
func (d noopDelegate) Named(string) logging.Delegate                      { return d }
func (d noopDelegate) SkipCallers(int) logging.Delegate                   { return d }

const (
	testOwner = "executor-0"
	jobID1    = "11111111-1111-1111-1111-111111111111"
	jobID2    = "22222222-2222-2222-2222-222222222222"
	jobID3    = "33333333-3333-3333-3333-333333333333"
)

func newTestReconciler(client *fake.Clientset, checker *mockResourceChecker) *ResourceCleaner {
	return NewReconciler(client, "default", testOwner, checker, 5*time.Minute, &logging.Logger{Delegate: noopDelegate{}})
}

func TestReconcileSyncJob_ImagePullBackOff(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeJobs: map[string]bool{jobID1: true},
	}

	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	// Create K8s Job with sync-job label.
	_, err := client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "k8s-job-1",
			Namespace:         "default",
			CreationTimestamp: oldTime,
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": jobID1},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	// Create pod with ImagePullBackOff status.
	_, err = client.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "k8s-job-1-pod",
			Namespace: "default",
			Labels:    map[string]string{"synclet.io/job": "k8s-job-1"},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "source",
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason: "ImagePullBackOff",
						},
					},
				},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	r := newTestReconciler(client, checker)
	r.Reconcile(ctx, true)

	// Verify FailJob was called with ImagePullBackOff reason.
	require.Len(t, checker.completions, 1)
	assert.Equal(t, jobID1, checker.completions[0].JobID.String())
	assert.Contains(t, checker.completions[0].ErrorMessage, "ImagePullBackOff")
	assert.Contains(t, checker.completions[0].ErrorMessage, "source")

	// Verify K8s job was deleted.
	_, err = client.BatchV1().Jobs("default").Get(ctx, "k8s-job-1", metav1.GetOptions{})
	assert.Error(t, err, "K8s job should have been deleted")
}

func TestReconcileSyncJob_ErrImagePull(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeJobs: map[string]bool{jobID2: true},
	}

	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	_, err := client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "k8s-job-2",
			Namespace:         "default",
			CreationTimestamp: oldTime,
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": jobID2},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = client.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "k8s-job-2-pod",
			Namespace: "default",
			Labels:    map[string]string{"synclet.io/job": "k8s-job-2"},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "destination",
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason: "ErrImagePull",
						},
					},
				},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	r := newTestReconciler(client, checker)
	r.Reconcile(ctx, true)

	require.Len(t, checker.completions, 1)
	assert.Equal(t, jobID2, checker.completions[0].JobID.String())
	assert.Contains(t, checker.completions[0].ErrorMessage, "ErrImagePull")
	assert.Contains(t, checker.completions[0].ErrorMessage, "destination")

	_, err = client.BatchV1().Jobs("default").Get(ctx, "k8s-job-2", metav1.GetOptions{})
	assert.Error(t, err, "K8s job should have been deleted")
}

func TestReconcileSyncJob_InitContainerImagePullBackOff(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeJobs: map[string]bool{jobID3: true},
	}

	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	_, err := client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "k8s-job-3",
			Namespace:         "default",
			CreationTimestamp: oldTime,
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": jobID3},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = client.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "k8s-job-3-pod",
			Namespace: "default",
			Labels:    map[string]string{"synclet.io/job": "k8s-job-3"},
		},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "init-sidecar",
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason: "ImagePullBackOff",
						},
					},
				},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	r := newTestReconciler(client, checker)
	r.Reconcile(ctx, true)

	require.Len(t, checker.completions, 1)
	assert.Contains(t, checker.completions[0].ErrorMessage, "ImagePullBackOff")
	assert.Contains(t, checker.completions[0].ErrorMessage, "init-sidecar")
}

func TestReconciler_OrphanSyncJobCleanup(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeJobs: map[string]bool{"active-job": true},
	}

	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	// Create an orphan K8s job (DB job not active, old enough).
	_, err := client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "orphan-k8s-job",
			Namespace:         "default",
			CreationTimestamp: oldTime,
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": "orphan-job-id"},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	// Create a running pod for the orphan job.
	_, err = client.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orphan-k8s-job-pod",
			Namespace: "default",
			Labels:    map[string]string{"synclet.io/job": "orphan-k8s-job"},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	// Create an active K8s job (DB job active, old enough).
	_, err = client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "active-k8s-job",
			Namespace:         "default",
			CreationTimestamp: oldTime,
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": "active-job"},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = client.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "active-k8s-job-pod",
			Namespace: "default",
			Labels:    map[string]string{"synclet.io/job": "active-k8s-job"},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	// Create a recent K8s job whose DB job is still active and whose pod has failed.
	checker.activeJobs[jobID3] = true
	_, err = client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "recent-k8s-job",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(time.Now()),
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": jobID3},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = client.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "recent-k8s-job-pod",
			Namespace: "default",
			Labels:    map[string]string{"synclet.io/job": "recent-k8s-job"},
		},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	r := newTestReconciler(client, checker)
	r.Reconcile(ctx, true)

	// Orphan job should be deleted.
	_, err = client.BatchV1().Jobs("default").Get(ctx, "orphan-k8s-job", metav1.GetOptions{})
	require.Error(t, err, "orphan K8s job should have been deleted")

	// Active job should still exist.
	_, err = client.BatchV1().Jobs("default").Get(ctx, "active-k8s-job", metav1.GetOptions{})
	require.NoError(t, err, "active K8s job should NOT have been deleted")

	// A failed pod fails its job whatever the job's age.
	_, err = client.BatchV1().Jobs("default").Get(ctx, "recent-k8s-job", metav1.GetOptions{})
	require.Error(t, err, "K8s job of the failed pod should have been deleted")
	require.Len(t, checker.completions, 1)
	assert.Contains(t, checker.completions[0].ErrorMessage, "pod failed")
}

func TestReconciler_DeletesInactiveSyncJobWithinGrace(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeJobs: map[string]bool{},
	}

	_, err := client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "cancelled-k8s-job",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(time.Now()),
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": "cancelled-job"},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = client.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cancelled-k8s-job-pod",
			Namespace: "default",
			Labels:    map[string]string{"synclet.io/job": "cancelled-k8s-job"},
		},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	newTestReconciler(client, checker).Reconcile(ctx, true)

	_, err = client.BatchV1().Jobs("default").Get(ctx, "cancelled-k8s-job", metav1.GetOptions{})
	require.Error(t, err, "K8s job of an inactive DB job should be deleted without grace")
	assert.Empty(t, checker.completions, "inactive job must not be failed")
}

func TestReconciler_CleansOrphanedSyncSecrets(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeJobs: map[string]bool{},
	}

	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	_, err := client.CoreV1().Secrets("default").Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "synclet-sync-job-1",
			Namespace:         "default",
			CreationTimestamp: oldTime,
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": jobID1},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	r := newTestReconciler(client, checker)
	r.Reconcile(ctx, true)

	_, err = client.CoreV1().Secrets("default").Get(ctx, "synclet-sync-job-1", metav1.GetOptions{})
	assert.Error(t, err, "orphan sync secret should have been deleted")
}

func TestReconciler_KeepsSyncSecretForActiveJob(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeJobs: map[string]bool{jobID2: true},
	}

	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	_, err := client.CoreV1().Secrets("default").Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "synclet-sync-job-2",
			Namespace:         "default",
			CreationTimestamp: oldTime,
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": jobID2},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	r := newTestReconciler(client, checker)
	r.Reconcile(ctx, true)

	_, err = client.CoreV1().Secrets("default").Get(ctx, "synclet-sync-job-2", metav1.GetOptions{})
	assert.NoError(t, err, "sync secret for active job should NOT have been deleted")
}

func TestReconciler_CleansOrphanedTaskSecrets(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeTasks: map[string]bool{},
	}

	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	_, err := client.CoreV1().Secrets("default").Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "synclet-task-check-123",
			Namespace:         "default",
			CreationTimestamp: oldTime,
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/task": "task-1"},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	r := newTestReconciler(client, checker)
	r.Reconcile(ctx, true)

	_, err = client.CoreV1().Secrets("default").Get(ctx, "synclet-task-check-123", metav1.GetOptions{})
	assert.Error(t, err, "orphan task secret should have been deleted")
}

func TestReconciler_GracePeriodApplies(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{
		activeJobs: map[string]bool{},
	}

	// Create a recent sync Secret (within grace period).
	_, err := client.CoreV1().Secrets("default").Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "synclet-sync-recent",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(time.Now()),
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": "recent-job"},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	rec := newTestReconciler(client, checker)

	// Reconcile with grace should NOT delete the recent secret.
	rec.Reconcile(ctx, true)
	_, err = client.CoreV1().Secrets("default").Get(ctx, "synclet-sync-recent", metav1.GetOptions{})
	require.NoError(t, err, "recent sync secret should NOT have been deleted (grace period)")

	// Reconcile without grace (startup) SHOULD delete it.
	rec.Reconcile(ctx, false)
	_, err = client.CoreV1().Secrets("default").Get(ctx, "synclet-sync-recent", metav1.GetOptions{})
	assert.Error(t, err, "recent sync secret should have been deleted by startup reconcile")
}

func TestReconciler_HandlesOnlyOwnJobs(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{}
	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	owners := map[string]map[string]string{
		"own":       {pipelineexec.OwnerLabel: testOwner},
		"other":     {pipelineexec.OwnerLabel: "executor-1"},
		"unlabeled": {},
	}

	for name, labels := range owners {
		syncLabels := map[string]string{"synclet.io/sync-job": "job-" + name}
		taskLabels := map[string]string{"synclet.io/task": "task-" + name}

		for k, v := range labels {
			syncLabels[k] = v
			taskLabels[k] = v
		}

		for _, meta := range []metav1.ObjectMeta{
			{Name: "sync-" + name, Namespace: "default", CreationTimestamp: oldTime, Labels: syncLabels},
			{Name: "task-" + name, Namespace: "default", CreationTimestamp: oldTime, Labels: taskLabels},
		} {
			_, err := client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{ObjectMeta: meta}, metav1.CreateOptions{})
			require.NoError(t, err)

			_, err = client.CoreV1().Secrets("default").Create(ctx, &corev1.Secret{ObjectMeta: meta}, metav1.CreateOptions{})
			require.NoError(t, err)
		}
	}

	newTestReconciler(client, checker).Reconcile(ctx, true)

	for name := range owners {
		for _, resource := range []string{"sync-" + name, "task-" + name} {
			_, jobErr := client.BatchV1().Jobs("default").Get(ctx, resource, metav1.GetOptions{})
			_, secretErr := client.CoreV1().Secrets("default").Get(ctx, resource, metav1.GetOptions{})

			if name == "own" {
				require.Error(t, jobErr, "own Job %s should have been deleted", resource)
				require.Error(t, secretErr, "own Secret %s should have been deleted", resource)
			} else {
				require.NoError(t, jobErr, "Job %s of another owner should survive", resource)
				require.NoError(t, secretErr, "Secret %s of another owner should survive", resource)
			}
		}
	}
}

func TestReconciler_CleansEveryAttemptSecretOfFinishedJob(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	runner := newTestSyncRunner(client)
	runner.namespace = "default"

	for _, state := range []string{`{"cursor":"a"}`, `{"cursor":"b"}`} {
		_, err := runner.LaunchSync(ctx, retrySyncOptions(jobID1, []byte(state)))
		require.NoError(t, err)
	}

	secrets, err := client.CoreV1().Secrets("default").List(ctx, metav1.ListOptions{LabelSelector: "synclet.io/sync-job=" + jobID1})
	require.NoError(t, err)
	require.Len(t, secrets.Items, 2, "each attempt has its own sync secret")

	checker := &mockResourceChecker{activeJobs: map[string]bool{}}
	newTestReconciler(client, checker).Reconcile(ctx, true)

	secrets, err = client.CoreV1().Secrets("default").List(ctx, metav1.ListOptions{LabelSelector: "synclet.io/sync-job=" + jobID1})
	require.NoError(t, err)
	assert.Empty(t, secrets.Items, "every secret of a finished job should have been removed")
}

func TestReconciler_ExecutorsInOneNamespaceKeepEachOthersResources(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	oldTime := metav1.NewTime(time.Now().Add(-30 * time.Minute))

	for _, owner := range []string{"a", "b"} {
		for _, meta := range []metav1.ObjectMeta{
			{Name: "sync-" + owner, Namespace: "default", CreationTimestamp: oldTime, Labels: map[string]string{pipelineexec.OwnerLabel: owner, "synclet.io/sync-job": "job-" + owner}},
			{Name: "task-" + owner, Namespace: "default", CreationTimestamp: oldTime, Labels: map[string]string{pipelineexec.OwnerLabel: owner, "synclet.io/task": "task-" + owner}},
		} {
			_, err := client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{ObjectMeta: meta}, metav1.CreateOptions{})
			require.NoError(t, err)

			_, err = client.CoreV1().Secrets("default").Create(ctx, &corev1.Secret{ObjectMeta: meta}, metav1.CreateOptions{})
			require.NoError(t, err)
		}
	}

	checker := &mockResourceChecker{activeJobs: map[string]bool{}, activeTasks: map[string]bool{}}
	NewReconciler(client, "default", "b", checker, 5*time.Minute, &logging.Logger{Delegate: noopDelegate{}}).Reconcile(ctx, false)

	for _, owner := range []string{"a", "b"} {
		for _, resource := range []string{"sync-" + owner, "task-" + owner} {
			_, jobErr := client.BatchV1().Jobs("default").Get(ctx, resource, metav1.GetOptions{})
			_, secretErr := client.CoreV1().Secrets("default").Get(ctx, resource, metav1.GetOptions{})

			if owner == "b" {
				require.Error(t, jobErr, "Job %s of the reconciling executor should have been deleted", resource)
				require.Error(t, secretErr, "Secret %s of the reconciling executor should have been deleted", resource)
			} else {
				require.NoError(t, jobErr, "Job %s of the other executor should survive", resource)
				require.NoError(t, secretErr, "Secret %s of the other executor should survive", resource)
			}
		}
	}
}

func createSyncJobWithPod(t *testing.T, client *fake.Clientset, name, jobID string, pod corev1.Pod) {
	t.Helper()

	ctx := context.Background()

	_, err := client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(time.Now()),
			Labels:            map[string]string{pipelineexec.OwnerLabel: testOwner, "synclet.io/sync-job": jobID},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	pod.Name = name + "-pod"
	pod.Namespace = "default"
	pod.Labels = map[string]string{"synclet.io/job": name}

	_, err = client.CoreV1().Pods("default").Create(ctx, &pod, metav1.CreateOptions{})
	require.NoError(t, err)
}

func unschedulablePod(age time.Duration) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(time.Now().Add(-age))},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{{
				Type:    corev1.PodScheduled,
				Status:  corev1.ConditionFalse,
				Reason:  corev1.PodReasonUnschedulable,
				Message: "0/20 nodes are available: 12 Insufficient cpu",
			}},
		},
	}
}

func TestReconcileSyncJobs_FailsYoungJobOnImagePullError(t *testing.T) {
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{activeJobs: map[string]bool{jobID1: true}}

	createSyncJobWithPod(t, client, "k8s-job-young", jobID1, corev1.Pod{
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "source",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"}},
		}}},
	})

	assert.Equal(t, 1, newTestReconciler(client, checker).ReconcileSyncJobs(context.Background()))

	require.Len(t, checker.completions, 1)
	assert.Equal(t, "container source: ErrImagePull", checker.completions[0].ErrorMessage)
}

func TestReconcileSyncJobs_FailsJobLeftUnscheduled(t *testing.T) {
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{activeJobs: map[string]bool{jobID1: true}}

	createSyncJobWithPod(t, client, "k8s-job-stuck", jobID1, unschedulablePod(6*time.Minute))

	assert.Equal(t, 1, newTestReconciler(client, checker).ReconcileSyncJobs(context.Background()))

	require.Len(t, checker.completions, 1)
	assert.Equal(t,
		"pod not scheduled within 5m0s: 0/20 nodes are available: 12 Insufficient cpu",
		checker.completions[0].ErrorMessage)
}

func TestReconcileSyncJobs_WaitsForNodeWithinUnschedulableTimeout(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	checker := &mockResourceChecker{activeJobs: map[string]bool{jobID1: true}}

	createSyncJobWithPod(t, client, "k8s-job-waiting", jobID1, unschedulablePod(time.Minute))

	assert.Zero(t, newTestReconciler(client, checker).ReconcileSyncJobs(ctx))
	assert.Empty(t, checker.completions)

	_, err := client.BatchV1().Jobs("default").Get(ctx, "k8s-job-waiting", metav1.GetOptions{})
	require.NoError(t, err)
}
