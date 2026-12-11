// Package app holds the engine's name and the few values derived from it.
//
// boredroom is a working title. To rename the engine, change Name here and the
// module path in go.mod; the binary, systemd unit, data folder, env file
// prefix and page title all read from this one constant.
package app

import (
	"os"
	"path/filepath"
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

// DefaultDataDir is where the instance lives when no data folder is given:
// the env variable, then /var/lib/<name> for a system install, then the
// user's local share folder.
func DefaultDataDir() string {
	if d := Env("DATA"); d != "" {
		return d
	}
	sys := filepath.Join("/var/lib", Name)
	if st, err := os.Stat(sys); err == nil && st.IsDir() {
		return sys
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
