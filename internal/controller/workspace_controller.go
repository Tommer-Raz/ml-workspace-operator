/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"fmt"
	appsv1 "k8s.io/api/apps/v1" // For Deployments
	corev1 "k8s.io/api/core/v1" // For Pods and Containers
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1" // For Metadata
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"k8s.io/metrics/pkg/client/clientset/versioned"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"time"

	computev1alpha1 "github.com/Tommer-Raz/ml-workspace-operator.git/api/v1alpha1"
)

// WorkspaceReconciler reconciles a Workspace object
type WorkspaceReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	MetricsClient    *versioned.Clientset
	IdleCheckWindow  int
	IdleCpuThreshold int
	IdleMemThreshold int
}

// +kubebuilder:rbac:groups=compute.mlops.io,resources=workspaces,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=compute.mlops.io,resources=workspaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=compute.mlops.io,resources=workspaces/finalizers,verbs=update
// +kubebuilder:rbac:groups=metrics.k8s.io,resources=pods,verbs=get;list;watch

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// TODO(user): Modify the Reconcile function to compare the state specified by
// the Workspace object against the actual cluster state, and then
// perform operations to make the cluster state reflect the state specified by
// the user.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.21.0/pkg/reconcile
func (r *WorkspaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	// Fetch the Workspace instance from the cluster
	workspace := &computev1alpha1.Workspace{}
	if err := r.Get(ctx, req.NamespacedName, workspace); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// INITIALIZE STATUS (Time, Phase, URL)
	now := metav1.Now()
	changed := false
	if workspace.Status.LastActivityTime == nil {
		workspace.Status.LastActivityTime = &now
		workspace.Status.IdleCheckStartTime = &now
		workspace.Status.Phase = "Pending"
		workspace.Status.URL = "Initializing..."
		changed = true
	}

	if changed {
		if err := r.Status().Update(ctx, workspace); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	// Check if the Deployment already exists
	found := &appsv1.Deployment{}
	err := r.Get(ctx, types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}, found)

	if err != nil && client.IgnoreNotFound(err) == nil {
		// 3. Deployment doesn't exist, let's create it!
		log.Info("Creating a new Deployment", "Deployment.Namespace", workspace.Namespace, "Deployment.Name", workspace.Name)
		dep := r.deploymentForWorkspace(workspace)
		if err := r.Create(ctx, dep); err != nil {
			log.Error(err, "Failed to create new Deployment")
			return ctrl.Result{}, err
		}
		// Deployment created successfully - return and requeue
		return ctrl.Result{Requeue: true}, nil
	} else if err != nil {
		return ctrl.Result{}, err
	}

	// 4. Check if the Service exists
	svc := &corev1.Service{}
	err = r.Get(ctx, types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}, svc)
	if err != nil && client.IgnoreNotFound(err) == nil {
		log.Info("Creating a new Service", "Service.Namespace", workspace.Namespace, "Service.Name", workspace.Name)
		svc := r.serviceForWorkspace(workspace)
		if err := r.Create(ctx, svc); err != nil {
			log.Error(err, "Failed to create new Service")
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	// 5. THE UNIFIED BRAIN (Wake-up + Reaper + Scaling Decision)
	desiredActive := workspace.Spec.Active
	var targetReplicas int32 = 0

	// Check if we are manually waking up from Idle
	if workspace.Spec.Active && workspace.Status.Phase == "Idled" {
		log.Info("🌟 Manual wake-up! Resetting timer.")
		workspace.Status.LastActivityTime = &now
		workspace.Status.IdleCheckStartTime = &now
		workspace.Status.PeakCpuPercent = 0
		workspace.Status.PeakMemoryPercent = 0
		workspace.Status.Phase = "Pending"
		// We update status immediately to move out of 'Idled' and reset clock
		if err := r.Status().Update(ctx, workspace); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	// Reaper Logic: Only if active, check if we've timed out OR resource-based idle
	timeBasedIdle := false
	idleDuration := now.Sub(workspace.Status.LastActivityTime.Time).Minutes()
	if workspace.Spec.Active && idleDuration >= float64(workspace.Spec.MaxIdleTime) {
		log.Info("⏰ Idle timeout! Deactivating...")
		timeBasedIdle = true
		desiredActive = false
	}

	// Resource-based idle detection (if not already idle by time)
	if workspace.Spec.Active && !timeBasedIdle && found.Status.AvailableReplicas > 0 {
		var cpuLimit, memLimit resource.Quantity

		if workspace.Spec.CPU != "" {
			cpuLimit = resource.MustParse(workspace.Spec.CPU)
		} else {
			cpuLimit = resource.MustParse("1")
		}

		if workspace.Spec.Memory != "" {
			memLimit = resource.MustParse(workspace.Spec.Memory)
		} else {
			memLimit = resource.MustParse("2Gi")
		}

		podMetrics, err := r.getPodMetrics(ctx, workspace.Namespace, workspace.Name)
		if err != nil {
			log.V(1).Info("Failed to get pod metrics", "error", err)
		} else if podMetrics != nil {
			cpuPercent, memPercent := r.calculateResourcePercentages(podMetrics, cpuLimit, memLimit)

			// Initialize or reset idle check window
			if workspace.Status.IdleCheckStartTime == nil {
				workspace.Status.IdleCheckStartTime = &now
			}

			// Update peak percentages
			if cpuPercent > workspace.Status.PeakCpuPercent {
				workspace.Status.PeakCpuPercent = cpuPercent
			}
			if memPercent > workspace.Status.PeakMemoryPercent {
				workspace.Status.PeakMemoryPercent = memPercent
			}

			// Persist peak values so they accumulate across reconciliation cycles
			if err := r.Status().Update(ctx, workspace); err != nil {
				log.Error(err, "Failed to update workspace status with peak metrics")
				return ctrl.Result{}, err
			}

			windowDuration := now.Sub(workspace.Status.IdleCheckStartTime.Time).Minutes()
			windowComplete := windowDuration >= float64(r.IdleCheckWindow)

			belowCpuThreshold := workspace.Status.PeakCpuPercent < int32(r.IdleCpuThreshold)
			belowMemThreshold := workspace.Status.PeakMemoryPercent < int32(r.IdleMemThreshold)

			if windowComplete && belowCpuThreshold && belowMemThreshold {
				log.Info("📉 Resource-based idle! Deactivating...",
					"peakCpu", workspace.Status.PeakCpuPercent,
					"peakMem", workspace.Status.PeakMemoryPercent,
					"windowMinutes", windowDuration)
				desiredActive = false
			} else if windowComplete {
				// Reset window after each check period
				workspace.Status.IdleCheckStartTime = &now
				workspace.Status.PeakCpuPercent = 0
				workspace.Status.PeakMemoryPercent = 0
			}

			log.V(1).Info("Resource metrics",
				"cpuPercent", cpuPercent,
				"memPercent", memPercent,
				"peakCpu", workspace.Status.PeakCpuPercent,
				"peakMem", workspace.Status.PeakMemoryPercent,
				"windowDuration", windowDuration)
		}
	}

	// 6. SYNC SPEC (Update the Switch)
	if workspace.Spec.Active != desiredActive {
		workspace.Spec.Active = desiredActive
		if err := r.Update(ctx, workspace); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// 7. SYNC DEPLOYMENT (Scale the Pod)
	if workspace.Spec.Active {
		targetReplicas = 1
	}
	if *found.Spec.Replicas != targetReplicas {
		found.Spec.Replicas = &targetReplicas
		if err := r.Update(ctx, found); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// 8. FINAL STATUS SYNC (Phase and URL)
	newPhase := ""
	newURL := ""

	if !workspace.Spec.Active {
		newPhase = "Idled"
		newURL = "Inactive"
	} else if found.Status.AvailableReplicas > 0 {
		newPhase = "Ready"
		newURL = fmt.Sprintf("http://%s.%s.svc.cluster.local:8888", workspace.Name, workspace.Namespace)
	} else {
		newPhase = "Pending"
		newURL = "Starting..."
	}

	if workspace.Status.Phase != newPhase || workspace.Status.URL != newURL {
		workspace.Status.Phase = newPhase
		workspace.Status.URL = newURL
		if err := r.Status().Update(ctx, workspace); err != nil {
			return ctrl.Result{}, err
		}
	}

	// 9. THE ALARM CLOCK
	if workspace.Spec.Active {
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	return ctrl.Result{}, nil
}

func (r *WorkspaceReconciler) deploymentForWorkspace(m *computev1alpha1.Workspace) *appsv1.Deployment {
	ls := map[string]string{"app": m.Name}
	replicas := int32(1)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      m.Name,
			Namespace: m.Namespace,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{
				MatchLabels: ls,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: ls,
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Image: m.Spec.Image, // Using the image from our CRD!
						Name:  "workspace",
						Ports: []corev1.ContainerPort{{
							ContainerPort: 8888,
							Name:          "notebook",
						}},
					}},
				},
			},
		},
	}

	// Crucial: This tells K8s that if the Workspace is deleted, delete this Deployment too!
	ctrl.SetControllerReference(m, dep, r.Scheme)
	return dep
}
func (r *WorkspaceReconciler) serviceForWorkspace(m *computev1alpha1.Workspace) *corev1.Service {
	ls := map[string]string{"app": m.Name}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      m.Name,
			Namespace: m.Namespace,
		},
		Spec: corev1.ServiceSpec{
			Selector: ls,
			Ports: []corev1.ServicePort{{
				Port:       8888,
				TargetPort: intstr.FromInt(8888),
				Name:       "http",
			}},
			Type: corev1.ServiceTypeClusterIP,
		},
	}

	// Link it to the Workspace CRD so it's deleted automatically later
	ctrl.SetControllerReference(m, svc, r.Scheme)
	return svc
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&computev1alpha1.Workspace{}).
		Named("workspace").
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Complete(r)
}

