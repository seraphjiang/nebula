package httpapi

// Operations owned by the extstore module (M1b). They are "planned" for a bare server without that module
// (501 with the milestone) and implemented when `nebula serve` registers it.
func init() {
	for _, id := range []string{"listAuditEvents", "verifyAuditChain", "installRegistryExtension", "listExtensionVersions", "stageExtensionUpdate",
		"approveExtensionUpdate", "rollbackExtension", "listRevocations", "refreshRevocations", "getStorePolicy",
		"setStorePolicy", "addTrustedKey", "removeTrustedKey"} {
		Planned[id] = "M1b"
	}
}
