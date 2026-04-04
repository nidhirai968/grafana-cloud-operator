package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type GrafanaSLOIndicator struct {
	Type   string            `json:"type"`
	Source string            `json:"source"`
	Params map[string]string `json:"params"`
}

type BurnRateRule struct {
	ShortWindow string  `json:"shortWindow"`
	LongWindow  string  `json:"longWindow"`
	Threshold   float64 `json:"threshold"`
}

type SLOAlertConfig struct {
	Enabled       bool           `json:"enabled"`
	SLOUUID       string         `json:"sloUUID,omitempty"`
	BurnRateRules []BurnRateRule `json:"burnRateRules,omitempty"`
}

type GrafanaSLOSpec struct {
	Title        string              `json:"title"`
	Description  string              `json:"description,omitempty"`
	Target       float64             `json:"target"`
	TimeWindow   string              `json:"timeWindow"`
	Labels       map[string]string   `json:"labels,omitempty"`
	Grouping     []string            `json:"grouping,omitempty"`
	DisableAlert bool                `json:"disableAlert,omitempty"`
	DryRun       bool                `json:"dryRun,omitempty"`
	Indicator    GrafanaSLOIndicator `json:"indicator"`
	Alert        *SLOAlertConfig     `json:"alert,omitempty"`
}

type GrafanaSLOStatus struct {
	SLOID     string      `json:"sloID,omitempty"`
	FolderUID string      `json:"folderUID,omitempty"`
	LastSync  metav1.Time `json:"lastSync,omitempty"`
	Synced    bool        `json:"synced"`
	Message   string      `json:"message,omitempty"`
	// +optional
	LastForceSyncAnnotation string `json:"lastForceSyncAnnotation,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status

type GrafanaSLO struct {
	metav1.TypeMeta   `json:",inline" yaml:",inline"` //nolint:revive
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   GrafanaSLOSpec   `json:"spec,omitempty"`
	Status GrafanaSLOStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

type GrafanaSLOList struct {
	metav1.TypeMeta `json:",inline"` //nolint:revive
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GrafanaSLO `json:"items"`
}

func init() {
	SchemeBuilder.Register(&GrafanaSLO{}, &GrafanaSLOList{})
}
