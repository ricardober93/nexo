// Command benchreport renders a performance report JSON file as Markdown.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/ricardober93/nexo/tests/performance"
)

func main() {
	inputPath := flag.String("input", "", "path to the report JSON input")
	outputPath := flag.String("output", "", "path to the Markdown output (defaults to stdout)")
	flag.Parse()
	if *inputPath == "" {
		fmt.Fprintln(os.Stderr, "benchreport: -input is required")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*inputPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "benchreport: read input: %v\n", err)
		os.Exit(1)
	}
	var report performance.Report
	if err := json.Unmarshal(raw, &report); err != nil {
		fmt.Fprintf(os.Stderr, "benchreport: decode input: %v\n", err)
		os.Exit(1)
	}
	var out *os.File
	if *outputPath == "" {
		out = os.Stdout
	} else {
		out, err = os.Create(*outputPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "benchreport: create output: %v\n", err)
			os.Exit(1)
		}
		defer func() { _ = out.Close() }()
	}
	if err := report.WriteMarkdown(out); err != nil {
		fmt.Fprintf(os.Stderr, "benchreport: write markdown: %v\n", err)
		os.Exit(1)
	}
}
