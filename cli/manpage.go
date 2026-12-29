package cli

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"
	"github.com/spf13/pflag"
)

// The formats manpage's --format takes.
const (
	pagesMan      = "man"
	pagesMarkdown = "md"
)

func (a *app) manpageCommand() *cobra.Command {
	var format string

	cmd := &cobra.Command{
		Use:   "manpage <directory>",
		Short: "Write a reference page for each command",
		Long: `Write a reference page for each command into a directory, from the same texts that
--help prints. The command creates the directory if there is none, and it replaces a page
that is there already.

The pages are those of the virga that runs. Inside a repository with a virga/ directory,
they have the commands of that repository's modules too.

--format man writes man pages for section 1, such as virga-env-create.1. --format md
writes Markdown, such as virga_env_create.md. A command that --help doesn't list gets no
page.

The header of a man page has the month in which it was written. If SOURCE_DATE_EPOCH is
set, it has the month of that time instead, so a build can write the same pages again.

Exit codes:
  0  the pages were written
  1  a page couldn't be written
  2  a usage error`,
		Example: `  virga manpage man1
  virga manpage --format md docs/commands`,
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return writePages(cmd.Root(), format, args[0])
		}),
	}

	takesNoTarget(cmd, "It only writes the pages of the commands")

	// It shadows the root's --format, which is for a command's output.
	cmd.Flags().StringVar(&format, "format", pagesMan, "the format of the pages, "+pagesMan+" or "+pagesMarkdown)

	return cmd
}

// writePages writes a page for root and each command under it that its help lists into dir.
func writePages(root *cobra.Command, format, dir string) error {
	if format != pagesMan && format != pagesMarkdown {
		return usage{fmt.Errorf("the format of the pages is %s or %s, not %q", pagesMan, pagesMarkdown, format)}
	}

	err := os.MkdirAll(dir, 0o755)
	if err != nil {
		return err
	}

	// Without the line that says cobra wrote the page today.
	root.DisableAutoGenTag = true

	if format == pagesMarkdown {
		asMarkdown(root, false, nil)

		return doc.GenMarkdownTree(root, dir)
	}

	asMarkdown(root, true, map[*pflag.Flag]bool{})

	return doc.GenManTree(root, &doc.GenManHeader{Section: "1", Source: "virga " + root.Version, Manual: "Virga"}, dir)
}

// asMarkdown rewrites the texts of cmd and of each command under it that cobra's generators read as Markdown. A man page has its usage line and its flags among them, and done notes the flags that were rewritten.
func asMarkdown(cmd *cobra.Command, man bool, done map[*pflag.Flag]bool) {
	cmd.Short, cmd.Long = escaped(cmd.Short), markdown(cmd.Long)

	if man {
		name, arguments, _ := strings.Cut(cmd.Use, " ")
		cmd.Use = strings.TrimSuffix(name+" "+escaped(arguments), " ")

		for _, flags := range []*pflag.FlagSet{cmd.Flags(), cmd.PersistentFlags()} {
			flags.VisitAll(func(f *pflag.Flag) {
				if !done[f] {
					f.Usage, done[f] = escaped(f.Usage), true
				}
			})
		}
	}

	for _, child := range cmd.Commands() {
		asMarkdown(child, man, done)
	}
}

// markdown is a help text as Markdown that reads as --help prints it: its paragraphs escaped, and each run of lines from an indented one to the next empty one as a code block.
func markdown(text string) string {
	blocks := strings.Split(text, "\n\n")

	for i, block := range blocks {
		lines := strings.Split(block, "\n")
		prose := lines

		for j, line := range lines {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				prose = lines[:j]

				break
			}
		}

		parts := []string{}
		if len(prose) > 0 {
			parts = append(parts, escaped(strings.Join(prose, "\n")))
		}

		if len(prose) < len(lines) {
			parts = append(parts, "```\n"+strings.Join(lines[len(prose):], "\n")+"\n```")
		}

		blocks[i] = strings.Join(parts, "\n\n")
	}

	return strings.Join(blocks, "\n\n")
}

var (
	// markup are the characters that Markdown reads as markup anywhere in a line.
	markup = regexp.MustCompile("[\\\\`*_<>\\[\\]#|~&]")

	// lineMarkup is what Markdown reads as a list or a heading at the start of a line: a bullet, a rule, or the mark after a number.
	lineMarkup = regexp.MustCompile(`(?m)^([-+=]|\d+[.)])`)
)

// escaped is text with a backslash before each character that Markdown would read as markup.
func escaped(text string) string {
	text = markup.ReplaceAllString(text, `\$0`)

	return lineMarkup.ReplaceAllStringFunc(text, func(start string) string {
		return start[:len(start)-1] + `\` + start[len(start)-1:]
	})
}
