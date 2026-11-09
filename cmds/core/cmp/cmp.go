// Copyright 2013-2017 the u-root Authors. All rights reserved
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// cmp compares two files and prints a message if their contents differ.
//
// Synopsis:
//
//	cmp [–lLs] FILE1 FILE2 [OFFSET1 [OFFSET2]]
//
// Description:
//
//	If offsets are given, comparison starts at the designated byte position
//	of the corresponding file.
//
//	Offsets that begin with 0x are hexadecimal; with 0, octal; with anything
//	else, decimal.
//
// Options:
//
//	–l: Print the byte number (decimal) and the differing bytes (octal) for
//	    each difference.
//	–L: Print the line number of the first differing byte.
//	–s: Print nothing for differing files, but set the exit status.
//
// Exit status, as POSIX specifies it: 0 if the files are the same, 1 if they
// differ (including one being a prefix of the other), 2 for any trouble.
// What goes where:
// invocation error: unparseable integer: error return from cmp()
// IO error: output on stderr, error return from cmp()
// Files are different: difference info on stdout (none with -s), ErrDiffer
// One file is a prefix of the other: "cmp: EOF on FILE" on stderr, ErrDiffer
// Files are same: no output, no error
package cmp

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/rck/unit"
	"github.com/u-root/u-root/pkg/core"
	"github.com/u-root/u-root/pkg/uroot/unixflag"
)

const (
	usage = "usage:[-options] file1 file 2 [offset1 [offset 2]]"
)

var (
	ErrArgCount  = errors.New("arg count")
	ErrBadOffset = errors.New("bad offset")
	ErrDiffer    = errors.New("files differ")
)

func readFileOrStdin(ioEnv core.IO, name string) (io.Reader, io.Closer, int64, error) {
	if name == "-" {
		return ioEnv.Stdin, nil, 0, nil
	}
	resolved := ioEnv.ResolvePath(name)
	f, err := os.Open(resolved)
	if err != nil {
		return nil, nil, 0, err
	}
	return f, f, 0, nil
}

