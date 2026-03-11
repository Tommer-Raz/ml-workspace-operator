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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

// WorkspaceSpec defines the desired state of Workspace.
type WorkspaceSpec struct {
	// Image is the Docker image to run (e.g., jupyter/datascience-notebook)
	// +kubebuilder:validation:Required
	Image string `json:"image"`

	// MaxIdleTime is the timeout in minutes. If the workspace is idle longer than this, it gets reaped.
	// +kubebuilder:default:=60
	// +optional
	MaxIdleTime int32 `json:"maxIdleTime,omitempty"`

	// ResourceQuota defines the CPU/Memory limits (e.g., "2Gi" memory, "1" CPU)
	// +optional
	Memory string `json:"memory,omitempty"`

	// CPU is the CPU limit (e.g., "1" for 1 core, "2" for 2 cores)
	// +optional
	CPU string `json:"cpu,omitempty"`

	// +kubebuilder:true
	Active bool `json:"active"`
}

// WorkspaceStatus defines the observed state of Workspace.
type WorkspaceStatus struct {
	// Important: Run "make" to regenerate code after modifying this file
	// Phase tells us if the workspace is "Ready", "Starting", or "Idling"
	Phase string `json:"phase,omitempty"`

	// URL is the link the Data Scientist uses to access their notebook
	URL              string       `json:"url,omitempty"`
	LastActivityTime *metav1.Time `json:"lastActivityTime,omitempty"`

	PeakCpuPercent     int32        `json:"peakCpuPercent,omitempty"`
	PeakMemoryPercent  int32        `json:"peakMemoryPercent,omitempty"`
	IdleCheckStartTime *metav1.Time `json:"idleCheckStartTime,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// Workspace is the Schema for the workspaces API.
type Workspace struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkspaceSpec   `json:"spec,omitempty"`
	Status WorkspaceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// WorkspaceList contains a list of Workspace.
type WorkspaceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Workspace `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Workspace{}, &WorkspaceList{})
}
