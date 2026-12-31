package config

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	DefaultDir      = ".glci"
	ConfigFileName  = "config.yml"
	LocalFileName   = "local.yml"
	SecretsFileName = "secrets.enc"
)

func SecretsStorePath(root string) string {
	return filepath.Join(root, DefaultDir, SecretsFileName)
}

func SecretsStorePresent(root string) (bool, error) {
	return regularFileExists(SecretsStorePath(root))
}

type Keys struct {
	file string
	doc  *yamlutil.Decoded
}

func (k Keys) File() string { return k.file }

func (k Keys) parsed() bool { return k.doc != nil }

func (k Keys) Has(dotted string) bool {
	return k.doc.Pos(dotted).File != ""
}

func (k Keys) Pos(dotted string) errs.Position {
	p := k.doc.Pos(dotted)
	if p.File == "" {
		return errs.At(k.file, 0, 0)
	}
	return errs.At(p.File, p.Line, p.Col)
}

type Diags struct {
	Errors   errs.List
	Warnings errs.List
}

type Loader struct {
	Root         string
	Dir          string
	Git          GitTracker
	NoGit        bool
	Env          func(string) (string, bool)
	KnownCheckID func(id string) bool
}

type Result struct {
	Config       Config
	Local        Local
	LocalStatus  LocalStatus
	ConfigFound  bool
	ConfigFile   string
	ConfigSource []byte
	LocalFile    string
	ConfigKeys   Keys
	LocalKeys    Keys
	Warnings     errs.List

	AllowSecretHostsIgnored bool
}

func (l Loader) Load() (Result, errs.List) {
	res := Result{
		ConfigFile: l.name(ConfigFileName),
		LocalFile:  l.name(LocalFileName),
	}
	var list errs.List
	l.loadConfig(&res, &list)
	l.loadLocal(&res, &list)
	return res, list
}

func (l Loader) loadConfig(res *Result, list *errs.List) {
	pos := errs.At(res.ConfigFile, 0, 0)
	src, found, err := readFile(l.abs(ConfigFileName))
	if err != nil {
		list.Add(diag(pos, "cannot read the file: %v", err))
		return
	}
	if !found {
		return
	}
	res.ConfigFound = true
	res.ConfigSource = src

	cfg, keys, d := ParseConfig(res.ConfigFile, src)
	res.Config = cfg
	res.ConfigKeys = keys
	list.Append(d.Errors)
	res.Warnings.Append(d.Warnings)

	list.Append(ValidatePaths(l.root(), cfg, keys))
	list.Append(ValidateCheckIDs(cfg, keys, l.KnownCheckID))
}

func (l Loader) loadLocal(res *Result, list *errs.List) {
	pos := errs.At(res.LocalFile, 0, 0)
	abs := l.abs(LocalFileName)
	exists, err := regularFileExists(abs)
	if err != nil {
		list.Add(diag(pos, "cannot read the file: %v", err))
		return
	}
	if !exists {
		res.LocalStatus = LocalAbsent
		return
	}

	if l.Git == nil && !l.NoGit {
		res.LocalStatus = LocalRefused
		list.Add(diag(pos, "cannot tell whether git tracks the file: no git tracker was wired into the loader"))
		return
	}
	state, reason := l.trackState()
	if state == TrackTracked {
		res.LocalStatus = LocalRefused
		list.Add(diag(pos,
			"the file is under version control: it describes the trust of this machine and cannot come from the repository",
		).WithHint("Remove it from the index or move the settings to " + res.ConfigFile + "."))
		return
	}
	res.LocalStatus = LocalTrusted
	if state == TrackUnknown {
		res.LocalStatus = LocalDegraded
	}

	src, found, err := readFile(abs)
	if err != nil {
		list.Add(diag(pos, "cannot read the file: %v", err))
		return
	}
	if !found {
		res.LocalStatus = LocalAbsent
		return
	}

	local, keys, d := ParseLocal(res.LocalFile, src)
	res.Local = local
	res.LocalKeys = keys
	list.Append(d.Errors)
	res.Warnings.Append(d.Warnings)

	l.dropUntrustedKeys(res, reason)
}

