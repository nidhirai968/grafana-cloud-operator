package v1alpha1

import (
	apiv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GrafanaAlertRuleSpec defines the desired state of GrafanaAlertRule.
//
// An alert is written in one of two forms:
//   - simple: query, threshold and datasourceUid; the operator builds the
//     Grafana query steps (query, reduce, threshold) itself.
//   - full: data and condition, Grafana's own query model, for anything the
//     simple form cannot express.
//
// +kubebuilder:object:generate=true
// +kubebuilder:validation:XValidation:rule="has(self.query) || has(self.data)",message="set either query and threshold (simple form) or data and condition (full form)"
// +kubebuilder:validation:XValidation:rule="!(has(self.query) && has(self.data))",message="query and data cannot both be set: use the simple form (query) or the full form (data), not both"
// +kubebuilder:validation:XValidation:rule="has(self.query) == has(self.threshold)",message="query and threshold must be set together"
// +kubebuilder:validation:XValidation:rule="!has(self.query) || has(self.datasourceUid)",message="datasourceUid is required with query"
// +kubebuilder:validation:XValidation:rule="!has(self.query) || !has(self.condition)",message="condition is set automatically with query: remove it"
// +kubebuilder:validation:XValidation:rule="!has(self.data) || has(self.condition)",message="condition is required with data"
// +kubebuilder:validation:XValidation:rule="has(self.query) || (!has(self.reducer) && !has(self.queryRange))",message="reducer and queryRange only apply to the simple form (query)"
type GrafanaAlertRuleSpec struct {
	Title  string `json:"title"`
	Folder string `json:"folder"`
	// Group is the Grafana rule group; defaults to the resource's name.
	// +optional
	Group string `json:"group,omitempty"`

	// DatasourceUID is the UID of the datasource the simple form's query
	// runs against. The full form sets a datasourceUid in each data entry.
	// +optional
	DatasourceUID string `json:"datasourceUid,omitempty"`
	// Query is a PromQL or LogQL expression (simple form).
	// +optional
	// +kubebuilder:validation:MinLength=1
	Query string `json:"query,omitempty"`
	// Threshold is the value that fires the alert (simple form).
	// +optional
	Threshold *AlertThreshold `json:"threshold,omitempty"`
	// Reducer turns the query result into one number per series before the
	// threshold is applied (simple form). Defaults to last. There is no sum:
	// it would add up every point in queryRange, so its value would depend
	// on Grafana's step; use increase() or sum_over_time() in the query.
	// +optional
	// +kubebuilder:validation:Enum=last;mean;max;min
	Reducer string `json:"reducer,omitempty"`
	// QueryRange is how far back each evaluation of the query looks, as a
	// duration such as 10m (simple form). Defaults to 10m.
	// +optional
	QueryRange string `json:"queryRange,omitempty"`

	// Condition is the refId in data whose result fires the alert (full form).
	// +optional
	Condition string `json:"condition,omitempty"`
	// Data is Grafana's list of queries and expressions (full form).
	// +optional
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:Type=object
	Data []apiv1.JSON `json:"data,omitempty"`

	// Interval is how often the rule group is evaluated. Defaults to 1m.
	// +optional
	Interval string `json:"interval,omitempty"`
	// For is how long the condition must hold before the alert fires.
	// Defaults to 5m.
	// +optional
	For string `json:"for,omitempty"`
	// NoDataState is the alert state when the query returns no data.
	// Defaults to NoData.
	// +optional
	NoDataState string `json:"noDataState,omitempty"`
	// ExecErrState is the alert state when the query fails. Defaults to Error.
	// +optional
	ExecErrState string `json:"execErrState,omitempty"`

	Annotations          map[string]string     `json:"annotations,omitempty"`
	Labels               map[string]string     `json:"labels,omitempty"`
	NotificationSettings *NotificationSettings `json:"notificationSettings,omitempty"`
	DryRun               bool                  `json:"dryRun,omitempty"`
	Pause                bool                  `json:"pause,omitempty"`
}

// AlertThreshold fires the alert when the reduced query result is above
// (gt) or below (lt) Value.
type AlertThreshold struct {
	// +kubebuilder:validation:Enum=gt;lt
	Op    string  `json:"op"`
	Value float64 `json:"value"`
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
