package v1alpha1

import (
	apiv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GrafanaAlertRuleSpec defines the desired state of GrafanaAlertRule
// +kubebuilder:object:generate=true
type GrafanaAlertRuleSpec struct {
	Title                string                `json:"title"`
	Folder               string                `json:"folder"`
	Group                string                `json:"group,omitempty"` // NEW
	Condition            string                `json:"condition"`
	DatasourceUID        string                `json:"datasourceUid,omitempty"` // optional: not needed for expression-only alerts
	Interval             string                `json:"interval"`
	NoDataState          string                `json:"noDataState"`
	ExecErrState         string                `json:"execErrState"`
	For                  string                `json:"for"`
	Data                 []apiv1.JSON          `json:"data"`
	Annotations          map[string]string     `json:"annotations,omitempty"`
	Labels               map[string]string     `json:"labels,omitempty"`
	NotificationSettings *NotificationSettings `json:"notificationSettings,omitempty"`
	DryRun               bool                  `json:"dryRun,omitempty"`
	Pause                bool                  `json:"pause,omitempty"` // NEW
}

// GrafanaAlertRuleStatus defines the observed state of GrafanaAlertRule
// +kubebuilder:object:generate=true
type GrafanaAlertRuleStatus struct {
	// Synced is always written, so kubectl shows false rather than nothing.
	// +optional
	Synced   bool        `json:"synced"`
	Message  string      `json:"message,omitempty"`
	LastSync metav1.Time `json:"lastSync,omitempty"`
	// +optional
	FolderUID string `json:"folderUID,omitempty"`
	// +optional
	AlertHash string `json:"alertHash,omitempty"`
	// +optional
	LastForceSyncAnnotation string `json:"lastForceSyncAnnotation,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:printcolumn:name="Synced",type=boolean,JSONPath=`.status.synced`
//+kubebuilder:printcolumn:name="Message",type=string,JSONPath=`.status.message`,priority=1
//+kubebuilder:printcolumn:name="Last Sync",type=date,JSONPath=`.status.lastSync`
//+kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

type GrafanaAlertRule struct {
	metav1.TypeMeta   `json:",inline" yaml:",inline"` //nolint:revive
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   GrafanaAlertRuleSpec   `json:"spec,omitempty"`
	Status GrafanaAlertRuleStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

type GrafanaAlertRuleList struct {
	metav1.TypeMeta `json:",inline" yaml:",inline"` //nolint:revive
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GrafanaAlertRule `json:"items"`
}

type NotificationSettings struct {
	Receiver   string `json:"receiver,omitempty"`   // direct contact point
	PolicyName string `json:"policyName,omitempty"` // notification policy
}

func init() {
	SchemeBuilder.Register(&GrafanaAlertRule{}, &GrafanaAlertRuleList{})
}
