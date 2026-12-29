package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GrafanaDashboardSpec defines the desired state of a dashboard
type GrafanaDashboardSpec struct {
	// Title is the dashboard's title in Grafana. It is used only when the
	// JSON in spec.json has no title of its own; otherwise the JSON title wins.
	Title  string            `json:"title"`
	Folder string            `json:"folder,omitempty"`
	Json   string            `json:"json"`
	Labels map[string]string `json:"labels,omitempty"`
	DryRun bool              `json:"dryRun,omitempty"`
}

// GrafanaDashboardStatus defines the observed state
type GrafanaDashboardStatus struct {
	// Synced is always written, so kubectl shows false rather than nothing.
	// +optional
	Synced   bool        `json:"synced"`
	Message  string      `json:"message,omitempty"`
	LastSync metav1.Time `json:"lastSync,omitempty"`
	// +optional
	FolderUID string `json:"folderUID,omitempty"`
	// +optional
	// DashboardHash is the SHA256 of the last synced dashboard spec.
	// Used for idempotency: if the spec hasn't changed, skip the Grafana API call.
	DashboardHash string `json:"dashboardHash,omitempty"`
	// +optional
	// LastForceSyncAnnotation tracks the last value of the force-sync annotation
	// so we can detect when it changes and trigger a re-sync.
	LastForceSyncAnnotation string `json:"lastForceSyncAnnotation,omitempty"`
	// +optional
	// DashboardVersion is the Grafana version number of the last save made by
	// the operator. A different version in Grafana means the dashboard was
	// edited outside the operator, and it is restored on the next resync.
	DashboardVersion int64 `json:"dashboardVersion,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Synced",type=boolean,JSONPath=`.status.synced`
// +kubebuilder:printcolumn:name="Message",type=string,JSONPath=`.status.message`,priority=1
// +kubebuilder:printcolumn:name="Last Sync",type=date,JSONPath=`.status.lastSync`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type GrafanaDashboard struct {
	// revive:disable-next-line struct-tag
	metav1.TypeMeta   `json:",inline" yaml:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   GrafanaDashboardSpec   `json:"spec,omitempty"`
	Status GrafanaDashboardStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type GrafanaDashboardList struct {
	metav1.TypeMeta `json:",inline" yaml:",inline"` //nolint:revive
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GrafanaDashboard `json:"items"`
}

func init() {
	SchemeBuilder.Register(&GrafanaDashboard{}, &GrafanaDashboardList{})
}
