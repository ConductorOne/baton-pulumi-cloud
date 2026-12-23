package connector

import (
	"context"
	"fmt"
	"strings"

	"github.com/conductorone/baton-pulumi-cloud/pkg/client"
	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/annotations"
	"github.com/conductorone/baton-sdk/pkg/connectorbuilder"
	"github.com/conductorone/baton-sdk/pkg/pagination"
	batonEntitlement "github.com/conductorone/baton-sdk/pkg/types/entitlement"
	batonGrant "github.com/conductorone/baton-sdk/pkg/types/grant"
	batonResource "github.com/conductorone/baton-sdk/pkg/types/resource"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	entitlementSlugAdmin  = "admin"
	entitlementSlugMember = "member"
	roleAdmin             = "admin"
	roleMember            = "member"
)

type orgBuilder struct {
	resourceType *v2.ResourceType
	client       *client.Client
	orgName      string
}

var _ connectorbuilder.ResourceSyncer = &orgBuilder{}
var _ connectorbuilder.ResourceProvisionerV2Limited = &orgBuilder{}

func orgResource(orgName string) (*v2.Resource, error) {
	return batonResource.NewResource(
		orgName,
		orgResourceType,
		orgName,
	)
}

func (o *orgBuilder) ResourceType(ctx context.Context) *v2.ResourceType {
	return orgResourceType
}

// List returns a single organization resource.
func (o *orgBuilder) List(ctx context.Context, parentResourceID *v2.ResourceId, _ *pagination.Token) ([]*v2.Resource, string, annotations.Annotations, error) {
	resource, err := orgResource(o.orgName)
	if err != nil {
		return nil, "", nil, fmt.Errorf("failed to create org resource: %w", err)
	}

	return []*v2.Resource{resource}, "", nil, nil
}

// formatResourceID creates a structured resource ID.
func formatResourceID(parts ...string) string {
	return strings.Join(parts, ":")
}

// Entitlements returns the entitlements available for the organization.
func (o *orgBuilder) Entitlements(_ context.Context, resource *v2.Resource, _ *pagination.Token) ([]*v2.Entitlement, string, annotations.Annotations, error) {
	memberEnt := batonEntitlement.NewAssignmentEntitlement(
		resource,
		entitlementSlugMember,
		batonEntitlement.WithGrantableTo(userResourceType),
		batonEntitlement.WithDescription("Member of the Pulumi organization"),
		batonEntitlement.WithDisplayName("Member"),
	)

	adminEnt := batonEntitlement.NewPermissionEntitlement(
		resource,
		entitlementSlugAdmin,
		batonEntitlement.WithGrantableTo(userResourceType),
		batonEntitlement.WithDescription("Administrator of the Pulumi organization"),
		batonEntitlement.WithDisplayName("Administrator"),
	)

	return []*v2.Entitlement{memberEnt, adminEnt}, "", nil, nil
}

func (o *orgBuilder) orgRoleGrant(resource *v2.Resource, member client.User, entSlug string) *v2.Grant {
	principalID := &v2.ResourceId{
		ResourceType: userResourceType.Id,
		Resource:     member.User.GithubLogin,
	}

	g := batonGrant.NewGrant(resource, entSlug, principalID)
	g.Id = formatResourceID("org", o.orgName, "grant", member.User.GithubLogin, entSlug)
	g.Principal.DisplayName = member.User.Name
	return g
}

func (o *orgBuilder) resolveEntitlementRole(en *v2.Entitlement) (string, error) {
	if en == nil {
		return "", status.Error(codes.InvalidArgument, "entitlement is nil")
	}

	if en.Resource != nil && en.Resource.Id != nil {
		if en.Resource.Id.ResourceType != "" && en.Resource.Id.ResourceType != orgResourceType.Id {
			return "", status.Errorf(codes.InvalidArgument, "unexpected entitlement resource type: %s", en.Resource.Id.ResourceType)
		}
		if en.Resource.Id.Resource != "" && en.Resource.Id.Resource != o.orgName {
			return "", status.Errorf(codes.InvalidArgument, "unexpected entitlement organization: %s", en.Resource.Id.Resource)
		}
	}

	adminEntID := formatResourceID(orgResourceType.Id, o.orgName, entitlementSlugAdmin)
	memberEntID := formatResourceID(orgResourceType.Id, o.orgName, entitlementSlugMember)

	if en.Id != "" {
		switch en.Id {
		case adminEntID:
			return roleAdmin, nil
		case memberEntID:
			return roleMember, nil
		default:
			return "", status.Errorf(codes.InvalidArgument, "unknown entitlement ID: %s", en.Id)
		}
	}

	switch en.Slug {
	case entitlementSlugAdmin:
		return roleAdmin, nil
	case entitlementSlugMember:
		return roleMember, nil
	default:
		return "", status.Errorf(codes.InvalidArgument, "unknown entitlement slug: %s", en.Slug)
	}
}

