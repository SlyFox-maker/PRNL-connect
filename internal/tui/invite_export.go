package tui

import "github.com/pornaul/pornaul/internal/invite"

func writeInvitationToken(path, token string) error {
	return invite.WriteTokenFile(path, token)
}
