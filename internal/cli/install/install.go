package install

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

const (
	skillsSourceRepositoryURL = "https://github.com/rorkai/app-store-connect-cli-skills.git"
	skillsSourceCommit        = "f3008e1c3e2677ffdef7b7497528cdddd99b90df"
	expectedSkillsCount       = 26
)

var expectedSkillNames = []string{
	"asc-ad-hoc-distribution",
	"asc-analytics-reports",
	"asc-app-create-ui",
	"asc-apple-ads",
	"asc-aso-audit",
	"asc-build-lifecycle",
	"asc-cli-usage",
	"asc-crash-triage",
	"asc-id-resolver",
	"asc-in-app-events",
	"asc-localize-metadata",
	"asc-metadata-sync",
	"asc-notarization",
	"asc-ppp-pricing",
	"asc-release-flow",
	"asc-revenuecat-catalog-sync",
	"asc-screenshot-resize",
	"asc-shots-pipeline",
	"asc-signing-setup",
	"asc-submission-health",
	"asc-subscription-localization",
	"asc-testflight-orchestration",
	"asc-wall-submit",
	"asc-whats-new-writer",
	"asc-workflow",
	"asc-xcode-build",
}

// expectedSkillTreeHashes are the Git tree object IDs at skillsSourceCommit.
// The external skills CLI uses these hashes for its version 3 lock schema.
var expectedSkillTreeHashes = map[string]string{
	"asc-ad-hoc-distribution":       "1971fddbfc899aa9c9fdbae966ac1ad910c782f8",
	"asc-analytics-reports":         "02e6f26daa9bbe072d0a16b0f66174577dab3786",
	"asc-app-create-ui":             "f0bd798edb26e555c2d1c9a03170839339a9617f",
	"asc-apple-ads":                 "a654b7eaaa1f53c1d9d2fe9acc5ec37592ab553a",
	"asc-aso-audit":                 "51636dc7e0c9deb9f0bf876d6fa9dccc8ae1889d",
	"asc-build-lifecycle":           "fb3564effabe1fe8b33676100625008f96398705",
	"asc-cli-usage":                 "57d8095ce51a5ac1b2b5229c06d84a94cc4dac26",
	"asc-crash-triage":              "a4990a5db3d38d6fc541b362d85d0e7ee04e5cd8",
	"asc-id-resolver":               "2547d292b67d38b09fdf566e1b61b204fef3ffc8",
	"asc-in-app-events":             "b854b502d615c576c9b26ea7a4a179a893457018",
	"asc-localize-metadata":         "938daace40f3488af6e4c7ab920266af2c072c80",
	"asc-metadata-sync":             "2746ff4af20f90c5b206a7057d9350dbce1d5667",
	"asc-notarization":              "759e78c3969ba82745170351c4e221619ffeb809",
	"asc-ppp-pricing":               "c4f6d6957dfb461a143e039a51edcee1e0bd55d9",
	"asc-release-flow":              "4e8cc1d4bd8564f331dfa92369349e07a995d494",
	"asc-revenuecat-catalog-sync":   "117708b54381d86f7e6cea86a73efafe6c22db5c",
	"asc-screenshot-resize":         "413e5860555f63264bf3269a020b059b232490aa",
	"asc-shots-pipeline":            "d8c2548a14464183c34a787b291be569b665d965",
	"asc-signing-setup":             "0cb3cc051085438e9d6c3de46636d096177a6e78",
	"asc-submission-health":         "11df4336ac5a97703b69e30cf239f312d1ebb8ad",
	"asc-subscription-localization": "70ccad3fa95a2d72e4df7c4aff7628fa21a49987",
	"asc-testflight-orchestration":  "f9cfd45a803a3763ebf04f47669bfea91f75ee9f",
	"asc-wall-submit":               "80e3a2f914a7f07aa7641d523eadab226f869f41",
	"asc-whats-new-writer":          "95607774f0b4f620cc4a02a33bc4a3281845a76b",
	"asc-workflow":                  "08637ef083ab7c1f58a02875f46b5c3e371a1266",
	"asc-xcode-build":               "4aed4be32c22e07df6b1d09f21dcd7a0e66582bc",
}

var (
	lookupExecutable      = exec.LookPath
	runGitCommand         = defaultRunGitCommand
	checkoutSkillsSource  = checkoutPinnedSkills
	userHomeDirectory     = os.UserHomeDir
	renameWithinRoot      = func(root *os.Root, oldName, newName string) error { return root.Rename(oldName, newName) }
	errGitNotFound        = errors.New("git not found")
	errIncompleteSkillSet = errors.New("pinned checkout does not contain the complete asc skill pack")
)

const (
	gitMissingHint            = "Install git, then rerun asc install-skills."
	foreignSkillHint          = "Move or rename the folders in the error, then rerun asc install-skills."
	localDirectoryHint        = "Make sure the directory in the error exists and is writable by your user, then rerun asc install-skills."
	gitFetchStep              = 1
	maxCapturedGitStderrBytes = 4096
	installLockName           = ".asc-install-skills.lock"
	skillLockName             = ".skill-lock.json"
)

