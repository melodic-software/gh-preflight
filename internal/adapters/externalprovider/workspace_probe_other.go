//go:build !unix

package externalprovider

import (
	"os/exec"
	"time"
)

func configureProbeProcessGroup(cmd *exec.Cmd) {
	cmd.WaitDelay = 200 * time.Millisecond
}
