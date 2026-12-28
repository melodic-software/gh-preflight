package cliflags

import "strings"

type StringSlice []string

func (s *StringSlice) String() string { return strings.Join(*s, ",") }

func (s *StringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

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
