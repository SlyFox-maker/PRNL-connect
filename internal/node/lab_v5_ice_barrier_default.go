//go:build !pornaul_lab

package node

import "context"

// Standard builds have no laboratory signaling or environment interface.
func waitInteractiveV5LabCheckBarrier(context.Context) error { return nil }
