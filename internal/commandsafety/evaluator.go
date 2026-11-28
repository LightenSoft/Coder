// Package commandsafety classifies local Bash commands before Coder requests
// user approval. It classifies syntax risk independently from the active
// strict, balanced, or trusted profile that decides whether to prompt. Its
// automatic low-risk rules are limited to literal, read-only operations scoped
// to workspace-relative paths.
package commandsafety

import (
	"path/filepath"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type Level string

const (
	Low    Level = "low"
	Medium Level = "medium"
	High   Level = "high"
)

type Assessment struct {
	Level              Level
	Reason             string
	ExplicitlyAllowed  bool
	ProfileAutoApprove bool
	TrustedAutoApprove bool
}

// ShouldAutoApprove applies the workspace's named command-approval policy.
// High-risk commands are never auto-approved. The legacy autoApproveSafe
// switch only affects the balanced policy; it is retained for existing TOML
// configurations and has no effect in strict or trusted mode.
func ShouldAutoApprove(policy string, assessment Assessment, autoApproveSafe bool) bool {
	if assessment.Level == High {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "strict":
		return false
	case "balanced", "conservative", "":
		if assessment.ExplicitlyAllowed || assessment.ProfileAutoApprove {
			return true
		}
		return assessment.Level == Low && autoApproveSafe
	case "trusted":
		return assessment.ExplicitlyAllowed || assessment.ProfileAutoApprove || assessment.TrustedAutoApprove
	default:
		return false
	}
}

// Evaluate parses command using Bash syntax. exactAllowlist contains complete
// command strings explicitly trusted by the workspace owner; entries are exact
// matches, not shell patterns. High-risk operations are blocked even when their
// full command appears in the allowlist.
func Evaluate(command string, exactAllowlist []string) Assessment {
	command = strings.TrimSpace(command)
	if command == "" {
		return Assessment{Level: Medium, Reason: "The command is empty or cannot be assessed safely."}
	}

	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "command")
	if err != nil || file == nil || len(file.Stmts) == 0 {
		return Assessment{Level: Medium, Reason: "Bash syntax could not be parsed confidently; manual approval is required."}
	}

	highReason := highRiskInFile(file, 0)
	if highReason != "" {
		return Assessment{Level: High, Reason: highReason}
	}

	for _, trusted := range exactAllowlist {
		if strings.TrimSpace(trusted) != "" && command == strings.TrimSpace(trusted) {
			return Assessment{
				Level: Low, Reason: "This exact command is explicitly trusted by the workspace command allowlist.",
				ExplicitlyAllowed: true,
			}
		}
	}

	if len(file.Stmts) != 1 {
		return Assessment{Level: Medium, Reason: "Multiple commands or command chaining require manual review."}
	}
	stmt := file.Stmts[0]
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || stmt.Negated || stmt.Background || stmt.Coprocess || stmt.Semicolon.IsValid() || len(stmt.Redirs) > 0 || len(call.Assigns) > 0 {
		return Assessment{Level: Medium, Reason: "Pipelines, shell control flow, assignments, redirections, or other compound syntax require manual review."}
	}
	args, literal := callArguments(call)
	if !literal || len(args) == 0 {
		return Assessment{Level: Medium, Reason: "Shell expansions or non-literal arguments require manual review."}
	}
	return classifySimple(args)
}

// highRiskInFile finds blocked operations in one parsed shell program. It also
// inspects literal `sh -c`/`bash -c` payloads and common command wrappers so a
// destructive command cannot become allowlist-eligible merely by being wrapped.
func highRiskInFile(file *syntax.File, depth int) string {
	if file == nil || depth > 4 {
		return ""
	}
	var reason string
	syntax.Walk(file, func(node syntax.Node) bool {
		if reason != "" {
			return false
		}
		if pipeline, ok := node.(*syntax.BinaryCmd); ok &&
			(pipeline.Op == syntax.Pipe || pipeline.Op == syntax.PipeAll) &&
			remoteContentPipedToInterpreter(pipeline) {
			reason = "remote content is piped into a script interpreter; this operation is blocked by Coder's local safety policy."
			return false
		}
		call, ok := node.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		if args := literalArguments(call); len(args) > 0 {
			reason = destructiveInvocationReason(args, depth)
		}
		return reason == ""
	})
	return reason
}

