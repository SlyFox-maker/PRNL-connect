package invite

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteTokenFileCreatesWithoutOverwriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invitation.txt")
	token := "prnlconnect://session/v1/invite/example"
	if err := WriteTokenFile(path, token); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != token+"\n" {
		t.Fatalf("export contents = %q", contents)
	}
	if err := WriteTokenFile(path, "replacement"); err == nil {
		t.Fatal("existing token file was overwritten")
	}
	contents, err = os.ReadFile(path)
	if err != nil || string(contents) != token+"\n" {
		t.Fatalf("existing token file changed: contents=%q err=%v", contents, err)
	}
}
