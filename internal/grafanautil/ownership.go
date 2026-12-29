package grafanautil

import (
	"fmt"
	"maps"
	"strings"
)

// Labels and tags the operator puts on everything it creates in Grafana.
const (
	LabelCreatedBy = "createdby"
	LabelCluster   = "cluster"
	ValueOperator  = "operator"

	// Dashboards use tags, not labels, in "key:value" form.
	TagCreatedBy     = LabelCreatedBy + ":" + ValueOperator
	TagClusterPrefix = LabelCluster + ":"
)

// Ownership describes who a resource found in Grafana belongs to.
type Ownership int

const (
	// Owned: created by the operator in this cluster. Safe to update or delete.
	Owned Ownership = iota
	// OtherCluster: created by the operator running in a different cluster.
	OtherCluster
	// NotOperator: not created by the operator at all, e.g. made by hand.
	NotOperator
)

func (o Ownership) String() string {
	switch o {
	case Owned:
		return "owned by this cluster"
	case OtherCluster:
		return "owned by another cluster"
	default:
		return "not created by the operator"
	}
}

// CheckOwnership classifies a resource from its createdby and cluster values.
// Anything that is not clearly ours is treated as someone else's.
func CheckOwnership(createdBy, cluster, clusterID string) Ownership {
	if createdBy != ValueOperator {
		return NotOperator
	}
	if cluster != clusterID {
		return OtherCluster
	}
	return Owned
}

// OwnershipFromLabels classifies a resource from a key/value label map.
func OwnershipFromLabels(labels map[string]any, clusterID string) Ownership {
	createdBy, _ := labels[LabelCreatedBy].(string)
	cluster, _ := labels[LabelCluster].(string)
	return CheckOwnership(createdBy, cluster, clusterID)
}

// OwnershipFromTags classifies a dashboard from its tag list.
func OwnershipFromTags(tags []any, clusterID string) Ownership {
	createdBy, cluster := "", ""
	for _, t := range tags {
		s, _ := t.(string)
		switch {
		case s == TagCreatedBy:
			createdBy = ValueOperator
		case strings.HasPrefix(s, TagClusterPrefix):
			cluster = strings.TrimPrefix(s, TagClusterPrefix)
		}
	}
	return CheckOwnership(createdBy, cluster, clusterID)
}

// WithOwnerLabels returns the user's labels plus the operator's ownership
// labels. The operator's labels are applied last so a user cannot override
// them and claim, or hide, ownership.
func WithOwnerLabels(user map[string]string, clusterID string) map[string]string {
	out := make(map[string]string, len(user)+2)
	maps.Copy(out, user)
	out[LabelCreatedBy] = ValueOperator
	out[LabelCluster] = clusterID
	return out
}

// WithOwnerTags returns the user's dashboard tags with any ownership tags
// removed, followed by the operator's own ownership tags.
func WithOwnerTags(user []any, clusterID string) []any {
	out := make([]any, 0, len(user)+2)
	for _, t := range user {
		if s, ok := t.(string); ok && (s == TagCreatedBy || strings.HasPrefix(s, TagClusterPrefix)) {
			continue
		}
		out = append(out, t)
	}
	return append(out, TagCreatedBy, TagClusterPrefix+clusterID)
}

// NotOwnedError explains why the operator refused to touch a resource.
func NotOwnedError(kind, uid string, o Ownership) error {
	return Permanent(fmt.Errorf("refusing to modify %s %s: it is %s", kind, uid, o))
}
