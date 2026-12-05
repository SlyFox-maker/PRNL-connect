//go:build !windows

package localapi

import (
	"context"
	"os"
	"testing"
)

func TestLocalAPISocketPermissionsAreOwnerOnly(t *testing.T) {
	dir := shortLocalAPITestDir(t)
	server, err := Listen(dir, func(context.Context, Request) Response { return Response{OK: true} })
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	info, err := os.Stat(server.Endpoint())
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("socket permissions = %04o, want 0600", got)
	}
}