func destructiveInvocationReason(args []string, depth int) string {
	if len(args) == 0 {
		return ""
	}
	if reason := destructiveReason(args); reason != "" {
		return reason
	}

	name := filepathBase(args[0])
	switch name {
	case "command", "builtin", "nohup", "time":
		if len(args) > 1 {
			start := 1
			for start < len(args) && strings.HasPrefix(args[start], "-") && args[start] != "--" {
				start++
			}
			if start < len(args) && args[start] == "--" {
				start++
			}
			if start < len(args) {
				return destructiveInvocationReason(args[start:], depth)
			}
		}
	case "env":
		for start := 1; start < len(args); start++ {
			arg := args[start]
			switch arg {
			case "--":
				if start+1 < len(args) {
					return destructiveInvocationReason(args[start+1:], depth)
				}
				return ""
			case "-i", "--ignore-environment", "-0":
				continue
			case "-u", "--unset", "-C", "--chdir":
				start++ // These options consume one following value.
				continue
			case "-S", "--split-string":
				if start+1 < len(args) {
					nested, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(args[start+1]), "env-split-string")
					if err == nil && nested != nil {
						return highRiskInFile(nested, depth+1)
					}
				}
				return ""
			}
			if strings.HasPrefix(arg, "--unset=") || strings.HasPrefix(arg, "--chdir=") ||
				strings.HasPrefix(arg, "-u") && len(arg) > 2 || strings.HasPrefix(arg, "-C") && len(arg) > 2 ||
				strings.Contains(arg, "=") {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return "" // Unknown env option: leave it approval-gated.
			}
			return destructiveInvocationReason(args[start:], depth)
		}
	case "busybox", "toybox":
		if len(args) > 1 {
			return destructiveInvocationReason(args[1:], depth)
		}
	case "nice", "timeout", "stdbuf", "setsid", "ionice", "flock", "taskset", "chronic", "daemonize", "watch":
		start := 1
		for start < len(args) && strings.HasPrefix(args[start], "-") {
			option := args[start]
			if strings.Contains(option, "=") {
				start++
				continue
			}
			switch option {
			case "-n", "--adjustment", "-k", "--kill-after", "-s", "--signal",
				"-i", "--input", "-o", "--output", "-e", "--error",
				"-c", "--class", "-w", "--timeout", "-E", "--conflict-exit-code", "-p", "--pid":
				start += 2
			default:
				start++
			}
		}
		// timeout's first positional argument is a duration; flock's is a lock
		// path. The wrapped command follows those wrapper-specific arguments.
		if start < len(args)-1 && (name == "timeout" || name == "flock") {
			start++
		}
		if start < len(args) {
			return destructiveInvocationReason(args[start:], depth)
		}
	case "bash", "sh", "zsh", "dash", "ksh":
		for index := 1; index < len(args)-1; index++ {
			arg := args[index]
			if arg == "-c" || (strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg[1:], "c")) {
				nested, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(args[index+1]), "nested-command")
				if err == nil && nested != nil {
					return highRiskInFile(nested, depth+1)
				}
				return ""
			}
		}
	case "xargs":
		for index := 1; index < len(args); index++ {
			if args[index] == "--" && index+1 < len(args) {
				return destructiveInvocationReason(args[index+1:], depth)
			}
			if !strings.HasPrefix(args[index], "-") {
				return destructiveInvocationReason(args[index:], depth)
			}
		}
	}
	return ""
}

// remoteContentPipedToInterpreter detects a remote downloader directly piped
// into a program capable of interpreting and executing the downloaded content.
func remoteContentPipedToInterpreter(pipeline *syntax.BinaryCmd) bool {
	hasRemoteFetcher := false
	hasScriptInterpreter := false
	syntax.Walk(pipeline, func(node syntax.Node) bool {
		call, ok := node.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		command, ok := literalWord(call.Args[0])
		if !ok {
			return true
		}
		switch filepathBase(command) {
		case "curl", "wget":
			hasRemoteFetcher = true
		case "bash", "sh", "zsh", "dash", "ksh", "python", "python2", "python3", "node", "deno", "bun", "ruby", "perl", "php", "lua":
			hasScriptInterpreter = true
		}
		return true
	})
	return hasRemoteFetcher && hasScriptInterpreter
}

func filepathBase(value string) string {
	if index := strings.LastIndexAny(value, "/\\"); index >= 0 {
		return value[index+1:]
	}
	return value
}