// NewInstallSkillsCommand returns the top-level `install-skills` command.
func NewInstallSkillsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("install-skills", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "install-skills",
		ShortUsage: "asc install-skills",
		ShortHelp:  "Install the asc skill pack globally for App Store Connect workflows.",
		LongHelp: fmt.Sprintf(`Install the asc skill pack globally for App Store Connect workflows.

Checks out the reviewed skills commit
%s
and installs its %d skills directly into ~/.agents/skills, the global
agent-skills directory. No Node.js package or installer is executed.
A folder with the name of one of these skills that asc did not install, or
that was changed since, is never replaced: the command stops instead.

Claude Code does not load skills from ~/.agents/skills. For Claude Code,
install the asc plugin instead:
  claude plugin marketplace add rorkai/app-store-connect-cli-skills
  claude plugin install asc@rorkai

The source pin lives in the asc source, so upgrading the skill pack is an
explicit reviewed change rather than an automatic update.

Requires git.

Examples:
  asc install-skills`, skillsSourceCommit, expectedSkillsCount),
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := installSkills(ctx, d); err != nil {
				return fmt.Errorf("install skills: %w", err)
			}
			return nil
		},
	}
}

func installSkills(ctx context.Context, d *shared.Deps) (resultErr error) {
	checkoutCtx, cancel := d.ResolvedTimeout(ctx, asc.DefaultTimeout)
	defer cancel()

	gitPath, err := lookupExecutable("git")
	if err != nil {
		err := fmt.Errorf("%w; git is %w to check out the pinned skills commit %s", errGitNotFound, inputerror.ErrRequired, skillsSourceCommit)
		err = shared.WithRecoveryHints(err, gitMissingHint, gitMissingHint)
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticDependencyFailed, "")
	}
	gitPath, err = filepath.Abs(gitPath)
	if err != nil {
		return fmt.Errorf("resolve the git executable path: %w", err)
	}

	homeDir, err := userHomeDirectory()
	if err != nil {
		return fmt.Errorf("resolve the user home directory: %w", err)
	}
	if strings.TrimSpace(homeDir) == "" {
		return errors.New("resolve the user home directory: path is empty")
	}
	homeDir, err = d.Abs(homeDir)
	if err != nil {
		return fmt.Errorf("resolve the absolute user home directory: %w", err)
	}

	agentsDir := filepath.Join(homeDir, ".agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		return localDirectoryError(fmt.Errorf("create the global agent directory: %w", err))
	}
	agentsRoot, err := os.OpenRoot(agentsDir)
	if err != nil {
		return localDirectoryError(fmt.Errorf("open the global agent directory: %w", err))
	}
	defer agentsRoot.Close()

	installLock, err := acquireInstallLock(agentsRoot, filepath.Join(agentsDir, installLockName))
	if err != nil {
		return err
	}
	defer func() {
		if releaseErr := installLock.release(); releaseErr != nil {
			resultErr = errors.Join(resultErr, releaseErr)
		}
	}()

	workspaceName, workspaceRoot, err := createPrivateDirectory(agentsRoot, ".asc-install-skills-")
	if err != nil {
		return localDirectoryError(fmt.Errorf("create a private install workspace in %s: %w", agentsDir, err))
	}
	defer func() {
		_ = workspaceRoot.Close()
		// Removal is relative to the retained .agents handle. If the workspace
		// path is swapped for a symlink, Root.RemoveAll removes the link rather
		// than traversing to and deleting its target.
		_ = agentsRoot.RemoveAll(workspaceName)
	}()

	workspaceDir := filepath.Join(agentsDir, workspaceName)
	if err := workspaceRoot.Mkdir("source", 0o700); err != nil {
		return localDirectoryError(fmt.Errorf("create the pinned checkout directory in %s: %w", workspaceDir, err))
	}
	if err := workspaceRoot.Mkdir("git-home", 0o700); err != nil {
		return localDirectoryError(fmt.Errorf("create the isolated git home directory in %s: %w", workspaceDir, err))
	}
	if err := workspaceRoot.Mkdir(filepath.Join("git-home", "config"), 0o700); err != nil {
		return localDirectoryError(fmt.Errorf("create the isolated git config directory in %s: %w", workspaceDir, err))
	}
	if err := workspaceRoot.Mkdir("git-hooks", 0o700); err != nil {
		return localDirectoryError(fmt.Errorf("create the empty git hooks directory in %s: %w", workspaceDir, err))
	}
	if err := workspaceRoot.Mkdir("git-template", 0o700); err != nil {
		return localDirectoryError(fmt.Errorf("create the empty git template directory in %s: %w", workspaceDir, err))
	}
	if err := workspaceRoot.WriteFile(filepath.Join("git-home", "gitconfig"), nil, 0o600); err != nil {
		return localDirectoryError(fmt.Errorf("create the isolated git configuration in %s: %w", workspaceDir, err))
	}

	sourceDir := filepath.Join(workspaceDir, "source")
	gitIsolation := gitIsolationPaths{
		home:       filepath.Join(workspaceDir, "git-home"),
		globalCfg:  filepath.Join(workspaceDir, "git-home", "gitconfig"),
		hooks:      filepath.Join(workspaceDir, "git-hooks"),
		template:   filepath.Join(workspaceDir, "git-template"),
		xdgConfig:  filepath.Join(workspaceDir, "git-home", "config"),
		sourceDir:  sourceDir,
		workingDir: workspaceDir,
	}
	if err := checkoutSkillsSource(checkoutCtx, gitPath, gitIsolation); err != nil {
		return err
	}

	sourceSkills, err := os.OpenRoot(filepath.Join(sourceDir, "skills"))
	if err != nil {
		return fmt.Errorf("open skills in pinned checkout: %w", err)
	}
	defer sourceSkills.Close()

	names, err := validatePinnedSkills(sourceSkills)
	if err != nil {
		return err
	}

	skillsDir := filepath.Join(agentsDir, "skills")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		return localDirectoryError(fmt.Errorf("create the global skills directory: %w", err))
	}
	skillsRoot, err := os.OpenRoot(skillsDir)
	if err != nil {
		return localDirectoryError(fmt.Errorf("open the global skills directory: %w", err))
	}
	defer skillsRoot.Close()

	lockState, err := preparePinnedSkillLock(d, homeDir)
	if err != nil {
		return err
	}
	defer lockState.close()
	if err := refuseForeignSkills(skillsRoot, skillsRoot.Name(), names, lockState.original); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopped before changing any skill: %w", err)
	}
	if err := lockState.bind(names, d.Now); err != nil {
		return err
	}

	if err := installSkillPack(ctx, sourceSkills, skillsRoot, names, func(backup *os.Root, name string) error {
		return refuseForeignSkills(backup, skillsRoot.Name(), []string{name}, lockState.original)
	}); err != nil {
		var retainedBackup *retainedSkillBackupError
		if errors.As(err, &retainedBackup) {
			if untrackErr := lockState.untrack(names); untrackErr != nil {
				return errors.Join(err, fmt.Errorf("remove inconsistent asc entries from the skill lock: %w", untrackErr))
			}
		} else if !mustKeepPinnedSkillLock(err) {
			if restoreErr := lockState.restore(); restoreErr != nil {
				return errors.Join(err, fmt.Errorf("restore previous skill lock: %w", restoreErr))
			}
		}
		return err
	}
	fmt.Fprintf(d.IO.Out, "Installed %d asc skills from reviewed commit %s to %s.\n", len(names), skillsSourceCommit, skillsDir)
	fmt.Fprintf(d.IO.ErrOut, "Hint: Claude Code does not load skills from %s. For Claude Code, install the asc plugin instead:\n  claude plugin marketplace add rorkai/app-store-connect-cli-skills\n  claude plugin install asc@rorkai\n", skillsDir)
	return nil
}

