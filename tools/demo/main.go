// Command demo prepares the files behind the one-minute demo. Run it from the repository root.
//
//	go run ./tools/demo build            compile app/demo/original/game.c into app/demo/original.hex
//	go run ./tools/demo listing NAME     print one original piece in words (what the AI is shown)
//	go run ./tools/demo try NAME < x.c   compile a piece and print how well it matches
package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/sparecycles/sparecycles/app/demo"
)

const (
	source = "app/demo/original/game.c"
	output = "app/demo/original.hex"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("use build, listing NAME or try NAME")
	}
	if args[0] == "build" {
		src, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		text, err := buildOriginal(string(src))
		if err != nil {
			return err
		}
		return os.WriteFile(output, []byte(text), 0o644)
	}
	if len(args) != 2 {
		return fmt.Errorf("%s needs the name of a piece", args[0])
	}
	text, err := os.ReadFile(output)
	if err != nil {
		return err
	}
	_, code, err := demo.ParseOriginal(string(text))
	if err != nil {
		return err
	}
	if code[args[1]] == nil {
		return fmt.Errorf("no piece called %s", args[1])
	}
	switch args[0] {
	case "listing":
		fmt.Print(demo.Listing(code[args[1]]))
	case "try":
		src, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		res := demo.Check(args[1], string(src))
		if res.Error != "" {
			fmt.Println("DID NOT COMPILE:", res.Error)
			return nil
		}
		fmt.Printf("%d%% (%d of %d bytes wrong)\n", res.Percent, res.Wrong, res.Total)
		for _, r := range res.Rows {
			mark := " "
			if r.Original != r.Rebuilt {
				mark = "x"
			}
			fmt.Printf("%s %-8s %-8s\n", mark, r.Original, r.Rebuilt)
		}
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	return nil
}

var function = regexp.MustCompile(`(?ms)^(?:int|void) (\w+)\(.*?^}\n`)

func buildOriginal(src string) (string, error) {
	var out strings.Builder
	out.WriteString("# Kettle Hop, the demo's own game: DQ-1 machine code, one piece per line.\n# Made from original/game.c by `go run ./tools/demo build`.\n")
	for _, m := range function.FindAllStringSubmatch(src, -1) {
		code, err := demo.Compile(m[1], m[0])
		if err != nil {
			return "", fmt.Errorf("%s: %w", m[1], err)
		}
		fmt.Fprintf(&out, "%s %x\n", m[1], code)
	}
	return out.String(), nil
}
