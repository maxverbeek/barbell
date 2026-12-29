// Claude Code accounts for the bar: poll their usage, switch, sign in to more.
//
//	claude-accounts poll        fetch usage, print every account as JSON
//	claude-accounts use <id>    make <id> the account ~/.claude runs on
//	claude-accounts move <id> up|down   reorder the list
//	claude-accounts add         sign in to another account (interactive)
//
// The active login lives where Claude Code looks, ~/.claude/.credentials.json
// plus oauthAccount in ~/.claude.json. The others are parked, each in its own
// CLAUDE_CONFIG_DIR under ~/.local/share/claude-accounts/<id>. A login is
// moved, never copied: refresh tokens rotate, so a second live copy is one
// that dies. Same model, and the same locks, as omarchy's agent accounts.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	home    = os.Getenv("HOME")
	live    = filepath.Join(home, ".claude")
	store   = filepath.Join(cmp.Or(os.Getenv("XDG_DATA_HOME"), filepath.Join(home, ".local/share")), "claude-accounts")
	runtime = cmp.Or(os.Getenv("XDG_RUNTIME_DIR"), "/tmp")
)

type object = map[string]json.RawMessage

// login is what sits in one config dir. The raw halves are what gets moved, so
// fields this program doesn't know about survive the trip.
type login struct {
	id, dir        string
	oauth, profile json.RawMessage

	AccessToken           string `json:"accessToken"`
	AccountUUID           string `json:"accountUuid"`
	OrganizationUUID      string `json:"organizationUuid"`
	ExpiresAt             int64  `json:"expiresAt"`
	RefreshTokenExpiresAt int64  `json:"refreshTokenExpiresAt"`
	SubscriptionType      string `json:"subscriptionType"`
	email                 string
}

func (l *login) expired() bool {
	return l.RefreshTokenExpiresAt > 0 && l.RefreshTokenExpiresAt < time.Now().UnixMilli()
}

func (l *login) lapsed() bool { return l.ExpiresAt < time.Now().UnixMilli() }

type account struct {
	ID        string          `json:"id"`
	Email     string          `json:"email"`
	Plan      string          `json:"plan"`
	Active    bool            `json:"active"`
	Expired   bool            `json:"expired"`
	FetchedAt int64           `json:"fetchedAt"`
	Limits    json.RawMessage `json:"limits"`
}

