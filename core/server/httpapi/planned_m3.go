package httpapi

// Identity operations (M3). They are answered by the auth module (core/server/auth). When that module is not
// enabled they are reported as not implemented, exactly like the other planned operations.
func init() {
	for _, id := range []string{"listTokens", "revokeToken", "rotateToken", "getMe", "listRoles", "putRole", "deleteRole",
		"listGroupMappings", "putGroupMapping", "deleteGroupMapping", "listUsers", "createUser", "updateUser", "deleteUser", "unlockUser"} {
		Planned[id] = "M3"
	}
}
