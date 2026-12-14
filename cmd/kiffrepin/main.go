// Command kiffrepin keeps planque's copy of KIFF's class tables the same as
// KIFF's own (internal/kiffrepin). Run by tools/kiff-repin.sh and
// tools/kiff-pin.sh:
//
//	kiffrepin copy -from <cloud's classes dir> -to internal/connector/kiffclasses -base <main's kiffclasses> -commit <cloud sha> -changelog CHANGELOG.md
//	kiffrepin body -from <cloud's classes dir> -base <main's kiffclasses> -commit <cloud sha> [-commits <file>] [-tests <file>]
//	kiffrepin check -from <cloud's classes dir> -to internal/connector/kiffclasses
//
// copy prints "same" when the copy already holds cloud's tables, and
// "changed" after copying them; check exits 1, naming the tables, when they
// differ.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kiff/planque/internal/kiffrepin"
)

func main() {
	if len(os.Args) < 2 {
		fail("usage: kiffrepin copy|body|check …")
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	from := fs.String("from", "", "KIFF's classes directory, from cloud")
	to := fs.String("to", "", "planque's kiffclasses directory")
	base := fs.String("base", "", "main's kiffclasses directory, what the pull request is read against")
	commit := fs.String("commit", "", "cloud's commit the tables are copied at")
	changelog := fs.String("changelog", "", "CHANGELOG.md")
	mergedLog := fs.String("base-changelog", "", "main's CHANGELOG.md, whose re-pin lines stay")
	commits := fs.String("commits", "", "a file of KIFF's changes to the tables, one a line")
	tests := fs.String("tests", "", "a file with what the connector tests said when they failed")
	_ = fs.Parse(os.Args[2:])
	src, err := kiffrepin.Tables(*from)
	if err != nil {
		fail("cloud's tables: " + err.Error())
	}
	switch os.Args[1] {
	case "check":
		have, err := kiffrepin.Tables(*to)
		if err != nil {
			fail("planque's copy: " + err.Error())
		}
		if same, diff := kiffrepin.Same(have, src); !same {
			fmt.Println(strings.Join(diff, " "))
			os.Exit(1)
		}
		fmt.Println("same")
	case "copy":
		have, err := kiffrepin.Tables(*to)
		if err != nil {
			fail("planque's copy: " + err.Error())
		}
		if same, _ := kiffrepin.Same(have, src); same {
			fmt.Println("same")
			return
		}
		was, err := kiffrepin.Tables(*base)
		if err != nil {
			fail("main's copy: " + err.Error())
		}
		if err := kiffrepin.Copy(*to, src, *commit); err != nil {
			fail(err.Error())
		}
		log, err := os.ReadFile(*changelog)
		if err != nil {
			fail(err.Error())
		}
		merged, err := os.ReadFile(*mergedLog)
		if err != nil {
			fail("main's CHANGELOG.md: " + err.Error())
		}
		out, err := kiffrepin.WithChangelog(string(log), string(merged), kiffrepin.Changelog(*commit, kiffrepin.Compare(was, src)))
		if err != nil {
			fail("CHANGELOG.md: " + err.Error())
		}
		if err := os.WriteFile(*changelog, []byte(out), 0o644); err != nil {
			fail(err.Error())
		}
		fmt.Println("changed")
	case "body":
		was, err := kiffrepin.Tables(*base)
		if err != nil {
			fail("main's copy: " + err.Error())
		}
		source, err := os.ReadFile(filepath.Join(*base, kiffrepin.SourceFile))
		if err != nil {
			fail(err.Error())
		}
		previous, err := kiffrepin.PinnedAt(string(source))
		if err != nil {
			fail(err.Error())
		}
		fmt.Print(kiffrepin.Body(previous, *commit, kiffrepin.Compare(was, src), lines(*commits), text(*tests)))
	default:
		fail("usage: kiffrepin copy|body|check …")
	}
}

func lines(file string) []string {
	var out []string
	for _, l := range strings.Split(text(file), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func text(file string) string {
	if file == "" {
		return ""
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func fail(why string) {
	fmt.Fprintln(os.Stderr, "kiffrepin: "+why)
	os.Exit(2)
}
