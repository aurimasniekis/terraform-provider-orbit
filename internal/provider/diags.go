package provider

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// conflictDetail explains a 412 that survived the automatic retry.
const conflictDetail = "The object kept changing outside Terraform while it was being written, so the update was refused to avoid " +
	"overwriting those changes. Run `terraform plan` (which refreshes) to review the difference, then apply again."

// addAPIError converts an API error into diagnostics. Field errors become
// attribute diagnostics where the field maps to an attribute; submitted
// values are never included (only locations, the server's messages, filter
// positions and the request id).
func addAPIError(diags *diag.Diagnostics, summary string, err error, fields map[string]string) {
	var e *client.Error
	if !errors.As(err, &e) {
		diags.AddError(summary, err.Error())
		return
	}
	switch e.Status {
	case http.StatusPreconditionFailed:
		diags.AddError(summary+": changed outside Terraform", conflictDetail+requestID(e))
		return
	case http.StatusUnauthorized:
		diags.AddError(summary+": not authenticated", "The API token was rejected. Check token or "+EnvToken+"."+requestID(e))
		return
	case http.StatusForbidden:
		diags.AddError(summary+": permission denied", e.Message+requestID(e))
		return
	case http.StatusConflict:
		diags.AddError(summary+": conflict", e.Message+requestID(e))
		return
	}
	if len(e.Fields) == 0 {
		diags.AddError(summary, e.Error())
		return
	}
	for _, f := range e.Fields {
		name := f.Field
		if name == "" {
			name = strings.TrimPrefix(f.Location, "body.")
		}
		text := f.Message
		if text == "" {
			text = e.Message
		}
		msg := text
		if name != "" {
			msg = name + ": " + text
		}
		if e.Code == "invalid_filter" && e.Position >= 0 {
			msg += fmt.Sprintf(" (at position %d)", e.Position)
		}
		msg += requestID(e)
		if p, ok := attrPath(fields, name); ok {
			diags.AddAttributeError(p, summary, msg)
			continue
		}
		diags.AddError(summary, msg)
	}
}

// attrPath maps a server field name to an attribute path. fields maps API
// field names to attribute names; an entry "<field>.*" set to "map" or
// "object" maps "<field>.<rest>" to a map key or a nested attribute.
func attrPath(fields map[string]string, name string) (path.Path, bool) {
	if attr, ok := fields[name]; ok {
		return path.Root(attr), true
	}
	first, rest, _ := strings.Cut(name, ".")
	attr, ok := fields[first]
	if !ok {
		return path.Empty(), false
	}
	p := path.Root(attr)
	switch fields[first+".*"] {
	case "map":
		if rest != "" {
			p = p.AtMapKey(rest)
		}
	case "object":
		if rest != "" {
			p = p.AtName(rest)
		}
	}
	return p, true
}

func requestID(e *client.Error) string {
	if e.RequestID == "" {
		return ""
	}
	return " (request " + e.RequestID + ")"
}