// installedSkillSources are the lock sources of every asc release so far. The
// skills repository was renamed and moved before it got its current name.
var installedSkillSources = []string{
	"rorkai/app-store-connect-cli-skills",
	"rudrankriyam/app-store-connect-cli-skills",
	"rudrankriyam/asc-skills",
}

// publishedSkillTrees holds the first 12 digits of the Git tree ID of every
// version of these skills that the repository ever had, one line per skill
// after its name. It recognizes copies
// whose lock entry is missing or incomplete. A new pin needs no new line here,
// because this installer records the tree IDs it installs.
//
//go:embed published_skill_trees.txt
var publishedSkillTrees string

// refuseForeignSkills fails when a destination of the skill pack holds
// something asc did not install, or that was changed since. The skills are at
// destination, and the error names them in directory.
func refuseForeignSkills(destination *os.Root, directory string, names []string, lock []byte) error {
	entries := lockedSkills(lock)
	var foreign []string
	for _, name := range names {
		info, err := destination.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect existing skill %s: %w", name, err)
		}
		if !info.IsDir() || !isInstalledSkill(destination, name, entries[name]) {
			foreign = append(foreign, filepath.Join(directory, name))
		}
	}
	if len(foreign) == 0 {
		return nil
	}
	err := fmt.Errorf("these skills were not installed by asc or were changed since, so asc does not replace them: %s", strings.Join(foreign, ", "))
	return shared.NewValidationError(shared.WithRecoveryHints(err, foreignSkillHint, foreignSkillHint))
}

// isInstalledSkill reports whether the folder is unchanged since it was
// installed from the asc skills repository.
func isInstalledSkill(destination *os.Root, name string, entry lockedSkill) bool {
	if entry.Source != "" && !slices.Contains(installedSkillSources, strings.ToLower(entry.Source)) {
		return false
	}
	tree, err := gitTreeID(destination, name)
	if err != nil {
		return false
	}
	id := hex.EncodeToString(tree)
	if entry.Source != "" && id == entry.SkillFolderHash {
		return true
	}
	for line := range strings.Lines(publishedSkillTrees) {
		if fields := strings.Fields(line); fields[0] == name {
			return slices.Contains(fields[1:], id[:12])
		}
	}
	return false
}

