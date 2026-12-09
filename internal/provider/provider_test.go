package provider

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/acctest"
)

// srv is the shared server for acceptance tests (nil unless TF_ACC is set).
var srv *acctest.Server

var protoV6 = map[string]func() (tfprotov6.ProviderServer, error){
	"orbit": providerserver.NewProtocol6WithError(New("test")()),
}

func TestMain(m *testing.M) {
	if os.Getenv("TF_ACC") == "" {
		os.Exit(m.Run())
	}
	var err error
	srv, err = acctest.Start(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "start orbit:", err)
		os.Exit(1)
	}
	_ = os.Setenv(EnvURL, srv.URL)
	_ = os.Setenv(EnvToken, srv.Token)
	code := m.Run()
	if code != 0 {
		fmt.Fprintln(os.Stderr, "server log tail:\n"+srv.Log())
	}
	srv.Stop()
	os.Exit(code)
}

// TestSchemasAreValid checks every resource and data source schema with the
// framework's own implementation checks (no server needed), and that every
// resource can be imported and is at schema version 0 (no state upgraders).
func TestSchemasAreValid(t *testing.T) {
	ctx := context.Background()
	p := New("test")()
	for _, f := range p.Resources(ctx) {
		r := f()
		var md resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "orbit"}, &md)
		var sr resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &sr)
		if sr.Diagnostics.HasError() {
			t.Fatalf("%s: %v", md.TypeName, sr.Diagnostics)
		}
		if diags := sr.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Fatalf("%s: %v", md.TypeName, diags)
		}
		if sr.Schema.MarkdownDescription == "" {
			t.Fatalf("%s has no description", md.TypeName)
		}
		if sr.Schema.Version != 0 {
			t.Fatalf("%s: schema version %d needs a state upgrader", md.TypeName, sr.Schema.Version)
		}
		if _, ok := r.(resource.ResourceWithImportState); !ok {
			t.Fatalf("%s does not support import", md.TypeName)
		}
		for name, a := range sr.Schema.Attributes {
			if a.GetMarkdownDescription() == "" {
				t.Errorf("%s.%s has no description", md.TypeName, name)
			}
		}
	}
	for _, f := range p.DataSources(ctx) {
		d := f()
		var md datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "orbit"}, &md)
		var sr datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &sr)
		if diags := sr.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Fatalf("%s: %v", md.TypeName, diags)
		}
		if sr.Schema.MarkdownDescription == "" {
			t.Fatalf("%s has no description", md.TypeName)
		}
	}
}
