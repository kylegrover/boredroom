// Package app holds the engine's name and the few values derived from it.
//
// boredroom is a working title. To rename the engine, change Name here and the
// module path in go.mod; the binary, systemd unit, data folder, env file
// prefix and page title all read from this one constant.
package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Name is the engine's name.
const Name = "boredroom"

// Version is the engine's release version, set at build time with
// -ldflags "-X github.com/kylegrover/boredroom/core/app.Version=...".
var Version = "0.1.0-dev"

// EnvPrefix is the prefix of every environment variable the engine reads,
// for example BOREDROOM_DATA.
func EnvPrefix() string { return strings.ToUpper(Name) + "_" }

// Env reads an engine environment variable by its short name ("DATA").
func Env(short string) string { return os.Getenv(EnvPrefix() + short) }

// EnvLabel names this instance, such as dev or prod, from the ENV variable
// (BOREDROOM_ENV). It is shown on the page and in version output. It lives
// in the environment, not in settings, so a copied ledger doesn't carry it.
// Only lowercase letters, digits and hyphens are kept, at most 16.
func EnvLabel() string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(Env("ENV"))) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
		if b.Len() >= 16 {
			break
		}
	}
	return b.String()
}

// VersionString is the version with the instance label, e.g. "0.1.0 (prod)".
func VersionString() string {
	if l := EnvLabel(); l != "" {
		return Version + " (" + l + ")"
	}
	return Version
}

// DefaultDataDir is where the instance lives when no data folder is given:
// the env variable, then %LocalAppData%\<name> on Windows or /var/lib/<name>
// for a system install, then the user's local share folder.
func DefaultDataDir() string {
	if d := Env("DATA"); d != "" {
		return d
	}
	if runtime.GOOS == "windows" {
		// %LocalAppData%\boredroom: per user, not synced between machines.
		if d, err := os.UserCacheDir(); err == nil {
			return filepath.Join(d, Name)
		}
	} else {
		sys := filepath.Join("/var/lib", Name)
		if st, err := os.Stat(sys); err == nil && st.IsDir() {
			return sys
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", Name)
	}
	return Name + "-data"
}

// SystemEnvFile is the env file a system install keeps secrets and paths in.
func SystemEnvFile() string { return filepath.Join("/etc", Name, Name+".env") }

// DBFile is the database file name inside the data folder.
const DBFile = "ledger.db"
