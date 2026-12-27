package main

import (
	"fmt"
	"os"
	"strings"

	"dev/internal/ai"
	"dev/internal/i18n"
	"dev/internal/search"

	"github.com/spf13/cobra"
)

// searchMarkdown — выводить результат в человекочитаемом виде вместо JSON.
var searchMarkdown bool

var searchCmd = &cobra.Command{
	Use:   "search <task description>",
	Short: "Find code relevant to a task",
	Long: `Search the codebase for files, functions and fragments that will be
useful for a development task.

The task is analyzed with a language model that iteratively explores the code
using three tools: glob (find files by pattern), grep (search contents by
regex) and read (read a file or a line range). The result is a list of
findings with paths, line ranges and code snippets.

The output is JSON by default; use --md for a human-readable rendering.

Examples:
  dev search "where is the AI config loaded"
  dev search "token refresh logic in the API client"
  dev search --md "how are migrations applied"`,
	Args: cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		if err := runSearch(strings.Join(args, " ")); err != nil {
			i18n.Red("Error: %v", err)
			os.Exit(1)
		}
	},
}

func init() {
	searchCmd.Flags().BoolVar(&searchMarkdown, "md", false, "Print findings as human-readable markdown instead of JSON")
}

// runSearch выполняет поиск по задаче и печатает результат. Возвращает
// ошибку при сбое, чтобы команда завершилась с ненулевым кодом: потребитель
// результата должен отличать успех от провала. stdout зарезервирован под
// результат (JSON), поэтому прогресс-сообщения не выводятся.
func runSearch(task string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf(i18n.T("Failed to determine the working directory: %v"), err)
	}

	cfg, err := ai.LoadConfig()
	if err != nil {
		return err
	}

	findings, err := search.NewAgent(cwd, ai.NewClient(cfg)).Run(task)
	if err != nil {
		return err
	}
	if len(findings) == 0 {
		i18n.Yellow("No relevant code found.")
		return nil
	}

	if searchMarkdown {
		fmt.Println(search.RenderMarkdown(findings))
		return nil
	}

	out, err := search.RenderJSON(findings)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}
