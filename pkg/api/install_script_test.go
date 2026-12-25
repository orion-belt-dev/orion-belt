package api

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orion-belt-dev/orion-belt/packaging/keys"
)

func readInstallScript(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "scripts", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestInstallScriptPinsReleaseKeys(t *testing.T) {
	script := readInstallScript(t)
	apk, err := os.ReadFile(filepath.Join("..", "..", "packaging", "keys", "orion-belt.rsa.pub"))
	if err != nil {
		t.Fatal(err)
	}
	for what, want := range map[string]string{
		"fingerprint": "RELEASE_FPR=" + keys.ReleaseFingerprint() + "\n",
		"release key": strings.TrimSpace(keys.ReleaseKey()),
		"apk key":     strings.TrimSpace(string(apk)),
	} {
		if !strings.Contains(script, want) {
			t.Errorf("install.sh does not pin the %s in packaging/keys", what)
		}
	}
}

// This runs install.sh's functions under sh, with a throwaway key
// in place of the release key and a directory in place of the release.
func TestInstallScriptVerifiesDownloads(t *testing.T) {
	h := newVerifyHarness(t)
	const name = "tools.tar.gz"
	good := []byte("genuine")
	rogue := h.genKey("Rogue <rogue@example.com>")

	script := readInstallScript(t)
	i, j := strings.Index(script, "# BEGIN release-keys\n"), strings.Index(script, "# END release-keys\n")
	if i < 0 || j < i {
		t.Fatal("release-keys markers missing from install.sh")
	}
	script = script[:i] + "RELEASE_FPR=" + h.trusted + "\nrelease_key() {\n\tcat <<'RELEASE_KEY'\n" + h.pubKey + "\nRELEASE_KEY\n}\n" + script[j:]
	// Everything but the final call to main.
	k := strings.LastIndex(script, "\nmain")
	if k < 0 {
		t.Fatal("install.sh no longer ends by calling main")
	}
	script = script[:k] + "\ndownload " + name + "\ncat \"$TMP/" + name + "\"\n"
	path := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(env []string, args ...string) (string, error) {
		t.Helper()
		release := t.TempDir()
		for name, data := range h.files {
			writeFile(t, release, name, string(data))
		}
		cmd := exec.Command("sh", append([]string{path, "--version", "1.4.0"}, args...)...)
		cmd.Env = append(append(os.Environ(), "ORION_RELEASE_URL=file://"+release), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	h.publish(h.trusted, map[string][]byte{name: good})
	h.files[name] = good
	if out, err := run(nil); err != nil || !strings.Contains(out, "release signature ok") || !strings.HasSuffix(out, "genuine") {
		t.Errorf("signed release: %v %s", err, out)
	}
	h.files[name] = []byte("tampered")
	if out, err := run(nil); err == nil || !strings.Contains(out, "checksum mismatch") {
		t.Errorf("tampered file: %v %s", err, out)
	}

	h.publish(rogue, map[string][]byte{name: good})
	h.files[name] = good
	if out, err := run(nil); err == nil || !strings.Contains(out, "not signed by the Orion Belt release key") {
		t.Errorf("another key's signature: %v %s", err, out)
	}
	delete(h.files, "checksums.txt.sig")
	if out, err := run(nil); err == nil || !strings.Contains(out, "no signature") {
		t.Errorf("missing signature: %v %s", err, out)
	}
	if out, err := run(nil, "--allow-unsigned"); err != nil || !strings.Contains(out, "WARNING") || !strings.HasSuffix(out, "genuine") {
		t.Errorf("--allow-unsigned: %v %s", err, out)
	}

	// Without gpg, and without a package manager to install it, it stops.
	bin := t.TempDir()
	for _, tool := range []string{"sh", "uname", "mktemp", "cp", "rm", "cat", "awk", "id", "mkdir", "touch", "cut", "sha256sum"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skip("no " + tool)
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := run([]string{"PATH=" + bin}); err == nil || !strings.Contains(out, "gpg is needed") {
		t.Errorf("without gpg: %v %s", err, out)
	}
}
