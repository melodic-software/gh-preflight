// Package cliflags holds flag helpers shared by the command slices.
package cliflags

import "strings"

// StringSlice is a flag.Value that collects every occurrence of a repeatable flag.
type StringSlice []string

// String joins the collected values with commas.
func (s *StringSlice) String() string { return strings.Join(*s, ",") }

// Set appends one occurrence of the flag.
func (s *StringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// Present reports whether name appears in args, as `name` or `name=value`, before any `--`.
func Present(args []string, name string) bool {
	prefix := name + "="
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == name || strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}
