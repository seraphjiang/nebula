package authz

import (
	"errors"
	"net/http"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// APIError maps an engine error to the public error shape. A hidden denial is the same 404 as a missing object (no existence
// oracle); every unexpected error is a plain 500 that carries no detail.
func APIError(err error) error {
	var d *DenialError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &d):
		switch {
		case d.Err != nil:
			return apierr.Internal()
		case d.Hidden:
			return apierr.NotFound("no such item", "It may not exist, or you may not have access to it.")
		case d.Reason == "ceiling":
			return apierr.Forbidden("insufficient_scope", "this credential is not allowed to do that", "Use a credential with more access.")
		}
		return apierr.Forbidden("forbidden_resource", "you do not have access to do that", "Ask the owner for edit access.")
	case errors.Is(err, ErrNotFound):
		return apierr.NotFound("no such item", "It may not exist, or you may not have access to it.")
	case errors.Is(err, ErrUnknownPrincipal):
		return apierr.New(http.StatusUnprocessableEntity, "unknown_principal", "that person or group cannot be added", "Check the spelling; only people and groups of this workspace can be added.")
	case errors.Is(err, ErrLookupLimit):
		return apierr.RateLimited("too many people looked up", "Wait a minute and try again.", time.Minute)
	case errors.Is(err, ErrAboveOwnLevel):
		return apierr.Forbidden("share_above_own_level", "you cannot give or take away more access than you have yourself", "Ask the owner.")
	case errors.Is(err, ErrOwnerOnly):
		return apierr.Forbidden("owner_only_grant", "only the owner can lend this access to others or take it back", "Ask the owner of the item. Access that was lent to you is yours alone.")
	case errors.Is(err, ErrOwnerOnlyRole):
		return apierr.Forbidden("owner_only_grant", "this access can be lent to a person or a group, not to a role", "Lend it to a person, or to a group made for it (local: or idp:).")
	case errors.Is(err, ErrEveryoneLimit):
		return apierr.Forbidden("sharing_limited", "this cannot be shared that way", "Everyone in the workspace can be given view or edit access only, if this kind of item allows it.")
	case errors.Is(err, ErrEveryoneWrite):
		return apierr.Forbidden("everyone_edit_not_allowed", "your administrator does not allow giving everyone edit access", "Share with a group or with named people instead.")
	case errors.Is(err, ErrBadGrant):
		return apierr.Validation("that is not a valid access entry", "Choose a person, a group or everyone, and a level of visible, read, write or manage.")
	case errors.Is(err, ErrExists):
		return apierr.Conflict("already_exists", "an item with that name already exists", "Choose another name.")
	case errors.Is(err, ErrDenied):
		return apierr.Forbidden("forbidden_resource", "you do not have access to do that", "Ask the owner for edit access.")
	}
	return apierr.Internal()
}
