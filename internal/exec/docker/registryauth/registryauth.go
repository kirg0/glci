package registryauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	osexec "os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	dockerHub        = "docker.io"
	dockerHubIndex   = "index.docker.io"
	helperPrefix     = "docker-credential-"
	tokenUsername    = "<token>"
	notFoundResponse = "credentials not found in native keychain"
)

var ErrPathTraversal = errors.New("path traversal is not allowed")

type AuthConfig struct {
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	Auth          string `json:"auth,omitempty"`
	ServerAddress string `json:"serveraddress,omitempty"`
	IdentityToken string `json:"identitytoken,omitempty"`
	RegistryToken string `json:"registrytoken,omitempty"`
}

type Helper func(ctx context.Context, program, action, stdin string) (stdout []byte, err error)

func RunHelper(ctx context.Context, program, action, stdin string) ([]byte, error) {
	cmd := osexec.CommandContext(ctx, program, action)
	cmd.Stdin = strings.NewReader(stdin)

	return cmd.Output()
}

func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, ".docker", "config.json"), nil
}

type Resolver struct {
	ConfigPath string
	Helper     Helper
}

type entry struct {
	path string
	auth AuthConfig
}

func (r Resolver) Resolve(ctx context.Context, image string) (auth *AuthConfig, warnings []error, err error) {
	file := r.ConfigPath
	if file == "" {
		if file, err = DefaultConfigPath(); err != nil {
			return nil, []error{fmt.Errorf("docker config is not read: %w", err)}, nil
		}
	}
	entries, err := r.entries(ctx, file)
	switch {
	case errors.Is(err, ErrPathTraversal):
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	case err != nil:
		return nil, []error{fmt.Errorf("credentials from %s are not used: %w", file, err)}, nil
	}
	for p := normalizeImage(image); p != ""; p = parentPath(p) {
		for _, e := range entries {
			if e.path == p {
				found := e.auth
				return &found, nil, nil
			}
		}
	}

	return nil, nil, nil
}

func (r Resolver) ResolveStatic(image string) (auth *AuthConfig, helper string, warnings []error, err error) {
	file := r.ConfigPath
	if file == "" {
		if file, err = DefaultConfigPath(); err != nil {
			return nil, "", []error{fmt.Errorf("docker config is not read: %w", err)}, nil
		}
	}
	cf, ok, err := readConfig(file)
	if err == nil && ok {
		err = checkHelperNames(cf)
	}
	switch {
	case errors.Is(err, ErrPathTraversal):
		return nil, "", nil, fmt.Errorf("%s: %w", file, err)
	case err != nil:
		return nil, "", []error{fmt.Errorf("credentials from %s are not used: %w", file, err)}, nil
	case !ok:
		return nil, "", nil, nil
	}

	want := normalizeImage(image)
	helpers := make(map[string]string, len(cf.CredHelpers))
	for _, key := range slices.Sorted(maps.Keys(cf.CredHelpers)) {
		if p := registryPath(key); helpers[p] == "" {
			helpers[p] = cf.CredHelpers[key]
		}
	}
	for p := want; p != ""; p = parentPath(p) {
		if name := helpers[p]; name != "" {
			return nil, helperPrefix + name, nil, nil
		}
	}
	if cf.CredsStore != "" {
		return nil, helperPrefix + cf.CredsStore, nil, nil
	}

	for p := want; p != ""; p = parentPath(p) {
		for _, key := range slices.Sorted(maps.Keys(cf.Auths)) {
			if registryPath(key) != p {
				continue
			}
			a := cf.Auths[key]
			if a.Auth != "" {
				if a.Username, a.Password, err = decodeAuth(a.Auth); err != nil {
					return nil, "", []error{fmt.Errorf("credentials from %s are not used: auths entry %s: %w", file, key, err)}, nil
				}
			}
			a.Auth = ""
			a.ServerAddress = key
			if a.Username == "" && a.IdentityToken == "" && a.RegistryToken == "" {
				return nil, "", nil, nil
			}

			return &a, "", nil, nil
		}
	}

	return nil, "", nil, nil
}

func Encode(auth *AuthConfig) (string, error) {
	if auth == nil {
		return "", nil
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(auth); err != nil {
		return "", err
	}

	return base64.URLEncoding.EncodeToString(buf.Bytes()), nil
}

type configFile struct {
	Auths       map[string]AuthConfig `json:"auths"`
	CredsStore  string                `json:"credsStore"`
	CredHelpers map[string]string     `json:"credHelpers"`
}

func readConfig(file string) (configFile, bool, error) {
	var cf configFile
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return cf, false, nil
	}
	if err != nil {
		return cf, false, err
	}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&cf); err != nil && !errors.Is(err, io.EOF) {
		return cf, false, jsonError(err)
	}

	return cf, true, nil
}

