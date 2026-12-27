package checkrunner

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	// DefaultMaxParallelChecks bounds default check concurrency so multi-threaded
	// linters do not oversubscribe multi-core hosts.
	DefaultMaxParallelChecks = 6

	// EnvJobs is the environment variable that configures check concurrency when
	// no explicit jobs override is provided.
	EnvJobs = "GH_PREFLIGHT_JOBS"
)

// DefaultParallelism returns the bounded default check concurrency for a host
// with numCPU logical CPUs: min(numCPU, DefaultMaxParallelChecks), with a floor of 1.
func DefaultParallelism(numCPU int) int {
	if numCPU <= 1 {
		return 1
	}
	if numCPU > DefaultMaxParallelChecks {
		return DefaultMaxParallelChecks
	}
	return numCPU
}

// ParsePositiveJobs parses raw as a base-10 positive integer (>= 1), returning a
// descriptive error referencing source when invalid.
func ParsePositiveJobs(raw string, source string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("invalid %s value %q: must be a positive integer (>= 1)", source, raw)
	}
	return n, nil
}

// ResolveParallelism resolves check worker concurrency using the precedence:
// explicit jobs (> 0) > GH_PREFLIGHT_JOBS env var > DefaultParallelism(numCPU).
// Negative explicitJobs or non-positive/unparseable GH_PREFLIGHT_JOBS values fail with an error.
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
