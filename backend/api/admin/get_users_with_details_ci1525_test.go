package admin

import (
	"net/http/httptest"
	"testing"
)

// ci#1525: the admin user list must include automated (bot) accounts unless the
// caller explicitly filters them. Hiding them by default made seeded bootstrap
// bot accounts such as `config-bot` disappear from the listing, which broke the
// `config_bootstrap_users` sandbox assertion.
func TestParseUserListFiltersAutomatedDefaultCI1525(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		want    *bool
		wantErr bool
	}{
		{name: "no param includes automated accounts", query: ""},
		{name: "true lists automated accounts only", query: "?automated=true", want: ci1525BoolPtr(true)},
		{name: "false lists human accounts only", query: "?automated=false", want: ci1525BoolPtr(false)},
		{name: "invalid value is rejected", query: "?automated=bogus", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/admin/users"+tc.query, nil)
			filters, err := parseUserListFilters(req)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error for query %q", tc.query)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for query %q: %v", tc.query, err)
			}
			switch {
			case tc.want == nil && filters.Automated != nil:
				t.Fatalf("expected no automated filter, got %v", *filters.Automated)
			case tc.want != nil && filters.Automated == nil:
				t.Fatalf("expected automated=%v, got no filter", *tc.want)
			case tc.want != nil && *filters.Automated != *tc.want:
				t.Fatalf("expected automated=%v, got %v", *tc.want, *filters.Automated)
			}
		})
	}
}

func ci1525BoolPtr(v bool) *bool { return &v }
