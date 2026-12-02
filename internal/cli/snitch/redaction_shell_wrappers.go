package snitch

import (
	"maps"
	"math"
	"strconv"
	"strings"
)

func isCredentialCommandPrefix(words []string) bool {
	if isShellArrayAssignmentPrefix(words) {
		return false
	}
	for {
		for len(words) > 0 && shellAssignmentWord.MatchString(strings.Trim(words[0], `"'`)) {
			words = words[1:]
		}
		if len(words) == 0 {
			return true
		}
		if remaining, ok := consumeShellControlPrefix(words); ok {
			words = remaining
			continue
		}

		remaining, ok := consumeCredentialCommandWrapper(words)
		if !ok {
			return false
		}
		words = remaining
	}
}

func isShellArrayAssignmentPrefix(words []string) bool {
	depth := 0
	for _, word := range words {
		word = strings.Trim(word, `"'`)
		start := 0
		if depth == 0 {
			assignment := strings.Index(word, "=(")
			if assignment <= 0 || !isCredentialShellIdentifier(word[:assignment]) {
				continue
			}
			start = assignment + 1
		}
		for index := start; index < len(word); index++ {
			if word[index] == '\\' && index+1 < len(word) {
				index++
				continue
			}
			switch word[index] {
			case '(':
				depth++
			case ')':
				if depth > 0 {
					depth--
				}
			}
		}
	}
	return depth > 0
}

func consumeShellControlPrefix(words []string) ([]string, bool) {
	if len(words) == 0 {
		return nil, false
	}
	if remaining, ok := consumeShellFunctionDeclarationPrefix(words); ok {
		return remaining, true
	}
	word := strings.Trim(words[0], `"'`)
	switch word {
	case "!", "{", "if", "then", "elif", "while", "until", "do", "else":
		return words[1:], true
	case "case":
		for index := 1; index < len(words); index++ {
			if strings.Trim(words[index], `"'`) != "in" {
				continue
			}
			for patternIndex := index + 1; patternIndex < len(words); patternIndex++ {
				if strings.HasSuffix(strings.Trim(words[patternIndex], `"'`), ")") {
					return words[patternIndex+1:], true
				}
			}
			return nil, false
		}
	}
	if strings.HasSuffix(word, ")") && !strings.HasPrefix(word, "(") {
		return words[1:], true
	}
	return nil, false
}

func consumeShellFunctionDeclarationPrefix(words []string) ([]string, bool) {
	trimmed := func(index int) string { return strings.Trim(words[index], `"'`) }
	if name := strings.TrimSuffix(trimmed(0), "(){"); name != trimmed(0) && isCredentialShellIdentifier(name) {
		return words[1:], true
	}
	if len(words) >= 2 {
		name := trimmed(0)
		if strings.HasSuffix(name, "()") && isCredentialShellIdentifier(strings.TrimSuffix(name, "()")) && trimmed(1) == "{" {
			return words[2:], true
		}
		if trimmed(0) == "function" {
			name = strings.TrimSuffix(trimmed(1), "(){")
			if name != trimmed(1) && isCredentialShellIdentifier(name) {
				return words[2:], true
			}
		}
	}
	if len(words) >= 3 && isCredentialShellIdentifier(trimmed(0)) && trimmed(1) == "()" && trimmed(2) == "{" {
		return words[3:], true
	}
	if len(words) >= 3 && trimmed(0) == "function" {
		name := strings.TrimSuffix(trimmed(1), "()")
		if isCredentialShellIdentifier(name) && trimmed(2) == "{" {
			return words[3:], true
		}
	}
	return nil, false
}

func isCredentialShellIdentifier(value string) bool {
	if value == "" || !isCredentialShellIdentifierStart(value[0]) {
		return false
	}
	for index := 1; index < len(value); index++ {
		if !isCredentialShellIdentifierStart(value[index]) && (value[index] < '0' || value[index] > '9') {
			return false
		}
	}
	return true
}