// literalArguments retains literal words around dynamic arguments so safety
// checks can still recognize destructive flags such as `find "$DIR" -delete`.
// It is only used for identifying high-risk constructs, never for auto-approval.
func literalArguments(call *syntax.CallExpr) []string {
	if call == nil || len(call.Args) == 0 {
		return nil
	}
	args := make([]string, len(call.Args))
	for index, word := range call.Args {
		if value, ok := literalWord(word); ok {
			args[index] = value
		}
	}
	if args[0] == "" {
		return nil
	}
	return args
}

func callArguments(call *syntax.CallExpr) ([]string, bool) {
	if call == nil || len(call.Args) == 0 {
		return nil, false
	}
	args := make([]string, 0, len(call.Args))
	for _, word := range call.Args {
		value, ok := literalWord(word)
		if !ok {
			return nil, false
		}
		args = append(args, value)
	}
	return args, true
}

func literalWord(word *syntax.Word) (string, bool) {
	if word == nil {
		return "", false
	}
	var value strings.Builder
	for _, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.Lit:
			value.WriteString(part.Value)
		case *syntax.SglQuoted:
			if part.Dollar {
				return "", false
			}
			value.WriteString(part.Value)
		case *syntax.DblQuoted:
			if part.Dollar {
				return "", false
			}
			for _, nested := range part.Parts {
				lit, ok := nested.(*syntax.Lit)
				if !ok {
					return "", false
				}
				value.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return value.String(), true
}

func classifySimple(args []string) Assessment {
	name := args[0]
	trusted := trustedSimpleCommand(args)
	if strings.Contains(name, "/") || strings.Contains(name, "\\") {
		return Assessment{Level: Medium, Reason: "Commands invoked by path are not in the automatic low-risk allowlist."}
	}

	switch name {
	case "pwd", "whoami", "id", "uname", "date", "hostname", "true", "false":
		if len(args) == 1 || name == "uname" && len(args) == 2 && args[1] == "-a" {
			return Assessment{Level: Low, Reason: "This is a known, read-only environment-inspection command.", TrustedAutoApprove: trusted}
		}
	case "go":
		if len(args) == 2 && args[1] == "version" {
			return Assessment{Level: Low, Reason: "go version only reports the installed Go toolchain.", TrustedAutoApprove: trusted}
		}
		if safeGoEnv(args) {
			return Assessment{Level: Low, Reason: "go env only reports a bounded set of Go environment values.", TrustedAutoApprove: trusted}
		}
	case "ls":
		if safeLS(args[1:]) {
			return Assessment{Level: Low, Reason: "ls lists the current workspace directory without executing other programs or following explicit paths.", TrustedAutoApprove: trusted}
		}
	case "rg":
		if safeRG(args[1:]) {
			return Assessment{Level: Low, Reason: "ripgrep performs a literal workspace search using default ignore and symlink rules.", TrustedAutoApprove: trusted}
		}
	case "grep":
		if safeGrep(args[1:]) {
			return Assessment{Level: Low, Reason: "grep performs a read-only search using literal arguments and workspace-relative paths.", TrustedAutoApprove: trusted}
		}
	case "find":
		if safeFind(args[1:]) {
			return Assessment{Level: Low, Reason: "find performs a read-only workspace traversal without delete, execution, or file-output actions.", TrustedAutoApprove: trusted}
		}
	case "gofmt":
		if safeGofmt(args[1:]) {
			return Assessment{Level: Low, Reason: "gofmt is limited to read-only listing or diff output; file writes are not permitted by this automatic rule.", TrustedAutoApprove: trusted}
		}
	case "git":
		if safeGit(args[1:]) {
			return Assessment{Level: Low, Reason: "This is a recognized read-only Git inspection command.", TrustedAutoApprove: trusted}
		}
	case "echo", "printf":
		if len(args) <= 16 {
			return Assessment{Level: Low, Reason: "This command only writes literal text to the command output.", TrustedAutoApprove: trusted}
		}
	}

	if requiresExecutionApproval(name) {
		return Assessment{
			Level: Medium, Reason: "This command can execute scripts, access the network, install software, or perform project operations; manual approval is required.",
			TrustedAutoApprove: trusted,
		}
	}
	return Assessment{
		Level: Medium, Reason: "This command is not in the known low-risk allowlist; manual approval is required.",
		TrustedAutoApprove: trusted,
	}
}

// trustedSimpleCommand identifies literal, single-command workspace operations
// that the explicitly opted-in trusted profile may run without a prompt. The
// evaluator has already rejected pipelines, redirections, assignments,
// substitutions, and other compound syntax before reaching this function.
// Network, remote, package-management, interpreter, and infrastructure tools
// remain approval-gated even in trusted mode.
func trustedSimpleCommand(args []string) bool {
	if len(args) == 0 || strings.ContainsAny(args[0], "/\\") {
		return false
	}
	name := filepathBase(args[0])
	switch name {
	case "bash", "sh", "zsh", "fish", "dash", "ksh",
		"python", "python2", "python3", "node", "deno", "bun", "ruby", "perl", "php", "lua",
		"curl", "wget", "nc", "ncat", "netcat", "ssh", "scp", "sftp", "rsync", "ftp", "telnet",
		"npm", "npx", "pnpm", "yarn", "pip", "pip3", "uv", "poetry", "brew", "apt", "apt-get", "yum", "dnf",
		"docker", "podman", "kubectl", "helm", "terraform", "tofu", "aws", "gcloud", "az",
		"env", "command", "builtin", "nohup", "time", "xargs", "busybox", "toybox",
		"nice", "timeout", "stdbuf", "setsid", "ionice", "flock", "taskset", "chronic", "daemonize", "watch":
		return false
	case "git":
		if len(args) > 1 {
			if strings.HasPrefix(args[1], "-") {
				return false // e.g. -C, --git-dir, or --work-tree can leave the workspace.
			}
			switch args[1] {
			case "push", "fetch", "pull", "clone", "remote", "submodule":
				return false
			case "config":
				for _, arg := range args[2:] {
					if arg == "--global" || arg == "--system" {
						return false
					}
				}
			}
		}
	case "go":
		if len(args) > 1 {
			switch args[1] {
			case "run", "install", "get", "generate", "tool", "clean":
				return false
			case "mod":
				if len(args) > 2 && (args[2] == "tidy" || args[2] == "download") {
					return false
				}
			case "env":
				for _, arg := range args[2:] {
					if arg == "-w" || arg == "-u" || strings.HasPrefix(arg, "-w=") || strings.HasPrefix(arg, "-u=") {
						return false
					}
				}
			}
		}
	}
	return true
}

func safeGoEnv(args []string) bool {
	if len(args) == 2 && args[1] == "env" {
		return true
	}
	if len(args) < 3 || args[1] != "env" {
		return false
	}
	allowed := map[string]bool{
		"GOARCH": true, "GOMOD": true, "GOPATH": true, "GOPROXY": true,
		"GOROOT": true, "GOVERSION": true, "GOOS": true, "GOTOOLCHAIN": true, "GOWORK": true,
	}
	for _, key := range args[2:] {
		if !allowed[key] {
			return false
		}
	}
	return true
}

func safeLS(args []string) bool {
	options := "alhF1RrtSdin"
	pathsStarted := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			pathsStarted = true
			continue
		}
		if !pathsStarted && strings.HasPrefix(arg, "-") && arg != "-" {
			if strings.HasPrefix(arg, "--") {
				return false // Long options vary across BSD and GNU ls implementations.
			}
			for _, option := range strings.TrimLeft(arg, "-") {
				if !strings.ContainsRune(options, option) {
					return false
				}
			}
			continue
		}
		pathsStarted = true
		if !workspaceRelativePath(arg) {
			return false
		}
	}
	return true
}

