package invite

import (
	"errors"
	"io"
	"os"
	"strings"
)

// WriteTokenFile creates a new file for a user-requested invitation export.
// It refuses to overwrite existing files and writes only the supplied token.
func WriteTokenFile(path, token string) error {
	path = strings.TrimSpace(path)
	if path == "" || token == "" {
		return errors.New("a destination path and invitation token are required")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(file, token+"\n"); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}
