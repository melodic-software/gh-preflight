package stdtools

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	bashDefaultBin  = "bash"
	bashRemediation = "Install bash and put it on PATH to check the syntax of shell code blocks."
)

var bashSyntaxRe = regexp.MustCompile(`(?m)^.*?: line (\d+): (.+)$`)

type BashParser struct {
	Binary string
}

func (p BashParser) ParseShell(ctx context.Context, script string) (*domain.ShellSyntaxError, error) {
	bin, ok := lookupBinary(cmp.Or(p.Binary, bashDefaultBin))
	if !ok {
		return nil, &domain.UnverifiedError{Reason: "bash not found on PATH", Remediation: bashRemediation}
	}
	out, err := runCommandReq(ctx, commandRequest{
		// Why: an inherited BASH_ENV or SHELLOPTS could change what bash reads, and LC_ALL fixes the language of the message.
		Env:   []string{"LC_ALL=C"},
		Stdin: []byte(script),
		Bin:   bin,
		// -n only parses. extglob is on because -n also skips a `shopt -s extglob` in the script.
		Args: []string{"--noprofile", "--norc", "-n", "-O", "extglob"},
	})
	if err != nil {
		return nil, &domain.UnverifiedError{Reason: fmt.Sprintf("bash could not be executed: %v", err), Remediation: bashRemediation}
	}
	if out.ExitCode == 0 {
		return nil, nil
	}
	for _, match := range bashSyntaxRe.FindAllStringSubmatch(strings.ReplaceAll(out.Stderr, "\r\n", "\n"), -1) {
		if strings.HasPrefix(match[2], "warning:") {
			continue
		}
		line, _ := strconv.Atoi(match[1])
		return &domain.ShellSyntaxError{Line: line, Message: match[2]}, nil
	}
	return nil, &domain.UnverifiedError{
		Reason:      fmt.Sprintf("bash failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
		Remediation: bashRemediation,
	}
}