func readObject(path string) (object, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return object{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := object{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", path, err)
	}
	return out, nil
}

// writeFile replaces path atomically, through a symlink and keeping its mode.
func writeFile(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// setKey changes one key of a JSON file: the same files hold MCP tokens and
// all of Claude Code's state.
func setKey(path, key string, value json.RawMessage) error {
	data, err := readObject(path)
	if err != nil {
		return err
	}
	if value == nil {
		delete(data, key)
	} else {
		data[key] = value
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil {
		return err
	}
	return writeFile(path, out.Bytes())
}

func credsFile(dir string) string { return filepath.Join(dir, ".credentials.json") }
func usageFile(id string) string  { return filepath.Join(store, id, "usage.json") }

func configFile(dir string) string {
	if dir == live {
		return filepath.Join(home, ".claude.json")
	}
	return filepath.Join(dir, ".claude.json")
}

// readLogin returns nil when nobody is signed in there.
func readLogin(dir string) (*login, error) {
	creds, err := readObject(credsFile(dir))
	if err != nil {
		return nil, err
	}
	l := &login{dir: dir, oauth: creds["claudeAiOauth"]}
	if l.oauth == nil || json.Unmarshal(l.oauth, l) != nil || l.AccessToken == "" {
		return nil, nil
	}
	config, err := readObject(configFile(dir))
	if err != nil {
		return nil, err
	}
	l.profile = config["oauthAccount"]
	var profile struct{ AccountUUID, OrganizationUUID, EmailAddress string }
	if l.profile != nil {
		_ = json.Unmarshal(l.profile, &profile)
	}
	l.email = cmp.Or(profile.EmailAddress, "unknown")
	// The same person can hold a team seat and a personal plan, so the
	// organization is part of what makes an account distinct.
	user := cmp.Or(l.AccountUUID, profile.AccountUUID)
	org := cmp.Or(l.OrganizationUUID, profile.OrganizationUUID)
	if user == "" || org == "" {
		return nil, fmt.Errorf("can't tell which account is signed in at %s", dir)
	}
	l.id = user + "_" + org
	return l, nil
}

func putLogin(dir string, l *login) error {
	if err := setKey(credsFile(dir), "claudeAiOauth", l.oauth); err != nil {
		return err
	}
	return setKey(configFile(dir), "oauthAccount", l.profile)
}

func orderFile() string { return filepath.Join(store, ".order") }

// logins lists every account once, the active one winning a tie, in the order
// `move` saved. Accounts it hasn't seen go last. Switching never reorders.
func logins() ([]*login, error) {
	parked, err := filepath.Glob(filepath.Join(store, "[^.]*"))
	if err != nil {
		return nil, err
	}
	var out []*login
	for _, dir := range append([]string{live}, parked...) {
		l, err := readLogin(dir)
		if err != nil {
			return nil, err
		}
		if l != nil && !slices.ContainsFunc(out, func(o *login) bool { return o.id == l.id }) {
			out = append(out, l)
		}
	}
	var order []string
	if raw, err := os.ReadFile(orderFile()); err == nil {
		order = strings.Fields(string(raw))
	}
	rank := func(l *login) int {
		if i := slices.Index(order, l.id); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortFunc(out, func(a, b *login) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.email, b.email), cmp.Compare(a.id, b.id))
	})
	return out, nil
}

func move(id string, delta int) error {
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	known, err := logins()
	if err != nil {
		return err
	}
	from := slices.IndexFunc(known, func(l *login) bool { return l.id == id })
	if from < 0 {
		return errors.New("that account is not signed in here")
	}
	to := from + delta
	if to < 0 || to >= len(known) {
		return nil
	}
	known[from], known[to] = known[to], known[from]
	var order strings.Builder
	for _, l := range known {
		order.WriteString(l.id + "\n")
	}
	return writeFile(orderFile(), []byte(order.String()))
}

// publish prints the accounts and hands the active one's usage to the
// statusline.
func publish() error {
	known, err := logins()
	if err != nil {
		return err
	}
	out := []account{}
	shared := filepath.Join(runtime, "claude-usage-limits.json")
	haveActive := false
	for _, l := range known {
		a := account{ID: l.id, Email: l.email, Plan: l.SubscriptionType, Active: l.dir == live,
			Expired: l.expired(), Limits: json.RawMessage("[]")}
		if a.Plan != "" {
			a.Plan = strings.ToUpper(a.Plan[:1]) + a.Plan[1:]
		}
		body, readErr := readObject(usageFile(l.id))
		info, statErr := os.Stat(usageFile(l.id))
		if readErr == nil && statErr == nil && body["limits"] != nil {
			a.FetchedAt = info.ModTime().UnixMilli()
			a.Limits = body["limits"]
			if a.Active {
				haveActive = true
				raw, err := os.ReadFile(usageFile(l.id))
				if err != nil {
					return err
				}
				// The statusline judges freshness by mtime.
				if err := errors.Join(writeFile(shared, raw), os.Chtimes(shared, info.ModTime(), info.ModTime())); err != nil {
					return err
				}
			}
		}
		out = append(out, a)
	}
	if !haveActive {
		if err := os.Remove(shared); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

// renew has Claude Code refresh a login whose access token has lapsed, which
// happens after a few idle hours. `auth status` does that as a side effect,
// under Claude Code's own locks and without spending any quota.
func renew(l *login) (*login, error) {
	// A switch must not move the login while its refresh token is rotating.
	unlock, err := lockStore()
	if err != nil {
		return nil, err
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "auth", "status")
	cmd.Dir = store
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") })
	if l.dir != live {
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+l.dir)
	}
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("claude auth status: %w", err)
	}
	fresh, err := readLogin(l.dir)
	if err != nil {
		return nil, err
	}
	if fresh == nil || fresh.lapsed() {
		return nil, fmt.Errorf("the sign-in of %s was not renewed", l.email)
	}
	return fresh, nil
}

func fetch(l *login) error {
	if l.expired() {
		return nil
	}
	if l.lapsed() {
		var err error
		if l, err = renew(l); err != nil {
			return err
		}
	}
	req, err := http.NewRequest("GET", "https://api.anthropic.com/api/oauth/usage", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+l.AccessToken)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "usage-monitor/1.0")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("usage endpoint answered %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var body struct{ Limits []json.RawMessage }
	if err := json.Unmarshal(raw, &body); err != nil {
		return err
	}
	if body.Limits == nil {
		return errors.New("usage endpoint sent no limits")
	}
	if err := os.MkdirAll(filepath.Join(store, l.id), 0o700); err != nil {
		return err
	}
	return writeFile(usageFile(l.id), raw)
}

func poll() error {
	known, err := logins()
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, l := range known {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fetch(l); err != nil {
				fmt.Fprintln(os.Stderr, "usage poll:", err)
			}
		}()
	}
	wg.Wait()
	// Reads the logins again, so a switch made during the fetch is respected.
	return publish()
}