// workspaceRelativePath rejects obvious escapes from the workspace. The
// evaluator deliberately accepts only literal relative paths; shell expansions,
// absolute paths, home shortcuts, and parent-directory traversal are excluded.
func workspaceRelativePath(value string) bool {
	if value == "" || value == "-" || strings.HasPrefix(value, "~") || filepath.IsAbs(value) {
		return false
	}
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	clean := filepath.Clean(value)
	return clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

func safeGrep(args []string) bool {
	if len(args) == 0 {
		return false
	}
	patternProvided := false
	filesStarted := false
	fileSeen := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if filesStarted {
			if arg == "--" {
				continue
			}
			if !workspaceRelativePath(arg) {
				return false
			}
			fileSeen = true
			continue
		}

		switch arg {
		case "--":
			if !patternProvided {
				if index+1 >= len(args) || args[index+1] == "" {
					return false
				}
				index++
				patternProvided = true
				continue
			}
			filesStarted = true
		case "-e", "--regexp":
			if index+1 >= len(args) || args[index+1] == "" {
				return false
			}
			index++
			patternProvided = true
		case "-f", "--file":
			if index+1 >= len(args) || !workspaceRelativePath(args[index+1]) {
				return false
			}
			index++
			patternProvided = true
		case "--include", "--exclude", "--exclude-dir", "--include-dir":
			if index+1 >= len(args) || strings.Contains(args[index+1], "../") || strings.Contains(args[index+1], "\\..") {
				return false
			}
			index++
		case "-m", "--max-count", "-A", "--after-context", "-B", "--before-context", "-C", "--context":
			if index+1 >= len(args) || !nonNegativeInteger(args[index+1]) {
				return false
			}
			index++
		case "--recursive", "--line-number", "--ignore-case", "--invert-match", "--word-regexp", "--line-regexp", "--count", "--files-with-matches", "--files-without-match", "--only-matching", "--no-messages", "--with-filename", "--no-filename", "--fixed-strings", "--extended-regexp", "--basic-regexp", "--binary-files=without-match", "--color":
			// Read-only output and matching options.
		default:
			if strings.HasPrefix(arg, "--regexp=") {
				if strings.TrimPrefix(arg, "--regexp=") == "" {
					return false
				}
				patternProvided = true
				continue
			}
			if strings.HasPrefix(arg, "--file=") {
				if !workspaceRelativePath(strings.TrimPrefix(arg, "--file=")) {
					return false
				}
				patternProvided = true
				continue
			}
			if strings.HasPrefix(arg, "-e") && len(arg) > 2 && !strings.HasPrefix(arg, "--") {
				patternProvided = true
				continue
			}
			if strings.HasPrefix(arg, "-f") && len(arg) > 2 && !strings.HasPrefix(arg, "--") {
				if !workspaceRelativePath(arg[2:]) {
					return false
				}
				patternProvided = true
				continue
			}
			if strings.HasPrefix(arg, "--include=") || strings.HasPrefix(arg, "--exclude=") ||
				strings.HasPrefix(arg, "--exclude-dir=") || strings.HasPrefix(arg, "--include-dir=") {
				if strings.Contains(arg, "../") || strings.Contains(arg, "\\..") {
					return false
				}
				continue
			}
			if strings.HasPrefix(arg, "--max-count=") || strings.HasPrefix(arg, "--after-context=") ||
				strings.HasPrefix(arg, "--before-context=") || strings.HasPrefix(arg, "--context=") {
				value := arg[strings.IndexByte(arg, '=')+1:]
				if !nonNegativeInteger(value) {
					return false
				}
				continue
			}
			if strings.HasPrefix(arg, "--color=") {
				color := strings.TrimPrefix(arg, "--color=")
				if color == "auto" || color == "never" || color == "always" {
					continue
				}
				return false
			}
			if strings.HasPrefix(arg, "-") && arg != "-" {
				if !safeGrepShortOptions(arg) {
					return false
				}
				continue
			}
			if !patternProvided {
				patternProvided = true
				continue
			}
			filesStarted = true
			if !workspaceRelativePath(arg) {
				return false
			}
			fileSeen = true
		}
	}
	// Requiring at least one file operand avoids commands that would wait for
	// interactive stdin and ensures the search scope is explicitly workspace-local.
	return patternProvided && fileSeen
}

