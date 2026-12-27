package servicerules

import (
	"errors"
	"net/url"
	"strings"

	"github.com/dlclark/regexp2"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const directoryScheme = "directory"

type directoryLoader map[string]string

func (files directoryLoader) Load(address string) (any, error) {
	location, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	content, found := files[strings.TrimPrefix(location.Path, "/")]
	if !found {
		return nil, errors.New("no such file")
	}
	return jsonschema.UnmarshalJSON(strings.NewReader(content))
}

func compileSchema(files map[string]string, name string) (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.UseRegexpEngine(compileECMAScriptPattern)
	compiler.UseLoader(jsonschema.SchemeURLLoader{directoryScheme: directoryLoader(files)})
	root := url.URL{Scheme: directoryScheme, Path: "/" + name}
	return compiler.Compile(root.String())
}

type ecmaScriptPattern regexp2.Regexp

func compileECMAScriptPattern(expression string) (jsonschema.Regexp, error) {
	compiled, err := regexp2.Compile(expression, regexp2.ECMAScript)
	return (*ecmaScriptPattern)(compiled), err
}

func (p *ecmaScriptPattern) MatchString(text string) bool {
	matched, err := (*regexp2.Regexp)(p).MatchString(text)
	return err == nil && matched
}

func (p *ecmaScriptPattern) String() string { return (*regexp2.Regexp)(p).String() }