func lockStore() (func(), error) {
	if err := os.MkdirAll(store, 0o700); err != nil {
		return nil, err
	}
	f, err := os.Create(filepath.Join(store, ".lock"))
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// lockClaude takes Claude Code's own locks, which are directories, so that no
// session is halfway through renewing the login being moved.
func lockClaude() (func(), error) {
	real, err := filepath.EvalSymlinks(live)
	if err != nil {
		return nil, err
	}
	var held []string
	release := func() {
		for _, path := range slices.Backward(held) {
			_ = os.Remove(path)
		}
	}
	deadline := time.Now().Add(15 * time.Second)
	for _, lock := range []struct {
		path  string
		stale time.Duration
	}{
		{filepath.Join(live, ".oauth_refresh.lock"), time.Minute},
		{real + ".lock", time.Minute},
		{filepath.Join(home, ".claude.json.lock"), 10 * time.Second},
	} {
		for {
			err := os.Mkdir(lock.path, 0o755)
			if err == nil {
				held = append(held, lock.path)
				break
			}
			if !errors.Is(err, fs.ErrExist) {
				release()
				return nil, err
			}
			if info, err := os.Stat(lock.path); err == nil && time.Since(info.ModTime()) > lock.stale && os.Remove(lock.path) == nil {
				continue
			}
			if time.Now().After(deadline) {
				release()
				return nil, errors.New("a Claude session is renewing its sign-in, try again in a moment")
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	return release, nil
}

func swap(id string) error {
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	release, err := lockClaude()
	if err != nil {
		return err
	}
	defer release()

	known, err := logins()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(known, func(l *login) bool { return l.id == id })
	if i < 0 {
		return errors.New("that account is not signed in here")
	}
	target := known[i]
	if target.dir == live {
		return nil
	}
	if target.expired() {
		return errors.New("that sign-in has expired, add the account again")
	}
	current, err := readLogin(live)
	if err != nil {
		return err
	}
	if current != nil {
		park := filepath.Join(store, current.id)
		if err := os.MkdirAll(park, 0o700); err != nil {
			return err
		}
		if err := putLogin(park, current); err != nil {
			return err
		}
	}
	if err := putLogin(live, target); err != nil {
		if current != nil {
			err = errors.Join(err, putLogin(live, current))
		}
		return err
	}
	return os.Remove(credsFile(target.dir))
}

func add() error {
	if err := os.MkdirAll(store, 0o700); err != nil {
		return err
	}
	fresh, err := os.MkdirTemp(store, ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(fresh)
	fmt.Print("Sign in to the account to add. If the browser picks the wrong one,\nopen the link in a private window.\n\n")
	cmd := exec.Command("claude", "auth", "login")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+fresh)
	if err := cmd.Run(); err != nil {
		return err
	}
	added, err := readLogin(fresh)
	if err != nil {
		return err
	}
	if added == nil {
		return errors.New("Claude Code did not leave a usable sign-in")
	}
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	current, err := readLogin(live)
	if err != nil {
		return err
	}
	if current != nil && current.id == added.id {
		return errors.New("that is the account already in use, nothing added")
	}
	dir := filepath.Join(store, added.id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return putLogin(dir, added)
}

func run(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "poll":
		return poll()
	case len(args) == 2 && args[0] == "use":
		if err := swap(args[1]); err != nil {
			return err
		}
		return publish()
	case len(args) == 3 && args[0] == "move" && (args[2] == "up" || args[2] == "down"):
		delta := 1
		if args[2] == "up" {
			delta = -1
		}
		if err := move(args[1], delta); err != nil {
			return err
		}
		return publish()
	case len(args) == 1 && args[0] == "add":
		err := add()
		if err != nil {
			// Its terminal would close over the reason.
			fmt.Printf("\n%v\nEnter to close ", err)
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
		return err
	}
	return errors.New("usage: claude-accounts poll | use <id> | move <id> up|down | add")
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
