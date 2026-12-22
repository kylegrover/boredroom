// Command engine is the single binary: it serves the page and API, and
// manages packs, settings, tokens and backups. It is installed under the
// engine's name (see core/app).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/backup"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/judge"
	"github.com/kylegrover/boredroom/core/server"
)

func main() {
	loadEnvFile(app.SystemEnvFile())
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, app.Name+":", err)
		os.Exit(1)
	}
}

func usage() string {
	n := app.Name
	return strings.NewReplacer("PREFIX_", app.EnvPrefix(), "NAME", n).Replace(`usage: NAME <command> [flags]

  demo                       try the example pack locally in memory (run from repo root)
  serve                      serve the page and API (--api-only omits the page)
                             --addr defaults to PREFIX_ADDR or 127.0.0.1:8080
  init                       create the data folder (it starts empty; content is added at runtime)
  intake add <file.json>     install a private questionnaire
  pack list                  list content sources (you, agents, scripts, imported packs)
  pack add <folder> [--allow-retire]
                             import or re-import a pack: a folder of kinds, concepts and notes;
                             refuses to retire notes the folder no longer has unless allowed
  pack remove <id>           retire an imported pack's notes (history is kept)
  pack check <folder> [--against <old-folder>] [--json]
                             check a pack without an instance: import it in memory, then
                             prepare, render and grade every card; exit 1 on errors
  pack diff <old-folder> <new-folder> [--json]
                             what an update changes: cards added, retired, or asking or
                             accepting something different under the same ID
  config show [--all]        print settings (--all includes defaults and help)
  config export [file]       write settings as YAML
  config import <file>       make settings match a YAML file
  config edit                edit settings in $EDITOR
  config set <key> <value>   set one setting (value is YAML: 8, [0.7, 0.85], "text")
  token create <actor> <scope>...   make an API token (actor: me, agent:<name> or script:<name>)
  token list | token revoke <id>
  backup                     write a separate, timestamped database snapshot
  restore <snapshot.db> --data <new-folder>   verify and restore into a new instance
  doctor [snapshot.db]       check that all history still reads the same with this build;
                             works on a private copy and changes nothing
  export [folder]            write the whole ledger as JSONL
  rebuild [catalog]          rebuild projections (with catalog: the catalog too) from the ledger
  unit                       print a systemd unit for this install
  version | name

Every command takes --data <folder> (default from PREFIX_DATA, /var/lib/NAME
or ~/.local/share/NAME).
`)
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage())
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "demo":
		if len(rest) != 0 {
			return errors.New("demo takes no arguments; run it from the repository root")
		}
		return demo()
	case "version":
		fmt.Println(app.Name, app.VersionString())
		return nil
	case "name":
		fmt.Println(app.Name)
		return nil
	case "unit":
		return printUnit(rest)
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	defaultDir := app.DefaultDataDir()
	if cmd == "restore" {
		defaultDir = "" // never target the default instance implicitly
	}
	dataDir := fs.String("data", defaultDir, "data folder")
	addr := fs.String("addr", envOr("ADDR", "127.0.0.1:8080"), "listen address (serve)")
	apiOnly := fs.Bool("api-only", false, "serve only authenticated API endpoints")
	all := fs.Bool("all", false, "include defaults (config show)")
	allowRetire := fs.Bool("allow-retire", false, "let pack add retire notes the new folder no longer has")
	against := fs.String("against", "", "pack check: the previous folder, to check the update")
	asJSON := fs.Bool("json", false, "pack check|diff: print JSON")
	// Flags may come before or after the subcommand words.
	var words []string
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		rest = fs.Args()
		if len(rest) > 0 {
			words = append(words, rest[0])
			rest = rest[1:]
		}
	}
	if cmd == "pack" && len(words) > 0 && (words[0] == "check" || words[0] == "diff") {
		return cmdPackOffline(words, *against, *asJSON)
	}
	if cmd == "restore" {
		if len(words) != 1 || strings.TrimSpace(*dataDir) == "" {
			return errors.New("restore <snapshot.db> --data <new-folder> requires an explicit new destination")
		}
		if err := engine.Restore(words[0], *dataDir); err != nil {
			return err
		}
		fmt.Printf("restored and rebuilt in %s; use --data to select this instance\n", *dataDir)
		return nil
	}
	if cmd == "doctor" {
		return cmdDoctor(words, *dataDir)
	}
	if cmd == "init" {
		if err := os.MkdirAll(*dataDir, 0o750); err != nil {
			return err
		}
	} else if _, err := os.Stat(filepath.Join(*dataDir, app.DBFile)); err != nil {
		return fmt.Errorf("no instance in %s; run `%s init` first, or pass --data", *dataDir, app.Name)
	}
	e, err := engine.Open(*dataDir)
	if err != nil {
		return err
	}
	defer e.Close()

	switch cmd {
	case "init":
		return cmdInit(e)
	case "serve":
		return cmdServe(e, *addr, *apiOnly)
	case "intake":
		if len(words) != 2 || words[0] != "add" {
			return errors.New("intake add <file.json>")
		}
		data, err := os.ReadFile(words[1])
		if err != nil {
			return err
		}
		return e.InstallIntake(data)
	case "pack":
		return cmdPack(e, words, *allowRetire)
	case "config":
		return cmdConfig(e, words, *all)
	case "token":
		return cmdToken(e, words)
	case "backup":
		path, err := backup.Manual(e.DB, filepath.Join(e.DataDir, "backups"), e.Now())
		if err != nil {
			return err
		}
		fmt.Printf("wrote %s\n", path)
		return nil
	case "export":
		dir := filepath.Join(e.DataDir, "exports")
		if len(words) > 0 {
			dir = words[0]
		}
		path, n, err := backup.ExportFile(e.DB, dir, e.Now())
		if err != nil {
			return err
		}
		fmt.Printf("wrote %d events to %s\n", n, path)
		return nil
	case "rebuild":
		start := time.Now()
		if len(words) > 0 && words[0] == "catalog" {
			err = e.RebuildCatalog()
		} else {
			err = e.Runner.Rebuild()
		}
		if err == nil {
			fmt.Printf("rebuilt in %s\n", time.Since(start).Round(time.Millisecond))
		}
		return err
	}
	return fmt.Errorf("unknown command %q\n\n%s", cmd, usage())
}

