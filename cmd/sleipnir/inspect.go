package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/harden"
	"github.com/anemos-labs/sleipnir/internal/inspect"
)

// init registers the session inspector command with the CLI dispatcher.
func init() { extraCommands["inspect"] = cmdInspect }

// cmdInspect serves the embedded cache inspector: a read-only dashboard over a
// session's event log (live or after the fact), or over a directory of sessions
// such as `sleipnir rl rollout` output.
func cmdInspect(ctx context.Context, args []string) error {
	fs := newFlagSet("inspect", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8787", "listen address; anything but a loopback address requires --token and --tls-cert")
	token := fs.String("token", harden.Secret("SLEIPNIR_INSPECT_TOKEN"), "access token (also read from $SLEIPNIR_INSPECT_TOKEN, which keeps it out of process listings); required for a non-loopback --addr")
	open := fs.Bool("open", false, "open the dashboard in the default browser")
	asJSON := fs.Bool("json", false, "print the summary as JSON and exit (for scripts and CI)")
	session := fs.String("session", "", "with --json on a directory of sessions: the session to summarise (its id from the list)")
	tlsCert := fs.String("tls-cert", "", "serve HTTPS with this PEM certificate (with --tls-key); required for a non-loopback --addr")
	tlsKey := fs.String("tls-key", "", "the PEM private key for --tls-cert")
	interval := fs.Duration("interval", time.Second, "how often live logs are polled")
	fs.Usage = func() {
		printHelp(os.Stderr, `usage: sleipnir inspect [flags] [SESSION | DIR]

Serves a read-only web dashboard for the cache engine and the agent tree, built
from the session's event log: hit ratios, prompt layers per request, compactions,
cache anomalies, the child agents and cost against a no-cache and a naive
baseline. With nothing named it is the newest session; a SESSION is an id (or the start of one), as "sleipnir replay" takes. A DIR is a session directory (events.jsonl and blobs/), or a directory of
sessions to browse, such as the output of `+"`sleipnir rl rollout`"+`. While the session
is still writing, the page follows the log live.

The server answers GET only, binds to loopback by default, and loads nothing from
the network. To reach it from another machine, use an SSH tunnel to the loopback
address, or serve HTTPS on another address with --token and --tls-cert/--tls-key:
the token and the session data never cross the network in plain HTTP.

flags:
`)
		printFlags(fs)
	}
	// Flags may follow the directory (`inspect DIR --json`): parse, take one
	// positional, and parse the rest.
	var dirs []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		dirs = append(dirs, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(dirs) > 1 {
		return usageError(fs, "inspect: at most one session or directory is taken")
	}
	arg := "latest"
	if len(dirs) == 1 {
		arg = dirs[0]
	}
	root, err := inspectRoot(arg)
	if err != nil {
		return fmt.Errorf("inspect: %w", err)
	}

	if *asJSON {
		return inspectJSON(root, *session)
	}

	srv, err := inspect.NewServer(inspect.Config{
		Root: root, Addr: *addr, Token: *token, Interval: *interval,
		Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, "sleipnir inspect: "+f+"\n", a...) },
	})
	if err != nil {
		return err
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		return usageError(fs, "inspect: --tls-cert and --tls-key go together")
	}
	var tlsConf *tls.Config
	if *tlsCert != "" {
		cert, err := tls.LoadX509KeyPair(*tlsCert, *tlsKey)
		if err != nil {
			return fmt.Errorf("inspect: %w", err)
		}
		tlsConf = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}
	ln, err := inspect.Listen(*addr, *token)
	if err != nil {
		return err
	}
	if ta, ok := ln.Addr().(*net.TCPAddr); ok && !ta.IP.IsLoopback() && tlsConf == nil {
		ln.Close()
		return fmt.Errorf("inspect: refusing to serve on non-loopback address %s over plain HTTP: the token and the session data would cross the network unencrypted; pass --tls-cert and --tls-key, or use an SSH tunnel to a loopback address", ta)
	}
	if tlsConf != nil {
		ln = tls.NewListener(ln, tlsConf)
	}
	u := inspectURL(ln.Addr(), *token, tlsConf != nil)
	fmt.Fprintf(os.Stderr, "sleipnir inspect: serving %s\n", root)
	fmt.Println(u)
	if *token != "" {
		fmt.Fprintln(os.Stderr, wrapFor(os.Stderr, "sleipnir inspect: the URL carries the access token; it is stored in a cookie and removed from the address bar on first load"))
	}
	if ta, ok := ln.Addr().(*net.TCPAddr); ok && !ta.IP.IsLoopback() {
		fmt.Fprintf(os.Stderr, "sleipnir inspect: listening on %s, not only on loopback\n", ta)
	}
	if *open {
		// The opener gets a single-use launch code, not the token: its arguments are visible to other local users.
		launch := u
		if *token != "" {
			launch = inspectURL(ln.Addr(), srv.LaunchCode(), tlsConf != nil)
		}
		if err := openBrowser(launch); err != nil {
			fmt.Fprintf(os.Stderr, "sleipnir inspect: could not open a browser (%v); open the URL above\n", err)
		}
	}
	fmt.Fprintln(os.Stderr, "sleipnir inspect: Ctrl-C to stop")
	return srv.Serve(ctx, ln)
}

// inspectJSON prints a session's summary (or, for a directory of sessions, the
// list with digests) and returns.
func inspectJSON(root, id string) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	list, err := inspect.Sessions(root, inspect.Options{})
	if err != nil {
		return err
	}
	if list.Mode == "multi" && id == "" {
		return enc.Encode(list)
	}
	sess, err := inspect.OpenSession(root, id, inspect.Options{})
	if err != nil {
		return err
	}
	return enc.Encode(sess.Summary())
}

// inspectURL is the address to open: loopback names for wildcard binds, and the
// token as a query parameter (the server turns it into a cookie and redirects).
func inspectURL(a net.Addr, token string, https bool) string {
	host, port := "127.0.0.1", ""
	if ta, ok := a.(*net.TCPAddr); ok {
		port = fmt.Sprint(ta.Port)
		switch {
		case ta.IP.IsUnspecified():
			host = "localhost"
		case strings.Contains(ta.IP.String(), ":"):
			host = "[" + ta.IP.String() + "]"
		default:
			host = ta.IP.String()
		}
	}
	scheme := "http://"
	if https {
		scheme = "https://"
	}
	u := scheme + host + ":" + port + "/"
	if token != "" {
		u += "?token=" + url.QueryEscape(token)
	}
	return u
}

// openBrowser starts the platform URL opener and reaps it asynchronously, returning only startup
// errors.
func openBrowser(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// inspectRoot is the directory the dashboard serves for what the person named: an existing directory as it is (a session's own, or a
// directory of sessions to browse), anything else a session as `replay` and `watch` find it (an id, the start of one, "latest").
func inspectRoot(arg string) (string, error) {
	if fi, err := os.Stat(arg); err == nil && fi.IsDir() {
		return arg, nil
	}
	log, err := sessionLog(arg)
	if err != nil {
		return "", err
	}
	return filepath.Dir(log), nil
}
