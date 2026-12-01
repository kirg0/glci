package secrets_test

import (
	"encoding/base64"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/secrets"
)

const alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func synthToken(seed uint64, n int) string {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	b := make([]byte, n)
	for i := range b {
		b[i] = alnum[r.IntN(len(alnum))]
	}

	return string(b)
}

func synthBytes(seed uint64, n int) []byte {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.IntN(256))
	}

	return b
}

func wireString(s string) []byte {
	return append([]byte{0, 0, 0, byte(len(s))}, s...)
}

func sshBlob(keyType string, parts ...[]byte) string {
	blob := wireString(keyType)
	for _, p := range parts {
		blob = append(blob, 0, 0, 0, byte(len(p)))
		blob = append(blob, p...)
	}

	return base64.StdEncoding.EncodeToString(blob)
}

type wantLeak struct {
	needle string
	kind   secrets.LeakKind
}

func positionOf(t *testing.T, src, needle string) (int, int) {
	t.Helper()

	src = strings.TrimPrefix(src, "\xEF\xBB\xBF")
	if strings.Count(src, needle) != 1 {
		t.Fatalf("fixture holds %d copies of %q, want exactly one", strings.Count(src, needle), needle)
	}
	at := strings.Index(src, needle)
	line := 1 + strings.Count(src[:at], "\n")
	col := at - (strings.LastIndex(src[:at], "\n") + 1) + 1

	return line, col
}

const (
	awsKey    = "AKIAZZZQ7M2XK9TT4WPB"
	jwtBody   = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ6enoifQ."
	jwtSigned = jwtBody + "c2lnbmF0dXJlenp6"
)

