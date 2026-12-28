package httpapi

// Groups, roles and bindings of the access model (X36.3b) are answered by the identity module through core/server/authz/accessapi.
// Without the identity module they are reported as not implemented, like the other identity operations.
func init() {
	for _, id := range []string{"listAccessGroups", "createAccessGroup", "getAccessGroup", "updateAccessGroup", "deleteAccessGroup",
		"addAccessGroupMember", "removeAccessGroupMember", "listAccessRoles", "getAccessRole", "putAccessRole", "deleteAccessRole",
		"listAccessRoleTemplates", "listAccessBindings", "putAccessBinding", "deleteAccessBinding"} {
		Planned[id] = "X36.3b"
	}
}
