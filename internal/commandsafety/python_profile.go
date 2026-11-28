// Package commandsafety contains narrowly scoped language-specific command
// profiles layered on top of the baseline Bash safety evaluator.
package commandsafety

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// EvaluateWithProfiles applies enabled development profiles only after the
// baseline evaluator has ruled out high-risk operations and explicit allowlist
// matches. It accepts only one literal CallExpr with no redirections or shell
// control flow, so a profile never authorizes pipelines, chaining, substitutions,
// assignments, or redirections.
func EvaluateWithProfiles(command string, exactAllowlist, enabledProfiles []string) Assessment {
	assessment := Evaluate(command, exactAllowlist)
	if assessment.Level != Medium || !profileEnabled(enabledProfiles, "python") {
		return assessment
	}

	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(strings.TrimSpace(command)), "command")
	if err != nil || file == nil || len(file.Stmts) != 1 {
		return assessment
	}
	stmt := file.Stmts[0]
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || stmt.Negated || stmt.Background || stmt.Coprocess || stmt.Semicolon.IsValid() ||
		len(stmt.Redirs) > 0 || len(call.Assigns) > 0 {
		return assessment
	}
	args, literal := callArguments(call)
	if !literal || len(args) == 0 {
		return assessment
	}
	recognized, reason := classifyPythonDevelopmentCommand(args)
	if recognized {
		assessment.ProfileAutoApprove = true
		assessment.Reason = reason
	}
	return assessment
}

// profileEnabled compares profile names case-insensitively and ignores
// surrounding whitespace so config spelling does not affect policy behavior.
func profileEnabled(profiles []string, wanted string) bool {
	for _, profile := range profiles {
		if strings.EqualFold(strings.TrimSpace(profile), wanted) {
			return true
		}
	}
	return false
}

// classifyPythonDevelopmentCommand recognizes a narrow set of Python testing,
// linting, and Django inspection/test operations. `uv run` must include
// --no-sync so a test invocation cannot silently resolve or install packages.
// It deliberately rejects arbitrary `python`/`uv run`, shell scripts, package
// management, formatter write modes, and output-producing options.
func classifyPythonDevelopmentCommand(args []string) (bool, string) {
	if len(args) == 0 {
		return false, ""
	}
	command := append([]string(nil), args...)
	name := filepathBase(command[0])

	if name == "uv" {
		if len(command) < 4 || command[1] != "run" {
			return false, ""
		}
		noSync := false
		index := 2
		for index < len(command) && strings.HasPrefix(command[index], "-") {
			switch command[index] {
			case "--no-sync":
				noSync = true
			case "--offline":
				// Offline is an additional restriction, not a replacement for
				// --no-sync: environment synchronization may still mutate state.
			default:
				return false, ""
			}
			index++
		}
		if index < len(command) && command[index] == "--" {
			index++
		}
		if !noSync || index >= len(command) {
			return false, ""
		}
		command = command[index:]
		name = filepathBase(command[0])
	}

	if strings.ContainsAny(command[0], "/\\") {
		return false, ""
	}

	if isPythonInterpreter(name) {
		if len(command) >= 3 && command[1] == "-m" {
			module := command[2]
			rest := command[3:]
			switch module {
			case "pytest":
				if safePytestArgs(rest) {
					return true, "Recognized Python test invocation from the enabled python profile."
				}
			case "ruff":
				if safeRuffArgs(rest) {
					return true, "Recognized Python lint invocation from the enabled python profile."
				}
			case "mypy":
				if safeMypyArgs(rest) {
					return true, "Recognized Python type-check invocation from the enabled python profile."
				}
			case "unittest":
				if safeUnittestArgs(rest) {
					return true, "Recognized Python unittest invocation from the enabled python profile."
				}
			}
			return false, ""
		}
		if len(command) >= 3 && command[1] == "manage.py" && safeDjangoArgs(command[2:]) {
			return true, "Recognized Django check/test/inspection invocation from the enabled python profile."
		}
		return false, ""
	}

	switch name {
	case "pytest":
		if safePytestArgs(command[1:]) {
			return true, "Recognized pytest test invocation from the enabled python profile."
		}
	case "ruff":
		if safeRuffArgs(command[1:]) {
			return true, "Recognized Ruff lint invocation from the enabled python profile."
		}
	case "mypy":
		if safeMypyArgs(command[1:]) {
			return true, "Recognized mypy type-check invocation from the enabled python profile."
		}
	case "pyright":
		if safePyrightArgs(command[1:]) {
			return true, "Recognized Pyright type-check invocation from the enabled python profile."
		}
	case "black":
		if safeCheckOnlyFormatterArgs(command[1:], "--check") {
			return true, "Recognized Black check-only formatting invocation from the enabled python profile."
		}
	case "isort":
		if safeCheckOnlyFormatterArgs(command[1:], "--check-only") {
			return true, "Recognized isort check-only invocation from the enabled python profile."
		}
	}

	return false, ""
}