func safeGrepShortOptions(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' || strings.HasPrefix(arg, "--") {
		return false
	}
	for index := 1; index < len(arg); index++ {
		option := arg[index]
		switch option {
		case 'E', 'F', 'G', 'i', 'n', 'v', 'w', 'x', 'c', 'l', 'L', 'o', 'q', 's', 'h', 'H', 'r', 'I':
			continue
		case 'm', 'A', 'B', 'C':
			// Support the common attached numeric form, e.g. -m3 or -C2.
			return index == len(arg)-1 || allDigits(arg[index+1:])
		default:
			return false
		}
	}
	return true
}

func safeFind(args []string) bool {
	if len(args) == 0 {
		return false
	}
	index := 0
	for index < len(args) && !isFindExpressionStart(args[index]) {
		if !workspaceRelativePath(args[index]) {
			return false
		}
		index++
	}
	if index == 0 { // Require an explicit workspace-relative search root.
		return false
	}
	for index < len(args) {
		arg := args[index]
		index++
		switch arg {
		case "-print", "-print0", "-ls", "-depth", "-xdev", "-mount", "-daystart", "-empty", "-readable", "-writable", "-executable", "-true", "-false", "-nouser", "-nogroup", "-prune", "-quit", "-ignore_readdir_race", "-noignore_readdir_race", "!", "-not", "-o", "-or", "-a", "-and", "(", ")", ",":
			continue
		case "-maxdepth", "-mindepth", "-name", "-iname", "-path", "-ipath", "-regex", "-iregex", "-type", "-xtype", "-size", "-mtime", "-mmin", "-atime", "-amin", "-ctime", "-cmin", "-perm", "-user", "-group", "-uid", "-gid", "-inum", "-links", "-newer", "-printf", "-regextype":
			if index >= len(args) {
				return false
			}
			value := args[index]
			if value == "" || strings.HasPrefix(value, "-exec") || strings.Contains(value, "../") {
				return false
			}
			if (arg == "-maxdepth" || arg == "-mindepth" || arg == "-mtime" || arg == "-mmin" || arg == "-atime" || arg == "-amin" || arg == "-ctime" || arg == "-cmin" || arg == "-uid" || arg == "-gid" || arg == "-inum" || arg == "-links") && !validSignedInteger(value) {
				return false
			}
			if arg == "-type" || arg == "-xtype" {
				if len(value) != 1 || !strings.Contains("bcdpfls", value) {
					return false
				}
			}
			if (arg == "-path" || arg == "-ipath" || arg == "-newer") && !workspaceRelativePath(value) {
				return false
			}
			index++
		default:
			// Unknown predicates, actions, output-to-file options, and execution
			// expressions require approval even when they are not on the blocklist.
			return false
		}
	}
	return true
}

