package client

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// specPath is the OpenAPI document vendored from the Orbit repository.
const specPath = "../../api/openapi.yaml"

// TestVendoredSpecMatchesApp compares the vendored spec with the sibling
// application checkout when it is present ($ORBIT_APP_DIR or ../orbit).
// Refresh it with `make sync-spec`, then review the client models.
func TestVendoredSpecMatchesApp(t *testing.T) {
	app := os.Getenv("ORBIT_APP_DIR")
	if app == "" {
		app = filepath.Join("..", "..", "..", "orbit")
	}
	want, err := os.ReadFile(filepath.Join(app, "api", "openapi.yaml"))
	if err != nil {
		t.Skipf("no application checkout at %s", app)
	}
	have, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, have) {
		t.Fatal("api/openapi.yaml differs from the application's spec; run `make sync-spec` and review the client models")
	}
}

type specSchema struct {
	Ref        string                `yaml:"$ref"`
	Properties map[string]specSchema `yaml:"properties"`
	Items      *specSchema           `yaml:"items"`
}

type specMedia struct {
	Schema specSchema `yaml:"schema"`
}

type specOperation struct {
	OperationID string `yaml:"operationId"`
	RequestBody struct {
		Content map[string]specMedia `yaml:"content"`
	} `yaml:"requestBody"`
	Responses map[string]struct {
		Content map[string]specMedia `yaml:"content"`
	} `yaml:"responses"`
}

type spec struct {
	Paths      map[string]map[string]specOperation `yaml:"paths"`
	Components struct {
		Schemas map[string]specSchema `yaml:"schemas"`
	} `yaml:"components"`
}

func loadSpec(t *testing.T) *spec {
	t.Helper()
	b, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	var s spec
	if err := yaml.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return &s
}

func (s *spec) resolve(sc specSchema) specSchema {
	for i := 0; sc.Ref != "" && i < 10; i++ {
		sc = s.Components.Schemas[strings.TrimPrefix(sc.Ref, "#/components/schemas/")]
	}
	return sc
}

// TestOperationsInSpec fails when an operation the provider calls is missing
// from the vendored spec, or its path or method changed.
func TestOperationsInSpec(t *testing.T) {
	s := loadSpec(t)
	for _, o := range Operations() {
		t.Run(o.ID, func(t *testing.T) {
			item, ok := s.Paths[o.Path]
			if !ok {
				t.Fatalf("path %s is not in api/openapi.yaml", o.Path)
			}
			op, ok := item[strings.ToLower(o.Method)]
			if !ok {
				t.Fatalf("%s %s is not in api/openapi.yaml", o.Method, o.Path)
			}
			if op.OperationID != o.ID {
				t.Fatalf("%s %s is operation %q, want %q", o.Method, o.Path, op.OperationID, o.ID)
			}
		})
	}
}

// checkModel checks that every JSON field of typ (including embedded
// structs) is a property of sc, recursing into nested client models.
func checkModel(t *testing.T, s *spec, typ reflect.Type, sc specSchema, where string) {
	t.Helper()
	sc = s.resolve(sc)
	if sc.Items != nil && len(sc.Properties) == 0 {
		sc = s.resolve(*sc.Items)
	}
	for i := range typ.NumField() {
		f := typ.Field(i)
		if f.Anonymous {
			checkModel(t, s, f.Type, sc, where)
			continue
		}
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		prop, ok := sc.Properties[name]
		if !ok {
			t.Errorf("%s: %s.%s has no property %q in the spec", where, typ.Name(), f.Name, name)
			continue
		}
		ft := f.Type
		for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct && ft.PkgPath() == typ.PkgPath() {
			p := s.resolve(prop)
			if p.Items != nil {
				p = s.resolve(*p.Items)
			}
			checkModel(t, s, ft, p, where+"."+name)
		}
	}
}

// TestModelsMatchSpec checks the client models against the request and
// response schemas of the operations that use them, so a renamed or removed
// API field fails here instead of silently dropping data.
func TestModelsMatchSpec(t *testing.T) {
	s := loadSpec(t)
	tests := []struct {
		op       Operation
		request  any
		response any
	}{
		{op: OpListLabelKeys, response: LabelKey{}},
		{op: OpCreateLabelKey, request: LabelKeyInput{}, response: LabelKey{}},
		{op: OpGetLabelKey, response: LabelKey{}},
		{op: OpUpdateLabelKey, request: LabelKeyInput{}, response: LabelKey{}},
		{op: OpListViews, response: View{}},
		{op: OpCreateView, request: ViewInput{}, response: View{}},
		{op: OpGetView, response: View{}},
		{op: OpUpdateView, request: ViewInput{}, response: View{}},
		{op: OpValidateFilter, request: ValidateFilterInput{}, response: ValidateFilterResult{}},
		{op: OpListViewFolders, response: Folder{}},
		{op: OpCreateViewFolder, request: FolderInput{}, response: Folder{}},
		{op: OpGetViewFolder, response: Folder{}},
		{op: OpUpdateViewFolder, request: FolderInput{}, response: Folder{}},
		{op: OpCreateOAuthClient, request: OAuthClientCreate{}, response: OAuthClientCreated{}},
		{op: OpGetOAuthClient, response: OAuthClient{}},
		{op: OpUpdateOAuthClient, request: OAuthClientPatch{}, response: OAuthClient{}},
		{op: OpRotateOAuthSecret, response: OAuthClientCreated{}},
		{op: OpListPeople, response: Person{}},
		{op: OpCreatePerson, request: PersonInput{}, response: PersonWithSecret{}},
		{op: OpGetPerson, response: Person{}},
		{op: OpUpdatePerson, request: PersonPatch{}, response: Person{}},
		{op: OpRotatePersona, response: PersonWithSecret{}},
		{op: OpCreateToken, request: TokenCreate{}, response: TokenCreated{}},
		{op: OpGetToken, response: Token{}},
		{op: OpListPulseRules, response: Rule{}},
		{op: OpCreatePulseRule, request: RuleInput{}, response: Rule{}},
		{op: OpGetPulseRule, response: Rule{}},
		{op: OpUpdatePulseRule, request: RuleInput{}, response: Rule{}},
		{op: OpDryRunPulseRule, request: DryRunInput{}, response: DryRunResult{}},
		{op: OpListItems, response: Item{}},
		{op: OpGetIntegrationsStatus, response: IntegrationsStatus{}},
	}
	for _, tt := range tests {
		t.Run(tt.op.ID, func(t *testing.T) {
			op := s.Paths[tt.op.Path][strings.ToLower(tt.op.Method)]
			if tt.request != nil {
				media, ok := op.RequestBody.Content["application/json"]
				if !ok {
					t.Fatalf("%s has no JSON request body", tt.op.ID)
				}
				checkModel(t, s, reflect.TypeOf(tt.request), media.Schema, tt.op.ID+" request")
			}
			if tt.response != nil {
				var media specMedia
				found := false
				for _, code := range []string{"200", "201"} {
					if m, ok := op.Responses[code].Content["application/json"]; ok {
						media, found = m, true
					}
				}
				if !found {
					t.Fatalf("%s has no JSON response", tt.op.ID)
				}
				sc := s.resolve(media.Schema)
				if items, ok := sc.Properties["items"]; ok && tt.op.Method == "GET" && strings.Count(tt.op.Path, "{") == 0 &&
					tt.op != OpGetIntegrationsStatus {
					sc = s.resolve(items)
				}
				checkModel(t, s, reflect.TypeOf(tt.response), sc, tt.op.ID+" response")
			}
		})
	}
}
