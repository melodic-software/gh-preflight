package cliflags

import (
	"flag"
	"strings"
)

type StringSlice []string

func (s *StringSlice) String() string { return strings.Join(*s, ",") }

func (s *StringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func NamesSet(parsed *flag.FlagSet) map[string]bool {
	names := make(map[string]bool)
	parsed.Visit(func(f *flag.Flag) { names[f.Name] = true })
	return names
}
