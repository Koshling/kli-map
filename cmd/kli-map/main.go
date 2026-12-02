package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"kli-map/internal/backend"
	"kli-map/internal/frontend"
	"kli-map/internal/render"
	"kli-map/internal/terminal"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "kli-map:", render.Fit(err.Error(), 512))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, errOut io.Writer) (err error) {
	flags := flag.NewFlagSet("kli-map", flag.ContinueOnError)
	// Flag errors can embed terminal controls from argv. main renders them
	// through Fit. Only the static usage text is written here.
	flags.SetOutput(io.Discard)
	size := flags.String("size", string(backend.DefaultSizeMode()), "file size measurement: logical or allocated")
	demo := flags.Bool("demo", false, "show clearly labeled synthetic metadata")
	fileDemo := flags.Bool("file-demo", false, "show the original file and volume bars")
	style := flags.String("style", string(render.HalfBlock), "map style: half-block, ascii, or braille")
	seed := flags.Uint64("seed", 42, "world seed")
	geometry := flags.String("geometry", "grow", "map generator: grow or voronoi")
	preview := flags.String("preview", "", "print one synthetic ANSI frame at WIDTHxHEIGHT and exit")
	scene := flags.String("scene", "world", "preview scene: world, continent, country, region, selection, info, or empty")
	light := flags.Bool("light", false, "use a palette for light terminal backgrounds")
	noColor := flags.Bool("no-color", os.Getenv("NO_COLOR") != "", "omit ANSI colors")
	noAnimation := flags.Bool("no-animation", false, "disable decorative atlas animations")
	noCache := flags.Bool("no-cache", false, "skip the persistent survey cache")
	refresh := flags.Duration("refresh", 0, "full survey interval (0 disables, minimum 30s)")
	list := flags.Bool("list", false, "list local volumes and exit using plain text")
	if err := flags.Parse(args); err != nil {
		flags.SetOutput(errOut)
		flags.Usage()
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *refresh != 0 && *refresh < 30*time.Second {
		return errors.New("refresh must be zero or at least 30s")
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	mode := backend.SizeMode(*size)
	if mode != backend.Logical && mode != backend.Allocated {
		return errors.New("size must be logical or allocated")
	}
	switch render.MapStyle(*style) {
	case render.HalfBlock, render.ASCII, render.Braille:
	default:
		return errors.New("style must be half-block, ascii, or braille")
	}
	if *geometry != "grow" && *geometry != "voronoi" {
		return errors.New("geometry must be grow or voronoi")
	}
	options := frontend.Options{Refresh: *refresh, Demo: *demo, FileDemo: *fileDemo, Style: render.MapStyle(*style),
		Seed: *seed, Voronoi: *geometry == "voronoi", Light: *light, NoAnimation: *noAnimation, NoColor: *noColor, NoCache: *noCache}
	if *preview != "" {
		if *list {
			return errors.New("preview and list are separate modes")
		}
		w, h, found := strings.Cut(*preview, "x")
		width, wErr := strconv.Atoi(w)
		height, hErr := strconv.Atoi(h)
		if !found || wErr != nil || hErr != nil || width < 40 || width > 320 || height < 10 || height > 120 {
			return errors.New("preview must be WIDTHxHEIGHT between 40x10 and 320x120")
		}
		return frontend.PreviewScene(out, width, height, mode, options, *scene)
	}
	if *scene != "world" {
		return errors.New("scene requires preview")
	}
	if *list {
		volumes, err := frontend.List(ctx, *demo)
		if *demo {
			fmt.Fprintln(out, "SYNTHETIC DEMO")
		}
		for _, v := range volumes {
			name := render.Fit(v.Name, 256)
			mounts := render.Fit(strings.Join(v.Mounts, ", "), 1024)
			filesystem := render.Fit(v.Filesystem, 64)
			if !v.Space.Known {
				fmt.Fprintf(out, "%s\t%s\t%s\tcapacity unavailable\n", name, filesystem, mounts)
				continue
			}
			totalLabel := "total"
			if v.Space.TotalMayReflectQuota {
				totalLabel = "reported-total"
			}
			used := "unknown"
			if n, ok := v.Space.Used(); ok {
				used = fmt.Sprint(n)
			}
			fmt.Fprintf(out, "%s\t%s\t%s\t%s=%d B\tfree=%d B\tavailable=%d B\tused=%s\n",
				name, filesystem, mounts, totalLabel, v.Space.Total, v.Space.Free, v.Space.Available, used)
		}
		return err
	}
	if !*fileDemo && !*demo {
		explicit := false
		flags.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "seed" })
		filename, configErr := seedFile()
		if configErr == nil && !explicit {
			options.Seed = loadSeed(filename, options.Seed)
		}
		options.SaveSeed = func(seed uint64) error {
			if configErr != nil {
				return configErr
			}
			return saveSeed(filename, seed)
		}
	}
	t, err := terminal.Open(!*fileDemo)
	if err != nil {
		return fmt.Errorf("open terminal (use --list for plain text): %w", err)
	}
	defer func() { err = errors.Join(err, t.Close()) }()
	return frontend.Run(ctx, t, out, mode, options)
}
