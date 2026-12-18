package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"dev/internal/ai"
	"dev/internal/embed"
	"dev/internal/i18n"
	"dev/internal/prompt"
	"dev/internal/rag"

	"github.com/spf13/cobra"
)

var (
	// ragRaw — вывод только результатов поиска, без LLM-ответа (для агентов).
	ragRaw bool
	// ragTop — сколько фрагментов возвращать.
	ragTop int
)

var ragCmd = &cobra.Command{
	Use:   "rag [question]",
	Short: "Semantic code search and Q&A over the project index",
	Long: `Build and query a semantic index of the project code.

Without arguments it shows the index status and a maintenance menu
(index, update, clear). With a question it ensures the index is up to date,
retrieves the most relevant code fragments and answers with an LLM.

Flags:
  --raw     print raw retrieval results without an LLM answer (for agents)
  --top N   number of fragments to retrieve (default 5)

Embeddings are configured via EMBED_ENDPOINT, EMBED_TOKEN and EMBED_MODEL
in the dev config (see 'dev self-config').`,
	Args: cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		runRag(args)
	},
}

func init() {
	ragCmd.Flags().BoolVar(&ragRaw, "raw", false, "Print raw retrieval results without LLM answer")
	ragCmd.Flags().IntVar(&ragTop, "top", 5, "Number of fragments to retrieve")
}

// runRag — точка входа команды dev rag.
func runRag(args []string) {
	cwd, err := os.Getwd()
	if err != nil {
		i18n.Red("Failed to determine the working directory: %v", err)
		return
	}
	if len(args) == 0 {
		ragMenu(cwd)
		return
	}
	ragAsk(cwd, strings.Join(args, " "), ragRaw)
}

// ragMenu показывает статус индекса и меню обслуживания.
func ragMenu(cwd string) {
	st, err := rag.GetStatus(cwd)
	if err != nil {
		i18n.Red("Failed to read index status: %v", err)
		return
	}

	fmt.Println()
	i18n.Cyan("=== RAG index ===")
	fmt.Println(i18n.T("Root: %s", st.Root))
	if !st.Exists {
		i18n.Yellow("Index not found.")
	} else {
		fmt.Println(i18n.T("Model: %s", st.Model))
		fmt.Println(i18n.T("Files: %d", st.Files))
		fmt.Println(i18n.T("Chunks: %d", st.Chunks))
		if st.IndexedAt > 0 {
			fmt.Println(i18n.T("Indexed at: %s", time.Unix(st.IndexedAt, 0).Format(time.RFC3339)))
		}
	}

	// Без интерактивного ввода (например, вызов из агента) меню не показываем:
	// иначе неожиданно запустилась бы индексация.
	if !stdinIsTerminal() {
		return
	}

	fmt.Println()
	// Без индекса осмысленно только построение — оно и является дефолтом.
	if !st.Exists {
		fmt.Println(i18n.T("1. Index"))
		prompt.Line(os.Stdin, os.Stdout, i18n.T("Select action [1]: "))
		ragRunIndex(cwd)
		return
	}

	fmt.Println(i18n.T("1. Update"))
	fmt.Println(i18n.T("2. Reindex from scratch"))
	fmt.Println(i18n.T("3. Clear"))
	input := prompt.Line(os.Stdin, os.Stdout, i18n.T("Select action [1]: "))
	switch strings.TrimSpace(input) {
	case "2":
		ragRunIndex(cwd)
	case "3":
		ragRunClear(cwd)
	default:
		ragRunUpdate(cwd)
	}
}

// ragRunIndex выполняет полную переиндексацию проекта.
func ragRunIndex(cwd string) {
	client, err := ragEmbedder()
	if err != nil {
		i18n.Red("%v", err)
		return
	}
	i18n.Cyan("Indexing %s ...", cwd)
	start := time.Now()
	stats, err := rag.Index(cwd, client.Model, client)
	if err != nil {
		i18n.Red("Indexing failed: %v", err)
		return
	}
	i18n.Green("Indexed %d files (%d chunks, %d skipped) in %s",
		stats.Indexed, stats.Chunks, stats.Skipped, time.Since(start).Round(time.Millisecond))
}

