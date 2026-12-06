package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

const (
	repository  = "kirg0/glci"
	homepage    = "https://github.com/" + repository
	description = "Validate and run GitLab CI/CD pipelines locally"
	license     = "Apache-2.0"
)

type platform struct {
	goos, goarch, ext string
}

func platforms() []platform {
	return []platform{
		{"linux", "amd64", "tar.gz"},
		{"linux", "arm64", "tar.gz"},
		{"darwin", "amd64", "tar.gz"},
		{"darwin", "arm64", "tar.gz"},
		{"windows", "amd64", "zip"},
		{"windows", "arm64", "zip"},
	}
}

type download struct {
	URL  string `json:"url"`
	Hash string `json:"hash"`
}

type scoopArchitectures struct {
	X64   download `json:"64bit"`
	ARM64 download `json:"arm64"`
}

type scoopManifest struct {
	Version      string             `json:"version"`
	Description  string             `json:"description"`
	Homepage     string             `json:"homepage"`
	License      string             `json:"license"`
	Architecture scoopArchitectures `json:"architecture"`
	Bin          string             `json:"bin"`
}

type formulaData struct {
	Description, Homepage, Version, License string
	DarwinAMD64, DarwinARM64                download
	LinuxAMD64, LinuxARM64                  download
}

const formulaTemplate = `class Glci < Formula
  desc "{{.Description}}"
  homepage "{{.Homepage}}"
  version "{{.Version}}"
  license "{{.License}}"

  on_macos do
    on_intel do
      url "{{.DarwinAMD64.URL}}"
      sha256 "{{.DarwinAMD64.Hash}}"
    end
    on_arm do
      url "{{.DarwinARM64.URL}}"
      sha256 "{{.DarwinARM64.Hash}}"
    end
  end

  on_linux do
    on_intel do
      url "{{.LinuxAMD64.URL}}"
      sha256 "{{.LinuxAMD64.Hash}}"
    end
    on_arm do
      url "{{.LinuxARM64.URL}}"
      sha256 "{{.LinuxARM64.Hash}}"
    end
  end

  def install
    bin.install "glci"
  end

  test do
    (testpath/".gitlab-ci.yml").write "job: {script: [\"true\"]}\n"
    assert_match "\"version\":\"#{version}\"", shell_output("#{bin}/glci lint --output json")
  end
end
`

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("pkgmeta", flag.ContinueOnError)
	fs.SetOutput(stderr)
	checksums := fs.String("checksums", "", "path of glci_<version>_checksums.txt")
	out := fs.String("out", "", "directory that receives Formula/glci.rb and bucket/glci.json")
	version := fs.String("version", "", "version the checksums file must carry, without the leading v")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "pkgmeta: takes no positional arguments")
		return exitUsage
	}
	if *checksums == "" || *out == "" {
		_, _ = fmt.Fprintln(stderr, "pkgmeta: -checksums and -out are required")
		return exitUsage
	}
	if err := generate(*checksums, *out, *version); err != nil {
		_, _ = fmt.Fprintln(stderr, "pkgmeta: "+err.Error())
		return exitFailure
	}
	return exitOK
}

func generate(checksums, out, version string) error {
	src, err := readFileBytes(checksums)
	if err != nil {
		return err
	}
	formula, manifest, err := render(filepath.Base(checksums), src, version)
	if err != nil {
		return err
	}
	if err := writeFileBytes(filepath.Join(out, "Formula", "glci.rb"), formula); err != nil {
		return err
	}
	return writeFileBytes(filepath.Join(out, "bucket", "glci.json"), manifest)
}

func render(checksumsName string, checksums []byte, version string) (formula, manifest []byte, err error) {
	nameRe := regexp.MustCompile(`^glci_((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?)_checksums\.txt$`)
	m := nameRe.FindStringSubmatch(checksumsName)
	if m == nil {
		return nil, nil, fmt.Errorf("%s is not glci_<version>_checksums.txt", checksumsName)
	}
	if version != "" && version != m[1] {
		return nil, nil, fmt.Errorf("%s carries version %s, want %s", checksumsName, m[1], version)
	}
	version = m[1]

	downloads, err := parseChecksums(checksumsName, checksums, version)
	if err != nil {
		return nil, nil, err
	}
	get := func(goos, goarch string) download {
		return downloads[goos+"_"+goarch]
	}

	var buf bytes.Buffer
	tmpl := template.Must(template.New("formula").Parse(formulaTemplate))
	if err := tmpl.Execute(&buf, formulaData{
		Description: description,
		Homepage:    homepage,
		Version:     version,
		License:     license,
		DarwinAMD64: get("darwin", "amd64"),
		DarwinARM64: get("darwin", "arm64"),
		LinuxAMD64:  get("linux", "amd64"),
		LinuxARM64:  get("linux", "arm64"),
	}); err != nil {
		return nil, nil, err
	}

	manifest, err = json.MarshalIndent(scoopManifest{
		Version:     version,
		Description: description,
		Homepage:    homepage,
		License:     license,
		Architecture: scoopArchitectures{
			X64:   get("windows", "amd64"),
			ARM64: get("windows", "arm64"),
		},
		Bin: "glci.exe",
	}, "", "    ")
	if err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), append(manifest, '\n'), nil
}

func parseChecksums(checksumsName string, checksums []byte, version string) (map[string]download, error) {
	hashRe := regexp.MustCompile(`^[0-9a-f]{64}$`)
	wanted := map[string]string{}
	for _, p := range platforms() {
		wanted[fmt.Sprintf("glci_%s_%s_%s.%s", version, p.goos, p.goarch, p.ext)] = p.goos + "_" + p.goarch
	}

	var problems []error
	seen := map[string]bool{}
	downloads := map[string]download{}
	for i, line := range strings.Split(string(checksums), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			problems = append(problems, fmt.Errorf("%s:%d: want <sha256> <file>", checksumsName, i+1))
			continue
		}
		hash, file := fields[0], fields[1]
		key, ok := wanted[file]
		if !ok {
			continue
		}
		if seen[key] {
			problems = append(problems, fmt.Errorf("%s:%d: %s is listed twice", checksumsName, i+1, file))
			continue
		}
		seen[key] = true
		if !hashRe.MatchString(hash) {
			problems = append(problems, fmt.Errorf("%s:%d: the hash of %s is not 64 lowercase hex digits", checksumsName, i+1, file))
			continue
		}
		downloads[key] = download{
			URL:  fmt.Sprintf("%s/releases/download/v%s/%s", homepage, version, file),
			Hash: hash,
		}
	}
	for _, p := range platforms() {
		if !seen[p.goos+"_"+p.goarch] {
			problems = append(problems, fmt.Errorf("%s: no archive for %s/%s", checksumsName, p.goos, p.goarch))
		}
	}
	return downloads, errors.Join(problems...)
}

//nolint:forbidigo // command-line path, never from YAML
func readFileBytes(path string) ([]byte, error) {
	return os.ReadFile(path)
}

//nolint:forbidigo // command-line path, never from YAML
func writeFileBytes(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}
