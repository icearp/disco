package main

import (
	"cmp"
	"encoding/csv"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/icearp/disco/internal/app"
)

// column is a column of a list. Its name is the member's name in JSON too.
type column[T any] struct {
	name string
	text func(T) string

	// inTable says whether a table shows the column. CSV has every column.
	inTable bool
}

// printList prints a list on stdout, in the form that --output names.
func printList[T any](p *program, items []T, columns []column[T]) error {
	var err error
	switch p.globals.output.value {
	case asJSON:
		err = printJSON(p.stdout, items, jsontext.WithIndent("  "))
	case asJSONLines:
		for _, item := range items {
			if err = printJSON(p.stdout, item); err != nil {
				break
			}
		}
	case asCSV:
		err = printCSV(p.stdout, items, columns, p.globals.csvRaw)
	default:
		err = printTable(p.stdout, items, shownOnly(columns))
	}
	if err != nil {
		return fmt.Errorf("print the list: %w", err)
	}
	return nil
}

// shownOnly returns the columns that a table shows.
func shownOnly[T any](columns []column[T]) []column[T] {
	return slices.DeleteFunc(slices.Clone(columns), func(one column[T]) bool { return !one.inTable })
}

func printJSON(to io.Writer, value any, options ...json.Options) error {
	text, err := json.Marshal(value, append(options, json.Deterministic(true))...)
	if err != nil {
		return err //nolint:wrapcheck // the callers say what was printed
	}
	_, err = to.Write(append(text, '\n'))
	return err //nolint:wrapcheck // the callers say what was printed
}

func printTable[T any](to io.Writer, items []T, columns []column[T]) error {
	lines := [][]string{names(columns)}
	for _, item := range items {
		var cells []string
		for _, one := range columns {
			cells = append(cells, one.text(item))
		}
		lines = append(lines, cells)
	}
	return printAligned(to, lines)
}

// printAligned prints lines of cells for a person, with the cells below each other. A
// cell with nothing in it is a hyphen, so that no line has fewer words than another.
func printAligned(to io.Writer, lines [][]string) error {
	table := tabwriter.NewWriter(to, 0, 0, 2, ' ', 0)
	for _, cells := range lines {
		var shown []string
		for _, cell := range cells {
			shown = append(shown, cmp.Or(app.Printable(cell), "-"))
		}
		fmt.Fprintln(table, strings.Join(shown, "\t")) //nolint:errcheck // Flush gives the error
	}
	return table.Flush() //nolint:wrapcheck // the caller says what was printed
}

// linesOf returns an item with each column on a line of its own.
func linesOf[T any](item T, columns []column[T]) [][]string {
	var lines [][]string
	for _, one := range columns {
		lines = append(lines, []string{one.name, one.text(item)})
	}
	return lines
}

func names[T any](columns []column[T]) []string {
	var names []string
	for _, one := range columns {
		names = append(names, one.name)
	}
	return names
}

// printCSV prints a list as CSV. A cell that a spreadsheet would run as a formula gets a
// single quote before it, unless raw is set.
func printCSV[T any](to io.Writer, items []T, columns []column[T], raw bool) error {
	lines := [][]string{names(columns)}
	for _, item := range items {
		var cells []string
		for _, one := range columns {
			cell := one.text(item)
			if !raw && strings.IndexAny(cell, "=+-@") == 0 {
				cell = "'" + cell
			}
			cells = append(cells, cell)
		}
		lines = append(lines, cells)
	}
	return csv.NewWriter(to).WriteAll(lines) //nolint:wrapcheck // the caller says what was printed
}

// orEmpty returns the text of a value that can be absent.
func orEmpty(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

func yesOrNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func timeText(at time.Time) string { return at.UTC().Format(time.RFC3339) }
