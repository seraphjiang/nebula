package builtin

import (
	"os"
	"path/filepath"
)

func writeFile(dir, s string) error {
	return os.WriteFile(filepath.Join(dir, fileName), []byte(s), 0o600)
}