func isCredentialShellIdentifierStart(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') || character == '_'
}

// consumeCredentialCommandWrapper skips a program that runs a command given in
// its arguments, and the wrapper's own arguments.
func consumeCredentialCommandWrapper(words []string) ([]string, bool) {
	if len(words) == 0 {
		return nil, false
	}
	arguments := words[1:]
	switch commandBaseName(words[0]) {
	case "sudo":
		return sudoOptions.consumeOptions(arguments)
	case "doas":
		return doasOptions.consumeOptions(arguments)
	case "command":
		return commandOptions.consumeOptions(arguments)
	case "env":
		return envOptions.consumeOptions(arguments)
	case "timeout", "gtimeout":
		return consumeTimeoutWrapper(arguments)
	case "nohup":
		return consumeNohupCredentialWrapper(arguments)
	case "exec":
		return consumeExecCredentialWrapper(arguments)
	case "nice", "gnice":
		return consumeNiceCredentialWrapper(arguments)
	case "time", "gtime":
		return timeOptions.consumeOptions(arguments)
	case "stdbuf", "gstdbuf":
		return stdbufOptions.consumeOptions(arguments)
	case "setsid":
		return setsidOptions.consumeOptions(arguments)
	case "ionice":
		return ioniceOptions.consumeOptions(arguments)
	case "caffeinate":
		return caffeinateOptions.consumeOptions(arguments)
	case "arch":
		return consumeArchCredentialWrapper(arguments)
	case "xcrun":
		return consumeXcrunCredentialWrapper(arguments)
	case "launchctl":
		return consumeLaunchctlCredentialWrapper(arguments)
	case "chroot", "gchroot", "chroot.exe", "gchroot.exe":
		return consumeChrootWrapper(arguments)
	case "xargs", "gxargs":
		return xargsOptions.consumeOptions(arguments)
	case "find", "gfind":
		return consumeFindExecCredentialWrapper(arguments)
	case "watch":
		return watchOptions.consumeOptions(arguments)
	}
	return nil, false
}

// optionKind says how a long option takes a value.
type optionKind int

const (
	longFlag       optionKind = iota // --name; --name=VALUE is rejected
	longValue                        // --name VALUE, or --name=VALUE with a non-empty value
	longLooseValue                   // --name VALUE or --name=VALUE
	longAny                          // --name or --name=VALUE
	longNonEmpty                     // --name, or --name=VALUE with a non-empty value
)

// optionSpec describes the options a program accepts before its operands.
type optionSpec struct {
	flags    string // short options without a value; they can be grouped
	alone    string // short options without a value that cannot be grouped
	optional string // short options whose value can only be attached
	values   string // short options with a value, attached or in the next word
	long     map[string]optionKind
	// equalsValue attaches VALUE rather than =VALUE in -oVALUE and -o=VALUE.
	equalsValue bool
	// valid checks the value of each option, named by its letter or --name.
	valid func(option, value string) bool
}

func longOptions(kind optionKind, names string, more map[string]optionKind) map[string]optionKind {
	options := make(map[string]optionKind)
	for _, name := range strings.Fields(names) {
		options[name] = kind
	}
	maps.Copy(options, more)
	return options
}

