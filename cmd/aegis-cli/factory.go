package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/aegis/aegis/internal/factory/definition"
)

const factoryUsage = `usage: aegis factory <subcommand> [args]

subcommands:
  validate <path>   validate a factory definition tree offline (Open Factory Spec v0.2.0)
  submit [flags]    create a work item via Gateway API (Bearer token or OIDC client_credentials)

run "aegis factory <subcommand> --help" for subcommand flags.`

const factoryValidateUsage = `usage: aegis factory validate <path> [flags]

Validate the factory definition tree at <path> (the directory containing
factory.yaml) offline. No database or gateway is used.

flags:
  --json                print the ValidationReport as JSON (same shape as the API)
  --github-annotations  print GitHub Actions annotations instead of text
  --quiet               only print error diagnostics (ignored with --json)
  --max-errors N        stop after N diagnostics (default 100)

exit codes: 0 valid (warnings allowed), 1 validation errors, 2 usage/IO error
`

// runFactory is the entry point wired from main.go ("aegis factory ...").
func runFactory(args []string) {
	os.Exit(factoryMain(args, os.Stdout, os.Stderr))
}

// factoryMain dispatches "aegis factory" subcommands and returns the process
// exit code. It is kept separate from os.Exit so tests can drive it directly.
func factoryMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, factoryUsage)
		return 2
	}
	switch args[0] {
	case "validate":
		return factoryValidate(args[1:], stdout, stderr)
	case "submit":
		return factorySubmit(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, factoryUsage)
		return 0
	default:
		fmt.Fprintf(stderr, "aegis factory: unknown subcommand %s\n", args[0])
		fmt.Fprint(stderr, factoryUsage)
		return 2
	}
}

type factoryValidateOptions struct {
	jsonOut           bool
	githubAnnotations bool
	quiet             bool
	maxErrors         int
	path              string
}

var errFactoryHelp = errors.New("factory help requested")

// parseFactoryValidateArgs accepts flags before or after <path>, supports
// --flag=value, and stops flag parsing at "--".
func parseFactoryValidateArgs(args []string) (factoryValidateOptions, error) {
	var opts factoryValidateOptions
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "-help" || arg == "--help" {
			return opts, errFactoryHelp
		}
		if len(arg) < 2 || arg[0] != '-' {
			positional = append(positional, arg)
			continue
		}

		body := strings.TrimPrefix(arg, "--")
		if body == arg {
			body = strings.TrimPrefix(body, "-")
		}
		name, value, hasValue := strings.Cut(body, "=")
		switch name {
		case "json", "github-annotations", "quiet":
			enabled := true
			if hasValue {
				parsed, err := strconv.ParseBool(value)
				if err != nil {
					return opts, fmt.Errorf("invalid value %q for --%s (want true or false)", value, name)
				}
				enabled = parsed
			}
			switch name {
			case "json":
				opts.jsonOut = enabled
			case "github-annotations":
				opts.githubAnnotations = enabled
			case "quiet":
				opts.quiet = enabled
			}
		case "max-errors":
			if !hasValue {
				i++
				if i >= len(args) {
					return opts, errors.New("flag --max-errors requires a value")
				}
				value = args[i]
			}
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return opts, fmt.Errorf("flag --max-errors must be a positive integer, got %q", value)
			}
			opts.maxErrors = n
		default:
			return opts, fmt.Errorf("unknown flag %s", arg)
		}
	}

	if len(positional) == 0 {
		return opts, errors.New("missing <path>")
	}
	if len(positional) > 1 {
		return opts, fmt.Errorf("expected one <path>, got %d", len(positional))
	}
	opts.path = positional[0]
	if strings.TrimSpace(opts.path) == "" {
		return opts, errors.New("<path> must not be empty")
	}
	return opts, nil
}

func factoryValidate(args []string, stdout, stderr io.Writer) int {
	opts, err := parseFactoryValidateArgs(args)
	if errors.Is(err, errFactoryHelp) {
		fmt.Fprint(stdout, factoryValidateUsage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "aegis factory validate: %v\n", err)
		fmt.Fprint(stderr, factoryValidateUsage)
		return 2
	}

	// Exit 2 covers usage and IO: the path must exist and be a readable
	// directory before the validator turns tree problems into diagnostics.
	info, err := os.Stat(opts.path)
	if err != nil {
		fmt.Fprintf(stderr, "aegis factory validate: cannot read %s: %v\n", opts.path, err)
		return 2
	}
	if !info.IsDir() {
		fmt.Fprintf(stderr, "aegis factory validate: %s is not a directory\n", opts.path)
		return 2
	}
	if _, err := os.ReadDir(opts.path); err != nil {
		fmt.Fprintf(stderr, "aegis factory validate: cannot read directory %s: %v\n", opts.path, err)
		return 2
	}

	res, _ := definition.Validate(os.DirFS(opts.path), definition.Options{MaxErrors: opts.maxErrors})
	if res == nil {
		fmt.Fprintln(stderr, "aegis factory validate: validator returned no result")
		return 2
	}

	if opts.jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			fmt.Fprintf(stderr, "aegis factory validate: cannot write JSON report: %v\n", err)
			return 2
		}
	} else {
		for _, d := range res.Diagnostics {
			if opts.quiet && d.Severity != definition.SeverityError {
				continue
			}
			if opts.githubAnnotations {
				fmt.Fprintln(stdout, formatGitHubAnnotation(d))
			} else {
				fmt.Fprintln(stdout, d.String())
			}
		}
	}

	if !res.OK {
		return 1
	}
	return 0
}

var (
	githubDataEscaper = strings.NewReplacer(
		"%", "%25",
		"\r", "%0D",
		"\n", "%0A",
	)
	githubPropertyEscaper = strings.NewReplacer(
		"%", "%25",
		"\r", "%0D",
		"\n", "%0A",
		":", "%3A",
		",", "%2C",
	)
)

func escapeGitHubData(s string) string { return githubDataEscaper.Replace(s) }

func escapeGitHubProperty(s string) string { return githubPropertyEscaper.Replace(s) }

// formatGitHubAnnotation renders a diagnostic as a GitHub Actions workflow
// command: ::error file=<path>,line=<line>,col=<col>::<CODE> <message>.
func formatGitHubAnnotation(d definition.Diagnostic) string {
	level := "error"
	if d.Severity == definition.SeverityWarning {
		level = "warning"
	}
	message := d.Code
	if d.Message != "" {
		message += " " + d.Message
	}
	return fmt.Sprintf("::%s file=%s,line=%d,col=%d::%s",
		level,
		escapeGitHubProperty(d.Path),
		max(d.Line, 1),
		max(d.Column, 1),
		escapeGitHubData(message),
	)
}