func isPythonInterpreter(name string) bool {
	if name == "python" || name == "python3" || name == "python2" {
		return true
	}
	if !strings.HasPrefix(name, "python3.") {
		return false
	}
	version := strings.TrimPrefix(name, "python3.")
	if version == "" {
		return false
	}
	for _, r := range version {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func safePytestArgs(args []string) bool {
	return safePythonToolArgs(args, map[string]bool{
		"-q": true, "-v": true, "-vv": true, "-vvv": true, "-x": true,
		"--exitfirst": true, "--collect-only": true, "--disable-warnings": true,
		"--showlocals": true, "--no-header": true, "--no-summary": true,
		"--strict-config": true, "--strict-markers": true, "--full-trace": true,
		"--lf": true, "--ff": true, "--failed-first": true, "--last-failed": true,
		"--sw": true, "--stepwise": true, "-s": true, "-l": true, "-ra": true,
	}, map[string]bool{
		"-k": true, "-m": true, "-r": true, "-W": true, "--tb": true,
		"--maxfail": true, "--color": true, "--capture": true, "--durations": true,
		"-p": true,
	}, func(option, value string) bool {
		if option == "-p" {
			return value == "no:warnings"
		}
		return value != "" && !strings.ContainsAny(value, ";|&`$\n\r")
	})
}

func safeRuffArgs(args []string) bool {
	if len(args) == 0 || args[0] != "check" {
		return false
	}
	for _, arg := range args[1:] {
		if arg == "--fix" || arg == "--unsafe-fixes" || arg == "--fix-only" ||
			arg == "--watch" || strings.HasPrefix(arg, "--output-file") {
			return false
		}
	}
	return safePythonToolArgs(args[1:], map[string]bool{
		"--statistics": true, "--show-fixes": true, "--quiet": true,
	}, map[string]bool{
		"--select": true, "--ignore": true, "--extend-select": true,
		"--extend-ignore": true, "--target-version": true, "--line-length": true,
		"--output-format": true, "--per-file-ignores": true,
	}, nil)
}

func safeMypyArgs(args []string) bool {
	for _, arg := range args {
		if arg == "--install-types" || arg == "--non-interactive" ||
			arg == "--shadow-file" || strings.HasPrefix(arg, "--junit-xml") ||
			strings.HasPrefix(arg, "--report") {
			return false
		}
	}
	return safePythonToolArgs(args, map[string]bool{
		"--strict": true, "--pretty": true, "--show-error-codes": true,
		"--no-incremental": true, "--follow-imports=silent": true,
	}, map[string]bool{
		"--python-version": true, "--platform": true, "--config-file": true,
		"--follow-imports": true, "--disallow-untyped-defs": true,
	}, nil)
}

func safePyrightArgs(args []string) bool {
	for _, arg := range args {
		if arg == "--watch" || arg == "--createstub" || arg == "--verifytypes" {
			return false
		}
	}
	return safePythonToolArgs(args, map[string]bool{"--verbose": true}, map[string]bool{"--pythonversion": true, "--level": true}, nil)
}

func safeUnittestArgs(args []string) bool {
	return safePythonToolArgs(args, map[string]bool{"-v": true, "-q": true, "-b": true, "--buffer": true, "-c": true, "--catch": true}, map[string]bool{"-s": true, "-t": true, "-p": true, "-k": true}, nil)
}

func safeCheckOnlyFormatterArgs(args []string, required string) bool {
	found := false
	for _, arg := range args {
		if arg == required {
			found = true
		}
		if arg == "--diff" || arg == "--color" || arg == "--quiet" || strings.HasPrefix(arg, "--line-length=") {
			continue
		}
		if strings.HasPrefix(arg, "-") && arg != required && arg != "--diff" && arg != "--color" && arg != "--quiet" && !strings.HasPrefix(arg, "--line-length=") {
			return false
		}
	}
	return found && safePositionalPaths(args, map[string]bool{required: true, "--diff": true, "--color": true, "--quiet": true})
}

func safeDjangoArgs(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "check":
		return safePythonToolArgs(args[1:], map[string]bool{"--deploy": true}, map[string]bool{"--fail-level": true}, func(_ string, value string) bool {
			switch value {
			case "ERROR", "WARNING", "INFO", "DEBUG":
				return true
			default:
				return false
			}
		})
	case "test":
		return safePythonToolArgs(args[1:], map[string]bool{"--keepdb": true, "--parallel": true, "--reverse": true, "--shuffle": true, "--debug-mode": true}, map[string]bool{"--verbosity": true, "--parallel": true, "--tag": true, "--exclude-tag": true}, nil)
	case "showmigrations":
		return safePythonToolArgs(args[1:], map[string]bool{"--plan": true, "--list": true, "--database=default": true}, map[string]bool{"--database": true}, nil)
	case "makemigrations":
		check, dryRun := false, false
		for _, arg := range args[1:] {
			if arg == "--check" {
				check = true
			}
			if arg == "--dry-run" {
				dryRun = true
			}
		}
		return check && dryRun && safePythonToolArgs(args[1:], map[string]bool{"--check": true, "--dry-run": true, "--noinput": true, "--verbosity=0": true}, map[string]bool{"--verbosity": true}, nil)
	case "migrate":
		foundPlan := false
		for _, arg := range args[1:] {
			if arg == "--plan" {
				foundPlan = true
			}
		}
		return foundPlan && safePythonToolArgs(args[1:], map[string]bool{"--plan": true}, map[string]bool{"--database": true}, nil)
	default:
		return false
	}
}

// safePythonToolArgs accepts only simple option forms and workspace-relative
// positional paths. Any unrecognized option is left approval-gated.
func safePythonToolArgs(args []string, flags, valueOptions map[string]bool, validateValue func(string, string) bool) bool {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "-") {
			if !safeWorkspaceArgument(arg) {
				return false
			}
			continue
		}
		if flags[arg] {
			continue
		}
		matched := false
		for option := range valueOptions {
			if arg == option {
				if index+1 >= len(args) || strings.HasPrefix(args[index+1], "-") {
					return false
				}
				value := args[index+1]
				if validateValue != nil && !validateValue(option, value) {
					return false
				}
				index++
				matched = true
				break
			}
			if strings.HasPrefix(arg, option+"=") {
				value := strings.TrimPrefix(arg, option+"=")
				if value == "" || validateValue != nil && !validateValue(option, value) {
					return false
				}
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		return false
	}
	return true
}

func safeWorkspaceArgument(value string) bool {
	if value == "" || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "/") ||
		strings.Contains(value, "\\") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == ".." {
			return false
		}
	}
	return !strings.ContainsAny(value, "\x00\n\r;|&`$")
}

func safePositionalPaths(args []string, options map[string]bool) bool {
	for _, arg := range args {
		if options[arg] || strings.HasPrefix(arg, "--line-length=") {
			continue
		}
		if !safeWorkspaceArgument(arg) {
			return false
		}
	}
	return true
}
