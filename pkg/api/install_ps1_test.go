package api

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// install.ps1 checks releases against the RSA release key. Its functions run
// under PowerShell where there is one, with a throwaway key.
func TestWindowsInstallerVerifiesDownloads(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "packaging", "windows", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := os.ReadFile(filepath.Join("..", "..", "packaging", "keys", "orion-belt.rsa.pub"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(pub)
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	release := parsed.(*rsa.PublicKey)
	pinned := base64.StdEncoding.EncodeToString(release.N.Bytes())
	script := string(raw)
	if strings.Count(script, pinned) != 1 || release.E != 65537 {
		t.Fatal("install.ps1 does not pin packaging/keys/orion-belt.rsa.pub")
	}
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("PowerShell is not installed")
	}

	trusted, _ := rsa.GenerateKey(rand.Reader, 2048)
	rogue, _ := rsa.GenerateKey(rand.Reader, 2048)
	i, j := strings.Index(script, "$ErrorActionPreference"), strings.Index(script, "if ($Uninstall) {")
	if i < 0 || j < i {
		t.Fatal("install.ps1 is not laid out as expected")
	}
	functions := strings.Replace(script[i:j], pinned, base64.StdEncoding.EncodeToString(trusted.N.Bytes()), 1)

	sums := func(data string) []byte {
		h := sha256.Sum256([]byte(data))
		return []byte(hex.EncodeToString(h[:]) + "  tools.zip\n")
	}
	run := func(signer *rsa.PrivateKey, listed string, allow string) (string, error) {
		t.Helper()
		dir := t.TempDir()
		writeFile(t, dir, "tools.zip", "genuine")
		writeFile(t, dir, "checksums.txt", string(sums(listed)))
		if signer != nil {
			digest := sha256.Sum256(sums(listed))
			sig, err := rsa.SignPKCS1v15(rand.Reader, signer, crypto.SHA256, digest[:])
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "checksums.txt.rsa.sig", string(sig))
		}
		// The release is a directory here, so the download is a copy.
		test := "$AllowUnsigned = $" + allow + "\n" + functions + `
function Invoke-WebRequest([switch]$UseBasicParsing, [string]$Uri, [string]$OutFile) { Copy-Item $Uri $OutFile }
$out = Join-Path $PSScriptRoot "out"
New-Item -ItemType Directory $out | Out-Null
Get-Verified $PSScriptRoot "tools.zip" (Join-Path $out "tools.zip")
Say "verified"
`
		cmd := exec.Command(pwsh, "-NoProfile", "-File", writeFile(t, dir, "test.ps1", test))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, tc := range []struct {
		name   string
		signer *rsa.PrivateKey
		listed string
		allow  string
		want   string
		ok     bool
	}{
		{"signed release", trusted, "genuine", "false", "verified", true},
		{"tampered file", trusted, "other", "false", "checksum mismatch", false},
		{"another key", rogue, "genuine", "false", "not signed by the Orion Belt release key", false},
		{"no signature", nil, "genuine", "false", "no signature", false},
		{"opt-out", nil, "genuine", "true", "WARNING", true},
	} {
		out, err := run(tc.signer, tc.listed, tc.allow)
		if (err == nil) != tc.ok || !strings.Contains(strings.Join(strings.Fields(out), " "), tc.want) {
			t.Errorf("%s: %v\n%s", tc.name, err, out)
		}
	}
}