// gitTreeID computes the Git tree ID of a folder of regular files that are
// not executable, which is all the skills have. It skips the .DS_Store files
// that Finder adds.
func gitTreeID(root *os.Root, path string) ([]byte, error) {
	entries, err := readRootDir(root, path)
	if err != nil {
		return nil, err
	}
	lines := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		child := filepath.Join(path, entry.Name())
		switch {
		case entry.IsDir():
			tree, err := gitTreeID(root, child)
			if err != nil {
				return nil, err
			}
			// Git sorts a folder as if its name ended in a slash.
			lines[entry.Name()+"/"] = append([]byte("40000 "+entry.Name()+"\x00"), tree...)
		case !entry.Type().IsRegular():
			return nil, fmt.Errorf("%s is not a regular file", child)
		case entry.Name() != ".DS_Store":
			blob, err := gitBlobID(root, child)
			if err != nil {
				return nil, err
			}
			lines[entry.Name()] = append([]byte("100644 "+entry.Name()+"\x00"), blob...)
		}
	}
	var tree []byte
	for _, name := range slices.Sorted(maps.Keys(lines)) {
		tree = append(tree, lines[name]...)
	}
	sum := sha1.Sum(append(fmt.Appendf(nil, "tree %d\x00", len(tree)), tree...))
	return sum[:], nil
}

func gitBlobID(root *os.Root, path string) ([]byte, error) {
	file, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	hash := sha1.New()
	fmt.Fprintf(hash, "blob %d\x00", info.Size())
	if _, err := io.Copy(hash, file); err != nil {
		return nil, err
	}
	return hash.Sum(nil), nil
}

type lockedSkill struct {
	Source          string `json:"source"`
	SkillFolderHash string `json:"skillFolderHash"`
}

// lockedSkills returns the entries of a skills lock. One it cannot read is
// empty.
func lockedSkills(lock []byte) map[string]lockedSkill {
	entries := make(map[string]lockedSkill)
	var document struct {
		Skills map[string]json.RawMessage `json:"skills"`
	}
	if json.Unmarshal(lock, &document) != nil {
		return entries
	}
	for name, raw := range document.Skills {
		var entry lockedSkill
		if json.Unmarshal(raw, &entry) == nil {
			entries[name] = entry
		}
	}
	return entries
}

type activeInstallLock struct {
	file *os.File
	path string
}

func acquireInstallLock(root *os.Root, path string) (*activeInstallLock, error) {
	file, err := secureopen.OpenLockFileNoFollowInRoot(root, installLockName, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create cross-process install lock %s: %w", path, err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("cross-process install lock %s must be a regular file: %w", path, err)
	}
	if err := lockInstallFile(file); err != nil {
		_ = file.Close()
		if errors.Is(err, errInstallLockHeld) {
			return nil, fmt.Errorf("another asc skill installation is already running (lock %s): %w", path, err)
		}
		return nil, fmt.Errorf("acquire cross-process install lock %s: %w", path, err)
	}
	return &activeInstallLock{file: file, path: path}, nil
}

func (lock *activeInstallLock) release() error {
	unlockErr := unlockInstallFile(lock.file)
	closeErr := lock.file.Close()
	if unlockErr != nil || closeErr != nil {
		return fmt.Errorf("release install lock %s: %w", lock.path, errors.Join(unlockErr, closeErr))
	}
	return nil
}

type pinnedSkillLock struct {
	root         *os.Root
	path         string
	original     []byte
	originalMode os.FileMode
	existed      bool
	bound        bool
}

func preparePinnedSkillLock(d *shared.Deps, homeDir string) (*pinnedSkillLock, error) {
	lockDir := filepath.Join(homeDir, ".agents")
	if stateHome := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); stateHome != "" {
		absoluteStateHome, err := d.Abs(stateHome)
		if err != nil {
			return nil, fmt.Errorf("resolve XDG_STATE_HOME: %w", err)
		}
		lockDir = filepath.Join(absoluteStateHome, "skills")
	}
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, fmt.Errorf("create skills lock directory: %w", err)
	}
	root, err := os.OpenRoot(lockDir)
	if err != nil {
		return nil, fmt.Errorf("open skills lock directory: %w", err)
	}
	state := &pinnedSkillLock{
		root:         root,
		path:         filepath.Join(lockDir, skillLockName),
		originalMode: 0o600,
	}
	info, err := root.Lstat(skillLockName)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("inspect skills lock %s: %w", state.path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		root.Close()
		return nil, fmt.Errorf("skills lock %s must be a regular file, not a symlink or special file", state.path)
	}
	state.original, err = root.ReadFile(skillLockName)
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("read skills lock %s: %w", state.path, err)
	}
	state.originalMode = info.Mode().Perm()
	state.existed = true
	return state, nil
}

func (state *pinnedSkillLock) close() {
	if state != nil && state.root != nil {
		_ = state.root.Close()
	}
}