var (
	sudoOptions = optionSpec{flags: "AbEHiKknPSs", values: "CDghpRrTtUu", long: longOptions(longLooseValue,
		"--chdir --close-from --command-timeout --group --host --other-user --prompt --role --type --user",
		longOptions(longAny, "--askpass --background --non-interactive --preserve-env --remove-timestamp --reset-timestamp --stdin", nil))}
	doasOptions    = optionSpec{flags: "n", values: "au"}
	commandOptions = optionSpec{flags: "p"}
	// env -S is transparent so the command words inside its split string
	// remain available to the command-scoped redactors.
	envOptions = optionSpec{flags: "0Siv", values: "CPu", long: longOptions(longLooseValue, "--argv0 --chdir --unset",
		longOptions(longAny, "--debug --ignore-environment --null --split-string", nil))}
	timeoutOptions = optionSpec{flags: "fpv", values: "ks", long: longOptions(longValue, "--kill-after --signal",
		longOptions(longFlag, "--foreground --preserve-status --verbose", nil))}
	timeOptions = optionSpec{flags: "ahlpqv", values: "fo", long: longOptions(longValue, "--format --output",
		longOptions(longFlag, "--append --portability --quiet --verbose", nil))}
	stdbufOptions = optionSpec{
		values: "eio", equalsValue: true, long: longOptions(longValue, "--error --input --output", nil),
		valid: func(_, mode string) bool { return isStdbufMode(mode) },
	}
	setsidOptions = optionSpec{flags: "cfw", long: longOptions(longFlag, "--ctty --fork --wait", nil)}
	ioniceOptions = optionSpec{flags: "t", values: "cn", long: longOptions(longValue, "--class --classdata",
		map[string]optionKind{"--ignore": longFlag})}
	caffeinateOptions = optionSpec{flags: "dimsu", values: "tw", valid: func(option, value string) bool {
		switch option {
		case "t":
			return isCaffeinateTimeoutArgument(value)
		case "w":
			return isCaffeinatePIDArgument(value)
		}
		return true
	}}
	chrootOptions = optionSpec{flags: "n", values: "Ggu", long: map[string]optionKind{"--groups": longLooseValue, "--userspec": longValue, "--skip-chdir": longFlag}}
	// GNU xargs -e, -i and -l take an optional attached value, so a
	// following word is the command.
	xargsOptions = optionSpec{flags: "0oprtx", optional: "eil", values: "adEIJLnPRSs", long: longOptions(longValue,
		"--arg-file --delimiter --max-args --max-procs --max-chars --process-slot-var",
		longOptions(longFlag, "--null --interactive --verbose --no-run-if-empty --exit --open-tty --show-limits",
			map[string]optionKind{"--eof": longAny, "--replace": longAny, "--max-lines": longNonEmpty}))}
	// watch -d takes an optional attached cumulative marker.
	watchOptions = optionSpec{flags: "bcCefgprtwx", optional: "d", values: "nqs", long: longOptions(longValue, "--interval --equexit --shotsdir",
		longOptions(longFlag, "--beep --color --no-color --errexit --chgexit --exec --precise --no-title --no-rerun --no-wrap",
			map[string]optionKind{"--differences": longNonEmpty}))}
	dockerOptions = optionSpec{alone: "D", values: "cHl", long: longOptions(longLooseValue,
		"--config --context --host --log-level --tlscacert --tlscert --tlskey", longOptions(longAny, "--debug --tls --tlsverify", nil))}
	kubectlOptions = optionSpec{values: "nsv", long: longOptions(longLooseValue,
		"--as --as-group --as-uid --cache-dir --certificate-authority --client-certificate --client-key --cluster --context --kubeconfig --namespace --password --profile --profile-output --request-timeout --server --tls-server-name --token --user --username --v --vmodule",
		longOptions(longAny, "--disable-compression --insecure-skip-tls-verify --match-server-version --warnings-as-errors", nil))}
	shellOptions = optionSpec{long: longOptions(longValue, "--init-file --rcfile",
		longOptions(longFlag, "--login --noediting --noprofile --norc --posix --restricted --verbose", nil))}
)

