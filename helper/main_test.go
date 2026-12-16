package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVersionFlag(t *testing.T) {
	var out bytes.Buffer
	code := run([]string{"--version"}, strings.NewReader(""), &out)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if got, want := out.String(), "interactex 0.1.0\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestMainRequiresMain(t *testing.T) {
	var out bytes.Buffer
	if code := run(nil, strings.NewReader(""), &out); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}

func TestMainPrintsURL(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my paper")
	os.MkdirAll(dir, 0o755)
	main := filepath.Join(dir, "main.tex")
	os.WriteFile(main, []byte("\\documentclass{article}\n\\begin{document}\nHi.\n\\end{document}\n"), 0o644)

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	code := make(chan int, 1)
	go func() {
		code <- run([]string{"--main", main, "--engine", "PDFLaTeX"}, stdinR, stdoutW)
		stdoutW.Close()
	}()

	line, err := bufio.NewReader(stdoutR).ReadString('\n')
	if err != nil {
		t.Fatalf("reading JSON line: %v", err)
	}
	go io.Copy(io.Discard, stdoutR)
	var info struct {
		URL   string `json:"url"`
		Token string `json:"token"`
		Port  int    `json:"port"`
	}
	if err := json.Unmarshal([]byte(line), &info); err != nil {
		t.Fatalf("bad JSON %q: %v", line, err)
	}
	if !strings.HasPrefix(info.URL, "http://127.0.0.1:") || len(info.Token) != 64 || info.Port == 0 ||
		info.URL != fmt.Sprintf("http://127.0.0.1:%d/open?t=%s", info.Port, info.Token) {
		t.Fatalf("info = %+v", info)
	}

	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	resp, err := c.Get(info.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Request.URL.Path != "/" {
		t.Fatalf("GET url -> %d at %s", resp.StatusCode, resp.Request.URL)
	}

	stdinW.Close()
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("run returned %d", c)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not return after stdin closed")
	}
}

func TestMainReportsResolvedRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my paper")
	os.MkdirAll(filepath.Join(dir, "chap"), 0o755)
	main := filepath.Join(dir, "main.tex")
	os.WriteFile(main, []byte("\\documentclass{article}\n\\begin{document}\n\\input{chap/intro}\n\\end{document}\n"), 0o644)
	chap := filepath.Join(dir, "chap", "intro.tex")
	os.WriteFile(chap, []byte("% !TEX root = ../main.tex\nHi.\n"), 0o644)

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	code := make(chan int, 1)
	go func() {
		code <- run([]string{"--main", chap}, stdinR, stdoutW)
		stdoutW.Close()
	}()
	line, err := bufio.NewReader(stdoutR).ReadString('\n')
	if err != nil {
		t.Fatalf("reading JSON line: %v", err)
	}
	go io.Copy(io.Discard, stdoutR)
	var info struct {
		Main string `json:"main"`
		Root string `json:"root"`
	}
	if err := json.Unmarshal([]byte(line), &info); err != nil {
		t.Fatalf("bad JSON %q: %v", line, err)
	}
	if !strings.EqualFold(filepath.Clean(info.Main), filepath.Clean(main)) || !strings.EqualFold(filepath.Clean(info.Root), filepath.Clean(dir)) {
		t.Fatalf("main=%q root=%q, want %q %q", info.Main, info.Root, main, dir)
	}
	stdinW.Close()
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("exit %d", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after stdin closed")
	}
}
