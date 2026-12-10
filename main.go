package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"frametidy/internal/metadata"
	"frametidy/internal/plan"
)

const (
	planUsage  = "frametidy plan --src <directory> --dst <directory> [--json] [--out <file>] [--ffprobe <file>] [--timings]"
	applyUsage = "frametidy apply --plan <file>"
	usage      = "Usage: " + planUsage + "\n       " + applyUsage
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if len(args) != 0 {
		switch args[0] {
		case "plan":
			return runPlan(ctx, args[1:], stdout, stderr)
		case "apply":
			return runApply(ctx, args[1:], stdout, stderr)
		}
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

func commandFlags(command, commandUsage string, args []string, stdout, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		flags.SetOutput(stdout)
	}
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: "+commandUsage)
		flags.PrintDefaults()
	}
	return flags
}

func runPlan(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := commandFlags("plan", planUsage, args, stdout, stderr)
	var options plan.Options
	flags.StringVar(&options.Source, "src", "", "source directory")
	flags.StringVar(&options.Destination, "dst", "", "proposed destination directory")
	jsonOutput := flags.Bool("json", false, "write a JSON plan to stdout")
	outputPath := flags.String("out", "", "save the JSON plan to a new UTF-8 file")
	probePath := flags.String("ffprobe", "", "path to the ffprobe executable")
	flags.BoolVar(&options.Measure, "timings", false, "write elapsed and median file times to stderr")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if options.Source == "" || options.Destination == "" || flags.NArg() != 0 {
		fmt.Fprintln(stderr, "plan requires --src and --dst and takes no positional arguments")
		return 2
	}

	result, timings, err := plan.Build(ctx, options, metadata.NewReader(*probePath))
	if err != nil {
		fmt.Fprintf(stderr, "frametidy: %v\n", err)
		return 1
	}
	if *outputPath != "" {
		err = plan.SaveJSON(ctx, result, *outputPath)
	} else {
		err = writePlan(stdout, result, *jsonOutput)
	}
	if err != nil {
		fmt.Fprintf(stderr, "frametidy: write plan: %v\n", err)
		return 1
	}
	if options.Measure {
		fmt.Fprintf(stderr, "Plan timing: elapsed %.3f ms, median per file %.3f ms, files %d, errors %d\n",
			float64(timings.Elapsed)/float64(time.Millisecond),
			float64(timings.MedianFile)/float64(time.Millisecond),
			result.Summary.Files, result.Summary.Errors)
	}
	return 0
}

func runApply(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := commandFlags("apply", applyUsage, args, stdout, stderr)
	planPath := flags.String("plan", "", "saved JSON plan file")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *planPath == "" || flags.NArg() != 0 {
		fmt.Fprintln(stderr, "apply requires --plan and takes no positional arguments")
		return 2
	}

	file, err := os.Open(*planPath)
	if err != nil {
		fmt.Fprintf(stderr, "frametidy: %v\n", err)
		return 1
	}
	saved, err := plan.ReadPlan(file)
	file.Close()
	if err != nil {
		fmt.Fprintf(stderr, "frametidy: read plan %q: %v\n", *planPath, err)
		return 1
	}

	output := bufio.NewWriter(stdout)
	summary, applyErr := plan.Apply(ctx, saved, func(result plan.ApplyResult) {
		fmt.Fprintf(output, "[%s] \"%s\" -> \"%s\"", result.Status, result.Source, result.Destination)
		if result.Detail != "" {
			fmt.Fprintf(output, " (%q)", result.Detail)
		}
		fmt.Fprintln(output)
	})
	if applyErr == nil || summary != (plan.ApplySummary{}) {
		fmt.Fprintf(output, "Copied: %d, verified and skipped: %d, conflicts: %d, errors: %d\n",
			summary.Copied, summary.Verified, summary.Conflicts, summary.Errors)
	}
	if err := output.Flush(); err != nil {
		fmt.Fprintf(stderr, "frametidy: write apply report: %v\n", err)
		return 1
	}
	if applyErr != nil {
		fmt.Fprintf(stderr, "frametidy: %v\n", applyErr)
		return 1
	}
	if summary.Conflicts != 0 || summary.Errors != 0 {
		return 1
	}
	return 0
}

func writePlan(w io.Writer, p plan.Plan, jsonOutput bool) error {
	if jsonOutput {
		return plan.WriteJSON(w, p)
	}

	dst := bufio.NewWriter(w)
	for _, entry := range p.Entries {
		fmt.Fprintf(dst, "\"%s\" -> \"%s\" [%s, date source: %s]\n",
			entry.Source, entry.Destination, entry.Category, entry.DateSource)
		if entry.Reason != "" {
			fmt.Fprintf(dst, "  reason: %q\n", entry.Reason)
		}
		if entry.Error != "" {
			fmt.Fprintf(dst, "  error: %q\n", entry.Error)
		}
		for _, conflict := range entry.Conflicts {
			fmt.Fprintf(dst, "  conflict: %q\n", conflict)
		}
	}
	for _, issue := range p.ScanErrors {
		fmt.Fprintf(dst, "Scan error at %q: %q\n", issue.Path, issue.Error)
	}
	fmt.Fprintln(dst, p.Summary)
	return dst.Flush()
}