func envOr(short, def string) string {
	if v := app.Env(short); v != "" {
		return v
	}
	return def
}

// loadEnvFile sets variables from KEY=VALUE lines, without overriding the
// environment. A missing or unreadable file is fine.
func loadEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
}

func cmdInit(e *engine.Engine) error {
	fmt.Printf("Ready in %s. Start it with `%s serve`.\n", e.DataDir, app.Name)
	fmt.Println("It starts empty: add notes on the page, let an agent add them through the API,")
	fmt.Printf("or import a folder with `%s pack add <folder>`.\n", app.Name)
	return nil
}

// demo never opens a data folder, enables an external judge or binds off-host.
func demo() error {
	e, err := engine.Open("")
	if err != nil {
		return err
	}
	defer e.Close()
	if _, _, err := e.InstallPack(filepath.Join("examples", "packs", "demo"), "me"); err != nil {
		return fmt.Errorf("run demo from the folder containing examples/packs/demo: %w", err)
	}
	if err := os.Setenv(app.EnvPrefix()+"ENV", "demo"); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "", 0)
	logger.Println("Temporary demo. Open the URL below. Ctrl+C stops it and discards the visit.")
	return serve(e, "127.0.0.1:0", false, logger)
}

func cmdServe(e *engine.Engine, addr string, apiOnly bool) error {
	logger := log.New(os.Stderr, "", log.LstdFlags)
	if key := app.Env("ANTHROPIC_API_KEY"); key != "" {
		e.Judge = judge.NewAnthropic(key)
		logger.Printf("AI judge available for typed answers (judge.enabled turns it off)")
	}
	return serve(e, addr, apiOnly, logger)
}

