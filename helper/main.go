package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/brianlim0528/InteracTeX/helper/compile"
	"github.com/brianlim0528/InteracTeX/helper/project"
	"github.com/brianlim0528/InteracTeX/helper/server"
	"github.com/brianlim0528/InteracTeX/helper/session"
	"github.com/brianlim0528/InteracTeX/helper/synctex"
)

// Version is the helper version reported by --version.
const Version = "0.1.2"

// run starts the helper: it prints one JSON line with the viewer URL, then
// serves until stdin reaches EOF (the mod closes it) or a signal arrives.
func run(args []string, stdin io.Reader, stdout io.Writer) int {
	fs := flag.NewFlagSet("interactex", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	mainFile := fs.String("main", "", "path to the main .tex file")
	engine := fs.String("engine", "", "default LaTeX engine (pdflatex, xelatex, lualatex)")
	idleExit := fs.Float64("idle-exit", 0, "exit after this many minutes with no viewer page connected (0: never)")
	version := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *version {
		fmt.Fprintf(stdout, "interactex %s\n", Version)
		return 0
	}
	if *mainFile == "" {
		fmt.Fprintln(os.Stderr, "interactex: --main <file.tex> is required")
		return 2
	}
	p, err := project.Open(*mainFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "interactex:", err)
		return 1
	}

	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		fmt.Fprintln(os.Stderr, "interactex:", err)
		return 1
	}
	token := hex.EncodeToString(tok)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "interactex:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// One session runs at a time; the viewer's folder button can replace it
	// with one for another main file (the old one is stopped and cleaned up).
	var (
		sessions sync.WaitGroup
		sessMu   sync.Mutex
		stopSess context.CancelFunc
	)
	runSession := func(s *session.Session) {
		sctx, c := context.WithCancel(ctx)
		sessMu.Lock()
		if stopSess != nil {
			stopSess()
		}
		stopSess = c
		sessMu.Unlock()
		sessions.Add(1)
		go func() {
			defer sessions.Done()
			s.Run(sctx)
		}()
	}

	bridge := synctex.Bridge{}
	// Builds write their .aux, .log, PDF and so on here, not next to the
	// document: one folder per main file, all removed when the helper exits
	// (or, if it is killed, by the next helper: the name carries the pid).
	buildRoot, err := os.MkdirTemp("", fmt.Sprintf("interactex-%d-build-*", os.Getpid()))
	if err != nil {
		fmt.Fprintln(os.Stderr, "interactex:", err)
		return 1
	}
	defer os.RemoveAll(buildRoot)
	runner := func(p project.Project) compile.Runner {
		sum := sha256.Sum256([]byte(strings.ToLower(p.Main)))
		return compile.Runner{OutDir: filepath.Join(buildRoot, hex.EncodeToString(sum[:6]))}
	}
	sess := session.New(p, runner(p), bridge, *engine)
	switchTo := func(path string) (*session.Session, error) {
		np, err := project.Open(path)
		if err != nil {
			return nil, err
		}
		ns := session.New(np, runner(np), bridge, *engine)
		runSession(ns)
		// Tell the mod, which keys viewers by main file.
		line, _ := json.Marshal(struct {
			Switched bool   `json:"switched"`
			Main     string `json:"main"`
			Root     string `json:"root"`
		}{true, np.Main, np.Root})
		fmt.Fprintf(stdout, "%s\n", line)
		return ns, nil
	}
	srv := &http.Server{
		Handler: server.New(sess, bridge, token, server.Options{
			Switch:   switchTo,
			IdleExit: time.Duration(*idleExit * float64(time.Minute)),
			OnIdle: func() {
				// Tell the mod why this helper is going away (its list tool shows it once).
				fmt.Fprintf(stdout, "{\"exit\":\"idle\",\"minutes\":%g}\n", *idleExit)
				cancel()
			},
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if stdin != nil {
		go func() {
			io.Copy(io.Discard, stdin)
			cancel()
		}()
	}

	runSession(sess)
	go srv.Serve(ln)

	port := ln.Addr().(*net.TCPAddr).Port
	line, _ := json.Marshal(struct {
		URL   string `json:"url"`
		Token string `json:"token"`
		Port  int    `json:"port"`
		Main  string `json:"main"` // resolved main file (after % !TEX root)
		Root  string `json:"root"` // project root directory
	}{fmt.Sprintf("http://127.0.0.1:%d/open?t=%s", port, token), token, port, p.Main, p.Root})
	fmt.Fprintf(stdout, "%s\n", line)

	<-ctx.Done()
	srv.Close()     // also ends open SSE streams
	sessions.Wait() // a running build is killed via ctx
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout))
}