func runCmp(ctx context.Context, ioEnv core.IO, long, line, silent bool, maxBytes int64, args ...string) error {
	var offset [2]int64
	cmpUnits := unit.DefaultUnits

	off, err := unit.NewUnit(cmpUnits)
	if err != nil {
		return fmt.Errorf("could not create unit based on mapping: %w", err)
	}

	var v *unit.Value
	switch len(args) {
	case 2:
	case 3:
		if v, err = off.ValueFromString(args[2]); err != nil {
			if ioEnv.Stderr != nil {
				fmt.Fprintf(ioEnv.Stderr, "bad offset1: %s: %v", args[2], err)
			}
			return fmt.Errorf("%w:%w", err, ErrBadOffset)
		}
		offset[0] = v.Value
	case 4:
		if v, err = off.ValueFromString(args[2]); err != nil {
			if ioEnv.Stderr != nil {
				fmt.Fprintf(ioEnv.Stderr, "bad offset1: %s: %v", args[2], err)
			}
			return fmt.Errorf("%w:%w", err, ErrBadOffset)
		}
		offset[0] = v.Value

		if v, err = off.ValueFromString(args[3]); err != nil {
			if ioEnv.Stderr != nil {
				fmt.Fprintf(ioEnv.Stderr, "bad offset2: %s: %v", args[3], err)
			}
			return fmt.Errorf("%w:%w", err, ErrBadOffset)
		}
		offset[1] = v.Value
	default:
		if ioEnv.Stderr != nil {
			fmt.Fprint(ioEnv.Stderr, usage)
		}
		return ErrArgCount
	}

	readers := make([]*bufio.Reader, 2)
	for i := 0; i < 2; i++ {
		r, cl, _, err := readFileOrStdin(ioEnv, args[i])
		if err != nil {
			return fmt.Errorf("failed to open %s: %w", args[i], err)
		}
		if cl != nil {
			defer cl.Close()
		}
		if seeker, ok := r.(io.Seeker); ok {
			if _, err := seeker.Seek(offset[i], io.SeekStart); err != nil {
				return fmt.Errorf("%w:%w", err, ErrBadOffset)
			}
		} else if offset[i] > 0 {
			if _, err := io.CopyN(io.Discard, r, offset[i]); err != nil {
				return fmt.Errorf("%w:%w", err, ErrBadOffset)
			}
		}
		readers[i] = bufio.NewReader(r)
	}

	lineno, charno := int64(1), int64(1)
	differ := false

	for {
		if maxBytes >= 0 && charno > maxBytes {
			if differ {
				return ErrDiffer
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		b1, err1 := readers[0].ReadByte()
		b2, err2 := readers[1].ReadByte()

		if err1 != nil || err2 != nil {
			if err1 == io.EOF && err2 == io.EOF {
				if differ {
					return ErrDiffer
				}
				return nil
			}
			for i, err := range []error{err1, err2} {
				if err != nil && err != io.EOF {
					if ioEnv.Stderr != nil {
						fmt.Fprintf(ioEnv.Stderr, "%s:%v", args[i], err)
					}
					return err
				}
			}
			// One file is a prefix of the other: a difference, not trouble.
			short := args[0]
			if err2 == io.EOF {
				short = args[1]
			}
			if !silent && ioEnv.Stderr != nil {
				fmt.Fprintf(ioEnv.Stderr, "cmp: EOF on %s\n", short)
			}
			return ErrDiffer
		}

		if b1 != b2 {
			differ = true
			if silent {
				return ErrDiffer
			}
			if line {
				if ioEnv.Stdout != nil {
					if _, err := fmt.Fprintf(ioEnv.Stdout, "%s %s: char %d line %d\n", args[0], args[1], charno, lineno); err != nil {
						return err
					}
				}
				return ErrDiffer
			}
			if long {
				if ioEnv.Stdout != nil {
					if _, err := fmt.Fprintf(ioEnv.Stdout, "%8d %#.2o %#.2o\n", charno, b1, b2); err != nil {
						return err
					}
				}
			} else {
				if ioEnv.Stdout != nil {
					if _, err := fmt.Fprintf(ioEnv.Stdout, "%s %s: char %d\n", args[0], args[1], charno); err != nil {
						return err
					}
				}
				return ErrDiffer
			}
		}
		charno++
		if b1 == '\n' {
			lineno++
		}
	}
}

// exitCode is the exit status for cmp's result: 0 same, 1 different, 2 trouble.
func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, ErrDiffer):
		return 1
	}
	return 2
}

// cmp provides backward compatibility for unit tests.
func cmp(stdout, stderr io.Writer, long, line, silent bool, args ...string) error {
	ioEnv := core.IO{
		Stdin:  os.Stdin,
		Stdout: stdout,
		Stderr: stderr,
	}
	return runCmp(context.Background(), ioEnv, long, line, silent, -1, args...)
}

// Main runs the cmp command.
func Main(ctx context.Context, ioEnv core.IO, args ...string) (code int) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(ioEnv.Stderr, "cmp: internal panic: %v\n", r)
			code = 2
		}
	}()

	var (
		long     bool
		line     bool
		silent   bool
		maxBytes int64
	)
	maxBytes = -1
	fs := newFlagSet(&long, &line, &silent, &maxBytes, ioEnv.Stderr)

	if err := fs.Parse(unixflag.ArgsToGoArgs(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}

	maxBytesSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "n" {
			maxBytesSet = true
		}
	})
	if maxBytesSet && maxBytes < 0 {
		fmt.Fprintln(ioEnv.Stderr, "cmp: byte count must not be negative")
		return 2
	}
	err := runCmp(ctx, ioEnv, long, line, silent, maxBytes, fs.Args()...)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 130
	}
	return exitCode(err)
}

// NewFlagSetForCompletion returns a fresh cmp flag definition.
func NewFlagSetForCompletion() *flag.FlagSet {
	var long, line, silent bool
	maxBytes := int64(-1)
	return newFlagSet(&long, &line, &silent, &maxBytes, io.Discard)
}

func newFlagSet(long, line, silent *bool, maxBytes *int64, output io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("cmp", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.BoolVar(long, "l", false, "print the byte number (decimal) and the differing bytes (hexadecimal) for each difference")
	fs.BoolVar(line, "L", false, "print the line number of the first differing byte")
	fs.BoolVar(silent, "s", false, "print nothing for differing files, but set the exit status")
	fs.Int64Var(maxBytes, "n", -1, "compare at most N bytes")
	return fs
}