func isFindExpressionStart(value string) bool {
	return strings.HasPrefix(value, "-") || value == "!" || value == "(" || value == ")" || value == ","
}

func nonNegativeInteger(value string) bool {
	if value == "" {
		return false
	}
	parsed, err := strconv.Atoi(value)
	return err == nil && parsed >= 0
}

func validSignedInteger(value string) bool {
	if value == "" {
		return false
	}
	_, err := strconv.Atoi(value)
	return err == nil
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func safeGofmt(args []string) bool {
	if len(args) == 0 {
		return false
	}
	fileSeen := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch arg {
		case "-d", "-l", "-s", "-e":
			continue
		case "-r":
			if index+1 >= len(args) || args[index+1] == "" {
				return false
			}
			index++
		default:
			if strings.HasPrefix(arg, "-") || !workspaceRelativePath(arg) {
				return false
			}
			fileSeen = true
		}
	}
	return fileSeen
}

func safeRG(args []string) bool {
	if len(args) == 0 {
		return false
	}
	allowedFlags := map[string]bool{
		"-n": true, "--line-number": true, "-i": true, "--ignore-case": true,
		"-F": true, "--fixed-strings": true, "-S": true, "--smart-case": true,
	}
	patternSeen := false
	for _, arg := range args {
		if !patternSeen && allowedFlags[arg] {
			continue
		}
		if !patternSeen && (arg == "--" || strings.HasPrefix(arg, "-")) {
			return false
		}
		if !patternSeen {
			patternSeen = true
			continue
		}
		// No explicit search paths: rg remains rooted at the workspace cwd.
		return false
	}
	return patternSeen
}

func safeGit(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "status":
		for _, arg := range args[1:] {
			if arg != "--short" && arg != "--branch" && arg != "--porcelain" && arg != "--no-renames" {
				return false
			}
		}
		return true
	case "branch":
		return len(args) == 2 && args[1] == "--show-current"
	case "rev-parse":
		return len(args) == 2 && args[1] == "--show-toplevel"
	}
	return false
}

func requiresExecutionApproval(name string) bool {
	switch name {
	case "bash", "sh", "zsh", "fish", "dash", "ksh", "python", "python2", "python3", "node", "deno", "bun", "ruby", "perl", "php", "lua",
		"curl", "wget", "nc", "ncat", "netcat", "ssh", "scp", "sftp", "rsync", "ftp", "telnet",
		"make", "cmake", "ninja", "go", "git", "npm", "npx", "pnpm", "yarn", "pip", "pip3", "uv", "poetry", "brew", "apt", "apt-get", "yum", "dnf", "docker", "podman", "kubectl", "helm", "terraform", "tofu", "aws", "gcloud", "az":
		return true
	default:
		return false
	}
}