func (state *pinnedSkillLock) bind(names []string, now func() time.Time) error {
	data, err := buildPinnedSkillLock(state.original, names, now().UTC())
	if err != nil {
		return fmt.Errorf("prepare pinned skills lock %s: %w", state.path, err)
	}
	if err := atomicWriteRootFile(state.root, skillLockName, data, state.originalMode); err != nil {
		return fmt.Errorf("write pinned skills lock %s: %w", state.path, err)
	}
	state.bound = true
	return nil
}

func (state *pinnedSkillLock) restore() error {
	if !state.bound {
		return nil
	}
	if !state.existed {
		if err := state.root.Remove(skillLockName); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		state.bound = false
		return nil
	}
	if err := atomicWriteRootFile(state.root, skillLockName, state.original, state.originalMode); err != nil {
		return err
	}
	state.bound = false
	return nil
}

func (state *pinnedSkillLock) untrack(names []string) error {
	if !state.existed {
		if err := state.root.Remove(skillLockName); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		state.bound = false
		return nil
	}
	data, err := buildUntrackedSkillLock(state.original, names)
	if err != nil {
		return err
	}
	if err := atomicWriteRootFile(state.root, skillLockName, data, state.originalMode); err != nil {
		return err
	}
	state.bound = false
	return nil
}

