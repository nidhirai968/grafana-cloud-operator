package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	GroupVersion = schema.GroupVersion{Group: "monitoring.grafana-operator.io", Version: "v1alpha1"}

	// SchemeBuilder collects the API types; each *_types.go file registers
	// its kinds from an init function.
	SchemeBuilder = &schemeBuilder{}
	AddToScheme   = SchemeBuilder.AddToScheme
)

// schemeBuilder is a minimal replacement for controller-runtime's
// deprecated scheme.Builder, built on apimachinery's runtime.SchemeBuilder.
type schemeBuilder struct {
	runtime.SchemeBuilder
}

// Register adds objects to the API group, for AddToScheme to install.
func (b *schemeBuilder) Register(objects ...runtime.Object) {
	b.SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(GroupVersion, objects...)
		metav1.AddToGroupVersion(s, GroupVersion)
		return nil
	})
}
