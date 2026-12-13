package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestNormaliseEmail(t *testing.T) {
	ok := []string{"dev@example.com", "  dev@example.com  ", "first.last+tag@sub.example.co"}
	for _, e := range ok {
		if _, err := normaliseEmail(e); err != nil {
			t.Errorf("normaliseEmail(%q) rejected: %v", e, err)
		}
	}
	bad := []string{"", "dev", "dev@", "dev@localhost", "Dev <dev@example.com>", "a@b.c" + strings.Repeat("c", 260)}
	for _, e := range bad {
		var in *InputError
		if _, err := normaliseEmail(e); !errors.As(err, &in) || in.Field != "email" {
			t.Errorf("normaliseEmail(%q) err = %v, want an email InputError", e, err)
		}
	}
}

func TestTenantSlug(t *testing.T) {
	tests := map[string]string{
		"Acme Corp":             "acme-corp-",
		"  Shop -- Platform! ":  "shop-platform-",
		"日本":                    "workspace-",
		strings.Repeat("a", 80): strings.Repeat("a", 40) + "-",
	}
	for name, wantPrefix := range tests {
		got, err := tenantSlug(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(got, wantPrefix) || len(got) != len(wantPrefix)+6 {
			t.Errorf("tenantSlug(%q) = %q, want %q + 6 hex chars", name, got, wantPrefix)
		}
		if len(got) > 48 {
			t.Errorf("slug %q longer than the 48 characters the database allows", got)
		}
	}
	a, _ := tenantSlug("Acme")
	b, _ := tenantSlug("Acme")
	if a == b {
		t.Error("two workspaces with the same name got the same slug")
	}
}