func buildPinnedSkillLock(original []byte, names []string, now time.Time) ([]byte, error) {
	document := make(map[string]json.RawMessage)
	if len(strings.TrimSpace(string(original))) != 0 {
		var err error
		if document, err = decodeSkillLockObject(original); err != nil {
			return nil, fmt.Errorf("invalid version 3 lock JSON: %w", err)
		}
	}

	if rawVersion, ok := document["version"]; ok {
		var version int
		if err := json.Unmarshal(rawVersion, &version); err != nil || version != 3 {
			return nil, fmt.Errorf("unsupported skills lock version %s; expected version 3", strings.TrimSpace(string(rawVersion)))
		}
	}
	document["version"] = json.RawMessage("3")

	entries := make(map[string]json.RawMessage)
	if rawSkills, ok := document["skills"]; ok {
		var err error
		if entries, err = decodeSkillLockObject(rawSkills); err != nil {
			return nil, fmt.Errorf("invalid skills object: %w", err)
		}
	}
	timestamp := now.Format(time.RFC3339Nano)
	for _, name := range names {
		entry := make(map[string]json.RawMessage)
		if rawEntry, ok := entries[name]; ok {
			var err error
			if entry, err = decodeSkillLockObject(rawEntry); err != nil {
				return nil, fmt.Errorf("invalid lock entry for %s: %w", name, err)
			}
		}
		installedAt := timestamp
		if rawInstalledAt, ok := entry["installedAt"]; ok {
			var existing string
			if json.Unmarshal(rawInstalledAt, &existing) == nil && strings.TrimSpace(existing) != "" {
				installedAt = existing
			}
		}
		fields := map[string]string{
			"source":          "rorkai/app-store-connect-cli-skills",
			"sourceType":      "github",
			"sourceUrl":       skillsSourceRepositoryURL,
			"ref":             skillsSourceCommit,
			"skillPath":       filepath.ToSlash(filepath.Join("skills", name, "SKILL.md")),
			"skillFolderHash": expectedSkillTreeHashes[name],
			"installedAt":     installedAt,
			"updatedAt":       timestamp,
		}
		for key, value := range fields {
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			entry[key] = encoded
		}
		encodedEntry, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		entries[name] = encodedEntry
	}
	encodedSkills, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	document["skills"] = encodedSkills
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// decodeSkillLockObject decodes one JSON object of the lock file. A null one
// counts as empty.
func decodeSkillLockObject(raw []byte) (map[string]json.RawMessage, error) {
	object := make(map[string]json.RawMessage)
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	if object == nil {
		object = make(map[string]json.RawMessage)
	}
	return object, nil
}

func buildUntrackedSkillLock(original []byte, names []string) ([]byte, error) {
	document := make(map[string]json.RawMessage)
	if err := json.Unmarshal(original, &document); err != nil {
		return nil, fmt.Errorf("invalid version 3 lock JSON: %w", err)
	}
	rawSkills, ok := document["skills"]
	if !ok {
		return append(append([]byte(nil), original...), '\n'), nil
	}
	entries := make(map[string]json.RawMessage)
	if err := json.Unmarshal(rawSkills, &entries); err != nil {
		return nil, fmt.Errorf("invalid skills object: %w", err)
	}
	for _, name := range names {
		delete(entries, name)
	}
	encodedSkills, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	document["skills"] = encodedSkills
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func atomicWriteRootFile(root *os.Root, name string, data []byte, mode os.FileMode) error {
	file, temporaryName, err := secureopen.CreateTempNoFollowInRoot(root, ".", ".asc-skill-lock-*.tmp", mode)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		_ = file.Close()
		if cleanup {
			_ = root.Remove(temporaryName)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Chmod(mode); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := root.Rename(temporaryName, name); err != nil {
		return err
	}
	cleanup = false
	return nil
}

type gitIsolationPaths struct {
	home       string
	globalCfg  string
	hooks      string
	template   string
	xdgConfig  string
	sourceDir  string
	workingDir string
}

// checkoutPinnedSkills fetches exactly skillsSourceCommit into an empty
// directory. Git configuration, hooks, credential helpers, filters, alternate
// object stores, and askpass helpers are isolated so caller- or
// repository-controlled configuration cannot execute code during checkout.
func checkoutPinnedSkills(ctx context.Context, gitPath string, paths gitIsolationPaths) error {
	common := []string{
		"-c", "credential.helper=",
		"-c", "core.hooksPath=" + paths.hooks,
		"-c", "init.templateDir=" + paths.template,
		"-c", "core.fsmonitor=false",
		"-c", "protocol.file.allow=never",
		"-c", "protocol.ext.allow=never",
		"-c", "protocol.ssh.allow=never",
		"-c", "protocol.git.allow=never",
		"-c", "protocol.http.allow=never",
		"-c", "protocol.https.allow=always",
	}
	steps := [][]string{
		append(append([]string{}, common...), "-C", paths.sourceDir, "init", "--quiet"),
		append(append([]string{}, common...), "-C", paths.sourceDir, "fetch", "--quiet", "--depth=1", "--no-tags", skillsSourceRepositoryURL, skillsSourceCommit),
		append(append([]string{}, common...), "-C", paths.sourceDir, "checkout", "--quiet", "--detach", skillsSourceCommit),
	}
	env := isolatedGitEnvironment(os.Environ(), paths)

	for step, args := range steps {
		if err := runGitCommand(ctx, paths.workingDir, env, gitPath, args...); err != nil {
			if cause := ctx.Err(); cause != nil && !errors.Is(err, cause) {
				err = fmt.Errorf("%w: %w", cause, err)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				err = shared.WithJSONRecoveryHint(err, "The skills checkout timed out. Check Git connectivity and increase ASC_TIMEOUT if needed.")
			}
			err = fmt.Errorf("failed to check out pinned skills commit %s from %s: %w", skillsSourceCommit, skillsSourceRepositoryURL, err)
			if step == gitFetchStep && !errors.Is(err, context.DeadlineExceeded) && isGitNetworkFailure(err) {
				err = &urlsanitize.TransportError{Message: err.Error(), Err: err}
			}
			return err
		}
	}
	return nil
}

// gitNetworkFailures are curl's messages for a remote git could not reach.
// Git prints them after "unable to access"; curl does not translate them.
var gitNetworkFailures = []string{
	"could not resolve host",
	"could not resolve proxy",
	"failed to connect to",
	"couldn't connect to server",
	"connection refused",
	"connection timed out",
	"operation timed out",
	"network is unreachable",
	"no route to host",
	"connection reset",
	"empty reply from server",
}

func isGitNetworkFailure(err error) bool {
	failure, ok := errors.AsType[*gitCommandError](err)
	if !ok {
		return false
	}
	stderr := strings.ToLower(failure.stderr)
	if !strings.Contains(stderr, "unable to access") {
		return false
	}
	for _, marker := range gitNetworkFailures {
		if strings.Contains(stderr, marker) {
			return true
		}
	}
	return false
}

// localDirectoryError classifies a missing or permission-denied directory
// as a local file failure with a recovery hint. Any other error is returned
// as is.
func localDirectoryError(err error) error {
	if _, ok := shared.LocalFileDiagnostic(err, ""); !ok {
		return err
	}
	return shared.ClassifyLocalFileError(shared.WithRecoveryHints(err, localDirectoryHint, localDirectoryHint), "", "")
}

func isolatedGitEnvironment(base []string, paths gitIsolationPaths) []string {
	env := make([]string, 0, len(base)+8)
	safeGitEnvironment := make(map[string]string)
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		switch {
		case strings.HasPrefix(upper, "GIT_"):
			// Corporate Git installations commonly require a private CA. These
			// two values configure certificate lookup but cannot select a Git
			// directory, helper, hook, filter, or executable.
			if upper == "GIT_SSL_CAINFO" || upper == "GIT_SSL_CAPATH" {
				safeGitEnvironment[upper] = value
			}
			continue
		case upper == "HOME", upper == "USERPROFILE", upper == "HOMEDRIVE", upper == "HOMEPATH":
			continue
		case upper == "XDG_CONFIG_HOME", upper == "SSH_ASKPASS", upper == "GCM_INTERACTIVE":
			continue
		}
		env = append(env, entry)
	}
	for _, key := range []string{"GIT_SSL_CAINFO", "GIT_SSL_CAPATH"} {
		if value, ok := safeGitEnvironment[key]; ok {
			env = append(env, key+"="+value)
		}
	}
	env = append(
		env,
		"HOME="+paths.home,
		"USERPROFILE="+paths.home,
		"XDG_CONFIG_HOME="+paths.xdgConfig,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+paths.globalCfg,
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
	)
	return env
}

const gitPipeWaitDelay = 250 * time.Millisecond

func defaultRunGitCommand(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = os.Stdout
	stderr := &tailBuffer{limit: maxCapturedGitStderrBytes}
	cmd.Stderr = io.MultiWriter(os.Stderr, stderr)
	cmd.Stdin = nil
	// A helper such as git-remote-https can keep stderr open after git is gone.
	cmd.WaitDelay = gitPipeWaitDelay
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		return nil
	}
	if err != nil {
		return &gitCommandError{err: err, stderr: string(stderr.data)}
	}
	return nil
}

// gitCommandError keeps the end of git's stderr, which the user already saw,
// so a failure can be classified without changing its message.
type gitCommandError struct {
	err    error
	stderr string
}

func (e *gitCommandError) Error() string { return e.err.Error() }
func (e *gitCommandError) Unwrap() error { return e.err }

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	limit int
	data  []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if extra := len(b.data) - b.limit; extra > 0 {
		b.data = b.data[extra:]
	}
	return len(p), nil
}

