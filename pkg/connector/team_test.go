package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/conductorone/baton-pulumi-cloud/pkg/client"
	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	batonEntitlement "github.com/conductorone/baton-sdk/pkg/types/entitlement"
)

type recordedTeamRequest struct {
	member string
	action string
}

func newTestTeamServer(t *testing.T, members []client.UserInfo, recorded *[]recordedTeamRequest) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/orgs/acme/teams/platform" {
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.Error(w, "not found", http.StatusNotFound)
			return
		}

		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(client.Team{
				Name:        "platform",
				DisplayName: "Platform",
				Members:     members,
			}); err != nil {
				t.Errorf("encode response: %v", err)
			}

		case http.MethodPatch:
			var body struct {
				Member       string `json:"member"`
				MemberAction string `json:"memberAction"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode patch body: %v", err)
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			*recorded = append(*recorded, recordedTeamRequest{
				member: body.Member,
				action: body.MemberAction,
			})
			w.WriteHeader(http.StatusNoContent)

		default:
			t.Errorf("unexpected method: %s", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}))
}

func testTeamEntitlement(t *testing.T, teamName string) *v2.Entitlement {
	t.Helper()

	res, err := teamResource(client.Team{Name: teamName, DisplayName: teamName}, nil)
	if err != nil {
		t.Fatalf("teamResource: %v", err)
	}
	return batonEntitlement.NewAssignmentEntitlement(res, "member")
}

func TestTeamBuilderGrant(t *testing.T) {
	t.Parallel()

	members := []client.UserInfo{{GithubLogin: "alice"}}

	t.Run("adds non-member", func(t *testing.T) {
		t.Parallel()

		var recorded []recordedTeamRequest
		srv := newTestTeamServer(t, members, &recorded)
		defer srv.Close()

		c, err := client.NewClient("test-token", srv.URL)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		builder := newTeamBuilder(c, "acme")

		_, annos, err := builder.Grant(context.Background(), testUserPrincipal("bob"), testTeamEntitlement(t, "platform"))
		if err != nil {
			t.Fatalf("Grant: %v", err)
		}
		if hasGrantAlreadyExists(annos) {
			t.Errorf("expected GrantAlreadyExists to be false")
		}
		if len(recorded) != 1 || recorded[0] != (recordedTeamRequest{member: "bob", action: "add"}) {
			t.Fatalf("recorded = %+v, want add bob", recorded)
		}
	})

	t.Run("no-op for existing member", func(t *testing.T) {
		t.Parallel()

		var recorded []recordedTeamRequest
		srv := newTestTeamServer(t, members, &recorded)
		defer srv.Close()

		c, err := client.NewClient("test-token", srv.URL)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		builder := newTeamBuilder(c, "acme")

		_, annos, err := builder.Grant(context.Background(), testUserPrincipal("alice"), testTeamEntitlement(t, "platform"))
		if err != nil {
			t.Fatalf("Grant: %v", err)
		}
		if !hasGrantAlreadyExists(annos) {
			t.Errorf("expected GrantAlreadyExists to be true")
		}
		if len(recorded) != 0 {
			t.Fatalf("expected no PATCH requests, got %+v", recorded)
		}
	})
}

func TestTeamBuilderRevoke(t *testing.T) {
	t.Parallel()

	members := []client.UserInfo{{GithubLogin: "alice"}}

	t.Run("removes existing member", func(t *testing.T) {
		t.Parallel()

		var recorded []recordedTeamRequest
		srv := newTestTeamServer(t, members, &recorded)
		defer srv.Close()

		c, err := client.NewClient("test-token", srv.URL)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		builder := newTeamBuilder(c, "acme")

		annos, err := builder.Revoke(context.Background(), &v2.Grant{
			Principal:   testUserPrincipal("alice"),
			Entitlement: testTeamEntitlement(t, "platform"),
		})
		if err != nil {
			t.Fatalf("Revoke: %v", err)
		}
		if hasGrantAlreadyRevoked(annos) {
			t.Errorf("expected GrantAlreadyRevoked to be false")
		}
		if len(recorded) != 1 || recorded[0] != (recordedTeamRequest{member: "alice", action: "remove"}) {
			t.Fatalf("recorded = %+v, want remove alice", recorded)
		}
	})

	t.Run("no-op for non-member", func(t *testing.T) {
		t.Parallel()

		var recorded []recordedTeamRequest
		srv := newTestTeamServer(t, members, &recorded)
		defer srv.Close()

		c, err := client.NewClient("test-token", srv.URL)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		builder := newTeamBuilder(c, "acme")

		annos, err := builder.Revoke(context.Background(), &v2.Grant{
			Principal:   testUserPrincipal("bob"),
			Entitlement: testTeamEntitlement(t, "platform"),
		})
		if err != nil {
			t.Fatalf("Revoke: %v", err)
		}
		if !hasGrantAlreadyRevoked(annos) {
			t.Errorf("expected GrantAlreadyRevoked to be true")
		}
		if len(recorded) != 0 {
			t.Fatalf("expected no PATCH requests, got %+v", recorded)
		}
	})
}
