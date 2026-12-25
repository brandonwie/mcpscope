package oauth

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The service does not start with a key store that it cannot open. Only its log said why, and every
// command advised to start it.
func TestFindDamage(t *testing.T) {
	home := t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	t.Setenv("HOME", home)
	state := filepath.Join(home, ".mcpscope")
	vault := filepath.Join(state, "vault")
	none := func(when string) {
		t.Helper()
		if d := FindDamage(state); d != (Damage{}) {
			t.Errorf("%s: %+v", when, d)
		}
	}
	none("no folder")
	if exists(state) {
		t.Error("the look made a folder")
	}
	store, err := NewStore(state)
	if err != nil {
		t.Fatal(err)
	}
	none("no store")
	save := func(server string) {
		t.Helper()
		if err := store.Put(TokenRecord{ServerID: server, UpstreamURL: "https://mcp.notion.com/mcp", AccessToken: "made-up"}); err != nil {
			t.Fatal(err)
		}
	}
	save("notion")
	none("a good store")

	file, key := filepath.Join(vault, "tokens.enc"), filepath.Join(vault, "vault.key")
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for name, hurt := range map[string]func() error{
		"one other byte": func() error {
			bad := append([]byte{}, good...)
			bad[len(bad)/2] ^= 0xff
			return os.WriteFile(file, bad, 0o600)
		},
		"a part of it":        func() error { return os.WriteFile(file, good[:5], 0o600) },
		"no key":              func() error { return os.Rename(key, key+".old") },
		"a key that is empty": func() error { return errors.Join(os.Rename(key, key+".old"), os.WriteFile(key, nil, 0o600)) },
	} {
		if err := hurt(); err != nil {
			t.Fatal(err)
		}
		d := FindDamage(state)
		if d.Err == nil || !strings.HasPrefix(d.Why, "The key store in ~/.mcpscope/vault is damaged") || d.Command != "mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged" {
			t.Errorf("%s: %+v", name, d)
		}
		if exists(key + ".old") {
			if err := os.Rename(key+".old", key); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(file, good, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	none("a good store again")

	// The command works as it is, also a second time.
	for _, want := range []string{"vault-damaged", "vault-damaged-2"} {
		if err := os.WriteFile(file, good[:5], 0o600); err != nil {
			t.Fatal(err)
		}
		d := FindDamage(state)
		if out, err := exec.Command("sh", "-c", d.Command).CombinedOutput(); err != nil || !exists(filepath.Join(state, want, "tokens.enc")) {
			t.Fatalf("%s: %v %s", d.Command, err, out)
		}
		none("after " + d.Command)
		save("notion")
		none("a new sign-in")
	}

	if os.Geteuid() == 0 {
		return // root can read everything
	}
	if err := os.Chmod(vault, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(vault, 0o700) })
	d := FindDamage(state)
	if d.Err == nil || d.Why != "MCPScope may not read its key store in ~/.mcpscope/vault" {
		t.Errorf("%+v", d)
	}
	if out, err := exec.Command("sh", "-c", d.Command).CombinedOutput(); err != nil {
		t.Errorf("%s: %v %s", d.Command, err, out)
	}
	none("after " + d.Command)
}