func validatePinnedSkills(root *os.Root) ([]string, error) {
	entries, err := readRootDir(root, ".")
	if err != nil {
		return nil, fmt.Errorf("read skills in pinned checkout: %w", err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: unexpected entry %q", errIncompleteSkillSet, entry.Name())
		}
		if _, err := root.Stat(filepath.Join(entry.Name(), "SKILL.md")); err != nil {
			return nil, fmt.Errorf("%w: %s has no readable SKILL.md", errIncompleteSkillSet, entry.Name())
		}
		if _, err := snapshotTree(root, entry.Name()); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", errIncompleteSkillSet, entry.Name(), err)
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)

	want := append([]string(nil), expectedSkillNames...)
	sort.Strings(want)
	if len(names) != expectedSkillsCount || !reflect.DeepEqual(names, want) {
		return nil, fmt.Errorf("%w: found %d skills (%s), want exactly %d (%s)",
			errIncompleteSkillSet, len(names), strings.Join(names, ", "), expectedSkillsCount, strings.Join(want, ", "))
	}
	return names, nil
}

// installSkillPack replaces the named skills in destination. It calls check
// for each existing one after moving it to backup, so that nothing can change
// it between the check and the replacement.
func installSkillPack(ctx context.Context, source, destination *os.Root, names []string, check func(backup *os.Root, name string) error) error {
	stageName, stageRoot, err := createPrivateDirectory(destination, ".asc-stage-")
	if err != nil {
		return fmt.Errorf("create skill staging directory: %w", err)
	}
	defer func() {
		_ = stageRoot.Close()
		_ = destination.RemoveAll(stageName)
	}()

	backupName, backupRoot, err := createPrivateDirectory(destination, ".asc-backup-")
	if err != nil {
		return fmt.Errorf("create skill backup directory: %w", err)
	}
	preserveBackup := false
	defer func() {
		_ = backupRoot.Close()
		if !preserveBackup {
			_ = destination.RemoveAll(backupName)
		}
	}()

	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("stopped before replacing any skill: %w", err)
		}
		if err := copyTree(source, name, stageRoot, name); err != nil {
			return fmt.Errorf("stage skill %s: %w", name, err)
		}
		sourceSnapshot, err := snapshotTree(source, name)
		if err != nil {
			return fmt.Errorf("verify source skill %s: %w", name, err)
		}
		stagedSnapshot, err := snapshotTree(stageRoot, name)
		if err != nil {
			return fmt.Errorf("verify staged skill %s: %w", name, err)
		}
		if !reflect.DeepEqual(sourceSnapshot, stagedSnapshot) {
			return fmt.Errorf("verify staged skill %s: copied files do not match the pinned checkout", name)
		}
	}

	type replacement struct {
		name        string
		hadExisting bool
		installed   bool
	}
	replaced := make([]replacement, 0, len(names))

	rollback := func(cause error) error {
		var rollbackErrs []error
		for i := len(replaced) - 1; i >= 0; i-- {
			item := replaced[i]
			if item.installed {
				if err := destination.RemoveAll(item.name); err != nil {
					rollbackErrs = append(rollbackErrs, fmt.Errorf("remove replacement %s: %w", item.name, err))
				}
			}
			if item.hadExisting {
				if err := renameWithinRoot(destination, filepath.Join(backupName, item.name), item.name); err != nil {
					rollbackErrs = append(rollbackErrs, fmt.Errorf("restore previous %s: %w", item.name, err))
				}
			}
		}
		if len(rollbackErrs) == 0 {
			return cause
		}
		preserveBackup = true
		backupPath := filepath.Join(destination.Name(), backupName)
		return &retainedSkillBackupError{
			cause: errors.Join(cause, fmt.Errorf("rollback failed: %w", errors.Join(rollbackErrs...))),
			path:  backupPath,
		}
	}

	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return rollback(fmt.Errorf("stopped while replacing skills: %w", err))
		}
		item := replacement{name: name}
		if _, err := destination.Lstat(name); err == nil {
			if err := renameWithinRoot(destination, name, filepath.Join(backupName, name)); err != nil {
				return rollback(fmt.Errorf("back up existing skill %s: %w", name, err))
			}
			item.hadExisting = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return rollback(fmt.Errorf("inspect existing skill %s: %w", name, err))
		}
		replaced = append(replaced, item)
		if item.hadExisting {
			if err := check(backupRoot, name); err != nil {
				return rollback(err)
			}
		}

		if err := renameWithinRoot(destination, filepath.Join(stageName, name), name); err != nil {
			return rollback(fmt.Errorf("install skill %s: %w", name, err))
		}
		replaced[len(replaced)-1].installed = true
	}

	for _, name := range names {
		sourceSnapshot, err := snapshotTree(source, name)
		if err != nil {
			return rollback(fmt.Errorf("verify source skill %s after install: %w", name, err))
		}
		installedSnapshot, err := snapshotTree(destination, name)
		if err != nil {
			return rollback(fmt.Errorf("verify installed skill %s: %w", name, err))
		}
		if !reflect.DeepEqual(sourceSnapshot, installedSnapshot) {
			return rollback(fmt.Errorf("verify installed skill %s: installed files do not match the pinned checkout", name))
		}
	}

	if err := ctx.Err(); err != nil {
		return rollback(fmt.Errorf("stopped before the new skills were kept: %w", err))
	}
	if err := backupRoot.Close(); err != nil {
		return &committedSkillInstallError{cause: fmt.Errorf("close previous asc skill backup directory: %w", err)}
	}
	if err := destination.RemoveAll(backupName); err != nil {
		preserveBackup = true
		return &committedSkillInstallError{cause: fmt.Errorf("remove previous asc skill backups at %s: %w", filepath.Join(destination.Name(), backupName), err)}
	}
	if err := stageRoot.Close(); err != nil {
		return &committedSkillInstallError{cause: fmt.Errorf("close skill staging directory: %w", err)}
	}
	if err := destination.RemoveAll(stageName); err != nil {
		return &committedSkillInstallError{cause: fmt.Errorf("remove skill staging directory: %w", err)}
	}
	return nil
}