func serve(e *engine.Engine, addr string, apiOnly bool, logger *log.Logger) error {
	var s *server.Server
	if apiOnly {
		s = server.NewAPIOnly(e, logger)
	} else {
		var err error
		s, err = server.New(e, logger)
		if err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go s.RunBackups(ctx)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	logger.Printf("%s %s serving %s on http://%s", app.Name, app.Version, e.DataDir, ln.Addr())
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// cmdPackOffline runs pack check and pack diff, which never open an instance.
func cmdPackOffline(w []string, against string, asJSON bool) error {
	emit := func(v any) error {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	switch w[0] {
	case "check":
		if len(w) != 2 {
			return errors.New("pack check <folder> [--against <old-folder>] [--json]")
		}
		r, err := engine.CheckPack(w[1], against)
		if err != nil {
			return err
		}
		if asJSON {
			if err := emit(r); err != nil {
				return err
			}
		} else {
			fmt.Printf("%s %s: %s; %d cards checked\n", r.Pack, r.Version, r.Stats, r.Cards)
			for _, f := range r.Findings {
				where := f.Card
				if where == "" {
					where = f.Note
				}
				fmt.Printf("%-7s %-20s %s %s\n", f.Severity, f.Rule, where, f.Message)
			}
			fmt.Printf("%d errors, %d warnings\n", r.Errors(), len(r.Findings)-r.Errors())
		}
		if r.Errors() > 0 {
			return engine.ErrCheckFailed
		}
		return nil
	case "diff":
		if len(w) != 3 {
			return errors.New("pack diff <old-folder> <new-folder> [--json]")
		}
		d, err := engine.DiffPacks(w[1], w[2])
		if err != nil {
			return err
		}
		if asJSON {
			return emit(d)
		}
		fmt.Printf("%s %s -> %s: %d added, %d retired, %d changed, %d unchanged cards\n",
			d.Pack, d.From, d.To, len(d.Added), len(d.Retired), len(d.Changed), d.Unchanged)
		for _, id := range d.Added {
			fmt.Println("+", id)
		}
		for _, id := range d.Retired {
			fmt.Println("-", id, "(retired: its history stays but it leaves play)")
		}
		for _, c := range d.Changed {
			fmt.Printf("~ %s [%s]\n", c.Card, strings.Join(c.Fields, ", "))
			if c.Before != "" || c.After != "" {
				fmt.Printf("    was: %.160s\n    now: %.160s\n", c.Before, c.After)
			}
		}
		return nil
	}
	return fmt.Errorf("unknown pack command %q", w[0])
}

func cmdPack(e *engine.Engine, w []string, allowRetire bool) error {
	if len(w) == 0 || w[0] == "list" {
		srcs, err := e.Cat.Sources(e.DB)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "SOURCE\tVERSION\tNOTES\tCARDS")
		for _, s := range srcs {
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d\n", s.ID, s.Version, s.Notes, s.Cards)
		}
		tw.Flush()
		return nil
	}
	if len(w) < 2 {
		return errors.New("pack add <folder> or pack remove <id>")
	}
	switch w[0] {
	case "add":
		p, st, err := e.InstallPackWith(w[1], "me", engine.InstallOptions{AllowRetire: allowRetire})
		if err != nil {
			return err
		}
		fmt.Printf("%s %s: %s\n", p.Manifest.ID, p.Manifest.Version, st)
		return nil
	case "remove":
		n, err := e.RemovePack(w[1], "me")
		if err != nil {
			return err
		}
		fmt.Printf("retired %d notes from %s; your history stays in the ledger\n", n, w[1])
		return nil
	}
	return fmt.Errorf("unknown pack command %q", w[0])
}

func cmdConfig(e *engine.Engine, w []string, all bool) error {
	sub := "show"
	if len(w) > 0 {
		sub = w[0]
	}
	printChanges := func(cs []config.Change) {
		if len(cs) == 0 {
			fmt.Println("no changes")
		}
		for _, c := range cs {
			if c.New == nil {
				fmt.Printf("removed %s (was %v)\n", c.Key, c.Old)
			} else {
				fmt.Printf("set %s = %v\n", c.Key, c.New)
			}
		}
	}
	switch sub {
	case "show":
		if !all {
			b, err := e.ExportConfig()
			if err != nil {
				return err
			}
			os.Stdout.Write(b)
			return nil
		}
		eff, err := config.Effective(e.DB)
		if err != nil {
			return err
		}
		cur, _ := config.Current(e.DB)
		keys := make([]string, 0, len(eff))
		for k := range eff {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		for _, k := range keys {
			mark := " "
			if _, ok := cur[k]; ok {
				mark = "*"
			}
			fmt.Fprintf(tw, "%s %s\t%v\t%s\n", mark, k, eff[k], config.Help[k])
		}
		tw.Flush()
		fmt.Println("\n* set by you; the rest are defaults")
		return nil
	case "export":
		b, err := e.ExportConfig()
		if err != nil {
			return err
		}
		if len(w) > 1 {
			return os.WriteFile(w[1], b, 0o640)
		}
		os.Stdout.Write(b)
		return nil
	case "import":
		if len(w) < 2 {
			return errors.New("config import <file>")
		}
		b, err := os.ReadFile(w[1])
		if err != nil {
			return err
		}
		cs, err := e.ImportConfig("me", b)
		if err != nil {
			return err
		}
		printChanges(cs)
		return nil
	case "set":
		if len(w) < 3 {
			return errors.New("config set <key> <value>")
		}
		cs, err := e.SetConfigValue("me", w[1], strings.Join(w[2:], " "))
		if err != nil {
			return err
		}
		printChanges(cs)
		return nil
	case "edit":
		return configEdit(e, printChanges)
	}
	return fmt.Errorf("unknown config command %q", sub)
}

func configEdit(e *engine.Engine, printChanges func([]config.Change)) error {
	b, err := e.ExportConfig()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", app.Name+"-config-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	f.Write(b)
	f.Close()
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	for {
		c := exec.Command("sh", "-c", editor+` "$1"`, "sh", f.Name())
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return fmt.Errorf("editor: %w", err)
		}
		nb, err := os.ReadFile(f.Name())
		if err != nil {
			return err
		}
		cs, err := e.ImportConfig("me", nb)
		if err == nil {
			printChanges(cs)
			return nil
		}
		fmt.Fprintf(os.Stderr, "%v\nPress Enter to edit again, or Ctrl-C to discard. ", err)
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
}

func cmdToken(e *engine.Engine, w []string) error {
	if len(w) == 0 || w[0] == "list" {
		ts, err := e.Tokens()
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tACTOR\tSCOPES\tCREATED\tSTATUS")
		for _, t := range ts {
			status := "active"
			if t.Revoked {
				status = "revoked"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", t.ID, t.Actor, strings.Join(t.Scopes, ","), t.CreatedAt.Format("2006-01-02"), status)
		}
		return tw.Flush()
	}
	switch w[0] {
	case "create":
		if len(w) < 3 {
			var names []string
			for s, d := range engine.Scopes {
				names = append(names, fmt.Sprintf("  %-8s %s", s, d))
			}
			sort.Strings(names)
			return fmt.Errorf("token create <actor> <scope>...\nscopes:\n%s", strings.Join(names, "\n"))
		}
		var scopes []string
		for _, s := range w[2:] {
			scopes = append(scopes, strings.Split(s, ",")...)
		}
		t, secret, err := e.CreateToken(w[1], scopes)
		if err != nil {
			return err
		}
		fmt.Printf("token %s for %s (%s)\n\n  %s\n\nThis is shown once. Send it as: Authorization: Bearer <token>\n", t.ID, t.Actor, strings.Join(t.Scopes, ","), secret)
		return nil
	case "revoke":
		if len(w) < 2 {
			return errors.New("token revoke <id>")
		}
		if err := e.RevokeToken(w[1]); err != nil {
			return err
		}
		fmt.Println("revoked")
		return nil
	}
	return fmt.Errorf("unknown token command %q", w[0])
}

func printUnit(args []string) error {
	bin, err := os.Executable()
	if err != nil {
		bin = "/usr/local/bin/" + app.Name
	}
	if len(args) > 0 {
		bin = args[0]
	}
	n := app.Name
	fmt.Printf(`[Unit]
Description=%[1]s learning homepage
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=%[1]s
Group=%[1]s
EnvironmentFile=-/etc/%[1]s/%[1]s.env
Environment=%[3]sDATA=/var/lib/%[1]s
ExecStart=%[2]s serve
Restart=on-failure
RestartSec=5
StateDirectory=%[1]s
StateDirectoryMode=0750
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
ReadWritePaths=/var/lib/%[1]s

[Install]
WantedBy=multi-user.target
`, n, bin, app.EnvPrefix())
	return nil
}
