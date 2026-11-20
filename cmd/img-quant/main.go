// Command img-quant reduces PNG images to a palette, the way pngquant does, and
// writes the result only when it is both smaller and still faithful.
//
// The work itself lives in internal/ops. This file is the flag parser and the
// table.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/keshon/pixelita/internal/cli"
	"github.com/keshon/pixelita/internal/engine"
	"github.com/keshon/pixelita/internal/ops"
	"github.com/keshon/pixelita/internal/report"
)

func main() {
	ctx, cancel := cli.WorkContext()
	defer cancel()
	cli.ConfigureDefaultFlags()
	opt := ops.DefaultQuant()
	var verbose, asJSON bool
	var showVersion bool
	var jobs int
	var listFile string

	flag.StringVar(&opt.ColorProfile, "color-profile", "preserve", "profile policy: preserve or srgb; srgb converts supported RGB ICC profiles")

	flag.IntVar(&opt.Colors, "colors", opt.Colors, "maximum palette size, 2..256")
	flag.IntVar(&opt.Colors, "colours", opt.Colors, "alias for -colors")
	flag.Float64Var(&opt.Dither, "dither", opt.Dither, "Floyd-Steinberg strength, 0 turns it off")
	flag.IntVar(&opt.Effort, "effort", opt.Effort, "1..10, how long to spend refining the palette")
	flag.Float64Var(&opt.MinGain, "min-gain", opt.MinGain,
		"minimum size reduction in percent, below that the original is kept")
	flag.Float64Var(&opt.MinSSIM, "min-ssim", 0, "minimum SSIM, 0 disables")
	flag.Float64Var(&opt.MinPSNR, "min-psnr", opt.MinPSNR,
		"refuse to write below this fidelity in dB, 0 disables the check")
	flag.BoolVar(&opt.DryRun, "dry-run", false, "measure and report, write nothing")
	flag.BoolVar(&opt.Replace, "replace", false, "overwrite the source file instead of writing next to it")
	flag.BoolVar(&opt.Overwrite, "overwrite", false, "replace an existing destination")
	flag.StringVar(&opt.Suffix, "suffix", opt.Suffix, "suffix for the output name")
	flag.StringVar(&opt.OutDir, "out-dir", "",
		"write results here instead of next to the source")
	flag.BoolVar(&verbose, "v", false, "list skipped files too")
	flag.BoolVar(&showVersion, "version", false, "print which build this is and exit")
	flag.BoolVar(&asJSON, "json", false, "emit the report as JSON")
	flag.IntVar(&jobs, "jobs", 0, "parallel workers, 0 means at most two workers")
	flag.StringVar(&listFile, "from-file", "",
		"read paths from a file, one per line, instead of or in addition to arguments")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "img-quant — quantises PNG to a palette when it pays off\n\n")
		fmt.Fprintf(os.Stderr, "usage: img-quant [flags] <file-or-directory>...\n\n")
		fmt.Fprintln(os.Stderr, "PNG re-encoding omits stale iDOT decoding offsets; rendering metadata is retained.")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nexamples:\n")
		fmt.Fprintf(os.Stderr, "  img-quant -dry-run ./public/img\n")
		fmt.Fprintf(os.Stderr, "  img-quant -colors 128 -replace ./public/img/site\n")
		fmt.Fprintf(os.Stderr, "  img-quant -json -dry-run ./public/img\n")
	}
	cli.ParseDefaultFlags("img-quant")
	if err := (ops.CandidatePolicy{MinGain: opt.MinGain, MinPSNR: opt.MinPSNR, MinSSIM: opt.MinSSIM}).Validate(); err != nil {
		cli.ExitArgument("img-quant", "invalid_threshold", err, nil)
	}

	if showVersion {
		cli.Version(os.Stdout, "img-quant")
		return
	}
	if opt.Colors < 2 || opt.Colors > 256 {
		cli.ExitArgument("img-quant", "invalid_option", fmt.Errorf("-colors must be between 2 and 256"), nil)
	}
	if opt.Dither < 0 || opt.Dither > 1 {
		cli.ExitArgument("img-quant", "invalid_option", fmt.Errorf("-dither must be between 0 and 1"), nil)
	}
	if opt.Effort < 1 || opt.Effort > 10 {
		cli.ExitArgument("img-quant", "invalid_option", fmt.Errorf("-effort must be between 1 and 10"), nil)
	}
	if opt.MinGain < 0 || opt.MinPSNR < 0 {
		cli.ExitArgument("img-quant", "invalid_threshold", fmt.Errorf("-min-gain and -min-psnr cannot be negative"), nil)
	}

	rep, runErr := engine.Quant(engine.BatchRequest{Context: ctx, Paths: flag.Args(), FromFile: listFile, Jobs: jobs}, opt)
	if runErr != nil {
		cli.ExitArgument("img-quant", engine.ErrorCode(runErr), runErr, nil)
	}
	os.Exit(report.Emit(rep, os.Stdout, columns, asJSON, verbose))
}

var columns = []report.Column{
	{Title: "file", Width: 46, Value: func(i report.Item) string { return i.Path }},
	{Title: "before", Width: 10, Right: true, Value: func(i report.Item) string { return report.Size(i.BytesBefore) }},
	{Title: "after", Width: 10, Right: true, Value: func(i report.Item) string { return report.Size(i.BytesAfter) }},
	{Title: "gain", Width: 6, Right: true, Value: func(i report.Item) string {
		return report.Percent(i.GainPercent, i.BytesAfter > 0)
	}},
	{Title: "colors", Width: 6, Right: true, Value: func(i report.Item) string {
		if n, ok := i.Num("colors"); ok {
			return fmt.Sprintf("%.0f", n)
		}
		return ""
	}},
	{Title: "psnr", Width: 8, Right: true, Value: func(i report.Item) string {
		if i.BytesAfter == 0 {
			return ""
		}
		if v, ok := i.Num("psnr"); ok {
			return fmt.Sprintf("%.1f dB", v)
		}
		return "lossless"
	}},
	{Title: "action", Width: 22, Value: func(i report.Item) string { return report.Action(i, "written") }},
}
