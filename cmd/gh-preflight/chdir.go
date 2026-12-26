package main

import (
	"fmt"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/workdir"
)

// extractRootWorkDir parses one or more leading `git -C`-style flags
// (`-C <dir>`, `-C=<dir>`, `-C<dir>`) before the subcommand name.
// Each path is resolved sequentially relative to the previous directory and
// verified to exist as a directory.
func extractRootWorkDir(baseWorkDir string, args []string) (string, []string, error) {
	current := baseWorkDir
	i := 0
	changed := false

	for i < len(args) {
		arg := args[i]
		var dirArg string
		switch {
		case arg == "-C":
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("flag -C requires a directory path")
			}
			i++
			dirArg = args[i]
		case strings.HasPrefix(arg, "-C="):
			dirArg = strings.TrimPrefix(arg, "-C=")
		case strings.HasPrefix(arg, "-C") && len(arg) > 2:
			dirArg = arg[2:]
		default:
			goto done
		}

		next, err := workdir.ValidateDir(current, dirArg)
		if err != nil {
			return "", nil, err
		}
		current = next
		changed = true
		i++
	}

done:
	if !changed {
		return baseWorkDir, args, nil
	}
	return current, args[i:], nil
}