func (r Resolver) entries(ctx context.Context, file string) ([]entry, error) {
	cf, ok, err := readConfig(file)
	if err != nil || !ok {
		return nil, err
	}
	if cf.CredsStore == "" && len(cf.CredHelpers) == 0 && len(cf.Auths) == 0 {
		return nil, nil
	}
	if err := checkHelperNames(cf); err != nil {
		return nil, err
	}

	byKey := make(map[string]AuthConfig, len(cf.Auths))
	for _, key := range slices.Sorted(maps.Keys(cf.Auths)) {
		a := cf.Auths[key]
		if a.Auth != "" {
			if a.Username, a.Password, err = decodeAuth(a.Auth); err != nil {
				return nil, fmt.Errorf("auths entry %s: %w", key, err)
			}
		}
		a.Auth = ""
		a.ServerAddress = key
		byKey[key] = a
	}

	helper := r.Helper
	if helper == nil {
		helper = RunHelper
	}
	fromHelpers := make(map[string]AuthConfig)
	if cf.CredsStore != "" {
		program := helperPrefix + cf.CredsStore
		listed, err := list(ctx, helper, program)
		if err != nil {
			return nil, err
		}
		for _, registry := range slices.Sorted(maps.Keys(listed)) {
			a, err := get(ctx, helper, program, registry)
			if err != nil {
				return nil, err
			}
			fromHelpers[registry] = a
		}
	}
	for _, registry := range slices.Sorted(maps.Keys(cf.CredHelpers)) {
		a, err := get(ctx, helper, helperPrefix+cf.CredHelpers[registry], registry)
		if err != nil {
			return nil, err
		}
		fromHelpers[registry] = a
	}
	maps.Copy(byKey, fromHelpers)

	var entries []entry
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		a := byKey[key]
		p := registryPath(a.ServerAddress)
		if !slices.ContainsFunc(entries, func(e entry) bool { return e.path == p }) {
			entries = append(entries, entry{path: p, auth: a})
		}
	}

	return entries, nil
}

func checkHelperNames(cf configFile) error {
	names := slices.Collect(maps.Values(cf.CredHelpers))
	if cf.CredsStore != "" {
		names = append(names, cf.CredsStore)
	}
	for _, name := range names {
		if name != filepath.Base(name) || strings.ContainsAny(name, `/\`) || name == ".." {
			return fmt.Errorf("credential helper %q: %w", name, ErrPathTraversal)
		}
	}

	return nil
}

func decodeAuth(s string) (user, password string, err error) {
	decLen := base64.StdEncoding.DecodedLen(len(s))
	decoded := make([]byte, decLen)
	n, err := base64.StdEncoding.Decode(decoded, []byte(s))
	if err != nil {
		return "", "", errors.New("auth is not valid base64")
	}
	if n > decLen {
		return "", "", errors.New("auth decodes past its length")
	}
	user, password, ok := strings.Cut(string(decoded), ":")
	if !ok || user == "" {
		return "", "", errors.New("auth is not in the form user:password")
	}

	return user, strings.Trim(password, "\x00"), nil
}

func list(ctx context.Context, helper Helper, program string) (map[string]string, error) {
	out, err := helper(ctx, program, "list", "unused")
	if err != nil {
		return nil, fmt.Errorf("%s list: %w", program, err)
	}
	var listed map[string]string
	if err := json.NewDecoder(bytes.NewReader(out)).Decode(&listed); err != nil {
		return nil, fmt.Errorf("%s list: %w", program, jsonError(err))
	}

	return listed, nil
}

func get(ctx context.Context, helper Helper, program, registry string) (AuthConfig, error) {
	out, err := helper(ctx, program, "get", registry)
	if err != nil {
		if strings.TrimSpace(string(out)) == notFoundResponse {
			return AuthConfig{}, nil
		}

		return AuthConfig{}, fmt.Errorf("%s get %s: %w", program, registry, err)
	}
	var creds struct {
		Username string
		Secret   string
	}
	if err := json.NewDecoder(bytes.NewReader(out)).Decode(&creds); err != nil {
		return AuthConfig{}, fmt.Errorf("%s get %s: %w", program, registry, jsonError(err))
	}
	a := AuthConfig{ServerAddress: registry}
	if creds.Username == tokenUsername {
		a.IdentityToken = creds.Secret
	} else {
		a.Username = creds.Username
		a.Password = creds.Secret
	}

	return a, nil
}

func jsonError(err error) error {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return fmt.Errorf("invalid JSON at offset %d", syntax.Offset)
	}
	var typ *json.UnmarshalTypeError
	if errors.As(err, &typ) {
		return fmt.Errorf("JSON %s where %s is expected at offset %d", typ.Value, typ.Type, typ.Offset)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("truncated JSON")
	}

	return errors.New("invalid JSON")
}

func registryPath(ref string) string {
	if rest, ok := cutScheme(ref); ok {
		host, _, _ := strings.Cut(rest, "/")
		host = strings.ToLower(host)
		if host == dockerHubIndex {
			return dockerHub
		}

		return host
	}
	p := strings.TrimSuffix(ref, "/")
	tag := strings.LastIndex(p, ":")
	slash := strings.LastIndex(p, "/")
	if slash != -1 && tag > slash {
		p = p[:tag]
	}

	return lowerHost(p)
}

func cutScheme(s string) (string, bool) {
	for _, scheme := range []string{"http://", "https://"} {
		if len(s) >= len(scheme) && strings.EqualFold(s[:len(scheme)], scheme) {
			return s[len(scheme):], true
		}
	}

	return s, false
}

func normalizeImage(name string) string {
	dir, img := path.Split(name)
	img, _, _ = strings.Cut(img, "@")
	img, _, _ = strings.Cut(img, ":")
	n := path.Join(dir, img)
	first, _, hasHost := strings.Cut(n, "/")
	switch {
	case !hasHost || (!strings.Contains(first, ".") && !strings.Contains(first, ":") && !strings.EqualFold(first, "localhost")):
		n = path.Join(dockerHub, n)
	case strings.EqualFold(first, dockerHubIndex):
		_, n, _ = strings.Cut(n, ".")
	}

	return lowerHost(n)
}

func lowerHost(p string) string {
	host, rest, ok := strings.Cut(p, "/")
	if !ok {
		return strings.ToLower(host)
	}

	return strings.ToLower(host) + "/" + rest
}

func parentPath(p string) string {
	i := strings.LastIndex(p, "/")
	if i == -1 {
		return ""
	}

	return p[:i]
}