type retainedSkillBackupError struct {
	cause error
	path  string
}

func (err *retainedSkillBackupError) Error() string {
	return fmt.Sprintf("%v; previous skill data was preserved at %s; after resolving target conflicts, restore needed entries from that directory and then remove it", err.cause, err.path)
}

func (err *retainedSkillBackupError) Unwrap() error {
	return err.cause
}

type committedSkillInstallError struct {
	cause error
}

func (err *committedSkillInstallError) Error() string {
	return err.cause.Error()
}

func (err *committedSkillInstallError) Unwrap() error {
	return err.cause
}

func mustKeepPinnedSkillLock(err error) bool {
	var committed *committedSkillInstallError
	return errors.As(err, &committed)
}

type treeEntry struct {
	mode   fs.FileMode
	digest [sha256.Size]byte
}

func snapshotTree(root *os.Root, path string) (map[string]treeEntry, error) {
	snapshot := make(map[string]treeEntry)
	if err := snapshotTreeAt(root, path, ".", snapshot); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func snapshotTreeAt(root *os.Root, path, relative string, snapshot map[string]treeEntry) error {
	info, err := root.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symbolic link %q is not permitted in the reviewed skill pack", path)
	}
	if info.IsDir() {
		snapshot[relative] = treeEntry{mode: info.Mode().Perm()}
		entries, err := readRootDir(root, path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			childRelative := entry.Name()
			if relative != "." {
				childRelative = filepath.Join(relative, entry.Name())
			}
			if err := snapshotTreeAt(root, filepath.Join(path, entry.Name()), childRelative, snapshot); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("non-regular file %q is not permitted in the reviewed skill pack", path)
	}
	file, err := root.Open(path)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	var digest [sha256.Size]byte
	copy(digest[:], hash.Sum(nil))
	snapshot[relative] = treeEntry{mode: info.Mode().Perm(), digest: digest}
	return nil
}

func copyTree(source *os.Root, sourcePath string, destination *os.Root, destinationPath string) error {
	info, err := source.Lstat(sourcePath)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symbolic link %q is not permitted", sourcePath)
	}
	if info.IsDir() {
		if err := destination.Mkdir(destinationPath, info.Mode().Perm()); err != nil {
			return err
		}
		if err := destination.Chmod(destinationPath, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := readRootDir(source, sourcePath)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyTree(
				source,
				filepath.Join(sourcePath, entry.Name()),
				destination,
				filepath.Join(destinationPath, entry.Name()),
			); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("non-regular file %q is not permitted", sourcePath)
	}
	input, err := source.Open(sourcePath)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := destination.OpenFile(destinationPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return destination.Chmod(destinationPath, info.Mode().Perm())
}

func readRootDir(root *os.Root, path string) ([]os.DirEntry, error) {
	dir, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	entries, readErr := dir.ReadDir(-1)
	closeErr := dir.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return entries, nil
}

func createPrivateDirectory(root *os.Root, prefix string) (string, *os.Root, error) {
	for range 100 {
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return "", nil, err
		}
		name := fmt.Sprintf("%s%x", prefix, random[:])
		if err := root.Mkdir(name, 0o700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return "", nil, err
		}
		child, err := root.OpenRoot(name)
		if err != nil {
			_ = root.RemoveAll(name)
			return "", nil, err
		}
		return name, child, nil
	}
	return "", nil, errors.New("could not allocate a unique private directory")
}