func (r *WorkspaceReconciler) getPodMetrics(ctx context.Context, namespace, workspaceName string) (*metricsv1beta1.PodMetrics, error) {
	podMetrics, err := r.MetricsClient.MetricsV1beta1().PodMetricses(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app=" + workspaceName,
	})
	if err != nil {
		return nil, err
	}

	if len(podMetrics.Items) > 0 {
		return &podMetrics.Items[0], nil
	}
	return nil, nil
}

func (r *WorkspaceReconciler) calculateResourcePercentages(podMetrics *metricsv1beta1.PodMetrics, cpuLimit, memLimit resource.Quantity) (cpuPercent, memPercent int32) {
	if podMetrics == nil || len(podMetrics.Containers) == 0 {
		return 0, 0
	}

	var maxCpu, maxMem int64
	for _, container := range podMetrics.Containers {
		cpu := container.Usage.Cpu().MilliValue()
		mem := container.Usage.Memory().Value()
		if cpu > maxCpu {
			maxCpu = cpu
		}
		if mem > maxMem {
			maxMem = mem
		}
	}

	if cpuLimit.MilliValue() > 0 {
		cpuPercent = int32((maxCpu * 100) / cpuLimit.MilliValue())
	}
	if memLimit.Value() > 0 {
		memPercent = int32((maxMem * 100) / memLimit.Value())
	}

	return cpuPercent, memPercent
}