func (o *orgBuilder) resolveGrantRole(grant *v2.Grant) (string, error) {
	if grant.Entitlement != nil && (grant.Entitlement.Id != "" || grant.Entitlement.Slug != "") {
		return o.resolveEntitlementRole(grant.Entitlement)
	}

	if grant.Entitlement != nil && grant.Entitlement.Resource != nil && grant.Entitlement.Resource.Id != nil {
		if grant.Entitlement.Resource.Id.ResourceType != "" && grant.Entitlement.Resource.Id.ResourceType != orgResourceType.Id {
			return "", status.Errorf(codes.InvalidArgument, "unexpected entitlement resource type: %s", grant.Entitlement.Resource.Id.ResourceType)
		}
		if grant.Entitlement.Resource.Id.Resource != "" && grant.Entitlement.Resource.Id.Resource != o.orgName {
			return "", status.Errorf(codes.InvalidArgument, "unexpected entitlement organization: %s", grant.Entitlement.Resource.Id.Resource)
		}
	}

	username := grant.Principal.Id.Resource
	adminGrantID := formatResourceID("org", o.orgName, "grant", username, entitlementSlugAdmin)
	memberGrantID := formatResourceID("org", o.orgName, "grant", username, entitlementSlugMember)

	switch grant.Id {
	case adminGrantID:
		return roleAdmin, nil
	case memberGrantID:
		return roleMember, nil
	default:
		return "", status.Errorf(codes.InvalidArgument, "unknown grant ID: %s", grant.Id)
	}
}

// Grants returns the granted entitlements for users in the organization.
func (o *orgBuilder) Grants(ctx context.Context, resource *v2.Resource, pToken *pagination.Token) ([]*v2.Grant, string, annotations.Annotations, error) {
	var rv []*v2.Grant
	var annos annotations.Annotations

	var token string
	if pToken != nil {
		token = pToken.Token
	}

	resp, err := o.client.ListUsers(ctx, o.orgName, token)
	if err != nil {
		return nil, "", annos, fmt.Errorf("failed to list org members: %w", err)
	}

	for _, member := range resp.Members {
		rv = append(rv, o.orgRoleGrant(resource, member, entitlementSlugMember))
		if strings.EqualFold(member.Role, roleAdmin) {
			rv = append(rv, o.orgRoleGrant(resource, member, entitlementSlugAdmin))
		}
	}

	return rv, resp.ContinuationToken, annos, nil
}

// Grant implements the entitlement grant operation.
func (o *orgBuilder) Grant(ctx context.Context, principal *v2.Resource, entitlement *v2.Entitlement) ([]*v2.Grant, annotations.Annotations, error) {
	if principal == nil || principal.Id == nil {
		return nil, nil, status.Error(codes.InvalidArgument, "principal is nil or has nil id")
	}
	if entitlement == nil {
		return nil, nil, status.Error(codes.InvalidArgument, "entitlement is nil")
	}
	if principal.Id.ResourceType != userResourceType.Id {
		return nil, nil, status.Errorf(codes.InvalidArgument, "cannot grant org role to non-user resource type: %s", principal.Id.ResourceType)
	}
	if principal.Id.Resource == "" {
		return nil, nil, status.Error(codes.InvalidArgument, "principal resource id is empty")
	}

	role, err := o.resolveEntitlementRole(entitlement)
	if err != nil {
		return nil, nil, err
	}

	username := principal.Id.Resource
	member, err := o.client.GetUser(ctx, o.orgName, username)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to look up org member %q: %w", username, err)
	}
	if member == nil {
		return nil, nil, status.Errorf(codes.FailedPrecondition, "user %q is not a member of organization %q", username, o.orgName)
	}

	if role == roleMember {
		return nil, annotations.New(&v2.GrantAlreadyExists{}), nil
	}

	if strings.EqualFold(member.Role, roleAdmin) {
		return nil, annotations.New(&v2.GrantAlreadyExists{}), nil
	}

	if err := o.client.UpdateUserRole(ctx, o.orgName, username, roleAdmin); err != nil {
		return nil, nil, err
	}

	return nil, nil, nil
}

// Revoke implements the entitlement revoke operation.
func (o *orgBuilder) Revoke(ctx context.Context, grant *v2.Grant) (annotations.Annotations, error) {
	if grant == nil {
		return nil, status.Error(codes.InvalidArgument, "grant is nil")
	}
	if grant.Principal == nil || grant.Principal.Id == nil {
		return nil, status.Error(codes.InvalidArgument, "grant principal is nil or has nil id")
	}
	if grant.Entitlement == nil {
		return nil, status.Error(codes.InvalidArgument, "grant entitlement is nil")
	}
	if grant.Principal.Id.ResourceType != userResourceType.Id {
		return nil, status.Errorf(codes.InvalidArgument, "cannot revoke org role from non-user resource type: %s", grant.Principal.Id.ResourceType)
	}
	if grant.Principal.Id.Resource == "" {
		return nil, status.Error(codes.InvalidArgument, "grant principal resource id is empty")
	}

	role, err := o.resolveGrantRole(grant)
	if err != nil {
		return nil, err
	}

	username := grant.Principal.Id.Resource
	member, err := o.client.GetUser(ctx, o.orgName, username)
	if err != nil {
		return nil, fmt.Errorf("failed to look up org member %q: %w", username, err)
	}

	switch role {
	case roleAdmin:
		if member == nil || !strings.EqualFold(member.Role, roleAdmin) {
			return annotations.New(&v2.GrantAlreadyRevoked{}), nil
		}
		return nil, o.client.UpdateUserRole(ctx, o.orgName, username, roleMember)
	case roleMember:
		if member == nil {
			return annotations.New(&v2.GrantAlreadyRevoked{}), nil
		}
		return nil, o.client.RemoveUser(ctx, o.orgName, username)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown org role: %s", role)
	}
}

func newOrgBuilder(client *client.Client, orgName string) *orgBuilder {
	return &orgBuilder{
		resourceType: orgResourceType,
		client:       client,
		orgName:      orgName,
	}
}