func destructiveReason(args []string) string {
	if len(args) == 0 {
		return ""
	}
	name := args[0]
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	switch name {
	case "rm", "rmdir", "shred", "truncate", "dd", "mkfs", "mkfs.ext4", "fdisk", "parted", "sfdisk", "wipefs", "chmod", "chown", "chgrp", "sudo", "su", "doas", "pkexec", "shutdown", "reboot", "poweroff", "halt", "kill", "killall", "systemctl", "launchctl", "service", "mount", "umount", "userdel", "useradd", "passwd", "eval", "exec", "source":
		return "This command can delete data, change permissions, manage services, or alter system state; this operation is blocked by Coder's local safety policy."
	case "find":
		for _, arg := range args[1:] {
			if arg == "-delete" || arg == "-exec" || arg == "-execdir" || arg == "-ok" || arg == "-okdir" {
				return "find includes a delete or command-execution action; this operation is blocked by Coder's local safety policy."
			}
		}
	case "sed":
		for _, arg := range args[1:] {
			if arg == "-i" || strings.HasPrefix(arg, "-i") || arg == "--in-place" {
				return "sed is requested to edit files in place; this operation is blocked by Coder's local safety policy."
			}
		}
	case "perl":
		for _, arg := range args[1:] {
			if arg == "-i" || strings.HasPrefix(arg, "-i") {
				return "Perl is requested to edit files in place; this operation is blocked by Coder's local safety policy."
			}
		}
	case "git":
		if len(args) > 1 {
			switch args[1] {
			case "clean":
				return "git clean can permanently remove untracked files; this operation is blocked by Coder's local safety policy."
			case "reset":
				for _, arg := range args[2:] {
					if arg == "--hard" {
						return "git reset --hard can discard uncommitted changes; this operation is blocked by Coder's local safety policy."
					}
				}
			case "push":
				for _, arg := range args[2:] {
					if arg == "--force" || arg == "-f" || arg == "--force-with-lease" {
						return "forced Git pushes can overwrite remote history; this operation is blocked by Coder's local safety policy."
					}
				}
			case "restore":
				return "git restore can discard working-tree or index changes; this operation is blocked by Coder's local safety policy."
			case "checkout":
				for _, arg := range args[2:] {
					if arg == "--" || arg == "-f" || arg == "--force" {
						return "this Git operation can discard local file changes; this operation is blocked by Coder's local safety policy."
					}
				}
			case "branch":
				for _, arg := range args[2:] {
					if arg == "-D" || arg == "-d" || arg == "--delete" {
						return "deleting a Git branch can discard unmerged work; this operation is blocked by Coder's local safety policy."
					}
				}
			case "stash":
				if len(args) > 2 && (args[2] == "drop" || args[2] == "clear") {
					return "this Git operation permanently discards stashed changes; this operation is blocked by Coder's local safety policy."
				}
			case "tag":
				for _, arg := range args[2:] {
					if arg == "-d" || arg == "--delete" {
						return "this Git operation deletes tags; this operation is blocked by Coder's local safety policy."
					}
				}
			case "worktree":
				if len(args) > 2 && args[2] == "remove" {
					return "git worktree remove can delete working-tree files; this operation is blocked by Coder's local safety policy."
				}
			}
		}
	case "docker", "podman":
		if len(args) > 1 && args[1] == "rm" || len(args) > 2 && (args[1] == "system" && args[2] == "prune" || args[1] == "volume" && args[2] == "rm") {
			return "this container command can remove images, containers, or persistent volumes; this operation is blocked by Coder's local safety policy."
		}
	case "kubectl":
		if len(args) > 1 && args[1] == "delete" {
			return "kubectl delete changes live cluster resources; this operation is blocked by Coder's local safety policy."
		}
	case "terraform", "tofu":
		if len(args) > 1 && args[1] == "destroy" {
			return "this infrastructure command can destroy deployed resources; this operation is blocked by Coder's local safety policy."
		}
	case "aws":
		if len(args) > 2 && args[1] == "s3" && args[2] == "rm" {
			return "aws s3 rm can permanently delete remote objects; this operation is blocked by Coder's local safety policy."
		}
	}
	return ""
}