// option parses one option word. It returns the option's letter or --name, the
// value attached to it, and whether the value is the next word instead.
func (spec optionSpec) option(option string) (name, value string, valueFollows, ok bool) {
	if strings.HasPrefix(option, "--") {
		name, value, attached := strings.Cut(option, "=")
		kind, known := spec.long[name]
		emptyValue := attached && value == ""
		if !known || kind == longFlag && attached || (kind == longValue || kind == longNonEmpty) && emptyValue {
			return "", "", false, false
		}
		return name, value, !attached && (kind == longValue || kind == longLooseValue), true
	}
	for index := 1; index < len(option); index++ {
		flag := option[index]
		switch {
		case strings.IndexByte(spec.flags, flag) >= 0, strings.IndexByte(spec.alone, flag) >= 0 && len(option) == 2:
			continue
		case strings.IndexByte(spec.optional, flag) >= 0:
			return option[index : index+1], option[index+1:], false, true
		case strings.IndexByte(spec.values, flag) >= 0:
			value := option[index+1:]
			if spec.equalsValue {
				value = strings.TrimPrefix(value, "=")
			}
			return option[index : index+1], value, value == "", true
		}
		return "", "", false, false
	}
	return "", "", false, true
}

// consumeOptions skips the options before the first operand in words.
func (spec optionSpec) consumeOptions(words []string) ([]string, bool) {
	for len(words) > 0 {
		option := strings.Trim(words[0], `"'`)
		if option == "--" {
			return words[1:], true
		}
		if len(option) < 2 || option[0] != '-' {
			return words, true
		}
		name, value, valueFollows, ok := spec.option(option)
		words = words[1:]
		if ok && valueFollows {
			if len(words) == 0 {
				return nil, false
			}
			value = strings.Trim(words[0], `"'`)
			words = words[1:]
		}
		if !ok || spec.valid != nil && !spec.valid(name, value) {
			return nil, false
		}
	}
	return words, true
}

// consumeTimeoutWrapper skips timeout's options and its duration.
func consumeTimeoutWrapper(words []string) ([]string, bool) {
	words, ok := timeoutOptions.consumeOptions(words)
	if !ok || len(words) == 0 || !isTimeoutDurationWord(strings.Trim(words[0], `"'`)) {
		return nil, false
	}
	return words[1:], true
}

// consumeChrootWrapper skips chroot's options and its new root.
func consumeChrootWrapper(words []string) ([]string, bool) {
	words, ok := chrootOptions.consumeOptions(words)
	if !ok || len(words) == 0 || strings.Trim(words[0], `"'`) == "" {
		return nil, false
	}
	return words[1:], true
}

func consumeFindExecCredentialWrapper(words []string) ([]string, bool) {
	for index := 0; index < len(words); index++ {
		word := strings.Trim(words[index], `"'`)
		switch word {
		case "-exec", "-execdir", "-ok", "-okdir":
			return words[index+1:], true
		}
		argumentCount := findExpressionArgumentCount(word)
		if argumentCount > 0 {
			index += argumentCount
		}
	}
	return nil, false
}

func findExpressionArgumentCount(word string) int {
	switch word {
	case "-name", "-iname", "-path", "-ipath", "-wholename", "-iwholename", "-lname", "-ilname",
		"-regex", "-iregex", "-type", "-xtype", "-user", "-group", "-uid", "-gid", "-perm", "-size",
		"-Bmin", "-Bnewer", "-Btime", "-atime", "-amin", "-anewer", "-ctime", "-cmin", "-cnewer", "-mtime", "-mmin", "-mnewer", "-newer", "-newermt",
		"-fstype", "-links", "-inum", "-samefile", "-maxdepth", "-mindepth", "-regextype", "-printf",
		"-fprint", "-fprint0", "-fls", "-flags", "-used", "-xattrname", "-context", "-f", "-D", "-O", "-files0-from":
		return 1
	case "-fprintf":
		return 2
	}
	if len(word) == len("-newerXY") && strings.HasPrefix(word, "-newer") {
		return 1
	}
	return 0
}

func consumeNohupCredentialWrapper(words []string) ([]string, bool) {
	if len(words) == 0 {
		return words, true
	}
	if strings.Trim(words[0], `"'`) == "--" {
		return words[1:], true
	}
	if strings.HasPrefix(strings.Trim(words[0], `"'`), "-") {
		return nil, false
	}
	return words, true
}

