package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// validateIcon runs the icon validators the way the framework does for a
// configured value.
func validateIcon(v string) diag.Diagnostics {
	var diags diag.Diagnostics
	req := validator.StringRequest{Path: path.Root("icon"), ConfigValue: types.StringValue(v)}
	for _, val := range iconValidators() {
		resp := &validator.StringResponse{}
		val.ValidateString(context.Background(), req, resp)
		diags.Append(resp.Diagnostics...)
	}
	return diags
}

func TestIconValidators(t *testing.T) {
	valid := []string{
		"", // unset: no icon
		"flame", "shopping-cart", "home", "a", "0", "bot-2",
		"-legacy", "legacy--name", "-flame", "flame-", // legacy names the server still accepts
		strings.Repeat("a", 64), // legacy maximum
		"tabler:plane", "mdi:home-variant", "simple-icons:github", "fa6-brands:github", "a:b",
		"a:" + strings.Repeat("b", 126), // exactly 128 characters
	}
	invalid := []string{
		"Flame", "shopping_cart", "shopping cart", "tabler/plane", " flame", "flame ",
		"tabler:", ":plane", "tabler:Plane", "tabler:-plane", "tabler:plane-",
		"tabler--plane:x", "a:b:c", "tabler:plane_x", "tabler:plane:",
		"a:" + strings.Repeat("b", 127), // 129 characters
		strings.Repeat("a", 129),
	}
	for _, v := range valid {
		if d := validateIcon(v); d.HasError() {
			t.Errorf("icon %q: want valid, got %v", v, d)
		}
	}
	for _, v := range invalid {
		if d := validateIcon(v); !d.HasError() {
			t.Errorf("icon %q: want invalid", v)
		}
	}
}
