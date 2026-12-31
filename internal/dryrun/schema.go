package dryrun

import (
	"context"
	"fmt"
	"io/fs"
	"sync"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	apiservervalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"

	crds "github.com/nidhirai968/grafana-cloud-operator/config/crd/bases"
)

// crdSchema validates resources of one kind the way the API server does.
type crdSchema struct {
	validator  apiservervalidation.SchemaValidator
	structural *structuralschema.Structural
	cel        *cel.Validator // nil when the CRD has no CEL rules
}

var (
	schemasOnce sync.Once
	schemas     map[string]*crdSchema // by kind
	schemasErr  error
)

func loadSchemas() {
	schemas = map[string]*crdSchema{}
	files, err := fs.Glob(crds.FS, "*.yaml")
	if err != nil || len(files) == 0 {
		schemasErr = fmt.Errorf("no CRDs embedded: %v", err)
		return
	}
	for _, f := range files {
		raw, err := crds.FS.ReadFile(f)
		if err != nil {
			schemasErr = err
			return
		}
		var crd apiextensionsv1.CustomResourceDefinition
		if err := yaml.Unmarshal(raw, &crd); err != nil {
			schemasErr = fmt.Errorf("%s: %w", f, err)
			return
		}
		for _, v := range crd.Spec.Versions {
			if !v.Storage || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
				continue
			}
			var internal apiextensions.JSONSchemaProps
			if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v.Schema.OpenAPIV3Schema, &internal, nil); err != nil {
				schemasErr = fmt.Errorf("%s: %w", f, err)
				return
			}
			validator, _, err := apiservervalidation.NewSchemaValidator(&internal)
			if err != nil {
				schemasErr = fmt.Errorf("%s: %w", f, err)
				return
			}
			structural, err := structuralschema.NewStructural(&internal)
			if err != nil {
				schemasErr = fmt.Errorf("%s: %w", f, err)
				return
			}
			schemas[crd.Spec.Names.Kind] = &crdSchema{
				validator:  validator,
				structural: structural,
				cel:        cel.NewValidator(structural, true, celconfig.PerCallLimit),
			}
		}
	}
}

// validateAgainstCRD returns what the API server would reject when the
// resource is applied: missing required fields, wrong types, values outside
// an enum and the CRD's CEL rules. Unknown kinds are left to the caller.
func validateAgainstCRD(kind string, raw []byte) error {
	schemasOnce.Do(loadSchemas)
	if schemasErr != nil {
		return schemasErr
	}
	s, ok := schemas[kind]
	if !ok {
		return nil
	}
	// The API server decodes whole numbers as int64; do the same so the
	// integer checks behave identically.
	var obj map[string]any
	if err := utiljson.Unmarshal(raw, &obj); err != nil {
		return err
	}
	errs := apiservervalidation.ValidateCustomResource(nil, obj, s.validator)
	if s.cel != nil {
		celErrs, _ := s.cel.Validate(context.Background(), nil, s.structural, obj, nil, celconfig.RuntimeCELCostBudget)
		errs = append(errs, celErrs...)
	}
	if len(errs) > 0 {
		return fmt.Errorf("kubectl apply would reject this: %w", errs.ToAggregate())
	}
	return nil
}
