package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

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
	flags.SetOutput(errOut)
	size := flags.String("size", string(backend.DefaultSizeMode()), "file size measurement: logical or allocated")
	demo := flags.Bool("demo", false, "show clearly labeled synthetic metadata")
	list := flags.Bool("list", false, "list local volumes and exit using plain text")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	mode := backend.SizeMode(*size)
	if mode != backend.Logical && mode != backend.Allocated {
		return errors.New("size must be logical or allocated")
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
	t, err := terminal.Open()
	if err != nil {
		return fmt.Errorf("open terminal (use --list for plain text): %w", err)
	}
	defer func() { err = errors.Join(err, t.Close()) }()
	return frontend.Run(ctx, t, out, mode, *demo)
}
