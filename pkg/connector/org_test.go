package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/conductorone/baton-pulumi-cloud/pkg/client"
	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/annotations"
	batonEntitlement "github.com/conductorone/baton-sdk/pkg/types/entitlement"
	batonGrant "github.com/conductorone/baton-sdk/pkg/types/grant"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type recordedOrgRequest struct {
	method string
	path   string
	role   string
}

func newTestOrgServer(t *testing.T, pages [][]client.User, recorded *[]recordedOrgRequest) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/orgs/acme/members":
			pageIdx := 0
			switch r.URL.Query().Get("continuationToken") {
			case "":
				pageIdx = 0
			case "page-2":
				pageIdx = 1
			default:
				http.Error(w, "unexpected continuation token", http.StatusBadRequest)
				return
			}

			resp := client.ListUsersResponse{}
			if pageIdx < len(pages) {
				resp.Members = pages[pageIdx]
			}
			if pageIdx+1 < len(pages) {
				resp.ContinuationToken = "page-2"
			}

			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(resp); err != nil {
				t.Errorf("encode response: %v", err)
			}

		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/orgs/acme/members/"):
			var body struct {
				Role string `json:"role"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode patch body: %v", err)
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			if recorded != nil {
				*recorded = append(*recorded, recordedOrgRequest{
					method: r.Method,
					path:   r.URL.Path,
					role:   body.Role,
				})
			}
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/orgs/acme/members/"):
			if recorded != nil {
				*recorded = append(*recorded, recordedOrgRequest{
					method: r.Method,
					path:   r.URL.Path,
				})
			}
			w.WriteHeader(http.StatusNoContent)

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
}

func newTestOrgBuilder(t *testing.T, serverURL string) *orgBuilder {
	t.Helper()

	c, err := client.NewClient("test-token", serverURL)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return newOrgBuilder(c, "acme")
}

func testUserPrincipal(login string) *v2.Resource {
	return &v2.Resource{
		Id: &v2.ResourceId{
			ResourceType: userResourceType.Id,
			Resource:     login,
		},
	}
}

func testOrgEntitlement(t *testing.T, slug string) *v2.Entitlement {
	t.Helper()

	res, err := orgResource("acme")
	if err != nil {
		t.Fatalf("orgResource: %v", err)
	}
	if slug == entitlementSlugAdmin {
		return batonEntitlement.NewPermissionEntitlement(res, slug)
	}
	return batonEntitlement.NewAssignmentEntitlement(res, slug)
}

func hasGrantAlreadyExists(annos annotations.Annotations) bool {
	var exists v2.GrantAlreadyExists
	ok, err := annos.Pick(&exists)
	return err == nil && ok
}

func hasGrantAlreadyRevoked(annos annotations.Annotations) bool {
	var revoked v2.GrantAlreadyRevoked
	ok, err := annos.Pick(&revoked)
	return err == nil && ok
}

func TestOrgBuilderGrants(t *testing.T) {
	t.Parallel()

	pages := [][]client.User{
		{
			{
				Role: roleAdmin,
				User: client.UserInfo{GithubLogin: "alice", Name: "Alice Admin"},
			},
			{
				Role: roleMember,
				User: client.UserInfo{GithubLogin: "bob", Name: "Bob Member"},
			},
		},
	}
	srv := newTestOrgServer(t, pages, nil)
	defer srv.Close()

	builder := newTestOrgBuilder(t, srv.URL)
	res, err := orgResource("acme")
	if err != nil {
		t.Fatalf("orgResource: %v", err)
	}

	grants, nextToken, _, err := builder.Grants(context.Background(), res, nil)
	if err != nil {
		t.Fatalf("Grants: %v", err)
	}
	if nextToken != "" {
		t.Fatalf("expected empty nextToken, got %q", nextToken)
	}
	if len(grants) != 3 {
		t.Fatalf("expected 3 grants (2 for admin, 1 for member), got %d", len(grants))
	}

	want := []struct {
		grantID string
		entID   string
		userID  string
		name    string
	}{
		{"org:acme:grant:alice:member", "organization:acme:member", "alice", "Alice Admin"},
		{"org:acme:grant:alice:admin", "organization:acme:admin", "alice", "Alice Admin"},
		{"org:acme:grant:bob:member", "organization:acme:member", "bob", "Bob Member"},
	}

	for i, w := range want {
		g := grants[i]
		if g.Id != w.grantID {
			t.Errorf("grants[%d].Id = %q, want %q", i, g.Id, w.grantID)
		}
		if g.Entitlement.Id != w.entID {
			t.Errorf("grants[%d].Entitlement.Id = %q, want %q", i, g.Entitlement.Id, w.entID)
		}
		if g.Principal.Id.Resource != w.userID {
			t.Errorf("grants[%d].Principal.Id.Resource = %q, want %q", i, g.Principal.Id.Resource, w.userID)
		}
		if g.Principal.DisplayName != w.name {
			t.Errorf("grants[%d].Principal.DisplayName = %q, want %q", i, g.Principal.DisplayName, w.name)
		}
	}
}

func TestOrgBuilderGrant(t *testing.T) {
	t.Parallel()

	pages := [][]client.User{
		{
			{Role: roleAdmin, User: client.UserInfo{GithubLogin: "alice"}},
		},
		{
			{Role: roleMember, User: client.UserInfo{GithubLogin: "bob"}},
		},
	}

	tests := []struct {
		name              string
		user              string
		entitlementSlug   string
		wantErrContains   string
		wantErrCode       codes.Code
		wantAlreadyExists bool
		wantRequests      []recordedOrgRequest
	}{
		{
			name:              "member grant is no-op for admin",
			user:              "alice",
			entitlementSlug:   entitlementSlugMember,
			wantAlreadyExists: true,
		},
		{
			name:              "member grant is no-op for member",
			user:              "bob",
			entitlementSlug:   entitlementSlugMember,
			wantAlreadyExists: true,
		},
		{
			name:              "admin grant is no-op for admin",
			user:              "alice",
			entitlementSlug:   entitlementSlugAdmin,
			wantAlreadyExists: true,
		},
		{
			name:            "admin grant promotes member across pages",
			user:            "bob",
			entitlementSlug: entitlementSlugAdmin,
			wantRequests: []recordedOrgRequest{
				{method: http.MethodPatch, path: "/api/orgs/acme/members/bob", role: roleAdmin},
			},
		},
		{
			name:            "admin grant for non-member returns clear error",
			user:            "charlie",
			entitlementSlug: entitlementSlugAdmin,
			wantErrContains: `user "charlie" is not a member of organization "acme"`,
			wantErrCode:     codes.FailedPrecondition,
		},
		{
			name:            "member grant for non-member returns clear error",
			user:            "charlie",
			entitlementSlug: entitlementSlugMember,
			wantErrContains: `user "charlie" is not a member of organization "acme"`,
			wantErrCode:     codes.FailedPrecondition,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var recorded []recordedOrgRequest
			srv := newTestOrgServer(t, pages, &recorded)
			defer srv.Close()

			builder := newTestOrgBuilder(t, srv.URL)
			_, annos, err := builder.Grant(context.Background(), testUserPrincipal(tc.user), testOrgEntitlement(t, tc.entitlementSlug))

			if tc.wantErrContains != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErrContains) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErrContains, err)
				}
				if tc.wantErrCode != codes.OK && status.Code(err) != tc.wantErrCode {
					t.Errorf("status.Code(err) = %v, want %v", status.Code(err), tc.wantErrCode)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if got := hasGrantAlreadyExists(annos); got != tc.wantAlreadyExists {
				t.Errorf("GrantAlreadyExists = %v, want %v", got, tc.wantAlreadyExists)
			}

			if len(recorded) != len(tc.wantRequests) {
				t.Fatalf("recorded requests = %+v, want %+v", recorded, tc.wantRequests)
			}
			for i := range tc.wantRequests {
				if recorded[i] != tc.wantRequests[i] {
					t.Errorf("request[%d] = %+v, want %+v", i, recorded[i], tc.wantRequests[i])
				}
			}
		})
	}
}

func TestOrgBuilderRevoke(t *testing.T) {
	t.Parallel()

	pages := [][]client.User{
		{
			{Role: roleAdmin, User: client.UserInfo{GithubLogin: "alice"}},
			{Role: roleMember, User: client.UserInfo{GithubLogin: "bob"}},
		},
	}

	res, err := orgResource("acme")
	if err != nil {
		t.Fatalf("orgResource: %v", err)
	}

	tests := []struct {
		name               string
		grant              *v2.Grant
		wantAlreadyRevoked bool
		wantRequests       []recordedOrgRequest
	}{
		{
			name: "revoke admin downgrades admin to member",
			grant: &v2.Grant{
				Id:          "org:acme:grant:alice:admin",
				Principal:   testUserPrincipal("alice"),
				Entitlement: testOrgEntitlement(t, entitlementSlugAdmin),
			},
			wantRequests: []recordedOrgRequest{
				{method: http.MethodPatch, path: "/api/orgs/acme/members/alice", role: roleMember},
			},
		},
		{
			name: "revoke admin matches entitlement ID even with unknown grant ID",
			grant: &v2.Grant{
				Id:          batonGrant.UnknownGrantId,
				Principal:   testUserPrincipal("alice"),
				Entitlement: testOrgEntitlement(t, entitlementSlugAdmin),
			},
			wantRequests: []recordedOrgRequest{
				{method: http.MethodPatch, path: "/api/orgs/acme/members/alice", role: roleMember},
			},
		},
		{
			name: "revoke admin matches entitlement slug when ID is empty",
			grant: &v2.Grant{
				Id:        "other-id",
				Principal: testUserPrincipal("alice"),
				Entitlement: &v2.Entitlement{
					Resource: res,
					Slug:     entitlementSlugAdmin,
				},
			},
			wantRequests: []recordedOrgRequest{
				{method: http.MethodPatch, path: "/api/orgs/acme/members/alice", role: roleMember},
			},
		},
		{
			name: "revoke admin stays compatible with legacy grant ID",
			grant: &v2.Grant{
				Id:          "org:acme:grant:alice:admin",
				Principal:   testUserPrincipal("alice"),
				Entitlement: &v2.Entitlement{},
			},
			wantRequests: []recordedOrgRequest{
				{method: http.MethodPatch, path: "/api/orgs/acme/members/alice", role: roleMember},
			},
		},
		{
			name: "revoke admin is no-op for member",
			grant: &v2.Grant{
				Id:          "org:acme:grant:bob:admin",
				Principal:   testUserPrincipal("bob"),
				Entitlement: testOrgEntitlement(t, entitlementSlugAdmin),
			},
			wantAlreadyRevoked: true,
		},
		{
			name: "revoke member removes member from org",
			grant: &v2.Grant{
				Id:          "org:acme:grant:bob:member",
				Principal:   testUserPrincipal("bob"),
				Entitlement: testOrgEntitlement(t, entitlementSlugMember),
			},
			wantRequests: []recordedOrgRequest{
				{method: http.MethodDelete, path: "/api/orgs/acme/members/bob"},
			},
		},
		{
			name: "revoke member removes admin from org",
			grant: &v2.Grant{
				Id:          "org:acme:grant:alice:member",
				Principal:   testUserPrincipal("alice"),
				Entitlement: testOrgEntitlement(t, entitlementSlugMember),
			},
			wantRequests: []recordedOrgRequest{
				{method: http.MethodDelete, path: "/api/orgs/acme/members/alice"},
			},
		},
		{
			name: "revoke member is no-op for non-member",
			grant: &v2.Grant{
				Id:          "org:acme:grant:charlie:member",
				Principal:   testUserPrincipal("charlie"),
				Entitlement: testOrgEntitlement(t, entitlementSlugMember),
			},
			wantAlreadyRevoked: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var recorded []recordedOrgRequest
			srv := newTestOrgServer(t, pages, &recorded)
			defer srv.Close()

			builder := newTestOrgBuilder(t, srv.URL)
			annos, err := builder.Revoke(context.Background(), tc.grant)
			if err != nil {
				t.Fatalf("Revoke: %v", err)
			}

			if got := hasGrantAlreadyRevoked(annos); got != tc.wantAlreadyRevoked {
				t.Errorf("GrantAlreadyRevoked = %v, want %v", got, tc.wantAlreadyRevoked)
			}

			if len(recorded) != len(tc.wantRequests) {
				t.Fatalf("recorded requests = %+v, want %+v", recorded, tc.wantRequests)
			}
			for i := range tc.wantRequests {
				if recorded[i] != tc.wantRequests[i] {
					t.Errorf("request[%d] = %+v, want %+v", i, recorded[i], tc.wantRequests[i])
				}
			}
		})
	}
}