func TestScanLeaks(t *testing.T) {
	t.Parallel()

	rand32 := synthToken(1, 32)
	rand40 := synthToken(2, 40)
	patTail := synthToken(3, 20)
	nixName := "cache.example.org-1:"
	nixPub := base64.StdEncoding.EncodeToString(synthBytes(4, 32))
	nixPriv := base64.StdEncoding.EncodeToString(synthBytes(5, 64))
	ed25519 := sshBlob("ssh-ed25519", synthBytes(6, 32))
	rsa := sshBlob("ssh-rsa", []byte{1, 0, 1}, synthBytes(7, 100))
	notSSH := sshBlob("zzz-ed25519", synthBytes(6, 32))

	tests := []struct {
		name string
		why  string
		src  string
		want []wantLeak
	}{
		{"aws access key", "AKIA prefix plus 16 upper-case alphanumerics", "aws:\n  key: " + awsKey + "\n", []wantLeak{{awsKey, secrets.LeakAWSAccessKey}}},
		{"aws temporary key", "ASIA is the STS prefix", "key: ASIAZZZQ7M2XK9TT4WPB\n", []wantLeak{{"ASIAZZZQ7M2XK9TT4WPB", secrets.LeakAWSAccessKey}}},
		{"aws key glued to a letter", "word boundary: a longer upper-case word is not a key", "key: X" + awsKey + "\n", nil},
		{"aws key with a longer tail", "word boundary at the end", "key: " + awsKey + "Q\n", nil},
		{"jwt with an empty signature", "unsecured JWT ends with a dot", "token: " + jwtBody + "\n", []wantLeak{{jwtBody, secrets.LeakJWT}}},
		{"jwt with a signature", "three segments", "token: " + jwtSigned + "\n", []wantLeak{{jwtSigned, secrets.LeakJWT}}},
		{"short jwt-looking value", "segments too short for a JWT", "token: eyJfoo.eyJbar.\n", nil},
		{"pem rsa", "RSA PRIVATE KEY header", "key: |\n  -----BEGIN RSA PRIVATE KEY-----\n", []wantLeak{{"-----BEGIN RSA PRIVATE KEY-----", secrets.LeakPEMPrivateKey}}},
		{"pem ec", "EC PRIVATE KEY header", "key: |\n  -----BEGIN EC PRIVATE KEY-----\n", []wantLeak{{"-----BEGIN EC PRIVATE KEY-----", secrets.LeakPEMPrivateKey}}},
		{"pem dsa", "DSA PRIVATE KEY header", "key: |\n  -----BEGIN DSA PRIVATE KEY-----\n", []wantLeak{{"-----BEGIN DSA PRIVATE KEY-----", secrets.LeakPEMPrivateKey}}},
		{"pem openssh", "OPENSSH PRIVATE KEY header", "key: |\n  -----BEGIN OPENSSH PRIVATE KEY-----\n", []wantLeak{{"-----BEGIN OPENSSH PRIVATE KEY-----", secrets.LeakPEMPrivateKey}}},
		{"pem encrypted", "ENCRYPTED PRIVATE KEY header", "key: |\n  -----BEGIN ENCRYPTED PRIVATE KEY-----\n", []wantLeak{{"-----BEGIN ENCRYPTED PRIVATE KEY-----", secrets.LeakPEMPrivateKey}}},
		{"pem bare", "PRIVATE KEY header without algorithm", "key: |\n  -----BEGIN PRIVATE KEY-----\n", []wantLeak{{"-----BEGIN PRIVATE KEY-----", secrets.LeakPEMPrivateKey}}},
		{"pem pgp block", "PGP PRIVATE KEY BLOCK header", "key: |\n  -----BEGIN PGP PRIVATE KEY BLOCK-----\n", []wantLeak{{"-----BEGIN PGP PRIVATE KEY BLOCK-----", secrets.LeakPEMPrivateKey}}},
		{"pem certificate", "a certificate is public", "cert: |\n  -----BEGIN CERTIFICATE-----\n", nil},
		{"pem public key", "a public key is public", "cert: |\n  -----BEGIN PUBLIC KEY-----\n", nil},
		{"random base64 of 32 characters", "high entropy token", "pass: " + rand32 + "\n", []wantLeak{{rand32, secrets.LeakHighEntropy}}},
		{"random base64 of 40 characters", "high entropy token", "pass: " + rand40 + "\n", []wantLeak{{rand40, secrets.LeakHighEntropy}}},
		{"glpat style token", "prefix and dash belong to the token", "pass: glpat-" + patTail + "\n", []wantLeak{{"glpat-" + patTail, secrets.LeakHighEntropy}}},
		{"sha256 digest", "hex has no upper-case letters", "image: x@sha256:" + strings.Repeat("0a1b2c3d", 8) + "\n", nil},
		{"git sha", "hex has no upper-case letters", "ref: " + strings.Repeat("0a1b2c3d4e", 4) + "\n", nil},
		{"predefined variable", "no lower-case and no digits", "image: $CI_REGISTRY_IMAGE\n", nil},
		{"secret reference", "a reference is not a value", "token: '@secret:CORP_TOKEN'\n", nil},
		{"secret name", "a name is not a value", "token_secret: GITLAB_TOKEN\n", nil},
		{"ordinary paths", "paths and words are not secrets", "a: /usr/local/bin/some-tool-name/subdir\nb: ./build/output/linux-amd64/glci\n", nil},
		{"ssh ed25519 public key", "OpenSSH wire format is public", "key: ssh-ed25519 " + ed25519 + " user@host\n", nil},
		{"ssh rsa public key", "OpenSSH wire format is public", "key: ssh-rsa " + rsa + " user@host\n", nil},
		{"ssh-looking blob of another type", "control: the same shape under a non-ssh type is a finding", "key: zzz " + notSSH + "\n", []wantLeak{{notSSH, secrets.LeakHighEntropy}}},
		{"nix public key", "32 bytes after name-digits: is public", "key: " + nixName + nixPub + "\n", nil},
		{"nix private key", "64 bytes under the same prefix is private", "key: " + nixName + nixPriv + "\n", []wantLeak{{nixPriv, secrets.LeakHighEntropy}}},
		{"nix public bytes without the prefix", "control: only the prefix makes it public", "key: " + nixPub + "\n", []wantLeak{{nixPub, secrets.LeakHighEntropy}}},
		{"finding in a yaml comment", "comments are scanned", "a: 1\n# " + awsKey + "\n", []wantLeak{{awsKey, secrets.LeakAWSAccessKey}}},
		{"bom", "BOM is not a column", "\xEF\xBB\xBFkey: " + awsKey + "\n", []wantLeak{{awsKey, secrets.LeakAWSAccessKey}}},
		{"crlf", "CR is not a column and does not hide the next line", "a: 1\r\nkey: " + awsKey + "\r\nb: " + rand32 + "\r\n", []wantLeak{{awsKey, secrets.LeakAWSAccessKey}, {rand32, secrets.LeakHighEntropy}}},
		{"order of several findings", "line, then column, whatever the kind", "x: " + jwtSigned + " " + awsKey + "\ny: |\n  -----BEGIN PRIVATE KEY-----\nz: " + rand32 + "\n", []wantLeak{{jwtSigned, secrets.LeakJWT}, {awsKey, secrets.LeakAWSAccessKey}, {"-----BEGIN PRIVATE KEY-----", secrets.LeakPEMPrivateKey}, {rand32, secrets.LeakHighEntropy}}},
		{"specific kind wins over entropy", "a JWT body is also a high-entropy token and is reported once", "t: " + jwtSigned + "\n", []wantLeak{{jwtSigned, secrets.LeakJWT}}},
		{"empty source", "nothing to scan", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var want []secrets.Leak
			for _, w := range tc.want {
				line, col := positionOf(t, tc.src, w.needle)
				want = append(want, secrets.Leak{Line: line, Column: col, Kind: w.kind})
			}
			got := secrets.ScanLeaks([]byte(tc.src))
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("why: %s\nScanLeaks (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(got, secrets.ScanLeaks([]byte(tc.src))); diff != "" {
				t.Errorf("why: %s\ntwo runs differ (-first +second):\n%s", tc.why, diff)
			}
		})
	}
}
