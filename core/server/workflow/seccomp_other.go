//go:build !(linux && (amd64 || arm64))

package workflow

func sealFileMetadata() bool { return false }
func sealedHere() bool       { return false }
