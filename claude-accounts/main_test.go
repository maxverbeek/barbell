package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The test binary doubles as the CLI, run against a throwaway HOME.
func TestMain(m *testing.M) {
	if os.Getenv("RUN_CLI") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestAccounts(t *testing.T) {
	tmp := t.TempDir()
	at := func(p string) string { return filepath.Join(tmp, p) }
	liveCreds, config, shared := at(".claude/.credentials.json"), at(".claude.json"), at("claude-usage-limits.json")
	parked := func(name string) string { return at("data/claude-accounts/" + name + "_org/.credentials.json") }

	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	has := func(path string, wants ...string) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(raw), want) {
				t.Fatalf("%s lacks %q:\n%s", path, want, raw)
			}
		}
	}
	gone := func(path string) {
		t.Helper()
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("%s still exists", path)
		}
	}
	// Lapsed access tokens the fake claude never renews, so poll never reaches
	// for the network.
	creds := func(name, refreshExpiry string) string {
		return `{"claudeAiOauth":{"accessToken":"at","refreshToken":"rt-` + name + `","accountUuid":"` + name +
			`","organizationUuid":"org","expiresAt":1,"refreshTokenExpiresAt":` + refreshExpiry +
			`,"subscriptionType":"max","later":"kept"},"mcpOAuth":{"of":"` + name + `"}}`
	}
	profile := func(name string) string {
		return `{"oauthAccount":{"emailAddress":"` + name + `@example.com"},"projects":{"a&b":12345678901234567890}}`
	}
	cli := func(ok bool, args ...string) []account {
		t.Helper()
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = []string{"RUN_CLI=1", "HOME=" + tmp, "XDG_DATA_HOME=" + at("data"),
			"XDG_RUNTIME_DIR=" + tmp, "PATH=" + at("bin") + ":" + os.Getenv("PATH")}
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if (err == nil) != ok {
			t.Fatalf("%v: err %v, output %s, stderr %s", args, err, out, stderr.String())
		}
		var list []account
		if ok && args[0] != "add" {
			if err := json.Unmarshal(out, &list); err != nil {
				t.Fatal(err)
			}
		}
		return list
	}
	write(at("bin/claude"), `#!/bin/sh
case "$2" in
login) cp "$HOME/c.json" "$CLAUDE_CONFIG_DIR/.credentials.json"; cp "$HOME/p.json" "$CLAUDE_CONFIG_DIR/.claude.json" ;;
status) echo "renew:$CLAUDE_CONFIG_DIR:" >> "$HOME/renewals" ;;
esac
`)
	add := func(ok bool, name, refreshExpiry string) {
		t.Helper()
		write(at("c.json"), creds(name, refreshExpiry))
		write(at("p.json"), profile(name))
		cli(ok, "add")
	}
	active := func(list []account, want string) {
		t.Helper()
		var got []string
		for _, a := range list {
			if a.Active {
				got = append(got, a.Email)
			}
		}
		if len(got) != 1 || got[0] != want+"@example.com" {
			t.Fatalf("active %v, want %s", got, want)
		}
	}
	const later = "9000000000000"

	write(liveCreds, creds("a", later))
	write(config, profile("a"))
	active(cli(true, "poll"), "a")

	add(false, "a", later)
	add(true, "b", later)
	if list := cli(true, "poll"); len(list) != 2 {
		t.Fatalf("want 2 accounts, got %v", list)
	}
	has(at("renewals"), "renew::", "renew:"+filepath.Dir(parked("b"))+":")

	write(at("data/claude-accounts/b_org/usage.json"), `{"limits":[{"percent":7}]}`)
	active(cli(true, "use", "b_org"), "b")
	has(liveCreds, "rt-b", `"later": "kept"`, `"of": "a"`)
	has(config, "b@example.com", `"a&b": 12345678901234567890`)
	has(parked("a"), "rt-a")
	has(shared, `"percent":7`)
	gone(parked("b"))
	gone(at(".claude.json.lock"))
	gone(at(".claude.lock"))
	gone(at(".claude/.oauth_refresh.lock"))

	// A token Claude Code rotated while active is the one that gets parked.
	raw, _ := os.ReadFile(liveCreds)
	write(liveCreds, strings.Replace(string(raw), "rt-b", "rt-rotated", 1))
	active(cli(true, "use", "a_org"), "a")
	has(parked("b"), "rt-rotated")
	gone(shared)

	order := func(list []account, want string) {
		t.Helper()
		got := ""
		for _, a := range list {
			got += a.Email[:1]
		}
		if got != want {
			t.Fatalf("order %s, want %s", got, want)
		}
	}
	order(cli(true, "move", "b_org", "up"), "ba")
	order(cli(true, "move", "b_org", "up"), "ba")
	order(cli(true, "use", "b_org"), "ba")
	order(cli(true, "use", "a_org"), "ba")

	add(true, "c", "1")
	order(cli(true, "poll"), "bac")
	order(cli(true, "move", "b_org", "down"), "abc")
	cli(false, "move", "nope", "up")
	cli(false, "use", "c_org")
	cli(false, "use", "nope")
	has(liveCreds, "rt-a")

	write(config, "{broken")
	cli(false, "use", "b_org")
	has(liveCreds, "rt-a")
	has(parked("b"), "rt-rotated")
}
