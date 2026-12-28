package cliflags

import (
	"flag"
	"maps"
	"testing"
)

func TestNamesSetReadsParsedFlagsAndNotTheirValues(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want map[string]bool
	}{
		"two dashes":             {[]string{"--title", "x"}, map[string]bool{"title": true}},
		"one dash":               {[]string{"-title", "x"}, map[string]bool{"title": true}},
		"joined value":           {[]string{"-title=x"}, map[string]bool{"title": true}},
		"empty value":            {[]string{"--title", ""}, map[string]bool{"title": true}},
		"a value like a flag":    {[]string{"--body", "--title"}, map[string]bool{"body": true}},
		"after the end of flags": {[]string{"--", "--title"}, map[string]bool{}},
	} {
		t.Run(name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			fs.String("title", "", "")
			fs.String("body", "", "")
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if got := NamesSet(fs); !maps.Equal(got, tc.want) {
				t.Fatalf("NamesSet(%q) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}