func consumeExecCredentialWrapper(words []string) ([]string, bool) {
	for len(words) > 0 {
		option := strings.Trim(words[0], `"'`)
		if option == "--" {
			return words[1:], true
		}
		if option == "-a" {
			if len(words) < 2 {
				return nil, false
			}
			words = words[2:]
			continue
		}
		if option == "-c" || option == "-l" || option == "-cl" || option == "-lc" {
			words = words[1:]
			continue
		}
		if strings.HasPrefix(option, "-") && option != "-" {
			return nil, false
		}
		return words, true
	}
	return words, true
}

func consumeNiceCredentialWrapper(words []string) ([]string, bool) {
	for len(words) > 0 {
		option := strings.Trim(words[0], `"'`)
		if option == "--" {
			return words[1:], true
		}
		if option == "-n" || option == "--adjustment" {
			if len(words) < 2 || !isNiceAdjustment(strings.Trim(words[1], `"'`)) {
				return nil, false
			}
			words = words[2:]
			continue
		}
		if strings.HasPrefix(option, "--adjustment=") {
			if !isNiceAdjustment(strings.TrimPrefix(option, "--adjustment=")) {
				return nil, false
			}
			words = words[1:]
			continue
		}
		if strings.HasPrefix(option, "-n") && len(option) > 2 {
			if !isNiceAdjustment(option[2:]) {
				return nil, false
			}
			words = words[1:]
			continue
		}
		if strings.HasPrefix(option, "-") && len(option) > 1 {
			if !isNiceAdjustment(option[1:]) {
				return nil, false
			}
			words = words[1:]
			continue
		}
		return words, true
	}
	return words, true
}

func isNiceAdjustment(value string) bool {
	if value == "" {
		return false
	}
	_, err := strconv.Atoi(value)
	return err == nil
}

func isStdbufMode(value string) bool {
	if value == "0" || value == "L" || value == "B" {
		return true
	}
	value = strings.TrimSuffix(value, "B")
	if len(value) > 0 && strings.ContainsRune("KMGTPEZY", rune(value[len(value)-1])) {
		value = value[:len(value)-1]
	}
	if value == "" {
		return false
	}
	_, err := strconv.ParseUint(value, 10, 64)
	return err == nil
}

func isCaffeinateTimeoutArgument(value string) bool {
	if isCredentialDynamicShellArgument(value) {
		return true
	}
	timeout, err := strconv.ParseFloat(value, 64)
	return (err == nil && !math.IsNaN(timeout) && !math.IsInf(timeout, 0)) || hasCredentialNumericPrefix(value)
}

func isCaffeinatePIDArgument(value string) bool {
	if isCredentialDynamicShellArgument(value) {
		return true
	}
	_, err := strconv.ParseUint(value, 10, 64)
	return err == nil || hasCredentialNumericPrefix(value)
}

func isCredentialDynamicShellArgument(value string) bool {
	return strings.ContainsAny(value, "$`")
}

func hasCredentialNumericPrefix(value string) bool {
	value = strings.TrimPrefix(strings.TrimPrefix(value, "+"), "-")
	return value != "" && value[0] >= '0' && value[0] <= '9'
}

func consumeArchCredentialWrapper(words []string) ([]string, bool) {
	for len(words) > 0 {
		option := strings.Trim(words[0], `"'`)
		if option == "--" {
			return nil, false
		}
		if len(option) < 2 || option[0] != '-' || option == "-" {
			return words, true
		}
		switch option {
		case "-32", "-64", "-arm64", "-arm64e", "-x86_64", "-x86_64h", "-i386":
			words = words[1:]
		case "-arch":
			if len(words) < 2 || !isCredentialArchName(strings.Trim(words[1], `"'`)) {
				return nil, false
			}
			words = words[2:]
		case "-c":
			words = words[1:]
		case "-d":
			if len(words) < 2 || strings.Trim(words[1], `"'`) == "" {
				return nil, false
			}
			words = words[2:]
		case "-e":
			if len(words) < 2 || !isCredentialArchEnvironmentAssignment(strings.Trim(words[1], `"'`)) {
				return nil, false
			}
			words = words[2:]
		default:
			return nil, false
		}
	}
	return words, true
}

