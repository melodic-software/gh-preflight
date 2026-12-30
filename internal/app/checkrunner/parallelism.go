package checkrunner

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	DefaultMaxParallelChecks = 6

	EnvJobs = "GH_PREFLIGHT_JOBS"
)

func DefaultParallelism(numCPU int) int {
	if numCPU <= 1 {
		return 1
	}
	if numCPU > DefaultMaxParallelChecks {
		return DefaultMaxParallelChecks
	}
	return numCPU
}

func ParsePositiveJobs(raw string, source string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("invalid %s value %q: must be a positive integer (>= 1)", source, raw)
	}
	return n, nil
}

func ResolveParallelism(explicitJobs int, envLookup func(string) string, numCPU int) (int, error) {
	if explicitJobs < 0 {
		return 0, fmt.Errorf("invalid jobs value %d: must be a positive integer (>= 1)", explicitJobs)
	}
	if explicitJobs > 0 {
		return explicitJobs, nil
	}
	if envLookup == nil {
		envLookup = os.Getenv
	}
	if raw := envLookup(EnvJobs); strings.TrimSpace(raw) != "" {
		return ParsePositiveJobs(raw, EnvJobs)
	}
	return DefaultParallelism(numCPU), nil
}