// ragRunUpdate выполняет инкрементальное обновление индекса.
func ragRunUpdate(cwd string) {
	client, err := ragEmbedder()
	if err != nil {
		i18n.Red("%v", err)
		return
	}
	i18n.Cyan("Updating index for %s ...", cwd)
	stats, err := rag.Update(cwd, client.Model, client)
	if err != nil {
		i18n.Red("Index update failed: %v", err)
		return
	}
	i18n.Green("Updated: %d indexed, %d removed, %d skipped.",
		stats.Indexed, stats.Removed, stats.Skipped)
}

// ragRunClear удаляет индекс текущего проекта.
func ragRunClear(cwd string) {
	if !prompt.Confirm(os.Stdin, os.Stdout, i18n.T("Delete the index for this project? [y/N]: "), false) {
		i18n.Yellow("Cancelled.")
		return
	}
	if err := rag.Clear(cwd); err != nil {
		i18n.Red("Failed to clear index: %v", err)
		return
	}
	i18n.Green("Index cleared.")
}

// ragAsk обновляет индекс (при необходимости), выполняет поиск и отвечает.
// При raw=true LLM не вызывается: выводятся только найденные фрагменты.
func ragAsk(cwd, query string, raw bool) {
	client, err := ragEmbedder()
	if err != nil {
		i18n.Red("%v", err)
		return
	}

	st, err := rag.GetStatus(cwd)
	if err != nil {
		i18n.Red("Failed to read index status: %v", err)
		return
	}
	if !st.Exists {
		i18n.Yellow("Building the index for the first time...")
	}
	stats, err := rag.Update(cwd, client.Model, client)
	if err != nil {
		i18n.Red("Index update failed: %v", err)
		return
	}
	if stats.Indexed > 0 || stats.Removed > 0 {
		i18n.Cyan("Index updated: %d indexed, %d removed.", stats.Indexed, stats.Removed)
	}

	qvec, err := client.Embed(query)
	if err != nil {
		i18n.Red("Failed to embed the query: %v", err)
		return
	}
	results, err := rag.Search(cwd, client.Model, qvec, ragTop)
	if err != nil {
		i18n.Red("Search failed: %v", err)
		return
	}
	if len(results) == 0 {
		i18n.Yellow("No relevant code found in the index.")
		return
	}

	if raw {
		printRawResults(results)
		return
	}

	answer, err := ragLLMAnswer(query, results)
	if err != nil {
		i18n.Red("LLM answer failed: %v", err)
		return
	}
	fmt.Println()
	fmt.Println(answer)
}

// printRawResults печатает найденные фрагменты в человекочитаемом виде.
func printRawResults(results []rag.Result) {
	for _, r := range results {
		fmt.Println()
		i18n.Cyan("%s:%d-%d (score %.3f)", r.Path, r.StartLine, r.EndLine, r.Score)
		fmt.Println(r.Content)
	}
}

// ragSystemPrompt задаёт поведение модели при ответе по найденному коду.
// Язык ответа задаётся отдельным сообщением (i18n.T("Answer in English ONLY")),
// чтобы следовать языку интерфейса, как в dev ai и dev review.
const ragSystemPrompt = "You are a code assistant. Answer the question using ONLY the provided code fragments. " +
	"Cite sources as path:line. If the fragments do not contain the answer, say you could not find it."

// ragLLMAnswer формирует промпт из найденных фрагментов и получает ответ LLM.
func ragLLMAnswer(query string, results []rag.Result) (string, error) {
	cfg, err := ai.LoadConfig()
	if err != nil {
		return "", err
	}
	client := ai.NewClient(cfg)

	var b strings.Builder
	fmt.Fprintf(&b, "Question: %s\n\nCode fragments:\n", query)
	for _, r := range results {
		fmt.Fprintf(&b, "\n--- %s (lines %d-%d) ---\n%s\n", r.Path, r.StartLine, r.EndLine, r.Content)
	}

	history := []ai.HistoryEntry{
		{Role: "system", Content: ragSystemPrompt},
		{Role: "system", Content: i18n.T("Answer in English ONLY")},
		{Role: "user", Content: b.String()},
	}
	return client.Chat(history, 0.2)
}

// stdinIsTerminal сообщает, что стандартный ввод — терминал, то есть
// пользователь может ответить на интерактивное меню.
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// ragEmbedder создаёт клиента эмбеддингов из конфига.
func ragEmbedder() (*embed.Client, error) {
	cfg, err := embed.LoadConfig()
	if err != nil {
		return nil, err
	}
	return embed.NewClient(cfg), nil
}