func isCredentialArchName(value string) bool {
	switch value {
	case "i386", "x86_64", "x86_64h", "arm64", "arm64e":
		return true
	default:
		return false
	}
}

func isCredentialArchEnvironmentAssignment(value string) bool {
	_, _, found := strings.Cut(value, "=")
	return found
}

func consumeXcrunCredentialWrapper(words []string) ([]string, bool) {
	for len(words) > 0 {
		option := strings.Trim(words[0], `"'`)
		if option == "--" {
			return words[1:], true
		}
		if len(option) < 2 || option[0] != '-' || option == "-" {
			return words, true
		}
		switch option {
		case "--sdk", "--toolchain", "-sdk", "-toolchain":
			if len(words) < 2 || strings.HasPrefix(strings.Trim(words[1], `"'`), "-") {
				return nil, false
			}
			words = words[2:]
		case "--log", "--verbose", "--no-cache", "--kill-cache", "--run", "-log", "-verbose", "-no-cache", "-kill-cache", "-run", "-l", "-v", "-n", "-k", "-r":
			words = words[1:]
		default:
			return nil, false
		}
	}
	return words, true
}

func consumeLaunchctlCredentialWrapper(words []string) ([]string, bool) {
	if len(words) == 0 {
		return nil, false
	}
	mode := strings.Trim(words[0], `"'`)
	if mode == "submit" {
		return consumeLaunchctlSubmitCredentialWrapper(words[1:])
	}
	if len(words) < 2 || (mode != "asuser" && mode != "bsexec") {
		return nil, false
	}
	uid := strings.Trim(words[1], `"'`)
	if _, err := strconv.ParseUint(uid, 10, 64); err != nil {
		return nil, false
	}
	return words[2:], true
}

func parseLaunchctlSubmitArgs(words []string, requireLabelBeforeProgram bool) (executableIndex, separatorIndex int, trailingProgramFlag, ok bool) {
	executableIndex = -1
	hasLabel := false
	for index := 0; index < len(words); index++ {
		option := strings.Trim(words[index], `"'`)
		switch option {
		case "-l", "-o", "-e":
			if index+1 >= len(words) {
				return -1, -1, false, false
			}
			if option == "-l" {
				hasLabel = true
			}
			index++
		case "-p":
			if requireLabelBeforeProgram && !hasLabel {
				return -1, -1, false, false
			}
			if index+1 >= len(words) {
				return -1, -1, requireLabelBeforeProgram, false
			}
			executableIndex = index + 1
			index++
		case "--":
			if requireLabelBeforeProgram && !hasLabel {
				return -1, -1, false, false
			}
			return executableIndex, index, false, true
		default:
			return -1, -1, false, false
		}
	}
	return -1, -1, false, false
}

func consumeLaunchctlSubmitCredentialWrapper(words []string) ([]string, bool) {
	executableIndex, separatorIndex, trailingProgramFlag, ok := parseLaunchctlSubmitArgs(words, true)
	if trailingProgramFlag {
		return nil, true
	}
	if !ok {
		return nil, false
	}
	if executableIndex >= 0 {
		return append([]string{words[executableIndex]}, words[separatorIndex+1:]...), true
	}
	return words[separatorIndex+1:], true
}

func isTimeoutDurationWord(value string) bool {
	if len(value) > 1 && strings.ContainsRune("smhdSMHD", rune(value[len(value)-1])) {
		value = value[:len(value)-1]
	}
	duration, err := strconv.ParseFloat(value, 64)
	return err == nil && duration >= 0 && !math.IsNaN(duration)
}