func (l Loader) dropUntrustedKeys(res *Result, reason string) {
	inCI := l.inGitLabCI()
	if res.Local.PasswordCommand != "" {
		switch {
		case inCI:
			res.Local.PasswordCommand = ""
			res.Warnings.Add(diag(res.LocalKeys.Pos("password_command"),
				"password_command is ignored: glci is running inside GitLab CI",
			).WithHint("Inside CI the only thing that can set a command is a commit; use GLCI_MASTER_PASSWORD instead."))
		case res.LocalStatus == LocalDegraded:
			res.Local.PasswordCommand = ""
			res.Warnings.Add(diag(res.LocalKeys.Pos("password_command"),
				"password_command is ignored: whether git tracks the file is unknown",
			).WithHint(reason))
		}
	}
	if res.LocalStatus == LocalDegraded && len(res.Local.AllowSecretHosts) > 0 {
		res.Local.AllowSecretHosts = nil
		res.AllowSecretHostsIgnored = true
		res.Warnings.Add(diag(res.LocalKeys.Pos("allow_secret_hosts"),
			"allow_secret_hosts is ignored: whether git tracks the file is unknown",
		).WithHint(reason))
	}
	if res.LocalStatus == LocalDegraded && res.Local.AllowLocalNetwork {
		res.Local.AllowLocalNetwork = false
		res.Warnings.Add(diag(res.LocalKeys.Pos("allow_local_network"),
			"allow_local_network is ignored: whether git tracks the file is unknown",
		).WithHint(reason))
	}
}

func (l Loader) trackState() (TrackState, string) {
	if l.NoGit {
		return TrackUnknown, "--no-git was given, so git was not asked."
	}
	state, err := l.Git.Tracked(l.root(), l.name(LocalFileName))
	if state == TrackUnknown {
		if err != nil {
			return state, "git could not answer: " + oneLine(err.Error()) + "."
		}
		return state, "git could not answer."
	}
	return state, ""
}

func (l Loader) inGitLabCI() bool {
	lookup := l.Env
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return vars.InsideCI(lookup)
}

func (l Loader) root() string {
	if l.Root == "" {
		return "."
	}
	return l.Root
}

func (l Loader) dir() string {
	if l.Dir == "" {
		return DefaultDir
	}
	return l.Dir
}

func (l Loader) name(file string) string {
	return path.Join(filepath.ToSlash(l.dir()), file)
}

func (l Loader) abs(file string) string {
	return filepath.Join(l.root(), filepath.FromSlash(l.dir()), file)
}

func ParseConfig(file string, src []byte) (Config, Keys, Diags) {
	var cfg Config
	keys, d := decode(file, src, &cfg, fixtureVariableTwice)
	if keys.parsed() {
		validateConfig(cfg, keys, &d)
	}
	return cfg, keys, d
}

func ParseLocal(file string, src []byte) (Local, Keys, Diags) {
	var local Local
	keys, d := decode(file, src, &local, nil)
	if id := local.ProjectID; id != nil && *id < 1 {
		d.Errors.Add(diag(keys.Pos("project_id"), "project_id must be a positive integer, got %d", *id))
	}
	return local, keys, d
}

func decode(file string, src []byte, out any, twice func(path string) (string, bool)) (Keys, Diags) {
	var d Diags
	doc, err := yamlutil.Decode(file, src, out)
	if err != nil {
		var syn *yamlutil.SyntaxError
		if errors.As(err, &syn) {
			d.Errors.Add(diag(errs.At(syn.Pos.File, syn.Pos.Line, syn.Pos.Col), "%s", syn.Msg))
		} else {
			d.Errors.Add(diag(errs.At(file, 0, 0), "cannot parse the file: %v", err))
		}
		return Keys{file: file}, d
	}
	keys := Keys{file: file, doc: doc}
	for _, u := range doc.Unknown {
		msg := u.Msg
		if looksSecret(msg) {
			msg = "unknown key; it is not shown, because it looks like the value of a secret"
		}
		d.Errors.Add(diag(errs.At(u.Pos.File, u.Pos.Line, u.Pos.Col), "%s", msg))
	}
	for _, dup := range doc.Dupes {
		at := errs.At(dup.Pos.File, dup.Pos.Line, dup.Pos.Col)
		if twice != nil {
			if msg, isError := twice(dup.Path); isError {
				d.Errors.Add(diag(at, "%s", msg))

				continue
			}
		}
		d.Warnings.Add(diag(at, "%s", dup.Msg))
	}
	return keys, d
}

func fixtureVariableTwice(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "template.fixtures[")
	if !ok {
		return "", false
	}
	index, rest, ok := strings.Cut(rest, "]")
	if !ok || index == "" || strings.Trim(index, "0123456789") != "" {
		return "", false
	}
	name, ok := strings.CutPrefix(rest, ".variables.")
	if !ok || name == "" {
		return "", false
	}

	return path + " is written twice: fixture variables are a flat mapping, and each name is set once", true
}

func diag(pos errs.Position, format string, args ...any) errs.Error {
	return errs.Newf("", pos, format, args...)
}

func readFile(name string) ([]byte, bool, error) {
	src, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return src, true, nil
}

func regularFileExists(name string) (bool, error) {
	info, err := os.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !info.IsDir(), nil
}

func oneLine(msg string) string {
	return strings.Join(strings.Fields(msg), " ")
}
