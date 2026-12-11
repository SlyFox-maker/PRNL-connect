//go:build pornaul_lab && !linux

package node

import (
	"context"
	"errors"
	"os"
)

func waitInteractiveV5LabCheckBarrier(context.Context) error {
	if os.Getenv("PRNL_LAB_V5_CHECK_BARRIER_DIR") != "" {
		return errors.New("the isolated ICE barrier is only available in the Linux laboratory build")
	}
	return nil
}
