// Command dtscrub turns a raw Dynatrace capture into committable fixtures.
//
//	go run ./internal/dtfixture/cmd/dtscrub -in testdata/dynatrace/raw -out testdata/dynatrace
//
// It reads DT_ENVIRONMENT and DT_ACCOUNT_UUID to know which values to
// hide, scrubs every file under -in in path order, writes the result under
// -out with the same relative path, and then checks what it wrote. It
// exits 1 if anything from the tenant is left.
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/opsmastery/tvt/internal/dtfixture"
)

func main() {
	in := flag.String("in", "testdata/dynatrace/raw", "directory of raw captures")
	out := flag.String("out", "testdata/dynatrace", "directory to write fixtures to")
	hide := flag.String("hide", "", "more strings to hide, comma-separated (a company or a person's name)")
	flag.Parse()
	if err := run(*in, *out, os.Getenv("DT_ENVIRONMENT"), os.Getenv("DT_ACCOUNT_UUID"), strings.Split(*hide, ",")); err != nil {
		fmt.Fprintln(os.Stderr, "dtscrub:", err)
		os.Exit(1)
	}
}

func run(in, out, env, account string, hide []string) error {
	var files []string
	err := filepath.WalkDir(in, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(files)
	s := dtfixture.New(env, account, hide...)
	leaks := 0
	for _, p := range files {
		rel, err := filepath.Rel(in, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		b = s.Scrub(b)
		for _, l := range dtfixture.Check(b, env, account) {
			fmt.Fprintf(os.Stderr, "%s: still holds %s\n", rel, l)
			leaks++
		}
		dst := filepath.Join(out, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
		fmt.Println(rel)
	}
	if leaks > 0 {
		return fmt.Errorf("%d value(s) from the tenant are left: fix the scrubber before committing", leaks)
	}
	fmt.Printf("%d file(s) scrubbed. Read them before committing: names in free text can only be hidden with -hide.\n", len(files))
	return nil
}
