package main

import (
	"fmt"
	"regexp"
	"strings"
)

// verbatim is a code span, an address or an account such as name@example.com, which is
// written as code.
var verbatim = regexp.MustCompile("`[^`]+`|https?://[^\\s,;)]*[^\\s,;).:]|[\\w:.+-]+@[\\w-]+(?:\\.[\\w-]+)+")

var special = regexp.MustCompile("[\\\\{}<>*_|\\[\\]`]")

// prose is plain text as MDX that shows the same text.
func prose(text string) string {
	var out strings.Builder
	rest := strings.Join(strings.Fields(text), " ")
	for rest != "" {
		at := verbatim.FindStringIndex(rest)
		if at == nil {
			at = []int{len(rest), len(rest)}
		}
		out.WriteString(special.ReplaceAllString(rest[:at[0]], `\$0`))
		if span := strings.Trim(rest[at[0]:at[1]], "`"); span != "" {
			out.WriteString(code(span))
		}
		rest = rest[at[1]:]
	}
	return out.String()
}

// sentence is prose that ends as one.
func sentence(text string) string {
	if text = prose(text); text == "" || strings.HasSuffix(text, ".") {
		return text
	}
	return text + "."
}

// code is a code span, which can also be in a table.
func code(text string) string { return "`" + strings.ReplaceAll(text, "|", `\|`) + "`" }

func codes(values []string) string {
	spans := make([]string, len(values))
	for i, value := range values {
		spans[i] = code(value)
	}
	return strings.Join(spans, ", ")
}

func fence(language, text string) string {
	return "```" + language + "\n" + text + "\n```\n\n"
}

func table(columns []string, rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	var out strings.Builder
	line := func(cells []string) { fmt.Fprintf(&out, "| %s |\n", strings.Join(cells, " | ")) }
	line(columns)
	line(strings.Split(strings.Repeat("---,", len(columns)-1)+"---", ","))
	for _, row := range rows {
		line(row)
	}
	return out.String() + "\n"
}

// paragraphs is text with its paragraphs kept, and those that are indented as code. A
// heading in it is only bold, because the headings of a page are its commands.
func paragraphs(text string) string {
	var out strings.Builder
	for _, paragraph := range strings.Split(strings.TrimSpace(text), "\n\n") {
		if paragraph = strings.Trim(paragraph, "\n"); paragraph == "" {
			continue
		}
		if strings.HasPrefix(paragraph, "\t") || strings.HasPrefix(paragraph, "  ") {
			out.WriteString(fence("text", dedent(paragraph)))
			continue
		}
		if title := strings.TrimLeft(paragraph, "#"); title != paragraph {
			out.WriteString("**" + prose(strings.TrimSuffix(title, ":")) + ":**\n\n")
			continue
		}
		out.WriteString(prose(paragraph) + "\n\n")
	}
	return out.String()
}

// dedent removes the indent of the first line from each.
func dedent(text string) string {
	text = strings.Trim(text, "\n")
	indent := text[:len(text)-len(strings.TrimLeft(text, " \t"))]
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(strings.TrimPrefix(lines[i], indent), " \t")
	}
	return strings.Join(lines, "\n")
}
