//go:build !unix

package cli

import (
	"context"
	"os/exec"
)

// Command при отмене останавливает распознаватель.
func Command(ctx context.Context, binary string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, binary, args...)
}
